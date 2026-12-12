// Package streamstate owns the live streaming state of an in-flight bot answer
// (ci#1282).
//
// Before ci#1282 every second of streaming rewrote the whole streaming_messages
// row: the accumulated text (up to MBs), the full reasoning JSONB array and the
// full tool_calls JSONB array. Each write re-wrote TOAST-chunked values and
// generated WAL for data the client already had, which made live streaming the
// dominant write load of the chat database.
//
// This package provides the two pieces that replace it:
//
//   - HotCache: the live text/reasoning/tool-call buffer in Redis
//     (key `stream:<session_id>`), written incrementally (the text is APPENDed,
//     only new bytes travel) with a TTL equal to the stream max.
//   - The delta wire format (`stream_deltas` rows, database.StreamDelta), which
//     lets a reconnecting client fetch only what it missed via
//     `GET /messages/streaming?after_seq=N`.
//
// Postgres keeps a compact checkpoint of the same state (see
// api/msgmate/streaming_persistence.go), so a Redis loss still hydrates a
// reload from the last checkpoint; the maximum loss window is the snapshot
// interval.
package streamstate

import (
	"context"
	"encoding/json"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"backend/database"
	"backend/logging"

	"github.com/redis/go-redis/v9"
)

const (
	// BackendEnv selects where the live state lives:
	//
	//	redis    - Redis hot cache + Postgres checkpoints/deltas (default)
	//	postgres - legacy behaviour: full streaming_messages row rewrite once
	//	           per second (rollback switch / dual-write off)
	BackendEnv = "OCI_STREAMING_STATE_BACKEND"

	// BackendRedis keeps the live state in Redis (hot) and Postgres (checkpoint).
	BackendRedis = "redis"
	// BackendPostgres keeps the live state only in the streaming_messages row.
	BackendPostgres = "postgres"

	// TTLEnv overrides how long the Redis hot cache of one stream is kept. It
	// defaults to DefaultTTL, which is well beyond any single agent turn: the
	// cache is a *hot* copy, the durable one is the Postgres checkpoint.
	TTLEnv = "OCI_STREAMING_STATE_TTL"

	// DefaultTTL is the hot-cache lifetime of one stream.
	DefaultTTL = 15 * time.Minute

	// DefaultMaxTextBytes bounds the live text kept in Redis. A turn that grows
	// past it stops appending (the Postgres checkpoint still carries the full
	// text), so a runaway answer cannot fill the Redis instance.
	DefaultMaxTextBytes = 8 << 20

	// textTailBytes is how much of the text tail the hot-cache hash keeps. The
	// full text lives in the `stream:<session>:text` string; the tail is what a
	// cheap live preview/diagnostics read needs without fetching the whole value.
	textTailBytes = 4096

	keyPrefix = "stream:"
	keySuffix = ":text"

	// hash fields of `stream:<session_id>`
	fieldChatID     = "chat_id"
	fieldSender     = "sender_uuid"
	fieldSeq        = "seq"
	fieldTextLen    = "text_len"
	fieldTextTail   = "text_tail"
	fieldReasoning  = "reasoning_segments"
	fieldToolCalls  = "tool_calls"
	fieldUpdatedAt  = "updated_at"
	fieldTruncated  = "text_truncated"
	textTruncatedOn = "1"
)

// LiveState is the hot, authoritative live state of one stream.
type LiveState struct {
	SessionID  string
	ChatID     string
	SenderUUID string
	Seq        int64
	Text       string
	Reasoning  []string
	ToolCalls  []json.RawMessage
	UpdatedAt  time.Time
	// Truncated is true when the live text hit DefaultMaxTextBytes and the tail
	// beyond it was dropped; the Postgres checkpoint still has everything.
	Truncated bool
}

// Progress is one incremental write of the live state into the hot cache.
//
// TextAppend carries only the bytes that arrived since the previous write, so a
// streaming turn never re-sends its whole accumulated text. Callers that detect
// a non-append rewrite (the model re-emitted / the accumulator reset) set Reset
// and pass FullText instead.
type Progress struct {
	SessionID  string
	ChatID     string
	SenderUUID string
	Seq        int64
	// FullText is the complete accumulated text at Seq. It is used for the
	// text_len/text_tail hash fields (and as the value when Reset is set).
	FullText string
	// TextAppend is appended to the stored live text when Reset is false.
	TextAppend string
	// Reset replaces the stored live text with FullText.
	Reset bool
	// Reasoning and ToolCalls are the *full* arrays; nil skips the field so an
	// unchanged array is not re-sent every tick.
	Reasoning []string
	ToolCalls []json.RawMessage
	UpdatedAt time.Time
}

