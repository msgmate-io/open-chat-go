package msgmate

import (
	"encoding/json"
	"fmt"
	"os"
	"strconv"
	"strings"
)

// ci#1363 (token-efficiency umbrella ci#1357): ci#1283 moved the tool-call
// arguments/results off the hot message row, but the *model context* still
// replayed every historical tool result verbatim. A coder turn rebuilds the
// whole transcript, so the prompt grew with every call and a long task paid for
// every old file dump again on each turn.
//
// The context assembly now compacts tool *results*:
//
//   - the newest ToolContextNewestResultsFull results are replayed verbatim,
//     up to the hard ToolContextResultCapBytes ceiling;
//   - every older result is replaced by a compact one-line summary that keeps
//     the tool name, its target and the first result line, plus a truncation
//     flag, so the model still knows what happened without carrying the blob;
//   - any result (new or old) over the hard cap is elided with
//     ToolContextTruncationMarker appended, which names the remedy: the model
//     hydrates on demand by re-issuing the call with a narrower scope.
//
// The assistant's own `tool_calls` entries - and with them the call ids and
// their arguments - are never rewritten, so tool-call validity (assistant call
// followed by its `tool` result rows) is preserved by construction: the
// compaction only ever replaces the `content` of a `role: "tool"` row.
//
// Measured effect on long coder transcripts (TestCi1363PromptTokensPerTurnDrop,
// 200-line tool results, ~4 bytes per token):
//
//	 10 calls: last-turn prompt 31009 -> 1831 tokens (-94.1%)
//	 40 calls: last-turn prompt 124009 -> 3211 tokens (-97.4%)
//	120 calls: last-turn prompt 373009 -> 6899 tokens (-98.2%)
//
// i.e. the replayed prompt shrinks by roughly two orders of magnitude for a long
// task, and the task-wide (summed over all turns) prompt drops by 97-98%.
const (
	// ToolContextResultCapBytes is the hard per-tool-result ceiling applied
	// when the model context is assembled. It is deliberately much smaller
	// than PersistedToolResultMaxChars (16000): storage keeps a payload big
	// enough for the UI and for an on-demand hydration, while the hot model
	// context only carries what one turn realistically needs. A value of 0 (or
	// a negative one, via the env override below) disables the cap.
	ToolContextResultCapBytes = 2000

	// ToolContextNewestResultsFull is the number of most recent tool results
	// that are replayed verbatim (bounded by the hard cap). Everything older
	// is summarised. Keeping the newest calls complete is what stops the model
	// from re-issuing the call it just made (ci#728).
	ToolContextNewestResultsFull = 3

	// ToolContextTruncationMarker is the explicit flag appended to a result
	// that was elided by the context cap, naming the remedy.
	ToolContextTruncationMarker = "[truncated, call coder_read for the rest]"

	// ToolContextResultCapBytesEnvKey overrides ToolContextResultCapBytes.
	ToolContextResultCapBytesEnvKey = "OCI_MSGMATE_CODER_TOOL_CONTEXT_RESULT_MAX_BYTES"

	// ToolContextNewestResultsFullEnvKey overrides ToolContextNewestResultsFull.
	ToolContextNewestResultsFullEnvKey = "OCI_MSGMATE_CODER_TOOL_CONTEXT_NEWEST_FULL"

	// ToolContextImageCapBytes is the default per-image inline data URL budget
	// for replayed tool messages. It is separate from MaxResultBytes: the text
	// cap never truncates an image part, and an image is either replayed whole
	// or replaced by an explicit omission note.
	ToolContextImageCapBytes = DefaultToolResultImageMaxBytes

	// toolContextSummaryPrefix marks a replayed summary row so both the model
	// and a transcript reader can tell it apart from a live result.
	toolContextSummaryPrefix = "[tool-result summary]"

	// toolContextSummaryResultMaxChars bounds the one-line result excerpt.
	toolContextSummaryResultMaxChars = 160

	// toolContextSummaryTargetMaxChars bounds the target excerpt.
	toolContextSummaryTargetMaxChars = 80
)

// ToolContextLimits is the resolved context-assembly policy for tool results.
type ToolContextLimits struct {
	// MaxResultBytes is the hard per-result ceiling (0 disables the cap).
	MaxResultBytes int `json:"max_result_bytes"`
	// NewestFullResults is how many of the most recent results stay verbatim.
	NewestFullResults int `json:"newest_full_results"`
	// MaxImageBytes is the separate inline-image data URL budget (0 disables
	// the cap).
	MaxImageBytes int `json:"max_image_bytes"`
}

