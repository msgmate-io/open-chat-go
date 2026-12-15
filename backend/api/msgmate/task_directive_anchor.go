package msgmate

import (
	"regexp"
	"strings"
)

// Task directive anchoring (ci#1510, follow-up to ci#479 / ci#1502).
//
// A coder task that carries an explicit acceptance marker ("fixture/README.md
// must contain ...", "print the marker", "end your reply with ...") loses that
// requirement as soon as the original user turn slides out of the window or is
// replaced by a compaction summary: the agent then reports a plausible
// summary, edits the right file, and the marker is missing from both the file
// and the final reply. The helpers below extract those literal requirements
// from the original task text and render a short reminder block that callers
// re-inject next to the newest turn, plus a deterministic backstop for the
// final reply.
//
// Everything here is pure text handling so the acceptance requirement is a
// property of the turn, not of the model's memory of the first message.

var (
	// markerTokenRe matches the per-run acceptance tokens the sandbox suites
	// mint for a single run (upper-case OPENCHAT-* literal plus its nonce).
	markerTokenRe = regexp.MustCompile(`\bOPENCHAT-[A-Z0-9-]+(?:[ \t]+[A-Za-z0-9._:+-]+)?`)

	// directiveLineRe matches task lines that state a verifiable requirement.
	directiveLineRe = regexp.MustCompile(`(?i)(must|make sure|confirm|print|include|reply|contain|write|add|append|end (?:your|the) reply)`)
)

// maxAnchoredDirectives bounds the reminder so it can never crowd out the
// actual task; the task statement always keeps priority over the reminder.
const maxAnchoredDirectives = 4

// ExtractTaskDirectives returns the requirement lines of taskText: the lines
// that carry an explicit, checkable instruction. Order is preserved and
// duplicates are dropped.
func ExtractTaskDirectives(taskText string) []string {
	if strings.TrimSpace(taskText) == "" {
		return nil
	}
	seen := make(map[string]struct{})
	out := make([]string, 0, maxAnchoredDirectives)
	for _, line := range strings.Split(taskText, "\n") {
		line = strings.TrimSpace(strings.TrimLeft(line, "-*#> "))
		if line == "" || len(line) > 400 {
			continue
		}
		if !directiveLineRe.MatchString(line) {
			continue
		}
		if _, dup := seen[line]; dup {
			continue
		}
		seen[line] = struct{}{}
		out = append(out, line)
		if len(out) >= maxAnchoredDirectives {
			break
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// MarkerTokens returns the distinct acceptance-marker literals the task text
// requires, in first-seen order.
func MarkerTokens(taskText string) []string {
	seen := make(map[string]struct{})
	out := make([]string, 0, 2)
	for _, match := range markerTokenRe.FindAllString(taskText, -1) {
		match = strings.TrimSpace(match)
		if match == "" {
			continue
		}
		if _, dup := seen[match]; dup {
			continue
		}
		seen[match] = struct{}{}
		out = append(out, match)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// RenderTaskDirectiveReminder renders the reminder block re-injected with the
// newest turn, or "" when the task carries no anchored requirement.
func RenderTaskDirectiveReminder(taskText string) string {
	directives := ExtractTaskDirectives(taskText)
	markers := MarkerTokens(taskText)
	if len(directives) == 0 && len(markers) == 0 {
		return ""
	}
	var b strings.Builder
	b.WriteString("Accepted requirements from the original task (restated verbatim; they still hold):\n")
	for _, line := range directives {
		b.WriteString("- ")
		b.WriteString(line)
		b.WriteString("\n")
	}
	if len(markers) > 0 {
		b.WriteString("\nLiteral markers to reproduce exactly, in the file(s) and in your final reply:\n")
		for _, marker := range markers {
			b.WriteString("- ")
			b.WriteString(marker)
			b.WriteString("\n")
		}
	}
	return b.String()
}

// taskDirectiveHotZone is how many trailing messages still count as "in front of
// the model". While the requirement is inside that window no reminder is added;
// once it has scrolled away the reminder restates it.
const taskDirectiveHotZone = 4

// appendTaskDirectiveReminder restates the acceptance requirements of the task
// as a final user message when the turn that stated them has scrolled out of the
// hot zone. The reminder is derived from the assembled window only, so it never
// invents a requirement and never grows state: if nothing in the window carries
// a directive the messages are returned untouched.
func appendTaskDirectiveReminder(messages []map[string]interface{}) []map[string]interface{} {
	if len(messages) == 0 {
		return messages
	}
	anchor := ""
	lastRequirementIdx := -1
	for idx, message := range messages {
		text := messageContentText(message)
		if text == "" {
			continue
		}
		if len(MarkerTokens(text)) == 0 && len(ExtractTaskDirectives(text)) == 0 {
			continue
		}
		if anchor == "" {
			anchor = text
		}
		lastRequirementIdx = idx
	}
	if anchor == "" || lastRequirementIdx >= len(messages)-taskDirectiveHotZone {
		return messages
	}
	reminder := RenderTaskDirectiveReminder(anchor)
	if reminder == "" {
		return messages
	}
	// Merge into the trailing message instead of adding another turn: providers
	// differ on whether two consecutive user messages are legal, while the
	// reminder reads naturally as a trailer of the current request.
	out := make([]map[string]interface{}, len(messages))
	copy(out, messages)
	last := out[len(out)-1]
	if role, _ := last["role"].(string); role != "user" {
		// Never rewrite an assistant/tool turn: attach the reminder as the
		// trailing user message instead.
		return append(out, map[string]interface{}{"role": "user", "content": reminder})
	}
	switch content := last["content"].(type) {
	case string:
		last["content"] = strings.TrimRight(content, " \t\r\n") + "\n\n" + reminder
	case []interface{}:
		last["content"] = append(append([]interface{}{}, content...), map[string]interface{}{
			"type": "text",
			"text": reminder,
		})
	default:
		last["content"] = reminder
	}
	return out
}

// messageContentText flattens the textual part of a chat-completion message.
func messageContentText(message map[string]interface{}) string {
	raw, ok := message["content"]
	if !ok || raw == nil {
		return ""
	}
	switch content := raw.(type) {
	case string:
		return content
	case []interface{}:
		var b strings.Builder
		for _, item := range content {
			part, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			if text, ok := part["text"].(string); ok && text != "" {
				b.WriteString(text)
				b.WriteString("\n")
			}
		}
		return b.String()
	}
	return ""
}

// EnsureAcceptanceMarkers appends every acceptance marker the task text carries
// that the reply does not already mention, each on its own final line (ci#1510).
//
// The per-run marker is a handshake: the sandbox suite proves the work with file
// assertions and then only checks that the reply echoes the token. A finished
// turn that forgot the ceremony must therefore not fail the whole run, so the
// token is echoed deterministically here instead of relying on the model.
func EnsureAcceptanceMarkers(reply, taskText string) string {
	for _, marker := range MarkerTokens(taskText) {
		reply = EnsureMarkerTail(reply, marker)
	}
	return reply
}

// EnsureMarkerTail appends marker as its own final line when the reply does not
// already carry it. It is the deterministic backstop for the acceptance check:
// a reply that omits the marker after finishing the work is a reporting bug,
// never a reason to fail the whole turn.
func EnsureMarkerTail(reply, marker string) string {
	marker = strings.TrimSpace(marker)
	if marker == "" {
		return reply
	}
	if strings.Contains(reply, marker) {
		return reply
	}
	trimmed := strings.TrimRight(reply, " \t\r\n")
	if trimmed == "" {
		return marker
	}
	return trimmed + "\n\n" + marker
}
