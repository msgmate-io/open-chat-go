package msgmate

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type fakeImageTool struct {
	*BaseTool
	result string
}

func (t *fakeImageTool) RunTool(input interface{}) (string, error) {
	return t.result, nil
}

func fakeScreenshotResult(dataURL string) string {
	payload, _ := json.Marshal(map[string]interface{}{
		"computer":  "desk",
		"kind":      "image",
		"format":    "png",
		"mime_type": "image/png",
		"width":     1280,
		"height":    800,
		"content":   "Screenshot of computer desk (1280x800, png, 12 bytes); attached in image.data_url.",
		"image": map[string]interface{}{
			"mime_type": "image/png",
			"data_url":  dataURL,
			"width":     1280,
			"height":    800,
		},
	})
	return string(payload)
}

func TestImageToolResultYieldsMultimodalToolMessageNotTruncatedString(t *testing.T) {
	dataURL := "data:image/png;base64," + strings.Repeat("QUJD", 1500) // ~6000 bytes
	resultJSON := fakeScreenshotResult(dataURL)

	tool := &fakeImageTool{
		BaseTool: &BaseTool{ToolName: "computer_use_screenshot", Repeatable: true},
		result:   resultJSON,
	}
	toolMap := map[string]Tool{"computer_use_screenshot": tool}
	executed := map[string]string{}
	callResult := &toolCallResult{}
	toolChan := make(chan ToolCall, 4)
	processParsedToolCall(
		context.Background(), "call-shot-1", "computer_use_screenshot", `{}`,
		toolMap, executed, callResult, toolChan,
	)
	if len(callResult.calls) != 1 {
		t.Fatalf("expected one executed call, got %d", len(callResult.calls))
	}
	// The persisted/UI row keeps the original JSON payload (with the image).
	if !strings.Contains(callResult.calls[0].result, dataURL) {
		t.Fatal("the UI/persisted call result lost the full data URL")
	}

	// A tiny text cap must not touch the image result: the image has its own
	// budget, and the text summary is short enough for the regular cap too.
	limits := ToolResultLimits{
		Default: 50,
		PerTool: map[string]int{"computer_use_screenshot": 50},
		Source:  ToolResultLimitSourceConfig,
	}
	appended, messages, truncated := appendExecutedToolCalls(
		context.Background(), nil, callResult.calls, map[string]bool{}, limits, nil,
	)
	if len(appended) != 1 || len(messages) != 2 {
		t.Fatalf("expected call + assistant/tool messages, got %d/%d", len(appended), len(messages))
	}
	if truncated != 0 {
		t.Fatalf("an inline-image result must not be counted as text-truncated, got %d", truncated)
	}
	toolMessage := messages[1]
	if toolMessage["role"] != "tool" || toolMessage["tool_call_id"] != "call-shot-1" {
		t.Fatalf("unexpected tool message envelope: %#v", toolMessage)
	}
	parts, ok := toolMessage["content"].([]map[string]interface{})
	if !ok {
		t.Fatalf("tool content must be multimodal parts, got %T (%#v)", toolMessage["content"], toolMessage["content"])
	}
	if len(parts) != 2 {
		t.Fatalf("expected text + image_url parts, got %#v", parts)
	}
	if parts[0]["type"] != "text" {
		t.Fatalf("first part must be text, got %#v", parts[0])
	}
	summary, _ := parts[0]["text"].(string)
	if !strings.Contains(summary, "Screenshot of computer desk") {
		t.Fatalf("summary must describe the tool result, got %q", summary)
	}
	if strings.Contains(summary, "data:image/") || len(summary) > 2000 {
		t.Fatalf("summary must not carry the base64 blob, got %d chars", len(summary))
	}
	if parts[1]["type"] != "image_url" {
		t.Fatalf("second part must be image_url, got %#v", parts[1])
	}
	imageMap, _ := parts[1]["image_url"].(map[string]interface{})
	if imageMap == nil || imageMap["url"] != dataURL {
		t.Fatalf("image_url part must carry the exact data URL, got %#v", parts[1])
	}
}

