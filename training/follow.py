"""Check the original frozen listeners on the later, independently audited cut."""

import hashlib
import json
import os
import secrets
import struct

import mlx.core as mx
import numpy as np
from conversations import Fleet
from exchange import N, circuit_pairs, predict, transfer
from language import activation_codes
from models import DEPTH, DIM, encode, history, observe
from snapshot import COUNT, directory


def seal(salt, message, label):
    return hashlib.sha256(
        b"decision-language/reading/v1\0"
        + salt
        + bytes(message)
        + bytes(map(int, label))
    ).digest()


def read_once(wire, side, message, intended, ear, n):
    """Keep the salted check separate from the listener's three input symbols."""
    salt = secrets.token_bytes(16)
    proof = salt + seal(salt, message, intended)
    utterance = transfer(wire, side, message)
    ref = wire.send(
        side, "refer", list(struct.unpack(">24H", proof)), reply_to=utterance.id
    )
    # Predict once, without feeding the check, labels or speaker to the model.
    y, _, h = predict(ear, [utterance.tokens], n)
    received = wire.read(ref)
    if received.reply_to != utterance.id:
        raise ValueError("misdirected check")
    data = struct.pack(">24H", *received.tokens)
    match = data[16:] == seal(data[:16], utterance.tokens, y[0])
    if match != np.array_equal(y[0], intended):
        raise ValueError("inconsistent reading check")
    return utterance.tokens, y[0], h[0], match


def compare():
    parent = directory()
    follow = parent / "follow"
    for root, count in ((parent, COUNT), (follow, 27)):
        if json.loads((root / "audit.json").read_text())["rounds"] != count:
            raise ValueError("unexpected study cut")
    fleet = Fleet()
    os.environ["STUDY"] = str(follow)
    names, rows = history()
    if json.loads((parent / "models.json").read_text())["names"] != names:
        raise ValueError("changed roster")
    rows = [r for r in rows if r["r"] >= COUNT]
    owners = np.array([r["owner"] for r in rows])
    if set(owners) != set(range(N)):
        raise ValueError("incomplete later roster")
    values, bounds = map(np.array, zip(*(encode(fleet.tok, r) for r in rows)))
    states = np.empty((len(rows), DEPTH, 4, DIM), np.float32)
    for i in range(N):
        idx = np.flatnonzero(owners == i)
        states[idx], _, _ = observe(
            fleet.nets[i], mx.array(values[idx]), mx.array(bounds[idx])
        )
    np.savez_compressed(follow / "states.npz", hidden=states, owners=owners)
    truth = np.array(
        [
            [
                fleet.actions.index(r["act"]),
                fleet.fields.index(r["field"])
                if r["field"] in fleet.fields
                else len(fleet.fields) - 1,
            ]
            for r in rows
        ]
    )
    codes = activation_codes(states, fleet.w["mu"], fleet.w["scale"], fleet.w)
    readings, features = [], []
    for a, b, wire in circuit_pairs(fleet.pin, "original"):
        for s, listener, side in ((a, b, "a"), (b, a, "b")):
            for q in np.flatnonzero(owners == s):
                msg, guess, h, match = read_once(
                    wire,
                    side,
                    fleet.speak(s, codes[q]),
                    truth[q],
                    fleet.ears[listener],
                    len(fleet.actions),
                )
                readings.append([q, s, listener, *msg, *guess, int(match)])
                features.append(h)
    rr = np.array(readings, dtype=np.int32)
    if len(rr) != len(rows) * (N - 1):
        raise ValueError("incomplete follow-up")
    target = truth[rr[:, 0]]
    np.savez_compressed(
        follow / "original.npz",
        truth=truth,
        readings=rr,
        activations=np.array(features),
    )
    focus = target[:, 0] == fleet.actions.index("dispute")
    print(
        "original",
        len(rows),
        "events",
        len(readings),
        "readings",
        "action/topic",
        (target == rr[:, 6:8]).mean(0),
        "joint",
        rr[:, 8].mean(),
        "dispute",
        focus.sum(),
        "as confirmation",
        (rr[focus, 6] == fleet.actions.index("confirm")).sum(),
    )


if __name__ == "__main__":
    compare()
