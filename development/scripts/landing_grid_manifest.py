#!/usr/bin/env python3
"""Build the landing simulation grid manifest from the published grid source (ci#1656).

There is no manifest JSON next to the published clips: the landing grid on
``/evaluations_and_benchmarks`` and ``/any_use_case`` is defined by the imports
of ``frontend/components/PreviewExamples.tsx`` in the
``product_landing_pages`` client. ``landing_grid_audit.py`` audits a manifest,
but it cannot see the grid unless somebody hands it one.

This module derives that manifest from the component source so the audit (and
the ticket's written audit table) run against what is *actually published*:

* every imported ``../assets/simulations/<file>`` becomes a tile,
* the tile ``id`` is the file name without its asset suffix,
* ``scenario`` is the tile id with the theme (and an optional ``-stage-<n>``
  variant) stripped, which is what the recording profiles key on,
* ``theme`` is the trailing ``-dark``/``-light`` marker, if any,
* ``kind`` distinguishes ``video`` clips from ``still``/``poster`` assets,
* same-scenario tiles are folded into ``pairs`` (dark next to light) and
  anything left over is listed under ``unpaired`` so a half-published pair is
  visible before it reaches the site.

Usage::

    python3 development/scripts/landing_grid_manifest.py \
        --source clients/integrations/product_landing_pages/frontend/components/PreviewExamples.tsx \
        --out /tmp/landing_manifest.json

The extracted manifest is intentionally conservative: it never invents tiles,
it only records what the component references, so a stale import (a clip that
no longer exists in the assets directory) stays visible as a tile and the audit
reports it as missing.
"""

from __future__ import annotations

import argparse
import json
import re
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Iterable, Sequence

# ``import codingFixDarkClip from "../assets/simulations/coding-fix-dark.mp4";``
IMPORT_RE = re.compile(
    r"""import\s+(?P<symbol>\w+)\s+from\s+["']"""
    r"""(?P<path>(?:\.\./)+assets/simulations/(?P<file>[^"']+))["']""",
)

ASSET_PREFIX = "assets/simulations/"
VIDEO_SUFFIXES = (".mp4", ".webm", ".mov", ".m4v")
POSTER_SUFFIXES = (".poster.jpg", ".poster.png", ".poster.webp")
STILL_SUFFIXES = (".jpg", ".jpeg", ".png", ".webp")
THEMES = ("dark", "light")
# Published clips carry an optional numbered segment marker after the theme:
# ``-stage-<n>`` storyboard parts and ``-beat-<n>`` highlight beats.
SEGMENT_RE = re.compile(r"-(?P<kind>stage|beat)-(?P<index>\d+)$")


@dataclass(frozen=True)
class GridTile:
    """One imported simulation asset, as referenced by the landing grid."""

    id: str
    path: str
    file: str
    symbol: str
    scenario: str
    theme: str | None = None
    stage: int | None = None
    beat: int | None = None
    kind: str = "video"

    def as_dict(self) -> dict[str, Any]:
        data: dict[str, Any] = {
            "id": self.id,
            "path": self.path,
            "scenario": self.scenario,
            "kind": self.kind,
            "symbol": self.symbol,
        }
        if self.theme is not None:
            data["theme"] = self.theme
        if self.stage is not None:
            data["stage"] = self.stage
        if self.beat is not None:
            data["beat"] = self.beat
        return data


def _asset_path(raw: str) -> str:
    """Normalise ``../assets/simulations/x.mp4`` to ``assets/simulations/x.mp4``."""

    marker = raw.find(ASSET_PREFIX)
    if marker < 0:
        return raw
    return raw[marker:]


def _split_suffix(name: str) -> tuple[str, str]:
    """Split a publish name into stem and *full* asset suffix.

    Handles two-part poster suffixes (``<clip>.poster.jpg``) so a poster is
    recognised as a poster instead of a still of a clip called ``<clip>.poster``.
    """

    lowered = name.lower()
    for suffix in POSTER_SUFFIXES + VIDEO_SUFFIXES + STILL_SUFFIXES:
        if lowered.endswith(suffix):
            return name[: -len(suffix)], lowered[-len(suffix) :]
    return name, ""


def _strip_poster_marker(stem: str) -> tuple[str, bool]:
    """Strip a trailing ``-poster``/``_poster`` marker from an image stem."""

    lowered = stem.lower()
    for marker in ("-poster", "_poster"):
        if lowered.endswith(marker):
            return stem[: -len(marker)], True
    return stem, False


def _asset_kind(suffix: str) -> str:
    if suffix in VIDEO_SUFFIXES:
        return "video"
    if suffix in POSTER_SUFFIXES:
        return "poster"
    return "still"


def classify(name: str) -> tuple[str, str | None, int | None, int | None, str]:
    """Return ``(scenario, theme, stage, beat, kind)`` for a published asset name."""

    stem, suffix = _split_suffix(name)
    kind = _asset_kind(suffix)
    stem, poster_marker = _strip_poster_marker(stem)
    if poster_marker and kind == "still":
        kind = "poster"

    stage: int | None = None
    beat: int | None = None
    segment = SEGMENT_RE.search(stem)
    if segment is not None:
        if segment.group("kind") == "stage":
            stage = int(segment.group("index"))
        else:
            beat = int(segment.group("index"))
        stem = stem[: segment.start()]

    theme: str | None = None
    for candidate in THEMES:
        if stem.endswith(f"-{candidate}"):
            theme = candidate
            stem = stem[: -(len(candidate) + 1)]
            break

    scenario = re.sub(r"-{2,}", "-", stem).strip("-") or stem
    return scenario, theme, stage, beat, kind


