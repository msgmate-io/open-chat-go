// Package usageobs records and aggregates the complete provider usage
// envelope of a single bot turn (ci#1358).
//
// The envelope is deliberately additive: it carries everything the provider
// reports (prompt/completion/total, cached and reasoning tokens) plus the
// per-turn context weight (bytes of system prompt, tool schema, transcript and
// tool results) so the token-efficiency work can tell where a turn's tokens
// actually go. Missing provider fields decode to zero values, which keeps
// older stored payloads parseable.
package usageobs

import (
	"encoding/json"
	"fmt"
	"io"
	"sort"
)

// Context keys used inside message metadata.
const (
	MetadataKeyEnvelope = "usage_envelope"
	MetadataKeyLegacy   = "token_usage"
)

// ContextWeight is the byte weight of the request parts we control.
type ContextWeight struct {
	SystemPromptBytes int `json:"system_prompt_bytes"`
	ToolSchemaBytes   int `json:"tool_schema_bytes"`
	TranscriptBytes   int `json:"transcript_bytes"`
	ToolResultBytes   int `json:"tool_result_bytes"`
}

// Total returns the summed byte weight of the request context.
func (c ContextWeight) Total() int {
	return c.SystemPromptBytes + c.ToolSchemaBytes + c.TranscriptBytes + c.ToolResultBytes
}

// Envelope is the complete usage accounting of one provider round trip.
type Envelope struct {
	Model            string        `json:"model,omitempty"`
	Provider         string        `json:"provider,omitempty"`
	FallbackProvider string        `json:"fallback_provider,omitempty"`
	PromptTokens     int           `json:"prompt_tokens"`
	CompletionTokens int           `json:"completion_tokens"`
	TotalTokens      int           `json:"total_tokens"`
	CachedTokens     int           `json:"cached_tokens"`
	ReasoningTokens  int           `json:"reasoning_tokens"`
	Context          ContextWeight `json:"context"`
}

// CacheHitRatio is the share of prompt tokens served from the provider cache.
func (e Envelope) CacheHitRatio() float64 { return Ratio(e.CachedTokens, e.PromptTokens) }

// UncachedPromptTokens is the prompt volume that was actually billed at the
// full input rate.
func (e Envelope) UncachedPromptTokens() int {
	if e.CachedTokens <= 0 {
		return e.PromptTokens
	}
	if e.CachedTokens >= e.PromptTokens {
		return 0
	}
	return e.PromptTokens - e.CachedTokens
}

// rawUsage mirrors the OpenAI-compatible usage object, including the nested
// detail blocks that some providers use for cache and reasoning accounting.
type rawUsage struct {
	Model            string `json:"model"`
	Provider         string `json:"provider"`
	FallbackProvider string `json:"fallback_provider"`
	PromptTokens     int    `json:"prompt_tokens"`
	CompletionTokens int    `json:"completion_tokens"`
	TotalTokens      int    `json:"total_tokens"`
	CachedTokens     int    `json:"cached_tokens"`
	ReasoningTokens  int    `json:"reasoning_tokens"`
	PromptDetails    *struct {
		CachedTokens int `json:"cached_tokens"`
	} `json:"prompt_tokens_details"`
	CompletionDetails *struct {
		ReasoningTokens int `json:"reasoning_tokens"`
	} `json:"completion_tokens_details"`
	Context *ContextWeight `json:"context"`
}

// ParseEnvelope decodes an OpenAI-compatible usage payload. Payloads without
// cached or reasoning accounting parse fine and simply report zero for those
// fields; a missing total_tokens is derived from prompt+completion.
func ParseEnvelope(raw []byte) (Envelope, error) {
	var u rawUsage
	if err := json.Unmarshal(raw, &u); err != nil {
		return Envelope{}, fmt.Errorf("usageobs: decode usage envelope: %w", err)
	}
	env := Envelope{
		Model:            u.Model,
		Provider:         u.Provider,
		FallbackProvider: u.FallbackProvider,
		PromptTokens:     u.PromptTokens,
		CompletionTokens: u.CompletionTokens,
		TotalTokens:      u.TotalTokens,
		CachedTokens:     u.CachedTokens,
		ReasoningTokens:  u.ReasoningTokens,
	}
	if u.PromptDetails != nil && u.PromptDetails.CachedTokens > 0 {
		env.CachedTokens = u.PromptDetails.CachedTokens
	}
	if u.CompletionDetails != nil && u.CompletionDetails.ReasoningTokens > 0 {
		env.ReasoningTokens = u.CompletionDetails.ReasoningTokens
	}
	if env.TotalTokens == 0 {
		env.TotalTokens = env.PromptTokens + env.CompletionTokens
	}
	if u.Context != nil {
		env.Context = *u.Context
	}
	return env, nil
}

// FromMetadata extracts the envelope of a stored bot message. The dedicated
// usage_envelope key wins; the legacy token_usage payload is used as a
// fallback so historical messages still contribute to the aggregates.
func FromMetadata(metadata map[string]any) (Envelope, bool) {
	for _, key := range []string{MetadataKeyEnvelope, MetadataKeyLegacy} {
		value, ok := metadata[key]
		if !ok || value == nil {
			continue
		}
		raw, err := json.Marshal(value)
		if err != nil {
			continue
		}
		env, err := ParseEnvelope(raw)
		if err != nil {
			continue
		}
		return env, true
	}
	return Envelope{}, false
}

// Turn is one bot reply turn as seen by the efficiency report.
type Turn struct {
	BotUUID        string
	ChatUUID       string
	Model          string
	Provider       string
	Envelope       Envelope
	ToolCalls      int
	Completed      bool
	InteractionEnd bool
}

