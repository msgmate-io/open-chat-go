// Package chatstate defines the shared chat state vocabulary and the registry
// of live state providers for external chat backends. It intentionally has no
// dependencies on API packages so both the chat status endpoints and the
// integration modules can use it without import cycles.
package chatstate

import (
	"strings"
	"sync"
	"time"
)

// State is the high-level chat state reported by the chat states APIs.
type State string

const (
	StateIdle              State = "idle"
	StateActive            State = "active"
	StateFinished          State = "finished"
	StateFailed            State = "failed"
	StateNeedsConfirmation State = "needs_confirmation"
)

// BackendState is the live activity level an external chat backend reports
// for a chat.
type BackendState string

const (
	BackendStateIdle    BackendState = "idle"
	BackendStateRunning BackendState = "running"
)

// BackendStateFunc reports the live activity of an external chat backend for
// a single chat. ok is false when the backend has no state information for
// the chat.
type BackendStateFunc func(chatUUID string) (BackendState, bool)

// ChatBackendKey is the shared config key that explicitly routes bot reply
// processing to an external chat backend (eg "opencode"). The "backend" key
// keeps its meaning as the LLM provider and must not be used for routing.
const ChatBackendKey = "chat_backend"

// ChatBackendNameFromConfig returns the external chat backend name declared by
// a chat shared config: the "chat_backend" key first, with a legacy fallback to
// the "backend" key (older chats stored the chat backend name there). It only
// extracts the name; callers decide whether the name is registered/handled.
func ChatBackendNameFromConfig(config map[string]interface{}) string {
	if config == nil {
		return ""
	}
	if v, ok := config[ChatBackendKey].(string); ok {
		if name := strings.ToLower(strings.TrimSpace(v)); name != "" {
			return name
		}
	}
	if v, ok := config["backend"].(string); ok {
		return strings.ToLower(strings.TrimSpace(v))
	}
	return ""
}

var (
	backendStateMu       sync.RWMutex
	backendStateRegistry = map[string]BackendStateFunc{}
)

// RegisterBackendStateProvider registers the live state provider for an
// external chat backend (keyed by the chat backend name, ie the shared config
// "chat_backend" value).
func RegisterBackendStateProvider(backend string, fn BackendStateFunc) {
	backend = strings.ToLower(strings.TrimSpace(backend))
	if backend == "" || fn == nil {
		return
	}
	backendStateMu.Lock()
	defer backendStateMu.Unlock()
	backendStateRegistry[backend] = fn
}

// LookupBackendStateProvider returns the registered live state provider for a
// chat backend.
func LookupBackendStateProvider(backend string) (BackendStateFunc, bool) {
	backend = strings.ToLower(strings.TrimSpace(backend))
	backendStateMu.RLock()
	defer backendStateMu.RUnlock()
	fn, ok := backendStateRegistry[backend]
	return fn, ok
}

// BackendInterruptFunc requests cancellation of in-flight work owned by an
// external chat backend for a chat (eg the user pressed the stop button). It
// returns true when the backend owned and cancelled live work.
type BackendInterruptFunc func(chatUUID string) bool

var (
	backendInterruptMu       sync.RWMutex
	backendInterruptRegistry = map[string]BackendInterruptFunc{}
)

// RegisterBackendInterruptHandler registers the interrupt handler for an
// external chat backend (keyed by the chat backend name, ie the shared config
// "chat_backend" value).
func RegisterBackendInterruptHandler(backend string, fn BackendInterruptFunc) {
	backend = strings.ToLower(strings.TrimSpace(backend))
	if backend == "" || fn == nil {
		return
	}
	backendInterruptMu.Lock()
	defer backendInterruptMu.Unlock()
	backendInterruptRegistry[backend] = fn
}

// LookupBackendInterruptHandler returns the registered interrupt handler for a
// chat backend.
func LookupBackendInterruptHandler(backend string) (BackendInterruptFunc, bool) {
	backend = strings.ToLower(strings.TrimSpace(backend))
	backendInterruptMu.RLock()
	defer backendInterruptMu.RUnlock()
	fn, ok := backendInterruptRegistry[backend]
	return fn, ok
}

