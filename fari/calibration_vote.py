import numpy as np

from . import _calibration_vote_policy as _policy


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
    prior_id = int(prior)
    root_ids = [int(r) for r in roots.tolist()]
    dup_counts = [root_ids.count(r) for r in root_ids]

    for col in range(3):
        voters = [
            i
            for i in range(6)
            if _policy.voter_eligible(
                root_ids[i], prior_id, dup_counts[i], int(flags[i, col])
            )
        ]
        tier = _policy.quorum_tier(len(voters))
        n = _policy.quorum_voter_limit(tier)
        if n == 0:
            continue
        selected = voters[:n]
        col_winners = np.zeros(48, dtype=np.uint8)
        all_resolved = True
        for row in range(48):
            if n == 3:
                outcome = _policy.majority_of_3(
                    int(readings[selected[0], row, col]),
                    int(readings[selected[1], row, col]),
                    int(readings[selected[2], row, col]),
                )
            else:
                outcome = _policy.majority_of_5(
                    int(readings[selected[0], row, col]),
                    int(readings[selected[1], row, col]),
                    int(readings[selected[2], row, col]),
                    int(readings[selected[3], row, col]),
                    int(readings[selected[4], row, col]),
                )
            if isinstance(outcome, _policy.Some):
                col_winners[row] = outcome.value
            else:
                all_resolved = False
                break
        if _policy.column_available(tier, all_resolved):
            targets[:, col] = col_winners
            available[col] = True

    return targets, available
