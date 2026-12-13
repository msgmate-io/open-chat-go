package msgmate

import (
	"backend/logging"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"regexp"
	"sort"
	"strings"
)

// Provider prompt caching (ci#1359, umbrella ci#1357) only pays off when the
// *prefix* of a request is byte-identical between the consecutive turns of one
// interaction. Providers key their context cache on a byte prefix, so a single
// per-turn value anywhere before the transcript (a timestamp, a request id, a
// shuffled tool list, a re-assembled system prompt) invalidates the whole cache
// and every turn is billed at full prompt price.
//
// This file makes the layout explicit and enforces it:
//
//	[stable system prompt][stable tool schema][stable repo/workspace context][dynamic transcript]
//
// Anything dynamic that would otherwise sit inside the leading system prompt is
// lifted out of the prefix and re-attached as a trailing user-role note behind
// the transcript, and the tool schema is emitted in a canonical order so a
// re-ordered tools list still produces identical prefix bytes. The resulting
// prefix digest is logged per request so a cache-invalidating regression is
// observable next to the `cached_tokens` accounting.

// dynamicStateNotePrefix heads the trailing note that carries the per-turn
// values lifted out of the cached prefix. The note is a user-role message, not a
// system message, on purpose: OpenAI-compatible gateways are free to hoist a
// system message to the front of the prompt (Anthropic-backed routes concatenate
// their system messages), which would put the per-turn values straight back into
// the cached prefix. A user-role note stays physically behind the transcript.
const dynamicStateNotePrefix = "Per-turn state (deliberately outside the cached prompt prefix):\n"

// promptPrefixDynamicMarkers are case-insensitive substrings that mark a system
// prompt paragraph as carrying a value that changes between turns of the same
// chat. Such a paragraph must never sit inside the cached prefix.
var promptPrefixDynamicMarkers = []string{
	"current time",
	"current date",
	"today's date",
	"todays date",
	"time now",
	"utc now",
	"request id",
	"request_id",
	"session id",
	"session_id",
	"timestamp",
	"generated at",
}

// promptPrefixTimestampPattern matches an RFC3339-ish timestamp on its own, so a
// paragraph that merely embeds "2026-01-02T15:04:05Z" is treated as dynamic even
// when it carries none of the marker words.
var promptPrefixTimestampPattern = regexp.MustCompile(`\b\d{4}-\d{2}-\d{2}[T ]\d{2}:\d{2}:\d{2}`)

// splitDynamicSystemPrompt separates a leading system prompt into its
// cache-stable text and the per-turn paragraphs that must stay out of the cached
// prefix. Paragraphs are the "\n\n"-separated blocks the prompt is assembled
// from; a paragraph is dynamic when it names a volatile value or embeds a
// timestamp. The stable text is returned unchanged (no re-wrapping) so the
// prefix bytes stay identical turn after turn.
func splitDynamicSystemPrompt(systemPrompt string) (string, []string) {
	if strings.TrimSpace(systemPrompt) == "" {
		return systemPrompt, nil
	}
	paragraphs := strings.Split(systemPrompt, "\n\n")
	stable := make([]string, 0, len(paragraphs))
	var dynamic []string
	for _, paragraph := range paragraphs {
		if isDynamicPromptSegment(paragraph) {
			dynamic = append(dynamic, strings.TrimSpace(paragraph))
			continue
		}
		stable = append(stable, paragraph)
	}
	if len(dynamic) == 0 {
		return systemPrompt, nil
	}
	return strings.TrimRight(strings.Join(stable, "\n\n"), "\n"), dynamic
}

// isDynamicPromptSegment reports whether a prompt paragraph carries a per-turn
// value and therefore cannot live in the cached prefix.
func isDynamicPromptSegment(paragraph string) bool {
	trimmed := strings.TrimSpace(paragraph)
	if trimmed == "" {
		return false
	}
	if promptPrefixTimestampPattern.MatchString(trimmed) {
		return true
	}
	lowered := strings.ToLower(trimmed)
	for _, marker := range promptPrefixDynamicMarkers {
		if strings.Contains(lowered, marker) {
			return true
		}
	}
	return false
}

// canonicalizeToolSchemas returns the tool schema in a deterministic order. Tool
// lists are assembled per turn (agent spec, chat config, dynamic and MCP
// snapshots), so their order is not guaranteed across turns; sorting by tool
// function name keeps the prefix bytes — and therefore the provider cache —
// stable without changing the tool set the model sees.
func canonicalizeToolSchemas(tools []interface{}) []interface{} {
	if len(tools) < 2 {
		return tools
	}
	sorted := make([]interface{}, len(tools))
	copy(sorted, tools)
	sort.SliceStable(sorted, func(i, j int) bool {
		return toolSortKey(sorted[i]) < toolSortKey(sorted[j])
	})
	return sorted
}