// HotCache is the Redis-backed live-state store. A nil *HotCache is valid and
// every method is a no-op on it, so callers never need to nil-check.
type HotCache struct {
	client       *redis.Client
	ttl          time.Duration
	maxTextBytes int

	mu        sync.Mutex
	truncated map[string]bool
}

var (
	hotMu  sync.RWMutex
	global *HotCache
)

// SetHotCache installs the process-wide hot cache. Passing nil disables it and
// makes the writer fall back to full-row persistence.
func SetHotCache(client *redis.Client) {
	hotMu.Lock()
	defer hotMu.Unlock()
	if client == nil {
		global = nil
		return
	}
	global = &HotCache{
		client:       client,
		ttl:          TTL(),
		maxTextBytes: DefaultMaxTextBytes,
		truncated:    map[string]bool{},
	}
}

// GetHotCache returns the installed hot cache, or nil when Redis is unavailable.
func GetHotCache() *HotCache {
	hotMu.RLock()
	defer hotMu.RUnlock()
	return global
}

// TTL resolves the hot-cache TTL (OCI_STREAMING_STATE_TTL, a Go duration or
// "off"/"never" to keep the Redis default).
func TTL() time.Duration {
	raw := strings.TrimSpace(os.Getenv(TTLEnv))
	if raw == "" {
		return DefaultTTL
	}
	switch strings.ToLower(raw) {
	case "off", "never", "disabled", "0":
		return 0
	}
	parsed, err := time.ParseDuration(raw)
	if err != nil || parsed <= 0 {
		logging.Errorf("streamstate: ignoring invalid %s=%q, using %s", TTLEnv, raw, DefaultTTL)
		return DefaultTTL
	}
	return parsed
}

// Backend resolves the configured live-state backend. An unknown value falls
// back to redis (the target state) and logs once; "postgres" keeps the legacy
// per-second row rewrite.
func Backend() string {
	raw := strings.ToLower(strings.TrimSpace(os.Getenv(BackendEnv)))
	switch raw {
	case "", BackendRedis:
		return BackendRedis
	case BackendPostgres:
		return BackendPostgres
	default:
		logging.Errorf("streamstate: ignoring invalid %s=%q, expected %s|%s", BackendEnv, raw, BackendRedis, BackendPostgres)
		return BackendRedis
	}
}

// HasHotCache reports whether the redis backend is actually usable right now:
// configured for redis *and* a Redis client is installed. The writer degrades to
// full-row persistence when it is false, so a Redis outage never loses state.
func HasHotCache() bool {
	return Backend() == BackendRedis && GetHotCache() != nil
}

// Key returns the hash key of one stream's live state.
func Key(sessionID string) string { return keyPrefix + sessionID }

// textKey returns the key of the full live text string.
func textKey(sessionID string) string { return keyPrefix + sessionID + keySuffix }

func (h *HotCache) textLimit() int {
	if h == nil || h.maxTextBytes <= 0 {
		return DefaultMaxTextBytes
	}
	return h.maxTextBytes
}

// Write applies one incremental progress update. It pipelines the APPEND of the
// new text bytes with the small hash update, so the per-tick cost is the size of
// the new chunk instead of the size of the whole answer.
func (h *HotCache) Write(progress Progress) error {
	if h == nil || h.client == nil || progress.SessionID == "" {
		return nil
	}
	now := progress.UpdatedAt
	if now.IsZero() {
		now = time.Now()
	}

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	pipe := h.client.TxPipeline()
	textKey := textKey(progress.SessionID)

	switch {
	case progress.Reset:
		pipe.Set(ctx, textKey, truncateText(progress.FullText, h.textLimit()), h.ttlOrZero())
	case progress.TextAppend != "":
		if err := h.appendText(ctx, pipe, textKey, progress.TextAppend, progress.SessionID); err != nil {
			return err
		}
	}

	fields := map[string]interface{}{
		fieldChatID:    progress.ChatID,
		fieldSender:    progress.SenderUUID,
		fieldSeq:       progress.Seq,
		fieldTextLen:   len(progress.FullText),
		fieldTextTail:  textTail(progress.FullText),
		fieldUpdatedAt: now.UTC().Format(time.RFC3339Nano),
	}
	if progress.Reasoning != nil {
		if encoded, err := json.Marshal(progress.Reasoning); err == nil {
			fields[fieldReasoning] = string(encoded)
		}
	}
	if progress.ToolCalls != nil {
		if encoded, err := json.Marshal(progress.ToolCalls); err == nil {
			fields[fieldToolCalls] = string(encoded)
		}
	}
	if h.isTruncated(progress.SessionID) {
		fields[fieldTruncated] = textTruncatedOn
	}

	pipe.HSet(ctx, Key(progress.SessionID), fields)
	if h.ttlOrZero() > 0 {
		pipe.Expire(ctx, Key(progress.SessionID), h.ttlOrZero())
	}
	if _, err := pipe.Exec(ctx); err != nil {
		return err
	}
	return nil
}

