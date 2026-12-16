"""Phase X. A local experiment over a private Phase IX archive. No home writes."""

import argparse
import json
import os
from hashlib import sha256
from itertools import permutations
from pathlib import Path

import numpy as np

from .film_memory import FILMS, direct, gallery
from .hearing import calibrate
from .improv import (
    LINKS,
    SEATS,
    counts,
    features,
    learn,
    load,
    read,
    save,
    unit,
)
from .improv import calibrate as scale
from .motif import sing
from .pulse import Playback, deliver, tokenizer
from .transport import circuit


def digest(*parts):
    h = sha256(b"Fari/X/1")
    for part in parts:
        h.update(len(part).to_bytes(8, "big"))
        h.update(part)
    return h.hexdigest()


def verified(root):
    # A local integrity check against the existing private Phase IX manifest.
    hashes = {
        p: h
        for h, p in (
            line.split("  ", 1)
            for line in (root / "SHA256SUMS").read_text().splitlines()
        )
    }
    needed = [f"91001/player-{i}.npz" for i in range(SEATS)]
    needed += ["91001/lessons.npz", "91001/starts.npz"]
    needed += [f"films/{n}/beat-{k:03d}.mp4" for n in FILMS for k in range(2)]
    files = sorted(root.glob("postcards/*-delivery.json"))
    if len(files) != SEATS:
        raise ValueError("missing private choices")
    needed += ["postcards/" + p.name for p in files]
    for rel in needed:
        if (
            rel not in hashes
            or sha256((root / rel).read_bytes()).hexdigest() != hashes[rel]
        ):
            raise ValueError("changed input")
    names = [p.name.removesuffix("-delivery.json") for p in files]
    cards = []
    for i, f in enumerate(files):
        d = json.loads(f.read_bytes())
        if (
            d["from"] != names[i]
            or d["to"] not in names
            or d["to"] == names[i]
            or type(d["sent"]) is not int
            or not 0 <= d["sent"] < 64
        ):
            raise ValueError("invalid postcard")
        cards.append((names.index(d["to"]), d["sent"]))
    trial = root / "91001"
    artists, seed, pin = load(trial)
    lessons = read(trial / "lessons.npz")
    if (
        seed != 91001
        or any(bool(a["synthetic"]) for a in artists)
        or str(lessons["pin"]) != pin
        or not np.array_equal(lessons["links"], LINKS)
    ):
        raise ValueError("Phase IX evidence mismatch")
    stamp = digest(
        bytes.fromhex(pin),
        lessons["roots"].tobytes(),
        json.dumps(names).encode(),
        *(bytes.fromhex(hashes[p]) for p in sorted(needed)),
    )
    return names, cards, artists, lessons, stamp


def prepare(root, out):
    names, _, _, _, stamp = verified(root)
    out.mkdir(mode=0o700)
    # Only previous training events can affect the new route choice.
    routes = [[calibrate(101001, i, room) for i in range(SEATS)] for room in range(2)]
    winners = np.array([[c for c, _ in group] for group in routes])
    margins = np.array([[v for _, v in group] for group in routes])
    save(out / "routes.npz", stamp=stamp, winners=winners, margins=margins)
    data = gallery(root / "films")
    save(out / "takes.npz", data=data, stamp=stamp)
    starts = read(root / "91001" / "starts.npz")["initial"]
    if starts.shape != (23, 16, 88):
        raise ValueError("unexpected projections")
    for i in range(len(names)):
        # No information about probe distributions reaches this fit.
        raw = data[0].reshape(15, 80)
        rng = np.random.default_rng([101002, i])
        lo, gain, perm = scale(raw, rng)
        state = {"lo": lo, "gain": gain, "perm": perm}
        atoms = learn(
            features(state, raw)[rng.permutation(len(raw))], starts[i, :, :80]
        )
        save(out / f"eye-{i}.npz", **state, atoms=atoms, stamp=stamp, seat=i)
    print("Frozen hearing choices and film dictionaries", flush=True)


def recognize(ref, word):
    if not word:
        return None
    scores = (unit(counts([word])) @ unit(counts(ref)).T)[0]
    best = int(scores.argmax())
    if scores[best] <= 0 or scores[best] - np.delete(scores, best).max() <= 1e-10:
        return None
    return best


def names_for(state, materials):
    obs = features(state, materials)
    return [
        w if x.any() and v.any() else ()
        for w, x, v in zip(sing(obs, state["atoms"]), materials, obs, strict=True)
    ]


def films(root, out):
    names, _, _, _, stamp = verified(root)
    cache = read(out / "takes.npz")
    if str(cache["stamp"]) != stamp:
        raise ValueError("different clips")
    data = cache["data"]
    raw = direct(data)
    material = np.rint(data.mean(axis=2)).astype(int)
    report = []
    tok = tokenizer()
    for i, src in enumerate(names):
        state = read(out / f"eye-{i}.npz")
        if str(state["stamp"]) != stamp or int(state["seat"]) != i:
            raise ValueError("different model")
        enrollment, query = [names_for(state, m) for m in material]
        if not all(enrollment):
            raise ValueError("missing enrollment")
        dst = names[(i + 1) % SEATS]
        pin = digest(bytes.fromhex(stamp), state["atoms"].tobytes(), b"film/1")
        rng = np.random.default_rng([101003, i])
        order = rng.permutation(5)
        predictions = [-1] * 5
        shifted = [-1] * 5
        with circuit(pin, src, dst) as ch:
            # Paired presentation of the gallery; the learner sees only slot order.
            ref = [deliver(ch, tok, "a", "teach", enrollment[j]).tokens for j in order]
            player = Playback(ch, tok, 5)
            for tick, j in enumerate(rng.permutation(5)):
                action = player.push(
                    tick, query[j], lambda w, ref=ref: recognize(ref, w)
                )
                if action is not None:
                    predictions[j] = int(order[action.choice])
                other = recognize(ref[1:] + ref[:1], query[j])
                if other is not None:
                    shifted[j] = int(order[other])
            report.append(
                {
                    "speaker": src,
                    "peer": dst,
                    "enrollment": enrollment,
                    "query": query,
                    "predictions": predictions,
                    "shifted": shifted,
                    "frames": ch.count,
                    "root": ch.root,
                }
            )
    predictions = np.array([row["predictions"] for row in report])
    correct = int((predictions == np.arange(5)).sum())
    null = [int((predictions == p).sum()) for p in permutations(range(5))]
    result = {
        "gallery": FILMS,
        "direct": raw,
        "compressed": {
            "matches": correct,
            "null_ge": sum(k >= correct for k in null),
            "shifted": int(
                (np.array([row["shifted"] for row in report]) == np.arange(5)).sum()
            ),
            "abstentions": int((predictions < 0).sum()),
            "by_film": (predictions == np.arange(5)).sum(0).tolist(),
        },
        "links": report,
    }
    with (out / "mirrors.json").open("x") as f:
        json.dump(result, f)
    print(json.dumps({k: v for k, v in result.items() if k != "links"}))


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("stage", choices=["prepare", "films", "hear", "play"])
    ap.add_argument("root", type=Path)
    ap.add_argument("out", type=Path)
    a = ap.parse_args()
    os.umask(0o077)
    if a.stage == "prepare":
        prepare(a.root, a.out)
    elif a.stage == "films":
        films(a.root, a.out)
    else:
        from .hearing_trial import trial

        trial(a.root, a.out, a.stage)


if __name__ == "__main__":
    main()
