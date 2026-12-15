"""Complete an opaque Latin square using only row and column exclusions."""

from collections import Counter
from itertools import product

import numpy as np

N = 8
ALL = (1 << N) - 1
LINES = tuple(tuple(range(i * N, (i + 1) * N)) for i in range(N)) + tuple(
    tuple(range(j, N * N, N)) for j in range(N)
)
LIMIT = 256  # bound search even for unusually underconstrained grids


def _reduce(domains):
    """Eliminate used symbols and enforce naked and hidden singles to a fixpoint."""
    while True:
        changed = False
        for line in LINES:
            used = 0
            for cell in line:
                mask = domains[cell]
                if not mask & (mask - 1):
                    if not mask or used & mask:
                        return False
                    used |= mask
            if used == ALL:
                continue
            once = many = 0
            for cell in line:
                mask = domains[cell]
                if mask & (mask - 1):
                    free = mask & ~used
                    if not free:
                        return False
                    if free != mask:
                        domains[cell] = free
                        changed = True
                    many |= once & free
                    once |= free
            if once | used != ALL:
                return False
            singles = once & ~many
            if singles:
                for cell in line:
                    candidate = domains[cell] & singles
                    if candidate:
                        if candidate & (candidate - 1):
                            return False
                        if domains[cell] != candidate:
                            domains[cell] = candidate
                            changed = True
        if not changed:
            return True


def _solve(domains, query, limit=LIMIT):
    """Count consistent completions. A capped search never certifies sample unanimity."""
    if not _reduce(domains):
        return None
    votes = [[0] * N for _ in query]
    nodes = found = 0
    capped = False

    def visit(board):
        nonlocal nodes, found, capped
        nodes += 1
        options = N + 1
        branch = None
        for cell in query:
            count = board[cell].bit_count()
            if 1 < count < options:
                branch = cell
                options = count
                if count == 2:
                    break
        if branch is None:
            found += 1
            for cell, tally in zip(query, votes, strict=True):
                tally[board[cell].bit_length() - 1] += 1
            return
        mask = board[branch]
        while mask:
            if nodes >= limit:
                capped = True
                return
            child = board.copy()
            child[branch] = mask & -mask
            mask &= mask - 1
            if _reduce(child):
                visit(child)

    visit(domains)
    if not found:
        return None
    guesses = [row.index(max(row)) for row in votes]
    forced = [
        domains[cell].bit_count() == 1 if capped else max(row) == found
        for cell, row in zip(query, votes, strict=True)
    ]
    return guesses, np.array(forced, dtype=bool)


def predict(x, y, test):
    """Return marginal modes, proven cells and validity, in the supplied query order.

    Infer two glyphs per target position from lessons alone. The six input
    positions are opaque row/column keys. A collision, contradiction or lack
    of a completion within budget gives a training-mode fallback, no proofs
    and valid=False. Ties use the lexicographically first output tuple.
    """
    x, y, test = map(np.asarray, (x, y, test))
    if x.shape != (32, 6) or y.shape != (32, 3) or test.shape != (32, 6):
        raise ValueError("expected 32 lesson pairs, triples and query pairs")
    if any(a.dtype.kind not in "iu" for a in (x, y, test)):
        raise ValueError("integer glyphs required")
    labels = list(map(tuple, y.tolist()))

    def invalid():
        hist = Counter(labels)
        mode = min(hist, key=lambda z: (-hist[z], z))
        return (
            np.tile(np.array(mode, dtype=y.dtype), (32, 1)),
            np.zeros(32, dtype=bool),
            False,
        )

    columns = [sorted(set(column)) for column in zip(*labels, strict=True)]
    if any(len(c) != 2 for c in columns):
        return invalid()
    alphabet = list(product(*columns))
    codes = {label: 1 << i for i, label in enumerate(alphabet)}
    pairs = x.tolist() + test.tolist()
    left = [tuple(pair[:3]) for pair in pairs]
    right = [tuple(pair[3:]) for pair in pairs]
    rows = {r: i for i, r in enumerate(sorted(set(left)))}
    cols = {c: j for j, c in enumerate(sorted(set(right)))}
    if len(rows) != N or len(cols) != N:
        return invalid()
    positions = [N * rows[r] + cols[c] for r, c in zip(left, right, strict=True)]
    if len(set(positions)) != N * N:
        return invalid()
    domains = [ALL] * (N * N)
    for cell, label in zip(positions[:32], labels, strict=True):
        domains[cell] = codes[label]
    result = _solve(domains, sorted(positions[32:]))
    if result is None:
        return invalid()
    guesses, forced = result
    order = np.argsort(np.argsort(positions[32:]))
    return np.asarray(alphabet, dtype=y.dtype)[guesses][order], forced[order], True
