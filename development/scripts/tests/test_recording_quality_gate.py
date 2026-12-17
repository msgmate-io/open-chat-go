#!/usr/bin/env python3
"""Self-test of the recording-quality gate (ci#1655).

The gate exists because a frozen-frame clip - the dark "Human review on the
Forgejo pull request" highlight - was published to the public landing grid.
Its assertions only counted page refreshes, so nothing noticed the video was a
still image.

These tests are hermetic: the policy tests use an injected sampler so they need
no ffmpeg at all, and the decode tests generate *tiny* synthetic videos with
ffmpeg (3 s, 64x48, ~10 fps) so a static frame is proven to fail while moving
frames pass.  When ffmpeg is not installed the decode tests are skipped rather
than silently passing.
"""

from __future__ import annotations

import hashlib
import json
import os
import shutil
import subprocess
import sys
import tempfile
import unittest
from pathlib import Path

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))

import recording_quality_gate as gate  # noqa: E402

HAVE_FFMPEG = gate.ffmpeg_available()

STATIC_SIGS = [0xDEADBEEF] * 12
DYNAMIC_SIGS = [0xFFFFFFFF, 0x00000000, 0xFFFF0000, 0x0000FFFF, 0xAAAAAAAA, 0x55555555] * 2


def _fake_probe(_path):
    """Stand-in ffprobe: a decodable 6 s h264 clip."""
    return 6.0, "h264", "mov,mp4,m4a,3gp,3g2,mj2"


def _make_video(path, source):
    """Encode ``source`` (an ffmpeg lavfi spec) into a tiny mp4 at ``path``."""
    proc = subprocess.run(
        [
            gate.FFMPEG,
            "-v",
            "error",
            "-y",
            "-f",
            "lavfi",
            "-i",
            source,
            "-c:v",
            "mpeg4",
            "-pix_fmt",
            "yuv420p",
            str(path),
        ],
        capture_output=True,
        check=False,
    )
    if proc.returncode != 0:
        raise RuntimeError(proc.stderr.decode("utf-8", "replace"))
    return path


def _write(path, data):
    path.write_bytes(data)
    return path


