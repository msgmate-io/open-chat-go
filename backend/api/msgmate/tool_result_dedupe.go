package msgmate

// Tool-result de-duplication (ci#1362).
//
// An agent re-reads the same file several times per task: once to look at it,
// again after a small edit, and again just to re-orient itself. Every repeat
// re-sends the whole body into the conversation, and the provider bills for it
// even though the chat already carries that exact content.
//
// This file de-duplicates the *model-facing* copy of a tool result, per chat:
//
//   - a repeated read of a file whose content did not change is answered with a
//     short digest (`unchanged since turn N`, the content hash and the size)
//     instead of the body again;
//   - a repeated read of a file that *did* change is answered with the delta
//     (a bounded line diff against the body last delivered) and the recorded
//     hash is updated;
//   - `coder_grep` / `coder_list` / `coder_glob` results that are byte-identical
//     to one already delivered within a small turn window are answered with a
//     digest too.
//
// The escape hatch is `full=true` (or `refresh=true`) in the tool arguments: it
// bypasses the lookup for that one call, so the model can always ask for the
// whole body again. Because the control argument is stripped before the call is
// keyed, it does not fragment the de-duplication state either.
//
// The bookkeeping is deliberately stateful per chat (the registry keyed by chat
// id) because the repeat usually happens in a *later* turn of the same chat, not
// inside the round that produced the result.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"backend/logging"
)

const (
	// toolResultDedupeMaxEntries bounds the per-chat bookkeeping, so a long
	// coding session cannot grow it without limit.
	toolResultDedupeMaxEntries = 64

	// toolResultDedupeMaxBodyChars bounds the body kept for computing a delta.
	// A read above this is still de-duplicated, only the delta degrades to
	// "too large, re-issue with full=true".
	toolResultDedupeMaxBodyChars = 200000

	// toolResultDedupeWindowTurns is the window in which a byte-identical
	// listing/grep result is de-duplicated. Outside it the full result is
	// delivered again (the agent may legitimately be re-orienting).
	toolResultDedupeWindowTurns = 8

	// toolResultDedupeDeltaMaxLines and toolResultDedupeDeltaMaxChars bound the
	// delta that replaces a changed body, so a whole-file rewrite cannot become
	// as expensive as the body it replaces.
	toolResultDedupeDeltaMaxLines = 80
	toolResultDedupeDeltaMaxChars = 4000

	// toolResultDedupeShaChars is how much of the hex digest is shown.
	toolResultDedupeShaChars = 12
)

// toolResultDedupeReadTools are the tools whose result is a file body, so a
// repeat is answered with a digest/delta.
var toolResultDedupeReadTools = map[string]bool{
	"coder_read": true,
}

// toolResultDedupeListingTools are the tools whose result is a listing or a
// search result, so only a byte-identical repeat is de-duplicated.
var toolResultDedupeListingTools = map[string]bool{
	"coder_grep": true,
	"coder_list": true,
	"coder_glob": true,
}

// toolResultDedupeEntry is what the chat remembers about one delivered tool
// result: the content hash, the body it delivered (for the next delta) and the
// turn it was delivered at.
type toolResultDedupeEntry struct {
	key string
	// target is the human-readable subject of the result (the file path for a
	// read, a short rendering of the arguments for a listing).
	target string
	sha    string
	body   string
	turn   int
	chars  int
	// bodyTruncated records that the kept body was cut, so a delta can only be
	// offered as "re-issue with full=true".
	bodyTruncated bool
}

// toolResultDedupe holds the per-chat de-duplication state.
type toolResultDedupe struct {
	chatUUID string

	mu          sync.Mutex
	entries     map[string]toolResultDedupeEntry
	turn        int
	deduped     int
	savedChars  int
	lastSavedAt int
}

// ToolResultDedupeStats is the measured effect of the de-duplication on one
// chat: how many results were replaced by a digest/delta and how many characters
// of tool output that kept out of the conversation.
type ToolResultDedupeStats struct {
	Deduped    int `json:"deduped_results"`
	SavedChars int `json:"saved_chars"`
	// SavedTokens is the conservative token estimate of SavedChars, using the
	// same chars-per-token factor as the context budget report.
	SavedTokens int `json:"saved_tokens"`
}

