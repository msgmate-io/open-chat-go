#!/usr/bin/env python3
"""Recording-quality gate: a frozen or degenerate clip must not reach the grid.

Observed failure (ci#1655): a clip whose frames never changed - the dark
"Human review on the Forgejo pull request" highlight - was published to the
public landing grid.  The existing assertions only counted page refreshes, so
nothing noticed that the *video* was a still image.

This module owns the decode-and-sample half of the fix.  It is deliberately
hermetic and dependency-light: the only external tools are ``ffmpeg`` and
``ffprobe``, both optional at import time so the pure logic (thresholds,
manifest consistency, degraded/blocked policy) stays unit-testable without
them.

What it checks, per clip:

* the file exists and is non-zero bytes;
* ``ffprobe`` can read the container/codec and reports a duration;
* the duration is at least ``min_duration_s``;
* sampled frames are not static: enough consecutive samples must differ
  (per-pixel grayscale delta over samples spread across the duration) and
  enough distinct samples must be seen - a single still, or a near-static
  clip, fails;
* every panel of a multi-panel composite changes where the scenario requires
  it, so one frozen side of a side-by-side recording is caught too;
* the ``sha256`` (and size/duration) matches the manifest entry when one is
  supplied.

A failing clip is ``blocked``: it is either refused (``enforce=True`` raises
``PublishRefused``) or kept in the manifest marked ``degraded`` with an
explicit machine-readable reason, so the private report and the landing
manifest both name the failed recording check.

CLI (for the publish/report jobs)::

    python3 development/scripts/recording_quality_gate.py check \\
        --clip recordings/highlight.mp4 --require-variant msgmate_coder_ask \\
        --manifest recordings/manifest.json --enforce

Exit code 0 = every clip passed, 1 = at least one clip blocked, 2 = usage
error.  ``--json`` prints the full report.
"""

from __future__ import annotations

import argparse
import hashlib
import json
import os
import shutil
import subprocess
import sys
from dataclasses import dataclass, field
from pathlib import Path

# --- tunables (documented so the report can quote them) ---------------------

HASH_SIZE = 8  # 8x8 grayscale thumbnail used for the frame-delta comparison
MIN_CHANGED_RATIO = 0.20  # >=20% of consecutive pairs must change
MIN_DISTINCT_FRAMES = 3  # distinct frame hashes over the whole clip
MIN_DURATION_S = 2.0  # a highlight shorter than this is not a recording
DEFAULT_SAMPLES = 12  # frames sampled per clip / per panel
FRAME_DELTA = 6  # per-pixel grayscale delta that counts as a changed pixel
MIN_CHANGED_PIXEL_FRACTION = 0.004  # >=0.4% of the thumbnail must move
MIN_FRAME_PIXELS = HASH_SIZE * HASH_SIZE

FFMPEG = os.environ.get("OPENCHAT_FFMPEG", "ffmpeg")
FFPROBE = os.environ.get("OPENCHAT_FFPROBE", "ffprobe")

REASON_MISSING = "clip-missing"
REASON_EMPTY = "clip-empty"
REASON_UNREADABLE = "clip-unreadable"
REASON_SHORT = "clip-too-short"
REASON_STATIC = "clip-static"
REASON_FEW_DISTINCT = "clip-few-distinct-frames"
REASON_PANEL_STATIC = "panel-static"
REASON_MANIFEST_MISMATCH = "manifest-mismatch"
REASON_VARIANT_MISSING = "variant-missing"


class RecordingQualityError(RuntimeError):
    """Raised when the gate itself cannot run (missing tooling, bad input)."""


class PublishRefused(RecordingQualityError):
    """Raised under ``enforce=True`` when at least one clip is blocked."""

    def __init__(self, reasons):
        self.reasons = list(reasons)
        super().__init__(
            "recording-quality gate refused to publish: " + ", ".join(self.reasons)
        )


# --- dataclasses -----------------------------------------------------------


@dataclass
class Check:
    """One named assertion in the report."""

    name: str
    ok: bool
    detail: str = ""

    def as_dict(self):
        return {"name": self.name, "ok": self.ok, "detail": self.detail}


@dataclass
class PanelReport:
    """Change statistics for one panel of a composite recording."""

    name: str
    crop: str
    changed_ratio: float
    distinct_frames: int
    required: bool = True

    @property
    def ok(self):
        return (not self.required) or (
            self.changed_ratio >= MIN_CHANGED_RATIO
            and self.distinct_frames >= MIN_DISTINCT_FRAMES
        )

    def as_dict(self):
        return {
            "name": self.name,
            "crop": self.crop,
            "changed_ratio": round(self.changed_ratio, 3),
            "distinct_frames": self.distinct_frames,
            "required": self.required,
            "ok": self.ok,
        }