class AssessClipPolicyTest(unittest.TestCase):
    """Policy tests - no ffmpeg required (sampler/prober are injected)."""

    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="recq-policy-"))
        self.addCleanup(shutil.rmtree, self.tmp, True)
        self.clip = _write(self.tmp / "highlight.mp4", b"\x00" * 4096)

    def assess(self, signatures, **kwargs):
        def sampler(_path, samples=12, crop=None):
            return list(signatures)

        return gate.assess_clip(
            self.clip, sampler=sampler, prober=_fake_probe, **kwargs
        )

    def test_static_clip_is_blocked(self):
        report = self.assess(STATIC_SIGS)
        self.assertTrue(report.blocked)
        self.assertIn(gate.REASON_STATIC, report.reasons)
        self.assertEqual(report.changed_ratio, 0.0)
        self.assertEqual(report.distinct_frames, 1)
        # The failing check is named so the CI report can quote it.
        failed = [check.name for check in report.checks if not check.ok]
        self.assertIn("changes-over-time", failed)

    def test_dynamic_clip_passes(self):
        report = self.assess(DYNAMIC_SIGS)
        self.assertFalse(report.blocked, report.reasons)
        self.assertTrue(report.ok)
        self.assertGreaterEqual(report.changed_ratio, gate.MIN_CHANGED_RATIO)
        self.assertGreaterEqual(report.distinct_frames, gate.MIN_DISTINCT_FRAMES)

    def test_single_sample_is_blocked(self):
        report = self.assess([0x12345678])
        self.assertTrue(report.blocked)
        self.assertIn(gate.REASON_STATIC, report.reasons)

    def test_missing_clip_is_blocked(self):
        report = gate.assess_clip(
            self.tmp / "nope.mp4", sampler=lambda *a, **k: DYNAMIC_SIGS,
            prober=_fake_probe,
        )
        self.assertTrue(report.blocked)
        self.assertEqual(report.reasons, [gate.REASON_MISSING])

    def test_empty_clip_is_blocked(self):
        clip = _write(self.tmp / "empty.mp4", b"")
        report = gate.assess_clip(
            clip, sampler=lambda *a, **k: DYNAMIC_SIGS, prober=_fake_probe
        )
        self.assertTrue(report.blocked)
        self.assertEqual(report.reasons, [gate.REASON_EMPTY])

    def test_short_clip_is_blocked(self):
        report = gate.assess_clip(
            self.clip,
            sampler=lambda *a, **k: DYNAMIC_SIGS,
            prober=lambda _p: (0.4, "h264", "mov"),
            min_duration_s=2.0,
        )
        self.assertTrue(report.blocked)
        self.assertIn(gate.REASON_SHORT, report.reasons)

    def test_unreadable_clip_is_blocked(self):
        def broken(_path):
            raise gate.RecordingQualityError("ffprobe: moov atom not found")

        report = gate.assess_clip(self.clip, sampler=lambda *a, **k: DYNAMIC_SIGS,
                                 prober=broken)
        self.assertTrue(report.blocked)
        self.assertIn(gate.REASON_UNREADABLE, report.reasons)

    def test_manifest_mismatch_is_blocked(self):
        report = gate.assess_clip(
            self.clip,
            sampler=lambda *a, **k: DYNAMIC_SIGS,
            prober=_fake_probe,
            manifest_entry={"sha256": "0" * 64},
        )
        self.assertTrue(report.blocked)
        self.assertIn(gate.REASON_MANIFEST_MISMATCH, report.reasons)

    def test_manifest_match_passes(self):
        digest = hashlib.sha256(self.clip.read_bytes()).hexdigest()
        report = gate.assess_clip(
            self.clip,
            sampler=lambda *a, **k: DYNAMIC_SIGS,
            prober=_fake_probe,
            manifest_entry={
                "sha256": digest,
                "size_bytes": self.clip.stat().st_size,
                "duration_s": 6.0,
            },
        )
        self.assertFalse(report.blocked, report.reasons)

    def test_frozen_panel_of_composite_is_blocked(self):
        """One frozen side of a side-by-side recording must be caught."""

        def sampler(_path, samples=12, crop=None):
            if crop and crop.split(":")[2] == "0":  # left panel: still image
                return list(STATIC_SIGS)
            return list(DYNAMIC_SIGS)

        report = gate.assess_clip(
            self.clip,
            sampler=sampler,
            prober=_fake_probe,
            panels={"left": "32:48:0:0", "right": "32:48:32:0"},
        )
        self.assertTrue(report.blocked)
        self.assertIn(gate.REASON_PANEL_STATIC, report.reasons)
        panel_names = [check.name for check in report.checks if not check.ok]
        self.assertIn("panel-left", panel_names)
        self.assertNotIn("panel-right", panel_names)

    def test_both_panels_dynamic_passes(self):
        report = gate.assess_clip(
            self.clip,
            sampler=lambda *a, **k: DYNAMIC_SIGS,
            prober=_fake_probe,
            panels={"left": "32:48:0:0", "right": "32:48:32:0"},
        )
        self.assertFalse(report.blocked, report.reasons)


