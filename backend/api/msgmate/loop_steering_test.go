package msgmate

import (
	"strings"
	"testing"
)

// ci#1949: the loop/budget steering must nudge a turn before its tool-call
// budget is gone and must keep the historic hard cap. A disabled or nil
// steering must change nothing at all.

func TestLoopSteeringNudgesBeforeTheCap(t *testing.T) {
	// 0.8 * 500 = 400: the nudge fires well before the historic 500 cap.
	steering := NewLoopSteering(DefaultLoopSteeringConfig())
	if got := steering.Check(399, 500); got != LoopSteerNone {
		t.Fatalf("Check(399, 500) = %s, want none", got)
	}
	for _, total := range []int{400, 450, 499} {
		if got := steering.Check(total, 500); got != LoopSteerNudge {
			t.Fatalf("Check(%d, 500) = %s, want nudge", total, got)
		}
	}
}

func TestLoopSteeringStopsAtTheCap(t *testing.T) {
	steering := NewLoopSteering(DefaultLoopSteeringConfig())
	for _, total := range []int{500, 501, 700} {
		if got := steering.Check(total, 500); got != LoopSteerStop {
			t.Fatalf("Check(%d, 500) = %s, want stop", total, got)
		}
	}
}

func TestLoopSteeringNudgesOncePerTurn(t *testing.T) {
	steering := NewLoopSteering(DefaultLoopSteeringConfig())
	var messages []map[string]interface{}

	if !steering.ApplyNudge(&messages) {
		t.Fatal("first ApplyNudge() = false, want true")
	}
	if steering.Nudges() != 1 {
		t.Fatalf("Nudges() = %d, want 1", steering.Nudges())
	}
	if len(messages) != 1 {
		t.Fatalf("len(messages) = %d after nudge, want 1", len(messages))
	}
	if messages[0]["role"] != "user" || messages[0]["content"] != LoopSteerNotice {
		t.Fatalf("nudge message = %v, want the steering notice as a user message", messages[0])
	}

	// The single permitted nudge is spent: the loop keeps working silently
	// until the hard cap instead of nagging the model every round.
	if got := steering.Check(420, 500); got != LoopSteerNone {
		t.Fatalf("Check(420, 500) after the nudge = %s, want none", got)
	}
	if steering.ApplyNudge(&messages) {
		t.Fatal("second ApplyNudge() = true, want false")
	}
	if len(messages) != 1 {
		t.Fatalf("len(messages) = %d after a refused nudge, want 1", len(messages))
	}
	if got := steering.Check(500, 500); got != LoopSteerStop {
		t.Fatalf("Check(500, 500) after the nudge = %s, want stop", got)
	}
}

func TestLoopSteeringDisabledNeverSteers(t *testing.T) {
	cfg := DefaultLoopSteeringConfig()
	cfg.Enabled = false
	steering := NewLoopSteering(cfg)
	var messages []map[string]interface{}

	if got := steering.Check(400, 500); got != LoopSteerNone {
		t.Fatalf("Check(400, 500) = %s, want none", got)
	}
	// The cap itself is still reported, so the caller keeps erroring out as
	// before: disabling steering changes nothing about the budget semantics.
	if got := steering.Check(500, 500); got != LoopSteerStop {
		t.Fatalf("Check(500, 500) = %s, want stop", got)
	}
	if steering.ApplyNudge(&messages) {
		t.Fatal("ApplyNudge() = true with steering disabled, want false")
	}
	if len(messages) != 0 {
		t.Fatalf("len(messages) = %d with steering disabled, want 0", len(messages))
	}
}

func TestLoopSteeringZeroConfigNeverSteers(t *testing.T) {
	steering := NewLoopSteering(LoopSteeringConfig{})
	if steering.Config().NudgeRatio != DefaultLoopSteerRatio {
		t.Fatalf("NudgeRatio = %v, want the default %v", steering.Config().NudgeRatio, DefaultLoopSteerRatio)
	}
	if got := steering.Check(400, 500); got != LoopSteerNone {
		t.Fatalf("Check(400, 500) = %s, want none for the zero-value config", got)
	}
}

func TestLoopSteeringNilIsInert(t *testing.T) {
	var steering *LoopSteering
	var messages []map[string]interface{}
	if got := steering.Check(400, 500); got != LoopSteerNone {
		t.Fatalf("nil Check = %s, want none", got)
	}
	if steering.Nudges() != 0 || steering.ApplyNudge(&messages) {
		t.Fatal("a nil LoopSteering must never steer")
	}
	if len(messages) != 0 {
		t.Fatalf("len(messages) = %d for a nil steering, want 0", len(messages))
	}
	if got := steering.Check(500, 500); got != LoopSteerNone {
		// A nil steering does not decide the cap either: the caller's own
		// totalToolCalls >= toolCallMaxTotal check keeps doing that.
		t.Fatalf("nil Check at the cap = %s, want none", got)
	}
}

