import numpy as np

_ALPHAS = (0.0, 0.0625, 0.125, 0.25, 0.5, 0.75, 1.0)


def _unit_rows(a):
    scale = np.max(np.abs(a), axis=1, keepdims=True)
    scaled = a / np.where(scale > 0, scale, 1.0)
    norm = np.linalg.norm(scaled, axis=1, keepdims=True)
    return scaled / np.where(norm > 0, norm, 1.0), scale, norm


def weight(x, y, more) -> float:
    x, y, more = map(np.asarray, (x, y, more))
    if x.ndim != 2 or x.shape[1] != 16 or x.shape[0] < 3:
        raise ValueError("x must have shape (n, 16) with n >= 3")
    n = x.shape[0]
    if y.ndim != 2 or y.shape[0] != n or y.shape[1] == 0:
        raise ValueError("y must have shape (n, d) with d >= 1")
    if (
        more.shape != (n,)
        or more.dtype.kind not in "iu"
        or np.any(more < 0)
        or np.any(more > 15)
    ):
        raise ValueError("more must contain n integers in [0, 15]")

    for name, a in (("x", x), ("y", y)):
        if (
            a.dtype.kind not in "iuf"
            or not np.isfinite(a).all()
            or np.any(a < 0)
            or not a.any(axis=1).all()
        ):
            raise ValueError(
                f"{name} must contain finite nonnegative numbers with nonempty rows"
            )

    X, scale, norm = _unit_rows(x.astype(float, copy=False))
    Y = _unit_rows(y.astype(float, copy=False))[0]
    rows = np.arange(n)

    # Sherman-Morrison leave-one-out predictions for X and the extra glyph.
    Z = np.linalg.solve(X.T @ X + 0.15 * np.eye(16), X.T).T
    B = Z.T @ Y
    h = np.einsum("ij,ij->i", X, Z)[:, None]
    base = (X @ B - h * Y) / (1.0 - h)

    # Remove cancellation noise for glyphs absent from the omitted fit.
    present = X > 0
    seen = present.sum(axis=0) > present
    base[~(present & seen).any(axis=1)] = 0.0
    extra = B[more] + Z[rows, more, None] * (base - Y)
    extra[~seen[rows, more]] = 0.0

    scores = []
    for alpha in _ALPHAS:
        divisor = np.maximum(scale, alpha)
        pred = (scale / divisor * norm) * base + (alpha / divisor) * extra
        unit = _unit_rows(pred)[0]
        scores.append(np.einsum("ij,ij->i", unit, Y).mean())

    best = max(scores)
    return next(a for a, s in zip(_ALPHAS, scores) if best - s <= 1e-10)
