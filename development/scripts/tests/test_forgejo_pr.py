#!/usr/bin/env python3
"""ci#1207: the automatic loop must be able to open its pull request on the
self-hosted forge (git.msgmate.io), where the `gh` CLI cannot go.

These tests pin `development/scripts/forgejo_pr.py`:

  1. the REST base is derived from the same environment the server reads and is
     normalised to `<web base>/api/v1`;
  2. the credential is looked up only in the forgejo/gitea variables - a
     github.com token is never used as a fallback;
  3. the standalone `Closes owner/repo#N` tracker line (ci#813 merge gate) is
     added exactly once, on its own line;
  4. `main` is refused as a base - the integration trunk is `dev`;
  5. an existing open pull request for the head branch is updated instead of a
     sibling being opened (the fifteen-PRs-per-ticket failure mode);
  6. no code path prints the credential value.
"""

from __future__ import annotations

import importlib.util
import io
import os
import sys
import unittest
import urllib.error
from contextlib import redirect_stderr, redirect_stdout
from pathlib import Path
from unittest import mock

SCRIPT = Path(__file__).resolve().parents[1] / "forgejo_pr.py"
SPEC = importlib.util.spec_from_file_location("forgejo_pr", SCRIPT)
forgejo_pr = importlib.util.module_from_spec(SPEC)
sys.modules["forgejo_pr"] = forgejo_pr
SPEC.loader.exec_module(forgejo_pr)

SECRET = "forgejo_token_value_that_must_not_leak"


