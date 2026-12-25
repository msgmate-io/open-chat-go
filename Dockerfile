# syntax=docker/dockerfile:1

ARG GOLANG_VERSION=1.26
ARG ALPINE_VERSION=3.20
ARG NODE_VERSION=22
ARG FRONTEND_STAGE=frontend

# Empty default for the Go build-cache bind context. CI overrides this named
# context (`--build-context gobuildcache=<restored actions/cache dir>`) so the
# persisted compiler cache is injected from the host instead of relying on the
# (non-exported) BuildKit cache mount. Local builds keep the empty stage.
FROM scratch AS gobuildcache

FROM node:${NODE_VERSION}-alpine AS frontend
ARG INTEGRATION_PROFILE=core-only
# The build context already contains the prepared integration checkouts and the
# private manifest fragment; never fetch profile repos inside the image.
ENV OPENCHAT_NO_SETUP=1
# ci#1207: alpine python3/py3-pip do NOT bundle setuptools or PyYAML, so a plain
# `pip install <local dir>` makes pip spin up an isolated build env and download
# `setuptools>=68` and `PyYAML>=6.0` from files.pythonhosted.org. The CI runner's
# egress to PyPI times out (ReadTimeoutError, 15s, Max retries exceeded) and the
# whole build dies before any code is compiled. Install the build/runtime
# requirements from apk and install the local package with `--no-build-isolation
# --no-deps` so the step needs no network at all.
RUN apk add --no-cache python3 py3-pip py3-setuptools py3-yaml git
WORKDIR /workspace
COPY integrations.yaml integrations.lock.json /workspace/
COPY development/ /workspace/development/
COPY clients/integrations /workspace/clients/integrations
RUN --mount=type=cache,target=/root/.cache/pip \
    pip install --break-system-packages --no-build-isolation --no-deps \
        /workspace/development/build-tools
COPY frontend/ /workspace/frontend/
WORKDIR /workspace/frontend
# Link integration-owned pages (kept in the integration repositories) before
# building so Vike prerenders them. Only integrations that are present get
# linked, keeping per-integration React code private.
RUN openchat-integrations frontend --profile "${INTEGRATION_PROFILE}"
RUN --mount=type=cache,target=/root/.npm npm install
RUN npm run build
RUN ./generate_golang_routes.sh

FROM docker.io/library/alpine:${ALPINE_VERSION} AS frontend_empty
WORKDIR /workspace/frontend
RUN mkdir -p /workspace/frontend/dist/client \
    && printf '{}\n' > /workspace/frontend/routes.json

FROM ${FRONTEND_STAGE} AS frontend_selected

# Module-manifest-only view of the integration checkouts (ci#513).
#
# The integration sources are staged here and reduced to their go.mod/go.sum
# files; `basebuilder` copies only this before generating the workspace and
# running `go mod download`. That keeps the module-graph download layer (and
# the /gomodcache layer it stashes, which `cache-to mode=max` re-exports into
# the registry build cache) keyed on manifest changes instead of on every
# integration source change. Measured before the change: the download step ran
# in ~35s on every PR, and the registry cache export of the invalidated
# module-cache layer accounted for ~110s of the build's "preparing build cache
# for export" tail.
FROM docker.io/library/alpine:${ALPINE_VERSION} AS manifests
COPY clients/ /clients/
RUN find /clients -type f ! -name go.mod ! -name go.sum -delete

FROM docker.io/library/golang:${GOLANG_VERSION}-alpine AS basebuilder

ARG INTEGRATION_PROFILE=core-only

ENV GOTOOLCHAIN=auto
# Integration sources and the manifest fragment are copied from the already
# prepared build context; do not re-fetch profile repos here.
ENV OPENCHAT_NO_SETUP=1

WORKDIR /backend

