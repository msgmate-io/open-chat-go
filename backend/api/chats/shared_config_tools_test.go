package chats

import "testing"

// TestApplySharedConfigDefaultsDropsEmptyTools guards the ci#617 fix on the
// chat-creation path: a config with `tools: []` must not keep an empty list
// (which suppresses every compiled-in integration default).
func TestApplySharedConfigDefaultsDropsEmptyTools(t *testing.T) {
	applied := applySharedConfigDefaults(map[string]interface{}{
		"model":   "some-model",
		"backend": "litellm",
		"tools":   []interface{}{},
	})
	if raw, present := applied["tools"]; present {
		list, isList := raw.([]interface{})
		if !isList || len(list) == 0 {
			t.Fatalf("expected the empty tools list to be replaced by defaults, got %#v", raw)
		}
	}

	narrowed := applySharedConfigDefaults(map[string]interface{}{
		"model": "some-model",
		"tools": []interface{}{"coder_read"},
	})
	names, ok := narrowed["tools"].([]interface{})
	if !ok || len(names) != 1 || names[0] != "coder_read" {
		t.Fatalf("expected the narrowed list to survive, got %#v", narrowed["tools"])
	}
}

// TestApplySharedConfigDefaultsEnablesToolInitTools guards the direct chat
// creation path: a tool_init entry for a compiled-in integration tool (for
// example tool_init.git_repo_index_read.repository_name) must implicitly
// enable that tool just like the bot-interaction validation path does.
func TestApplySharedConfigDefaultsEnablesToolInitTools(t *testing.T) {
	config := map[string]interface{}{
		"model": "some-model",
		"tools": []interface{}{"existing_tool", "already_configured_tool"},
		"tool_init": map[string]interface{}{
			"repo_index_tool":          map[string]interface{}{"repository_name": "open-chat/open-chat-go"},
			"already_configured_tool":  map[string]interface{}{},
			"unknown_tool_should_skip": map[string]interface{}{},
		},
	}
	available := map[string]bool{
		"repo_index_tool":         true,
		"already_configured_tool": true,
	}
	got := enableToolsReferencedByToolInit(config, func(name string) bool { return available[name] })
	tools, ok := got["tools"].([]interface{})
	if !ok {
		t.Fatalf("tools is not a list after enabling tool_init tools: %#v", got["tools"])
	}
	found := map[string]bool{}
	for _, raw := range tools {
		if name, ok := raw.(string); ok {
			found[name] = true
		}
	}
	if !found["repo_index_tool"] {
		t.Fatalf("tool_init key for an available tool was not enabled: %#v", tools)
	}
	if found["unknown_tool_should_skip"] {
		t.Fatalf("unknown tool_init key must not be appended to tools: %#v", tools)
	}
	if len(tools) != 3 || !found["existing_tool"] || !found["already_configured_tool"] {
		t.Fatalf("existing tool list was not preserved: %#v", tools)
	}

	// An already configured tool is not duplicated.
	dup := map[string]interface{}{
		"tools":     []interface{}{"already_configured_tool"},
		"tool_init": map[string]interface{}{"already_configured_tool": map[string]interface{}{}},
	}
	enableToolsReferencedByToolInit(dup, func(string) bool { return true })
	if list, _ := dup["tools"].([]interface{}); len(list) != 1 {
		t.Fatalf("already configured tool was duplicated: %#v", list)
	}
}
