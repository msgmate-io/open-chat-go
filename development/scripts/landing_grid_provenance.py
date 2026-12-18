#!/usr/bin/env python3
"""Panel, health and provenance metadata for the landing simulation grid (ci#1660).

The landing grid at ``/evaluations_and_benchmarks`` (and the clips linked from
``/any_use_case``) is generated from the grid manifest built by
``landing_grid_manifest.py``. That manifest knows *which* asset backs a tile, but
it does not know:

* whether the recording is a **single-actor** clip or a **two-app recording**
  whose video carries an Open-Chat panel on the left and a Forgejo panel on the
  right,
* which **provider/model/run** recorded it and when it was last refreshed,
* whether the clip is **stale or degraded** (e.g. a frozen frame, a truncated
  capture), because a tile that renders a frozen frame is worse than no tile.

This module adds that layer without touching the asset-naming contract of the
generator: it takes a published grid manifest (plus an optional recording
provenance sidecar keyed by scenario) and returns the same manifest with a
``panels``/``health``/``provenance`` block per tile, so the frontend can render
a labelled two-panel preview, a subtle provenance line and an explicit
degraded/missing marker instead of an empty media placeholder.

Design rules:

* additive only - unknown inputs are passed through untouched,
* deterministic - the output is stable JSON, so it can be diffed in a report,
* never invents provenance - missing metadata is reported as missing, not as a
  plausible-looking default,
* a degraded or missing clip is *marked*, not silently dropped, so the audit
  report keeps it visible while the grid can hide it.
"""

from __future__ import annotations

import argparse
import json
import sys
from pathlib import Path
from typing import Any, Iterable, Mapping, Sequence

SIDES = ("left", "right")

#: Panel labels for a two-app recording. The Open-Chat UI is always recorded on
#: the left panel and the Forgejo (or other integrated app) UI on the right, so
#: the label of the right panel is derived from the integrated app name.
DEFAULT_LEFT_LABEL = "Open-Chat"
DEFAULT_RIGHT_LABEL = "Forgejo"

#: Scenarios whose recording shows two apps at once, keyed by the right-hand
#: (integrated application) label. Everything else is a single-actor recording.
TWO_APP_RIGHT_LABELS: dict[str, str] = {
    "forgejo": DEFAULT_RIGHT_LABEL,
}

#: Actions shown on each panel of a two-app recording, used for the tile
#: description so a Forgejo tile says which app is on which side and what the
#: viewer is looking at.
TWO_APP_ACTIONS: dict[str, dict[str, str]] = {
    "forgejo": {
        "left": "the agent session answering the issue in Open-Chat",
        "right": "the issue, branch and pull request in Forgejo",
    },
}


def _scenario_key(value: str) -> str:
    """Return the lower-cased token used to recognise a two-app scenario."""

    return value.strip().lower()


def _right_token_for(scenario: str) -> str | None:
    """Return the integrated-app token when *scenario* records two apps."""

    key = _scenario_key(scenario)
    for token in TWO_APP_RIGHT_LABELS:
        if key == token or key.startswith(f"{token}-") or key.endswith(f"-{token}"):
            return token
    return None


def _right_label_for(scenario: str) -> str | None:
    """Return the right-hand app label when *scenario* records two apps."""

    token = _right_token_for(scenario)
    return TWO_APP_RIGHT_LABELS[token] if token is not None else None


def is_two_app(scenario: str) -> bool:
    """True when the recording for *scenario* shows two apps side by side."""

    return _right_label_for(scenario) is not None


def panels_for(scenario: str) -> list[dict[str, Any]]:
    """Return the ordered panel layout for *scenario*.

    A single-actor recording returns one full-width panel with no side label, so
    the grid can keep rendering it exactly as before.
    """

    right_label = _right_label_for(scenario)
    if right_label is None:
        return [{"side": "single", "label": None, "width": 1.0}]

    token = _right_token_for(scenario)
    actions = TWO_APP_ACTIONS.get(token or "", {})
    panels: list[dict[str, Any]] = [
        {
            "side": "left",
            "label": DEFAULT_LEFT_LABEL,
            "width": 0.5,
            "actions": actions.get("left"),
        },
        {
            "side": "right",
            "label": right_label,
            "width": 0.5,
            "actions": actions.get("right"),
        },
    ]
    return panels