# ci#1207: py3-setuptools is required so the build-tools install can run with
# `--no-build-isolation`; without it pip fetches setuptools from PyPI and the
# runner's egress times out (same failure as the frontend stage above).
RUN apk add --no-cache gcc musl-dev bash libc6-compat python3 py3-pip py3-setuptools py3-yaml git
# Warm the Go standard-library build cache once and stash it at /gocache. This
# layer depends only on the Go toolchain, NOT on the application source, so it
# survives every source/integration change and is reused from the layer cache
# (gha/registry). The builder stage seeds its build-cache mount from /gocache
# before compiling, which removes the (large) std re-compile from every build.
RUN --mount=type=cache,target=/root/.cache/go-build \
    go build std && mkdir -p /gocache && cp -a /root/.cache/go-build/. /gocache/
# Install the swagger code generator once into a source-independent layer. It
# depends only on the toolchain (not the checkout), so the builder stage can
# seed /backend/.tools from /swagcache and skip the ~19s `go install @latest`
# that used to sit on every build's critical path.
RUN CGO_ENABLED=0 GOBIN=/swagcache/bin go install github.com/swaggo/swag/v2/cmd/swag@latest
# Integration manifest + build tooling. The manifest lives at the image root
# (repo root) so the manager resolves the same relative paths as on the host:
# /clients/integrations/<name> and /backend/go.work.
# Copy the tooling before the (frequently changing) source so the apk + pip
# layers stay cached across builds.
COPY integrations.yaml /integrations.yaml
COPY integrations.lock.json /integrations.lock.json
COPY development/ /development/
RUN --mount=type=cache,target=/root/.cache/pip \
    pip install --break-system-packages --no-build-isolation --no-deps \
        /development/build-tools
COPY --from=manifests /clients /clients
COPY backend/go.mod backend/go.sum ./
# Generate the workspace for this profile and download the entire module graph
# as a *normal* layer stashed at /gomodcache. Unlike a `type=cache` mount this
# layer is exported by the registry cache (mode=max), so the `go mod download`
# is paid once per module-graph change instead of every run.
#
# Only module manifests are present at this point (the `manifests` stage
# stripped everything else), so this layer -- and the /gomodcache layer it
# stashes, which mode=max re-exports to the git.msgmate.io registry -- is keyed
# on go.mod/go.sum
# content alone and now survives every ordinary source-only change. Previously
# a full `COPY clients/` sat in front of it, so any integration source edit
# invalidated the download, the (large) module-cache layer and its registry
# export on every PR.
RUN openchat-integrations resolve --profile "${INTEGRATION_PROFILE}" \
    && GOWORK=/backend/go.work GOMODCACHE=/gomodcache go mod download
# The full integration sources and the backend source are copied only *after*
# the module graph above, so neither invalidates it.
COPY clients/ /clients/
COPY backend/ ./

FROM basebuilder AS builder

ARG INTEGRATION_PROFILE=core-only
ENV INTEGRATION_PROFILE=${INTEGRATION_PROFILE}
# The TUI is now a first-class Go integration run in-process, so no integration
# ships a Rust/cargo auxiliary bundle any more: the image never installs a Rust
# toolchain, keeping every profile (core-only and full) free of the Rust
# toolchain download/compile cost.
# Build the production image exactly like the release pipeline: a static
# (CGO_ENABLED=0), stripped (-s -w) and path-reproducible (-trimpath) binary.
# This shrinks the embedded SQLite/Postgres-only backend from ~165 MB to the
# ~50 MB release size without changing runtime behaviour.
ENV OPEN_CHAT_RELEASE_BUILD=1 CGO_ENABLED=0
COPY --from=frontend_selected /workspace/frontend/routes.json server/routes.json
COPY --from=frontend_selected /workspace/frontend/dist/client server/frontend/

