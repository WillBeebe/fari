"""Reopen E on 32 additional events. The answer command needs no founder data."""

import argparse
import json
import os
import secrets
from pathlib import Path

import numpy as np

from .heritage_memory import digest, recall
from .heritage_wire import exam
from .speech import require


def reserve(table, roles, nonce):
    from .heritage_world import world

    xs = []
    for n, role in enumerate(roles):
        w = world(table, role, n)
        used = set(map(bytes, w.x[w.index])) | set(map(bytes, w.observations))
        remaining = [i for i, word in enumerate(w.x) if bytes(word) not in used]
        require(len(remaining) >= 32, "insufficient blind reserve")
        rng = np.random.default_rng([int(nonce, 16), n])
        chosen = rng.choice(remaining, 32, replace=False)
        xs.append((w, chosen))
    return xs


def prepare(sensors, archive, case):
    from .heritage import compact, settings
    from .heritage_world import N, alphabets, roster

    case.mkdir(mode=0o700, parents=True, exist_ok=False)
    n = N if sensors else 1
    base = json.loads((archive / "receipt.json").read_bytes())
    binding = digest(compact(settings(sensors, n)))
    require(binding == base["binding"], "different source")
    roles = roster()[:n]
    nonce = secrets.token_hex(16)
    fresh = reserve(alphabets(sensors), roles, nonce)
    q = np.stack([w.x[idx] for w, idx in fresh])
    (case / "questions").write_bytes(q.tobytes())
    (case / "E").write_bytes((archive / "original/E").read_bytes())
    meta = {
        "binding": binding,
        "stamp": base["arms"]["original"]["states"]["E"],
        "seats": roles[:, 4].tolist(),
        "nonce": nonce,
        "questions": digest(q.tobytes()),
    }
    (case / "case.json").write_bytes(compact(meta))


def answer(case, out, workers):
    # Intentionally imports neither the world generator nor any scoring code.
    require(
        {p.name for p in case.iterdir()} == {"case.json", "questions", "E"},
        "unexpected materials",
    )
    meta = json.loads((case / "case.json").read_bytes())
    seats = np.array(meta["seats"], dtype=np.uint8)
    raw = (case / "questions").read_bytes()
    require(digest(raw) == meta["questions"], "changed questions")
    q = np.frombuffer(raw, dtype=np.uint8).reshape(len(seats), 32, 8)
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    pin = digest((case / "case.json").read_bytes())
    received, ask = exam(seats, q, pin, workers)
    guesses = recall(
        case / "E", meta["binding"], "E", "original", seats, meta["stamp"], received
    )
    reply, send = exam(
        seats, guesses, digest((pin + ask["roots"]).encode()), workers, returning=True
    )
    require(np.array_equal(reply, guesses), "wrong answer")
    (out / "answers").write_bytes(reply.tobytes())
    (out / "receipt.json").write_text(
        json.dumps(
            {
                "case": pin,
                "answers": digest(reply.tobytes()),
                "ask": ask,
                "reply": send,
            },
            indent=2,
        )
    )


def grade(sensors, archive, case, out):
    from .heritage import compact, settings
    from .heritage_fit import predict
    from .heritage_world import SEED, N, alphabets, encode, law, roster
    from .lightbox_score import counts, physical

    n = N if sensors else 1
    meta = json.loads((case / "case.json").read_bytes())
    stamp = json.loads((out / "receipt.json").read_bytes())
    main = json.loads((archive / "receipt.json").read_bytes())
    roles = roster()[:n]
    raw = (out / "answers").read_bytes()
    require(
        stamp["case"] == digest((case / "case.json").read_bytes())
        and digest(raw) == stamp["answers"]
        and meta["seats"] == roles[:, 4].tolist()
        and main["binding"] == meta["binding"] == digest(compact(settings(sensors, n)))
        and meta["stamp"] == main["arms"]["original"]["states"]["E"]
        and (case / "E").read_bytes() == (archive / "original/E").read_bytes(),
        "wrong exam",
    )
    a = np.frombuffer(raw, dtype=np.uint8).reshape(n, 32, 3)
    items = reserve(alphabets(sensors), roles, meta["nonce"])
    q = np.stack([w.x[idx] for w, idx in items])
    require(
        q.tobytes() == (case / "questions").read_bytes()
        and digest(q.tobytes()) == meta["questions"],
        "reserve mismatch",
    )
    seats = roles[:, 4]
    again = recall(
        case / "E", meta["binding"], "E", "original", seats, meta["stamp"], q
    )
    require(np.array_equal(a, again), "failed cold replay")
    hits = []
    states = []
    shuffled, empty = [], []
    rng = np.random.default_rng(648114)
    memory = np.frombuffer((case / "E").read_bytes(), dtype=np.uint8).reshape(n, 3, 15)
    # Destructive *offline* counterfactuals on copies. Never substitute a shuffled checkpoint.

    for i, (w, idx) in enumerate(items):
        lamps = law(np.random.default_rng([SEED + i, 4]))[idx]
        hits.append((a[i] == encode(w.lamp, lamps)).all(1))
        states.append(physical(a[i], lamps, w.anchors))
        broken = memory[i].copy()
        for row in broken:
            size = 1 << int((row[:3] != 255).sum())
            rng.shuffle(row[6 : 6 + size])
        gold = encode(w.lamp, lamps)
        shuffled.append((predict(broken, q[i]) == gold).all(1))
        empty.append((encode(w.lamp, rng.integers(2, size=(32, 3))) == gold).all(1))

    require(
        stamp["ask"]["frames"] == 2 * n and stamp["reply"]["frames"] == n,
        "missing frames",
    )
    return {
        "word": counts(np.stack(hits)),
        "physical": counts(np.stack(states)),
        "scrambled_bins": counts(np.stack(shuffled)),
        "no_state": counts(np.stack(empty)),
        "frames": 3 * n,
        "sessions": stamp["ask"]["sessions"] + stamp["reply"]["sessions"],
    }


if __name__ == "__main__":
    os.umask(0o077)
    p = argparse.ArgumentParser(description=__doc__)
    p.add_argument("action", choices=("prepare", "answer", "grade"))
    p.add_argument("--case", type=Path, required=True)
    p.add_argument("--sensors", type=Path)
    p.add_argument("--archive", type=Path)
    p.add_argument("--out", type=Path)
    p.add_argument("--workers", type=int, choices=range(1, 9), default=4)
    a = p.parse_args()
    if a.action != "answer" and not a.archive:
        p.error("supply --archive")
    if a.action != "prepare" and not a.out:
        p.error("supply --out")
    for dest in (a.case, a.out):
        if dest and any((r / ".git").exists() for r in dest.resolve().parents):
            p.error("use private storage")
    if a.action == "prepare":
        prepare(a.sensors, a.archive, a.case)
    elif a.action == "answer":
        if a.sensors or a.archive:
            p.error("answer accepts no archive or sensors")
        answer(a.case, a.out, a.workers)
    else:
        print(json.dumps(grade(a.sensors, a.archive, a.case, a.out)))
