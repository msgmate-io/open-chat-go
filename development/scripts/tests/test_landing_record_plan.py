#!/usr/bin/env python3
"""Tests for the deterministic landing record plan (ci#1661).

Runs with the standard library only (``python3 <this file>`` or
``python3 -m unittest``), matching the rest of ``development/scripts/tests``.
"""

from __future__ import annotations

import importlib.util
import json
import unittest
from pathlib import Path

_SCRIPT = Path(__file__).resolve().parents[1] / "landing_record_plan.py"
_spec = importlib.util.spec_from_file_location("landing_record_plan", _SCRIPT)
lrp = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(lrp)

SUITE = {
    "scenarios": [
        {"id": "forgejo-issue-triage", "tags": ["forgejo", "landing"], "recordable": True},
        {"id": "forgejo-pr-review", "tags": ["forgejo", "landing"], "recordable": True},
        {"id": "training-multi-app", "tags": ["training", "landing"], "recordable": True},
        {"id": "internal-only", "tags": ["internal"]},
    ]
}


class LandingRecordPlanTest(unittest.TestCase):
    def test_plan_covers_both_themes_and_side_by_side(self) -> None:
        plan = lrp.build_plan(SUITE, run_id="run-1", profile="landing")
        self.assertEqual(plan["profile"], "landing")
        self.assertEqual(tuple(plan["themes"]), lrp.THEMES)
        self.assertEqual(tuple(lrp.THEMES), ("dark", "light"))
        for scenario in plan["scenarios"]:
            themes = [out["theme"] for out in scenario["outputs"]]
            self.assertEqual(themes, list(lrp.THEMES), scenario["id"])
            for out in scenario["outputs"]:
                self.assertTrue(out["clip"].endswith(lrp.CLIP_SUFFIX), out)
                self.assertTrue(out["side_by_side"].endswith(lrp.SIDE_BY_SIDE_SUFFIX), out)

    def test_matrix_is_flat_and_deterministic(self) -> None:
        plan = lrp.build_plan(SUITE, run_id="run-1", profile="landing")
        matrix = lrp.build_matrix(plan)
        self.assertEqual(len(matrix), len(plan["scenarios"]) * len(lrp.THEMES))
        again = lrp.build_matrix(lrp.build_plan(SUITE, run_id="run-1", profile="landing"))
        self.assertEqual(
            json.dumps(matrix, sort_keys=True), json.dumps(again, sort_keys=True)
        )
        for cell in matrix:
            self.assertEqual(
                sorted(cell), ["clip", "scenario", "side_by_side", "theme"]
            )

    def test_plan_is_order_independent(self) -> None:
        shuffled = {"scenarios": list(reversed(SUITE["scenarios"]))}
        self.assertEqual(
            json.dumps(lrp.build_plan(SUITE, run_id="r", profile="landing"), sort_keys=True),
            json.dumps(lrp.build_plan(shuffled, run_id="r", profile="landing"), sort_keys=True),
        )

    def test_run_id_is_recorded_and_does_not_change_clip_paths(self) -> None:
        one = lrp.build_plan(SUITE, run_id="run-a", profile="landing")
        two = lrp.build_plan(SUITE, run_id="run-b", profile="landing")
        self.assertEqual(one["run_id"], "run-a")
        self.assertEqual(two["run_id"], "run-b")
        self.assertEqual(
            json.dumps(lrp.build_matrix(one), sort_keys=True),
            json.dumps(lrp.build_matrix(two), sort_keys=True),
        )

    def test_tag_filter_narrows_the_plan(self) -> None:
        plan = lrp.build_plan(SUITE, run_id="r", profile="landing", tags=["forgejo"])
        ids = [s["id"] for s in plan["scenarios"]]
        self.assertEqual(ids, ["forgejo-issue-triage", "forgejo-pr-review"])
        self.assertEqual(len(ids), 2 * 1)  # two forgejo scenarios
        # two themes, each with a clip and a side-by-side asset
        self.assertEqual(plan["clip_count"], len(ids) * len(lrp.THEMES) * 2)

    def test_scenario_filter_narrows_the_plan(self) -> None:
        plan = lrp.build_plan(
            SUITE, run_id="r", profile="landing", scenarios=["training-multi-app"]
        )
        self.assertEqual([s["id"] for s in plan["scenarios"]], ["training-multi-app"])

    def test_exclude_tags_are_honoured(self) -> None:
        ids = [e["id"] for e in lrp.select_scenarios(SUITE, exclude_tags=["internal"])]
        self.assertNotIn("internal-only", ids)
        self.assertIn("forgejo-issue-triage", ids)

    def test_select_scenarios_normalises_string_entries(self) -> None:
        suite = {"scenarios": ["plain-scenario"]}
        selected = lrp.select_scenarios(suite)
        self.assertEqual(selected, [{"id": "plain-scenario", "tags": []}])

    def test_clip_paths_are_stable_and_profile_scoped(self) -> None:
        self.assertEqual(
            lrp.clip_path("landing", "forgejo-pr-review", "dark"),
            "landing/forgejo-pr-review/dark" + lrp.CLIP_SUFFIX,
        )
        self.assertEqual(
            lrp.clip_path("landing", "forgejo-pr-review", "dark", side_by_side=True),
            "landing/forgejo-pr-review/dark" + lrp.SIDE_BY_SIDE_SUFFIX,
        )
        self.assertIn(
            "integrations/", lrp.clip_path("integrations", "forgejo-pr-review", "light")
        )

    def test_unknown_theme_is_rejected(self) -> None:
        with self.assertRaises(ValueError):
            lrp.build_plan(SUITE, run_id="r", themes=["sepia"])

    def test_unknown_profile_is_rejected(self) -> None:
        with self.assertRaises(ValueError):
            lrp.build_plan(SUITE, run_id="r", profile="nope")

    def test_plan_is_json_serialisable(self) -> None:
        plan = lrp.build_plan(SUITE, run_id="r", profile="landing")
        self.assertIn('"schema"', json.dumps(plan, sort_keys=True))


if __name__ == "__main__":
    unittest.main(verbosity=2)
