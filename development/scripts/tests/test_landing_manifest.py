#!/usr/bin/env python3
"""No-network self-test of the landing manifest diff/consistency helper (ci#1661).

The private recorder films the Forgejo suite and the multi-app training
scenarios, publishes per-run clips and writes the landing manifest the public
grid consumes. `development/scripts/landing_manifest.py` owns the reviewable
half of that job in the public repository: it classifies every clip as
added/replaced/unchanged/removed against the manifest already on the branch and
verifies that every advertised clip exists with a matching sha256 and has
provenance (or an explicit exemption).

This test pins that behavior hermetically: no token, no network, no sandbox.
"""

import hashlib
import io
import json
import sys
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "development" / "scripts"))
import landing_manifest as lm  # noqa: E402


def clip(path, sha, **extra):
    entry = {
        "scenario": "forgejo_suite",
        "theme": "dark",
        "kind": "clip",
        "path": path,
        "sha256": sha,
        "run_id": "run-1",
        "seconds": 12.5,
        "width": 1280,
        "height": 720,
        "qa": "pass",
    }
    entry.update(extra)
    return entry


class DiffTest(unittest.TestCase):
    def test_classifies_added_replaced_unchanged(self):
        committed = {"clips": [clip("a.mp4", "aaa"), clip("b.mp4", "bbb")]}
        current = {
            "clips": [
                clip("a.mp4", "aaa"),
                clip("b.mp4", "bbb2"),
                clip("c.mp4", "ccc", theme="light"),
            ]
        }
        diff = lm.diff_manifest(committed, current, run_id="run-2")
        statuses = {(row["theme"], row["clip"]): row["status"] for row in diff["clips"]}
        self.assertEqual(statuses[("dark", "a.mp4")], lm.UNCHANGED)
        self.assertEqual(statuses[("dark", "b.mp4")], lm.REPLACED)
        self.assertEqual(statuses[("light", "c.mp4")], lm.ADDED)
        self.assertEqual(
            diff["counts"], {lm.UNCHANGED: 1, lm.REPLACED: 1, lm.ADDED: 1}
        )
        added = [row for row in diff["clips"] if row["status"] == lm.ADDED][0]
        self.assertEqual(added["dimensions"], "1280x720")
        self.assertEqual(added["run_id"], "run-1")
        self.assertEqual(added["seconds"], 12.5)

    def test_unchanged_records_carry_no_churn(self):
        committed = {"clips": [clip("a.mp4", "aaa"), clip("b.mp4", "bbb")]}
        diff = lm.diff_manifest(committed, committed, run_id="run-3")
        self.assertEqual(diff["counts"], {lm.UNCHANGED: 2})

    def test_removed_slots_and_markdown_table(self):
        committed = {"clips": [clip("a.mp4", "aaa"), clip("b.mp4", "bbb")]}
        current = {"clips": [clip("a.mp4", "aaa")]}
        diff = lm.diff_manifest(committed, current, run_id="run-4")
        self.assertEqual(diff["counts"].get(lm.REMOVED), 1)
        md = lm.render_diff_markdown(diff)
        for needle in ("run-4", "a.mp4", "b.mp4", "dimensions", "QA"):
            self.assertIn(needle, md)

    def test_bare_list_manifests(self):
        self.assertEqual(lm.diff_manifest([], [clip("a.mp4", "x")], run_id="r")["counts"], {lm.ADDED: 1})

    def test_dimension_variants(self):
        self.assertEqual(lm.dimensions({"dimensions": {"width": 3, "height": 4}}), "3x4")
        self.assertEqual(lm.dimensions({"resolution": "640x480"}), "640x480")
        self.assertEqual(lm.dimensions({}), "")


class ConsistencyTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)

    def tearDown(self):
        self.tmp.cleanup()

    def write_clip(self, rel, data=b"video"):
        path = self.root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_bytes(data)
        return hashlib.sha256(data).hexdigest()

    def test_ok_when_clips_match_and_themes_cover(self):
        sha_dark = self.write_clip("landing/forgejo-dark.mp4")
        sha_light = self.write_clip("landing/forgejo-light.mp4")
        manifest = {
            "clips": [
                clip("landing/forgejo-dark.mp4", sha_dark),
                clip("landing/forgejo-light.mp4", sha_light, theme="light"),
            ]
        }
        report = lm.check_consistency(manifest, worktree=self.root, suite=["forgejo_suite"])
        self.assertTrue(report["ok"], report["problems"])
        self.assertEqual(report["clips"], 2)

    def test_detects_missing_mismatch_and_provenance(self):
        self.write_clip("landing/forgejo-dark.mp4")
        self.write_clip("landing/nosha.mp4")
        manifest = {
            "clips": [
                clip("landing/forgejo-dark.mp4", "deadbeef"),
                clip("landing/gone.mp4", "cafe"),
                clip("landing/nosha.mp4", ""),
            ]
        }
        report = lm.check_consistency(manifest, worktree=self.root)
        kinds = {problem["kind"] for problem in report["problems"]}
        self.assertFalse(report["ok"])
        self.assertEqual(kinds, {"sha256_mismatch", "missing", "no_provenance"})
        self.assertIn("FAILED", lm.render_check_markdown(report))

    def test_flags_stale_recordable_scenario_unless_exempt(self):
        report = lm.check_consistency({"clips": []}, worktree=self.root, suite=["fresh"])
        self.assertEqual([p["kind"] for p in report["problems"]], ["stale"])
        exempt = lm.check_consistency(
            {"clips": []},
            worktree=self.root,
            suite=["fresh"],
            exemptions={"fresh": "no UI surface yet"},
        )
        self.assertTrue(exempt["ok"])

    def test_flags_missing_theme_and_honours_record_false(self):
        sha = self.write_clip("landing/forgejo-dark.mp4")
        manifest = {"clips": [clip("landing/forgejo-dark.mp4", sha)]}
        report = lm.check_consistency(
            manifest,
            worktree=self.root,
            suite={"scenarios": [{"id": "forgejo_suite"}, {"id": "skipme", "record": False}]},
        )
        self.assertEqual([p["kind"] for p in report["problems"]], ["theme_gap"])
        self.assertEqual(report["recordable"], 1)


class CliTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.root = Path(self.tmp.name)

    def tearDown(self):
        self.tmp.cleanup()

    def run_cli(self, argv):
        out = io.StringIO()
        with redirect_stdout(out):
            code = lm.main(argv)
        return code, out.getvalue()

    def test_diff_cli_writes_markdown_and_json(self):
        committed = self.root / "committed.json"
        committed.write_text(json.dumps({"clips": []}), encoding="utf-8")
        current = self.root / "current.json"
        current.write_text(json.dumps({"clips": [clip("a.mp4", "aaa")]}), encoding="utf-8")
        md, js = self.root / "diff.md", self.root / "diff.json"
        code, stdout = self.run_cli(
            [
                "diff",
                "--committed",
                str(committed),
                "--current",
                str(current),
                "--run-id",
                "r9",
                "--markdown",
                str(md),
                "--json",
                str(js),
            ]
        )
        self.assertEqual(code, 0)
        self.assertIn("r9", md.read_text(encoding="utf-8"))
        self.assertEqual(json.loads(js.read_text(encoding="utf-8"))["counts"], {lm.ADDED: 1})
        self.assertIn("r9", stdout)

    def test_check_cli_exit_codes(self):
        manifest = self.root / "manifest.json"
        manifest.write_text(json.dumps({"clips": []}), encoding="utf-8")
        code, _ = self.run_cli(["check", "--manifest", str(manifest), "--worktree", str(self.root)])
        self.assertEqual(code, 0)
        suite = self.root / "suite.json"
        suite.write_text(json.dumps(["forgejo_suite"]), encoding="utf-8")
        code, stdout = self.run_cli(
            [
                "check",
                "--manifest",
                str(manifest),
                "--worktree",
                str(self.root),
                "--suite",
                str(suite),
            ]
        )
        self.assertEqual(code, 1)
        self.assertIn("stale", stdout)


if __name__ == "__main__":
    unittest.main(verbosity=2)
