package codercontext

import (
	"log"
	"strings"
)

// BindWorkspace materialises the workspace context block for the chat bound to
// root and caches it under chatKey. It runs once per workspace bind: the
// rendered block is the stable prefix later turns reuse, so the conversation
// stops rediscovering the repository through coder_read/coder_list/coder_grep.
//
// The returned block is never larger than the configured budget; the enforced
// size, the budget and the truncation flag are logged so an oversized repo map
// is visible instead of silently dropped.
func BindWorkspace(chatKey, root string) Block {
	chatKey = strings.TrimSpace(chatKey)
	block, rebuilt := MaterialiseWithStore(Default(), chatKey, root, MaxBlockBytes())
	if chatKey == "" {
		log.Printf("codercontext: bind without a chat key, block not cached bytes=%d", block.Bytes)
	}
	log.Printf("codercontext: bind chat=%q rebuilt=%v bytes=%d budget=%d truncated=%v",
		chatKey, rebuilt, block.Bytes, block.BudgetBytes, block.Truncated)
	return block
}

// TurnBlock returns the context block for the next turn of the chat bound to
// root. It reuses the cached block verbatim while the workspace fingerprint is
// unchanged (no tool calls needed) and rebuilds it only when the repository
// actually moved: a new commit, a branch switch or an uncommitted change.
//
// rebuilt reports that the block was re-rendered, so a caller can see the
// cache miss instead of an unexplained prefix change.
func TurnBlock(chatKey, root string) (text string, rebuilt bool) {
	chatKey = strings.TrimSpace(chatKey)
	if chatKey == "" {
		_, block := Materialise(root, MaxBlockBytes())
		return strings.TrimSpace(block.Text), false
	}
	block, rebuilt := MaterialiseWithStore(Default(), chatKey, root, MaxBlockBytes())
	return block.Text, rebuilt
}

// RecordToolCall feeds a coder tool call into the context cache: a write, an
// edit or a state-changing bash command invalidates the cached block, and every
// read/list/grep call is recorded so the touched paths and the measured tool
// usage stay in one place.
func RecordToolCall(chatKey, toolName string, args map[string]interface{}) {
	chatKey = strings.TrimSpace(chatKey)
	if chatKey == "" {
		return
	}
	Default().ObserveToolCall(chatKey, toolName, args)
	// The same hook feeds the adoption ledger, so context-tool adoption and the
	// exploratory-call count per ticket are measurable from one place (ci#1667).
	DefaultAdoption.Record(chatKey, toolName)
}

// Invalidate drops the cached block of a chat and records why, so the next
// bind or turn renders a fresh block instead of serving a stale prefix.
func Invalidate(chatKey, reason string) {
	chatKey = strings.TrimSpace(chatKey)
	if chatKey == "" {
		return
	}
	Default().Invalidate(chatKey, reason)
	log.Printf("codercontext: invalidated chat=%q reason=%q", chatKey, reason)
}

// ChatStats reports the recorded tool usage and cache counters of a chat.
func ChatStats(chatKey string) Stats {
	return Default().Stats(strings.TrimSpace(chatKey))
}

// WorkspaceSelectorToolKey is the agent-defaults tool whose init payload carries
// the workspace context block to the coder on the very first turn.
const WorkspaceSelectorToolKey = "coder_select_workspace"

// WorkspaceContextInitKey is the key inside that tool's init payload under which
// the rendered block is sent. It is part of the stable prefix of the turn.
const WorkspaceContextInitKey = "workspace_context"

// AttachToToolInit puts the rendered block into the init payload of the
// workspace selector tool, so a coder chat that starts on a bound workspace
// receives the repo map/branch/state without spending a single tool call on
// rediscovering the repository (ci#1360).
//
// An empty block leaves the payload untouched: a chat without a bound workspace
// must not grow an empty init entry that changes the prefix for no reason.
func AttachToToolInit(init map[string]interface{}, text string) {
	text = strings.TrimSpace(text)
	if init == nil || text == "" {
		return
	}
	selector, ok := init[WorkspaceSelectorToolKey].(map[string]interface{})
	if !ok || selector == nil {
		selector = map[string]interface{}{}
		init[WorkspaceSelectorToolKey] = selector
	}
	selector[WorkspaceContextInitKey] = text
}

// ResetCache clears every cached block. It exists so a new chat turn sequence
// (or a test) starts from a known state.
func ResetCache() {
	Reset()
}
