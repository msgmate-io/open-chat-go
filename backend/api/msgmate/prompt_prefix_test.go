package msgmate

import (
	"encoding/json"
	"strings"
	"testing"
)

// The golden coder prompt prefix (ci#1359). Provider prompt caching only pays
// off when the bytes the provider keys its cache on are identical between the
// consecutive turns of one interaction, so the head of the request —
// [stable system prompt][stable tool schema][stable repo context] — is pinned
// here. The transcript that follows is the only part allowed to differ.
//
// When this constant has to change, it means the cached prefix changed for every
// live coder chat. Update it deliberately (and say so in the change) instead of
// widening the test.
const coderPromptPrefixGoldenDigest = "909c94df7d0ab078"

// coderTurnFixture is one turn of the same coder chat.
type coderTurnFixture struct {
	// dynamicState is what the runtime knows about this turn (clock, ids); it is
	// exactly the kind of value that must never land inside the cached prefix.
	dynamicState string
	// transcript is the dynamic suffix: it grows turn after turn.
	transcript []map[string]interface{}
	// tools are declared in the order the tool registry happened to assemble
	// them this turn (deliberately different per turn).
	tools []interface{}
}

// coderSystemPrompt renders a coder system prompt in the shape the integration
// supplies: a stable guidance body plus a per-turn state paragraph appended by
// the runtime.
func coderSystemPrompt(dynamicState string) string {
	return "You are the msgmate coder agent for this chat.\n\n" +
		"Workspace root: /workspace/coder-<chat> is the root of your checkout. " +
		"Every command already starts there; pass workspace-relative paths.\n\n" +
		"Prefer coder_read/coder_edit over shell heredocs, and run only fast " +
		"targeted checks." + dynamicState
}

// coderToolsForTurn declares the same tool set in a turn-dependent order.
func coderToolsForTurn(shift int) []interface{} {
	names := []string{"coder_read", "coder_edit", "coder_bash", "coder_git", "coder_context"}
	tools := make([]interface{}, 0, len(names))
	for i := 0; i < len(names); i++ {
		name := names[(i+shift)%len(names)]
		tools = append(tools, map[string]interface{}{
			"type": "function",
			"function": map[string]interface{}{
				"name":        name,
				"description": "tool " + name,
				"parameters":  map[string]interface{}{"type": "object"},
			},
		})
	}
	return tools
}

// coderTurnFixtures returns two consecutive turns of the same chat: the second
// repeats the tool set in a different order, carries a different per-turn state
// paragraph and appends to the transcript.
func coderTurnFixtures() (coderTurnFixture, coderTurnFixture) {
	first := coderTurnFixture{
		dynamicState: "\n\nPer-turn state: current time 2026-01-02T03:04:05Z, request id req-aaa.",
		transcript: []map[string]interface{}{
			{"role": "user", "content": "please fix the failing test"},
		},
		tools: coderToolsForTurn(0),
	}
	second := coderTurnFixture{
		dynamicState: "\n\nPer-turn state: current time 2026-01-02T03:09:41Z, request id req-bbb.",
		transcript: []map[string]interface{}{
			{"role": "user", "content": "please fix the failing test"},
			{"role": "assistant", "content": "", "tool_calls": []interface{}{
				map[string]interface{}{
					"id":   "call_1",
					"type": "function",
					"function": map[string]interface{}{
						"name":      "coder_read",
						"arguments": `{"path":"backend/api/msgmate/x.go"}`,
					},
				},
			}},
			{"role": "tool", "tool_call_id": "call_1", "content": "package msgmate"},
			{"role": "assistant", "content": "the test asserted the old value"},
		},
		tools: coderToolsForTurn(2),
	}
	return first, second
}

// renderCoderRequest renders the request body exactly as the coder turn does:
// the assembled messages (leading system prompt + transcript) and the declared
// tools go through the cache layout and then through the real request builder.
func renderCoderRequest(t *testing.T, turn coderTurnFixture) map[string]interface{} {
	t.Helper()
	messages := make([]map[string]interface{}, 0, len(turn.transcript)+1)
	messages = append(messages, map[string]interface{}{
		"role":    "system",
		"content": coderSystemPrompt(turn.dynamicState),
	})
	messages = append(messages, turn.transcript...)
	laidOutMessages, laidOutTools := applyPromptCacheLayout(messages, turn.tools)
	return buildStreamingRequestBody("openrouter", "coder-model", laidOutMessages, laidOutTools, SamplingParams{})
}

