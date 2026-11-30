#!/usr/bin/env python3
"""Hermetic check for the forge-agnostic development-loop ticket plan (ci#1207).

No Go, no network, no credentials: it only asserts that a ticket reference on
*either* forge resolves to the same PR contract, because a development agent
must never guess the tracker host, the code trunk or the merge-gate line.
"""

import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[3]
sys.path.insert(0, str(ROOT / "development" / "scripts"))
import devloop_ticket_ref as ref  # noqa: E402

FORGEJO = "https://git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"
GITHUB = "https://github.com/msgmate-io/open-chat-go-ci/issues/1207"


def main() -> int:
    fails = 0

    for raw in (FORGEJO, GITHUB, "msgmate-io/open-chat-go-ci#1207"):
        parsed = ref.parse(ref.strip_credentials(raw))
        if parsed is None or parsed.number != 1207:
            print(f"FAIL: cannot resolve {raw}")
            fails += 1
            continue
        plan = parsed.plan("msgmate-io/open-chat-go", "dev", "test")
        if plan["CLOSES"] != "Closes msgmate-io/open-chat-go-ci#1207":
            print(f"FAIL: wrong merge-gate line for {raw}: {plan['CLOSES']}")
            fails += 1
        if plan["BASE"] != "dev" or plan["LABEL"] != "test":
            print(f"FAIL: wrong trunk/label for {raw}")
            fails += 1
        if plan["TRACKER_REPO"] != "msgmate-io/open-chat-go-ci":
            print(f"FAIL: wrong tracker repo for {raw}")
            fails += 1

    # The host still has to be preserved: the ticket lives on Forgejo, the PR
    # does not, and the agent needs to know which is which.
    forgejo = ref.parse(FORGEJO)
    if forgejo is None or forgejo.host != "git.msgmate.io":
        print("FAIL: Forgejo ticket host was not preserved")
        fails += 1

    # A reference carrying userinfo must never echo the credential.
    dirty = "https://bot:s3cr3t@git.msgmate.io/msgmate-io/open-chat-go-ci/issues/1207"
    cleaned = ref.strip_credentials(dirty)
    if "s3cr3t" in cleaned or ref.parse(cleaned) is None:
        print("FAIL: credential stripping broke or leaked the reference")
        fails += 1

    # Unknown shapes must fail closed instead of inventing a plan.
    for bad in ("", "not a ref", "https://git.msgmate.io/msgmate-io"):
        if ref.parse(bad) is not None:
            print(f"FAIL: accepted unresolvable reference {bad!r}")
            fails += 1

    out = subprocess.run(
        [sys.executable, str(ROOT / "development" / "scripts" / "devloop_ticket_ref.py"), FORGEJO],
        capture_output=True,
        text=True,
        check=False,
    )
    if out.returncode != 0 or "CLOSES=Closes msgmate-io/open-chat-go-ci#1207" not in out.stdout:
        print(f"FAIL: CLI did not emit the plan (exit {out.returncode})")
        fails += 1

    if fails:
        print(f"FAIL: {fails} devloop ticket-ref check(s)")
        return 1
    print("ok: forge-agnostic devloop ticket plan is stable")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
