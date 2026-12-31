package msgmate

import (
	"strings"
	"testing"
)

func TestAppendTypedFirstShellPolicyAddsPolicyOnce(t *testing.T) {
	prompt := AppendTypedFirstShellPolicy("You are a helpful assistant.")
	if !strings.Contains(prompt, TypedFirstShellPolicyMarker) {
		t.Fatalf("policy marker missing from composed prompt: %q", prompt)
	}
	for _, want := range []string{
		"Typed tools first",
		"last resort",
		"No-secret policy",
		"never read credential files",
	} {
		if !strings.Contains(prompt, want) {
			t.Fatalf("policy guidance %q missing from composed prompt", want)
		}
	}
	again := AppendTypedFirstShellPolicy(prompt)
	if strings.Count(again, TypedFirstShellPolicyMarker) != 1 {
		t.Fatalf("policy block duplicated: %d markers", strings.Count(again, TypedFirstShellPolicyMarker))
	}
	if again != prompt {
		t.Fatalf("re-appending the policy changed the prompt")
	}
}

func TestAppendTypedFirstShellPolicyHandlesEmptyAndExistingPrompt(t *testing.T) {
	if got := AppendTypedFirstShellPolicy("   "); got != TypedFirstShellPolicyGuidance() {
		t.Fatalf("empty prompt should yield the bare policy block")
	}
	existing := "custom prompt\n\n" + TypedFirstShellPolicyGuidance()
	if got := AppendTypedFirstShellPolicy(existing); got != existing {
		t.Fatalf("prompt already carrying the policy must be returned unchanged")
	}
}