// naiveCoderMessages assembles a turn's messages without the cache layout:
// the leading system prompt (with its per-turn state paragraph) plus transcript.
func naiveCoderMessages(turn coderTurnFixture) []map[string]interface{} {
	messages := make([]map[string]interface{}, 0, len(turn.transcript)+1)
	messages = append(messages, map[string]interface{}{
		"role":    "system",
		"content": coderSystemPrompt(turn.dynamicState),
	})
	return append(messages, turn.transcript...)
}

// requestParts pulls the cache-relevant parts back out of a rendered body.
func requestParts(t *testing.T, body map[string]interface{}) ([]map[string]interface{}, []interface{}) {
	t.Helper()
	rawMessages, ok := body["messages"].([]map[string]interface{})
	if !ok {
		t.Fatalf("request body messages are %T, want []map[string]interface{}", body["messages"])
	}
	tools, _ := body["tools"].([]interface{})
	return rawMessages, tools
}

// TestCoderPromptPrefixIsByteStableAcrossTurns is the golden prefix-stability
// test (ci#1359): the two consecutive turns of one coder chat must render an
// identical cached prefix even though the per-turn state, the tool order and the
// transcript all differ.
func TestCoderPromptPrefixIsByteStableAcrossTurns(t *testing.T) {
	first, second := coderTurnFixtures()

	firstBody := renderCoderRequest(t, first)
	secondBody := renderCoderRequest(t, second)

	firstMessages, firstTools := requestParts(t, firstBody)
	secondMessages, secondTools := requestParts(t, secondBody)

	firstPrefix := PromptPrefixBytes(firstMessages, firstTools)
	secondPrefix := PromptPrefixBytes(secondMessages, secondTools)
	if firstPrefix != secondPrefix {
		t.Fatalf("prompt prefix is not byte-stable between two turns of one chat:\nturn1: %s\nturn2: %s",
			firstPrefix, secondPrefix)
	}
	if got := PromptPrefixDigest(firstMessages, firstTools); got != PromptPrefixDigest(secondMessages, secondTools) {
		t.Fatalf("prefix digest differs between turns: %s vs %s",
			PromptPrefixDigest(firstMessages, firstTools), PromptPrefixDigest(secondMessages, secondTools))
	}

	// The per-turn state survived - it was moved behind the transcript, not
	// dropped.
	firstJSON, err := json.Marshal(firstBody)
	if err != nil {
		t.Fatalf("marshal turn1 body: %v", err)
	}
	if strings.Contains(firstPrefix, "2026-01-02T03:04:05Z") || strings.Contains(firstPrefix, "req-aaa") {
		t.Fatalf("per-turn state leaked into the cached prefix: %s", firstPrefix)
	}
	if !strings.Contains(string(firstJSON), "2026-01-02T03:04:05Z") {
		t.Fatalf("per-turn state was dropped from the request instead of moved behind the transcript")
	}

	// Only the transcript suffix may differ: the leading system prompt is
	// identical, and the message prefix of the later turn starts with the
	// earlier turn's messages (minus the trailing per-turn note).
	if firstMessages[0]["content"] != secondMessages[0]["content"] {
		t.Fatalf("leading system prompt drifted:\nturn1: %v\nturn2: %v",
			firstMessages[0]["content"], secondMessages[0]["content"])
	}
	firstCacheable := trimTrailingDynamicNotice(firstMessages)
	secondCacheable := trimTrailingDynamicNotice(secondMessages)
	if len(secondCacheable) < len(firstCacheable) {
		t.Fatalf("turn2 cacheable transcript (%d messages) shrank below turn1 (%d messages)",
			len(secondCacheable), len(firstCacheable))
	}
	for i := range firstCacheable {
		if !sameJSON(t, firstCacheable[i], secondCacheable[i]) {
			t.Fatalf("message %d of the cacheable transcript changed between turns:\nturn1: %v\nturn2: %v",
				i, firstCacheable[i], secondCacheable[i])
		}
	}
}

