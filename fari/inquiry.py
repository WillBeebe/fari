import numpy as np


def _unit_rows(values, width=None):
    a = np.asarray(values)
    if a.ndim != 2 or (width is not None and a.shape[1] != width):
        raise ValueError("Invalid matrix dimensions")
    if a.dtype.kind not in "buif" or not np.isfinite(a).all() or (a < 0).any():
        raise ValueError("Expected finite, nonnegative real entries")

    peak = a.max(axis=1, keepdims=True, initial=0)
    scaled = np.divide(
        a, np.where(peak == 0, 1, peak), dtype=np.result_type(a.dtype, np.float64)
    )
    scaled = scaled.astype(np.float64, copy=False)
    norm = np.linalg.norm(scaled, axis=1, keepdims=True)
    return scaled / np.where(norm == 0, 1, norm)


def _precision(rows):
    return 0.15 * np.eye(16) + rows.T @ rows


def ask(bag, asked):
    rows = _unit_rows(bag, 16)
    used = np.zeros(len(rows), dtype=bool)
    for i in asked:
        if isinstance(i, (bool, np.bool_)) or not isinstance(i, (int, np.integer)):
            raise ValueError("Expected integer row indices")  # noqa: TRY004
        if not 0 <= i < len(rows) or used[i]:
            raise ValueError("Expected distinct row indices within the bag")
        used[i] = True

    indices = np.flatnonzero(~used)
    if indices.size == 0:
        raise ValueError("No unasked rows remain")
    prior = rows[used]
    candidates = rows[indices]

    # Every nonzero row orthogonal to all prior rows attains the upper bound.
    orthogonal = candidates.any(axis=1) & ~candidates[:, prior.any(axis=0)].any(axis=1)
    if orthogonal.any():
        return int(indices[orthogonal.argmax()])

    solved = np.linalg.solve(_precision(prior), candidates.T)
    scores = np.einsum("ij,ji->i", candidates, solved)
    return int(indices[scores.argmax()])


def listen(train, observed, test):
    x = _unit_rows(train, 16)
    y = _unit_rows(observed)
    queries = _unit_rows(test, 16)
    if len(x) != len(y):
        raise ValueError("Each training row requires one observation")
    weights = np.linalg.solve(_precision(x), x.T @ y)
    return queries @ weights
