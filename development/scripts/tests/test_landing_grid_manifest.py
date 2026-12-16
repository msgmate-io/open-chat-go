#!/usr/bin/env python3
"""Hermetic self-test of the landing grid manifest extractor (ci#1656).

The published simulation grid has no manifest file of its own: the tiles are
whatever ``frontend/components/PreviewExamples.tsx`` imports from
``assets/simulations``. ``development/scripts/landing_grid_manifest.py`` derives
the audit manifest from that component so ``landing_grid_audit.py`` can QA the
grid that actually ships.

These tests pin the extraction rules with inline fixtures only - no subrepo
checkout, no ffmpeg, no network - so they run in the lightweight PR CI.
"""

import json
import sys
import tempfile
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "development" / "scripts"))

import landing_grid_manifest as grid  # noqa: E402


SAMPLE_SOURCE = """
import React from "react";
import codingFixDarkClip from "../assets/simulations/coding-fix-dark.mp4";
import codingFixLightClip from "../assets/simulations/coding-fix-light.mp4";
import codingFixDarkPoster from "../assets/simulations/coding-fix-dark.poster.jpg";
import forgejoReviewDark1 from "../assets/simulations/forgejo-review-dark-stage-1.jpg";
import forgejoReviewDark2 from "../assets/simulations/forgejo-review-dark-stage-2.jpg";
import forgejoReviewLight1 from "../assets/simulations/forgejo-review-light-stage-1.jpg";
import forgejoReviewLight2 from "../assets/simulations/forgejo-review-light-stage-2.jpg";
import forgejoReviewDarkBeat from "../assets/simulations/forgejo-review-dark-beat-2.mp4";
import forgejoReviewLightBeat from "../assets/simulations/forgejo-review-light-beat-2.mp4";
import shellDark from "../assets/simulations/shell-dark.mp4";
import logo from "../assets/logo.svg";
import styles from "./PreviewExamples.module.css";
"""


class ClassifyTest(unittest.TestCase):
    def test_plain_video(self):
        self.assertEqual(
            grid.classify("shell-dark.mp4"),
            ("shell", "dark", None, None, "video"),
        )

    def test_light_video_without_scenario_suffix_guess(self):
        self.assertEqual(
            grid.classify("msgmate-coder-bash-light.mp4"),
            ("msgmate-coder-bash", "light", None, None, "video"),
        )

    def test_stage_still_keeps_theme(self):
        self.assertEqual(
            grid.classify("forgejo-review-dark-stage-2.jpg"),
            ("forgejo-review", "dark", 2, None, "still"),
        )

    def test_beat_clip_keeps_theme(self):
        self.assertEqual(
            grid.classify("forgejo-review-light-beat-3.mp4"),
            ("forgejo-review", "light", None, 3, "video"),
        )

    def test_poster_is_not_a_still(self):
        scenario, theme, stage, beat, kind = grid.classify("coding-fix-dark.poster.jpg")
        self.assertEqual((scenario, theme, stage, beat), ("coding-fix", "dark", None, None))
        self.assertEqual(kind, "poster")

    def test_unthemed_asset_has_no_theme(self):
        self.assertEqual(
            grid.classify("memory.mp4"),
            ("memory", None, None, None, "video"),
        )


class ParseSourceTest(unittest.TestCase):
    def setUp(self):
        self.tiles = grid.parse_source(SAMPLE_SOURCE)
        self.by_id = {tile.id: tile for tile in self.tiles}

    def test_only_simulation_imports_become_tiles(self):
        self.assertNotIn("logo", self.by_id)
        self.assertTrue(all(tile.path.startswith("assets/simulations/") for tile in self.tiles))

    def test_tile_id_strips_the_asset_suffix(self):
        self.assertIn("coding-fix-dark", self.by_id)
        self.assertIn("coding-fix-dark.poster", self.by_id)
        self.assertIn("forgejo-review-dark-stage-1", self.by_id)

    def test_package_imports_are_ignored(self):
        self.assertNotIn("React", self.by_id)
        self.assertNotIn("styles", self.by_id)

    def test_beat_tile_symbol_and_scenario(self):
        tile = self.by_id["forgejo-review-light-beat-2"]
        self.assertEqual(tile.symbol, "forgejoReviewLightBeat")
        self.assertEqual(tile.scenario, "forgejo-review")
        self.assertEqual(tile.theme, "light")
        self.assertEqual(tile.beat, 2)

    def test_duplicate_imports_are_collapsed(self):
        source = (
            'import a from "../assets/simulations/shell-dark.mp4";\n'
            'import b from "../assets/simulations/shell-dark.mp4";\n'
        )
        tiles = grid.parse_source(source)
        self.assertEqual([tile.id for tile in tiles], ["shell-dark"])


