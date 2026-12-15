"""Public synthetic checks only. No home, cloud or model access."""

import json
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

import numpy as np

from fari.emphasis import weight
from fari.improv import (
    LINKS,
    MENU,
    ask,
    choices,
    counts,
    fit_speaker,
    listen,
    observations,
    parse,
    speak,
    unit,
    word_stream,
)
from fari.improv_detail import amend, challenge, problem
from fari.improv_detail_score import distinct
from fari.mirror import put
from fari.motif import learn, sing
from fari.paired import changes
from fari.postcards import choice


class ImprovTest(unittest.TestCase):
    def test_signal(self):
        words = [(0,), (15, 7), (8, 8, 1, 5, 0)]
        self.assertEqual(parse(word_stream(words), 3), words)
        np.testing.assert_array_equal(counts(words), counts([w[::-1] for w in words]))
        for bad in ([0], [3, 0, 6], [6, 0, 1, 2, 3, 4, 5], [1, -1], [1, 16]):
            with self.assertRaises(ValueError):
                parse(np.array(bad), 1)
        with self.assertRaises(ValueError):
            parse(word_stream(words), 2)

    def test_shapes(self):
        x = np.eye(16)
        copy = x.copy()
        atoms = learn(x, x)
        np.testing.assert_array_equal(x, copy)
        np.testing.assert_allclose(np.linalg.norm(atoms, axis=1), 1)
        self.assertEqual(sing(x, atoms), [(i,) for i in range(16)])
        self.assertEqual(sing(x[:2] + x[2:4], atoms), [(0, 2), (1, 3)])
        with self.assertRaises(ValueError):
            learn(-x, x)

    def test_no_shared_ids(self):
        example = observations(501, 0)
        self.assertEqual(example.shape, (48, 88))
        glyphs = np.random.default_rng(27).normal(size=(16, 192))
        state = fit_speaker(example, glyphs, 501, 0)
        self.assertEqual(len(speak(state, observations(501, 0, True))), 16)
        self.assertEqual(len(set(LINKS)), 506)
        for a, b in LINKS:
            held, offer = choices(501, a, b)
            np.testing.assert_array_equal(np.sort(held), np.arange(16))
            np.testing.assert_array_equal((offer == held[:, None]).sum(1), np.ones(16))

    def test_uncertainty(self):
        menu = np.vstack((np.eye(16), np.eye(16)))
        ids = []
        for _ in range(MENU):
            ids.append(ask(menu, ids))
        self.assertEqual(ids[:16], list(range(16)))
        with self.assertRaises(ValueError):
            ask(menu, ids)
        with self.assertRaises(ValueError):
            ask(menu, [1, 1])
        with self.assertRaises(ValueError):
            listen(menu, menu[:2], menu)

    def test_extra(self):
        rows, options, random = problem(8, 1, 2)
        self.assertEqual(len(np.unique(rows)), 64)
        self.assertTrue((np.sort(options, axis=1) == np.arange(64)).all())
        self.assertEqual(len(np.unique(random)), 32)
        x = np.zeros((64, 16))
        mask = challenge(np.arange(64))
        revised = amend(x, mask, np.zeros(32, int), 0.25)
        self.assertEqual(revised.sum(), 8.0)
        self.assertEqual(x.sum(), 0)
        self.assertEqual(distinct(np.array([[2, 4], [1, 2], [3, 0], [0, 0]])), 3)

    def test_leave_one_out_matches_direct_solves(self):
        rng = np.random.default_rng(103)
        grid = [0.0, 0.0625, 0.125, 0.25, 0.5, 0.75, 1.0]
        for _ in range(12):
            x = counts(rng.integers(16, size=(16, 2)))
            y = rng.random((16, 31))
            more = rng.integers(16, size=16)
            score = np.zeros(len(grid))
            for i in range(16):
                keep = np.arange(16) != i
                test = x[i] + np.array(grid)[:, None] * np.eye(16)[more[i]]
                pred = unit(listen(x[keep], y[keep], test))
                score += pred @ unit(y)[i]
            best = next(
                a for a, r in zip(grid, score, strict=True) if r >= score.max() - 1.6e-9
            )
            self.assertEqual(weight(x, y, more), best)

    def test_paired(self):
        base = np.array([[0, 0], [1, 0], [1, 0]], bool)
        new = np.array([[1, 1], [0, 1], [0, 1]], bool)
        mask = np.array([[1, 1], [1, 1], [0, 0]], bool)
        result = changes(base, new, mask)
        self.assertEqual(
            [result[k] for k in ("n", "fixed", "lost", "improved_pairs", "tied_pairs")],
            [4, 3, 1, 1, 1],
        )

    def test_explicit_choice_and_private_turn(self):
        self.assertEqual(choice("I pick Kite for Neo3.", ["neo1", "neo3"]), "neo3")
        self.assertIsNone(choice("Pass. Maybe Echo.", ["Echo"]))
        self.assertIsNone(choice("Rain and Echo", ["Rain", "Echo"]))
        with TemporaryDirectory() as root:
            path = Path(root) / "turn.json"
            put(path, {"x": "hello"})
            self.assertEqual(json.loads(path.read_text()), {"x": "hello"})
            self.assertEqual(path.stat().st_mode & 0o077, 0)
            with self.assertRaises(FileExistsError):
                put(path, {"x": "again"})