// ContextUsageSnapshot is the neutral, dependency-free view of how much of a
// chat's context window its newest outgoing request consumed (ci#1086). It is
// phrased in generic terms so the chat status API and integration modules can
// render the same percentage indicator for cloud workflows and for local/TUI
// coding sessions without importing the AI handler.
type ContextUsageSnapshot struct {
	// UsedPercent is UsedChars/BudgetChars in percent.
	UsedPercent int
	// UsedChars is what the outgoing request carried, BudgetChars the resolved
	// character budget of the conversation.
	UsedChars   int
	BudgetChars int
	// EstimatedTokens puts the usage in model terms.
	EstimatedTokens int
	// Compacted reports that the newest request had to evict or drop content to
	// fit the budget, ie compaction actually ran for this chat.
	Compacted bool
	// UpdatedAt is when the usage was recorded (RFC3339, empty when unknown).
	UpdatedAt string
}

// ContextUsageFunc reports the newest context-window usage of a chat. ok is
// false when the chat has no recorded usage (no turn served yet in this
// process, or it was recorded by another worker).
type ContextUsageFunc func(chatUUID string) (ContextUsageSnapshot, bool)

var (
	contextUsageMu       sync.RWMutex
	contextUsageProvider ContextUsageFunc
)

// RegisterContextUsageProvider installs the process-wide context usage
// provider. The AI handler registers it at init, so status surfaces can read a
// chat's usage without importing the handler. Registering nil clears it, which
// is how tests keep the provider from leaking between cases.
func RegisterContextUsageProvider(fn ContextUsageFunc) {
	contextUsageMu.Lock()
	defer contextUsageMu.Unlock()
	contextUsageProvider = fn
}

// LookupContextUsageProvider returns the installed context usage provider.
func LookupContextUsageProvider() (ContextUsageFunc, bool) {
	contextUsageMu.RLock()
	defer contextUsageMu.RUnlock()
	if contextUsageProvider == nil {
		return nil, false
	}
	return contextUsageProvider, true
}

// Supersession markers (ci#642): when a newer message arrives for a chat that
// already has a live bot reply, the in-flight turn is cancelled. That
// cancellation must NOT render as a user pause ("I paused this response") - the
// newer message supersedes it. The chat layer marks the supersession before it
// cancels, and the generation handler consumes the marker so it can tell a
// superseded turn from a genuine user stop. It is deliberately a small neutral
// signal in this package so both the chat send path and the generation handler
// can use it without an import cycle.

// supersessionTTL bounds how long a supersession marker stays valid: a stale
// marker left behind by an already-finished turn must never suppress a genuinely
// later user stop.
const supersessionTTL = 2 * time.Minute

var supersededChats sync.Map // chatUUID -> time.Time (marked at)

// MarkChatSuperseded records that a newer message arrived for a chat whose
// in-flight turn should therefore not be surfaced as a user pause.
func MarkChatSuperseded(chatUUID string) {
	if strings.TrimSpace(chatUUID) == "" {
		return
	}
	supersededChats.Store(chatUUID, time.Now())
}

// ConsumeChatSuperseded reports whether the chat's in-flight turn was superseded
// by a newer message within the TTL window, clearing the marker. The marker is
// consumed by whichever turn observes the cancellation.
func ConsumeChatSuperseded(chatUUID string) bool {
	if strings.TrimSpace(chatUUID) == "" {
		return false
	}
	raw, ok := supersededChats.LoadAndDelete(chatUUID)
	if !ok {
		return false
	}
	at, ok := raw.(time.Time)
	return ok && time.Since(at) <= supersessionTTL
}

// ClearChatSuperseded drops any pending supersession marker for a chat (a
// completed turn cleans up a marker it did not consume).
func ClearChatSuperseded(chatUUID string) {
	if strings.TrimSpace(chatUUID) == "" {
		return
	}
	supersededChats.Delete(chatUUID)
}

// ContextExcludedMetadataKey is the message-metadata key a persisted chat row
// carries to stay out of the model context. An interaction's startup pipeline
// (the `interaction_start` config) persists its tool calls and results as
// `{"context": {"exclude": true}}` rows: they belong to the interaction's audit
// trail but not to the provider transcript (ci#1760). The predicate lives here
// so the generation handler (which drops the rows from the context) and the
// chat-send path (which must not treat them as a finished turn) agree on one
// definition without importing each other.
const ContextExcludedMetadataKey = "context"

// IsContextExcludedMetadata reports whether message metadata marks the row as
// excluded from the model context (`{"context": {"exclude": true}}`).
func IsContextExcludedMetadata(meta *map[string]interface{}) bool {
	if meta == nil || *meta == nil {
		return false
	}
	raw, exists := (*meta)[ContextExcludedMetadataKey]
	if !exists {
		return false
	}
	switch typed := raw.(type) {
	case map[string]interface{}:
		excluded, _ := typed["exclude"].(bool)
		return excluded
	case bool:
		return typed
	default:
		return false
	}
}
