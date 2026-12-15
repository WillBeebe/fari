"""Phase V. Three independent endpoints with a fixed schedule and byte-verified lessons."""

import argparse
import json
import os
from collections import defaultdict
from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256
from pathlib import Path

import numpy as np

from .lightbox import observe, scene, worlds
from .speech import require
from .transport import circuit

SEED = 50223
SPLIT = 32
NOTATION = Path(__file__).resolve().parent.parent / "tokenizer" / "tokenizer.json"


def prepare(table, roles, key):
    a, b, _ = roles
    left, right, target = scene(key)
    sensors = table["emissions"]
    rngs = [np.random.default_rng([key, n]) for n in range(1, 5)]
    x = observe(sensors[a], [0, 1, 2], left, rngs[0])
    z = observe(sensors[b], [3, 4, 5], right, rngs[1])
    # The held outcomes stay with the offline scorer, never on a teacher link.
    lamp_a = observe(sensors[a], [6, 8], target[:, [0, 2]], rngs[2])
    lamp_b = observe(sensors[b], [7], target[:, 1:2], rngs[3])
    final = np.column_stack([lamp_a[:, 0], lamp_b[:, 0], lamp_a[:, 1]])
    gold = np.stack([table["anchors"][p, k + 6] for k, p in enumerate((a, b, a))])
    payload = (
        (x[:SPLIT], lamp_a[:SPLIT], x[SPLIT:]),
        (z[:SPLIT], lamp_b[:SPLIT], z[SPLIT:]),
    )
    return payload, (final[SPLIT:], target[SPLIT:], gold, left, right)


def learner(glyphs, x_train, y_train, x_test, degree=2):
    """C's only inputs are a local glyph space and received symbol arrays."""
    require(
        x_train.shape[0] == len(y_train)
        and x_train.shape[1] == x_test.shape[1]
        and y_train.shape[1] == 3,
        "unaligned lessons",
    )
    require(
        all(
            a.dtype.kind in "iu" and a.size and a.min() >= 0 and a.max() < 16
            for a in (x_train, y_train, x_test)
        ),
        "invalid symbol",
    )
    features = glyphs[np.vstack([x_train, x_test])]
    # Each position uses its own centered vocabulary. No glyph ID arithmetic.
    features = features - features[: len(x_train)].mean(axis=0)
    scales = np.sqrt(np.mean(np.sum(features[: len(x_train)] ** 2, axis=-1), axis=0))
    features = features / np.maximum(scales[None, :, None], 1.0e-5)
    flat = features.reshape(len(features), -1)
    kernel = (1 + flat @ flat[: len(x_train)].T / x_train.shape[1]) ** degree
    answer = np.eye(16)[y_train].reshape(len(x_train), -1)
    weights = np.linalg.solve(
        kernel[: len(x_train)] + 0.025 * np.eye(len(x_train)), answer
    )
    return (kernel[len(x_train) :] @ weights).reshape(-1, 3, 16).argmax(-1)


def unpack(batch):
    a, b = batch
    x = np.column_stack([a[0], b[0]])
    y = np.column_stack([a[1][:, 0], b[1][:, 0], a[1][:, 1]])
    query = np.column_stack([a[2], b[2]])
    return x, y, query


def predict(glyphs, delivery):
    return learner(glyphs, *unpack(delivery))


def frame(ch, tokenizer, sender, kind, block, cite=None):
    from tokenizer.notation import spell, unspell

    raw = block.ravel().tolist()
    source = spell(kind, raw)
    parsed, values = unspell(tokenizer.encode(source).ids)
    require(parsed == kind and list(values) == raw, "notation altered payload")
    ref = ch.send(sender, parsed, values, reply_to=cite)
    row = ch.read(ref)
    require(
        row.kind == kind and row.reply_to == cite and row.sender == sender,
        "wrong reference",
    )
    # The estimator receives only this fresh, receiver-side copy.
    return np.array(row.tokens, dtype=np.int64).reshape(block.shape), ref