class EnforceAndManifestTest(unittest.TestCase):
    """The publish gate refuses, and the manifest records why."""

    def setUp(self):
        self.tmp = Path(tempfile.mkdtemp(prefix="recq-manifest-"))
        self.addCleanup(shutil.rmtree, self.tmp, True)

    def _clips(self, static):
        good = _write(self.tmp / "good.mp4", b"\x01" * 2048)
        bad = _write(self.tmp / "frozen.mp4", b"\x02" * 2048)
        return [("good.mp4", good, None, None), ("frozen.mp4", bad, None, None)]

    def _sampler(self):
        def sampler(path, samples=12, crop=None):
            if Path(path).name == "frozen.mp4":
                return list(STATIC_SIGS)
            return list(DYNAMIC_SIGS)

        return sampler

    def test_enforce_refuses_frozen_clip(self):
        clips = self._clips(static=True)
        with self.assertRaises(gate.PublishRefused) as caught:
            gate.assess_clips(
                clips, enforce=True, sampler=self._sampler(), prober=_fake_probe
            )
        self.assertTrue(
            any(
                reason.startswith("frozen.mp4:") and gate.REASON_STATIC in reason
                for reason in caught.exception.reasons
            ),
            caught.exception.reasons,
        )

    def test_non_enforce_reports_without_raising(self):
        clips = self._clips(static=True)
        reports, reasons = gate.assess_clips(
            clips, sampler=self._sampler(), prober=_fake_probe
        )
        self.assertTrue(reports["good.mp4"].ok)
        self.assertTrue(reports["frozen.mp4"].blocked)
        self.assertTrue(reasons)
        self.assertTrue(all(reason.startswith("frozen.mp4:") for reason in reasons))
        self.assertTrue(any(gate.REASON_STATIC in reason for reason in reasons))

    def test_manifest_marks_degraded_and_never_silent(self):
        clips = self._clips(static=True)
        reports, _ = gate.assess_clips(
            clips, sampler=self._sampler(), prober=_fake_probe
        )
        manifest = {
            "recordings": [
                {"name": "good.mp4", "tile": "grid/good.mp4"},
                {"name": "frozen.mp4", "tile": "grid/frozen.mp4"},
            ]
        }
        gate.apply_to_manifest(manifest, reports)
        by_name = {entry["name"]: entry for entry in manifest["recordings"]}
        self.assertNotIn("degraded", by_name["good.mp4"])
        frozen = by_name["frozen.mp4"]
        self.assertTrue(frozen["degraded"])
        self.assertTrue(frozen["publish_blocked"])
        # A still clip trips both the static and the distinct-frame checks; the
        # manifest must name at least the static reason, never stay silent.
        self.assertIn(gate.REASON_STATIC, frozen["degraded_reason"].split(","))
        self.assertFalse(frozen["quality"]["ok"])
        self.assertEqual(manifest["recording_quality"]["blocked"], ["frozen.mp4"])
        self.assertFalse(manifest["recording_quality"]["ok"])

    def test_manifest_is_json_serialisable(self):
        good = _write(self.tmp / "good-a.mp4", b"\x03" * 2048)
        clips = [("good-a.mp4", good, None, None)]
        reports, _ = gate.assess_clips(
            clips, sampler=lambda *a, **k: list(DYNAMIC_SIGS), prober=_fake_probe
        )
        manifest = {"recordings": [{"name": name} for name in reports]}
        gate.apply_to_manifest(manifest, reports)
        json.loads(json.dumps(manifest))
        self.assertTrue(manifest["recording_quality"]["ok"])

    def test_missing_variant_is_named(self):
        absent = gate.missing_variants(
            ["msgmate_coder_ask", "theme_dark"], ["msgmate_coder_ask-dark.mp4"]
        )
        self.assertEqual(absent, ["theme_dark"])
        self.assertEqual(gate.missing_variants(None, []), [])


