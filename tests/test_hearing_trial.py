"""Synthetic Phase X checks with no models, study archive or live homes."""

import json
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

import numpy as np

from fari import hearing_trial as trial
from fari.improv import word_stream
from fari.transport import circuit


def synthetic():
    # Orthogonal toy words permit exactly one hit in a gallery of 64.
    lesson = (np.eye(16), np.eye(16))
    options = np.zeros((64, 16))
    options[trial.TARGETS] = np.eye(16)
    raw = [(j,) for j in range(16)]
    return (
        lesson,
        options,
        {"raw": raw, "filtered": raw[1:] + raw[:1], "audio": raw, "vision": raw},
    )


class HearingTrialTest(unittest.TestCase):
    def test_frozen_choice_and_global_pool(self):
        with TemporaryDirectory() as tmp:
            path = Path(tmp)
            margins = np.zeros((2, 23, 2))
            margins[0, :, 0] = 0.1
            margins[1, :, 1] = 0.3
            winners = np.vstack([np.zeros(23, int), np.ones(23, int)])

            def store():
                np.savez(
                    path / "routes.npz", stamp="a", winners=winners, margins=margins
                )

            store()
            actual, pooled = trial.frozen(path, "a")
            np.testing.assert_array_equal(winners, actual)
            self.assertEqual(pooled, 1)
            with self.assertRaises(ValueError):
                trial.frozen(path, "wrong")
            winners[0, 0] = 1
            store()
            with self.assertRaises(ValueError):
                trial.frozen(path, "a")

    def test_shuffled_orders(self):
        order, options = trial.questions(19, 4)
        np.testing.assert_array_equal(np.sort(order), np.arange(16))
        self.assertEqual(np.unique(options, axis=0).shape, (16, 64))
        self.assertTrue((np.sort(options, axis=1) == np.arange(64)).all())
        np.testing.assert_array_equal(options, trial.questions(19, 4)[1])
        self.assertFalse(np.array_equal(options, trial.questions(4, 19)[1]))

    def test_primary_uses_receipt_only(self):
        lesson, views, words = synthetic()
        order, options = trial.questions(2, 12)
        returned = word_stream([words["filtered"][j] for j in order])
        with patch.object(trial, "frame", return_value=(returned, "id")):
            row = trial.evaluate(
                unittest.mock.Mock(root="r"),
                None,
                words,
                0,
                0,
                order,
                options,
                lesson,
                views,
            )
        self.assertEqual(row["correct"]["selected"], 0)
        self.assertEqual(row["correct"]["pooled"], 16)

    def test_synthetic_link(self):
        lesson, views, words = synthetic()
        names = ["a", "b"]
        with (
            patch.object(trial, "LINKS", [(0, 1), (1, 0)]),
            patch.object(trial, "produce", return_value=words),
            patch.object(trial, "lesson_data", return_value=lesson),
        ):
            report = trial.hear(
                names,
                [None] * 2,
                None,
                [views] * 2,
                np.array([[0, 0], [1, 1]]),
                1,
                "12" * 32,
            )
        json.dumps(report, allow_nan=False)
        summary = report["summary"]
        self.assertEqual(summary["frames"], 4)
        self.assertEqual(summary["quiet"]["correct"]["selected"], 32)
        self.assertEqual(summary["quiet"]["correct"]["shifted"], 0)
        self.assertEqual(summary["tone"]["correct"]["selected"], 0)
        self.assertEqual(summary["tone"]["correct"]["raw"], 32)
        self.assertEqual(summary["tone"]["n"], 32)

    def test_cancellation_repeat_and_tie(self):
        lesson, views, _ = synthetic()
        for gallery, expected in ((views, int(trial.TARGETS[3])), (views * 0, None)):
            with circuit("14" * 32, "sender", "listener") as ch:
                row = trial.replay(ch, trial.tokenizer(), (3,), lesson, gallery)
                self.assertEqual(row["slot"], expected)
                ids = row["receipts"]
                self.assertEqual(ch.read(ids["reply"]).reply_to, ids["event"])
                self.assertEqual(ch.read(ids["ack"]).reply_to, ids["reply"])
                self.assertEqual(ch.read(ids["cancel"]).kind, "cancel")
                self.assertEqual(ch.count, 6)
                self.assertEqual(len(set(ids.values())), 6)
                self.assertGreaterEqual(row["transport_and_framing_ms"], 0)
