"""Offline sender-side probes of choices already present in frozen personal states."""

import argparse
import hashlib
import json
import os
from pathlib import Path

import numpy as np

from .speech import (
    ACTIONS,
    N,
    Sources,
    listen,
    numbers,
    panels,
    phrase,
    require,
    verify_bundle,
)

SEEDS = (4101, 4102, 4103)
DRAWS, CLUSTER_SEED = 10000, 4104
TEST = (28, 29, 30, 31, 32)
AXES = (len(ACTIONS), 32)
STEPS, BATCH = 400, 128


def sha(path):
    with path.open("rb") as handle:
        return hashlib.file_digest(handle, "sha256").hexdigest()


def inputs(hidden):
    require(hidden.shape[1:] == (4, 4, 192) and np.isfinite(hidden).all(), "bad hidden states")
    return hidden[:, 0, 0], hidden[:, :2, 1].reshape(len(hidden), 384)


def training(root):
    verify_bundle(root)
    with np.load(root / "channel.npz", allow_pickle=False) as ch:
        require(
            tuple(ch["actions"]) == ACTIONS
            and len(ch["fields"]) == 32
            and ch["fields"][-1] == "other",
            "incompatible vocabulary",
        )
    with (
        np.load(root / "decisions.npz", allow_pickle=False) as d,
        np.load(root / "states.npz", allow_pickle=False) as h,
    ):
        mask = d["train"]
        require(
            mask.dtype == np.bool_
            and np.array_equal(mask, np.arange(1993) < 1468)
            and np.array_equal(mask, h["train"])
            and np.array_equal(h["owner"][mask], d["owner"][mask]),
            "bad training split",
        )
        labels = numbers(d["labels"][mask], (1468, 2), 32)
        who = numbers(d["owner"][mask], (1468,), N)
        require((labels[:, 0] < AXES[0]).all() and len(np.unique(who)) == N, "bad training set")
        return inputs(h["hidden"][mask]), labels, who


def fresh(path):
    # Slice the archive before checking values or performing any inference.
    with np.load(path, allow_pickle=False) as f:
        rounds = f["rounds"]
        require(rounds.ndim == 1 and rounds.dtype.kind in "iu", "invalid rounds")
        ix = np.isin(rounds, TEST)
        n = int(ix.sum())
        owners = numbers(f["owners"][ix], (n,), N)
        labels = numbers(f["labels"][ix], (n, 2), 32)
        codes = numbers(f["codes"][ix], (n, 3), 16)
        require((labels[:, 0] < AXES[0]).all(), "unknown act")
        for t in TEST:
            require(len(np.unique(owners[rounds[ix] == t])) == N, "missing round or speaker")
        return inputs(f["hidden"][ix]), Sources(owners, labels, codes)


def design(x, who, personal):
    x = x.astype(np.float64)
    mean = x.mean(0)
    shifts = np.zeros((N, x.shape[1]))
    if personal:
        for i in range(N):
            local = x[who == i]
            shifts[i] = (local - mean).sum(0) / (len(local) + 64)
    centered = x - mean - shifts[who]
    scale = np.maximum(centered.std(0), 1e-5)
    return centered / scale, {"mean": mean, "shift": shifts, "scale": scale}


def model(width, classes):
    from mlx import nn

    return nn.Sequential(
        nn.Linear(width, 384),
        nn.GELU(),
        nn.Dropout(0.15),
        nn.Linear(384, 192),
        nn.GELU(),
        nn.Dropout(0.15),
        nn.Linear(192, classes),
    )


def fit_net(path, x, y, axis, seed):
    import mlx.core as mx
    import mlx.optimizers as optim
    from mlx import nn
    from mlx.utils import tree_flatten

    mx.random.seed(seed)
    rng = np.random.default_rng(seed)
    counts = np.bincount(y, minlength=AXES[axis])
    require(np.all(counts > 0), "missing training target")
    weights = counts[y] ** (-0.5 if axis == 0 else -0.25)
    weights = mx.array(weights / weights.mean(), dtype=mx.float32)
    features = mx.array(x, dtype=mx.float32)
    labels = mx.array(y, dtype=mx.int32)
    net = model(x.shape[1], AXES[axis])
    optimizer = optim.AdamW(learning_rate=0.002, weight_decay=0.01)

    def loss(module, indices):
        logits = module(features[indices])
        error = nn.losses.cross_entropy(logits, labels[indices], reduction="none")
        return (error * weights[indices]).mean()

    value_grad = nn.value_and_grad(net, loss)
    net.train()
    for _ in range(STEPS):
        ix = mx.array(rng.integers(len(y), size=BATCH, dtype=np.int32))
        value, grad = value_grad(net, ix)
        optimizer.update(net, grad)
        mx.eval(net.parameters(), optimizer.state, value)
    require(np.isfinite(value.item()), "nonfinite training loss")
    net.save_weights(str(path))
    return sum(v.size for _, v in tree_flatten(net.parameters()))