// IsZero reports whether the limits are unset.
func (l ToolContextLimits) IsZero() bool {
	return l.MaxResultBytes == 0 && l.NewestFullResults == 0 && l.MaxImageBytes == 0
}

// Metadata renders the limits for the coder_context report.
func (l ToolContextLimits) Metadata() map[string]interface{} {
	return map[string]interface{}{
		"max_result_bytes":    l.MaxResultBytes,
		"newest_full_results": l.NewestFullResults,
		"max_image_bytes":     l.MaxImageBytes,
		"truncation_marker":   ToolContextTruncationMarker,
	}
}

// defaultToolContextLimits returns the compiled-in defaults.
func defaultToolContextLimits() ToolContextLimits {
	return ToolContextLimits{
		MaxResultBytes:    ToolContextResultCapBytes,
		NewestFullResults: ToolContextNewestResultsFull,
		MaxImageBytes:     ToolContextImageCapBytes,
	}
}

// ResolveToolContextLimits applies the env overrides on top of the defaults. An
// unparsable value keeps the compiled-in default rather than silently removing
// the guard.
func ResolveToolContextLimits(getenv func(string) string) ToolContextLimits {
	limits := defaultToolContextLimits()
	if getenv == nil {
		return limits
	}
	if raw := strings.TrimSpace(getenv(ToolContextResultCapBytesEnvKey)); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			limits.MaxResultBytes = parsed
		}
	}
	if raw := strings.TrimSpace(getenv(ToolContextNewestResultsFullEnvKey)); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil && parsed >= 0 {
			limits.NewestFullResults = parsed
		}
	}
	limits.MaxImageBytes = resolveToolResultImageMaxBytes(nil, getenv)
	return limits
}

// CompactToolResultsForContext rewrites the `tool` rows of a built request so
// only the newest results keep their payload. Assistant, system and user
// messages are returned untouched.
func CompactToolResultsForContext(messages []map[string]interface{}) []map[string]interface{} {
	return compactToolResultsForContext(messages, ResolveToolContextLimits(os.Getenv))
}

// compactToolResultsForContext is CompactToolResultsForContext with explicit
// limits (used by tests and by callers that already resolved them).
func compactToolResultsForContext(messages []map[string]interface{}, limits ToolContextLimits) []map[string]interface{} {
	if len(messages) == 0 {
		return messages
	}
	toolRows := 0
	for _, message := range messages {
		if roleOf(message) == "tool" {
			toolRows++
		}
	}
	if toolRows == 0 {
		return messages
	}
	infos := toolCallInfoByID(messages)
	out := make([]map[string]interface{}, len(messages))
	copy(out, messages)

	seen := 0
	for i := len(out) - 1; i >= 0; i-- {
		if roleOf(out[i]) != "tool" {
			continue
		}
		callID, _ := out[i]["tool_call_id"].(string)
		info := infos[callID]

		content, isStringContent := out[i]["content"].(string)
		var parts []map[string]interface{}
		hasImage := false
		if !isStringContent || strings.TrimSpace(content) == "" {
			parts = contentPartsOf(out[i])
			if len(parts) > 0 {
				hasImage = contentPartsHaveImage(parts)
				content = contentPartsText(parts)
				if strings.TrimSpace(content) == "" && hasImage {
					content = summarizeInlineImageDataURL(firstContentPartsImageURL(parts))
				}
			}
		}

		var replayed string
		if hasImage {
			if strings.HasPrefix(strings.TrimSpace(content), toolContextSummaryPrefix) {
				replayed = capToolResultForContext(content, limits)
			} else if seen < limits.NewestFullResults {
				// The newest inline images stay as multimodal content parts.
				// The text byte cap is deliberately never applied to them; only
				// the separate inline-image budget can turn an oversized image
				// into an explicit text fallback.
				sanitized, changed := sanitizeImageContentParts(parts, limits.MaxImageBytes)
				if !changed {
					seen++
					continue
				}
				fallback, ok := sanitized.(string)
				if !ok {
					seen++
					continue
				}
				replayed = capToolResultForContext(fallback, limits)
			} else {
				// Older image results are replayed as a compact text summary;
				// the base64 blob is never carried into the summary.
				summaryInput := content
				if !strings.Contains(strings.ToLower(summaryInput), "image") {
					summaryInput += " [inline image attached; omitted from the replayed summary]"
				}
				replayed = summarizeToolResultForContext(info.name, info.target, summaryInput, limits)
			}
		} else if strings.HasPrefix(strings.TrimSpace(content), toolContextSummaryPrefix) {
			// Already summarised in an earlier round: keep it as a summary
			// instead of summarising the summary, so a long transcript does not
			// accrete one nested prefix per turn.
			replayed = capToolResultForContext(content, limits)
		} else if seen < limits.NewestFullResults {
			replayed = capToolResultForContext(content, limits)
		} else {
			replayed = summarizeToolResultForContext(info.name, info.target, content, limits)
		}
		seen++
		if isStringContent && replayed == content {
			continue
		}
		replacement := make(map[string]interface{}, len(out[i]))
		for key, value := range out[i] {
			replacement[key] = value
		}
		replacement["content"] = replayed
		out[i] = replacement
	}
	return out
}