@dataclass
class ClipReport:
    """Verdict for a single clip."""

    path: str
    exists: bool = False
    size_bytes: int = 0
    duration_s: float = 0.0
    codec: str = ""
    container: str = ""
    sha256: str = ""
    sample_count: int = 0
    distinct_frames: int = 0
    changed_ratio: float = 0.0
    panels: list[PanelReport] = field(default_factory=list)
    checks: list[Check] = field(default_factory=list)
    reasons: list[str] = field(default_factory=list)

    @property
    def ok(self):
        return not self.reasons

    @property
    def blocked(self):
        return bool(self.reasons)

    @property
    def degraded(self):
        return bool(self.reasons)

    @property
    def blocked_reason(self):
        return ",".join(self.reasons)

    def add(self, name, ok, detail="", reason=None):
        self.checks.append(Check(name=name, ok=bool(ok), detail=detail))
        if not ok and reason:
            self.reasons.append(reason)
        return ok

    def as_dict(self):
        return {
            "path": self.path,
            "ok": self.ok,
            "blocked": self.blocked,
            "degraded": self.degraded,
            "reason": self.blocked_reason,
            "exists": self.exists,
            "size_bytes": self.size_bytes,
            "duration_s": round(self.duration_s, 3),
            "codec": self.codec,
            "container": self.container,
            "sha256": self.sha256,
            "sample_count": self.sample_count,
            "distinct_frames": self.distinct_frames,
            "changed_ratio": round(self.changed_ratio, 3),
            "panels": [p.as_dict() for p in self.panels],
            "checks": [c.as_dict() for c in self.checks],
            "reasons": list(self.reasons),
        }


# --- tool discovery --------------------------------------------------------


def which_tool(name):
    """Return the resolved path of an external tool, or ``None``."""
    return shutil.which(name)


def ffmpeg_available():
    """True when both ffmpeg and ffprobe can be executed."""
    return which_tool(FFMPEG) is not None and which_tool(FFPROBE) is not None


# --- primitives ------------------------------------------------------------


def sha256_file(path, chunk=1 << 20):
    """Streamed sha256 of a file."""
    digest = hashlib.sha256()
    with open(path, "rb") as handle:
        for block in iter(lambda: handle.read(chunk), b""):
            digest.update(block)
    return digest.hexdigest()


def probe(path):
    """Return ``(duration_s, codec, container)`` for a clip via ffprobe.

    Raises :class:`RecordingQualityError` when ffprobe is unavailable or the
    container cannot be read - the caller turns that into ``clip-unreadable``.
    """
    if which_tool(FFPROBE) is None:
        raise RecordingQualityError("ffprobe is not installed")
    proc = subprocess.run(
        [
            FFPROBE,
            "-v",
            "error",
            "-print_format",
            "json",
            "-show_format",
            "-show_streams",
            str(path),
        ],
        capture_output=True,
        check=False,
    )
    if proc.returncode != 0:
        detail = proc.stderr.decode("utf-8", "replace").strip().splitlines()
        raise RecordingQualityError(
            "ffprobe could not read %s: %s" % (path, detail[-1] if detail else "?")
        )
    payload = json.loads(proc.stdout.decode("utf-8", "replace") or "{}")
    fmt = payload.get("format") or {}
    duration = 0.0
    try:
        duration = float(fmt.get("duration") or 0.0)
    except (TypeError, ValueError):
        duration = 0.0
    codec = ""
    for stream in payload.get("streams") or ():
        if stream.get("codec_type") == "video":
            codec = stream.get("codec_name") or ""
            if not duration:
                try:
                    duration = float(stream.get("duration") or 0.0)
                except (TypeError, ValueError):
                    duration = 0.0
            break
    return duration, codec, (fmt.get("format_name") or "")


def _probe_duration(path):
    """Best-effort clip duration in seconds (0.0 when it cannot be probed)."""
    ffprobe = globals().get("FFPROBE", "ffprobe")
    try:
        proc = subprocess.run(
            [
                ffprobe,
                "-v",
                "error",
                "-show_entries",
                "format=duration",
                "-of",
                "default=nw=1:nk=1",
                str(path),
            ],
            capture_output=True,
            check=False,
        )
        return float((proc.stdout or b"").decode("utf-8", "replace").strip() or 0.0)
    except (OSError, TypeError, ValueError):
        return 0.0