def parse_source(source: str) -> list[GridTile]:
    """Extract every simulation tile imported by the landing grid component."""

    tiles: list[GridTile] = []
    seen: set[str] = set()
    for match in IMPORT_RE.finditer(source):
        file = match.group("file")
        # The tile id is the publish name minus its *terminal* extension only, so
        # a clip and its ``<clip>.poster.jpg`` companion stay two distinct tiles
        # instead of collapsing onto the same id.
        tile_id = file.rsplit(".", 1)[0] if "." in file else file
        if tile_id in seen:
            continue
        seen.add(tile_id)
        scenario, theme, stage, beat, kind = classify(file)
        tiles.append(
            GridTile(
                id=tile_id,
                path=_asset_path(match.group("path")),
                file=file,
                symbol=match.group("symbol"),
                scenario=scenario,
                theme=theme,
                stage=stage,
                beat=beat,
                kind=kind,
            )
        )
    return tiles


def pair_tiles(tiles: Iterable[GridTile]) -> tuple[list[dict[str, Any]], list[dict[str, Any]]]:
    """Fold theme variants into side-by-side pairs; report unpaired tiles.

    A pair is keyed by scenario plus the numbered segment (a scenario can be
    published as a highlight clip, as numbered ``-beat-<n>`` clip beats and as
    ``-stage-<n>`` storyboard stills). Tiles without a theme cannot be paired
    and are reported as unpaired.
    """

    buckets: dict[tuple[str, int | None, int | None], dict[str, Any]] = {}
    for tile in tiles:
        if tile.kind != "video" or tile.theme is None:
            continue
        key = (tile.scenario, tile.stage, tile.beat)
        bucket = buckets.setdefault(key, {"scenario": tile.scenario, "clips": {}})
        if tile.stage is not None:
            bucket["stage"] = tile.stage
        if tile.beat is not None:
            bucket["beat"] = tile.beat
        bucket["clips"][tile.theme] = tile.id

    pairs: list[dict[str, Any]] = []
    unpaired: list[dict[str, Any]] = []
    for key in sorted(buckets, key=lambda item: (item[0], item[1] or 0, item[2] or 0)):
        bucket = buckets[key]
        clips = bucket["clips"]
        if all(theme in clips for theme in THEMES):
            entry: dict[str, Any] = {"scenario": bucket["scenario"]}
            if "stage" in bucket:
                entry["stage"] = bucket["stage"]
            if "beat" in bucket:
                entry["beat"] = bucket["beat"]
            entry.update({theme: clips[theme] for theme in THEMES})
            pairs.append(entry)
        else:
            missing = [theme for theme in THEMES if theme not in clips]
            unpaired.append(
                {
                    "scenario": bucket["scenario"],
                    "stage": bucket.get("stage"),
                    "beat": bucket.get("beat"),
                    "present": sorted(clips),
                    "missing_themes": missing,
                }
            )
    return pairs, unpaired


def build_manifest(source: str, *, source_name: str | None = None) -> dict[str, Any]:
    """Return the audit-ready manifest for the grid defined by *source*.

    Only *video* tiles are handed to the clip audit under ``tiles``: the landing
    grid also imports storyboard stills (``<clip>-stage-<n>.jpg``) and posters,
    which are deliberately static images and carry no clip provenance sidecar.
    Auditing them as clips would drown the real findings, so they are listed
    separately under ``stills`` where the "is this a frozen tile?" question is
    decided by whether the same scenario has a motion clip next to it.
    """

    assets = parse_source(source)
    videos = [tile for tile in assets if tile.kind == "video"]
    stills = [tile for tile in assets if tile.kind != "video"]
    pairs, unpaired = pair_tiles(videos)

    manifest: dict[str, Any] = {"tiles": [tile.as_dict() for tile in videos]}
    if source_name is not None:
        manifest["source"] = source_name
    manifest["pairs"] = pairs
    manifest["unpaired"] = unpaired
    manifest["stills"] = [tile.as_dict() for tile in stills]
    scenarios_with_motion = {tile.scenario for tile in videos}
    manifest["stills_without_motion"] = sorted(
        {tile.scenario for tile in stills if tile.scenario not in scenarios_with_motion}
    )
    return manifest


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description="Extract the published landing simulation grid manifest")
    parser.add_argument("--source", required=True, type=Path, help="landing grid component (PreviewExamples.tsx)")
    parser.add_argument("--out", type=Path, help="write the manifest JSON here (default: stdout)")
    args = parser.parse_args(argv)

    source = args.source.read_text(encoding="utf-8")
    manifest = build_manifest(source, source_name=str(args.source))
    text = json.dumps(manifest, indent=2) + "\n"
    if args.out is not None:
        args.out.write_text(text, encoding="utf-8")
    else:
        sys.stdout.write(text)

    tiles = manifest["tiles"]
    sys.stderr.write(
        f"landing grid manifest: {len(tiles)} tiles, "
        f"{len(manifest['pairs'])} pairs, {len(manifest['unpaired'])} unpaired\n"
    )
    return 0


if __name__ == "__main__":  # pragma: no cover - CLI entry point
    raise SystemExit(main())
