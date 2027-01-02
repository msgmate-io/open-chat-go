package codercontext

import "testing"

func TestForgivingRepoArg(t *testing.T) {
	aliases := map[string]string{
		"open-chat-go-ci":      "msgmate-io/open-chat-go-ci",
		"open-chat-go":         "open-chat/open-chat-go",
		"git_integration":      "msgmate-io/open-chat-go-git-integration",
		"Open-Chat-Go-CI":      "msgmate-io/open-chat-go-ci",
		"  msgmate-io/ignored": "",
	}

	cases := []struct {
		name    string
		raw     string
		want    string
		wantErr bool
	}{
		{"canonical", "open-chat/open-chat-go", "open-chat/open-chat-go", false},
		{"trimmed and quoted", "  \"open-chat/open-chat-go\" ", "open-chat/open-chat-go", false},
		{"https url", "https://git.msgmate.io/msgmate-io/open-chat-go-ci", "msgmate-io/open-chat-go-ci", false},
		{"https url with .git and slash", "https://git.msgmate.io/msgmate-io/open-chat-go-ci.git/", "msgmate-io/open-chat-go-ci", false},
		{"api repos url", "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci", "msgmate-io/open-chat-go-ci", false},
		{"scp style", "git@git.msgmate.io:msgmate-io/open-chat-go-ci.git", "msgmate-io/open-chat-go-ci", false},
		{"short alias", "open-chat-go-ci", "msgmate-io/open-chat-go-ci", false},
		{"short alias uppercase from table", "Open-Chat-Go-CI", "msgmate-io/open-chat-go-ci", false},
		{"short alias module dir", "git_integration", "msgmate-io/open-chat-go-git-integration", false},
		{"deep group prefix keeps owner/name", "org/sub/open-chat/open-chat-go", "open-chat/open-chat-go", false},
		{"unknown short name", "nope-ci", "", true},
		{"empty", "", "", true},
		{"only a slash", "/", "", true},
		{"incomplete owner", "msgmate-io/", "", true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ForgivingRepoArg(tc.raw, aliases)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("ForgivingRepoArg(%q) = %q, want error", tc.raw, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("ForgivingRepoArg(%q) unexpected error: %v", tc.raw, err)
			}
			if got != tc.want {
				t.Fatalf("ForgivingRepoArg(%q) = %q, want %q", tc.raw, got, tc.want)
			}
		})
	}

	// A nil alias table must not panic and must still accept owner/name.
	if got, err := ForgivingRepoArg("open-chat/open-chat-go", nil); err != nil || got != "open-chat/open-chat-go" {
		t.Fatalf("nil aliases: got %q, %v", got, err)
	}
}

func TestForgivingRunIDArg(t *testing.T) {
	cases := []struct {
		raw     string
		want    int64
		wantErr bool
	}{
		{"12345", 12345, false},
		{" 12345 ", 12345, false},
		{"#12345", 12345, false},
		{"run 12345", 12345, false},
		{"run_id: 12345", 12345, false},
		{"12345", 12345, false},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/actions/runs/12345", 12345, false},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/actions/runs/12345/jobs", 12345, false},
		{"https://git.msgmate.io/msgmate-io/open-chat-go-ci/actions/runs/12345/attempts/2", 12345, false},
		{"https://api.github.com/repos/o/n/actions/runs/12345?per_page=5", 12345, false},
		{"", 0, true},
		{"abc", 0, true},
		{"0", 0, true},
		{"-5", 0, true},
		{"https://git.msgmate.io/owner/repo/actions/runs/", 0, true},
	}

	for _, tc := range cases {
		got, err := ForgivingRunIDArg(tc.raw)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ForgivingRunIDArg(%q) = %d, want error", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ForgivingRunIDArg(%q) unexpected error: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ForgivingRunIDArg(%q) = %d, want %d", tc.raw, got, tc.want)
		}
	}
}

func TestForgivingWorkspacePathArg(t *testing.T) {
	const root = "/workspace/coder-4976c907/open-chat-go"

	cases := []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{"backend/main.go", "backend/main.go", false},
		{"./backend/main.go", "backend/main.go", false},
		{"backend//main.go", "backend/main.go", false},
		{"backend\\main.go", "backend/main.go", false},
		{"/workspace/coder-4976c907/open-chat-go/backend/main.go", "backend/main.go", false},
		{"/workspace/other-sandbox/open-chat-go/backend/main.go", "backend/main.go", false},
		{root, ".", false},
		{"/workspace/coder-4976c907/open-chat-go/", ".", false},
		{".", ".", false},
		{"", "", true}, // an empty path is still an explicit error
		// Never relaxes the escape guard.
		{"../etc/passwd", "", true},
		{"/workspace/coder-4976c907/open-chat-go/../../etc/passwd", "", true},
	}

	for _, tc := range cases {
		got, err := ForgivingWorkspacePathArg(tc.raw, root)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ForgivingWorkspacePathArg(%q) = %q, want error", tc.raw, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ForgivingWorkspacePathArg(%q) unexpected error: %v", tc.raw, err)
		}
		if got != tc.want {
			t.Fatalf("ForgivingWorkspacePathArg(%q) = %q, want %q", tc.raw, got, tc.want)
		}
	}
}

func TestForgivingBranchArg(t *testing.T) {
	cases := []struct {
		raw     string
		current string
		want    string
		wantErr bool
	}{
		{"feature/x", "dev", "feature/x", false},
		{"  feature/x ", "dev", "feature/x", false},
		{"refs/heads/feature/x", "dev", "feature/x", false},
		{"origin/feature/x", "dev", "feature/x", false},
		// Empty / placeholder values fall back to the workspace branch.
		{"", "dev", "dev", false},
		{"   ", "dev", "dev", false},
		{"current", "dev", "dev", false},
		{"HEAD", "dev", "dev", false},
		{"self", "dev", "dev", false},
		{"auto", "dev", "dev", false},
		{"<current>", "dev", "dev", false},
		// Nothing to fall back to: still an explicit error.
		{"", "", "", true},
		{"current", "  ", "", true},
	}

	for _, tc := range cases {
		got, err := ForgivingBranchArg(tc.raw, tc.current)
		if tc.wantErr {
			if err == nil {
				t.Fatalf("ForgivingBranchArg(%q, %q) = %q, want error", tc.raw, tc.current, got)
			}
			continue
		}
		if err != nil {
			t.Fatalf("ForgivingBranchArg(%q, %q) unexpected error: %v", tc.raw, tc.current, err)
		}
		if got != tc.want {
			t.Fatalf("ForgivingBranchArg(%q, %q) = %q, want %q", tc.raw, tc.current, got, tc.want)
		}
	}
}