def frame_signatures(path, samples=DEFAULT_SAMPLES, crop=None):
    """Sample ``samples`` frames spread over the clip; return gray thumbnails.

    Each frame is decoded by ffmpeg, scaled to ``HASH_SIZE``x``HASH_SIZE`` and
    returned as raw grayscale bytes. Sampling is spread across the whole
    duration (via a computed ``fps`` filter) so a clip whose content only
    moves late is still caught, and :func:`change_stats` can measure a real
    per-pixel delta instead of a coarse average-hash distance that saturates
    on smooth synthetic content and would falsely reject a moving clip.
    """
    if not ffmpeg_available():
        raise RecordingQualityError("ffmpeg is not installed")
    if samples < 1:
        samples = DEFAULT_SAMPLES
    filters = []
    if crop:
        filters.append("crop=%s" % crop)
    duration = _probe_duration(path)
    if duration > 0:
        filters.append("fps=%g" % max(0.5, float(samples) / duration))
    filters.append("scale=%d:%d:flags=area" % (HASH_SIZE, HASH_SIZE))
    filters.append("format=gray")
    proc = subprocess.run(
        [
            FFMPEG,
            "-v",
            "error",
            "-nostdin",
            "-i",
            str(path),
            "-vf",
            ",".join(filters),
            "-frames:v",
            str(samples),
            "-f",
            "rawvideo",
            "-",
        ],
        capture_output=True,
        check=False,
    )
    payload = proc.stdout or b""
    size = HASH_SIZE * HASH_SIZE
    frames = [payload[i : i + size] for i in range(0, len(payload) - size + 1, size)]
    if proc.returncode != 0:
        raise RecordingQualityError(
            "ffmpeg could not decode %s: %s"
            % (path, (proc.stderr or b"").decode("utf-8", "replace").strip()[:200])
        )
    if not frames:
        raise RecordingQualityError("ffmpeg decoded no frames from %s" % (path,))
    return frames


def _frames_differ(prev, cur):
    """True when two sampled frames really changed visually."""
    if prev == cur:
        return False
    pixels = HASH_SIZE * HASH_SIZE
    if (
        isinstance(prev, (bytes, bytearray))
        and isinstance(cur, (bytes, bytearray))
        and len(prev) == pixels
        and len(cur) == pixels
    ):
        changed = sum(1 for a, b in zip(prev, cur) if abs(a - b) >= FRAME_DELTA)
        return (changed / float(pixels)) >= MIN_CHANGED_PIXEL_FRACTION
    return True


def change_stats(signatures):
    """Return ``(changed_ratio, distinct_frames)`` for a signature list."""
    if not signatures:
        return 0.0, 0
    try:
        distinct = len(set(signatures))
    except TypeError:
        distinct = len({repr(signature) for signature in signatures})
    if len(signatures) < 2:
        return 0.0, distinct
    changed = sum(
        1
        for prev, cur in zip(signatures, signatures[1:])
        if _frames_differ(prev, cur)
    )
    return changed / float(len(signatures) - 1), distinct


