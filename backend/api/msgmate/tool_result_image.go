package msgmate

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// Tool-result inline images.
//
// A tool may return a JSON payload that carries an inline image (for example
// computer_use_screenshot returns `{"content": "...", "image": {"data_url":
// "data:image/png;base64,..."}}`). Replaying that payload as a plain `tool`
// message string is useless to a vision model: the base64 blob is not an image
// part, and the per-tool/context byte caps (2000 chars in the model context,
// 16000 persisted) truncate it into invalid garbage before the provider ever
// sees it.
//
// The helpers in this file detect the data-URL shape and convert such a result
// into OpenAI-compatible multimodal tool-message content parts:
//
//	[
//	  {"type": "text", "text": "<short summary>"},
//	  {"type": "image_url", "image_url": {"url": "data:image/...;base64,..."}}
//	]
//
// Inline images are governed by a separate byte budget (ToolResultImageMaxBytes,
// configurable through the chat config key tool_result_image_max_bytes and the
// OCI_MSGMATE_CODER_TOOL_RESULT_IMAGE_MAX_BYTES env override), never by the
// text result byte caps. An image over that budget is omitted with an explicit
// note instead of being cut in half.
const (
	// DefaultToolResultImageMaxBytes is the default cap for one inline image
	// data URL attached to a tool message. computer_use_screenshot caps its
	// encoded image at 512 KiB (~700 KiB base64), so a 1 MiB data-URL budget
	// accepts every inline screenshot while still bounding request growth.
	DefaultToolResultImageMaxBytes = 1024 * 1024

	// ToolResultImageMaxBytesEnvKey overrides DefaultToolResultImageMaxBytes.
	ToolResultImageMaxBytesEnvKey = "OCI_MSGMATE_CODER_TOOL_RESULT_IMAGE_MAX_BYTES"

	// ToolResultImageMaxBytesConfigKey is the per-chat shared-config key.
	ToolResultImageMaxBytesConfigKey = "tool_result_image_max_bytes"

	// ToolResultImageSummaryMaxRunes bounds the text summary that accompanies
	// an image part (or replaces an omitted image).
	ToolResultImageSummaryMaxRunes = 1200

	// inlineImageOmittedMarker is kept as a stable prefix so tests and logs can
	// identify the explicit fallback note.
	inlineImageOmittedMarker = "[inline image omitted:"
)

// ToolResultImage is the extracted inline image of one tool result.
type ToolResultImage struct {
	// DataURL is the full `data:image/...;base64,...` URL.
	DataURL string
	// Summary is a short text description of the result (never the base64).
	Summary string
}

// ResolveToolResultImageMaxBytes resolves the inline-image byte budget from the
// per-chat config, then the deployment env, then the compiled-in default. A
// non-positive or unparsable value keeps the previous layer (a zero env value
// disables the cap, matching the other result caps).
func ResolveToolResultImageMaxBytes(config map[string]interface{}) int {
	return resolveToolResultImageMaxBytes(config, os.Getenv)
}

func resolveToolResultImageMaxBytes(config map[string]interface{}, getenv func(string) string) int {
	limit := DefaultToolResultImageMaxBytes
	if config != nil {
		if raw, exists := config[ToolResultImageMaxBytesConfigKey]; exists && raw != nil {
			if parsed, ok := positiveIntFromValue(raw); ok {
				limit = parsed
			}
		}
	}
	if getenv == nil {
		getenv = os.Getenv
	}
	if raw := strings.TrimSpace(getenv(ToolResultImageMaxBytesEnvKey)); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			if parsed == 0 {
				limit = 0
			} else if parsed > 0 {
				limit = parsed
			}
		}
	}
	return limit
}

func inlineImageBudgetForLimits(limits ToolResultLimits) int {
	if limits.MaxInlineImageBytes > 0 {
		return limits.MaxInlineImageBytes
	}
	return ResolveToolResultImageMaxBytes(nil)
}

