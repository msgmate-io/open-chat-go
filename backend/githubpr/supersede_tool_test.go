package githubpr

import (
	"context"
	"testing"
)

// TestRunSweepSupersededToolRequiresBothKeys pins the two-key design of the
// typed sweep: a covered PR is only closed when the caller passes apply=true
// *and* the operator switch OPEN_CHAT_GITHUB_SUPERSEDE_AUTO_CLOSE is on. Any
// other combination is a dry run that reports the verdict without touching the
// pull request (ci#1215).
func TestRunSweepSupersededToolRequiresBothKeys(t *testing.T) {
	ctx := context.Background()

	covered := func(t *testing.T) *fakeGitHub {
		t.Helper()
		return newFakeGitHub(t, fakePull{
			number: 71, openedAt: "2024-01-01T00:00:00Z", files: []string{"backend/a.go"},
		}, fakePull{
			number: 72, openedAt: "2024-01-02T00:00:00Z", files: []string{"backend/a.go", "backend/b.go"},
		})
	}

	t.Run("apply is ignored while the operator switch is off", func(t *testing.T) {
		t.Setenv("OPEN_CHAT_GITHUB_SUPERSEDE_AUTO_CLOSE", "")
		server := covered(t)

		result, err := server.client(t).RunSweepSupersededTool(ctx, []byte(`{"apply":true}`))
		if err != nil {
			t.Fatalf("RunSweepSupersededTool: %v", err)
		}
		if !result.DryRun {
			t.Fatalf("DryRun = false, want true while the operator switch is off")
		}
		if len(result.Closed) != 0 {
			t.Fatalf("Closed = %v, want none", result.Closed)
		}
		if server.closeAttempts(71) != 0 {
			t.Fatalf("#71 received a close attempt with the operator switch off")
		}
	})

	t.Run("apply without the flag is a dry run", func(t *testing.T) {
		t.Setenv("OPEN_CHAT_GITHUB_SUPERSEDE_AUTO_CLOSE", "1")
		server := covered(t)

		result, err := server.client(t).RunSweepSupersededTool(ctx, []byte(`{}`))
		if err != nil {
			t.Fatalf("RunSweepSupersededTool: %v", err)
		}
		if !result.DryRun {
			t.Fatalf("DryRun = false, want true when apply was omitted")
		}
		if server.closeAttempts(71) != 0 {
			t.Fatalf("#71 received a close attempt although apply was omitted")
		}
	})

	t.Run("apply with the switch on closes the covered PR", func(t *testing.T) {
		t.Setenv("OPEN_CHAT_GITHUB_SUPERSEDE_AUTO_CLOSE", "1")
		server := covered(t)

		result, err := server.client(t).RunSweepSupersededTool(ctx, []byte(`{"repo":"owner/repo","base":"dev","apply":true}`))
		if err != nil {
			t.Fatalf("RunSweepSupersededTool: %v", err)
		}
		if result.DryRun {
			t.Fatalf("DryRun = true, want false")
		}
		if len(result.Closed) != 1 || result.Closed[0] != 71 {
			t.Fatalf("Closed = %v, want [71]", result.Closed)
		}
		if result.Decisions[71].CoveredBy != 72 {
			t.Fatalf("#71 CoveredBy = %d, want 72", result.Decisions[71].CoveredBy)
		}
	})

	t.Run("defaults to the dev integration trunk", func(t *testing.T) {
		server := covered(t)
		var gotBase string
		server.baseCapture = &gotBase

		if _, err := server.client(t).RunSweepSupersededTool(ctx, []byte(`{}`)); err != nil {
			t.Fatalf("RunSweepSupersededTool: %v", err)
		}
		if gotBase != DefaultSweepBase {
			t.Fatalf("base = %q, want %q", gotBase, DefaultSweepBase)
		}
	})

	t.Run("invalid arguments are rejected", func(t *testing.T) {
		server := covered(t)
		if _, err := server.client(t).RunSweepSupersededTool(ctx, []byte(`{"apply":"yes"}`)); err == nil {
			t.Fatalf("expected an error for a non-boolean apply")
		}
	})
}
