#!/usr/bin/env python3
"""No-Go self-test of the ci#1364 sandbox token-usage envelope and budget.

The private sandbox report used to print token usage for the opencode runtime
only and showed `-` for the native coder, and it never reported prompt-cache
hits. `development/scripts/sandbox_token_usage.py` folds every usage record a
run left behind (opencode session export, backend `messages` dump, or an already
tallied per-run JSON) into one envelope and enforces an optional per-test
budget. This test pins that behavior hermetically: no Go toolchain, no network,
no sandbox.
"""

import json
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "development" / "scripts"))
import sandbox_token_usage as usage  # noqa: E402

# Shape of an opencode session export: one usage object per assistant message.
OPENCODE_EXPORT = {
    "messages": [
        {
            "role": "assistant",
            "usage": {
                "prompt_tokens": 1200,
                "cached_tokens": 900,
                "completion_tokens": 200,
                "total_tokens": 1400,
            },
        },
        {
            "role": "assistant",
            "usage": {
                "prompt_tokens": 3000,
                "prompt_tokens_details": {"cached_tokens": 2400},
                "completion_tokens": 400,
                "completion_tokens_details": {"reasoning_tokens": 120},
                "total_tokens": 3400,
                "tool_calls": [{"name": "read"}, {"name": "write"}],
            },
        },
    ],
    "model_calls": 2,
}


class EnvelopeTest(unittest.TestCase):
    def test_folds_every_usage_record(self):
        envelope = usage.build_envelope([OPENCODE_EXPORT])
        self.assertTrue(envelope["available"])
        self.assertEqual(envelope["prompt_tokens"], 4200)
        self.assertEqual(envelope["cached_tokens"], 3300)
        self.assertEqual(envelope["completion_tokens"], 600)
        self.assertEqual(envelope["reasoning_tokens"], 120)
        self.assertEqual(envelope["total_tokens"], 4800)
        self.assertEqual(envelope["model_calls"], 2)
        self.assertEqual(envelope["tool_calls"], 2)
        # Cache-hit ratio is derived, never reported by the provider.
        self.assertEqual(envelope["cache_hit_ratio"], round(3300 / 4200, 4))

    def test_opencode_session_shape(self):
        doc = {"sessions": [{"tokens": {"input": 1000, "output": 100,
                                        "reasoning": 20,
                                        "cache": {"read": 800, "write": 50}}}]}
        envelope = usage.build_envelope([doc])
        self.assertEqual(envelope["prompt_tokens"], 1000)
        self.assertEqual(envelope["cached_tokens"], 800)
        self.assertEqual(envelope["completion_tokens"], 100)
        self.assertEqual(envelope["reasoning_tokens"], 20)
        self.assertEqual(envelope["cache_hit_ratio"], 0.8)
        self.assertEqual(envelope["model_calls"], 1)

    def test_backend_messages_shape(self):
        doc = {
            "messages": [
                {
                    "meta_data": {
                        "token_usage": {
                            "prompt_tokens": 500,
                            "completion_tokens": 50,
                            "total_tokens": 550,
                            "prompt_tokens_details": {"cached_tokens": 500},
                        }
                    }
                }
            ]
        }
        envelope = usage.build_envelope([doc])
        self.assertTrue(envelope["available"])
        self.assertEqual(envelope["cache_hit_ratio"], 1.0)
        self.assertEqual(
            usage.format_cell(envelope),
            "in:500 cached:500 (100%) out:50 think:0 total:550 calls:1 tools:0",
        )

    def test_missing_usage_degrades_to_dash(self):
        envelope = usage.build_envelope([])
        self.assertFalse(envelope["available"])
        self.assertEqual(usage.format_cell(envelope), "-")
        # An unreadable artefact must not crash the report either.
        with tempfile.TemporaryDirectory() as tmp:
            broken = Path(tmp) / "broken.json"
            broken.write_text("{not json", encoding="utf-8")
            self.assertEqual(usage.format_cell(usage.build_envelope(
                usage._load_docs([str(broken)]))), "-")

    def test_nested_details_are_not_counted_twice(self):
        record = {"usage": {"prompt_tokens": 10, "completion_tokens": 1,
                            "prompt_tokens_details": {"cached_tokens": 10}}}
        envelope = usage.build_envelope([record])
        self.assertEqual(envelope["model_calls"], 1)
        self.assertEqual(envelope["cached_tokens"], 10)

    def test_cached_never_exceeds_prompt(self):
        envelope = usage.build_envelope([{"usage": {"prompt_tokens": 10,
                                                  "cached_tokens": 99,
                                                  "completion_tokens": 1}}])
        self.assertEqual(envelope["cached_tokens"], 10)
        self.assertEqual(envelope["cache_hit_ratio"], 1.0)


