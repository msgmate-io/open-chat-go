# AGENTS.md

Working notes for coding agents on this repo. Setup, build and publishing
details live in `DEVELOPMENT.md`; this file records the routes an agent must not
hand-roll and the pull request conventions a change has to satisfy to be
mergeable.

## Merge/update-refs bots may never push `main` (ci#1138)

`git_repo_merge_update_bot` (role `merge_update`) and
`git_repo_migration_reconcile_bot` (role `migration_reconcile`) **may never push
`main`, `master` or `dev`** — not directly, not force-pushed, not through a
refspec. `gittooling.ValidatePushTarget` refuses such a push, the bot bootstrap
`policy.push_denylist` is merged into `default_shared_config`, and an integration
config may only narrow that denylist, never widen it. A sub-repo ref refresh goes
through `development/scripts/update_subrepo_refs.sh` (never a hand-edited
`.gitmodules` or gitlink); a migration reconciliation goes through
`development/scripts/migration_reconcile.sh` and is always an explicit call.
GitHub rulesets on `main` stay the authoritative guarantee.

## GitHub writes: prefer typed tools

Prefer the typed GitHub tools (`github_pr_view`, `github_pr_edit`,
`github_pr_comment`, `github_issue_comment`, `github_pr_create`,
`github_pr_merge`, ...) over `gh` in `coder_bash`. A typed write is re-read and
reported as `verified:true/false`, so a silent no-op cannot pass as done.

### `gh pr edit` is broken in the coding sandbox

The per-chat sandbox GitHub token has no `read:org`, so every `gh` command that
resolves org membership fails:

```
gh pr edit 2 --repo msgmate-io/open-chat-go --body-file /tmp/body.md
→ GraphQL: Could not resolve to a Organization with the login of 'msgmate-io' (read:org)
```

