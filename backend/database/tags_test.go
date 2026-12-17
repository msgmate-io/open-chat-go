package database

import "testing"

func TestNormalizeTag(t *testing.T) {
	cases := map[string]string{
		"  Integration:MsgMate ": "integration:msgmate",
		"#ops":                   "ops",
		"a.b_c-d/e:f":            "a.b_c-d/e:f",
	}
	for in, want := range cases {
		got, err := NormalizeTag(in)
		if err != nil {
			t.Fatalf("NormalizeTag(%q) errored: %v", in, err)
		}
		if got != want {
			t.Fatalf("NormalizeTag(%q) = %q, want %q", in, got, want)
		}
	}
	for _, bad := range []string{"", "   ", "-lead", "trail-", "with space", "emoji\u2764"} {
		if _, err := NormalizeTag(bad); err == nil {
			t.Fatalf("NormalizeTag(%q) should fail", bad)
		}
	}
}

func TestNormalizeTagsLenientDedupes(t *testing.T) {
	got := NormalizeTagsLenient([]string{"Ops", "ops", "  ", "beta", "-bad"})
	if len(got) != 2 || got[0] != "beta" || got[1] != "ops" {
		t.Fatalf("unexpected normalized tags: %#v", got)
	}
}

func TestSelfServiceTagsRejectsIntegrationPrefix(t *testing.T) {
	if _, err := SelfServiceTags([]string{"integration:msgmate"}); err == nil {
		t.Fatal("expected reserved tag error")
	}
	tags, err := SelfServiceTags([]string{"ops", "beta"})
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if len(tags) != 2 {
		t.Fatalf("expected two tags, got %#v", tags)
	}
}

func TestAddAndRemoveTag(t *testing.T) {
	set, err := AddTag(nil, "Ops")
	if err != nil {
		t.Fatalf("AddTag errored: %v", err)
	}
	set, err = AddTag(set, "ops")
	if err != nil {
		t.Fatalf("AddTag errored: %v", err)
	}
	if len(set) != 1 || set[0] != "ops" {
		t.Fatalf("expected deduped tag set, got %#v", set)
	}
	if !HasTag(set, "OPS") {
		t.Fatal("HasTag should be case-insensitive")
	}
	if got := RemoveTag(set, "ops"); len(got) != 0 {
		t.Fatalf("expected empty set, got %#v", got)
	}
}

func TestIntegrationTag(t *testing.T) {
	if got := IntegrationTag("MsgMate Chat"); got != "integration:msgmate-chat" {
		t.Fatalf("unexpected integration tag %q", got)
	}
	if got := IntegrationTag("  "); got != "" {
		t.Fatalf("expected empty integration tag, got %q", got)
	}
	if !IsIntegrationTag("Integration:X") {
		t.Fatal("expected integration tag detection")
	}
}

func TestTagMatchesFilter(t *testing.T) {
	tags := []string{"ops", "integration:msgmate"}
	if !TagMatchesFilter(tags, "integration:*") {
		t.Fatal("prefix filter should match")
	}
	if TagMatchesFilter(tags, "beta") {
		t.Fatal("unrelated filter should not match")
	}
}
