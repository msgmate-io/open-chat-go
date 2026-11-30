package devloopdoc

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAnchoredClosingLine(t *testing.T) {
	cases := []struct {
		name  string
		body  string
		issue string
		want  bool
	}{
		{
			name:  "standalone line",
			body:  "Some body.\n\nCloses msgmate-io/open-chat-go-ci#1207\n",
			issue: "1207",
			want:  true,
		},
		{
			name:  "last line without trailing newline",
			body:  "Closes msgmate-io/open-chat-go-ci#1207",
			issue: "1207",
			want:  true,
		},
		{
			name:  "crlf line endings",
			body:  "Body\r\nCloses msgmate-io/open-chat-go-ci#1207\r\n",
			issue: "1207",
			want:  true,
		},
		{
			name:  "bullet prefix breaks the anchor",
			body:  "- Closes msgmate-io/open-chat-go-ci#1207",
			issue: "1207",
			want:  false,
		},
		{
			name:  "bold marker breaks the anchor",
			body:  "**Closes msgmate-io/open-chat-go-ci#1207**",
			issue: "1207",
			want:  false,
		},
		{
			name:  "backtick span breaks the anchor",
			body:  "`Closes msgmate-io/open-chat-go-ci#1207`",
			issue: "1207",
			want:  false,
		},
		{
			name:  "trailing prose breaks the anchor",
			body:  "Closes msgmate-io/open-chat-go-ci#1207 (see above)",
			issue: "1207",
			want:  false,
		},
		{
			name:  "other issue number",
			body:  "Closes msgmate-io/open-chat-go-ci#1208",
			issue: "1207",
			want:  false,
		},
		{
			name:  "github repo instead of the tracker",
			body:  "Closes msgmate-io/open-chat-go#1207",
			issue: "1207",
			want:  false,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := AnchoredClosingLine(tc.body, tc.issue); got != tc.want {
				t.Fatalf("AnchoredClosingLine(%q, %q) = %v, want %v", tc.body, tc.issue, got, tc.want)
			}
		})
	}
}

func TestMissingReportsEveryUnsatisfiedMarker(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "DEVELOPMENT.md"), []byte("nothing useful\n"), 0o644); err != nil {
		t.Fatalf("seed DEVELOPMENT.md: %v", err)
	}
	if err := os.WriteFile(filepath.Join(root, "AGENTS.md"), []byte("nothing useful\n"), 0o644); err != nil {
		t.Fatalf("seed AGENTS.md: %v", err)
	}

	misses := Missing(root)
	// DEVELOPMENT.md misses the tracker host, the closing line and the ticket
	// write-back; AGENTS.md misses the closing line.
	if len(misses) != 4 {
		t.Fatalf("expected 4 misses, got %d: %v", len(misses), misses)
	}
	joined := strings.Join(misses, "\n")
	if !strings.Contains(joined, "git.msgmate.io") {
		t.Fatalf("expected a miss naming the tracker host, got: %s", joined)
	}
	if !strings.Contains(joined, "Closes msgmate-io/open-chat-go-ci#") {
		t.Fatalf("expected a miss naming the closing line, got: %s", joined)
	}
	if !strings.Contains(joined, "--comment-if-changed") {
		t.Fatalf("expected a miss naming the ticket write-back, got: %s", joined)
	}
}

func TestMissingReportsUnreadableFile(t *testing.T) {
	misses := Missing(t.TempDir())
	if len(misses) == 0 {
		t.Fatal("expected misses for a directory without the playbook files")
	}
	for _, miss := range misses {
		if !strings.Contains(miss, "unreadable") {
			t.Fatalf("expected an unreadable-file miss, got: %s", miss)
		}
	}
}

func TestMissingIsEmptyForTheRepositoryDocs(t *testing.T) {
	// The real playbook and agent instructions must satisfy the contract the
	// loop depends on; this is the regression guard the package exists for.
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "DEVELOPMENT.md")); err != nil {
		t.Skipf("repository root not available: %v", err)
	}
	if misses := Missing(root); len(misses) > 0 {
		t.Fatalf("the documented development-loop contract regressed:\n%s", strings.Join(misses, "\n"))
	}
}

func TestMissingDeploymentEnvReportsDroppedForgeVariable(t *testing.T) {
	root := t.TempDir()
	complete := ""
	for _, name := range DeploymentEnv {
		complete += "      " + name + ": ${" + name + ":-}\n"
	}
	if err := os.WriteFile(filepath.Join(root, "docker-compose.ci.yaml"), []byte(complete), 0o644); err != nil {
		t.Fatalf("seed docker-compose.ci.yaml: %v", err)
	}
	// The local stack lost the token line: only that variable must be reported.
	dropped := strings.Replace(complete, "      OPEN_CHAT_GIT_FORGEJO_TOKEN: ${OPEN_CHAT_GIT_FORGEJO_TOKEN:-}\n", "", 1)
	if err := os.WriteFile(filepath.Join(root, "docker-compose.yaml"), []byte(dropped), 0o644); err != nil {
		t.Fatalf("seed docker-compose.yaml: %v", err)
	}

	misses := MissingDeploymentEnv(root)
	if len(misses) != 1 {
		t.Fatalf("expected exactly one miss, got %d: %v", len(misses), misses)
	}
	if !strings.Contains(misses[0], "docker-compose.yaml") || !strings.Contains(misses[0], "OPEN_CHAT_GIT_FORGEJO_TOKEN") {
		t.Fatalf("expected the miss to name the file and the variable, got: %s", misses[0])
	}
}

func TestMissingDeploymentEnvReportsUnreadableComposeFile(t *testing.T) {
	misses := MissingDeploymentEnv(t.TempDir())
	if len(misses) == 0 {
		t.Fatal("expected misses for a directory without compose files")
	}
	for _, miss := range misses {
		if !strings.Contains(miss, "unreadable") {
			t.Fatalf("expected an unreadable-file miss, got: %s", miss)
		}
	}
}

func TestMissingDeploymentEnvIsEmptyForTheRepositoryComposeFiles(t *testing.T) {
	// The shipped compose files must keep forwarding the forge routing; without
	// them the ci.msgmate.io deployment reads github.com instead of the tracker.
	root := filepath.Join("..", "..")
	if _, err := os.Stat(filepath.Join(root, "docker-compose.ci.yaml")); err != nil {
		t.Skipf("repository root not available: %v", err)
	}
	if misses := MissingDeploymentEnv(root); len(misses) > 0 {
		t.Fatalf("the deployment forge wiring regressed:\n%s", strings.Join(misses, "\n"))
	}
}

func TestMarkersCoverTheTrackerHostAndClosingLine(t *testing.T) {
	markers := Markers()
	if len(markers) == 0 {
		t.Fatal("expected at least one marker")
	}
	var coversHost, coversClosing, coversWriteBack bool
	for _, marker := range markers {
		if marker.Needle == TrackerHost {
			coversHost = true
		}
		if strings.HasPrefix(marker.Needle, ClosingKeyword+" "+TrackerRepo+"#") {
			coversClosing = true
		}
		// ci#1207: a pull request nobody wrote back on is the loop's silent
		// stall, so the write-back procedure must stay documented too.
		if marker.Needle == "--comment-if-changed" {
			coversWriteBack = true
		}
		if len(marker.Files) == 0 {
			t.Fatalf("marker %q names no files", marker.Description)
		}
	}
	if !coversHost || !coversClosing || !coversWriteBack {
		t.Fatalf("markers must cover the tracker host, the anchored closing line and the ticket write-back: %+v", markers)
	}
}
