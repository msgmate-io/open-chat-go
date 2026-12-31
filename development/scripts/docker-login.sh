#!/usr/bin/env bash
# ci#1937: login to a container registry with a bounded retry.
#
# The private sandbox `run-tests` matrix failed in ci run 29269 because the
# single un-retried `docker login git.msgmate.io` of the job hit a registry 503
# (transient infrastructure). The harness itself was fine, so the login is the
# only thing that needs to be resilient: retry a bounded number of times with
# exponential backoff, then fail loudly.
#
# Usage (the password is read once from stdin, never from argv):
#   printf '%s' "$TOKEN" | development/scripts/docker-login.sh
#   printf '%s' "$TOKEN" | DOCKER_REGISTRY=... DOCKER_USERNAME=... \
#     development/scripts/docker-login.sh
#
# Environment:
#   DOCKER_REGISTRY       registry host (default: git.msgmate.io)
#   DOCKER_USERNAME       registry user (default: GITHUB_ACTOR, then: ci)
#   DOCKER_LOGIN_ATTEMPTS total attempts (default: 4)
#   DOCKER_LOGIN_DELAY    base backoff in seconds, doubled per attempt (default: 5)
set -euo pipefail

REGISTRY="${DOCKER_REGISTRY:-git.msgmate.io}"
USERNAME="${DOCKER_USERNAME:-${GITHUB_ACTOR:-ci}}"
ATTEMPTS="${DOCKER_LOGIN_ATTEMPTS:-4}"
DELAY="${DOCKER_LOGIN_DELAY:-5}"

# Read the password once; a login retry must reuse it instead of consuming an
# exhausted stdin pipe on the second attempt.
PASSWORD="$(cat)"
if [ -z "${PASSWORD}" ]; then
  echo "docker-login: no registry password supplied on stdin" >&2
  exit 2
fi

attempt=1
while :; do
  if printf '%s' "${PASSWORD}" | docker login "${REGISTRY}" -u "${USERNAME}" --password-stdin; then
    echo "docker-login: authenticated against ${REGISTRY} on attempt ${attempt}/${ATTEMPTS}"
    exit 0
  fi
  if [ "${attempt}" -ge "${ATTEMPTS}" ]; then
    echo "docker-login: giving up after ${ATTEMPTS} attempt(s) against ${REGISTRY}" >&2
    exit 1
  fi
  echo "docker-login: attempt ${attempt}/${ATTEMPTS} failed; retrying in ${DELAY}s" >&2
  sleep "${DELAY}"
  DELAY=$(( DELAY * 2 ))
  attempt=$(( attempt + 1 ))
done
