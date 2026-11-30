#!/usr/bin/env python3
"""Open or update the pull request that continues one tracker ticket on the
self-hosted forge (git.msgmate.io).

ci#1207: the `gh` CLI only speaks the api.github.com REST API, so the automatic
development loop had no supported way to open its pull request on Forgejo. The
agent pushed its branch and then stalled, or hand-wrote `curl` calls that
forgot the `token <pat>` Authorization scheme, the plain `application/json`
Accept header or the `dev` base. This script is the forge-agnostic equivalent of
`gh pr create --base dev`:

  * it resolves the REST base from the same environment the server uses
    (OPEN_CHAT_GIT_WEB_BASE / OPEN_CHAT_GIT_API_BASE),
  * it reads the credential from OPEN_CHAT_GIT_FORGEJO_TOKEN (then FORGEJO_TOKEN,
    then GITEA_TOKEN) and never from a github.com variable,
  * it keeps one open pull request per ticket: an existing open pull request for
    the head branch gets its title/body updated instead of a sibling being
    opened,
  * it makes sure the body carries the standalone `Closes <owner>/<repo>#<n>`
    line the ci#813 merge gate needs,
  * it always targets `dev` unless told otherwise, never `main`.

Secrets: the token is only ever placed in the Authorization header. It is never
printed, never written to a file, never echoed in an error message and never
included in a `--dry-run` transcript.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
import urllib.error
import urllib.request

TOKEN_ENVS = ("OPEN_CHAT_GIT_FORGEJO_TOKEN", "FORGEJO_TOKEN", "GITEA_TOKEN")
DEFAULT_BASE = "dev"
TRACKER_LINE = re.compile(r"(?m)^[Cc]loses[ \t]+([A-Za-z0-9_.-]+)/([A-Za-z0-9_.-]+)#([0-9]+)[ \t]*$")


def api_base(explicit: str) -> str:
    if explicit:
        return explicit.rstrip("/")
    for key in ("OPEN_CHAT_GIT_API_BASE", "OPEN_CHAT_GIT_WEB_BASE"):
        value = os.environ.get(key, "").strip().rstrip("/")
        if value:
            return value if value.endswith("/api/v1") else value + "/api/v1"
    return ""


def token() -> tuple[str, str]:
    for key in TOKEN_ENVS:
        value = os.environ.get(key, "").strip()
        if value:
            return value, key
    return "", ""


def request(base: str, path: str, method: str, secret: str, payload=None):
    data = None if payload is None else json.dumps(payload).encode()
    req = urllib.request.Request(base + path, data=data, method=method)
    # Gitea/Forgejo want the historical `token` prefix; `Bearer` is rejected.
    req.add_header("Authorization", "token " + secret)
    req.add_header("Accept", "application/json")
    req.add_header("Content-Type", "application/json")
    with urllib.request.urlopen(req, timeout=30) as resp:
        body = resp.read().decode() or "{}"
    return json.loads(body)


def tracker_line(ticket: str) -> str:
    slug, _, number = ticket.strip().partition("#")
    owner, _, name = slug.strip("/").partition("/")
    if not (owner and name and number.isdigit()):
        raise SystemExit("--ticket must look like owner/repo#123")
    return "Closes %s/%s#%s" % (owner, name, number)


def with_tracker(body: str, ticket: str) -> str:
    if not ticket or TRACKER_LINE.search(body):
        return body
    line = tracker_line(ticket)
    return (body.rstrip() + "\n\n" + line + "\n") if body.strip() else line + "\n"


def open_pull_request(base: str, repo: str, head: str, secret: str):
    pulls = request(base, "/repos/%s/pulls?state=open&limit=50" % repo, "GET", secret)
    for pr in pulls if isinstance(pulls, list) else []:
        ref = (pr.get("head") or {}).get("ref", "")
        if ref == head:
            return pr
    return None


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="open/update the Forgejo pull request for a ticket")
    parser.add_argument("--repo", required=True, help="owner/name on the self-hosted forge")
    parser.add_argument("--head", required=True, help="branch that carries the change")
    parser.add_argument("--base", default=DEFAULT_BASE, help="trunk to target (default: dev)")
    parser.add_argument("--title", required=True)
    parser.add_argument("--body-file", default="", help="markdown body; '-' reads stdin")
    parser.add_argument("--ticket", default="", help="owner/repo#123 to close; adds the tracker line")
    parser.add_argument("--api-base", default="", help="override the REST base")
    parser.add_argument("--dry-run", action="store_true", help="print the plan, call nothing")
    args = parser.parse_args(argv)

    if args.base == "main":
        raise SystemExit("refusing to target main: the integration trunk is dev")

    body = ""
    if args.body_file == "-":
        body = sys.stdin.read()
    elif args.body_file:
        with open(args.body_file, encoding="utf-8") as handle:
            body = handle.read()
    body = with_tracker(body, args.ticket)

    base = api_base(args.api_base)
    if not base:
        raise SystemExit("no REST base: set OPEN_CHAT_GIT_WEB_BASE (or pass --api-base)")
    secret, env_name = token()
    if not secret and not args.dry_run:
        raise SystemExit("no forge credential: set one of " + ", ".join(TOKEN_ENVS))

    payload = {"head": args.head, "base": args.base, "title": args.title, "body": body}
    if args.dry_run:
        print("dry-run: POST %s/repos/%s/pulls (or PATCH when an open PR already exists for the head)" % (base, args.repo))
        print("dry-run: head=%s base=%s credential=%s" % (args.head, args.base, env_name or "<unset>"))
        print("dry-run: body ends with tracker line=%r" % (body.strip().splitlines()[-1] if body.strip() else ""))
        return 0

    existing = open_pull_request(base, args.repo, args.head, secret)
    if existing:
        number = existing.get("number")
        # `base` is immutable on an existing pull request; only the text is refreshed.
        updated = request(base, "/repos/%s/pulls/%s" % (args.repo, number), "PATCH", secret,
                          {"title": args.title, "body": body})
        print("updated pull request #%s: %s" % (number, updated.get("html_url", "")))
        return 0
    created = request(base, "/repos/%s/pulls" % args.repo, "POST", secret, payload)
    print("opened pull request #%s: %s" % (created.get("number"), created.get("html_url", "")))
    return 0


if __name__ == "__main__":
    try:
        sys.exit(main())
    except urllib.error.HTTPError as err:
        # The response body is a forge message, never the credential.
        print("forge API error: HTTP %s %s" % (err.code, err.reason), file=sys.stderr)
        sys.exit(1)
    except urllib.error.URLError as err:
        print("forge API unreachable: %s" % err.reason, file=sys.stderr)
        sys.exit(1)
