#!/usr/bin/env python3
"""Regression guard for the Forgejo credential rewrites (ci#1207).

The development repositories live on ``git.msgmate.io`` while GitHub stays the
mirror/backup path. Two things broke private clones in CI:

1. the credential helper only installed a ``https://github.com`` rewrite, so a
   Forgejo token was never applied to a ``git.msgmate.io`` clone;
2. ``actions/checkout`` installs a *global*
   ``url.git@git.msgmate.io:.insteadOf https://git.msgmate.io/`` rule for
   submodule fetches. git applies the FIRST matching ``insteadOf``, so that
   unauthenticated SSH rewrite won over the ``oauth2:`` rewrite and every
   ``openchat-integrations setup`` clone failed with
   ``403 / Permission denied (publickey)``.

These tests pin both halves. Deliberately stdlib-only and hermetic: no network,
no git remote, no cluster.
"""

from __future__ import annotations

import os
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(REPO_ROOT / "development" / "build-tools"))

from openchat_integrations import credentials  # noqa: E402

GIT_CONFIG_ENV = ("GIT_CONFIG_COUNT", "GIT_CONFIG_KEY_0", "GIT_CONFIG_VALUE_0",
                  "GIT_CONFIG_KEY_1", "GIT_CONFIG_VALUE_1")


def _rewrites() -> dict[str, str]:
    count = int(os.environ.get("GIT_CONFIG_COUNT", "0"))
    return {
        os.environ[f"GIT_CONFIG_KEY_{i}"]: os.environ[f"GIT_CONFIG_VALUE_{i}"]
        for i in range(count)
    }


class ConfigureTest(unittest.TestCase):
    def setUp(self) -> None:
        self._saved = {name: os.environ.get(name) for name in GIT_CONFIG_ENV}
        for name in GIT_CONFIG_ENV:
            os.environ.pop(name, None)
        self._saved_env = {
            name: os.environ.pop(name, None)
            for name in ("GITHUB_TOKEN", "GH_TOKEN",
                         "OPEN_CHAT_FORGEJO_POST_TOKEN", "FORGEJO_TOKEN",
                         "OPENCHAT_HOST_HOME")
        }

    def tearDown(self) -> None:
        for name in GIT_CONFIG_ENV:
            os.environ.pop(name, None)
            if self._saved.get(name) is not None:
                os.environ[name] = self._saved[name]  # type: ignore[index]
        for name, value in self._saved_env.items():
            os.environ.pop(name, None)
            if value is not None:
                os.environ[name] = value

    def test_forgejo_token_rewrites_git_msgmate_io(self) -> None:
        os.environ["OPEN_CHAT_FORGEJO_POST_TOKEN"] = "fj-token"

        self.assertTrue(credentials.configure(log=lambda _msg: None))

        rewrites = _rewrites()
        key = "url.https://oauth2:fj-token@git.msgmate.io/.insteadOf"
        self.assertIn(key, rewrites)
        self.assertEqual(rewrites[key], "https://git.msgmate.io/")

    def test_github_token_still_rewrites_github(self) -> None:
        os.environ["GITHUB_TOKEN"] = "gh-token"

        self.assertTrue(credentials.configure(log=lambda _msg: None))

        rewrites = _rewrites()
        key = "url.https://x-access-token:gh-token@github.com/.insteadOf"
        self.assertIn(key, rewrites)
        self.assertEqual(rewrites[key], "https://github.com/")

    def test_both_hosts_are_configured_together(self) -> None:
        os.environ["GITHUB_TOKEN"] = "gh-token"
        os.environ["OPEN_CHAT_FORGEJO_POST_TOKEN"] = "fj-token"

        self.assertTrue(credentials.configure(log=lambda _msg: None))

        rewrites = _rewrites()
        self.assertEqual(len(rewrites), 2)
        self.assertIn("url.https://x-access-token:gh-token@github.com/.insteadOf", rewrites)
        self.assertIn("url.https://oauth2:fj-token@git.msgmate.io/.insteadOf", rewrites)

    def test_git_credentials_store_is_matched_per_host(self) -> None:
        with tempfile.TemporaryDirectory() as home:
            Path(home, ".git-credentials").write_text(
                "https://user:github-secret@github.com\n"
                "https://user:forgejo-secret@git.msgmate.io\n",
                encoding="utf-8",
            )
            self.assertEqual(
                credentials._token_from_credentials(Path(home), "git.msgmate.io"),
                "forgejo-secret",
            )
            self.assertEqual(
                credentials._token_from_credentials(Path(home)), "github-secret"
            )


