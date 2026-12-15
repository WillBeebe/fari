"""Synthetic counterexamples and shape checks. No models or private inputs."""

import itertools
import unittest
from unittest.mock import patch

import numpy as np

from fari import evidence, grammar, grok, outsiders


class EvidenceTests(unittest.TestCase):
    def test_group_disjoint_matching_and_tails(self):
        owners = np.array([0] * 10 + [2] * 4)
        labels = np.array([[0, 0]] * 5 + [[0, 1]] * 9)
        chosen = evidence.quartets(owners, labels)
        self.assertEqual(chosen.shape, (3, 4))
        self.assertEqual(len(set(chosen.flat)), 12)
        for q in chosen:
            self.assertEqual(len(set(owners[q])), 1)
            self.assertTrue((labels[q] == labels[q[0]]).all())
        np.testing.assert_array_equal(chosen, evidence.quartets(owners, labels))

    def test_ties_and_shuffle(self):
        q = np.arange(4)[None, :]

        def accuracy(x):
            return evidence.score(x, np.eye(4), q)[0]

        self.assertEqual(accuracy(np.eye(4)), 1.0)
        self.assertEqual(accuracy(np.ones((4, 4))), 0.25)
        shuffled = [
            accuracy(np.eye(4)[list(p)]) for p in itertools.permutations(range(4))
        ]
        self.assertEqual(np.mean(shuffled), 0.25)
        with self.assertRaises(ValueError):
            accuracy(np.full((4, 4), np.nan))

    def test_bootstrap_resamples_speakers_and_seeds(self):
        speakers = np.array([0, 0, 1, 2, 2, 2])
        estimates = np.full((5, len(speakers)), 0.5)
        self.assertEqual(evidence.interval(estimates, speakers), [0.5, 0.5])
        estimates[1] = 0
        estimates[:, 1] = 1
        lo, hi = evidence.interval(estimates, speakers)
        self.assertLess(lo, hi)

    def test_invalid_readouts(self):
        with self.assertRaises(ValueError):
            grammar.count_stats(np.empty((0, 2)), np.empty((0, 2)), np.array([]))
        for x, owners in [
            (np.ones((4, 8)), np.full(4, 23)),
            (np.full((4, 8), np.nan), np.arange(4)),
        ]:
            with self.assertRaises(ValueError):
                grammar.train_readouts(
                    x, np.arange(4) % 2, owners, np.ones(4, dtype=bool), 2
                )


class OutsiderTests(unittest.TestCase):
    def test_coherent_and_matched_control(self):
        for i in range(23):
            prompt, target = outsiders.trial(i, False)
            control, held = outsiders.trial(i, True)
            self.assertEqual(held, target)
            self.assertEqual(
                control.split("Decode: ")[-1], prompt.split("Decode: ")[-1]
            )
            self.assertEqual(len(set(target)), 12)
            self.assertEqual(grok.score(" ".join(target), [i], False), [12])
            self.assertIsNone(grok.score("invalid", [i], False))

    def test_no_inference_without_live(self):
        with (
            patch("fari.outsiders.request", side_effect=AssertionError),
            patch("sys.argv", ["outsiders", "--out", "missing"]),
            patch("builtins.print"),
        ):
            outsiders.main()