func TestLoopSteeringNormalizesBadConfig(t *testing.T) {
	for _, ratio := range []float64{-1, 0, 1, 1.5, 99} {
		cfg := LoopSteeringConfig{Enabled: true, NudgeRatio: ratio, MaxNudges: -3}
		got := NewLoopSteering(cfg).Config()
		if got.NudgeRatio != DefaultLoopSteerRatio {
			t.Fatalf("ratio %v normalised to %v, want %v", ratio, got.NudgeRatio, DefaultLoopSteerRatio)
		}
		if got.MaxNudges != DefaultLoopSteerMaxNudges {
			t.Fatalf("MaxNudges -3 normalised to %d, want %d", got.MaxNudges, DefaultLoopSteerMaxNudges)
		}
	}
}

func TestLoopSteeringSmallBudgets(t *testing.T) {
	steering := NewLoopSteering(DefaultLoopSteeringConfig())
	// A cap too small for a separate summary round never nudges: the loop goes
	// straight to the cap.
	for _, max := range []int{1, 2} {
		if got := steering.Check(0, max); got != LoopSteerNone {
			t.Fatalf("Check(0, %d) = %s, want none", max, got)
		}
		if got := steering.Check(max, max); got != LoopSteerStop {
			t.Fatalf("Check(%d, %d) = %s, want stop", max, max, got)
		}
	}
	// maxTotal=3: ceil(0.8*3)=3 clamps to 2, so the nudge still fires once.
	if got := steering.Check(2, 3); got != LoopSteerNudge {
		t.Fatalf("Check(2, 3) = %s, want nudge", got)
	}
	// A non-positive cap falls back to the compiled-in default cap (500).
	if got := steering.Check(400, 0); got != LoopSteerNudge {
		t.Fatalf("Check(400, 0) = %s, want nudge against DefaultToolCallMaxTotal", got)
	}
}

func TestLoopSteeringCustomRatioAndNudges(t *testing.T) {
	steering := NewLoopSteering(LoopSteeringConfig{Enabled: true, NudgeRatio: 0.5, MaxNudges: 2})
	var messages []map[string]interface{}
	if got := steering.Check(249, 500); got != LoopSteerNone {
		t.Fatalf("Check(249, 500) = %s, want none", got)
	}
	if got := steering.Check(250, 500); got != LoopSteerNudge {
		t.Fatalf("Check(250, 500) = %s, want nudge", got)
	}
	if !steering.ApplyNudge(&messages) || !steering.ApplyNudge(&messages) {
		t.Fatal("two nudges configured, both must be granted")
	}
	if steering.ApplyNudge(&messages) {
		t.Fatal("third nudge must be refused")
	}
	if steering.Nudges() != 2 || len(messages) != 2 {
		t.Fatalf("Nudges() = %d with %d messages, want 2 and 2", steering.Nudges(), len(messages))
	}
}

func TestLoopSteeringFromEnv(t *testing.T) {
	t.Setenv(LoopSteerEnabledEnv, "false")
	if LoopSteeringConfigFromEnv().Enabled {
		t.Fatal("LOOP_STEER_ENABLED=false must disable steering")
	}
	t.Setenv(LoopSteerEnabledEnv, "true")
	t.Setenv(LoopSteerRatioEnv, "0.5")
	t.Setenv(LoopSteerMaxNudgesEnv, "3")
	cfg := LoopSteeringConfigFromEnv()
	if !cfg.Enabled || cfg.NudgeRatio != 0.5 || cfg.MaxNudges != 3 {
		t.Fatalf("resolved config = %+v, want enabled, ratio 0.5, 3 nudges", cfg)
	}
	// Invalid values are ignored, not fatal.
	t.Setenv(LoopSteerRatioEnv, "not-a-ratio")
	t.Setenv(LoopSteerMaxNudgesEnv, "many")
	cfg = LoopSteeringConfigFromEnv()
	if cfg.NudgeRatio != DefaultLoopSteerRatio || cfg.MaxNudges != DefaultLoopSteerMaxNudges {
		t.Fatalf("invalid env values resolved to %+v, want the defaults", cfg)
	}
}

func TestLoopSteeringNoticeIsNonEmpty(t *testing.T) {
	if strings.TrimSpace(LoopSteerNotice) == "" {
		t.Fatal("the steering notice must never be empty")
	}
	// The nudge must be recognisable as a steering instruction to the model.
	if !strings.HasPrefix(LoopSteerNotice, "[loop steering]") {
		t.Fatalf("notice %q must carry the loop steering marker", LoopSteerNotice)
	}
	if LoopSteerNone.String() != "none" || LoopSteerNudge.String() != "nudge" || LoopSteerStop.String() != "stop" {
		t.Fatal("decision strings must stay none/nudge/stop for log assertions")
	}
}