// Metadata renders the stats as JSON-friendly state.
func (s ToolResultDedupeStats) Metadata() map[string]interface{} {
	return map[string]interface{}{
		"deduped_results": s.Deduped,
		"saved_chars":     s.SavedChars,
		"saved_tokens":    s.SavedTokens,
	}
}

var toolResultDedupeRegistry = struct {
	mu     sync.Mutex
	byChat map[string]*toolResultDedupe
}{
	byChat: map[string]*toolResultDedupe{},
}

// toolResultDedupeForChat returns the de-duplication state of a chat, creating
// it on first use. An empty chat id yields nil, which disables de-duplication
// (a caller without chat identity must always get the full result).
func toolResultDedupeForChat(chatUUID string) *toolResultDedupe {
	chatUUID = strings.TrimSpace(chatUUID)
	if chatUUID == "" {
		return nil
	}
	toolResultDedupeRegistry.mu.Lock()
	defer toolResultDedupeRegistry.mu.Unlock()
	if existing, ok := toolResultDedupeRegistry.byChat[chatUUID]; ok {
		return existing
	}
	created := newToolResultDedupe(chatUUID)
	toolResultDedupeRegistry.byChat[chatUUID] = created
	return created
}

// newToolResultDedupe builds an unregistered de-duplication state. It exists for
// tests, which must not leak one chat's entries into the next test.
func newToolResultDedupe(chatUUID string) *toolResultDedupe {
	return &toolResultDedupe{
		chatUUID: chatUUID,
		entries:  map[string]toolResultDedupeEntry{},
	}
}

// resetToolResultDedupeRegistry clears the registry (tests and a chat that is
// rebuilt from scratch).
func resetToolResultDedupeRegistry() {
	toolResultDedupeRegistry.mu.Lock()
	defer toolResultDedupeRegistry.mu.Unlock()
	toolResultDedupeRegistry.byChat = map[string]*toolResultDedupe{}
}

// ToolResultDedupeStatsForChat reports the measured effect of the
// de-duplication on a chat, so a status surface or an operator can read how much
// tool output the digest path kept out of the conversation.
func ToolResultDedupeStatsForChat(chatUUID string) (ToolResultDedupeStats, bool) {
	state := toolResultDedupeForChat(chatUUID)
	if state == nil {
		return ToolResultDedupeStats{}, false
	}
	return state.Stats(), true
}

