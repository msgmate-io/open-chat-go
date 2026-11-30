#!/usr/bin/env bash
# ci#1207: pin the contract of the Forgejo development-loop readiness probe.
#
# The automatic development loop of the ci.msgmate.io configuration reads, comments
# on and closes its tickets on the self-hosted Forgejo (git.msgmate.io). When that
# host is unreachable the loop does not fail loudly, it simply stops making
# progress, so the probe has to be a reliable, parseable verdict:
#   - exit 0 + "READY" when the forge answers the REST API,
#   - exit 1 + "MISS" for an unreachable host, a non-Forgejo base URL or a
#     rejected request,
#   - exit 2 for usage errors,
#   - never print credential material (it is deliberately unauthenticated).
set -uo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/../../.." && pwd)"
SCRIPT="$ROOT/development/scripts/check_forgejo_loop_readiness.sh"

failures=0
fail() {
  printf 'FAIL: %s\n' "$1" >&2
  failures=$((failures + 1))
}

[ -f "$SCRIPT" ] || fail "check_forgejo_loop_readiness.sh must exist"
[ -x "$SCRIPT" ] || fail "check_forgejo_loop_readiness.sh must be executable"

if ! command -v python3 >/dev/null 2>&1; then
  printf 'SKIP: python3 unavailable, cannot run the hermetic forge probe tests\n' >&2
  exit 0
fi

# A local Forgejo stand-in: /api/v1/version answers 200, everything else 404. The
# port is chosen by the kernel and reported on stdout so the test can target it.
start_fake_forge() {
  python3 - <<'PY' &
import http.server, socketserver, sys

class Handler(http.server.BaseHTTPRequestHandler):
    def do_GET(self):
        if self.path == "/api/v1/version":
            body = b'{"version":"7.0.0"}'
            self.send_response(200)
        else:
            body = b'{"message":"not found"}'
            self.send_response(404)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.end_headers()
        self.wfile.write(body)

    def log_message(self, *args):
        pass

with socketserver.TCPServer(("127.0.0.1", 0), Handler) as srv:
    srv.allow_reuse_address = True
    print(srv.server_address[1], flush=True)
    srv.serve_forever()
PY
}

port_file="$(mktemp)"
start_fake_forge >"$port_file" 2>/dev/null
forge_pid=$!

cleanup() {
  kill "$forge_pid" >/dev/null 2>&1 || true
  rm -f "$port_file"
}
trap cleanup EXIT

forge_port=""
for _ in $(seq 1 100); do
  if [ -s "$port_file" ]; then
    forge_port="$(head -n1 "$port_file")"
    break
  fi
  sleep 0.05
done

if [ -z "$forge_port" ]; then
  fail "the local forge stand-in never reported a port"
else
  base="http://127.0.0.1:$forge_port"

  # 1. A reachable forge is a READY verdict (exit 0) that names the tracker.
  out="$(FORGEJO_BASE_URL="$base" "$SCRIPT" 2>&1)"
  rc=$?
  [ "$rc" -eq 0 ] || fail "a reachable forge must exit 0, got $rc"
  case "$out" in
    *READY*) : ;;
    *) fail "a reachable forge must print READY" ;;
  esac
  case "$out" in
    *"msgmate-io/open-chat-go-ci/issues/1207"*) : ;;
    *) fail "the report must name the ci tracker ticket url" ;;
  esac

  # 2. The ticket URL the probe quotes is the human URL, never the API URL.
  case "$out" in
    *"ticket url: $base/msgmate-io/open-chat-go-ci/issues/1207"*) : ;;
    *) fail "the quoted ticket url must be the human /<owner>/<repo>/issues/<n> form" ;;
  esac
fi

# 3. An unreachable forge is a MISS verdict (exit 1) and mentions egress.
out="$(FORGEJO_BASE_URL="http://127.0.0.1:1" "$SCRIPT" 2>&1)"
rc=$?
[ "$rc" -eq 1 ] || fail "an unreachable forge must exit 1, got $rc"
case "$out" in
  *MISS*) : ;;
  *) fail "an unreachable forge must print MISS" ;;
esac
case "$out" in
  *egress*|*unreachable*) : ;;
  *) fail "the MISS report must point at egress/reachability" ;;
esac

# 4. A base URL that answers but is not a Forgejo is rejected (exit 1).
if [ -n "$forge_port" ]; then
  # /api/v1/version is the only 200; a wrong base (path prefix) yields 404.
  out="$(FORGEJO_BASE_URL="http://127.0.0.1:$forge_port/wrong" "$SCRIPT" 2>&1)"
  rc=$?
  [ "$rc" -eq 1 ] || fail "a non-Forgejo base url must exit 1, got $rc"
fi

# 5. Usage errors exit 2 instead of silently probing the default forge.
"$SCRIPT" --nope >/dev/null 2>&1
[ $? -eq 2 ] || fail "an unknown argument must exit 2"

# 6. --base-url is accepted and beats the environment default.
if [ -n "$forge_port" ]; then
  FORGEJO_BASE_URL="http://127.0.0.1:1" "$SCRIPT" --base-url "http://127.0.0.1:$forge_port" >/dev/null 2>&1
  [ $? -eq 0 ] || fail "--base-url must override FORGEJO_BASE_URL"
fi

# 7. The probe must never carry or print credential material.
if grep -nE 'TOKEN|SECRET|PASSWORD|Authorization:' "$SCRIPT" >/dev/null 2>&1; then
  fail "the readiness probe must stay unauthenticated and must not reference credentials"
fi

if [ "$failures" -ne 0 ]; then
  printf '%d forgejo readiness assertion(s) failed\n' "$failures" >&2
  exit 1
fi

printf 'OK: forgejo development-loop readiness probe contract holds\n'
