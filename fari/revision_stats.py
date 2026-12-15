import numpy as np


def compare(scores, seats, valid):
    """Compare revisions using equally weighted worlds and paired bootstrap draws."""
    keys = ("before", "corrected", "successor", "frozen", "shuffled", "scout")
    pairs = (
        ("corrected", "before"),
        ("successor", "frozen"),
        ("successor", "shuffled"),
        ("successor", "scout"),
    )

    def checked_array(name, value, shape, kinds):
        if not isinstance(value, np.ndarray) or value.dtype.kind not in kinds:
            raise TypeError(f"{name} must be an ndarray with dtype kind in {kinds}")
        if value.shape != shape or np.ma.is_masked(value):
            raise ValueError(f"{name} must have shape {shape} and no masked entries")
        return np.asarray(value)

    if not isinstance(scores, dict) or set(scores) != set(keys):
        raise ValueError(f"scores must be a dict with exactly the keys {keys}")
    valid = checked_array("valid", valid, (506, 16), "b")
    counts = valid.sum(axis=1)
    if np.any(counts < 4):
        raise ValueError("each world must have at least four valid entries")

    seats = checked_array("seats", seats, (506, 9), "iu")
    if np.any(seats < 0) or np.any(seats > 22):
        raise ValueError("seat IDs must be in the range 0..22")
    seats = seats.astype(np.intp, copy=False)
    ordered = np.sort(seats, axis=1)
    if np.any(ordered[:, 1:] == ordered[:, :-1]):
        raise ValueError("each world must have nine distinct seat IDs")
    for role in seats.T:
        if np.any(np.bincount(role, minlength=23) != 22):
            raise ValueError("each seat ID must occur 22 times per role")

    accuracy = {}
    for key in keys:
        cells = checked_array(key, scores[key], valid.shape, "b")
        accuracy[key] = (cells & valid).sum(axis=1) / counts

    differences = np.column_stack([accuracy[a] - accuracy[b] for a, b in pairs])
    rng = np.random.default_rng(712447)
    bootstrap = np.empty((10000, len(pairs)))
    for start in range(0, len(bootstrap), 100):
        batch = bootstrap[start : start + 100]
        worlds = rng.integers(506, size=(len(batch), 506))
        batch[:] = differences[worlds].mean(axis=1)

    tail = 0.05 / (2 * len(pairs))
    limits = np.quantile(bootstrap, [tail, 1 - tail], axis=0).T
    return {
        "rates": {key: float(accuracy[key].mean()) for key in keys},
        "intervals": {
            f"{a}-{b}": bounds.tolist() for (a, b), bounds in zip(pairs, limits)
        },
        "by_final": [
            float(accuracy["successor"][seats[:, 5] == i].mean()) for i in range(23)
        ],
    }