def dispatch(plan, pin, returning=False, workers=3):
    """Multiplex four rotations per pair. The schedule is independent of event values."""
    groups = defaultdict(list)
    for world, (a, b, c) in enumerate(worlds()):
        for role, t in enumerate((a, b)):
            src, dst = (c, t) if returning else (t, c)
            groups[tuple(sorted([src, dst]))].append((world, role, src))

    def one(item):
        from tokenizers import Tokenizer

        (i, j), entries = item
        tok = Tokenizer.from_file(str(NOTATION))
        rows = []
        with circuit(pin, f"seat-{i}", f"seat-{j}") as ch:
            for n, role, src in entries:
                side = "a" if src == i else "b"
                if returning:
                    values, _ = frame(ch, tok, side, "say", plan[n])
                else:
                    train, lamps, query = plan[n][role]
                    lessons, prev = frame(ch, tok, side, "teach", train)
                    seen, prev = frame(ch, tok, side, "teach", lamps, prev)
                    test, _ = frame(ch, tok, side, "say", query, prev)
                    values = (lessons, seen, test)
                rows.append((n, role, values))
            return ch.count, ch.root, rows

    require(
        len(groups) == 253 and all(len(g) == 4 for g in groups.values()), "missing pair"
    )
    results = [[None, None] for _ in plan]
    roots = set()
    frames = 0
    with ThreadPoolExecutor(workers) as pool:
        for count, root, rows in pool.map(one, sorted(groups.items())):
            require(root and root not in roots, "root missing or repeated")
            frames += count
            roots.add(root)
            for n, role, data in rows:
                require(results[n][role] is None, "duplicate delivery")
                results[n][role] = data
            if len(roots) % 50 == 0:
                print(
                    "return" if returning else "teach", len(roots), frames, flush=True
                )
    require(frames == len(plan) * 2 * (1 if returning else 3), "frame count")
    return results, {
        "frames": frames,
        "sessions": len(roots),
        "roots": sha256("".join(sorted(roots)).encode()).hexdigest(),
    }


def load_table(path):
    with np.load(path, allow_pickle=False) as blob:
        table = dict(blob)
    for k, shape in (
        ("glyphs", (23, 16, 192)),
        ("anchors", (23, 9, 2)),
        ("emissions", (23, 9, 2, 8)),
    ):
        require(
            table[k].shape == shape and np.isfinite(table[k]).all(), "bad calibration"
        )
    return table


def pin_inputs(path):
    return sha256(
        b"fari/lightbox/1"
        + SEED.to_bytes(4, "big")
        + path.read_bytes()
        + NOTATION.read_bytes()
        + Path(__file__).read_bytes()
    ).hexdigest()


def run(path, out, workers=3):
    os.umask(0o077)
    require(
        not any((p / ".git").exists() for p in out.resolve().parents),
        "use private output",
    )
    out.mkdir(mode=0o700, parents=True, exist_ok=False)
    table = load_table(path)
    roles = list(worlds())
    # Deliberately discard the scorer's arrays here. Regenerate only after both returns.
    forecasts = [prepare(table, role, SEED + n)[0] for n, role in enumerate(roles)]
    pin = pin_inputs(path)
    batches, outward = dispatch(forecasts, pin, workers=workers)
    glyphs = table["glyphs"]
    answers = np.stack(
        [
            predict(glyphs[c], delivery)
            for (_, _, c), delivery in zip(roles, batches, strict=True)
        ]
    )
    proposal = sha256(answers.tobytes()).hexdigest()
    stamp = sha256((pin + outward["roots"] + proposal).encode()).hexdigest()
    returned, inward = dispatch(answers, stamp, returning=True, workers=workers)
    require(
        all(
            np.array_equal(p, r)
            for p, rs in zip(answers, returned, strict=True)
            for r in rs
        ),
        "inconsistent forecasts",
    )
    pathout = out / "received.npz"
    np.savez_compressed(
        pathout,
        **{
            f"block{k}": np.stack(col)
            for k, col in enumerate(
                zip(*(unpack(batch) for batch in batches), strict=True)
            )
        },
        predictions=answers,
    )
    receipt = {
        "binding": pin,
        "forecast": proposal,
        "sensors": sha256(path.read_bytes()).hexdigest(),
        "received": sha256(pathout.read_bytes()).hexdigest(),
        "teach": outward,
        "replies": inward,
    }
    (out / "receipt.json").write_text(json.dumps(receipt, indent=2))
    print(json.dumps(receipt))


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--sensors", required=True, type=Path)
    ap.add_argument("--out", required=True, type=Path)
    ap.add_argument("--workers", type=int, choices=range(1, 7), default=3)
    a = ap.parse_args()
    run(a.sensors, a.out, a.workers)
