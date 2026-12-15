"""Phase IV. Discrete cross-layer retrieval within speaker, action and topic."""

import argparse
import json
import os
from collections import defaultdict
from hashlib import sha256
from pathlib import Path

import numpy as np

from .speech import require, verify_bundle
from .transport import circuit

SEEDS = tuple(range(6100, 6105))
STEPS = 600


def unit(x):
    return x / np.maximum(np.linalg.norm(x, axis=-1, keepdims=True), 1e-7)


def quartets(owners, labels):
    groups = defaultdict(list)
    for i, (owner, pair) in enumerate(zip(owners, labels)):
        groups[(int(owner), *map(int, pair))].append(i)
    rng = np.random.default_rng(917)
    slate = []
    for group in groups.values():
        rng.shuffle(group)
        for k in range(0, len(group) - 3, 4):
            slate.append(group[k : k + 4])
    return np.array(slate, dtype=int).reshape(-1, 4)


def score(queries, candidates, groups):
    # The network can never see an index. The diagonal is used only for scoring.
    matrix = unit(queries[groups]) @ unit(candidates[groups]).transpose(0, 2, 1)
    require(np.isfinite(matrix).all(), "nonfinite scores")
    win = matrix == matrix.max(-1, keepdims=True)
    credit = win / win.sum(-1, keepdims=True)
    return np.diagonal(credit, axis1=-2, axis2=-1).mean(1)


def interval(values, owners):
    """Cross the trained-seed and speaker bootstrap axes."""
    keys = np.unique(owners)
    group = np.array([values[:, owners == k].sum(1) for k in keys])
    n = np.array([(owners == k).sum() for k in keys])
    rng = np.random.default_rng(6105)
    i = rng.integers(len(keys), size=(10000, len(keys)))
    j = rng.integers(values.shape[0], size=(10000, values.shape[0]))
    total = np.take_along_axis(group[i].sum(1), j, axis=1).mean(1)
    return np.quantile(total / n[i].sum(1), [0.025, 0.975]).tolist()


def views(h):
    require(
        h.shape[1:] == (4, 4, 192) and np.isfinite(h).all(), "invalid hidden states"
    )
    return h[:, 0, 3], h[:, 3, 3], h[:, 2, 2]


def features(root, fresh):
    verify_bundle(root)
    with np.load(root / "states.npz") as d:
        require(
            np.array_equal(d["train"], np.arange(1993) < 1468), "wrong training cut"
        )
        old = views(d["hidden"][d["train"]])
    with np.load(fresh) as d:
        idx = np.isin(d["rounds"], range(33, 38))
        require(set(d["rounds"][idx]) == set(range(33, 38)), "wrong held-out cut")
        new = views(d["hidden"][idx])
        authors, labels = d["owners"][idx], d["labels"][idx]
    stats = [(x.mean(0), np.maximum(x.std(0), 1e-5)) for x in old]

    def transform(data):
        return tuple(
            np.clip((x - mu) / sd, -5, 5).astype(np.float32)
            for x, (mu, sd) in zip(data, stats)
        )

    return transform(old), transform(new), authors, labels, np.array(stats)


def onehot(ids):
    return np.eye(16, dtype=np.float32)[ids].reshape(len(ids), 48)


def ridge(words, target, test):
    x = onehot(words).astype(np.float64)
    w = np.linalg.solve(x.T @ x + 5 * np.eye(48), x.T @ target)
    return onehot(test) @ w


def make_model():
    import mlx.core as mx
    from mlx import nn

    class Game(nn.Module):
        def __init__(self):
            super().__init__()

            def tower(dim, final):
                return nn.Sequential(
                    nn.Linear(dim, 768),
                    nn.GELU(),
                    nn.Linear(768, 512),
                    nn.GELU(),
                    nn.Linear(512, final),
                )

            self.sender = tower(192, 48)
            self.receiver = tower(48, 96)
            self.candidate = tower(192, 96)

        def send(self, x):
            return self.sender(x).reshape(-1, 3, 16)

        def __call__(self, x, y, temp, noise):
            scores = self.send(x)
            soft = mx.softmax(
                (scores + noise * mx.random.gumbel(scores.shape)) / temp, axis=-1
            )
            hard = mx.eye(16)[soft.argmax(-1)]
            discrete = soft + mx.stop_gradient(hard - soft)
            r = self.receiver(discrete.reshape(-1, 48))
            v = self.candidate(y)

            def norm(q):
                return q * mx.rsqrt((q * q).sum(-1, keepdims=True) + 1e-7)

            similarity = 14 * (norm(r) @ norm(v).T)
            label = mx.arange(x.shape[0])
            loss = (
                nn.losses.cross_entropy(similarity, label).mean()
                + nn.losses.cross_entropy(similarity.T, label).mean()
            ) / 2
            freq = soft.mean(0)
            return loss + 0.1 * (freq * mx.log(freq + 1e-7)).sum(-1).mean()

    return Game()