class PairTilesTest(unittest.TestCase):
    def test_dark_and_light_fold_into_one_pair(self):
        tiles = grid.parse_source(SAMPLE_SOURCE)
        pairs, unpaired = grid.pair_tiles(tiles)
        scenarios = {pair["scenario"]: pair for pair in pairs}
        self.assertEqual(scenarios["coding-fix"]["dark"], "coding-fix-dark")
        self.assertEqual(scenarios["coding-fix"]["light"], "coding-fix-light")
        self.assertEqual(scenarios["forgejo-review"]["beat"], 2)
        self.assertEqual(scenarios["forgejo-review"]["dark"], "forgejo-review-dark-beat-2")

    def test_missing_theme_is_reported_unpaired(self):
        tiles = grid.parse_source(SAMPLE_SOURCE)
        _, unpaired = grid.pair_tiles(tiles)
        shells = [entry for entry in unpaired if entry["scenario"] == "shell"]
        self.assertEqual(len(shells), 1)
        self.assertEqual(shells[0]["missing_themes"], ["light"])
        self.assertEqual(shells[0]["present"], ["dark"])

    def test_stills_and_posters_never_pair(self):
        tiles = grid.parse_source(SAMPLE_SOURCE)
        pairs, _ = grid.pair_tiles(tiles)
        paired_ids = {pair[theme] for pair in pairs for theme in grid.THEMES}
        self.assertNotIn("forgejo-review-dark-stage-1", paired_ids)
        self.assertNotIn("coding-fix-dark.poster", paired_ids)


class BuildManifestTest(unittest.TestCase):
    def setUp(self):
        self.manifest = grid.build_manifest(SAMPLE_SOURCE, source_name="PreviewExamples.tsx")

    def test_video_tiles_are_the_audit_input(self):
        ids = [tile["id"] for tile in self.manifest["tiles"]]
        self.assertIn("shell-dark", ids)
        self.assertNotIn("forgejo-review-dark-stage-1", ids)

    def test_stills_are_inventoried_separately(self):
        still_ids = [tile["id"] for tile in self.manifest["stills"]]
        self.assertIn("forgejo-review-dark-stage-1", still_ids)
        self.assertIn("coding-fix-dark.poster", still_ids)
        self.assertNotIn("shell-dark", still_ids)

    def test_still_without_motion_clip_is_flagged(self):
        # forgejo-review has video clips, so its storyboard stills are fine;
        # nothing else in the fixture is still-only.
        self.assertEqual(self.manifest["stills_without_motion"], [])

        manifest = grid.build_manifest(
            'import a from "../assets/simulations/orphan-dark-stage-1.jpg";\n'
        )
        self.assertEqual(manifest["stills_without_motion"], ["orphan"])

    def test_manifest_is_json_serialisable(self):
        text = json.dumps(self.manifest)
        self.assertEqual(json.loads(text)["source"], "PreviewExamples.tsx")

    def test_cli_writes_the_manifest(self):
        with tempfile.TemporaryDirectory() as tmp:
            source = Path(tmp) / "PreviewExamples.tsx"
            source.write_text(SAMPLE_SOURCE, encoding="utf-8")
            out = Path(tmp) / "manifest.json"
            self.assertEqual(
                grid.main(["--source", str(source), "--out", str(out)]),
                0,
            )
            written = json.loads(out.read_text(encoding="utf-8"))
            self.assertIn("tiles", written)
            self.assertIn("pairs", written)


class PublishedGridTest(unittest.TestCase):
    """Runs against the real component when the landing subrepo is checked out."""

    CONTRACT = "clients/integrations/product_landing_pages/frontend/components/PreviewExamples.tsx"

    def setUp(self):
        path = ROOT / self.CONTRACT
        if not path.exists():
            self.skipTest("landing grid component not checked out")
        self.manifest = grid.build_manifest(path.read_text(encoding="utf-8"))

    def test_every_published_video_tile_is_themed_or_unpaired(self):
        for pair in self.manifest["pairs"]:
            self.assertTrue(pair["dark"])
            self.assertTrue(pair["light"])
        for entry in self.manifest["unpaired"]:
            self.assertTrue(entry["missing_themes"])

    def test_pairs_only_reference_extracted_tiles(self):
        ids = {tile["id"] for tile in self.manifest["tiles"]}
        for pair in self.manifest["pairs"]:
            self.assertIn(pair["dark"], ids)
            self.assertIn(pair["light"], ids)


if __name__ == "__main__":
    unittest.main()
