package chats

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestTranscriptScansAreProjected is the lint rule of ci#1284: every
// transcript-tail scan in this package has to select a projection
// (messageTailColumns / messageListColumns) instead of the full `messages` row.
//
// `messages.content` (bytea) and `messages.reasoning` (jsonb) are the two
// largest columns and both live in TOAST, so an unprojected `Find(&messages)`
// detoasts megabytes per request on the hot read paths (message list,
// action-tasks batch, status tail, pending-confirmation scans, interrupt
// handling). A plain `Find(&messages)` is the shape that regresses silently -
// it still works, it is just slow - so it is caught here rather than in
// production.
//
// The check is deliberately syntactic and local: it looks at the statement the
// call belongs to (the call plus the lines above it up to a blank line or the
// start of the enclosing block) for a `Select(`. Queries that legitimately need
// the full row (attachment download, share export) do not read `[]Message`
// here; if one ever does, project explicitly and add it below.
func TestTranscriptScansAreProjected(t *testing.T) {
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatalf("failed to list package files: %v", err)
	}

	// Message variables that hold a transcript tail. `chat`, `user` and the
	// other entity scans are not covered: they read small rows.
	transcriptVars := []string{"Find(&messages)", "Find(&msgs)", "Find(&messageRows)"}

	var violations []string
	for _, file := range files {
		if strings.HasSuffix(file, "_test.go") {
			continue
		}
		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("failed to read %s: %v", file, err)
		}
		lines := strings.Split(string(raw), "\n")
		for index, line := range lines {
			if strings.HasPrefix(strings.TrimSpace(line), "//") {
				continue
			}
			matches := false
			for _, needle := range transcriptVars {
				if strings.Contains(line, needle) {
					matches = true
					break
				}
			}
			if !matches {
				continue
			}
			if !statementSelectsProjection(lines, index) {
				violations = append(violations, file+":"+itoa(index+1)+": "+strings.TrimSpace(line))
			}
		}
	}

	if len(violations) > 0 {
		t.Fatalf("transcript scans without a Select projection (ci#1284), use "+
			"DB.Select(messageTailColumns) instead of the full row:\n%s",
			strings.Join(violations, "\n"))
	}
}

// statementSelectsProjection reports whether the GORM chain ending on line
// `call` starts a projection, i.e. carries a Select( before the terminal Find.
func statementSelectsProjection(lines []string, call int) bool {
	for index := call; index >= 0; index-- {
		line := lines[index]
		if strings.Contains(line, "Select(") {
			return true
		}
		// A blank line or a new statement ends the chain.
		if index != call && (strings.TrimSpace(line) == "" || strings.HasPrefix(strings.TrimSpace(line), "//")) {
			return false
		}
		if index != call && strings.Contains(line, ":= ") && !strings.Contains(line, "(") {
			return false
		}
	}
	return false
}

// itoa is a tiny strconv.Itoa so the failure message stays allocation-cheap and
// the import list stays short.
func itoa(value int) string {
	if value == 0 {
		return "0"
	}
	var digits []byte
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}
