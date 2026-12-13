package msgmate

import (
	"testing"
)

// ci#1363 acceptance criterion: "measured: prompt tokens per turn drop on a
// long coder transcript (record on umbrella ci#1357)".
//
// Token counts are estimated at the usual ~4 bytes per token. The absolute
// number is tokenizer dependent, so what is asserted (and what is recorded) is
// the relative drop of the replayed prompt, which is tokenizer agnostic.
const toolContextBytesPerToken = 4

// estimatePromptTokens estimates the prompt size of a message slice in tokens.
func estimatePromptTokens(messages []map[string]interface{}) int {
	bytes := 0
	for _, message := range messages {
		switch content := message["content"].(type) {
		case string:
			bytes += len(content)
		case []interface{}:
			for _, part := range content {
				if mapped, ok := part.(map[string]interface{}); ok {
					if text, ok := mapped["text"].(string); ok {
						bytes += len(text)
					}
				}
			}
		}
	}
	return (bytes + toolContextBytesPerToken - 1) / toolContextBytesPerToken
}

// promptTokensPerTurn returns the prompt size of the transcript at every turn,
// i.e. promptTokensPerTurn()[k] is what the model is charged at turn k because
// the whole history up to turn k is replayed.
func promptTokensPerTurn(messages []map[string]interface{}) []int {
	series := make([]int, 0, len(messages))
	for i := range messages {
		series = append(series, estimatePromptTokens(messages[:i+1]))
	}
	return series
}

// TestCi1363PromptTokensPerTurnDrop measures the per-turn prompt drop the
// compaction buys on long coder transcripts.
//
// Without compaction every historical tool result is replayed verbatim, so the
// prompt of the last turn grows linearly with the number of calls and the sum
// over a task grows quadratically. With compaction only
// ToolContextNewestResultsFull calls stay complete and everything older becomes
// a one-line summary, so the per-turn prompt stays flat.
func TestCi1363PromptTokensPerTurnDrop(t *testing.T) {
	limits := ToolContextLimits{
		MaxResultBytes:    ToolContextResultCapBytes,
		NewestFullResults: ToolContextNewestResultsFull,
	}

	const resultLines = 200

	var lastTurnBefore int
	for _, calls := range []int{10, 40, 120} {
		messages := toolContextTestTranscript(calls, resultLines)
		before := promptTokensPerTurn(messages)
		after := promptTokensPerTurn(compactToolResultsForContext(messages, limits))

		if len(before) != len(after) || len(before) == 0 {
			t.Fatalf("%d calls: turn series length mismatch (%d vs %d)", calls, len(before), len(after))
		}

		turnBefore := before[len(before)-1]
		turnAfter := after[len(after)-1]
		if turnAfter >= turnBefore {
			t.Fatalf("%d calls: last-turn prompt did not shrink (%d -> %d tokens)",
				calls, turnBefore, turnAfter)
		}
		// A long transcript must shrink by an order of magnitude, not by a few
		// percent: only the newest ToolContextNewestResultsFull calls stay whole.
		if calls >= 40 && turnAfter*10 > turnBefore {
			t.Fatalf("%d calls: expected >=10x last-turn shrink, got %d -> %d tokens",
				calls, turnBefore, turnAfter)
		}

		// The uncompacted prompt keeps growing with the transcript length while
		// the compacted one grows by only ~one summary line per extra call, so
		// the compacted prompt must stay far below the uncompacted curve.
		if lastTurnBefore != 0 && turnBefore <= lastTurnBefore {
			t.Fatalf("%d calls: expected the uncompacted prompt to keep growing (%d <= %d)",
				calls, turnBefore, lastTurnBefore)
		}
		// Budget: at most 250 estimated tokens per call survive compaction
		// (ToolContextNewestResultsFull complete results plus one-line
		// summaries), i.e. the compacted prompt keeps the small per-call slope
		// of a summary instead of the slope of the full payload.
		if turnAfter > calls*250 {
			t.Fatalf("%d calls: compacted prompt %d tokens exceeds the %d token budget",
				calls, turnAfter, calls*250)
		}
		lastTurnBefore = turnBefore

		sumBefore, sumAfter := sum(before), sum(after)
		t.Logf("ci#1363 %3d tool calls: last-turn prompt %7d -> %5d tokens (%.1f%% smaller); "+
			"task-wide prompt %9d -> %6d tokens (%.1f%% smaller)",
			calls, turnBefore, turnAfter, 100*(1-float64(turnAfter)/float64(turnBefore)),
			sumBefore, sumAfter, 100*(1-float64(sumAfter)/float64(sumBefore)))
	}
}

// sum adds up a prompt-token series.
func sum(series []int) int {
	total := 0
	for _, value := range series {
		total += value
	}
	return total
}
