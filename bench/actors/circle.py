"""Run the same local, bidirectional circle with straight and crossed replies."""

import argparse
import hashlib
import json
import os
import re
import stat
import struct
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
BIN = ROOT / "bin"

HANDLERS = """
when mother receives <say> as phrase
    if confident 0.75
        reply <refer> $decision
    else
        reply <which> $observation
    end
end

when mother receives <teach> as phrase
    if confident 0.75
        if phrase == decision
            reply <echo> $previous
        else
            reply <which>
        end
    else
        if phrase == observation
            reply <echo> $previous
        else
            reply <which>
        end
    end
end
"""


def source(names, routes, crossed):
    lines = [
        "fari 1",
        "memory sensory",
        "    codec gorilla",
        "    retain 1",
        "    persist",
        "end",
        "",
    ]
    lines.extend(f"spawn {name} as mother" for name in names)
    lines.append(HANDLERS)
    for i, (a, b) in enumerate(routes):
        lines.append(f"ask_{i} = send {a} to {b} <say> $decision")
    for i in reversed(range(len(routes))):
        lines.append(f"heard_{i} = await ask_{i}")
    lines.append("")
    for i, (a, b) in enumerate(routes):
        word = i ^ 1 if crossed else i
        lines.append(f"back_{i} = send {a} to {b} <teach> $heard_{word}")
    for i in reversed(range(len(routes))):
        lines.append(f"await back_{i}")
    return "\n".join(lines) + "\n"


def unpack(n):
    word = format(n, "x")
    if len(word) < 2 or word[0] != "1":
        raise ValueError("missing sensory word sentinel")
    return [int(d, 16) for d in word[1:]]


def expected(memory, name):
    # Independent full-read oracle. Only the native actors use indexed reads.
    raw = subprocess.check_output(
        [BIN / "faritime", "export", "-memory", memory / "sensory", "-seat", name],
        timeout=30,
    )
    _, observation, decision, confidence = struct.unpack("<QQQd", raw[-32:])
    answer = (
        ("refer", unpack(decision))
        if confidence >= 0.75
        else ("which", unpack(observation))
    )
    return unpack(decision), answer


def audit(data, routes, facts, crossed):
    rows = [json.loads(line) for line in data.splitlines()]
    order = [
        f"{prefix}_{i}"
        for prefix in ("ask", "back")
        for i in reversed(range(len(routes)))
    ]
    if [r["Ticket"] for r in rows] != order:
        raise ValueError("lost, reordered or duplicated tickets")
    ids = set()
    by_ticket = {r["Ticket"]: r for r in rows}

    def check(ticket, a, b, request, reply):
        row = by_ticket[ticket]
        q, r = row["Request"], row["Response"]
        if (
            (row["From"], row["To"]) != (a, b)
            or (q["Kind"], q["Tokens"]) != request
            or (r["Kind"], r["Tokens"]) != reply
            or (q["Seq"], r["Seq"], r["ReplyTo"]) != (1, 2, q["ID"])
        ):
            raise ValueError(f"receipt or memory mismatch on {ticket}")
        ids.update((q["ID"], r["ID"]))

    echoes = questions = distinguishable = 0
    for i, (a, b) in enumerate(routes):
        own, answer = facts[a][0], facts[b][1]
        check(f"ask_{i}", a, b, ("say", own), answer)
        questions += answer[0] == "which"
        other = routes[i ^ 1][1]
        returned = facts[other][1][1] if crossed else answer[1]
        accepted = returned == answer[1]
        check(
            f"back_{i}",
            a,
            b,
            ("teach", returned),
            ("echo", own) if accepted else ("which", []),
        )
        echoes += accepted
        # Compare the two requests to this receiver. Equal words cannot test isolation.
        distinguishable += own != facts[other_sender(routes, a, b)][0]
    if len(ids) != 2 * len(rows):
        raise ValueError("duplicate frame")
    return {
        "exchanges": len(rows),
        "frames_per_target": len(ids),
        "offers": len(routes) - questions,
        "questions": questions,
        "echoes": echoes,
        "mismatches": len(routes) - echoes,
        "distinct_incoming": distinguishable,
    }


def other_sender(routes, a, b):
    return next(x for x, y in routes if y == b and x != a)


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument("memory", type=Path, help="parent of sensory/*.ftm")
    cli.add_argument("output", type=Path, help="new, private directory")
    cli.add_argument("--wav", action="store_true", help="score the matched exchanges")
    args = cli.parse_args()
    names = sorted(p.stem for p in (args.memory / "sensory").glob("*.ftm"))
    if not 3 <= len(names) <= 24 or any(
        not re.fullmatch("[a-z][a-z0-9_]{0,63}", n) for n in names
    ):
        cli.error("expected 3 to 24 named sensory timelines")
    if {"ada", "luna", "somerville"}.issubset(names):
        names = [
            "ada",
            "luna",
            *[n for n in names if n not in ("ada", "luna", "somerville")],
            "somerville",
        ]
    routes = [
        (a, names[(i + d) % len(names)]) for i, a in enumerate(names) for d in (1, -1)
    ]
    os.umask(0o077)
    args.output.mkdir(mode=0o700)
    paths = [args.memory / "sensory" / (name + ".ftm") for name in names]

    def digests():
        values = []
        for path in paths:
            mode = path.lstat().st_mode
            if not stat.S_ISREG(mode) or mode & 0o077:
                raise ValueError("expected private regular timeline files")
            with path.open("rb") as handle:
                values.append(hashlib.file_digest(handle, "sha256").digest())
        return values

    before = digests()
    facts = {name: expected(args.memory, name) for name in names}
    summary = {"actors": len(names), "routes": len(routes)}
    for tag in ("matched", "crossed"):
        crossed = tag == "crossed"
        src = args.output / f"{tag}.fari"
        src.write_text(source(names, routes, crossed))
        cmd = [BIN / "faric", "run", src, "-memory", args.memory, "-json"]
        if args.wav and not crossed:
            cmd.extend(["-wav", args.output / "matched.wav"])
        data = subprocess.check_output(cmd, timeout=180)
        summary[tag] = audit(data, routes, facts, crossed)
        (args.output / f"{tag}.jsonl").write_bytes(data)
    if before != digests():
        raise ValueError("sensor timelines changed during the experiment")
    report = json.dumps(summary, indent=2)
    (args.output / "summary.json").write_text(report + "\n")
    print(report)


if __name__ == "__main__":
    main()
