"""Phase X hearing trials and a bounded replay of the original postcard choices."""

import json
from concurrent.futures import ThreadPoolExecutor
from time import monotonic_ns

import numpy as np

from .hearing import capture
from .improv import (
    LINKS,
    SEATS,
    counts,
    features,
    frame,
    guess,
    lesson_data,
    parse,
    read,
    speak,
    word_stream,
)
from .improv_detail import rank
from .pulse import Playback, tokenizer
from .recognition import digest, verified
from .soundings import EXAM, HELD, SCENES
from .transport import circuit

SEED = 101001
TARGETS = np.flatnonzero(HELD)
ROOMS = ("quiet", "tone")
ROUTES = ("raw", "filtered")


def frozen(out, stamp):
    state = read(out / "routes.npz")
    winners, scores = state["winners"], state["margins"]
    if (
        str(state["stamp"]) != stamp
        or winners.shape != (2, SEATS)
        or winners.dtype.kind not in "iu"
        or scores.shape != (2, SEATS, 2)
        or not np.isfinite(scores).all()
        or not np.array_equal(winners, scores[..., 1] - scores[..., 0] > 1e-9)
    ):
        raise ValueError("inconsistent hearing choices")
    raw, filtered = scores.mean(axis=(0, 1))
    return winners, int(filtered - raw > 1e-9)


def questions(src, dst):
    # Match order across rooms, shuffle every question's alternatives separately.
    rng = np.random.default_rng([SEED, src, dst, 101])
    order = rng.permutation(len(EXAM))
    return order, np.stack([rng.permutation(len(SCENES)) for _ in order])


def gallery(artist, seat):
    # Only the sender is in the experimental room. Each listener has a clean
    # gallery in its own style, rendered independently of both sender takes.
    clean, _, _ = capture(SEED, seat, SCENES, room=0, stream=2)
    return features(artist, clean)


def produce(artist, seat, room, winner):
    _, raw, filtered = capture(SEED, seat, EXAM, room, stream=1)
    selected = (raw, filtered)[winner]
    vision, audio = selected.copy(), selected.copy()
    vision[:, 16:] = 0
    audio[:, :16] = 0
    return {
        "raw": speak(artist, raw),
        "filtered": speak(artist, filtered),
        "vision": speak(artist, vision),
        "audio": speak(artist, audio),
    }


def evaluate(ch, tok, words, winner, pooled, order, options, lesson, views):
    chosen = [words[ROUTES[winner]][i] for i in order]
    wire, event = frame(ch, tok, "a", "say", word_stream(chosen))
    heard = counts(parse(wire, len(order)))
    candidates = views[options]
    targets = TARGETS[order]
    indices = np.arange(len(order))

    def decode(bag):
        slots = guess(*lesson, bag, candidates)
        return options[indices, slots]

    primary = decode(heard)
    hits = {"selected": int((primary == targets).sum())}
    hits["shifted"] = int((decode(np.roll(heard, 1, axis=0)) == targets).sum())
    for key, route in words.items():
        predicted = decode(counts([route[i] for i in order]))
        hits[key] = int((predicted == targets).sum())
    hits["pooled"] = hits[ROUTES[pooled]]
    return {
        "event": event,
        "root": ch.root,
        "correct": hits,
        "features": (SCENES[primary] == SCENES[targets]).sum(0).tolist(),
    }


def hear(names, artists, lessons, views, winners, pooled, pin):
    words = [
        [produce(a, i, room, winners[room, i]) for i, a in enumerate(artists)]
        for room in range(2)
    ]

    def contact(indexed):
        index, (src, dst) = indexed
        lesson = lesson_data(lessons, index, 0, artists[dst])
        order, options = questions(src, dst)
        tok = tokenizer()
        with circuit(pin, names[src], names[dst]) as ch:
            results = {
                name: evaluate(
                    ch,
                    tok,
                    words[k][src],
                    winners[k, src],
                    pooled,
                    order,
                    options,
                    lesson,
                    views[dst],
                )
                for k, name in enumerate(ROOMS)
            }
            if ch.count != len(ROOMS):
                raise ValueError("incomplete hearing link")
            return {"from": names[src], "to": names[dst], "frames": ch.count, **results}

    with ThreadPoolExecutor(max_workers=4) as pool:
        links = list(pool.map(contact, enumerate(LINKS)))
    summary = {"pooled": ROUTES[pooled], "frames": sum(x["frames"] for x in links)}
    for k, room in enumerate(ROOMS):
        rows = [x[room] for x in links]
        summary[room] = {
            "n": len(links) * len(EXAM),
            "filtered_seats": int(winners[k].sum()),
            "correct": {
                key: sum(x["correct"][key] for x in rows) for key in rows[0]["correct"]
            },
            "features": dict(
                zip(
                    ("light", "melody", "rhythm"),
                    np.sum([x["features"] for x in rows], axis=0).tolist(),
                    strict=True,
                )
            ),
        }
    return {"summary": summary, "routes": winners.tolist(), "links": links}