def describe_two_app(scenario: str, title: str) -> str | None:
    """Return a description naming each app/panel and its actions."""

    right_label = _right_label_for(scenario)
    if right_label is None:
        return None
    panels = panels_for(scenario)
    left, right = panels[0], panels[1]
    left_actions = left.get("actions") or "the agent working in Open-Chat"
    right_actions = right.get("actions") or f"the result in {right_label}"
    return (
        f"Two apps side by side: {left['label']} on the left shows {left_actions}, "
        f"{right_label} on the right shows {right_actions}. {title}"
    ).strip()


def health_for(
    *,
    asset_present: bool,
    provenance: Mapping[str, Any] | None = None,
    degraded_reason: str | None = None,
) -> dict[str, Any]:
    """Return the health block for one recording.

    ``state`` is one of ``ok``, ``degraded`` or ``missing``. A missing asset or
    an explicitly reported degradation is never treated as healthy, so the grid
    can mark or hide the tile instead of showing a broken/empty placeholder.
    """

    record = provenance or {}
    reasons: list[str] = []
    if not asset_present:
        reasons.append("asset missing from the published bundle")
    declared = record.get("degraded")
    if isinstance(declared, str) and declared.strip():
        reasons.append(declared.strip())
    elif declared is True:
        reasons.append("recording flagged degraded by the recorder")
    if degraded_reason:
        reasons.append(degraded_reason.strip())

    if not asset_present:
        state = "missing"
    elif reasons:
        state = "degraded"
    else:
        state = "ok"

    return {
        "state": state,
        "degraded": state != "ok",
        "reasons": reasons,
        # The grid hides missing media entirely and fades degraded media, but a
        # degraded clip still carries a usable poster.
        "hide_media": state == "missing",
        "usable": state == "ok",
    }


def provenance_for(
    scenario: str,
    provenance: Mapping[str, Any] | None = None,
) -> dict[str, Any]:
    """Return the provenance/health block for a tile, or an empty marker.

    Only keys that are actually known are emitted; a tile with no recorded
    provenance simply reports ``available: False`` instead of fake defaults.
    """

    record = provenance or {}
    data: dict[str, Any] = {}
    for field in (
        "run_id",
        "recorded_at",
        "provider",
        "model",
        "image",
        "duration_seconds",
    ):
        value = record.get(field)
        if value is not None and value != "":
            data[field] = value

    themes = record.get("themes") or record.get("theme_variants")
    if isinstance(themes, (list, tuple)) and themes:
        data["themes"] = sorted({str(theme) for theme in themes})

    data["available"] = bool(data)
    data["scenario"] = scenario
    return data


def enrich_tile(
    tile: Mapping[str, Any],
    *,
    provenance: Mapping[str, Any] | None = None,
    asset_present: bool = True,
) -> dict[str, Any]:
    """Return *tile* with the panel, health and provenance blocks added."""

    scenario = str(tile.get("scenario") or tile.get("id") or "")
    enriched = dict(tile)
    panels = panels_for(scenario)
    enriched["panels"] = panels
    enriched["two_app"] = len(panels) > 1
    enriched["health"] = health_for(
        asset_present=asset_present, provenance=provenance
    )
    enriched["provenance"] = provenance_for(scenario, provenance)

    if enriched["two_app"]:
        title = str(tile.get("title") or "")
        description = describe_two_app(scenario, title)
        if description:
            enriched["description"] = description
    return enriched


