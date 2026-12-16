"""Synthetic Phase XI streams, disposable Comlink handsets and temporary journals."""

import sqlite3
import unittest
from concurrent.futures import ThreadPoolExecutor
from contextlib import closing
from dataclasses import replace
from pathlib import Path
from tempfile import TemporaryDirectory
from unittest.mock import patch

import numpy as np

from fari.beat_choice import choose, fit
from fari.beat_senses import measure
from fari.beat_stream import Bench, Journal, stream
from fari.beat_studio import Bank, Listener, Memory, alphabet, render, schedule
from fari.pulse import deliver, tokenizer
from fari.transport import circuit


def call():
    return circuit("ab" * 32, "synthetic-sender", "synthetic-listener")


def block(i, sight=1, note=None):
    # All four pitches (including silence) and two identical four-beat phrases.
    return render(
        sight, i % 4 if note is None else note, 0, -1, np.random.default_rng(i)
    )


class StreamTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        artist = {"atoms": np.random.default_rng(89).normal(size=(16, 88))}
        cls.bank = Bank(0, artist)
        cls.scale = alphabet(artist)
        cls.tok = tokenizer()

    def setUp(self):
        self.memory = Memory()

    def play(self, ch, source=block, brief="echo", score="CEG-CEG-"):
        return stream(
            ch,
            self.tok,
            self.scale,
            self.bank,
            self.memory,
            source,
            brief,
            score,
            pace=False,
        )

    def test_cancel_at_each_beat_before_any_action_or_credit(self):
        self.memory.credit(0, 1, (1, 1, 7, 1))
        pulls, rewards = self.memory.pulls.copy(), self.memory.rewards.copy()
        for stop in range(8):
            observed = []

            def source(i, observed=observed, stop=stop):
                observed.append(i)
                return None if i == stop else block(i)

            with (
                self.subTest(stop=stop),
                call() as ch,
                patch("fari.beat_stream.deliver", wraps=deliver) as sends,
            ):
                self.assertIsNone(self.play(ch, source))
                self.assertEqual(observed, list(range(stop + 1)))
                kinds = [d.args[3] for d in sends.call_args_list]
                expected = ["teach"] + ["part"] * stop
                if stop:
                    expected.append("cancel")
                self.assertEqual(kinds, expected)
                self.assertEqual(ch.count, len(expected))
                np.testing.assert_array_equal(self.memory.pulls, pulls)
                np.testing.assert_array_equal(self.memory.rewards, rewards)

    def test_bad_reassembly_stops_before_echo(self):
        for change in (lambda t: t[:-1], lambda t: (t[0] ^ 1, *t[1:])):

            def corrupt(*args, change=change):
                frame = deliver(*args)
                if frame.kind == "end":
                    return replace(frame, tokens=change(frame.tokens))
                return frame

            with call() as ch, patch("fari.beat_stream.deliver", side_effect=corrupt):
                with self.assertRaises(ValueError):
                    self.play(ch)
                self.assertEqual(ch.count, 10)
                self.assertFalse(self.memory.pulls.any())

    def test_only_one_finish_after_all_eight_parts(self):
        listener = Listener(self.bank, self.memory, self.scale)
        word = tuple(self.scale[x] for x in measure(*block(0)))
        for _ in range(7):
            listener.hear(word)
        with self.assertRaises(ValueError):
            listener.finish(word * 7)
        listener.hear(word)
        listener.finish(word * 8)
        with self.assertRaises(ValueError):
            listener.finish(word * 8)
        with self.assertRaises(ValueError):
            listener.hear(word)

    def test_twins_share_only_the_observed_prefix(self):
        with call() as ch:
            first = self.play(ch)
        with (
            call() as ch,
            patch.object(self.bank, "predict", wraps=self.bank.predict) as predict,
        ):

            def twin(i):
                # Beat i must be inferred before the source supplies beat i+1.
                self.assertEqual(predict.call_count, i)
                return block(i) if i < 4 else block(i, sight=2, note=1)

            second = self.play(ch, twin, "climb", "CEG-EEEE")
            self.assertEqual(predict.call_count, 8)
        self.assertEqual(first["prefix"][:4], second["prefix"][:4])
        self.assertNotEqual(first["prefix"][4]["heard"], second["prefix"][4]["heard"])
        self.assertTrue(first["confirm"])
        self.assertFalse(second["confirm"])
        with call() as ch:
            relabeled = self.play(ch, brief="hush")
        self.assertEqual(relabeled["prefix"], first["prefix"])
        self.assertEqual(relabeled["confirm"], first["confirm"])
        self.assertNotEqual(relabeled["valid"], first["valid"])

    def test_restart_rejects_reused_event_and_reopened_slot_atomically(self):
        slot = {"phase": "learn", "wave": 0, "seat": "listener", "peer": "sender"}
        with call() as ch:
            original = self.play(ch) | slot
        with call() as ch:
            fresh = self.play(ch) | slot
        self.assertNotEqual(original["event"], fresh["event"])
        # Exercise the commit-before-credit boundary without loading an archive.
        bench = Bench.__new__(Bench)
        bench.memories = [self.memory]
        with TemporaryDirectory() as tmp, ThreadPoolExecutor(1) as pool:
            path = Path(tmp) / "calls.sqlite"
            with (
                closing(Journal(path)) as log,
                patch.object(bench, "call", return_value=original),
            ):
                bench.wave(pool, log, "learn", 0, [None])
                before = log.read()
            self.assertEqual(len(before), 1)
            self.assertEqual(self.memory.pulls.sum(), 1)
            rewards = self.memory.rewards.copy()
            with closing(Journal(path)) as log:
                for repeat in (original, fresh, original | {"wave": 1}):
                    with (
                        patch.object(bench, "call", return_value=repeat),
                        self.assertRaises(sqlite3.IntegrityError),
                    ):
                        bench.wave(pool, log, "learn", repeat["wave"], [None])
                with self.assertRaises(sqlite3.IntegrityError):
                    log.commit([fresh | {"wave": 1}, original])
                self.assertEqual(log.read(), before)
                self.assertEqual(self.memory.pulls.sum(), 1)
                np.testing.assert_array_equal(self.memory.rewards, rewards)

    def test_all_arms_and_contexts_are_reachable(self):
        self.assertEqual(len(set(self.bank.ids)), 3)
        for seat in range(23):
            memory = Memory()
            for item in schedule(seat)[:22]:
                arm = memory.route(item.lamp, self.bank.priority)
                memory.credit(item.lamp, arm, (1, 1, 8, 1))
            self.assertTrue((memory.pulls > 0).all(), seat)
        for arm in range(3):
            for sight in range(3):
                for note in range(4):
                    features = measure(*block(0, sight, note))[1:]
                    v, a = self.bank.predict(arm, features)
                    self.assertEqual((v.argmax(), a.argmax()), (sight, note))


