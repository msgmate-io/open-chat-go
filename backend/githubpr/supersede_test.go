package githubpr

import (
	"context"
	"fmt"
	"testing"
)

func candidate(number int, openedAt int64, body string, files ...string) SupersedeCandidate {
	return SupersedeCandidate{
		Number:     number,
		Body:       body,
		OpenedAt:   openedAt,
		Files:      files,
		FilesKnown: true,
	}
}

func closesCI(n int) string {
	return fmt.Sprintf("Closes msgmate-io/open-chat-go-ci#%d", n)
}

func TestDecide(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		this          SupersedeCandidate
		others        []SupersedeCandidate
		wantClose     bool
		wantReason    string
		wantCoveredBy int
	}{
		{
			name: "strict subset of a newer same-target PR closes",
			this: candidate(11, 100, closesCI(1207), "backend/a.go"),
			others: []SupersedeCandidate{
				candidate(12, 200, closesCI(1207), "backend/a.go", "backend/b.go"),
			},
			wantClose:     true,
			wantReason:    ReasonCovered,
			wantCoveredBy: 12,
		},
		{
			name: "equal file sets close (classic duplicate)",
			this: candidate(11, 100, closesCI(1207), "backend/a.go", "backend/b.go"),
			others: []SupersedeCandidate{
				candidate(12, 200, closesCI(1207), "backend/b.go", "backend/a.go"),
			},
			wantClose:     true,
			wantReason:    ReasonCovered,
			wantCoveredBy: 12,
		},
		{
			name: "Closes-line match alone with disjoint files does not close",
			this: candidate(11, 100, closesCI(1207), "backend/a.go"),
			others: []SupersedeCandidate{
				candidate(12, 200, closesCI(1207), "backend/c.go"),
			},
			wantReason: ReasonNotCovered,
		},
		{
			name: "covering PR missing one of this PR's files does not close",
			this: candidate(11, 100, closesCI(1207), "backend/a.go", "backend/b.go"),
			others: []SupersedeCandidate{
				candidate(12, 200, closesCI(1207), "backend/a.go"),
			},
			wantReason: ReasonNotCovered,
		},
		{
			name: "different Closes target does not close",
			this: candidate(11, 100, closesCI(1207), "backend/a.go"),
			others: []SupersedeCandidate{
				candidate(12, 200, closesCI(1215), "backend/a.go"),
			},
			wantReason: ReasonNoOtherTarget,
		},
		{
			name: "no Closes line does not close",
			this: candidate(11, 100, "just a change", "backend/a.go"),
			others: []SupersedeCandidate{
				candidate(12, 200, "just a change", "backend/a.go"),
			},
			wantReason: ReasonNoClosesTarget,
		},
		{
			name: "unknown file set does not close",
			this: SupersedeCandidate{Number: 11, Body: closesCI(1207), OpenedAt: 100, Files: []string{"backend/a.go"}, FilesKnown: false},
			others: []SupersedeCandidate{
				candidate(12, 200, closesCI(1207), "backend/a.go"),
			},
			wantReason: ReasonFilesUnknown,
		},
		{
			name: "this PR with zero files does not close",
			this: candidate(11, 100, closesCI(1207)),
			others: []SupersedeCandidate{
				candidate(12, 200, closesCI(1207), "backend/a.go"),
			},
			wantReason: ReasonThisPRHasNoFiles,
		},
		{
			name: "covering PR older than this one does not close",
			this: candidate(11, 200, closesCI(1207), "backend/a.go"),
			others: []SupersedeCandidate{
				candidate(12, 100, closesCI(1207), "backend/a.go", "backend/b.go"),
			},
			wantReason: ReasonCoveringOlder,
		},
		{
			name: "explicit hold comment does not close even when covered",
			this: func() SupersedeCandidate {
				c := candidate(11, 100, closesCI(1207), "backend/a.go")
				c.HoldReason = "do not close as superseded"
				return c
			}(),
			others: []SupersedeCandidate{
				candidate(12, 200, closesCI(1207), "backend/a.go", "backend/b.go"),
			},
			wantReason: ReasonHold,
		},
		{
			name: "hold label does not close even when covered",
			this: func() SupersedeCandidate {
				c := candidate(11, 100, closesCI(1207), "backend/a.go")
				c.HasHoldLabel = true
				return c
			}(),
			others: []SupersedeCandidate{
				candidate(12, 200, closesCI(1207), "backend/a.go", "backend/b.go"),
			},
			wantReason: ReasonHold,
		},
		{
			name: "newest covering PR is named",
			this: candidate(11, 100, closesCI(1207), "backend/a.go"),
			others: []SupersedeCandidate{
				candidate(12, 200, closesCI(1207), "backend/a.go", "backend/b.go"),
				candidate(13, 300, closesCI(1207), "backend/a.go", "backend/c.go"),
			},
			wantClose:     true,
			wantReason:    ReasonCovered,
			wantCoveredBy: 13,
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := Decide(tc.this, append([]SupersedeCandidate{tc.this}, tc.others...))
			if got.Close != tc.wantClose {
				t.Fatalf("Close = %v, want %v (%+v)", got.Close, tc.wantClose, got)
			}
			if got.Reason != tc.wantReason {
				t.Fatalf("Reason = %q, want %q (%+v)", got.Reason, tc.wantReason, got)
			}
			if got.CoveredBy != tc.wantCoveredBy {
				t.Fatalf("CoveredBy = %d, want %d", got.CoveredBy, tc.wantCoveredBy)
			}
		})
	}
}

