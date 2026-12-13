package msgmate

import (
	"encoding/json"
	"strings"
)

// Usage envelope capture (ci#1358).
//
// `messages.meta_data.token_usage` used to record only prompt/completion/
// total/cached tokens, which is a partial view of what a provider bills for a
// bot turn: reasoning tokens, the model/provider that actually served the
// request (including a fallback provider) and the *composition* of the request
// that produced the prompt tokens were not captured. Without the composition we
// cannot say where a coder turn's tokens actually go, which is exactly the
// number the token-efficiency work (umbrella ci#1357) needs.
//
// This file owns the complete envelope:
//
//  1. `UsageEnvelope` - the provider usage of one reply turn (prompt,
//     completion, total, cached, reasoning tokens) plus the model/provider that
//     served it;
//  2. `TurnContextWeights` - the request composition of that same turn (bytes of
//     the system prompt, the tool schema, the transcript sent and the
//     tool-result payloads inside it);
//  3. `ParseProviderUsage` - tolerant decoding of the provider payload, with and
//     without `prompt_tokens_details` (cache) and `completion_tokens_details`
//     (reasoning) fields, so a provider that reports neither still yields a
//     usable envelope;
//  4. `ApplyTo` - an additive merge into the existing `token_usage` map, so no
//     existing consumer of `token_usage.prompt_tokens` etc. changes behaviour.

// Field names of the envelope inside `messages.meta_data.token_usage`. They are
// additive keys next to the prompt/completion/total/cached entries the earlier
// instrumentation (ci#910) already wrote.
const (
	UsageKeyReasoningTokens  = "reasoning_tokens"
	UsageKeyModel            = "model"
	UsageKeyProvider         = "provider"
	UsageKeyFallbackProvider = "fallback_provider"
	UsageKeyToolCalls        = "tool_calls"
	UsageKeyContext          = "context"
)

// TurnContextWeights is the request composition of one bot turn: the character
// weights of the four parts a prompt is built from. Token counts are estimated
// downstream (`EstimateTokensForChars`), because only the provider knows the
// exact tokenisation and it reports it only in aggregate.
type TurnContextWeights struct {
	SystemPromptBytes int `json:"system_prompt_bytes"`
	ToolSchemaBytes   int `json:"tool_schema_bytes"`
	TranscriptBytes   int `json:"transcript_bytes"`
	ToolResultBytes   int `json:"tool_result_bytes"`
	MessageCount      int `json:"message_count"`
	ToolCount         int `json:"tool_count"`
}

// TotalBytes is the whole measured request weight.
func (w TurnContextWeights) TotalBytes() int {
	return w.SystemPromptBytes + w.ToolSchemaBytes + w.TranscriptBytes
}

// Metadata renders the weights as JSON-friendly state.
func (w TurnContextWeights) Metadata() map[string]interface{} {
	return map[string]interface{}{
		"system_prompt_bytes": w.SystemPromptBytes,
		"tool_schema_bytes":   w.ToolSchemaBytes,
		"transcript_bytes":    w.TranscriptBytes,
		"tool_result_bytes":   w.ToolResultBytes,
		"message_count":       w.MessageCount,
		"tool_count":          w.ToolCount,
		"total_bytes":         w.TotalBytes(),
	}
}

// IsZero reports whether nothing was measured.
func (w TurnContextWeights) IsZero() bool {
	return w.SystemPromptBytes == 0 && w.ToolSchemaBytes == 0 &&
		w.TranscriptBytes == 0 && w.ToolResultBytes == 0 &&
		w.MessageCount == 0 && w.ToolCount == 0
}

// UsageEnvelope is the complete usage accounting of one bot reply turn.
type UsageEnvelope struct {
	PromptTokens     int
	CompletionTokens int
	TotalTokens      int
	CachedTokens     int
	ReasoningTokens  int
	// Model and Provider name what actually served the turn; FallbackProvider
	// is set only when a provider fallback happened.
	Model            string
	Provider         string
	FallbackProvider string
	// ToolCalls is the number of tool calls the turn executed, so the report
	// can print tool calls per turn.
	ToolCalls int
	Context   TurnContextWeights
}

// CacheHitRatio is cached/prompt in [0,1], 0 when the prompt is empty or the
// provider reports no caching.
func (e UsageEnvelope) CacheHitRatio() float64 {
	if e.PromptTokens <= 0 {
		return 0
	}
	ratio := float64(e.CachedTokens) / float64(e.PromptTokens)
	if ratio < 0 {
		return 0
	}
	if ratio > 1 {
		return 1
	}
	return ratio
}

