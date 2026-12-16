"""Read-only replay and paired Phase XI controls. All documents stay local."""

import argparse
import base64
import json
import os
import sqlite3
from collections import Counter, defaultdict
from hashlib import sha256
from pathlib import Path

import numpy as np

from .beat_audit import audit
from .beat_senses import measure
from .beat_stream import Bench
from .beat_studio import ARMS, Listener, Memory, capture, decode, schedule
from .beat_view import write_page
from .beat_workshop import BRIEFS, NOTES, settle, valid
from .instruments import png, wav


def read_log(path):
    db = sqlite3.connect(path.resolve().as_uri() + "?mode=ro", uri=True)
    try:
        return [
            json.loads(r)
            for (r,) in db.execute("SELECT receipt FROM calls ORDER BY rowid")
        ]
    finally:
        db.close()


def require(ok):
    if not ok:
        raise ValueError("reconstruction or calibration mismatch")


def reconstruct(bank, memory, scale, row, blocks):
    f = row["frames"]
    require(tuple(f[0]["tokens"]) == scale)
    live = Listener(bank, memory, scale)
    x = []
    for frame, block in zip(f[1:9], blocks, strict=True):
        word = frame["tokens"]
        require([scale[d] for d in measure(*block)] == word)
        live.hear(word)
        x.append(decode(scale, word)[1])
    require(list(live.finish(f[9]["tokens"])) == f[10]["tokens"])
    require(live.prefix == row["prefix"] and live.lamp == row["lamp"])
    require(bank.ids[live.arm] == row["model_id"])
    require(
        row["pulls"] == memory.pulls[live.lamp].tolist()
        and row["rewards"] == memory.rewards[live.lamp].tolist()
    )
    return x


def infer(bank, arm, x):
    sight, sound = bank.predict(arm, x)
    seen = BRIEFS[int(sight.sum(axis=0).argmax())]
    heard = "".join(NOTES[n] for n in sound.argmax(axis=1))
    return seen, heard, valid(seen, heard)


def controls(bench, rows):
    n = len(bench.names)
    plans = [schedule(i) for i in range(n)]
    pooled = Memory()
    groups = defaultdict(list)
    counts = defaultdict(Counter)
    sounds = {}
    gaps = []
    for t in range(44):
        wave = rows[t * n : (t + 1) * n]
        for i, r in enumerate(wave):
            b, mem = bench.banks[i], bench.memories[i]
            lamp, arm = r["lamp"], r["model"]
            item = plans[i][t]
            require(
                (item.brief, item.score, item.lamp, item.clip)
                == (r["brief"], r["score"], lamp, r["clip"])
            )
            blocks = [capture(item, i, k) for k in range(8)]
            sound = sha256(b"".join(pcm.tobytes() for _, pcm in blocks)).hexdigest()
            if sound in sounds:
                require(sounds[sound] == (i, item.clip, not r["valid"]))
                del sounds[sound]
            else:
                sounds[sound] = (i, item.clip, r["valid"])
            x = reconstruct(b, mem, bench.scales[(i + t % 22 + 1) % n], r, blocks)
            outputs = [infer(b, a, x) for a in range(3)]
            require(outputs[arm] == (r["seen"], r["heard"], r["confirm"]))
            # Fixed fusion heads isolate their respective modalities. Train simple verdict
            # tables on the first pass only, breaking ties by withholding confirmation.
            v, a, _ = outputs[2]
            keys = {
                "vision_only": v,
                "sound_only": tuple(valid(br, a) for br in BRIEFS),
                "lamp_only": lamp,
            }
            if t < 22:
                for label, key in keys.items():
                    counts[label, key][r["valid"]] += 1
                continue
            for label, key in keys.items():
                table = counts[label, key]
                groups[label].append(
                    {"verdict": int((table[True] > table[False]) == r["valid"])}
                )

            # Take the nearest preceding exposure count in the same lamp.
            # Rotate ties by seat. No outcomes from this wave are available yet.
            count = sum(r["pulls"])

            def gap(j, lamp=lamp, count=count):
                return abs(int(bench.memories[j].pulls[lamp].sum()) - count)

            j = min(((i + offset) % n for offset in range(1, n)), key=gap)
            gaps.append(gap(j))
            choices = {
                "personal": arm,
                "reset": int(b.priority[0]),
                "peer": bench.memories[j].route(lamp, b.priority),
                "pooled": pooled.route(lamp, b.priority),
                **{label: k for k, label in enumerate(ARMS)},
            }
            for label, k in choices.items():
                seen, heard, confirm = outputs[k]
                groups[label].append(
                    {
                        "joint": int(seen == r["brief"] and heard == r["score"]),
                        "sight": int(seen == r["brief"]),
                        "music": int(heard == r["score"]),
                        "notes": sum(
                            u == v for u, v in zip(heard, r["score"], strict=True)
                        )
                        / 8,
                        "verdict": int(confirm == r["valid"]),
                        "false_confirm": int(confirm and not r["valid"]),
                        "false_dispute": int(not confirm and r["valid"]),
                    }
                )
        for mem, r in zip(bench.memories, wave, strict=True):
            for m in (mem, pooled):
                m.credit(r["lamp"], r["model"], r["frames"][-1]["tokens"])
    require(not sounds)
    return groups, Counter(gaps)


