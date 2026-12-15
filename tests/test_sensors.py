"""Synthetic observations and a deterministic stand-in for the frozen layer."""

import unittest
from pathlib import Path
from types import SimpleNamespace
from unittest.mock import patch

import numpy as np

from fari import sensors


class Alphabet:
    def encode(self, text, *, add_special_tokens):
        if add_special_tokens:
            raise ValueError("unexpected additional template")
        return SimpleNamespace(ids=list(map(ord, text)))


def sums(ids, mask):
    # Distinct content values across positions expose accidental averaging of
    # structural tokens and padding. One dimension per possible readout.
    return np.repeat((ids * mask).sum(1)[:, None], sensors.DIM, axis=1).astype(np.float32)


class ProjectionTests(unittest.TestCase):
    def test_template_and_positions(self):
        seen = []

        def capture(ids, mask):
            seen.append((ids, mask))
            return sums(ids, mask)

        with patch.object(sensors, "_sensor", return_value=(Alphabet(), capture)) as backend:
            actual = sensors.project(".", np.int64(22), ["a", "az", "a"])
        backend.assert_called_once_with(Path.cwd().resolve(), 22)
        ids, mask = seen[0]
        np.testing.assert_array_equal(ids, [[1,3,97,5,0], [1,3,97,122,5], [1,3,97,5,0]])
        np.testing.assert_array_equal(mask, [[0,0,1,0,0], [0,0,1,1,0], [0,0,1,0,0]])
        self.assertEqual(actual.shape, (3, 192))
        self.assertEqual(actual.dtype, np.float32)
        np.testing.assert_array_equal(actual[:,0], [97.,109.5,97.])

    def test_windows_are_pooled_by_token_count_across_batches(self):
        # The first window lands in one batch and the tail starts the next.
        long = "a"*109 + "z"
        texts = ["c"]*(sensors.BATCH-1) + [long, "d"]
        with patch.object(sensors, "_sensor", return_value=(Alphabet(), sums)):
            batch = sensors.project(Path.cwd(), 0, texts)
            alone = sensors.project(Path.cwd(), 0, [long])
        np.testing.assert_array_equal(batch[-2], alone[0])
        np.testing.assert_allclose(batch[-2], (109*97+122)/110)
        np.testing.assert_array_equal(batch[-1], 100)
        np.testing.assert_array_equal(batch[:-2], 99)

    def test_invalid_inputs_rejected_before_loading_a_model(self):
        with patch.object(sensors, "_sensor") as backend:
            for seat in (True, np.bool_(False), 1.0, -1, 23, "0"):
                with self.subTest(seat=seat), self.assertRaises(ValueError):
                    sensors.project(".", seat, ["an orange bicycle"])
            for texts in ("single string", [None], [1], ["valid", "  "], [""]):
                with self.subTest(texts=texts), self.assertRaises(ValueError):
                    sensors.project(".", 0, texts)
            empty = sensors.project(".", 0, [])
            self.assertEqual(empty.shape, (0,192))
            self.assertEqual(empty.dtype, np.float32)
            backend.assert_not_called()

    def test_invalid_embeddings_and_empty_content_stop_projection(self):
        def bad(ids, mask):
            return sums(ids, mask)*np.nan

        with patch.object(sensors, "_sensor", return_value=(Alphabet(),bad)), self.assertRaises(ValueError):
            sensors.project(".", 1, ["a synthetic observation"])
        empty = SimpleNamespace(encode=lambda *args, **kwargs: SimpleNamespace(ids=[]))
        with patch.object(sensors, "_sensor", return_value=(empty,sums)), self.assertRaises(ValueError):
            sensors.project(".", 1, ["missing tokens"])


if __name__ == "__main__":
    unittest.main()
