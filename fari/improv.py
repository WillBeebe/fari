"""Phase IX. No feature labels or segmentation reach a learner."""

import argparse
from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256
from itertools import combinations
from pathlib import Path

import numpy as np
from tokenizers import Tokenizer

from tokenizer.notation import DIGITS

from .crossing import HOME, read, save
from .inquiry import ask, listen
from .motif import learn, sing
from .sensors import project
from .soundings import EXAM, TRAIN, sketch, stimulus
from .teaching import NOTATION, frame
from .transport import circuit

SEEDS = (91001, 91002, 91003)
SEATS = 23
PAIRS = list(combinations(range(SEATS), 2))
LINKS = [link for i, j in PAIRS for link in ((i, j), (j, i))]
MENU = 32
BUDGET = 16
OPTIONS = 8


def word_stream(words):
    """One length nibble per word. The digit meanings are local to each producer."""
    result = []
    for word in words:
        if not 1 <= len(word) <= 5 or any(not 0 <= x < 16 for x in word):
            raise ValueError("invalid production")
        result.extend([len(word), *word])
    return np.asarray(result, int)


def parse(stream, n):
    words = []
    i = 0
    if (
        stream.ndim != 1
        or stream.dtype.kind not in "iu"
        or (stream < 0).any()
        or (stream > 15).any()
    ):
        raise ValueError("invalid stream")
    while i < len(stream):
        size = int(stream[i])
        if not 1 <= size <= 5 or i + size >= len(stream):
            raise ValueError("missing glyphs")
        words.append(tuple(map(int, stream[i + 1 : i + 1 + size])))
        i += 1 + size
    if len(words) != n:
        raise ValueError("wrong number of words")
    return words


def counts(words):
    return np.asarray([np.bincount(word, minlength=16) for word in words])


def unit(a):
    return a / np.maximum(1e-9, np.linalg.norm(a, axis=-1, keepdims=True))


def observations(seed, seat, held=False):
    rng = np.random.default_rng([seed, seat, 9, int(held)])
    return np.stack(
        [
            sketch(*stimulus(HOME[seat], scene, rng.integers(2**31)))
            for scene in (EXAM if held else TRAIN)
        ]
    )


def calibrate(raw, rng):
    # All channels get the same treatment. Never use test statistics.
    lo = raw.min(0)
    gain = rng.uniform(0.87, 1.13, len(lo)) / np.maximum(raw.max(0) - lo, 4)
    return lo, gain, rng.permutation(len(lo))


def observe(raw, lo, gain, order):
    return unit((np.maximum(0, raw.astype(float) - lo) * gain)[..., order])


def fit_speaker(raw, glyphs, seed, seat):
    rng = np.random.default_rng([seed, seat, 11])
    lo, gain, perm = calibrate(raw, rng)
    x = observe(raw, lo, gain, perm)
    priors = unit(glyphs - glyphs.mean(0))
    initial = np.exp(
        np.clip(priors @ rng.normal(size=(glyphs.shape[1], x.shape[1])), -4, 4)
    )
    examples = rng.permutation(len(x))
    atoms = learn(x[examples], initial)
    return {
        "lo": lo,
        "gain": gain,
        "perm": perm,
        "atoms": atoms,
        "raw": raw,
        "initial": initial,
        "examples": examples,
    }


def features(artist, raw):
    return observe(raw, artist["lo"], artist["gain"], artist["perm"])


def speak(artist, raw):
    return sing(features(artist, raw), artist["atoms"])


def prepare(folder, seed, study=None, replay=False):
    if not replay:
        folder.mkdir(mode=0o700)
    starts = []
    orders = []
    for seat in range(SEATS):
        if study:
            glyphs = project(study, seat, list(DIGITS))
        else:
            glyphs = np.random.default_rng([seat, 888]).normal(size=(16, 192))
        model = fit_speaker(observations(seed, seat), glyphs, seed, seat)
        starts.append(model.pop("initial"))
        orders.append(model.pop("examples"))
        if replay:
            old = read(folder / f"player-{seat}.npz")
            for key in model:
                np.testing.assert_array_equal(model[key], old[key])
            continue
        save(
            folder / f"player-{seat}.npz",
            **model,
            seat=seat,
            seed=seed,
            synthetic=study is None,
        )

    save(folder / "starts.npz", initial=starts, examples=orders)


def load(folder):
    artists = [read(folder / f"player-{i}.npz") for i in range(SEATS)]
    seed = int(artists[0]["seed"])
    h = sha256(b"Fari/9/word")
    for i, artist in enumerate(artists):
        if (
            int(artist["seat"]) != i
            or int(artist["seed"]) != seed
            or artist["synthetic"] != artists[0]["synthetic"]
        ):
            raise ValueError("mixed cohort")
        for key in sorted(artist):
            h.update(artist[key].tobytes())
    return artists, seed, h.hexdigest()


def request(ch, tok, side, stream, examples, active):
    menu, ref = frame(ch, tok, side, "say", stream)
    bag = counts(parse(menu, MENU))
    peer = "b" if side == "a" else "a"
    asked = []
    evidence = []
    for t in range(BUDGET):
        n = ask(bag, asked) if active else t
        question, cite = frame(ch, tok, peer, "which", np.array(divmod(n, 16)), ref)
        row = 16 * int(question[0]) + int(question[1])
        if not 0 <= row < MENU:
            raise ValueError("invalid question")
        card, _ = frame(ch, tok, side, "clarify", examples[row], cite)
        asked.append(n)
        evidence.append(card)
    return {"menu": bag, "asked": asked, "reply": evidence}


