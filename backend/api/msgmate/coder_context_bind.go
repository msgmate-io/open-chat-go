package msgmate

import (
	"strings"

	"backend/agentdefaults"
	"backend/codercontext"
)

// coderContextInitKey is the tool-init field that carries the materialised
// workspace context block. It travels in the coder_select_workspace init
// payload, which the runtime renders into the stable prefix of the
// conversation, so the block is paid for once per bind instead of being
// rediscovered with coder_read/coder_list/coder_grep on every turn (ci#1360).
const coderContextInitKey = "workspace_context"

// BindCoderContext materialises the workspace context block for a chat bound to
// root and caches it under chatUUID. It is called from the workspace-bind path
// (coder_select_workspace and workspace bind for an existing chat); the block is
// bounded by the configured byte budget and the enforced size is logged.
func BindCoderContext(chatUUID, root string) codercontext.Block {
	return codercontext.BindWorkspace(chatUUID, root)
}

// AttachCoderContextBlock puts the context block into the coder_select_workspace
// tool init payload in place, creating the selector entry when it is absent.
// Empty text leaves the payload untouched, so a bind without a resolvable
// workspace root keeps the previous behaviour.
func AttachCoderContextBlock(toolInit map[string]interface{}, text string) {
	text = strings.TrimSpace(text)
	if toolInit == nil || text == "" {
		return
	}
	selector, ok := toolInit[agentdefaults.WorkspaceSelectorTool].(map[string]interface{})
	if !ok || selector == nil {
		selector = map[string]interface{}{}
	}
	selector[coderContextInitKey] = text
	toolInit[agentdefaults.WorkspaceSelectorTool] = selector
}

// BindAndAttachCoderContext is the single entry point of the workspace bind:
// it materialises (or reuses) the block for chatUUID/root and attaches it to the
// coder_select_workspace init payload.
func BindAndAttachCoderContext(toolInit map[string]interface{}, chatUUID, root string) codercontext.Block {
	block := codercontext.BindWorkspace(chatUUID, root)
	AttachCoderContextBlock(toolInit, block.Text)
	return block
}

// CoderContextForTurn returns the block the next turn of chatUUID reuses. It is
// a cache hit while the repository fingerprint is unchanged and rebuilds only
// after a new commit, a branch switch or a coder write, which keeps the stable
// prefix stable.
func CoderContextForTurn(chatUUID, root string) (string, bool) {
	return codercontext.TurnBlock(chatUUID, root)
}

// ObserveCoderToolCall routes a coder tool call into the context cache: writes
// and edits invalidate the cached block, and read/list/grep calls are counted
// so the reduction of repository re-reads is measurable (ci#1357).
func ObserveCoderToolCall(chatUUID, toolName string, args map[string]interface{}) {
	codercontext.RecordToolCall(chatUUID, toolName, args)
}

// CoderContextStats reports the recorded tool usage and cache counters of a chat.
func CoderContextStats(chatUUID string) codercontext.Stats {
	return codercontext.ChatStats(chatUUID)
}
