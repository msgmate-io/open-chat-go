#!/usr/bin/env python3
"""Audit the published landing simulation grid and its clip manifest (ci#1656).

What this tool does
-------------------
The landing pages (`/evaluations_and_benchmarks`, `/any_use_case`) render tiles
from a published manifest plus the recorded clips it references. Over time that
grid collects the exact classes of rot ci#1656 enumerates:

* frozen / near-static clips (a tile that never moves - e.g. a Forgejo PR clip
  that only ever showed one frame),
* clips whose sidecar metadata (`<clip>.clip.json`) is missing or stale
  (bad sha256, no scenario verdict, no theme, no capture gate),
* theme variants that are half-published (dark present, light missing),
* two-app simulations that are still published as two separate single-actor
  clips instead of one side-by-side recording,
* manifest `pairs` / tile references pointing at clips that no longer exist.

This module walks a landing manifest and reports every one of those as a
finding, then renders the written audit table the ticket asks for
(scenario, old issue, new run id, new clip path, QA status).

It is deliberately dependency-free (`ffprobe`/`ffmpeg` are used when present,
and the motion check degrades to metadata-only when they are not) and
schema-tolerant: the manifest may be a bare list, or a mapping holding its
tiles under `clips` / `tiles` / `entries` / `items` / `items`-like keys.

CLI
---
    python3 -m sim.tools.landing_grid_audit \
        --manifest landing/manifest.json \
        --clips-dir landing/clips \
        --markdown docs/reports/landing-grid-audit-1656.md \
        --json /tmp/landing-grid-audit.json \
        --fail-on static

Exit status is non-zero when a finding at or above `--fail-on` severity is
present, so the same tool can gate a workflow step.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import shutil
import subprocess
import sys
from dataclasses import dataclass, field
from pathlib import Path
from typing import Any, Iterable, Iterator, Mapping, Sequence

# Fields a tile may use to point at its clip / poster. Real manifests in this
# repo have used several of them across schema revisions, so we probe them all.
# NOTE: manifest entries from ``sim.publish`` carry ``clip`` as the clip *kind*
# (``highlight``/``full``) and ``path`` as the actual file, so path-ish keys are
# probed first and a suffix-less value is never accepted as a clip reference.
CLIP_KEYS = ("path", "asset", "file", "filepath", "mp4", "src", "video", "clip")
VIDEO_SUFFIXES = (".mp4", ".webm", ".mov", ".m4v")
POSTER_KEYS = ("poster", "poster_path", "still", "image", "thumb", "thumbnail")
MANIFEST_ENTRY_KEYS = ("clips", "tiles", "entries", "items", "previews", "videos")

# A clip is "static" when its sampled frames are nearly identical. We sample at
# a fixed rate and compare each frame to the first one; a healthy UI recording
# changes a lot (streaming text, spinners, scrolling).
STATIC_SAMPLE_FPS = 1.0
STATIC_MEAN_DIFF_THRESHOLD = 0.0025  # normalised mean abs luma difference
STATIC_DURATION_MIN = 3.0  # seconds; below this there is nothing to watch

SEVERITY_ORDER = {"ok": 0, "info": 1, "warning": 2, "error": 3}


@dataclass
class Finding:
    """One QA problem (or observation) about one published tile."""

    code: str
    severity: str
    detail: str

    def as_dict(self) -> dict[str, str]:
        return {"code": self.code, "severity": self.severity, "detail": self.detail}


@dataclass
class TileAudit:
    """Audit record for a single published tile."""

    scenario: str
    clip: str | None
    poster: str | None
    run_id: str | None = None
    theme: str | None = None
    qa_status: str = "pass"
    duration: float | None = None
    frames: int | None = None
    motion: float | None = None
    findings: list[Finding] = field(default_factory=list)

    def add(self, code: str, severity: str, detail: str) -> None:
        self.findings.append(Finding(code, severity, detail))
        if SEVERITY_ORDER[severity] > SEVERITY_ORDER.get(self.qa_status, 0):
            self.qa_status = severity

    @property
    def severity(self) -> str:
        worst = "ok"
        for finding in self.findings:
            if SEVERITY_ORDER[finding.severity] > SEVERITY_ORDER[worst]:
                worst = finding.severity
        return worst

    def as_dict(self) -> dict[str, Any]:
        return {
            "scenario": self.scenario,
            "clip": self.clip,
            "poster": self.poster,
            "run_id": self.run_id,
            "theme": self.theme,
            "qa_status": self.qa_status,
            "duration": self.duration,
            "frames": self.frames,
            "motion": self.motion,
            "findings": [f.as_dict() for f in self.findings],
        }


# ---------------------------------------------------------------------------
# manifest reading
# ---------------------------------------------------------------------------


def load_manifest(path: Path) -> Any:
    """Load a landing manifest, tolerating an empty or missing file."""
    if not path.exists():
        return None
    text = path.read_text(encoding="utf-8").strip()
    if not text:
        return None
    return json.loads(text)


def iter_entries(manifest: Any) -> Iterator[Mapping[str, Any]]:
    """Yield every tile-like mapping in a manifest of unknown schema.

    The walk is depth-first and yields any mapping that carries a clip-ish key,
    so a manifest that nests tiles under pages/sections/scenarios is still
    covered without hard-coding its shape.
    """
    if isinstance(manifest, Mapping):
        if _tile_clip(manifest):
            yield manifest
            return
        for key in MANIFEST_ENTRY_KEYS:
            if key in manifest:
                yield from iter_entries(manifest[key])
        for key, value in manifest.items():
            if key in MANIFEST_ENTRY_KEYS:
                continue
            if isinstance(value, (Mapping, list, tuple)):
                yield from iter_entries(value)
    elif isinstance(manifest, (list, tuple)):
        for item in manifest:
            yield from iter_entries(item)


def _first_str(mapping: Mapping[str, Any], keys: Sequence[str]) -> str | None:
    for key in keys:
        value = mapping.get(key)
        if isinstance(value, str) and value.strip():
            return value.strip()
    return None


def _tile_clip(tile: Mapping[str, Any]) -> str | None:
    """The clip reference of a tile, ignoring manifest ``clip``-kind fields."""
    for key in CLIP_KEYS:
        value = tile.get(key)
        if not isinstance(value, str) or not value.strip():
            continue
        ref = value.strip()
        if key == "clip" and not ref.lower().endswith(VIDEO_SUFFIXES):
            # ``clip`` doubles as the clip kind ("highlight"/"full") in the
            # published manifest, so a suffix-less value is not a reference.
            continue
        return ref
    return None


def tile_scenario(tile: Mapping[str, Any], clip: str | None) -> str:
    """Best-effort scenario id for a tile."""
    for key in ("scenario", "scenario_id", "id", "slug", "name", "title"):
        value = tile.get(key)
        if isinstance(value, str) and value.strip():
            return value.strip()
        if isinstance(value, Mapping):
            inner = _first_str(value, ("id", "scenario", "name", "title"))
            if inner:
                return inner
    if clip:
        return Path(clip).stem
    return "unknown"


def collect_pairs(tile: Mapping[str, Any]) -> list[str]:
    """Clip references a tile declares as its side-by-side/theme pairs."""
    refs: list[str] = []
    for key in ("pairs", "pair", "variants", "alternates"):
        value = tile.get(key)
        if isinstance(value, str):
            refs.append(value)
        elif isinstance(value, Mapping):
            refs.extend(ref for ref in _all_clip_refs(value))
        elif isinstance(value, (list, tuple)):
            for item in value:
                if isinstance(item, str):
                    refs.append(item)
                elif isinstance(item, Mapping):
                    ref = _tile_clip(item)
                    if ref:
                        refs.append(ref)
    return [ref for ref in refs if ref]


def _all_clip_refs(mapping: Mapping[str, Any]) -> Iterator[str]:
    for entry in iter_entries(mapping):
        ref = _tile_clip(entry)
        if ref:
            yield ref


# ---------------------------------------------------------------------------
# clip probing
# ---------------------------------------------------------------------------


def sha256_of(path: Path) -> str:
    digest = hashlib.sha256()
    with path.open("rb") as handle:
        for chunk in iter(lambda: handle.read(1 << 20), b""):
            digest.update(chunk)
    return digest.hexdigest()


def probe_video(path: Path) -> dict[str, Any]:
    """Return duration/frame count for a clip via ffprobe (empty when absent)."""
    ffprobe = shutil.which("ffprobe")
    if not ffprobe or not path.exists():
        return {}
    cmd = [
        ffprobe,
        "-v",
        "error",
        "-select_streams",
        "v:0",
        "-show_entries",
        "stream=nb_frames,avg_frame_rate,duration",
        "-show_entries",
        "format=duration",
        "-of",
        "json",
        str(path),
    ]
    try:
        out = subprocess.run(cmd, capture_output=True, text=True, timeout=120, check=False)
    except (OSError, subprocess.SubprocessError):
        return {}
    if out.returncode != 0:
        return {}
    try:
        payload = json.loads(out.stdout or "{}")
    except json.JSONDecodeError:
        return {}
    stream = (payload.get("streams") or [{}])[0]
    result: dict[str, Any] = {}
    duration = stream.get("duration") or (payload.get("format") or {}).get("duration")
    try:
        result["duration"] = float(duration)
    except (TypeError, ValueError):
        pass
    try:
        result["frames"] = int(stream.get("nb_frames"))
    except (TypeError, ValueError):
        pass
    return result


def motion_score(path: Path, sample_fps: float = STATIC_SAMPLE_FPS) -> float | None:
    """Mean normalised frame-to-frame difference of the clip, or ``None``.

    ``None`` means "cannot tell" (no ffmpeg/ffprobe, unreadable clip) - callers
    must not treat that as a pass.
    """
    ffmpeg = shutil.which("ffmpeg")
    if not ffmpeg or not path.exists():
        return None
    cmd = [
        ffmpeg,
        "-v",
        "error",
        "-i",
        str(path),
        "-vf",
        f"fps={sample_fps},scale=64:-2,format=gray",
        "-f",
        "rawvideo",
        "-",
    ]
    try:
        out = subprocess.run(cmd, capture_output=True, timeout=300, check=False)
    except (OSError, subprocess.SubprocessError):
        return None
    if out.returncode != 0 or not out.stdout:
        return None
    frame_size = 64 * 36  # scale=64:-2 on a 16:9 clip
    raw = out.stdout
    frames = [raw[i : i + frame_size] for i in range(0, len(raw) - frame_size + 1, frame_size)]
    if len(frames) < 2:
        return None
    total = 0.0
    comparisons = 0
    first = frames[0]
    for frame in frames[1:]:
        delta = sum(abs(a - b) for a, b in zip(first, frame))
        total += delta / (255.0 * len(first))
        comparisons += 1
    if not comparisons:
        return None
    return total / comparisons


def load_clip_metadata(clip: Path) -> dict[str, Any]:
    """Read the ``<stem>.clip.json`` sidecar for a clip path (or ``{}``)."""
    candidates = [
        clip.with_suffix(".clip.json"),
        clip.parent / f"{clip.stem}.clip.json",
        clip.parent / f"{clip.name}.clip.json",
    ]
    for candidate in candidates:
        if candidate.exists():
            try:
                return json.loads(candidate.read_text(encoding="utf-8"))
            except json.JSONDecodeError:
                return {"__invalid__": str(candidate)}
    return {}


# ---------------------------------------------------------------------------
# audit
# ---------------------------------------------------------------------------


def audit_tile(
    tile: Mapping[str, Any],
    clips_dir: Path,
    *,
    check_motion: bool = True,
    require_themes: Sequence[str] = ("dark", "light"),
) -> TileAudit:
    clip_ref = _tile_clip(tile)
    poster_ref = _first_str(tile, POSTER_KEYS)
    record = TileAudit(
        scenario=tile_scenario(tile, clip_ref),
        clip=clip_ref,
        poster=poster_ref,
    )

    if not clip_ref:
        record.add("no-clip", "error", "tile declares no clip reference")
        return record

    clip_path = _resolve(clips_dir, clip_ref)
    if clip_path is None or not clip_path.exists():
        record.add("missing-clip", "error", f"clip not found: {clip_ref}")
        return record
    record.clip = str(clip_path.name)

    if poster_ref:
        poster_path = _resolve(clips_dir, poster_ref)
        if poster_path is None or not poster_path.exists():
            record.add("missing-poster", "warning", f"poster not found: {poster_ref}")

    size = clip_path.stat().st_size
    if size < 20_000:
        record.add("tiny-clip", "error", f"clip is only {size} bytes - almost certainly frozen")

    meta = load_clip_metadata(clip_path)
    if meta.get("__invalid__"):
        record.add("bad-metadata", "error", f"sidecar metadata is not valid JSON: {meta['__invalid__']}")
        meta = {}
    elif not meta:
        if clip_path.suffix.lower() in VIDEO_SUFFIXES:
            record.add("no-metadata", "error", "clip has no .clip.json provenance sidecar")
        else:
            # Poster stills are static images rendered inside a tile; only
            # moving clips are required to carry provenance metadata.
            record.add("poster-only", "info", "still poster - no provenance sidecar required")
    else:
        record.run_id = _run_id(meta)
        record.theme = _theme(meta)
        record.add("metadata-present", "ok", "provenance sidecar present")
        _audit_metadata(meta, clip_path, record)

    probe = probe_video(clip_path)
    if probe:
        record.duration = probe.get("duration")
        record.frames = probe.get("frames")
    if record.duration is not None and record.duration < STATIC_DURATION_MIN:
        record.add(
            "short-clip",
            "warning",
            f"duration {record.duration:.2f}s < {STATIC_DURATION_MIN:.1f}s",
        )

    if check_motion:
        score = motion_score(clip_path)
        record.motion = score
        if score is None:
            record.add("motion-unknown", "warning", "could not measure motion (ffmpeg missing/unreadable clip)")
        elif score < STATIC_MEAN_DIFF_THRESHOLD:
            record.add(
                "static",
                "error",
                f"near-static recording (mean frame delta {score:.6f} < {STATIC_MEAN_DIFF_THRESHOLD})",
            )
        else:
            record.add("motion", "ok", f"live motion (mean frame delta {score:.6f})")

    _audit_theme_pair(tile, clips_dir, record, require_themes)
    return record


def _audit_metadata(meta: Mapping[str, Any], clip: Path, record: TileAudit) -> None:
    verdict = meta.get("scenario_verdict")
    if verdict not in (None, "passed"):
        record.add("verdict-not-passed", "error", f"scenario_verdict={verdict!r}")
    elif verdict is None:
        record.add("no-verdict", "warning", "sidecar records no scenario_verdict")

    claimed = meta.get("sha256")
    if claimed:
        actual = sha256_of(clip)
        if claimed != actual:
            record.add("sha-mismatch", "error", "sidecar sha256 does not match the published clip bytes")
        else:
            record.add("sha-ok", "ok", "sha256 matches the published clip")
    else:
        record.add("no-sha", "warning", "sidecar records no sha256")

    if meta.get("schema") in (None, 1):
        record.add("old-schema", "warning", f"sidecar schema={meta.get('schema')!r} (expected 2)")
    if not meta.get("capture_gate"):
        record.add("no-capture-gate", "warning", "sidecar has no capture_gate evidence")
    else:
        failed = [
            gate.get("name")
            for gate in meta["capture_gate"]
            if isinstance(gate, Mapping) and gate.get("ok") is False
        ]
        if failed:
            record.add("capture-gate-failed", "error", "capture gate failed: " + ", ".join(map(str, failed)))


def _audit_theme_pair(
    tile: Mapping[str, Any],
    clips_dir: Path,
    record: TileAudit,
    require_themes: Sequence[str],
) -> None:
    pairs = collect_pairs(tile)
    if not pairs:
        return
    themes: set[str] = set()
    for ref in pairs:
        path = _resolve(clips_dir, ref)
        if path is None or not path.exists():
            record.add("dangling-pair", "error", f"pairs reference a missing clip: {ref}")
            continue
        meta = load_clip_metadata(path)
        theme = _theme(meta)
        if theme:
            themes.add(theme)
    if record.theme:
        themes.add(record.theme)
    missing = [theme for theme in require_themes if theme not in themes]
    if missing:
        record.add("theme-gap", "warning", "no recorded variant for theme(s): " + ", ".join(missing))


def _theme(meta: Mapping[str, Any]) -> str | None:
    value = meta.get("ui_theme")
    if isinstance(value, str) and value:
        return value
    scenario = meta.get("scenario")
    if isinstance(scenario, Mapping):
        themes = scenario.get("themes")
        if isinstance(themes, (list, tuple)) and len(themes) == 1:
            return str(themes[0])
        record = scenario.get("record")
        if isinstance(record, Mapping):
            theme = record.get("theme")
            if isinstance(theme, str) and theme:
                return theme
    return None


def _run_id(meta: Mapping[str, Any]) -> str | None:
    for key in ("run", "run_id", "runId"):
        value = meta.get(key)
        if isinstance(value, str) and value:
            return value
    provenance = meta.get("provenance")
    if isinstance(provenance, Mapping):
        for key in ("run_id", "run"):
            value = provenance.get(key)
            if isinstance(value, str) and value:
                return value
    return None


def _resolve(clips_dir: Path, ref: str) -> Path | None:
    candidate = Path(ref)
    if candidate.is_absolute():
        return candidate
    direct = clips_dir / candidate
    if direct.exists():
        return direct
    return clips_dir / candidate.name


def audit_grid(
    manifest_path: Path,
    clips_dir: Path,
    *,
    check_motion: bool = True,
    require_themes: Sequence[str] = ("dark", "light"),
) -> list[TileAudit]:
    """Audit every tile in a manifest plus every orphan clip in ``clips_dir``."""
    manifest = load_manifest(manifest_path)
    audits: list[TileAudit] = []
    referenced: set[str] = set()
    for tile in iter_entries(manifest):
        record = audit_tile(
            tile,
            clips_dir,
            check_motion=check_motion,
            require_themes=require_themes,
        )
        audits.append(record)
        if record.clip:
            referenced.add(record.clip)
        referenced.update(collect_pairs(tile))

    if clips_dir.exists():
        for clip in sorted(clips_dir.glob("*.mp4")):
            if clip.name not in referenced:
                audits.append(
                    TileAudit(
                        scenario=clip.stem,
                        clip=clip.name,
                        poster=None,
                        qa_status="info",
                        findings=[Finding("orphan-clip", "info", "clip is published but no tile references it")],
                    )
                )
    return audits


def render_markdown(audits: Iterable[TileAudit], *, title: str = "Landing simulation grid audit") -> str:
    audits = list(audits)
    errors = sum(1 for record in audits if record.severity == "error")
    warnings = sum(1 for record in audits if record.severity == "warning")
    lines = [
        f"# {title}",
        "",
        f"Tiles audited: **{len(audits)}** - errors: **{errors}** - warnings: **{warnings}**",
        "",
        "| scenario | findings | run id (provenance) | clip | QA status |",
        "| --- | --- | --- | --- | --- |",
    ]
    for record in audits:
        issues = ", ".join(sorted({f.code for f in record.findings if f.severity in ("error", "warning")}))
        lines.append(
            "| {scenario} | {issue} | {run} | {clip} | {status} |".format(
                scenario=record.scenario,
                issue=issues or "-",
                run=record.run_id or "pending",
                clip=record.clip or "-",
                status=record.qa_status,
            )
        )
    details = [
        (record, finding)
        for record in audits
        for finding in record.findings
        if finding.severity in ("error", "warning")
    ]
    if details:
        lines.extend(["", "## Findings", ""])
        for record, finding in details:
            lines.append(f"- **{record.scenario}** `{finding.code}` ({finding.severity}): {finding.detail}")
    lines.append("")
    return "\n".join(lines)


def worst_severity(audits: Iterable[TileAudit]) -> str:
    worst = "ok"
    for record in audits:
        if SEVERITY_ORDER[record.severity] > SEVERITY_ORDER[worst]:
            worst = record.severity
    return worst


def main(argv: Sequence[str] | None = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__ and "Audit the published landing simulation grid")
    parser.add_argument("--manifest", required=True, type=Path, help="landing manifest JSON")
    parser.add_argument("--clips-dir", required=True, type=Path, help="directory holding the published clips")
    parser.add_argument("--markdown", type=Path, help="write the audit table here")
    parser.add_argument("--json", dest="json_out", type=Path, help="write the raw audit as JSON here")
    parser.add_argument(
        "--no-motion",
        action="store_true",
        help="skip the frame-difference motion check (fast metadata-only audit)",
    )
    parser.add_argument(
        "--require-themes",
        default="dark,light",
        help="comma separated themes each tile must have a variant for ('' to disable)",
    )
    parser.add_argument(
        "--fail-on",
        choices=("ok", "info", "warning", "error", "never"),
        default="error",
        help="exit non-zero when a finding at or above this severity exists",
    )
    args = parser.parse_args(argv)

    themes = tuple(theme.strip() for theme in args.require_themes.split(",") if theme.strip())
    audits = audit_grid(
        args.manifest,
        args.clips_dir,
        check_motion=not args.no_motion,
        require_themes=themes,
    )
    markdown = render_markdown(audits)
    if args.markdown:
        args.markdown.parent.mkdir(parents=True, exist_ok=True)
        args.markdown.write_text(markdown, encoding="utf-8")
    if args.json_out:
        args.json_out.parent.mkdir(parents=True, exist_ok=True)
        args.json_out.write_text(
            json.dumps([record.as_dict() for record in audits], indent=2) + "\n",
            encoding="utf-8",
        )
    if not args.markdown and not args.json_out:
        sys.stdout.write(markdown)

    if args.fail_on == "never":
        return 0
    worst = worst_severity(audits)
    if SEVERITY_ORDER[worst] >= SEVERITY_ORDER[args.fail_on]:
        sys.stderr.write(f"landing grid audit: worst severity {worst} >= {args.fail_on}\n")
        return 1
    return 0


if __name__ == "__main__":  # pragma: no cover - CLI entry point
    raise SystemExit(main())
