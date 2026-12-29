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
`e2e`) run on that promotion PR only. An ordinary PR against `dev` carries the
`test` label and runs the lightweight PR CI, including the core-only Go tests
and core-only backend image smoke test. Release hops from `main` to `production` and the private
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

#### Forgejo trigger self-comments (ci#1936)

The notification poller authenticates as the same provider account that posts
the agent's status and interaction-badge comments. It must therefore never
dispatch an event attributed to that account itself: a status comment that
names its own login (even in backticks) otherwise looks like a new mention,
starts another interaction, and the badge/status comment repeats the cycle. The
git integration drops such self-authored events before allow-list and dedupe
handling.

A trigger may additionally declare `skip_labels`; the CI configuration uses
`human-only`, `no-agent`, `automation` and `deploy-approval` so parked tickets
are not re-dispatched while a human or another agent owns them.

#### Who verifies packages the core build cannot compile

The public PR pipeline
(`.forgejo/workflows/run-pr-ci-tests-and-deployments.yaml`) has no credential
for the private integration repositories, so a package that (transitively)
imports a private `github.com/msgmate-io/*` module cannot be compiled there: its
`run-pr-ci-go-tests` job materializes integration profile `core-only`
(`sync --frozen --profile core-only`) and compiles the private-free subset of
`backend/` only. That is the whole of the "19 packages" gap of ci#1223.

The authoritative verifier for those packages is the **private full-profile Go
suite**, which the public pipeline hands off to in its
`dispatch-private-sandbox-tests` job. It runs from the CI repository on the two
integration gates only - a `chore/consolidate-*` branch and the automatic
`dev` -> `main` promotion PR - and builds the full-profile image itself, so it is
the only job with both the credential and the materialized module set needed to
compile them.

A public core-only pass therefore carries **no verdict** for such a package -
neither green nor red - and a public PR green means "the private-free subset
compiled", not coverage of the whole tree. Do not wait on a feature/bugfix PR for
a verdict it can never produce: the promotion PR is where those packages are
verified, and its re-runs are what refresh that verdict.

`development/scripts/tests/test_authoritative_verifier_doc.sh` keeps this
section honest - it fails if the doc stops naming the private full-profile suite
as the verifier, or if the `run-pr-ci-go-tests` job stops being the core-only job
described here.

The run itself says so too. `run-pr-ci-go-tests` measures the packages it could
not load (`go list -e`: everything flagged `Error`/`Incomplete`) and pipes them
through `development/scripts/pr-ci-go-coverage-note.sh`, which emits a
`::warning` annotation and a `GITHUB_STEP_SUMMARY` block naming the private
full-profile suite as the authoritative verifier and listing every
touched-but-unverified `backend/<pkg>`. An empty list prints nothing - full
coverage needs no note. `development/scripts/tests/test_pr_ci_go_coverage_note.sh`
pins that behaviour and the job wiring, hermetically.

**The rule a new package import has to satisfy.** "Make it compile in PR CI" is
not an achievable requirement for a package that imports a private
`github.com/msgmate-io/*` module, and committing or vendoring private module
contents into this tree is forbidden. So a package that takes such a dependency
must instead:

- keep the core-only PR profile loadable - importing a private module may
  remove *that* package from `run-pr-ci-go-tests`, never break the load of
  unrelated `backend/` packages;
- take its verdict from the private full-profile suite, not from a public PR
  green; and
- show up as touched-but-unverified in `pr-ci-go-coverage-note.sh` output on
  every PR that touches it, so the unverified surface is named in the PR rather
  than silently assumed covered.

Adding a private-module dependency to a **public** package is the case to
avoid: it silently withdraws an already-verified package from PR verification,
which is a regression in coverage even though every gate stays green.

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

### The chat performance definition of done (ci#1275)

The chat streaming/transcript/reload umbrella is only done when all of its
children have landed, and each child ships its own acceptance test. One command
checks that instead of five:

```bash
development/scripts/verify_chat_perf_dod.sh          # human table, exit 1 on a regression
development/scripts/verify_chat_perf_dod.sh --json   # machine-readable verdict
```

It prints one row per DoD item (`a`..`e`) and classifies every child check as:

| Verdict | Meaning | Affects the exit code |
| --- | --- | --- |
| `ok` | the child's acceptance test is present and green | no |
| `PENDING` | the child has not landed yet (no acceptance test in the tree) | no |
| `SKIP` | the toolchain for that leg is absent (e.g. no `go` on `PATH`, or `--no-js`) | no |
| `FAIL` | the child landed but its acceptance test is red | yes, exit 1 |

