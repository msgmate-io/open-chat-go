#!/usr/bin/env python3
"""Hermetic self-test of the landing grid provenance enricher (ci#1660).

``development/scripts/landing_grid_provenance.py`` adds the panel/health/
provenance block that the simulation grid needs in order to render two-app
recordings as a labelled two-panel preview and to mark (or hide) stale,
degraded or missing clips.

These tests pin the contract with inline fixtures only - no network, no video
tooling, no published bundle - so they run in the lightweight PR CI.
"""

import json
import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "development" / "scripts"))

import landing_grid_provenance as prov  # noqa: E402


FORGEJO_TILE = {
    "id": "forgejo-issue-dark",
    "path": "assets/simulations/forgejo-issue-dark.mp4",
    "scenario": "forgejo-issue",
    "kind": "video",
    "title": "Forgejo issue wakes the coding agent",
    "description": "alice mentions the bot on an issue",
}

SINGLE_TILE = {
    "id": "shell-dark",
    "path": "assets/simulations/shell-dark.mp4",
    "scenario": "shell",
    "kind": "video",
    "title": "Sandbox shell workflow",
    "description": "A shell command runs in the sandbox.",
}


def manifest(*tiles, pairs=None):
    return {"generated": "test", "tiles": list(tiles), "pairs": pairs or []}


class PanelLayoutTest(unittest.TestCase):
    def test_single_actor_tile_stays_single_panel(self):
        self.assertFalse(prov.is_two_app("shell"))
        self.assertEqual(
            prov.panels_for("shell"),
            [{"side": "single", "label": None, "width": 1.0}],
        )

    def test_forgejo_scenario_is_two_app(self):
        self.assertTrue(prov.is_two_app("forgejo-issue"))
        self.assertTrue(prov.is_two_app("forgejo-review"))

    def test_two_app_panels_are_labelled_left_and_right(self):
        panels = prov.panels_for("forgejo-issue")
        self.assertEqual([panel["side"] for panel in panels], ["left", "right"])
        self.assertEqual(panels[0]["label"], "Open-Chat")
        self.assertEqual(panels[1]["label"], "Forgejo")
        self.assertAlmostEqual(sum(panel["width"] for panel in panels), 1.0)


class DescriptionTest(unittest.TestCase):
    def test_two_app_description_names_both_sides_and_actions(self):
        text = prov.describe_two_app("forgejo-issue", "Forgejo issue")
        self.assertIn("Open-Chat on the left", text)
        self.assertIn("Forgejo on the right", text)
        self.assertIn("pull request", text)

    def test_single_actor_description_is_not_rewritten(self):
        self.assertIsNone(prov.describe_two_app("shell", "Sandbox shell"))


class HealthTest(unittest.TestCase):
    def test_healthy_clip(self):
        health = prov.health_for(asset_present=True)
        self.assertEqual(health["state"], "ok")
        self.assertFalse(health["degraded"])
        self.assertFalse(health["hide_media"])
        self.assertTrue(health["usable"])

    def test_missing_asset_is_marked_and_hidden(self):
        health = prov.health_for(asset_present=False)
        self.assertEqual(health["state"], "missing")
        self.assertTrue(health["hide_media"])
        self.assertFalse(health["usable"])
        self.assertTrue(health["reasons"])

    def test_declared_degradation_is_surfaced(self):
        health = prov.health_for(
            asset_present=True, provenance={"degraded": "frozen frame after 00:12"}
        )
        self.assertEqual(health["state"], "degraded")
        self.assertTrue(health["degraded"])
        self.assertFalse(health["hide_media"])
        self.assertIn("frozen frame after 00:12", health["reasons"])

    def test_missing_asset_wins_over_degradation(self):
        health = prov.health_for(asset_present=False, provenance={"degraded": True})
        self.assertEqual(health["state"], "missing")
        self.assertEqual(len(health["reasons"]), 2)


class ProvenanceTest(unittest.TestCase):
    def test_known_fields_only(self):
        data = prov.provenance_for(
            "forgejo-issue",
            {
                "run_id": "run-42",
                "recorded_at": "2024-05-01T10:00:00Z",
                "provider": "openai",
                "model": "gpt-4o",
                "image": "openchat/ci:1.2.3",
                "duration_seconds": 63.4,
                "themes": ["dark", "light", "dark"],
                "unrelated": "ignored",
            },
        )
        self.assertTrue(data["available"])
        self.assertEqual(data["run_id"], "run-42")
        self.assertEqual(data["themes"], ["dark", "light"])
        self.assertNotIn("unrelated", data)

    def test_absent_provenance_is_reported_as_unavailable(self):
        data = prov.provenance_for("shell")
        self.assertFalse(data["available"])
        self.assertEqual(data["scenario"], "shell")
        self.assertNotIn("run_id", data)


class EnrichManifestTest(unittest.TestCase):
    def setUp(self):
        self.records = [
            {
                "scenarios": ["forgejo-issue"],
                "run_id": "run-7",
                "recorded_at": "2024-05-01T10:00:00Z",
                "degraded": "frozen frame",
                "themes": ["dark", "light"],
            }
        ]

    def test_two_app_tile_gets_panels_health_and_provenance(self):
        out = prov.enrich_manifest(
            manifest(FORGEJO_TILE, SINGLE_TILE), provenance_records=self.records
        )
        forgejo, single = out["tiles"]
        self.assertTrue(forgejo["two_app"])
        self.assertEqual(len(forgejo["panels"]), 2)
        self.assertEqual(forgejo["health"]["state"], "degraded")
        self.assertEqual(forgejo["provenance"]["run_id"], "run-7")
        self.assertIn("Open-Chat on the left", forgejo["description"])
        # ... while the single-actor tile keeps its own description and one panel
        self.assertFalse(single["two_app"])
        self.assertEqual(len(single["panels"]), 1)
        self.assertEqual(single["description"], SINGLE_TILE["description"])
        self.assertEqual(single["health"]["state"], "ok")
        self.assertEqual(out["summary"]["two_app"], 1)
        self.assertEqual(out["summary"]["degraded"], 1)

    def test_missing_asset_is_marked_not_dropped(self):
        out = prov.enrich_manifest(
            manifest(FORGEJO_TILE),
            provenance_records=self.records,
            missing_assets=[FORGEJO_TILE["path"]],
        )
        tile = out["tiles"][0]
        self.assertEqual(tile["health"]["state"], "missing")
        self.assertTrue(tile["health"]["hide_media"])
        self.assertEqual(out["summary"]["missing"], 1)

    def test_unknown_manifest_keys_pass_through(self):
        raw = manifest(SINGLE_TILE)
        raw["generated"] = "2024-05-01"
        raw["extra"] = {"keep": True}
        out = prov.enrich_manifest(raw)
        self.assertEqual(out["generated"], "2024-05-01")
        self.assertEqual(out["extra"], {"keep": True})

    def test_enrichment_is_deterministic(self):
        first = prov.enrich_manifest(manifest(FORGEJO_TILE), provenance_records=self.records)
        second = prov.enrich_manifest(manifest(FORGEJO_TILE), provenance_records=self.records)
        self.assertEqual(
            json.dumps(first, sort_keys=True), json.dumps(second, sort_keys=True)
        )


if __name__ == "__main__":  # pragma: no cover
    unittest.main()
