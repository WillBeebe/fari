"""Synthetic checks only. No study, private labels, or model files needed."""

import json
import unittest
from itertools import permutations

import numpy as np

from fari.speech import (
    ACTIONS,
    N,
    Sources,
    Study,
    audit,
    numbers,
    panels,
    permutation,
    phrase,
    probe,
    verify_readings,
    vote_summary,
)


def sample():
    # Each speaker has both actions. Listener IDs and speaker IDs are indices.
    codes = np.array([[11, 15, 8], [3, 15, 8]] * 2, dtype=np.uint8)
    labels = np.array([[ACTIONS.index(act), 1] for act in ("invite", "decline")] * 2)
    source = Sources(np.array([0, 0, 1, 1]), labels, codes)
    table = np.zeros((4096, N, 2), dtype=np.int64)
    table[phrase(codes[:2])] = labels[:2, None, :]
    return Study(table, ACTIONS, ("topic0", "topic1", "other"), source, source, source)


class SpeechTest(unittest.TestCase):
    def test_phrase_ids_are_lossless(self):
        raw = np.indices((16, 16, 16), dtype=np.uint8).reshape(3, -1).T
        np.testing.assert_array_equal(phrase(raw), np.arange(4096))
        for bad in (-1, 16, 1.0, True):
            with self.assertRaises(ValueError):
                numbers([bad], (1,), 16)

    def test_repeated_votes_do_not_create_extra_sources(self):
        x = np.array([[3, 3], [3, 2], [2, 2], [2, 1]])
        score = vote_summary(x, np.array([3] * len(x)))
        self.assertEqual(score["correct_votes"], 3)
        self.assertEqual(score["majority_correct"], 1)  # a tie does not pass
        self.assertEqual(score["none_correct"], 2)
        self.assertEqual(score["unanimous_wrong"], 1)

    def test_exact_baseline_matches_brute_force(self):
        owners = np.array([0, 0, 0, 1])
        y = np.array([[0, 1], [1, 1], [1, 0], [1, 0]])
        votes = np.stack([y, y[::-1]], axis=1)
        stats = permutation(owners, y, votes)
        expected = np.mean(
            [
                (votes == y[list(order) + [3], None, :]).all(2).mean()
                for order in permutations(range(3))
            ]
        )
        self.assertAlmostEqual(stats["joint"], expected)
        self.assertEqual(stats["clusters"], 2)
        self.assertEqual(stats, permutation(owners, y, votes))

    def test_drop_self_and_detect_changed_receipts(self):
        study = sample()
        s = study.held
        q = np.repeat(np.arange(len(s.codes)), N - 1)
        p = panels(s).ravel()
        self.assertFalse((s.owners[q] == p).any())
        rows = np.column_stack([q, s.owners[q], p, s.codes[q], s.labels[q], np.ones(len(p), int)])
        h = np.zeros((4096, N, 96), dtype=np.uint8)
        recorded = np.zeros((len(p), 96))

        def verify(rr):
            verify_readings(s, rr, study.table, h, recorded)

        verify(rows[::-1])
        for col in range(rows.shape[1]):
            changed = rows.copy()
            changed[0, col] += 1
            with self.assertRaises(ValueError):
                verify(changed)
        recorded[0, 0] = 1
        with self.assertRaises(ValueError):
            verify(rows)

    def test_productive_pair_requires_same_listener_and_topic(self):
        study = sample()
        study.table[phrase([3, 15, 8]), :12, 1] = 0
        result = probe(study)
        self.assertEqual(result["readings"], 4096 * 23)
        pair = result["all_suffixes"]
        self.assertEqual(pair["action_change"], 23)
        self.assertEqual(pair["with_same_topic"], 11)
        self.assertEqual(pair["majority"], 0)
        self.assertEqual(result["neither_form_taught"]["suffixes"], 255)

    def test_gate_is_primary_only_and_output_is_aggregate(self):
        study = sample()
        # Later results must never participate in the gate.
        late = Sources(study.late.owners, study.late.labels[::-1], study.late.codes)
        study = Study(study.table, study.actions, study.fields, study.train, study.held, late)
        result = audit(study)
        self.assertIs(result["passed"], True)
        self.assertEqual(result["late"]["joint"]["unanimous_wrong"], 4)
        self.assertEqual(result["late"]["unambiguous_in_teaching"]["changed_meaning"], 4)
        self.assertEqual(result["held"]["joint"]["majority_correct"], 4)
        self.assertNotIn("topic0", json.dumps(result, allow_nan=False))
        study.table.fill(0)
        self.assertIs(audit(study)["passed"], False)


if __name__ == "__main__":
    unittest.main()
