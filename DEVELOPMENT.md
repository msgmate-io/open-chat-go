# Development Guide

This guide covers local setup, builds, integration profiles and the public
development workflow. Operational runbooks for deployed agents and private
integrations are maintained outside this repository.

## Local development

Development should always use the development Compose stack:

```bash
docker compose build && docker compose up
```

The development server listens at `http://localhost:1984`. Run backend commands
inside the backend container when appropriate. The frontend and backend reload
automatically, so a short rebuild is usually enough to test a change. Exercise
the endpoints you implement while working on them.

Only add integration tests when asked, or when you are confident they are the
right place to pin the behaviour.

## Contributing, CI and deployment

Open feature, bugfix, docs and chore pull requests against **`dev`**, the
integration trunk - never against `main`, and never push to `dev` or `main`
directly:

```bash
git fetch origin dev
git checkout -B <branch> origin/dev
```

`main` is only advanced by the automatic `[Dev promotion]` pull request
(`dev` -> `main`); the heavy CI suites (`deploy`, `sandbox-test`, `build`,
`e2e`, `test-core-only`, `ai-test-mock`, `ai-test-real`) run on that promotion
PR only. An ordinary PR against `dev` carries the `test` label and runs the
lightweight PR CI. Release hops from `main` to `production` and the private
full-build/deployment automation are maintainer-controlled; the public workflow
files and the application code live here.

### Forgejo CI backend

The CI deployment (`ci.msgmate.io`) runs from the Forgejo instance at
`git.msgmate.io`. The `.forgejo/workflows` copies are the authoritative CI
definitions there. The GitHub mirror carries the application code and releases but no longer runs a duplicate GitHub Actions CI surface.
The git integration is configured with a `forgejo` bootstrap token
(`provider: forgejo`, `base_url: https://git.msgmate.io`) so repository
indexing, issue creation and PR sessions operate against the same backend.

A read-only mirror of every repository is published at
`git-mirror.msgmate.io`; it is populated by source-side push mirrors and has
Actions disabled. The legacy `open-chat-go-v0` tree is intentionally excluded.

### The agent development loop follows the configured forge (ci#1207)

The automatic development loop must not assume `github.com`: on this deployment
the tickets, branches and pull requests live on `git.msgmate.io`. The backend
resolves the forge from deployment config in `backend/githublinks`, and every
loop step (issue title lookup, PR creation, review submission, branch updates,
sandbox egress allow-list, workspace netns hosts) uses that resolution:

| variable | meaning |
| --- | --- |
| `OPEN_CHAT_GIT_PROVIDER` | `github` (default) or `forgejo`; selects the API flavour and the `Accept` header |
| `OPEN_CHAT_GIT_WEB_BASE` | human-browsable base, e.g. `https://git.msgmate.io`; used for links and to derive the REST base |
| `OPEN_CHAT_GIT_API_BASE` | explicit REST base, e.g. `https://git.msgmate.io/api/v1`; wins when set |
| `OPEN_CHAT_GITHUB_API_BASE` | legacy GitHub-only REST override, still honoured so existing deployments are unchanged |
| `OPEN_CHAT_GITHUB_POST_TOKEN` | token used for the tracker REST calls on `github.com` (unchanged for existing deployments) |
| `OPEN_CHAT_GIT_FORGEJO_TOKEN` | token used for the Forgejo REST calls; a github.com PAT is never sent to the Forgejo host (fallbacks `FORGEJO_TOKEN`, `GITEA_TOKEN`) |
| `OPEN_CHAT_GIT_FORGEJO_OWNERS` | comma-separated owners that live on the Forgejo instance when it only hosts part of the projects (default `open-chat,msgmate-io`, because the tracker moved to the same instance; `all`/`*`/empty means "Forgejo owns everything") |

A deployment on Forgejo sets `OPEN_CHAT_GIT_PROVIDER=forgejo` and
`OPEN_CHAT_GIT_WEB_BASE=https://git.msgmate.io`; the REST base then resolves to
`https://git.msgmate.io/api/v1` and `.../api/v1/repos/...` links map back to
browsable URLs. With none of these set nothing changes: the loop talks to
`github.com` / `api.github.com` exactly as before. `git.msgmate.io` is part of
the baseline sandbox egress targets, so a pooled coding sandbox can clone, push
and drive the forge API without extra configuration.

Because this deployment keeps the code on `git.msgmate.io` (`open-chat/*`) and
the ticket tracker on the same Forgejo instance under the `msgmate-io` owner
that also exists on `github.com`, routing is decided in this order
(`ProviderForRepo`/`APIBaseForRepo`/`WebBaseForRepo` in `backend/githublinks`):

1. a **full URL** is routed by its host - the configured Forgejo web/API host
   wins, `github.com`/`api.github.com` stay on GitHub, and any other host (test
   server, proxy) falls through to the owner rule;
2. a bare `owner/name` reference is routed by the owner list above.

`OPEN_CHAT_GIT_API_BASE`, when set, still wins globally for every reference, so
do not pin it on a split-forge deployment: it would send the tracker's REST
calls to whichever forge the override names. Use
`OPEN_CHAT_GIT_FORGEJO_OWNERS` to add an owner rather than widening the
override.

#### One open pull request per ticket