func TestNonImageToolResultUnchangedAndStillTruncated(t *testing.T) {
	tool := &duplicateCallRecordingTool{BaseTool: &BaseTool{ToolName: "coder_bash"}}
	toolMap := map[string]Tool{"coder_bash": tool}
	callResult := &toolCallResult{}
	processParsedToolCall(
		context.Background(), "call-plain", "coder_bash", `{"command":"ls"}`,
		toolMap, map[string]string{}, callResult, make(chan ToolCall, 4),
	)
	limits := ToolResultLimits{
		Default: 100,
		PerTool: map[string]int{"coder_bash": 20},
		Source:  ToolResultLimitSourceConfig,
	}
	_, messages, truncated := appendExecutedToolCalls(
		context.Background(), nil,
		[]executedToolCall{{id: "call-plain", name: "coder_bash", arguments: `{}`, result: "plain output", status: ToolCallStatusSucceeded}},
		map[string]bool{}, limits, nil,
	)
	if truncated != 0 {
		t.Fatalf("small plain result should not truncate")
	}
	if content, ok := messages[1]["content"].(string); !ok || content != "plain output" {
		t.Fatalf("a non-image result must remain a plain string, got %T %#v", messages[1]["content"], messages[1]["content"])
	}
	// A long plain result still hits the regular text cap and becomes a string.
	_, messages, truncated = appendExecutedToolCalls(
		context.Background(), nil,
		[]executedToolCall{{id: "call-plain-2", name: "coder_bash", arguments: `{}`, result: strings.Repeat("a", 500), status: ToolCallStatusSucceeded}},
		map[string]bool{}, limits, nil,
	)
	if truncated != 1 {
		t.Fatalf("long plain result must be text-truncated, got %d", truncated)
	}
	if content, ok := messages[1]["content"].(string); !ok || len(content) > 20 {
		t.Fatalf("long plain result must stay a capped string, got %T len=%d", messages[1]["content"], len(content))
	}
}