def elapsed(start):
    return (monotonic_ns() - start) / 1e6


class Receipts:
    """Preserve the IDs of all six frames, including cancel and abstention."""

    def __init__(self, channel):
        self.send_frame = channel.send
        self.read = channel.read
        self.ids = []

    def send(self, *args, **kwargs):
        ident = self.send_frame(*args, **kwargs)
        self.ids.append(ident)
        return ident


def replay(ch, tok, word, lesson, gallery):
    log = Receipts(ch)
    player = Playback(log, tok, len(gallery))
    inference = []

    def decide(received):
        start = monotonic_ns()
        choice, margin = rank(*lesson, counts([received]), gallery[None])
        inference.append(elapsed(start))
        return int(choice[0]) if margin[0] > 1e-10 else None

    if player.push(0, (), decide) is not None or player.actions or inference:
        raise ValueError("canceled action")
    start = monotonic_ns()
    action = player.push(1, word, decide)
    duration = elapsed(start)
    try:
        player.push(1, word, decide)
    except ValueError:
        pass
    else:
        raise ValueError("duplicate accepted")
    if (
        ch.count != 6
        or len(inference) != 1
        or len(player.actions) != int(action is not None)
    ):
        raise ValueError("unexpected event history")
    labels = ("abandoned", "cancel", "header", "event", "reply", "ack")
    return {
        "slot": action.choice if action else None,
        "receipts": dict(zip(labels, log.ids, strict=True)),
        "root": ch.root,
        "frames": ch.count,
        "elapsed_ms": duration,
        "inference_ms": inference[0],
        "transport_and_framing_ms": duration - inference[0],
    }


def play(names, cards, artists, lessons, views, winners, pin):
    rows = []
    tok = tokenizer()
    for src, (dst, sent) in enumerate(cards):
        rng = np.random.default_rng([SEED, src, dst, 102])
        order = rng.permutation(len(SCENES))
        lesson = lesson_data(lessons, LINKS.index((src, dst)), 0, artists[dst])
        winner = winners[1, src]
        start = monotonic_ns()
        takes = capture(SEED, src, SCENES[[sent]], 1, stream=1)
        capture_ms = elapsed(start)
        start = monotonic_ns()
        word = speak(artists[src], takes[1 + winner])[0]
        encode_ms = elapsed(start)
        with circuit(pin, names[src], names[dst]) as ch:
            row = replay(ch, tok, word, lesson, views[dst][order])
        row.update(
            {
                "from": names[src],
                "to": names[dst],
                "sent": sent,
                "word": word,
                "decoded": None if row["slot"] is None else int(order[row["slot"]]),
                "route": ROUTES[winner],
                "capture_ms": capture_ms,
                "encode_ms": encode_ms,
            }
        )
        rows.append(row)
    return {
        "summary": {
            "n": len(rows),
            "correct": sum(r["sent"] == r["decoded"] for r in rows),
            "abstentions": sum(r["decoded"] is None for r in rows),
            "frames": sum(r["frames"] for r in rows),
            "canceled": len(rows),
            "duplicates_rejected": len(rows),
        },
        "events": rows,
    }


def trial(root, out, stage):
    dest = out / {"hear": "hearing.json", "play": "play.json"}[stage]
    if dest.exists():
        raise FileExistsError(dest)
    names, cards, artists, lessons, stamp = verified(root)
    winners, pooled = frozen(out, stamp)
    pin = digest(
        bytes.fromhex(stamp),
        winners.tobytes(),
        bytes([pooled]),
        stage.encode(),
        b"music/1",
    )
    views = [gallery(a, i) for i, a in enumerate(artists)]
    if stage == "hear":
        report = hear(names, artists, lessons, views, winners, pooled, pin)
    else:
        report = play(names, cards, artists, lessons, views, winners, pin)
    report.update(seed=SEED, pin=pin)
    with dest.open("x") as f:
        json.dump(report, f, allow_nan=False, separators=(",", ":"))
    print(json.dumps(report["summary"]), flush=True)
