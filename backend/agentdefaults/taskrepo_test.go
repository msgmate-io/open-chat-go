package agentdefaults

import "testing"

// ci#687 / ci#622: a bot's stored workspace pin must not override the task repo
// the dispatch names - otherwise the sandbox is provisioned with the wrong
// checkout and the role works on (or gives up on) the wrong repository.

func TestRepoSlugNormalisation(t *testing.T) {
	cases := []struct {
		name string
		in   string
		want string
	}{
		{"plain slug", "msgmate-io/open-chat-go", "open-chat/open-chat-go"},
		{"https", "https://git.msgmate.io/open-chat/open-chat-go", "open-chat/open-chat-go"},
		{"https dot git", "https://git.msgmate.io/open-chat/open-chat-go.git", "open-chat/open-chat-go"},
		{"trailing slash", "https://git.msgmate.io/open-chat/open-chat-go/", "open-chat/open-chat-go"},
		{"scp style", "git@github.com:msgmate-io/open-chat-go.git", "open-chat/open-chat-go"},
		{"case folded", "MsgMate-IO/Open-Chat-Go", "open-chat/open-chat-go"},
		{"empty", "   ", ""},
		{"no owner", "open-chat-go", ""},
		{"too deep", "a/b/c", ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := RepoSlug(tc.in); got != tc.want {
				t.Fatalf("RepoSlug(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

func TestTaskRepoFromTags(t *testing.T) {
	tags := []string{"bot:msgmate-coder-development-lead", " repo:MsgMate-IO/open-chat-go "}
	if got := TaskRepoFromTags(tags); got != "open-chat/open-chat-go" {
		t.Fatalf("TaskRepoFromTags = %q, want open-chat/open-chat-go", got)
	}
	if got := TaskRepoFromTags([]string{"ci", "branch:dev"}); got != "" {
		t.Fatalf("TaskRepoFromTags without repo tag = %q, want empty", got)
	}
	if got := TaskRepoFromTags([]string{"repo:"}); got != "" {
		t.Fatalf("TaskRepoFromTags with empty repo tag = %q, want empty", got)
	}
}

// ci#1234: a dispatch may tag the *tracker* repository - `repo:open-chat-go-ci`
// (the private CI tracker) or `repo:open-chat-go-dev` - because that is where the
// work item lives. The tracker carries no code to edit, so using it verbatim as
// the workspace checkout spec provisions a tracker/fixture checkout that cannot
// reach the code refs: the observed failure was a sandbox whose origin remote was
// the tracker (native-coder-fixture), i.e. the `repo:` tag did not select the
// open-chat-go checkout at all. The tag must resolve to the code repository.
func TestTaskRepoFromTrackerTagsResolvesCodeRepo(t *testing.T) {
	cases := []struct {
		name       string
		tags       []string
		wantSlug   string
		wantReason string
	}{
		{
			name:       "owner-qualified tracker tag",
			tags:       []string{"repo:open-chat/open-chat-go-ci", "ci", "issue:1234"},
			wantSlug:   "open-chat/open-chat-go",
			wantReason: trackerRepoReasons["open-chat-go-ci"],
		},
		{
			name:       "tracker tag under the github owner",
			tags:       []string{"repo:msgmate-io/open-chat-go-ci"},
			wantSlug:   "open-chat/open-chat-go",
			wantReason: trackerRepoReasons["open-chat-go-ci"],
		},
		{
			name:       "dev tracker tag",
			tags:       []string{"repo:msgmate-io/open-chat-go-dev"},
			wantSlug:   "open-chat/open-chat-go",
			wantReason: trackerRepoReasons["open-chat-go-dev"],
		},
		{
			name:       "explicit code repo tag is left alone",
			tags:       []string{"repo:open-chat/open-chat-go"},
			wantSlug:   "open-chat/open-chat-go",
			wantReason: "explicit code repo tag",
		},
		{
			name:       "explicit code repo tag wins over an earlier tracker tag",
			tags:       []string{"repo:msgmate-io/open-chat-go-ci", "repo:msgmate-io/open-chat-go"},
			wantSlug:   "open-chat/open-chat-go",
			wantReason: "explicit code repo tag",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			gotSlug, gotReason := ResolveTaskRepoFromTags(tc.tags)
			if gotSlug != tc.wantSlug {
				t.Fatalf("ResolveTaskRepoFromTags(%v) slug = %q, want %q", tc.tags, gotSlug, tc.wantSlug)
			}
			if gotReason != tc.wantReason {
				t.Fatalf("ResolveTaskRepoFromTags(%v) reason = %q, want %q", tc.tags, gotReason, tc.wantReason)
			}
			if got := TaskRepoFromTags(tc.tags); got != tc.wantSlug {
				t.Fatalf("TaskRepoFromTags(%v) = %q, want %q", tc.tags, got, tc.wantSlug)
			}
		})
	}
}

// ci#1234: a bare tracker name carries no owner, so it is not a slug; it must
// still resolve to the code repository rather than to nothing (which would let
// the stale pin / fixture default decide the checkout).
func TestTaskRepoFromBareTrackerName(t *testing.T) {
	for _, tag := range []string{"repo:open-chat-go-ci", "repo:open-chat-go-dev", "repo:Open-Chat-Go-CI/"} {
		got, reason := ResolveTaskRepoFromTags([]string{tag})
		if got != CodeRepoSlug {
			t.Fatalf("ResolveTaskRepoFromTags(%q) = %q, want %q", tag, got, CodeRepoSlug)
		}
		if got != "open-chat/open-chat-go" {
			t.Fatalf("ResolveTaskRepoFromTags(%q) = %q, want canonical owner open-chat/open-chat-go", tag, got)
		}
		if reason == "" {
			t.Fatalf("ResolveTaskRepoFromTags(%q) returned no reason", tag)
		}
	}
}

// ci#1234: the reconciliation must consume the resolved code repo - a tracker
// tag must rewrite a stored pin that names the tracker.
func TestReconcileTaskRepoRewritesTrackerPin(t *testing.T) {
	config := storedPinnedConfig("msgmate-io/open-chat-go-ci")
	out := ReconcileTaskRepo(config, []string{"repo:msgmate-io/open-chat-go-ci"}, nil)
	// ReconcileTaskRepo records the pin in URL form (see
	// TestReconcileTaskRepoReplacesContradictingPin); the point here is that a
	// tracker tag must not leave a tracker pin behind.
	if got, want := pinnedWorkspaceRepo(out), "https://git.msgmate.io/open-chat/open-chat-go"; got != want {
		t.Fatalf("reconciled pin = %q, want %q", got, want)
	}
	if got := pinnedWorkspaceRepo(config); got != "msgmate-io/open-chat-go-ci" {
		t.Fatalf("input config mutated: pin = %q", got)
	}
}

// storedPinnedConfig models a role bot's default_shared_config: it carries a
// stored workspace pin that names the monorepo the bot was configured with,
// not the task repo of a single dispatch.
func storedPinnedConfig(repo string) map[string]interface{} {
	return map[string]interface{}{
		ToolsConfigKey: []interface{}{"coder_bash", WorkspaceSelectorTool},
		ToolInitConfigKey: map[string]interface{}{
			WorkspaceSelectorTool: map[string]interface{}{
				WorkspaceRepoConfigKey: repo,
				"auto_sandbox":         true,
			},
		},
	}
}

func pinnedRepoOf(t *testing.T, config map[string]interface{}) string {
	t.Helper()
	return pinnedWorkspaceRepo(config)
}

func TestReconcileTaskRepoReplacesContradictingPin(t *testing.T) {
	config := storedPinnedConfig("https://github.com/msgmate-io/msgmate-coder-mcp")
	reconciled := ReconcileTaskRepo(config, []string{"repo:msgmate-io/open-chat-go"}, nil)

	if got, want := pinnedRepoOf(t, reconciled), "https://git.msgmate.io/open-chat/open-chat-go"; got != want {
		t.Fatalf("reconciled pin = %q, want %q", got, want)
	}
	// the sibling keys of the selector survive
	selector := reconciled[ToolInitConfigKey].(map[string]interface{})[WorkspaceSelectorTool].(map[string]interface{})
	if selector["auto_sandbox"] != true {
		t.Fatalf("reconciliation dropped sibling selector keys: %#v", selector)
	}
	// the input config is never mutated
	if got := pinnedRepoOf(t, config); got != "https://github.com/msgmate-io/msgmate-coder-mcp" {
		t.Fatalf("input config was mutated: pin = %q", got)
	}
}

func TestReconcileTaskRepoNoOpCases(t *testing.T) {
	taskTags := []string{"repo:msgmate-io/open-chat-go"}

	t.Run("no task repo tag", func(t *testing.T) {
		config := storedPinnedConfig("https://github.com/msgmate-io/msgmate-coder-mcp")
		if got := pinnedRepoOf(t, ReconcileTaskRepo(config, []string{"branch:dev"}, nil)); got != "https://github.com/msgmate-io/msgmate-coder-mcp" {
			t.Fatalf("pin changed without a task repo: %q", got)
		}
	})

	t.Run("pin already the task repo", func(t *testing.T) {
		config := storedPinnedConfig("https://git.msgmate.io/open-chat/open-chat-go.git")
		if got := pinnedRepoOf(t, ReconcileTaskRepo(config, taskTags, nil)); got != "https://git.msgmate.io/open-chat/open-chat-go.git" {
			t.Fatalf("matching pin was rewritten: %q", got)
		}
	})

	t.Run("no stored pin", func(t *testing.T) {
		config := map[string]interface{}{ToolsConfigKey: []interface{}{WorkspaceSelectorTool}}
		if got := ReconcileTaskRepo(config, taskTags, nil); len(got) != 1 {
			t.Fatalf("config without tool_init was rewritten: %#v", got)
		}
	})

	t.Run("nil config", func(t *testing.T) {
		if got := ReconcileTaskRepo(nil, taskTags, nil); got != nil {
			t.Fatalf("nil config returned %#v", got)
		}
	})

	// ci#622 follow-up: a caller-pinned selection stays authoritative.
	t.Run("caller pinned workspace explicitly", func(t *testing.T) {
		config := storedPinnedConfig("https://github.com/msgmate-io/msgmate-coder-mcp")
		explicit := map[string]interface{}{
			WorkspaceSelectorTool: map[string]interface{}{
				WorkspaceRepoConfigKey: "https://github.com/msgmate-io/other-repo",
			},
		}
		if got := pinnedRepoOf(t, ReconcileTaskRepo(config, taskTags, explicit)); got != "https://github.com/msgmate-io/msgmate-coder-mcp" {
			t.Fatalf("explicit caller pin was overridden: %q", got)
		}
	})
}

// ci#1048: the development-lead role failed the ci#622 selfcheck with
// `sandbox_misprovisioned_workspace` because its stored pin named an *already
// provisioned* workspace (auto_sandbox / workspace_uuid), so the selector
// reattached the pre-selected monorepo checkout instead of cloning the task
// repo. Reconciliation must rewrite the repo AND drop the stale identity.
func TestReconcileTaskRepoDropsStaleWorkspaceIdentity(t *testing.T) {
	taskTags := []string{"repo:msgmate-io/open-chat-go"}

	t.Run("stale identity next to a stale repo pin", func(t *testing.T) {
		config := storedPinnedConfig("https://github.com/msgmate-io/msgmate-coder-mcp")
		selector := selectorOf(config)
		selector["workspace_uuid"] = "0a4ae1e6-105d-411e-a084-9e21977fa42d"

		reconciled := ReconcileTaskRepo(config, taskTags, nil)

		if got, want := pinnedRepoOf(t, reconciled), "https://git.msgmate.io/open-chat/open-chat-go"; got != want {
			t.Fatalf("reconciled pin = %q, want %q", got, want)
		}
		if got := selectorOf(reconciled)["workspace_uuid"]; got != nil {
			t.Fatalf("stale workspace identity survived reconciliation: %#v", got)
		}
		// the input config is never mutated
		if got := selectorOf(config)["workspace_uuid"]; got != "0a4ae1e6-105d-411e-a084-9e21977fa42d" {
			t.Fatalf("input config was mutated: %#v", got)
		}
	})

	t.Run("provisioned workspace pin without a repo", func(t *testing.T) {
		config := map[string]interface{}{
			ToolInitConfigKey: map[string]interface{}{
				WorkspaceSelectorTool: map[string]interface{}{
					"auto_sandbox":   true,
					"workspace_uuid": "afad9eba-8bab-429d-895a-4da76b1fdc49",
				},
			},
		}

		reconciled := ReconcileTaskRepo(config, taskTags, nil)

		if got, want := pinnedRepoOf(t, reconciled), "https://git.msgmate.io/open-chat/open-chat-go"; got != want {
			t.Fatalf("reconciled pin = %q, want %q", got, want)
		}
		selector := selectorOf(reconciled)
		for _, key := range WorkspaceIdentityConfigKeys {
			if value, ok := selector[key]; ok {
				t.Fatalf("stale identity key %q survived: %#v", key, value)
			}
		}
		if selector[AutoSandboxConfigKey] != true {
			t.Fatalf("auto_sandbox flag was dropped: %#v", selector)
		}
	})

	t.Run("identity without repo is left alone when no task repo is named", func(t *testing.T) {
		config := map[string]interface{}{
			ToolInitConfigKey: map[string]interface{}{
				WorkspaceSelectorTool: map[string]interface{}{
					"workspace_uuid": "afad9eba-8bab-429d-895a-4da76b1fdc49",
				},
			},
		}
		if got := ReconcileTaskRepo(config, []string{"branch:dev"}, nil); len(got) != 1 {
			t.Fatalf("config without a task repo was rewritten: %#v", got)
		}
	})

	t.Run("caller reattached a workspace explicitly", func(t *testing.T) {
		config := storedPinnedConfig("https://github.com/msgmate-io/msgmate-coder-mcp")
		explicit := map[string]interface{}{
			WorkspaceSelectorTool: map[string]interface{}{
				"workspace_uuid": "afad9eba-8bab-429d-895a-4da76b1fdc49",
			},
		}

		reconciled := ReconcileTaskRepo(config, taskTags, explicit)

		if got, want := pinnedRepoOf(t, reconciled), "https://github.com/msgmate-io/msgmate-coder-mcp"; got != want {
			t.Fatalf("explicit caller workspace pin was overridden: %q", got)
		}
	})

	// ci#1120: the stored pin named a workspace whose root was reported missing
	// (`can't cd to /workspace/coder-<uuid>`). That is the same
	// `sandbox_misprovisioned_workspace` condition as ci#1048 - except the pin is
	// provably dead, so even a pin that already names the task repo must be
	// reconciled: replaying it would re-enter the absent root every turn.
	t.Run("pin names a workspace root that does not exist", func(t *testing.T) {
		const missingPath = "/workspace/coder-0012091c-4b1e-4f1a-9b62-2f1d1e1f2c3d"
		const pinnedUUID = "afad9eba-8bab-429d-895a-4da76b1fdc49"

		// A pin that already names the task repo: without the missing-root
		// marker reconciliation leaves it alone.
		liveConfig := storedPinnedConfig("https://git.msgmate.io/open-chat/open-chat-go")
		selectorOf(liveConfig)["workspace_uuid"] = pinnedUUID
		if got := ReconcileTaskRepo(liveConfig, taskTags, nil); len(selectorOf(got)) == 0 ||
			selectorOf(got)["workspace_uuid"] != pinnedUUID {
			t.Fatalf("a live pin must be left alone, got %#v", selectorOf(got))
		}

		// Stamp the observation the tool-error classifier makes, then reconcile.
		marked := NoteSandboxWorkspaceMissingRoot(selectorOf(liveConfig), missingPath)
		if marked[workspaceRootMissingConfigKey] != missingPath {
			t.Fatalf("missing-root observation was not recorded: %#v", marked)
		}
		if selectorOf(liveConfig)["workspace_root_missing"] != nil {
			t.Fatal("input selector was mutated")
		}
		config := withSelector(liveConfig, marked)

		reconciled := ReconcileTaskRepo(config, taskTags, nil)

		if got, want := pinnedRepoOf(t, reconciled), "https://git.msgmate.io/open-chat/open-chat-go"; got != want {
			t.Fatalf("reconciled pin = %q, want %q", got, want)
		}
		selector := selectorOf(reconciled)
		for _, key := range append(append([]string{}, WorkspaceIdentityConfigKeys...), workspaceRootMissingConfigKey) {
			if value, ok := selector[key]; ok {
				t.Fatalf("dead workspace pin key %q survived reconciliation: %#v", key, value)
			}
		}
		// No dispatch task repo: the dead pin is still dropped, so the next turn
		// re-selects instead of replaying it.
		withoutRepo := ReconcileTaskRepo(config, []string{"branch:dev"}, nil)
		if value, ok := selectorOf(withoutRepo)["workspace_uuid"]; ok {
			t.Fatalf("dead workspace identity survived without a task repo: %#v", value)
		}
	})

	// A healthy pin without the marker keeps its explicit identity (the ci#1048
	// behaviour must not regress into dropping every provisioned workspace).
	t.Run("unmarked provisioned pin keeps its identity when it names the task repo", func(t *testing.T) {
		config := storedPinnedConfig("https://git.msgmate.io/open-chat/open-chat-go")
		selectorOf(config)["workspace_uuid"] = "afad9eba-8bab-429d-895a-4da76b1fdc49"

		reconciled := ReconcileTaskRepo(config, taskTags, nil)

		if got := selectorOf(reconciled)["workspace_uuid"]; got != "afad9eba-8bab-429d-895a-4da76b1fdc49" {
			t.Fatalf("unmarked pin identity was dropped: %#v", got)
		}
	})

	t.Run("empty identity value is not a pin", func(t *testing.T) {
		config := map[string]interface{}{
			ToolInitConfigKey: map[string]interface{}{
				WorkspaceSelectorTool: map[string]interface{}{"workspace_uuid": "   "},
			},
		}
		if got := ReconcileTaskRepo(config, taskTags, nil); len(got) != 1 {
			t.Fatalf("blank identity was treated as a pin: %#v", got)
		}
	})
}

// ci#622: the rewrite keeps the host the stored pin was written with, so a
// non-github or ssh-scp workspace selection is not silently moved.
func TestReconcileTaskRepoKeepsConfiguredHost(t *testing.T) {
	taskTags := []string{"repo:msgmate-io/open-chat-go"}

	cases := []struct {
		name   string
		stored string
		want   string
	}{
		{"https", "https://github.com/msgmate-io/msgmate-coder-mcp", "https://git.msgmate.io/open-chat/open-chat-go"},
		{"scp like", "git@github.com:msgmate-io/msgmate-coder-mcp.git", "git@github.com:msgmate-io/open-chat-go"},
		{"bare slug", "msgmate-io/msgmate-coder-mcp", "https://git.msgmate.io/open-chat/open-chat-go"},
		{"non github host", "https://gitlab.com/other/repo.git", "https://gitlab.com/msgmate-io/open-chat-go"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			config := storedPinnedConfig(tc.stored)
			if got := pinnedRepoOf(t, ReconcileTaskRepo(config, taskTags, nil)); got != tc.want {
				t.Fatalf("rewritten pin = %q, want %q", got, tc.want)
			}
		})
	}
}