def provenance_index(
    records: Iterable[Mapping[str, Any]] | None,
) -> dict[str, Mapping[str, Any]]:
    """Index provenance records by the scenarios they cover."""

    index: dict[str, Mapping[str, Any]] = {}
    for record in records or ():
        scenarios = record.get("scenarios")
        if isinstance(scenarios, str):
            scenarios = [scenarios]
        for scenario in scenarios or ():
            index[str(scenario)] = record
    return index


def enrich_manifest(
    manifest: Mapping[str, Any],
    *,
    provenance_records: Iterable[Mapping[str, Any]] | None = None,
    missing_assets: Iterable[str] | None = None,
) -> dict[str, Any]:
    """Return *manifest* with panel/health/provenance metadata on every tile."""

    index = provenance_index(provenance_records)
    missing = {str(path) for path in missing_assets or ()}

    enriched = dict(manifest)
    for key in ("tiles", "stills"):
        entries = manifest.get(key)
        if not isinstance(entries, list):
            continue
        enriched[key] = [
            enrich_tile(
                tile,
                provenance=index.get(str(tile.get("scenario") or "")),
                asset_present=str(tile.get("path") or "") not in missing,
            )
            for tile in entries
            if isinstance(tile, Mapping)
        ]

    # Pairs carry the same panel/health information so a side-by-side preview
    # can be rendered from a pair entry directly.
    pairs = manifest.get("pairs")
    if isinstance(pairs, list):
        enriched["pairs"] = [
            enrich_tile(
                pair,
                provenance=index.get(str(pair.get("scenario") or "")),
                asset_present=all(
                    str(pair.get(theme))
                    and str(pair.get(("path_" + theme), pair.get("scenario")))
                    not in missing
                    for theme in ("dark", "light")
                ),
            )
            if isinstance(pair, Mapping)
            else pair
            for pair in pairs
        ]

    tiles = enriched.get("tiles") or []
    enriched["summary"] = {
        "tiles": len(tiles),
        "two_app": sum(1 for tile in tiles if tile.get("two_app")),
        "degraded": sum(
            1 for tile in tiles if tile.get("health", {}).get("state") == "degraded"
        ),
        "missing": sum(
            1 for tile in tiles if tile.get("health", {}).get("state") == "missing"
        ),
    }
    return enriched


def load_records(path: Path | None) -> list[Mapping[str, Any]]:
    """Load a provenance sidecar (``{"recordings": [...]}`` or a bare list)."""

    if path is None:
        return []
    data = json.loads(path.read_text(encoding="utf-8"))
    if isinstance(data, Mapping):
        records = data.get("recordings") or data.get("runs") or []
    else:
        records = data
    return [record for record in records if isinstance(record, Mapping)]


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(
        description=(
            "Add panel/health/provenance metadata to a landing grid manifest "
            "(ci#1660)."
        )
    )
    parser.add_argument("manifest", type=Path, help="grid manifest JSON")
    parser.add_argument(
        "--provenance",
        type=Path,
        default=None,
        help="recording provenance sidecar keyed by scenario",
    )
    parser.add_argument(
        "--missing-asset",
        action="append",
        default=[],
        help="asset path that is not present in the published bundle",
    )
    parser.add_argument("--out", type=Path, default=None, help="output JSON path")
    args = parser.parse_args(argv)

    manifest = json.loads(args.manifest.read_text(encoding="utf-8"))
    enriched = enrich_manifest(
        manifest,
        provenance_records=load_records(args.provenance),
        missing_assets=args.missing_asset,
    )
    text = json.dumps(enriched, indent=2) + "\n"
    if args.out is not None:
        args.out.write_text(text, encoding="utf-8")
    else:
        sys.stdout.write(text)

    summary = enriched["summary"]
    sys.stderr.write(
        f"landing grid provenance: {summary['tiles']} tiles, "
        f"{summary['two_app']} two-app, {summary['degraded']} degraded, "
        f"{summary['missing']} missing\n"
    )
    return 0


if __name__ == "__main__":  # pragma: no cover - CLI entry point
    raise SystemExit(main())