// TestDecideBatchSharedClosesTarget mirrors the live situation: many open bot PRs
// all carrying `Closes ...#1207` must not close each other.
func TestDecideBatchSharedClosesTarget(t *testing.T) {
	t.Parallel()

	opens := []SupersedeCandidate{
		candidate(1, 100, closesCI(1207), "backend/one/a.go"),
		candidate(2, 110, closesCI(1207), "backend/two/b.go"),
		candidate(3, 120, closesCI(1207), "backend/three/c.go"),
		candidate(4, 130, closesCI(1207), "backend/four/d.go"),
	}
	decisions := DecideBatch(opens)

	for _, number := range []int{1, 2, 3, 4} {
		if decisions[number].Close {
			t.Fatalf("#%d would be closed although no PR covers its files: %+v", number, decisions[number])
		}
		if decisions[number].Reason != ReasonNotCovered {
			t.Fatalf("#%d reason = %q, want %q", number, decisions[number].Reason, ReasonNotCovered)
		}
	}
}

func TestIsHoldComment(t *testing.T) {
	t.Parallel()

	holds := []string{
		"Do not close as superseded",
		"please don't close as superseded, review is in flight",
		"this is NOT SUPERSEDED",
		"keep open",
		"<!-- no-supersede -->",
	}
	for _, body := range holds {
		if held, _ := IsHoldComment(body); !held {
			t.Fatalf("IsHoldComment(%q) = false, want true", body)
		}
	}
	passes := []string{"", "LGTM", "closing as superseded by #12", "CI is green"}
	for _, body := range passes {
		if held, marker := IsHoldComment(body); held {
			t.Fatalf("IsHoldComment(%q) = true (%q), want false", body, marker)
		}
	}
}

func TestClosesTargetsAndCovers(t *testing.T) {
	t.Parallel()

	targets := ClosesTargets("Body\n\nCloses msgmate-io/open-chat-go-ci#1215\nCloses Msgmate-IO/Open-Chat-Go-CI#1215\n")
	if len(targets) != 1 || targets[0] != "msgmate-io/open-chat-go-ci#1215" {
		t.Fatalf("ClosesTargets = %v", targets)
	}
	if len(ClosesTargets("no closes line here")) != 0 {
		t.Fatalf("expected no targets")
	}
	if Covers([]string{"a"}, nil) {
		t.Fatalf("empty inner set must never be covered")
	}
	if !Covers([]string{"a", "b"}, []string{"a"}) {
		t.Fatalf("subset must be covered")
	}
	if Covers([]string{"a"}, []string{"a", "b"}) {
		t.Fatalf("superset must not be covered")
	}
}