Use `github_pr_edit` instead (ci#1035). It routes the same edits over REST —
`PATCH /repos/{owner}/{repo}/pulls/{n}` plus
`POST /repos/{owner}/{repo}/issues/{n}/labels` and
`DELETE /repos/{owner}/{repo}/issues/{n}/labels/{name}` for labels — so it never
depends on org-membership resolution.

If a `gh` path is genuinely the only option, fall back to REST by hand
(`gh api -X PATCH repos/<owner>/<repo>/pulls/<n> -F body=@/tmp/b.md -f base=dev`)
rather than closing and re-opening a pull request.

### Trunk policy

The trunk for this repo family is `dev`: open pull requests against `dev`, and
`github_pr_edit` refuses a base retarget away from `dev` unless
`allow_base_retarget` is set.

`main` is only ever advanced by the automatic `[Dev promotion]` pull request
(`dev` -> `main`), which the CI automation creates, refreshes in place and
merges. A feature branch based on `main`, or a pull request whose base is
`main`, is a defect: it skips the integration trunk and would deploy directly.
Never push to `dev` or `main`, and never create, retarget, relabel, close or
merge the promotion pull request (ci#833, ci#931).

- Branch off the *fetched* trunk, not a stale local copy:
  `git fetch origin dev` then `git checkout -B <branch> origin/dev`.
- Retargeting a mis-based pull request is an emergency repair, not the plan.
  Get `base=dev` right at creation time - `github_pr_create` takes the base and
  a later retarget costs a full CI cycle.

## Pull request conventions (ci#1032)

Every agent-authored pull request must satisfy all five checks below *before*
the run is reported as done. Each of them has already cost a manual repair and
a wasted CI cycle, so treat a miss as a failed run, not a nit.

| Check | Required value |
| --- | --- |
| Base branch | `dev` |
| State | **not a draft** |
| Labels | `test` for a feature/bugfix/docs/chore PR; `test`,`e2e` for `chore/consolidate-*` |
| Tracker line | a line of its own: `Closes msgmate-io/open-chat-go-ci#<n>` — the **leaf** issue the PR implements, never a `tracker`/`umbrella` issue (ci#1224) |
| Verification | truthful: say what actually ran, locally or not at all |

### Never open a feature PR as a draft

A draft pull request reports the run as successful and then blocks the merge
with *"Pull Request is still a draft"*. Open feature, docs and chore pull
requests as ready-for-review - or, if you opened a draft to get the number
early, mark it ready (`github_pr_edit`) before you report it. A draft number in
the final summary is a failed run, not a partial success.

### Labels: one class label, no heavy suite

- A feature/bugfix/docs/chore PR against `dev` carries the ordinary
  code-change label **`test`** and nothing else. Do not add `deploy`,
  `sandbox-test`, `build`, `e2e`, `test-core-only`, `ai-test-mock` or
  `ai-test-real`: those belong exclusively to the automatic `[Dev promotion]`
  pull request, and adding one here dispatches a deployment for a PR that is not
  the promotion hop.
- A consolidation PR (`chore/consolidate-*`) carries `test` **and** `e2e`.
- `dependencies` and `no-issue` are exemption labels with a narrow meaning; do
  not use them to route around the tracker line.

### The tracker line is a line, not a sentence

`PR Test Merge Requirement` reads the body with `development/ci/scripts/ci-flows/linked_ci_issues.sh`
and only accepts a line whose entire content is that reference - optionally
wrapped in markdown (a `- ` bullet, `**bold**`, a `| table cell |`) and
optionally ending in punctuation. A prose mention such as
`Implemented for (#1031)` does **not** satisfy it, and a feature/bugfix PR must
close **exactly one** leaf issue.

Put it under a `## Tracker` heading (the pull request template already has one).
The body has to be right the first time: `gh pr edit` cannot be used here, so a
fix is `github_pr_edit` (or `gh api -X PATCH repos/<owner>/<repo>/pulls/<n> -F body=@/tmp/body.md`).
The line is free text in the body - editing it needs no new commit.

Consolidation (`chore/consolidate-*`), dependency and `no-issue` pull requests
are exempt from the tracker line; a `test`-labelled, test-only PR is exempt too.
Do not lean on the exemptions for ordinary work - link the leaf issue.

### Report tests truthfully

The coder sandbox image ships a Go toolchain pinned to `backend/go.mod` with a
warmed module cache, so `go build ./...` and targeted `go test ./<pkg>/...` are
expected to work offline after checkout. Any other suite (full `go test ./...`,
E2E, image builds) is still CI-only.

**If `go` is missing, do not claim tests passed.** Run the readiness probe:

```bash
development/scripts/check_coder_sandbox_readiness.sh
```

When it reports `missing_cli: go` / `go: MISSING`, state `go: MISSING` in the
pull request body and push only behind the CI gate.
`development/scripts/install_sandbox_go_toolchain.sh --check` is the self-check and
`go: MISSING` is the only acceptable report when it fails; repair with the same
script (never a manual `export PATH`) and re-run it before claiming anything.
For the evidence itself, run the same script in verify mode instead of describing
what you believe happened:

```bash
development/scripts/install_sandbox_go_toolchain.sh \
  --verify='go build ./... && go test ./<pkg>/...' .
```

It provisions first, then prints the command output verbatim and exits with the
command's status (`verified (exit 0)` / `FAILED (exit N)`); with no usable
toolchain it prints `go: MISSING`, skips the command and fails, so a missing
toolchain can never be rounded up to a passing report. Provisioning finishes by
writing the toolchain into a **default-PATH** directory (`/usr/local/bin/go` ->
`$GOROOT/bin/go`) and proving it from a stripped `env -i` shell: `~/.bashrc` and
`/etc/profile.d` are read by interactive/login shells only, so without that shim
`coder_bash go test ...` reported `missing_cli: go` while `bash -lc 'go version'`
worked in a login shell. `--plan` is the triage
variant: it reports every gap at once as `reasons=<csv>` (`no_go`,
`go_too_old`, `gotoolchain_set`, `no_module_cache`, `not_on_default_path`)
instead of stopping at the first one.

The same shell-independence problem applies to `go env`: `GOTOOLCHAIN`,
`GOPRIVATE` and `GONOSUMDB` exported from `~/.bashrc` never reach `coder_bash`
either, and a leftover `GOTOOLCHAIN=auto` turns an "offline" build into a
toolchain download. Provisioning therefore persists them with `go env -w`, which
writes `$GOENV` (`~/.config/go/env`) — read by every `go` process regardless of
shell — and proves `GOTOOLCHAIN=local` from the same stripped `env -i` shell. It
never overwrites a value the image already persisted. `check_coder_sandbox_readiness.sh`
accepts either an exported `GOPRIVATE` or a persisted one, so a configured
sandbox is not reported as a gap.

The ticket's acceptance line ("in a fresh `repo:open-chat-go` sandbox,
`go version && go build ./...` succeeds offline after checkout") has its own
pre-push gate, because a toolchain that exists but builds against the network is
still not evidence:

```bash
development/scripts/check_sandbox_go_offline_build.sh .
```

It runs `go build ./...` in `backend/` with `GOPROXY=off`,
`GOFLAGS=-mod=readonly` and `GOTOOLCHAIN=local`, and prints exactly one verdict
per leg: `go: MISSING` (nothing was attempted - quote this and rely on PR CI),
`go_work: MISSING` (the gitignored `backend/go.work` profile workspace was never
materialised, so unresolved `msgmate-io/*` packages are a provisioning gap, not
a reason to hand-edit `go.mod`/`go.sum`), or `go_build: OK` / `go_build: FAILED`
with the compiler output quoted and the build's real status as the exit code.
`--strict-work` promotes `go_work: MISSING` to a failure for callers that need a
fully materialised workspace.
Whoever changes the coding image itself (ci#1062) has a second gate:
`development/scripts/check_sandbox_coding_image_go.sh --dockerfile <coding
Dockerfile>` is the static drift check (`GOTOOLCHAIN=local`, an `/etc/profile.d`
PATH shim for login shells, a build-time warmed module cache, and a Go version
that is derived from `backend/go.mod` via `install_sandbox_go_toolchain.sh` or
pinned at or above its directive), and `--image <published-ref>` is the
behavioural acceptance run (login + non-login `command -v go`, populated
`$GOMODCACHE/cache/download`, readiness probe verdict) that
`build-sandbox-images.yaml` executes on the image it just pushed. Neither mode
may be "verified" by a green build alone.
In the pull request body (and
in the final summary) state exactly which command ran and in which environment,
or say that nothing ran and that PR CI is the gate. Claiming a suite that did not
run is worse than reporting an untested change: PR CI is authoritative and nobody
has to trust the claim. No polling, no "CI is green" unless a check-run read
actually said so.

### A branch without a pull request is not a deliverable

A run is finished when the branch is **pushed and the pull request number
exists** - not when the diff looks right. Ending a turn with
"changes are ready" over an unpushed branch, or with nothing committed at all,
wastes the whole dispatch: the work is invisible to the merge gate, to the
promotion PR and to a reviewer.

- Commit before you summarize; a clean working tree is the precondition.
- Push, then create the pull request in the same run.
- The summary names the pull request (`#N` and its URL). Without a number,
  nothing in the run is durable.
- If you genuinely cannot open it (auth failure, conflict you must not resolve),
  say so explicitly and leave the pushed branch behind - silence is the failure
  mode, not the blocker.

Before reporting, re-read the pull request with `github_pr_view` and confirm
`base=dev`, `draft=false`, the label set and the body. Do not rely on the
create call having echoed what you asked for.

## Merging the `dev` -> `main` promotion PR is allowed, verifying it is required

The `[Dev promotion]` pull request is special: merging it is the deployment hop
to ci.msgmate.io, and it is created and refreshed by CI automation - never create,
retarget, relabel or close it yourself. But you *may* merge **that** pull
request once every required check on it is green (ci#1055); no maintainer click
is needed for the loop to close. Decide with the tested predicate instead of
reading API payloads by eye:

```bash
development/ci/scripts/ci-flows/promotion_hop.sh merge              # 0 merge, 1 wait, 2 refuse
development/ci/scripts/ci-flows/promotion_hop.sh deploy <VERSION>   # 0 healthy, 1 broken
```

`merge` refuses anything that is not `dev` -> `main`, and it collapses duplicate
check-runs onto the **newest** instance per (name, app) before deciding - a
cancelled label-event duplicate leaving a stale `PR Test Merge Requirement =
FAILURE` on the commit is *not* a red gate (blocker 2 of ci#1055), and the
instances it disregarded are printed as `ignored superseded check-run instances`.
Exit `1` means "not yet" (a replacement run still has to conclude, or the branch
is `BEHIND` - use `github_pr_update_branch`); exit `2` means a real red or a
structurally wrong hop, so do not merge and report it.

After the merge, run `deploy` and report the deployed VERSION. A successful
rollout is not acceptance: a ticket with a behavioural criterion closes only once
its feature has been observed working on ci.msgmate.io, and a deployment serving
an older (or unmerged-branch, ci#890) VERSION is a breakage to ticket, not a note.

## A green PR that is "behind" the base branch

When a required gate (for example `PR Test Merge Requirement`) fails **only**
because the pull request head is behind its base - `mergeable_state=behind`,
`mergeStateStatus=BEHIND` - the code is fine and the base branch simply moved.

Call the typed tool `github_pr_update_branch` (ci#1037):

- `number` (required) - the pull request number.
- `repo` (optional) - `owner/name`, defaults to the configured repo.
- `expected_head_sha` (optional) - optimistic guard: only update when the head
  is still at that commit.

It routes through the GitHub **REST** endpoint
`PUT /repos/{owner}/{repo}/pulls/{n}/update-branch`, so it never depends on
org-membership GraphQL resolution (`read:org`, cf. ci#1035).

Do **not** fix this by force-rebasing the branch, and do **not** close and
re-create the pull request: both restart the required gate for no code change.
Do not hand-roll a merge-and-push of the base into the head either; use the
typed route.

Read the answer instead of assuming success:

- `state: updated` - GitHub rewrote the branch; `verified: true` means the
  re-read shows a new head SHA.
- `state: already_up_to_date` - the 422 "already up to date" answer. This is a
  normal answer, not a failure.
- `state: merge_conflict` - the 422 "merge conflict between base and head"
  answer. Also not a failure of the call, but it needs a real rebase or a human.
- `verified: false` - the head did not actually move. `verification_error` says
  why (still `BEHIND`, unchanged head SHA, or the pull request could not be
  re-read). Never report the branch as updated in that case.

After a successful update the pull request is re-read and the answer carries
`mergeable`, `merge_state_status` and `head_sha`; use those values instead of a
second ad-hoc lookup.

## A red `PR Test Merge Requirement` caused by a cancelled sibling run (ci#1078)

The gate refuses to accept a **cancelled** run as superseded, so when two
`pull_request` events land on the same head commit the concurrency group
cancels one of them and that dying run paints

```
##[error] PR CI were cancelled and this run was not accepted as superseded
```

on a live SHA whose verdict actually belongs to the replacement run. The diff is
not the problem and the gate's superseded logic is not yours to change in a
feature or consolidation PR:

- do **not** re-run it and do **not** push repeatedly: every extra push is a new
  event and races the concurrency group against itself, which is how the first
  cancellation was produced;
- push **exactly one** new commit (a real change, or `--allow-empty` when there
  is nothing to say) so the head has a single fresh run, and let that run's own
  `PR Test Merge Requirement` decide;
- the authoritative verdict for a commit is its **newest** run per check name,
  the same collapse `development/ci/scripts/ci-flows/promotion_hop.sh merge` performs.

## Soft-deletable models + plain unique indexes: upsert, never `FirstOrCreate` (ci#1154)

Every model embedding `database.Model` is soft-deletable, but the composite
`uniqueIndex:` tags (`idx_user_integration_access`, `idx_bot_runtime_owner`,
`idx_action_task_dismissal`, `idx_product_landing_page_integration_slug`, ...) do **not**
include `deleted_at`. A soft-deleted row therefore stays invisible to a normal
`First`/`FirstOrCreate` lookup while still occupying the index, so the insert
that `FirstOrCreate` falls back to dies with

```
ERROR: duplicate key value violates unique constraint "idx_..."
(SQLSTATE 23505)
```

When that happens inside a boot migration
(`SetupDatabase` -> `FunctionMigration`), the whole migration pass aborts and
the process panic-loops - that is exactly what ci#1154 was.

So: any "ensure this row exists" path must upsert and revive the tombstone
instead of insert-if-missing:

```go
db.Clauses(clause.OnConflict{
    Columns: []clause.Column{{Name: "user_id"}, {Name: "integration_name"}},
    DoUpdates: clause.Assignments(map[string]interface{}{
        "deleted_at": nil,
        "updated_at": time.Now(),
    }),
}).Create(&record)
```

`EnsureIntegrationAccess`, `EnsurePermission`, `EnsureBotRuntimeOwner`,
`EnsureActionTaskDismissal` and `upsertProductLandingPageConfigRow` are the
reference implementations; follow them whenever you add a uniqueness-checked
ensure path, and cover it with a test that soft-deletes the row and then re-runs
the ensure path (`backend/database/tombstone_revive_test.go`).

## Merge evidence: an absent `PR Gate` is "not yet", never green (ci#1212)

CI runs in `.forgejo/workflows`, so a PR's forge run is the authoritative suite.
For a pull request **into `dev` hosted on github.com** the merge evidence is a
single required check named exactly `PR Gate` (`.github/workflows/pr-gate.yaml`,
`devloop.GateCheckName`).

- **GREEN** means `PR Gate` is present **and** passing. Nothing else is green.
- **A rollup with no `PR Gate` in it is "not yet".** Do not report such a PR as
  green, do not call it "mergeable with an empty rollup", and do not merge on
  `mergeable: MERGEABLE` alone — that field says nothing about checks. Say what is
  true: the gate has not reported, so the PR is waiting.
- An empty or absent rollup is **unevaluable**, and `not applicable` (the GitHub
  rollup of a forge-hosted mirror) is **not** green either.
- Waiting is cheap; a wrong green is not. ci#1212 existed because three PRs were
  declared mergeable while no check had run at all.

To make a gate report on an existing PR, dispatch it instead of waiting for an
event that will never fire:

```bash
gh workflow run pr-gate.yaml --repo msgmate-io/open-chat-go -f pr=<number>
```

The authoritative copy of this file is in the private `open-chat-go-ci` repository;
this public copy has to stay consistent with it.

### Forge-hosted repositories: read the forge's merge state, not a GitHub rollup

`devloop.MergeSignal.ReadRollup` answers `RollupMirrorNotApplicable` for a
repository hosted on `git.msgmate.io`, because github.com only mirrors the
branches. That is correct and it means the GitHub rollup can never decide a
forge merge. The forge counterpart is `devloop.MergeSignal.ReadForgeState`
(`ForgeMergeState`: the forge's `mergeable` verdict plus the checks attached to
the head commit) and it applies the same rule:

- forge refuses the merge (conflict, draft, wrong base) → `RollupForgeBlocked`;
- mergeable but **no checks attached** → `RollupUnevaluable`, never green;
- any `pending`/`running`/empty conclusion → `RollupUnevaluable`;
- every check `success`/`skipped`/`neutral` → `RollupGreen`.

`ReadForgeState` on a github.com-hosted signal answers `RollupUnevaluable`: a
forge reading is not authority for a repository whose gate is GitHub's. This is
what lets the automatic development loop for open-chat-go-ci tickets (whose
issues and PRs live on the forge) read a green PR at all — before it existed,
every forge PR read as unevaluable and the loop could open a PR but never merge
one (ci#1207).

The base URL and the `Authorization` spelling are **not** re-derived here: they
come from `backend/forgehost` (`forgehost.Default()`, `Forge.APIBase`,
`Forge.AuthHeader`), the single forge resolver the loop uses everywhere else.
`devloop` only adds the two reads and the interpretation, so there is exactly one
place that decides which host a request goes to and how it is authenticated. The
token is only ever set as a request header; it is never logged, never put in a URL
and never echoed in an error.

## Forge dev loop: run the preflight before you trust the forge (ci#1207)

When a run is pointed at the forge at `git.msgmate.io` instead of github.com, the
tracker has to exist there as well as the code. It does not always. Run this
first, and stop if it is not green:

```bash
python3 development/scripts/forge_loop_doctor.py          # or --json
```

- Exit `0` means the forge API answers, the code repo is there, and the tracker's
  repository **and** issue API are readable — the loop can read and close tickets.
- Exit `1` lists the BLOCKERs. The tracker and the code repo do not have to share a
  namespace: the tickets live in `msgmate-io/open-chat-go-ci` (private) while the
  code is mirrored in `open-chat/open-chat-go` (public). Point the doctor at each
  with `FORGE_OWNER` (code), `CI_OWNER` (tracker, default `msgmate-io`), `CI_REPO`,
  `CODE_REPO` and `FORGE_BASE_URL`.
- A tracker that is only a *private* repository answers the anonymous API with
  HTTP 404, exactly like a missing one. The doctor separates the two: without a
  token a 404 is reported as "not visible anonymously, set `FORGE_TOKEN`", not as
  "the repository does not exist". Supply `FORGE_TOKEN` (never echoed, never
  printed) when the run must read private tracker tickets.
- If the tracker repository really is absent from the forge, an agent can clone
  code but cannot read or close a single ticket. Report that as the blocker; do
  **not** silently work from a mirror that no longer feeds the loop, and do not
  treat a code-only forge as a working dev loop.
- The doctor reads nothing but public API metadata (plus an optional token); it
  never prints one. Behaviour is pinned by `development/scripts/tests/test_forge_loop_doctor.py`
  (hermetic, no network).
