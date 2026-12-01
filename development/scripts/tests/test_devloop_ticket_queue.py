#!/usr/bin/env python3
"""ci#1207: the automatic development loop must be able to pick the next ticket.

The loop works through the self-hosted tracker `git.msgmate.io/msgmate-io/
open-chat-go-ci` while the code and the pull requests live on github.com. The
existing helpers answer "how do I open the pull request for *this* ticket" and
"is one already open for it". They never answered "which open ticket is next",
so an unattended turn either stalled or re-picked a ticket that an open pull
request is already serving - the duplicate-PR failure mode.

These tests pin `development/scripts/devloop_ticket_queue.py`:

  1. only the anchored `Closes <tracker>#<n>` line marks a ticket as served (the
     ci#813 merge-gate rule), so prose, bullets and backticks do not;
  2. a served ticket never wins, even when it has the highest priority - the
     loop continues that branch instead of opening a sibling;
  3. human-gated and undecided tickets are skipped with a reason, and every
     skipped ticket is reported (a silent skip is indistinguishable from a
     stalled loop);
  4. the order is stable: priority first, then the lowest ticket number;
  5. the rendered `NEXT=` block carries the exact `Closes` line, the `dev` trunk
     and the ordinary `test` label;
  6. an unreadable tracker (404 / no credential) exits 2 and never claims "no
     tickets", while an exhausted queue exits 3 and says `NEXT=none`;
  7. no credential value is ever printed.
"""

from __future__ import annotations

import importlib.util
import io
import json
import os
import sys
import tempfile
import unittest
import urllib.error
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

SCRIPT = Path(__file__).resolve().parents[1] / "devloop_ticket_queue.py"
SPEC = importlib.util.spec_from_file_location("devloop_ticket_queue", SCRIPT)
queue = importlib.util.module_from_spec(SPEC)
sys.modules["devloop_ticket_queue"] = queue
SPEC.loader.exec_module(queue)

TRACKER = "msgmate-io/open-chat-go-ci"
SECRET = "forgejo_token_value_that_must_not_leak"


def issue(number: int, title: str = "", labels: list[str] | None = None,
          state: str = "open", body: str = "") -> dict:
    return {
        "number": number,
        "title": title or f"ticket {number}",
        "state": state,
        "body": body,
        "labels": [{"name": name} for name in (labels or [])],
    }


def pr(number: int, body: str, state: str = "open") -> dict:
    return {"number": number, "state": state, "body": body}


