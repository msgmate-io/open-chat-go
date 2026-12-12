package msgmate

import (
	"testing"
)

// ci#1358: the envelope must decode providers that report cache/reasoning
// details, providers that report neither, and chunks that nest the usage.
func TestParseProviderUsageVariants(t *testing.T) {
	cases := []struct {
		name string
		raw  string
		want UsageEnvelope
	}{
		{
			name: "full envelope with cache and reasoning",
			raw:  `{"prompt_tokens":1000,"completion_tokens":200,"total_tokens":1200,"prompt_tokens_details":{"cached_tokens":800},"completion_tokens_details":{"reasoning_tokens":120}}`,
			want: UsageEnvelope{PromptTokens: 1000, CompletionTokens: 200, TotalTokens: 1200, CachedTokens: 800, ReasoningTokens: 120},
		},
		{
			name: "no cache, no reasoning details",
			raw:  `{"prompt_tokens":500,"completion_tokens":50,"total_tokens":550}`,
			want: UsageEnvelope{PromptTokens: 500, CompletionTokens: 50, TotalTokens: 550},
		},
		{
			name: "flat reasoning_tokens and missing total",
			raw:  `{"prompt_tokens":300,"completion_tokens":70,"reasoning_tokens":30}`,
			want: UsageEnvelope{PromptTokens: 300, CompletionTokens: 70, TotalTokens: 370, ReasoningTokens: 30},
		},
		{
			name: "nested usage chunk keeps serving model and provider",
			raw:  `{"model":"gpt-5-code","provider":"openai","usage":{"prompt_tokens":10,"completion_tokens":5,"total_tokens":15,"prompt_tokens_details":{"cached_tokens":4}}}`,
			want: UsageEnvelope{PromptTokens: 10, CompletionTokens: 5, TotalTokens: 15, CachedTokens: 4, Model: "gpt-5-code", Provider: "openai"},
		},
		{
			name: "empty payload",
			raw:  "  ",
			want: UsageEnvelope{},
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ParseProviderUsage([]byte(tc.raw))
			if err != nil {
				t.Fatalf("ParseProviderUsage returned %v", err)
			}
			if got != tc.want {
				t.Fatalf("got %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestParseProviderUsageRejectsGarbage(t *testing.T) {
	if _, err := ParseProviderUsage([]byte("not json")); err == nil {
		t.Fatal("expected a decode error for a non-JSON payload")
	}
}

func TestUsageEnvelopeCacheHitRatioAndMetadata(t *testing.T) {
	envelope := UsageEnvelope{PromptTokens: 1000, CompletionTokens: 100, CachedTokens: 750, ReasoningTokens: 40, Model: "m", Provider: "p", ToolCalls: 2}
	if ratio := envelope.CacheHitRatio(); ratio != 0.75 {
		t.Fatalf("cache hit ratio = %v, want 0.75", ratio)
	}
	meta := envelope.Metadata()
	if meta["prompt_tokens"] != 1000 || meta["completion_tokens"] != 100 {
		t.Fatalf("legacy token keys missing: %+v", meta)
	}
	if meta["total_tokens"] != 1100 {
		t.Fatalf("total_tokens = %v, want the prompt+completion fallback", meta["total_tokens"])
	}
	if meta[UsageKeyReasoningTokens] != 30 && meta[UsageKeyReasoningTokens] != 40 {
		t.Fatalf("reasoning tokens not carried: %+v", meta)
	}
	if meta[UsageKeyModel] != "m" || meta[UsageKeyProvider] != "p" || meta[UsageKeyToolCalls] != 2 {
		t.Fatalf("model/provider/tool calls not carried: %+v", meta)
	}
	if empty := (UsageEnvelope{}).CacheHitRatio(); empty != 0 {
		t.Fatalf("empty prompt must not divide by zero, got %v", empty)
	}
}

func TestApplyToKeepsExistingLegacyValues(t *testing.T) {
	existing := map[string]interface{}{
		"prompt_tokens":     42,
		"completion_tokens": 7,
	}
	UsageEnvelope{PromptTokens: 999, CompletionTokens: 111, CachedTokens: 5}.ApplyTo(existing)
	if existing["prompt_tokens"] != 42 || existing["completion_tokens"] != 7 {
		t.Fatalf("legacy values were overwritten: %+v", existing)
	}
	UsageEnvelope{}.ApplyTo(nil)
}

func TestMeasureTurnContext(t *testing.T) {
	messages := []map[string]interface{}{
		{"role": "system", "content": "abc"},
		{"role": "tool", "content": "tool result payload"},
	}
	weights := MeasureTurnContext("system prompt", []map[string]interface{}{
		{"name": "coder_read"},
	}, messages)
	if weights.SystemPromptBytes != len("system prompt") {
		t.Fatalf("system prompt bytes = %d", weights.SystemPromptBytes)
	}
	if weights.ToolSchemaBytes == 0 || weights.ToolCount != 1 {
		t.Fatalf("tool schema not measured: %+v", weights)
	}
	if weights.TranscriptBytes == 0 || weights.ToolResultBytes == 0 {
		t.Fatalf("transcript/tool result not measured: %+v", weights)
	}
	if weights.MessageCount != 2 {
		t.Fatalf("message count = %d", weights.MessageCount)
	}
	if weights.IsZero() || weights.TotalBytes() <= 0 {
		t.Fatalf("weights must not be zero: %+v", weights)
	}
	if !(TurnContextWeights{}).IsZero() {
		t.Fatal("empty weights must report zero")
	}
}

func TestNewUsageEnvelopeUsesResolvedReasoningTokens(t *testing.T) {
	usage := TokenUsage{PromptTokens: 10, CompletionTokens: 20}
	usage.CompletionTokensDetails.ReasoningTokens = 12
	envelope := NewUsageEnvelope(usage, " model ", " provider ", "fallback", TurnContextWeights{}, 1)
	if envelope.ReasoningTokens != 12 {
		t.Fatalf("reasoning tokens = %d, want 12", envelope.ReasoningTokens)
	}
	if envelope.Model != "model" || envelope.Provider != "provider" {
		t.Fatalf("model/provider not trimmed: %+v", envelope)
	}
	if envelope.TotalTokens != 30 {
		t.Fatalf("total tokens = %d, want 30", envelope.TotalTokens)
	}
	if envelope.EffectiveProvider() != "fallback" {
		t.Fatalf("effective provider = %q", envelope.EffectiveProvider())
	}
}