// Stats returns the measured effect so far.
func (d *toolResultDedupe) Stats() ToolResultDedupeStats {
	if d == nil {
		return ToolResultDedupeStats{}
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return ToolResultDedupeStats{
		Deduped:     d.deduped,
		SavedChars:  d.savedChars,
		SavedTokens: EstimateTokensForChars(d.savedChars),
	}
}

// beginTurn advances the turn counter. It is called once per tool round, so the
// digests can say *when* the content was delivered instead of "earlier".
func (d *toolResultDedupe) beginTurn() {
	if d == nil {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	d.turn++
}

// currentTurn reports the turn counter the next Rewrite call will attribute a
// first delivery to (tests only).
func (d *toolResultDedupe) currentTurn() int {
	if d == nil {
		return 0
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.turn
}

// Rewrite turns one executed tool result into the content that should enter the
// model transcript. It returns the content and whether it replaced the result
// with a digest/delta. Anything it cannot recognise (a failed call, a tool it
// does not de-duplicate, arguments it cannot parse) is returned verbatim, so the
// de-duplication can never hide a result it does not fully understand.
func (d *toolResultDedupe) Rewrite(call executedToolCall) (string, bool) {
	if d == nil {
		return call.result, false
	}
	if call.status == ToolCallStatusFailed || call.error != "" {
		return call.result, false
	}
	name := strings.TrimSpace(call.name)
	isRead := toolResultDedupeReadTools[name]
	isListing := toolResultDedupeListingTools[name]
	if !isRead && !isListing {
		return call.result, false
	}
	// A result the model would not have been charged for anyway (empty) is left
	// alone: there is nothing to save and the digest would be larger.
	trimmedResult := strings.TrimSpace(call.result)
	if trimmedResult == "" {
		return call.result, false
	}
	// A within-turn repeat is already answered by the duplicate-call guard
	// (ci#728), which frames the cached payload explicitly. De-duplicating that
	// frame again would compare a frame against a body and report a bogus
	// delta, so those replays are left to the guard.
	if notice := DuplicateToolCallNotice(name); notice != "" && strings.HasPrefix(trimmedResult, strings.TrimSpace(notice)) {
		return call.result, false
	}

	arguments, full := toolResultDedupeArguments(call.arguments)
	key := toolResultDedupeKey(name, arguments, call.arguments)
	sha := toolResultContentHash(call.result)

	d.mu.Lock()
	defer d.mu.Unlock()

	entry, seen := d.entries[key]
	if full || !seen {
		// Escape hatch (`full=true`), first delivery, or a call the model
		// explicitly wants fresh: remember the delivered body and hand the
		// result through untouched.
		d.remember(key, name, arguments, call.result, sha)
		return call.result, false
	}

	if entry.sha == sha {
		// Identical content. A listing is only de-duplicated inside the window
		// (the agent may legitimately re-orient after a while); a read of an
		// unchanged file always gets the digest, because "you already have this
		// exact body" stays true.
		if isListing && d.turn-entry.turn > toolResultDedupeWindowTurns {
			d.remember(key, name, arguments, call.result, sha)
			return call.result, false
		}
		return d.acceptLocked(call.result, toolResultDedupeUnchangedNotice(name, entry))
	}

	// The content changed since it was delivered. A read gets the delta and
	// refreshes the recorded hash; a listing is a cheap, small result whose
	// value is its current exact shape, so it is delivered in full.
	if !isRead || entry.bodyTruncated {
		d.remember(key, name, arguments, call.result, sha)
		if isRead && entry.bodyTruncated {
			return d.acceptLocked(call.result, toolResultDedupeTruncatedNotice(name, entry, sha))
		}
		return call.result, false
	}

	delta, added, removed, deltaTruncated := toolResultLineDelta(entry.body, call.result)
	digest := toolResultDedupeChangedNotice(name, entry, sha, call.result, added, removed, delta, deltaTruncated)
	d.remember(key, name, arguments, call.result, sha)
	replacement, replaced := d.acceptLocked(call.result, digest)
	if replaced {
		logging.Debugf(
			"Tool result de-duplicated (ci#1362): %s %s changed since turn %d (+%d/-%d lines), delta replaces %d chars",
			name, entry.target, entry.turn, added, removed, len(call.result),
		)
	}
	return replacement, replaced
}

// acceptLocked returns the replacement only when it is smaller than the body it
// replaces; otherwise the verbatim result wins, so the de-duplication can never
// make a result larger than the undeduplicated transcript.
func (d *toolResultDedupe) acceptLocked(original, replacement string) (string, bool) {
	if len(replacement) >= len(original) {
		return original, false
	}
	d.deduped++
	d.savedChars += len(original) - len(replacement)
	return replacement, true
}

// remember stores the delivered body of a key, evicting the oldest entry when
// the per-chat bookkeeping is full.
func (d *toolResultDedupe) remember(key, name string, arguments map[string]interface{}, result, sha string) {
	body := result
	truncated := false
	if len(body) > toolResultDedupeMaxBodyChars {
		body = body[:toolResultDedupeMaxBodyChars]
		truncated = true
	}
	if d.entries == nil {
		d.entries = map[string]toolResultDedupeEntry{}
	}
	d.entries[key] = toolResultDedupeEntry{
		key:           key,
		target:        toolResultDedupeTarget(name, arguments),
		sha:           sha,
		body:          body,
		turn:          d.turn,
		chars:         len(result),
		bodyTruncated: truncated,
	}
	if len(d.entries) <= toolResultDedupeMaxEntries {
		return
	}
	oldestKey := ""
	oldestTurn := 0
	for candidateKey, candidate := range d.entries {
		if oldestKey == "" || candidate.turn < oldestTurn {
			oldestKey = candidateKey
			oldestTurn = candidate.turn
		}
	}
	if oldestKey != "" && oldestKey != key {
		delete(d.entries, oldestKey)
	}
}

// toolResultDedupeArguments parses the call arguments and strips the
// de-duplication control flags. The second return value is the escape hatch: the
// model asked for the whole body again.
func toolResultDedupeArguments(arguments string) (map[string]interface{}, bool) {
	trimmed := strings.TrimSpace(arguments)
	if trimmed == "" {
		return map[string]interface{}{}, false
	}
	parsed := map[string]interface{}{}
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		// Unparsable arguments: no key normalisation, no control flag, and the
		// raw arguments are used as the key instead (see toolResultDedupeKey).
		return nil, false
	}
	full := false
	for _, control := range []string{"full", "refresh"} {
		raw, ok := parsed[control]
		if !ok {
			continue
		}
		delete(parsed, control)
		if flag, isBool := raw.(bool); isBool && flag {
			full = true
		}
	}
	return parsed, full
}

// toolResultDedupeKey builds the identity of one de-duplicable result: the tool
// plus its arguments with sorted keys (encoding/json sorts map keys), minus the
// control flags. A targeted read (offset/limit) is therefore a *different* key
// and always delivers its own window verbatim.
func toolResultDedupeKey(name string, arguments map[string]interface{}, rawArguments string) string {
	if arguments == nil {
		return name + "\x00" + strings.TrimSpace(rawArguments)
	}
	encoded, err := json.Marshal(arguments)
	if err != nil {
		return name + "\x00" + strings.TrimSpace(rawArguments)
	}
	return name + "\x00" + string(encoded)
}

// toolResultDedupeTarget renders the subject of a result for the digest: the
// file path of a read, a compact rendering of the arguments otherwise.
func toolResultDedupeTarget(name string, arguments map[string]interface{}) string {
	if arguments != nil {
		for _, field := range []string{"path", "file", "filepath", "file_path"} {
			if raw, ok := arguments[field].(string); ok && strings.TrimSpace(raw) != "" {
				return strings.TrimSpace(raw)
			}
		}
	}
	encoded, err := json.Marshal(arguments)
	if err != nil || len(encoded) == 0 || string(encoded) == "null" || string(encoded) == "{}" {
		return name
	}
	rendered := string(encoded)
	if len(rendered) > 120 {
		rendered = headOfString(rendered, 117) + "..."
	}
	return rendered
}

// toolResultContentHash is the content hash the digest shows. It is a sha256 of
// the delivered body, truncated to a readable prefix.
func toolResultContentHash(content string) string {
	sum := sha256.Sum256([]byte(content))
	encoded := hex.EncodeToString(sum[:])
	if len(encoded) > toolResultDedupeShaChars {
		return encoded[:toolResultDedupeShaChars]
	}
	return encoded
}

func toolResultLineCount(content string) int {
	trimmed := strings.TrimSuffix(content, "\n")
	if trimmed == "" {
		return 0
	}
	return strings.Count(trimmed, "\n") + 1
}

// toolResultDedupeUnchangedNotice is the digest of an unchanged result.
func toolResultDedupeUnchangedNotice(name string, entry toolResultDedupeEntry) string {
	return fmt.Sprintf(
		"[unchanged] %s %s: unchanged since turn %d (sha256 %s, %d lines, %d chars). "+
			"The full body is already in this conversation; re-issue with full=true "+
			"(or a narrower offset/limit window) only if you really need it again.",
		name, entry.target, entry.turn, entry.sha, toolResultLineCount(entry.body), entry.chars,
	)
}

// toolResultDedupeTruncatedNotice answers a read whose previously delivered body
// was too large to keep for a delta.
func toolResultDedupeTruncatedNotice(name string, entry toolResultDedupeEntry, sha string) string {
	return fmt.Sprintf(
		"[changed] %s %s: changed since turn %d (sha256 %s -> %s, %d chars). "+
			"The body last delivered was too large to diff here; re-issue with full=true "+
			"for the whole body, or read a narrower offset/limit window.",
		name, entry.target, entry.turn, entry.sha, sha, entry.chars,
	)
}

// toolResultDedupeChangedNotice is the digest of a read whose content changed:
// the delta replaces the body, the hash is updated.
func toolResultDedupeChangedNotice(name string, entry toolResultDedupeEntry, sha, result string, added, removed int, delta string, deltaTruncated bool) string {
	header := fmt.Sprintf(
		"[changed] %s %s: changed since turn %d (sha256 %s -> %s, +%d/-%d lines, %d lines, %d chars). "+
			"Delta only; re-issue with full=true for the whole body.",
		name, entry.target, entry.turn, entry.sha, sha, added, removed,
		toolResultLineCount(result), len(result),
	)
	if deltaTruncated {
		return header + "\n\n" + fmt.Sprintf(
			"[delta truncated] only the first %d changed lines / %d chars are shown; "+
				"re-issue with full=true or read a narrower offset/limit window for the rest.",
			toolResultDedupeDeltaMaxLines, toolResultDedupeDeltaMaxChars,
		) + "\n\n" + delta
	}
	return header + "\n\n" + delta
}

// toolResultLineDelta renders the change between the body last delivered and the
// current one as a bounded unified-style hunk. It trims the common head and tail
// first (the usual case: an edit in the middle of a file), so the hunk is small
// and readable; the added/removed line counts are exact for the trimmed region.
func toolResultLineDelta(previous, current string) (string, int, int, bool) {
	prevLines := toolResultSplitLines(previous)
	curLines := toolResultSplitLines(current)

	prefix := 0
	for prefix < len(prevLines) && prefix < len(curLines) && prevLines[prefix] == curLines[prefix] {
		prefix++
	}
	suffix := 0
	for suffix < len(prevLines)-prefix && suffix < len(curLines)-prefix &&
		prevLines[len(prevLines)-1-suffix] == curLines[len(curLines)-1-suffix] {
		suffix++
	}
	removed := prevLines[prefix : len(prevLines)-suffix]
	added := curLines[prefix : len(curLines)-suffix]

	var builder strings.Builder
	fmt.Fprintf(&builder, "@@ %s line %d @@\n", contentLabel(prefix, len(prevLines)), prefix+1)

	truncated := false
	lines := 0
	for _, line := range removed {
		if lines >= toolResultDedupeDeltaMaxLines || builder.Len() >= toolResultDedupeDeltaMaxChars {
			truncated = true
			break
		}
		builder.WriteString("-" + line + "\n")
		lines++
	}
	if !truncated {
		for _, line := range added {
			if lines >= toolResultDedupeDeltaMaxLines || builder.Len() >= toolResultDedupeDeltaMaxChars {
				truncated = true
				break
			}
			builder.WriteString("+" + line + "\n")
			lines++
		}
	}
	if truncated {
		// Never leave a half-written tail: drop everything after the last
		// complete line so the hunk stays readable.
		text := builder.String()
		if idx := strings.LastIndex(text, "\n"); idx >= 0 && idx < len(text)-1 {
			text = text[:idx+1]
		}
		builder.Reset()
		builder.WriteString(text)
	}
	return builder.String(), len(added), len(removed), truncated
}

// contentLabel names where the hunk starts, tolerating a rewrite from line 1.
func contentLabel(prefix, previousLines int) string {
	if prefix == 0 {
		return "from"
	}
	if prefix >= previousLines {
		return "append after"
	}
	return "at"
}

// toolResultSplitLines splits a body into lines without inventing a trailing
// empty line for the usual final newline.
func toolResultSplitLines(content string) []string {
	trimmed := strings.TrimSuffix(content, "\n")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "\n")
}