The loop is driven per ticket, so a ticket that is worked on repeatedly must
continue its existing pull request instead of stacking a new one: ci#1207 ended
up with seven sibling PRs (#228-#234) against `dev`, all closing the same
ticket, because every dispatch branched from `dev` without looking. The
`plan_auto_implement` dispatch therefore resolves the ticket it serves
(`planImplementationTicketRef`: the issue URL on either forge, or
`repo` + `number`) and appends the ci#1207 ticket-continuity instruction
(`backend/ticketcontinuity`) to the coding-agent prompt:

- continue the pull request that already serves the ticket - the one whose body
  carries the anchored tracker line or whose head branch names the ticket
  number - and push the work there, reusing its branch;
- open a new branch and pull request only when no open pull request serves the
  ticket, and never open a second one for the same ticket number;
- keep the tracker line in the pull request body at column 0, because the
  ci#813 merge gate is anchored: an indented bullet (`- Closes ...#1207`) or a
  bold/code-wrapped one does not link the PR and the gate rejects it.

`Serves`/`ExistingPullRequest` are pure (no network) so the decision is unit
tested for the Forgejo and GitHub forms; a dispatch whose ticket cannot be
resolved emits no instruction rather than naming the wrong ticket.
### CI jobs authenticate against the Forgejo forge (ci#1207)

Because the migrated integration repositories are private, every CI job that
checks them out needs credentials for `git.msgmate.io` in addition to GitHub
(ci#1207). The convention the workflows follow is one `insteadOf` rewrite per
host, installed from the `GIT_FORGEJO_TOKEN` secret (falling back to the job's
own bot token):

```bash
git config --global url."https://oauth2:${GIT_FORGEJO_TOKEN}@git.msgmate.io/".insteadOf "https://git.msgmate.io/"
```

`.forgejo/actions/profile-setup` cannot read the `secrets` context, so callers
pass the value in as the `forgejo_token` input. The rule is enforced by
`development/scripts/tests/test_forgejo_git_credentials.py`, which fails when a
`github.com` credential rewrite exists without the matching Forgejo one, or when
a `profile-setup` call site forgets the input.

### The dispatch prompt names the forge the repository actually lives on (ci#1207)

The durable agent playbooks only describe github.com and its `gh` CLI, which
speaks nothing but the `api.github.com` REST API. An agent dispatched onto
`git.msgmate.io` therefore kept retrying `gh pr create` (authentication/404) and
the automatic development loop stalled before the pull request existed.

`buildPlanImplementationPrompt` now appends a forge routing block for plan
dispatches whose repository is served by the Forgejo instance, rendered by
`backend/devloop.ForgePlaybook`:

- the forge host that serves the repository, so the agent stops assuming
  github.com;
- push the branch to the repository's own `origin` remote with plain git, and do
  not install a github.com remote or URL rewrite;
- `gh` fails here - do not retry it; open the pull request through the typed
  tooling (`github_pr_edit` resolves the forge per repository) or the Forgejo
  REST base printed in the block;
- the REST base (`<web base>/api/v1`, Gitea/Forgejo API v1) with the `pulls` and
  `issue comments` endpoints, and the instruction to send the token as
  `Authorization: token $TOKEN` from the environment or credential helper it
  already has - never echoed into logs, files, commits or the chat;
- the trunk and gate rules the loop relies on: target `dev`, carry only the
  ordinary code-change label, and keep the standalone
  `Closes <owner>/<name>#<n>` tracker line in the pull request body.

A repository that resolves to github.com gets **no** block, so GitHub-deployment
prompts stay byte-identical, and the block never contains a secret value: it is
unit tested in `backend/devloop/forge_playbook_test.go` (Forgejo repo, GitHub
repo, plain deployment, missing ticket, credential leak).

### One command answers "can the loop work for this repo and this ticket?" (ci#1207)

The pieces above are each unit tested, but they only ever fail independently in
practice: a deployment can route a repository to the self-hosted forge and still
hand the loop a github.com credential, or pin `OPEN_CHAT_GIT_API_BASE` so the
github.com tracker silently inherits the Forgejo REST base. Either way the agent
pushes a branch and the ticket write-back dies on a 401/404 that nobody reads.

`backend/devloop.LoopPreflight` evaluates the resolved loop configuration as a
list of named checks, and `backend/scripts/devloop_preflight` renders it:

```bash
go run ./backend/scripts/devloop_preflight \
  --repo=open-chat/open-chat-go \
  --ticket=msgmate-io/open-chat-go-ci#1207            # or the full issue URL

# exit non-zero when something blocks the loop (usable as a deployment gate)
go run ./backend/scripts/devloop_preflight ... --check

# additionally issue ONE GET of the ticket endpoint and report only the status
go run ./backend/scripts/devloop_preflight ... --probe
```

The report resolves, for the repository and the tracker ticket independently:
the forge provider, the browsable base, the REST base, the `Authorization`
scheme (`Bearer` on github.com, `token` on Forgejo), the `Accept` header, the
tracker line, whether the dispatch prompt carries the continuity instruction and
whether it carries the forge block. The `ticket host matches forge` check
compares the host of the ticket URL with the forge the repository is routed to:
a tracker on `git.msgmate.io` plus a repository that still routes to
`github.com` (the split forge is only active once the owner is listed in
`OPEN_CHAT_GIT_FORGEJO_OWNERS`) parses perfectly and then fails as a nameless
404 on the write-back, so it is reported as the routing mismatch it is. A compact
`owner/repo#123` reference carries no host and is not compared. Without
`--probe` it performs no network call (`--probe` is refused/offline-safe by
reporting the transport error), and it
never renders a credential value - only the *name* of the variable that is set,
which `backend/devloop/preflight_test.go` asserts by grepping the rendered
report for the secret.

The CLI accepts `--format=json` for automation. Run it after every deployment
config change; a green preflight plus a green `--probe` is the precondition for
dispatching a ticket automatically.

Development tickets are tracked on Forgejo
(`git.msgmate.io/msgmate-io/open-chat-go-ci`), which is a *different* repository
from the code (`msgmate-io/open-chat-go`, integration trunk `dev`). Anything that
turns a ticket reference into a work plan - an interactive agent or the automatic
loop - should let `development/scripts/devloop_ticket_ref.py` resolve it instead
of parsing the URL by hand: it maps both forge spellings to the same
`CLOSES`/`CODE_REPO`/`BASE=dev`/`LABEL=test` contract, needs no network or
credentials and fails closed on an unresolvable reference (ci#1207).

### The loop opens its pull request on the configured forge (ci#1207)

The one hop the loop still had no supported path for was the pull request
itself: `gh pr create` only speaks `api.github.com`, so on a repository that
lives on `git.msgmate.io` the agent pushed the branch and stalled before the PR
existed - which is exactly the "branch pushed, ticket never linked" shape the
preflight above reports as a loop blocker. `development/scripts/forgejo_pr.py`
is the forge-agnostic replacement:

```bash
python3 development/scripts/forgejo_pr.py \
  --repo msgmate-io/open-chat-go \
  --head chore/consolidate-ci1207-forge-dev-loop \
  --title "ci#1207: ..." \
  --ticket msgmate-io/open-chat-go-ci#1207 --dry-run   # drop --dry-run to open it

# which branch/pull request already serves the ticket? (exit 3 when none does)
python3 development/scripts/forgejo_pr.py \
  --repo msgmate-io/open-chat-go --find msgmate-io/open-chat-go-ci#1207
```

It derives the REST base from `OPEN_CHAT_GIT_API_BASE` (falling back to the web
base, normalised to `/api/v1`), reads the credential only from the Forgejo/Gitea
variables and uses their `token` scheme, refuses any base other than `dev`, and
is idempotent per head branch: when an open PR already exists for that head it
updates it instead of opening a sibling, which is what the ci#1207 relay needed
(sixteen sibling PRs against `dev`). `--find` covers the other half of the
"check before you branch" rule: `gh pr list` cannot answer it on Forgejo, so the
script applies the continuity rule itself (anchored `Closes owner/repo#n` line,
or a head branch naming the ticket number) and prints the *lowest* matching open
pull request, so a re-dispatch continues the serving branch instead of starting
a parallel attempt. The dispatch prompt rendered by
`backend/devloop.ForgePlaybook` names exactly these two commands, and
`backend/devloop/forge_playbook_script_test.go` fails when a flag documented in
the prompt is not accepted by the script (that drift is what stalls an agent on
its pull request while the loop still looks healthy). The standalone
`Closes msgmate-io/open-chat-go-ci#<n>` line is injected when the body lacks it,
because the merge gate matches that line anchored on its own line. The token
never appears in the output: failures print the variable *name* and the status
code only. Two forge-specific traps are handled explicitly, because both fail
*silently*: the repository was renamed (`msgmate-io/open-chat-go` ->
`open-chat/open-chat-go`), and a Forgejo `301` on a `POST` degrades to a `GET`
in urllib, so writing to the old slug reports success without creating anything -
the script therefore resolves the canonical slug via `GET /repos/<slug>` first
and writes to the name the forge returns. A rename is *reported*, not just
compensated for: when the configured slug redirects or the forge returns a
different `full_name`, the script warns on stderr that the configuration is stale
(`the forge serves 'msgmate-io/...' as 'open-chat/...'`), so a moved ticket
tracker surfaces as a visible warning instead of a loop that keeps working while
filing against a slug nobody reads - which is what the ci#1207 tracker move needed.
Discovery also works *anonymously*, so
a sandbox that was not given the token can still ask which branch already serves
the ticket instead of branching blindly. `development/scripts/tests/test_forgejo_pr.py`
pins all of it hermetically (stubbed HTTP transport, no token, no network) and
runs in `.forgejo/workflows/dev-loop-pr-hygiene.yaml`.

### The turn ends on the ticket, not in the chat (ci#1207)

Opening the pull request was still only half a turn. On this forge the tracker
ticket lives in *another* repository than the code
(`git.msgmate.io/msgmate-io/open-chat-go-ci` versus `open-chat/open-chat-go`),
and the agent's own summary ends up in the chat, where the next reader of the
ticket cannot see it - the ticket then looks untouched while the loop is in fact
working, which is indistinguishable from a stalled loop. So the pull request call
carries the write-back:

```bash
python3 development/scripts/forgejo_pr.py \
  --repo msgmate-io/open-chat-go \
  --head chore/consolidate-ci1207-forge-dev-loop \
  --title "ci#1207: ..." \
  --ticket msgmate-io/open-chat-go-ci#1207 \
  --comment-file status.md --comment-if-changed      # `--comment-file -` reads stdin
```

`--comment-file` posts that status on the tracker ticket (resolved and
canonicalised on its own slug, so a comment lands on `open-chat-go-ci#1207` and
not on the code repository), and `--comment-if-changed` makes the write-back
idempotent: a re-dispatched ticket that reaches the same state adds nothing, so
the ticket shows one readable status per state instead of one per retry.
`--dry-run` still calls nothing. An empty status is reported (exit `4`), never
posted, and asking for a write-back without `--ticket` is refused rather than
silently dropped. Also remember **`--head` is the full branch name**: it must be
the exact branch that was pushed (git only treats a full ref name as a free
branch name when `--` separates it, so a bare `ci/1207` is pushed as a rev
spec), and for a non-default base (`--base dev`) the branch must already be
pushed to `origin` or the forge answers `422` - the script prints that hint
instead of a bare status code.

### The promotion hop is agent-closable, and verifying it is the price

Merging the `[Dev promotion]` pull request is what deploys ci.msgmate.io, so
while that merge stayed a maintainer click the loop could never close itself:
tickets piled up as "implemented" but never "live" (ci#1055). The development
lead may therefore merge the promotion PR on its own once **all required checks
on it are green** - and must then verify that the deployment actually serves the
promoted code. The two decisions are implemented once, as unit-tested
predicates, in `development/ci/scripts/ci-flows/promotion_hop.py`:

```bash
development/ci/scripts/ci-flows/promotion_hop.sh merge                 # may the hop be merged now?
development/ci/scripts/ci-flows/promotion_hop.sh deploy <VERSION>      # is that version live?
```

`merge` exits `0` merge, `1` wait (green not reached), `2` refuse (the PR is not
the `dev` -> `main` hop, is a draft, has conflicts, or a required check really
failed). Do not re-derive the rules from raw API payloads: the direct cause of
the false-blocked promotion PRs was a *superseded* duplicate check-run - a
`labeled` event spawns a second `pull_request` dispatch for the same SHA, the
duplicate is cancelled by the shared `pr-ci-<pr>-<sha>` concurrency group, and
its `always()` gate carries on to leave a FAILURE `PR Test Merge Requirement`
on the commit while the live run's check of the same name goes green. The
predicate collapses the check list onto the **newest** instance per
(name, app) - the same rule the auto-approve gate applies (ci#847) - and lists
every instance it disregarded as `ignored superseded check-run instances`, so a
refusal is never based on a stale red and a real red is never whitewashed.

`deploy` treats a merge as *not* acceptance. It fails unless the rollout
completed, every pod is ready, and `https://ci.msgmate.io/api/v1/metrics/health`
answers `200` with `{"status":"ok","version":"<VERSION>"}`. A host serving an
older version - or one that only exists on unmerged branches (ci#890) - is a
broken deployment, not a note: report it on the ticket and loop, do not close the
ticket. A ticket with a behavioural criterion closes only after its feature has
been observed working on ci.msgmate.io; a green promotion PR and a successful
rollout are necessary, never sufficient.

### "Green" is not "mergeable" (ci#1066)

A fully green promotion PR can still be unmergeable, and that is not a
regression: the `main` ruleset requires **one approving review from a reviewer
with write access**. A `github.token` review does not count (it is not a
write-access reviewer) and the promotion PR's author cannot approve its own PR,
so without a configured approver identity the hop needs a maintainer merge even
though every check is green.

`auto-approve-consolidation.yaml` therefore *classifies* the block instead of
failing on it, and a red auto-approve run keeps meaning "something is really
broken":

| Credential state | Behaviour |
| --- | --- |
| `CONSOLIDATE_APPROVER_TOKEN` unset, identity unresolvable | `token_missing`: warning, the review call stays authoritative |
| token rejected by the API (`401` / no `/user`) | `token_rejected`: noticed, PRs reported as awaiting a maintainer merge, run stays green |
| token accepted but `repos.permissions.push` is not `true` | `token_unprivileged`: noticed, same awaiting-report, run stays green |
| token accepted with write access | approval posted; a ruleset refusal afterwards is classified, never retried |

On the `dev` -> `main` hop only, such a block also emits a `::notice::` and
**one** idempotent PR comment stating that the PR is green and awaiting a
maintainer merge. Any other merge failure - an unreadable PR, conflicts, a base
branch modified mid-flight - still fails the run.

To restore the unattended hop, either issue `CONSOLIDATE_APPROVER_TOKEN` for an
identity with write access to this repository, or register a ruleset bypass actor
for the automation identity. Both are security configuration decisions and stay
with the maintainer.

**A green hop is not proof the approval path works.** While
`Main (Staging) Merge Protection` (rulesets `26947244` / `26947249`) has
`enforcement` other than `active` - i.e. no branch ruleset matches
`refs/heads/main`, `rules/branches/main` answers `[]` - the review requirement is
**not enforced**, so an armed `--auto` merge lands immediately and even before the
required check has started. That state *masks* the defect above instead of fixing
it: re-enabling the ruleset brings the original failure straight back. Never
enable the ruleset first and then hope the approval works; the order is approver
identity (or bypass actor) first, ruleset `active` second.

Because both states are wrong for it, the `dev` -> `main` promotion step in
`run-pr-ci-tests-and-deployments.yaml` **never arms the hop** with
`gh pr merge --auto` (ci#1066). It refreshes the PR, then reports
"awaiting a maintainer merge" and stops: an armed merge either can never land
(ruleset `active`, no approver) or lands before the required check has run
(ruleset masked), which turns a green promotion PR into a false proof that the
approval path works. Merging is owned by `auto-approve-consolidation.yaml`, the
only place that knows the approver identity - and, while the hop is human-merged,
a red promotion is *not* the signal for a broken CI; a red auto-approve run is.

`auto-approve-consolidation.yaml` therefore runs a read-only
`Preflight main merge protection (ci#1066)` step before anything merges and
reports the live protection state in the job summary:

| State | Meaning |
| --- | --- |
| `review_required_enforced` | the `main` ruleset requires *N* approving reviews: the hop needs the approver identity / bypass actor, otherwise it awaits a maintainer merge |
| `review_required_masked` | no approving review is enforced: the unattended hop works only because the gate is off - warning, and the ruleset must not be re-enabled before the approver is fixed |
| `protection_unknown` | the rules API could not be read; warning, never a failure |

The preflight is reporting only: it never sets an error, so a red auto-approve
run still means a real regression. Its guard is
`development/ci/scripts/ci-flows/test_auto_approve_merge_protection_preflight.py`.

The *decision* that preflight feeds - "is the hop unattended for the right
reason, and is re-enabling the ruleset the correct next step?" - is a pure
predicate in `development/ci/scripts/ci-flows/promotion_hop_readiness.py`, so nobody has to
re-derive it from raw API payloads (which is how the masked state passed for a
healthy hop in the first place):

```bash
# live, read-only (needs a token with `rules:read`; never prints the credential)
python3 development/ci/scripts/ci-flows/promotion_hop_readiness.py --live --repo msgmate-io/open-chat-go
# or from a saved observation document
python3 development/ci/scripts/ci-flows/promotion_hop_readiness.py observation.json --json
```

| Verdict | Exit | Meaning |
| --- | --- | --- |
| `ready_approver` | 0 | ruleset `active`, a write-access approver identity is usable: the hop can merge unattended |
| `ready_bypass` | 0 | ruleset `active`, a bypass actor covers the automation identity: the hop can merge unattended |
| `needs_approver` | 1 | ruleset `active`, no usable approver and no bypass actor: the hop is human-gated (the ci#1066 defect, not a regression) |
| `masked` | 2 | the review requirement is not enforced; `safe_to_enable` says whether the approver path is already in place |
| `unknown` | 3 | the observation is incomplete or the API could not be read - never reported as `masked` |

The effective-rules answer (`rules/branches/main`) is authoritative for *whether*
the requirement is enforced; the ruleset resource is authoritative for its
enforcement level and bypass actors. The tool joins the two, so a ruleset that
claims `active` while `rules/branches/main` answers `[]` is reported as `masked`.
Its guard is `development/ci/scripts/ci-flows/test_promotion_hop_readiness.py`.

Every PR needs a line of its own, `Closes msgmate-io/open-chat-go-ci#<n>`, in
its body (`.forgejo/PULL_REQUEST_TEMPLATE.md` already carries a `## Tracker`
section for it); `PR Test Merge Requirement` reads that and nothing else.
GitHub cannot auto-close a cross-repository issue, so the line is both the gate
input and the closure instruction. Agent-facing working notes - including the
full set of PR conventions (base, draft state, labels, tracker line, truthful
test reporting) - live in [`AGENTS.md`](AGENTS.md).

### One PR per ticket, and the tracker line does not prove duplication (ci#1207)

An unattended agent turn that finds a ticket already claimed must **push to the
open pull request**, not open another one:

```bash
development/scripts/devloop_pr_preflight.sh --ticket msgmate-io/open-chat-go-ci#1207
# ACTION=push-existing  PR=245 BRANCH=chore/...   -> continue on that branch
# ACTION=create-new                               -> no PR claims the ticket yet
# ACTION=review-manual  PR=245 MERGE_INTO=... KEEP=#247 ...
#                                                 -> supplementary: those PRs
#                                                    carry files the canonical
#                                                    PR cannot absorb, so merge
#                                                    or rebase them into the
#                                                    canonical branch and push
```

The **last** `ACTION=` line is the decision. `review-manual` is not a terminal
state: it is printed *before* the `push-existing` decision and names the branch
to merge into. Waiting for a human on it is how an unattended turn stalled in
ci#1207 - the fleet had 19 PRs with unique coverage, so no turn ever pushed.

The classifier behind it, `development/scripts/ticket_pr_dedupe.py`, treats two
PRs as duplicates only when they close the same ticket **and** the smaller file
coverage is contained in the larger. The ci#1207 relay is why: sixteen open PRs
against `dev` carried the same `Closes` line, and the only one touching
`.forgejo/workflows/private-sandbox-tests.yaml` (a file that cannot exist in
`open-chat-go`) was closed as "superseded" more than once, so that work never
reached `dev`. Same rule for reviewers: never close a sibling PR on the tracker
line alone - compare file coverage first.

Both guards are hermetic (the tests stub `gh`, no token, no network) and run in
`.forgejo/workflows/dev-loop-pr-hygiene.yaml`, path-filtered to the dev-loop
tooling. Ticket references are accepted as `owner/repo#N` or as a
`https://git.msgmate.io/.../issues/N` / GitHub URL, so a ticket migrated between
the two forges keeps resolving.

The guard reads the PR fleet of the forge that actually serves the repository
(`--forge auto`, the default): `gh` for github.com, and
`development/scripts/forgejo_pr_list.py` - an anonymous Forgejo REST read that
emits the exact shapes the classifier consumes - for git.msgmate.io. Routing
follows the server's own `OPEN_CHAT_GIT_PROVIDER`, falling back to the host of
`origin`. This is not cosmetic: `gh` speaks api.github.com only, so on
git.msgmate.io every read failed, "could not look" was indistinguishable from
"nothing open", and the loop opened a sibling PR on every turn - the fifteen
sibling PRs of ci#1207. A forge that is unreachable (or a missing reader) now
still yields `ACTION=create-new` with a `reason=` line, so the loop keeps moving
but the broken guard is visible in the log instead of looking like a green light.

A private repository (the ci tracker itself is one) is not readable anonymously:
the reader then exits non-zero with `HTTP 404 ... (repository not readable)` and
the guard reports `reason=forgejo-pr-list-failed`, so the deployment must export
`OPEN_CHAT_GIT_FORGEJO_TOKEN` (a read-scoped token for the bot user) for the
dedupe guard to see that fleet. The token is only ever sent in the request
header and never printed; the tests assert both.

Neither guard above is a *Go* test, and the Go half of the loop contract used to
be checked only by the full backend suite, i.e. by the heavy promotion gate: a
change could break the forge routing, the preflight checks or the continuity
instruction and still reach `dev` without any lightweight job naming the loop.
The `loop-contract` job of the same workflow now runs, for exactly the packages
that implement the loop - `backend/devloop`, `backend/devloopdoc`,
`backend/ticketcontinuity`, `backend/githublinks` and the
`backend/scripts/devloop_preflight` CLI - the targeted unit suite, `gofmt`, and
the preflight itself in both directions: it must exit 0 for a correctly wired
split forge (code repository and tracker both on `git.msgmate.io`) and
**non-zero** when the ticket host is not served, which is the shape that used to
push a branch and then die on a nameless 404 during write-back. Reproduce it
locally with

```bash
cd backend
OPEN_CHAT_GIT_PROVIDER=forgejo OPEN_CHAT_GIT_WEB_BASE=https://git.msgmate.io \
OPEN_CHAT_GIT_FORGEJO_OWNERS=msgmate-io \
  go run ./scripts/devloop_preflight --repo msgmate-io/open-chat-go \
  --ticket https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207 --check
```

so the loop can be re-validated after every deployment config change without
waiting for the promotion PR.

Those two loop facts are prose-only, so nothing fails to compile when they rot:
a docs edit that stops naming the Forgejo host, or that moves the tracker line
into a sentence, silently breaks the loop instead of a test. `backend/devloopdoc`
is the guard for both - it asserts that this file names `git.msgmate.io`, that
this file and `AGENTS.md` still carry the `Closes msgmate-io/open-chat-go-ci#<n>`
form, and that the form the merge gate accepts is matched the way the gate
matches it. Keep it green with `go test ./devloopdoc/` when editing the docs
above; `go test ./devloopdoc/ -run Docs` is the part that reads these files.

### Attributing a relayed private-sandbox failure (ci#1174)

A `Private sandbox lw` run that fails *every* confirmable/interaction job while
reporting **no failed test names** is a stalled interaction, not a test failure:
the job hits `interaction timed out` with `state=active` and no bot turn
finishing. Classify it from the tested commit, not from the job text:

| Tested commit contains | Relay line to expect in the backend log | Meaning |
| --- | --- | --- |
| no `backend/suspend/in_turn_park.go` (pre-ci#1178) | none | the ci#1116 in-turn park waits for a decision that only exists after the generation returns, so every confirmable round burns the suspension TTL - the run is stale, re-run on a commit that carries the gate |
| the gate, `OCI_CONFIRMABLE_IN_TURN_PARK` unset/`false` | `In-turn confirmation park disabled (OCI_CONFIRMABLE_IN_TURN_PARK): ending the turn on <n> pending confirmable call(s) of chat <uuid>` | the turn took the pre-ci#1116 terminal pause; the approval starts an ordinary follow-up turn |
| the gate, lever set to `1`/`true` | `Confirmable tool call <id> in chat <uuid> was not decided within <ttl>; dropping the park ...` on expiry | a live park is waiting on the TTL - set the lever back to unset/`false` unless the decider can deliver while the generation is parked |

Both lines are emitted at `info` (they fire at most once per confirmable round),
so they are visible at the deployment log level. `parkAndAwaitConfirmationRound`
renders the first one through `inTurnParkDisabledLine`, pinned by
`backend/api/msgmate/confirmable_round_test.go`.

Do not let the log text alone decide the class: a probe log also echoes the
`run:` block it executed, so the harness source lines that *print* annotations
(`echo "::error::..."`, `printf '::error::...'`, `warn "::warning::..."`) appear
in the log next to the real markers. `sandbox_turn_stall_class` in
`development/scripts/sandbox_provider_failure.sh` therefore strips ANSI colour,
ignores annotation markers quoted inside `echo`/`printf`/`warn`, and ignores the
derived `##[error]Process completed with exit code` / `##[error]sandbox test ...
failed` annotations before counting other failures; without that, a run whose
only real signal is a stall reports `stalls=<n>, other_failures=<m>` and never
classifies (ci#1171: eleven identical confirmable probes, `stalls=2`,
`other_failures=9`, all nine echoed source text). Regression cases for both the
plain and the ANSI-coloured shape live in
`development/scripts/tests/test_sandbox_provider_failure.sh`.

Agent coordination and operational runbooks are maintained outside this
repository. Do not add agent runbooks, private integration documentation or
deployment secrets to this repository.

## Clone the repository

The core frontend is tracked in-tree under `frontend/`. Only the public
submodules are checked out with the clone (the Go interfaces, the Python/JS
clients and the build-tools). Private profiles materialize their own checkouts on
demand during profile setup.

```bash
git clone --recurse-submodules https://github.com/msgmate-io/open-chat-go.git
# existing clone:
git submodule update --init --recursive
```

## Integrations

Integrations are declared in [`integrations.yaml`](integrations.yaml). The public
manifest lists the public integrations and the public `core-only` profile.
Additional profiles and private integrations are supplied by the deployment's
private integration source and merged in by the profile setup step.

The manager is the `openchat-integrations` CLI from
[`open-chat-go-build-tools`](https://github.com/msgmate-io/open-chat-go-build-tools),
vendored at `development/build-tools` and installed into `.venv` on first use:

```bash
python3 -m venv .venv
.venv/bin/pip install ./development/build-tools
.venv/bin/openchat-integrations list --profile core-only
.venv/bin/openchat-integrations setup --profile full
.venv/bin/openchat-integrations sync --profile full
.venv/bin/openchat-integrations resolve --profile full
.venv/bin/openchat-integrations prepare --profile full
.venv/bin/openchat-integrations export --dist-dir frontend/dist/client
.venv/bin/openchat-integrations check --profile full
```

- Profiles include the public `core-only` and `community-coder` profiles and the
  deployment-provided `default`, `full`, `full-ci`, `full-android` and
  `full-development` profiles.
- `setup` materializes a profile's extra repositories and symlinks as declared in
  [`profile_setup.yaml`](profile_setup.yaml). It runs automatically before other
  commands when the profile setup marker is missing or stale.
- `sync --frozen` checks out the commits pinned in `integrations.lock.json` and
  is used by CI and release builds. Private pins are kept in the deployment's
  private lock, never in the public lockfile.
- Local integration development:
  `.venv/bin/openchat-integrations dev --integration git --path ../my-fork`, or
  set `OPENCHAT_INTEGRATION_<ID>_PATH=/path/to/checkout`.
- The generated Go workspace lives at `backend/go.work` (gitignored). All
  modules resolve through it; `backend/go.mod` does not hardcode integrations.
- `docker compose up` runs an `integration-sync` init service that performs
  `prepare` before the backend starts.
- Private checkouts need credentials. The manager can discover host git
  credentials; as a fallback, add a token once with
  `echo "GITHUB_TOKEN=$(gh auth token)" >> .env`.
- Full reference:
  [`development/build-tools/README.md`](development/build-tools/README.md).

### Building a specific integration profile

| Profile | Includes | Extra repos |
| --- | --- | --- |
| `core-only` (default) | `mcp`, `rest_api_tool`, `go_client`, `community_coder` | – |
| `community-coder` | public coder + base integrations (the private `tui` client is added by the private `default` profile) | – |
| `default` | core integrations plus deployment-provided integrations | profile setup |
| `full` | every integration | profile setup |
| `full-ci` | every integration plus private CI tooling | profile setup |
| `full-android` | full profile plus the mobile client | profile setup |

```bash
# Local development (Compose runs the integration-sync service for you)
INTEGRATION_PROFILE=core-only docker compose up
INTEGRATION_PROFILE=full      docker compose up

# Host build
cd backend
INTEGRATION_PROFILE=core-only ./full_build.sh
INTEGRATION_PROFILE=full      ./full_build.sh

# Production image
INTEGRATION_PROFILE=full docker compose -f docker-compose.pro.yaml build backend
# or directly:
docker build --target prod-alpine --build-arg INTEGRATION_PROFILE=full -t open-chat:full .

# Android
INTEGRATION_PROFILE=full-android bash clients/gomobile/build_android.sh
```

## Running the development stack on PostgreSQL

The development stack uses SQLite by default. PostgreSQL is available behind the
`postgres` Compose profile:

```bash
docker compose -f docker-compose.yaml -f docker-compose.postgres.yaml \
  --profile postgres up
```

To make it the default for your shell (still SQLite when unset):

```bash
export COMPOSE_FILE=docker-compose.yaml:docker-compose.postgres.yaml
export COMPOSE_PROFILES=postgres
docker compose up
```

PostgreSQL listens on host port `5433`, persists to the `postgres_data` volume,
and uses `openchat:openchat` by default. Override with `POSTGRES_USER`,
`POSTGRES_PASSWORD`, `POSTGRES_DB` or a `DB_PATH`/`DB_BACKEND=postgres`
connection string.

Both backends must behave identically. In particular, JSON columns should use
`json.RawMessage`/`[]byte`, or `database.JSONRaw` for JSON the core writes
directly, so PostgreSQL does not encode parameters as `bytea`.

## Switching branches after a dev build

`docker compose up` can regenerate two tracked files:

- `integrations.lock.json` — a non-frozen integration sync re-pins it to the
  current checkouts;
- `backend/server/swagger.json` — refreshed by every backend rebuild.

The dev tooling restores both automatically. If an older checkout left them
dirty, run:

```bash
development/scripts/restore_generated_artifacts.sh
```

## Custom integration profiles

Where things live:

- `integrations.yaml` (public): public integrations and the `core-only` profile.
- The deployment's private integration source: private integrations and the
  private profiles. Setup mirrors its manifest into `.integrations/private/`
  (gitignored).
- `profile_setup.yaml` (public): per profile, the extra repositories and symlinks
  that setup materializes. It names repository locations, never source.

Adding a profile:

1. Add an entry to `profiles:` and, for a new integration, to `integrations:` in
   the public manifest or the deployment's private fragment.
2. If the profile needs extra repositories or symlinks, add them under `repos:`
   and the profile's `repos:`/`symlinks:` in `profile_setup.yaml`.
3. Run `openchat-integrations setup --profile <name>`, then
   `sync`/`resolve`/`frontend`.

Useful flags:

- `setup --repo <id>` materializes a single extra repository.
- `--no-setup` skips automatic setup; `setup --force-setup` re-runs it.
- `OPENCHAT_NO_SETUP=1` skips setup inside images that are already prepared.

Private pins live in the deployment's private lockfile, never in
`integrations.lock.json`. Refresh pins with
`openchat-integrations sync --profile <profile>` after pushing integration
changes.

## Integration frontend pages

Frontend pages for integrations are implemented inside each integration
repository under `frontend/pages/...` (React, Vike and `@open-chat-go/ui` using
`IntegrationPageShell`). The in-repo `frontend/` owns only the shared component
contract and the generic integrations overview page.

1. Write pages in the integration repository at `frontend/pages/`.
2. Declare prerendered pages in `integration.frontend.json` at the integration
   root (`pages: [{source, asset}]`). The public manifest only lists the publish
   name, so private page routes do not leak.
3. Run `openchat-integrations frontend` (or `prepare`) to link the page sets
   into `frontend/pages/integrations/<name>`.
4. Run `development/scripts/build_static_frontend.sh` (or the Dockerfile) to
   build and export the pages with `openchat-integrations export`.
5. Embed `frontend_assets` in the integration Go code and register the pages in
   `integrationinterface.Definition.FrontendPages`.

### Hot reload

- Re-run `openchat-integrations frontend --profile <profile>` whenever a page
  set is added or renamed, then restart the Vite dev server.
- The in-repo frontend scripts set `VIKE_CRAWL='{"git":false}'`, so gitignored
  page-set symlinks are discovered on every host.
- Inside the dev Compose stack this happens automatically at container start.
- `frontend/integrations/extensions.gen.ts` is generated (gitignored).
  `frontend/scripts/ensure-extensions-gen.mjs` creates an empty placeholder
  before install/dev/build.

## Dependency-surface baseline

`integrations.dep-surface.json` records integrations whose shipped packages no
longer import `backend/...`. `development/scripts/check_dep_surface_gate.sh`
validates the baseline without a Go toolchain and, when a workspace exists, fails
only on a regression against it.

The baseline should stay small. Extend it only in its own commit, for an
integration that is fully decoupled:

```bash
python3 backend/scripts/integration_dep_surface.py --write-baseline integrations.dep-surface.json
python3 backend/scripts/integration_dep_surface.py --check-baseline integrations.dep-surface.json
git add integrations.dep-surface.json
```

A coupled integration listed there is a regression by definition; fix the import
instead of re-baselining.

## Documentation lookup index

User- and developer-facing documentation lives in the frontend docs pages at
`frontend/pages/docs/content/*.mdx` and is published at
[`msgmate.io/docs`](https://msgmate.io/docs). Useful pages:

- [`development.mdx`](frontend/pages/docs/content/development.mdx) — local setup.
- [`integration-development.mdx`](frontend/pages/docs/content/integration-development.mdx) — integration/tool interfaces, profiles, frontend pages and adding a custom integration.
- [`integrations.mdx`](frontend/pages/docs/content/integrations.mdx) — integration registry, tools and access model.
- [`self-hosting.mdx`](frontend/pages/docs/content/self-hosting.mdx) — deployment and operations.

Also see [`development/build-tools/README.md`](development/build-tools/README.md)
for the `openchat-integrations` CLI.

## Confirmable confirmation stalls (ci#1172 / ci#1177 / ci#1178)

Symptom: a long coder test (or an interactive chat) is left `state=active` with
`last_message=false` until the probe harness reports
`interaction timed out after 720s (runtime=native, state=active, messages=N,
last_message=false|...)` - no assertion failure, no bot turn. This is the shape
of the ci#1172 relay: eleven `Private Test msgmate_coder_*` jobs, one identical
timeout each, no failed test name anywhere in the log.

Reading the backend log, in order:

1. `bot-reply generation finished: chat=<uuid> ok=true task=<id>
   continuation=<bool> elapsed=<dur> err=<nil>` - turn 1 completed. If `elapsed`
   is close to the in-turn park budget (ci#1177: about **20s** by default, set
   with `OCI_CONFIRMABLE_PARK_WAIT` - the single lever since the ci#1175/ci#1177
   consolidation; the ci#1175 spelling `OCI_CONFIRMABLE_IN_TURN_PARK_BUDGET` is
   still honoured as an alias - and never more than half the suspension
   TTL), the generation burned an in-turn confirmation park instead of doing
   provider work. On a build that predates ci#1177 the same comparison reads
   against `suspend.DefaultTTL` (10m), because the park then awaited the whole
   durable suspension instead of its own budget. The matching
   `bot-reply generation start: chat=<uuid> budget=<dur> ...` line should be
   present for every finished line (ci#1161/ci#1162 bracketing pair).
2. `confirmable action <id> in chat <uuid>: continuation=continuation_queued
   (event <name>)` (not `continuation=resumed_turn`) proves the park was already
   gone when the approval landed - the pending `confirmable_actions` row is only
   persisted *after* the generation returns, so a decider that reads durable
   state can never satisfy a live in-turn park.
3. `Confirmable tool call <id> in chat <uuid> was not decided within <budget>;
   dropping the park and keeping the pause behaviour` is the explicit expiry
   line (Info level since ci#1178; it used to be silent at Debug). Since ci#1177
   the quoted duration is the park budget (~20s), not the suspension TTL; on an
   older build it reads `10m0s` and matches `suspend.DefaultTTL`.

The harness log carries the same fingerprint one layer up: an
`[interaction] pending confirmable action approved` line that lands ~10m after
`[sandbox-test] running interaction for ...` (the failing ci#1172 job approved
at +10m08s). That lag is the park TTL, not harness slowness - the approval can
only be read once the row exists. With the in-turn park enabled, every
confirmable call of the round parks (ci#1147), so on the pre-ci#1177 code a
two-call round burns 2 x 10m against a 720s probe timeout and the job cannot
pass; with the ci#1177 budget the same round spends ~2 x 20s and the park is
gone long before the probe gives up, so a park stuck at the full TTL family
means the bound is not on the tip under test. That arithmetic, not a slow
provider, is what a relay of this family means.

Also check which code was actually under test before concluding "main is fixed":
a private-sandbox run's title and `headBranch` say `main`, but the per-job
`TARGET_REF` / `SOURCE_SHA` / `BACKEND_IMAGE_INPUT` env in the "Run private
sandbox test" step name the commit that was built. The ci#1172 run tested
`82a10647` (pre-gate); the green re-run `44926643459` tested `SOURCE_SHA
09f7e01f` - the `dev` commit that carries the gate - even though its title says
`main`. Gate presence on the tip itself is `git cat-file -e <sha>:backend/
suspend/in_turn_park.go`.

The in-turn park is bounded by its own budget since ci#1177 (about 20s,
`OCI_CONFIRMABLE_PARK_WAIT`, capped at half the suspension TTL; the ci#1175
`OCI_CONFIRMABLE_IN_TURN_PARK_BUDGET` is a documented alias of the same lever,
with the canonical key winning when both are set) and additionally
gated by `OCI_CONFIRMABLE_IN_TURN_PARK` (default **off**, see
`backend/suspend/in_turn_park.go`, ci#1178). Leave the gate off: with the gate
off a confirmable round ends the turn as before ci#1116, the handler persists
the pending action, the approval misses the (absent) park and queues an
ordinary ~2s continuation turn. Enable it only where a decision can be
delivered while the generation is still parked - and only on a tip that carries
the ci#1177 bound, otherwise the budget is the whole 10m TTL again.

Diagnostics checklist for a recurrence:

- `grep "was not decided within"` in the backend log: any hit means a park
  waited out its budget, i.e. the flag is on somewhere it should not be. Check
  the duration it prints: `10m0s` means the tip predates ci#1177's bound.
- `grep "generation finished"` for the continuation turn: a `generation start
  ... continuation=true` with no matching `generation finished` means the
  continuation itself is wedged - re-open with that run id rather than
  re-triaging the park.
- `grep -c "can't cd to"`: the workspace-root family (ci#1166) always logs at
  least one such line. **Zero** hits *plus* the stall fingerprint above means the
  run belongs to this section, not to workspace-root, whatever the relay ticket
  claims: the ci#1171 relay (run `44837783519`, checkout `a6ad3ea5`) was filed as
  workspace-root, yet its log carries 0 `can't cd to` lines and 20
  `interaction timed out after 720s (... state=active ... last_message=false)`
  lines across ten of the eleven failing jobs, and the tested commit predates the
  gate (`git cat-file -e a6ad3ea5:backend/suspend/in_turn_park.go` fails) and is
  not even an ancestor of `origin/main`. Such a relay is stale, not a new defect:
  close it against a green re-run on a gated tip and put new evidence on ci#1166.
- One job of that run is *not* a stall: `msgmate_coder_command_confirmation` got a
  clean `READY` reply (`interaction state: finished`) in 617s and then died in the
  verifier with `msgmate_coder_interactions.sh: line 133: echo: write error:
  Broken pipe`, so `sandbox_turn_stall_class` correctly stays empty for it. That is
  a SIGPIPE/`pipefail` bug in the harness helper, which lives in
  `open-chat-go-ci` - do not chase it here as a model regression.
