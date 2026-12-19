#!/usr/bin/env python3
"""Single entrypoint for a landing record run's publish step (ci#1661).

A landing record run has three publish obligations, and the private recorder
workflow should not have to know how each one is invoked:

1. plan   - the deterministic recording matrix for the run (narrowable by tag or
            scenario, always both themes + side-by-side assets);
2. diff   - the compact manifest diff versus the committed manifest
            (scenario, clip path, added/replaced/unchanged, run id,
            duration/dimensions, QA status);
3. check  - the freshness/consistency gate: every published clip must exist with
            a matching sha256 and recordable scenarios must have current
            provenance (or an explicit exemption).

This script chains the three existing tools
(`landing_record_plan.py`, `landing_manifest.py`) and renders one markdown
summary that is suitable for the CI run summary and for a PR comment.

Usage (private recorder workflow):

    python3 development/scripts/landing_record_publish.py publish \
        --worktree . \
        --committed development/reports/landing-grid-manifest-ci-1656.json \
        --current build/landing-manifest.json \
        --suite landing/suite.yaml --profile landing --themes dark,light \
        --run-id "$RUN_ID" --out-dir build

Exit codes: 0 = diff+check published and the gate passed, 1 = gate failed
(stale/missing clip, sha256 mismatch, unexempted recordable scenario), 2 = the
plan itself could not be produced. `--plan-only` skips diff/check for an
audit-style invocation where no clips were recorded.
"""

from __future__ import annotations

import argparse
import subprocess
import sys
from pathlib import Path
from typing import Sequence

SCRIPTS_DIR = Path(__file__).resolve().parent
PLAN_TOOL = SCRIPTS_DIR / "landing_record_plan.py"
MANIFEST_TOOL = SCRIPTS_DIR / "landing_manifest.py"

SUMMARY_HEADING = "### Landing record run"


def _run(cmd: Sequence[str]) -> subprocess.CompletedProcess[str]:
    return subprocess.run(
        [sys.executable, *cmd],
        capture_output=True,
        text=True,
        check=False,
    )


def _read(path: Path) -> str:
    return path.read_text(encoding="utf-8") if path.is_file() else ""


def build_plan_argv(args: argparse.Namespace, out_dir: Path) -> list[str]:
    """Return the plan tool argv for this record run."""
    argv = [
        str(PLAN_TOOL),
        "plan",
        "--profile",
        args.profile,
        "--themes",
        args.themes,
        "--run-id",
        args.run_id,
        "--out",
        str(out_dir / "landing-record-plan.json"),
        "--matrix-out",
        str(out_dir / "landing-record-matrix.json"),
    ]
    if args.suite:
        argv += ["--suite", args.suite]
    if args.tags:
        argv += ["--tags", args.tags]
    if args.scenario:
        argv += ["--scenario", args.scenario]
    if args.exclude_tags:
        argv += ["--exclude-tags", args.exclude_tags]
    # An audit/plan-only invocation must not fail when the filter selects no
    # scenarios (eg. the public repo has no landing suite checked out).
    if getattr(args, "allow_empty", False) or getattr(args, "plan_only", False):
        argv.append("--allow-empty")
    # Side-by-side assets are part of every landing record run (ci#1661), so
    # --no-side-by-side is never passed here.
    return argv


def build_diff_argv(
    args: argparse.Namespace, baseline: str, out_dir: Path
) -> list[str]:
    """Return the manifest diff argv for this record run."""
    argv = [
        str(MANIFEST_TOOL),
        "diff",
        "--committed",
        baseline,
        "--current",
        args.current,
        "--run-id",
        args.run_id,
        "--markdown",
        str(out_dir / "landing-manifest-diff.md"),
        "--json",
        str(out_dir / "landing-manifest-diff.json"),
    ]
    if args.strict:
        argv.append("--strict")
    return argv


def build_check_argv(args: argparse.Namespace, out_dir: Path) -> list[str]:
    """Return the manifest freshness-check argv for this record run."""
    argv = [
        str(MANIFEST_TOOL),
        "check",
        "--manifest",
        args.current,
        "--worktree",
        args.worktree,
        "--markdown",
        str(out_dir / "landing-manifest-check.md"),
        "--json",
        str(out_dir / "landing-manifest-check.json"),
    ]
    if args.suite:
        argv += ["--suite", args.suite]
    if args.exemptions:
        argv += ["--exemptions", args.exemptions]
    return argv


