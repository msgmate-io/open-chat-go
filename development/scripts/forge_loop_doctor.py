#!/usr/bin/env python3
"""ci#1207 — preflight doctor for the forge dev loop.

The automatic development loop is supposed to run against the forge at
git.msgmate.io, with the tickets in the forge repository that mirrors
`msgmate-io/open-chat-go-ci`. Before an agent starts a run it has to be able to
answer one question in a single command:

    "is the forge tracker I am about to read and write actually there, and can I
     reach it?"

This script answers exactly that and nothing else. It deliberately does not
guess a fallback host: a run that cannot read its own ticket tracker must fail
loudly instead of silently developing against a mirror that no longer feeds the
loop.

Usage:
    python3 development/scripts/forge_loop_doctor.py            # human report
    python3 development/scripts/forge_loop_doctor.py --json     # machine report

Env:
    FORGE_BASE_URL   forge web root                (default https://git.msgmate.io)
    FORGE_OWNER      owner/org holding the repos   (default open-chat)
    FORGE_TOKEN      optional API token; without it only public reads are done
    CI_REPO          ticket tracker repository     (default open-chat-go-ci)
    CODE_REPO        code repository               (default open-chat-go)

Exit codes: 0 = loop usable, 1 = loop blocked (report says why and what to do).
"""

from __future__ import annotations

import json
import os
import sys
import urllib.error
import urllib.request

DEFAULT_BASE = "https://git.msgmate.io"


def fetch(url: str, token: str | None = None, timeout: float = 15.0):
    """GET a URL, returning (status, body). Never raises: the probe must report,
    not crash, when the forge is down or the token is wrong."""
    req = urllib.request.Request(url, headers={"Accept": "application/json"})
    if token:
        req.add_header("Authorization", "token " + token)
    try:
        with urllib.request.urlopen(req, timeout=timeout) as resp:
            return resp.status, resp.read(4000).decode("utf-8", "replace")
    except urllib.error.HTTPError as exc:
        return exc.code, exc.read(400).decode("utf-8", "replace")
    except Exception as exc:  # DNS, TLS, timeout, ...
        return 0, str(exc)


def probe_repo(base: str, owner: str, repo: str, token: str | None, fetch=fetch) -> dict:
    """Check one repository, and for the tracker its issue endpoint."""
    out = {"repo": f"{owner}/{repo}", "exists": False, "issues_readable": False, "detail": ""}
    status, body = fetch(f"{base}/api/v1/repos/{owner}/{repo}", token)
    if status != 200:
        out["detail"] = f"repo lookup returned HTTP {status or 'no response'}"
        return out
    try:
        meta = json.loads(body)
    except ValueError:
        out["detail"] = "repo lookup did not return JSON"
        return out
    out["exists"] = True
    out["default_branch"] = meta.get("default_branch")
    out["archived"] = bool(meta.get("archived"))
    out["empty"] = bool(meta.get("empty"))
    status, _ = fetch(f"{base}/api/v1/repos/{owner}/{repo}/issues?state=open&limit=1&type=issues", token)
    out["issues_readable"] = status == 200
    if not out["issues_readable"]:
        out["detail"] = f"issue endpoint returned HTTP {status or 'no response'}"
    return out


def verdict(base: str, owner: str, ci_repo: str, code_repo: str, token: str | None, fetch=fetch) -> dict:
    """The whole preflight: forge reachable, code repo present, tracker readable."""
    report = {"forge": base, "owner": owner, "tracker": f"{owner}/{ci_repo}", "usable": False, "blockers": [], "checks": []}

    status, body = fetch(f"{base}/api/v1/version", token)
    report["checks"].append({"name": "forge-reachable", "ok": status == 200, "detail": f"HTTP {status or 'no response'}"})
    if status != 200:
        report["blockers"].append(
            f"the forge at {base} is not answering its API ({body[:120]}); "
            "agents cannot read tickets or open pull requests there"
        )
        return report

    code = probe_repo(base, owner, code_repo, token, fetch)
    report["checks"].append({"name": "code-repo", "ok": code["exists"], "detail": code["detail"] or f"{code['repo']} present"})
    if not code["exists"]:
        report["blockers"].append(f"code repository {owner}/{code_repo} does not exist on the forge")

    tracker = probe_repo(base, owner, ci_repo, token, fetch)
    report["checks"].append(
        {"name": "issue-tracker", "ok": tracker["exists"] and tracker["issues_readable"], "detail": tracker["detail"] or f"{tracker['repo']} issues readable"}
    )
    if not tracker["exists"]:
        report["blockers"].append(
            f"the ticket tracker {owner}/{ci_repo} has no repository on the forge, so no agent can read or "
            "close a ticket there; mirror or create it before pointing the loop at the forge"
        )
    elif not tracker["issues_readable"]:
        report["blockers"].append(
            f"{owner}/{ci_repo} exists but its issue API is not readable; issues are likely disabled or the token lacks scope"
        )

    report["usable"] = not report["blockers"]
    return report


def render(report: dict) -> str:
    lines = [f"forge dev-loop preflight — {report['forge']} (tracker: {report['tracker']})"]
    for check in report["checks"]:
        lines.append(f"  [{'ok' if check['ok'] else 'BLOCKED'}] {check['name']}: {check['detail']}")
    if report["usable"]:
        lines.append("result: the forge loop is usable")
    else:
        lines.append("result: the forge loop is BLOCKED")
        for blocker in report["blockers"]:
            lines.append(f"  - {blocker}")
    return "\n".join(lines)


def main(argv: list[str]) -> int:
    base = os.environ.get("FORGE_BASE_URL", DEFAULT_BASE).rstrip("/")
    owner = os.environ.get("FORGE_OWNER", "open-chat")
    token = os.environ.get("FORGE_TOKEN") or None
    report = verdict(
        base,
        owner,
        os.environ.get("CI_REPO", "open-chat-go-ci"),
        os.environ.get("CODE_REPO", "open-chat-go"),
        token,
    )
    if "--json" in argv:
        print(json.dumps(report, indent=2, sort_keys=True))
    else:
        print(render(report))
    return 0 if report["usable"] else 1


if __name__ == "__main__":
    sys.exit(main(sys.argv[1:]))
