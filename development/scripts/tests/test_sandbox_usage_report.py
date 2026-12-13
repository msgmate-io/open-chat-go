#!/usr/bin/env python3
"""Unit tests for the sandbox token-usage collector (ci#1364).

Runs with the stdlib only: ``python3 -m unittest <this file> -v``.
"""

from __future__ import annotations

import io
import json
import sys
import tempfile
import unittest
from contextlib import redirect_stdout
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[2]))

from development.scripts import sandbox_usage_report as report  # noqa: E402


class UsageReportTest(unittest.TestCase):
    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.root = Path(self._tmp.name)

    def tearDown(self) -> None:
        self._tmp.cleanup()

    # --- helpers -----------------------------------------------------------
    def write(self, path: Path, payload) -> Path:
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text(
            payload if isinstance(payload, str) else json.dumps(payload), encoding="utf-8"
        )
        return path

    # --- no usage available ------------------------------------------------
    def test_no_usage_available_never_crashes(self) -> None:
        usage = report.collect(self.root, "no_such_test")
        self.assertFalse(usage.available)
        self.assertIsNone(usage.cache_hit_ratio)
        self.assertTrue(report.render_cell(usage).startswith("tokens n/a"))
        result = report.evaluate(self.root, "no_such_test", None)
        self.assertFalse(result["failed"])
        self.assertEqual(result["violations"], [])

    def test_corrupt_json_is_tolerated(self) -> None:
        self.write(self.root / "broken.usage.json", "{not json")
        self.assertFalse(report.collect(self.root, "broken").available)

    def test_partial_envelope_renders_placeholder(self) -> None:
        self.write(self.root / "partial.usage.json", {"usage": {"prompt_tokens": 100}})
        cell = report.render_cell(report.collect(self.root, "partial"))
        self.assertIn("prompt 100", cell)
        self.assertIn("cached n/a (n/a)", cell)

    # --- native / opencode normalisation -----------------------------------
    def test_native_envelope_normalised(self) -> None:
        self.write(
            self.root / "native.usage.json",
            {
                "usage": {
                    "prompt_tokens": 12000,
                    "cached_tokens": 9000,
                    "completion_tokens": 800,
                    "reasoning_tokens": 200,
                },
                "model_calls": 4,
                "tool_calls": 7,
            },
        )
        usage = report.collect(self.root, "native")
        self.assertEqual(
            (usage.prompt, usage.cached, usage.completion, usage.reasoning),
            (12000, 9000, 800, 200),
        )
        self.assertEqual(usage.total, 12800)
        self.assertEqual((usage.model_calls, usage.tool_calls), (4, 7))
        self.assertAlmostEqual(usage.cache_hit_ratio or 0.0, 0.75, places=4)
        cell = report.render_cell(usage)
        self.assertIn("prompt 12,000", cell)
        self.assertIn("cached 9,000 (75%)", cell)
        self.assertIn("completion 800", cell)

    def test_opencode_session_export_summed(self) -> None:
        self.write(
            self.root / "opencode.tokens.json",
            {
                "session_export": {
                    "messages": [
                        {"info": {"role": "user", "tokens": {}}},
                        {
                            "info": {
                                "role": "assistant",
                                "tokens": {"input": 1000, "output": 50, "cache": {"read": 400}},
                                "parts": [{"type": "tool"}, {"type": "text"}],
                            },
                        },
                        {
                            "info": {
                                "role": "assistant",
                                "tokens": {"input": 500, "output": 25, "cache": {"read": 100}},
                                "parts": [{"type": "tool"}],
                            },
                        },
                    ]
                }
            },
        )
        usage = report.collect(self.root, "opencode")
        self.assertEqual((usage.prompt, usage.cached, usage.completion), (1500, 500, 75))
        self.assertEqual((usage.model_calls, usage.tool_calls), (2, 2))
        self.assertEqual(usage.source, "opencode-session")

    def test_tsv_tag_fallback(self) -> None:
        usage = report.collect(Path("/nonexistent"), "fallback", "in:1200 out:340")
        self.assertEqual((usage.prompt, usage.completion, usage.total), (1200, 340, 1540))
        self.assertTrue(usage.available)

    # --- budgets -----------------------------------------------------------
    def test_budget_warn_vs_fail(self) -> None:
        self.write(self.root / "spendy.usage.json", {"usage": {"prompt_tokens": 50000, "cached_tokens": 100}})
        budget = self.write(
            self.root / "budget.json", {"prompt_tokens_max": 20000, "on_exceed": "warn"}
        )
        result = report.evaluate(self.root, "spendy", None)
        self.assertTrue(result["violations"])
        self.assertFalse(result["failed"])

        self.write(
            budget,
            {
                "prompt_tokens_max": 20000,
                "cache_hit_ratio_min": 0.5,
                "on_exceed": "fail",
            },
        )
        result = report.evaluate(self.root, "spendy", None)
        self.assertTrue(result["failed"])
        self.assertTrue(
            any("prompt tokens 50000 exceed prompt_tokens_max=20000" in v for v in result["violations"])
        )
        self.assertTrue(any("cache_hit_ratio" in v for v in result["violations"]))

    def test_budget_from_test_dir(self) -> None:
        artifacts = self.root / "artifacts"
        self.write(artifacts / "t.usage.json", {"usage": {"prompt_tokens": 10, "completion_tokens": 5000}})
        test_dir = self.root / "t"
        self.write(test_dir / "budget.json", {"completion_tokens_max": 1000, "on_exceed": "fail"})
        self.assertTrue(report.evaluate(artifacts, "t", test_dir)["failed"])
        self.assertFalse(report.evaluate(artifacts, "t", None)["failed"])

    # --- CLI ---------------------------------------------------------------
    def test_cli_cell_and_check_all(self) -> None:
        artifact = self.root / "results" / "artifact"
        self.write(artifact / "demo.tsv", "demo\tpassed\t\t12s\tmodel\tin:100 out:20\n")
        self.write(
            artifact / "demo.usage.json",
            {"usage": {"prompt_tokens": 100, "cached_tokens": 50, "completion_tokens": 20}},
        )
        self.assertEqual(report.main(["check-all", "--results-dir", str(self.root / "results")]), 0)

        buffer = io.StringIO()
        with redirect_stdout(buffer):
            code = report.main(["cell", "--artifact-dir", str(artifact), "--name", "demo"])
        self.assertEqual(code, 0)
        self.assertIn("cached 50 (50%)", buffer.getvalue())

        self.write(artifact / "budget.json", {"prompt_tokens_max": 10, "on_exceed": "fail"})
        self.assertEqual(report.main(["check-all", "--results-dir", str(self.root / "results")]), 1)


if __name__ == "__main__":
    unittest.main()