def _render_summary(
    run_id: str,
    profile: str,
    themes: str,
    plan_text: str,
    diff_md: str,
    check_md: str,
    verdict: str,
    notes: Sequence[str] = (),
) -> str:
    lines = [
        SUMMARY_HEADING,
        "",
        f"- run id: `{run_id}`",
        f"- profile: `{profile}`",
        f"- themes: `{themes}`",
        f"- verdict: **{verdict}**",
    ]
    for note in notes:
        lines.append(f"- {note}")
    lines += ["", "#### Record plan", "", "```json", plan_text.strip()[:4000], "```", ""]
    lines += [diff_md.strip() or "_no manifest diff produced_", ""]
    lines += [check_md.strip() or "_no freshness check produced_", ""]
    return "\n".join(lines)


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    sub = parser.add_subparsers(dest="cmd", required=True)
    p = sub.add_parser("publish", help="plan + manifest diff + freshness check")
    p.add_argument("--worktree", default=".", help="tree the manifest clips resolve against")
    p.add_argument("--committed", default="", help="baseline manifest for the diff")
    p.add_argument("--current", default="", help="clip manifest produced by this run")
    p.add_argument("--suite", default="", help="recorder suite JSON/YAML")
    p.add_argument("--tags", default="", help="comma separated scenario tags filter")
    p.add_argument("--scenario", default="", help="single scenario id filter")
    p.add_argument("--exclude-tags", default="", help="comma separated tags to drop")
    p.add_argument("--profile", default="landing", choices=("integrations", "landing"))
    p.add_argument("--themes", default="dark,light", help="themes to record")
    p.add_argument("--run-id", default="", help="run id stamped into provenance")
    p.add_argument("--exemptions", default="", help="scenario -> reason exemption JSON")
    p.add_argument("--out-dir", default="build", help="artifact output directory")
    p.add_argument("--summary-file", default="", help="also write the summary here")
    p.add_argument("--plan-only", action="store_true", help="skip diff/check (audit run)")
    p.add_argument("--allow-empty", action="store_true", help="tolerate an empty scenario selection")
    p.add_argument("--strict", action="store_true", help="pass --strict to the diff")
    args = parser.parse_args(argv)

    out_dir = Path(args.out_dir)
    out_dir.mkdir(parents=True, exist_ok=True)
    run_id = args.run_id or "manual"

    plan = _run(build_plan_argv(args, out_dir))
    if plan.returncode != 0:
        detail = (plan.stderr or plan.stdout).strip()
        summary = _render_summary(
            run_id,
            args.profile,
            args.themes,
            "{}",
            "",
            "",
            "plan-failed",
            notes=[f"record plan failed: `{detail.splitlines()[-1] if detail else 'unknown'}`"],
        )
        _emit(summary, args.summary_file)
        print(detail, file=sys.stderr)
        return 2

    plan_text = _read(out_dir / "landing-record-plan.json")

    if args.plan_only or not args.current:
        summary = _render_summary(
            run_id,
            args.profile,
            args.themes,
            plan_text,
            "_no clip manifest produced in this run (plan-only invocation)_",
            "",
            "plan-only",
        )
        _emit(summary, args.summary_file)
        return 0

    baseline = args.committed or args.current
    diff = _run(build_diff_argv(args, baseline, out_dir))
    if diff.returncode != 0:
        print((diff.stderr or diff.stdout).strip(), file=sys.stderr)
        return 1

    # The gate must not abort the job before the artifacts are published, so its
    # exit code is captured and surfaced instead of propagated immediately.
    check = _run(build_check_argv(args, out_dir))
    check_text = (check.stdout or check.stderr).strip()
    verdict = "ok" if check.returncode == 0 else "stale"

    notes = []
    if not args.committed:
        notes.append("no committed baseline manifest given; diffed the run manifest against itself")
    if check.returncode != 0:
        notes.append("freshness gate failed: published clip missing, sha256 mismatch, stale provenance or unexempted recordable scenario")

    summary = _render_summary(
        run_id,
        args.profile,
        args.themes,
        plan_text,
        _read(out_dir / "landing-manifest-diff.md"),
        _read(out_dir / "landing-manifest-check.md"),
        verdict,
        notes=notes,
    )
    _emit(summary, args.summary_file)
    if check.returncode != 0:
        print(check_text, file=sys.stderr)
        return 1
    return 0


def _emit(summary: str, summary_file: str) -> None:
    print(summary)
    if summary_file:
        target = Path(summary_file)
        target.parent.mkdir(parents=True, exist_ok=True)
        target.write_text(summary, encoding="utf-8")


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())