// Aggregate is the additive token-efficiency aggregate over a set of turns.
type Aggregate struct {
	Turns                int           `json:"turns"`
	Interactions         int           `json:"completed_interactions"`
	ToolCalls            int           `json:"tool_calls"`
	PromptTokens         int           `json:"prompt_tokens"`
	CachedTokens         int           `json:"cached_tokens"`
	CompletionTokens     int           `json:"completion_tokens"`
	ReasoningTokens      int           `json:"reasoning_tokens"`
	TotalTokens          int           `json:"total_tokens"`
	CacheHitRatio        float64       `json:"cache_hit_ratio"`
	TokensPerInteraction float64       `json:"tokens_per_interaction"`
	ToolCallsPerTurn     float64       `json:"tool_calls_per_turn"`
	Context              ContextWeight `json:"context"`
}

// Bucket is one per-bot or per-chat row of the breakdown.
type Bucket struct {
	Key       string    `json:"key"`
	Aggregate Aggregate `json:"aggregate"`
}

// Ratio is a nil-safe helper returning numerator/denominator.
func Ratio(numerator, denominator int) float64 {
	if denominator <= 0 {
		return 0
	}
	return float64(numerator) / float64(denominator)
}

// AggregateTurns folds per-turn envelopes into a single aggregate.
func AggregateTurns(turns []Turn) Aggregate {
	var agg Aggregate
	for _, turn := range turns {
		agg.Turns++
		agg.ToolCalls += turn.ToolCalls
		if turn.Completed || turn.InteractionEnd {
			agg.Interactions++
		}
		agg.PromptTokens += turn.Envelope.PromptTokens
		agg.CachedTokens += turn.Envelope.CachedTokens
		agg.CompletionTokens += turn.Envelope.CompletionTokens
		agg.ReasoningTokens += turn.Envelope.ReasoningTokens
		agg.TotalTokens += turn.Envelope.TotalTokens
		agg.Context.SystemPromptBytes += turn.Envelope.Context.SystemPromptBytes
		agg.Context.ToolSchemaBytes += turn.Envelope.Context.ToolSchemaBytes
		agg.Context.TranscriptBytes += turn.Envelope.Context.TranscriptBytes
		agg.Context.ToolResultBytes += turn.Envelope.Context.ToolResultBytes
	}
	agg.CacheHitRatio = Ratio(agg.CachedTokens, agg.PromptTokens)
	agg.TokensPerInteraction = Ratio(agg.TotalTokens, agg.Interactions)
	agg.ToolCallsPerTurn = Ratio(agg.ToolCalls, agg.Turns)
	return agg
}

// Breakdown groups turns by key (bot UUID, chat UUID, ...) and returns the
// aggregate per group, sorted by key so report output is stable.
func Breakdown(turns []Turn, by func(Turn) string) []Bucket {
	groups := make(map[string][]Turn)
	for _, turn := range turns {
		key := by(turn)
		groups[key] = append(groups[key], turn)
	}
	buckets := make([]Bucket, 0, len(groups))
	for key, group := range groups {
		buckets = append(buckets, Bucket{Key: key, Aggregate: AggregateTurns(group)})
	}
	sort.Slice(buckets, func(i, j int) bool { return buckets[i].Key < buckets[j].Key })
	return buckets
}

// Report is the rendered efficiency report for one time window.
type Report struct {
	Since   string    `json:"since,omitempty"`
	Until   string    `json:"until,omitempty"`
	Overall Aggregate `json:"overall"`
	PerBot  []Bucket  `json:"per_bot"`
	PerChat []Bucket  `json:"per_chat"`
}

// BuildReport assembles a full efficiency report over the given turns.
func BuildReport(turns []Turn) Report {
	return Report{
		Overall: AggregateTurns(turns),
		PerBot:  Breakdown(turns, func(t Turn) string { return t.BotUUID }),
		PerChat: Breakdown(turns, func(t Turn) string { return t.ChatUUID }),
	}
}

// Render writes the human readable efficiency report.
func (r Report) Render(w io.Writer) error {
	if _, err := fmt.Fprintf(w, "window: %s .. %s\n", orDash(r.Since), orDash(r.Until)); err != nil {
		return err
	}
	if err := writeAggregate(w, "overall", r.Overall); err != nil {
		return err
	}
	for _, bucket := range r.PerBot {
		if err := writeAggregate(w, "bot "+bucket.Key, bucket.Aggregate); err != nil {
			return err
		}
	}
	for _, bucket := range r.PerChat {
		if err := writeAggregate(w, "chat "+bucket.Key, bucket.Aggregate); err != nil {
			return err
		}
	}
	return nil
}

func writeAggregate(w io.Writer, label string, agg Aggregate) error {
	if _, err := fmt.Fprintf(w, "%s: turns=%d interactions=%d\n", label, agg.Turns, agg.Interactions); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  tokens prompt=%d cached=%d completion=%d reasoning=%d total=%d\n",
		agg.PromptTokens, agg.CachedTokens, agg.CompletionTokens, agg.ReasoningTokens, agg.TotalTokens); err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "  efficiency cache_hit_ratio=%.3f tokens_per_interaction=%.1f tool_calls_per_turn=%.2f\n",
		agg.CacheHitRatio, agg.TokensPerInteraction, agg.ToolCallsPerTurn); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "  context system_prompt=%d tool_schema=%d transcript=%d tool_results=%d total=%d\n",
		agg.Context.SystemPromptBytes, agg.Context.ToolSchemaBytes, agg.Context.TranscriptBytes,
		agg.Context.ToolResultBytes, agg.Context.Total())
	return err
}

func orDash(value string) string {
	if value == "" {
		return "-"
	}
	return value
}
