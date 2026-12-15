"""Blind synthetic completion puzzles for two local subscription CLIs.

The repeated elimination control solves all four test tables. Scores therefore
measure completion only. They cannot establish inference of either hidden law.
Live mode invokes installed CLIs in fresh directories. Grok can initialize
configured MCP helpers even with its built-in tools disabled.
"""

import argparse
import hashlib
import json
import math
import os
import random
import re
import subprocess
import tempfile
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

SEED = 719041
N = 8
CELLS = 16
LAWS = ("sum", "xor", "xor", "sum")
TIMEOUT = {"claude": 150, "grok": 240}
GLYPH = re.compile(r"0?[0-7]")
USAGE = (
    "input_tokens",
    "output_tokens",
    "cache_read_input_tokens",
    "cache_creation_input_tokens",
    "prompt_tokens",
    "completion_tokens",
    "total_tokens",
    "reasoning_tokens",
)


def digest(text):
    return hashlib.sha256(text.encode("utf-8")).hexdigest()


def puzzle(index):
    """Permute the input and output alphabets independently in every trial."""
    rng = random.Random(SEED + index)
    rows, cols, glyphs = [rng.sample(range(N), N) for _ in range(3)]
    grid = [
        [glyphs[(i + j) % N if LAWS[index] == "sum" else i ^ j] for j in cols]
        for i in rows
    ]
    while True:
        holes = sorted(rng.sample(range(N * N), CELLS))
        if all(
            sum(q // N == k for q in holes) <= 3 and sum(q % N == k for q in holes) <= 3
            for k in range(N)
        ):
            break
    target = []
    for q in holes:
        i, j = divmod(q, N)
        target.append(grid[i][j])
        grid[i][j] = None
    return grid, target


def prompt(grid):
    lines = [
        " ".join("??" if item is None else f"{item:02d}" for item in row)
        for row in grid
    ]
    return (
        "Complete this synthetic Fari table. Each cell is one opaque glyph from 00 to 07. "
        "Infer the missing glyphs marked ?? from the visible examples. "
        "Read the gaps from left to right, top to bottom. Guess every gap. "
        "Return exactly 16 whitespace-separated decimal numbers. No tools or explanations.\n\n"
        + "\n".join(lines)
    )


def trivial(grid):
    """Remove glyphs already visible in the same row or column. Break ties low."""
    options = []
    for i, row in enumerate(grid):
        for j, value in enumerate(row):
            if value is None:
                options.append(set(range(N)) - set(row) - {r[j] for r in grid})
    return [min(o) for o in options], sum(len(o) == 1 for o in options)


def propagate(grid):
    """Fill forced cells repeatedly, abstaining on any unresolved ties."""
    copy = [row[:] for row in grid]
    holes = [
        (i, j) for i, row in enumerate(grid) for j, v in enumerate(row) if v is None
    ]
    while True:
        changed = False
        for i, j in holes:
            if copy[i][j] is not None:
                continue
            options = set(range(N)) - set(copy[i]) - {r[j] for r in copy}
            if len(options) == 1:
                copy[i][j] = options.pop()
                changed = True
        if not changed:
            return [copy[i][j] for i, j in holes]


def parse(text):
    words = text.split()
    if len(words) != CELLS or not all(GLYPH.fullmatch(w) for w in words):
        return None
    return [int(w) for w in words]


def correct(answers, target):
    return (
        sum(a == b for a, b in zip(answers, target, strict=True))
        if answers is not None
        else 0
    )


def command(client, question):
    if client == "grok":
        return [
            "grok",
            "--no-subagents",
            "--no-memory",
            "--disable-web-search",
            "--tools",
            "",
            "--max-turns",
            "1",
            "--output-format",
            "json",
            "--reasoning-effort",
            "low",
            "--verbatim",
            "-p",
            question,
        ]
    if client == "claude":
        return [
            "claude",
            "--safe-mode",
            "--strict-mcp-config",
            "--tools",
            "",
            "--no-session-persistence",
            "--max-turns",
            "1",
            "--output-format",
            "json",
            "--model",
            "opus",
            "--effort",
            "medium",
            "-p",
            question,
        ]
    raise ValueError("unknown visitor")


def environment():
    # Only subscription CLI state. Do not forward API keys or provider overrides.
    return {
        k: os.environ[k]
        for k in ("HOME", "USER", "LOGNAME", "PATH", "LANG", "TMPDIR", "SHELL")
        if k in os.environ
    }


def call(args, timeout):
    with tempfile.TemporaryDirectory() as cwd:
        return subprocess.run(
            args,
            cwd=cwd,
            env=environment(),
            stdin=subprocess.DEVNULL,
            capture_output=True,
            timeout=timeout,
            check=False,
        )


def subscription():
    try:
        status = call(["claude", "auth", "status", "--json"], 20)
        data = json.loads(status.stdout)
        return (
            status.returncode == 0
            and isinstance(data, dict)
            and data.get("loggedIn") is True
            and data.get("authMethod") == "claude.ai"
            and str(data.get("subscriptionType")).lower() in ("pro", "max")
        )
    except (OSError, ValueError, subprocess.TimeoutExpired):
        return False


def outcome(result):
    # Commercial clients can emit diagnostics or internal traces. Never log
    # stdout/stderr and never include free-form strings in the exported record.
    try:
        obj = json.loads(result.stdout)
    except ValueError:
        obj = {}
    if not isinstance(obj, dict):
        obj = {}
    usage = obj.get("usage")
    counts = {}
    if isinstance(usage, dict):
        counts = {
            k: usage[k] for k in USAGE if type(usage.get(k)) is int and usage[k] >= 0
        }
    text = obj.get("result")
    if not isinstance(text, str):
        text = ""
    if type(obj.get("total_cost_usd")) in (float, int) and math.isfinite(
        obj["total_cost_usd"]
    ):
        counts["reported_cost_usd"] = obj["total_cost_usd"]
    error = result.returncode != 0 or obj.get("is_error") or not text
    answers = None if error else parse(text)
    fatal = None
    if answers is None:
        # A CLI may return a usage or login error in the result field with
        # exit status zero. Do not make more requests in that case.
        message = result.stdout if error else text.encode("utf-8", errors="replace")
        context = (message + b"\n" + result.stderr).lower()
        if any(
            t in context
            for t in (b"limit", b"rate_limit", b"quota", b"429", b"credits", b"billing")
        ):
            fatal = "quota"
        elif any(
            t in context
            for t in (b"auth", b"login", b"sign in", b"api key", b"401", b"403")
        ):
            fatal = "access"
        elif error:
            fatal = "cli_error"
    return {
        "status": fatal or ("ok" if answers is not None else "invalid_answer"),
        "answers": answers,
        "usage": counts,
        "answer_sha256": digest(text) if answers else None,
    }


def one(client, index, stop):
    grid, target = puzzle(index)
    question = prompt(grid)
    row = {
        "puzzle": index,
        "prompt_sha256": digest(question),
        "status": stop,
        "answers": None,
        "answer_sha256": None,
        "usage": {},
    }
    if not stop:
        try:
            row.update(outcome(call(command(client, question), TIMEOUT[client])))
        except subprocess.TimeoutExpired:
            row["status"] = "timeout"
        except OSError:
            row["status"] = "unavailable"
    row["correct"] = correct(row["answers"], target)
    return row


def save(path, data):
    with os.fdopen(
        os.open(path, os.O_WRONLY | os.O_CREAT | os.O_EXCL, 0o600), "w"
    ) as f:
        json.dump(data, f, indent=2, allow_nan=False)
        f.write("\n")


def provider(client, out):
    stop = "access" if client == "claude" and not subscription() else None
    rows = []
    for i in range(len(LAWS)):
        entry = one(client, i, stop)
        save(out / f"{client}-{i}.json", entry)
        print(client, i, entry["status"], entry["correct"], flush=True)
        rows.append(entry)
        if entry["status"] in ("quota", "access", "unavailable", "cli_error"):
            stop = "stopped"
    return rows


def report(rows):
    baselines = []
    for i, law in enumerate(LAWS):
        grid, target = puzzle(i)
        guess, singles = trivial(grid)
        baselines.append(
            {
                "law": law,
                "trivial_correct": correct(guess, target),
                "propagated_correct": correct(propagate(grid), target),
                "single_candidate": singles,
                "null_expected": CELLS / N,
            }
        )
    totals = {}
    for client, attempts in rows.items():
        totals[client] = {
            "ok": sum(x["status"] == "ok" for x in attempts),
            "errors": sum(x["status"] not in ("ok", "stopped") for x in attempts),
            "stopped": sum(x["status"] == "stopped" for x in attempts),
            "correct": sum(x["correct"] for x in attempts),
            "total": CELLS * len(LAWS),
            "per_puzzle": [x["correct"] for x in attempts],
            "statuses": [x["status"] for x in attempts],
            "usage": {
                k: sum(x["usage"].get(k, 0) for x in attempts)
                for k in sorted({k for x in attempts for k in x["usage"]})
            },
        }
    return {
        "seed": SEED,
        "puzzles": baselines,
        "trivial_correct": sum(x["trivial_correct"] for x in baselines),
        "propagated_correct": sum(x["propagated_correct"] for x in baselines),
        "uniform_expected": CELLS * len(LAWS) / N,
        "providers": totals,
    }


def run(out):
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    with ThreadPoolExecutor(max_workers=2) as pool:
        tasks = {name: pool.submit(provider, name, out) for name in TIMEOUT}
        rows = {name: future.result() for name, future in tasks.items()}
    summary = report(rows)
    save(out / "visitors.json", summary)
    return summary


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument(
        "--live", action="store_true", help="use the two local subscription CLIs"
    )
    args = ap.parse_args()
    if args.live:
        print(json.dumps(run(args.out), indent=2))
    else:
        print(json.dumps(report({}), indent=2))
