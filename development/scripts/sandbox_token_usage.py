#!/usr/bin/env python3
"""Fold the token-usage artefacts of a sandbox test run into one envelope (ci#1364).

The private sandbox report used to print token usage for the opencode runtime
only (`fetch_session_tokens` in `sandbox_tests/lib/run_test.sh`) and showed `-`
for native-coder runs, and it never reported prompt-cache hits - so a prompt
caching regression or a runaway context was invisible until the bill arrived.

This helper is runtime-agnostic. It reads whatever usage records the run wrote
(the opencode session export, a backend `messages` JSON dump, or an already
tallied per-run JSON) and folds every usage object it can find into a single
envelope:

    prompt / cached / completion / reasoning / total tokens,
    cache-hit ratio, model calls, tool calls.

Usage:

    sandbox_token_usage.py --usage .sandbox-results/<test>.tokens.json \
        [--budget sandbox_tests/<test>/budget.json] [--test <test>] [--json]

Without `--json` the default output is the single matrix-report cell (no tabs,
so it stays a valid TSV field and the ci#479 regression guard keeps working).
When no usage is available at all the cell degrades to `-` and the JSON reports
`"available": false` - a missing artefact is never a crash or a `null` cell.

Per-test budget: an optional `budget.json` next to the test's `config.json`

    {"max_total_tokens": 120000, "max_prompt_tokens": 90000,
     "max_reasoning_tokens": 20000, "max_model_calls": 40,
     "mode": "fail"}

`mode` is `warn` (default) or `fail`. A declared budget that is exceeded always
prints a clear message; with `mode: "fail"` the helper also exits 3 so the
harness can fail the test.
"""
from __future__ import annotations

import argparse
import json
import sys

BUDGET_FILE_NAME = "budget.json"
EXIT_BUDGET_EXCEEDED = 3

# Envelope fields that a budget may cap.
BUDGET_KEYS = {
    "max_prompt_tokens": "prompt_tokens",
    "max_completion_tokens": "completion_tokens",
    "max_reasoning_tokens": "reasoning_tokens",
    "max_total_tokens": "total_tokens",
    "max_model_calls": "model_calls",
    "max_tool_calls": "tool_calls",
}

ENVELOPE_FIELDS = (
    "prompt_tokens",
    "cached_tokens",
    "completion_tokens",
    "reasoning_tokens",
    "total_tokens",
)


def _num(value):
    if isinstance(value, bool) or not isinstance(value, (int, float, str)):
        return 0
    try:
        return int(value)
    except (TypeError, ValueError):
        return 0


def _detail(obj, detail_key, field):
    detail = obj.get(detail_key)
    if isinstance(detail, dict):
        return _num(detail.get(field))
    return 0


def _opencode_record(obj):
    """opencode session export tokens: {input, output, reasoning, cache{read,write}}."""
    if "input" not in obj and "output" not in obj:
        return None
    prompt = _num(obj.get("input"))
    completion = _num(obj.get("output"))
    if not (prompt or completion):
        return None
    cache = obj.get("cache")
    cached = _num(cache.get("read")) if isinstance(cache, dict) else 0
    if cached > prompt:
        cached = prompt
    return {
        "prompt_tokens": prompt,
        "cached_tokens": max(cached, 0),
        "completion_tokens": completion,
        "reasoning_tokens": max(_num(obj.get("reasoning")), 0),
        "total_tokens": prompt + completion,
    }


def usage_from_record(obj):
    """Return the normalised usage of one provider response, or None."""
    opencode = _opencode_record(obj)
    if opencode is not None:
        return opencode
    prompt = _num(obj.get("prompt_tokens"))
    completion = _num(obj.get("completion_tokens"))
    total = _num(obj.get("total_tokens"))
    if not (prompt or completion or total):
        return None
    cached = _num(obj.get("cached_tokens"))
    if not cached:
        cached = _detail(obj, "prompt_tokens_details", "cached_tokens")
    reasoning = _num(obj.get("reasoning_tokens"))
    if not reasoning:
        reasoning = _detail(obj, "completion_tokens_details", "reasoning_tokens")
    if cached > prompt:
        cached = prompt
    if total <= 0:
        total = prompt + completion
    return {
        "prompt_tokens": prompt,
        "cached_tokens": max(cached, 0),
        "completion_tokens": completion,
        "reasoning_tokens": max(reasoning, 0),
        "total_tokens": total,
    }


def _walk(node, envelope):
    if isinstance(node, dict):
        record = usage_from_record(node)
        if record is not None:
            envelope["records"] += 1
            for field in ENVELOPE_FIELDS:
                envelope[field] += record[field]
        declared = node.get("model_calls")
        if isinstance(declared, int) and not isinstance(declared, bool):
            envelope["declared_model_calls"] += declared
        calls = node.get("tool_calls")
        if isinstance(calls, list):
            envelope["tool_calls"] += len(calls)
        for value in node.values():
            _walk(value, envelope)
    elif isinstance(node, list):
        for value in node:
            _walk(value, envelope)


