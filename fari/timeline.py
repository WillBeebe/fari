"""Exact numeric projection of completed Fari beat exchanges, grouped by listener."""

import argparse
import json
import math
import os
import sqlite3
import struct
import subprocess
from collections import defaultdict
from contextlib import ExitStack, contextmanager
from copy import deepcopy
from hashlib import sha256
from pathlib import Path

from .beat_audit import audit_event
from .beat_workshop import BRIEFS, NOTES

PHASES = ("learn", "test", "harmonics", "transfer", "live")
EVENT = struct.Struct("<QQQd")


def word(digits):
    """A leading 1 preserves all zeroes, including the length of a silent word."""
    value = 1
    for d in digits:
        if type(d) is not int or d not in range(16):
            raise ValueError("expected nibbles")
        value = value * 16 + d
    return value


def project(row, start=0):
    """One decision per beat. Confidence uses only evidence available before the call."""
    audit_event(row)
    arm = row["model"]
    lamp = row["lamp"]
    phase = PHASES.index(row["phase"])
    n, total = row["pulls"][arm], row["rewards"][arm]
    if (
        type(n) is not int
        or n < 0
        or type(total) not in (int, float)
        or not 0 <= total <= n
        or type(lamp) is not int
        or lamp not in range(3)
    ):
        raise ValueError("invalid route history")
    confidence = (1.0 + total) / (2.0 + n)
    out = bytearray()
    last = start
    for i, (prefix, timing) in enumerate(
        zip(row["prefix"], row["times_ms"], strict=True)
    ):
        t = timing[0]
        if type(t) not in (int, float) or not math.isfinite(t):
            raise ValueError("invalid beat timing")
        timestamp = start + round(t * 1_000_000)
        if not last < timestamp < 2**63:
            raise ValueError("unordered capture times")
        last = timestamp
        observation = word(row["frames"][1 + i]["tokens"])
        # Only the terminal beat may contain the actual verdict and feedback.
        suffix = [0] * 5
        if i == 7:
            suffix = [1 + int(row["confirm"]), *row["frames"][-1]["tokens"]]
        decision = word(
            [
                phase,
                lamp,
                arm,
                i,
                BRIEFS.index(prefix["seen"]),
                NOTES.index(prefix["heard"][-1]),
                *suffix,
            ]
        )
        out += EVENT.pack(timestamp, observation, decision, confidence)
    return bytes(out)


def read_journal(path):
    """Read an existing journal in a consistent transaction. Never modify it."""
    db = sqlite3.connect(path.resolve().as_uri() + "?mode=ro", uri=True)
    try:
        for phase, wave, seat, key, payload in db.execute(
            "SELECT phase,wave,seat,event,receipt FROM calls ORDER BY rowid"
        ):
            row = json.loads(payload)
            if (row["phase"], row["wave"], row["seat"], row["event"]) != (
                phase,
                wave,
                seat,
                key,
            ):
                raise ValueError("mismatched journal columns")
            yield row
    finally:
        db.close()


def grouped(paths):
    seen = set()
    seats = defaultdict(list)
    for path in paths:
        for row in read_journal(path):
            if row["event"] in seen:
                raise ValueError("duplicate observation")
            seen.add(row["event"])
            seats[row["seat"]].append(row)
    return dict(sorted(seats.items()))


def project_many(rows, start=0):
    for row in rows:
        data = project(row, start)
        yield data
        start = EVENT.unpack_from(data, len(data) - EVENT.size)[0]


