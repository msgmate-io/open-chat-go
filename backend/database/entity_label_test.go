package database

import "testing"

func TestNormalizeLabel(t *testing.T) {
	cases := map[string]string{
		"  Integration:OpenCode  ": "integration:opencode",
		"my tag":                   "my-tag",
		"Weird!@#Chars":            "weird@chars",
		"":                         "",
		":::":                      "",
		"UPPER_lower.dot":          "upper_lower.dot",
	}
	for in, want := range cases {
		if got := NormalizeLabel(in); got != want {
			t.Fatalf("NormalizeLabel(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestNormalizeLabelsDeduplicates(t *testing.T) {
	got := NormalizeLabels([]string{" Beta", "alpha", "beta", "   ", "ALPHA"})
	want := []string{"beta", "alpha"}
	if len(got) != len(want) {
		t.Fatalf("NormalizeLabels = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("NormalizeLabels = %v, want %v", got, want)
		}
	}
}

func TestIsReservedLabel(t *testing.T) {
	if !IsReservedLabel("integration:opencode") {
		t.Fatal("integration labels must be reserved")
	}
	if !IsReservedLabel("system:verified") {
		t.Fatal("system labels must be reserved")
	}
	if IsReservedLabel("my-own-tag") {
		t.Fatal("self labels must not be reserved")
	}
}