// toolSortKey is the stable ordering key of one declared tool: its function name
// when it has one, its canonical JSON otherwise.
func toolSortKey(tool interface{}) string {
	if entry, ok := tool.(map[string]interface{}); ok {
		if fn, ok := entry["function"].(map[string]interface{}); ok {
			if name, ok := fn["name"].(string); ok {
				return name
			}
		}
	}
	encoded, err := json.Marshal(tool)
	if err != nil {
		return ""
	}
	return string(encoded)
}

// applyPromptCacheLayout enforces the cache-stable request layout: it lifts the
// dynamic paragraphs of the leading system prompt out of the prefix (re-attached
// as a trailing note after the transcript) and canonicalizes the tool schema
// order. It is a no-op on an already stable request.
func applyPromptCacheLayout(messages []map[string]interface{}, tools []interface{}) ([]map[string]interface{}, []interface{}) {
	canonicalTools := canonicalizeToolSchemas(tools)
	if len(messages) == 0 || roleOf(messages[0]) != "system" {
		return messages, canonicalTools
	}
	content, _ := messages[0]["content"].(string)
	stable, dynamic := splitDynamicSystemPrompt(content)
	if len(dynamic) == 0 {
		return messages, canonicalTools
	}
	laidOut := make([]map[string]interface{}, len(messages), len(messages)+1)
	copy(laidOut, messages)
	laidOut[0] = cloneMessageWithContent(messages[0], stable)
	laidOut = append(laidOut, map[string]interface{}{
		"role":    "user",
		"content": dynamicStateNotePrefix + strings.Join(dynamic, "\n"),
	})
	return laidOut, canonicalTools
}

// promptPrefixWire is the cache-keyed head of a request: the stable system
// prompt followed by the canonical tool schema. Canonical JSON (sorted map keys)
// makes the rendering independent of Go map iteration order.
type promptPrefixWire struct {
	System string        `json:"system"`
	Tools  []interface{} `json:"tools,omitempty"`
}

// PromptPrefixBytes renders the bytes the provider keys its cache on for an
// assembled request: the stable leading system prompt plus the canonical tool
// schema. The transcript that follows is deliberately excluded — it is the only
// part allowed to differ between consecutive turns.
func PromptPrefixBytes(messages []map[string]interface{}, tools []interface{}) string {
	system := ""
	if len(messages) > 0 && roleOf(messages[0]) == "system" {
		system, _ = messages[0]["content"].(string)
	}
	encoded, err := json.Marshal(promptPrefixWire{System: system, Tools: canonicalizeToolSchemas(tools)})
	if err != nil {
		return system
	}
	return string(encoded)
}

// PromptPrefixDigest is PromptPrefixBytes as a short sha256 hex digest, for
// logging next to the provider's cached_tokens accounting.
func PromptPrefixDigest(messages []map[string]interface{}, tools []interface{}) string {
	sum := sha256.Sum256([]byte(PromptPrefixBytes(messages, tools)))
	return hex.EncodeToString(sum[:8])
}

// logPromptPrefixStability logs the digest of the cache-keyed request prefix
// together with whether this request moved a per-turn value out of it (ci#1359).
// A digest that changes between the consecutive turns of one chat while the
// transcript is only growing is the signature of a cache-invalidating
// regression, so it is logged next to the provider's cached_tokens accounting.
func logPromptPrefixStability(before, after []map[string]interface{}, tools []interface{}) string {
	moved := len(after) - len(before)
	digest := PromptPrefixDigest(after, tools)
	logging.Debugf("[prompt_cache] prefix digest=%s dynamic_segments_moved=%d tools=%d",
		digest, moved, len(tools))
	return digest
}

// logPromptCacheAccounting logs the provider's prompt-cache accounting for one
// turn next to the digest of the prefix that produced it (ci#1359). A digest
// that is stable across the consecutive turns of a chat while cached_tokens
// stays at 0 means the prefix is not being served from the provider cache (or
// is below its cache granularity) — the difference between "we send a stable
// prefix" and "the stable prefix actually saves tokens". Emitting both values
// per turn is what makes the acceptance evidence measurable from sandbox logs
// without another round-trip.
func logPromptCacheAccounting(digest string, usage *TokenUsage) {
	if usage == nil {
		return
	}
	// Info level, deliberately not debug: the deployed backend runs with the
	// default LOG_LEVEL=info, so the cached_tokens/ratio evidence that ci#1359
	// acceptance (and the umbrella ci#1357 ratio) is read from must not be
	// filtered out of the sandbox logs. One line per completion.
	logging.Infof("[prompt_cache] digest=%s prompt_tokens=%d cached_tokens=%d ratio=%.3f",
		digest, usage.PromptTokens, usage.CachedTokens(), usage.CacheHitRatio())
}