def assess_clip(
    path,
    *,
    panels=None,
    manifest_entry=None,
    min_duration_s=MIN_DURATION_S,
    samples=DEFAULT_SAMPLES,
    sampler=frame_signatures,
    prober=probe,
):
    """Assess one clip and return a :class:`ClipReport`.

    ``panels`` is an optional mapping of ``name -> crop``; every panel is
    sampled independently and must change.  ``manifest_entry`` (a dict with any
    of ``sha256``/``size_bytes``/``duration_s``) pins manifest consistency.
    ``sampler``/``prober`` are injectable so the policy stays testable without
    ffmpeg.
    """
    clip = Path(path)
    report = ClipReport(path=str(clip))

    if not report.add("exists", clip.is_file(), str(clip), REASON_MISSING):
        return report
    report.exists = True

    try:
        report.size_bytes = clip.stat().st_size
    except OSError as exc:  # pragma: no cover - defensive
        report.add("readable", False, str(exc), REASON_UNREADABLE)
        return report
    if not report.add(
        "non-empty", report.size_bytes > 0, "%d bytes" % report.size_bytes, REASON_EMPTY
    ):
        return report

    report.sha256 = sha256_file(clip)

    try:
        duration, codec, container = prober(clip)
    except RecordingQualityError as exc:
        report.add("decodable", False, str(exc), REASON_UNREADABLE)
        return report
    report.duration_s = duration
    report.codec = codec
    report.container = container
    report.add(
        "decodable",
        bool(codec) and bool(container),
        "%s/%s %.2fs" % (container or "?", codec or "?", duration),
        REASON_UNREADABLE,
    )
    if not codec:
        return report
    if not report.add(
        "duration",
        duration >= min_duration_s,
        "%.2fs >= %.2fs" % (duration, min_duration_s),
        REASON_SHORT,
    ):
        return report

    if manifest_entry:
        mismatch = []
        want_sha = manifest_entry.get("sha256")
        if want_sha and want_sha != report.sha256:
            mismatch.append("sha256")
        want_size = manifest_entry.get("size_bytes")
        if want_size is not None and int(want_size) != report.size_bytes:
            mismatch.append("size_bytes")
        want_duration = manifest_entry.get("duration_s")
        if want_duration is not None and abs(float(want_duration) - duration) > 0.5:
            mismatch.append("duration_s")
        report.add(
            "manifest",
            not mismatch,
            "matches manifest" if not mismatch else "differs: " + ",".join(mismatch),
            REASON_MANIFEST_MISMATCH,
        )

    try:
        signatures = sampler(clip, samples=samples)
    except RecordingQualityError as exc:
        report.add("sampled", False, str(exc), REASON_UNREADABLE)
        return report
        # (unreachable) -- keeps the return type obvious to readers
    report.sample_count = len(signatures)
    report.changed_ratio, report.distinct_frames = change_stats(signatures)

    if not report.add(
        "frames-sampled",
        report.sample_count >= 2,
        "%d frames" % report.sample_count,
        REASON_STATIC,
    ):
        return report
    dynamic = report.changed_ratio >= MIN_CHANGED_RATIO
    report.add(
        "changes-over-time",
        dynamic,
        "changed_ratio=%.2f (min %.2f)" % (report.changed_ratio, MIN_CHANGED_RATIO),
        REASON_STATIC,
    )
    report.add(
        "distinct-frames",
        report.distinct_frames >= MIN_DISTINCT_FRAMES,
        "%d distinct (min %d)" % (report.distinct_frames, MIN_DISTINCT_FRAMES),
        REASON_FEW_DISTINCT,
    )

    for name, crop in (panels or {}).items():
        try:
            panel_sigs = sampler(clip, samples=samples, crop=crop)
        except RecordingQualityError as exc:
            report.panels.append(PanelReport(name, crop, 0.0, 0, required=True))
            report.add("panel-%s" % name, False, str(exc), REASON_PANEL_STATIC)
            continue
        ratio, distinct = change_stats(panel_sigs)
        panel = PanelReport(name, crop, ratio, distinct, required=True)
        report.panels.append(panel)
        report.add(
            "panel-%s" % name,
            panel.ok,
            "changed_ratio=%.2f distinct=%d" % (ratio, distinct),
            REASON_PANEL_STATIC,
        )

    return report


def assess_clips(clips, *, enforce=False, **kwargs):
    """Assess a sequence of ``(name, path, panels, manifest_entry)`` tuples.

    Returns ``(reports, refused_reasons)``.  With ``enforce=True`` a blocked
    clip raises :class:`PublishRefused` instead of being reported.
    """
    reports = {}
    reasons = []
    for name, path, panels, entry in clips:
        report = assess_clip(path, panels=panels, manifest_entry=entry, **kwargs)
        reports[name] = report
        if report.blocked:
            reasons.extend("%s:%s" % (name, reason) for reason in report.reasons)
    if enforce and reasons:
        raise PublishRefused(reasons)
    return reports, reasons


def apply_to_manifest(manifest, reports):
    """Mark/annotate recording entries in a landing manifest in place.

    Blocked clips are never silently dropped or shipped: they stay listed with
    ``degraded: true`` and an explicit ``degraded_reason`` so the private
    report and the public tile both name the failed recording check.
    """
    entries = manifest.get("recordings")
    if not isinstance(entries, list):
        return manifest
    for entry in entries:
        if not isinstance(entry, dict):
            continue
        key = entry.get("name") or entry.get("path")
        report = reports.get(key)
        if report is None:
            continue
        entry["quality"] = {
            "ok": report.ok,
            "changed_ratio": round(report.changed_ratio, 3),
            "distinct_frames": report.distinct_frames,
            "sample_count": report.sample_count,
            "duration_s": round(report.duration_s, 3),
            "sha256": report.sha256,
        }
        if report.blocked:
            entry["degraded"] = True
            entry["degraded_reason"] = report.blocked_reason
            entry["publish_blocked"] = True
        else:
            entry.pop("degraded", None)
            entry.pop("degraded_reason", None)
            entry.pop("publish_blocked", None)
    manifest["recording_quality"] = {
        "ok": all(report.ok for report in reports.values()),
        "blocked": sorted(
            name for name, report in reports.items() if report.blocked
        ),
        "min_changed_ratio": MIN_CHANGED_RATIO,
        "min_distinct_frames": MIN_DISTINCT_FRAMES,
    }
    return manifest


