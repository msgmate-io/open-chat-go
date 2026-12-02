package sandboxsession

import (
	"context"
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"
)

const tempRootTestRoot = "/workspace/coder-11111111-2222-3333-4444-555555555555"

// A repo-less temp workspace always materialises the root and initialises an
// empty repository, and the git step is idempotent by construction.
//
// ci#1219: the repo-less workspace must end up UNBOUND. The git step therefore
// also drops any `origin` replayed onto the root, and the verify step asserts
// that no remote is left, so the workspace cannot masquerade as - or push to -
// a repository the request never named.
func TestTempWorkspaceRootPlanRepoLessInitialisesRepo(t *testing.T) {
	plan, err := NewWorkspaceRootPlan(TempWorkspaceRootSpec("ws-temp", tempRootTestRoot, ""))
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	argv := plan.Argv()
	if len(argv) != 2 {
		t.Fatalf("argv = %#v, want root materialisation plus one git step", argv)
	}
	if want := []string{"mkdir", "-p", "--", tempRootTestRoot}; !reflect.DeepEqual(argv[0], want) {
		t.Fatalf("root step = %#v, want %#v", argv[0], want)
	}
	gitStep := argv[1]
	if gitStep[0] != "sh" || gitStep[1] != "-c" || gitStep[len(gitStep)-1] != tempRootTestRoot {
		t.Fatalf("git step = %#v, want an sh -c over the root", gitStep)
	}
	script := gitStep[2]
	for _, want := range []string{"git -C \"$1\" init --quiet", "git -C \"$1\" remote remove"} {
		if !strings.Contains(script, want) {
			t.Fatalf("repo-less git step %q does not do %q", script, want)
		}
	}
	verify := plan.VerifyArgv()
	if len(verify) != 2 {
		t.Fatalf("verify argv = %#v, want existence plus remote assertion", verify)
	}
	if want := []string{"test", "-d", tempRootTestRoot}; !reflect.DeepEqual(verify[0], want) {
		t.Fatalf("verify argv[0] = %#v, want %#v", verify[0], want)
	}
	if remote := verify[1]; remote[0] != "sh" || !strings.Contains(remote[2], "remote") {
		t.Fatalf("repo-less verify step = %#v, want a no-remote assertion", remote)
	}
}

// A repo-backed temp workspace asserts that the origin it ends up with reduces
// to the requested `owner/name` slug, so a root that already held a checkout of
// a different repository fails the provision closed instead of silently
// standing in for the requested one (ci#1219).
func TestTempWorkspaceRootPlanRepoBackedAssertsOriginSlug(t *testing.T) {
	const repo = "git@github.com:msgmate-io/open-chat-go.git"
	plan, err := NewWorkspaceRootPlan(TempWorkspaceRootSpec("ws-temp", tempRootTestRoot, repo))
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	verify := plan.VerifyArgv()
	if len(verify) != 2 {
		t.Fatalf("verify argv = %#v, want existence plus remote assertion", verify)
	}
	remote := verify[1]
	if remote[0] != "sh" || len(remote) != 6 {
		t.Fatalf("remote assertion = %#v, want an sh -c script over root and repo", remote)
	}
	if remote[5] != repo {
		t.Fatalf("remote assertion compares against %q, want the requested repository %q", remote[5], repo)
	}
	if !strings.Contains(remote[2], "remote get-url origin") {
		t.Fatalf("remote assertion %q does not read the origin", remote[2])
	}
	if !strings.Contains(remote[2], "tr '[:upper:]' '[:lower:]'") {
		t.Fatalf("remote assertion %q does not normalise the slug", remote[2])
	}
}

// A non-temp root keeps the pre-existing plan: mkdir only, no git step.
func TestWorkspaceRootPlanNonTempHasNoGitStep(t *testing.T) {
	plan, err := NewWorkspaceRootPlan(WorkspaceRootSpec{WorkspaceUUID: "ws-pool", Root: tempRootTestRoot})
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	if want := [][]string{{"mkdir", "-p", "--", tempRootTestRoot}}; !reflect.DeepEqual(plan.Argv(), want) {
		t.Fatalf("argv = %#v, want %#v", plan.Argv(), want)
	}
}

// A repository-backed temp workspace clones only when no checkout is present, so
// double provisioning of the same root is safe.
func TestTempWorkspaceRootPlanRepoLeavesExistingRootAlone(t *testing.T) {
	const repo = "https://github.com/msgmate-io/open-chat-go.git"
	plan, err := NewWorkspaceRootPlan(TempWorkspaceRootSpec("ws-temp", tempRootTestRoot, repo))
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	argv := plan.Argv()
	if len(argv) != 2 {
		t.Fatalf("argv = %#v, want root materialisation plus one clone step", argv)
	}
	clone := argv[len(argv)-1]
	if clone[0] != "sh" || clone[1] != "-c" {
		t.Fatalf("clone step = %#v, want a guarded sh -c", clone)
	}
	if clone[4] != tempRootTestRoot || clone[5] != repo {
		t.Fatalf("clone step args = %#v, want root %q and repo %q", clone, tempRootTestRoot, repo)
	}
}