`PENDING`/`SKIP` keep the umbrella `incomplete`, never `complete`, and never
fail the run - the umbrella is simply not done yet. The legs are ordinary
targeted suites (`go test` per package, `vitest --project unit run <file>`), so
the harness is cheap; the frontend legs use `--passWithNoTests` because vitest
exits non-zero when a filter matches nothing, which would otherwise turn a
pending child into a false `FAIL`. `FORCE_JS=1` runs the frontend legs even when
the UI dependencies look uninstalled (CI), `--no-js` skips them entirely.

The harness is itself gated: `PR Test Merge Requirement` runs
`development/scripts/tests/test_chat_perf_dod_harness.sh`, which is hermetic
(both toolchains are stubbed) and pins the verdict logic - a pending child stays
pending and green, a landed-but-red child fails, and a skipped leg can never
report the umbrella as complete. The harness itself is cheap enough to run by
hand or from a child PR while iterating; it is not wired into PR CI as a
blocking step, because the legs it runs are the child PRs' own suites.

## Clone the repository

The core frontend is tracked in-tree under `frontend/`. Only the public
submodules are checked out with the clone (the Go interfaces, the Python/JS
clients and the build-tools). Private profiles materialize their own checkouts on
demand during profile setup.

```bash
git clone --recurse-submodules https://git.msgmate.io/open-chat/open-chat-go.git
# existing clone:
git submodule update --init --recursive
```

## Integrations

Integrations are declared in [`integrations.yaml`](integrations.yaml). The public
manifest lists the public integrations and the public `core-only` profile.
Additional profiles and private integrations are supplied by the deployment's
private integration source and merged in by the profile setup step.

