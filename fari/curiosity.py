from itertools import combinations

import numpy as np


_COLUMNS = np.arange(3)


def _pattern(column):
    first = {}
    return [first.setdefault(glyph, i) for i, glyph in enumerate(column)]


def choose(words, asked, aligned) -> int:
    """Maximize new glyph coverage, then distinguish column permutations."""
    if (
        not isinstance(words, np.ndarray)
        or words.ndim != 2
        or words.shape[1] != 3
        or words.dtype.kind not in "iu"
    ):
        raise ValueError("words must be an integer array of shape (n, 3)")
    n = len(words)
    if np.any(words < 0) or np.any(words > 15):
        raise ValueError("word glyphs must be in 0..15")
    if len(set(map(tuple, words.tolist()))) != n:
        raise ValueError("words must be unique")

    if not isinstance(asked, list) or any(
        not (
            (isinstance(i, int) and not isinstance(i, bool))
            or (isinstance(i, np.integer) and i.dtype.kind in "iu")
        )
        for i in asked
    ):
        raise ValueError("asked must be a list of integer indices")
    m = len(asked)
    if len(set(asked)) != m or any(not 0 <= i < n for i in asked):
        raise ValueError("asked indices must be distinct and in range")
    if (
        not isinstance(aligned, np.ndarray)
        or aligned.shape != (m, 3)
        or aligned.dtype.kind not in "iu"
    ):
        raise ValueError("aligned must be an integer array of shape (len(asked), 3)")
    if m == n:
        raise ValueError("no unasked words remain")
    if m == 0:
        return 0

    # Label each glyph by its first demonstration, reserving m for unseen glyphs.
    rows = np.asarray(asked, dtype=np.intp)
    first = np.full((16, 3), m, dtype=np.intp)
    np.minimum.at(first, (words[rows], _COLUMNS), np.arange(m)[:, None])
    labels = first[words, _COLUMNS]
    known = labels[rows]
    if sorted(known.T.tolist()) != sorted(_pattern(col) for col in aligned.T.tolist()):
        raise ValueError(
            "no column permutation fits the demonstrated equality patterns"
        )

    # At most three interchangeable column pairs can be distinguished in a tie.
    scores = 4 * np.count_nonzero(labels == m, axis=1)
    for a, b in combinations(range(3), 2):
        if np.array_equal(known[:, a], known[:, b]):
            scores += labels[:, a] != labels[:, b]
    scores[rows] = -1
    return int(scores.argmax())
