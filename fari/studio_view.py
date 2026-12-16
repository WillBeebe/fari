"""Local Phase IX gallery. No network. Load only the selected original films and postcard recordings."""

import argparse
import json
import re
from base64 import b64encode
from pathlib import Path

import numpy as np

from .crossing import HOME
from .improv import SEATS
from .instruments import png, wav
from .postcards import describe
from .soundings import SCENES, sketch, stimulus


def read(path):
    return json.loads(path.read_text())


def scene(i, n, seed):
    rng = np.random.default_rng([seed, i, 94])
    key = rng.integers(2**31, size=len(SCENES))[n]
    image, pcm = stimulus(HOME[i], SCENES[n], key)
    return [
        describe(sketch(image, pcm)),
        b64encode(png(image)).decode(),
        b64encode(wav(pcm)).decode(),
    ]


def profiles(root, seed):
    mirrors = root / "mirror"
    cards = root / "postcards"
    roster = sorted(p.name.split("-")[0] for p in mirrors.glob("*-first.json"))
    if len(roster) != SEATS or any(
        not re.fullmatch(r"[a-z][a-z0-9]{0,31}", n) for n in roster
    ):
        raise ValueError("different roster")
    profiles = []
    for i, name in enumerate(roster):
        row = {"name": name, "films": []}
        for phase in ("first", "design", "review", "direction", "reaction", "face"):
            path = mirrors / f"{name}-{phase}.json"
            if path.exists():
                record = read(path)
                if record["name"] != name:
                    raise ValueError("different home")
                row[phase] = record["answer"]
        for stage in ("review", "reaction"):
            path = mirrors / f"{name}-{stage}-caption.json"
            if not path.exists():
                continue
            info = read(path)
            rel = info["image"]
            if (
                not re.fullmatch(
                    f"films/{name}/(air(-[0-9]+)?/movie|beat-00[01])\\.mp4", rel
                )
                or not (root / rel).is_file()
            ):
                raise ValueError("invalid private media path")
            row["films"].append(
                {"url": rel, "caption": info["caption"], "reply": row.get(stage, "")}
            )
        if (cards / f"{name}-reply.json").exists():
            source = read(cards / f"{name}.json")
            packet = read(cards / f"{name}-delivery.json")
            reply = read(cards / f"{name}-reply.json")
            dst = packet["to"]
            if (
                dst != reply["name"]
                or packet["from"] != name
                or name != source["source"]
            ):
                raise ValueError("different response")
            row["post"] = {
                "peer": dst,
                "asked": source["answer"],
                "word": packet["word"],
                "off": packet["off_list"],
                "reply": reply["answer"],
                "seen": scene(roster.index(dst), packet["decoded"], seed),
                "sent": scene(i, packet["sent"], seed),
                "exact": packet["sent"] == packet["decoded"],
            }
        profiles.append(row)
    return profiles


def build(root, seed):
    people = profiles(root, seed)
    raw = json.dumps(people, ensure_ascii=False, separators=(",", ":")).replace(
        "<", r"\u003c"
    )
    html = (
        Path(__file__)
        .with_name("studio_view.html")
        .read_text()
        .replace("__PEOPLE__", raw)
    )
    return html


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("root", type=Path)
    parser.add_argument("--seed", type=int, default=91001)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    with args.out.open("x") as f:
        f.write(build(args.root, args.seed))
