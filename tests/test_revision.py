"""Synthetic tests. No archive, personal weights, service, or model API required."""

import io
import os
import tempfile
import unittest
from contextlib import redirect_stdout
from importlib.util import find_spec
from itertools import combinations, permutations
from pathlib import Path

import numpy as np

from fari.calibration_stats import interval
from fari.calibration_vote import consensus
from fari.correction_data import seats
from fari.correction_wire import identity, parse
from fari.heritage_fit import fit, predict
from fari.revision import challenge, revise
from fari.revision_stats import compare


def fixture():
    x = np.random.default_rng(719).integers(0, 2, size=(48, 8), dtype=np.uint8)
    order = np.arange(16, dtype=np.uint8)
    old = x[:, :3].copy()
    state = fit(x, old, order)
    y = 1 - old
    mask = challenge(state, x, y)
    roots = np.arange(4)
    return [state, x, mask, 0, roots, np.stack([old, y, y, y]), order]


class TestRevision(unittest.TestCase):
    def test_rotation(self):
        r = seats()
        self.assertEqual(r.shape, (506, 9))
        for a, b in combinations(range(9), 2):
            self.assertEqual(
                set(map(tuple, r[:, (a, b)])), set(permutations(range(23), 2))
            )

    def test_reference_origin(self):
        for i in range(23):
            self.assertEqual(parse(identity(i)), i)
        for invalid in (
            np.array([1, 7], dtype=np.uint8),
            np.array([0, 19], dtype=np.uint8),
            np.array([-1, 0]),
        ):
            with self.assertRaises(ValueError):
                parse(invalid)

    def test_questioning_is_local_and_column_scoped(self):
        args = fixture()
        old, x, mask, _, _, readings, _ = args
        baseline = old.copy()
        mask[:, 0] = 0
        after, changed = revise(*args)
        np.testing.assert_array_equal(changed, [False, True, True])
        np.testing.assert_array_equal(old, baseline)
        np.testing.assert_array_equal(after[0], old[0])
        np.testing.assert_array_equal(predict(after, x)[:, 1:], readings[1, :, 1:])

    def test_repeated_and_inherited_sources(self):
        for roots in ((0, 1, 1, 1), (0, 0, 1, 2), (0, 1, 1, 3)):
            args = fixture()
            args[4] = np.array(roots)
            new, edited = revise(*args)
            self.assertFalse(edited.any())
            np.testing.assert_array_equal(new, args[0])
        args = fixture()
        args[2][:] = 0
        self.assertFalse(revise(*args)[1].any())

    def test_wrong_scout(self):
        args = fixture()
        args[5][2:] = args[5][0]
        self.assertFalse(revise(*args)[1].any())
        args[4][2] = 23
        with self.assertRaises(ValueError):
            revise(*args)

    def test_calibration(self):
        flags = np.ones((6, 3), dtype=np.uint8)
        votes = np.ones((6, 48, 3), dtype=np.uint8)
        votes[:3] = 0
        roots = np.arange(6)
        initial, _ = consensus(roots, 8, flags, votes)
        self.assertFalse(initial.any())
        flags[:3, 0] = 0
        flags[:4, 1] = 0
        actual, avail = consensus(roots, 8, flags, votes)
        self.assertEqual(avail.tolist(), [True, False, True])
        self.assertTrue(actual[:, 0].all())
        self.assertFalse(actual[:, 2].any())
        duplicate = np.array([2, 2, 2, 3, 4, 5])
        self.assertFalse(consensus(duplicate, 3, flags, votes)[1].any())
        flags[0, 0] = 2
        with self.assertRaises(ValueError):
            consensus(roots, 8, flags, votes)

    def test_padded_worlds(self):
        active = np.ones((506, 16), dtype=bool)
        active[:253, 4:] = False
        yes = active.copy()
        yes[253:] = False
        no = np.zeros_like(active)
        stats = interval(no, yes, active)
        self.assertAlmostEqual(stats["gain"], 0.5)
        self.assertLess(stats["bounds"][0], 0.5)
        scores = {
            name: no for name in ("before", "corrected", "frozen", "scout", "shuffled")
        }
        scores["successor"] = yes
        self.assertAlmostEqual(
            compare(scores, seats(), active)["rates"]["successor"], 0.5
        )
        active[0, :] = False
        with self.assertRaises(ValueError):
            compare(scores, seats(), active)

    @unittest.skipUnless(find_spec("tokenizers"), "needs the notation library")
    def test_chain_and_tamper(self):
        from fari import correction, correction_score, heritage, heritage_cold

        mask = os.umask(0o077)
        self.addCleanup(os.umask, mask)
        with tempfile.TemporaryDirectory() as tmp:
            chain, case, study = [Path(tmp) / x for x in ("chain", "case", "study")]
            with redirect_stdout(io.StringIO()):
                heritage.run(None, chain, 2, True)
                heritage_cold.prepare(None, chain, case)
                correction.run(None, chain, case, study, 2)
            report = correction_score.run(None, chain, case, study)
            arms = report["arms"]
            self.assertEqual(arms["natural"]["worlds_asked"], 0)
            self.assertEqual(arms["inverted"]["worlds_asked"], 1)
            self.assertEqual(arms["inverted"]["retained_repairs"]["hits"], 16)
            self.assertEqual(arms["echo"]["changed_lamps"], 0)
            self.assertEqual(arms["misleading"]["changed_lamps"], 0)
            self.assertEqual(report["network"]["questions"], 12)
            (study / "natural" / "F").write_bytes(bytes(45))
            with self.assertRaisesRegex(ValueError, "different successor"):
                correction_score.run(None, chain, case, study)