def compare(groups):
    # Cluster bootstrap by listener, retaining both performances of each pair.
    draws = np.random.default_rng(110002).integers(23, size=(10000, 23))

    def column(group, key):
        return np.array([v[key] for v in groups[group]]).reshape(22, 23)

    stats = {}
    for g, items in groups.items():
        entry = {key: float(column(g, key).mean()) for key in items[0]}
        for key in ("joint", "verdict"):
            if key not in entry or g == "personal":
                continue
            delta = (column("personal", key) - column(g, key)).mean(axis=0)
            entry[key + "_diff"] = float(delta.mean())
            entry[key + "_ci95"] = np.percentile(
                delta[draws].mean(axis=1), [2.5, 97.5]
            ).tolist()
        stats[g] = entry
    return stats


def timing(rows):
    def quant(x):
        return np.round(np.percentile(x, [50, 95, 100]), 3).tolist()

    t = np.array([r["times_ms"] for r in rows])
    return {
        "capture_to_action_ms": quant([r["action_ms"] for r in rows]),
        "last_sample_to_action_ms": quant([r["latency_ms"] for r in rows]),
        "first_sample_to_action_ms": quant(
            [r["action_ms"] - r["times_ms"][0][0] for r in rows]
        ),
        "sample_to_receipt_ms": quant(t[:, :, 1] - t[:, :, 0]),
        "inference_ms": quant(t[:, :, 2] - t[:, :, 1]),
        "late_beats": int((t[:, :, 2] > (np.arange(8) + 2) * 125).sum()),
    }


def total(seats):
    return {k: sum(s[k] for s in seats) for k in seats[0] if type(seats[0][k]) is int}


def summary(bench, rows, groups, gaps, ledger):
    tests = rows[506:]
    report = {
        "pin": bench.pin,
        "transactions": len(rows),
        "frames": sum(len(r["frames"]) for r in rows),
        "models": len({r["model_id"] for r in rows}),
        "test": len(tests),
        "controls": compare(groups),
        "test_arms": [sum(r["model"] == k for r in tests) for k in range(3)],
        "peer_exposure_gap": dict(gaps),
        "timing": timing(tests),
        "all_timing": timing(rows),
        "shadow": total(ledger["seats"]),
    }
    for seat in ledger["seats"]:
        part = [r for r in tests if r["seat"] == seat["name"]]
        seat["perception"] = {
            "offered": list(ARMS),
            "chosen": [sum(r["model"] == a for r in part) for a in range(3)],
            "exact": sum(
                r["heard"] == r["score"] and r["seen"] == r["brief"] for r in part
            ),
            "correct": sum(r["confirm"] == r["valid"] for r in part),
            "trials": len(part),
        }
    report["models_used_per_listener"] = dict(
        Counter(sum(c > 0 for c in s["perception"]["chosen"]) for s in ledger["seats"])
    )
    return report


def recording(i, scene, wave):
    def enc(x):
        return base64.b64encode(x).decode("ascii")

    blocks = [capture(scene, i, k) for k in range(8)]
    return {
        "wave": wave,
        "frames": [enc(png(rgb)) for rgb, _ in blocks],
        "wav": enc(wav(np.concatenate([pcm for _, pcm in blocks]) / 32767)),
    }


def media_for(names, rows):
    media = {}
    for i, name in enumerate(names):
        item = next(r for r in rows if r["seat"] == name and r["settled"])
        wave = item["wave"]
        media[name] = recording(i, schedule(i)[22 + wave], wave)
    return media


def save(path, data):
    with path.open("x") as f:
        json.dump(data, f, allow_nan=False, indent=2)
        f.write("\n")


def check_models(bench):
    with np.load(bench.out / "models.npz", allow_pickle=False) as z:
        require(str(z["pin"]) == bench.pin)
        for i, b in enumerate(bench.banks):
            require(
                np.array_equal(z[f"h{i}"], b.hidden)
                and np.array_equal(z[f"order{i}"], b.priority)
            )
            require(np.array_equal(z[f"scale{i}"], bench.scales[i]))
            for k, (v, a) in enumerate(b.weights):
                require(
                    np.array_equal(v, z[f"v{i}_{k}"])
                    and np.array_equal(a, z[f"a{i}_{k}"])
                )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    for key in ("archive", "handoff", "bridge", "run", "out"):
        parser.add_argument("--" + key, type=Path, required=True)
    args = parser.parse_args()
    os.umask(0o077)
    bench = Bench(args.archive, args.handoff, args.bridge, args.run)
    rows = read_log(args.run / "calls.sqlite")
    audit(rows, bench.names)
    check_models(bench)
    groups, gaps = controls(bench, rows)
    compact = [
        {k: v for k, v in r.items() if k not in ("frames", "times_ms")}
        for r in rows[506:]
    ]
    ledger = settle(compact, bench.names, bench.snapshot)
    report = summary(bench, rows, groups, gaps, ledger)
    args.out.mkdir(mode=0o700)
    save(args.out / "summary.json", report)
    save(args.out / "ledger.json", ledger)
    save(
        args.out / "comparison.json",
        {
            "schema": "fari-xi/shadow-v1",
            "pin": bench.pin,
            "source_checkpoint": json.loads(args.handoff.read_bytes())["checkpoint"],
            "description": "Separate 22-wave generated sensory trial. Mechanical repairs. The peer fields are the four-round workshop comparison only.",
            "seats": ledger["seats"],
        },
    )
    write_page(
        args.out / "listen.html",
        ledger["events"],
        ledger["seats"],
        media_for(bench.names, ledger["events"]),
    )
    print("Verified every sensory packet, prefix, model choice, reward and audio pair.")


if __name__ == "__main__":
    main()
