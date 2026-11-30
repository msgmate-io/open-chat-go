#!/usr/bin/env python3
"""Resolve a development ticket reference into a forge-agnostic work plan.

ci#1207: the tracker tickets live on the self-hosted Forgejo
(``git.msgmate.io/msgmate-io/open-chat-go-ci``) while the code and the pull
requests live on github.com (``msgmate-io/open-chat-go``).  A development agent
that only ever sees a ticket URL therefore has to answer three questions before
it may touch a repository:

* which host and repository owns the *ticket* (tracker),
* which repository/branch receives the *pull request* (code trunk),
* which exact ``Closes`` line and base branch the merge gate requires.

Getting any of these wrong burns a whole turn: the PR then misses the ci#813
merge gate, or lands on the wrong trunk.  This module answers them offline and
deterministically, for both forges, so every agent (interactive coder or
automatic loop) derives the same plan from the same ticket reference.

Usage::

    development/scripts/devloop_ticket_ref.py https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207

    TRACKER_HOST=git.msgmate.io
    TRACKER_REPO=msgmate-io/open-chat-go-ci
    TICKET=1207
    CLOSES=Closes msgmate-io/open-chat-go-ci#1207
    CODE_REPO=msgmate-io/open-chat-go
    BASE=dev
    LABEL=test
    PR_CMD=gh pr create --repo msgmate-io/open-chat-go --base dev --label test

Exit codes: 0 = plan emitted, 2 = reference could not be resolved.
No network access, no credentials, no token ever printed.
"""

from __future__ import annotations

import os
import re
import sys

DEFAULT_CODE_REPO = "msgmate-io/open-chat-go"
DEFAULT_TRUNK = "dev"
DEFAULT_LABEL = "test"

# owner/repo#123 short form (what DEVELOPMENT.md and the ticket bodies use).
_SHORT = re.compile(r"^(?P<owner>[A-Za-z0-9_.-]+)/(?P<repo>[A-Za-z0-9_.-]+)#(?P<num>\d+)$")
# https://<host>/<owner>/<repo>/issues/<n> and the Forgejo/Gitea
# /pulls/<n>, /issue/<n> spellings.
_URL = re.compile(
    r"^https?://(?P<host>[^/]+)/(?P<owner>[A-Za-z0-9_.-]+)/(?P<repo>[A-Za-z0-9_.-]+)"
    r"/(?:issues|issue|pulls|pull)/(?P<num>\d+)/?$"
)


class TicketRef:
    """A resolved ticket reference plus the plan derived from it."""

    def __init__(self, host: str, owner: str, repo: str, number: int) -> None:
        self.host = host
        self.owner = owner
        self.repo = repo
        self.number = number

    @property
    def tracker_repo(self) -> str:
        return f"{self.owner}/{self.repo}"

    @property
    def closes_line(self) -> str:
        return f"Closes {self.tracker_repo}#{self.number}"

    def plan(self, code_repo: str, trunk: str, label: str) -> dict[str, str]:
        return {
            "TRACKER_HOST": self.host,
            "TRACKER_REPO": self.tracker_repo,
            "TICKET": str(self.number),
            "CLOSES": self.closes_line,
            "CODE_REPO": code_repo,
            "BASE": trunk,
            "LABEL": label,
            "PR_CMD": (
                f"gh pr create --repo {code_repo} --base {trunk} --label {label}"
            ),
        }

    def render(self, plan: dict[str, str]) -> str:
        return "\n".join(f"{k}={v}" for k, v in plan.items())


def parse(text: str, default_host: str = "github.com") -> TicketRef | None:
    """Parse a ticket reference into a :class:`TicketRef` or return ``None``."""
    ref = (text or "").strip()
    if not ref:
        return None

    m = _SHORT.match(ref)
    if m:
        return TicketRef(default_host, m["owner"], m["repo"], int(m["num"]))

    m = _URL.match(ref)
    if m:
        return TicketRef(m["host"], m["owner"], m["repo"], int(m["num"]))

    return None


def strip_credentials(text: str) -> str:
    """Drop any userinfo from a URL so a reference can never leak a token."""
    return re.sub(r"(https?://)[^/@\s]+@", r"\1", text or "")


def main(argv: list[str]) -> int:
    raw = argv[1] if len(argv) > 1 else os.environ.get("TICKET", "")
    ref = parse(strip_credentials(raw))
    if ref is None:
        sys.stderr.write(
            "cannot resolve ticket reference; expected owner/repo#N or an "
            "issue URL on either forge\n"
        )
        return 2

    plan = ref.plan(
        code_repo=os.environ.get("OPEN_CHAT_CODE_REPO", DEFAULT_CODE_REPO),
        trunk=os.environ.get("OPEN_CHAT_TRUNK", DEFAULT_TRUNK),
        label=os.environ.get("OPEN_CHAT_PR_LABEL", DEFAULT_LABEL),
    )
    print(ref.render(plan))
    return 0


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
