#!/usr/bin/env bash
# Unit tests for development/scripts/docker-login.sh (ci#1937).
#
# Pins the contract the CI registry-login steps rely on after the transient
# git.msgmate.io 503 that killed a private-sandbox `run-tests` matrix job in ci
# run 29269:
#   * a flaky registry is retried a bounded number of times and then succeeds;
#   * a permanently broken registry fails the step (exit 1) instead of hanging;
#   * the password is read once from stdin and reused across attempts, so a
#     retry can never consume an exhausted pipe;
#   * an empty password is a usage error (exit 2), never a retry loop.
set -euo pipefail

script_dir="$(cd "$(dirname "${BASH_SOURCE[0]}")" && pwd)"
helper="${script_dir}/../docker-login.sh"

work="$(mktemp -d)"
trap 'rm -rf "${work}"' EXIT

# Controlled PATH with a fake `docker` so the test never talks to a registry and
# stays independent of whether the runner image ships a real docker CLI.
bash_bin="$(command -v bash)"
core_bin="${work}/bin"
mkdir -p "${core_bin}"
for tool in cat printf sleep env; do
  tool_path="$(command -v "${tool}")"
  [ -n "${tool_path}" ] || { echo "missing required coreutil: ${tool}" >&2; exit 1; }
  ln -sf "${tool_path}" "${core_bin}/${tool}"
done

# Fake docker: records every invocation and fails while the failure budget in
# ${state}/fails is non-zero, then succeeds. The first password seen on stdin is
# captured so a retry can be checked for reuse.
cat > "${core_bin}/docker" <<'FAKE'
#!/usr/bin/env bash
state="${FAKE_STATE:?}"
printf '%s\n' "$*" >> "${state}/calls"
if [ ! -f "${state}/password" ]; then
  cat > "${state}/password"
fi
fails=0
[ -f "${state}/fails" ] && fails="$(cat "${state}/fails")"
if [ "${fails}" -gt 0 ]; then
  printf '%s\n' "$(( fails - 1 ))" > "${state}/fails"
  echo "Error response from daemon: 503 Service Unavailable" >&2
  exit 1
fi
echo "Login Succeeded"
exit 0
FAKE
chmod +x "${core_bin}/docker"
# The fake docker's `#!/usr/bin/env bash` shebang resolves bash through PATH.
ln -sf "${bash_bin}" "${core_bin}/bash"

failures=0
case_no=0
rc=0
state=""

check_case() {
  case_no=$(( case_no + 1 ))
  local label="$1" expected="$2" actual="$3"
  if [ "${expected}" = "${actual}" ]; then
    echo "ok ${case_no} - ${label}"
  else
    echo "not ok ${case_no} - ${label} (expected '${expected}', got '${actual}')"
    failures=$(( failures + 1 ))
  fi
}

# run_helper <fails> <password> [attempts]
# Sets the globals $rc (helper exit code) and $state (its state directory).
run_helper() {
  local fails="$1" password="$2" attempts="${3:-4}"
  state="${work}/state-$(( case_no + 1 ))"
  rm -rf "${state}"; mkdir -p "${state}"
  printf '%s\n' "${fails}" > "${state}/fails"
  rc=0
  printf '%s' "${password}" | \
    PATH="${core_bin}" \
    FAKE_STATE="${state}" \
    DOCKER_LOGIN_ATTEMPTS="${attempts}" \
    DOCKER_LOGIN_DELAY=0 \
    "${bash_bin}" "${helper}" > "${state}/stdout" 2> "${state}/stderr" || rc=$?
}

call_count() {
  if [ -f "${state}/calls" ]; then wc -l < "${state}/calls" | tr -d ' '; else echo 0; fi
}

# 1. a healthy registry logs in on the first attempt
run_helper 0 "s3cret"
check_case "healthy registry exits 0" "0" "${rc}"
check_case "healthy registry calls docker exactly once" "1" "$(call_count)"
check_case "docker login is called with --password-stdin" "1" \
  "$(grep -c -- "--password-stdin" "${state}/calls" || true)"

# 2. a transient 503 is retried and then succeeds
run_helper 2 "s3cret" 4
check_case "transient failures still succeed" "0" "${rc}"
check_case "transient failures retry until success" "3" "$(call_count)"
check_case "the password is reused across attempts" "s3cret" "$(cat "${state}/password")"

# 3. a permanently failing registry gives up after exactly DOCKER_LOGIN_ATTEMPTS
run_helper 9 "s3cret" 3
check_case "bounded retries fail the step" "1" "${rc}"
check_case "attempts are bounded by DOCKER_LOGIN_ATTEMPTS" "3" "$(call_count)"
check_case "giving up is reported on stderr" "1" \
  "$(grep -c "giving up" "${state}/stderr" || true)"

# 4. an empty password is a usage error and never triggers a retry loop
run_helper 0 "" 4
check_case "empty password exits 2" "2" "${rc}"
check_case "empty password never calls docker" "0" "$(call_count)"

if [ "${failures}" -ne 0 ]; then
  echo "FAILED: ${failures} of ${case_no} checks"
  exit 1
fi
echo "PASS: ${case_no} checks"
