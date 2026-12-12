#!/usr/bin/env python3
"""Token-usage collection for sandbox tests (ci#1364).

Collects the usage envelope of a sandbox test run regardless of the chat runtime
(native msgmate coder or the legacy opencode backend) and normalises it to a
single shape:

    prompt / cached / completion / reasoning / total tokens,
    number of model calls, number of tool calls, cache-hit ratio.

Inputs (all optional, "no usage available" must never crash):
  * ``<RESULTS_DIR>/<test>.tokens.json``   - opencode ``session/state`` export or
    a native usage envelope written by the harness;
  * ``<RESULTS_DIR>/<test>.usage.json``    - normalised envelope (native runtime);
  * the TSV ``in:<n> out:<n>`` tag written by ``sandbox_tests/lib/run_test.sh``.

Per-test budgets are declared in an optional ``budget.json`` placed next to the
test (``sandbox_tests/<test>/budget.json``) or copied into the results dir:
``{"prompt_tokens_max": 40000, "cache_hit_ratio_min": 0.6, "on_exceed": "fail"}``.
"""

from __future__ import annotations

import argparse
import json
import sys
from dataclasses import dataclass
from pathlib import Path
from typing import Any, Dict, Iterable, List, Optional

MISSING = "n/a"

# Candidate key spellings per normalised field, in priority order.
_FIELDS: Dict[str, tuple] = {
    "prompt": ("prompt_tokens", "promptTokens", "input_tokens", "inputTokens", "input", "in"),
    "cached": ("cached_tokens", "cachedTokens", "cache_read_tokens", "cacheRead", "cache_read"),
    "completion": ("completion_tokens", "completionTokens", "output_tokens", "outputTokens", "output", "out"),
    "reasoning": ("reasoning_tokens", "reasoningTokens", "reasoning"),
    "total": ("total_tokens", "totalTokens", "total"),
}


def _as_int(value: Any) -> Optional[int]:
    if isinstance(value, bool) or value is None:
        return None
    if isinstance(value, (int, float)):
        return int(value)
    if isinstance(value, str):
        text = value.strip().replace(",", "")
        if not text or text in {"-", "null", "none"}:
            return None
        try:
            return int(float(text))
        except ValueError:
            return None
    return None


def _lookup(payload: Dict[str, Any], keys: Iterable[str]) -> Optional[int]:
    for key in keys:
        if key in payload:
            value = _as_int(payload[key])
            if value is not None:
                return value
    return None


@dataclass
class Usage:
    """Normalised token usage of a single sandbox test run."""

    prompt: Optional[int] = None
    cached: Optional[int] = None
    completion: Optional[int] = None
    reasoning: Optional[int] = None
    total: Optional[int] = None
    model_calls: int = 0
    tool_calls: int = 0
    source: str = "none"

    @property
    def available(self) -> bool:
        return any(v is not None for v in (self.prompt, self.cached, self.completion, self.total))

    @property
    def cache_hit_ratio(self) -> Optional[float]:
        """Share of prompt tokens served from the provider cache (0.0 - 1.0)."""
        if not self.prompt or self.cached is None:
            return None
        if self.prompt <= 0:
            return None
        return max(0.0, min(1.0, self.cached / self.prompt))

    def as_dict(self) -> Dict[str, Any]:
        ratio = self.cache_hit_ratio
        return {
            "prompt_tokens": self.prompt,
            "cached_tokens": self.cached,
            "completion_tokens": self.completion,
            "reasoning_tokens": self.reasoning,
            "total_tokens": self.total,
            "model_calls": self.model_calls,
            "tool_calls": self.tool_calls,
            "cache_hit_ratio": None if ratio is None else round(ratio, 4),
            "source": self.source,
        }


def _from_envelope(payload: Dict[str, Any], source: str) -> Usage:
    """Normalise one usage envelope (provider style or normalised harness style)."""
    envelope: Dict[str, Any] = payload
    for wrapper in ("usage", "token_usage", "tokenUsage", "tokens"):
        inner = payload.get(wrapper)
        if isinstance(inner, dict):
            envelope = {**inner, **{k: v for k, v in payload.items() if k != wrapper}}
            break
    cache = envelope.get("cache")
    usage = Usage(source=source)
    usage.prompt = _lookup(envelope, _FIELDS["prompt"])
    usage.cached = _lookup(envelope, _FIELDS["cached"])
    if usage.cached is None and isinstance(cache, dict):
        usage.cached = _lookup(cache, ("read", "read_tokens", "input"))
    usage.completion = _lookup(envelope, _FIELDS["completion"])
    usage.reasoning = _lookup(envelope, _FIELDS["reasoning"])
    usage.total = _lookup(envelope, _FIELDS["total"])
    usage.model_calls = _as_int(payload.get("model_calls", payload.get("modelCalls"))) or 0
    usage.tool_calls = _as_int(payload.get("tool_calls", payload.get("toolCalls"))) or 0
    if usage.total is None and (usage.prompt is not None or usage.completion is not None):
        # Reasoning tokens are already contained in the completion count for
        # every provider we talk to, so they must not be added on top.
        usage.total = (usage.prompt or 0) + (usage.completion or 0)
    return usage


