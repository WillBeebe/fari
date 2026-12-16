import numpy as np


def _array(value, kinds):
    try:
        a = np.asarray(value)
    except (TypeError, OverflowError) as exc:
        raise ValueError("invalid array") from exc
    if a.dtype.kind not in kinds or np.ma.is_masked(value):
        raise ValueError("invalid array elements")
    if isinstance(value, (list, tuple)) and any(
        isinstance(v, (bool, np.bool_)) for v in np.asarray(value, dtype=object).flat
    ):
        raise ValueError("boolean elements are invalid")
    return a


def fit(x, y, k):
    if type(k) is not int or k < 2:
        raise ValueError("k must be a Python int of at least 2")
    x = _array(x, "iuf")
    y = _array(y, "iu")
    if x.ndim != 2 or x.size == 0:
        raise ValueError("x must be a nonempty matrix")
    if not np.all((x >= 0) & (x <= 1)):
        raise ValueError("features must be finite and in [0, 1]")
    if y.shape != (x.shape[0],) or np.any(y < 0) or np.any(y >= k):
        raise ValueError("expected one label in [0, k) per row")

    design = np.column_stack((x.astype(np.float64), np.ones(x.shape[0])))
    targets = y[:, None] == np.arange(k)
    gram = design.T @ design + 0.15 * np.eye(design.shape[1])
    return np.linalg.solve(gram, design.T @ targets)


def choose(pulls, rewards, order):
    pulls = _array(pulls, "iu")
    rewards = _array(rewards, "iuf")
    order = _array(order, "iu")
    if any(a.shape != (3,) for a in (pulls, rewards, order)):
        raise ValueError("each input must have shape (3,)")
    if sorted(order.tolist()) != [0, 1, 2]:
        raise ValueError("order must be a permutation of 0, 1, 2")
    if np.any(pulls < 0) or not np.all(np.isfinite(rewards)):
        raise ValueError("invalid counts or rewards")
    if any(not 0 <= r <= n for r, n in zip(rewards.tolist(), pulls.tolist())):
        raise ValueError("total rewards must lie between zero and pulls")

    for arm in order:
        if pulls[arm] == 0:
            return int(arm)

    counts = pulls.astype(np.float64)
    scores = rewards / counts + 0.32 * np.sqrt(np.log1p(counts.sum()) / counts)
    best = scores.max()
    return next(int(arm) for arm in order if best - scores[arm] <= 1e-10)