// capToolResultForContext enforces the hard per-result ceiling. A result at or
// under the cap passes through untouched; a larger one keeps a head and a tail
// (the tail usually carries the actionable error/summary line) around an
// explicit truncation marker, and the whole replayed value stays within the
// cap.
//
// Everything is measured in runes so the returned payload is always valid
// UTF-8.
func capToolResultForContext(result string, limits ToolContextLimits) string {
	limit := limits.MaxResultBytes
	if limit <= 0 {
		return result
	}
	runes := []rune(result)
	if len(runes) <= limit {
		return result
	}

	total := len(runes)

	// Reserve room for the marker text first so the replayed value can never
	// exceed the cap, then split what is left between a head and a tail (the
	// tail usually carries the actionable error or summary line).
	digits := len(strconv.Itoa(total))
	worstFullNote := fmt.Sprintf("\n\n%s (+%s of %s chars elided)\n\n",
		ToolContextTruncationMarker, strings.Repeat("9", digits), strings.Repeat("9", digits))
	compactNote := "\n" + ToolContextTruncationMarker + "\n"

	split := func(note string) (string, string) {
		budget := limit - len([]rune(note))
		if budget < 0 {
			budget = 0
		}
		headBudget := budget * 3 / 5
		tailBudget := budget - headBudget
		return string(runes[:headBudget]), string(runes[total-tailBudget:])
	}

	if len([]rune(worstFullNote))+16 <= limit {
		budget := limit - len([]rune(worstFullNote))
		elided := total - budget
		if elided < 0 {
			elided = 0
		}
		head, tail := split(fmt.Sprintf("\n\n%s (+%d of %d chars elided)\n\n",
			ToolContextTruncationMarker, elided, total))
		return head + fmt.Sprintf("\n\n%s (+%d of %d chars elided)\n\n",
			ToolContextTruncationMarker, total-len([]rune(head))-len([]rune(tail)), total) + tail
	}
	if len([]rune(compactNote))+2 <= limit {
		head, tail := split(compactNote)
		return head + compactNote + tail
	}
	// The cap is too tight to hold the marker: lead with it so the model still
	// learns that the payload was elided, and keep the rest of the room for the
	// head of the result.
	return clipForContext(ToolContextTruncationMarker+" "+string(runes), limit)
}

// summarizeToolResultForContext renders the compact stand-in for an old tool
// result: tool name, target, a one-line result excerpt, the stored size and -
// when the payload was elided - a truncation flag.
func summarizeToolResultForContext(toolName, target, result string, limits ToolContextLimits) string {
	trimmed := strings.TrimSpace(result)
	firstLine := ""
	if trimmed != "" {
		for _, line := range strings.Split(trimmed, "\n") {
			if collapsed := collapseWhitespaceForContext(line); collapsed != "" {
				firstLine = collapsed
				break
			}
		}
	}
	if firstLine == "" {
		firstLine = "(no output)"
	}
	lineCount := 1
	if trimmed != "" {
		lineCount = strings.Count(trimmed, "\n") + 1
	}

	label := toolLabelForSummary(toolName)
	summary := toolContextSummaryPrefix + " " + label
	if target != "" {
		summary += "(" + clipForContext(target, toolContextSummaryTargetMaxChars) + ")"
	}
	summary += " -> " + clipForContext(firstLine, toolContextSummaryResultMaxChars)
	plural := "s"
	if lineCount == 1 {
		plural = ""
	}
	summary += fmt.Sprintf(" (%d line%s, %d bytes)", lineCount, plural, len(trimmed))
	if limits.MaxResultBytes > 0 {
		if len(trimmed) > limits.MaxResultBytes {
			summary += " " + ToolContextTruncationMarker
		}
		summary = clipForContext(summary, limits.MaxResultBytes)
	}
	return summary
}

