#!/usr/bin/env python3
"""Tests for development/scripts/forgejo_pr_list.py (ci#1207).

No network, no credentials: `urllib.request.urlopen` is replaced with a fake
that replays recorded Forgejo payloads, so the mapping onto the `gh` field names
the dedupe classifier consumes is pinned - and so is the promise that a token is
never printed.
"""

from __future__ import annotations

import io
import json
import os
import sys
import tempfile
import unittest
from contextlib import redirect_stderr, redirect_stdout
from unittest import mock

sys.path.insert(0, os.path.join(os.path.dirname(os.path.abspath(__file__)), ".."))

import forgejo_pr  # noqa: E402
import forgejo_pr_list  # noqa: E402

SECRET = "forge-token-must-not-leak"

PULLS = [
    {
        "number": 12,
        "title": "ci#1207 canonical",
        "draft": False,
        "body": "body\n\nCloses msgmate-io/open-chat-go-ci#1207\n",
        "head": {"ref": "chore/ci1207-canonical"},
        "base": {"ref": "dev"},
    },
    {
        "number": 13,
        "title": "ci#1207 draft sibling",
        "draft": True,
        "body": "Closes msgmate-io/open-chat-go-ci#1207",
        "head": {"ref": "chore/ci1207-draft"},
        "base": {"ref": "dev"},
    },
]

FILES = {
    12: [{"filename": "DEVELOPMENT.md"}, {"filename": "backend/devloop/preflight.go"}],
    13: [{"filename": "DEVELOPMENT.md"}],
}


class FakeResponse(io.BytesIO):
    def __enter__(self):
        return self

    def __exit__(self, *_exc):
        return False


def fake_urlopen(calls, payloads):
    """Build a urlopen replacement that records requests and replays payloads."""

    def _open(req, timeout=30):  # noqa: ARG001 - signature parity
        url = req.full_url
        calls.append((url, dict(req.header_items())))
        for needle, payload in payloads.items():
            if needle in url:
                return FakeResponse(json.dumps(payload).encode())
        return FakeResponse(b"[]")

    return _open


class ForgejoPrListTest(unittest.TestCase):
    def setUp(self) -> None:
        self._env = mock.patch.dict(os.environ, {}, clear=False)
        self._env.start()
        for key in (
            "OPEN_CHAT_GIT_FORGEJO_TOKEN",
            "OPEN_CHAT_GIT_WEB_BASE",
            "OPEN_CHAT_GIT_API_BASE",
            "GITHUB_TOKEN",
        ):
            os.environ.pop(key, None)

    def tearDown(self) -> None:
        self._env.stop()

    def test_quote_repo_escapes_both_segments(self) -> None:
        self.assertEqual(forgejo_pr_list.quote_repo("open-chat/open-chat-go"),
                         "open-chat/open-chat-go")
        self.assertEqual(forgejo_pr_list.quote_repo("/open-chat/x/"), "open-chat/x")
        with self.assertRaises(SystemExit):
            forgejo_pr_list.quote_repo("no-slash")

    def test_to_gh_shape_maps_the_fields_the_classifier_reads(self) -> None:
        shaped = forgejo_pr_list.to_gh_shape(PULLS[1])
        self.assertEqual(shaped["number"], 13)
        self.assertEqual(shaped["headRefName"], "chore/ci1207-draft")
        self.assertTrue(shaped["isDraft"])
        self.assertIn("Closes msgmate-io/open-chat-go-ci#1207", shaped["body"])
        self.assertEqual(sorted(shaped), ["body", "headRefName", "isDraft", "number", "title"])

    def test_anonymous_read_sends_no_authorization_header(self) -> None:
        calls: list = []
        with mock.patch("urllib.request.urlopen", fake_urlopen(calls, {"/pulls?": PULLS})):
            prs = forgejo_pr_list.open_pull_requests(
                "https://git.msgmate.io/api/v1", "open-chat/open-chat-go", "", 50
            )
        self.assertEqual([pr["number"] for pr in prs], [12, 13])
        self.assertNotIn("Authorization", calls[0][1])
        self.assertIn("/repos/open-chat/open-chat-go/pulls?state=open", calls[0][0])

    def test_token_is_sent_but_never_printed(self) -> None:
        calls: list = []
        os.environ["OPEN_CHAT_GIT_FORGEJO_TOKEN"] = SECRET
        with tempfile.TemporaryDirectory() as tmp:
            prs_out = os.path.join(tmp, "prs.json")
            files_out = os.path.join(tmp, "files.jsonl")
            out, err = io.StringIO(), io.StringIO()
            payloads = {"/pulls?": PULLS, "/pulls/12/files": FILES[12], "/pulls/13/files": FILES[13]}
            with mock.patch("urllib.request.urlopen", fake_urlopen(calls, payloads)), \
                    redirect_stdout(out), redirect_stderr(err):
                rc = forgejo_pr_list.main([
                    "--repo", "open-chat/open-chat-go",
                    "--prs-out", prs_out, "--files-out", files_out,
                ])
            self.assertEqual(rc, 0)
            self.assertNotIn(SECRET, out.getvalue())
            self.assertNotIn(SECRET, err.getvalue())
            self.assertIn("OPEN_CHAT_GIT_FORGEJO_TOKEN", err.getvalue())

            with open(prs_out, encoding="utf-8") as handle:
                written = json.load(handle)
            self.assertEqual([pr["headRefName"] for pr in written],
                             ["chore/ci1207-canonical", "chore/ci1207-draft"])
            with open(files_out, encoding="utf-8") as handle:
                coverage = [json.loads(line) for line in handle.read().splitlines()]
        self.assertEqual(calls[0][1].get("Authorization"), "token " + SECRET)
        self.assertEqual([entry["number"] for entry in coverage], [12, 13])
        self.assertEqual(coverage[0]["files"], ["DEVELOPMENT.md", "backend/devloop/preflight.go"])

    def test_dry_run_performs_no_request(self) -> None:
        def explode(*_a, **_kw):  # pragma: no cover - must not be called
            raise AssertionError("dry-run must not call the forge")

        out = io.StringIO()
        with mock.patch("urllib.request.urlopen", explode), redirect_stdout(out):
            rc = forgejo_pr_list.main(["--repo", "open-chat/open-chat-go", "--dry-run"])
        self.assertEqual(rc, 0)
        self.assertIn("dry-run: GET https://git.msgmate.io/api/v1/repos/open-chat/open-chat-go",
                      out.getvalue())

    def test_api_base_defaults_to_the_self_hosted_forge(self) -> None:
        self.assertEqual(forgejo_pr.api_base(""), "")
        self.assertEqual(forgejo_pr_list.resolve_base(""), "https://git.msgmate.io/api/v1")
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://forge.example.test"
        self.assertEqual(forgejo_pr.api_base(""), "https://forge.example.test/api/v1")
        self.assertEqual(forgejo_pr_list.resolve_base(""), "https://forge.example.test/api/v1")
        self.assertEqual(forgejo_pr_list.resolve_base("https://override.test/api/v1/"),
                         "https://override.test/api/v1")


if __name__ == "__main__":
    unittest.main(verbosity=2)
