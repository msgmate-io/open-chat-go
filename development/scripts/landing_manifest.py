#!/usr/bin/env python3
"""Landing recording manifest diff + freshness/consistency check (ci#1661).

The private recorder films the Forgejo suite and the multi-app training
scenarios, publishes clips per run and writes a *landing manifest* that the
public landing grid consumes. This module owns the reviewable half of that
job in the public repository - the same split the recording-grid preview
helper uses (see ``recording_grid_preview.py``):

``diff_manifest``
    Compare the manifest a record run is *publishing* with the manifest that is
    *already on the branch* and classify every clip as ``added`` / ``replaced``
    / ``unchanged`` (plus ``removed`` when a slot disappeared). Each row carries
    the scenario, theme, clip path, run id, duration, dimensions and QA status,
    so a reviewer sees exactly which scenarios moved and which did not.

``check_consistency``
    Verify the committed landing manifest against the branch it lives on: every
    clip the manifest advertises must exist with a matching ``sha256``, must
    carry provenance (run id + hash), and every scenario marked as recordable
    must have a current clip or an explicit exemption. Stale clips are therefore
    detected instead of being served indefinitely.

Both functions are pure stdlib and fully unit-testable; the private workflow
runs them as CLI steps so a broken grid fails the run instead of shipping.

CLI::

    # diff (feed the markdown into $GITHUB_STEP_SUMMARY / the run summary)
    python3 development/scripts/landing_manifest.py diff \
        --committed landing/manifest.json --current build/manifest.json \
        --run-id "$RUN_ID" --markdown build/manifest-diff.md --strict

    # freshness gate
    python3 development/scripts/landing_manifest.py check \
        --manifest landing/manifest.json --worktree . \
        --recordable build/recordable.json \
        --exemptions landing/manifest-exemptions.json \
        --markdown build/manifest-check.md

``--strict`` makes ``diff`` fail when a previously published clip vanished;
``check`` exits non-zero on any problem. Neither command needs a token, a
network or a sandbox.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import sys
from pathlib import Path
from typing import Any, Iterable, Mapping, Sequence

#: Statuses a landing manifest clip can have in a diff.
ADDED = "added"
REPLACED = "replaced"
UNCHANGED = "unchanged"
REMOVED = "removed"

#: The two themes every landing clip must exist in.
THEMES = ("dark", "light")


def _entries(manifest: Mapping[str, Any] | Sequence[Mapping[str, Any]]) -> list[dict[str, Any]]:
    """Accept ``{"clips": [...]}``, ``{"entries": [...]}`` or a bare list."""

    if isinstance(manifest, Mapping):
        clips = manifest.get("clips") or manifest.get("entries") or []
    else:
        clips = manifest or []
    return [dict(entry) for entry in clips if isinstance(entry, Mapping)]


def _key(entry: Mapping[str, Any]) -> tuple[str, str, str, str, str]:
    """Identity of a clip slot: scenario, theme, actor, kind and clip path.

    The path is part of the identity so two clips of the same scenario/theme
    (a full run and a side-by-side composite, or an extra actor) stay distinct
    slots instead of collapsing into one another.
    """

    return (
        str(entry.get("scenario") or entry.get("scenario_id") or ""),
        str(entry.get("theme") or ""),
        str(entry.get("actor") or ""),
        str(entry.get("kind") or ""),
        str(entry.get("path") or entry.get("clip") or ""),
    )


def _sha(entry: Mapping[str, Any]) -> str:
    return str(entry.get("sha256") or "")


def dimensions(entry: Mapping[str, Any]) -> str:
    """Return ``WIDTHxHEIGHT`` when the entry carries dimension evidence."""

    for key in ("dimensions", "resolution"):
        value = entry.get(key)
        if isinstance(value, str) and value:
            return value
        if isinstance(value, Mapping) and value.get("width") and value.get("height"):
            return f"{value['width']}x{value['height']}"
    width, height = entry.get("width"), entry.get("height")
    if width and height:
        return f"{width}x{height}"
    return ""


def _row(entry: Mapping[str, Any], *, status: str, run_id: str) -> dict[str, Any]:
    scenario, theme, actor, kind, clip_path = _key(entry)
    return {
        "scenario": scenario,
        "theme": theme,
        "actor": actor,
        "kind": kind,
        "clip": clip_path,
        "status": status,
        "run_id": str(entry.get("run_id") or run_id),
        "seconds": entry.get("seconds"),
        "dimensions": dimensions(entry),
        "qa": str(entry.get("qa") or entry.get("verdict") or "unknown"),
        "sha256": _sha(entry),
        "previous_sha256": "",
    }


def diff_manifest(
    committed: Mapping[str, Any] | Sequence[Mapping[str, Any]],
    current: Mapping[str, Any] | Sequence[Mapping[str, Any]],
    *,
    run_id: str,
) -> dict[str, Any]:
    """Diff two landing manifests clip slot by clip slot.

    A slot is ``unchanged`` when it is republished with the same ``sha256``
    (so a deterministic re-record of an unchanged scenario produces no churn),
    ``replaced`` when the bytes changed, ``added`` when the slot is new and
    ``removed`` when a previously published slot is gone from ``current``.
    """

    previous = {_key(entry): entry for entry in _entries(committed)}
    rows: list[dict[str, Any]] = []
    seen: set[tuple[str, str, str, str]] = set()
    for entry in _entries(current):
        slot = _key(entry)
        seen.add(slot)
        before = previous.get(slot)
        if before is None:
            status = ADDED
        elif _sha(before) and _sha(before) == _sha(entry):
            status = UNCHANGED
        else:
            status = REPLACED
        row = _row(entry, status=status, run_id=run_id)
        row["previous_sha256"] = _sha(before) if before else ""
        rows.append(row)
    for slot, before in previous.items():
        if slot in seen:
            continue
        rows.append(_row(before, status=REMOVED, run_id=run_id))
    rows.sort(key=lambda row: (row["scenario"], row["theme"], row["actor"], row["kind"]))
    counts: dict[str, int] = {}
    for row in rows:
        counts[row["status"]] = counts.get(row["status"], 0) + 1
    return {"run_id": run_id, "counts": counts, "clips": rows}


def render_diff_markdown(diff: Mapping[str, Any]) -> str:
    """Compact markdown table for the run summary / PR comment."""

    counts = diff.get("counts") or {}
    summary = ", ".join(f"{name}={counts[name]}" for name in sorted(counts)) or "no clips"
    lines = [
        f"### Landing recording manifest diff (run `{diff.get('run_id') or '?'}`)",
        "",
        summary,
        "",
        "| scenario | theme | actor | kind | status | run id | seconds | dimensions | QA | clip |",
        "| --- | --- | --- | --- | --- | --- | --- | --- | --- | --- |",
    ]
    for row in diff.get("clips") or []:
        seconds = row.get("seconds")
        lines.append(
            "| {scenario} | {theme} | {actor} | {kind} | {status} | {run_id} | {seconds} "
            "| {dimensions} | {qa} | `{clip}` |".format(
                scenario=row.get("scenario") or "-",
                theme=row.get("theme") or "-",
                actor=row.get("actor") or "-",
                kind=row.get("kind") or "-",
                status=row.get("status") or "-",
                run_id=row.get("run_id") or "-",
                seconds=seconds if seconds not in (None, "") else "-",
                dimensions=row.get("dimensions") or "-",
                qa=row.get("qa") or "-",
                clip=row.get("clip") or "-",
            )
        )
    return "\n".join(lines) + "\n"


def _sha256_file(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def recordable_scenarios(suite: Any) -> dict[str, dict[str, Any]]:
    """Return ``{scenario_id: metadata}`` for scenarios marked recordable.

    Accepts the recorder suite as ``{"scenarios": [...]}`` or a bare list, with
    each entry a mapping (``id``/``scenario``) or a plain id string. Entries
    flagged ``record: false`` are skipped; ``exempt``/``exemption`` entries are
    kept (their reason is surfaced in the report) but never gate the check.
    """

    if isinstance(suite, Mapping):
        items = suite.get("scenarios") or suite.get("cases") or []
    else:
        items = suite or []
    out: dict[str, dict[str, Any]] = {}
    for item in items:
        if isinstance(item, str):
            out[item] = {}
            continue
        if not isinstance(item, Mapping):
            continue
        sid = str(item.get("id") or item.get("scenario") or "")
        if not sid:
            continue
        if item.get("record") is False or item.get("recordable") is False:
            continue
        out[sid] = dict(item)
    return out


def check_consistency(
    manifest: Mapping[str, Any] | Sequence[Mapping[str, Any]],
    *,
    worktree: Path,
    suite: Any = (),
    exemptions: Mapping[str, str] | None = None,
) -> dict[str, Any]:
    """Check the committed landing manifest against the branch it lives on.

    Problem kinds: ``missing_path`` (clip entry without a path), ``missing``
    (path absent from the branch), ``sha256_mismatch`` (bytes differ from the
    recorded hash), ``no_provenance`` (no hash, so freshness cannot be judged)
    and ``stale`` (a recordable scenario has no clip and no exemption).
    """

    exemptions = {str(k): str(v) for k, v in (exemptions or {}).items()}
    worktree = Path(worktree)
    clips = _entries(manifest)
    problems: list[dict[str, str]] = []
    covered: set[str] = set()
    themes: dict[str, set[str]] = {}
    for entry in clips:
        scenario, theme, _actor, _kind, _clip_path = _key(entry)
        covered.add(scenario)
        themes.setdefault(scenario, set()).add(theme)
        rel = str(entry.get("path") or entry.get("clip") or "")
        if not rel:
            problems.append({"kind": "missing_path", "scenario": scenario, "detail": ""})
            continue
        path = (worktree / rel).resolve()
        if not path.is_file():
            problems.append({"kind": "missing", "scenario": scenario, "detail": rel})
            continue
        expected = _sha(entry)
        if not expected:
            problems.append({"kind": "no_provenance", "scenario": scenario, "detail": rel})
            continue
        actual = _sha256_file(path)
        if actual != expected:
            problems.append(
                {
                    "kind": "sha256_mismatch",
                    "scenario": scenario,
                    "detail": f"{rel} expected {expected[:12]}… got {actual[:12]}…",
                }
            )
    recordable = recordable_scenarios(suite)
    for sid, meta in recordable.items():
        if meta.get("exempt") or meta.get("exemption"):
            continue
        if sid in exemptions:
            continue
        if sid not in covered:
            problems.append(
                {
                    "kind": "stale",
                    "scenario": sid,
                    "detail": "recordable scenario has no current landing clip and no exemption",
                }
            )
            continue
        missing_themes = [theme for theme in THEMES if theme not in themes.get(sid, set())]
        if missing_themes:
            problems.append(
                {
                    "kind": "theme_gap",
                    "scenario": sid,
                    "detail": "no clip for theme(s) " + ", ".join(missing_themes),
                }
            )
    return {
        "ok": not problems,
        "clips": len(clips),
        "recordable": len(recordable),
        "exemptions": exemptions,
        "problems": problems,
    }


def render_check_markdown(report: Mapping[str, Any]) -> str:
    lines = [
        "### Landing manifest consistency",
        "",
        f"- clips checked: {report.get('clips', 0)}",
        f"- recordable scenarios: {report.get('recordable', 0)}",
        f"- exemptions: {len(report.get('exemptions') or {})}",
        f"- result: {'ok' if report.get('ok') else 'FAILED'}",
    ]
    for problem in report.get("problems") or []:
        lines.append(
            f"- `{problem.get('kind')}` {problem.get('scenario') or '-'}"
            f" {problem.get('detail') or ''}".rstrip()
        )
    return "\n".join(lines) + "\n"


def _load(path: Path) -> Any:
    return json.loads(Path(path).read_text(encoding="utf-8"))


def _write_if(path: str, text: str) -> None:
    if path:
        target = Path(path)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(text, encoding="utf-8")


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(prog="landing_manifest.py")
    sub = parser.add_subparsers(dest="command", required=True)

    diff_p = sub.add_parser("diff", help="diff the committed vs freshly published manifest")
    diff_p.add_argument("--committed", required=True)
    diff_p.add_argument("--current", required=True)
    diff_p.add_argument("--run-id", default="")
    diff_p.add_argument("--markdown", default="")
    diff_p.add_argument("--json", default="")
    diff_p.add_argument(
        "--strict", action="store_true", help="fail when a previously published clip vanished"
    )

    check_p = sub.add_parser("check", help="verify manifest clips against the branch")
    check_p.add_argument("--manifest", required=True)
    check_p.add_argument("--worktree", default=".")
    check_p.add_argument("--suite", default="", help="recorder suite (recordable scenarios)")
    check_p.add_argument("--exemptions", default="", help="scenario -> reason mapping")
    check_p.add_argument("--markdown", default="")
    check_p.add_argument("--json", default="")

    args = parser.parse_args(argv)
    if args.command == "diff":
        diff = diff_manifest(
            _load(args.committed), _load(args.current), run_id=args.run_id
        )
        text = render_diff_markdown(diff)
        _write_if(args.markdown, text)
        _write_if(args.json, json.dumps(diff, indent=2, sort_keys=True) + "\n")
        sys.stdout.write(text)
        if args.strict and diff["counts"].get(REMOVED):
            return 1
        return 0

    suite = _load(args.suite) if args.suite else []
    exemptions = _load(args.exemptions) if args.exemptions else {}
    report = check_consistency(
        _load(args.manifest),
        worktree=Path(args.worktree),
        suite=suite,
        exemptions=exemptions,
    )
    text = render_check_markdown(report)
    _write_if(args.markdown, text)
    _write_if(args.json, json.dumps(report, indent=2, sort_keys=True) + "\n")
    sys.stdout.write(text)
    return 0 if report["ok"] else 1


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())
