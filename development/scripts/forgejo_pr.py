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
  * `--find <ticket>` answers the other half of the continuity contract: which
    open pull request *already serves* the ticket (anchored tracker line in the
    body, or a head branch naming the ticket number). `gh pr list` cannot be used
    for that here, so without this mode an agent rewrote the prompt rule "check
    before you branch" as "branch anyway" and the loop produced a sibling PR on
    every dispatch,
  * it makes sure the body carries the standalone `Closes <owner>/<repo>#<n>`
    line the ci#813 merge gate needs,
  * `--comment-file <path>` / `--comment -` posts the status back onto the
    tracker ticket a turn landed on, and `--comment-if-changed` makes that
    write-back idempotent: a re-dispatch that reaches the same state adds
    nothing, so the ticket shows one readable status per state instead of one
    per retry (the other half of "the loop looks healthy but the ticket never
    moves" - the pull request existed, nobody read it),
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
    if secret:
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


def ticket_parts(ticket: str):
    """Split `owner/repo#123` into (owner, repo, number). Fails closed."""
    slug, _, number = ticket.strip().partition("#")
    owner, _, name = slug.strip("/").partition("/")
    if not (owner and name and number.isdigit()):
        raise SystemExit("--find/--ticket must look like owner/repo#123")
    return owner, name, int(number)


# A ticket number that appears as its own segment of a head branch (ci/1207-x,
# 1207-fix, ticket/1207). A longer number that merely contains it must not match
# (ci#1207 must not match 12078) - same rule as backend/ticketcontinuity.
BRANCH_TICKET = re.compile(r"(?:^|[^0-9])([0-9]{3,6})(?:[^0-9]|$)")


def branch_numbers(branch: str):
    return {int(m) for m in BRANCH_TICKET.findall(branch or "")}


def serves(pr, ticket: str) -> bool:
    """Report whether an open pull request already serves the ticket.

    The rule mirrors backend/ticketcontinuity: either the body carries the
    anchored `Closes owner/repo#n` line (the ci#813 merge gate reads exactly that
    form), or the head branch names the ticket number.
    """
    owner, repo, number = ticket_parts(ticket)
    body = pr.get("body") or ""
    for match in TRACKER_LINE.finditer(body):
        if (
            match.group(1).lower() == owner.lower()
            and match.group(2).lower() == repo.lower()
            and int(match.group(3)) == number
        ):
            return True
    return number in branch_numbers(((pr.get("head") or {}).get("ref") or ""))


def canonical_repo(base: str, repo: str, secret: str) -> str:
    """Resolve the repository slug the forge actually serves.

    git.msgmate.io answers `/repos/msgmate-io/open-chat-go` with a 301 to
    `/repos/open-chat/open-chat-go` (the rename). urllib follows that for a GET,
    but a redirected POST degrades to a GET, so a write against the old slug
    silently "succeeds" without creating the pull request - exactly the kind of
    silent stall the loop must not have. Resolve once, then write to the slug the
    forge named.
    """
    try:
        info = request(base, "/repos/%s" % repo, "GET", secret)
    except urllib.error.HTTPError as err:
        # A 301/308 is not an error the caller should swallow: it means the slug
        # this loop is configured with still names the *old* repository, i.e. the
        # ticket tracker every agent is told to read has moved. Reads follow the
        # redirect, writes do not, so the loop would keep working while silently
        # filing nothing against the tracker the humans use. Report it so the
        # configuration gets fixed instead of the loop drifting.
        if err.code in (301, 302, 307, 308):
            print("warning: the forge redirects /repos/%s (HTTP %s) - the configured "
                  "repository slug is stale, update OPEN_CHAT_GIT_* / the ticket repo"
                  % (repo, err.code), file=sys.stderr)
        return repo
    if not isinstance(info, dict):
        return repo
    full_name = (info.get("full_name") or "").strip()
    if full_name and full_name != repo:
        print("warning: the forge serves %r as %r - update the configured slug"
              % (repo, full_name), file=sys.stderr)
    return full_name or repo


def list_open_pull_requests(base: str, repo: str, secret: str):
    pulls = request(base, "/repos/%s/pulls?state=open&limit=50" % repo, "GET", secret)
    return pulls if isinstance(pulls, list) else []


def open_pull_request(base: str, repo: str, head: str, secret: str):
    for pr in list_open_pull_requests(base, repo, secret):
        ref = (pr.get("head") or {}).get("ref", "")
        if ref == head:
            return pr
    return None


def serving_pull_request(base: str, repo: str, ticket: str, secret: str):
    """Return the open pull request the loop should continue for the ticket.

    The lowest number wins, i.e. the branch that was opened first: continuing it
    keeps the review, the CI history and the ticket link instead of starting yet
    another parallel attempt (which is how ci#1207 ended up with a crowd of
    sibling PRs).
    """
    best = None
    for pr in list_open_pull_requests(base, repo, secret):
        if not serves(pr, ticket):
            continue
        if best is None or int(pr.get("number") or 0) < int(best.get("number") or 0):
            best = pr
    return best


def with_tracker(body: str, ticket: str) -> str:
    if not ticket or TRACKER_LINE.search(body):
        return body
    line = tracker_line(ticket)
    return (body.rstrip() + "\n\n" + line + "\n") if body.strip() else line + "\n"


def issue_comments(base: str, repo: str, number: int, secret: str):
    """Return the comments of one tracker ticket (empty on an unreadable list)."""
    path = "/repos/%s/issues/%s/comments?limit=50" % (repo, number)
    data = request(base, path, "GET", secret)
    return data if isinstance(data, list) else []


def comment_already_posted(existing, body: str) -> bool:
    """Report whether the ticket already carries this status verbatim.

    The write-back is the half of the loop that humans read, so it must be
    idempotent: a re-dispatched ticket that reaches the same state should not
    accumulate one identical comment per retry, or the actual status drowns in
    repetition. Comparison is on the trimmed body, so a trailing newline from a
    here-doc does not defeat it.
    """
    wanted = (body or "").strip()
    if not wanted:
        return True
    for comment in existing or []:
        if (comment.get("body") or "").strip() == wanted:
            return True
    return False


def post_ticket_comment(base: str, repo: str, number: int, body: str, secret: str):
    path = "/repos/%s/issues/%s/comments" % (repo, number)
    return request(base, path, "POST", secret, {"body": body})


def main(argv=None) -> int:
    parser = argparse.ArgumentParser(description="open/update the Forgejo pull request for a ticket")
    parser.add_argument("--repo", required=True, help="owner/name on the self-hosted forge")
    parser.add_argument("--head", default="", help="branch that carries the change (required unless --find)")
    parser.add_argument("--base", default=DEFAULT_BASE, help="trunk to target (default: dev)")
    parser.add_argument("--title", default="", help="pull request title (required unless --find)")
    parser.add_argument("--body-file", default="", help="markdown body; '-' reads stdin")
    parser.add_argument("--ticket", default="", help="owner/repo#123 to close; adds the tracker line")
    parser.add_argument("--find", default="",
                        help="owner/repo#123: print the open pull request that already serves it")
    parser.add_argument("--api-base", default="", help="override the REST base")
    parser.add_argument("--comment-file", default="",
                        help="markdown status to post on the tracker ticket ('-' reads stdin)")
    parser.add_argument("--comment-if-changed", action="store_true",
                        help="skip the ticket comment when the ticket already carries it verbatim")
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
    if not secret and not args.dry_run and not args.find:
        raise SystemExit("no forge credential: set one of " + ", ".join(TOKEN_ENVS))

    if args.find:
        # Discovery half of the continuity contract: the agent asks which branch
        # already serves the ticket instead of opening a sibling pull request.
        owner, name, number = ticket_parts(args.find)
        if args.dry_run:
            print("dry-run: GET %s/repos/%s/pulls?state=open&limit=50 (serving pull request for %s/%s#%s)"
                  % (base, args.repo, owner, name, number))
            print("dry-run: credential=%s" % (env_name or "<unset>"))
            return 0
        repo = canonical_repo(base, args.repo, secret)
        existing = serving_pull_request(base, repo, args.find, secret)
        if not existing:
            print("no open pull request serves %s" % args.find)
            return 3
        head = (existing.get("head") or {}).get("ref", "")
        print("serving pull request #%s (head=%s): %s"
              % (existing.get("number"), head, existing.get("html_url", "")))
        return 0

    if not args.head or not args.title:
        raise SystemExit("--head and --title are required unless --find is given")

    payload = {"head": args.head, "base": args.base, "title": args.title, "body": body}
    if args.dry_run:
        print("dry-run: POST %s/repos/%s/pulls (or PATCH when an open PR already exists for the head)" % (base, args.repo))
        print("dry-run: head=%s base=%s credential=%s" % (args.head, args.base, env_name or "<unset>"))
        print("dry-run: body ends with tracker line=%r" % (body.strip().splitlines()[-1] if body.strip() else ""))
        return 0

    repo = canonical_repo(base, args.repo, secret)
    existing = open_pull_request(base, repo, args.head, secret)
    if existing:
        number = existing.get("number")
        # `base` is immutable on an existing pull request; only the text is refreshed.
        updated = request(base, "/repos/%s/pulls/%s" % (repo, number), "PATCH", secret,
                          {"title": args.title, "body": body})
        print("updated pull request #%s: %s" % (number, updated.get("html_url", "")))
    else:
        try:
            created = request(base, "/repos/%s/pulls" % repo, "POST", secret, payload)
        except urllib.error.HTTPError as err:
            if err.code == 422:
                # The single most common 422 on this forge is invisible in the
                # bare status code: the head branch is not on `origin` yet (or
                # `--head` is not the *exact* ref name that was pushed, e.g.
                # `ci/1207` instead of `ci/1207-fix`). Say it, or the agent
                # reports a generic failure and the loop stalls one hop early.
                print("error: the forge refused head=%r for base=%r (HTTP 422). Push the "
                      "branch to origin first and pass --head as the exact branch name "
                      "it was pushed under." % (args.head, args.base), file=sys.stderr)
            raise
        print("opened pull request #%s: %s" % (created.get("number"), created.get("html_url", "")))

    if args.comment_file:
        if not args.ticket:
            raise SystemExit("--comment-file needs --ticket <owner/repo#n> to know which tracker ticket to write back to")
        return write_back_status(base, args.ticket, args.comment_file,
                                 args.comment_if_changed, secret)
    return 0


def write_back_status(base: str, ticket: str, comment_file: str, only_if_changed: bool,
                      secret: str) -> int:
    """Post the turn's status on the tracker ticket (ci#1207).

    The tracker ticket usually lives in a *different* repository than the code
    (git.msgmate.io/msgmate-io/open-chat-go-ci versus the code repo), so the
    ticket is resolved on its own slug and canonicalised before writing. A
    failure here is *reported* (exit 4) instead of swallowed: the pull request
    exists by now, but a ticket nobody updates is the exact shape of a loop that
    looks healthy while the work never becomes visible.
    """
    if comment_file == "-":
        text = sys.stdin.read()
    else:
        with open(comment_file, encoding="utf-8") as handle:
            text = handle.read()
    text = text.strip()
    if not text:
        print("status: empty ticket comment, nothing to post", file=sys.stderr)
        return 4

    owner, name, number = ticket_parts(ticket)
    tracker = canonical_repo(base, "%s/%s" % (owner, name), secret)
    comments = issue_comments(base, tracker, number, secret)
    if only_if_changed and comment_already_posted(comments, text):
        print("status: %s/%s#%s already carries this status, not repeating it"
              % (owner, name, number))
        return 0
    posted = post_ticket_comment(base, tracker, number, text, secret)
    print("status: commented on %s/%s#%s: %s"
          % (owner, name, number, posted.get("html_url", "")))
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