// TestPromptPrefixGolden pins the exact cached prefix of the coder fixture. A
// change here means the cached prefix changed for every live coder chat, so it
// must be a deliberate, reviewed edit - never a silent drift.
func TestPromptPrefixGolden(t *testing.T) {
	first, _ := coderTurnFixtures()
	messages, tools := requestParts(t, renderCoderRequest(t, first))
	got := PromptPrefixDigest(messages, tools)

	if got != coderPromptPrefixGoldenDigest {
		t.Fatalf("cached prompt prefix changed: got %s, want %s\ncached prefix bytes: %s\n"+
			"(if the change is intended, update coderPromptPrefixGoldenDigest)",
			got, coderPromptPrefixGoldenDigest, PromptPrefixBytes(messages, tools))
	}
}

// TestPromptPrefixRejectsDynamicValues is the negative half of the golden test:
// it proves the assertion above has teeth. A build that leaves any per-turn
// value inside the leading system prompt must produce different prefix bytes for
// two turns of the same chat.
func TestPromptPrefixRejectsDynamicValues(t *testing.T) {
	// Each case is the same paragraph as the runtime would render it on turn 1
	// and on turn 2 of one chat.
	cases := map[string][2]string{
		"timestamp paragraph": {"\n\nCurrent time: 2026-01-02T03:04:05Z", "\n\nCurrent time: 2026-01-02T03:09:41Z"},
		"request id":          {"\n\nRequest id: req-aaa", "\n\nRequest id: req-bbb"},
		"session id":          {"\n\nsession_id: sess-aaa", "\n\nsession_id: sess-bbb"},
		"bare timestamp":      {"\n\ngenerated at 2026-01-02 03:04:05", "\n\ngenerated at 2026-01-02 03:09:41"},
	}
	for name, turns := range cases {
		t.Run(name, func(t *testing.T) {
			naive := func(dynamicState string) []map[string]interface{} {
				return []map[string]interface{}{{"role": "system", "content": coderSystemPrompt(dynamicState)}}
			}

			// Rendered naively (prefix untouched) the two turns disagree, which is
			// exactly the regression the layout prevents.
			if PromptPrefixBytes(naive(turns[0]), nil) == PromptPrefixBytes(naive(turns[1]), nil) {
				t.Fatalf("%q is not recognised as a per-turn value: two turns render the same bytes", name)
			}

			// Through the layout both turns share the prefix and the value is
			// carried behind the transcript instead.
			laidOut1, _ := applyPromptCacheLayout(naive(turns[0]), nil)
			laidOut2, _ := applyPromptCacheLayout(naive(turns[1]), nil)
			if PromptPrefixBytes(laidOut1, nil) != PromptPrefixBytes(laidOut2, nil) {
				t.Fatalf("%q still invalidates the prefix after the layout was applied", name)
			}
			for _, messages := range [][]map[string]interface{}{laidOut1, laidOut2} {
				if len(messages) != 2 || roleOf(messages[1]) != "user" {
					t.Fatalf("%q: per-turn state was not re-attached behind the transcript: %v", name, messages)
				}
				if !strings.HasPrefix(messages[1]["content"].(string), dynamicStateNotePrefix) {
					t.Fatalf("%q: unexpected trailing note %q", name, messages[1]["content"])
				}
			}
		})
	}
}

// TestPromptPrefixToolOrderIsCanonical: the tool schema is part of the cached
// prefix, so a re-ordered tool registry must not invalidate it.
func TestPromptPrefixToolOrderIsCanonical(t *testing.T) {
	first, second := coderTurnFixtures()
	if PromptPrefixBytes(nil, first.tools) != PromptPrefixBytes(nil, second.tools) {
		t.Fatalf("tool schema order changes the cached prefix")
	}
	if got := PromptPrefixDigest(nil, first.tools); got != PromptPrefixDigest(nil, second.tools) {
		t.Fatalf("tool schema order changes the prefix digest: %s vs %s", got, PromptPrefixDigest(nil, second.tools))
	}
}

