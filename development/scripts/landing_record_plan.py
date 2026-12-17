#!/usr/bin/env python3
"""Deterministic landing recording plan for a CI record run (ci#1661).

Turns a landing scenario suite plus a tag/scenario filter into the exact,
stable recording matrix a record run must produce: every selected scenario
exactly once per theme (dark + light) plus an optional side-by-side comparison
asset per theme.

The plan is the single source of truth for the run: the recorder consumes it
and the publisher diffs the produced clips against it. Because scenario order,
theme order and output paths are derived from the plan (never from filesystem
or input ordering), re-running an unchanged scenario reproduces byte-identical
run inputs and output paths, so a re-record only churns clips whose scenario
actually changed.

Usage::

    # full landing profile: both themes + side-by-side assets
    python3 development/scripts/landing_record_plan.py plan \\
        --suite landing/suite.yaml --profile landing \\
        --run-id "$GITHUB_RUN_ID" \\
        --out build/record-plan.json --matrix-out build/record-matrix.json

    # narrow one record run to a single tag or scenario
    python3 development/scripts/landing_record_plan.py plan \\
        --suite landing/suite.yaml --tags forgejo
    python3 development/scripts/landing_record_plan.py plan \\
        --suite landing/suite.yaml --scenario multi-app-training

The emitted ``--matrix-out`` document is a CI matrix (list of
``{scenario, theme, clip, side_by_side}`` rows) so a record run can shard per
scenario/theme without recomputing paths in the workflow.
"""

from __future__ import annotations

import argparse
import json
import os
import sys
from pathlib import Path
from typing import Any, Mapping, Sequence

#: Canonical theme order; a plan must never depend on input ordering.
THEMES: tuple[str, ...] = ("dark", "light")

#: Supported landing profiles -> asset path prefix.
PROFILES: dict[str, str] = {
    "landing": "landing",
    "integrations": "integrations",
}

CLIP_SUFFIX = ".mp4"
SIDE_BY_SIDE_SUFFIX = ".sbs.mp4"


def clip_path(profile: str, scenario: str, theme: str, *, side_by_side: bool = False) -> str:
    """Return the deterministic clip path for ``scenario``/``theme``."""
    base = f"{PROFILES.get(profile, profile)}/{scenario}/{theme}"
    return base + (SIDE_BY_SIDE_SUFFIX if side_by_side else CLIP_SUFFIX)


def _split(values: Sequence[str] | None) -> list[str]:
    parts: list[str] = []
    for value in values or ():
        parts.extend(chunk.strip() for chunk in str(value).split(","))
    return [part for part in parts if part]


def _scenario_entries(suite: Any) -> list[dict[str, Any]]:
    raw = suite.get("scenarios") if isinstance(suite, Mapping) else suite
    entries: list[dict[str, Any]] = []
    for item in raw or ():
        if isinstance(item, str):
            entries.append({"id": item, "tags": []})
            continue
        if not isinstance(item, Mapping):
            continue
        sid = item.get("id") or item.get("scenario") or item.get("name")
        if not sid:
            continue
        tags = item.get("tags") or []
        if isinstance(tags, str):
            tags = [tags]
        entries.append({"id": str(sid), "tags": sorted({str(tag) for tag in tags})})
    return entries


def select_scenarios(
    suite: Any,
    *,
    tags: Sequence[str] | None = None,
    scenarios: Sequence[str] | None = None,
    exclude_tags: Sequence[str] | None = None,
) -> list[dict[str, Any]]:
    """Select suite scenarios by tag/scenario filter, sorted by id."""
    wanted = set(_split(scenarios))
    required = set(_split(tags))
    excluded = set(_split(exclude_tags))
    picked = []
    for entry in _scenario_entries(suite):
        if wanted and entry["id"] not in wanted:
            continue
        entry_tags = set(entry["tags"])
        if excluded & entry_tags:
            continue
        if required and not required & entry_tags:
            continue
        picked.append(entry)
    return sorted(picked, key=lambda entry: entry["id"])


