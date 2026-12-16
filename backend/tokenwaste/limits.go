package tokenwaste

import (
	"encoding/json"
	"fmt"
	"strings"
	"unicode/utf8"
)

// ConfigKey is the shared-config block holding the token-waste guard rails
// (ci#1669). The block is read from the chat/bot shared config, so the caps can
// be tightened or relaxed per deployment without a rebuild.
const ConfigKey = "token_waste_limits"

// Default guard rails. The tool-call cap deliberately matches the historic
// per-chat cap (500) so enabling this package never blocks a legitimate
// multi-step implementation on its own; the tighter lane caps below are the
// actual spend brakes and are documented in docs/token-waste-budget.md.
const (
	DefaultToolCallCap        = 500
	DefaultToolResultMaxBytes = 32 * 1024
	DefaultMaxContinuations   = 6
	DefaultAlertTokenBudget   = 400000
	DefaultAlertWasteRatio    = 0.35

	// MinToolCallCap keeps a misconfigured block from dead-ending a coder turn
	// after a handful of tool calls.
	MinToolCallCap = 40
	// MinToolResultMaxBytes keeps truncation from cutting into useful reads;
	// 2 KiB still fits a full file header plus a couple of function bodies.
	MinToolResultMaxBytes = 2 * 1024
)

// DefaultLaneToolCallCaps are the per-lane tool-call caps used when the config
// block does not override them. Lanes are the coder lanes (see
// backend/coordination); the analysis lanes are deliberately small because a
// report/triage turn never legitimately needs hundreds of tool calls.
var DefaultLaneToolCallCaps = map[string]int{
	// "default" is the un-laned fallback (coordination.LaneDefault). It keeps
	// the historic per-chat cap so unlabelled turns behave exactly as before.
	"default":        500,
	"coding":         500,
	"implementation": 500,
	"review":         200,
	"triage":         120,
	"analysis":       120,
	"docs":           120,
}

// DefaultModelRouting routes by task class. The values are task classes, not
// provider model ids: operators map the classes to concrete models in the same
// config block, which keeps routing decisions out of the code path.
var DefaultModelRouting = map[string]string{
	"implementation": "coding",
	"review":         "coding",
	"triage":         "cheap",
	"analysis":       "cheap",
	"docs":           "cheap",
}

// Limits is the config-backed guard-rail block. Every field is optional; an
// omitted field keeps its default.
type Limits struct {
	// ToolCallCap is the default per-chat tool-call cap.
	ToolCallCap int `json:"tool_call_cap,omitempty"`
	// LaneToolCallCaps overrides ToolCallCap per lane.
	LaneToolCallCaps map[string]int `json:"lane_tool_call_caps,omitempty"`
	// ToolResultMaxBytes is the per-tool-result byte cap applied before the
	// result enters the model context.
	ToolResultMaxBytes int `json:"tool_result_max_bytes,omitempty"`
	// MaxContinuations bounds auto-continue rounds inside a single turn.
	MaxContinuations int `json:"max_continuations,omitempty"`
	// AlertTokenBudget is the per-turn token total that raises a budget alert.
	AlertTokenBudget int `json:"alert_token_budget,omitempty"`
	// AlertWasteRatio is the wasted/total token ratio that raises an alert.
	AlertWasteRatio float64 `json:"alert_waste_ratio,omitempty"`
	// ModelRouting maps a task to a model class.
	ModelRouting map[string]string `json:"model_routing,omitempty"`
}

// DefaultLimits returns the compiled-in guard rails.
func DefaultLimits() Limits {
	laneCaps := make(map[string]int, len(DefaultLaneToolCallCaps))
	for k, v := range DefaultLaneToolCallCaps {
		laneCaps[k] = v
	}
	routing := make(map[string]string, len(DefaultModelRouting))
	for k, v := range DefaultModelRouting {
		routing[k] = v
	}
	return Limits{
		ToolCallCap:        DefaultToolCallCap,
		LaneToolCallCaps:   laneCaps,
		ToolResultMaxBytes: DefaultToolResultMaxBytes,
		MaxContinuations:   DefaultMaxContinuations,
		AlertTokenBudget:   DefaultAlertTokenBudget,
		AlertWasteRatio:    DefaultAlertWasteRatio,
		ModelRouting:       routing,
	}
}

