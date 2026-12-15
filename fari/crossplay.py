"""Post-gate crossplay. Test every other personal transformer as a receiver."""

import argparse
import json
import os
from hashlib import sha256
from pathlib import Path

import numpy as np

from .evidence import SEEDS, interval, make_model, onehot, quartets, score
from .speech import N, require
from .transport import circuit


def run(archive, views, lab, out):
    import mlx.core as mx

    os.umask(0o077)
    if out.exists():
        raise FileExistsError(out)
    with np.load(archive) as src, np.load(views) as peers:
        chosen = np.isin(src["rounds"], range(33, 38))
        owner, labels = src["owners"][chosen], src["labels"][chosen]
        vectors = peers["views"]
        own = src["hidden"][chosen, 3, 3]
        x = src["hidden"][chosen, 0, 3]
    require(
        vectors.shape == (N, len(own), 192) and np.isfinite(vectors).all(),
        "bad receiver views",
    )
    require(
        np.allclose(vectors[owner, np.arange(len(own))], own, atol=0.001, rtol=0.001),
        "diagonal does not match",
    )
    with np.load(lab / "design.npz") as design:
        groups, scales = design["quartets"], design["scales"]
        require(
            np.array_equal(owner, design["owners"])
            and np.array_equal(quartets(owner, labels), groups),
            "wrong held-out panel",
        )
    identities = owner[groups[:, 0]]
    baseline = json.loads((lab / "evidence.json").read_text())
    require(
        baseline["passed"] and list(SEEDS) == baseline["seeds"], "need completed trial"
    )

    def transform(z, idx):
        mu, scale = scales[idx]
        return mx.array(np.clip((z - mu) / scale, -5, 5).astype(np.float32))

    symbols, models, pins = [], [], []
    for seed in SEEDS:
        net = make_model()
        path = lab / f"model-{seed}.safetensors"
        pins.append(sha256(path.read_bytes()).hexdigest())
        net.load_weights(str(path))
        net.eval()
        models.append(net)
        words = np.array(net.send(transform(x, 0)).argmax(-1), dtype=int)
        with np.load(lab / f"messages-{seed}.npz") as saved:
            require(np.array_equal(words, saved["symbols"]), "frozen symbols changed")
        symbols.append(words)
    # A single experimental circuit per pair. Refer to the frozen order of the five fits.
    bundle = sha256(
        json.dumps(["fari/crossplay/v1", pins, scales.tolist()]).encode()
    ).hexdigest()
    received = np.zeros((len(SEEDS), N, len(owner), 3), dtype=int)
    count, roots = 0, set()
    for s in np.unique(identities):
        indices = groups[identities == s].ravel()
        for j in range(N):
            if j == s:
                continue
            with circuit(bundle, f"seat-{s}", f"seat-{j}") as ch:
                for k, words in enumerate(symbols):
                    for i in indices:
                        ident = ch.send("a", "say", words[i].tolist())
                        received[k, j, i] = ch.read(ident).tokens
                        require(
                            np.array_equal(received[k, j, i], words[i]), "word mismatch"
                        )
                roots.add(ch.root)
                count += ch.count
    require(
        len(roots) == len(set(identities)) * (N - 1)
        and count == len(SEEDS) * groups.size * (N - 1),
        "incomplete delivery",
    )
    eligible = identities[None, :] != np.arange(N)[:, None]
    scores = np.zeros((len(SEEDS), N, len(groups)))
    for k, net in enumerate(models):
        for j in range(N):
            read = np.array(net.receiver(mx.array(onehot(received[k, j]))))
            other = np.array(net.candidate(transform(vectors[j], 1)))
            scores[k, j] = score(read, other, groups)
    per_group = (scores * eligible).sum(1) / (N - 1)
    per_receiver = (scores.mean(0) * eligible).sum(1) / eligible.sum(1)
    result = {
        "groups": len(groups),
        "sources": groups.size,
        "speakers": len(set(identities)),
        "listeners": N,
        "sessions": len(roots),
        "frames": count,
        "accuracy": float(per_group.mean()),
        "gain_vs_shuffle_95": interval(per_group - 0.25, identities),
        "by_seed": per_group.mean(1).tolist(),
        "original": baseline["retrieval"],
        "receiver_range": [float(per_receiver.min()), float(per_receiver.max())],
    }
    with out.open("x") as f:
        json.dump(result, f, indent=2, allow_nan=False)
    return result


if __name__ == "__main__":
    ap = argparse.ArgumentParser(description=__doc__)
    for name in ("fresh", "views", "evidence", "out"):
        ap.add_argument("--" + name, type=Path, required=True)
    a = ap.parse_args()
    print(json.dumps(run(a.fresh, a.views, a.evidence, a.out)))
