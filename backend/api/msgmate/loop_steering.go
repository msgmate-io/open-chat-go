package msgmate

import (
	"math"
	"os"
	"strconv"
	"strings"
)

// ci#1949: coding agents must not run away to hundreds of tool calls and then
// hit the per-chat cap with nothing to show. The tool loop therefore steers a
// long turn: once a share of the tool-call budget is spent, the turn is nudged
// - a synthetic user message asking the agent to stop calling tools and write
// its summary while it still has budget. The hard cap itself is unchanged (the
// turn still ends with TurnEndedToolCallCap / the toolCallCapError text, and
// the ci#709 terminal text machinery guarantees the turn does not end on an
// empty message), and so are the auto-continue semantics and markers.
//
// The steering is configurable through the environment so an operator can
// disable it or move the nudge point without a rebuild:
//
//	LOOP_STEER_ENABLED     "false"/"0" disables steering (default: on)
//	LOOP_STEER_RATIO       0 < ratio < 1, share of the total cap at which the
//	                       nudge fires (default: 0.8)
//	LOOP_STEER_MAX_NUDGES  how many nudges a single turn may receive
//	                       (default: 1)

// LoopSteerDecision is the steering decision for the current tool-loop round.
type LoopSteerDecision int

const (
	// LoopSteerNone means the loop keeps running without a steering message.
	LoopSteerNone LoopSteerDecision = iota
	// LoopSteerNudge means the turn is close to its tool-call cap and the agent
	// must be asked to stop calling tools and summarise its work.
	LoopSteerNudge
	// LoopSteerStop means the tool-call cap is reached; the turn ends here.
	LoopSteerStop
)

// String makes the decision readable in logs and test failures.
func (d LoopSteerDecision) String() string {
	switch d {
	case LoopSteerNudge:
		return "nudge"
	case LoopSteerStop:
		return "stop"
	default:
		return "none"
	}
}

const (
	// LoopSteerEnabledEnv / LoopSteerRatioEnv / LoopSteerMaxNudgesEnv configure
	// the ci#1949 loop steering (see the comment at the top of this file).
	LoopSteerEnabledEnv   = "LOOP_STEER_ENABLED"
	LoopSteerRatioEnv     = "LOOP_STEER_RATIO"
	LoopSteerMaxNudgesEnv = "LOOP_STEER_MAX_NUDGES"

	// DefaultLoopSteerRatio is the share of the total tool-call cap at which the
	// steering nudge fires. 0.8 leaves the agent a fifth of its budget to write
	// the summary instead of discovering the wall at 500/500.
	DefaultLoopSteerRatio = 0.8
	// DefaultLoopSteerMaxNudges is how many steering nudges one turn may get.
	// One is deliberate: a second nudge is one more provider round spent on a
	// model that already ignored the first.
	DefaultLoopSteerMaxNudges = 1

	// loopSteerMinCap is the smallest total cap that still gets a nudge: below
	// it the remaining budget cannot hold a separate summary round, so the loop
	// goes straight to the cap.
	loopSteerMinCap = 3

	// LoopSteerNotice is the synthetic user message appended to the turn when
	// the agent crosses the steering ratio.
	LoopSteerNotice = "[loop steering] You are close to this turn's tool-call budget. " +
		"Stop calling tools now and write the final answer: what you changed or " +
		"found, what is verified, and what is still open. Do not start new work."
)

// LoopSteeringConfig is the resolved steering configuration of one turn.
type LoopSteeringConfig struct {
	// Enabled turns steering on. The zero value is disabled; use
	// DefaultLoopSteeringConfig or LoopSteeringConfigFromEnv for the defaults.
	Enabled bool
	// NudgeRatio is the share of the total cap at which the nudge fires.
	NudgeRatio float64
	// MaxNudges is how many steering nudges a single turn may receive.
	MaxNudges int
}

// DefaultLoopSteeringConfig returns the compiled-in steering defaults.
func DefaultLoopSteeringConfig() LoopSteeringConfig {
	return LoopSteeringConfig{
		Enabled:    true,
		NudgeRatio: DefaultLoopSteerRatio,
		MaxNudges:  DefaultLoopSteerMaxNudges,
	}
}

