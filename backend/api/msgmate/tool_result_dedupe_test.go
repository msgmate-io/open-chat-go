package msgmate

import (
	"strconv"
	"strings"
	"testing"
)

// bigBody builds a realistic multi-line file body: the de-duplication only
// replaces a result when the digest is actually smaller than the body it
// replaces, so the tests use file-sized results, not one-liners.
func bigBody(prefix string, lines int) string {
	var builder strings.Builder
	for i := 1; i <= lines; i++ {
		builder.WriteString(prefix + " " + strconv.Itoa(i) + ": func handler" + strconv.Itoa(i) + "(ctx context.Context) error {\n\treturn nil\n}\n")
	}
	return builder.String()
}

// readCall builds a succeeded coder_read call for the de-duplication tests.
func readCall(path, arguments, result string) executedToolCall {
	if arguments == "" {
		arguments = `{"path":"` + path + `"}`
	}
	return executedToolCall{
		name:      "coder_read",
		arguments: arguments,
		result:    result,
		status:    ToolCallStatusSucceeded,
	}
}

// TestToolResultDedupeUnchangedReadDigest is the ci#1362 acceptance case: a
// repeated read of an unchanged file returns a digest instead of the body.
func TestToolResultDedupeUnchangedReadDigest(t *testing.T) {
	state := newToolResultDedupe("chat-unchanged")
	body := bigBody("package main", 40)
	sha := toolResultContentHash(body)

	state.beginTurn()
	first, replaced := state.Rewrite(readCall("main.go", "", body))
	if replaced {
		t.Fatalf("first delivery must not be replaced by a digest")
	}
	if first != body {
		t.Fatalf("first delivery must be verbatim")
	}

	state.beginTurn()
	second, replaced := state.Rewrite(readCall("main.go", "", body))
	if !replaced {
		t.Fatalf("a repeated unchanged read must be replaced by a digest")
	}
	if strings.Contains(second, "func handler7(") {
		t.Fatalf("digest must not repeat the body, got %q", second)
	}
	for _, want := range []string{"main.go", "unchanged", "turn", sha} {
		if !strings.Contains(second, want) {
			t.Fatalf("digest %q is missing %q", second, want)
		}
	}
	if len(second) >= len(body)/2 {
		t.Fatalf("digest (%d chars) must be much shorter than the body (%d chars)", len(second), len(body))
	}
	stats := state.Stats()
	if stats.Deduped != 1 || stats.SavedChars <= 0 || stats.SavedTokens <= 0 {
		t.Fatalf("expected one de-duplicated result with a saving, got %+v", stats)
	}
}

// TestToolResultDedupeChangedReadReturnsDelta covers the second acceptance
// case: a changed file returns the delta and refreshes the recorded hash.
func TestToolResultDedupeChangedReadReturnsDelta(t *testing.T) {
	state := newToolResultDedupe("chat-changed")
	before := bigBody("package cfg", 40)
	after := strings.Replace(before, "handler7(", "handler7Renamed(", 1)
	if before == after {
		t.Fatalf("test setup: the body must change")
	}
	oldSha := toolResultContentHash(before)
	newSha := toolResultContentHash(after)

	state.beginTurn()
	state.Rewrite(readCall("cfg.go", "", before))

	state.beginTurn()
	delta, replaced := state.Rewrite(readCall("cfg.go", "", after))
	if !replaced {
		t.Fatalf("a read of a changed file must be replaced by a delta")
	}
	if !strings.Contains(delta, "handler7Renamed(") {
		t.Fatalf("delta must carry the added line, got %q", delta)
	}
	if strings.Contains(delta, "func handler1(") {
		t.Fatalf("delta must not re-send unchanged leading lines, got %q", delta)
	}
	if !strings.Contains(delta, newSha) {
		t.Fatalf("delta must carry the new hash %q, got %q", newSha, delta)
	}
	if len(delta) >= len(after)/2 {
		t.Fatalf("delta (%d chars) must be much shorter than the body (%d chars)", len(delta), len(after))
	}

	// The hash was refreshed, so a further unchanged read is a plain digest of
	// the new content and not another delta.
	state.beginTurn()
	again, replaced := state.Rewrite(readCall("cfg.go", "", after))
	if !replaced || !strings.Contains(again, newSha) {
		t.Fatalf("expected an unchanged digest carrying the new hash, got %q (replaced=%v)", again, replaced)
	}
	if strings.Contains(again, oldSha) {
		t.Fatalf("the stale hash must be gone, got %q", again)
	}
}