def _from_opencode_export(payload: Dict[str, Any]) -> Optional[Usage]:
    messages = (payload.get("session_export") or {}).get("messages")
    if not isinstance(messages, list):
        return None
    usage = Usage(source="opencode-session")
    seen = False
    for message in messages:
        info = message.get("info") if isinstance(message, dict) else None
        if not isinstance(info, dict) or info.get("role") != "assistant":
            continue
        envelope = _from_envelope({"usage": info.get("tokens") or {}}, "opencode-session")
        if not envelope.available:
            continue
        seen = True
        usage.model_calls += 1
        for field in ("prompt", "cached", "completion", "reasoning", "total"):
            current, incoming = getattr(usage, field), getattr(envelope, field)
            if incoming is not None:
                setattr(usage, field, (current or 0) + incoming)
        parts = info.get("parts") if isinstance(info.get("parts"), list) else []
        usage.tool_calls += sum(
            1 for part in parts if isinstance(part, dict) and part.get("type") == "tool"
        )
    if not seen:
        usage.source = "none"
        return None
    return usage


def _from_tsv_tag(tag: str) -> Optional[Usage]:
    """Parse the harness ``in:<n> out:<n>`` TSV tag."""
    text = (tag or "").strip().strip("-")
    if not text:
        return None
    numbers: Dict[str, str] = {}
    for chunk in text.split():
        key, _, value = chunk.partition(":")
        if key in {"in", "out", "cached", "reasoning"}:
            numbers[key] = value
    prompt = _as_int(numbers.get("in"))
    completion = _as_int(numbers.get("out"))
    if prompt is None and completion is None:
        return None
    return Usage(
        prompt=prompt,
        cached=_as_int(numbers.get("cached")),
        completion=completion,
        reasoning=_as_int(numbers.get("reasoning")),
        total=(prompt or 0) + (completion or 0),
        source="tsv",
    )


def _read_json(path: Path) -> Optional[Dict[str, Any]]:
    try:
        payload = json.loads(path.read_text(encoding="utf-8", errors="replace"))
    except (OSError, ValueError):
        return None
    return payload if isinstance(payload, dict) else None


def collect(artifact_dir: Path, test_name: str, tsv_tokens: str = "") -> Usage:
    """Collect usage for one test; never raises and never returns None."""
    for candidate in (f"{test_name}.usage.json", f"{test_name}.tokens.json"):
        payload = _read_json(artifact_dir / candidate)
        if payload is None:
            continue
        if candidate.endswith(".tokens.json"):
            usage = _from_opencode_export(payload)
            if usage is not None:
                return usage
        usage = _from_envelope(payload, "harness")
        if usage.available:
            return usage
    config = _read_json(artifact_dir / "run_config.json")
    if config:
        usage = _from_envelope(
            {"prompt_tokens": config.get("tokens_in"), "completion_tokens": config.get("tokens_out")},
            "run-config",
        )
        if usage.available:
            return usage
    return _from_tsv_tag(tsv_tokens) or Usage()


def _fmt(number: Optional[int]) -> str:
    if number is None:
        return MISSING
    return f"{number:,}"


def render_cell(usage: Usage) -> str:
    """One compact markdown cell; degrades to ``n/a`` when nothing is available."""
    if not usage.available:
        return f"tokens {MISSING}"
    ratio = usage.cache_hit_ratio
    hit = MISSING if ratio is None else f"{ratio * 100:.0f}%"
    return (
        f"prompt {_fmt(usage.prompt)} · cached {_fmt(usage.cached)} ({hit}) · "
        f"completion {_fmt(usage.completion)}"
    )


# --- budgets ---------------------------------------------------------------

_BUDGET_RULES = (
    ("prompt_tokens_max", "prompt", max, "tokens"),
    ("completion_tokens_max", "completion", max, "tokens"),
    ("total_tokens_max", "total", max, "tokens"),
    ("cached_tokens_max", "cached", max, "tokens"),
    ("cached_tokens_min", "cached", min, "tokens"),
)


