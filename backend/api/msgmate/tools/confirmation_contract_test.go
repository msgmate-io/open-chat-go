package tools

import "testing"

func TestConfirmationContractOutcomes(t *testing.T) {
	cases := []struct {
		name         string
		required     bool
		autoApproved bool
		blocks       bool
		wantOutcome  ConfirmationOutcome
	}{
		{"plain call", false, false, false, ConfirmationNotRequired},
		{"trust auto approved", false, true, false, ConfirmationAutoApproved},
		{"needs approval", true, false, true, ConfirmationRequired},
		{"required wins over auto approval", true, true, true, ConfirmationRequired},
	}
	for _, tc := range cases {
		c := NewConfirmationContract(tc.required, tc.autoApproved, "  because  ", true)
		if c.Outcome != tc.wantOutcome {
			t.Fatalf("%s: outcome = %q, want %q", tc.name, c.Outcome, tc.wantOutcome)
		}
		if c.BlocksExecution() != tc.blocks {
			t.Fatalf("%s: BlocksExecution = %v, want %v", tc.name, c.BlocksExecution(), tc.blocks)
		}
		if c.Reason != "because" {
			t.Fatalf("%s: reason not trimmed: %q", tc.name, c.Reason)
		}
		if !c.ContinueAfterExecute {
			t.Fatalf("%s: continue_after_execute lost", tc.name)
		}
		if c.EmitsSeparateMessage() {
			t.Fatalf("%s: a confirmable call must never emit a separate message", tc.name)
		}
	}
}

func TestConfirmationContractRoundTrip(t *testing.T) {
	in := NewConfirmationContract(true, false, "writes a file", false)
	raw, err := in.Encode()
	if err != nil {
		t.Fatalf("encode: %v", err)
	}
	out := ParseConfirmationContract(raw)
	if out != in {
		t.Fatalf("round trip mismatch: got %+v want %+v", out, in)
	}
	for _, raw := range []string{"", "   ", "not json", `{"outcome":"bogus"}`} {
		if got := ParseConfirmationContract(raw); got.Outcome != ConfirmationNotRequired {
			t.Fatalf("payload %q degraded to %q, want not_required", raw, got.Outcome)
		}
	}
}