def restore(data, priority=None, *, prior=None):
    """Reconstruct the actual learner solely from timeline feedback."""
    from .beat_studio import Memory

    if len(data) % (8 * EVENT.size):
        raise ValueError("incomplete beat exchange")
    mem = Memory() if prior is None else deepcopy(prior)
    revised = False
    previous = -1
    for index, (t, observation, decision, confidence) in enumerate(
        EVENT.iter_unpack(data)
    ):
        if t <= previous or observation >> 52 != 1 or decision >> 44 != 1:
            raise ValueError("invalid beat schema or ordering")
        previous = t
        phase, lamp, arm, beat, seen, note, action, *feedback = (
            decision >> (4 * i) & 15 for i in range(10, -1, -1)
        )
        if (
            phase >= len(PHASES)
            or max(lamp, arm, seen) > 2
            or note > 3
            or beat != index % 8
            or (beat < 7 and (action or any(feedback)))
            or (beat == 7 and action not in (1, 2))
        ):
            raise ValueError("invalid beat decision")
        if prior is not None and PHASES[phase] != "live":
            raise ValueError("only a live wave can extend restored memory")
        if not beat:
            if PHASES[phase] == "harmonics" and not revised:
                # Phase XI's hearing intervention retrained just the fusion arm.
                mem.pulls[:, 2] = 0
                mem.rewards[:, 2] = 0
                revised = True
            call = phase, lamp, arm
            if priority is not None and mem.route(lamp, priority) != arm:
                raise ValueError(f"route drift on call {index // 8}")
        if call != (phase, lamp, arm):
            raise ValueError("route changed during a call")
        predicted = (1.0 + mem.rewards[lamp, arm]) / (2.0 + mem.pulls[lamp, arm])
        if confidence != predicted:
            raise ValueError(f"confidence drift on call {index // 8}")
        if beat == 7 and PHASES[phase] != "transfer":
            mem.credit(lamp, arm, feedback)
    return mem


class Timelines:
    """Per-seat projections. The committed SQLite journal is the recovery source."""

    def __init__(self, binary, directory):
        self.binary = binary
        self.directory = directory
        self.digests = {}

    def run(self, seat, action, data=b"", *options):
        return subprocess.check_output(
            [self.binary, action, "-memory", self.directory, "-seat", seat, *options],
            input=data,
        )

    def sync(self, seat, rows, priority=None):
        raw = b"".join(project_many(rows))
        # Validate the complete decision history before extending a seat.
        restore(raw, priority)
        head = json.loads(self.run(seat, "sync", raw))
        retrieved = self.run(seat, "export")
        if retrieved != raw or head["Events"] * EVENT.size != len(raw):
            raise ValueError("compressed journal replay mismatch")
        self.digests[seat] = sha256(raw)
        return head, restore(retrieved, priority)

    @contextmanager
    def stream(self, seat, head, priority):
        """Verify once and hold the seat lock until all new batches are durable."""
        command = [
            self.binary,
            "stream",
            "-memory",
            self.directory,
            "-seat",
            seat,
            "-head",
            head["Digest"],
            "-batch",
            "8",
        ]
        with subprocess.Popen(
            command, stdin=subprocess.PIPE, stdout=subprocess.PIPE
        ) as proc:

            def read_head():
                line = proc.stdout.readline()
                if not line:
                    raise RuntimeError("timeline writer closed before confirmation")
                return json.loads(line)

            if read_head() != head:
                raise ValueError("writer opened a different timeline")

            def extend(row, prior):
                nonlocal head
                if row["seat"] != seat:
                    raise ValueError("wrong listener")
                data = project(row, head["Last"])
                lamp = row["lamp"]
                if (
                    row["pulls"] != prior.pulls[lamp].tolist()
                    or row["rewards"] != prior.rewards[lamp].tolist()
                ):
                    raise ValueError("route state diverged before append")
                # Advance only a copy until the writer confirms fsync.
                updated = restore(data, priority, prior=prior)
                proc.stdin.write(data)
                proc.stdin.flush()
                result = read_head()
                if (
                    result["Events"] != head["Events"] + 8
                    or result["Blocks"] != head["Blocks"] + 1
                    or result["Last"]
                    != EVENT.unpack_from(data, len(data) - EVENT.size)[0]
                    or result["Digest"] == head["Digest"]
                ):
                    raise ValueError("missing or reordered sensory update")
                self.digests[seat].update(data)
                head = result
                return head, updated

            yield extend
        if proc.returncode:
            raise subprocess.CalledProcessError(proc.returncode, command)

    def verified_export(self, seat):
        data = self.run(seat, "export")
        if sha256(data).digest() != self.digests[seat].digest():
            raise ValueError("durable history differs from the accepted beats")
        return data


