package msgmate

import (
	"encoding/json"
	"testing"

	wsapi "backend/api/websocket"
	client "git.msgmate.io/open-chat/open-chat-go-golang-client/goclient"
)

func TestToolCallTranscriptArgumentsAlwaysJSONObject(t *testing.T) {
	cases := []struct {
		name string
		raw  interface{}
		want string
	}{
		{name: "missing summary arguments", raw: nil, want: `{}`},
		{name: "empty string", raw: "   ", want: `{}`},
		{name: "valid object string", raw: `{"path":"a.go"}`, want: `{"path":"a.go"}`},
		{name: "json null", raw: "null", want: `{"_malformed_arguments":"null"}`},
		{name: "array string", raw: "[]", want: `{"_malformed_arguments":"[]"}`},
		{name: "object value", raw: map[string]interface{}{"path": "a.go"}, want: `{"path":"a.go"}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := toolCallTranscriptArguments(tc.raw)
			var parsed map[string]interface{}
			if err := json.Unmarshal([]byte(got), &parsed); err != nil {
				t.Fatalf("arguments %q is not valid JSON: %v", got, err)
			}
			if got != tc.want {
				t.Fatalf("toolCallTranscriptArguments(%#v) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}
}

// Replaying stored assistant tool calls must never send a null/non-object
// arguments string (provider HTTP 400), and a hydrated history row must keep
// its original arguments and tool result in the provider transcript.
func TestBuildOpenAIMessagesReplaysHydratedAndSummaryToolCalls(t *testing.T) {
	handler := &AIHandlerImpl{botContext: &BotContext{Client: client.NewClient("http://127.0.0.1:1")}}
	handler.botContext.Client.User = client.User{UUID: "bot-1"}

	toolCalls := []interface{}{
		map[string]interface{}{
			"id":              "call-summary",
			"name":            "coder_read",
			"arguments_bytes": 21,
			"result_bytes":    12,
			"status":          "succeeded",
		},
		map[string]interface{}{
			"id":        "call-hydrated",
			"name":      "coder_read",
			"arguments": map[string]interface{}{"path": "backend/api/a.go"},
			"result":    "package api",
			"status":    "succeeded",
		},
	}
	rows := []client.ListedMessage{{
		SenderUUID: "bot-1",
		DataType:   "text",
		ToolCalls:  &toolCalls,
	}}

	var current wsapi.NewMessage
	current.Content.SenderUUID = "user-1"
	current.Content.Text = "continue"

	messages := handler.buildOpenAIMessages(&client.PaginatedMessages{Rows: rows}, current, "system prompt", "openrouter")

	foundToolResult := false
	for _, message := range messages {
		role, _ := message["role"].(string)
		if role == "tool" {
			if id, _ := message["tool_call_id"].(string); id == "call-hydrated" {
				foundToolResult = true
				if content, _ := message["content"].(string); content != "package api" {
					t.Fatalf("hydrated tool result content = %#v, want package api", message["content"])
				}
			}
		}
		if role != "assistant" {
			continue
		}
		rawCalls, ok := message["tool_calls"].([]map[string]interface{})
		if !ok {
			continue
		}
		for _, call := range rawCalls {
			fn, _ := call["function"].(map[string]interface{})
			args, _ := fn["arguments"].(string)
			var parsed map[string]interface{}
			if err := json.Unmarshal([]byte(args), &parsed); err != nil {
				t.Fatalf("assistant tool_call arguments %q is not valid JSON object: %v", args, err)
			}
		}
	}
	if !foundToolResult {
		t.Fatalf("hydrated tool result was dropped from provider transcript: %#v", messages)
	}
}
