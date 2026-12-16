"""Synthetic semantic receipts only. No handsets, media or private data."""

import unittest
from copy import deepcopy

from fari.beat_audit import audit, audit_event


def event(index=0):
    frames, prefix, digits = [], [], []

    def append(sender, kind, tokens):
        seq = len(frames) + 1
        key = index * 32 + seq * 2
        frames.append(
            {
                "id": f"{key:064x}",
                "root": f"{key + 1:064x}",
                "sender": sender,
                "kind": kind,
                "seq": seq,
                "reply_to": frames[-1]["id"] if seq > 2 else None,
                "tokens": tokens,
            }
        )

    # A plausible but mistaken confirmation. The claimed brief can change
    # between beats, while each note leaves the earlier notes intact.
    heard = "CEG-CEG-"
    append("a", "teach", list(reversed(range(16))))
    for i in range(8):
        word = [(i + j) % 16 for j in range(13)]
        append("a", "part", word)
        digits.extend(word)
        prefix.append(
            {
                "word": "".join("0123456789abcdef"[v] for v in word),
                "heard": heard[: i + 1],
                "seen": "climb" if i < 2 else "echo",
            }
        )
    append("a", "end", digits)
    append("b", "echo", [2, 1, 0, 1, 2, 3, 0, 1, 2, 3])
    append("b", "refer", [1])
    append("a", "refer", [0, 0, 7, 0])
    return {
        "event": frames[9]["id"],
        "root": frames[-1]["root"],
        "frames": frames,
        "prefix": prefix,
        "model": 2,
        "seen": "echo",
        "heard": heard,
        "confirm": True,
        "brief": "hush",
        "score": "CEG-CEE-",
        "valid": False,
    }


class BeatAuditTest(unittest.TestCase):
    def test_transfer_with_and_without_an_error(self):
        row = event()
        audit_event(row)
        row.update(brief="echo", score=row["heard"], valid=True)
        row["frames"][-1]["tokens"] = (1, 1, 8, 1)
        audit_event(row)

    def test_corrupt_receipts(self):
        source = event()
        for index, key, value in (
            (0, "seq", True),
            (1, "reply_to", source["frames"][0]["id"]),
            (3, "reply_to", source["frames"][1]["id"]),
            (5, "kind", "cancel"),
            (6, "sender", "b"),
            (8, "id", "0" * 63),
            (9, "root", "A" * 64),
            (10, "reply_to", None),
            (11, "seq", 12.0),
            (12, "sender", "b"),
        ):
            with self.subTest(index=index, key=key), self.assertRaises(ValueError):
                row = deepcopy(source)
                row["frames"][index][key] = value
                audit_event(row)
        with self.assertRaises(ValueError):
            audit_event(source | {"frames": source["frames"][:-1]})

    def test_symbol_tampering(self):
        for frame, offset, bad in (
            (0, 0, 3),
            (1, 0, 16),
            (2, 0, True),
            (9, 0, 1),
            (10, 0, 1),
            (10, 1, 2),
            (10, 2, 3),
            (11, 0, 0),
            (12, 0, 1),
            (12, 1, 1),
            (12, 2, 8),
            (12, 3, 1),
        ):
            with (
                self.subTest(frame=frame, offset=offset),
                self.assertRaises(ValueError),
            ):
                row = event()
                row["frames"][frame]["tokens"][offset] = bad
                audit_event(row)

    def test_unstable_or_foreknown_prefix(self):
        for i, key, bad in (
            (0, "word", "0123456789ABC"),
            (1, "heard", "CEG"),
            (2, "heard", "GEC"),
            (3, "seen", "other"),
            (7, "seen", "climb"),
        ):
            with self.subTest(i=i, key=key), self.assertRaises(ValueError):
                row = event()
                row["prefix"][i][key] = bad
                audit_event(row)

    def test_inconsistent_or_malformed_event(self):
        for key, value in (
            ("event", event()["frames"][8]["id"]),
            ("root", event()["frames"][11]["root"]),
            ("model", 2.0),
            ("model", 3),
            ("seen", "climb"),
            ("heard", "CEG-CEE-"),
            ("confirm", 1),
            ("valid", 0),
            ("score", "CEG-CEG-"),
            ("brief", None),
            ("frames", [None] * 13),
            ("prefix", []),
        ):
            with self.subTest(key=key), self.assertRaises(ValueError):
                audit_event(event() | {key: value})
        # Even mutually consistent edits to the two verdict fields must obey
        # the workshop rule for the recorded prediction.
        row = event()
        row["confirm"] = False
        row["frames"][11]["tokens"] = [0]
        row["frames"][12]["tokens"][-1] = 1
        with self.assertRaises(ValueError):
            audit_event(row)

    def test_both_rotations_and_global_uniqueness(self):
        names = [f"seat-{i}" for i in range(23)]
        rows = []
        for phase in ("learn", "test"):
            for wave in range(22):
                peers = names[wave + 1 :] + names[: wave + 1]
                for seat, peer in zip(names, peers):
                    rows.append(
                        event(len(rows))
                        | {"phase": phase, "wave": wave, "seat": seat, "peer": peer}
                    )
        audit(rows, names)
        with self.assertRaises(ValueError):
            audit(rows[:-1], names)
        with self.assertRaises(ValueError):
            audit(rows, names[:-1] + names[:1])
        with self.assertRaises(ValueError):
            audit([rows[1], rows[0], *rows[2:]], names)
        for key, value in (
            ("wave", False),
            ("peer", names[2]),
            ("phase", "test"),
        ):
            with self.subTest(key=key), self.assertRaises(ValueError):
                audit([rows[0] | {key: value}, *rows[1:]], names)
        for key in ("id", "root"):
            with self.subTest(key=key), self.assertRaisesRegex(ValueError, "repeated"):
                copy = deepcopy(rows[1])
                copy["frames"][0][key] = rows[0]["frames"][0][key]
                audit([rows[0], copy, *rows[2:]], names)