class ChoiceTest(unittest.TestCase):
    def test_fit_shape_regularization_and_invalid_inputs(self):
        x, y = [[0.0], [1.0]], [0, 1]
        design = np.array([[0, 1], [1, 1]])
        weights = fit(x, y, 2)
        np.testing.assert_allclose(
            (design.T @ design + 0.15 * np.eye(2)) @ weights, design.T, atol=1e-12
        )
        for args in (
            ([], [], 2),
            ([[1], [False]], y, 2),
            ([[0], [np.nan]], y, 2),
            ([[0], [1.01]], y, 2),
            (np.ma.array(x, mask=[[0], [1]]), y, 2),
            (x, [0], 2),
            (x, [0, 1.0], 2),
            (x, [0, True], 2),
            (x, [-1, 1], 2),
            (x, [0, 2], 2),
            (x, y, 1),
            (x, y, 2.0),
        ):
            with self.subTest(args=args), self.assertRaises(ValueError):
                fit(*args)

    def test_choice_priority_experience_and_strict_inputs(self):
        pulls, rewards, order = [1, 1, 1], [0, 1, 0], [2, 0, 1]
        self.assertEqual(choose([0, 1, 0], rewards, order), 2)
        self.assertEqual(choose(pulls, [1, 1, 1], order), 2)
        self.assertEqual(choose(pulls, rewards, order), 1)
        for args in (
            ([1, 1], rewards, order),
            ([1, 1.0, 1], rewards, order),
            ([True, 1, 1], rewards, order),
            ([1, -1, 1], rewards, order),
            (pulls, [0, np.inf, 0], order),
            (pulls, [0, -0.1, 0], order),
            (pulls, [0, 1.1, 0], order),
            (pulls, [0, True, 0], order),
            (pulls, rewards, [1, 2, 2]),
            (pulls, rewards, [0, True, 2]),
        ):
            with self.subTest(args=args), self.assertRaises(ValueError):
                choose(*args)