class TicketQueueTest(unittest.TestCase):
    def setUp(self) -> None:
        patcher = mock.patch.dict(os.environ, {}, clear=False)
        patcher.start()
        self.addCleanup(patcher.stop)
        for key in (
            "OPEN_CHAT_GIT_API_BASE",
            "OPEN_CHAT_GIT_WEB_BASE",
            "OPEN_CHAT_GIT_FORGEJO_TOKEN",
            "OPEN_CHAT_GIT_GITHUB_POST_TOKEN",
            "GITHUB_TOKEN",
            "FORGEJO_TOKEN",
            "TRACKER_REPO",
        ):
            os.environ.pop(key, None)

    # --- 1. the anchored Closes line ---------------------------------------
    def test_only_the_anchored_closes_line_serves_a_ticket(self) -> None:
        prs = [
            pr(101, f"prose mentions Closes {TRACKER}#7 inline"),
            pr(102, f"- Closes {TRACKER}#8"),
            pr(103, f"**Closes {TRACKER}#9**"),
            pr(104, f"`Closes {TRACKER}#10`"),
            pr(105, f"  Closes {TRACKER}#11"),
            pr(106, f"header\n\nCloses {TRACKER}#12\n\nfooter"),
            pr(107, f"Closes {TRACKER}#13 suffix"),
        ]
        served = queue.served_numbers(prs, TRACKER)
        self.assertEqual(served, {12: 106})

    def test_closed_and_merged_pull_requests_do_not_serve(self) -> None:
        prs = [
            pr(201, f"Closes {TRACKER}#21", state="closed"),
            {**pr(202, f"Closes {TRACKER}#22"), "merged_at": "2024-01-01T00:00:00Z"},
            {**pr(203, f"Closes {TRACKER}#23"), "merged": True},
        ]
        self.assertEqual(queue.served_numbers(prs, TRACKER), {})

    def test_a_different_tracker_repo_does_not_serve(self) -> None:
        prs = [pr(301, "Closes msgmate-io/open-chat-go#5")]
        self.assertEqual(queue.served_numbers(prs, TRACKER), {})

    def test_lowest_pull_request_number_wins(self) -> None:
        prs = [pr(310, f"Closes {TRACKER}#31"), pr(305, f"Closes {TRACKER}#31")]
        self.assertEqual(queue.served_numbers(prs, TRACKER), {31: 305})

    # --- 2. a served ticket never wins --------------------------------------
    def test_served_ticket_loses_even_with_highest_priority(self) -> None:
        issues = [
            issue(1, "already in flight", ["ci", "priority/critical"]),
            issue(2, "next up", ["ci"]),
        ]
        prs = [pr(400, f"Closes {TRACKER}#1")]
        winner, skipped = queue.classify(issues, prs, TRACKER)
        self.assertIsNotNone(winner)
        self.assertEqual(winner["number"], 2)
        self.assertEqual(skipped[0]["number"], 1)
        self.assertEqual(skipped[0]["reason"], "served-by-pr:#400")

    # --- 3. human gates and open decisions ---------------------------------
    def test_blocked_labels_skip_the_ticket(self) -> None:
        issues = [issue(5, "waits for a human", ["ci", "blocked-by-human"]),
                  issue(6, "ready", ["ci"])]
        winner, skipped = queue.classify(issues, [], TRACKER)
        self.assertEqual(winner["number"], 6)
        self.assertEqual(skipped[0]["reason"], "blocked:blocked-by-human")

    def test_decision_labels_skip_the_ticket(self) -> None:
        issues = [issue(7, "two designs", ["ci", "needs-decision"]),
                  issue(8, "settled", ["ci"])]
        winner, skipped = queue.classify(issues, [], TRACKER)
        self.assertEqual(winner["number"], 8)
        self.assertEqual(skipped[0]["reason"], "needs-decision:needs-decision")

    def test_tickets_without_the_ci_label_are_reported_not_silently_dropped(self) -> None:
        issues = [issue(9, "not a loop ticket", ["docs"]), issue(10, "loop", ["ci"])]
        winner, skipped = queue.classify(issues, [], TRACKER)
        self.assertEqual(winner["number"], 10)
        self.assertEqual(skipped[0]["reason"], "missing-label:ci")

    def test_closed_tickets_and_pull_requests_are_ignored(self) -> None:
        issues = [
            issue(11, "closed", ["ci"], state="closed"),
            {"number": 12, "title": "a pull request", "state": "open", "labels": [{"name": "ci"}],
             "pull_request": {"url": "https://example.test/pr/12"}},
            issue(13, "open", ["ci"]),
        ]
        winner, skipped = queue.classify(issues, [], TRACKER)
        self.assertEqual(winner["number"], 13)
        self.assertEqual(skipped, [])

    # --- 4. stable order ---------------------------------------------------
    def test_priority_then_lowest_number(self) -> None:
        issues = [
            issue(40, "unlabelled but low", ["ci"]),
            issue(41, "medium", ["ci", "priority/medium"]),
            issue(42, "critical", ["ci", "priority/critical"]),
            issue(43, "also critical, higher number", ["ci", "priority/critical"]),
            issue(39, "unlabelled, lower number", ["ci"]),
        ]
        winner, _ = queue.classify(issues, [], TRACKER)
        self.assertEqual(winner["number"], 42)

        # Same input in a different order must not change the answer: the forge
        # ordering is not part of the contract.
        winner, _ = queue.classify(list(reversed(issues)), [], TRACKER)
        self.assertEqual(winner["number"], 42)

    def test_unlabelled_tickets_fall_back_to_the_lowest_number(self) -> None:
        issues = [issue(51, "later", ["ci"]), issue(50, "earlier", ["ci"])]
        winner, _ = queue.classify(issues, [], TRACKER)
        self.assertEqual(winner["number"], 50)

    # --- 5. the rendered block --------------------------------------------
    def test_render_carries_the_merge_gate_line_and_the_dev_trunk(self) -> None:
        issues = [issue(60, "the work", ["ci"])]
        winner, skipped = queue.classify(issues, [], TRACKER)
        text = queue.render(winner, skipped, TRACKER)
        self.assertIn("NEXT=#60", text)
        self.assertIn(f"CLOSES=Closes {TRACKER}#60", text)
        self.assertIn("BASE=dev", text)
        self.assertIn("LABEL=test", text)
        self.assertIn("gh pr create --repo msgmate-io/open-chat-go --base dev --label test", text)
        self.assertIn(f"devloop_pr_preflight.sh --ticket {TRACKER}#60", text)

    def test_render_explains_an_empty_queue(self) -> None:
        text = queue.render(None, [{"number": 61, "title": "in flight",
                                    "reason": "served-by-pr:#700"}], TRACKER)
        self.assertIn("NEXT=none", text)
        self.assertIn("served-by-pr:#700", text)
        self.assertNotIn("NEXT=#", text)

    # --- 6. CLI behaviour --------------------------------------------------
    def _write(self, payload) -> str:
        handle = tempfile.NamedTemporaryFile("w", suffix=".json", delete=False)
        with handle as stream:
            json.dump(payload, stream)
        self.addCleanup(os.unlink, handle.name)
        return handle.name

    def test_cli_selects_the_next_ticket_offline(self) -> None:
        issues = self._write([issue(70, "next", ["ci"])])
        prs = self._write([pr(800, f"Closes {TRACKER}#71")])
        out, err = io.StringIO(), io.StringIO()
        with redirect_stdout(out), redirect_stderr(err):
            code = queue.main(["--issues-file", issues, "--prs-file", prs])
        self.assertEqual(code, 0)
        self.assertIn("NEXT=#70", out.getvalue())

    def test_cli_exits_three_when_nothing_is_eligible(self) -> None:
        issues = self._write([issue(80, "waiting", ["ci", "blocked"])])
        out = io.StringIO()
        with redirect_stdout(out):
            code = queue.main(["--issues-file", issues])
        self.assertEqual(code, 3)
        self.assertIn("NEXT=none", out.getvalue())

    def test_cli_exits_two_when_the_tracker_cannot_be_read(self) -> None:
        err = io.StringIO()
        with redirect_stderr(err):
            code = queue.main(["--issues-file", "/nonexistent/issues.json"])
        self.assertEqual(code, 2)
        self.assertIn("cannot read the tracker", err.getvalue())

    def test_live_read_failure_is_not_reported_as_an_empty_queue(self) -> None:
        err, out = io.StringIO(), io.StringIO()
        http_error = urllib.error.HTTPError("https://git.msgmate.io/api/v1/x", 404,
                                            "Not Found", {}, None)
        with mock.patch.object(queue, "_get", side_effect=http_error), \
                redirect_stdout(out), redirect_stderr(err):
            code = queue.main(["--live"])
        self.assertEqual(code, 2)
        self.assertNotIn("NEXT=none", out.getvalue())
        self.assertIn("cannot read the tracker", err.getvalue())

    def test_live_mode_reads_issues_and_pulls_from_the_rest_base(self) -> None:
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io/"
        calls: list[str] = []

        def fake_get(url: str):
            calls.append(url)
            if url.endswith("/pulls?state=open&limit=100"):
                return [pr(900, f"Closes {TRACKER}#90")]
            return [issue(90, "in flight", ["ci"]), issue(91, "free", ["ci"])]

        out = io.StringIO()
        with mock.patch.object(queue, "_get", side_effect=fake_get), redirect_stdout(out):
            code = queue.main(["--live"])
        self.assertEqual(code, 0)
        self.assertIn("https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/issues",
                      calls[0])
        self.assertIn("https://git.msgmate.io/api/v1/repos/msgmate-io/open-chat-go-ci/pulls",
                      calls[1])
        self.assertIn("NEXT=#91", out.getvalue())

    def test_json_output_is_machine_readable(self) -> None:
        issues = self._write([issue(92, "the work", ["ci"])])
        out = io.StringIO()
        with redirect_stdout(out):
            code = queue.main(["--issues-file", issues, "--json"])
        self.assertEqual(code, 0)
        payload = json.loads(out.getvalue())
        self.assertEqual(payload["next"]["number"], 92)
        self.assertEqual(payload["next"]["closes"], f"Closes {TRACKER}#92")
        self.assertEqual(payload["next"]["base"], "dev")
        self.assertEqual(payload["next"]["label"], "test")
        self.assertEqual(payload["skipped"], [])

    # --- 7. no credential ever leaks --------------------------------------
    def test_token_is_sent_but_never_printed(self) -> None:
        os.environ["OPEN_CHAT_GIT_FORGEJO_TOKEN"] = SECRET
        seen: list[str] = []
        captured = io.StringIO()

        class FakeResponse:
            def __enter__(self):
                return self

            def __exit__(self, *exc):
                return False

            def read(self):
                return b"[]"

        def fake_urlopen(request, timeout=0):  # noqa: ANN001
            seen.append(request.get_header("Authorization"))
            captured.write(request.full_url)
            return FakeResponse()

        out, err = io.StringIO(), io.StringIO()
        with mock.patch.object(queue.urllib.request, "urlopen", side_effect=fake_urlopen), \
                redirect_stdout(out), redirect_stderr(err):
            queue.main(["--live"])

        self.assertEqual(seen.count(f"token {SECRET}"), 2)
        self.assertNotIn(SECRET, out.getvalue())
        self.assertNotIn(SECRET, err.getvalue())
        self.assertNotIn(SECRET, captured.getvalue())

    def test_the_script_has_no_hardcoded_credential(self) -> None:
        text = SCRIPT.read_text(encoding="utf-8")
        self.assertNotIn("token=", text.replace("Authorization\", \"token \"", ""))
        for line in text.splitlines():
            lowered = line.lower()
            self.assertNotIn("password", lowered)
            self.assertNotIn("secret", lowered)


if __name__ == "__main__":
    unittest.main(verbosity=2)
