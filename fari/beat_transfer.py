"""Exploratory harmonic intervention and anonymized workshop playback."""

import argparse
import json
import os
from concurrent.futures import ThreadPoolExecutor
from copy import deepcopy
from hashlib import sha256
from pathlib import Path

import numpy as np

from .beat_audit import audit, audit_event
from .beat_pairs import contrast
from .beat_report import (
    check_models,
    infer,
    media_for,
    read_log,
    reconstruct,
    recording,
    require,
    save,
    timing,
)
from .beat_stream import Bench, Journal
from .beat_studio import BRIEFS, capture, scene, schedule, valid
from .beat_view import write_page
from .beat_workshop import settle

MANIFEST = "6670d8c11620fe3fc50791dcc39f6136ec16686fe42f9e99abb048d6d63415e1"


def samples(folder):
    raw = (folder / "material-samples.metadata.json").read_bytes()
    require(sha256(raw).hexdigest() == MANIFEST)
    result = []
    for batch in json.loads(raw)["sets"]:
        data = (folder / batch["file"]).read_bytes()
        items = json.loads(data)
        require(
            sha256(data).hexdigest() == batch["sha256"] and len(items) == batch["count"]
        )
        for item in items:
            require(valid(item["brief"], item["score"]))
            result.append((batch["kind"], item["brief"], item["score"]))
    return result


def plans(i, corpus):
    items = schedule(i, passes=3)[44:]
    for changed in (False, True):
        for j, (_, brief, score) in enumerate(corpus):
            if changed:
                brief = BRIEFS[(BRIEFS.index(brief) + 1 + (i + j) % 2) % 3]
                require(not valid(brief, score))
            items.append(scene(i, brief, score, (i + j) % 3, 100 + j))
    return items


def prime(memories, rows, clear):
    for row, mem in zip(rows, memories * 44, strict=True):
        mem.credit(row["lamp"], row["model"], row["frames"][-1]["tokens"])
    if clear:
        for mem in memories:
            mem.pulls[:, 2] = 0
            mem.rewards[:, 2] = 0


def run(bench, plan, history):
    bench.out.mkdir(mode=0o700)
    prime(bench.memories, history, True)
    bench.save_models()
    log = Journal(bench.out / "calls.sqlite")
    try:
        with ThreadPoolExecutor(max_workers=23) as pool:
            for k, items in enumerate(zip(*plan, strict=True)):
                if k < 22:
                    bench.wave(pool, log, "harmonics", k, items)
                else:
                    bench.wave(pool, log, "transfer", k - 22, items, update=False)
    finally:
        log.close()


def metrics(row, seen, heard, confirm):
    return {
        "joint": seen == row["brief"] and heard == row["score"],
        "verdict": confirm == row["valid"],
        "false_confirm": confirm and not row["valid"],
        "false_dispute": not confirm and row["valid"],
    }


def old_result(bank, mem, row, x):
    lamp = row["lamp"]
    k = mem.route(lamp, bank.priority)
    v, a, c = infer(bank, k, x)
    m = metrics(row, v, a, c)
    mem.credit(
        lamp,
        k,
        (
            int(row["valid"]),
            int(v == row["brief"]),
            sum(n == t for n, t in zip(a, row["score"], strict=True)),
            int(m["verdict"]),
        ),
    )
    return m


def counts(rows):
    return {k: sum(r[k] for r in rows) for k in rows[0]}


def paired(new, old):
    def score(rows, key):
        return np.array([r[key] for r in rows]).reshape(22, 23).T

    return {k: contrast(score(new, k), score(old, k)) for k in ("joint", "verdict")}


