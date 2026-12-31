# Getting started as a developer or agent

This directory holds the core repository's developer tooling. The integration
abstraction and integration-development guide live in the
[`open-chat-go-integration-interface`](https://git.msgmate.io/open-chat/open-chat-go-integration-interface)
repository (`DEVELOPMENT.md`); platform docs live in
[`open-chat-go-docs-integration`](https://git.msgmate.io/open-chat/open-chat-go-docs-integration).

## Agent / new-contributor quick start

```bash
# 1. Install the build-tools (integration manager + dev helpers).
python3 -m venv .venv
.venv/bin/pip install ./development/build-tools
export PATH="$PWD/.venv/bin:$PATH"

# 2. Materialize the integrations for your profile and generate the Go
#    workspace + frontend links + context files (AGENTS.md, CLAUDE.md,
#    DEVELOPMENT.md).
openchat-integrations prepare --profile core-only

# 3. Full workspace (all private integrations; needs a Forgejo token)
development/scripts/setup_workspace.sh

# 4. Rebuild cross-context files after editing an integration DESCRIPTION
open-chat cross-context init --root .
```

The generated `DEVELOPMENT.md`, `AGENTS.md` and `CLAUDE.md` combine this guide
with every compiled integration's `DEVELOPMENT.md` (registered through
`ExtendDefaultConfig` in the integration's `Definition`).

Useful CLI commands from `openchat-integrations`:

```bash
openchat-integrations list --profile core-only
openchat-integrations prepare --profile core-only   # sync + resolve + frontend + context
openchat-integrations cross-context --profile core-only
openchat-integrations build-static-frontend         # frontend + routes + integration export
openchat-integrations bump-backend-version          # backend VERSION bump (or OPEN_CHAT_VERSION)
openchat-integrations fix-dev-permissions           # repair root-owned generated files
openchat-integrations commit-and-push-subrepos      # commit/push subrepos + integrations + pins
openchat-integrations refresh-docs-snapshots        # docs snapshot refresh
openchat-integrations update-go-client              # regenerate Go client REST base
openchat-integrations update-python-client          # regenerate Python client REST base
openchat-integrations update-python-client-docs     # regenerate Python docs function reference
```

## Docker development

```bash
docker compose build
docker compose up                     # http://localhost:1984 (frontend :3000)
INTEGRATION_PROFILE=full docker compose up
```

The `integration-sync` service runs `prepare` before backend/frontend start.
PostgreSQL is available with
`docker compose -f docker-compose.yaml -f docker-compose.postgres.yaml --profile postgres up`.

## Builds and tests

```bash
cd backend && go build ./... && go test ./...
cd frontend && npm install && npm run build
bash backend/full_build.sh            # full backend+frontend build
```

## Repository map

| Path | Contents |
| --- | --- |
| `backend/` | Go server, worker, API handlers, integration host and generated wiring. |
| `frontend/` | Core React/Vike app, shared `@open-chat-go/ui`, generic integration overview. |
| `clients/integrations/` | Integration checkouts (gitignored, fetched by the manager). |
| `clients/go_integration_interface/` | Public integration SDK (`Definition`, versioned `Host`). |
| `integrations.yaml` / `profile_setup.yaml` | Public integration manifest and per-profile extra repos. |
| `development/build-tools/` | `openchat-integrations` manager + bundled dev scripts. |
| `open-chat.yaml` | Development base config (configures `bootstrap.cross_context`). |

## Documentation MCP server

Platform docs and integration context are served by the `docs` integration.
Coding agents can attach its authorized MCP endpoint
(`POST /api/v1/integrations/docs/mcp`, session or bearer token) to search docs,
read pages with dynamic code references, and inspect integration README/API
context. Use it before guessing about Open-Chat behaviour or configuration.

## Moderation policy: no temporary guard tests in the public repo

Maintainer moderation policy (ci#1945): the public repository must stay free of
throwaway CI scaffolding. Agents and humans must NOT commit temporary
"guard" tests, CI assertions, workflow probes or private-workflow checks that
only exist to police the private CI repository or its workflows.

- Do not add temporary CI/private-workflow guard tests to this public repo.
- Do not encode private CI repository state (workflow files, runbooks, secrets
  wiring, issue/PR gates) into public tests, fixtures or assertions.
- Guarding private CI behaviour belongs in the private CI repository
  (`msgmate-io/open-chat-go-ci`), where that behaviour lives.
- Tests committed here must protect public product behaviour and stay
  meaningful; if a check is only needed for a one-off investigation, run it
  locally and leave it out of the tree.

This rule travels with every factory briefing and dispatch prompt, so agents
working from a ticket do not need to invent a guard test to prove a private CI
fix landed.
