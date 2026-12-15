"""Shared subwords, shared pretraining, and 23 separately optimized causal models."""

import json
import math
import os
import re
import time

import mlx.core as mx
import mlx.optimizers as optim
import numpy as np
from mlx import nn
from mlx.utils import tree_flatten
from snapshot import TRAIN, directory, load
from tokenizers import (
    Tokenizer,
    decoders,
    models,
    normalizers,
    pre_tokenizers,
    trainers,
)

DIM, DEPTH, LENGTH = 192, 4, 112
SEED = 31523


def history():
    base = directory()
    cut = json.loads((base / "audit.json").read_text())["cut"]
    names, rounds, events = load(cut)
    # Extra project-specific proper names belong to local configuration.
    extra = [
        s.strip() for s in os.environ.get("FARI_REDACT", "").split(",") if s.strip()
    ]
    words = [*names, *extra, "qwen", "llama", "gemma"]
    omit = re.compile(
        r"\b(?:" + "|".join(map(re.escape, words)) + r")\b", re.IGNORECASE
    )

    def clean(text):
        return " ".join(omit.sub("", text.lower()).split())

    previous, data = {}, []
    for e in events:
        rid, t, act = rounds.index(e["Round"]), e["Thread"], e["Action"]
        if t == "-" or act == "invite":
            cue = "availability" if act in ("offer", "unavailable") else "project"
            subject = ""
        else:
            last = previous[t]
            if last["r"] != rid:
                raise ValueError("thread crosses rounds")
            cue, subject = last["act"], last["field"]
        item = {
            "r": rid,
            "owner": names.index(e["Origin"]),
            "act": act,
            "cue": cue,
            "subject": subject,
            "field": clean(e["Field"]),
            "work": clean(e["Work"]),
            "reason": clean(e["Reason"]),
        }
        data.append(item)
        if t != "-":
            previous[t] = item
    return names, data


def subwords(rows):
    train = [r for r in rows if r["r"] < TRAIN]
    act = sorted({r["act"] for r in train})
    special = [
        "<pad>",
        "<begin>",
        "<choice>",
        "<work>",
        "<why>",
        "<end>",
        "<availability>",
        "<project>",
    ] + ["<" + a + ">" for a in act]
    tok = Tokenizer(models.BPE())
    tok.normalizer = normalizers.NFKC()
    tok.pre_tokenizer = pre_tokenizers.ByteLevel(add_prefix_space=True)
    tok.decoder = decoders.ByteLevel()
    trainer = trainers.BpeTrainer(
        vocab_size=2048,
        special_tokens=special,
        show_progress=False,
        initial_alphabet=pre_tokenizers.ByteLevel.alphabet(),
        min_frequency=3,
    )
    tok.train_from_iterator(
        (r[k] for r in train for k in ("field", "work", "reason")), trainer
    )
    return tok, act


def cue_ids(tok, previous, subject):
    return (
        [1, tok.token_to_id("<" + previous + ">")] + tok.encode(subject).ids[:10] + [2]
    )


def encode(tok, row):
    prefix = cue_ids(tok, row["cue"], row["subject"])
    a = len(prefix)
    field = tok.encode(row["field"]).ids[:10]
    line = prefix + [tok.token_to_id("<" + row["act"] + ">")] + field
    last = len(line)
    rest = LENGTH - len(line) - 3
    reason = tok.encode(row["reason"]).ids[: min(32, rest)]
    work = tok.encode(row["work"]).ids[: rest - len(reason)]
    line += [3] + work + [4] + reason + [5]
    return line + [0] * (LENGTH - len(line)), (a, last, len(line) - 1)


class Model(nn.Module):
    def __init__(self, vocab):
        super().__init__()
        self.word = nn.Embedding(vocab, DIM)
        self.pos = nn.Embedding(LENGTH, DIM)
        self.blocks = [
            nn.TransformerEncoderLayer(
                DIM, 4, 4 * DIM, dropout=0.05, activation=nn.gelu
            )
            for _ in range(DEPTH)
        ]
        self.norm = nn.LayerNorm(DIM)

    def hidden(self, ids):
        size = ids.shape[1]
        x = self.word(ids) + self.pos(mx.arange(size))
        mask = nn.MultiHeadAttention.create_additive_causal_mask(size, dtype=x.dtype)
        states = []
        for layer in self.blocks:
            x = layer(x, mask)
            states.append(x)
        return states

    def __call__(self, ids):
        return self.word.as_linear(self.norm(self.hidden(ids)[-1]))


def loss_fn(net, batch, pos):
    logits = net(batch[:, :-1])
    labels = batch[:, 1:]
    loss = nn.losses.cross_entropy(logits, labels)
    ix = mx.arange(1, LENGTH)[None, :]
    w = (labels != 0) * (ix >= pos[:, 0:1]) * (1 + 5 * (ix == pos[:, 0:1]))
    return (loss * w).sum() / w.sum()