// Materialising twice replays the same idempotent argv and stays healthy.
func TestEnsureTempWorkspaceRootIsIdempotent(t *testing.T) {
	ctx := context.Background()
	var runs [][]string
	run := func(_ context.Context, argv []string) error {
		runs = append(runs, append([]string(nil), argv...))
		return nil
	}

	for i := 0; i < 2; i++ {
		observation, err := EnsureTempWorkspaceRoot(ctx, TempWorkspaceRootSpec("ws-temp", tempRootTestRoot, ""), run)
		if err != nil {
			t.Fatalf("provision %d: %v", i, err)
		}
		if !observation.Exists || !observation.Materialised {
			t.Fatalf("provision %d: observation = %#v", i, observation)
		}
	}
	// mkdir + git init + the two verify steps (existence and the ci#1219
	// no-remote assertion), twice: the second pass replays exactly the same
	// argv, which is what makes double provisioning a no-op.
	if len(runs) != 8 {
		t.Fatalf("runner calls = %d, want 8", len(runs))
	}
	if !reflect.DeepEqual(runs[:4], runs[4:]) {
		t.Fatalf("second provision replayed %#v, want %#v", runs[4:], runs[:4])
	}
}

// A failing provisioner yields the typed provisioning error, keeps
// ErrWorkspaceRootMissing matchable and never reports the root as existing.
func TestEnsureTempWorkspaceRootFailsClosed(t *testing.T) {
	boom := errors.New("mkdir: permission denied")
	run := func(_ context.Context, _ []string) error { return boom }

	observation, err := EnsureTempWorkspaceRoot(context.Background(), TempWorkspaceRootSpec("ws-temp", tempRootTestRoot, ""), run)
	if err == nil {
		t.Fatal("expected a provisioning error")
	}
	if !errors.Is(err, ErrWorkspaceRootProvisioning) {
		t.Fatalf("error %v is not ErrWorkspaceRootProvisioning", err)
	}
	if !errors.Is(err, ErrWorkspaceRootMissing) {
		t.Fatalf("error %v is not ErrWorkspaceRootMissing", err)
	}
	if !errors.Is(err, boom) {
		t.Fatalf("error %v lost the runner cause", err)
	}
	if observation.Exists {
		t.Fatalf("observation = %#v, want Exists=false", observation)
	}
	if err := RequireMaterialisedWorkspaceRoot(tempRootTestRoot, observation); !errors.Is(err, ErrWorkspaceRootProvisioning) {
		t.Fatalf("turn-start guard = %v, want ErrWorkspaceRootProvisioning", err)
	}
}

// The repo-less plan really leaves the root unbound: running its temporary git
// step against a directory that already carries a foreign `origin` (the ci#1219
// failure mode - a stored `git_repo` pin or an integration default replayed onto
// the temp root) removes that remote, and the verify step accepts the result.
// This executes the planner's own argv with the real git binary.
func TestTempWorkspaceRootPlanRepoLessUnbindsExistingOrigin(t *testing.T) {
	t.Parallel()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skipf("git not available: %v", err)
	}
	if _, err := exec.LookPath("sh"); err != nil {
		t.Skipf("sh not available: %v", err)
	}
	root := t.TempDir()
	if out, err := exec.Command(gitBin, "-C", root, "init", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if out, err := exec.Command(gitBin, "-C", root, "remote", "add", "origin",
		"https://github.com/msgmate-io/native-coder-fixture.git").CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v: %s", err, out)
	}
	if out, err := exec.Command(gitBin, "-C", root, "remote", "add", "upstream",
		"https://github.com/msgmate-io/open-chat-go.git").CombinedOutput(); err != nil {
		t.Fatalf("git remote add upstream: %v: %s", err, out)
	}

	plan, err := NewWorkspaceRootPlan(TempWorkspaceRootSpec("ws-temp", root, ""))
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	argv := plan.Argv()
	if len(argv) != 2 {
		t.Fatalf("argv = %#v, want root materialisation plus one git step", argv)
	}
	if out, err := exec.Command(argv[1][0], argv[1][1:]...).CombinedOutput(); err != nil {
		t.Fatalf("repo-less git step: %v: %s", err, out)
	}
	if out, err := exec.Command(gitBin, "-C", root, "remote").CombinedOutput(); err != nil {
		t.Fatalf("git remote: %v: %s", err, out)
	} else if remotes := strings.TrimSpace(string(out)); remotes != "" {
		t.Fatalf("repo-less root remotes = %q, want none (a foreign origin must not survive)", remotes)
	}
	for _, verify := range plan.VerifyArgv() {
		if out, err := exec.Command(verify[0], verify[1:]...).CombinedOutput(); err != nil {
			t.Fatalf("verify %#v failed on the unbound root: %v: %s", verify, err, out)
		}
	}
}

