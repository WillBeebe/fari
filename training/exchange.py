"""Local peer teaching and scoring. Only three integer IDs reach a listener."""

import json
import sys
import time
from collections import Counter, defaultdict
from itertools import combinations
from pathlib import Path

import mlx.core as mx
import mlx.optimizers as optim
import numpy as np
from language import SEED, SLOTS, SYMBOLS, N, digest, directory, onehot
from mlx import nn
from mlx.utils import tree_flatten

sys.path.insert(0, str(Path(__file__).resolve().parents[1]))
from fari.transport import circuit

# A seeded ring leaves six partners per home out of peer teaching in both directions.
RANK = np.random.default_rng(SEED + 3).permutation(N)


def held(a, b):
    return bool(min((RANK[a] - RANK[b]) % N, (RANK[b] - RANK[a]) % N) <= 3)


def schedule(owner, train):
    rng = np.random.default_rng(SEED + 4)
    visits = defaultdict(list)
    for i in range(N):
        partners = rng.permutation([j for j in range(N) if not held(i, j)])
        for k, q in enumerate(rng.permutation(np.flatnonzero(train & (owner == i)))):
            for step in range(5):
                visits[i, int(partners[(k * 5 + step) % len(partners)])].append(int(q))
    return visits


def transfer(wire, side, tokens, kind="say", reply_to=None):
    """Verify delivery before passing the receiver's three symbols to inference."""
    ids = [int(i) for i in tokens]
    if len(ids) != SLOTS or any(i < 0 or i >= SYMBOLS for i in ids):
        raise ValueError("invalid utterance")
    ident = wire.send(side, kind, ids, reply_to=reply_to)
    frame = wire.read(ident)
    if frame.tokens != tuple(ids) or frame.kind != kind or frame.sender != side:
        raise ValueError("unexpected frame")
    return frame


def circuit_pairs(pin, stage, teach=False):
    root = directory()
    summaries = []
    start = time.monotonic()
    for a, b in combinations(range(N), 2):
        if teach and held(a, b):
            continue
        with circuit(pin, f"seat-{a}", f"seat-{b}") as wire:
            yield a, b, wire
            if not wire.count:
                raise ValueError("empty session")
            summaries.append({"a": a, "b": b, "count": wire.count, "root": wire.root})
    total = sum(v["count"] for v in summaries)
    if len({v["root"] for v in summaries}) != len(summaries):
        raise ValueError("reused session")
    (root / f"{stage}-receipts.json").write_text(json.dumps(summaries))
    print(
        stage,
        len(summaries),
        "circuits",
        total,
        "verified frames",
        round(time.monotonic() - start, 1),
        "s",
    )


class Ear(nn.Module):
    def __init__(self, outputs):
        super().__init__()
        self.inbox = nn.Linear(SLOTS * SYMBOLS, 96)
        self.read = nn.Linear(96, outputs)

    def __call__(self, x):
        return self.read(mx.tanh(self.inbox(x)))


def fit_ear(inputs, teaching, actions, fields):
    net = Ear(actions + fields)
    x = mx.array(onehot(inputs))
    y = mx.array(teaching, dtype=mx.int32)
    opt = optim.AdamW(0.012)

    def loss(model):
        logits = model(x)
        first = nn.losses.cross_entropy(logits[:, :actions], y[:, 0])
        return first.mean() + nn.losses.cross_entropy(
            logits[:, actions:], y[:, 1], reduction="mean"
        )

    grad = nn.value_and_grad(net, loss)
    for _ in range(135):
        _, g = grad(net)
        opt.update(net, g)
        mx.eval(net.parameters(), opt.state)
    return {k: np.array(v) for k, v in tree_flatten(net.parameters())}


def predict(w, inputs, n):
    hidden = np.tanh(onehot(inputs) @ w["inbox.weight"].T + w["inbox.bias"])
    logits = hidden @ w["read.weight"].T + w["read.bias"]
    p = logits[:, :n]
    p = np.exp(p - p.max(axis=1, keepdims=True))
    p /= p.sum(axis=1, keepdims=True)
    readings = np.stack([p.argmax(1), logits[:, n:].argmax(1)], axis=1)
    return readings, p.max(1), hidden


def fit():
    base = directory()
    meta = json.loads((base / "speaker.json").read_text())
    if digest(base, meta["files"]) != meta["pin"]:
        raise ValueError("speaker bundle changed")
    data = np.load(base / "decisions.npz")
    owner, train, codes, labels = (
        data[k] for k in ("owner", "train", "codes", "labels")
    )
    channel = np.load(base / "channel.npz")
    n, f = len(channel["actions"]), len(channel["fields"])
    visits = schedule(owner, train)
    heard = [[] for _ in range(N)]
    for a, b, wire in circuit_pairs(meta["pin"], "teaching", True):
        for i, j, side in ((a, b, "a"), (b, a, "b")):
            for q in visits[i, j]:
                msg = transfer(wire, side, codes[q], "teach").tokens
                # Local supervised feedback follows receipt. Labels never enter
                # the three-symbol channel and aren't used on evaluation rows.
                heard[j].append((msg, tuple(map(int, labels[q]))))
    mx.random.seed(SEED + 19)
    ears, lexicons = [], []
    for i, examples in enumerate(heard):
        received, teachers = zip(*examples)
        w = fit_ear(received, teachers, n, f)
        ears.append(w)
        np.savez(base / f"ear-{i:02}.npz", **w)
        # Each listener may repeat a familiar form for the meaning it inferred.
        forms = defaultdict(Counter)
        for msg, label in examples:
            forms[label][msg] += 1
        lexicons.append({k: v.most_common(1)[0][0] for k, v in forms.items()})
    files = meta["files"] + [f"ear-{i:02}.npz" for i in range(N)]
    pin = digest(base, files)
    print(
        "all ears trained from received messages",
        min(map(len, heard)),
        max(map(len, heard)),
    )
    # Each listener answers in its own preferred symbols. Successful echoes
    # vote for a pronunciation. No test-state labels participate.
    votes = [defaultdict(Counter) for _ in range(N)]
    heard_correct = attempts = 0
    for a, b, wire in circuit_pairs(pin, "echo", True):
        for i, j, s, r in ((a, b, "a", "b"), (b, a, "b", "a")):
            for q in visits[i, j]:
                message = transfer(wire, s, codes[q])
                raw = message.tokens
                reading = tuple(predict(ears[j], [raw], n)[0][0])
                echo = transfer(
                    wire, r, lexicons[j].get(reading, raw), "echo", message.id
                ).tokens
                returned = tuple(predict(ears[i], [echo], n)[0][0])
                attempts += 1
                # The author can check a returned meaning against her own
                # original. The learner never observes the peer's private state.
                if returned == tuple(labels[q]):
                    votes[i][raw][echo] += 1
                    heard_correct += int(reading == returned)
    mappings = []
    for v in votes:
        mappings.append(
            [
                [list(key), list(c.most_common(1)[0][0])]
                for key, c in v.items()
                if c.most_common(1)[0][1] >= 2
            ]
        )
    (base / "conventions.json").write_text(json.dumps(mappings))
    files += ["conventions.json"]
    summary = {
        "pin": digest(base, files),
        "files": files,
        "echoes": attempts,
        "matching": heard_correct,
        "heard": list(map(len, heard)),
    }
    (base / "bundle.json").write_text(json.dumps(summary))
    print("correct echo at both ends", heard_correct, attempts)


if __name__ == "__main__":
    fit()
