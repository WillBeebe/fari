"""Exercise already-built Fari executables against fresh private sensory words."""

import argparse
import hashlib
import json
import os
import secrets
import struct
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
VOCABULARY = [
    "silver",
    "velvet",
    "kettle",
    "copper",
    "canyon",
    "ember",
    "poppy",
    "comet",
    "glass",
    "linen",
    "tulip",
    "dahlia",
    "quartz",
    "signal",
    "pollen",
    "ribbon",
    "almond",
    "willow",
    "sail",
    "moss",
    "coral",
    "cobalt",
    "orchid",
    "violet",
    "marble",
    "lilac",
    "prism",
    "meadow",
    "alder",
    "tide",
    "dusk",
    "cinder",
    "cedar",
]


def require(condition, problem):
    if not condition:
        raise ValueError(problem)


def symbols(text):
    return [int(c, 16) for c in text.encode("ascii").hex()]


def word(text):
    return int("1" + text.encode("ascii").hex(), 16)


def seed(folder):
    a, b, c, d, luna = secrets.SystemRandom().sample(VOCABULARY, 5)
    for name, observation, decision in (
        ("ada", c, a),
        ("somerville", d, b),
        ("luna", "home", luna),
    ):
        row = struct.pack("<QQQd", 1, word(observation), word(decision), 1.0)
        subprocess.run(
            [
                ROOT / "bin/faritime",
                "append",
                "-memory",
                folder / "sensory",
                "-seat",
                name,
                "-head",
                "",
                "-page",
                "16",
            ],
            input=row,
            check=True,
            stdout=subprocess.DEVNULL,
            timeout=10,
        )
    return {
        "second": ("somerville", "luna", "teach", b, "refer", luna),
        "first": ("ada", "luna", "teach", a, "refer", luna),
        "aside": ("ada", "somerville", "say", "still here", "echo", "still here"),
        "west": ("somerville", "luna", "say", d, "echo", b),
        "east": ("ada", "luna", "say", c, "echo", a),
        "morning": ("ada", "luna", "say", "again", "echo", c),
        "evening": ("somerville", "luna", "say", "again", "echo", d),
        "home": ("ada", "luna", "say", "home", "refer", luna),
    }


def verify(data, expected):
    rows = list(map(json.loads, data.splitlines()))
    require(
        [r["Ticket"] for r in rows] == list(expected), "ticket loss or ordering error"
    )
    ids = set()
    for row in rows:
        ticket = row["Ticket"]
        sender, recipient, kind, input_word, answer_kind, answer_word = expected[ticket]
        q, a = row["Request"], row["Response"]
        require((row["From"], row["To"]) == (sender, recipient), f"{ticket} address")
        require(
            (q["Kind"], q["Tokens"]) == (kind, symbols(input_word)), f"{ticket} request"
        )
        require(
            (a["Kind"], a["Tokens"]) == (answer_kind, symbols(answer_word)),
            f"{ticket} reply",
        )
        require(
            (q["Seq"], a["Seq"], a["ReplyTo"]) == (1, 2, q["ID"]), f"{ticket} reference"
        )
        ids.update([q["ID"], a["ID"]])
    require(len(ids) == len(rows) * 2, "duplicate frame")
    return [r["ReplyLine"] for r in rows]


def read_events(path, action):
    return [
        x
        for x in map(json.loads, path.read_text().splitlines())
        if x["Action"] == action
    ]


def audit(initial, replay):
    first, replacement = read_events(initial, "owner")
    (stop,) = read_events(initial, "interrupted")
    (resumed,) = read_events(replay, "owner")
    (restart,) = read_events(initial, "restart")
    remote = read_events(initial, "remote")
    cached = read_events(replay, "remote")
    (source,) = read_events(initial, "fenced")
    require(first["Host"] != source["Host"], "expected a change of machine")
    require(first["Peers"] == 2 and first["Queued"] == 2, "lost history or requests")
    require(
        first["PID"] == stop["PID"] != replacement["PID"]
        and restart["Supervisor"] == "voices",
        "worker supervision",
    )
    require(
        replacement["Queued"] == 1 and replacement["Applied"] == 1,
        "wrong recovery boundary",
    )
    require(
        stop["Head"] == replacement["Head"] == remote[0]["Head"]
        and remote[0]["Cached"],
        "committed answer ran twice",
    )
    tickets = ["east", "west", "morning", "evening", "home"]
    for exchanges in (remote, cached):
        require([e["Ticket"] for e in exchanges] == tickets, "wrong remote order")
        require(
            all(
                e["Host"] == first["Host"] and e["Transfer"] == source["Transfer"]
                for e in exchanges
            ),
            "wrong owner",
        )
    require([e["Applied"] for e in remote] == [1, 2, 3, 4, 5], "extra application step")
    require(
        resumed["Cached"] and resumed["Head"] == remote[-1]["Head"],
        "replay imported stale state",
    )
    require(
        all(
            e.get("Cached") and e["Applied"] == 5 and e["Head"] == resumed["Head"]
            for e in cached
        ),
        "replay mutated destination",
    )
    require(
        len(read_events(initial, "reconnect"))
        == len(read_events(replay, "reconnect"))
        == 1,
        "expected locator reconnects",
    )
    require(
        len(read_events(replay, "receipt")) == 3 and not read_events(replay, "local"),
        "source reactivated",
    )
    return {
        "from": source["Host"],
        "to": first["Host"],
        "pid_before": first["PID"],
        "pid_after": replacement["PID"],
        "restored": stop["Head"],
        "final": resumed["Head"],
        "remote_applications": 5,
        "replay_writes": 0,
    }


def main():
    cli = argparse.ArgumentParser(description=__doc__)
    cli.add_argument(
        "binary", type=Path, help="Go executable with a Rust twin at BINARY-rust"
    )
    cli.add_argument("peer", help="elora=/absolute/path/to/worker")
    cli.add_argument("directory", type=Path, help="new private output directory")
    args = cli.parse_args()
    os.umask(0o077)
    out = args.directory.resolve()
    out.mkdir(mode=0o700)
    programs = {
        "go": args.binary.resolve(),
        "rust": Path(str(args.binary.resolve()) + "-rust"),
    }
    summary = {
        "executables": {
            k: hashlib.sha256(v.read_bytes()).hexdigest() for k, v in programs.items()
        }
    }
    expected = seed(out / "input")
    summary["conversation"] = expected
    references = []
    for target, exe in programs.items():
        for replay in (False, True):
            prefix = "blind-replay" if replay else "blind"
            flags = [
                exe,
                "-json",
                "-mailbox",
                out / "mailboxes" / target,
                "-memory",
                out / ("absent" if replay else "input"),
                "-peer",
                args.peer,
                "-timeout",
                "60s",
                "-events",
                out / f"{prefix}.{target}",
            ]
            if not replay:
                flags.extend(["-interrupt-after", "east"])
                if target == "go":
                    flags.extend(["-wav", out / "blind.wav"])
            data = subprocess.check_output(flags, timeout=75)
            references.append(verify(data, expected))
            suffix = "" if target == "go" else "-rust"
            (out / f"{prefix}{suffix}.jsonl").write_bytes(data)
        summary[target] = audit(out / f"blind.{target}", out / f"blind-replay.{target}")
    require(
        all(rows == references[0] for rows in references), "different handler branches"
    )
    text = json.dumps(summary, indent=2)
    (out / "summary.json").write_text(text + "\n")
    print(text)


if __name__ == "__main__":
    main()
