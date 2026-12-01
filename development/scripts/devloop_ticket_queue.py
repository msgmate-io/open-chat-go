#!/usr/bin/env python3
"""Pick the next tracker ticket the automatic development loop should work on.

ci#1207: the loop works through the self-hosted Forgejo tracker
(``git.msgmate.io/msgmate-io/open-chat-go-ci``) while the code and the pull
requests live on ``github.com/msgmate-io/open-chat-go``.  Every documented step
so far answers a question about *one* ticket the loop was already handed
("how do I open the pull request", "where do I write the status back").  Nothing
answered the question that decides whether the loop keeps running at all:

    given the open tickets on the tracker, which one is next?

Without an answer an unattended turn either stalls (nobody said which ticket) or
re-picks a ticket that is already being served by an open pull request, which
produces sibling pull requests for the same work - the duplicate fleet that had
to be consolidated by hand.  This module answers it offline and deterministically.

Selection rules, in order, for every open ticket on the tracker:

1. a ticket whose anchored ``Closes <tracker>#<n>`` line appears in the body of
   an open pull request is ``served-by-pr`` and is skipped - the loop continues
   *that* branch, it does not open a second one;
2. labels that mean a human has to act first (``blocked``, ``blocked-by-human``,
   ``needs-info``, ``waiting-on-reporter``) skip the ticket as ``blocked``;
3. labels that mean the design is not settled (``needs-decision``,
   ``design``, ``discussion``) skip the ticket as ``needs-decision``; deciding
   between competing designs is not something an unattended turn may do;
4. the remaining tickets are ordered by priority label
   (``priority/critical`` > ``priority/high`` > unlabelled) and then by the
   lowest ticket number, so the order is stable across runs and does not depend
   on the order the forge happened to return.

The winner is printed as the ``NEXT=`` block the playbook consumes, together
with the exact ``Closes`` line and the pull-request command; every skipped
ticket is printed with its reason, so "the loop did nothing" is always
explained instead of silent.

Usage::

    # offline, from captured JSON (tests, CI, a scratch sandbox)
    development/scripts/devloop_ticket_queue.py \\
        --issues-file issues.json --prs-file prs.json

    # live, against the tracker (token from the environment, never argv)
    OPEN_CHAT_GIT_WEB_BASE=https://git.msgmate.io \\
    OPEN_CHAT_GIT_FORGEJO_TOKEN=... \\
        development/scripts/devloop_ticket_queue.py --live

Exit codes: 0 = a ticket was selected, 3 = nothing is eligible, 2 = the input
could not be read.  No credential is ever printed.
"""

from __future__ import annotations

import argparse
import json
import os
import re
import sys
import urllib.error
import urllib.request

DEFAULT_TRACKER = "msgmate-io/open-chat-go-ci"
DEFAULT_ISSUE_LABEL = "ci"
DEFAULT_CODE_REPO = "msgmate-io/open-chat-go"
DEFAULT_TRUNK = "dev"
DEFAULT_PR_LABEL = "test"

# Labels that hand the ticket back to a human before any code is written.
BLOCKED_LABELS = {
    "blocked",
    "blocked-by-human",
    "needs-info",
    "waiting-on-reporter",
    "needs-reproduction",
}
DECISION_LABELS = {"needs-decision", "design", "discussion", "rfc"}

# Priority order: lower rank wins. Unlabelled tickets rank last.
PRIORITY_LABELS = {
    "priority/critical": 0,
    "priority/urgent": 1,
    "priority/high": 2,
    "priority/medium": 3,
    "priority/low": 5,
}
DEFAULT_PRIORITY = 4


def _labels(issue: dict) -> set[str]:
    """Return the lower-cased label names of an issue or pull request."""
    names = set()
    for label in issue.get("labels") or []:
        if isinstance(label, dict):
            name = label.get("name") or ""
        else:
            name = str(label)
        name = name.strip().lower()
        if name:
            names.add(name)
    return names


def _body(issue: dict) -> str:
    return issue.get("body") or ""


def closes_pattern(tracker: str) -> re.Pattern[str]:
    """The anchored closing line the ci#813 merge gate parses.

    The gate is strict: the line must be exactly ``Closes <tracker>#<n>`` on its
    own line, with no bullet, bold marker or backtick span.  The queue therefore
    only counts a pull request as serving a ticket when that exact form is
    present - the same rule the loop has to satisfy when it opens one.
    """
    owner_repo = re.escape(tracker.strip("/"))
    return re.compile(rf"^Closes {owner_repo}#(?P<num>\d+)$", re.MULTILINE)