def fit(train, seed, path):
    import mlx.core as mx
    import mlx.optimizers as optim
    from mlx import nn
    from mlx.utils import tree_flatten

    x, y = (mx.array(z) for z in train[:2])
    rng = np.random.default_rng(seed)
    mx.random.seed(seed)
    model = make_model()
    optimiz = optim.AdamW(learning_rate=0.001, weight_decay=0.01)
    grad = nn.value_and_grad(model, lambda net, i, t, b: net(x[i], y[i], t, b))
    for step in range(STEPS):
        i = mx.array(rng.choice(len(x), 128, replace=False), dtype=mx.int32)
        progress = step / (STEPS - 1)
        loss, g = grad(model, i, 1 - 0.6 * progress, 0.5 * (1 - progress))
        g, _ = optim.clip_grad_norm(g, 1.0)
        optimiz.update(model, g)
        mx.eval(model.parameters(), optimiz.state, loss)
    require(np.isfinite(loss.item()), "training diverged")
    model.save_weights(str(path))
    return sum(v.size for _, v in tree_flatten(model.parameters()))


def deliver(words, owners, groups, pin):
    out = np.zeros_like(words)
    ids = groups.ravel()
    frames, roots = 0, set()
    for i in np.unique(owners[ids]):
        with circuit(pin, f"seat-{i}", f"seat-{(i + 1) % 23}") as ch:
            for q in ids[owners[ids] == i]:
                receipt = ch.send("a", "say", words[q].tolist())
                out[q] = ch.read(receipt).tokens
            frames += ch.count
            roots.add(ch.root)
    require(
        len(roots) == len(np.unique(owners[ids]))
        and frames == len(ids)
        and np.array_equal(words[ids], out[ids]),
        "delivery mismatch",
    )
    return out, frames, len(roots)


def run(root, fresh, out, transfer):
    import mlx.core as mx

    os.umask(0o077)
    check = json.loads(transfer.read_text())
    require(
        check["passed"]
        and check["sources"]["fresh"] == sha256(fresh.read_bytes()).hexdigest(),
        "need passed transfer on this archive",
    )
    require(
        not any((d / ".git").exists() for d in out.resolve().parents),
        "private results only",
    )
    out.mkdir(parents=True, exist_ok=False)
    train, test, owners, labels, scales = features(root, fresh)
    q = quartets(owners, labels)
    families = owners[q[:, 0]]
    require(
        len(q) >= 12 and len(np.unique(families)) >= 6, "insufficient matched families"
    )
    np.savez_compressed(out / "design.npz", quartets=q, owners=owners, scales=scales)
    fits = []
    for seed in SEEDS:
        path = out / f"model-{seed}.safetensors"
        size = fit(train, seed, path)
        fits.append((path, sha256(path.read_bytes()).hexdigest()))
        print("fitted", seed, size, flush=True)
    scores, control, aux, collisions = [], [], [], []
    frames = sessions = 0
    for seed, (path, digest) in zip(SEEDS, fits):
        model = make_model()
        model.load_weights(str(path))
        model.eval()

        def speak(x, model=model):
            return np.array(model.send(mx.array(x)).argmax(-1), dtype=np.int64)

        early, local = speak(train[0]), speak(test[0])
        received, n, t = deliver(local, owners, q, digest)
        frames += n
        sessions += t
        z = np.array(model.receiver(mx.array(onehot(received))))
        candidate = np.array(model.candidate(mx.array(test[1])))
        scores.append(score(z, candidate, q))
        aux.append(score(ridge(early, train[2], received), test[2], q))
        proj = np.random.default_rng(seed).normal(size=(192, 48))

        def random_word(x, proj=proj):
            return (x @ proj).reshape(-1, 3, 16).argmax(-1)

        baseline = ridge(random_word(train[0]), train[1], random_word(test[0]))
        control.append(score(baseline, test[1], q))
        collisions.append(sum(len(set(map(tuple, local[group]))) < 4 for group in q))
        np.savez_compressed(
            out / f"messages-{seed}.npz",
            symbols=local,
            receiver=z[q],
            options=candidate[q],
        )
    results = np.stack(scores)
    lo, hi = interval(results - 0.25, families)
    report = {
        "passed": bool(results.mean() >= 0.35 and lo > 0),
        "total": len(owners),
        "matched": q.size,
        "groups": len(q),
        "speakers": len(np.unique(families)),
        "seeds": list(SEEDS),
        "parameters_per_fit": size,
        "frames": frames,
        "sessions": sessions,
        "retrieval": float(results.mean()),
        "by_seed": results.mean(1).tolist(),
        "shuffle": 0.25,
        "gain_interval_95": [lo, hi],
        "random_projection": float(np.mean(control)),
        "gain_vs_projection_95": interval(results - np.stack(control), families),
        "auxiliary": float(np.mean(aux)),
        "auxiliary_gain_95": interval(np.stack(aux) - 0.25, families),
        "quartets_with_collision": collisions,
    }
    (out / "evidence.json").write_text(json.dumps(report, indent=2))
    return report


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    for opt in ("study", "fresh", "out", "transfer"):
        ap.add_argument("--" + opt, required=True, type=Path)
    args = ap.parse_args()
    print(json.dumps(run(args.study, args.fresh, args.out, args.transfer)))
