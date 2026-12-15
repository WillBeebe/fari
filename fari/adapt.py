from itertools import permutations

import numpy as np


def _glyph_matrix(value, name, minimum):
    if not isinstance(value, np.ndarray) or value.dtype.kind not in "iu":
        raise ValueError(f"{name} must be an integer ndarray")
    if value.ndim != 2 or value.shape[1] != 3:
        raise ValueError(f"{name} must have shape (rows, 3)")
    if np.ma.is_masked(value):
        raise ValueError(f"{name} contains masked entries")

    matrix = np.asarray(value)
    if np.any(matrix < minimum) or np.any(matrix > 15):
        raise ValueError(f"{name} entries must be between {minimum} and 15")
    return matrix


def next_word(words: np.ndarray, asked: list[int], aligned: np.ndarray) -> int:
    """Select an unasked index, raising ValueError for invalid or exhausted data."""
    words = _glyph_matrix(words, "words", 0)
    aligned = _glyph_matrix(aligned, "aligned", -1)
    if np.unique(words, axis=0).shape[0] != len(words):
        raise ValueError("words must contain distinct rows")
    if not isinstance(asked, list) or len(asked) != len(aligned):
        raise ValueError("asked must be a list with one index per aligned row")

    indices = []
    seen = set()
    for index in asked:
        if isinstance(index, np.generic) and index.dtype.kind in "iu":
            index = int(index)
        if not isinstance(index, int) or isinstance(index, bool):
            raise ValueError("asked indices must be integers")  # noqa: TRY004
        if not 0 <= index < len(words) or index in seen:
            raise ValueError("asked indices must be distinct and in range")
        indices.append(index)
        seen.add(index)

    history = words[indices, :]
    maps = {}
    for slot in range(3):
        known = aligned[:, slot] >= 0
        targets = aligned[known, slot].tolist()
        for column in range(3):
            sources = history[known, column].tolist()
            pairs = set(zip(sources, targets))
            forward = dict(pairs)
            # Each distinct pair must have a distinct source and target.
            if len(forward) == len(pairs) == len(set(targets)):
                maps[slot, column] = forward

    orders = [
        order
        for order in permutations(range(3))
        if all((slot, column) in maps for slot, column in enumerate(order))
    ]
    if not orders:
        raise ValueError("no column permutation fits the known translations")

    best_index = None
    best_score = None
    for index, word in enumerate(words):
        if index in seen:
            continue

        missing = 0
        signature_counts = {}
        for order in orders:
            # A known target matches its earlier occurrences. A fresh target
            # differs from every known target in its slot by injectivity.
            signature = tuple(
                maps[slot, column].get(word[column], -1)
                for slot, column in enumerate(order)
            )
            missing += signature.count(-1)
            signature_counts[signature] = signature_counts.get(signature, 0) + 1

        indistinguishable_pairs = sum(
            count * (count - 1) // 2 for count in signature_counts.values()
        )
        score = (missing, -indistinguishable_pairs)
        if best_score is None or score > best_score:
            best_index = index
            best_score = score

    if best_index is None:
        raise ValueError("all words have been asked")
    return best_index