// IsInlineImageDataURL reports whether s is a base64 image data URL.
func IsInlineImageDataURL(s string) bool {
	trimmed := strings.TrimSpace(s)
	if !strings.HasPrefix(trimmed, "data:image/") {
		return false
	}
	return strings.Contains(trimmed, ";base64,")
}

// ExtractToolResultImage detects an inline image in a tool result string. It
// accepts a bare `data:image/...;base64,...` URL as well as JSON payloads that
// carry the URL under `image.data_url` (the computer_use shape), `image_url`,
// `data_url`, or nested equivalents.
func ExtractToolResultImage(result string) (ToolResultImage, bool) {
	trimmed := strings.TrimSpace(result)
	if trimmed == "" {
		return ToolResultImage{}, false
	}
	if !strings.Contains(trimmed, "data:image/") {
		return ToolResultImage{}, false
	}
	if IsInlineImageDataURL(trimmed) {
		return ToolResultImage{
			DataURL: trimmed,
			Summary: summarizeInlineImageDataURL(trimmed),
		}, true
	}
	if trimmed[0] != '{' {
		return ToolResultImage{}, false
	}
	var decoded interface{}
	if err := json.Unmarshal([]byte(trimmed), &decoded); err != nil {
		return ToolResultImage{}, false
	}
	object, ok := decoded.(map[string]interface{})
	if !ok {
		return ToolResultImage{}, false
	}
	dataURL := findInlineImageDataURL(object)
	if dataURL == "" {
		return ToolResultImage{}, false
	}
	return ToolResultImage{
		DataURL: dataURL,
		Summary: summarizeToolResultImage(object, dataURL),
	}, true
}

func findInlineImageDataURL(value interface{}) string {
	switch typed := value.(type) {
	case string:
		if IsInlineImageDataURL(typed) {
			return strings.TrimSpace(typed)
		}
	case map[string]interface{}:
		// Check the common provider/tool result keys first so the choice is
		// deterministic when a payload has more than one candidate.
		for _, key := range []string{"data_url", "dataUrl", "image_url", "imageUrl", "url", "image"} {
			if raw, ok := typed[key]; ok {
				if found := findInlineImageDataURL(raw); found != "" {
					return found
				}
			}
		}
		for key, raw := range typed {
			if key == "content" || key == "text" || key == "description" {
				continue
			}
			if found := findInlineImageDataURL(raw); found != "" {
				return found
			}
		}
	case []interface{}:
		for _, item := range typed {
			if found := findInlineImageDataURL(item); found != "" {
				return found
			}
		}
	}
	return ""
}

func summarizeInlineImageDataURL(dataURL string) string {
	mimeType := "image"
	size := 0
	if idx := strings.Index(dataURL, ";base64,"); idx > 0 {
		mimeType = strings.TrimPrefix(dataURL[:idx], "data:")
		payload := dataURL[idx+len(";base64,"):]
		size = base64.StdEncoding.DecodedLen(len(payload))
	}
	if mimeType == "" {
		mimeType = "image"
	}
	return fmt.Sprintf("Tool returned an inline image (%s, ~%d bytes) attached as an image_url part.", mimeType, size)
}

func summarizeToolResultImage(object map[string]interface{}, dataURL string) string {
	if content, ok := object["content"].(string); ok {
		if summary := strings.TrimSpace(sanitizeInlineDataURLs(content)); summary != "" {
			return clipForContext(summary, ToolResultImageSummaryMaxRunes)
		}
	}
	clean := make(map[string]interface{}, len(object))
	for key, value := range object {
		switch key {
		case "image", "image_url", "data_url":
			continue
		}
		if text, ok := value.(string); ok && IsInlineImageDataURL(text) {
			continue
		}
		clean[key] = value
	}
	if len(clean) > 0 {
		if encoded, err := json.Marshal(clean); err == nil && len(encoded) > 0 {
			summary := strings.TrimSpace(sanitizeInlineDataURLs(string(encoded)))
			if summary != "" && summary != "{}" {
				return clipForContext(summary, ToolResultImageSummaryMaxRunes)
			}
		}
	}
	return summarizeInlineImageDataURL(dataURL)
}