// FromConfig decodes a shared-config JSON block on top of the defaults. An empty
// block yields the defaults. Both a bare block and a
// {"token_waste_limits": {...}} wrapper are accepted.
func FromConfig(raw string) (Limits, error) {
	l := DefaultLimits()
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return l, nil
	}
	var wrapper map[string]json.RawMessage
	if err := json.Unmarshal([]byte(raw), &wrapper); err != nil {
		return l, fmt.Errorf("tokenwaste: decode config: %w", err)
	}
	if inner, ok := wrapper[ConfigKey]; ok {
		raw = string(inner)
	}

	type plain Limits
	var override plain
	if err := json.Unmarshal([]byte(raw), &override); err != nil {
		return l, fmt.Errorf("tokenwaste: decode config block: %w", err)
	}
	if override.ToolCallCap != 0 {
		l.ToolCallCap = override.ToolCallCap
	}
	if override.ToolResultMaxBytes != 0 {
		l.ToolResultMaxBytes = override.ToolResultMaxBytes
	}
	if override.MaxContinuations != 0 {
		l.MaxContinuations = override.MaxContinuations
	}
	if override.AlertTokenBudget != 0 {
		l.AlertTokenBudget = override.AlertTokenBudget
	}
	if override.AlertWasteRatio != 0 {
		l.AlertWasteRatio = override.AlertWasteRatio
	}
	for lane, cap := range override.LaneToolCallCaps {
		key := normalizeKey(lane)
		if key == "" {
			continue
		}
		if l.LaneToolCallCaps == nil {
			l.LaneToolCallCaps = map[string]int{}
		}
		l.LaneToolCallCaps[key] = cap
	}
	for task, model := range override.ModelRouting {
		key := normalizeKey(task)
		model = strings.TrimSpace(model)
		if key == "" || model == "" {
			continue
		}
		if l.ModelRouting == nil {
			l.ModelRouting = map[string]string{}
		}
		l.ModelRouting[key] = model
	}
	return l.Normalized(), nil
}

// Normalized clamps every field into the supported range so a hand-written
// config block can never dead-end a coder turn.
func (l Limits) Normalized() Limits {
	if l.ToolCallCap < MinToolCallCap {
		if l.ToolCallCap <= 0 {
			l.ToolCallCap = DefaultToolCallCap
		} else {
			l.ToolCallCap = MinToolCallCap
		}
	}
	if l.ToolResultMaxBytes < MinToolResultMaxBytes {
		if l.ToolResultMaxBytes <= 0 {
			l.ToolResultMaxBytes = DefaultToolResultMaxBytes
		} else {
			l.ToolResultMaxBytes = MinToolResultMaxBytes
		}
	}
	if l.MaxContinuations <= 0 {
		l.MaxContinuations = DefaultMaxContinuations
	}
	if l.AlertTokenBudget <= 0 {
		l.AlertTokenBudget = DefaultAlertTokenBudget
	}
	if l.AlertWasteRatio <= 0 || l.AlertWasteRatio > 1 {
		l.AlertWasteRatio = DefaultAlertWasteRatio
	}
	if l.LaneToolCallCaps == nil {
		l.LaneToolCallCaps = map[string]int{}
	}
	for lane, cap := range l.LaneToolCallCaps {
		if cap < MinToolCallCap {
			l.LaneToolCallCaps[lane] = MinToolCallCap
		}
	}
	if l.ModelRouting == nil {
		l.ModelRouting = map[string]string{}
	}
	return l
}

// ToolCallCapForLane returns the tool-call cap for a lane, falling back to the
// default cap for unknown lanes.
func (l Limits) ToolCallCapForLane(lane string) int {
	l = l.Normalized()
	if cap, ok := l.LaneToolCallCaps[normalizeKey(lane)]; ok && cap > 0 {
		return cap
	}
	return l.ToolCallCap
}

// ModelForTask returns the configured model class for a task. An unknown task
// returns the empty string, which means "use the deployment default".
func (l Limits) ModelForTask(task string) string {
	l = l.Normalized()
	return l.ModelRouting[normalizeKey(task)]
}

// ToolCallsExhausted reports whether a lane has burned its tool-call cap.
func (l Limits) ToolCallsExhausted(lane string, used int) bool {
	return used >= l.ToolCallCapForLane(lane)
}

// ContinuationsExhausted reports whether a turn has burned its auto-continue
// allowance.
func (l Limits) ContinuationsExhausted(used int) bool {
	return used >= l.Normalized().MaxContinuations
}

// TruncateToolResult applies the tool-result byte cap. The returned bool reports
// whether the result was truncated. The marker keeps the head and the tail of an
// oversized result so both the command echo and the trailing error/summary stay
// visible to the model.
func TruncateToolResult(result string, limit int) (string, bool) {
	if limit <= 0 {
		limit = DefaultToolResultMaxBytes
	}
	if len(result) <= limit {
		return result, false
	}
	marker := fmt.Sprintf("\n\n… [tool result truncated: %d of %d bytes omitted — narrow the request or read a line range] …\n\n",
		len(result)-limit, len(result))
	if len(marker) >= limit {
		return result[:limit], true
	}
	budget := limit - len(marker)
	head := budget * 3 / 4
	tail := budget - head
	head = runeBoundaryDown(result, head)
	tail = runeBoundaryUp(result, len(result)-tail)
	return result[:head] + marker + result[tail:], true
}

// runeBoundaryDown moves i back until it sits on a UTF-8 rune start.
func runeBoundaryDown(s string, i int) int {
	for i > 0 && i < len(s) && !utf8.RuneStart(s[i]) {
		i--
	}
	return i
}

// runeBoundaryUp moves i forward until it sits on a UTF-8 rune start.
func runeBoundaryUp(s string, i int) int {
	for i < len(s) && i > 0 && !utf8.RuneStart(s[i]) {
		i++
	}
	return i
}

func normalizeKey(s string) string {
	return strings.ToLower(strings.TrimSpace(s))
}
