import numpy as np

from . import _revision_policy as _policy
from .heritage_fit import fit, predict


def _check_uint8(name, array, shape, upper=15):
    if not isinstance(array, np.ndarray) or array.dtype != np.uint8:
        raise ValueError(f"{name} must be a uint8 array")
    if array.shape != shape:
        raise ValueError(f"{name} must have shape {shape}")
    if np.any(array > upper):
        raise ValueError(f"{name} values must be in 0..{upper}")


def _check_inputs(state, x):
    _check_uint8("state", state, (3, 15), 255)
    _check_uint8("x", x, (48, 8))


def challenge(state, x, scout):
    _check_inputs(state, x)
    _check_uint8("scout", scout, (48, 3))
    return (predict(state, x) != scout).astype(np.uint8)


def revise(state, x, mask, prior, roots, readings, order):
    _check_inputs(state, x)
    _check_uint8("mask", mask, (48, 3), 1)
    _check_uint8("readings", readings, (4, 48, 3))
    _check_uint8("order", order, (16,))

    if np.unique(order).size != 16:
        raise ValueError("order must be a permutation of 0..15")
    if (
        not isinstance(prior, (int, np.integer))
        or np.asarray(prior).dtype.kind not in "iu"
        or not 0 <= int(prior) <= 22
    ):
        raise ValueError("prior must be an integer in 0..22")
    if (
        not isinstance(roots, np.ndarray)
        or roots.shape != (4,)
        or roots.dtype.kind not in "iu"
        or np.any(roots < 0)
        or np.any(roots > 22)
    ):
        raise ValueError("roots must be an integer array of shape (4,) in 0..22")

    new = state.copy()
    changed = np.zeros(3, dtype=bool)
    prior_id = int(prior)
    root_ids = [int(r) for r in roots.tolist()]
    dup_counts = [root_ids.count(r) for r in root_ids]
    independent = [
        i
        for i in range(4)
        if _policy.root_is_independent(root_ids[i], prior_id, dup_counts[i])
    ]
    quorum = _policy.revision_quorum(len(independent), bool(mask.any()))
    if quorum == _policy.RevisionQuorum.Skip:
        return new, changed

    inherited = predict(state, x)
    targets = inherited.copy()
    resolved = np.zeros((48, 3), dtype=bool)
    for row in range(48):
        for col in range(3):
            if quorum == _policy.RevisionQuorum.Vote3:
                outcome = _policy.majority_of_3(
                    int(readings[independent[0], row, col]),
                    int(readings[independent[1], row, col]),
                    int(readings[independent[2], row, col]),
                )
            else:
                outcome = _policy.majority_of_4(
                    int(readings[independent[0], row, col]),
                    int(readings[independent[1], row, col]),
                    int(readings[independent[2], row, col]),
                    int(readings[independent[3], row, col]),
                )
            if isinstance(outcome, _policy.Some):
                targets[row, col] = outcome.value
                resolved[row, col] = True

    candidate = fit(x, targets, order)
    proposed = predict(candidate, x)
    old_errors = np.count_nonzero(inherited != targets, axis=0)
    new_errors = np.count_nonzero(proposed != targets, axis=0)

    for col in range(3):
        if _policy.accept_column_revision(
            bool(mask[:, col].any()),
            bool(resolved[:, col].all()),
            int(old_errors[col]),
            int(new_errors[col]),
        ):
            changed[col] = True
            new[col] = candidate[col]
    return new, changed