// TestApplyPromptCacheLayoutIsNoOpWhenStable keeps the layout from churning a
// prompt that carries no per-turn value (it must not add an empty note).
func TestApplyPromptCacheLayoutIsNoOpWhenStable(t *testing.T) {
	stable := coderSystemPrompt("")
	messages := []map[string]interface{}{
		{"role": "system", "content": stable},
		{"role": "user", "content": "hi"},
	}
	laidOut, _ := applyPromptCacheLayout(messages, nil)
	if len(laidOut) != len(messages) {
		t.Fatalf("layout appended a message to an already stable prompt: %d -> %d", len(messages), len(laidOut))
	}
	if laidOut[0]["content"] != stable {
		t.Fatalf("layout rewrote a stable system prompt")
	}
}

// trimTrailingDynamicNotice drops the per-turn note the layout appends behind the
// transcript, so the remaining messages are the cacheable conversation prefix.
func trimTrailingDynamicNotice(messages []map[string]interface{}) []map[string]interface{} {
	if len(messages) == 0 {
		return messages
	}
	last := messages[len(messages)-1]
	if roleOf(last) != "user" {
		return messages
	}
	content, _ := last["content"].(string)
	if !strings.HasPrefix(content, dynamicStateNotePrefix) {
		return messages
	}
	return messages[:len(messages)-1]
}

// sameJSON compares two request messages semantically (map key order is not
// significant in JSON, only in the rendered bytes).
func sameJSON(t *testing.T, a, b map[string]interface{}) bool {
	t.Helper()
	encodedA, err := json.Marshal(a)
	if err != nil {
		t.Fatalf("marshal message: %v", err)
	}
	encodedB, err := json.Marshal(b)
	if err != nil {
		t.Fatalf("marshal message: %v", err)
	}
	return string(encodedA) == string(encodedB)
}

// TestPromptCacheAccountingLogIsNilSafe guards the pairing of the prefix digest
// with the provider's cache accounting (ci#1359): a request that produced no
// usage (failed attempt, test backend) must not panic or log a fake hit, and a
// real usage report must be rendered from the same digest the layout logged.
func TestPromptCacheAccountingLogIsNilSafe(t *testing.T) {
	logPromptCacheAccounting("deadbeefdeadbeef", nil)

	usage := &TokenUsage{PromptTokens: 1000, PromptTokensDetails: PromptTokensDetails{CachedTokens: 800}}
	if got := usage.CacheHitRatio(); got < 0.799 || got > 0.801 {
		t.Fatalf("CacheHitRatio = %v, want 0.8", got)
	}
	logPromptCacheAccounting("deadbeefdeadbeef", usage)

	empty := &TokenUsage{}
	logPromptCacheAccounting("deadbeefdeadbeef", empty)
	if empty.CachedTokens() != 0 || empty.CacheHitRatio() != 0 {
		t.Fatalf("a zero usage report must render a zero cache hit, got %#v", empty)
	}
}

// TestLogPromptPrefixStabilityReturnsLayoutDigest pins the contract the
// accounting log relies on: the digest returned by the layout log is exactly
// the digest of the laid-out request prefix, and it is the same for two
// consecutive turns of one chat (ci#1359).
func TestLogPromptPrefixStabilityReturnsLayoutDigest(t *testing.T) {
	first, second := coderTurnFixtures()
	turn1 := naiveCoderMessages(first)
	turn2 := naiveCoderMessages(second)

	laidOut1, tools1 := applyPromptCacheLayout(turn1, first.tools)
	laidOut2, tools2 := applyPromptCacheLayout(turn2, second.tools)

	digest1 := logPromptPrefixStability(turn1, laidOut1, tools1)
	digest2 := logPromptPrefixStability(turn2, laidOut2, tools2)

	if digest1 != PromptPrefixDigest(laidOut1, tools1) {
		t.Fatalf("returned digest %q is not the layout digest %q", digest1, PromptPrefixDigest(laidOut1, tools1))
	}
	if digest1 != digest2 {
		t.Fatalf("prefix digest drifted between consecutive turns: %q != %q", digest1, digest2)
	}
}