func TestNormalizePullFiles(t *testing.T) {
	t.Parallel()

	files := NormalizePullFiles([]PullFile{
		{Filename: "backend/new.go", PreviousFilename: "backend/old.go", Status: "renamed"},
		{Filename: "backend/a.go"},
		{Filename: "backend/a.go"},
	})
	want := map[string]bool{"backend/a.go": true, "backend/new.go": true, "backend/old.go": true}
	if len(files) != len(want) {
		t.Fatalf("NormalizePullFiles = %v, want %d entries", files, len(want))
	}
	for _, name := range files {
		if !want[name] {
			t.Fatalf("unexpected file %q in %v", name, files)
		}
	}
}

func TestSupersedeAutoCloseEnabledDefaultsOff(t *testing.T) {
	t.Setenv("OPEN_CHAT_GITHUB_SUPERSEDE_AUTO_CLOSE", "")
	if SupersedeAutoCloseEnabled() {
		t.Fatalf("auto close must default to off (dry run)")
	}
	t.Setenv("OPEN_CHAT_GITHUB_SUPERSEDE_AUTO_CLOSE", "true")
	if !SupersedeAutoCloseEnabled() {
		t.Fatalf("explicit opt-in must enable it")
	}
}

func TestSweepSupersededPullsBehaviour(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	t.Run("covered PR is commented then closed", func(t *testing.T) {
		t.Parallel()
		server := newFakeGitHub(t, fakePull{
			number: 11, openedAt: "2024-01-01T00:00:00Z", files: []string{"backend/a.go"},
		}, fakePull{
			number: 12, openedAt: "2024-01-02T00:00:00Z", files: []string{"backend/a.go", "backend/b.go"},
			comments: []string{},
		})
		client := server.client(t)

		result, err := client.SweepSupersededPulls(ctx, "owner/repo", "dev", false)
		if err != nil {
			t.Fatalf("SweepSupersededPulls: %v", err)
		}
		if len(result.Closed) != 1 || result.Closed[0] != 11 {
			t.Fatalf("Closed = %v, want [11]", result.Closed)
		}
		if result.Decisions[12].Close {
			t.Fatalf("#12 must not be closed: %+v", result.Decisions[12])
		}
		if len(server.deletedRefs) != 0 {
			t.Fatalf("the sweep must never delete a branch, got %v", server.deletedRefs)
		}
		if server.commentCount(11) != 1 || server.commentCount(12) != 0 {
			t.Fatalf("expected exactly one audit comment on #11, got #11=%d #12=%d", server.commentCount(11), server.commentCount(12))
		}
		if !server.closedAfterComment(11) {
			t.Fatalf("the audit comment must be posted before the close")
		}
	})

	t.Run("uncovered PR is left open", func(t *testing.T) {
		t.Parallel()
		server := newFakeGitHub(t, fakePull{
			number: 21, openedAt: "2024-01-01T00:00:00Z", files: []string{"backend/a.go"},
		}, fakePull{
			number: 22, openedAt: "2024-01-02T00:00:00Z", files: []string{"backend/z.go"},
		})
		client := server.client(t)

		result, err := client.SweepSupersededPulls(ctx, "owner/repo", "dev", false)
		if err != nil {
			t.Fatalf("SweepSupersededPulls: %v", err)
		}
		if len(result.Closed) != 0 {
			t.Fatalf("Closed = %v, want none", result.Closed)
		}
		if result.Decisions[21].Reason != ReasonNotCovered {
			t.Fatalf("#21 reason = %q, want %q", result.Decisions[21].Reason, ReasonNotCovered)
		}
		if server.closeAttempts(21) != 0 {
			t.Fatalf("#21 received a close attempt")
		}
	})

	t.Run("explicit hold comment leaves the PR open", func(t *testing.T) {
		t.Parallel()
		server := newFakeGitHub(t, fakePull{
			number: 31, openedAt: "2024-01-01T00:00:00Z", files: []string{"backend/a.go"},
			comments: []string{"Do not close as superseded — I am still reviewing this."},
		}, fakePull{
			number: 32, openedAt: "2024-01-02T00:00:00Z", files: []string{"backend/a.go", "backend/b.go"},
		})
		client := server.client(t)

		result, err := client.SweepSupersededPulls(ctx, "owner/repo", "dev", false)
		if err != nil {
			t.Fatalf("SweepSupersededPulls: %v", err)
		}
		if len(result.Closed) != 0 {
			t.Fatalf("Closed = %v, want none", result.Closed)
		}
		if result.Decisions[31].Reason != ReasonHold {
			t.Fatalf("#31 reason = %q, want %q", result.Decisions[31].Reason, ReasonHold)
		}
		if server.closeAttempts(31) != 0 {
			t.Fatalf("#31 received a close attempt despite the hold")
		}
		if !server.hasLabel(31, SupersedeHoldLabel) {
			t.Fatalf("the hold must be made sticky with the %s label", SupersedeHoldLabel)
		}
	})

	t.Run("unreadable files leave the PR open (fail-safe)", func(t *testing.T) {
		t.Parallel()
		server := newFakeGitHub(t, fakePull{
			number: 41, openedAt: "2024-01-01T00:00:00Z", files: []string{"backend/a.go"}, filesStatus: 500,
		}, fakePull{
			number: 42, openedAt: "2024-01-02T00:00:00Z", files: []string{"backend/a.go", "backend/b.go"},
		})
		client := server.client(t)

		result, err := client.SweepSupersededPulls(ctx, "owner/repo", "dev", false)
		if err != nil {
			t.Fatalf("SweepSupersededPulls: %v", err)
		}
		if len(result.Closed) != 0 {
			t.Fatalf("Closed = %v, want none", result.Closed)
		}
		if result.Decisions[41].Reason != ReasonFilesUnknown {
			t.Fatalf("#41 reason = %q, want %q", result.Decisions[41].Reason, ReasonFilesUnknown)
		}
	})

	t.Run("unreadable comment thread leaves the PR open (fail-safe)", func(t *testing.T) {
		t.Parallel()
		server := newFakeGitHub(t, fakePull{
			number: 61, openedAt: "2024-01-01T00:00:00Z", files: []string{"backend/a.go"}, commentsStatus: 502,
		}, fakePull{
			number: 62, openedAt: "2024-01-02T00:00:00Z", files: []string{"backend/a.go", "backend/b.go"},
		})
		client := server.client(t)

		result, err := client.SweepSupersededPulls(ctx, "owner/repo", "dev", false)
		if err != nil {
			t.Fatalf("SweepSupersededPulls: %v", err)
		}
		if len(result.Closed) != 0 {
			t.Fatalf("Closed = %v, want none", result.Closed)
		}
		if result.Decisions[61].Reason != ReasonHold {
			t.Fatalf("#61 reason = %q, want %q", result.Decisions[61].Reason, ReasonHold)
		}
		if server.closeAttempts(61) != 0 {
			t.Fatalf("#61 received a close attempt although its comment thread was unreadable")
		}
	})

	t.Run("dry run closes nothing", func(t *testing.T) {
		t.Parallel()
		server := newFakeGitHub(t, fakePull{
			number: 51, openedAt: "2024-01-01T00:00:00Z", files: []string{"backend/a.go"},
		}, fakePull{
			number: 52, openedAt: "2024-01-02T00:00:00Z", files: []string{"backend/a.go", "backend/b.go"},
		})
		client := server.client(t)

		result, err := client.SweepSupersededPulls(ctx, "owner/repo", "dev", true)
		if err != nil {
			t.Fatalf("SweepSupersededPulls: %v", err)
		}
		if len(result.Closed) != 0 {
			t.Fatalf("dry run closed %v", result.Closed)
		}
		if !result.Decisions[51].Close {
			t.Fatalf("dry run should still report the verdict: %+v", result.Decisions[51])
		}
		if server.closeAttempts(51) != 0 {
			t.Fatalf("dry run must not PATCH the PR")
		}
	})
}
