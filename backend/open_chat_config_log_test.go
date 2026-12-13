package backend

import (
	"strings"
	"testing"
)

// ci#1259: the config document carries bootstrap passwords (`"password":
// "random"` for generated bot accounts). It is passed either as a path or
// inline through OPEN_CHAT_CONFIG / --config, and a single-line inline document
// used as a path used to be echoed verbatim by `failed reading config path %q`.
// `log.Fatal` printed that as one huge container-log line with the complete
// document in it. The error must describe the source, never reproduce it.
func TestResolveConfigSourceErrorNeverEchoesInlineDocument(t *testing.T) {
	document := `bootstrap: {users: [{username: admin, password: "AdminPass1!"}], bots: [{bot: {username: config-bot, password: "random"}}]}`

	_, _, err := resolveConfigSource(document)
	if err == nil {
		t.Fatalf("expected a single-line inline document to be rejected as a config path")
	}
	for _, leak := range []string{"AdminPass1!", `"random"`, "bootstrap:", "config-bot"} {
		if strings.Contains(err.Error(), leak) {
			t.Fatalf("config document leaked into the error (%q): %v", leak, err)
		}
	}
	if !strings.Contains(err.Error(), "inline config document") {
		t.Fatalf("expected the error to describe the inline document, got: %v", err)
	}
	if !strings.Contains(err.Error(), "bytes") {
		t.Fatalf("expected the error to report the document size, got: %v", err)
	}
}

// A plain path stays readable in the error, and a real file keeps working.
func TestResolveConfigSourceKeepsPathReadable(t *testing.T) {
	_, _, err := resolveConfigSource("/nonexistent/open-chat.yaml")
	if err == nil {
		t.Fatalf("expected an error for a missing config path")
	}
	if !strings.Contains(err.Error(), "/nonexistent/open-chat.yaml") {
		t.Fatalf("expected the path to stay readable, got: %v", err)
	}
	if strings.Contains(err.Error(), "inline config document") {
		t.Fatalf("a plain path must not be described as an inline document: %v", err)
	}
}

func TestDescribeConfigSpec(t *testing.T) {
	tests := []struct {
		name string
		spec string
		want string
	}{
		{name: "path", spec: "/etc/open-chat/config.yaml", want: `"/etc/open-chat/config.yaml"`},
		{name: "relative path", spec: "open-chat.yaml", want: `"open-chat.yaml"`},
		{name: "empty", spec: "   ", want: "<empty>"},
		{name: "single-line yaml document", spec: `bootstrap: {users: []}`, want: "inline config document (22 bytes)"},
		{name: "json document", spec: `{"bootstrap":{"users":[]}}`, want: "inline config document (26 bytes)"},
		{name: "overlong single token", spec: strings.Repeat("a", 300), want: "inline config document (300 bytes)"},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			got := describeConfigSpec(tc.spec)
			if got != tc.want {
				t.Fatalf("describeConfigSpec(%q) = %q, want %q", tc.spec, got, tc.want)
			}
			if strings.Contains(got, "password") {
				t.Fatalf("describeConfigSpec must never echo document content: %q", got)
			}
		})
	}
}

// The startup summary reports counts only.
func TestConfigDocumentSummaryReportsCountsOnly(t *testing.T) {
	raw := []byte(`{
		"env": {"A": "1", "B": "2"},
		"integrations": {"mcp": {"OWNERS": "admin"}},
		"bootstrap": {
			"users": [{"username": "admin", "password": "AdminPass1!"}],
			"bots": [{"bot": {"username": "config-bot", "password": "random"}}]
		}
	}`)
	cfg, err := loadOpenChatConfig(raw, "inline test config")
	if err != nil {
		t.Fatalf("loadOpenChatConfig rejected the document: %v", err)
	}
	summary := configDocumentSummary(cfg)
	if strings.Contains(summary, "AdminPass1!") || strings.Contains(summary, "random") {
		t.Fatalf("the summary echoed secret values: %q", summary)
	}
	for _, want := range []string{"2 env var(s)", "1 integration block(s)", "1 bootstrap.users group(s)", "1 bootstrap.bots group(s)"} {
		if !strings.Contains(summary, want) {
			t.Fatalf("summary %q missing %q", summary, want)
		}
	}
}
