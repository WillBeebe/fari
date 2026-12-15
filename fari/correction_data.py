"""Phase VII scheduling, local perception and separate proctor functions."""

import json
from dataclasses import dataclass

import numpy as np

from .heritage import compact, settings
from .heritage_cold import reserve
from .heritage_memory import digest, recall
from .heritage_worker import validate
from .heritage_world import SEED, N, alphabets, encode, flip, law, preferences, roster
from .lightbox import observe
from .speech import require

ARMS = {
    "natural": "original",
    "inverted": "changed",
    "echo": "changed",
    "misleading": "original",
}
NOISE = 71039


def seats():
    r = np.array(
        [
            [(i + k * d) % 23 for k in (-1, 1, 0, 2, 3, 4, 5, 6, 7)]
            for d in range(1, 23)
            for i in range(23)
        ],
        dtype=np.uint8,
    )
    require(np.array_equal(r[:, :5], roster()), "different cohort")
    return r


def fresh_sensor(table, person, lamps, alphabet, rng):
    # A local glossary converts an observer's two cluster labels to the founding dialect.
    anchors = table["anchors"][person, 6:9]
    book = table["books"][person, 6:9]
    key = np.where(anchors[:, :1] != anchors[:, 1:], anchors, book)
    observed = observe(table["emissions"][person], [6, 7, 8], lamps, rng)
    return encode(alphabet, (observed != key[:, 0]).astype(int))


@dataclass
class Exercises:
    roles: np.ndarray
    order: np.ndarray
    audit: np.ndarray
    teach: np.ndarray
    quiz: np.ndarray
    valid: np.ndarray
    witnesses: np.ndarray
    misleading: np.ndarray
    origins: dict
    binding: str


def prepare(sensors, archive, case):
    n = N if sensors else 1
    table = alphabets(sensors)
    r = seats()[:n]
    receipt = json.loads((archive / "receipt.json").read_bytes())
    meta = json.loads((case / "case.json").read_bytes())
    pin = digest(compact(settings(sensors, n)))
    require(
        pin == receipt["binding"] == meta["binding"]
        and meta["seats"] == r[:, 4].tolist(),
        "wrong parent",
    )
    events = reserve(table, r, meta["nonce"])
    cold = np.stack([w.x[old] for w, old in events])
    require(
        digest(cold.tobytes()) == meta["questions"]
        and cold.tobytes() == (case / "questions").read_bytes(),
        "wrong reserve",
    )
    audit = []
    teach = []
    quiz = np.zeros((n, 16, 8), dtype=np.uint8)
    valid = np.zeros((n, 16), dtype=bool)
    witnesses = []
    misleading = []
    held = []
    for i, (w, old) in enumerate(events):
        ask = w.index[144:192]
        show = np.r_[w.index[192:], old]
        used = (
            set(map(bytes, w.x[w.index]))
            | set(map(bytes, w.observations))
            | set(map(bytes, cold[i]))
        )
        ids = np.array(
            [k for k, row in enumerate(w.x) if bytes(row) not in used], dtype=int
        )
        require(
            4 <= len(ids) <= 16
            and len(set(np.r_[w.index, old, ids])) == 240 + len(ids),
            "disjointness",
        )
        require(not set(map(bytes, w.x[ask])) & set(map(bytes, w.x[show])), "overlap")
        audit.append(w.x[ask])
        teach.append(w.x[show])
        quiz[i, : len(ids)] = w.x[ids]
        valid[i, : len(ids)] = True
        held.append((w, ids))
        values = w.oracle()[144:192]
        obs = np.stack(
            [
                fresh_sensor(
                    table, p, values, w.lamp, np.random.default_rng([NOISE, i, int(p)])
                )
                for p in r[i, 6:]
            ]
        )
        witnesses.append(obs)
        misleading.append(flip(obs[0], w.lamp, w.position))
    x = np.stack(audit)
    origins = {}
    for arm in ("original", "changed"):
        checked = []
        for stage, j in (("D", 3), ("E", 4)):
            path = archive / arm / stage
            stamp = receipt["arms"][arm]["states"][stage]
            predictions = recall(path, pin, stage, arm, r[:, j], stamp, x)
            state = np.frombuffer(path.read_bytes(), dtype=np.uint8).reshape(n, 3, 15)
            validate(state)
            checked.append((state, predictions))
        origins[arm] = checked
    # Held IDs and physical labels are never passed to E's policy or F's isolated learner.
    binding = digest(
        compact(
            [pin, meta["questions"], digest((archive / "receipt.json").read_bytes())]
        )
    )
    return Exercises(
        r,
        preferences(table),
        x,
        np.stack(teach),
        quiz,
        valid,
        np.stack(witnesses),
        np.stack(misleading),
        origins,
        binding,
    ), held


def proctor(held):
    gold = np.zeros((len(held), 16, 3), dtype=np.uint8)
    truth = np.zeros_like(gold)
    for i, (w, ids) in enumerate(held):
        values = law(np.random.default_rng([SEED + i, 4]))[ids]
        gold[i, : len(ids)] = encode(w.lamp, values)
        truth[i, : len(ids)] = values
    return gold, truth
