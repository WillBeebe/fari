import numpy as np

from . import _beat_harmonics_policy as _policy

_AUGMENT_BANDS = (
    _policy.HarmonicBand.Unchanged,
    _policy.HarmonicBand.DropFundamentals,
    _policy.HarmonicBand.DropOvertones,
)
_HARMONIC_SLOTS = tuple(_policy.harmonic_slot(pitch) for pitch in range(3))


def _array(values):
    try:
        return np.asarray(values)
    except (TypeError, OverflowError) as exc:
        raise ValueError("Invalid array data") from exc


def _amplitudes(x, *, require_2d=False):
    x = _array(x)
    ndim_clamped = min(x.ndim, 8)
    last_dim_is_six = bool(x.ndim >= 1 and x.shape[-1] == 6)
    nonempty = bool(x.size > 0)
    valid_values = bool(
        x.dtype.kind in "iuf"
        and np.isfinite(x).all()
        and not np.any(x < 0)
        and not np.any(x > 1)
    )
    verdict = _policy.validate_amplitudes(
        ndim_clamped, last_dim_is_six, nonempty, require_2d, valid_values
    )
    if verdict == _policy.AmplitudeVerdict.InvalidShape:
        if require_2d:
            raise ValueError("Expected shape (n, 6) with n > 0")
        raise ValueError("Expected shape (6,) or (n, 6) with n > 0")
    if verdict == _policy.AmplitudeVerdict.InvalidValues:
        raise ValueError("Amplitudes must be finite real numbers in [0, 1]")
    return x


def _expand(x):
    maxima = np.stack(
        [
            np.maximum(x[..., slot.fundamental_idx], x[..., slot.overtone_idx])
            for slot in _HARMONIC_SLOTS
        ],
        axis=-1,
    )
    return np.concatenate((x, maxima), axis=-1)


def expand(x):
    return _expand(_amplitudes(x))


def augment(x, y):
    x = _amplitudes(x, require_2d=True)
    n = x.shape[0]
    y = _array(y)
    integer_dtype = y.dtype.kind in "iu"
    in_range = bool(integer_dtype and not np.any(y < 0) and not np.any(y > 3))
    verdict = _policy.validate_labels(y.shape == (n,), integer_dtype, in_range)
    if verdict != _policy.LabelVerdict.LabelsValid:
        raise ValueError("Expected shape (n,) with integer labels in [0, 3]")

    blocks = []
    for band in _AUGMENT_BANDS:
        mask = _policy.band_mask(band)
        block = x.copy()
        if not mask.keep_fundamental:
            block[:, :3] = 0
        if not mask.keep_overtone:
            block[:, 3:] = 0
        blocks.append(block)
    rows = np.concatenate(blocks, axis=0)
    return _expand(rows), np.tile(y, len(_AUGMENT_BANDS))
