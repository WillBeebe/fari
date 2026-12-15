"""Replay frozen Fari teaching and production frames on local Comlink circuits.

    python -m fari.replay --variant dialects --study DIALECT_DIR --out SUMMARY.json

Use a fresh output path. The report contains only aggregate checks and hashes.
The bridge verifies signed delivery. Rebuilding a dictionary from those frames
checks teaching separately from the original study's semantic scores.
"""

import argparse
import json
from collections import defaultdict
from hashlib import sha256
from pathlib import Path
from time import monotonic

import numpy as np

from . import dialects
from .speech import N, require
from .transport import circuit


def _bundle(path, variant, rows):
    # Bind the full pair schedule as well as both frozen artifacts. No paths
    # from the study manifest are ever followed.
    h = sha256(b"fari/replay/v0\0" + variant.encode())
    for name in ("conventions.npz", "test.npz"):
        h.update(sha256((path / name).read_bytes()).digest())
    h.update(json.dumps(rows, sort_keys=True, separators=(",", ":")).encode())
    return h.hexdigest()


def _groups(rows):
    groups, seen = defaultdict(list), set()
    roles = [dialects.roles(i)[:2] for i in range(N)]
    for ix, row in enumerate(rows):
        i, src, dst = row["learner"], row["sender"], row["receiver"]
        require(
            all(type(v) is int and 0 <= v < N for v in (i, src, dst)), "invalid seat"
        )
        teachers, partners = roles[i]
        teach = row["kind"] == "teach" and row["stage"] == "teach"
        test = row["kind"] == "say" and row["stage"] == "test"
        require(
            (teach and src in teachers and dst == i)
            or (test and src == i and dst in partners),
            "unexpected direction",
        )
        require(type(row["event"]) is int and row["event"] >= 0, "invalid event")
        key = (row["stage"], row["event"], src, dst)
        require(key not in seen, "duplicate delivery")
        seen.add(key)
        tokens = row["tokens"]
        require(
            (teach or len(tokens) == 2)
            and all(type(t) is int and 0 <= t < 16 for t in tokens),
            "invalid symbols",
        )
        groups[tuple(sorted((src, dst)))].append((ix, row))
    require(groups, "empty replay")
    return groups


def _deliver(rows, bundle):
    groups = _groups(rows)
    received = [None] * len(rows)
    roots, nodes = set(), set()
    digest = sha256(b"fari/replay/receipts/v0\0" + bytes.fromhex(bundle))
    for (a, b), batch in groups.items():
        with circuit(bundle, f"seat-{a}", f"seat-{b}") as ch:
            for seq, (ix, row) in enumerate(batch, 1):
                side = "a" if row["sender"] == a else "b"
                ident = ch.send(side, row["kind"], row["tokens"])
                frame = ch.read(ident)
                require(
                    frame.id == ident
                    and ident not in nodes
                    and frame.root not in roots
                    and frame.root == ch.root
                    and frame.seq == seq == ch.count
                    and frame.sender == side
                    and frame.kind == row["kind"]
                    and frame.tokens == tuple(row["tokens"])
                    and frame.reply_to is None,
                    "invalid or repeated delivery receipt",
                )
                nodes.add(ident)
                roots.add(frame.root)
                digest.update(
                    ix.to_bytes(8, "big")
                    + bytes.fromhex(ident)
                    + bytes.fromhex(frame.root)
                )
                # Restore original lesson order, with tokens from the receiving handset.
                received[ix] = dict(row, tokens=frame.tokens)
    require(len(rows) == len(nodes) == len(roots), "incomplete replay")
    lessons = sum(r["kind"] == "teach" for r in received)
    return received, {
        "sessions": len(groups),
        "frames": len(rows),
        "demonstrations": lessons,
        "productions": len(rows) - lessons,
        "distinct_roots": len(roots),
        "distinct_nodes": len(nodes),
        "receipts_sha256": digest.hexdigest(),
    }


