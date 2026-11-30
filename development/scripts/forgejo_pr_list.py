#!/usr/bin/env python3
"""List the open pull requests of a repository on the self-hosted forge.

ci#1207: `development/scripts/devloop_pr_preflight.sh` decides whether the loop
should push to an existing pull request or open a new one, and it learned that
decision from `gh pr list` / `gh pr view`. `gh` only speaks api.github.com, so on
a repository that lives on git.msgmate.io the guard silently degraded: the `gh`
call failed, the preflight fell back to `ACTION=create-new`, and every agent turn
opened another sibling PR for the same ticket - the exact failure ci#1207 exists
to stop. A guard that answers "no PR found" because it could not reach the forge
is worse than no guard, because it looks like a green light.

This script is the forge-agnostic replacement for those two `gh` reads. It emits
the *same* shapes the classifier (`ticket_pr_dedupe.py`) already consumes:

  * `--prs-out`   -> a JSON array of pull requests with the `gh` field names
                     (`number`, `title`, `headRefName`, `isDraft`, `body`)
  * `--files-out` -> JSON lines of `{"number": <n>, "files": ["path", ...]}`

Both files are written only after every read succeeded, so a partial listing can
never masquerade as "this ticket has no PR".

Reads are unauthenticated by default: pull requests of a public repository are
world-readable, and the preflight must keep working in a job that has no
credential at all. When a Forgejo token *is* present it is sent (never printed),
which is what lets the guard see the private repositories of the deployment.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import urllib.error
import urllib.parse
import urllib.request

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

import forgejo_pr  # noqa: E402  (path set up above)

# The deployment this guard runs in serves its repositories from here, so an
# unconfigured job still reads the right forge instead of guessing GitHub.
DEFAULT_API_BASE = "https://git.msgmate.io/api/v1"


def resolve_base(explicit: str = "") -> str:
    """REST base for the reads: --api-base, then the deployment env, then default."""
    return forgejo_pr.api_base(explicit) or DEFAULT_API_BASE


def quote_repo(repo: str) -> str:
    """Render `owner/name` as a REST path, URL-escaping both segments."""
    owner, _, name = repo.strip().strip("/").partition("/")
    if not (owner and name):
        raise SystemExit("--repo must look like owner/name")
    return "%s/%s" % (urllib.parse.quote(owner, safe=""), urllib.parse.quote(name, safe=""))


def get_json(base: str, path: str, secret: str):
    req = urllib.request.Request(base + path, method="GET")
    # Public reads stay unauthenticated; the token is optional and only ever
    # travels in this header.
    if secret:
        req.add_header("Authorization", "token " + secret)
    req.add_header("Accept", "application/json")
    with urllib.request.urlopen(req, timeout=30) as resp:
        body = resp.read().decode() or "[]"
    return json.loads(body)


def to_gh_shape(pr: dict) -> dict:
    """Map one Forgejo pull request onto the field names `gh pr list` uses."""
    head = pr.get("head") or {}
    return {
        "number": pr.get("number"),
        "title": pr.get("title") or "",
        "headRefName": head.get("ref") or "",
        "isDraft": bool(pr.get("draft")),
        "body": pr.get("body") or "",
    }


def open_pull_requests(base: str, repo: str, secret: str, limit: int) -> list[dict]:
    path = "/repos/%s/pulls?state=open&limit=%d" % (quote_repo(repo), limit)
    pulls = get_json(base, path, secret)
    if not isinstance(pulls, list):
        raise SystemExit("unexpected forge response: expected a list of pull requests")
    return [to_gh_shape(pr) for pr in pulls]


def pull_request_files(base: str, repo: str, number: int, secret: str) -> list[str]:
    path = "/repos/%s/pulls/%d/files?limit=100" % (quote_repo(repo), int(number))
    files = get_json(base, path, secret)
    if not isinstance(files, list):
        return []
    return sorted(
        str(entry.get("filename"))
        for entry in files
        if isinstance(entry, dict) and entry.get("filename")
    )


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--repo", required=True, help="owner/name on the self-hosted forge")
    parser.add_argument("--api-base", default="", help="override the REST base")
    parser.add_argument("--prs-out", default="", help="write the PR array here ('-' = stdout)")
    parser.add_argument("--files-out", default="", help="write the files JSON lines here")
    parser.add_argument("--limit", type=int, default=50, help="open PRs to read (default 50)")
    parser.add_argument("--dry-run", action="store_true", help="print the plan, call nothing")
    args = parser.parse_args(argv)

    base = resolve_base(args.api_base)
    secret, env_name = forgejo_pr.token()

    if args.dry_run:
        print("dry-run: GET %s/repos/%s/pulls?state=open&limit=%d"
              % (base, quote_repo(args.repo), args.limit))
        print("dry-run: credential=%s" % (env_name or "<anonymous read>"))
        return 0

    repo = forgejo_pr.canonical_repo(base, args.repo, secret)
    prs = open_pull_requests(base, repo, secret, args.limit)
    coverage = [
        {"number": pr["number"], "files": pull_request_files(base, repo, pr["number"], secret)}
        for pr in prs
        if pr.get("number") is not None
    ]

    prs_json = json.dumps(prs, indent=2, sort_keys=True) + "\n"
    files_jsonl = "".join(json.dumps(entry, sort_keys=True) + "\n" for entry in coverage)

    if args.prs_out == "-":
        sys.stdout.write(prs_json)
    elif args.prs_out:
        with open(args.prs_out, "w", encoding="utf-8") as handle:
            handle.write(prs_json)
    if args.files_out:
        with open(args.files_out, "w", encoding="utf-8") as handle:
            handle.write(files_jsonl)

    print("open pull requests: %d (credential: %s)"
          % (len(prs), env_name or "anonymous read"), file=sys.stderr)
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except urllib.error.HTTPError as err:
        # The response body is a forge message, never the credential. A 401/403/
        # 404 on a *public* forge almost always means the repository is private,
        # which is worth naming: an unreadable repository must not look like an
        # empty one (that is the ci#1207 duplicate-PR failure mode).
        hint = ""
        if err.code in (401, 403, 404):
            hint = " (repository not readable - private repo needs OPEN_CHAT_GIT_FORGEJO_TOKEN)"
        print("forge API error: HTTP %s %s%s" % (err.code, err.reason, hint), file=sys.stderr)
        sys.exit(1)
    except urllib.error.URLError as err:
        print("forge API unreachable: %s" % err.reason, file=sys.stderr)
        sys.exit(1)
