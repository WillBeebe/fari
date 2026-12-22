package emitpy

const pyRuntimePrelude = pyRuntimeCore + "\n" + pyRuntimeData

const pyRuntimeCore = `from __future__ import annotations
from dataclasses import dataclass, field, is_dataclass, replace
from typing import Any, Callable, Generic, Literal, Never, TypeAlias, TypeVar
import json
import math
import re

T = TypeVar("T")
K = TypeVar("K")
V = TypeVar("V")
E = TypeVar("E")
P = TypeVar("P")

Unit: TypeAlias = None
Int8: TypeAlias = int
Int16: TypeAlias = int
Int32: TypeAlias = int
Int64: TypeAlias = int
UInt8: TypeAlias = int
UInt16: TypeAlias = int
UInt32: TypeAlias = int
UInt64: TypeAlias = int
TimeUnit: TypeAlias = Literal["ns", "us", "ms", "s"]


class FariRuntimeError(Exception):
    def __init__(self, code: str, message: str) -> None:
        super().__init__(str(message))
        self.code = str(code)
        self.message = str(message)


class _FariPropagate(Exception):
    def __init__(self, error: Any) -> None:
        self.error = error


class _FariLoopSignal(Exception):
    def __init__(self, label: str, is_break: bool) -> None:
        self.label = label
        self.is_break = is_break


def _fari_fail(code: str, message: str) -> Never:
    raise FariRuntimeError(code, message)


# --- Runtime Types ---
@dataclass(frozen=True)
class FariFixed:
    value: int
    scale: int
    precision: int


@dataclass(frozen=True)
class FariTimestamp:
    value: int
    unit: TimeUnit


@dataclass(frozen=True)
class FariDuration:
    value: int
    unit: TimeUnit


@dataclass(frozen=True)
class FariSome(Generic[T]):
    value: T
    tag: str = field(default="some", init=False, repr=False)


@dataclass(frozen=True)
class FariNone:
    tag: str = field(default="none", init=False, repr=False)


Option: TypeAlias = FariSome[T] | FariNone
_FARI_NONE = FariNone()


def _fari_some(v: Any) -> FariSome[Any]:
    return FariSome(value=v)


def _fari_none() -> FariNone:
    return _FARI_NONE


@dataclass(frozen=True)
class FariOk(Generic[T]):
    value: T
    ok: bool = field(default=True, init=False, repr=False)


@dataclass(frozen=True)
class FariErr(Generic[E]):
    error: E
    ok: bool = field(default=False, init=False, repr=False)


Result: TypeAlias = FariOk[T] | FariErr[E]


def _fari_ok(v: Any) -> FariOk[Any]:
    return FariOk(value=v)


def _fari_err(e: Any) -> FariErr[Any]:
    return FariErr(error=e)


def _fari_prop(res: Any) -> Any:
    if isinstance(res, FariOk):
        return res.value
    if isinstance(res, FariErr):
        raise _FariPropagate(res.error)
    _fari_fail("F5-TYPE", "propagate requires Result value")


@dataclass(frozen=True)
class FariJsonValue:
    kind: str
    value: Any = None
    entries: tuple[tuple[str, Any], ...] = ()


@dataclass(frozen=True)
class FariJsonPresence(Generic[T]):
    state: str
    value: T | None = None


@dataclass(frozen=True)
class FariClosure:
    id: str
    tag: str
    env: dict[str, Any]


# --- Fixed-width integer arithmetic & Go-compatible truncating div/mod ---
_FARI_INT_LIMITS: dict[str, tuple[int, bool, int, int]] = {
    "Int8":   (8,  True,  -(1 << 7),  (1 << 7) - 1),
    "Int16":  (16, True,  -(1 << 15), (1 << 15) - 1),
    "Int32":  (32, True,  -(1 << 31), (1 << 31) - 1),
    "Int64":  (64, True,  -(1 << 63), (1 << 63) - 1),
    "UInt8":  (8,  False, 0,          (1 << 8) - 1),
    "UInt16": (16, False, 0,          (1 << 16) - 1),
    "UInt32": (32, False, 0,          (1 << 32) - 1),
    "UInt64": (64, False, 0,          (1 << 64) - 1),
}


def _fari_as_int(kind: str, v: Any) -> int:
    if isinstance(v, bool) or not isinstance(v, int):
        _fari_fail("F5-TYPE", f"expected integer for {kind}, got {type(v).__name__}")
    return v


def _fari_fit_int(kind: str, val: int, policy: str) -> int:
    if isinstance(val, bool) or not isinstance(val, int):
        _fari_fail("F5-TYPE", f"expected integer for {kind}")
    lim = _FARI_INT_LIMITS.get(kind)
    if lim is None:
        _fari_fail("F5-TYPE", f"unknown int kind {kind}")
    _, _, lo, hi = lim
    if val < lo or val > hi:
        if policy == "saturating":
            return lo if val < lo else hi
        _fari_fail("F5-ARITH-OVERFLOW", f"{kind} overflow: {val}")
    return val


def _fari_trunc_div(a: int, b: int) -> int:
    q = abs(a) // abs(b)
    return -q if (a < 0) ^ (b < 0) else q


def _fari_trunc_mod(a: int, b: int) -> int:
    return a - _fari_trunc_div(a, b) * b


def _fari_int_add(kind: str, a: Any, b: Any, pol: str) -> int:
    return _fari_fit_int(kind, _fari_as_int(kind, a) + _fari_as_int(kind, b), pol)


def _fari_int_sub(kind: str, a: Any, b: Any, pol: str) -> int:
    return _fari_fit_int(kind, _fari_as_int(kind, a) - _fari_as_int(kind, b), pol)


def _fari_int_mul(kind: str, a: Any, b: Any, pol: str) -> int:
    return _fari_fit_int(kind, _fari_as_int(kind, a) * _fari_as_int(kind, b), pol)


def _fari_int_div(kind: str, a: Any, b: Any, pol: str) -> int:
    ia, ib = _fari_as_int(kind, a), _fari_as_int(kind, b)
    if ib == 0:
        _fari_fail("F5-DIV-ZERO", "division by zero")
    return _fari_fit_int(kind, _fari_trunc_div(ia, ib), pol)


def _fari_int_mod(kind: str, a: Any, b: Any, pol: str) -> int:
    ia, ib = _fari_as_int(kind, a), _fari_as_int(kind, b)
    if ib == 0:
        _fari_fail("F5-DIV-ZERO", "modulo by zero")
    return _fari_fit_int(kind, _fari_trunc_mod(ia, ib), pol)


def _fari_int_neg(kind: str, a: Any, pol: str) -> int:
    lim = _FARI_INT_LIMITS.get(kind)
    if lim is None or not lim[1]:
        _fari_fail("F5-TYPE", f"cannot negate unsigned {kind}")
    return _fari_fit_int(kind, -_fari_as_int(kind, a), pol)


def _fari_int_abs(kind: str, a: Any, pol: str) -> int:
    lim = _FARI_INT_LIMITS.get(kind)
    if lim is None or not lim[1]:
        _fari_fail("F5-TYPE", f"abs requires signed int, got {kind}")
    return _fari_fit_int(kind, abs(_fari_as_int(kind, a)), pol)


def _fari_bit_wrap(kind: str, val: int) -> int:
    bits, signed, _, _ = _FARI_INT_LIMITS[kind]
    mask = (1 << bits) - 1
    wrapped = val & mask
    if signed and (wrapped & (1 << (bits - 1))):
        wrapped -= (1 << bits)
    return wrapped


def _fari_bit_and(kind: str, a: Any, b: Any) -> int:
    return _fari_bit_wrap(kind, _fari_as_int(kind, a) & _fari_as_int(kind, b))


def _fari_bit_or(kind: str, a: Any, b: Any) -> int:
    return _fari_bit_wrap(kind, _fari_as_int(kind, a) | _fari_as_int(kind, b))


def _fari_bit_xor(kind: str, a: Any, b: Any) -> int:
    return _fari_bit_wrap(kind, _fari_as_int(kind, a) ^ _fari_as_int(kind, b))


def _fari_bit_not(kind: str, a: Any) -> int:
    return _fari_bit_wrap(kind, ~_fari_as_int(kind, a))


def _fari_bit_shl(kind: str, a: Any, s: Any) -> int:
    bits = _FARI_INT_LIMITS[kind][0]
    bs = _fari_as_int(kind, s)
    if bs < 0 or bs >= bits:
        _fari_fail("F5-ARITH-OVERFLOW", f"shift out of range for {kind}")
    return _fari_bit_wrap(kind, _fari_as_int(kind, a) << bs)


def _fari_bit_shr(kind: str, a: Any, s: Any) -> int:
    bits = _FARI_INT_LIMITS[kind][0]
    bs = _fari_as_int(kind, s)
    if bs < 0 or bs >= bits:
        _fari_fail("F5-ARITH-OVERFLOW", f"shift out of range for {kind}")
    ba = _fari_bit_wrap(kind, _fari_as_int(kind, a))
    return _fari_bit_wrap(kind, ba >> bs)


def _fari_float_guard(x: Any, nan_pol: str, inf_pol: str) -> float:
    if isinstance(x, bool) or not isinstance(x, (int, float)):
        _fari_fail("F5-TYPE", f"expected float64, got {type(x).__name__}")
    fx = float(x)
    if math.isnan(fx):
        if nan_pol == "reject":
            _fari_fail("F5-FLOAT", "NaN rejected by Float64Policy")
        if nan_pol == "canonical":
            return float("nan")
        return fx
    if math.isinf(fx):
        if inf_pol == "reject":
            _fari_fail("F5-FLOAT", "Infinity rejected by Float64Policy")
        return fx
    return 0.0 if fx == 0.0 else fx


# --- Fixed-point arithmetic ---
def _fari_div_round(num: int, den: int, rounding: str) -> int:
    if den == 0:
        _fari_fail("F5-DIV-ZERO", "fixed division by zero")
    neg = (num < 0) ^ (den < 0)
    anum, aden = abs(num), abs(den)
    q, rem = divmod(anum, aden)
    if rem == 0:
        return -q if neg else q
    twice = rem * 2
    inc = False
    if rounding == "half_up":
        inc = twice >= aden
    elif rounding == "half_even":
        inc = twice > aden or (twice == aden and (q & 1) == 1)
    elif rounding == "floor":
        inc = neg
    elif rounding == "ceil":
        inc = not neg
    if inc:
        q += 1
    return -q if neg else q


def _fari_fixed_make(val: int, scale: int, precision: int, pol: str) -> FariFixed:
    bound = (10 ** precision) - 1
    if val < -bound or val > bound:
        if pol == "saturating":
            val = -bound if val < -bound else bound
        else:
            _fari_fail("F5-ARITH-OVERFLOW", "Fixed precision overflow")
    return FariFixed(value=val, scale=scale, precision=precision)


def _fari_fixed_add(a: FariFixed, b: FariFixed, rounding: str, pol: str) -> FariFixed:
    return _fari_fixed_make(a.value + b.value, a.scale, a.precision, pol)


def _fari_fixed_sub(a: FariFixed, b: FariFixed, rounding: str, pol: str) -> FariFixed:
    return _fari_fixed_make(a.value - b.value, a.scale, a.precision, pol)


def _fari_fixed_mul(a: FariFixed, b: FariFixed, rounding: str, pol: str) -> FariFixed:
    scaled = _fari_div_round(a.value * b.value, 10 ** a.scale, rounding)
    return _fari_fixed_make(scaled, a.scale, a.precision, pol)


def _fari_fixed_div(a: FariFixed, b: FariFixed, rounding: str, pol: str) -> FariFixed:
    if b.value == 0:
        _fari_fail("F5-DIV-ZERO", "Fixed division by zero")
    scaled = _fari_div_round(a.value * (10 ** a.scale), b.value, rounding)
    return _fari_fixed_make(scaled, a.scale, a.precision, pol)


def _fari_fixed_mod(a: FariFixed, b: FariFixed, pol: str) -> FariFixed:
    if b.value == 0:
        _fari_fail("F5-DIV-ZERO", "Fixed modulo by zero")
    return _fari_fixed_make(_fari_trunc_mod(a.value, b.value), a.scale, a.precision, pol)


def _fari_fixed_neg(a: FariFixed, pol: str) -> FariFixed:
    return _fari_fixed_make(-a.value, a.scale, a.precision, pol)


def _fari_fixed_abs(a: FariFixed, pol: str) -> FariFixed:
    return _fari_fixed_make(abs(a.value), a.scale, a.precision, pol)


# --- Explicit-unit Timestamp & Duration helpers ---
_FARI_TIME_NS: dict[str, int] = {"ns": 1, "us": 1000, "ms": 1_000_000, "s": 1_000_000_000}


def _fari_scale_unit(val: int, from_unit: str, to_unit: str) -> int:
    if from_unit == to_unit:
        return val
    f = _FARI_TIME_NS.get(from_unit)
    t = _FARI_TIME_NS.get(to_unit)
    if f is None or t is None:
        _fari_fail("F5-UNIT", "invalid time unit")
    if f >= t:
        return _fari_fit_int("Int64", val * (f // t), "checked")
    return _fari_fit_int("Int64", _fari_trunc_div(val, t // f), "checked")


def _fari_time_make(kind: str, value: int, unit: str) -> Any:
    v = _fari_fit_int("Int64", _fari_as_int("Int64", value), "checked")
    if kind == "timestamp":
        return FariTimestamp(value=v, unit=unit)  # type: ignore[arg-type]
    return FariDuration(value=v, unit=unit)  # type: ignore[arg-type]


def _fari_time_add(ts: FariTimestamp, dur: FariDuration) -> FariTimestamp:
    delta = _fari_scale_unit(dur.value, dur.unit, ts.unit)
    return _fari_time_make("timestamp", ts.value + delta, ts.unit)


def _fari_time_sub(ts: FariTimestamp, dur: FariDuration) -> FariTimestamp:
    delta = _fari_scale_unit(dur.value, dur.unit, ts.unit)
    return _fari_time_make("timestamp", ts.value - delta, ts.unit)


def _fari_time_diff(a: FariTimestamp, b: FariTimestamp, out_unit: str) -> FariDuration:
    u = out_unit or a.unit
    va = _fari_scale_unit(a.value, a.unit, u)
    vb = _fari_scale_unit(b.value, b.unit, u)
    return _fari_time_make("duration", va - vb, u)


def _fari_time_compare(a: Any, b: Any) -> int:
    na = a.value * _FARI_TIME_NS[a.unit]
    nb = b.value * _FARI_TIME_NS[b.unit]
    return -1 if na < nb else (1 if na > nb else 0)


def _fari_time_unix_millis(ts: FariTimestamp) -> int:
    return _fari_scale_unit(ts.value, ts.unit, "ms")


def _fari_time_from_unix_millis(ms: int, unit: str) -> FariTimestamp:
    u = unit or "ms"
    return _fari_time_make("timestamp", _fari_scale_unit(_fari_as_int("Int64", ms), "ms", u), u)


def _fari_duration_add(a: FariDuration, b: FariDuration) -> FariDuration:
    vb = _fari_scale_unit(b.value, b.unit, a.unit)
    return _fari_time_make("duration", a.value + vb, a.unit)


def _fari_duration_sub(a: FariDuration, b: FariDuration) -> FariDuration:
    vb = _fari_scale_unit(b.value, b.unit, a.unit)
    return _fari_time_make("duration", a.value - vb, a.unit)


def _fari_duration_mul(d: FariDuration, k: int) -> FariDuration:
    return _fari_time_make("duration", d.value * _fari_as_int("Int64", k), d.unit)


def _fari_duration_div(d: FariDuration, k: int) -> FariDuration:
    bk = _fari_as_int("Int64", k)
    if bk == 0:
        _fari_fail("F5-DIV-ZERO", "duration division by zero")
    return _fari_time_make("duration", _fari_trunc_div(d.value, bk), d.unit)


# --- Canonical total order & structural equality ---
def _fari_cmp(a: Any, b: Any) -> int:
    if a is b:
        return 0
    if a is None:
        return 0 if b is None else -1
    if b is None:
        return 1
    if isinstance(a, bool) and isinstance(b, bool):
        return 0 if a == b else (1 if a else -1)
    if isinstance(a, bool) or isinstance(b, bool):
        _fari_fail("F5-TYPE", "cannot compare bool with non-bool")
    if isinstance(a, (int, float)) and isinstance(b, (int, float)):
        if isinstance(a, float) and math.isnan(a):
            if isinstance(b, float) and math.isnan(b):
                return 0
            return 1
        if isinstance(b, float) and math.isnan(b):
            return -1
        return -1 if a < b else (1 if a > b else 0)
    if isinstance(a, str) and isinstance(b, str):
        return -1 if a < b else (1 if a > b else 0)
    if isinstance(a, bytes) and isinstance(b, bytes):
        return -1 if a < b else (1 if a > b else 0)
    if isinstance(a, (list, tuple)) and isinstance(b, (list, tuple)):
        for xa, xb in zip(a, b):
            c = _fari_cmp(xa, xb)
            if c != 0:
                return c
        return -1 if len(a) < len(b) else (1 if len(a) > len(b) else 0)
    if isinstance(a, FariFixed) and isinstance(b, FariFixed):
        return -1 if a.value < b.value else (1 if a.value > b.value else 0)
    if (isinstance(a, FariTimestamp) and isinstance(b, FariTimestamp)) or (
        isinstance(a, FariDuration) and isinstance(b, FariDuration)
    ):
        return _fari_time_compare(a, b)
    if isinstance(a, (FariSome, FariNone)) and isinstance(b, (FariSome, FariNone)):
        if isinstance(a, FariNone):
            return 0 if isinstance(b, FariNone) else -1
        if isinstance(b, FariNone):
            return 1
        return _fari_cmp(a.value, b.value)
    if isinstance(a, (FariOk, FariErr)) and isinstance(b, (FariOk, FariErr)):
        if isinstance(a, FariOk) and isinstance(b, FariErr):
            return -1
        if isinstance(a, FariErr) and isinstance(b, FariOk):
            return 1
        if isinstance(a, FariOk):
            return _fari_cmp(a.value, b.value)
        return _fari_cmp(a.error, b.error)
    if isinstance(a, FariMap) and isinstance(b, FariMap):
        return _fari_cmp(a.entries, b.entries)
    if isinstance(a, (FariSet, FariQueue, FariArena)) and isinstance(b, type(a)):
        return _fari_cmp(a.items, b.items)
    if isinstance(a, FariPQueue) and isinstance(b, FariPQueue):
        return _fari_cmp([(x[0], x[1]) for x in a.items], [(x[0], x[1]) for x in b.items])
    if isinstance(a, FariRef) and isinstance(b, FariRef):
        if a.arena != b.arena:
            return -1 if a.arena < b.arena else 1
        return -1 if a.index < b.index else (1 if a.index > b.index else 0)
    if isinstance(a, FariJsonPresence) and isinstance(b, FariJsonPresence):
        rank = {"missing": 0, "null": 1, "value": 2}
        ra, rb = rank[a.state], rank[b.state]
        if ra != rb:
            return -1 if ra < rb else 1
        return _fari_cmp(a.value, b.value) if a.state == "value" else 0
    if isinstance(a, FariJsonValue) and isinstance(b, FariJsonValue):
        if a.kind != b.kind:
            return -1 if a.kind < b.kind else 1
        if a.kind == "object":
            return _fari_cmp(a.entries, b.entries)
        return _fari_cmp(a.value, b.value)
    if is_dataclass(a) and is_dataclass(b):
        ta = getattr(a, "__fari_tag__", None)
        tb = getattr(b, "__fari_tag__", None)
        if ta is not None and tb is not None and ta != tb:
            return -1 if ta < tb else 1
        da = a.__dict__
        db = b.__dict__
        ka = sorted(k for k in da.keys() if not k.startswith("__fari_"))
        kb = sorted(k for k in db.keys() if not k.startswith("__fari_"))
        for k1, k2 in zip(ka, kb):
            if k1 != k2:
                return -1 if k1 < k2 else 1
            vc = _fari_cmp(da[k1], db[k2])
            if vc != 0:
                return vc
        return -1 if len(ka) < len(kb) else (1 if len(ka) > len(kb) else 0)
    if isinstance(a, dict) and isinstance(b, dict):
        ka = sorted(a.keys())
        kb = sorted(b.keys())
        for k1, k2 in zip(ka, kb):
            if k1 != k2:
                return -1 if k1 < k2 else 1
            vc = _fari_cmp(a[k1], b[k2])
            if vc != 0:
                return vc
        return -1 if len(ka) < len(kb) else (1 if len(ka) > len(kb) else 0)
    sa, sb = str(a), str(b)
    return -1 if sa < sb else (1 if sa > sb else 0)


def _fari_eq(a: Any, b: Any) -> bool:
    return _fari_cmp(a, b) == 0


def _fari_record_update(rec: Any, **updates: Any) -> Any:
    if is_dataclass(rec):
        return replace(rec, **updates)
    if isinstance(rec, dict):
        d = dict(rec)
        d.update(updates)
        return d
    _fari_fail("F5-TYPE", "record_update requires record instance")


def _fari_field(obj: Any, name: str) -> Any:
    if isinstance(obj, dict):
        return obj[name]
    return getattr(obj, name)
`