// EffectiveProvider is the provider that served the turn: the fallback provider
// when one was used, the primary one otherwise.
func (e UsageEnvelope) EffectiveProvider() string {
	if strings.TrimSpace(e.FallbackProvider) != "" {
		return e.FallbackProvider
	}
	return e.Provider
}

// Metadata renders the envelope as `token_usage` entries. Keys the previous
// instrumentation already wrote keep their meaning; everything else is new and
// additive.
func (e UsageEnvelope) Metadata() map[string]interface{} {
	out := map[string]interface{}{
		"prompt_tokens":     e.PromptTokens,
		"completion_tokens": e.CompletionTokens,
		"total_tokens":      e.effectiveTotal(),
		"prompt_tokens_details": map[string]interface{}{
			"cached_tokens": e.CachedTokens,
		},
	}
	if e.ReasoningTokens > 0 {
		out[UsageKeyReasoningTokens] = e.ReasoningTokens
	}
	if model := strings.TrimSpace(e.Model); model != "" {
		out[UsageKeyModel] = model
	}
	if provider := strings.TrimSpace(e.Provider); provider != "" {
		out[UsageKeyProvider] = provider
	}
	if fallback := strings.TrimSpace(e.FallbackProvider); fallback != "" {
		out[UsageKeyFallbackProvider] = fallback
	}
	if e.ToolCalls > 0 {
		out[UsageKeyToolCalls] = e.ToolCalls
	}
	if !e.Context.IsZero() {
		out[UsageKeyContext] = e.Context.Metadata()
	}
	return out
}

// effectiveTotal falls back to prompt+completion when the provider omits the
// total, so the aggregate never under-reports.
func (e UsageEnvelope) effectiveTotal() int {
	if e.TotalTokens > 0 {
		return e.TotalTokens
	}
	return e.PromptTokens + e.CompletionTokens
}

// ApplyTo merges the envelope into an existing `token_usage` map without
// dropping or overriding what is already there: the legacy keys are only filled
// in when they are absent, so existing consumers see identical values.
func (e UsageEnvelope) ApplyTo(tokenUsage map[string]interface{}) {
	if tokenUsage == nil {
		return
	}
	for key, value := range e.Metadata() {
		if key == "prompt_tokens" || key == "completion_tokens" || key == "total_tokens" || key == "prompt_tokens_details" {
			if existing, ok := tokenUsage[key]; ok && !isZeroUsageValue(existing) {
				continue
			}
		}
		tokenUsage[key] = value
	}
}

// isZeroUsageValue reports whether a legacy token_usage entry carries no data,
// so the envelope may fill it in.
func isZeroUsageValue(value interface{}) bool {
	switch typed := value.(type) {
	case nil:
		return true
	case int:
		return typed == 0
	case int64:
		return typed == 0
	case float64:
		return typed == 0
	case map[string]interface{}:
		for _, inner := range typed {
			if !isZeroUsageValue(inner) {
				return false
			}
		}
		return true
	}
	return false
}

// NewUsageEnvelope assembles the envelope of a turn from the provider usage the
// streaming reader already decoded plus the routing/context facts of the turn.
func NewUsageEnvelope(usage TokenUsage, model, provider, fallbackProvider string, contextWeights TurnContextWeights, toolCalls int) UsageEnvelope {
	envelope := UsageEnvelope{
		PromptTokens:     usage.PromptTokens,
		CompletionTokens: usage.CompletionTokens,
		TotalTokens:      usage.TotalTokens,
		CachedTokens:     usage.PromptTokensDetails.CachedTokens,
		ReasoningTokens:  usage.ResolvedReasoningTokens(),
		Model:            strings.TrimSpace(model),
		Provider:         strings.TrimSpace(provider),
		FallbackProvider: strings.TrimSpace(fallbackProvider),
		ToolCalls:        toolCalls,
		Context:          contextWeights,
	}
	if envelope.TotalTokens == 0 {
		envelope.TotalTokens = envelope.PromptTokens + envelope.CompletionTokens
	}
	return envelope
}

