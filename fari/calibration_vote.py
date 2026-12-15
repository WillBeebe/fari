import numpy as np


def consensus(roots, prior, flags, readings):
    if not isinstance(roots, np.ndarray) or roots.shape != (6,):
        raise ValueError("roots must be an array of shape (6,)")
    if roots.dtype.kind not in "iu" or np.any((roots < 0) | (roots > 22)):
        raise ValueError("roots must contain integer IDs in 0..22")
    if (
        not isinstance(prior, (int, np.integer))
        or isinstance(prior, (bool, np.timedelta64))
        or not 0 <= prior <= 22
    ):
        raise ValueError("prior must be an integer ID in 0..22")

    for name, array, shape, limit in (
        ("flags", flags, (6, 3), 1),
        ("readings", readings, (6, 48, 3), 15),
    ):
        if (
            not isinstance(array, np.ndarray)
            or array.shape != shape
            or array.dtype != np.uint8
            or np.any(array > limit)
        ):
            raise ValueError(f"Invalid {name} shape, dtype or range")

    targets = np.zeros((48, 3), dtype=np.uint8)
    available = np.zeros(3, dtype=bool)
    counts = np.count_nonzero(roots[:, None] == roots, axis=1)
    eligible = (roots != prior) & (counts == 1)

    for col in range(3):
        voters = np.flatnonzero(eligible & (flags[:, col] == 1))
        if voters.size < 3:
            continue
        n = 5 if voters.size >= 5 else 3
        votes = readings[voters[:n], :, col]
        winners = np.sort(votes, axis=0)[n // 2]
        if np.all(np.count_nonzero(votes == winners, axis=0) > n // 2):
            targets[:, col] = winners
            available[col] = True

    return targets, available