class ForgejoPRTest(unittest.TestCase):
    def setUp(self) -> None:
        patcher = mock.patch.dict(os.environ, {}, clear=False)
        patcher.start()
        self.addCleanup(patcher.stop)
        for key in forgejo_pr.TOKEN_ENVS + (
            "OPEN_CHAT_GIT_API_BASE",
            "OPEN_CHAT_GIT_WEB_BASE",
            "OPEN_CHAT_GITHUB_POST_TOKEN",
            "GITHUB_TOKEN",
        ):
            os.environ.pop(key, None)

    # --- 1. REST base -------------------------------------------------------
    def test_api_base_derives_from_web_base(self) -> None:
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io/"
        self.assertEqual(forgejo_pr.api_base(""), "https://git.msgmate.io/api/v1")

    def test_api_base_keeps_explicit_override(self) -> None:
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io"
        self.assertEqual(forgejo_pr.api_base("https://example.test/api/v1"),
                         "https://example.test/api/v1")

    def test_api_base_missing_is_empty(self) -> None:
        self.assertEqual(forgejo_pr.api_base(""), "")

    # --- 2. credential lookup ----------------------------------------------
    def test_token_never_falls_back_to_github(self) -> None:
        os.environ["OPEN_CHAT_GITHUB_POST_TOKEN"] = "github-token"
        os.environ["GITHUB_TOKEN"] = "github-token"
        self.assertEqual(forgejo_pr.token(), ("", ""))

    def test_token_prefers_server_variable(self) -> None:
        os.environ["GITEA_TOKEN"] = "gitea"
        os.environ["FORGEJO_TOKEN"] = "forgejo"
        os.environ["OPEN_CHAT_GIT_FORGEJO_TOKEN"] = SECRET
        self.assertEqual(forgejo_pr.token(), (SECRET, "OPEN_CHAT_GIT_FORGEJO_TOKEN"))

    # --- 3. tracker line ---------------------------------------------------
    def test_tracker_line_is_added_once_standalone(self) -> None:
        body = forgejo_pr.with_tracker("Body text\n", "msgmate-io/open-chat-go-ci#1207")
        self.assertEqual(body, "Body text\n\nCloses msgmate-io/open-chat-go-ci#1207\n")
        self.assertEqual(
            forgejo_pr.with_tracker(body, "msgmate-io/open-chat-go-ci#1207"), body
        )

    def test_tracker_line_rejects_bad_ticket(self) -> None:
        with self.assertRaises(SystemExit):
            forgejo_pr.with_tracker("", "no-number")

    # --- 4. base trunk -----------------------------------------------------
    def test_main_is_refused(self) -> None:
        with redirect_stdout(io.StringIO()), self.assertRaises(SystemExit):
            forgejo_pr.main(["--repo", "open-chat/open-chat-go", "--head", "b",
                             "--base", "main", "--title", "t", "--api-base",
                             "https://git.msgmate.io/api/v1"])

    # --- 5./6. create vs update, no leak ----------------------------------
    def test_existing_pull_request_is_updated(self) -> None:
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io"
        os.environ["OPEN_CHAT_GIT_FORGEJO_TOKEN"] = SECRET
        calls = []

        def fake_request(base, path, method, secret, payload=None):
            calls.append((base, path, method, secret, payload))
            if path == "/repos/open-chat/open-chat-go":
                return {"full_name": "open-chat/open-chat-go"}
            if method == "GET":
                return [{"number": 12, "html_url": "u", "head": {"ref": "ci/1207-x"}}]
            return {"number": 12, "html_url": "https://git.msgmate.io/pulls/12"}

        out = io.StringIO()
        with mock.patch.object(forgejo_pr, "request", fake_request), redirect_stdout(out):
            rc = forgejo_pr.main(["--repo", "open-chat/open-chat-go", "--head",
                                  "ci/1207-x", "--title", "ci#1207", "--ticket",
                                  "msgmate-io/open-chat-go-ci#1207"])

        self.assertEqual(rc, 0)
        self.assertEqual([c[2] for c in calls], ["GET", "GET", "PATCH"])
        self.assertEqual(calls[0][0], "https://git.msgmate.io/api/v1")
        self.assertEqual(calls[1][1], "/repos/open-chat/open-chat-go/pulls?state=open&limit=50")
        self.assertEqual(calls[2][1], "/repos/open-chat/open-chat-go/pulls/12")
        self.assertIn("Closes msgmate-io/open-chat-go-ci#1207", calls[2][4]["body"])
        self.assertNotIn(SECRET, out.getvalue())

    def test_new_pull_request_targets_dev(self) -> None:
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io"
        os.environ["FORGEJO_TOKEN"] = SECRET
        calls = []

        def fake_request(base, path, method, secret, payload=None):
            calls.append((path, method, payload))
            if path == "/repos/open-chat/open-chat-go":
                return {"full_name": "open-chat/open-chat-go"}
            if method == "GET":
                return []
            return {"number": 13, "html_url": "https://git.msgmate.io/pulls/13"}

        out = io.StringIO()
        with mock.patch.object(forgejo_pr, "request", fake_request), redirect_stdout(out):
            rc = forgejo_pr.main(["--repo", "open-chat/open-chat-go", "--head",
                                  "ci/1207-y", "--title", "ci#1207"])

        self.assertEqual(rc, 0)
        self.assertEqual([c[1] for c in calls], ["GET", "GET", "POST"])
        self.assertEqual(calls[2][2]["base"], "dev")
        self.assertNotIn(SECRET, out.getvalue())

    def test_renamed_slug_is_resolved_before_writing(self) -> None:
        """A stale slug must not turn the create POST into a redirected GET.

        git.msgmate.io 301s `/repos/msgmate-io/open-chat-go` to
        `/repos/open-chat/open-chat-go`. urllib follows that redirect and
        degrades the POST to a GET, so the script "succeeds" without opening
        anything. The canonical slug has to be resolved first.
        """
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io"
        os.environ["OPEN_CHAT_GIT_FORGEJO_TOKEN"] = SECRET
        calls = []

        def fake_request(base, path, method, secret, payload=None):
            calls.append((path, method))
            if path == "/repos/msgmate-io/open-chat-go":
                return {"full_name": "open-chat/open-chat-go"}
            if method == "GET":
                return []
            return {"number": 7, "html_url": "u"}

        with mock.patch.object(forgejo_pr, "request", fake_request), redirect_stdout(io.StringIO()):
            rc = forgejo_pr.main(["--repo", "msgmate-io/open-chat-go", "--head",
                                  "ci/1207-z", "--title", "ci#1207"])

        self.assertEqual(rc, 0)
        self.assertIn(("/repos/open-chat/open-chat-go/pulls", "POST"), calls)
        self.assertNotIn(("/repos/msgmate-io/open-chat-go/pulls", "POST"), calls)

    def test_renamed_slug_warns_about_the_stale_configuration(self) -> None:
        def fake_request(base, path, method, secret, payload=None):  # noqa: ARG001
            return {"full_name": "open-chat/open-chat-go"}

        err = io.StringIO()
        with mock.patch.object(forgejo_pr, "request", fake_request), redirect_stderr(err):
            self.assertEqual(
                forgejo_pr.canonical_repo("https://git.msgmate.io/api/v1",
                                          "msgmate-io/open-chat-go", SECRET),
                "open-chat/open-chat-go")
        self.assertIn("update the configured slug", err.getvalue())
        self.assertNotIn(SECRET, err.getvalue())

    def test_unresolvable_slug_falls_back_to_the_given_one(self) -> None:
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io"
        os.environ["OPEN_CHAT_GIT_FORGEJO_TOKEN"] = SECRET

        def fake_request(base, path, method, secret, payload=None):
            if path.startswith("/repos/acme/thing"):
                raise urllib.error.HTTPError(path, 404, "not found", {}, None)
            return []

        with mock.patch.object(forgejo_pr, "request", fake_request), redirect_stdout(io.StringIO()):
            self.assertEqual(forgejo_pr.canonical_repo(
                "https://git.msgmate.io/api/v1", "acme/thing", SECRET), "acme/thing")

    # --- 7. serving pull request discovery (--find) -----------------------
    def test_serves_matches_tracker_line_and_branch(self) -> None:
        ticket = "msgmate-io/open-chat-go-ci#1207"
        self.assertTrue(forgejo_pr.serves(
            {"body": "text\n\nCloses msgmate-io/open-chat-go-ci#1207\n",
             "head": {"ref": "whatever"}}, ticket))
        self.assertTrue(forgejo_pr.serves(
            {"body": "", "head": {"ref": "chore/consolidate-ci1207-x"}}, ticket))
        self.assertFalse(forgejo_pr.serves(
            {"body": "mentions msgmate-io/open-chat-go-ci#1207 in prose only",
             "head": {"ref": "chore/unrelated"}}, ticket))
        # bullet/backtick forms are exactly what the ci#813 gate rejects
        self.assertFalse(forgejo_pr.serves(
            {"body": "- Closes msgmate-io/open-chat-go-ci#1207\n", "head": {"ref": "x"}}, ticket))
        # a longer number must not be matched by a shorter ticket number
        self.assertFalse(forgejo_pr.serves(
            {"body": "Closes msgmate-io/open-chat-go-ci#12078\n", "head": {"ref": "ci/12078"}},
            ticket))

    def test_find_prints_the_lowest_matching_pull_request(self) -> None:
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io"
        os.environ["OPEN_CHAT_GIT_FORGEJO_TOKEN"] = SECRET
        pulls = [
            {"number": 31, "html_url": "u31", "body": "", "head": {"ref": "feat/ci1207-late"}},
            {"number": 12, "html_url": "u12", "body": "Closes msgmate-io/open-chat-go-ci#1207\n",
             "head": {"ref": "chore/consolidate-ci1207-forge-dev-loop"}},
            {"number": 9, "html_url": "u9", "body": "", "head": {"ref": "feat/other"}},
        ]

        def fake_request(base, path, method, secret, payload=None):
            self.assertEqual(method, "GET")
            if path == "/repos/open-chat/open-chat-go":
                return {"full_name": "open-chat/open-chat-go"}
            self.assertEqual(path, "/repos/open-chat/open-chat-go/pulls?state=open&limit=50")
            return pulls

        out = io.StringIO()
        with mock.patch.object(forgejo_pr, "request", fake_request), redirect_stdout(out):
            rc = forgejo_pr.main(["--repo", "open-chat/open-chat-go", "--find",
                                  "msgmate-io/open-chat-go-ci#1207"])

        self.assertEqual(rc, 0)
        printed = out.getvalue()
        self.assertIn("#12", printed)
        self.assertIn("chore/consolidate-ci1207-forge-dev-loop", printed)
        self.assertNotIn(SECRET, printed)

    def test_find_reports_absence_with_exit_code_3(self) -> None:
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io"
        os.environ["OPEN_CHAT_GIT_FORGEJO_TOKEN"] = SECRET

        def fake_request(base, path, method, secret, payload=None):
            if path == "/repos/open-chat/open-chat-go":
                return {"full_name": "open-chat/open-chat-go"}
            return [{"number": 9, "body": "", "head": {"ref": "feat/other"}}]

        out = io.StringIO()
        with mock.patch.object(forgejo_pr, "request", fake_request), redirect_stdout(out):
            rc = forgejo_pr.main(["--repo", "open-chat/open-chat-go", "--find",
                                  "msgmate-io/open-chat-go-ci#1207"])

        self.assertEqual(rc, 3)
        self.assertIn("no open pull request serves", out.getvalue())

    def test_find_dry_run_calls_nothing(self) -> None:
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io"
        os.environ["OPEN_CHAT_GIT_FORGEJO_TOKEN"] = SECRET

        def fake_request(*_args, **_kwargs):
            raise AssertionError("dry-run must not call the forge")

        out = io.StringIO()
        with mock.patch.object(forgejo_pr, "request", fake_request), redirect_stdout(out):
            rc = forgejo_pr.main(["--repo", "open-chat/open-chat-go", "--find",
                                  "msgmate-io/open-chat-go-ci#1207", "--dry-run"])

        self.assertEqual(rc, 0)
        self.assertNotIn(SECRET, out.getvalue())

    def test_head_and_title_are_required_without_find(self) -> None:
        os.environ["OPEN_CHAT_GIT_WEB_BASE"] = "https://git.msgmate.io"
        os.environ["OPEN_CHAT_GIT_FORGEJO_TOKEN"] = SECRET
        with redirect_stdout(io.StringIO()), self.assertRaises(SystemExit):
            forgejo_pr.main(["--repo", "open-chat/open-chat-go"])


if __name__ == "__main__":
    unittest.main()