def exercise(bench, live, timelines):
    """Matched replays. Swap route statistics only. Keep every listener's own bank."""
    from .beat_studio import Listener, Memory, verdict

    n = len(bench.names)
    archive = [
        restore(timelines.verified_export(name)[: 92 * 8 * EVENT.size], bank.priority)
        for name, bank in zip(bench.names, bench.banks, strict=True)
    ]
    panels = [deepcopy(archive[k:] + archive[:k]) for k in range(n)]
    panels.append([Memory() for _ in archive])
    exact = [[0] * n for _ in panels]
    verdicts = [0] * len(panels)
    totals = {"calls": len(live), "different_routes": 0, "warm_only": 0, "cold_only": 0}

    class Arm:
        def __init__(self, arm):
            self.arm = arm

        def route(self, lamp, priority):
            return self.arm

    for row in live:
        i = bench.names.index(row["seat"])
        bank = bench.banks[i]
        lamp = row["lamp"]
        packets = row["frames"]
        outputs = {}
        matches = []
        for j, panel in enumerate(panels):
            mem = panel[i]
            arm = mem.route(lamp, bank.priority)
            if arm not in outputs:
                listener = Listener(bank, Arm(arm), packets[0]["tokens"])
                for part in packets[1:9]:
                    listener.hear(tuple(part["tokens"]))
                thought = listener.finish(tuple(packets[9]["tokens"]))
                _, visual, *music = thought
                seen = BRIEFS[visual]
                notes = "".join(NOTES[k] for k in music)
                outputs[arm] = seen, notes, verdict(thought)
            seen, notes, choice = outputs[arm]
            if j == 0 and (arm, seen, notes, bool(choice)) != (
                row["model"],
                row["seen"],
                row["heard"],
                row["confirm"],
            ):
                raise ValueError(
                    "restored listener disagrees with its recorded decision"
                )
            if j == n:
                totals["different_routes"] += int(arm != row["model"])
            correct = seen == row["brief"] and notes == row["score"]
            matches.append(correct)
            exact[j][i] += int(correct)
            verdicts[j] += int(choice == row["valid"])
            mem.credit(
                lamp,
                arm,
                (
                    int(row["valid"]),
                    int(seen == row["brief"]),
                    sum(a == b for a, b in zip(notes, row["score"], strict=True)),
                    int(choice == row["valid"]),
                ),
            )
        totals["warm_only"] += int(matches[0] and not matches[-1])
        totals["cold_only"] += int(matches[-1] and not matches[0])
    return dict(
        **totals,
        warm_exact=sum(exact[0]),
        cold_exact=sum(exact[-1]),
        warm_verdict=verdicts[0],
        cold_verdict=verdicts[-1],
        rotated_exact=[sum(x) for x in exact[1:n]],
        rotated_verdict=verdicts[1:n],
        seats_ahead_of_cold=sum(
            a > b for a, b in zip(exact[0], exact[-1], strict=True)
        ),
        seats_ahead_of_rotated_mean=sum(
            own * (n - 1) > sum(x[i] for x in exact[1:n])
            for i, own in enumerate(exact[0])
        ),
    )


def stimulus(seat, wave):
    """Deterministic fresh paired scenes on a separate random stream."""
    import numpy as np

    from .beat_studio import scene
    from .beat_workshop import _options

    pair = wave // 2
    rng = np.random.default_rng([120001, seat, pair])
    correct = int(rng.integers(3))
    notes = _options(BRIEFS[correct])
    score = notes[int(rng.integers(len(notes)))]
    flip = int(rng.integers(2))
    alternate = (correct + int(rng.integers(1, 3))) % 3
    brief = BRIEFS[correct if wave % 2 == flip else alternate]
    return scene(seat, brief, score, (seat + pair) % 3, 10000 + pair)