@unittest.skipUnless(HAVE_FFMPEG, "ffmpeg/ffprobe not installed")
class SyntheticVideoTest(unittest.TestCase):
    """Real decode tests against tiny generated clips."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = Path(tempfile.mkdtemp(prefix="recq-video-"))
        cls.static = _make_video(cls.tmp / "static.mp4", "color=c=black:s=64x48:d=3:r=10")
        cls.dynamic = _make_video(
            cls.tmp / "dynamic.mp4", "testsrc2=duration=3:size=64x48:rate=10"
        )
        # left half frozen, right half moving: the composite regression case
        cls.composite = _make_video(
            cls.tmp / "composite.mp4",
            "hstack=inputs=2:shortest=0".replace(
                "hstack=inputs=2:shortest=0",
                "color=c=black:s=64x48:d=3:r=10[left];"
                "testsrc2=duration=3:size=64x48:rate=10[right];"
                "[left][right]hstack=inputs=2",
            ),
        )

    @classmethod
    def tearDownClass(cls):
        shutil.rmtree(cls.tmp, True)

    def test_static_video_fails(self):
        report = gate.assess_clip(self.static)
        self.assertTrue(report.blocked)
        self.assertIn(gate.REASON_STATIC, report.reasons)
        self.assertEqual(report.distinct_frames, 1)

    def test_moving_video_passes(self):
        report = gate.assess_clip(self.dynamic)
        self.assertFalse(report.blocked, report.reasons)
        self.assertGreaterEqual(report.changed_ratio, gate.MIN_CHANGED_RATIO)
        self.assertGreater(report.duration_s, 0.0)
        self.assertEqual(report.codec, "mpeg4")

    def test_frozen_panel_of_real_composite_fails(self):
        report = gate.assess_clip(
            self.composite, panels={"left": "64:48:0:0", "right": "64:48:64:0"}
        )
        self.assertTrue(report.blocked)
        self.assertIn(gate.REASON_PANEL_STATIC, report.reasons)
        failed = [check.name for check in report.checks if not check.ok]
        self.assertIn("panel-left", failed)
        self.assertNotIn("panel-right", failed)

    def test_missing_file_fails(self):
        report = gate.assess_clip(self.tmp / "does-not-exist.mp4")
        self.assertTrue(report.blocked)
        self.assertEqual(report.reasons, [gate.REASON_MISSING])

    def test_truncated_file_fails(self):
        broken = _write(self.tmp / "broken.mp4", b"not a video at all" * 8)
        report = gate.assess_clip(broken)
        self.assertTrue(report.blocked)
        self.assertIn(gate.REASON_UNREADABLE, report.reasons)

    def test_cli_enforce_exits_non_zero_on_frozen_clip(self):
        manifest = self.tmp / "manifest.json"
        manifest.write_text(json.dumps({"recordings": [{"name": "static.mp4"}]}))
        code = gate.main(
            ["check", "--clip", str(self.static), "--manifest", str(manifest),
             "--enforce"]
        )
        self.assertEqual(code, 1)
        payload = json.loads(manifest.read_text())
        self.assertTrue(payload["recordings"][0]["degraded"])
        self.assertFalse(payload["recording_quality"]["ok"])

    def test_cli_passes_on_moving_clip(self):
        code = gate.main(["check", "--clip", str(self.dynamic)])
        self.assertEqual(code, 0)

    def test_subtle_motion_is_not_a_false_positive(self):
        """A small moving element must pass: few pixels change, but they change.

        Guards the metric against drifting back to a coarse average hash, which
        saturates on smooth synthetic content and would reject a genuinely
        moving recording (the failure mode this gate exists to avoid).
        """
        subtle = _make_video(
            self.tmp / "subtle.mp4",
            "color=c=black:s=64x48:d=3:r=10[bg];"
            "color=c=white:s=8x8:d=3:r=10[dot];"
            "[bg][dot]overlay=x='8+12*t':y=20",
        )
        report = gate.assess_clip(subtle)
        self.assertFalse(report.blocked, report.reasons)
        self.assertEqual(report.distinct_frames > 1, True)

    def test_late_motion_over_a_mostly_static_clip_passes(self):
        """Motion only in the tail must still be seen (samples span the whole clip).

        A sampler that only looks at the head of the clip would call this static;
        the gate spreads its samples over the full duration on purpose.
        """
        late = _make_video(
            self.tmp / "late.mp4",
            "color=c=black:s=64x48:d=3:r=10[bg];"
            "testsrc2=duration=3:size=64x48:rate=10[mv];"
            "[bg][mv]overlay=x=0:y=0:enable='gte(t,1.4)'",
        )
        report = gate.assess_clip(late)
        self.assertFalse(report.blocked, report.reasons)
        self.assertGreaterEqual(report.changed_ratio, gate.MIN_CHANGED_RATIO)


if __name__ == "__main__":
    unittest.main(verbosity=2)
