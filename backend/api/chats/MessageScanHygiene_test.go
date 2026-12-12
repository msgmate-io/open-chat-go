package chats

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gorm.io/gorm"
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

// captureWrites registers GORM callbacks that record every INSERT/UPDATE/DELETE
// the given DB issues while the test runs. It is how the "a GET must not write"
// acceptance criterion of ci#1284 is asserted: a read path that writes is a
// regression, but it is invisible in a plain response-code test.
func captureWrites(t *testing.T, DB *gorm.DB) *[]string {
	t.Helper()
	writes := make([]string, 0, 4)

	recorder := func(verb string) func(*gorm.DB) {
		return func(tx *gorm.DB) {
			writes = append(writes, verb+" "+tx.Statement.Table)
		}
	}

	type registration struct {
		prefix   string
		callback func(*gorm.DB, string, func(*gorm.DB)) error
		remove   func(string)
	}
	registrations := []registration{
		{
			prefix: "create",
			callback: func(db *gorm.DB, name string, fn func(*gorm.DB)) error {
				return db.Callback().Create().After("gorm:create").Register(name, fn)
			},
			remove: func(name string) { DB.Callback().Create().Remove(name) },
		},
		{
			prefix: "update",
			callback: func(db *gorm.DB, name string, fn func(*gorm.DB)) error {
				return db.Callback().Update().After("gorm:update").Register(name, fn)
			},
			remove: func(name string) { DB.Callback().Update().Remove(name) },
		},
		{
			prefix: "delete",
			callback: func(db *gorm.DB, name string, fn func(*gorm.DB)) error {
				return db.Callback().Delete().After("gorm:delete").Register(name, fn)
			},
			remove: func(name string) { DB.Callback().Delete().Remove(name) },
		},
	}
	for _, registration := range registrations {
		name := "test:capture_writes_" + registration.prefix
		verb := strings.ToUpper(registration.prefix)
		if err := registration.callback(DB, name, recorder(verb)); err != nil {
			t.Fatalf("failed to register %s write capture: %v", registration.prefix, err)
		}
		remove := registration.remove
		t.Cleanup(func() { remove(name) })
	}

	return &writes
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