# Generate the Go workspace + side-effect imports for the selected profile, then
# refresh the integration-owned frontend pages from the freshly built frontend.
# Each integration embeds its own prerendered HTML, which references
# content-hashed JS/CSS chunk filenames. Those hashes change on every frontend
# rebuild, so the committed copies go stale and the pages then 404 on their
# entry chunks. Re-exporting here guarantees the embedded HTML always matches
# the chunks served from this exact image.
RUN openchat-integrations resolve --profile "${INTEGRATION_PROFILE}" \
    && if [ -d /backend/server/frontend/integrations ]; then \
         openchat-integrations export --profile "${INTEGRATION_PROFILE}" \
           --dist-dir /backend/server/frontend; \
       else \
         echo "[integrations] frontend stage is empty; skipping integration page export"; \
       fi

ARG MVPAPP_VERSION=dockerbuild
# ci#1771: the build context excludes .git (.dockerignore), so the source
# revision the binary is built from must be handed in as build args. They are
# stamped into the binary (backend/api/metrics.SOURCE_SHA / SOURCE_TREE) and
# surfaced by the liveness/version endpoints, so a deployment can be verified
# against the intended source revision instead of the bumped VERSION alone.
ARG OPEN_CHAT_SOURCE_SHA=
ARG OPEN_CHAT_SOURCE_TREE=
# ci#1771: deployment-only image builds set this to 1 so the VERSION committed
# to the source tree is preserved instead of inventing an unpublished release.
ARG OPEN_CHAT_SKIP_VERSION_BUMP=0
RUN ls -alt
# Cache the compiler's content-addressed build cache and the repo-local tool bin
# (swag) so incremental builds only recompile the packages that actually changed
# instead of the whole dependency tree.
#  - /gocache is the source-independent std prewarm baked into basebuilder.
#  - /gomodcache is the module graph downloaded as a normal layer in basebuilder
#    (exported by the registry cache, so no re-download on source-only builds).
#  - gobuildcache is an optional named build context (`--build-context
#    gobuildcache=<restored actions/cache dir>`); when present it seeds the
#    compiler cache so CI opens the build with pre-compiled dependencies. It is
#    empty (scratch stage) for local builds that do not pass the context.
#  - /swagcache/bin seeds the .tools cache mount so `go install swag@latest`
#    never runs on the critical path.
RUN --mount=type=cache,target=/go/pkg/mod \
    --mount=type=cache,target=/root/.cache/go-build \
    --mount=type=cache,target=/backend/.tools \
    --mount=type=bind,from=gobuildcache,target=/gobuildcache,ro \
    bash -c 'cp -a /gocache/. /root/.cache/go-build/ 2>/dev/null || true; \
             cp -a /gomodcache/. /go/pkg/mod/ 2>/dev/null || true; \
             if [ -d /gobuildcache ]; then cp -a /gobuildcache/. /root/.cache/go-build/ 2>/dev/null || true; fi; \
             mkdir -p /backend/.tools/bin && cp -a /swagcache/bin/. /backend/.tools/bin/ 2>/dev/null || true; \
             bash full_build.sh --no-frontend'
RUN mkdir -p /backend/little_world_default_bots \
  && if [ -d /clients/integrations/admin_db_managemnt_integration/little_world_default_bots ]; then \
       cp -a /clients/integrations/admin_db_managemnt_integration/little_world_default_bots/. /backend/little_world_default_bots/; \
     fi

FROM scratch AS prod
COPY --from=builder /backend/backend /backend
COPY --from=builder /backend/little_world_default_bots /backend/little_world_default_bots

FROM docker.io/library/alpine:${ALPINE_VERSION} AS prod-alpine
# The runtime needs git: the config_version_control integration clones the
# deployment's config repository at server start (ci#1696), and an operator may
# point a deployment at an ssh remote. ca-certificates makes an https clone
# verify the server instead of failing on an unknown CA.
RUN apk add --no-cache git ca-certificates openssh-client && update-ca-certificates
WORKDIR /backend
COPY --from=builder /backend/backend /usr/local/bin/backend
COPY --from=builder /backend/server/routes.json /backend/routes.json
COPY --from=builder /backend/little_world_default_bots /backend/little_world_default_bots

CMD ["backend", "server"]