The manager is the `openchat-integrations` CLI from
[`open-chat-go-build-tools`](https://git.msgmate.io/open-chat/open-chat-go-build-tools),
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
- A development workspace includes **every** private integration, materialized by
  one idempotent step:

  ```bash
  development/scripts/setup_workspace.sh            # integration profile `full`
  ```

  It updates `development/ci` from the private CI repository (shallow, with
  `OPEN_CHAT_FORGEJO_POST_TOKEN` — a missing credential is a hard error, never a
  silent skip), keeps `build_tools.sh setup --profile full-ci`, then runs
  `sync --profile full --frozen` so every integration in the private lock
  (`openchat/integrations.private.lock.json`) is checked out at its pinned commit
  under `clients/integrations/`, and `resolve --profile full` so
  `go build ./...` resolves the whole workspace. It prints one
  `present <name> <sha>` / `missing <name>` / `wrong-sha ...` line per locked
  integration and exits non-zero if any is absent or at another commit. Every
  path it writes is gitignored, so re-running it is a no-op and no tracked file
  changes.

  The ci deployment runs the same step before the agent's first turn through the
  bot's `coder_sandbox_setup_commands` (the native-coder per-chat sandbox) and
  the `open-chat-go-dev` git workspace's `setup_commands`. An agent that finds
  `clients/integrations/` empty must run the script; it must not re-implement a
  private integration in `backend/` (see `AGENTS.md`).
- The generated Go workspace lives at `backend/go.work` (gitignored). All
  modules resolve through it; `backend/go.mod` does not hardcode integrations.
- A private integration module must also resolve **outside** that workspace (its
  own module CI, a `GOWORK=off` compile, the deploy image walk): ship the sibling
  `replace` directives (e.g.
  `replace git.msgmate.io/open-chat/open-chat-go-integration-interface => ../../go_integration_interface`)
  and commit the regenerated `go.sum`. A module that only resolves through
  `backend/go.work` fails standalone with `missing go.sum entry for module
  providing package ...`; integration module CI reports it as a metadata defect
  of the private repository via `development/scripts/integration_module_go_sum_guard.sh`
  (ci#1317).
  A materialized integration can therefore ship a `go.mod` that only resolves
  *because* of the workspace (a private `require` with no sibling `replace` and
  no `go.sum` entry, ci#1317). The workspace build hides it; the first
  standalone `GOWORK=off` build of that module fails with
  `missing go.sum entry for module providing package ...`, which blames the
  consuming checkout instead of the integration repository. `./full_build.sh`
  and `development/scripts/integration_module_ci.sh` run
  [`integration_module_metadata_guard.sh`](development/scripts/integration_module_metadata_guard.sh)
  right after materialization: it appends the missing sibling `replace` to the
  generated checkout (idempotent, gitignored, opt out with
  `OPENCHAT_INTEGRATION_METADATA_REPAIR=0`) and names any module that still
  does not resolve. Fix such a module upstream by adding the `replace` and
  regenerating its `go.sum` `require`.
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
| `core-only` (default) | `mcp`, `rest_api_tool`, `go_client`, `community_coder`, `community_sandboxes`, `community_ssh` | – |
| `community-coder` | public coder + community sandboxes/ssh + base integrations (the private `tui` client is added by the private `default` profile) | – |
| `default` | core integrations plus deployment-provided integrations | profile setup |
| `full` | every integration | profile setup |
| `full-ci` | every integration plus private CI tooling | profile setup |
| `full-android` | full profile plus the mobile client | profile setup |

### The community coding stack

`core-only` (and `community-coder`) ship the public coding stack:

- `community_coder` — the coder agent (turn hooks and policy).
- `community_sandboxes` — a minimal Docker sandbox: one image, one `coding`
  template, owner-scoped lifecycle, and the `coder_bash` / `coder_read` /
  `coder_write` / `coder_edit` / `coder_list` / `coder_glob` / `coder_grep` tool
  surface a public build otherwise lacks.
- `community_ssh` — owner-scoped keys/servers, command execution, an interactive
  shell websocket, and the reverse relay (`open-chat community-ssh relay
  --folder <path>`) that exposes a local folder without an inbound port. It is
  also the SSH transport the sandbox integration delegates to.

They are the public counterparts of the private `msgmate_coder` / `msgmate_sandboxes`
/ `ssh` integrations and are mutually exclusive with them: the private profiles
exclude the community ids with `!community_coder`, `!community_sandboxes` and
`!community_ssh`, and
[`backend/integrations/profile_exclusion_test.go`](backend/integrations/profile_exclusion_test.go)
fails when a profile selects both halves of a pair. The sandbox image is built
from the integration repository:
`docker build -t community-coding-sandbox ./sandboxes/coding`.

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

### Serving a landing page at the site root

The site root (`/`) is the app entry. A deployment can instead serve the
**active product landing page** there, and it is server-rendered: anonymous
`GET /` gets the active landing variant's prerendered markup in the response
body, with the URL staying `/` (no 30x, no client-side `navigate()`).

The seam is deliberately generic - core names the setting and the *route
contract*, never the integration:

- `OCI_PRODUCT_LANDING_PAGES_SERVE_AT_ROOT` (default **false**) is the toggle.
  It is declared by the private `product_landing_pages` integration as a
  `RuntimeEnvVar` (alias `integrations.product_landing_pages.serve_at_root`).
- An integration opts into supplying the document by contributing the public
  `ServerExtension` route `GET /public/landing-root`, which returns the active
  variant's prerendered `text/html`. When the toggle is on and
  `backend/server` resolves the request as anonymous (the same session rule
  `FrontendAuthMiddleware` uses to mark a visitor anonymous), `/` dispatches to
  that route in place. A signed-in visitor, a build without the route, or a
  request whose session cannot be resolved keeps the app entry.
- `/home` renders the same app-entry component as `/`, so every landing page
  can link an app entry even when `/` is the landing. `/home` is in
  `server.PublicRoutes`.

The document for `/` is prerendered at build time (one literal Vike page per
landing variant, e.g. `frontend/pages/landing/modern/overview`) and exported
into the integration's embedded assets; the *selection* is what happens per
request. A pre-rendered document rather than a Node SSR server is deliberate:
production serves the built frontend from the Go binary, so there is no Node
process to render per request.

### Hot reload

- Re-run `openchat-integrations frontend --profile <profile>` whenever a page
  set is added or renamed, then restart the Vite dev server.
- The in-repo frontend scripts set `VIKE_CRAWL='{"git":false}'`, so gitignored
  page-set symlinks are discovered on every host.
- Inside the dev Compose stack this happens automatically at container start.
- `frontend/integrations/extensions.gen.ts` is generated (gitignored).
  `frontend/scripts/ensure-extensions-gen.mjs` creates an empty placeholder
  before install/dev/build.

## Portable Linux .AppImage packaging

Every release ships a portable `.AppImage` next to the `.deb`/`.rpm` and the
tarballs (see the "Linux (portable AppImage)" section of the install docs):

```
open-chat-<version>-x86_64.AppImage    # amd64
open-chat-<version>-aarch64.AppImage   # arm64
```

The build itself is *not* in this repository. `packaging/` lives in the private
CI repository (`msgmate-io/open-chat-go-ci`) and is materialised at
`development/ci/packaging/` by the `full-ci` profile
(`./.forgejo/actions/profile-setup` driven by `profile_setup.yaml`). Since
ci#1118 nothing may reference the retired `development/packaging/...`
location; `development/scripts/tests/test_appimage_packaging.sh` guards that
invariant in PR CI.

Packaging is run by `.forgejo/workflows/build.yaml` (`package-appimage`) in two
places:

- the public core release (`Build and Release`, `workflow_dispatch`), which
  builds the `core-only` profile binary with `CGO_ENABLED=0` and packages both
  `amd64` and `arm64`, attaching both `.AppImage` files to the Forgejo core
  release through the Forgejo release API step;
- the private full release (`.forgejo/workflows/build-full-release.yaml`), whose
  assets keep the `-full` naming.

Concretely, the `package-appimage` job:

1. checks out the repository and materialises the private profile tree,
2. downloads the `open-chat-<version>-linux-<goarch>` build artifact, derives
   `<version>` from that filename,
3. runs `development/ci/packaging/appimage/build-appimage.sh` with
   `ARCH`, `VERSION`, `BIN` and `OUT_DIR=appimage-out`, failing fast (with a
   readable error and a `development/ci` listing) when the profile did not
   materialise the script,
4. asserts that `open-chat-*-<x86_64|aarch64>.AppImage` was actually produced
   before uploading the `open-chat-appimage-<goarch>` artifact,
5. on `amd64` only, runs the no-FUSE smoke test below.

The `AppRun` wrapper inside the AppImage resolves portable XDG directories
(`OPEN_CHAT_DATA_DIR` / `OPEN_CHAT_CONFIG_DIR` override the defaults below
`$XDG_DATA_HOME` / `$XDG_CONFIG_HOME`), generates the first-run credentials
(`$XDG_CONFIG_HOME/open-chat/root-credentials`) and SQLite database, honours
`OPEN_CHAT_OPEN_BROWSER` (never opening a browser on a headless host), and takes
the already-running single-instance path instead of starting a second server on
the same port.

### Smoke test

Runner images have no FUSE, so the workflow exercises the documented
`--appimage-extract-and-run` fallback: it launches the freshly built
`amd64` AppImage with a scratch `HOME`/`XDG_*` tree, polls
`http://127.0.0.1:1984/` for up to 90 seconds waiting for HTTP 200, and then
asserts that the first-run credentials file and the SQLite database exist under
the XDG dirs. The same command works on a clean host:

```bash
mkdir -p /tmp/appimage-smoke && HOME=/tmp/appimage-smoke \
  ./open-chat-<version>-x86_64.AppImage --appimage-extract-and-run
curl -fsS -o /dev/null -w '%{http_code}\n' http://127.0.0.1:1984/
```

### External downloads and reproducibility

`build-appimage.sh` is not fully hermetic: it fetches two helpers from GitHub
releases because AppImage tooling is not in the distribution packages:

| Download | Source | Handling |
| --- | --- | --- |
| `appimagetool-<arch>.AppImage` | `github.com/AppImage/appimagetool` releases | version pinned by `APPIMAGETOOL_VERSION`, cached in `CACHE_DIR`, no checksum |
| `runtime-<arch>` (type 2 runtime) | `github.com/AppImage/type2-runtime` releases | version pinned by `RUNTIME_VERSION`, cached in `CACHE_DIR`, no checksum |

Both are version-pinned (not tip-following), which is what keeps repeat builds
bit-identical apart from the bundled binary. They are still an external
dependency of the release path, so a mirror under `git.msgmate.io` plus SHA-256
verification is the recommended follow-up if GitHub becomes a supply-chain or
availability risk; until then the pins are the reproducibility contract and the
`Pin Freshness Gate` is not expected to track them (they are not listed in
`pin-policy.yaml`).

## Native clients: Google login posts to the loopback origin

The desktop (Wails) and Android clients serve the frontend from a loopback origin
(`http://127.0.0.1:1984`) and proxy `/api` to the configured server. Google login
uses GSI redirect mode, so the browser POSTs the credential to `login_uri`.

The account-management integration advertises `google_signup_redirect_url` from
the *server's* point of view (`https://ci.msgmate.io/...`), and posting there
mints the session cookie on the upstream origin. The flow looks successful (the
window lands on the upstream chat), but the app's own origin never receives the
cookie, so the next app start is logged out again. `frontend/lib/googleLoginURI.ts`
therefore rewrites `login_uri` to the page's own origin when the page is served
from a loopback address; the local proxy forwards the POST, the integration
mints a normal session, and the proxy rewrites `Set-Cookie: session_id` into the
namespaced cookie the app reads. A Google login then persists exactly like a
password login (`node --test frontend/lib/googleLoginURI.node.mts`).

Google validates `login_uri` against the OAuth client's **Authorized redirect
URIs**, so the loopback callback has to be registered once per client:

* Authorized JavaScript origins: `http://127.0.0.1:1984`
* Authorized redirect URIs:
  `http://127.0.0.1:1984/api/v1/integrations/account_management/google/signup/callback`

Without that entry Google answers "The given login_uri is not allowed for the
given client ID" and the button completes nothing; the web login is unaffected
because its origin keeps the server-advertised URL.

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

## Landing recordings: reproducible runs, manifest diff, freshness gate (ci#1661)

The landing grid is fed by CI recordings of the Forgejo suite and the multi-app
training scenarios. Those runs are driven from the private
`msgmate-io/open-chat-go-ci` workflow against the currently pinned public/private
trees; the reviewable half of that job lives here in the public tree so it can
be unit-tested and reviewed with the code.

`development/scripts/landing_manifest.py` provides both halves as pure stdlib
(the private workflow only has to call them):

```bash
# 1. manifest diff for the run summary / optional PR comment
#    -> added | replaced | unchanged | removed, per scenario/theme/actor/clip,
#       with run id, duration, dimensions, QA status
python3 development/scripts/landing_manifest.py diff \
  --committed landing/manifest.json --current "$RUN_DIR/landing/manifest.json" \
  --run-id "$RUN_ID" --markdown "$RUN_DIR/manifest-diff.md" \
  --json "$RUN_DIR/manifest-diff.json" --strict

# 2. freshness / consistency gate: every advertised clip must exist in the
#    branch with a matching sha256 and provenance, and every recordable scenario
#    must have current clips in both themes or an explicit exemption.
python3 development/scripts/landing_manifest.py check \
  --manifest landing/manifest.json --worktree . \
  --suite sim/cases/landing-suite.json \
  --exemptions landing/manifest-exemptions.json \
  --markdown "$RUN_DIR/manifest-check.md"
```

Contract in one paragraph: a clip slot is identified by scenario, theme, actor,
kind and path, so a deterministic re-record of an unchanged scenario reports
`unchanged` and produces no churn; changed bytes are `replaced`, new slots
`added`, vanished slots `removed` (`--strict` fails the run on removals unless
the slot was intentionally retired). `check` exits non-zero on a missing clip, a
sha256 mismatch, a clip without provenance (`no_provenance`), a recordable
scenario with no current clip (`stale`) or a scenario missing one of the two
themes (`theme_gap`); exemptions are a scenario→reason JSON mapping and are
echoed in the report so an intentionally skipped recording stays visible.

The recording run itself is dispatched from the private workflow with a
tag/scenario filter (`tag`, `scenario`, `profile`) and always records both
themes plus the side-by-side composite assets; the run summary carries the
markdown produced by the two commands above. `development/scripts/tests/test_landing_manifest.py`
pins the behavior hermetically (no token, no network, no sandbox) and runs in
`integration-module-ci`.

### Deterministic record plan (record-run matrix)

`development/scripts/landing_record_plan.py` turns a landing scenario suite plus
a tag/scenario filter into the exact recording matrix a record run must produce,
so a re-run cannot invent new paths or ordering:

```bash
# whole landing profile: both themes + side-by-side assets, one record run
python3 development/scripts/landing_record_plan.py plan \
    --suite landing/suite.yaml --profile landing \
    --out build/record-plan.json --matrix-out build/record-matrix.json

# narrow a record run to a tag or a single scenario (both themes still emitted)
python3 development/scripts/landing_record_plan.py plan \
    --suite landing/suite.yaml --tags forgejo --out build/record-plan.json
python3 development/scripts/landing_record_plan.py plan \
    --suite landing/suite.yaml --scenario multi-app-training --out build/record-plan.json
```

Plan guarantees: scenario order, theme order (`dark`, `light`), clip paths
(`<profile>/<scenario>/<theme>.mp4`) and side-by-side paths
(`<profile>/<scenario>/<theme>.sbs.mp4`) are derived from the plan only, never
from input or filesystem ordering. The `--matrix-out` document is the CI matrix
the recorder shards on (`scenario`, `theme`, `clip`, `side_by_side`), so an
unchanged scenario reproduces the same clip path and sha256 and the publish step
reports it as `unchanged` instead of churning the grid. The recorder pairs it
with the diff/consistency commands above; an empty filter exits non-zero unless
`--allow-empty` is passed, so a typo cannot silently publish zero clips.


### Driving a record run (workflow entrypoint)

`.forgejo/workflows/landing-record-manifest.yaml` is the single, documented
entrypoint for the plan + publish half of a landing record run. It is
`workflow_dispatch`-able (audit or ad-hoc run) and `workflow_call`-able from the
private recorder workflow.

```yaml
jobs:
  landing-publish:
    uses: open-chat/open-chat-go/.forgejo/workflows/landing-record-manifest.yaml@dev
    with:
      suite: landing/suite.yaml          # recorder suite (Forgejo + multi-app training)
      tags: forgejo,multi-actor          # narrow the run; empty = all recordable
      scenario: ''                       # or narrow to explicit scenario id(s)
      profile: landing
      themes: dark,light                 # both themes are the default, never reduced
      run_id: ${{ github.run_id }}       # stamped into clip provenance
      clip_manifest: build/landing-manifest.json
      committed_manifest: development/reports/landing-grid-manifest-ci-1656.json
      pr_number: ''                      # set to publish the diff as a PR comment
```

Everything the job publishes goes through
`development/scripts/landing_record_publish.py publish`, which chains
`landing_record_plan.py` (deterministic matrix: scenario x theme x side-by-side)
and `landing_manifest.py` (`diff` + `check`) and renders one markdown summary into
`$GITHUB_STEP_SUMMARY` (and, when `pr_number` is set, as a PR comment).

Exit/verdict mapping: `ok` (gate passed), `stale` (a published clip is missing,
its sha256 mismatches, provenance is stale, or a recordable scenario has no
current clip and no exemption), `plan-only` (no clips produced in this
invocation), `plan-failed`.

Re-running an unchanged scenario must not churn: the plan is deterministic for a
given suite+run id and the diff reports `unchanged` per clip, so unrelated
re-recordings are visible in the summary instead of silently replacing assets.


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

## Deploy process: one human gate

The deploy chain has exactly **one** human approval gate: merging the
`production <- main` pull request. Everything else deploys automatically once
its own gate passes, and no deploy approval tickets are created any more.

| Hop | Gate | Deploy |
| --- | --- | --- |
| PR preview | the PR's own suite gate (`deploy` label, preview variants) | automatic |
| `dev` -> `main` (`[Dev promotion]`) | full suite: `test` (Go shards + core-only image smoke test), `e2e`, private full-profile (published report/TSV), `sandbox-test` | automatic after the PR merges to `main` (the `push: main` arm) |
| `main` -> `production` (`[Production deploy]`) | **human approval required** - the PR merge itself is the approval record | automatic after a human merges the PR |

Rules that follow from that:

- `deploy-trigger.yaml` dispatches `test-api-deploy.yaml` for every target and
  reports the result in the run summary. It has no approval issue, no
  `APPROVER` input and no issue lifecycle; a failed deploy is a red run, not an
  open ticket. `docs`/issue intake still deny a historical
  `[Deploy approval]` title as a belt-and-braces measure.
- The production promotion PR carries the `human approval required` label and a
  comment stating the requirement. Automation never merges it and never enables
  auto-merge on it; merge it by hand only after `PR Test Merge Requirement` and
  `Full Suite Gate` are green. Those gates fail closed when any full-suite check
  is missing or failed, including the private full-profile verdict read from the
  report the private suite publishes to `ci/sandbox-results`.
- A red ci/staging/preview deploy is triaged from the workflow run (the trigger
  posts the per-target verdict to `GITHUB_STEP_SUMMARY`), not from an issue.
  `TARGET_REF` may be a branch name or a commit SHA; `ci`/`staging` are bound to
  their tracked branch (ci#890). A live `ci.msgmate.io/api/version` one patch
  above `origin/main`'s `VERSION` is the expected release bump, not drift.

## Prompt-cache efficiency gate (ci#1365)

Prompt caching only pays off while the *prefix* of the rendered request stays
identical: model id, tool schema list (in order) and system prompt. A silent
regression there - a timestamp interpolated into the system prompt, tools
emitted from a map, a reworded system prompt - keeps every functional test green
while every request pays full prompt price.

The private sandbox test `msgmate_coder_prompt_cache` runs one small coder task
twice against the same workspace/chat context and asserts
`cached_tokens / prompt_tokens` on the **second** run. Its logic lives in
`development/scripts/prompt_cache_gate.sh` and is unit tested in
`development/scripts/tests/test_prompt_cache_gate.sh` (runs in the public
script-test step, no provider calls):

    bash development/scripts/tests/test_prompt_cache_gate.sh

The threshold is a repository variable so it can be tightened as the
prefix-optimisation work (umbrella ci#1357) lands:

| variable | default | notes |
| --- | --- | --- |
| `PROMPT_CACHE_MIN_HIT_RATIO` | `0.30` | decimal ratio in `[0,1]`; an invalid value warns and falls back to the default so a typo cannot silently disable the gate |

Every run publishes the observed ratio as a one-line JSON report
(`prompt_cache_verdict_json`) next to the pass/fail verdict, including the
truncated diff of the two rendered request prefixes when they differ - which is
the failure message a cache regression gets.

## Coder token-efficiency report and gate (umbrella ci#1357)

`backend/coderperf` composes the measuring leaves into one report per coder chat
and evaluates the umbrella baseline/target table, so a regression in *any*
tracked metric fails a single gate instead of being noticed anecdotally:

| metric | report field | target |
| --- | --- | --- |
| prompt tokens per completed task | `baseline.prompt_tokens_per_task` | `targets.prompt_tokens_reduction` (−40%) |
| `cached_tokens / prompt_tokens` | `baseline.cache_hit_ratio` | `targets.cache_hit_ratio_floor` (≥ 0.60) |
| `coder_read` calls per task | `baseline.coder_read_calls_per_task` | `targets.coder_read_reduction` (−50%) |
| tool-call context bytes per turn | `baseline.tool_context_bytes_per_turn` | `targets.tool_context_bytes_reduction` (−60%) |

The input format is the per-chat JSON the sandbox matrix writes
(`completed_tasks`, `turns[]` with `prompt_tokens` / `cached_tokens` /
`completion_tokens` / `reasoning_tokens` / `tool_call_tokens` /
`coder_read_calls` / `tool_context_bytes`, plus `baseline` and `targets`). A
metric whose baseline is zero is skipped, so a partially filled baseline never
produces a bogus verdict:

    go run ./backend/cmd/coderefficiencycheck -report coder-efficiency.json

Exit codes: `0` all targets met, `1` a metric regressed, `2` the report could
not be read. Add `-strict` to also fail when the report carries no comparable
metric at all (useful in CI, where a mis-wired report must not pass silently).
This complements, and does not replace, the per-task prompt-cache gate above:
the shell gate proves the *prefix* is stable within one sandbox test, the
`coderperf` gate checks the aggregate hit ratio and volume metrics across a
whole coder chat.

## Plan lane model routing (ci#1666)

The development loop runs the coder bots in lanes, and the lanes do not need the
same model:

| lane | bot | model |
| --- | --- | --- |
| plan | `msgmate-coder-plan-bot` | `deepseek/deepseek-v4-flash-0731` (fast) |
| implement | `msgmate-coder-repl-bot` | implementation model |
| review / consolidate | `msgmate-coder-review-bot`, development lead | implementation model |

Planning is a bounded read/analysis/summarize task - it reads the ticket, the
relevant files and this playbook and emits a plan - so it is routed to the
smaller/faster model. That cuts plan-lane token usage and speeds up dispatch
without touching the lanes that write code.

The routing is a **deployment config delta**, not a code change. It lives in the
CI tracker repository `msgmate-io/open-chat-go-ci` as
`config-deltas/plan-bot-fast-model.yaml` and is published to the live
`msgmate-io-ci` deployment by the `publish-open-chat-config` workflow with
`CONFIG_DELTA_PATH` set to that file: the workflow fetches the deployment's live
config, merges the committed delta onto it with
`scripts/apply-open-chat-config-delta.py`, and pushes the result, so the private
config never leaves the cluster. The same delta can be applied by hand with the
server config CLI (`open-chat-server config set <path> <value>`, see
`backend/cmd/config.go`).

The delta sets, only for `msgmate-coder-plan-bot`:

```yaml
set:
  - path: bootstrap.bots[bot.name=msgmate-coder-plan-bot].default_shared_config.model
    value: deepseek/deepseek-v4-flash-0731
  - path: bootstrap.bots[bot.name=msgmate-coder-plan-bot].default_shared_config.tool_call_max_total
    value: 100
  - path: bootstrap.bots[bot.name=msgmate-coder-plan-bot].default_shared_config.tool_call_max_failed
    value: 10
```

A bounded execution allowance keeps a planning run from fanning out indefinitely.
`msgmate-coder-repl-bot`, `msgmate-coder-review-bot` and the development lead
are deliberately **not** in the delta and stay on the implementation model.

Keeping the delta committed in `config-deltas/` means a restart or redeploy
re-applies it instead of silently falling back to the shared default model.

Verification: after applying the delta, run one smoke plan on a single ticket
and confirm the plan interaction still performs tool calls and surfaces
confirmations - the fast model must keep the tool-calling contract intact - then
record before/after wall-clock latency and token usage (prompt/completion) for
the plan interaction from the interaction record.

Rollback: drop the plan-bot `model` override from the delta (or set it back to
the implementation model) and re-apply the config, or revert the delta commit in
`msgmate-io/open-chat-go-ci` and redeploy. The plan lane then falls back to the
shared default model; no code change or migration is involved, so rollback is a
single config apply.

## Plan lane budget, fast lane and escalation (ci#1665)

The plan lane is not a second implementation lane: it is a bounded
read/analyse/summarise turn whose only deliverable is one plan comment on the
ticket. `backend/planlane` holds that contract as plain, unit-tested data
(`DefaultPlanBudget`, `PlanPromptGuidance`, `FastLaneSettings`, `Evaluate`,
`MetricsFor`); the dispatcher, the coder runtime and reporting consume it
instead of each re-deriving the rules.

**Budget.** A planning interaction runs with a much smaller allowance than an
implementation interaction:

| knob | plan lane | implementation lane |
| --- | --- | --- |
| total execution allowance | `100` | per-chat default (`500`) |
| failed-call allowance | `10` | per-chat default |
| wall clock | `900s` | unbounded per turn |

Plan mode already rejects mutating calls, so every rejected `coder_bash` is a
*paid* no-op: the failed-call allowance is what stops a plan turn from looping
on `This chat is in plan mode` 400s.

**Prompt guidance.** `planlane.PlanPromptGuidance` is appended to the plan bot
instructions and states the contract in four rules: explore read-only, batch the
reads and stop early, post exactly one plan comment (what changes / which files /
the verification command / risks) and stop, and say in one line when the ticket
is small enough to implement directly.

**Fast lane.** A ticket skips the plan lane when any of `direct_implement_labels`
(`direct-implement`, `ready-for-implement`, `ready-for-agent`, `lane:implement`,
`plan-skip`, matching `direct_implement_labels` of the code-factory settings and
the CI planner) is present, or when the ticket carries a diff hint at or below
`2` files / `40` lines. Those tickets are dispatched straight to the implementer,
which removes one workspace setup and one tool-context load per ticket.

**Escalation.** When a plan interaction has not posted a plan, the loop
escalates the ticket to the implement lane (or flags it for a human) instead of
planning again as soon as one of these holds: the failed-call allowance reached
(`failed_tool_budget_exhausted`), the total execution allowance reached
(`tool_budget_exhausted`), `escalate_after_calls` (`60`) reached without a plan,
or the wall-clock budget spent. A posted plan always wins, so a long but
productive planning turn is never penalised.

**Metrics.** Each plan interaction records lane, model, tool calls, failed tool
calls, duration, whether planning was skipped (and why) and whether it was
escalated (and why) — `planlane.Metrics`. The acceptance signal for this ticket
is the plan-lane `tool_calls` and `duration_seconds` medians dropping against
the implementation lane while the PR quality gate stays green, not a lower
absolute count of plan comments.

**Deployment.** The numbers above are applied as a config delta in
`msgmate-io/open-chat-go-ci` (`config-deltas/plan-bot-fast-model.yaml`) together
with the plan-only model routing described in the previous section, so the budget
and the model move together and roll back together.

## .AppImage packaging (ci#1621)

The portable Linux `.AppImage` is built by `packaging/appimage/build-appimage.sh`,
which lives in the **private** `msgmate-io/open-chat-go-ci` repository and is
materialised into `development/ci/` by the `full-ci` profile
(`profile_setup.yaml` + `.forgejo/actions/profile-setup`). Both workflows call the
post-migration path `development/ci/packaging/appimage/build-appimage.sh`; the old
`development/packaging/appimage/...` path must never come back.

* Public core release: `.forgejo/workflows/build.yaml`, job `package-appimage`
  (matrix `amd64`/`arm64`), assets `open-chat-<version>-x86_64.AppImage` and
  `open-chat-<version>-aarch64.AppImage`, built from the static `CGO_ENABLED=0`
  binary produced by the `build` job.
* Private full release: `.forgejo/workflows/build-full-release.yaml` keeps the
  `-full` asset naming.

The `package-appimage` job fails fast when the packaging tree is missing, asserts
the expected asset name, and runs two amd64 verifications without FUSE
(`--appimage-extract-and-run`): an HTTP 200 check on `127.0.0.1:1984` with first-run
credentials/SQLite assertions, plus a check that `OPEN_CHAT_DATA_DIR`,
`OPEN_CHAT_CONFIG_DIR`, `OPEN_CHAT_OPEN_BROWSER` are honoured and that a second
launch takes the already-running single-instance path.

### External downloads (pinning / mirroring)

`build-appimage.sh` still downloads two tools at build time:

| tool | source | pinned |
| --- | --- | --- |
| `appimagetool` | GitHub release `AppImage/appimagetool` | yes, via `APPIMAGETOOL_VERSION` in the script |
| `type2-runtime` | GitHub release `AppImage/type2-runtime` | yes, via `RUNTIME_VERSION` in the script |

Both are fetch-once into `${XDG_CACHE_HOME:-$HOME/.cache}/open-chat-appimage` and
verified by the AppImage magic bytes, but they are **not** checksum-verified and
they are **not** mirrored inside `git.msgmate.io`. A GitHub outage or a rewritten
upstream release therefore breaks release builds. Recommended follow-up (private
CI repo, folded into ci#1621 rather than a separate ticket): mirror both artefacts
on the Forgejo instance (or a MinIO bucket), verify sha256 against the pinned
digests, and add `APPIMAGETOOL_URL` / `APPIMAGE_RUNTIME_URL` overrides so CI can
point at the mirror.

### Verifying a published AppImage

```bash
curl -fLO "https://git.msgmate.io/open-chat/open-chat-go/releases/download/<tag>/open-chat-<version>-x86_64.AppImage"
chmod +x open-chat-<version>-x86_64.AppImage
./open-chat-<version>-x86_64.AppImage --appimage-extract-and-run server
# expect: HTTP 200 on http://127.0.0.1:1984 and first-run credentials under
# ${XDG_CONFIG_HOME:-~/.config}/open-chat/
```
