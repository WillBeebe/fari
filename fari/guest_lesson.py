"""Give the two subscription clients a generated version of the changed-rule task."""

import argparse
import subprocess
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

import numpy as np

from . import visitors as v
from .lesson import synthetic
from .rewire import sparse, task
from .teaching import unpack

SEED = 661023
WORLDS = 4


def puzzle(index):
    blocks, (gold, _, _, _) = task(SEED + index, index % 2, synthetic(), (0, 1, 2))
    x, y, query = unpack(blocks)
    query = query[:16]

    # Recode each position independently to make it easy to transcribe.
    # Only fabricated sensors are used, with no home models or recordings.
    def binary(a):
        return (a != a[:1]).astype(int)

    inputs = binary(np.vstack([x, query]))
    labels = binary(np.vstack([y, gold[:16]]))

    def display(row):
        return "".join(map(str, row.tolist()))

    question = (
        "Infer three lamps from six switches. First observer sees three, second sees three. "
        "Each lamp is a deterministic function of up to three switch positions, including "
        "at least one from each observer. All 0/1 labels are local to their column. "
        "Below are 32 lessons, then 16 new pairs. For each pair predict the whole lamp "
        "word. Return each prediction as ONE decimal digit, using "
        "000=0 001=1 010=2 011=3 100=4 101=5 110=6 111=7. Return exactly 16 "
        "whitespace-separated digits in query order. No tools or explanation.\n"
    )
    for k, row in enumerate(inputs):
        if k == len(x):
            question += "Queries\n"
        lamps = display(labels[k]) if k < len(x) else "???"
        question += f"{display(row[:3])} {display(row[3:])} {lamps}\n"
    baseline, _ = sparse(inputs[:32], labels[:32], inputs[32:])
    return question, (labels[32:] @ [4, 2, 1]).tolist(), (baseline @ [4, 2, 1]).tolist()


def provider(name, out, retry=False, manual=False):
    stop = name == "claude" and not v.subscription()
    total = 0
    for i in range(WORLDS):
        text, target, baseline = puzzle(i)
        entry = {"status": "stopped", "prompt_sha256": v.digest(text)}
        if not stop:
            try:
                cmd = v.command(name, text)
                if retry and name == "grok":
                    cmd[cmd.index("--reasoning-effort") + 1] = "high"
                if manual and name == "grok":
                    cmd[1:1] = [
                        "--rules",
                        "Solve mentally. No tools, code execution, files or services. Return the final numbers in one turn.",
                        "--sandbox",
                        "enabled",
                    ]
                res = v.call(cmd, v.TIMEOUT[name])
                entry.update(v.outcome(res))
                if entry["status"] == "cli_error":
                    entry["return_code"] = res.returncode
                    entry["turn_limit"] = (
                        b"max_turns" in res.stdout or b"max turns" in res.stdout.lower()
                    )
            except subprocess.TimeoutExpired:
                entry["status"] = "timeout"
            except OSError:
                entry["status"] = "unavailable"
        if entry["status"] not in ("ok", "invalid_answer"):
            stop = True
        entry["correct"] = v.correct(entry.get("answers"), target)
        entry["sparse"] = v.correct(baseline, target)
        total += entry["correct"]
        v.save(out / f"{name}-{i}.json", entry)
        print(name, i, entry["status"], entry["correct"], entry["sparse"], flush=True)
    return total


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", required=True, type=Path)
    parser.add_argument("--live", action="store_true", required=True)
    parser.add_argument(
        "--retry-grok", action="store_true", help="Grok only at high effort"
    )
    parser.add_argument(
        "--manual",
        action="store_true",
        help="append a mental-only instruction and enable the Grok sandbox",
    )
    args = parser.parse_args()
    args.out.mkdir(mode=0o700, parents=True, exist_ok=False)
    with ThreadPoolExecutor(max_workers=2) as pool:
        names = ["grok"] if args.retry_grok else list(v.TIMEOUT)
        jobs = {
            name: pool.submit(provider, name, args.out, args.retry_grok, args.manual)
            for name in names
        }
        v.save(args.out / "summary.json", {n: f.result() for n, f in jobs.items()})