// TestToolResultDedupeFullEscapeHatch covers the `full=true` escape hatch and
// that the control argument does not fragment the de-duplication key.
func TestToolResultDedupeFullEscapeHatch(t *testing.T) {
	state := newToolResultDedupe("chat-full")
	body := bigBody("package big", 40)

	state.beginTurn()
	state.Rewrite(readCall("big.go", "", body))
	state.beginTurn()

	refreshed, replaced := state.Rewrite(readCall("big.go", `{"path":"big.go","full":true}`, body))
	if replaced || refreshed != body {
		t.Fatalf("full=true must deliver the whole body again (replaced=%v)", replaced)
	}

	// The body was re-delivered and re-recorded, so the next plain repeat is a
	// digest again - the escape hatch did not create a second key.
	state.beginTurn()
	digest, replaced := state.Rewrite(readCall("big.go", "", body))
	if !replaced || !strings.Contains(digest, "unchanged") {
		t.Fatalf("expected a digest after the full=true refresh, got %q", digest)
	}
}

// TestToolResultDedupeListingWindow covers listing/grep de-duplication and the
// turn window.
func TestToolResultDedupeListingWindow(t *testing.T) {
	state := newToolResultDedupe("chat-listing")
	var builder strings.Builder
	for i := 0; i < 120; i++ {
		builder.WriteString("backend/internal/service/handler" + strconv.Itoa(i) + "_impl.go:" + strconv.Itoa(i+10) + ":\n")
	}
	listing := builder.String()
	call := executedToolCall{
		name:      "coder_grep",
		arguments: `{"pattern":"func ","path":"backend"}`,
		result:    listing,
		status:    ToolCallStatusSucceeded,
	}

	state.beginTurn()
	if _, replaced := state.Rewrite(call); replaced {
		t.Fatalf("first listing delivery must be verbatim")
	}
	state.beginTurn()
	digest, replaced := state.Rewrite(call)
	if !replaced || !strings.Contains(digest, "unchanged") {
		t.Fatalf("an identical listing inside the window must be de-duplicated, got %q", digest)
	}

	// Outside the window the exact result is delivered again.
	for i := 0; i < toolResultDedupeWindowTurns+1; i++ {
		state.beginTurn()
	}
	if out, replaced := state.Rewrite(call); replaced || out != listing {
		t.Fatalf("a listing outside the window must be delivered in full (replaced=%v)", replaced)
	}
}

// TestToolResultDedupeDoesNotHideFailures ensures the rewrite never touches a
// failed, empty or unsupported result.
func TestToolResultDedupeDoesNotHideFailures(t *testing.T) {
	state := newToolResultDedupe("chat-fail")
	failed := executedToolCall{
		name:      "coder_read",
		arguments: `{"path":"missing.go"}`,
		result:    bigBody("error", 40),
		status:    ToolCallStatusFailed,
		error:     "file not found",
	}
	state.beginTurn()
	first, _ := state.Rewrite(failed)
	state.beginTurn()
	second, replaced := state.Rewrite(failed)
	if replaced || first != second {
		t.Fatalf("a failed call must never be replaced by a digest")
	}
	if _, replaced := state.Rewrite(readCall("empty.go", "", "   ")); replaced {
		t.Fatalf("an empty result must not be replaced")
	}
	if _, replaced := state.Rewrite(readCall("other.go", "", bigBody("other", 40))); replaced {
		t.Fatalf("a tool outside the de-duplicated set must be verbatim")
	}
}

