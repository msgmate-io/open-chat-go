#!/usr/bin/env python3
"""ci#1207: every CI credential rewrite must also cover the Forgejo git host.

The private integration checkouts declared in ``profile_setup.yaml`` live on
``https://git.msgmate.io`` (``development/ci``, ``development/helm``,
``clients/gomobile``, ``clients/llm_coding_agents``). A job that starts from a
GitHub-shaped environment only rewrites ``https://github.com/`` with its GitHub
token, so ``openchat-integrations setup --profile full-ci`` fails with an
authentication error while materializing the profile ("Materialize profile
(full-ci)") - the relayed failure class of ci#1207.

This test pins the invariant that keeps that from coming back: wherever a
workflow or composite action installs a ``url.<...>.insteadOf
"https://github.com/"`` rewrite, it must also install a guarded
``https://git.msgmate.io/`` rewrite using the Forgejo token, and it must warn
(never silently continue) when that token is absent.

Run: python3 development/scripts/tests/test_forgejo_git_credentials.py
"""
from __future__ import annotations

import pathlib
import re
import sys

ROOT = pathlib.Path(__file__).resolve().parents[3]
FORGEJO_HOST = "git.msgmate.io"
GITHUB_REWRITE = 'insteadOf "https://github.com/"'
FORGEJO_REWRITE = 'insteadOf "https://git.msgmate.io/"'
# A workflow job uses the secret directly, a composite action receives it as an
# input (the `secrets` context is not available inside composite actions).
TOKEN_NAMES = ("GIT_FORGEJO_TOKEN", "PROFILE_FORGEJO_TOKEN")

failures: list[str] = []


def fail(message: str) -> None:
    failures.append(message)


def ci_files() -> list[pathlib.Path]:
    dirs = [ROOT / ".forgejo" / "workflows", ROOT / ".forgejo" / "actions"]
    files: list[pathlib.Path] = []
    for directory in dirs:
        if not directory.is_dir():
            fail(f"{directory.relative_to(ROOT)} must exist")
            continue
        files.extend(sorted(p for p in directory.rglob("*.yml")))
        files.extend(sorted(p for p in directory.rglob("*.yaml")))
    return files


def main() -> int:
    files = ci_files()
    if not files:
        fail("no Forgejo workflow/action files found")
        return report()

    rewrites = 0
    for path in files:
        rel = path.relative_to(ROOT)
        text = path.read_text()
        for match in re.finditer(re.escape(GITHUB_REWRITE), text):
            rewrites += 1
            block = text[match.end(): match.end() + 900]
            if FORGEJO_REWRITE not in block:
                fail(
                    f"{rel}: a github.com credential rewrite is not followed by a "
                    f"guarded {FORGEJO_HOST} rewrite (ci#1207); private integration "
                    "clones would fail"
                )
                continue
            # The token is either a workflow secret or a composite-action input.
            if not any(t in block for t in TOKEN_NAMES):
                fail(
                    f"{rel}: the {FORGEJO_HOST} rewrite must use one of "
                    f"{', '.join(TOKEN_NAMES)}"
                )
            if "::warning::" not in block:
                fail(
                    f"{rel}: a missing Forgejo token must warn instead of "
                    "silently continuing (ci#1207)"
                )

    if rewrites == 0:
        fail("expected at least one github.com credential rewrite in the Forgejo CI tree")

    # profile_setup.yaml is the source of truth for what the rewrite must cover.
    setup = (ROOT / "profile_setup.yaml").read_text()
    if FORGEJO_HOST not in setup:
        fail(f"profile_setup.yaml no longer names {FORGEJO_HOST}; this guard is stale")

    # Every profile-setup caller must forward the Forgejo token as an input.
    callers = 0
    for path in sorted((ROOT / ".forgejo" / "workflows").glob("*.yaml")):
        text = path.read_text()
        for match in re.finditer(r"uses: \./\.forgejo/actions/profile-setup\n", text):
            callers += 1
            block = text[match.end(): match.end() + 600]
            if "forgejo_token:" not in block:
                fail(
                    f"{path.relative_to(ROOT)}: profile-setup is called without the "
                    "forgejo_token input, so private git.msgmate.io clones would fail (ci#1207)"
                )
    if callers == 0:
        fail("expected at least one profile-setup call site")

    return report()


def report() -> int:
    if failures:
        for message in failures:
            print(f"FAIL: {message}", file=sys.stderr)
        return 1
    print("ok: Forgejo git credentials are installed wherever GitHub ones are (ci#1207)")
    return 0


if __name__ == "__main__":
    sys.exit(main())