def optimize(net, x, positions, indices, epochs, batch, lr, seed, verbose=False):
    rng = np.random.default_rng(seed)
    optimizer = optim.AdamW(lr, weight_decay=0.01)
    fn = nn.value_and_grad(net, loss_fn)
    net.train()
    for epoch in range(epochs):
        st = time.monotonic()
        order = rng.permutation(indices)
        losses = []
        optimizer.learning_rate = lr * (0.3 + 0.7 * (1 - epoch / epochs))
        for i in range(0, len(order), batch):
            j = mx.array(order[i : i + batch])
            loss, grads = fn(net, x[j], positions[j])
            grads, _ = optim.clip_grad_norm(grads, 1.0)
            optimizer.update(net, grads)
            mx.eval(loss, net.parameters(), optimizer.state)
            losses.append(loss.item())
        if verbose:
            print(
                "epoch",
                epoch + 1,
                "loss",
                round(np.mean(losses), 4),
                "s",
                round(time.monotonic() - st, 2),
                flush=True,
            )
    net.eval()
    return float(np.mean(losses))


def observe(net, ids, where):
    # Save decision, topic and whole-utterance states at *every* layer.
    # A separate causal loss scores only the next tokens (no prompt loss).
    states = net.hidden(ids)
    last = net.norm(states[-1])
    logits = net.word.as_linear(last[:, :-1])
    loss = nn.losses.cross_entropy(logits, ids[:, 1:])
    ix = mx.arange(1, LENGTH)[None, :]
    mask = (ix >= where[:, :1]) * (ids[:, 1:] != 0)
    total, count = (loss * mask).sum(-1), mask.sum(-1)
    batch = mx.arange(ids.shape[0])
    cols = [where[:, 0], where[:, 1] - 1, where[:, 2] - 1]
    positions = mx.arange(ids.shape[1])[None, :]
    content = ((positions > where[:, 1:2]) & (positions < where[:, 2:3]))[:, :, None]
    summaries = mx.stack(
        [
            mx.stack(
                [x[batch, c] for c in cols] + [(x * content).sum(1) / content.sum(1)],
                axis=1,
            )
            for x in states
        ],
        axis=1,
    )
    return np.array(summaries), np.array(total), np.array(count)


def train():
    start = time.monotonic()
    base = directory()
    names, rows = history()
    mx.random.seed(SEED)
    tok, acts = subwords(rows)
    vocab = tok.get_vocab_size()
    tok.save(str(base / "tokenizer.json"))
    values, bounds = map(np.array, zip(*(encode(tok, r) for r in rows)))
    x, pos = mx.array(values, dtype=mx.int32), mx.array(bounds, dtype=mx.int32)
    tr = np.array([r["r"] < TRAIN for r in rows])
    who = np.array([r["owner"] for r in rows])
    net = Model(vocab)
    npars = sum(v.size for _, v in tree_flatten(net.parameters()))
    print(
        len(names),
        "homes",
        vocab,
        "subwords",
        npars,
        "parameters",
        tr.sum(),
        "training records",
    )
    optimize(net, x, pos, np.where(tr)[0], 7, 32, 0.001, SEED, True)
    net.save_weights(str(base / "shared.safetensors"))
    print("pretraining done", round(time.monotonic() - start, 2))
    saved = np.empty((len(rows), DEPTH, 4, DIM), np.float32)
    losses = np.zeros((len(rows), 3))
    for owner, name in enumerate(names):
        ix = np.where(who == owner)[0]
        here = np.where(tr & (who == owner))[0]
        net.load_weights(str(base / "shared.safetensors"))
        for batch in np.array_split(ix, math.ceil(len(ix) / 32)):
            _, losses[batch, 0], losses[batch, 2] = observe(
                net, x[mx.array(batch)], pos[mx.array(batch)]
            )
        score = optimize(net, x, pos, here, 4, 16, 0.00014, SEED + owner)
        net.save_weights(str(base / f"home-{owner:02}.safetensors"))
        for batch in np.array_split(ix, math.ceil(len(ix) / 32)):
            saved[batch], losses[batch, 1], _ = observe(
                net, x[mx.array(batch)], pos[mx.array(batch)]
            )
        print(
            f"home {owner + 1:02}  rows {len(here)}  loss {score:.3f}  t {time.monotonic() - start:.1f}",
            flush=True,
        )
    if not np.isfinite(saved).all() or not np.isfinite(losses).all():
        raise ValueError("nonfinite state")
    np.savez_compressed(
        base / "states.npz", hidden=saved, losses=losses, train=tr, owner=who
    )
    meta = {
        "names": names,
        "actions": acts,
        "vocab": vocab,
        "parameters": npars,
        "seed": SEED,
        "dim": DIM,
        "layers": DEPTH,
        "train": int(tr.sum()),
        "test": int((~tr).sum()),
        "tokens": int(losses[tr, 2].sum()),
    }
    (base / "models.json").write_text(json.dumps(meta))
    print(
        "held-out NLL, shared and individual",
        losses[~tr, :2].sum(0) / losses[~tr, 2].sum(),
    )


if __name__ == "__main__":
    train()
