"""Synthetic imports, addressable echo and one-shot reading checks. No study data."""

from hashlib import sha256

import conversations
import exchange
import follow
import language
import models
import numpy as np
import snapshot


def check():
    if snapshot.TRAIN != 18 or conversations.N != 23 or models.DEPTH != 4:
        raise ValueError("unexpected training layout")
    tokens = [3, 12, 8]
    if language.onehot([tokens]).shape != (1, 48):
        raise ValueError("bad symbol layout")
    # A synthetic constant listener always predicts (0, 0).
    ear = {
        "inbox.weight": np.zeros((2, 48)),
        "inbox.bias": np.zeros(2),
        "read.weight": np.zeros((4, 2)),
        "read.bias": np.zeros(4),
    }
    with exchange.circuit(sha256(b"smoke").hexdigest(), "first", "second") as wire:
        teach = exchange.transfer(wire, "a", tokens, "teach")
        echo = exchange.transfer(wire, "b", teach.tokens, "echo", teach.id)
        if echo.tokens != tuple(tokens) or echo.reply_to != teach.id:
            raise ValueError("echo mismatch")
        for label in ((0, 0), (1, 0)):
            delivered, guess, _, match = follow.read_once(
                wire, "b", tokens, label, ear, 2
            )
            if (
                delivered != tuple(tokens)
                or tuple(guess) != (0, 0)
                or match != (label == (0, 0))
            ):
                raise ValueError("false reading match")
        if wire.count != 6 or not wire.root:
            raise ValueError("missing frames")
    print("Imports and six local frames passed, including one deliberate misreading.")


if __name__ == "__main__":
    check()
