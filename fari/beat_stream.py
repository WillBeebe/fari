"""Phase XI. Private, paced Comlink calls with one bounded stream in flight per listener."""

import argparse
import json
import os
import sqlite3
from concurrent.futures import ThreadPoolExecutor
from dataclasses import asdict
from hashlib import sha256
from pathlib import Path
from time import monotonic_ns, sleep

import numpy as np

from .beat_audit import audit, audit_event
from .beat_senses import measure
from .beat_studio import Bank, Listener, Memory, alphabet, capture, schedule, verdict
from .beat_workshop import BRIEFS, NOTES, load_snapshot, valid
from .pulse import deliver, tokenizer
from .recognition import verified
from .transport import circuit

PERIOD = 125_000_000


def stream(channel, tok, scale, bank, memory, blocks, brief, score, *, pace=True):
    """No scoring input enters Listener. Only the source and grader know the target."""
    frames = []

    def send(side, kind, tokens, cite=None):
        frame = deliver(channel, tok, side, kind, tokens, cite)
        frames.append(asdict(frame))
        return frame

    ramp = send("a", "teach", scale)
    listener = Listener(bank, memory, ramp.tokens)
    timings = []
    start = monotonic_ns()
    tail = None
    for beat in range(8):
        deadline = start + (beat + 1) * PERIOD
        if pace:
            sleep(max(0, (deadline - monotonic_ns()) / 1e9))
        block = blocks(beat)
        if block is None:
            if tail:
                send("a", "cancel", (), tail)
            return None
        captured = monotonic_ns()
        word = tuple(scale[i] for i in measure(*block))
        part = send("a", "part", word, tail)
        received = monotonic_ns()
        listener.hear(part.tokens)
        inferred = monotonic_ns()
        timings.append([(t - start) / 1e6 for t in (captured, received, inferred)])
        tail = part.id
    end = send("a", "end", (), tail)
    thought = send("b", "echo", listener.finish(end.tokens), end.id)
    action = send("b", "refer", (int(verdict(thought.tokens)),), thought.id)
    acted = monotonic_ns()
    # Grade the received decision, never a local unverified copy.
    arm, visual, *music = thought.tokens
    seen, heard = BRIEFS[visual], "".join(NOTES[x] for x in music)
    truth = valid(brief, score)
    confirm = bool(action.tokens[0])
    reward = (
        int(truth),
        int(brief == seen),
        sum(a == b for a, b in zip(heard, score, strict=True)),
        int(truth == confirm),
    )
    final = send("a", "refer", reward, action.id)
    lamp = listener.lamp
    row = {
        "event": end.id,
        "root": final.root,
        "frames": frames,
        "model": arm,
        "model_id": bank.ids[arm],
        "lamp": lamp,
        "pulls": memory.pulls[lamp].tolist(),
        "rewards": memory.rewards[lamp].tolist(),
        "prefix": listener.prefix,
        "brief": brief,
        "score": score,
        "valid": truth,
        "seen": seen,
        "heard": heard,
        "confirm": confirm,
        "times_ms": timings,
        "action_ms": (acted - start) / 1e6,
        "latency_ms": (acted - captured) / 1e6,
        "feedback_ms": (monotonic_ns() - start) / 1e6,
    }
    audit_event(row)
    return row


class Journal:
    """Only complete verified waves become local decisions. No retry of uncertain sends."""

    def __init__(self, path):
        self.db = sqlite3.connect(path)
        self.db.execute("""CREATE TABLE IF NOT EXISTS calls (
        phase TEXT, wave INT, seat TEXT, event TEXT UNIQUE, receipt TEXT,
        PRIMARY KEY(phase,wave,seat))""")

    def close(self):
        self.db.close()

    def commit(self, rows):
        with self.db:
            for r in rows:
                audit_event(r)
                self.db.execute(
                    "INSERT INTO calls VALUES(?,?,?,?,?)",
                    (
                        r["phase"],
                        r["wave"],
                        r["seat"],
                        r["event"],
                        json.dumps(r, allow_nan=False, separators=(",", ":")),
                    ),
                )

    def read(self):
        return [
            json.loads(row[0])
            for row in self.db.execute("SELECT receipt FROM calls ORDER BY rowid")
        ]


class Bench:
    def __init__(self, archive, handoff, bridge, out, *, revised=False):
        names, _, artists, _, stamp = verified(archive)
        self.names = names
        self.snapshot = load_snapshot(handoff, names)
        self.bridge = bridge
        self.out = out
        self.pin = sha256(
            b"Fari/XI/1"
            + bytes.fromhex(stamp)
            + handoff.read_bytes()
            + bridge.read_bytes()
        ).hexdigest()
        self.banks = [Bank(i, a, revised=revised) for i, a in enumerate(artists)]
        self.scales = [alphabet(a) for a in artists]
        self.memories = [Memory() for _ in names]
        self.tok = tokenizer()

    def call(self, phase, wave, i, item):
        j = (i + wave % (len(self.names) - 1) + 1) % len(self.names)
        a, b = self.names[j], self.names[i]
        with circuit(self.pin, a, b, bridge=self.bridge) as ch:
            row = stream(
                ch,
                self.tok,
                self.scales[j],
                self.banks[i],
                self.memories[i],
                lambda beat: capture(item, i, beat),
                item.brief,
                item.score,
            )
        if row is None:
            raise RuntimeError("canceled performance")
        return row | {
            "seat": b,
            "peer": a,
            "phase": phase,
            "wave": wave,
            "clip": item.clip,
        }

    def wave(self, pool, log, phase, wave, items, update=True):
        futures = [
            pool.submit(self.call, phase, wave, i, item) for i, item in enumerate(items)
        ]
        rows = [future.result() for future in futures]
        log.commit(rows)
        if update:
            for r, m in zip(rows, self.memories, strict=True):
                m.credit(r["lamp"], r["model"], r["frames"][-1]["tokens"])
        print(phase, wave + 1, "complete", flush=True)
        return rows

    def save_models(self):
        arrays = {}
        for i, b in enumerate(self.banks):
            arrays[f"h{i}"] = b.hidden
            arrays[f"order{i}"] = b.priority
            arrays[f"scale{i}"] = self.scales[i]
            for k, (v, a) in enumerate(b.weights):
                arrays[f"v{i}_{k}"], arrays[f"a{i}_{k}"] = v, a
        np.savez_compressed(self.out / "models.npz", pin=self.pin, **arrays)

    def run(self, log):
        plans = [schedule(i) for i in range(len(self.names))]
        self.save_models()
        with ThreadPoolExecutor(max_workers=23) as pool:
            for n, items in enumerate(zip(*plans, strict=True)):
                self.wave(pool, log, ("learn", "test")[n // 22], n % 22, items)
        rows = log.read()
        audit(rows, self.names)
        return rows


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for key in ("archive", "handoff", "bridge", "out"):
        parser.add_argument("--" + key, type=Path, required=True)
    args = parser.parse_args()
    os.umask(0o077)
    args.out.mkdir(mode=0o700)
    bench = Bench(args.archive, args.handoff, args.bridge, args.out)
    log = Journal(args.out / "calls.sqlite")
    try:
        rows = bench.run(log)
        print(len(rows), "audited transactions")
    finally:
        log.close()


if __name__ == "__main__":
    main()