func TestCompactToolResultsDoesNotTruncateImageParts(t *testing.T) {
	dataURL := "data:image/png;base64," + strings.Repeat("QUJD", 1500)
	payload := fakeScreenshotResult(dataURL)
	toolMessage := map[string]interface{}{
		"role":         "tool",
		"tool_call_id": "call-img",
		"content": []map[string]interface{}{
			{"type": "text", "text": "Screenshot of computer desk"},
			{"type": "image_url", "image_url": map[string]interface{}{"url": dataURL}},
		},
	}
	messages := []map[string]interface{}{
		{"role": "system", "content": "sys"},
		{"role": "user", "content": "look"},
		{
			"role":    "assistant",
			"content": "",
			"tool_calls": []interface{}{
				map[string]interface{}{
					"id": "call-img", "type": "function",
					"function": map[string]interface{}{"name": "computer_use_screenshot", "arguments": "{}"},
				},
			},
		},
		toolMessage,
	}
	limits := ToolContextLimits{MaxResultBytes: 100, NewestFullResults: 1, MaxImageBytes: 1024 * 1024}
	compacted := compactToolResultsForContext(messages, limits)
	rows := toolRows(compacted)
	if len(rows) != 1 {
		t.Fatalf("expected one tool row, got %d", len(rows))
	}
	parts, ok := rows[0]["content"].([]map[string]interface{})
	if !ok || len(parts) != 2 {
		t.Fatalf("newest image content parts must survive compaction unchanged, got %T %#v", rows[0]["content"], rows[0]["content"])
	}
	if parts[1]["image_url"].(map[string]interface{})["url"] != dataURL {
		t.Fatal("compaction altered the image_url data URL")
	}
	// The text cap must also not truncate an image part into a string.
	if _, isString := rows[0]["content"].(string); isString {
		t.Fatal("compaction replaced the multimodal content with a string")
	}

	// The persisted-result cap must exempt inline images too (UI keeps them).
	t.Setenv(PersistedToolResultMaxCharsEnvKey, "100")
	if got := truncatePersistedToolResult(payload); got != payload {
		t.Fatalf("persisted cap truncated an inline-image result (%d -> %d bytes)", len(payload), len(got))
	}

	// Old image results are summarized without the base64 blob.
	var many []map[string]interface{}
	many = append(many, map[string]interface{}{"role": "system", "content": "sys"})
	many = append(many, map[string]interface{}{"role": "user", "content": "look"})
	for i := 0; i < 3; i++ {
		id := fmt.Sprintf("call-%d", i)
		many = append(many, map[string]interface{}{
			"role": "assistant", "content": "",
			"tool_calls": []interface{}{
				map[string]interface{}{
					"id": id, "type": "function",
					"function": map[string]interface{}{"name": "computer_use_screenshot", "arguments": "{}"},
				},
			},
		})
		many = append(many, map[string]interface{}{
			"role": "tool", "tool_call_id": id,
			"content": []map[string]interface{}{
				{"type": "text", "text": "Screenshot of computer desk"},
				{"type": "image_url", "image_url": map[string]interface{}{"url": dataURL}},
			},
		})
	}
	compactedMany := compactToolResultsForContext(many, ToolContextLimits{MaxResultBytes: 500, NewestFullResults: 1, MaxImageBytes: 1024 * 1024})
	oldRows := toolRows(compactedMany)
	if len(oldRows) != 3 {
		t.Fatalf("expected 3 tool rows, got %d", len(oldRows))
	}
	for i := 0; i < 2; i++ {
		content, ok := oldRows[i]["content"].(string)
		if !ok {
			t.Fatalf("old image row %d should be a text summary, got %T", i, oldRows[i]["content"])
		}
		if strings.Contains(content, "data:image/") {
			t.Fatalf("old image summary %d leaked the base64 blob", i)
		}
		if !strings.HasPrefix(content, toolContextSummaryPrefix) {
			t.Fatalf("old image row %d is not labelled as a summary: %q", i, content)
		}
	}
	if _, ok := oldRows[2]["content"].([]map[string]interface{}); !ok {
		t.Fatalf("newest image row must stay multimodal, got %T", oldRows[2]["content"])
	}
}

func TestInlineImageOverBudgetIsOmittedWithNote(t *testing.T) {
	dataURL := "data:image/png;base64," + strings.Repeat("QUJD", 100)
	payload := fakeScreenshotResult(dataURL)
	content, attached := InlineImageToolResultContent(payload, 10)
	if attached {
		t.Fatal("an over-budget image must not be attached as image_url")
	}
	text, ok := content.(string)
	if !ok {
		t.Fatalf("over-budget fallback must be text, got %T", content)
	}
	if strings.Contains(text, dataURL) {
		t.Fatal("over-budget fallback must not include the raw data URL")
	}
	if !strings.Contains(text, inlineImageOmittedMarker) {
		t.Fatalf("over-budget fallback must carry an explicit note, got %q", text)
	}
	if !strings.Contains(text, "Screenshot of computer desk") {
		t.Fatalf("over-budget fallback must keep the summary, got %q", text)
	}
}