class BudgetTest(unittest.TestCase):
    def _write(self, tmp, doc, budget):
        usages = Path(tmp) / "usage.json"
        usages.write_text(json.dumps(doc), encoding="utf-8")
        limits = Path(tmp) / "budget.json"
        limits.write_text(json.dumps(budget), encoding="utf-8")
        return str(usages), str(limits)

    def test_exceeded_in_fail_mode_exits_three(self):
        doc = {"messages": [{"usage": {"prompt_tokens": 100,
                                      "completion_tokens": 900,
                                      "total_tokens": 1000}}]}
        with tempfile.TemporaryDirectory() as tmp:
            usages, budget = self._write(
                tmp, doc, {"max_total_tokens": 500, "max_prompt_tokens": 50,
                           "mode": "fail"})
            code = usage.main(["--usage", usages, "--budget", budget,
                               "--test", "budget_case", "--json"])
        self.assertEqual(code, usage.EXIT_BUDGET_EXCEEDED)

    def test_warn_mode_stays_green(self):
        envelope = usage.build_envelope([{"usage": {"prompt_tokens": 1,
                                                  "completion_tokens": 99,
                                                  "total_tokens": 100}}])
        verdict = usage.check_budget(envelope, {"mode": "warn",
                                               "limits": {"total_tokens": 10}})
        self.assertTrue(verdict["exceeded"])
        self.assertEqual(verdict["mode"], "warn")
        self.assertIn("total_tokens 100 exceeds the budget of 10",
                      verdict["violations"][0])

    def test_budget_without_usage_is_a_violation_not_a_crash(self):
        envelope = usage.build_envelope([])
        verdict = usage.check_budget(envelope, {"mode": "warn",
                                               "limits": {"total_tokens": 10}})
        self.assertTrue(verdict["declared"])
        self.assertTrue(verdict["violations"])

    def test_budget_without_limits_is_not_declared(self):
        self.assertIsNone(usage.load_budget(""))
        envelope = usage.build_envelope([OPENCODE_EXPORT])
        verdict = usage.check_budget(envelope, {"mode": "warn", "limits": {}})
        self.assertFalse(verdict["declared"])
        self.assertFalse(verdict["exceeded"])

    def test_unknown_mode_is_rejected(self):
        with tempfile.TemporaryDirectory() as tmp:
            limits = Path(tmp) / "budget.json"
            limits.write_text(json.dumps({"mode": "explode"}), encoding="utf-8")
            with self.assertRaises(SystemExit):
                usage.load_budget(str(limits))


