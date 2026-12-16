"""Synthetic paired controls for the exploratory hearing intervention."""

import unittest
from collections import defaultdict

import numpy as np

from fari.beat_harmonics import augment, expand
from fari.beat_pairs import contrast
from fari.beat_studio import Bank, capture, schedule, valid
from fari.beat_transfer import plans


class HarmonicTest(unittest.TestCase):
    def test_missing_octave_and_rests(self):
        x = np.array([[0.6, 0, 0, 0.8, 0, 0], [0] * 6])
        fit, labels = augment(x, [0, 3])
        self.assertEqual(labels.tolist(), [0, 3] * 3)
        np.testing.assert_equal(fit[0], expand(x[0]))
        np.testing.assert_equal(fit[2, :3], np.zeros(3))
        np.testing.assert_equal(fit[4, 3:6], np.zeros(3))
        np.testing.assert_equal(fit[::2, 6], [0.8, 0.8, 0.6])
        self.assertFalse(fit[1::2].any())
        for bad in (x * 2, x[:, :5], [], np.ones((3, 2, 6)), np.full(6, np.nan)):
            with self.assertRaises(ValueError):
                expand(bad)
        with self.assertRaises(ValueError):
            augment(x, [0, 4])

    def test_only_fusion_ear_changed(self):
        artist = {"atoms": np.random.default_rng(123).normal(size=(16, 88))}
        original = Bank(0, artist)
        new = Bank(0, artist, revised=True)
        self.assertEqual(original.ids[:2], new.ids[:2])
        self.assertNotEqual(original.ids[2], new.ids[2])
        np.testing.assert_equal(original.weights[2][0], new.weights[2][0])
        for note in range(3):
            for shift in (6, 9):
                x = np.zeros(12)
                x[shift + note] = 12
                self.assertEqual(new.predict(2, x)[1].argmax(), note)
        self.assertEqual(new.predict(2, np.zeros(12))[1].argmax(), 3)

    def test_pairs_and_fresh_scores(self):
        for seat in range(23):
            plan = schedule(seat, 3)
            self.assertEqual(len(plan), 66)
            self.assertEqual(len({item.score for item in plan}), 33)
            self.assertEqual(schedule(seat), plan[:44])
            pairs = defaultdict(list)
            for item in plan:
                pairs[item.clip].append(valid(item.brief, item.score))
            self.assertTrue(
                all(sorted(pair) == [False, True] for pair in pairs.values())
            )
        *_, a, b = plans(1, [("entries", "echo", "CEG-CEG-")])
        self.assertNotEqual(a.brief, b.brief)
        for beat in range(8):
            np.testing.assert_equal(capture(a, 1, beat)[1], capture(b, 1, beat)[1])

    def test_paired_interval_clusters(self):
        a = np.ones((23, 4), dtype=int)
        b = a.copy()
        b[:, 1] = 0
        self.assertEqual(
            contrast(a, b),
            {"gains": 23, "losses": 0, "delta": 0.25, "lower": 0.25, "upper": 0.25},
        )
        for bad in (b[:22], b[:, :0], b[:, :2], b * 2):
            with self.assertRaises(ValueError):
                contrast(a, bad)
