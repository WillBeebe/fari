import numpy as np

from . import _beat_choice_policy as _policy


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
    if type(k) is not int or k < 0 or not _policy.is_valid_class_count(k):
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

    order_list = [int(v) for v in order.tolist()]
    order_valid = all(0 <= v <= 2 for v in order_list) and _policy.is_valid_order(
        order_list[0], order_list[1], order_list[2]
    )
    pulls_list = [int(v) for v in pulls.tolist()]
    rewards_list = [float(v) for v in rewards.tolist()]
    pulls_nonneg = all(n >= 0 for n in pulls_list)
    rewards_finite = bool(np.all(np.isfinite(rewards)))
    rewards_in_bounds = rewards_finite and all(
        0 <= r <= n for r, n in zip(rewards_list, pulls_list)
    )
    verdict = _policy.validate_choose_inputs(
        order_valid, pulls_nonneg, rewards_finite, rewards_in_bounds
    )
    if verdict == _policy.ChoiceValidation.InvalidOrder:
        raise ValueError("order must be a permutation of 0, 1, 2")
    if verdict == _policy.ChoiceValidation.InvalidCountsOrRewards:
        raise ValueError("invalid counts or rewards")
    if verdict == _policy.ChoiceValidation.RewardOutOfBounds:
        raise ValueError("total rewards must lie between zero and pulls")

    o0, o1, o2 = order_list
    untried = _policy.select_untried(
        pulls_list[0] == 0,
        pulls_list[1] == 0,
        pulls_list[2] == 0,
        o0,
        o1,
        o2,
    )
    if isinstance(untried, _policy.UntriedAction_PickUntried):
        return int(untried.arm)

    counts = pulls.astype(np.float64)
    scores = rewards / counts + 0.32 * np.sqrt(np.log1p(counts.sum()) / counts)
    best = scores.max()
    picked = _policy.select_best_by_order(
        bool(best - scores[0] <= 1e-10),
        bool(best - scores[1] <= 1e-10),
        bool(best - scores[2] <= 1e-10),
        o0,
        o1,
        o2,
    )
    if not isinstance(picked, _policy.Some):
        raise ValueError("failed to select winning arm")
    return int(picked.value)