def run(args):
    from concurrent.futures import ThreadPoolExecutor

    from .beat_stream import Bench, Journal

    base = args.history
    paths = [base / sub / "calls.sqlite" for sub in ("main", "revised")]
    manifest = dict(
        line.split("  ", 1)[::-1]
        for line in (base / "SHA256SUMS").read_text().splitlines()
    )
    for path in paths:
        if (
            sha256(path.read_bytes()).hexdigest()
            != manifest[str(path.relative_to(base))]
        ):
            raise ValueError("private history changed")
    args.out.mkdir(mode=0o700, parents=True, exist_ok=True)
    bench = Bench(
        args.archive, base / "handoff.json", args.bridge, args.out, revised=True
    )
    timelines = Timelines(args.faritime, args.out / "timelines")
    live = args.out / "calls.sqlite"
    log = Journal(live)
    try:
        history = grouped([*paths, live])
        if set(history) != set(bench.names):
            raise ValueError("unexpected cohort")
        live_rows = log.read()
        n = len(bench.names)
        completed, extra = divmod(len(live_rows), n)
        if extra or any(
            (r["phase"], r["wave"], r["seat"]) != ("live", j // n, bench.names[j % n])
            for j, r in enumerate(live_rows)
        ):
            raise ValueError("partial or unordered live wave")
        if any(len(rows) != 92 + completed for rows in history.values()):
            raise ValueError("unexpected number of calls")
        heads = {}

        for i, name in enumerate(bench.names):
            heads[name], bench.memories[i] = timelines.sync(
                name, history[name], bench.banks[i].priority
            )

        del history, live_rows
        print(f"Restored {n} listeners after {completed} live waves", flush=True)
        with ThreadPoolExecutor(max_workers=n) as pool, ExitStack() as writers:
            streams = {}
            if completed < args.waves:
                for name, bank in zip(bench.names, bench.banks, strict=True):
                    streams[name] = writers.enter_context(
                        timelines.stream(name, heads[name], bank.priority)
                    )
            for wave in range(completed, args.waves):
                items = [stimulus(i, wave) for i in range(n)]
                # Durably commit one complete wave first. An interrupted mirror
                # catches up on the next invocation without repeating the calls.
                rows = bench.wave(pool, log, "live", wave, items, update=False)
                for i, row in enumerate(rows):
                    name = bench.names[i]
                    if row["seat"] != name:
                        raise ValueError("unordered live return")
                    heads[name], bench.memories[i] = streams[name](
                        row, bench.memories[i]
                    )
        live_rows = log.read()
        result = {
            "seats": n,
            "live_waves": len(live_rows) // n,
            "events": sum(h["Events"] for h in heads.values()),
            "bytes": sum(h["FileBytes"] for h in heads.values()),
            "payload_bytes": sum(h["PayloadBytes"] for h in heads.values()),
            "heads": heads,
            "control": exercise(bench, live_rows, timelines),
        }
        dest = args.out / "report.json"
        temp = dest.with_suffix(".tmp")
        temp.write_text(json.dumps(result, indent=2, sort_keys=True) + "\n")
        temp.replace(dest)
        print(json.dumps({k: v for k, v in result.items() if k != "heads"}))
    finally:
        log.close()


def main():
    import fcntl

    parser = argparse.ArgumentParser(description=__doc__)
    for key in ("archive", "history", "bridge", "faritime", "out"):
        parser.add_argument("--" + key, type=Path, required=True)
    parser.add_argument("--waves", type=int, default=0, help="total desired live waves")
    args = parser.parse_args()
    if args.waves < 0:
        parser.error("waves must be nonnegative")
    os.umask(0o077)
    args.out.mkdir(mode=0o700, parents=True, exist_ok=True)
    with (args.out / ".writer").open("a") as lock:
        fcntl.flock(lock, fcntl.LOCK_EX | fcntl.LOCK_NB)
        run(args)


if __name__ == "__main__":
    main()