// providerUsagePayload mirrors the OpenAI-compatible usage object, including the
// detail objects a cache-aware (prompt_tokens_details) or reasoning (completion_
// tokens_details) provider returns. Every detail field is optional.
type providerUsagePayload struct {
	PromptTokens            int                      `json:"prompt_tokens"`
	CompletionTokens        int                      `json:"completion_tokens"`
	TotalTokens             int                      `json:"total_tokens"`
	ReasoningTokens         int                      `json:"reasoning_tokens"`
	PromptTokensDetails     *providerPromptDetails   `json:"prompt_tokens_details"`
	CompletionTokensDetails *providerCompletionSplit `json:"completion_tokens_details"`
	// Model/Provider are present on some gateway responses (OpenRouter echoes
	// the serving model), so they are picked up when available.
	Model    string                `json:"model"`
	Provider string                `json:"provider"`
	Usage    *providerUsagePayload `json:"usage"`
}

// providerPromptDetails is the prompt-cache split.
type providerPromptDetails struct {
	CachedTokens int `json:"cached_tokens"`
}

// providerCompletionSplit is the reasoning split of the completion tokens.
type providerCompletionSplit struct {
	ReasoningTokens int `json:"reasoning_tokens"`
}

// ParseProviderUsage decodes a provider usage payload into an envelope. It
// accepts the bare usage object, a chunk that nests it under `usage`, and
// payloads that omit the cache or reasoning details entirely. Missing totals are
// derived from prompt+completion; nothing else is invented.
func ParseProviderUsage(raw []byte) (UsageEnvelope, error) {
	envelope := UsageEnvelope{}
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" || trimmed == "null" {
		return envelope, nil
	}
	var payload providerUsagePayload
	if err := json.Unmarshal([]byte(trimmed), &payload); err != nil {
		return envelope, err
	}
	// A chat-completion chunk nests the usage object; prefer the inner one so
	// both shapes decode identically.
	if payload.Usage != nil {
		payload = mergeUsagePayloads(payload, *payload.Usage)
	}
	envelope.PromptTokens = payload.PromptTokens
	envelope.CompletionTokens = payload.CompletionTokens
	envelope.TotalTokens = payload.TotalTokens
	if payload.PromptTokensDetails != nil {
		envelope.CachedTokens = payload.PromptTokensDetails.CachedTokens
	}
	if payload.CompletionTokensDetails != nil {
		envelope.ReasoningTokens = payload.CompletionTokensDetails.ReasoningTokens
	}
	if envelope.ReasoningTokens == 0 {
		envelope.ReasoningTokens = payload.ReasoningTokens
	}
	if envelope.TotalTokens == 0 {
		envelope.TotalTokens = envelope.PromptTokens + envelope.CompletionTokens
	}
	envelope.Model = strings.TrimSpace(payload.Model)
	envelope.Provider = strings.TrimSpace(payload.Provider)
	return envelope, nil
}

// mergeUsagePayloads keeps the outer model/provider metadata of a chunk while
// taking the token accounting from the nested usage object.
func mergeUsagePayloads(outer, inner providerUsagePayload) providerUsagePayload {
	merged := inner
	if merged.Model == "" {
		merged.Model = outer.Model
	}
	if merged.Provider == "" {
		merged.Provider = outer.Provider
	}
	merged.Usage = nil
	return merged
}

// MeasureTurnContext measures the request composition of one outgoing turn:
// the system prompt, the tool schema, the full transcript and the subset of it
// that are tool-result payloads. All weights are characters of the serialised
// form, matching the character budget the context guard (ci#680) enforces.
func MeasureTurnContext(systemPrompt string, tools interface{}, messages []map[string]interface{}) TurnContextWeights {
	weights := TurnContextWeights{
		SystemPromptBytes: len(systemPrompt),
		MessageCount:      len(messages),
	}
	if tools != nil {
		if encoded, err := json.Marshal(tools); err == nil {
			weights.ToolSchemaBytes = len(encoded)
		}
		if declared, ok := tools.([]map[string]interface{}); ok {
			weights.ToolCount = len(declared)
		}
	}
	for _, message := range messages {
		encoded, err := json.Marshal(message)
		if err != nil {
			continue
		}
		weights.TranscriptBytes += len(encoded)
		if role, ok := message["role"].(string); ok && role == "tool" {
			weights.ToolResultBytes += toolResultPayloadBytes(message)
		}
	}
	return weights
}

// toolResultPayloadBytes is the payload size of one tool-result message: its
// content plus any status/metadata it carries, which is what the model actually
// has to read.
func toolResultPayloadBytes(message map[string]interface{}) int {
	if content, ok := message["content"]; ok {
		switch typed := content.(type) {
		case string:
			return len(typed)
		default:
			if encoded, err := json.Marshal(typed); err == nil {
				return len(encoded)
			}
		}
	}
	encoded, err := json.Marshal(message)
	if err != nil {
		return 0
	}
	return len(encoded)
}
