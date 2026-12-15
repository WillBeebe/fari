"""Frozen communication tests and model-driven shadow negotiations, on Comlink."""

import json

import mlx.core as mx
import numpy as np
from exchange import SEED, N, circuit_pairs, held, predict, transfer
from language import digest, unit
from models import Model, cue_ids
from snapshot import directory
from tokenizers import Tokenizer

# (next role, available decisions). No real work is requested or performed.
AFTER = {
    "invite": (1, ("accept", "decline", "counter")),
    "counter": (0, ("accept", "decline")),
    "accept": (1, ("deliver",)),
    "deliver": (0, ("confirm", "dispute")),
    "decline": (0, ("solo", "close")),
    "dispute": (0, ("solo", "close")),
}


class Fleet:
    def __init__(self):
        root = directory()
        bundle = json.loads((root / "bundle.json").read_text())
        if digest(root, bundle["files"]) != bundle["pin"]:
            raise ValueError("bundle mismatch")
        self.pin = bundle["pin"]
        self.w = dict(np.load(root / "channel.npz"))
        self.actions, self.fields = (
            self.w["actions"].tolist(),
            self.w["fields"].tolist(),
        )
        self.ears, self.nets, self.memory, self.mapping = [], [], [], []
        self.tok = Tokenizer.from_file(str(root / "tokenizer.json"))
        states = np.load(root / "states.npz")
        data = np.load(root / "decisions.npz")
        self.labels, self.codes = data["labels"], data["codes"]
        self.train, self.owner = data["train"], data["owner"]
        conventions = json.loads((root / "conventions.json").read_text())
        for i in range(N):
            self.ears.append(dict(np.load(root / f"ear-{i:02}.npz")))
            m = Model(self.tok.get_vocab_size())
            m.load_weights(str(root / f"home-{i:02}.safetensors"))
            m.eval()
            self.nets.append(m)
            self.mapping.append(
                {tuple(key): tuple(value) for key, value in conventions[i]}
            )
        # Replies use the acting model's mean work/reason activation for that
        # action. Never copy a private text from one home into another.
        content = states["hidden"][:, -1, 3]
        for i in range(N):
            own = self.train & (self.owner == i)
            self.memory.append(
                np.stack(
                    [
                        content[own & (self.labels[:, 0] == k)].mean(0)
                        if (own & (self.labels[:, 0] == k)).any()
                        else content[own].mean(0)
                        for k in range(len(self.actions))
                    ]
                )
            )
        self.empty = [unit(np.tanh(w["inbox.bias"])) for w in self.ears]
        self.live = []
        self.random = np.random.default_rng(SEED + 27)

    def speak(self, i, row):
        raw = tuple(map(int, row))
        return self.mapping[i].get(raw, raw)

    def compose(self, i, cue, field):
        # The next action comes from this model's conditional logits. Only
        # continuations in the negotiation grammar are eligible. Field and
        # other party are inferred locally, never supplied by the experimenter.
        net = self.nets[i]
        prompt = cue_ids(self.tok, cue, field)
        prefix = mx.array([prompt])
        permitted = AFTER[cue][1]
        logits = np.array(net(prefix)[0, -1])[
            [self.tok.token_to_id(f"<{a}>") for a in permitted]
        ]
        weights = np.exp(logits - logits.max())
        act = str(self.random.choice(permitted, p=weights / weights.sum()))
        token = self.tok.token_to_id(f"<{act}>")
        ids = prompt + [token] + self.tok.encode(field).ids[:10]
        states = net.hidden(mx.array([ids]))
        act_state, field_state = (
            np.array(states[0][0, len(prompt)]),
            np.array(states[1][0, -1]),
        )
        features = np.concatenate(
            [act_state, field_state, self.memory[i][self.actions.index(act)]]
        )
        self.live.append(features)
        x = np.clip((features - self.w["mu"]) / self.w["scale"], -5, 5)
        z = np.tanh(self.w["first.weight"] @ x + self.w["first.bias"])
        msg = (
            (self.w["last.weight"] @ z + self.w["last.bias"]).reshape(3, 16).argmax(-1)
        )
        return act, self.speak(i, msg)

    def talk(self, s, t, wire, activations):
        i = s
        openings = np.where(
            (self.owner == s)
            & (~self.train)
            & (self.labels[:, 0] == self.actions.index("invite"))
        )[0]
        q = int(self.random.choice(openings))
        act, field = "invite", self.fields[self.labels[q, 1]]
        msg = self.speak(s, self.codes[q])
        turns = []
        parent = None
        for step in range(6):
            j = t if i == s else s
            side = "a" if i < j else "b"
            frame = transfer(wire, side, msg, reply_to=parent)
            parent, tokens = frame.id, frame.tokens
            y, conf, h = predict(self.ears[j], [tokens], len(self.actions))
            activations.append(h[0])
            heard, understood = self.actions[y[0, 0]], self.fields[y[0, 1]]
            shift = float(1.0 - unit(h[0]) @ self.empty[j])
            turns.append(
                {
                    "sender": i,
                    "act": act,
                    "field": field,
                    "tokens": list(tokens),
                    "heard": heard,
                    "understood": understood,
                    "confidence": float(conf[0]),
                    "shift": shift,
                    "kind": "Recorded invitation" if step == 0 else "Model reply",
                }
            )
            # The harness stops at an action mismatch. It never corrects the
            # listener or supplies the ground truth as the next model input.
            if heard != act or heard not in AFTER:
                break
            role = AFTER[heard][0]
            next_i = (s, t)[role]
            if next_i != i:
                field = understood
            i = next_i
            act, msg = self.compose(i, heard, field)
        return turns


def run():
    root = directory()
    fleet = Fleet()
    pairs, outcomes, hidden, live_h = [], [], [], []
    for a, b, wire in circuit_pairs(fleet.pin, "test"):
        for i, j, side in ((a, b, "a"), (b, a, "b")):
            queries = np.flatnonzero((fleet.owner == i) & (~fleet.train))
            original = fleet.codes[queries]
            sent = [
                transfer(wire, side, fleet.speak(i, row)).tokens for row in original
            ]
            pred, _, h = predict(fleet.ears[j], sent, len(fleet.actions))
            baseline, _, _ = predict(fleet.ears[j], original, len(fleet.actions))
            hidden.extend(h)
            for q, c, y, old in zip(queries, sent, pred, baseline):
                outcomes.append([q, i, j, int(held(i, j)), *c, *y, *old])
            score = float(np.mean(pred[:, 0] == fleet.labels[queries, 0]))
            turns = fleet.talk(i, j, wire, live_h)
            pairs.append(
                {"a": i, "b": j, "score": score, "held": held(i, j), "turns": turns}
            )
    results = np.asarray(outcomes, dtype=np.int32)
    if len(pairs) != N * (N - 1) or len(results) != int((~fleet.train).sum()) * (N - 1):
        raise ValueError("missing calls")
    np.savez_compressed(
        root / "listening.npz",
        results=results,
        heldout=np.array(hidden),
        replay=np.array(live_h),
        replies=np.array(fleet.live),
    )
    (root / "calls.json").write_text(json.dumps(pairs))
    print(len(results), "test presentations", len(fleet.live), "new reply decisions")


if __name__ == "__main__":
    run()