def served_numbers(prs: list[dict], tracker: str) -> dict[int, int]:
    """Map ticket number -> lowest open pull-request number that closes it."""
    pattern = closes_pattern(tracker)
    served: dict[int, int] = {}
    for pr in prs:
        if (pr.get("state") or "open").lower() != "open":
            continue
        if pr.get("merged") or pr.get("merged_at"):
            continue
        number = int(pr.get("number") or 0)
        if number <= 0:
            continue
        for match in pattern.finditer(_body(pr)):
            ticket = int(match.group("num"))
            if ticket <= 0:
                continue
            current = served.get(ticket)
            if current is None or number < current:
                served[ticket] = number
    return served


def _priority(issue: dict) -> int:
    ranks = [PRIORITY_LABELS[name] for name in _labels(issue) if name in PRIORITY_LABELS]
    return min(ranks) if ranks else DEFAULT_PRIORITY


def classify(issues: list[dict], prs: list[dict], tracker: str,
             issue_label: str = DEFAULT_ISSUE_LABEL) -> tuple[dict | None, list[dict]]:
    """Split the open tickets into (winner, skipped-with-reason).

    ``issues`` and ``prs`` are the raw Forgejo/GitHub list payloads.  The
    function is pure: it performs no network call and reads no environment.
    """
    served = served_numbers(prs, tracker)
    wanted_label = (issue_label or "").strip().lower()

    eligible: list[dict] = []
    skipped: list[dict] = []

    for issue in issues:
        if (issue.get("state") or "open").lower() != "open":
            continue
        if issue.get("pull_request"):
            continue
        number = int(issue.get("number") or 0)
        if number <= 0:
            continue
        labels = _labels(issue)
        title = (issue.get("title") or "").strip()

        if wanted_label and wanted_label not in labels:
            skipped.append({"number": number, "title": title,
                            "reason": f"missing-label:{wanted_label}"})
            continue
        if number in served:
            skipped.append({"number": number, "title": title,
                            "reason": f"served-by-pr:#{served[number]}"})
            continue
        blocked = sorted(labels & BLOCKED_LABELS)
        if blocked:
            skipped.append({"number": number, "title": title,
                            "reason": "blocked:" + ",".join(blocked)})
            continue
        decision = sorted(labels & DECISION_LABELS)
        if decision:
            skipped.append({"number": number, "title": title,
                            "reason": "needs-decision:" + ",".join(decision)})
            continue
        eligible.append(issue)

    # Stable order: priority rank first, then the lowest ticket number.  The
    # forge's own ordering is deliberately ignored so two runs agree.
    eligible.sort(key=lambda issue: (_priority(issue), int(issue.get("number") or 0)))
    winner = eligible[0] if eligible else None
    return winner, skipped


def render(winner: dict | None, skipped: list[dict], tracker: str,
           code_repo: str = DEFAULT_CODE_REPO, trunk: str = DEFAULT_TRUNK,
           label: str = DEFAULT_PR_LABEL, reported: int = 0) -> str:
    """Render the selection as the block the development playbook consumes."""
    lines = [f"## Tracker queue: `{tracker}`", ""]
    lines.append(f"- open tickets considered: {reported}")
    lines.append(f"- skipped: {len(skipped)}")
    lines.append("")

    if skipped:
        lines.append("| ticket | reason | title |")
        lines.append("| --- | --- | --- |")
        for item in skipped:
            title = item["title"].replace("|", "\\|")
            lines.append(f"| #{item['number']} | {item['reason']} | {title} |")
        lines.append("")

    if winner is None:
        lines.append("NEXT=none")
        lines.append("")
        lines.append("Nothing on the tracker is eligible: every open ticket is being "
                     "served by a pull request or is waiting on a human. Do not invent "
                     "a ticket; report this on the tracker ticket that dispatched you.")
        return "\n".join(lines).rstrip() + "\n"

    number = int(winner["number"])
    title = (winner.get("title") or "").strip()
    lines.append(f"NEXT=#{number}")
    lines.append(f"TITLE={title}")
    lines.append(f"CLOSES=Closes {tracker}#{number}")
    lines.append(f"CODE_REPO={code_repo}")
    lines.append(f"BASE={trunk}")
    lines.append(f"LABEL={label}")
    lines.append(f"PR_CMD=gh pr create --repo {code_repo} --base {trunk} --label {label}")
    lines.append("")
    lines.append("Before you branch: run `development/scripts/devloop_pr_preflight.sh "
                 f"--ticket {tracker}#{number}` and follow its last `ACTION=` line.")
    return "\n".join(lines).rstrip() + "\n"


def _env(*names: str) -> str:
    for name in names:
        value = os.environ.get(name, "").strip()
        if value:
            return value
    return ""