func TestProviderRejectingImagePartsFallsBackToTextSummary(t *testing.T) {
	dataURL := "data:image/png;base64," + strings.Repeat("QUJD", 50)
	imageParts := []map[string]interface{}{
		{"type": "text", "text": "Screenshot of computer desk"},
		{"type": "image_url", "image_url": map[string]interface{}{"url": dataURL}},
	}
	messages := []map[string]interface{}{
		{"role": "system", "content": "sys"},
		{"role": "user", "content": "look"},
		{
			"role": "assistant", "content": "",
			"tool_calls": []interface{}{
				map[string]interface{}{
					"id": "call-1", "type": "function",
					"function": map[string]interface{}{"name": "computer_use_screenshot", "arguments": "{}"},
				},
			},
		},
		{"role": "tool", "tool_call_id": "call-1", "content": imageParts},
	}
	var requests []map[string]interface{}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		body := map[string]interface{}{}
		_ = json.Unmarshal(raw, &body)
		requests = append(requests, body)
		if len(requests) == 1 {
			w.WriteHeader(http.StatusBadRequest)
			_, _ = io.WriteString(w, `{"error":{"message":"invalid content part: image_url is not supported for tool messages"}}`)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(w, `data: {"choices":[{"index":0,"delta":{"content":"done"}}]}`+"\n\n")
		_, _ = io.WriteString(w, "data: [DONE]\n\n")
	}))
	defer server.Close()

	chunks, usage, toolCalls, errs := streamChatCompletion(
		context.Background(), server.URL, "some-model", "openrouter",
		DefaultToolCallMaxTotal, DefaultToolCallMaxFailed,
		messages, nil, map[string]Tool{}, "test-key", nil, nil, nil,
		SamplingParams{}, ProviderRetryOptions{}, providerRequestMeta{},
	)
	var text strings.Builder
	done := make(chan struct{})
	go func() {
		defer close(done)
		for chunk := range chunks {
			text.WriteString(chunk)
		}
	}()
	go func() {
		for range usage {
		}
	}()
	go func() {
		for range toolCalls {
		}
	}()
	err := <-errs
	<-done
	if err != nil {
		t.Fatalf("turn should complete after image fallback, got %v", err)
	}
	if !strings.Contains(text.String(), "done") {
		t.Fatalf("expected final answer after fallback, got %q", text.String())
	}
	if len(requests) != 2 {
		t.Fatalf("expected 2 provider requests (image rejected + text fallback), got %d", len(requests))
	}
	firstMsgs, _ := requests[0]["messages"].([]interface{})
	if len(firstMsgs) == 0 {
		t.Fatal("first request carried no messages")
	}
	foundImage := false
	for _, raw := range firstMsgs {
		msg, _ := raw.(map[string]interface{})
		if msg["role"] != "tool" {
			continue
		}
		if parts, ok := msg["content"].([]interface{}); ok {
			for _, p := range parts {
				if part, ok := p.(map[string]interface{}); ok && part["type"] == "image_url" {
					foundImage = true
				}
			}
		}
	}
	if !foundImage {
		t.Fatal("first provider request did not carry the image_url content part")
	}
	secondMsgs, _ := requests[1]["messages"].([]interface{})
	foundFallback := false
	for _, raw := range secondMsgs {
		msg, _ := raw.(map[string]interface{})
		if msg["role"] != "tool" {
			continue
		}
		content, ok := msg["content"].(string)
		if ok && strings.Contains(content, inlineImageOmittedMarker) && strings.Contains(content, "Screenshot of computer desk") {
			if strings.Contains(content, dataURL) {
				t.Fatal("fallback tool message still carried the data URL")
			}
			foundFallback = true
		}
	}
	if !foundFallback {
		t.Fatalf("second provider request did not carry the text fallback note: %#v", secondMsgs)
	}
}

func TestInlineImageDataURLBareShapeAndBudgetResolution(t *testing.T) {
	dataURL := "data:image/jpeg;base64,AAAA"
	image, ok := ExtractToolResultImage(dataURL)
	if !ok || image.DataURL != dataURL || !strings.Contains(image.Summary, "image/jpeg") {
		t.Fatalf("bare data URL not detected: %#v ok=%v", image, ok)
	}
	if !IsInlineImageDataURL(dataURL) || IsInlineImageDataURL("not-an-image") {
		t.Fatal("IsInlineImageDataURL classification wrong")
	}
	if got := ResolveToolResultImageMaxBytes(map[string]interface{}{ToolResultImageMaxBytesConfigKey: 12345}); got != 12345 {
		t.Fatalf("config image cap not honoured: %d", got)
	}
	t.Setenv(ToolResultImageMaxBytesEnvKey, "4321")
	if got := ResolveToolResultImageMaxBytes(nil); got != 4321 {
		t.Fatalf("env image cap not honoured: %d", got)
	}
}
