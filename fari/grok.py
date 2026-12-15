"""Synthetic tests via the user's standalone Grok CLI. No raw model data."""

import argparse
import json
import os
import re
import subprocess
import tempfile
from pathlib import Path

from .outsiders import trial


def prompt(indices, control):
    blocks = [trial(i, control)[0] for i in indices]
    return (
        "For each independent puzzle, solve it separately. Treat the alphabets "
        "as independent across puzzles. Write exactly one line per puzzle, in "
        "order, each line containing only the 12 requested pairs.\n\n"
        + "\n\n".join(blocks)
    )


def score(reply, indices, control):
    lines = reply.strip().splitlines()
    if len(lines) != len(indices) or not all(
        re.fullmatch(r"[1-6][WXYZ](?: +[1-6][WXYZ]){11}", s.strip()) for s in lines
    ):
        return None
    return [
        sum(x == y for x, y in zip(line.split(), trial(i, control)[1]))
        for line, i in zip(lines, indices)
    ]


def run(out, start, stop, group, arms=(False, True)):
    out.mkdir(mode=0o700, parents=True, exist_ok=True)
    for k in range(start, stop, group):
        seats = list(range(k, min(stop, k + group)))
        for control in arms:
            key = f"grok-{seats[0]}-{seats[-1]}-{int(control)}"
            result = out / (key + ".json")
            if result.exists():
                raise FileExistsError("use a fresh run directory")
            with (
                tempfile.TemporaryDirectory() as tmp,
                result.open("x") as raw,
                (out / (key + ".log")).open("x") as log,
            ):
                p = subprocess.run(
                    [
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
                        prompt(seats, control),
                    ],
                    stdin=subprocess.DEVNULL,
                    cwd=tmp,
                    stdout=raw,
                    stderr=log,
                    timeout=300,
                    check=False,
                )
            if p.returncode:
                raise RuntimeError(
                    f"Grok exit {p.returncode}. Inspect {key} before continuing"
                )
            data = json.loads(result.read_text())
            ans = data.get("result", "")
            checked = {
                "result": ans,
                "cost_usd": data.get("total_cost_usd"),
                "models": list(data.get("modelUsage", {})),
                "correct": score(ans, seats, control),
            }
            result.write_text(json.dumps(checked))
            print(
                key,
                checked["models"],
                checked["cost_usd"],
                checked["correct"],
                flush=True,
            )
            if score(ans, seats, control) is None:
                raise ValueError("response did not match protocol")


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument("--start", type=int, default=0)
    ap.add_argument("--stop", type=int, default=1)
    ap.add_argument("--group", type=int, default=6)
    ap.add_argument("--live", action="store_true")
    ap.add_argument("--arm", choices=("taught", "shuffled", "both"), default="both")
    a = ap.parse_args()
    if not 0 <= a.start < a.stop <= 23 or not 1 <= a.group <= 6:
        ap.error("choose seats in [0,23) and group sizes from 1 through 6")
    if a.live:
        os.umask(0o077)
        run(
            a.out,
            a.start,
            a.stop,
            a.group,
            {"taught": (False,), "shuffled": (True,), "both": (False, True)}[a.arm],
        )
    else:
        print(
            prompt(range(a.start, min(a.start + a.group, a.stop)), a.arm == "shuffled")
        )


if __name__ == "__main__":
    main()