// LoopSteeringConfigFromEnv resolves the steering configuration from the
// process environment, falling back to the defaults for unset or invalid
// values. An invalid value is ignored rather than fatal so a typo in the
// deployment config cannot break a turn.
func LoopSteeringConfigFromEnv() LoopSteeringConfig {
	cfg := DefaultLoopSteeringConfig()
	if raw := strings.TrimSpace(os.Getenv(LoopSteerEnabledEnv)); raw != "" {
		if enabled, err := strconv.ParseBool(raw); err == nil {
			cfg.Enabled = enabled
		}
	}
	if raw := strings.TrimSpace(os.Getenv(LoopSteerRatioEnv)); raw != "" {
		if ratio, err := strconv.ParseFloat(raw, 64); err == nil {
			cfg.NudgeRatio = ratio
		}
	}
	if raw := strings.TrimSpace(os.Getenv(LoopSteerMaxNudgesEnv)); raw != "" {
		if n, err := strconv.Atoi(raw); err == nil {
			cfg.MaxNudges = n
		}
	}
	return normalizeLoopSteeringConfig(cfg)
}

// normalizeLoopSteeringConfig keeps a configuration usable: an out-of-range
// ratio or a negative nudge count falls back to the defaults instead of
// producing a steering decision that can never fire.
func normalizeLoopSteeringConfig(cfg LoopSteeringConfig) LoopSteeringConfig {
	if cfg.NudgeRatio <= 0 || cfg.NudgeRatio >= 1 || math.IsNaN(cfg.NudgeRatio) {
		cfg.NudgeRatio = DefaultLoopSteerRatio
	}
	if cfg.MaxNudges < 0 {
		cfg.MaxNudges = DefaultLoopSteerMaxNudges
	}
	return cfg
}

// LoopSteering is the per-turn steering state: it decides when the agent is
// nudged and when the hard cap applies, and remembers how many nudges the turn
// already received. A nil *LoopSteering never steers, so a caller that has not
// configured steering keeps the historic behaviour.
type LoopSteering struct {
	cfg    LoopSteeringConfig
	nudges int
}

// NewLoopSteering builds the per-turn steering for a resolved configuration.
func NewLoopSteering(cfg LoopSteeringConfig) *LoopSteering {
	return &LoopSteering{cfg: normalizeLoopSteeringConfig(cfg)}
}

// LoopSteeringFromEnv builds the per-turn steering of the tool loop from the
// process environment with the compiled-in defaults.
func LoopSteeringFromEnv() *LoopSteering {
	return NewLoopSteering(LoopSteeringConfigFromEnv())
}

// Config returns the resolved configuration.
func (s *LoopSteering) Config() LoopSteeringConfig {
	if s == nil {
		return LoopSteeringConfig{}
	}
	return s.cfg
}

// Nudges returns how many steering nudges the turn has already received.
func (s *LoopSteering) Nudges() int {
	if s == nil {
		return 0
	}
	return s.nudges
}

// Check reports what the loop should do with totalCalls spent out of maxTotal.
// It is a pure function of the counters: consuming a nudge is a separate,
// explicit step (ApplyNudge), so a caller can log or test the decision before
// acting on it. A maxTotal below 1 falls back to DefaultToolCallMaxTotal,
// matching the tool loop's own normalisation.
func (s *LoopSteering) Check(totalCalls, maxTotal int) LoopSteerDecision {
	if s == nil {
		return LoopSteerNone
	}
	if maxTotal < 1 {
		maxTotal = DefaultToolCallMaxTotal
	}
	if totalCalls >= maxTotal {
		return LoopSteerStop
	}
	if !s.cfg.Enabled || s.nudges >= s.cfg.MaxNudges || maxTotal < loopSteerMinCap {
		return LoopSteerNone
	}
	threshold := int(math.Ceil(s.cfg.NudgeRatio * float64(maxTotal)))
	if threshold < 1 {
		threshold = 1
	}
	if threshold >= maxTotal {
		threshold = maxTotal - 1
	}
	if totalCalls >= threshold {
		return LoopSteerNudge
	}
	return LoopSteerNone
}

// ApplyNudge appends the steering nudge to the turn's message list when the
// turn is still allowed one, and reports whether a nudge was appended.
func (s *LoopSteering) ApplyNudge(messages *[]map[string]interface{}) bool {
	if s == nil || !s.cfg.Enabled || s.nudges >= s.cfg.MaxNudges {
		return false
	}
	s.nudges++
	*messages = append(*messages, map[string]interface{}{
		"role":    "user",
		"content": LoopSteerNotice,
	})
	return true
}
