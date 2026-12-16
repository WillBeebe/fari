"""Make private indexed copies and verify both native listen_back programs.

The source timeline directory is opened read-only. Initially each projection
must fit into one 4,096-row frame. Only aggregate counts leave this process.
"""

import argparse
import hashlib
import json
import os
import struct
import subprocess
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

ROW = struct.Struct("<QQQd")


def tokens(value):
    digits = f"{value:x}"
    if len(digits) < 2 or digits[0] != "1":
        raise ValueError("invalid memory word")
    return [int(ch, 16) for ch in digits[1:]]


def check(path, args):
    seat = path.stem
    target = args.out / "sensory"
    before = hashlib.sha256(path.read_bytes()).digest()

    def call(action, folder, *opts, data=b""):
        return subprocess.check_output(
            [args.bin / "faritime", action, "-seat", seat, "-memory", folder, *opts],
            input=data,
        )

    original = call("export", args.source)
    events = list(ROW.iter_unpack(original))
    if not 1 <= len(events) <= 4096:
        raise ValueError("expected a single frame of up to 4096 beats")
    head = json.loads(call("append", target, "-page", "16", "-head", "", data=original))
    if call("export", target) != original:
        raise ValueError("indexed export differs")
    latest = {obs: (decision, confidence) for _, obs, decision, confidence in events}
    expected = []
    count = 32 if args.first_doubt else 8
    for _, obs, decision, _ in events[-count:]:
        last, score = latest[obs]
        expected.extend([("heard", tokens(obs)), ("choice", tokens(decision))])
        expected.append(
            ("agree", [1]) if decision == last and score >= 0.75 else ("ask", [])
        )

        if args.first_doubt and expected[-1][0] == "ask":
            break

    program = "first_doubt" if args.first_doubt else "listen_back"
    plans = []
    for suffix in ("", "-rust"):
        result = subprocess.run(
            [
                args.bin / (program + suffix),
                "-memory",
                args.out,
                "-seat",
                seat,
                "-plan",
                "-json",
            ],
            capture_output=True,
            check=True,
        )
        trace = [json.loads(line) for line in result.stdout.splitlines()]
        if [(row["Name"], row["Tokens"] or []) for row in trace] != expected:
            raise ValueError("native decisions diverged from complete history")
        plan = json.loads(result.stderr)
        if (
            plan["Head"] != head["Digest"]
            or plan["Writes"]
            or plan["Memory"]["Events"] != len(events)
        ):
            raise ValueError("unexpected writes or wrong head")
        plans.append(plan)
    if plans[0] != plans[1]:
        raise ValueError("plans disagree")
    if (
        hashlib.sha256(path.read_bytes()).digest() != before
        or json.loads(call("inspect", target)) != head
    ):
        raise ValueError("history changed during the replay")
    return {
        "seats": 1,
        "events": len(events),
        "decisions": len(expected) // 3,
        "agree": sum(name == "agree" for name, _ in expected),
        "ask": sum(name == "ask" for name, _ in expected),
        "decoded_per_target": plans[0]["Memory"]["Decoded"],
        "indexed_file_bytes": head["FileBytes"],
    }


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument(
        "--first-doubt", action="store_true", help="test early exit on a 32-beat window"
    )
    cli.add_argument("--source", type=Path, required=True)
    cli.add_argument("--out", type=Path, required=True, help="new private directory")
    cli.add_argument("--bin", type=Path, default=Path("bin"))
    args = cli.parse_args()
    os.umask(0o077)
    sources = sorted(args.source.glob("*.ftm"))
    if not sources:
        cli.error("missing private source timelines")
    args.out.mkdir(mode=0o700, parents=True, exist_ok=False)
    with ThreadPoolExecutor(max_workers=4) as pool:
        reports = list(pool.map(lambda path: check(path, args), sources))
    print(
        json.dumps(
            {name: sum(item[name] for item in reports) for name in reports[0]}, indent=2
        )
    )


if __name__ == "__main__":
    main()
