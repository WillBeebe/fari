"""No weights or provider accounts needed for the Phase V contract tests."""

import inspect
import unittest
from itertools import combinations, permutations

import numpy as np

from fari.lightbox import cluster, scene, worlds
from fari.lightbox_score import missing, physical
from fari.rewire import sparse, task
from fari.teaching import learner, prepare, unpack


def ideal():
    # Use a different pair of arbitrary symbols in each position.
    book = np.arange(18).reshape(9, 2) % 16
    anchors = np.tile(book, (23, 1, 1))
    return {"anchors": anchors, "emissions": np.repeat(anchors[..., None], 8, axis=3)}


class TestLightbox(unittest.TestCase):
    def test_rotations(self):
        seats = np.array(list(worlds()))
        self.assertEqual(seats.shape, (506, 3))
        for col in seats.T:
            self.assertEqual(np.bincount(col).tolist(), [22] * 23)
        for a, b in combinations(range(3), 2):
            self.assertEqual(
                set(map(tuple, seats[:, (a, b)])), set(permutations(range(23), 2))
            )

    def test_two_panel_design(self):
        a, b, lamps = scene(17)
        words = np.hstack([a, b])
        self.assertEqual(len(np.unique(words, axis=0)), 64)
        for panel in (a, b):
            self.assertEqual(len(np.unique(np.hstack([panel, lamps]), axis=0)), 64)
        self.assertFalse(set(map(tuple, words[:32])) & set(map(tuple, words[32:])))

    def test_teacher_views(self):
        table = ideal()
        lesson, (truth, bits, anchors, left, right) = prepare(table, (2, 8, 5), 17)
        self.assertEqual(
            [r.shape[1] for pair in lesson for r in pair], [3, 2, 3, 3, 1, 3]
        )
        x, y, q = unpack(lesson)
        emitted = table["anchors"][0, np.arange(6), np.column_stack([left, right])]
        np.testing.assert_array_equal(np.vstack([x, q]), emitted)
        np.testing.assert_array_equal(y, anchors[np.arange(3), scene(17)[2][:32]])
        self.assertTrue(physical(truth, bits, anchors).all())
        anchors[0] = anchors[0, 0]
        self.assertFalse(physical(truth, bits, anchors).any())

    def test_only_received_arrays(self):
        self.assertEqual(
            list(inspect.signature(learner).parameters),
            ["glyphs", "x_train", "y_train", "x_test", "degree"],
        )
        lesson, _ = prepare(ideal(), (0, 1, 2), 15)
        x, y, q = unpack(lesson)
        p = learner(np.eye(16), x, y, q)
        np.testing.assert_array_equal(p[::-1], learner(np.eye(16), x, y, q[::-1]))
        np.testing.assert_array_equal(p, learner(np.eye(16)[::-1], x, y, q))
        for value in (-1, 16):
            q[0, 0] = value
            with self.assertRaisesRegex(ValueError, "invalid symbol"):
                learner(np.eye(16), x, y, q)
        with self.assertRaisesRegex(ValueError, "unaligned"):
            learner(np.eye(16), x, y[:1], q)

    def test_missing_uses_only_one_side(self):
        x = np.array([[3, 2, 1], [4, 3, 2]])
        y = np.array([[6, 0, 2], [6, 0, 1]])
        np.testing.assert_array_equal(missing(x, y, x), y[::-1])

    def test_independent_local_clusters(self):
        centers, codes = cluster([[0, 1], [0, 1.1], [1, 0], [1.1, 0]], np.eye(2))
        np.testing.assert_array_equal(centers.argmax(1), codes)
        with self.assertRaisesRegex(ValueError, "degenerate"):
            cluster(np.zeros((5, 2)), np.eye(2))

    def test_sparse_support(self):
        for double in (0, 1):
            batch, (gold, _, _, wiring) = task(18, double, ideal(), (2, 1, 0))
            x, y, q = unpack(batch)
            samples = np.vstack([x, q])
            pred, support = sparse(samples, np.vstack([y, gold]), q)
            np.testing.assert_array_equal(pred, gold)
            np.testing.assert_array_equal(support, wiring)
            self.assertEqual(wiring[:, :3].sum(), 3 if double else 6)
            bad = q.copy()
            bad[0, 0] = 15
            with self.assertRaisesRegex(ValueError, "unexpected sensor"):
                sparse(x, y, bad)

    def test_blind_guest(self):
        from fari.guest_lesson import WORLDS, puzzle

        for i in range(WORLDS):
            prompt, answers, comparisons = puzzle(i)
            lessons, queries = prompt.split("Queries\n")
            self.assertEqual(len(lessons.splitlines()), 33)
            self.assertEqual(len(queries.splitlines()), 16)
            self.assertTrue(all(row.endswith(" ???") for row in queries.splitlines()))
            self.assertEqual(len(answers), 16)
            self.assertEqual(len(comparisons), 16)

    def test_clean_lesson(self):
        from contextlib import redirect_stdout
        from importlib.util import find_spec
        from io import StringIO

        from fari.lesson import demonstrate

        if not find_spec("tokenizers"):
            self.skipTest("install tokenizers to exercise the notation demo")
        out = StringIO()
        with redirect_stdout(out):
            self.assertEqual(demonstrate(), 32)
        self.assertIn("Eight verified frames", out.getvalue())
