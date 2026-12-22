package chatstate

// interaction_start shared vocabulary. The config block is declared on a chat's
// shared config; the completion marker and the durable startup claim live in
// the chat-settings row; the pending marker is stored on the user message row
// that is held hidden until the startup has completed.
const (
	// InteractionStartConfigKey is the shared-config key holding the startup
	// pipeline declaration.
	InteractionStartConfigKey = "interaction_start"
	// InteractionStartMarkerSettingsKey is the chat-settings key holding the
	// persisted completion marker of the startup pipeline.
	InteractionStartMarkerSettingsKey = "interaction_start_marker"
	// InteractionStartClaimSettingsKey is the chat-settings key holding the
	// durable claim/last-failure state of a running startup across workers.
	InteractionStartClaimSettingsKey = "interaction_start_claim"
	// InteractionStartPendingMetadataKey marks a user message that was sent
	// into a chat whose interaction_start has not completed yet. The row is
	// persisted softly deleted (hidden from every normal query) and promoted
	// into the transcript only after the startup rows, so the startup tool
	// calls and results are the first messages of the chat by construction.
	InteractionStartPendingMetadataKey = "interaction_start_pending"
)

// InteractionStartConfigured reports whether a chat shared config declares a
// non-empty interaction_start step list. It is intentionally a cheap structural
// check (the full parse with validation lives in the msgmate executor).
func InteractionStartConfigured(config map[string]interface{}) bool {
	if config == nil {
		return false
	}
	raw, exists := config[InteractionStartConfigKey]
	if !exists || raw == nil {
		return false
	}
	obj, ok := raw.(map[string]interface{})
	if !ok {
		return false
	}
	rawSteps, exists := obj["steps"]
	if !exists || rawSteps == nil {
		return false
	}
	switch steps := rawSteps.(type) {
	case []interface{}:
		return len(steps) > 0
	case []map[string]interface{}:
		return len(steps) > 0
	default:
		return false
	}
}

// MarkInteractionStartPending stamps the pending marker into a metadata map and
// reports whether the map changed.
func MarkInteractionStartPending(meta map[string]interface{}) bool {
	if meta == nil {
		return false
	}
	if pending, ok := meta[InteractionStartPendingMetadataKey].(bool); ok && pending {
		return false
	}
	meta[InteractionStartPendingMetadataKey] = true
	return true
}

// ClearInteractionStartPending removes the pending marker from a metadata map
// and reports whether it changed.
func ClearInteractionStartPending(meta map[string]interface{}) bool {
	if meta == nil {
		return false
	}
	if _, ok := meta[InteractionStartPendingMetadataKey]; !ok {
		return false
	}
	delete(meta, InteractionStartPendingMetadataKey)
	return true
}

// IsInteractionStartPendingMetadata reports whether message metadata marks the
// row as an interaction_start-gated user message waiting for startup.
func IsInteractionStartPendingMetadata(meta *map[string]interface{}) bool {
	if meta == nil || *meta == nil {
		return false
	}
	switch typed := (*meta)[InteractionStartPendingMetadataKey].(type) {
	case bool:
		return typed
	case string:
		return typed == "pending"
	default:
		return false
	}
}
