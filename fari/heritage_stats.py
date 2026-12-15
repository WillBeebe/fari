import numpy as np


def _matrix(value, shape, kinds, name):
    if not isinstance(value, np.ndarray) or np.ma.isMaskedArray(value):
        raise ValueError(f"{name} must be a NumPy array without a mask")
    array = np.asarray(value)
    if array.shape != shape or array.dtype.kind not in kinds:
        raise ValueError(f"{name} has an invalid shape or dtype")
    return array


def summarize(scores, roles):
    keys = ("C", "D", "E", "shuffled", "unrelated", "empty")
    if not isinstance(scores, dict) or scores.keys() != set(keys):
        raise ValueError(
            "scores must contain exactly C, D, E, shuffled, unrelated, empty"
        )

    roles = _matrix(roles, (506, 5), "iu", "roles")
    if np.any(roles < 0) or np.any(roles > 22):
        raise ValueError("seat IDs must be in the range 0 through 22")
    if np.any(np.diff(np.sort(roles, axis=1), axis=1) == 0):
        raise ValueError("each world must have five distinct seats")
    for column in roles.T:
        counts = np.bincount(column.astype(np.intp), minlength=23)
        if np.any(counts != 22):
            raise ValueError("each seat must occur 22 times in each column")

    world_rates = {}
    for key in keys:
        matrix = _matrix(scores[key], (506, 64), "b", key)
        world_rates[key] = matrix.mean(axis=1)
    rates = {key: float(values.mean()) for key, values in world_rates.items()}

    e = world_rates["E"]
    comparisons = ("shuffled", "unrelated", "empty", "C")
    differences = np.column_stack([e - world_rates[key] for key in comparisons])
    draws = np.empty((10_000, len(comparisons)))
    rng = np.random.default_rng(61371)
    for start in range(0, len(draws), 250):
        batch = draws[start : start + 250]
        indices = rng.integers(len(e), size=(len(batch), len(e)))
        batch[:] = differences[indices].mean(axis=1)

    tail = 0.05 / (2 * len(comparisons))
    bounds = np.quantile(draws, [tail, 1 - tail], axis=0)
    omitted = [float(e[(roles != seat).all(axis=1)].mean()) for seat in range(23)]
    return {
        "rates": rates,
        "simultaneous": dict(zip(comparisons, bounds.T.tolist(), strict=True)),
        "leave_one_out": [min(omitted), max(omitted)],
        "by_E": [float(e[roles[:, -1] == seat].mean()) for seat in range(23)],
    }
