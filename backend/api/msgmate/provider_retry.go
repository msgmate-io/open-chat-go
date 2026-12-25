package msgmate

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	client "git.msgmate.io/open-chat/open-chat-go-golang-client/goclient"
)

// Cap on provider retry attempts so a misconfigured chat can never spin an
// interaction forever; chat-level provider_retry_max is clamped to this.
const maxProviderRetryAttempts = 8

// ProviderRetryOptions configures automatic retries of pre-stream provider
// request failures. Retries are enabled by default (at least one retry) so a
// single transient provider blip cannot dead-end an interaction; a chat can
// still opt out explicitly with provider_retry: false.
type ProviderRetryOptions struct {
	Enabled     bool
	MaxAttempts int           // total attempts including the first one
	BaseBackoff time.Duration // delay after the first failed attempt
	MaxBackoff  time.Duration // cap for the exponential growth
	// OnRetryAttempt is invoked after every failed attempt that will be
	// retried (used to post the provider-retry widget message to the chat).
	// It may be nil.
	OnRetryAttempt func(attempt int, maxAttempts int, retryErr error, retryAt time.Time)
}

// ProviderRequestError carries a failed provider HTTP response. Its Error()
// keeps the legacy "non-200 response: <code> <body>" format so existing
// string-based error matching (e.g. context-window detection, queue task
// failure classification) continues to work.
type ProviderRequestError struct {
	StatusCode int
	Body       string
	// Attempts is how many provider requests were made before giving up
	// (1 when retries are disabled or the first attempt failed fatally).
	Attempts int
}

func (e *ProviderRequestError) Error() string {
	return fmt.Sprintf("non-200 response: %d %s", e.StatusCode, e.Body)
}

// isRetryableBackpressureError reports whether err is a provider back-pressure
// condition: admission saturation (no slot became free within the queue
// timeout, ci#909) or an HTTP 402/429 from the provider (exhausted credits /
// rate limit, ci#927, ci#619/#620). Both are global-capacity conditions that
// per-request retrying will not fix; they must surface as back-pressure, not
// as a repeating per-request provider error.
func isRetryableBackpressureError(err error) bool {
	if err == nil {
		return false
	}
	if errors.As(err, &providerSaturationErrorType) {
		return true
	}
	code, body, _, isProviderStatus := providerErrorInfo(err)
	if !isProviderStatus {
		return false
	}
	if isProviderCreditExhaustionStatus(code, body) {
		return false
	}
	return isProviderBackpressureStatus(code)
}

// providerCreditExhaustionMarkers are the OpenRouter/OpenAI-style 402 body
// phrasings that mean the *request* asks for more credits than the account/key
// currently owns (max_tokens reservation or low balance), not the provider's
// in-flight concurrency cap. Retrying the same oversized request cannot fix it
// and reporting it as admission back-pressure told the user to lower
// concurrency while the actual fix is a smaller max_tokens or more credits.
var providerCreditExhaustionMarkers = []string{
	"openrouter_credits",
	"requires more credits",
	"can only afford",
	"add more credits",
	"fewer max_tokens",
}