class NeutralizeRewritesTest(unittest.TestCase):
    """A conflicting global rewrite must not defeat the token rewrite."""

    def setUp(self) -> None:
        self._tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self._tmp.cleanup)
        self._cfg = Path(self._tmp.name, "gitconfig")
        self._cfg.write_text(
            '[url "git@git.msgmate.io:"]\n'
            "\tinsteadOf = https://git.msgmate.io/\n"
            '[url "org-22@github.com:"]\n'
            "\tinsteadOf = https://git.msgmate.io/\n"
            '[url "unrelated@example.com:"]\n'
            "\tinsteadOf = https://example.com/\n",
            encoding="utf-8",
        )
        self._saved = os.environ.get("GIT_CONFIG_GLOBAL")
        os.environ["GIT_CONFIG_GLOBAL"] = str(self._cfg)

    def tearDown(self) -> None:
        os.environ.pop("GIT_CONFIG_COUNT", None)
        if self._saved is None:
            os.environ.pop("GIT_CONFIG_GLOBAL", None)
        else:
            os.environ["GIT_CONFIG_GLOBAL"] = self._saved

    def _global_rewrites(self) -> str:
        return subprocess.run(
            ["git", "config", "--global", "--get-regexp", "insteadof"],
            capture_output=True, text=True, check=False,
        ).stdout

    def test_conflicting_rewrites_for_the_host_are_removed(self) -> None:
        credentials._neutralize_rewrites(
            ["https://git.msgmate.io"], log=lambda _msg: None
        )
        remaining = self._global_rewrites()
        self.assertNotIn("git@git.msgmate.io", remaining)
        self.assertNotIn("org-22@github.com", remaining)

    def test_unrelated_host_rewrites_are_left_alone(self) -> None:
        credentials._neutralize_rewrites(
            ["https://git.msgmate.io"], log=lambda _msg: None
        )
        self.assertIn("example.com", self._global_rewrites())

    def test_trailing_slash_on_the_configured_host_still_matches(self) -> None:
        # The global rule value carries a trailing slash; the configured host
        # does not. Both must be normalised or the rewrite is never removed.
        credentials._neutralize_rewrites(
            ["https://git.msgmate.io/"], log=lambda _msg: None
        )
        self.assertNotIn("git@git.msgmate.io", self._global_rewrites())

    def test_authenticated_rewrite_is_not_removed(self) -> None:
        # ci#1207 regression: an ``oauth2:<token>@host`` rule IS the credential.
        # Removing it deletes the only working rewrite and the clone then falls
        # through to the unauthenticated SSH rules.
        with self._cfg.open("a", encoding="utf-8") as handle:
            handle.write(
                '[url "https://oauth2:SECRET@git.msgmate.io/"]\n'
                "\tinsteadOf = https://git.msgmate.io/\n"
            )
        credentials._neutralize_rewrites(
            ["https://git.msgmate.io"], log=lambda _msg: None
        )
        remaining = self._global_rewrites()
        self.assertIn("oauth2:SECRET@git.msgmate.io", remaining)
        self.assertNotIn("git@git.msgmate.io", remaining)

    def test_checkout_extraheader_is_removed(self) -> None:
        # ci#1207: actions/checkout sets a GLOBAL
        # ``http.https://<host>/.extraheader AUTHORIZATION: basic <token>``
        # which replays the checkout token as basic auth; Forgejo answers 403
        # "User permission denied" even when the rewrite is correct.
        subprocess.run(
            ["git", "config", "--global", "http.https://git.msgmate.io/.extraheader",
             "AUTHORIZATION: basic Zm9vOmJhcg=="],
            check=True,
        )
        credentials._neutralize_rewrites(
            ["https://git.msgmate.io"], log=lambda _msg: None
        )
        got = subprocess.run(
            ["git", "config", "--global", "--get",
             "http.https://git.msgmate.io/.extraheader"],
            capture_output=True, text=True, check=False,
        )
        self.assertNotEqual(got.returncode, 0, got.stdout)


if __name__ == "__main__":
    unittest.main()