// toolLabelForSummary is the tool name a summary row is labelled with.
func toolLabelForSummary(toolName string) string {
	name := strings.TrimSpace(toolName)
	if name == "" {
		return "tool"
	}
	return name
}

// clipForContext shortens s to maxChars runes, marking the cut with an ellipsis.
func clipForContext(s string, maxChars int) string {
	if maxChars <= 0 {
		return ""
	}
	runes := []rune(s)
	if len(runes) <= maxChars {
		return s
	}
	if maxChars <= 3 {
		return string(runes[:maxChars])
	}
	return string(runes[:maxChars-3]) + "..."
}

// collapseWhitespaceForContext squeezes runs of whitespace (including newlines
// from a multi-line command) into single spaces.
func collapseWhitespaceForContext(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// toolCallInfo carries what a summary row needs to know about the call that
// produced a result: the declared tool name and its target.
type toolCallInfo struct {
	name   string
	target string
}

// toolContextTargetArgumentKeys lists, in priority order, the argument names
// that identify the target of a call (what it read, ran or searched).
var toolContextTargetArgumentKeys = []string{
	"path",
	"file_path",
	"file",
	"paths",
	"command",
	"cmd",
	"pattern",
	"query",
	"url",
	"target",
	"chat_uuid",
}

// toolCallInfoByID indexes the assistant's declared tool calls by call id so a
// summarized `tool` row can be labelled with the tool name and target.
func toolCallInfoByID(messages []map[string]interface{}) map[string]toolCallInfo {
	infos := make(map[string]toolCallInfo)
	for _, message := range messages {
		if roleOf(message) != "assistant" {
			continue
		}
		for _, call := range toolCallsFromMessage(message) {
			id := toolCallIDFromMap(call)
			if id == "" {
				continue
			}
			info := toolCallInfo{}
			if function, ok := call["function"].(map[string]interface{}); ok {
				if name, ok := function["name"].(string); ok {
					info.name = strings.TrimSpace(name)
				}
				info.target = toolTargetFromArguments(function["arguments"])
			}
			if info.name == "" {
				if name, ok := call["name"].(string); ok {
					info.name = strings.TrimSpace(name)
				}
			}
			infos[id] = info
		}
	}
	return infos
}

// toolCallsFromMessage returns the tool_calls entries of an OpenAI-style
// message, accepting both the typed and the decoded (JSON) shape.
func toolCallsFromMessage(message map[string]interface{}) []map[string]interface{} {
	switch typed := message["tool_calls"].(type) {
	case []map[string]interface{}:
		return typed
	case []interface{}:
		out := make([]map[string]interface{}, 0, len(typed))
		for _, entry := range typed {
			if converted, ok := entry.(map[string]interface{}); ok {
				out = append(out, converted)
			}
		}
		return out
	default:
		return nil
	}
}

// toolCallIDFromMap reads the declared call id.
func toolCallIDFromMap(call map[string]interface{}) string {
	if id, ok := call["id"].(string); ok {
		return strings.TrimSpace(id)
	}
	return ""
}

// toolTargetFromArguments extracts a compact target from a call's arguments.
// Arguments arrive either as a JSON string (the OpenAI shape) or as a decoded
// map.
func toolTargetFromArguments(raw interface{}) string {
	parsed := map[string]interface{}{}
	switch typed := raw.(type) {
	case string:
		if strings.TrimSpace(typed) == "" {
			return ""
		}
		if err := json.Unmarshal([]byte(typed), &parsed); err != nil {
			return clipForContext(collapseWhitespaceForContext(typed), toolContextSummaryTargetMaxChars)
		}
	case map[string]interface{}:
		parsed = typed
	default:
		return ""
	}
	for _, key := range toolContextTargetArgumentKeys {
		if value, ok := parsed[key].(string); ok && strings.TrimSpace(value) != "" {
			return clipForContext(collapseWhitespaceForContext(value), toolContextSummaryTargetMaxChars)
		}
	}
	return ""
}