def archive(folder, stage, pairs, pin):
    rows = [row for p in pairs for row in p[2]]
    if len(rows) != len(LINKS):
        raise ValueError("incomplete pair set")
    save(
        folder / (stage + ".npz"),
        pin=pin,
        links=LINKS,
        frames=[p[0] for p in pairs],
        roots=[p[1] for p in pairs],
        **{k: np.array([r[k] for r in rows]) for k in rows[0]},
    )


def exchange(folder, workers):
    artists, seed, pin = load(folder)
    words = [speak(a, a["raw"]) for a in artists]

    def contact(link):
        a, b = link
        tok = Tokenizer.from_file(str(NOTATION))
        rows = []
        with circuit(pin, str(a), str(b)) as ch:
            for src, dst, side in ((a, b, "a"), (b, a, "b")):
                ix = np.random.default_rng([seed, src, dst, 23]).permutation(
                    len(TRAIN)
                )[:MENU]
                stream = word_stream([words[src][i] for i in ix])
                examples = artists[src]["raw"][ix]
                live = request(ch, tok, side, stream, examples, True)
                control = request(ch, tok, side, stream, examples, False)
                if not np.array_equal(live["menu"], control["menu"]):
                    raise ValueError("different catalogues")
                rows.append(
                    {
                        "menu": live["menu"],
                        "asked": [live["asked"], control["asked"]],
                        "reply": [live["reply"], control["reply"]],
                    }
                )
            if ch.count != 4 * (1 + 2 * BUDGET):
                raise ValueError("missing frames")
            return ch.count, ch.root, rows

    with ThreadPoolExecutor(workers) as pool:
        archive(folder, "lessons", list(pool.map(contact, PAIRS)), pin)


def choices(seed, a, b):
    # Only the examiner has the target positions and the hidden event indices.
    rng = np.random.default_rng([seed, a, b, 71])
    exam = rng.permutation(len(EXAM))
    sets = []
    for target in exam:
        pool = np.delete(np.arange(len(EXAM)), target)
        candidates = np.r_[target, rng.choice(pool, OPTIONS - 1, replace=False)]
        sets.append(rng.permutation(candidates))
    return exam, np.stack(sets)


def guess(bag, aligned, test, candidates):
    prediction = unit(listen(bag, aligned, test))
    return np.einsum("nd,nkd->nk", prediction, candidates).argmax(1)


def lesson_data(lessons, i, arm, listener):
    asked = lessons["asked"][i, arm]
    return lessons["menu"][i, asked], features(listener, lessons["reply"][i, arm])


def exam(folder, workers):
    artists, seed, pin = load(folder)
    lessons = read(folder / "lessons.npz")
    if str(lessons["pin"]) != pin or not np.array_equal(lessons["links"], LINKS):
        raise ValueError("different lessons")
    stamp = sha256(bytes.fromhex(pin) + lessons["roots"].tobytes()).hexdigest()
    held = [observations(seed, i, True) for i in range(SEATS)]
    views = [features(a, x) for a, x in zip(artists, held, strict=True)]
    words = [speak(a, x) for a, x in zip(artists, held, strict=True)]

    def play(indexed):
        index, (a, b) = indexed
        tok = Tokenizer.from_file(str(NOTATION))
        rows = []
        with circuit(stamp, str(a), str(b)) as ch:
            for j, (src, dst, side, peer) in enumerate(
                ((a, b, "a", "b"), (b, a, "b", "a"))
            ):
                ix, options = choices(seed, src, dst)
                stream = word_stream([words[src][k] for k in ix])
                signal, ref = frame(ch, tok, side, "say", stream)
                test = counts(parse(signal, len(EXAM)))
                decisions = []
                for arm in (0, 1):
                    x, y = lesson_data(lessons, 2 * index + j, arm, artists[dst])
                    predicted = guess(x, y, test, views[dst][options])
                    answer, _ = frame(ch, tok, peer, "echo", predicted, ref)
                    decisions.append(answer)
                rows.append({"heard": test, "answers": decisions})
            if ch.count != 6:
                raise ValueError("missing exams")
            return ch.count, ch.root, rows

    with ThreadPoolExecutor(workers) as pool:
        archive(folder, "exam", list(pool.map(play, enumerate(PAIRS))), stamp)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", choices=("prepare", "exchange", "exam"))
    parser.add_argument("folder", type=Path)
    parser.add_argument("--workers", type=int, default=4)
    parser.add_argument("--seed", type=int, default=SEEDS[0])
    group = parser.add_mutually_exclusive_group()
    group.add_argument("--study", type=Path)
    group.add_argument("--demo", action="store_true")
    args = parser.parse_args()
    if args.stage == "prepare":
        if not args.study and not args.demo:
            parser.error("provide --study or --demo")
        prepare(args.folder, args.seed, args.study)
    else:
        {"exchange": exchange, "exam": exam}[args.stage](args.folder, args.workers)


if __name__ == "__main__":
    main()
