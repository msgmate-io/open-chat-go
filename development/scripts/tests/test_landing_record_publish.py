#!/usr/bin/env python3
"""Tests for the landing record publish entrypoint (ci#1661).

Runs with the standard library only (no pytest dependency in CI):

    python3 -m unittest development.scripts.tests.test_landing_record_publish -v
"""

from __future__ import annotations

import importlib.util
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
SCRIPTS = ROOT / "development" / "scripts"


def _load(name: str, path: Path):
    spec = importlib.util.spec_from_file_location(name, path)
    module = importlib.util.module_from_spec(spec)
    assert spec.loader is not None
    sys.modules[name] = module
    spec.loader.exec_module(module)
    return module


PUBLISH = _load("landing_record_publish", SCRIPTS / "landing_record_publish.py")


def _args(**overrides):
    base = dict(
        suite="",
        tags="",
        scenario="",
        exclude_tags="",
        profile="landing",
        themes="dark,light",
        run_id="run-1",
        worktree=".",
        current="",
        committed="",
        exemptions="",
        strict=False,
    )
    base.update(overrides)
    return type("Args", (), base)


class PlanArgvTests(unittest.TestCase):
    def test_plan_defaults_to_both_themes_and_landing_profile(self):
        argv = PUBLISH.build_plan_argv(_args(), Path("build"))
        self.assertIn("--themes", argv)
        self.assertEqual(argv[argv.index("--themes") + 1], "dark,light")
        self.assertEqual(argv[argv.index("--profile") + 1], "landing")
        self.assertNotIn("--no-side-by-side", argv)
        self.assertIn("build/landing-record-plan.json", argv)
        self.assertIn("build/landing-record-matrix.json", argv)

    def test_plan_passes_tag_and_scenario_narrowing(self):
        argv = PUBLISH.build_plan_argv(
            _args(tags="forgejo,multi-actor", scenario="coding-fix"), Path("build")
        )
        self.assertEqual(argv[argv.index("--tags") + 1], "forgejo,multi-actor")
        self.assertEqual(argv[argv.index("--scenario") + 1], "coding-fix")

    def test_plan_forwards_exclude_tags(self):
        argv = PUBLISH.build_plan_argv(_args(exclude_tags="slow"), Path("build"))
        self.assertEqual(argv[argv.index("--exclude-tags") + 1], "slow")

    def test_plan_omits_empty_filters(self):
        argv = PUBLISH.build_plan_argv(_args(), Path("build"))
        for flag in ("--tags", "--scenario", "--exclude-tags", "--suite"):
            self.assertNotIn(flag, argv)

    def test_plan_forwards_suite(self):
        argv = PUBLISH.build_plan_argv(_args(suite="landing/suite.yaml"), Path("build"))
        self.assertEqual(argv[argv.index("--suite") + 1], "landing/suite.yaml")


class DiffArgvTests(unittest.TestCase):
    def test_diff_uses_committed_baseline_and_run_id(self):
        argv = PUBLISH.build_diff_argv(
            _args(current="build/clips.json"),
            "development/reports/landing-grid-manifest-ci-1656.json",
            Path("build"),
        )
        self.assertEqual(
            argv[argv.index("--committed") + 1],
            "development/reports/landing-grid-manifest-ci-1656.json",
        )
        self.assertEqual(argv[argv.index("--current") + 1], "build/clips.json")
        self.assertEqual(argv[argv.index("--run-id") + 1], "run-1")
        self.assertIn("build/landing-manifest-diff.md", argv)
        self.assertIn("build/landing-manifest-diff.json", argv)
        self.assertNotIn("--strict", argv)

    def test_diff_strict_is_opt_in(self):
        argv = PUBLISH.build_diff_argv(
            _args(current="c.json", strict=True), "b.json", Path("build")
        )
        self.assertIn("--strict", argv)


class CheckArgvTests(unittest.TestCase):
    def test_check_verifies_manifest_against_worktree(self):
        argv = PUBLISH.build_check_argv(_args(current="build/clips.json"), Path("build"))
        self.assertEqual(argv[argv.index("--manifest") + 1], "build/clips.json")
        self.assertEqual(argv[argv.index("--worktree") + 1], ".")
        self.assertIn("build/landing-manifest-check.md", argv)
        self.assertIn("build/landing-manifest-check.json", argv)

    def test_check_forwards_suite_and_exemptions(self):
        argv = PUBLISH.build_check_argv(
            _args(suite="s.yaml", exemptions="exempt.json", current="c.json"),
            Path("build"),
        )
        self.assertEqual(argv[argv.index("--suite") + 1], "s.yaml")
        self.assertEqual(argv[argv.index("--exemptions") + 1], "exempt.json")


class SummaryRenderTests(unittest.TestCase):
    def test_summary_reports_run_id_profile_themes_and_verdict(self):
        text = PUBLISH._render_summary(
            "run-7",
            "landing",
            "dark,light",
            '{"scenarios": []}',
            "diff body",
            "check body",
            "stale",
            notes=["gate failed"],
        )
        self.assertIn("run-7", text)
        self.assertIn("`landing`", text)
        self.assertIn("`dark,light`", text)
        self.assertIn("**stale**", text)
        self.assertIn("gate failed", text)
        # the manifest diff + check must both be part of the published summary
        self.assertIn("diff body", text)
        self.assertIn("check body", text)

    def test_summary_marks_plan_only_runs(self):
        text = PUBLISH._render_summary(
            "r", "landing", "dark,light", "{}", "", "", "plan-only"
        )
        self.assertIn("**plan-only**", text)
        self.assertIn("no manifest diff produced", text)

    def test_summary_plan_failure_includes_reason(self):
        text = PUBLISH._render_summary(
            "r", "landing", "dark,light", "{}", "", "", "plan-failed",
            notes=["record plan failed: `boom`"],
        )
        self.assertIn("**plan-failed**", text)
        self.assertIn("boom", text)


class MainFlowTests(unittest.TestCase):
    def test_plan_only_run_writes_summary_and_succeeds(self):
        import contextlib
        import io
        import tempfile

        with tempfile.TemporaryDirectory() as tmp:
            out = Path(tmp) / "build"
            summary = Path(tmp) / "summary.md"
            with contextlib.redirect_stdout(io.StringIO()):
                rc = PUBLISH.main(
                    [
                        "publish",
                        "--run-id",
                        "run-plan",
                        "--plan-only",
                        "--out-dir",
                        str(out),
                        "--summary-file",
                        str(summary),
                    ]
                )
            self.assertEqual(rc, 0)
            text = summary.read_text(encoding="utf-8")
            self.assertIn("run-plan", text)
            self.assertIn("plan-only", text)


if __name__ == "__main__":  # pragma: no cover
    unittest.main()
