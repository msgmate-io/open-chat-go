#!/usr/bin/env python3
"""ci#1207 — self-test for development/scripts/forge_loop_doctor.py.

The doctor exists so that a dev-loop run fails LOUDLY when the forge tracker it
is supposed to work from is not reachable, instead of silently developing
against a mirror that no longer feeds the loop. These tests pin the two things
that matter and need no network:

  * a healthy forge + tracker + code repo is reported as usable (exit 0);
  * a missing tracker repository (the exact failure that stops the loop today,
    because the ticket repo has no forge mirror) is a BLOCKER naming the repo,
    not a silent pass and not a traceback;
  * a forge that does not answer its API at all is a BLOCKER, verdict computed
    without crashing.

The HTTP layer is injected, so this runs in the fast, toolchain-free job.
"""

from __future__ import annotations

import contextlib
import importlib.util
import io
import json
import pathlib
import sys
import unittest

DOCTOR = pathlib.Path(__file__).resolve().parents[1] / "forge_loop_doctor.py"


def load_doctor():
    spec = importlib.util.spec_from_file_location("forge_loop_doctor", DOCTOR)
    module = importlib.util.module_from_spec(spec)
    sys.modules[spec.name] = module
    spec.loader.exec_module(module)
    return module


class FakeForge:
    """Minimal stand-in for the forge API: status codes per URL suffix."""

    def __init__(self, repos: dict[str, int], base: str = "https://forge.example"):
        self.repos = repos
        self.base = base
        self.seen: list[str] = []

    def __call__(self, url: str, token: str | None = None, timeout: float = 15.0):
        self.seen.append(url)
        if url.endswith("/api/v1/version"):
            return 200, json.dumps({"version": "13.0.0"})
        for name, status in self.repos.items():
            if url == f"{self.base}/api/v1/repos/{name}":
                if status != 200:
                    return status, '{"message":"The target couldn\'t be found."}'
                return 200, json.dumps({"default_branch": "dev", "archived": False, "empty": False})
            if url.startswith(f"{self.base}/api/v1/repos/{name}/issues"):
                return (200 if status == 200 else status), "[]"
        return 404, '{"message":"The target couldn\'t be found."}'


class ForgeLoopDoctorTest(unittest.TestCase):
    def setUp(self):
        self.doctor = load_doctor()

    def test_healthy_forge_is_usable(self):
        fake = FakeForge({"open-chat/open-chat-go": 200, "open-chat/open-chat-go-ci": 200})
        report = self.doctor.verdict("https://forge.example", "open-chat", "open-chat-go-ci", "open-chat-go", None, fetch=fake)
        self.assertTrue(report["usable"], report["blockers"])
        self.assertEqual(report["blockers"], [])
        names = {check["name"]: check["ok"] for check in report["checks"]}
        self.assertEqual(names, {"forge-reachable": True, "code-repo": True, "issue-tracker": True})
        # the tracker issue API is actually probed, not assumed from the repo lookup
        self.assertTrue(any(url.endswith("/issues?state=open&limit=1&type=issues") for url in fake.seen))

    def test_missing_tracker_repo_blocks_and_names_the_repo(self):
        # with a token the forge can answer truthfully, so a 404 means "gone"
        fake = FakeForge({"open-chat/open-chat-go": 200, "open-chat/open-chat-go-ci": 404})
        report = self.doctor.verdict("https://forge.example", "open-chat", "open-chat-go-ci", "open-chat-go", "t0ken", fetch=fake)
        self.assertFalse(report["usable"])
        self.assertEqual(len(report["blockers"]), 1, report["blockers"])
        self.assertIn("open-chat/open-chat-go-ci", report["blockers"][0])
        self.assertIn("no repository on the forge", report["blockers"][0])
        tracker = [check for check in report["checks"] if check["name"] == "issue-tracker"][0]
        self.assertFalse(tracker["ok"])
        rendered = self.doctor.render(report)
        self.assertIn("BLOCKED", rendered)
        self.assertIn("open-chat/open-chat-go-ci", rendered)

    def test_anonymous_404_on_tracker_is_reported_as_private(self):
        # Forgejo hides private repos from anonymous callers behind a 404; the
        # doctor must say "set FORGE_TOKEN", not "the repo does not exist".
        fake = FakeForge({"open-chat/open-chat-go": 200, "msgmate-io/open-chat-go-ci": 404})
        report = self.doctor.verdict(
            "https://forge.example", "open-chat", "open-chat-go-ci", "open-chat-go", None, fetch=fake, ci_owner="msgmate-io"
        )
        self.assertFalse(report["usable"])
        self.assertEqual(report["tracker"], "msgmate-io/open-chat-go-ci")
        self.assertEqual(len(report["blockers"]), 1, report["blockers"])
        self.assertIn("FORGE_TOKEN", report["blockers"][0])
        self.assertNotIn("has no repository", report["blockers"][0])

    def test_tracker_and_code_repo_may_live_in_different_namespaces(self):
        fake = FakeForge({"open-chat/open-chat-go": 200, "msgmate-io/open-chat-go-ci": 200})
        report = self.doctor.verdict(
            "https://forge.example", "open-chat", "open-chat-go-ci", "open-chat-go", "t0ken", fetch=fake, ci_owner="msgmate-io"
        )
        self.assertTrue(report["usable"], report["blockers"])
        self.assertEqual(report["tracker"], "msgmate-io/open-chat-go-ci")
        self.assertTrue(any("/api/v1/repos/msgmate-io/open-chat-go-ci/issues" in url for url in fake.seen))

    def test_unreachable_forge_blocks_without_crashing(self):
        def dead(url, token=None, timeout=15.0):
            return 0, "connection refused"

        report = self.doctor.verdict("https://forge.example", "open-chat", "open-chat-go-ci", "open-chat-go", None, fetch=dead)
        self.assertFalse(report["usable"])
        self.assertTrue(report["blockers"])
        self.assertIn("not answering", report["blockers"][0])
        self.assertIn("BLOCKED", self.doctor.render(report))

    def test_missing_code_repo_blocks(self):
        fake = FakeForge({"open-chat/open-chat-go": 404, "open-chat/open-chat-go-ci": 200})
        report = self.doctor.verdict("https://forge.example", "open-chat", "open-chat-go-ci", "open-chat-go", None, fetch=fake)
        self.assertFalse(report["usable"])
        self.assertTrue(any("open-chat/open-chat-go " in blocker or "open-chat/open-chat-go does not exist" in blocker for blocker in report["blockers"]), report["blockers"])

    def test_main_exit_codes_follow_verdict(self):
        original = self.doctor.verdict
        try:
            self.doctor.verdict = lambda *a, **k: {"forge": "f", "tracker": "t", "usable": True, "blockers": [], "checks": []}
            with contextlib.redirect_stdout(io.StringIO()) as out:
                self.assertEqual(self.doctor.main([]), 0)
            self.assertIn("usable", out.getvalue())

            self.doctor.verdict = lambda *a, **k: {"forge": "f", "tracker": "t", "usable": False, "blockers": ["x"], "checks": []}
            with contextlib.redirect_stdout(io.StringIO()) as out:
                self.assertEqual(self.doctor.main(["--json"]), 1)
            self.assertFalse(json.loads(out.getvalue())["usable"])
        finally:
            self.doctor.verdict = original


if __name__ == "__main__":
    unittest.main(verbosity=2)