def budget_violations(usage: Usage, budget: Dict[str, Any]) -> List[str]:
    """Return human readable violations for a declared per-test token budget."""
    violations: List[str] = []
    for key, field, comparator, unit in _BUDGET_RULES:
        limit = _as_int(budget.get(key))
        if limit is None:
            continue
        value = getattr(usage, field)
        if value is None:
            continue
        if comparator is max and value > limit:
            violations.append(f"{field} tokens {value} exceed {key}={limit}")
        elif comparator is min and value < limit:
            violations.append(f"{field} tokens {value} below {key}={limit}")
    # Call counts and reasoning tokens (ci#1364): a test can cap how many model
    # / tool round-trips it needs, so a runaway agent loop is caught even when
    # the token counters stay inside the prompt/completion limits.
    for key, field, label in (
        ("reasoning_tokens_max", "reasoning", "reasoning tokens"),
        ("model_calls_max", "model_calls", "model calls"),
        ("tool_calls_max", "tool_calls", "tool calls"),
    ):
        limit = _as_int(budget.get(key))
        if limit is None:
            continue
        value = getattr(usage, field)
        if value is None:
            continue
        if value > limit:
            violations.append(f"{label} {value} exceed {key}={limit}")
    ratio_min = budget.get("cache_hit_ratio_min")
    if ratio_min is not None:
        try:
            required = float(ratio_min)
        except (TypeError, ValueError):
            required = None
        ratio = usage.cache_hit_ratio
        if required is not None and ratio is None:
            violations.append(
                f"cache_hit_ratio unavailable, budget requires >= {required:.2f}"
            )
        elif required is not None and ratio < required:
            violations.append(f"cache_hit_ratio {ratio:.2f} below cache_hit_ratio_min={required:.2f}")
    return violations


def load_budget(artifact_dir: Path, test_dir: Optional[Path]) -> Dict[str, Any]:
    for candidate in (artifact_dir / "budget.json", (test_dir / "budget.json") if test_dir else None):
        if candidate is None or not candidate.is_file():
            continue
        payload = _read_json(candidate)
        if isinstance(payload, dict):
            return payload
    return {}


def evaluate(artifact_dir: Path, test_name: str, test_dir: Optional[Path], tsv_tokens: str = "") -> Dict[str, Any]:
    usage = collect(artifact_dir, test_name, tsv_tokens)
    budget = load_budget(artifact_dir, test_dir)
    violations = budget_violations(usage, budget)
    mode = str(budget.get("on_exceed", "warn")).lower()
    return {
        "test": test_name,
        "usage": usage.as_dict(),
        "cell": render_cell(usage),
        "budget": budget,
        "violations": violations,
        "mode": mode,
        "failed": bool(violations) and mode == "fail",
    }


# --- CLI -------------------------------------------------------------------

def _iter_artifact_dirs(results_dir: Path) -> List[Path]:
    dirs = {path.parent for path in results_dir.rglob("*.tsv")}
    return sorted(dirs)


def main(argv: Optional[List[str]] = None) -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("command", choices=("cell", "check", "check-all"))
    parser.add_argument("--artifact-dir", default="")
    parser.add_argument("--results-dir", default="")
    parser.add_argument("--test-dir", default="")
    parser.add_argument("--tests-dir", default="")
    parser.add_argument("--name", default="")
    parser.add_argument("--tsv-tokens", default="")
    args = parser.parse_args(argv)

    if args.command == "cell":
        usage = collect(Path(args.artifact_dir or "."), args.name, args.tsv_tokens)
        print(render_cell(usage))
        return 0

    if args.command == "check":
        result = evaluate(
            Path(args.artifact_dir or "."),
            args.name,
            Path(args.test_dir) if args.test_dir else None,
            args.tsv_tokens,
        )
        for violation in result["violations"]:
            print(f"{args.name}: {violation} ({result['mode']})")
        return 1 if result["failed"] else 0

    results_dir = Path(args.results_dir or ".")
    tests_dir = Path(args.tests_dir) if args.tests_dir else None
    failed = 0
    for artifact_dir in _iter_artifact_dirs(results_dir):
        for tsv in sorted(artifact_dir.glob("*.tsv")):
            name = tsv.stem
            test_dir = tests_dir / name if tests_dir else None
            result = evaluate(artifact_dir, name, test_dir)
            for violation in result["violations"]:
                level = "error" if result["mode"] == "fail" else "warning"
                print(f"::{level}::token budget {name}: {violation} ({result['mode']})")
            if result["failed"]:
                failed += 1
    if failed:
        print(f"token budgets exceeded for {failed} test(s)")
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