// sanitizeInlineDataURLs replaces any embedded base64 image data URL with a
// short placeholder so a summary can never accidentally carry the blob.
func sanitizeInlineDataURLs(s string) string {
	if !strings.Contains(s, "data:image/") {
		return s
	}
	for {
		start := strings.Index(s, "data:image/")
		if start < 0 {
			return s
		}
		comma := strings.Index(s[start:], ",")
		if comma < 0 {
			return s[:start] + "[inline image]"
		}
		end := start + comma + 1
		for end < len(s) && !isDataURLTerminator(s[end]) {
			end++
		}
		s = s[:start] + "[inline image]" + s[end:]
	}
}

func isDataURLTerminator(b byte) bool {
	switch b {
	case ' ', '\t', '\r', '\n', '"', '\'', '<', '>', ')', ']', '}':
		return true
	}
	return false
}

// InlineImageToolResultContent converts a tool result into the model-facing
// content value. Non-image results are returned unchanged as a string. An
// image result becomes a text summary + image_url content-part list, unless its
// data URL exceeds maxDataURLBytes (0 disables the cap), in which case it
// falls back to the text summary plus an explicit omission note.
func InlineImageToolResultContent(result string, maxDataURLBytes int) (content interface{}, attached bool) {
	image, ok := ExtractToolResultImage(result)
	if !ok {
		return result, false
	}
	if maxDataURLBytes <= 0 || len(image.DataURL) <= maxDataURLBytes {
		return []map[string]interface{}{
			{
				"type": "text",
				"text": image.Summary,
			},
			{
				"type": "image_url",
				"image_url": map[string]interface{}{
					"url": image.DataURL,
				},
			},
		}, true
	}
	return fmt.Sprintf(
		"%s\n%s %d bytes of inline image data exceeds the %d-byte inline image cap; the image was not attached.]",
		image.Summary, inlineImageOmittedMarker, len(image.DataURL), maxDataURLBytes,
	), false
}

// contentPartsOf returns a message's content-part list in the typed form
// regardless of whether it was built in-process ([]map[string]interface{}) or
// decoded from JSON ([]interface{}).
func contentPartsOf(message map[string]interface{}) []map[string]interface{} {
	switch content := message["content"].(type) {
	case []map[string]interface{}:
		return content
	case []interface{}:
		parts := make([]map[string]interface{}, 0, len(content))
		for _, entry := range content {
			if part, ok := entry.(map[string]interface{}); ok {
				parts = append(parts, part)
			}
		}
		return parts
	}
	return nil
}

func contentPartIsImage(part map[string]interface{}) bool {
	partType, _ := part["type"].(string)
	if strings.EqualFold(strings.TrimSpace(partType), "image_url") {
		return true
	}
	if strings.EqualFold(strings.TrimSpace(partType), "input_image") {
		return true
	}
	if _, ok := part["image_url"]; ok {
		return true
	}
	return false
}

func contentPartsImageURL(part map[string]interface{}) string {
	switch raw := part["image_url"].(type) {
	case string:
		return strings.TrimSpace(raw)
	case map[string]interface{}:
		if url, ok := raw["url"].(string); ok {
			return strings.TrimSpace(url)
		}
	}
	if url, ok := part["url"].(string); ok {
		return strings.TrimSpace(url)
	}
	return ""
}

func contentPartsText(parts []map[string]interface{}) string {
	texts := make([]string, 0, len(parts))
	for _, part := range parts {
		if text, ok := part["text"].(string); ok && strings.TrimSpace(text) != "" {
			texts = append(texts, strings.TrimSpace(text))
		}
	}
	return strings.Join(texts, "\n")
}

func contentPartsHaveImage(parts []map[string]interface{}) bool {
	for _, part := range parts {
		if contentPartIsImage(part) {
			return true
		}
	}
	return false
}