class CommandLineTest(unittest.TestCase):
    def test_default_output_is_the_matrix_cell(self):
        with tempfile.TemporaryDirectory() as tmp:
            usages = Path(tmp) / "usage.json"
            usages.write_text(json.dumps(OPENCODE_EXPORT), encoding="utf-8")
            self.assertEqual(usage.main(["--usage", str(usages)]), 0)

    def test_json_output_carries_the_envelope_and_budget_verdict(self):
        with tempfile.TemporaryDirectory() as tmp:
            usages = Path(tmp) / "usage.json"
            usages.write_text(json.dumps(OPENCODE_EXPORT), encoding="utf-8")
            budget = Path(tmp) / "budget.json"
            budget.write_text(json.dumps({"max_total_tokens": 10}), encoding="utf-8")
            code = usage.main(["--usage", str(usages), "--budget", str(budget),
                               "--json"])
        self.assertEqual(code, 0)

    def test_no_usage_arguments_prints_dash(self):
        self.assertEqual(usage.main([]), 0)

    def test_results_dir_is_discovered_for_every_runtime(self):
        """`--results-dir` folds whatever <test>.*json the run left behind."""
        native = {  # a backend `messages` dump, as the native coder writes it
            "messages": [{"meta_data": {"token_usage": {
                "prompt_tokens": 700, "cached_tokens": 500,
                "completion_tokens": 70, "total_tokens": 770}}}],
        }
        with tempfile.TemporaryDirectory() as tmp:
            results = Path(tmp)
            (results / "native_case.messages.json").write_text(
                json.dumps(native), encoding="utf-8")
            (results / "native_case.tokens.json").write_text(
                json.dumps(OPENCODE_EXPORT), encoding="utf-8")
            # A previously published envelope must not be folded into itself.
            (results / "native_case.usage.json").write_text(
                json.dumps({"total_tokens": 999999}), encoding="utf-8")
            # Another test's artefacts are never picked up.
            (results / "other_case.tokens.json").write_text(
                json.dumps(OPENCODE_EXPORT), encoding="utf-8")
            paths = usage.discover_usage_paths(str(results), "native_case")
        self.assertEqual([Path(p).name for p in paths],
                         ["native_case.messages.json", "native_case.tokens.json"])

    def test_missing_results_dir_discovery_is_empty(self):
        self.assertEqual(usage.discover_usage_paths("/nonexistent-sandbox-results", "x"), [])

    def test_write_publishes_the_per_run_json(self):
        with tempfile.TemporaryDirectory() as tmp:
            results = Path(tmp)
            (results / "case.tokens.json").write_text(
                json.dumps(OPENCODE_EXPORT), encoding="utf-8")
            out = results / "case.usage.json"
            code = usage.main(["--results-dir", str(results), "--test", "case",
                               "--write", str(out)])
            self.assertEqual(code, 0)
            payload = json.loads(out.read_text(encoding="utf-8"))
        self.assertTrue(payload["available"])
        self.assertEqual(payload["prompt_tokens"], 4200)
        self.assertIn("budget", payload)

    def test_budget_dir_finds_the_expectation_file_and_its_alias(self):
        with tempfile.TemporaryDirectory() as tmp:
            case_dir = Path(tmp) / "case"
            case_dir.mkdir()
            (case_dir / "budget.json").write_text(
                json.dumps({"max_total_tokens": 10, "mode": "fail"}), encoding="utf-8")
            alias_dir = Path(tmp) / "alias"
            alias_dir.mkdir()
            (alias_dir / "token_budget.json").write_text(
                json.dumps({"max_total_tokens": 10}), encoding="utf-8")
            self.assertTrue(usage.find_budget(tmp, "case").endswith("case/budget.json"))
            self.assertTrue(usage.find_budget(tmp, "alias").endswith("alias/token_budget.json"))
            self.assertEqual(usage.find_budget(tmp, "undeclared"), "")
            results = Path(tmp) / "results"
            results.mkdir()
            (results / "case.tokens.json").write_text(
                json.dumps(OPENCODE_EXPORT), encoding="utf-8")
            code = usage.main(["--results-dir", str(results), "--test", "case",
                               "--budget-dir", tmp])
        self.assertEqual(code, usage.EXIT_BUDGET_EXCEEDED)

    def test_markdown_cell_rendering_has_no_dashes_or_nulls(self):
        envelope = usage.build_envelope([OPENCODE_EXPORT])
        self.assertNotIn("-", usage.format_cell(envelope, "<br/>"))
        self.assertEqual(usage.format_cell(usage.build_envelope([]), "<br/>"), "-")


if __name__ == "__main__":
    unittest.main(verbosity=2)
