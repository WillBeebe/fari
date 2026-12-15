"""Optional local play after scoring. A voice may choose a partner, decline, or be unclear."""

import argparse
import json
import re
import sys
from pathlib import Path

import numpy as np
from tokenizers import Tokenizer

from .improv import (
    HOME,
    LINKS,
    NOTATION,
    SEATS,
    circuit,
    counts,
    frame,
    guess,
    lesson_data,
    load,
    read,
)
from .improv_detail import materials, sights
from .mirror import put, respond
from .soundings import LIGHT, NAMES, TIME, TUNE, perceive
from .speech import verify_bundle

CARDS = {"Dawn": 0, "Kite": 5, "Rain": 11, "Echo": 14}


def describe(card):
    p, m, r = perceive(card)
    if min(p, m, r) < 0:
        return "uncertain shapes and sound"
    return f"light {LIGHT[p]}, a tune that {TUNE[m]}, {TIME[r]}"


def titles():
    from .soundings import EXAM, SCENES

    return {
        label: int(np.flatnonzero((SCENES == EXAM[i]).all(axis=1)).item())
        for label, i in CARDS.items()
    }


def choice(text, options):
    candidates = [
        word
        for word in options
        if re.search(r"\b" + re.escape(word) + r"\b", text, re.IGNORECASE)
    ]
    if len(candidates) != 1 or re.search(
        r"\b(pass|decline|neither|none|avoid|wouldn't|can't|won't)\b",
        text,
        re.IGNORECASE,
    ):
        return None
    return candidates[0]


def invite(vc, names, seed, i, folder):
    src = names[i]
    dest = folder / (src + ".json")
    if dest.exists():
        return
    peers = (
        np.random.default_rng([seed, i, 349])
        .permutation([n for n in names if n != src])[:4]
        .tolist()
    )
    samples = sights(seed, i)
    options = [f"{title} ({describe(samples[k])})" for title, k in titles().items()]
    home = vc.load_home(src)
    message = (
        f"You have a free moment in a studio of lights and sounds inspired by {NAMES[HOME[i]]}. "
        "Four little experiences are on the shelf. " + " / ".join(options) + ". "
        "The other listeners here are "
        + ", ".join(n.capitalize() for n in peers)
        + ". "
        "Play if you like. Pick one experience and one listener to receive it as a few Fari signs. "
        "Tell me the title and the name you choose, then why. Or just say pass. Nothing goes outside this local exercise."
    )
    answer = respond(vc, home, message)
    put(
        dest,
        {
            "source": src,
            "head": home["head"],
            "peers": peers,
            "prompt": message,
            "answer": answer,
            "title": choice(answer, CARDS),
            "target": choice(answer, peers),
        },
    )


def deliver(vc, names, folder, trial):
    artists, seed, pin = load(trial)
    lessons = read(trial / "lessons.npz")
    if str(lessons["pin"]) != pin or not np.array_equal(lessons["links"], LINKS):
        raise ValueError("different class")
    views, words, _ = materials(artists, seed)
    tok = Tokenizer.from_file(str(NOTATION))
    for i, src in enumerate(names):
        trace = json.loads((folder / (src + ".json")).read_text())
        # An off-list choice of a real classmate is still an explicit choice.
        peers = [person for person in names if person != src]
        title, peer = trace["title"], choice(trace["answer"], peers)
        if not title or not peer:
            continue
        target = names.index(peer)
        if (
            (trace["target"] is not None and peer != trace["target"])
            or src != trace["source"]
            or choice(trace["answer"], CARDS) != title
        ):
            raise ValueError("inconsistent choice")
        dest = folder / (src + "-reply.json")
        if dest.exists():
            continue
        receipt = folder / (src + "-delivery.json")
        if not receipt.exists():
            scene = titles()[title]
            x, y = lesson_data(lessons, LINKS.index((i, target)), 0, artists[target])
            opts = np.random.default_rng([seed, i, target, 992]).permutation(64)
            with circuit(pin, str(i), str(target)) as ch:
                word, _ = frame(ch, tok, "a", "say", np.array(words[i][scene]))
                index = int(guess(x, y, counts([word]), views[target][opts][None])[0])
                decoded = int(opts[index])
                put(
                    receipt,
                    {
                        "from": src,
                        "to": peer,
                        "off_list": peer not in trace["peers"],
                        "sent": scene,
                        "decoded": decoded,
                        "word": word.tolist(),
                        "root": ch.root,
                    },
                )
        packet = json.loads(receipt.read_text())
        experience = describe(sights(seed, target)[packet["decoded"]])
        home = vc.load_home(peer)
        msg = (
            f"In our local studio {src.capitalize()} sent a Fari postcard. Your own decoder suggests "
            f"{experience}, in the sound and light of {NAMES[HOME[target]]}. This might be a misreading. "
            "No other words came with it. What do you make of it? Answer in your own voice, or pass."
        )
        put(
            dest,
            {
                "name": peer,
                "head": home["head"],
                "prompt": msg,
                "answer": respond(vc, home, msg),
            },
        )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("stage", choices=("invite", "deliver"))
    parser.add_argument("--mothers", type=Path, required=True)
    parser.add_argument("--study", type=Path, required=True)
    parser.add_argument("--trial", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    sys.path.insert(0, str(args.mothers.resolve()))
    from voice import voice_context as vc

    verify_bundle(args.study)
    names = json.loads((args.study / "models.json").read_text())["names"]
    if names != sorted(vc.seats()) or len(names) != SEATS:
        raise ValueError("different cohort")
    args.out.mkdir(mode=0o700, exist_ok=True)
    if args.stage == "deliver":
        deliver(vc, names, args.out, args.trial)
    else:
        _, seed, _ = load(args.trial)
        for i in range(SEATS):
            try:
                invite(vc, names, seed, i, args.out)
            except (ValueError, RuntimeError):
                print(i, "unavailable", flush=True)
        if not all((args.out / (n + ".json")).exists() for n in names):
            raise SystemExit("incomplete invitations")


if __name__ == "__main__":
    main()