func firstContentPartsImageURL(parts []map[string]interface{}) string {
	for _, part := range parts {
		if contentPartIsImage(part) {
			if url := contentPartsImageURL(part); url != "" {
				return url
			}
		}
	}
	return ""
}

// sanitizeImageContentParts enforces the inline image budget on an existing
// multimodal message. It returns the (possibly text fallback) content and
// whether anything changed.
func sanitizeImageContentParts(parts []map[string]interface{}, maxDataURLBytes int) (interface{}, bool) {
	if !contentPartsHaveImage(parts) {
		return parts, false
	}
	maxBytes := maxDataURLBytes
	if maxBytes < 0 {
		maxBytes = ResolveToolResultImageMaxBytes(nil)
	}
	for _, part := range parts {
		if !contentPartIsImage(part) {
			continue
		}
		dataURL := contentPartsImageURL(part)
		if maxBytes > 0 && len(dataURL) > maxBytes {
			text := contentPartsText(parts)
			if text == "" {
				text = summarizeInlineImageDataURL(dataURL)
			}
			return fmt.Sprintf(
				"%s\n%s %d bytes of inline image data exceeds the %d-byte inline image cap; the image was removed.]",
				text, inlineImageOmittedMarker, len(dataURL), maxBytes,
			), true
		}
	}
	return parts, false
}

// stripInlineImagesForProviderRetry rewrites every tool message that carries an
// image part back to a text summary with an explicit note, so a provider that
// rejects multimodal tool messages can still complete the turn.
func stripInlineImagesForProviderRetry(messages []map[string]interface{}, reason string) ([]map[string]interface{}, bool) {
	if len(messages) == 0 {
		return messages, false
	}
	reason = strings.TrimSpace(reason)
	if len(reason) > 240 {
		reason = headOfString(reason, 240) + "..."
	}
	out := make([]map[string]interface{}, len(messages))
	copy(out, messages)
	changed := false
	for i, message := range out {
		if roleOf(message) != "tool" {
			continue
		}
		parts := contentPartsOf(message)
		if !contentPartsHaveImage(parts) {
			continue
		}
		text := contentPartsText(parts)
		if text == "" {
			text = "Tool returned an inline image, omitted after the provider rejected inline image tool content."
		}
		note := fmt.Sprintf("%s the provider rejected inline image tool content", inlineImageOmittedMarker)
		if reason != "" {
			note += " (" + reason + ")"
		}
		note += ".]"
		clone := make(map[string]interface{}, len(message))
		for key, value := range message {
			clone[key] = value
		}
		clone["content"] = text + "\n" + note
		out[i] = clone
		changed = true
	}
	return out, changed
}

func messagesContainInlineToolImages(messages []map[string]interface{}) bool {
	for _, message := range messages {
		if roleOf(message) != "tool" {
			continue
		}
		if contentPartsHaveImage(contentPartsOf(message)) {
			return true
		}
	}
	return false
}

// isInlineImageRejectedError reports whether a pre-stream provider error is a
// client-side rejection of multimodal image content (model without vision,
// provider that only accepts string tool content, etc).
func isInlineImageRejectedError(err error) bool {
	if err == nil {
		return false
	}
	var providerErr *ProviderRequestError
	if !errors.As(err, &providerErr) {
		return false
	}
	switch providerErr.StatusCode {
	case 400, 413, 415, 422:
	default:
		return false
	}
	body := strings.ToLower(providerErr.Body)
	if strings.Contains(body, "maximum context length") || strings.Contains(body, "context length") || strings.Contains(body, "context_length") {
		return false
	}
	markers := []string{"image_url", "image", "multimodal", "content part", "content_part", "vision"}
	for _, marker := range markers {
		if strings.Contains(body, marker) {
			return true
		}
	}
	return false
}

// InlineImageMaxBytesForLimits exposes the inline image budget of resolved
// tool-result limits (used by tests and callers outside this file).
func InlineImageMaxBytesForLimits(limits ToolResultLimits) int {
	return inlineImageBudgetForLimits(limits)
}
