"""Learn a common discrete channel from private transformer activations."""

import hashlib
import json
from collections import Counter

import mlx.core as mx
import mlx.optimizers as optim
import numpy as np
from mlx import nn
from mlx.utils import tree_flatten
from models import SEED, history
from snapshot import TRAIN, directory

SLOTS, SYMBOLS = 3, 16
N = 23


def digest(root, files):
    h = hashlib.sha256(b"decision-language/1")
    for filename in sorted(files):
        h.update(filename.encode())
        h.update(hashlib.sha256((root / filename).read_bytes()).digest())
    return h.hexdigest()


def unit(x):
    return x / np.maximum(np.linalg.norm(x, axis=-1, keepdims=True), 1e-6)


def onehot(messages):
    return np.eye(SYMBOLS, dtype=np.float32)[np.asarray(messages)].reshape(
        -1, SLOTS * SYMBOLS
    )


def activation_codes(hidden, mu, scale, w):
    # No label indices, names, routes or pair IDs enter the speaker.
    x = np.concatenate([hidden[:, 0, 0], hidden[:, 1, 1], hidden[:, -1, 3]], axis=1)
    x = np.clip((x - mu) / scale, -5, 5)
    z = np.tanh(x @ w["first.weight"].T + w["first.bias"])
    logits = z @ w["last.weight"].T + w["last.bias"]
    return logits.reshape(-1, SLOTS, SYMBOLS).argmax(2).astype(np.uint8)


class Game(nn.Module):
    def __init__(self, width, targets):
        super().__init__()
        self.first = nn.Linear(width, 192)
        self.last = nn.Linear(192, SLOTS * SYMBOLS)
        self.inbox = nn.Linear(SLOTS * SYMBOLS, 128)
        self.read = nn.Linear(128, targets)

    def __call__(self, x, temp, noise):
        z = self.last(mx.tanh(self.first(x))).reshape(-1, SLOTS, SYMBOLS)
        soft = mx.softmax((z + noise * mx.random.gumbel(z.shape)) / temp, axis=-1)
        hard = mx.eye(SYMBOLS)[soft.argmax(-1)]
        # Hard IDs in the forward pass. Only the backward pass is relaxed.
        wire = soft + mx.stop_gradient(hard - soft)
        y = self.read(mx.tanh(self.inbox(wire.reshape(-1, SLOTS * SYMBOLS))))
        freq = soft.mean(axis=0)
        return y, (freq * mx.log(freq + 1e-7)).sum(-1).mean()


def learn():
    root = directory()
    names, records = history()
    meta = json.loads((root / "models.json").read_text())
    data = np.load(root / "states.npz")
    tr = data["train"]
    hidden = data["hidden"]
    if (
        names != meta["names"]
        or len(names) != N
        or list(tr) != [r["r"] < TRAIN for r in records]
    ):
        raise ValueError("model cohort changed")
    actions = meta["actions"]
    # Only training fields enter the vocabulary. Unfamiliar ones are grouped.
    top = Counter(
        r["field"] for r in records if r["r"] < TRAIN and r["field"]
    ).most_common(31)
    fields = [k for k, _ in top] + ["other"]
    labels = np.array(
        [
            [
                actions.index(r["act"]),
                fields.index(r["field"]) if r["field"] in fields else len(fields) - 1,
            ]
            for r in records
        ],
        dtype=np.int32,
    )
    x = np.concatenate([hidden[:, 0, 0], hidden[:, 1, 1], hidden[:, -1, 3]], axis=1)
    mu, scale = x[tr].mean(0), np.maximum(x[tr].std(0), 1e-5)
    source = mx.array(np.clip((x[tr] - mu) / scale, -5, 5))
    target = mx.array(labels[tr])
    mx.random.seed(SEED + 300)
    n = len(actions)
    game = Game(x.shape[1], n + len(fields))
    opt = optim.AdamW(0.002)

    # Learn for two communicative tasks with no slot-to-task assignment.
    def score(net, i, temp, noise):
        y, penalty = net(source[i], temp, noise)
        first = nn.losses.cross_entropy(y[:, :n], target[i, 0])
        second = nn.losses.cross_entropy(y[:, n:], target[i, 1], reduction="mean")
        return first.mean() + second + 0.16 * penalty

    grad = nn.value_and_grad(game, score)
    for step in range(1400):
        ix = mx.random.randint(0, int(tr.sum()), (256,))
        t = step / 1400
        error, gradients = grad(game, ix, 1.4 - t, 0.9 * (1 - t) + 0.1)
        opt.update(game, gradients)
        mx.eval(game.parameters(), opt.state, error)
        if step % 350 == 0:
            print("game step", step, "loss", round(error.item(), 3))
    weights = {k: np.array(v) for k, v in tree_flatten(game.parameters())}
    codes = activation_codes(hidden, mu, scale, weights)
    np.savez(
        root / "channel.npz",
        **weights,
        mu=mu,
        scale=scale,
        actions=actions,
        fields=fields,
    )
    np.savez(
        root / "decisions.npz",
        codes=codes,
        labels=labels,
        owner=data["owner"],
        train=tr,
    )
    print(
        "shared channel fit",
        sum(v.size for v in weights.values()),
        "parameters,",
        len(set(map(tuple, codes[tr]))),
        "training messages",
    )
    files = ["tokenizer.json", "channel.npz", "models.json", "audit.json"] + [
        f"home-{i:02}.safetensors" for i in range(N)
    ]
    pin = digest(root, files)
    (root / "speaker.json").write_text(
        json.dumps({"pin": pin, "files": files, "balanced": False})
    )
    print("speaker set", pin)


if __name__ == "__main__":
    learn()