def _reconstruct_dialects(state, rows):
    learners, counts = state["learners"], state["counts"]
    lessons = defaultdict(list)
    expanded = abstained = 0
    for row in rows:
        i = row["learner"]
        if row["kind"] == "teach":
            x, y, z, tag, suffix = row["tokens"]
            require(z == suffix and tag != dialects.UNKNOWN, "invalid contraction")
            p = 16 * x + y
            require(
                dialects._book(counts[i, row["sender"]])[p] == tag,
                "different teacher rank",
            )
            lessons[i].append((p, tag))
        else:
            tag, _ = row["tokens"]
            book = dialects._book(counts[i, row["receiver"]])
            abstained += int(tag == dialects.UNKNOWN)
            expanded += int(dialects._inverse(book)[tag] >= 0)
    for i in range(N):
        prefixes, tags = np.array(lessons[i], dtype=int).reshape(-1, 2).T
        rebuilt = dialects._adapt(learners[i, 0], prefixes, tags)
        require(np.array_equal(rebuilt, learners[i, 1]), "different taught dictionary")
    return {"reconstructed": N, "expanded": expanded, "abstained": abstained}


def _reconstruct_transfer(state, rows, path):
    from .transfer import ARMS, _learn_map

    students = state["students"]
    resident = state["books"][:, 0]
    reverse = resident.argsort(axis=2)
    decode = state["drop_table"]
    lessons = defaultdict(list)
    with np.load(path / "test.npz", allow_pickle=False) as test:
        expected = test["guess"][:, :, ARMS.index("taught")]
        owners = test["owners"]
    partners = [list(dialects.roles(i)[1]) for i in range(N)]
    matched = 0
    for row in rows:
        i = row["learner"]
        if row["kind"] == "teach":
            x, y, a, b = row["tokens"]
            require(
                (a, b) == (resident[i, 0, x], resident[i, 1, y]), "different local rank"
            )
            lessons[i].append(row["tokens"])
        else:
            a, b = row["tokens"]
            event = row["event"]
            j = partners[i].index(row["receiver"])
            label = decode[16 * reverse[i, 0, a] + reverse[i, 1, b]]
            require(
                owners[event] == i and label == expected[event, j],
                "different receiver prediction",
            )
            matched += 1
    require(matched == expected.size, "incomplete receiver predictions")
    for i in range(N):
        demo = np.asarray(lessons[i], dtype=int).reshape(-1, 4)
        rebuilt = _learn_map(students[i, 0], demo[:, :2], demo[:, 2:])
        require(np.array_equal(rebuilt, students[i, 1]), "different taught dictionary")
    return {"reconstructed": N, "reproduced_predictions": matched}


def run(path, variant, out):
    path, out = Path(path), Path(out)
    if out.exists():
        raise FileExistsError(out)
    if variant == "dialects":
        source = dialects
    elif variant == "transfer":
        from . import transfer as source
    else:
        raise ValueError("unknown replay variant")
    start = monotonic()
    rows = list(source.replay(path))
    bundle = _bundle(path, variant, rows)
    received, summary = _deliver(rows, bundle)
    with np.load(path / "conventions.npz", allow_pickle=False) as state:
        if variant == "dialects":
            summary.update(_reconstruct_dialects(state, received))
        else:
            summary.update(_reconstruct_transfer(state, received, path))
    require(bundle == _bundle(path, variant, rows), "replay inputs changed")
    summary.update(
        variant=variant, bundle_sha256=bundle, seconds=round(monotonic() - start, 3)
    )
    data = json.dumps(summary, indent=2, allow_nan=False).encode() + b"\n"
    dialects._private(out.parent, out.name, lambda f: f.write(data))
    return summary


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--study", type=Path, required=True)
    parser.add_argument("--variant", choices=("dialects", "transfer"), required=True)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    print(json.dumps(run(args.study, args.variant, args.out)))


if __name__ == "__main__":
    main()
