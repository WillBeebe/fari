"""Synthetic-only tests of learning, disjoint inputs, process restarts and receipts."""

import io
import json
import os
import tempfile
import unittest
from contextlib import redirect_stdout
from importlib.util import find_spec
from itertools import combinations, permutations
from pathlib import Path
from unittest.mock import patch

import numpy as np

from fari import heritage, heritage_cold, heritage_score
from fari import heritage_memory as memory
from fari.heritage_fit import fit, predict
from fari.heritage_stats import summarize
from fari.heritage_worker import validate
from fari.heritage_world import alphabets, check_blocks, flip, law, roster, world

ORDER = np.arange(16, dtype=np.uint8)


def training():
    rng = np.random.default_rng(73)
    x = rng.integers(2, size=(48, 8), dtype=np.uint8)
    y = np.column_stack([x[:, 0], x[:, 1] ^ x[:, 5], x[:, 3] ^ x[:, 5] ^ x[:, 7]])
    return x, y


class LearnTest(unittest.TestCase):
    def test_small_tables(self):
        x, y = training()
        s = fit(x, y, ORDER)
        self.assertEqual(s.nbytes, 45)
        self.assertEqual(s[:, :3].tolist(), [[0, 255, 255], [1, 5, 255], [3, 5, 7]])
        np.testing.assert_array_equal(predict(s, x), y)
        np.testing.assert_array_equal(s, fit(x[::-1], y[::-1], ORDER))

    def test_misleading_order(self):
        x, y = training()
        s = fit(x, y, ORDER[::-1])
        np.testing.assert_array_equal(predict(s, x), y)
        x[:] = 4
        y[:24] = 3
        y[24:] = 15
        for order, expected in ((ORDER, 3), (ORDER[::-1], 15)):
            s = fit(x, y, order)
            self.assertTrue((s[:, 6:] == expected).all())

    def test_invalid_inputs(self):
        x, y = training()
        for args in [
            (x[1:], y, ORDER),
            (x, y, np.zeros(16)),
            (x, y, ORDER // 2),
            (x + 16, y, ORDER),
            (x.astype(float), y, ORDER),
        ]:
            with self.assertRaises(ValueError):
                fit(*args)
        x[0, 0] = 2
        with self.assertRaises(ValueError):
            fit(x, y, ORDER)

    def test_structural_state_checks(self):
        s = fit(*training(), ORDER)
        validate(s[None])
        for i, bad in [(0, 255), (0, 8), (1, 0), (2, 3), (4, 0), (6, 16), (14, 255)]:
            copy = s.copy()
            copy[0, i] = bad
            with self.assertRaises(ValueError):
                validate(copy[None])

    def test_roles(self):
        r = roster()
        self.assertEqual(r.shape, (506, 5))
        for a, b in combinations(range(5), 2):
            self.assertEqual(
                set(map(tuple, r[:, (a, b)])), set(permutations(range(23), 2))
            )

    def test_worlds_and_first_feedback(self):
        table = alphabets(None)
        examples, (y, changed) = heritage.schedule(table, roster()[:6])
        for i, r in enumerate(roster()[:6]):
            w = world(table, r, i)
            self.assertEqual(len(np.unique(w.index)), 208)
            self.assertEqual(len(np.unique(law(np.random.default_rng(i)), axis=0)), 8)
            self.assertTrue(((y[i] != changed[i]).sum(1) == 1).all())
            np.testing.assert_array_equal(flip(changed[i], w.lamp, w.position), y[i])
            self.assertEqual(
                int(np.flatnonzero(y[i, 0] != changed[i, 0])[0]), w.position
            )
        blocks = [b[0].copy() for b in examples]
        blocks[2][0] = blocks[0][0]
        with self.assertRaisesRegex(ValueError, "replayed"):
            check_blocks(blocks)

    def test_paired_statistics(self):
        sc = {
            k: np.full((506, 64), k == "E", dtype=bool)
            for k in ("C", "D", "E", "shuffled", "empty", "unrelated")
        }
        r = roster()
        summary = summarize(sc, r)
        self.assertEqual(summary["simultaneous"]["C"], [1.0, 1.0])
        self.assertEqual(summary["leave_one_out"], [1.0, 1.0])
        for malformed in (r[:, :4], np.zeros_like(r), r + 1):
            with self.assertRaises(ValueError):
                summarize(sc, malformed)
        with self.assertRaises(ValueError):
            summarize({**sc, "C": sc["C"].astype(np.uint8)}, r)


class RestartTest(unittest.TestCase):
    def test_corruption_and_wrong_role(self):
        x, y = training()
        with tempfile.TemporaryDirectory() as d:
            path = Path(d) / "D"
            seats = np.array([4, 5], dtype=np.uint8)
            args = (path, "ab" * 32, "D", "original", seats)
            q = np.stack([x, x])
            stamp = memory.learn(
                *args, q, np.stack([y, 1 - y]), np.stack([ORDER, ORDER])
            )
            original = path.read_bytes()
            self.assertEqual(len(original), 90)
            np.testing.assert_array_equal(
                memory.recall(*args, stamp, q), np.stack([y, 1 - y])
            )
            with patch.object(
                memory,
                "worker",
                side_effect=AssertionError("invalid state reached worker"),
            ):
                for i, v in [
                    (1, "cd" * 32),
                    (2, "E"),
                    (3, "changed"),
                    (4, seats[::-1]),
                ]:
                    wrong = list(args)
                    wrong[i] = v
                    with self.assertRaises(ValueError):
                        memory.recall(*wrong, stamp, q)
                for bad in (
                    original[:45],
                    original[45:] + original[:45],
                    original[:-1] + b"\xff",
                ):
                    path.write_bytes(bad)
                    with self.assertRaises(ValueError):
                        memory.recall(*args, stamp, q)
                with self.assertRaisesRegex(ValueError, "missing"):
                    memory.recall(Path(d) / "missing", *args[1:], stamp, q)

    @unittest.skipUnless(find_spec("tokenizers"), "requires the notation tokenizer")
    def test_demo_and_separate_exam(self):
        mask = os.umask(0o077)
        self.addCleanup(os.umask, mask)
        with tempfile.TemporaryDirectory() as tmp:
            root = Path(tmp) / "trial"
            with redirect_stdout(io.StringIO()):
                heritage.run(None, root, 2, True)
            report = heritage_score.run(None, root)
            self.assertEqual(report["frames"], 38)
            self.assertEqual(report["received"]["E"]["hits"], 64)
            self.assertEqual(report["one_column_response"]["E"]["hits"], 64)
            case, out = Path(tmp) / "case", Path(tmp) / "out"
            heritage_cold.prepare(None, root, case)
            self.assertEqual(
                {p.name for p in case.iterdir()}, {"case.json", "E", "questions"}
            )
            self.assertEqual((case / "E").stat().st_size, 45)
            with patch(
                "fari.heritage_world.world",
                side_effect=AssertionError("oracle invoked"),
            ):
                heritage_cold.answer(case, out, 2)
            grade = heritage_cold.grade(None, root, case, out)
            self.assertEqual(grade["word"]["hits"], 32)
            (out / "answers").write_bytes(bytes(96))
            with self.assertRaisesRegex(ValueError, "wrong exam"):
                heritage_cold.grade(None, root, case, out)
            receipt = json.loads((root / "receipt.json").read_bytes())
            receipt["arms"]["original"]["sessions"]["E"]["frames"] = 0
            (root / "receipt.json").write_text(json.dumps(receipt))
            with self.assertRaisesRegex(ValueError, "wrong transport counts"):
                heritage_score.run(None, root)