// The repo-backed verify step is a real post-condition: it accepts an origin
// that reduces to the requested slug and rejects any other repository, so a
// root that already held a foreign checkout fails the provision closed instead
// of standing in for the requested repository (ci#1219).
func TestTempWorkspaceRootPlanRepoBackedVerifyRejectsForeignOrigin(t *testing.T) {
	t.Parallel()
	gitBin, err := exec.LookPath("git")
	if err != nil {
		t.Skipf("git not available: %v", err)
	}
	root := t.TempDir()
	if out, err := exec.Command(gitBin, "-C", root, "init", "--quiet").CombinedOutput(); err != nil {
		t.Fatalf("git init: %v: %s", err, out)
	}
	if out, err := exec.Command(gitBin, "-C", root, "remote", "add", "origin",
		"https://github.com/msgmate-io/native-coder-fixture.git").CombinedOutput(); err != nil {
		t.Fatalf("git remote add: %v: %s", err, out)
	}

	plan, err := NewWorkspaceRootPlan(TempWorkspaceRootSpec("ws-temp", root, "git@github.com:msgmate-io/open-chat-go.git"))
	if err != nil {
		t.Fatalf("plan: %v", err)
	}
	verify := plan.VerifyArgv()
	if len(verify) != 2 {
		t.Fatalf("verify argv = %#v, want existence plus remote assertion", verify)
	}
	if out, err := exec.Command(verify[1][0], verify[1][1:]...).CombinedOutput(); err == nil {
		t.Fatalf("remote assertion accepted a foreign origin %q", strings.TrimSpace(string(out)))
	}

	if out, err := exec.Command(gitBin, "-C", root, "remote", "set-url", "origin",
		"https://github.com/MSGMATE-io/open-chat-go.git").CombinedOutput(); err != nil {
		t.Fatalf("git remote set-url: %v: %s", err, out)
	}
	if out, err := exec.Command(verify[1][0], verify[1][1:]...).CombinedOutput(); err != nil {
		t.Fatalf("remote assertion rejected the requested repository: %v: %s", err, out)
	}
}

// The turn-start guard accepts a materialised root and rejects an empty one.
func TestRequireMaterialisedWorkspaceRoot(t *testing.T) {
	if err := RequireMaterialisedWorkspaceRoot(tempRootTestRoot, WorkspaceRootObservation{Root: tempRootTestRoot, Exists: true}); err != nil {
		t.Fatalf("materialised root rejected: %v", err)
	}
	if err := RequireMaterialisedWorkspaceRoot("  ", WorkspaceRootObservation{Exists: true}); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("empty root = %v, want ErrInvalidRequest", err)
	}
}

// Open refuses to start a turn for an auto_sandbox workspace whose temp root
// could not be materialised, and the error is the typed provisioning error.
func TestOpenAutoSandboxFailsClosedOnUnprovisionedTempRoot(t *testing.T) {
	provider, root := newRootedProvider("coder", false)
	root.err = errors.New("git: not found")
	reg := NewRegistry()
	if err := reg.Register(provider); err != nil {
		t.Fatalf("register: %v", err)
	}

	_, err := Open(context.Background(), reg, Request{
		Provider:    "coder",
		OwnerUUID:   "owner-1",
		AutoSandbox: true,
		Shell:       ShellSpec{WorkDir: tempRootTestRoot},
	})
	if err == nil {
		t.Fatal("expected Open to fail for an unprovisioned temp root")
	}
	if !errors.Is(err, ErrWorkspaceRootProvisioning) {
		t.Fatalf("Open error %v is not ErrWorkspaceRootProvisioning", err)
	}
	if provider.sessionCalls != 0 {
		t.Fatalf("session opened %d times, want 0 (turn must not start)", provider.sessionCalls)
	}
}

// An auto_sandbox request reaches the provisioner with the temp spec, so the
// provider materialises the root and the git step unconditionally.
func TestOpenAutoSandboxPlansTempRoot(t *testing.T) {
	provider, root := newRootedProvider("coder", true)
	reg := NewRegistry()
	if err := reg.Register(provider); err != nil {
		t.Fatalf("register: %v", err)
	}

	if _, err := Open(context.Background(), reg, Request{
		Provider:    "coder",
		OwnerUUID:   "owner-1",
		AutoSandbox: true,
		Repo:        "https://github.com/msgmate-io/open-chat-go.git",
		Shell:       ShellSpec{WorkDir: tempRootTestRoot},
	}); err != nil {
		t.Fatalf("open: %v", err)
	}
	if !root.gotSpec.Temp {
		t.Fatalf("provisioner spec = %#v, want Temp=true", root.gotSpec)
	}
	if root.gotSpec.Repo != "https://github.com/msgmate-io/open-chat-go.git" {
		t.Fatalf("provisioner spec repo = %q", root.gotSpec.Repo)
	}
}
