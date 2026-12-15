"""Synthetic Phase III tests. No personal data or network access."""

import json
import tempfile
import unittest
from pathlib import Path
from unittest.mock import patch

import numpy as np

from fari import dialects as d
from fari.speech import N, Sources, Study


def sample():
    # Independent dummy listeners read slot 1 as action and slot 3 as topic.
    table = np.zeros((4096, N, 2), dtype=int)
    table[:, :, 0] = (np.arange(4096) // 256)[:, None] % 11
    table[:, :, 1] = (np.arange(4096) % 16)[:, None]

    def rows(n, seed):
        owner = np.tile(np.arange(N), n)
        idx = np.arange(len(owner))
        first = (owner + idx // N) % 4
        codes = np.column_stack([first, first, np.full(len(owner), seed)])
        return Sources(owner, codes[:, [0, 2]], codes)

    return Study(table, (), (), rows(5, 1), rows(2, 2), rows(1, 3))


class DialectsTest(unittest.TestCase):
    def test_heldout_roles_rotate(self):
        assigned = np.zeros((N, 3), dtype=int)
        for i in range(N):
            groups = d.roles(i)
            self.assertEqual(list(map(len, groups)), [5, 6, 11])
            self.assertEqual(
                sorted(np.concatenate(groups)), sorted(set(range(N)) - {i})
            )
            for j, group in enumerate(groups):
                assigned[group, j] += 1
        np.testing.assert_array_equal(assigned, np.tile([5, 6, 11], (N, 1)))

    def test_no_correct_receptions_no_learning(self):
        z = sample()
        counts, stats = d.evolve(z.train, z.table + 12, 4)
        self.assertEqual(stats, [22 * 5, 0, 0])
        self.assertFalse(counts.any())
        self.assertFalse(d._divergence(counts, 4).any())

    def test_contractions_unknown_and_threshold(self):
        book = d._book(np.bincount([3, 3, 4], minlength=256))
        self.assertEqual(book[3], 0)
        self.assertEqual(book[4], 1)
        self.assertEqual(book[5], d.UNKNOWN)
        _, result = d._score(
            np.stack([book] * 3),
            d._inverse(book),
            [0, 5, 0],
            [0, 0],
            np.zeros((4096, 2), dtype=int),
        )
        self.assertFalse(result.any())
        scores = np.zeros((20, 5), dtype=bool)
        scores[0, 1] = True
        self.assertTrue(d._gate(scores))
        for control in [0, 2]:
            scores[0, control] = True
            self.assertFalse(d._gate(scores))
            scores[0, control] = False
        self.assertFalse(d._gate(scores[:0]))

    def test_teaching_and_future_labels_do_not_leak(self):
        z = sample()
        state = d._learn(z.train, z.held, z.table)
        z.held.labels[:] = 9
        after = d._learn(z.train, z.held, z.table)
        for k, v in state.items():
            np.testing.assert_array_equal(after[k], v)
        _, scored = d.evaluate(state, z.held, z.late, z.table)
        z.late.labels[:] = 9
        _, blank = d.evaluate(after, z.held, z.late, z.table)
        np.testing.assert_array_equal(scored["plays"], blank["plays"])
        self.assertFalse(blank["correct"].any())

    def test_persist_reload_and_replay(self):
        with tempfile.TemporaryDirectory() as tmp:
            study = Path(tmp) / "study"
            (study / "follow").mkdir(parents=True)
            for name in ["decisions.npz", "listening.npz", "follow/original.npz"]:
                (study / name).write_bytes(b"mock")
            out = Path(tmp) / "output"
            with patch.object(d, "load", return_value=sample()):
                r = d.run(study, out)
                with self.assertRaises(ValueError):
                    d.run(study, out)
            self.assertEqual(r, json.loads((out / "dialects.json").read_text()))
            self.assertTrue(all(p.stat().st_mode & 0o077 == 0 for p in out.iterdir()))
            self.assertEqual(r["rows"], {"early": 5 * N, "lessons": 2 * N, "future": N})
            self.assertEqual(r["novel"]["new_code_and_meaning"]["decisions"], N)
            self.assertEqual(r["novel"]["new_prefix"]["decisions"], 0)
            self.assertEqual(r["scores"]["best_drop"]["total"], N * 6)
            self.assertEqual(r["scores"]["ordinary"]["correct"], N * 6)
            self.assertEqual(r["early"]["contacts"], N * 5 * 22)
            self.assertEqual(r["demonstrations"], N * 5 * 2)
            items = list(d.replay(out))
            self.assertEqual(len(items), N * 5 * 2 + N * 6)
            for rec in items:
                teachers, partners, _ = d.roles(rec["learner"])
                self.assertNotIn("labels", rec)
                if rec["stage"] == "teach":
                    self.assertIn(rec["sender"], teachers)
                    self.assertEqual(rec["tokens"][2], rec["tokens"][4])
                else:
                    self.assertIn(rec["receiver"], partners)
                    self.assertEqual(len(rec["tokens"]), 2)
            (out / "test.npz").write_bytes(b"changed")
            with self.assertRaisesRegex(ValueError, "changed replay"):
                list(d.replay(out))