def fit(root, out):
    views, y, who = training(root)
    counts = {}
    for axis, view in enumerate(views):
        for name in ("pooled", "personal"):
            z, params = design(view, who, name == "personal")
            if name == "pooled":
                target = np.eye(AXES[axis])[y[:, axis]]
                params["prior"] = target.mean(0)
                params["ridge"] = np.linalg.solve(
                    z.T @ z + 55 * np.eye(z.shape[1]), z.T @ (target - params["prior"])
                )
            np.savez(out / f"{name}-{axis}.npz", **params)
            for seed in SEEDS:
                path = out / f"{name}-{axis}-{seed}.safetensors"
                counts[axis] = fit_net(path, z, y[:, axis], axis, seed)
    metadata = {
        "training_sources": len(y),
        "training_disputes": int((y[:, 0] == ACTIONS.index("dispute")).sum()),
        "seeds": list(SEEDS),
        "steps": STEPS,
        "batch": BATCH,
        "parameters_per_seed": sum(counts.values()),
        "parameters_per_ensemble": sum(counts.values()) * len(SEEDS),
        "rounds": list(TEST),
        "bootstrap_seed": CLUSTER_SEED,
        "draws": DRAWS,
    }
    plan = Path(__file__).resolve().parents[1] / "docs/readouts.md"
    freeze = {
        "design": metadata,
        "code": sha(Path(__file__)),
        "protocol": sha(plan) if plan.is_file() else None,
        "artifacts": {p.name: sha(p) for p in sorted(out.iterdir())},
    }
    (out / "freeze.json").write_text(json.dumps(freeze, indent=2) + "\n")
    return metadata


def predict(views, who, out):
    import mlx.core as mx

    guesses = {"ridge": [], "pooled": [], "personal": []}
    for axis, x in enumerate(views):
        for name in ("pooled", "personal"):
            with np.load(out / f"{name}-{axis}.npz", allow_pickle=False) as params:
                z = (x - params["mean"] - params["shift"][who]) / params["scale"]
                if name == "pooled":
                    logits = z @ params["ridge"] + params["prior"]
                    guesses["ridge"].append(logits.argmax(1))
            net = model(x.shape[1], AXES[axis])
            net.eval()
            ensemble = []
            for seed in SEEDS:
                net.load_weights(str(out / f"{name}-{axis}-{seed}.safetensors"))
                ensemble.append(np.array(net(mx.array(z, dtype=mx.float32))))
            require(np.isfinite(ensemble).all(), "invalid inference")
            guesses[name].append(np.mean(ensemble, axis=0).argmax(1))
    return {name: communicate(np.column_stack(axes)) for name, axes in guesses.items()}


def communicate(pair):
    # One designed 9-bit value per decision. Only predicted indices enter.
    word = pair[:, 0] * 32 + pair[:, 1]
    require(np.all((0 <= word) & (word < 352)), "out-of-vocabulary word")
    recovered = np.column_stack(divmod(word, 32))
    require(np.array_equal(recovered, pair), "codec mismatch")
    return recovered[:, None, :]


def summary(labels, guesses):
    match = labels[:, None, :] == guesses
    joint = match.all(2)
    dispute, confirm = (ACTIONS.index(k) for k in ("dispute", "confirm"))
    actual = labels[:, 0]
    heard = guesses[:, :, 0]
    matrix = np.zeros((AXES[0], AXES[0]), dtype=np.int64)
    np.add.at(matrix, (actual[:, None], heard), 1)
    support = matrix.sum(1)
    present = support > 0
    return {
        "readings": int(joint.size),
        "joint_correct": int(joint.sum()),
        "joint": float(joint.mean()),
        "action": float(match[:, :, 0].mean()),
        "topic": float(match[:, :, 1].mean()),
        "macro_action_present": float(np.mean(matrix.diagonal()[present] / support[present])),
        "dispute_readings": int(support[dispute]),
        "dispute_correct": int(matrix[dispute, dispute]),
        "dispute_as_confirm": int(matrix[dispute, confirm]),
        "confirm_readings": int(support[confirm]),
        "confirm_as_dispute": int(matrix[confirm, dispute]),
    }, joint.mean(1)


def paired(delta, owner):
    sums = np.bincount(owner, weights=delta, minlength=N)
    n = np.bincount(owner, minlength=N)
    samples = np.random.default_rng(CLUSTER_SEED).integers(N, size=(DRAWS, N))
    draws = sums[samples].sum(1) / n[samples].sum(1)
    return {
        "gain_pp": float(delta.mean() * 100),
        "interval95_pp": np.quantile(draws * 100, [0.025, 0.975]).tolist(),
    }


def run(root, fresh_path, out):
    os.umask(0o077)
    require(
        not out.resolve().is_relative_to(root.resolve())
        and not out.resolve().is_relative_to(Path(__file__).resolve().parents[1]),
        "store private weights outside the study and checkout",
    )
    out.mkdir(mode=0o700, exist_ok=False)
    metadata = fit(root, out)
    views, data = fresh(fresh_path)
    guessed = predict(views, data.owners, out)
    table, _ = listen(root, *AXES)
    guessed["original"] = table[phrase(data.codes)[:, None], panels(data)]
    scores, hits = {}, {}
    for name, pred in guessed.items():
        scores[name], hits[name] = summary(data.labels, pred)
    comparisons = {
        "pooled_vs_original": ("pooled", "original"),
        "pooled_vs_ridge": ("pooled", "ridge"),
        "personal_vs_pooled": ("personal", "pooled"),
    }
    report = {
        "design": metadata,
        "sources": len(data.owners),
        "dispute_sources": int((data.labels[:, 0] == ACTIONS.index("dispute")).sum()),
        "scores": scores,
        "paired_joint": {
            k: paired(hits[a] - hits[b], data.owners) for k, (a, b) in comparisons.items()
        },
    }
    (out / "readouts.json").write_text(json.dumps(report, indent=2, allow_nan=False) + "\n")
    return report


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    for flag in ("study", "fresh", "out"):
        parser.add_argument("--" + flag, required=True, type=Path)
    args = parser.parse_args()
    print(json.dumps(run(args.study, args.fresh, args.out), indent=2))
