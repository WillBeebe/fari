"""Phase VI. Freeze three successive students, then examine each over Comlink."""

import argparse
import json
import os
from pathlib import Path

import numpy as np

from . import heritage_wire as wire
from .heritage_memory import digest, learn, recall
from .heritage_world import (
    SEED,
    N,
    alphabets,
    check_blocks,
    flip,
    preferences,
    roster,
    world,
)
from .speech import require
from .teaching import NOTATION

ARMS = ("original", "changed")
STAGES = "CDE"


def compact(v):
    return json.dumps(
        v, sort_keys=True, separators=(",", ":"), allow_nan=False
    ).encode()


def source():
    here = Path(__file__).parent
    names = [
        "heritage",
        "heritage_worker",
        "heritage_memory",
        "heritage_fit",
        "heritage_wire",
        "heritage_world",
        "teaching",
        "transport",
    ]
    return digest(
        b"".join((here / (name + ".py")).read_bytes() for name in names)
        + NOTATION.read_bytes()
    )


def settings(path, count):
    return {
        "protocol": "fari/inheritance/1",
        "seed": SEED,
        "worlds": count,
        "source": source(),
        "models": digest(path.read_bytes()) if path else "synthetic",
    }


def schedule(table, roles):
    worlds = [world(table, row, i) for i, row in enumerate(roles)]
    blocks = [np.stack([w.observations for w in worlds])]
    for start, stop in ((48, 96), (96, 144), (144, 208)):
        blocks.append(np.stack([w.x[w.index[start:stop]] for w in worlds]))
    for chain in zip(*blocks, strict=True):
        check_blocks(chain)
    original = np.stack([w.messages for w in worlds])
    changed = np.stack([flip(w.messages, w.lamp, w.position) for w in worlds])
    return blocks, (original, changed)


def token(binding, arm, history, label):
    return digest(compact([binding, arm, history, label]))


def chain(root, arm, roles, orders, blocks, y, binding, workers):
    path = root / arm
    path.mkdir()
    history = {}
    stamps = {}
    audit = {}
    for j, stage in enumerate(STAGES):
        seats = roles[:, 2 + j]
        key = token(binding, arm, history, stage)
        if j == 0:
            x, y, rec = wire.founding(roles, blocks[0], y, key, workers)
        else:
            previous = STAGES[j - 1]
            guesses = recall(
                path / previous,
                binding,
                previous,
                arm,
                roles[:, 1 + j],
                stamps[previous],
                blocks[j],
            )
            x, y, rec = wire.lesson(
                roles[:, 1 + j : 3 + j], blocks[j], guesses, key, workers
            )
        history[stage] = rec
        stamp = learn(path / stage, binding, stage, arm, seats, x, y, orders[seats])
        (path / (stage + ".json")).write_bytes(compact(stamp))
        stamps[stage] = stamp
        # These arrays are for offline auditing only. Never inputs to the next student.
        audit[stage + "_x"] = x
        audit[stage + "_y"] = y
        print(arm, stage, "frozen", rec["frames"], "frames", flush=True)
    for j, stage in enumerate(STAGES):
        seats = roles[:, 2 + j]
        key = token(binding, arm, history, "ask-" + stage)
        queries, history["ask-" + stage] = wire.exam(seats, blocks[3], key, workers)
        require(np.array_equal(queries, blocks[3]), "wrong exam")
        audit["exam"] = queries
        answer = recall(
            path / stage, binding, stage, arm, seats, stamps[stage], queries
        )
        key = token(binding, arm, history, "reply-" + stage)
        audit[stage], history["reply-" + stage] = wire.exam(
            seats, answer, key, workers, returning=True
        )
        require(np.array_equal(audit[stage], answer), "different return")
        print(arm, stage, "returned", len(seats) * 64, "words", flush=True)
    for n in range(len(roles)):
        check_blocks([audit[s + "_x"][n] for s in STAGES] + [audit["exam"][n]])
    data = path / "received.npz"
    np.savez_compressed(data, **audit)
    return {
        "sessions": history,
        "states": stamps,
        "received": digest(data.read_bytes()),
    }


def run(sensors, out, workers=4, demo=False):
    os.umask(0o077)
    require((sensors is None) == demo, "provide private sensors or use --demo")
    require(
        not any((p / ".git").exists() for p in out.resolve().parents),
        "use private storage",
    )
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    count = 1 if demo else N
    roles = roster()[:count]
    params = settings(sensors, count)
    binding = digest(compact(params))
    table = alphabets(sensors)
    order = preferences(table)
    blocks, messages = schedule(table, roles)
    del table
    runs = {}
    for arm, y in zip(ARMS, messages, strict=True):
        runs[arm] = chain(out, arm, roles, order, blocks, y, binding, workers)
    receipt = {"params": params, "binding": binding, "arms": runs}
    (out / "receipt.json").write_bytes(compact(receipt))
    print("Completed", count, "chains per condition", binding, flush=True)


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    g = ap.add_mutually_exclusive_group(required=True)
    g.add_argument("--sensors", type=Path)
    g.add_argument("--demo", action="store_true")
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument("--workers", type=int, choices=range(1, 9), default=4)
    a = ap.parse_args()
    run(a.sensors, a.out, a.workers, a.demo)