def build_envelope(docs):
    envelope = {field: 0 for field in ENVELOPE_FIELDS}
    envelope.update({"records": 0, "declared_model_calls": 0, "tool_calls": 0})
    for doc in docs:
        _walk(doc, envelope)
    model_calls = max(envelope["declared_model_calls"], envelope["records"])
    prompt = envelope["prompt_tokens"]
    envelope.update({
        "model_calls": model_calls,
        "available": model_calls > 0,
        "cache_hit_ratio": round(envelope["cached_tokens"] / prompt, 4) if prompt > 0 else 0.0,
    })
    envelope.pop("records")
    envelope.pop("declared_model_calls")
    return envelope


def _fmt(value):
    if value >= 1000:
        return f"{value / 1000.0:.1f}k"
    return str(value)


def format_cell(envelope):
    """Render the matrix-report cell; `-` when the run reported no usage."""
    if not envelope.get("available"):
        return "-"
    return " ".join((
        f"in:{_fmt(envelope['prompt_tokens'])}",
        f"cached:{_fmt(envelope['cached_tokens'])}"
        f" ({int(round(envelope['cache_hit_ratio'] * 100))}%)",
        f"out:{_fmt(envelope['completion_tokens'])}",
        f"think:{_fmt(envelope['reasoning_tokens'])}",
        f"total:{_fmt(envelope['total_tokens'])}",
        f"calls:{envelope['model_calls']}",
        f"tools:{envelope['tool_calls']}",
    ))


def load_budget(path):
    if not path:
        return None
    try:
        with open(path, "r", encoding="utf-8") as handle:
            data = json.load(handle)
    except FileNotFoundError:
        return None
    except (OSError, ValueError) as exc:
        raise SystemExit(f"[token-usage] cannot read budget {path}: {exc}")
    if not isinstance(data, dict):
        raise SystemExit(f"[token-usage] budget {path} must be a JSON object")
    mode = str(data.get("mode") or "warn").strip().lower()
    if mode not in ("warn", "fail"):
        raise SystemExit(f"[token-usage] budget {path}: mode must be 'warn' or 'fail', got '{mode}'")
    limits = {}
    for key, field in BUDGET_KEYS.items():
        limit = _num(data.get(key))
        if limit > 0:
            limits[field] = limit
    return {"mode": mode, "limits": limits, "path": path}


def check_budget(envelope, budget):
    verdict = {"declared": bool(budget and budget["limits"]),
               "exceeded": False, "mode": (budget or {}).get("mode", ""),
               "violations": []}
    if not verdict["declared"]:
        return verdict
    if not envelope.get("available"):
        verdict["violations"].append("no token usage was recorded, so the budget cannot be verified")
        return verdict
    for field, limit in sorted(budget["limits"].items()):
        used = _num(envelope.get(field))
        if used > limit:
            verdict["violations"].append(
                f"{field} {used} exceeds the budget of {limit} "
                f"(over by {used - limit}, {used / limit * 100:.1f}% of budget)"
            )
    verdict["exceeded"] = bool(verdict["violations"])
    return verdict


def _load_docs(paths):
    docs = []
    for path in paths:
        try:
            with open(path, "r", encoding="utf-8") as handle:
                docs.append(json.load(handle))
        except FileNotFoundError:
            continue
        except (OSError, ValueError) as exc:
            print(f"[token-usage] ignoring unreadable usage artefact {path}: {exc}", file=sys.stderr)
    return docs


def main(argv=None):
    parser = argparse.ArgumentParser(description="Summarise sandbox test token usage (ci#1364).")
    parser.add_argument("--usage", action="append", default=[], metavar="PATH",
                        help="usage artefact(s): opencode session export, backend messages dump or per-run JSON")
    parser.add_argument("--budget", default="", help=f"per-test expectation file (default name: {BUDGET_FILE_NAME})")
    parser.add_argument("--test", default="", help="test name used in budget messages")
    parser.add_argument("--json", action="store_true", help="print the envelope + budget verdict as JSON")
    args = parser.parse_args(argv)

    envelope = build_envelope(_load_docs(args.usage))
    budget = load_budget(args.budget)
    verdict = check_budget(envelope, budget)

    label = args.test or "test"
    if verdict["exceeded"]:
        for violation in verdict["violations"]:
            print(f"[token-usage] {label}: token budget exceeded: {violation}", file=sys.stderr)

    if args.json:
        print(json.dumps({**envelope, "budget": verdict}, sort_keys=True))
    else:
        print(format_cell(envelope))

    if verdict["exceeded"] and verdict["mode"] == "fail":
        return EXIT_BUDGET_EXCEEDED
    return 0


if __name__ == "__main__":
    sys.exit(main())
