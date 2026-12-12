package usageobs

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestParseEnvelopeFull(t *testing.T) {
	raw := `{"model":"gpt-x","provider":"openai","fallback_provider":"openrouter","prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":600},"completion_tokens_details":{"reasoning_tokens":50},"context":{"system_prompt_bytes":10,"tool_schema_bytes":20,"transcript_bytes":30,"tool_result_bytes":40}}`
	env, err := ParseEnvelope([]byte(raw))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if env.CachedTokens != 600 || env.ReasoningTokens != 50 {
		t.Fatalf("details not decoded: %+v", env)
	}
	if env.FallbackProvider != "openrouter" || env.Model != "gpt-x" {
		t.Fatalf("model/provider missing: %+v", env)
	}
	if env.Context.Total() != 100 {
		t.Fatalf("context weight = %d", env.Context.Total())
	}
	if got := env.CacheHitRatio(); got < 0.599 || got > 0.601 {
		t.Fatalf("cache hit ratio = %v", got)
	}
	if env.UncachedPromptTokens() != 400 {
		t.Fatalf("uncached = %d", env.UncachedPromptTokens())
	}
}

func TestParseEnvelopeNoCacheOrReasoning(t *testing.T) {
	env, err := ParseEnvelope([]byte(`{"prompt_tokens":10,"completion_tokens":5}`))
	if err != nil {
		t.Fatalf("parse: %v", err)
	}
	if env.TotalTokens != 15 {
		t.Fatalf("derived total = %d", env.TotalTokens)
	}
	if env.CachedTokens != 0 || env.ReasoningTokens != 0 || env.CacheHitRatio() != 0 {
		t.Fatalf("expected zero cache/reasoning: %+v", env)
	}
	if _, err := ParseEnvelope([]byte(`not-json`)); err == nil {
		t.Fatal("expected error for invalid payload")
	}
}

func TestFromMetadataPrecedence(t *testing.T) {
	metadata := map[string]any{
		MetadataKeyLegacy:   map[string]any{"prompt_tokens": 5},
		MetadataKeyEnvelope: map[string]any{"prompt_tokens": 7, "cached_tokens": 3},
	}
	env, ok := FromMetadata(metadata)
	if !ok || env.PromptTokens != 7 || env.CachedTokens != 3 {
		t.Fatalf("envelope should win: %+v ok=%v", env, ok)
	}
	if _, ok := FromMetadata(map[string]any{}); ok {
		t.Fatal("expected no envelope")
	}
}

func TestAggregateBreakdownAndRender(t *testing.T) {
	turns := []Turn{
		{BotUUID: "b1", ChatUUID: "c1", Completed: true, ToolCalls: 2, Envelope: Envelope{PromptTokens: 100, CachedTokens: 50, CompletionTokens: 10, TotalTokens: 110, Context: ContextWeight{SystemPromptBytes: 1}}},
		{BotUUID: "b2", ChatUUID: "c1", ToolCalls: 1, Envelope: Envelope{PromptTokens: 100, CachedTokens: 0, CompletionTokens: 10, TotalTokens: 110}},
	}
	agg := AggregateTurns(turns)
	if agg.Turns != 2 || agg.Interactions != 1 || agg.ToolCalls != 3 {
		t.Fatalf("counts wrong: %+v", agg)
	}
	if agg.CacheHitRatio != 0.25 || agg.TokensPerInteraction != 220 {
		t.Fatalf("ratios wrong: %+v", agg)
	}
	report := BuildReport(turns)
	if len(report.PerBot) != 2 || len(report.PerChat) != 1 {
		t.Fatalf("breakdown wrong: %+v", report)
	}
	var buf bytes.Buffer
	if err := report.Render(&buf); err != nil {
		t.Fatalf("render: %v", err)
	}
	out := buf.String()
	if !strings.Contains(out, "cache_hit_ratio=0.250") || !strings.Contains(out, "tokens_per_interaction=220.0") {
		t.Fatalf("report missing metrics: %s", out)
	}
}

func TestReportJSONIsAdditive(t *testing.T) {
	blob, err := json.Marshal(BuildReport(nil))
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	for _, key := range []string{"overall", "per_bot", "per_chat"} {
		if !strings.Contains(string(blob), key) {
			t.Fatalf("report json missing %q: %s", key, blob)
		}
	}
}