// isProviderCreditExhaustionStatus reports whether an HTTP 402 body is a
// credit/max_tokens affordability failure rather than in-flight saturation.
func isProviderCreditExhaustionStatus(code int, body string) bool {
	if code != http.StatusPaymentRequired {
		return false
	}
	lower := strings.ToLower(body)
	for _, marker := range providerCreditExhaustionMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// isProviderBackpressureStatus reports whether a provider HTTP status means
// the provider side is out of capacity: 402 (billing/credits exhausted) or
// 429 (rate limit). These statuses are retryable, but exhausting the retries
// must be reported as provider back-pressure (ci#927).
func isProviderBackpressureStatus(code int) bool {
	return code == http.StatusPaymentRequired || code == http.StatusTooManyRequests
}

// providerKeyLimitMarkers are the provider-side phrasings of a *per-key* spend
// limit (ci#1288). OpenRouter answers a turn with HTTP 403 and the error code
// `key_limit` once the deployment key reaches its configured spend limit; that
// single condition stops every agent turn of the deployment at once, so it gets
// its own failure class instead of looking like a model/code error.
var providerKeyLimitMarkers = []string{
	"key_limit",
	"key limit",
	"spend limit",
	"budget exhausted",
	"exceeded its budget",
}

// isProviderKeyLimitError reports whether err is the provider refusing the
// request because the deployment API key itself is out of budget - a per-key
// spend limit, not an unfunded account and not a bad request. The condition is
// recoverable from the provider side (raise/rotate the key or route new turns to
// the fallback provider), so it is retryable with a long back-off and must never
// be classified as an internal or model error (ci#1288).
func isProviderKeyLimitError(err error) bool {
	code, body, _, ok := providerErrorInfo(err)
	if !ok || code != http.StatusForbidden {
		return false
	}
	lower := strings.ToLower(body)
	for _, marker := range providerKeyLimitMarkers {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}

// providerErrorInfo extracts the provider HTTP status, response body and the
// number of attempts that were made from a provider request error.
func providerErrorInfo(err error) (code int, body string, attempts int, ok bool) {
	if err == nil {
		return 0, "", 0, false
	}
	var pre *ProviderRequestError
	if errors.As(err, &pre) {
		return pre.StatusCode, pre.Body, pre.Attempts, true
	}
	// Legacy string form (tests and older error paths).
	const legacyPrefix = "non-200 response: "
	s := err.Error()
	if !strings.HasPrefix(s, legacyPrefix) {
		return 0, "", 0, false
	}
	rest := strings.TrimPrefix(s, legacyPrefix)
	codePart := rest
	if idx := strings.IndexByte(rest, ' '); idx >= 0 {
		codePart = rest[:idx]
		rest = rest[idx+1:]
	} else {
		rest = ""
	}
	parsedCode, convErr := strconv.Atoi(codePart)
	if convErr != nil {
		return 0, "", 0, false
	}
	return parsedCode, rest, 1, true
}

// retryableProviderStatuses lists the HTTP status codes that are worth
// retrying: transient provider-side problems (rate limits, overload, gateway
// hiccups) and request timeouts.
func isRetryableProviderStatus(code int) bool {
	switch code {
	case http.StatusRequestTimeout,
		// ci#747 RC3: a key-limit / out-of-credit provider response (402) is
		// how the provider signalled the outage that parked the agents. It is
		// recovered automatically once the account is topped up again, so it
		// takes the same bounded retry/backoff as 429 and 5xx instead of
		// dead-ending the turn.
		http.StatusPaymentRequired,
		http.StatusTooManyRequests,
		http.StatusInternalServerError,
		http.StatusBadGateway,
		http.StatusServiceUnavailable,
		http.StatusGatewayTimeout:
		return true
	}
	return false
}

// transientNetworkErrorMarkers are connection-level failures that are worth
// one more attempt (the provider host was momentarily unreachable).
var transientNetworkErrorMarkers = []string{
	"connection reset by peer",
	"broken pipe",
	"unexpected eof",
	"connection aborted",
	"tls handshake timeout",
	"connection timed out",
	"server closed idle connection",
	"proxyconnect tcp",
}

// providerSaturationErrorType is the *ProviderSaturationError admitted by
// isRetryableProviderRequestError. It is a back-pressure decision that is not a
// provider fault: the effective per-key slot cap (ci#620/ci#602) was exhausted
// and no slot freed up within the queue timeout, so the request was not even
// sent to the provider. Saturation must therefore never be absorbed by the
// provider retry loop and must never be surfaced as a provider HTTP status;
// it retries as a distinct, immediately-flagged back-pressure condition so the
// chat/pipeline can lower concurrency instead of assuming an outage.
var providerSaturationErrorType = (*ProviderSaturationError)(nil)

// isPreStreamProviderFailure reports whether err was produced while the
// provider request was being established (HTTP status check or connect), i.e.
// before any response content was streamed. Only such failures may be
// retried: a mid-stream drop must never be retried, because the already
// streamed partial output would be duplicated.
func isPreStreamProviderFailure(err error) bool {
	if err == nil {
		return false
	}
	msg := err.Error()
	if strings.Contains(msg, "non-200 response: ") {
		return true
	}
	return strings.Contains(msg, "request failed: ")
}

// isRetryableProviderRequestError reports whether the failed request should
// be attempted again. Non-transient provider errors (bad request, auth
// failures, provider configuration problems) are never retried.
func isRetryableProviderRequestError(err error) bool {
	if err == nil {
		return false
	}
	code, _, _, isProviderStatus := providerErrorInfo(err)
	if isProviderStatus {
		if isProviderKeyLimitError(err) {
			// ci#1288: a per-key spend limit is a global provider-capacity
			// condition with a slow recovery (raise/rotate the key), so it keeps
			// the turn retryable instead of dead-ending it on the first 403.
			return true
		}
		return isRetryableProviderStatus(code)
	}
	// ci#909: provider admission saturation is retryable back-pressure, not a
	// provider fault. It means "the per-key cap is exhausted, no slot freed up
	// within the queue timeout, the request never reached the provider"; the
	// ask is to lower concurrent agents, and a retry with backoff is harmless
	// (and honest) when nothing else can make progress. Keeping it out of the
	// non-200 status set means it is never mistaken for a provider HTTP error.
	if errors.As(err, &providerSaturationErrorType) {
		return true
	}
	msgLower := strings.ToLower(err.Error())
	if !strings.Contains(msgLower, "request failed: ") {
		return false
	}
	for _, marker := range transientNetworkErrorMarkers {
		if strings.Contains(msgLower, marker) {
			return true
		}
	}
	return false
}

// providerKeyLimitBackoffFloor is the minimum back-off applied to a provider
// key that is out of budget (ci#1288). A per-key spend limit does not clear on
// its own: it only goes away once an operator raises or rotates the key, so the
// retry has to wait on that scale instead of burning the remaining attempts
// within a few seconds.
const providerKeyLimitBackoffFloor = 60 * time.Second

// providerRetryBackoffDelay computes the exponential back-off delay before
// retry attempt+1. attempt is 1-based (the delay after the first failure).
func providerRetryBackoffDelay(attempt int, base, max time.Duration) time.Duration {
	if attempt < 1 {
		attempt = 1
	}
	if base <= 0 {
		base = 2 * time.Second
	}
	if attempt > 20 {
		attempt = 1
	}
	delay := base * time.Duration(1<<(attempt-1))
	if max > 0 && delay > max {
		delay = max
	}
	return delay
}

// effectiveProviderRetryAttempts clamps the chat-configured attempt count.
func effectiveProviderRetryAttempts(opts ProviderRetryOptions) int {
	if !opts.Enabled || opts.MaxAttempts < 2 {
		return 1
	}
	attempts := opts.MaxAttempts
	if attempts > maxProviderRetryAttempts {
		attempts = maxProviderRetryAttempts
	}
	return attempts
}

// extractProviderErrorDetail parses a provider error response body and
// returns the most descriptive (provider, message) pair available. OpenAI
// compatible APIs put the message in error.message; OpenRouter nests the
// upstream provider name and raw error under metadata.
func extractProviderErrorDetail(code int, body string) (string, string) {
	summary := fmt.Sprintf("HTTP %d", code)
	if strings.TrimSpace(body) == "" {
		return summary, ""
	}
	trimmed := strings.TrimSpace(body)
	var payload struct {
		Error    json.RawMessage `json:"error"`
		Message  string          `json:"message"`
		Metadata struct {
			ProviderName string `json:"provider_name"`
			Raw          string `json:"raw"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		// Not JSON: show a truncated version of the raw body. The cut stops on a
		// UTF-8 rune boundary (ci#680): providers echo request content in error
		// bodies, so a mid-rune cut would surface invalid UTF-8 to the user.
		if len(trimmed) > 300 {
			trimmed = headOfString(trimmed, 300) + "…"
		}
		return summary, trimmed
	}

	providerMessage := payload.Message
	providerName := payload.Metadata.ProviderName
	if len(payload.Error) > 0 {
		var errObj struct {
			Message  string      `json:"message"`
			Code     interface{} `json:"code"`
			Metadata struct {
				ProviderName string `json:"provider_name"`
				Raw          string `json:"raw"`
			} `json:"metadata"`
		}
		if json.Unmarshal(payload.Error, &errObj) == nil && strings.TrimSpace(errObj.Message) != "" {
			providerMessage = strings.TrimSpace(errObj.Message)
			if errObj.Metadata.ProviderName != "" {
				providerName = errObj.Metadata.ProviderName
			}
		} else {
			// error was a plain string (older APIs)
			var errStr string
			if json.Unmarshal(payload.Error, &errStr) == nil && strings.TrimSpace(errStr) != "" {
				providerMessage = strings.TrimSpace(errStr)
			}
		}
	}
	if len(providerMessage) > 300 {
		// headOfString: same rune-boundary rule as above - provider messages
		// quote the request content.
		providerMessage = headOfString(providerMessage, 300) + "…"
	}
	if providerMessage != "" {
		summary = fmt.Sprintf("%s (%s)", summary, providerMessage)
	}
	return summary, providerName
}

// describeProviderFailure turns a provider failure into a short human
// readable summary (used by widget messages) and reports the attempts used.
func describeProviderFailure(err error) (string, int) {
	if err == nil {
		return "", 0
	}
	code, body, attempts, ok := providerErrorInfo(err)
	if !ok || attempts < 1 {
		attempts = 1
	}
	if code == 0 {
		return "", attempts
	}
	summary, _ := extractProviderErrorDetail(code, body)
	return summary, attempts
}

// Failure reason values recorded in message metadata ("failure_reason") and
// reused to pick user-facing guidance. They distinguish a genuine provider-side
// failure (or a recognised transient network problem) from an unclassified
// internal error, so the chat never speculates about credits or outages.
const (
	FailureReasonContextWindow = "context_window_exceeded"
	FailureReasonProviderError = "provider_error"
	// FailureReasonProviderBudgetExhausted marks a turn the provider refused
	// because the deployment's own API key ran out of budget (a per-key spend
	// limit: OpenRouter answers HTTP 403 with the error code `key_limit`,
	// ci#1288). It is a provider-account capacity stop, not a model or code
	// error: the work done so far is kept, the turn is retried with a long
	// back-off and the operator is notified (raise/rotate the key or route new
	// turns to the documented fallback provider).
	FailureReasonProviderBudgetExhausted = "provider_budget_exhausted"
	// FailureReasonProviderBackpressure marks a turn stopped because the
	// provider admission slot cap was exhausted and no slot freed up within
	// the queue timeout (ci#909): the request never reached the provider, so
	// this must never be reported as a provider fault (no credit/outage
	// speculation) and never be absorbed into a provider-HTTP retry loop. The
	// guidance is to lower concurrent agents (or raise the cap), and the chat
	// keeps the work done so far.
	FailureReasonProviderBackpressure = "provider_backpressure"
	FailureReasonTransientNetwork     = "transient_network_error"
	FailureReasonTimeout              = "turn_timeout"
	FailureReasonInternal             = "internal_error"
	// FailureReasonToolCallBudget marks a turn stopped because this chat's
	// tool-call budget was exhausted (ci#1160). A reached cap is a capacity
	// stop, not a fault: the server ended the turn exactly as designed, so it
	// must never be classified or rendered as an internal error, and its
	// guidance tells the user the work done so far is kept and how to continue.
	FailureReasonToolCallBudget = "tool_call_budget_exhausted"
	// FailureReasonLeakedCompaction marks a turn whose assistant output was only
	// a leaked context-compaction transcript (ci#562): the model volunteered its
	// own bookkeeping instead of an answer, twice in a row, so the turn is
	// stopped with guidance instead of being persisted with no text.
	FailureReasonLeakedCompaction = "leaked_compaction_transcript"
	// FailureReasonRepetitionLoop marks a round whose stream collapsed into an
	// unbounded repetition loop and was cut off early (ci#670). It is recorded
	// on the provider request for metrics; the turn itself finishes normally
	// with a short answer carrying the "stopped: repeated output detected" note.
	FailureReasonRepetitionLoop = "repetition_loop"
)

// GenerationFailureClassification is the outcome of classifying a failed
// generation. ProviderSummary and ProviderAttempts are only meaningful for
// FailureReasonProviderError.
type GenerationFailureClassification struct {
	Reason           string
	ProviderSummary  string
	ProviderAttempts int
}

// IsCapacityStopReason reports whether a failure reason denotes a capacity stop:
// a turn the server ended on purpose because a limit it enforces was reached,
// rather than a fault. Tool-call budget exhaustion (ci#1160) and provider
// admission backpressure (ci#909) both qualify: in either case the server
// stopped the turn exactly as designed, so the message must not carry the
// "error" flag that makes the chat and the ci#622 agent self-check report an
// internal error for a healthy stop.
//
// It delegates to failureReasonExemptFromErrorFlag so there is exactly ONE
// definition of the exemption: the r104 consolidation folded ci#1160's
// self-check predicate and ci#1179's metadata predicate together after both
// branches introduced their own copy of the same two-reason switch.
func IsCapacityStopReason(reason string) bool {
	return failureReasonExemptFromErrorFlag(reason)
}

// ClassifyGenerationFailure maps a generation error onto a stable failure
// reason. Only errors that are genuinely provider-side (a provider HTTP
// response) or a recognised transient network problem may later be described as
// a provider issue; everything else is reported as internal so the user is not
// told credits/outage are the cause.
func ClassifyGenerationFailure(err error) GenerationFailureClassification {
	if err == nil {
		return GenerationFailureClassification{Reason: FailureReasonInternal}
	}
	// A turn deadline (the bot reply task's asynq timeout) is not a provider
	// fault and not a user stop: report it as its own reason so the chat never
	// shows a bogus "I paused this response" for a turn that simply ran out of
	// time (ci#642). The context.Canceled case is handled by the caller as a
	// genuine stop, so it is deliberately not classified here.
	if errors.Is(err, context.DeadlineExceeded) {
		return GenerationFailureClassification{Reason: FailureReasonTimeout}
	}
	if isContextWindowExceededError(err) {
		return GenerationFailureClassification{Reason: FailureReasonContextWindow}
	}
	// A turn whose assistant output was only a leaked context-compaction
	// transcript has its own reason: it is neither a provider fault nor an
	// internal error, and the guidance tells the user the work done so far is
	// kept and how to continue (ci#562).
	if errors.Is(err, errLeakedCompactionTranscript) {
		return GenerationFailureClassification{Reason: FailureReasonLeakedCompaction}
	}
	if errors.As(err, &providerSaturationErrorType) {
		// ci#909: provider admission saturation (the per-key slot cap was
		// exhausted and no slot freed up within the queue timeout) is
		// back-pressure, not a provider fault: the request never reached the
		// provider, so reporting it as a provider error would blame credits or
		// an outage that never happened. Its own reason lets the chat tell the
		// user to lower concurrency instead and keeps ProviderAttempts honest
		// (no attempts were made against the provider).
		return GenerationFailureClassification{Reason: FailureReasonProviderBackpressure}
	}
	if isProviderKeyLimitError(err) {
		// ci#1288: the deployment key hit its spend limit (OpenRouter 403
		// `key_limit`). Every turn of the deployment fails identically until the
		// budget is restored, so this is a provider-account capacity stop with
		// its own failure class, never a model or code error.
		summary, attempts := describeProviderFailure(err)
		if attempts < 1 {
			attempts = 1
		}
		return GenerationFailureClassification{
			Reason:           FailureReasonProviderBudgetExhausted,
			ProviderSummary:  summary,
			ProviderAttempts: attempts,
		}
	}
	if isRetryableBackpressureError(err) {
		summary, attempts := describeProviderFailure(err)
		return GenerationFailureClassification{
			Reason:           FailureReasonProviderBackpressure,
			ProviderSummary:  summary,
			ProviderAttempts: attempts,
		}
	}
	summary, attempts := describeProviderFailure(err)
	if attempts < 1 {
		attempts = 1
	}
	if summary != "" {
		return GenerationFailureClassification{
			Reason:           FailureReasonProviderError,
			ProviderSummary:  summary,
			ProviderAttempts: attempts,
		}
	}
	if isTransientNetworkError(err) {
		return GenerationFailureClassification{
			Reason:           FailureReasonTransientNetwork,
			ProviderAttempts: attempts,
		}
	}
	// A turn stopped by this chat's tool-call budget is a capacity stop, not an
	// internal fault (ci#1160): the cap is enforced by the server exactly as
	// designed, so classifying it as internal_error made a healthy stop look
	// like a defect. Its own reason lets the chat show the cap guidance and
	// keeps error reporting honest.
	var capErr *toolCallCapError
	if errors.As(err, &capErr) {
		return GenerationFailureClassification{Reason: FailureReasonToolCallBudget}
	}
	return GenerationFailureClassification{Reason: FailureReasonInternal, ProviderAttempts: attempts}
}

// isTransientNetworkError reports whether err matches a connection-level
// failure that is recognised as transient (worth explaining as a connectivity
// problem rather than an internal fault).
func isTransientNetworkError(err error) bool {
	if err == nil {
		return false
	}
	msgLower := strings.ToLower(err.Error())
	for _, marker := range transientNetworkErrorMarkers {
		if strings.Contains(msgLower, marker) {
			return true
		}
	}
	return false
}

// TruncateFailureDetail trims a raw error string for safe inclusion in a
// user-facing message.
func TruncateFailureDetail(detail string) string {
	detail = strings.TrimSpace(detail)
	if len(detail) > 300 {
		// headOfString keeps the cut on a UTF-8 rune boundary: provider errors
		// echo request content (which is where a large tool dump ends up), and
		// a torn rune would put invalid UTF-8 into the user-facing message
		// instead of trimming it (ci#680).
		detail = headOfString(detail, 300) + "…"
	}
	return detail
}

// providerRetryOptionsFromConfig reads the optional provider retry flags from
// a chat config map. All flags are optional. provider_retry defaults to true so
// every interaction gets at least one retry after a transient pre-stream
// provider failure; a chat opts out explicitly with provider_retry: false.
//
//	provider_retry:            bool,   default true
//	provider_retry_max:        int     (total attempts, default 3)
//	provider_retry_backoff_ms: int     (base back-off delay, default 2000)
//	provider_retry_backoff_max_ms: int (back-off cap, default 30000)
func providerRetryOptionsFromConfig(configMap map[string]interface{}) ProviderRetryOptions {
	enabled := mapGetOrDefault[bool](configMap, "provider_retry", true)
	if !enabled {
		return ProviderRetryOptions{Enabled: false, MaxAttempts: 1}
	}
	maxAttempts := int(mapInt64OrDefault(configMap, "provider_retry_max", 3))
	baseBackoff := time.Duration(mapInt64OrDefault(configMap, "provider_retry_backoff_ms", 2000)) * time.Millisecond
	maxBackoff := time.Duration(mapInt64OrDefault(configMap, "provider_retry_backoff_max_ms", 30000)) * time.Millisecond
	return ProviderRetryOptions{
		Enabled:     true,
		MaxAttempts: maxAttempts,
		BaseBackoff: baseBackoff,
		MaxBackoff:  maxBackoff,
	}
}

// makeProviderRetryReporter builds the callback that posts a provider-retry
// widget message (data_type "event") to the chat after every failed provider
// attempt that will be retried. The retry_at timestamp lets clients render a
// live back-off countdown.
func (aih *AIHandlerImpl) makeProviderRetryReporter(chatUUID string) func(attempt int, maxAttempts int, retryErr error, retryAt time.Time) {
	return func(attempt int, maxAttempts int, retryErr error, retryAt time.Time) {
		detail := ""
		if summary, _ := describeProviderFailure(retryErr); summary != "" {
			detail = summary
		} else if retryErr != nil {
			detail = retryErr.Error()
		}
		meta := map[string]interface{}{
			"finished":   true,
			"event_type": "provider_retry",
			"provider_retry": map[string]interface{}{
				"attempt":      attempt,
				"max_attempts": maxAttempts,
				"status":       "retry_scheduled",
				"error_detail": detail,
				"retry_at":     retryAt.UTC().Format(time.RFC3339),
			},
		}
		dataType := "event"
		aih.botContext.Client.SendChatMessage(chatUUID, client.SendMessage{
			DataType: &dataType,
			MetaData: &meta,
		})
	}
}
