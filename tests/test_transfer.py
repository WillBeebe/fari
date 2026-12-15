"""Synthetic Phase IIIb test fixtures only."""

import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import numpy as np

from fari import transfer as t
from fari.speech import N, Sources, Study


def sample():
    table = np.zeros((4096, N, 2), dtype=int)
    table[:, :, 0] = (np.arange(4096) // 256)[:, None] % 11
    table[:, :, 1] = (np.arange(4096) % 16)[:, None]

    def rows(steps):
        owner = np.tile(np.arange(N), steps)
        counter = np.arange(len(owner)) // N
        codes = np.column_stack(
            [(owner + counter) % 7, np.zeros_like(owner), (2 * owner + counter) % 5]
        )
        return Sources(owner, codes[:, [0, 2]], codes)

    return (
        Study(table, (), (), rows(18), rows(6), rows(3)),
        rows(5),
        np.repeat(t.ROUNDS, N),
    )


class TransferTest(unittest.TestCase):
    def test_lengths_and_demo_map(self):
        words = np.array([[4, 5], [4, 5], [1, 5], [1, 6], [4, 2]])
        counts = t._frequencies(words)
        ranks = t._rank(counts)
        np.testing.assert_array_equal(ranks[0, [4, 1, 0, 2]], [0, 1, 2, 3])
        lengths = t._lengths(counts)
        np.testing.assert_allclose((2.0**-lengths).sum(1), 1.0)
        self.assertTrue((np.diff(lengths) >= 0).all())
        pooled = t._rank(np.ones((2, 16), dtype=int))
        learned = t._learn_map(pooled, words, t._encode(ranks, words))
        np.testing.assert_array_equal(np.sort(learned, axis=1), pooled)
        unseen = np.array([[1, 2]])
        np.testing.assert_array_equal(
            t._encode(learned, unseen), t._encode(ranks, unseen)
        )
        demo = np.zeros((5, 7), dtype=int)
        demo[:, 3:5] = words
        src = Sources(np.array([0]), np.array([[0, 0]]), np.array([[1, 0, 2]]))
        novelty = t._novel(demo, src, unseen, src)
        np.testing.assert_array_equal(
            novelty, [[True, True, False, False, False, False]]
        )

    def test_boundary_and_bootstrap(self):
        hits = np.zeros((20, 5), dtype=bool)
        hits[0, 1] = True
        hits[:2, 3] = True
        self.assertTrue(t._gate(hits, [1.0, 1.0]))
        self.assertFalse(t._gate(hits, [0.0, 1.0]))
        hits[2, 3] = True
        self.assertFalse(t._gate(hits, [1.0, 1.0]))
        hits[2, 3] = False
        for k in (0, 2):
            hits[0, k] = True
            self.assertFalse(t._gate(hits, [1.0, 1.0]))
            hits[0, k] = False
        speakers = np.arange(N)
        hits = np.zeros((N, 5), dtype=bool)
        hits[:, 1] = True
        passed, paired = t._compare(hits, speakers)
        self.assertTrue(passed)
        self.assertEqual(paired["untreated"]["interval95_pp"], [100.0, 100.0])
        hits[2:, 1] = False
        self.assertFalse(t._compare(hits, speakers)[0])

    def test_labels_are_reserved_for_scoring(self):
        z, fresh, rounds = sample()
        lessons = t._lessons(z)
        state = t.fit(z.train, lessons)
        self.assertEqual(int(state["drop"]), 1)
        lessons.labels[:] = 9
        revised = t.fit(z.train, lessons)
        for k, x in state.items():
            np.testing.assert_array_equal(x, revised[k])
        report, first = t.evaluate(state, lessons, fresh, rounds, z.table)
        self.assertGreater(report["divergence"]["rate"], 0)
        self.assertEqual(report["scores"]["taught"]["rate"], 1.0)
        fresh.labels[:] = 9
        _, second = t.evaluate(revised, lessons, fresh, rounds, z.table)
        for k in ("plays", "guess", "bits"):
            np.testing.assert_array_equal(first[k], second[k])
        self.assertFalse(second["correct"].any())

    def test_persist_reload_filters_and_replay(self):
        z, src, rounds = sample()
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp)
            study = root / "study"
            (study / "follow").mkdir(parents=True)
            for k in ("decisions.npz", "listening.npz", "follow/original.npz"):
                (study / k).write_bytes(b"synthetic")
            path = root / "fresh.npz"
            out = root / "out"
            np.savez(
                path,
                owners=np.r_[src.owners, 99],
                rounds=np.r_[rounds, 27],
                codes=np.vstack([src.codes, [99, 99, 99]]),
                hidden=np.array(["ignored"]),
                labels=np.vstack([src.labels, [99, 99]]),
            )
            with patch.object(t, "load", return_value=z):
                result = t.run(study, path, out)
                with self.assertRaises(ValueError):
                    t.run(study, path, out)
            self.assertEqual(json.loads((out / "transfer.json").read_text()), result)
            self.assertTrue(all(p.stat().st_mode & 0o077 == 0 for p in out.iterdir()))
            self.assertEqual(result["unique_decisions"], 5 * N)
            self.assertEqual(result["scores"]["ordinary"]["correct"], 5 * N * 6)
            self.assertEqual(result["demonstrations"], 9 * N * 5)
            self.assertIsNone(result["by_action"]["offer"]["scores"]["taught"]["rate"])
            items = list(t.replay(out))
            self.assertEqual(len(items), 9 * N * 5 + 5 * N * 6)
            for item in items:
                teachers, partners, _ = t.roles(item["learner"])
                if item["kind"] == "teach":
                    self.assertIn(item["sender"], teachers)
                    self.assertEqual(len(item["tokens"]), 4)
                else:
                    self.assertIn(item["receiver"], partners)
                    self.assertEqual(len(item["tokens"]), 2)
            (out / "test.npz").write_bytes(b"changed")
            with self.assertRaisesRegex(ValueError, "changed replay"):
                list(t.replay(out))