def _rest_base() -> str:
    base = _env("OPEN_CHAT_GIT_API_BASE")
    if base:
        return base.rstrip("/")
    web = _env("OPEN_CHAT_GIT_WEB_BASE")
    if web:
        return web.rstrip("/") + "/api/v1"
    return "https://git.msgmate.io/api/v1"


def _get(url: str) -> list[dict]:
    """GET a list endpoint. The token is read from the environment only."""
    request = urllib.request.Request(url, headers={"Accept": "application/json"})
    token = _env("OPEN_CHAT_GIT_FORGEJO_TOKEN", "OPEN_CHAT_GIT_GITHUB_POST_TOKEN",
                 "GITHUB_TOKEN", "FORGEJO_TOKEN")
    if token:
        request.add_header("Authorization", "token " + token)
    with urllib.request.urlopen(request, timeout=20) as response:  # noqa: S310
        payload = json.loads(response.read().decode("utf-8"))
    if not isinstance(payload, list):
        raise ValueError(f"{url} did not return a list")
    return payload


def fetch_live(tracker: str) -> tuple[list[dict], list[dict]]:
    """Fetch the open tickets and the open pull requests of the tracker repo."""
    base = _rest_base()
    slug = tracker.strip("/")
    issues = _get(f"{base}/repos/{slug}/issues?state=open&type=issues&limit=100")
    prs = _get(f"{base}/repos/{slug}/pulls?state=open&limit=100")
    return issues, prs


def _load(path: str) -> list[dict]:
    with open(path, "r", encoding="utf-8") as handle:
        payload = json.load(handle)
    if isinstance(payload, dict):
        payload = payload.get("items") or payload.get("issues") or payload.get("pulls") or []
    if not isinstance(payload, list):
        raise ValueError(f"{path} does not contain a list")
    return payload


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--tracker", default=_env("TRACKER_REPO") or DEFAULT_TRACKER,
                        help=f"owner/name of the tracker repository (default {DEFAULT_TRACKER})")
    parser.add_argument("--issue-label", default=DEFAULT_ISSUE_LABEL,
                        help="only consider tickets carrying this label (default: ci)")
    parser.add_argument("--any-label", action="store_true",
                        help="consider every open ticket regardless of label")
    parser.add_argument("--code-repo", default=DEFAULT_CODE_REPO,
                        help=f"repository that receives the pull request (default {DEFAULT_CODE_REPO})")
    parser.add_argument("--trunk", default=DEFAULT_TRUNK,
                        help=f"base branch of the pull request (default {DEFAULT_TRUNK})")
    parser.add_argument("--pr-label", default=DEFAULT_PR_LABEL,
                        help=f"label of the pull request (default {DEFAULT_PR_LABEL})")
    parser.add_argument("--issues-file", help="read the open tickets from this JSON file")
    parser.add_argument("--prs-file", help="read the open pull requests from this JSON file")
    parser.add_argument("--live", action="store_true",
                        help="fetch tickets and pull requests from the configured tracker REST API")
    parser.add_argument("--json", action="store_true", help="emit the result as JSON")
    args = parser.parse_args(argv)

    tracker = args.tracker.strip("/")
    try:
        if args.live:
            issues, prs = fetch_live(tracker)
        else:
            if not args.issues_file:
                parser.error("pass --issues-file (offline) or --live")
            issues = _load(args.issues_file)
            prs = _load(args.prs_file) if args.prs_file else []
    except (OSError, ValueError, urllib.error.URLError) as exc:
        # A 404 here is the failure class ci#1207 is about: a tracker slug that
        # nobody serves, or a private tracker read without a credential, must
        # never be mistaken for "the tracker has no tickets".
        print(f"devloop_ticket_queue: cannot read the tracker: {exc}", file=sys.stderr)
        return 2

    label = "" if args.any_label else args.issue_label
    winner, skipped = classify(issues, prs, tracker, label)

    if args.json:
        payload = {
            "tracker": tracker,
            "considered": len(issues),
            "next": None if winner is None else {
                "number": int(winner["number"]),
                "title": (winner.get("title") or "").strip(),
                "closes": f"Closes {tracker}#{int(winner['number'])}",
                "code_repo": args.code_repo,
                "base": args.trunk,
                "label": args.pr_label,
            },
            "skipped": skipped,
        }
        json.dump(payload, sys.stdout, indent=2, sort_keys=True)
        sys.stdout.write("\n")
    else:
        sys.stdout.write(render(winner, skipped, tracker, args.code_repo,
                                args.trunk, args.pr_label, reported=len(issues)))

    return 0 if winner is not None else 3


if __name__ == "__main__":
    raise SystemExit(main())
