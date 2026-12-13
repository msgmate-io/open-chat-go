#!/usr/bin/env python3
"""No-network self-test of the private recording-grid preview helper (ci#1476).

The private sandbox recorder films one clip per selected interaction test and
stitches them into a labelled grid video. `development/scripts/
recording_grid_preview.py` owns the presentation half of that job in the public
repository: it renders the marker-delimited private preview comment and picks
the carrier to publish it on (the automatic `[Dev promotion]` PR while one is
open, otherwise the recording-preview tracker issue).

This test pins that behavior hermetically: no Forgejo token, no network, no
sandbox - every URL it asserts is a private-CI link, never a secret.
"""

import sys
import unittest
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "development" / "scripts"))
import recording_grid_preview as grid  # noqa: E402


def sample_recordings():
    return [
        {
            "name": "msgmate_coder_ask",
            "duration_s": 9.53,
            "size_bytes": 122061,
            "model": "openrouter/deepseek/deepseek-v4.1-flash-1017",
            "artifact_id": 41228,
        },
        {
            "name": "msgmate_coder_bash",
            "duration_s": 9.42,
            "size_bytes": 175104,
            "artifact_id": 41231,
        },
    ]


class CarrierTest(unittest.TestCase):
    def test_prefers_open_promotion_pr(self):
        carrier = grid.resolve_carrier(
            [
                {"number": 301, "title": "[test] unrelated feature"},
                {"number": 310, "title": "[Dev promotion] dev -> main"},
            ]
        )
        self.assertEqual(carrier["kind"], "pull")
        self.assertEqual(carrier["number"], 310)
        self.assertEqual(carrier["reason"], "promotion-pr-open")

    def test_falls_back_to_tracker_issue_when_no_promotion_pr(self):
        carrier = grid.resolve_carrier(
            [{"number": 301, "title": "[test] unrelated feature"}]
        )
        self.assertEqual(carrier["kind"], "issue")
        self.assertEqual(carrier["number"], 1476)
        self.assertEqual(carrier["reason"], "no-promotion-pr")

    def test_falls_back_to_tracker_issue_without_any_open_pr(self):
        self.assertEqual(grid.resolve_carrier([])["kind"], "issue")
        self.assertEqual(grid.resolve_carrier(None)["number"], 1476)

    def test_matches_any_promotion_title_variant(self):
        self.assertTrue(grid.is_promotion_pr("[Dev promotion] dev -> main"))
        self.assertTrue(grid.is_promotion_pr(" [Dev promotion] dev -> main (2)"))
        self.assertFalse(grid.is_promotion_pr("[test] Dev promotion docs"))
        self.assertFalse(grid.is_promotion_pr(None))


class RenderTest(unittest.TestCase):
    def render(self):
        return grid.render_comment(
            run_id=15543,
            model="openrouter/deepseek/deepseek-v4.1-flash-1017",
            recordings=sample_recordings(),
            grid_artifact_id=41242,
        )

    def test_starts_with_the_updatable_marker(self):
        body = self.render()
        self.assertTrue(body.startswith(grid.MARKER))
        self.assertTrue(body.endswith("\n"))

    def test_reports_private_run_model_and_grid(self):
        body = self.render()
        self.assertIn(
            "https://git.msgmate.io/msgmate-io/open-chat-go-ci/actions/runs/15543",
            body,
        )
        self.assertIn("`openrouter/deepseek/deepseek-v4.1-flash-1017`", body)
        self.assertIn("Grid video (private):", body)
        self.assertIn("artifacts/41242/zip", body)

    def test_renders_one_row_per_recording_and_coverage(self):
        body = self.render()
        rows = [line for line in body.splitlines() if line.startswith("| ")]
        data_rows = rows[1:]  # drop the table header
        self.assertEqual(len(data_rows), 2)
        self.assertIn("**Coverage:** 2/2 passed, 2/2 recordings shown", body)
        self.assertIn("| 1 | `msgmate_coder_ask` | 9.5s | 119.2 KB |", body)
        self.assertIn("| 2 | `msgmate_coder_bash` | 9.4s | 171.0 KB |", body)

    def test_clip_links_point_into_the_private_ci_repository(self):
        body = self.render()
        clip_lines = [line for line in body.splitlines() if "private clip" in line]
        self.assertEqual(len(clip_lines), 2)
        for line in clip_lines:
            self.assertIn(
                "https://git.msgmate.io/msgmate-io/open-chat-go-ci/"
                "actions/artifacts/",
                line,
            )
            self.assertIn("/zip)", line)

    def test_model_falls_back_to_first_recording_and_grid_is_optional(self):
        body = grid.render_comment(
            run_id=1,
            model=None,
            recordings=sample_recordings()[:1],
            grid_artifact_id=None,
        )
        self.assertIn("`openrouter/deepseek/deepseek-v4.1-flash-1017`", body)
        self.assertNotIn("Grid video (private):", body)
        self.assertIn("**Coverage:** 1/1 passed", body)

    def test_rejects_an_empty_selection(self):
        with self.assertRaises(ValueError):
            grid.render_comment(
                run_id=1, model="m", recordings=[], grid_artifact_id=None
            )

    def test_rendered_comment_never_leaks_credentials(self):
        lowered = self.render().lower()
        for word in ("token", "kubeconfig", "password", "secret", "bearer"):
            self.assertNotIn(word, lowered)


class CommentLookupTest(unittest.TestCase):
    def test_finds_the_existing_grid_comment(self):
        comments = [
            {"id": 1, "body": "unrelated review comment"},
            {"id": 2, "body": grid.MARKER + "\n## recordings"},
        ]
        self.assertEqual(grid.find_marked_comment(comments), 2)

    def test_returns_none_when_no_grid_comment_exists(self):
        self.assertIsNone(grid.find_marked_comment([{"id": 1, "body": "hi"}]))
        self.assertIsNone(grid.find_marked_comment([]))
        self.assertIsNone(grid.find_marked_comment(None))

    def test_tolerates_comments_without_a_body(self):
        self.assertEqual(
            grid.find_marked_comment([{"id": 9}, {"id": 4, "body": grid.MARKER}]), 4
        )


class SizeTest(unittest.TestCase):
    def test_human_size_units(self):
        self.assertEqual(grid.human_size(0), "0.0 B")
        self.assertEqual(grid.human_size(512), "512.0 B")
        self.assertEqual(grid.human_size(122061), "119.2 KB")
        self.assertEqual(grid.human_size(5 * 1024 * 1024), "5.0 MB")
        self.assertEqual(grid.human_size(3 * 1024 ** 3), "3.0 GB")


if __name__ == "__main__":
    unittest.main(verbosity=2)
