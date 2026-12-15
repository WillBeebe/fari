"""Latin control checks using only shuffled and relabelled toy squares."""

import unittest

import numpy as np

from fari.eliminate import ALL, _reduce, _solve, predict


def fixture(seed=33, addition=False):
    rng = np.random.default_rng(seed)
    words = (np.arange(8)[:, None] >> np.arange(3)) & 1
    deck = rng.permutation(64)
    i, j = divmod(deck, 8)
    lft, rgt, labels = [
        rng.permutation(words) * [3, 2, 4] + [9, 3, 6] for _ in range(3)
    ]
    x = np.column_stack([lft[i], rgt[j]])
    y = labels[(i + j) % 8 if addition else i ^ j]
    return x[:32], y[:32], x[32:], y[32:]


class EliminateTest(unittest.TestCase):
    def test_forced_are_correct(self):
        for seed in range(16):
            x, y, test, gold = fixture(seed, seed % 2)
            guess, forced, valid = predict(x, y, test)
            self.assertIs(valid, True)
            self.assertEqual(forced.shape, (32,))
            self.assertEqual(forced.dtype, bool)
            self.assertEqual(guess.shape, (32, 3))
            np.testing.assert_array_equal(guess[forced], gold[forced])
            for j in range(3):
                self.assertTrue(set(guess[:, j]) <= set(y[:, j]))

    def test_order_independence(self):
        x, y, test, _ = fixture()
        pred, mask, _ = predict(x, y, test)
        order = np.random.default_rng(9).permutation(32)
        reordered, forced, valid = predict(x[::-1], y[::-1], test[order])
        self.assertIs(valid, True)
        np.testing.assert_array_equal(reordered, pred[order])
        np.testing.assert_array_equal(forced, mask[order])

    def test_collision_contradiction_and_collapsed_alphabet(self):
        x, y, test, _ = fixture()
        for case in range(4):
            a, b, q = x.copy(), y.copy(), test.copy()
            if case == 0:
                q[0] = a[0]
            elif case == 1:
                # A repeated target in a row cannot have a Latin completion.
                i, j = next(
                    (i, j)
                    for i in range(32)
                    for j in range(i)
                    if (a[i, :3] == a[j, :3]).all()
                )
                b[i] = b[j]
            elif case == 2:
                b[:, 1] = 9
            else:
                b[0, 0] = 100
            guess, mask, valid = predict(a, b, q)
            self.assertIs(valid, False)
            self.assertFalse(mask.any())
            self.assertEqual(guess.shape, (32, 3))
            self.assertIn(tuple(guess[0]), set(map(tuple, b)))

    def test_exact_two_completions_and_cap(self):
        # Removing the upper left intercalate allows precisely one swap.
        board = [1 << (r ^ c) for r in range(8) for c in range(8)]
        query = [0, 1, 8, 9, 63]
        for q in query:
            board[q] = ALL
        for budget in [2, 256]:
            _, forced = _solve(board.copy(), query, limit=budget)
            # A single completion before hitting a cap is not proof.
            self.assertEqual(forced.tolist(), [False] * 4 + [True])

    def test_hidden_single(self):
        board = [ALL] * 64
        for i in range(7):
            board[i] &= ~1
        self.assertTrue(_reduce(board))
        self.assertEqual(board[7], 1)
        self.assertFalse(board[15] & 1)

    def test_shape_and_type(self):
        x, y, q, _ = fixture()
        with self.assertRaises(ValueError):
            predict(x[:-1], y, q)
        with self.assertRaises(ValueError):
            predict(x, y.astype(float), q)
