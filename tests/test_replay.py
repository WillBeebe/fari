"""Synthetic Phase IIIa handsets and malformed transcript checks."""

import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import numpy as np

from fari import dialects, replay
from fari.speech import N
from fari.transport import Frame


def fixture(root):
    teachers, partners, _ = dialects.roles(0)
    t, p = int(teachers[0]), int(partners[0])
    counts = np.zeros((N, N, 256), dtype=int)
    counts[0, [t, p], 18] = 1
    books = np.full((N, 3, 256), dialects.UNKNOWN)
    books[0, 1, 18] = 0
    np.savez(
        root / "conventions.npz",
        counts=counts,
        learners=books,
        demonstrations=[[0, 0, t, 1, 2, 3, 0]],
    )
    np.savez(root / "test.npz", plays=[[0, 1, p, 0, 3], [0, 2, p, 15, 4]])
    pins = {
        name: dialects._sha(root / name) for name in ("conventions.npz", "test.npz")
    }
    (root / "dialects.json").write_text(json.dumps({"artifacts": pins}))


class ReplayTests(unittest.TestCase):
    def test_real_local_round_trip(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            fixture(root)
            out = root / "receipt.json"
            result = replay.run(root, "dialects", out)
            self.assertEqual(result, json.loads(out.read_text()))
            self.assertEqual(out.stat().st_mode & 0o077, 0)
            self.assertEqual(result["sessions"], 2)
            self.assertEqual(result["demonstrations"], 1)
            self.assertEqual(result["productions"], 2)
            for key in ("frames", "distinct_roots", "distinct_nodes"):
                self.assertEqual(result[key], 3)
            self.assertEqual(result["reconstructed"], N)
            self.assertEqual((result["expanded"], result["abstained"]), (1, 1))
            self.assertEqual(len(result["receipts_sha256"]), 64)
            self.assertFalse({"tokens", "event", "learner", "receiver"} & set(result))
            with self.assertRaises(FileExistsError):
                replay.run(root, "dialects", out)
            (root / "test.npz").write_bytes(b"changed")
            with self.assertRaisesRegex(ValueError, "changed replay"):
                replay.run(root, "dialects", root / "changed.json")

    def test_mismatched_receipt(self):
        peer = int(dialects.roles(0)[1][0])
        row = {
            "learner": 0,
            "sender": 0,
            "receiver": peer,
            "stage": "test",
            "event": 0,
            "kind": "say",
            "tokens": [1, 2],
        }
        with patch("fari.replay.circuit") as call:
            ch = call.return_value.__enter__.return_value
            ch.count, ch.root, ch.send.return_value = 1, "aa" * 32, "bb" * 32
            ch.read.return_value = Frame(
                "bb" * 32, "a", "say", (2, 1), None, 1, "aa" * 32
            )
            with self.assertRaisesRegex(ValueError, "receipt"):
                replay._deliver([row], "11" * 32)
        with self.assertRaisesRegex(ValueError, "duplicate"):
            replay._groups([row, row])
        with self.assertRaisesRegex(ValueError, "direction"):
            replay._groups([dict(row, receiver=0)])

    def test_changing_lessons_fails_reconstruction(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            fixture(root)
            rows = list(dialects.replay(root))
            with np.load(root / "conventions.npz", allow_pickle=False) as state:
                with self.assertRaisesRegex(ValueError, "dictionary"):
                    replay._reconstruct_dialects(state, rows[1:])
                rows[0]["tokens"][-1] = 1
                with self.assertRaisesRegex(ValueError, "contraction"):
                    replay._reconstruct_dialects(state, rows)

    def test_reproduce_transfer_predictions(self):
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            teachers, partners, _ = dialects.roles(0)
            students = np.tile(np.arange(16), (N, 3, 2, 1))
            books = np.tile(np.arange(16), (N, 2, 2, 1))
            np.savez(
                root / "conventions.npz",
                books=books,
                students=students,
                drop_table=np.arange(256),
                demo=[[0, 0, teachers[0], 1, 2, 1, 2]],
            )
            guess = np.zeros((1, 6, 5), dtype=int)
            guess[0, :, 1] = 18
            np.savez(
                root / "test.npz",
                guess=guess,
                owners=[0],
                plays=[[0, 0, j, 1, 2] for j in partners],
            )
            pins = {
                name: dialects._sha(root / name)
                for name in ("conventions.npz", "test.npz")
            }
            (root / "transfer.json").write_text(json.dumps({"artifacts": pins}))
            result = replay.run(root, "transfer", root / "summary.json")
            self.assertEqual(result["reproduced_predictions"], 6)
            self.assertEqual(result["frames"], 7)
            rows = [
                {
                    "learner": 0,
                    "kind": "say",
                    "tokens": (0, 1),
                    "receiver": partners[0],
                    "event": 0,
                }
            ]
            with (
                np.load(root / "conventions.npz", allow_pickle=False) as state,
                self.assertRaisesRegex(ValueError, "prediction"),
            ):
                replay._reconstruct_transfer(state, rows, root)
