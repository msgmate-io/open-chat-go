#!/usr/bin/env python3
"""Hermetic tests for development/scripts/ticket_pr_dedupe.py (ci#1207).

No network, no credentials, no repository state: the classifier is fed plain
dicts, so PR CI can run it in a fraction of a second.

    python3 development/scripts/tests/test_ticket_pr_dedupe.py
"""

from __future__ import annotations

import importlib.util
import pathlib
import unittest

SCRIPT = (
    pathlib.Path(__file__).resolve().parents[1] / "ticket_pr_dedupe.py"
)
_spec = importlib.util.spec_from_file_location("ticket_pr_dedupe", SCRIPT)
dedupe = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(dedupe)

TICKET = "msgmate-io/open-chat-go-ci#1207"
CLOSES = "Closes msgmate-io/open-chat-go-ci#1207"


def pr(number: int, files: list[str], body: str = CLOSES, **extra) -> dict:
    entry = {"number": number, "headRefName": f"branch-{number}", "body": body}
    entry.update(extra)
    entry.setdefault("files", files)
    return entry


class ClosesParsingTest(unittest.TestCase):
    def test_standalone_line_only(self):
        self.assertEqual(dedupe.closes_targets(CLOSES), ["msgmate-io/open-chat-go-ci#1207"])
        # The ci#813 gate is anchored: a bullet, bold marker or code span is not
        # a link, so the classifier must not treat it as one either.
        for prefixed in (
            f"- {CLOSES}",
            f"**{CLOSES}**",
            f"`{CLOSES}`",
            f"{CLOSES} and more",
        ):
            self.assertEqual(dedupe.closes_targets(prefixed), [], prefixed)

    def test_multiple_targets_and_dedup(self):
        body = f"Closes msgmate-io/open-chat-go-ci#1207\nCloses msgmate-io/open-chat-go#12\n{CLOSES}\n"
        self.assertEqual(
            dedupe.closes_targets(body),
            ["msgmate-io/open-chat-go-ci#1207", "msgmate-io/open-chat-go#12"],
        )

    def test_normalise_ticket_accepts_urls(self):
        for ref in (
            "msgmate-io/open-chat-go-ci#1207",
            "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207",
            "https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues/1207",
            "https://github.com/msgmate-io/open-chat-go-ci/issues/1207",
        ):
            self.assertEqual(dedupe.normalise_ticket(ref), TICKET, ref)


class ClassificationTest(unittest.TestCase):
    def test_no_matching_pr(self):
        report = dedupe.canonical_and_duplicates(
            [pr(1, ["a.go"], body="Closes msgmate-io/open-chat-go-ci#9999")], TICKET
        )
        self.assertIsNone(report["canonical"])
        self.assertEqual(report["matching"], 0)

    def test_widest_coverage_is_canonical(self):
        report = dedupe.canonical_and_duplicates(
            [
                pr(10, ["a.go"]),
                pr(11, ["a.go", "b.go", "c.go"]),
                pr(12, ["b.go"]),
            ],
            TICKET,
        )
        self.assertEqual(report["canonical"]["number"], 11)
        self.assertEqual([d["number"] for d in report["duplicates"]], [10, 12])

    def test_tie_breaks_to_oldest_pr(self):
        report = dedupe.canonical_and_duplicates(
            [pr(20, ["a.go", "b.go"]), pr(19, ["a.go", "b.go"])], TICKET
        )
        self.assertEqual(report["canonical"]["number"], 19)
        self.assertEqual([d["number"] for d in report["duplicates"]], [20])

    def test_unique_file_coverage_is_never_a_duplicate(self):
        """The ci#1207 regression: a PR whose file the canonical one lacks.

        `private-sandbox-tests.yaml` cannot exist in `open-chat-go`, so a PR
        carrying it was closed as a duplicate of a PR that structurally could
        not contain it. The classifier must report it as KEEP.
        """
        report = dedupe.canonical_and_duplicates(
            [
                pr(30, ["backend/a.go", "backend/b.go"]),
                pr(31, ["backend/a.go"]),
                pr(32, ["backend/a.go", ".forgejo/workflows/private-sandbox-tests.yaml"]),
            ],
            TICKET,
        )
        self.assertEqual(report["canonical"]["number"], 30)
        self.assertEqual([d["number"] for d in report["duplicates"]], [31])
        unique = report["excluded_with_unique_coverage"]
        self.assertEqual([u["number"] for u in unique], [32])
        self.assertEqual(
            unique[0]["extra_files"], [".forgejo/workflows/private-sandbox-tests.yaml"]
        )

    def test_unknown_coverage_is_not_evidence_of_duplication(self):
        # An unreadable file list must not resolve to "duplicate": absence of a
        # negative is not a positive.
        report = dedupe.canonical_and_duplicates(
            [pr(40, ["a.go", "b.go"]), {"number": 41, "body": CLOSES}], TICKET
        )
        self.assertEqual(report["canonical"]["number"], 40)
        self.assertEqual([d["number"] for d in report["duplicates"]], [41])
        # ...but it also must not enter KEEP as if it had unique coverage.
        self.assertEqual(report["excluded_with_unique_coverage"], [])

    def test_render_names_the_canonical_pr_and_keeps(self):
        text = dedupe.render(
            dedupe.canonical_and_duplicates(
                [pr(50, ["a.go", "b.go"]), pr(51, ["a.go", "c.go"])], TICKET
            )
        )
        self.assertIn("canonical:  #50", text)
        self.assertIn("duplicates (file coverage contained in the canonical PR): 0", text)
        self.assertIn("#51", text)
        self.assertIn("also touches: c.go", text)


if __name__ == "__main__":  # pragma: no cover
    unittest.main(verbosity=2)
