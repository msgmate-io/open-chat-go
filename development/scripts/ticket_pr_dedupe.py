#!/usr/bin/env python3
"""Report (and optionally close) duplicate pull requests for one CI ticket.

The automatic development loop opens one PR per agent turn for the same ticket
(`Closes msgmate-io/open-chat-go-ci#<n>`). Nothing in the loop claims a ticket,
so the same ticket accumulated fifteen open PRs against `dev` (ci#1207) and the
one PR that carried work the others did not was closed as "superseded" five
times in a row.

The rule that was applied - *same `Closes` target => redundant* - is too weak.
The correct rule, implemented here, is:

    same `Closes` target **and** overlapping file coverage => redundant

so a PR that touches a file the canonical PR does not touch is never a
duplicate, no matter which `Closes` line it carries.

Usage (offline, no network, no credentials):

    # report only, from data collected by the caller
    gh pr list --repo msgmate-io/open-chat-go --state open --limit 100 \
        --json number,title,headRefName,isDraft,body > prs.json
    for n in $(jq -r '.[].number' prs.json); do
      gh pr view "$n" --repo msgmate-io/open-chat-go --json files \
        --jq "{number: $n, files: [.files[].path]}" >> files.jsonl
    done
    development/scripts/ticket_pr_dedupe.py --prs prs.json --files files.jsonl \
        --ticket msgmate-io/open-chat-go-ci#1207

`--close` is deliberately *not* implemented: closing a PR is a maintainer act.
This tool only ever reports, so the loop can never delete unpublished work.
"""

from __future__ import annotations

import argparse
import json
import re
import sys

# "Closes owner/repo#123" must be a standalone line (ci#813 merge gate).
CLOSES_RE = re.compile(
    r"^[ \t]*Closes[ \t]+([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)#(\d+)[ \t]*$",
    re.MULTILINE,
)


def closes_targets(body: str) -> list[str]:
    """Return the ticket refs this PR body closes, in `owner/repo#N` form."""
    seen: list[str] = []
    for owner_repo, number in CLOSES_RE.findall(body or ""):
        ref = f"{owner_repo}#{number}"
        if ref not in seen:
            seen.append(ref)
    return seen


def normalise_ticket(ref: str) -> str:
    """Accept `owner/repo#N` or a full web/api URL and return `owner/repo#N`."""
    ref = ref.strip()
    m = re.search(
        r"([A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)(?:/issues)?(?:[/#])(\d+)/?$", ref
    )
    if not m:
        raise SystemExit(f"cannot read a ticket reference from {ref!r}")
    return f"{m.group(1)}#{m.group(2)}"


def _coverage(pr: dict) -> frozenset[str]:
    return frozenset(pr.get("files") or [])


def canonical_and_duplicates(prs: list[dict], ticket: str) -> dict:
    """Split the open PRs for one ticket into a canonical PR and duplicates.

    Canonical: the PR with the widest file coverage; ties break to the lowest
    PR number (oldest), so the choice is stable across runs.

    Duplicate: file coverage is a *subset* of the canonical coverage. Any PR
    with a file the canonical PR does not touch is reported under
    `excluded_with_unique_coverage` and must be kept - that is exactly the
    ci#1207 failure mode.
    """
    matching = [pr for pr in prs if ticket in closes_targets(pr.get("body", ""))]
    if not matching:
        return {
            "ticket": ticket,
            "canonical": None,
            "duplicates": [],
            "excluded_with_unique_coverage": [],
            "matching": 0,
        }

    canonical = sorted(
        matching, key=lambda pr: (-len(_coverage(pr)), pr.get("number", 0))
    )[0]
    canon_files = _coverage(canonical)

    duplicates: list[dict] = []
    unique: list[dict] = []
    for pr in sorted(matching, key=lambda p: p.get("number", 0)):
        if pr is canonical or pr.get("number") == canonical.get("number"):
            continue
        files = _coverage(pr)
        entry = {
            "number": pr.get("number"),
            "head": pr.get("headRefName"),
            "title": pr.get("title"),
            "is_draft": bool(pr.get("isDraft")),
            "files": len(files),
        }
        if files and not files <= canon_files:
            entry["extra_files"] = sorted(files - canon_files)
            unique.append(entry)
        else:
            duplicates.append(entry)

    return {
        "ticket": ticket,
        "canonical": {
            "number": canonical.get("number"),
            "head": canonical.get("headRefName"),
            "title": canonical.get("title"),
            "is_draft": bool(canonical.get("isDraft")),
            "files": len(canon_files),
        },
        "duplicates": duplicates,
        "excluded_with_unique_coverage": unique,
        "matching": len(matching),
    }


def load_prs(prs_path: str, files_path: str | None) -> list[dict]:
    with open(prs_path, "r", encoding="utf-8") as handle:
        prs = json.load(handle)
    if not isinstance(prs, list):
        raise SystemExit("--prs must contain a JSON array of pull requests")

    coverage: dict[int, list[str]] = {}
    if files_path:
        with open(files_path, "r", encoding="utf-8") as handle:
            for line in handle:
                line = line.strip()
                if not line:
                    continue
                entry = json.loads(line)
                number = entry.get("number")
                if number is None:
                    continue
                coverage[int(number)] = sorted(entry.get("files") or [])

    for pr in prs:
        number = pr.get("number")
        if number is None:
            continue
        pr["files"] = sorted(pr.get("files") or coverage.get(int(number), []))
    return prs


def render(report: dict) -> str:
    lines = [f"ticket:     {report['ticket']}"]
    if report["canonical"] is None:
        lines.append("open PRs closing this ticket: none")
        return "\n".join(lines)

    canon = report["canonical"]
    lines.append(f"open PRs closing this ticket: {report['matching']}")
    lines.append(
        "canonical:  #%s (%s, %s files)%s"
        % (canon["number"], canon["head"], canon["files"],
           " [draft]" if canon["is_draft"] else "")
    )
    lines.append(
        "duplicates (file coverage contained in the canonical PR): "
        f"{len(report['duplicates'])}"
    )
    for dup in report["duplicates"]:
        lines.append(
            "  #%s %s (%s files)%s"
            % (dup["number"], dup["head"], dup["files"],
               " [draft]" if dup["is_draft"] else "")
        )
    unique = report["excluded_with_unique_coverage"]
    lines.append(f"KEEP - unique file coverage: {len(unique)}")
    for entry in unique:
        lines.append(
            "  #%s %s also touches: %s"
            % (entry["number"], entry["head"], ", ".join(entry["extra_files"]))
        )
    return "\n".join(lines)


def main(argv: list[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    parser.add_argument("--prs", required=True, help="JSON array of pull requests")
    parser.add_argument(
        "--files",
        help="JSON-lines file of {number, files} entries from `gh pr view`",
    )
    parser.add_argument(
        "--ticket",
        required=True,
        help="ticket reference, e.g. msgmate-io/open-chat-go-ci#1207",
    )
    parser.add_argument("--json", action="store_true", help="emit JSON")
    args = parser.parse_args(argv)

    ticket = normalise_ticket(args.ticket)
    report = canonical_and_duplicates(load_prs(args.prs, args.files), ticket)

    if args.json:
        print(json.dumps(report, indent=2, sort_keys=True))
    else:
        print(render(report))
    return 0


if __name__ == "__main__":  # pragma: no cover
    sys.exit(main())