// appendText appends the new bytes, honouring the max-text guard. It reports a
// pipeline error only for genuinely failed Redis calls.
func (h *HotCache) appendText(ctx context.Context, pipe redis.Pipeliner, key, appendText, sessionID string) error {
	if h.isTruncated(sessionID) {
		// Already at the cap: keep the tail fields fresh but stop growing the
		// value. The Postgres checkpoint still carries the full text.
		return nil
	}
	limit := h.textLimit()
	current, err := h.client.StrLen(ctx, key).Result()
	if err != nil && err != redis.Nil {
		return err
	}
	if int(current)+len(appendText) > limit {
		remaining := limit - int(current)
		if remaining > 0 {
			pipe.Append(ctx, key, appendText[:remaining])
		}
		if h.ttlOrZero() > 0 {
			pipe.Expire(ctx, key, h.ttlOrZero())
		}
		h.markTruncated(sessionID)
		return nil
	}
	pipe.Append(ctx, key, appendText)
	if h.ttlOrZero() > 0 {
		pipe.Expire(ctx, key, h.ttlOrZero())
	}
	return nil
}

// Read returns the live state of a session, or nil when the cache has no entry
// (never written, expired, or evicted).
func (h *HotCache) Read(sessionID string) (*LiveState, error) {
	if h == nil || h.client == nil || sessionID == "" {
		return nil, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	fields, err := h.client.HGetAll(ctx, Key(sessionID)).Result()
	if err != nil {
		return nil, err
	}
	if len(fields) == 0 {
		return nil, nil
	}

	state := &LiveState{
		SessionID:  sessionID,
		ChatID:     fields[fieldChatID],
		SenderUUID: fields[fieldSender],
		Truncated:  fields[fieldTruncated] == textTruncatedOn,
	}
	if seq, err := strconv.ParseInt(fields[fieldSeq], 10, 64); err == nil {
		state.Seq = seq
	}
	if updatedAt, err := time.Parse(time.RFC3339Nano, fields[fieldUpdatedAt]); err == nil {
		state.UpdatedAt = updatedAt
	}
	if raw, ok := fields[fieldReasoning]; ok && raw != "" {
		if err := json.Unmarshal([]byte(raw), &state.Reasoning); err != nil {
			logging.Errorf("streamstate: corrupt reasoning_segments for session %s: %v", sessionID, err)
		}
	}
	if raw, ok := fields[fieldToolCalls]; ok && raw != "" {
		if err := json.Unmarshal([]byte(raw), &state.ToolCalls); err != nil {
			logging.Errorf("streamstate: corrupt tool_calls for session %s: %v", sessionID, err)
		}
	}
	text, err := h.client.Get(ctx, textKey(sessionID)).Result()
	if err != nil && err != redis.Nil {
		return nil, err
	}
	state.Text = text
	return state, nil
}

// Clear drops every key of a session. It runs when a stream ends (the final
// message is persisted at that point) and when a stale stream is reaped.
func (h *HotCache) Clear(sessionID string) error {
	if h == nil || h.client == nil || sessionID == "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	h.clearTruncated(sessionID)
	return h.client.Del(ctx, Key(sessionID), textKey(sessionID)).Err()
}

func (h *HotCache) ttlOrZero() time.Duration { return h.ttl }

func (h *HotCache) isTruncated(sessionID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.truncated != nil && h.truncated[sessionID]
}

func (h *HotCache) markTruncated(sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.truncated == nil {
		h.truncated = map[string]bool{}
	}
	h.truncated[sessionID] = true
}

func (h *HotCache) clearTruncated(sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.truncated != nil {
		delete(h.truncated, sessionID)
	}
}

// truncateText cuts s to at most limit bytes without splitting a UTF-8 rune in
// the middle (a broken rune would make the JSON response invalid for clients).
func truncateText(s string, limit int) string {
	if limit <= 0 || len(s) <= limit {
		return s
	}
	cut := limit
	for cut > 0 && !utf8Start(s[cut]) {
		cut--
	}
	return s[:cut]
}

func utf8Start(b byte) bool { return b&0xC0 != 0x80 }

// textTail returns the last textTailBytes of s, aligned to a rune boundary.
func textTail(s string) string {
	if len(s) <= textTailBytes {
		return s
	}
	start := len(s) - textTailBytes
	for start < len(s) && !utf8Start(s[start]) {
		start++
	}
	return s[start:]
}

// Delta kinds re-exported so callers of this package do not need to import the
// database package just to name a delta kind.
const (
	KindText      = database.StreamDeltaKindText
	KindReasoning = database.StreamDeltaKindReasoning
	KindToolCall  = database.StreamDeltaKindToolCall
)