// TestToolResultDedupeWindowedReadIsSeparateKey makes sure a targeted
// offset/limit read is not confused with the whole-file read.
func TestToolResultDedupeWindowedReadIsSeparateKey(t *testing.T) {
	state := newToolResultDedupe("chat-window")
	full := bigBody("package w", 40)

	state.beginTurn()
	state.Rewrite(readCall("w.go", `{"path":"w.go"}`, full))
	state.beginTurn()
	windowed, replaced := state.Rewrite(readCall("w.go", `{"path":"w.go","offset":2,"limit":2}`, "b\nc\n"))
	if replaced || windowed != "b\nc\n" {
		t.Fatalf("a windowed read is a different result and must be verbatim, got %q", windowed)
	}
}

// TestToolResultDedupeRegistryIsPerChat proves the bookkeeping is per chat and
// that an empty chat id disables the de-duplication.
func TestToolResultDedupeRegistryIsPerChat(t *testing.T) {
	resetToolResultDedupeRegistry()
	defer resetToolResultDedupeRegistry()

	first := toolResultDedupeForChat("chat-a")
	again := toolResultDedupeForChat("chat-a")
	if first == nil || first != again {
		t.Fatalf("the registry must return one state per chat")
	}
	other := toolResultDedupeForChat("chat-b")
	if other == nil || other == first {
		t.Fatalf("two chats must not share de-duplication state")
	}
	if toolResultDedupeForChat("  ") != nil {
		t.Fatalf("an empty chat id must disable the de-duplication")
	}

	body := bigBody("package x", 40)
	first.beginTurn()
	first.Rewrite(readCall("x.go", "", body))
	other.beginTurn()
	if _, replaced := other.Rewrite(readCall("x.go", "", body)); replaced {
		t.Fatalf("state from another chat must not de-duplicate this one")
	}

	if stats, ok := ToolResultDedupeStatsForChat("chat-a"); !ok || stats.SavedChars != 0 {
		t.Fatalf("chat-a should have no saving yet, got %+v (ok=%v)", stats, ok)
	}
	first.beginTurn()
	if _, replaced := first.Rewrite(readCall("x.go", "", body)); !replaced {
		t.Fatalf("chat-a must de-duplicate its own repeat")
	}
	stats, ok := ToolResultDedupeStatsForChat("chat-a")
	if !ok || stats.Deduped != 1 || stats.SavedTokens <= 0 {
		t.Fatalf("expected the saving to be recorded, got %+v (ok=%v)", stats, ok)
	}
}

// TestToolResultDedupeEvictsOldestEntry bounds the per-chat bookkeeping.
func TestToolResultDedupeEvictsOldestEntry(t *testing.T) {
	state := newToolResultDedupe("chat-evict")
	for i := 0; i < toolResultDedupeMaxEntries+5; i++ {
		state.beginTurn()
		state.Rewrite(readCall("f.go", `{"path":"f.go","offset":`+strconv.Itoa(i)+`}`, "body-"+strconv.Itoa(i)+"\n"))
	}
	state.mu.Lock()
	size := len(state.entries)
	state.mu.Unlock()
	if size > toolResultDedupeMaxEntries {
		t.Fatalf("bookkeeping grew to %d entries, cap is %d", size, toolResultDedupeMaxEntries)
	}
}

// TestToolResultLineDeltaIsBounded keeps a whole-file rewrite from costing as
// much as the body it replaces.
func TestToolResultLineDeltaIsBounded(t *testing.T) {
	before := "old\n"
	var builder strings.Builder
	for i := 0; i < toolResultDedupeDeltaMaxLines*3; i++ {
		builder.WriteString("new line " + strconv.Itoa(i) + "\n")
	}
	delta, added, removed, truncated := toolResultLineDelta(before, builder.String())
	if !truncated {
		t.Fatalf("a huge rewrite must be reported as truncated")
	}
	if added <= toolResultDedupeDeltaMaxLines || removed < 1 {
		t.Fatalf("expected exact counts, got added=%d removed=%d", added, removed)
	}
	if n := strings.Count(delta, "\n"); n > toolResultDedupeDeltaMaxLines+1 {
		t.Fatalf("delta produced %d lines, bound is %d", n, toolResultDedupeDeltaMaxLines)
	}
}