def assess(bench, old, history, plan, corpus):
    rows = read_log(bench.out / "calls.sqlite")
    require(len(rows) == len(plan[0]) * 23)
    prime(bench.memories, history, True)
    unchanged = deepcopy(old.memories)
    prime(unchanged, history, False)
    prime(old.memories, history, True)
    new, reset, continued = [], [], []
    transfers = {"entries": [], "repairs": []}
    sounds = {}
    past = [{item.score for item in schedule(i, passes=3)} for i in range(23)]
    seen_ids = {f["id"] for r in history for f in r["frames"]}
    for z, r in enumerate(rows):
        t, i = divmod(z, 23)
        wave = t if t < 22 else t - 22
        j = (i + wave % 22 + 1) % 23
        audit_event(r)
        for f in r["frames"]:
            require(f["id"] not in seen_ids)
            seen_ids.add(f["id"])
        require(
            r["phase"] == ("harmonics" if t < 22 else "transfer") and r["wave"] == wave
        )
        require(r["seat"] == bench.names[i] and r["peer"] == bench.names[j])
        item = plan[i][t]
        require(
            (item.brief, item.score, item.lamp, item.clip)
            == (r["brief"], r["score"], r["lamp"], r["clip"])
        )
        blocks = [capture(item, i, k) for k in range(8)]
        digest = sha256(b"".join(pcm.tobytes() for _, pcm in blocks)).hexdigest()
        if digest in sounds:
            require(sounds.pop(digest) == (i, item.clip, not r["valid"]))
        else:
            sounds[digest] = (i, item.clip, r["valid"])
        mem = bench.memories[i]
        x = reconstruct(bench.banks[i], mem, bench.scales[j], r, blocks)
        actual = metrics(r, r["seen"], r["heard"], r["confirm"])
        if t < 22:
            new.append(actual)
            reset.append(old_result(old.banks[i], old.memories[i], r, x))
            continued.append(old_result(old.banks[i], unchanged[i], r, x))
            mem.credit(r["lamp"], r["model"], r["frames"][-1]["tokens"])
        else:
            group = corpus[item.clip - 100][0]
            transfers[group].append(
                actual | {"positive": r["valid"], "score_seen": r["score"] in past[i]}
            )
    require(not sounds)
    return {
        "count": len(new),
        "frames": len(rows) * 13,
        "revised": counts(new),
        "old_reset": counts(reset),
        "old_continued": counts(continued),
        "vs_reset": paired(new, reset),
        "vs_continued": paired(new, continued),
        "timing": timing(rows[:506]),
        "transfer_timing": timing(rows[506:]),
        "transfer": {
            g: counts(part) | {"count": len(part)} for g, part in transfers.items()
        },
        "used": [sum(r["model"] == k for r in rows[:506]) for k in range(3)],
    }


def player(path, bench, history, plan):
    def compact(rows):
        return [
            {k: v for k, v in r.items() if k not in ("frames", "times_ms")}
            for r in rows
        ]

    ledger = settle(compact(history[506:]), bench.names, bench.snapshot)
    rows = read_log(bench.out / "calls.sqlite")
    revised, transfer = {}, {}
    for i, name in enumerate(bench.names):
        revised[name] = recording(i, plan[i][0], 0)
        transfer[name] = recording(i, plan[i][22], 0)
        transfer[name]["pair"] = recording(i, plan[i][35], 13)
        require(transfer[name]["wav"] == transfer[name]["pair"]["wav"])
    write_page(
        path,
        ledger["events"],
        ledger["seats"],
        media_for(bench.names, ledger["events"]),
        [
            {"rows": compact(rows[:506]), "media": revised},
            {"rows": compact(rows[506:]), "media": transfer},
        ],
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for key in ("archive", "handoff", "bridge", "run", "samples", "out"):
        parser.add_argument("--" + key, type=Path, required=True)
    parser.add_argument("--player", type=Path)
    parser.add_argument("--verify-only", action="store_true")
    args = parser.parse_args()
    os.umask(0o077)
    corpus = samples(args.samples)
    plan = [plans(i, corpus) for i in range(23)]
    history = read_log(args.run / "calls.sqlite")

    def revised():
        bench = Bench(args.archive, args.handoff, args.bridge, args.out, revised=True)
        audit(history, bench.names)
        with np.load(args.run / "models.npz", allow_pickle=False) as z:
            require(str(z["pin"]) == bench.pin)
        bench.pin = sha256(
            bytes.fromhex(bench.pin + MANIFEST + history[-1]["root"]) + b"harmonics"
        ).hexdigest()
        return bench

    if not args.verify_only:
        run(revised(), plan, history)
    old = Bench(args.archive, args.handoff, args.bridge, args.run)
    bench = revised()
    check_models(old)
    check_models(bench)
    report = assess(bench, old, history, plan, corpus)
    path = args.out / "summary.json"
    if args.verify_only:
        require(report == json.loads(path.read_bytes()))
    else:
        save(path, report)
    if args.player:
        player(args.player, bench, history, plan)
    print(json.dumps(report))


if __name__ == "__main__":
    main()