def build_plan(
    suite: Any = None,
    *,
    run_id: str,
    profile: str = "landing",
    themes: Sequence[str] = THEMES,
    side_by_side: bool = True,
    tags: Sequence[str] | None = None,
    scenarios: Sequence[str] | None = None,
    exclude_tags: Sequence[str] | None = None,
) -> dict[str, Any]:
    """Build the deterministic record plan document."""
    if profile not in PROFILES:
        raise ValueError(
            f"unknown profile: {profile} (known: {', '.join(sorted(PROFILES))})"
        )
    requested = tuple(themes) or THEMES
    unknown = [theme for theme in requested if theme not in THEMES]
    if unknown:
        raise ValueError(f"unknown theme(s): {', '.join(sorted(unknown))} (known: {', '.join(THEMES)})")
    ordered_themes = tuple(theme for theme in THEMES if theme in requested)
    selected = select_scenarios(suite, tags=tags, scenarios=scenarios, exclude_tags=exclude_tags)
    entries: list[dict[str, Any]] = []
    for entry in selected:
        outputs = []
        for theme in ordered_themes:
            output: dict[str, Any] = {"theme": theme, "clip": clip_path(profile, entry["id"], theme)}
            if side_by_side:
                output["side_by_side"] = clip_path(profile, entry["id"], theme, side_by_side=True)
            outputs.append(output)
        entries.append({"id": entry["id"], "tags": entry["tags"], "outputs": outputs})
    return {
        "schema": 1,
        "run_id": run_id,
        "profile": profile,
        "themes": list(ordered_themes),
        "side_by_side": bool(side_by_side),
        "scenario_count": len(entries),
        "clip_count": sum(len(entry["outputs"]) * (2 if side_by_side else 1) for entry in entries),
        "scenarios": entries,
    }


def build_matrix(plan: Mapping[str, Any]) -> list[dict[str, str]]:
    """Flatten a plan into a stable CI matrix of scenario/theme rows."""
    rows: list[dict[str, str]] = []
    for entry in plan["scenarios"]:
        for output in entry["outputs"]:
            rows.append(
                {
                    "scenario": entry["id"],
                    "theme": output["theme"],
                    "clip": output["clip"],
                    "side_by_side": output.get("side_by_side", ""),
                }
            )
    return rows


def _default_run_id() -> str:
    for key in ("GITHUB_RUN_ID", "FORGEJO_RUN_ID", "CI_PIPELINE_ID"):
        value = os.environ.get(key)
        if value:
            return f"{key.lower().replace('_run_id', '')}-{value}"
    return "local"


def _load(path: str) -> Any:
    text = Path(path).read_text(encoding="utf-8")
    try:
        return json.loads(text)
    except json.JSONDecodeError:
        pass
    try:
        import yaml  # type: ignore[import-not-found]
    except ImportError:  # pragma: no cover - environment dependent
        raise SystemExit(f"{path}: YAML suites need pyyaml (or pass a JSON suite)")
    return yaml.safe_load(text) or {}


def _write(path: str | None, payload: Any) -> None:
    text = json.dumps(payload, indent=2, sort_keys=True) + "\n"
    if path:
        Path(path).parent.mkdir(parents=True, exist_ok=True)
        Path(path).write_text(text, encoding="utf-8")
    else:
        sys.stdout.write(text)


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__.split("\n")[0])
    sub = parser.add_subparsers(dest="command", required=True)
    plan_p = sub.add_parser("plan", help="emit a deterministic landing record plan")
    plan_p.add_argument("--suite", help="suite file (.yaml/.json); omit to use --scenario only")
    plan_p.add_argument("--run-id", default=None, help="run identifier recorded in the plan/manifest")
    plan_p.add_argument("--profile", default="landing", choices=sorted(PROFILES))
    plan_p.add_argument("--themes", action="append", default=None, help="comma list (default: dark,light)")
    plan_p.add_argument("--tags", action="append", default=None, help="comma list; any-of tag filter")
    plan_p.add_argument("--scenario", action="append", default=None, help="comma list; explicit scenario filter")
    plan_p.add_argument("--exclude-tags", action="append", default=None, help="comma list; drop these tags")
    plan_p.add_argument("--no-side-by-side", action="store_true", help="plan theme clips only")
    plan_p.add_argument("--allow-empty", action="store_true", help="succeed when the filter selects nothing")
    plan_p.add_argument("--out", help="write the plan JSON here (default: stdout)")
    plan_p.add_argument("--matrix-out", help="also write the flattened matrix JSON here")
    args = parser.parse_args(list(argv) if argv is not None else None)

    suite = _load(args.suite) if args.suite else []
    plan = build_plan(
        suite,
        run_id=args.run_id or _default_run_id(),
        profile=args.profile,
        themes=_split(args.themes) or THEMES,
        side_by_side=not args.no_side_by_side,
        tags=args.tags,
        scenarios=args.scenario,
        exclude_tags=args.exclude_tags,
    )
    if not plan["scenarios"] and not args.allow_empty:
        sys.stderr.write("landing_record_plan: filter selected no scenarios\n")
        return 1
    _write(args.out, plan)
    if args.matrix_out:
        _write(args.matrix_out, build_matrix(plan))
    elif args.out:
        sys.stderr.write(
            f"landing_record_plan: {plan['scenario_count']} scenario(s), "
            f"{plan['clip_count']} clip(s), themes={','.join(plan['themes'])}\n"
        )
    return 0


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())
