#!/usr/bin/env python3
"""Publish the private sandbox interaction-recording preview grid.

The private sandbox recorder films one short clip per selected interaction
test and stitches them into a single labelled grid video.  This module owns
the presentation half of that job:

* it renders the private preview comment (marker delimited, so the recorder
  updates it in place instead of re-posting on every run), and
* it resolves the *carrier* to publish on: the automatic ``[Dev promotion]``
  pull request while one is open, otherwise the recording-preview tracker
  issue (msgmate-io/open-chat-go-ci#1476).

Everything here is pure (no network I/O), so it is unit tested without any
credentials; only private CI links are ever rendered - never tokens,
kubeconfig or user data.
"""

from __future__ import annotations

MARKER = "<!-- open-chat-sandbox-recording-grid -->"
TRACKER_ISSUE = 1476
PROMOTION_TITLE_PREFIX = "[Dev promotion]"
CI_REPO = "msgmate-io/open-chat-go-ci"
CI_BASE = "https://git.msgmate.io"


def is_promotion_pr(title):
    """True for the automatic dev->main promotion PR."""
    return (title or "").strip().startswith(PROMOTION_TITLE_PREFIX)


def resolve_carrier(open_pulls, tracker_issue=TRACKER_ISSUE):
    """Return the carrier for the grid comment.

    The promotion PR wins while it exists so the grid lands next to the
    change it previews; otherwise the tracker issue keeps the previews
    refreshed.  Returns ``{"kind", "number", "reason"}``.
    """
    for pull in open_pulls or ():
        if is_promotion_pr(pull.get("title", "")):
            return {
                "kind": "pull",
                "number": int(pull["number"]),
                "reason": "promotion-pr-open",
            }
    return {
        "kind": "issue",
        "number": int(tracker_issue),
        "reason": "no-promotion-pr",
    }


def run_url(run_id):
    return f"{CI_BASE}/{CI_REPO}/actions/runs/{int(run_id)}"


def artifact_url(artifact_id):
    # Web form used by the private grid comment (authenticated download).
    return f"{CI_BASE}/{CI_REPO}/actions/artifacts/{int(artifact_id)}/zip"


def human_size(num_bytes):
    value = float(num_bytes)
    for unit in ("B", "KB", "MB", "GB"):
        if value < 1024 or unit == "GB":
            return f"{value:.1f} {unit}"
        value /= 1024.0
    return f"{value:.1f} GB"


def render_comment(*, run_id, model, recordings, grid_artifact_id, passed=None):
    """Render the marker-delimited private preview comment.

    ``recordings`` is a sequence of mappings with ``name``, ``duration_s``,
    ``size_bytes``, ``model`` and ``artifact_id``.  ``passed`` defaults to the
    number of rendered recordings (the recorder only selects passing tests).
    """
    recordings = list(recordings)
    if not recordings:
        raise ValueError("no recordings to preview")
    passed = len(recordings) if passed is None else int(passed)
    model = model or recordings[0].get("model", "")
    lines = [
        MARKER,
        "## \U0001f3ac Sandbox interaction recordings \u2014 private preview grid",
        "",
        f"All **{passed}** selected interaction recording(s) passed, so here is "
        "a curated private preview of what the promotion will ship. Every link "
        "points into the **private CI repository** and requires authentication "
        "\u2014 nothing here is public.",
        "",
        f"- **Private run:** [{int(run_id)}]({run_url(run_id)})",
        f"- **Model:** `{model}`",
    ]
    if grid_artifact_id:
        lines.append(
            "- **Grid video (private):** "
            f"[all clips in one labelled grid]({artifact_url(grid_artifact_id)})"
        )
    lines += [
        f"- **Coverage:** {passed}/{passed} passed, {len(recordings)}/"
        f"{len(recordings)} recordings shown",
        "",
        "| # | Test | Duration | Size | Model | Private preview |",
        "|---|---|---|---|---|---|",
    ]
    for index, item in enumerate(recordings, 1):
        lines.append(
            "| {idx} | `{name}` | {dur:.1f}s | {size} | `{model}` | "
            "[private clip]({url}) |".format(
                idx=index,
                name=item["name"],
                dur=float(item.get("duration_s", 0.0)),
                size=human_size(item.get("size_bytes", 0)),
                model=item.get("model", model),
                url=artifact_url(item["artifact_id"]),
            )
        )
    lines += [
        "",
        "<sub>Updated in place by the private sandbox recorder; "
        "private-only links.</sub>",
        "",
    ]
    return "\n".join(lines)


def find_marked_comment(comments):
    """Id of the existing grid comment, or ``None`` when none was posted yet."""
    for comment in comments or ():
        if MARKER in (comment.get("body") or ""):
            return comment.get("id")
    return None