def missing_variants(expected, present):
    """Names from ``expected`` not represented in ``present``."""
    found = []
    haystack = " ".join(str(item) for item in present)
    for variant in expected or ():
        if str(variant) not in haystack:
            found.append(str(variant))
    return found


# --- CLI -------------------------------------------------------------------


def _collect(args):
    clips = []
    for spec in args.clip or ():
        panels = {}
        for panel in args.panel or ():
            if "=" not in panel:
                continue
            name, crop = panel.split("=", 1)
            panels[name.strip()] = crop.strip()
        clips.append((Path(spec).name, spec, panels or None, None))
    return clips


def main(argv=None):
    parser = argparse.ArgumentParser(
        description="Reject or flag frozen/degenerate sandbox recordings (ci#1655)."
    )
    parser.add_argument(
        "command", nargs="?", default="check", choices=("check", "selftest")
    )
    parser.add_argument("--clip", action="append", metavar="PATH")
    parser.add_argument(
        "--panel",
        action="append",
        metavar="NAME=W:H:X:Y",
        help="panel crop of the preceding multi-panel clip; must change too",
    )
    parser.add_argument("--manifest", metavar="PATH", help="landing/manifest.json")
    parser.add_argument(
        "--require-variant",
        action="append",
        metavar="NAME",
        help="actor/theme variant that must be present in the manifest",
    )
    parser.add_argument(
        "--enforce",
        action="store_true",
        help="refuse to publish (exit 1) instead of only flagging",
    )
    parser.add_argument("--json", action="store_true", help="print the full report")
    args = parser.parse_args(argv)

    if args.command == "selftest":
        return 0 if ffmpeg_available() else 2

    if not args.clip:
        parser.error("at least one --clip is required")

    if not ffmpeg_available():
        print(
            "recording-quality: ffmpeg/ffprobe unavailable; cannot verify clips",
            file=sys.stderr,
        )
        return 2

    clips = _collect(args)
    # Always assess non-enforcing first so the manifest is annotated (degraded /
    # publish_blocked) before the publish is refused: the private report and
    # landing/manifest.json must both name the failed recording check even when
    # the job aborts, instead of the failure only living in the CI log.
    reports, reasons = assess_clips(clips, enforce=False)

    manifest = None
    manifest_path = Path(args.manifest) if args.manifest else None
    if manifest_path and manifest_path.is_file():
        manifest = json.loads(manifest_path.read_text())
        apply_to_manifest(manifest, reports)
        manifest_path.write_text(json.dumps(manifest, indent=2, sort_keys=True) + "\n")
        absent = missing_variants(
            args.require_variant,
            [entry.get("name", "") for entry in manifest.get("recordings") or ()],
        )
        if absent:
            reasons.extend("%s:%s" % (name, REASON_VARIANT_MISSING) for name in absent)

    if args.json:
        print(
            json.dumps(
                {
                    "clips": {name: rep.as_dict() for name, rep in reports.items()},
                    "refused": reasons,
                    "ok": not reasons,
                },
                indent=2,
                sort_keys=True,
            )
        )
    else:
        for name, report in sorted(reports.items()):
            state = "ok" if report.ok else "BLOCKED(%s)" % report.blocked_reason
            print(
                "recording-quality: %s %s ratio=%.2f distinct=%d"
                % (name, state, report.changed_ratio, report.distinct_frames)
            )
        for reason in reasons:
            print("recording-quality: FAILED %s" % reason, file=sys.stderr)

    if reasons and args.enforce:
        print(
            "recording-quality: refusing to publish %d degenerate clip(s): %s"
            % (len({r.split(":", 1)[0] for r in reasons}), ", ".join(reasons)),
            file=sys.stderr,
        )
    return 0 if not reasons else 1


if __name__ == "__main__":  # pragma: no cover
    raise SystemExit(main())
