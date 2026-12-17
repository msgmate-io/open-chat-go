"""Tests for the deterministic landing record plan (ci#1661)."""

from __future__ import annotations

import importlib.util
import json
from pathlib import Path

import pytest

SCRIPT = Path(__file__).resolve().parents[1] / "landing_record_plan.py"
_spec = importlib.util.spec_from_file_location("landing_record_plan", SCRIPT)
lrp = importlib.util.module_from_spec(_spec)
assert _spec and _spec.loader
_spec.loader.exec_module(lrp)

SUITE = {
    "scenarios": [
        {"id": "multi-app-training", "tags": ["landing", "training"]},
        {"id": "forgejo-suite", "tags": ["landing", "forgejo"]},
        {"id": "forgejo-multi-actor", "tags": ["landing", "forgejo"]},
        {"id": "chat-basic", "tags": ["landing"]},
        {"id": "benchmark-only", "tags": ["benchmark"]},
    ]
}


def test_plan_covers_both_themes_and_side_by_side():
    plan = lrp.build_plan(SUITE, run_id="run-1", profile="landing")
    assert plan["themes"] == ["dark", "light"]
    assert plan["side_by_side"] is True
    assert [s["id"] for s in plan["scenarios"]] == [
        "chat-basic",
        "forgejo-multi-actor",
        "forgejo-suite",
        "multi-app-training",
    ]
    first = plan["scenarios"][0]
    assert first["outputs"] == [
        {
            "theme": "dark",
            "clip": "landing/chat-basic/dark.mp4",
            "side_by_side": "landing/chat-basic/dark.sbs.mp4",
        },
        {
            "theme": "light",
            "clip": "landing/chat-basic/light.mp4",
            "side_by_side": "landing/chat-basic/light.sbs.mp4",
        },
    ]
    assert plan["clip_count"] == 4 * 2 * 2


def test_plan_is_order_independent():
    shuffled = {"scenarios": list(reversed(SUITE["scenarios"]))}
    assert json.dumps(lrp.build_plan(SUITE, run_id="r")) == json.dumps(lrp.build_plan(shuffled, run_id="r"))


def test_tag_filter_narrows_to_forgejo_suite():
    plan = lrp.build_plan(SUITE, run_id="r", tags=["forgejo"])
    assert [s["id"] for s in plan["scenarios"]] == ["forgejo-multi-actor", "forgejo-suite"]


def test_scenario_filter_and_exclude_tags():
    assert [s["id"] for s in lrp.build_plan(SUITE, run_id="r", scenarios=["multi-app-training"])["scenarios"]] == [
        "multi-app-training"
    ]
    excluded = lrp.build_plan(SUITE, run_id="r", tags=["landing"], exclude_tags=["forgejo", "training"])
    assert [s["id"] for s in excluded["scenarios"]] == ["chat-basic"]


def test_side_by_side_can_be_disabled_and_themes_restricted():
    plan = lrp.build_plan(SUITE, run_id="r", themes=["light"], side_by_side=False)
    outputs = plan["scenarios"][0]["outputs"]
    assert outputs == [{"theme": "light", "clip": "landing/chat-basic/light.mp4"}]
    assert plan["clip_count"] == len(plan["scenarios"])


def test_unknown_theme_is_rejected():
    with pytest.raises(ValueError):
        lrp.build_plan(SUITE, run_id="r", themes=["sepia"])


def test_matrix_rows_match_planned_clips():
    plan = lrp.build_plan(SUITE, run_id="r", tags=["forgejo"])
    rows = lrp.build_matrix(plan)
    assert len(rows) == 2 * 2
    assert rows[0] == {
        "scenario": "forgejo-multi-actor",
        "theme": "dark",
        "clip": "landing/forgejo-multi-actor/dark.mp4",
        "side_by_side": "landing/forgejo-multi-actor/dark.sbs.mp4",
    }


def test_cli_writes_plan_and_matrix(tmp_path, monkeypatch, capsys):
    suite = tmp_path / "suite.json"
    suite.write_text(json.dumps(SUITE), encoding="utf-8")
    out = tmp_path / "plan.json"
    matrix = tmp_path / "matrix.json"
    monkeypatch.setenv("GITHUB_RUN_ID", "4242")
    assert (
        lrp.main(
            [
                "plan",
                "--suite",
                str(suite),
                "--tags",
                "forgejo,training",
                "--out",
                str(out),
                "--matrix-out",
                str(matrix),
            ]
        )
        == 0
    )
    plan = json.loads(out.read_text(encoding="utf-8"))
    assert plan["run_id"] == "github-4242"
    assert plan["scenario_count"] == 3
    assert len(json.loads(matrix.read_text(encoding="utf-8"))) == 3 * 2


def test_cli_empty_filter_fails_unless_allowed(tmp_path):
    suite = tmp_path / "suite.json"
    suite.write_text(json.dumps(SUITE), encoding="utf-8")
    assert lrp.main(["plan", "--suite", str(suite), "--tags", "nope", "--out", str(tmp_path / "p.json")]) == 1
    assert lrp.main(["plan", "--suite", str(suite), "--tags", "nope", "--allow-empty", "--out", str(tmp_path / "p.json")]) == 0
