package emitjs

const jsRuntimePrelude = jsRuntimeCore + "\n" + jsRuntimeData + "\n" + jsRuntimeJsonAndValidate

const jsRuntimeCore = `const _FARI_BRAND = Symbol("fari.brand");
const _FARI_VARIANT = Symbol("fari.variant");
function _fariBrand(kind, obj) {
  Object.defineProperty(obj, _FARI_BRAND, { value: kind });
  return obj;
}
function _fariBrandOf(v) {
  return (v !== null && typeof v === "object") ? v[_FARI_BRAND] : undefined;
}
function _fariChoiceBrand(vname, obj) {
  Object.defineProperty(obj, _FARI_VARIANT, { value: vname });
  return _fariBrand("choice", obj);
}
function _fariChoiceVariant(v) {
  if (v === null || typeof v !== "object") return undefined;
  return typeof v[_FARI_VARIANT] === "string" ? v[_FARI_VARIANT] : v.tag;
}

export class FariRuntimeError extends Error {
  constructor(code, message) {
    super(String(message));
    this.name = "FariRuntimeError";
    this.code = String(code);
  }
}

class _FariPropagate {
  constructor(error) {
    this.error = error;
  }
}

function _fariFail(code, message) {
  throw new FariRuntimeError(code, message);
}

// --- Pure ES2022 strict UTF-8 codec & Unicode scalar helpers ---
function _fariUtf8Encode(str) {
  if (typeof str !== "string") _fariFail("F5-TYPE", "expected string");
  const out = [];
  for (let i = 0; i < str.length; i++) {
    let cp = str.charCodeAt(i);
    if (cp >= 0xd800 && cp <= 0xdbff) {
      if (i + 1 >= str.length) _fariFail("F5-UTF8", "unpaired high surrogate in string");
      const lo = str.charCodeAt(i + 1);
      if (lo < 0xdc00 || lo > 0xdfff) _fariFail("F5-UTF8", "invalid surrogate pair in string");
      cp = 0x10000 + ((cp - 0xd800) << 10) + (lo - 0xdc00);
      i++;
    } else if (cp >= 0xdc00 && cp <= 0xdfff) {
      _fariFail("F5-UTF8", "unpaired low surrogate in string");
    }
    if (cp <= 0x7f) {
      out.push(cp);
    } else if (cp <= 0x7ff) {
      out.push(0xc0 | (cp >> 6), 0x80 | (cp & 0x3f));
    } else if (cp <= 0xffff) {
      out.push(0xe0 | (cp >> 12), 0x80 | ((cp >> 6) & 0x3f), 0x80 | (cp & 0x3f));
    } else {
      out.push(0xf0 | (cp >> 18), 0x80 | ((cp >> 12) & 0x3f), 0x80 | ((cp >> 6) & 0x3f), 0x80 | (cp & 0x3f));
    }
  }
  return new Uint8Array(out);
}

function _fariUtf8DecodeStrict(bytes) {
  if (!(bytes instanceof Uint8Array)) return null;
  let out = "";
  let i = 0;
  while (i < bytes.length) {
    const b0 = bytes[i];
    if (b0 <= 0x7f) {
      out += String.fromCharCode(b0);
      i++;
    } else if (b0 >= 0xc2 && b0 <= 0xdf) {
      if (i + 1 >= bytes.length) return null;
      const b1 = bytes[i + 1];
      if ((b1 & 0xc0) !== 0x80) return null;
      out += String.fromCharCode(((b0 & 0x1f) << 6) | (b1 & 0x3f));
      i += 2;
    } else if (b0 >= 0xe0 && b0 <= 0xef) {
      if (i + 2 >= bytes.length) return null;
      const b1 = bytes[i + 1], b2 = bytes[i + 2];
      if ((b1 & 0xc0) !== 0x80 || (b2 & 0xc0) !== 0x80) return null;
      if (b0 === 0xe0 && b1 < 0xa0) return null;
      if (b0 === 0xed && b1 >= 0xa0) return null;
      const cp = ((b0 & 0x0f) << 12) | ((b1 & 0x3f) << 6) | (b2 & 0x3f);
      out += String.fromCharCode(cp);
      i += 3;
    } else if (b0 >= 0xf0 && b0 <= 0xf4) {
      if (i + 3 >= bytes.length) return null;
      const b1 = bytes[i + 1], b2 = bytes[i + 2], b3 = bytes[i + 3];
      if ((b1 & 0xc0) !== 0x80 || (b2 & 0xc0) !== 0x80 || (b3 & 0xc0) !== 0x80) return null;
      if (b0 === 0xf0 && b1 < 0x90) return null;
      if (b0 === 0xf4 && b1 > 0x8f) return null;
      const cp = ((b0 & 0x07) << 18) | ((b1 & 0x3f) << 12) | ((b2 & 0x3f) << 6) | (b3 & 0x3f);
      out += String.fromCodePoint(cp);
      i += 4;
    } else {
      return null;
    }
  }
  return out;
}

function _fariScalars(str) {
  const res = [];
  for (let i = 0; i < str.length; i++) {
    const cp = str.codePointAt(i);
    res.push(cp);
    if (cp > 0xffff) i++;
  }
  return res;
}

// --- Fixed-width integer arithmetic (checked / saturating / exact) ---
const _FARI_INT_LIMITS = {
  Int8:   { bits: 8n,  signed: true,  isBig: false, min: -128n, max: 127n },
  Int16:  { bits: 16n, signed: true,  isBig: false, min: -32768n, max: 32767n },
  Int32:  { bits: 32n, signed: true,  isBig: false, min: -2147483648n, max: 2147483647n },
  Int64:  { bits: 64n, signed: true,  isBig: true,  min: -9223372036854775808n, max: 9223372036854775807n },
  UInt8:  { bits: 8n,  signed: false, isBig: false, min: 0n, max: 255n },
  UInt16: { bits: 16n, signed: false, isBig: false, min: 0n, max: 65535n },
  UInt32: { bits: 32n, signed: false, isBig: false, min: 0n, max: 4294967295n },
  UInt64: { bits: 64n, signed: false, isBig: true,  min: 0n, max: 18446744073709551615n },
};

function _fariAsBigInt(kind, v) {
  if (typeof v === "bigint") return v;
  if (typeof v === "number") {
    if (!Number.isFinite(v) || !Number.isInteger(v)) _fariFail("F5-ARITH", "expected integer for " + kind);
    return BigInt(v);
  }
  _fariFail("F5-TYPE", "expected integer value for " + kind);
}

function _fariFitInt(kind, big, policy) {
  const lim = _FARI_INT_LIMITS[kind];
  if (!lim) _fariFail("F5-TYPE", "unknown integer kind " + kind);
  if (big < lim.min || big > lim.max) {
    if (policy === "saturating") {
      big = big < lim.min ? lim.min : lim.max;
    } else {
      _fariFail("F5-ARITH-OVERFLOW", kind + " overflow: " + big.toString());
    }
  }
  return lim.isBig ? big : Number(big);
}

function _fariIntAdd(kind, a, b, pol) { return _fariFitInt(kind, _fariAsBigInt(kind, a) + _fariAsBigInt(kind, b), pol); }
function _fariIntSub(kind, a, b, pol) { return _fariFitInt(kind, _fariAsBigInt(kind, a) - _fariAsBigInt(kind, b), pol); }
function _fariIntMul(kind, a, b, pol) { return _fariFitInt(kind, _fariAsBigInt(kind, a) * _fariAsBigInt(kind, b), pol); }
function _fariIntDiv(kind, a, b, pol) {
  const ba = _fariAsBigInt(kind, a), bb = _fariAsBigInt(kind, b);
  if (bb === 0n) _fariFail("F5-DIV-ZERO", "division by zero");
  if (pol === "exact" && (ba % bb) !== 0n) {
    _fariFail("F5-ARITH-OVERFLOW", "inexact integer division under exact policy");
  }
  return _fariFitInt(kind, ba / bb, pol);
}
function _fariIntMod(kind, a, b, pol) {
  const ba = _fariAsBigInt(kind, a), bb = _fariAsBigInt(kind, b);
  if (bb === 0n) _fariFail("F5-DIV-ZERO", "modulo by zero");
  const lim = _FARI_INT_LIMITS[kind];
  if (lim && lim.signed && ba === lim.min && bb === -1n && pol !== "saturating") {
    return _fariFitInt(kind, 0n, pol);
  }
  return _fariFitInt(kind, ba % bb, pol);
}
function _fariIntNeg(kind, a, pol) {
  const lim = _FARI_INT_LIMITS[kind];
  if (!lim || !lim.signed) _fariFail("F5-TYPE", "cannot negate unsigned " + kind);
  return _fariFitInt(kind, -_fariAsBigInt(kind, a), pol);
}
function _fariIntAbs(kind, a, pol) {
  const lim = _FARI_INT_LIMITS[kind];
  if (!lim || !lim.signed) _fariFail("F5-TYPE", "abs requires signed int, got " + kind);
  const ba = _fariAsBigInt(kind, a);
  return _fariFitInt(kind, ba < 0n ? -ba : ba, pol);
}
function _fariBitWrap(kind, big) {
  const lim = _FARI_INT_LIMITS[kind];
  const wrapped = lim.signed ? BigInt.asIntN(Number(lim.bits), big) : BigInt.asUintN(Number(lim.bits), big);
  return lim.isBig ? wrapped : Number(wrapped);
}
function _fariBitAnd(kind, a, b) { return _fariBitWrap(kind, _fariAsBigInt(kind, a) & _fariAsBigInt(kind, b)); }
function _fariBitOr(kind, a, b)  { return _fariBitWrap(kind, _fariAsBigInt(kind, a) | _fariAsBigInt(kind, b)); }
function _fariBitXor(kind, a, b) { return _fariBitWrap(kind, _fariAsBigInt(kind, a) ^ _fariAsBigInt(kind, b)); }
function _fariBitNot(kind, a)    { return _fariBitWrap(kind, ~_fariAsBigInt(kind, a)); }
function _fariBitShl(kind, a, s) {
  const lim = _FARI_INT_LIMITS[kind];
  const bs = _fariAsBigInt(kind, s);
  if (bs < 0n || bs >= lim.bits) _fariFail("F5-ARITH-OVERFLOW", "shift out of range for " + kind);
  return _fariBitWrap(kind, _fariAsBigInt(kind, a) << bs);
}
function _fariBitShr(kind, a, s) {
  const lim = _FARI_INT_LIMITS[kind];
  const bs = _fariAsBigInt(kind, s);
  if (bs < 0n || bs >= lim.bits) _fariFail("F5-ARITH-OVERFLOW", "shift out of range for " + kind);
  const ba = lim.signed ? BigInt.asIntN(Number(lim.bits), _fariAsBigInt(kind, a)) : BigInt.asUintN(Number(lim.bits), _fariAsBigInt(kind, a));
  return _fariBitWrap(kind, ba >> bs);
}
function _fariFloatGuard(x, nanPol, infPol) {
  if (typeof x !== "number") _fariFail("F5-TYPE", "expected float64");
  if (Number.isNaN(x)) {
    if (nanPol === "reject") _fariFail("F5-FLOAT", "NaN rejected by Float64Policy");
    if (nanPol === "canonical") return Number.NaN;
    return x;
  }
  if (!Number.isFinite(x)) {
    if (infPol === "reject") _fariFail("F5-FLOAT", "Infinity rejected by Float64Policy");
    return x;
  }
  return x;
}
function _fariFloatDiv(a, b, nanPol, infPol) {
  const fa = _fariFloatGuard(a, nanPol, infPol);
  const fb = _fariFloatGuard(b, nanPol, infPol);
  if (fb === 0) {
    if (infPol === "reject" || (fa === 0 && nanPol === "reject")) {
      _fariFail("F5-DIV-ZERO", "Float64 division by zero rejected under policy");
    }
  }
  return _fariFloatGuard(fa / fb, nanPol, infPol);
}
function _fariFloatRel(op, a, b, nanPol) {
  if (typeof a !== "number" || typeof b !== "number") _fariFail("F5-TYPE", "expected float64");
  const aNaN = Number.isNaN(a), bNaN = Number.isNaN(b);
  if (aNaN || bNaN) {
    if (nanPol === "allow") return op === "!=";
    if (nanPol === "reject") _fariFail("F5-FLOAT", "NaN rejected in comparison under NaN=reject policy");
    const c = (aNaN && bNaN) ? 0 : (aNaN ? 1 : -1);
    return op === "==" ? c === 0 : op === "!=" ? c !== 0 : op === "<" ? c < 0 : op === "<=" ? c <= 0 : op === ">" ? c > 0 : c >= 0;
  }
  return op === "==" ? a === b : op === "!=" ? a !== b : op === "<" ? a < b : op === "<=" ? a <= b : op === ">" ? a > b : a >= b;
}

// --- Fixed-point exact decimal arithmetic ---
function _fariPow10(n) {
  let r = 1n;
  for (let i = 0; i < n; i++) r *= 10n;
  return r;
}
function _fariDivRound(num, den, rounding, pol) {
  if (den === 0n) _fariFail("F5-DIV-ZERO", "fixed division by zero");
  const neg = (num < 0n) !== (den < 0n);
  const anum = num < 0n ? -num : num;
  const aden = den < 0n ? -den : den;
  let q = anum / aden;
  const rem = anum % aden;
  if (rem === 0n) return neg ? -q : q;
  if (pol === "exact") {
    _fariFail("F5-ARITH-OVERFLOW", "inexact fixed/cast arithmetic under exact policy");
  }
  const twice = rem * 2n;
  let inc = false;
  if (rounding === "half_up") {
    inc = twice >= aden;
  } else if (rounding === "half_even") {
    inc = twice > aden || (twice === aden && (q & 1n) === 1n);
  } else if (rounding === "floor") {
    inc = neg;
  } else if (rounding === "ceil") {
    inc = !neg;
  }
  if (inc) q += 1n;
  return neg ? -q : q;
}
function _fariFixedMake(val, scale, precision, pol) {
  let minB = -9223372036854775808n;
  let maxB = 9223372036854775807n;
  if (precision > 0) {
    const pb = _fariPow10(precision) - 1n;
    if (-pb > minB) minB = -pb;
    if (pb < maxB) maxB = pb;
  }
  if (val < minB || val > maxB) {
    if (pol === "saturating") {
      val = val < minB ? minB : maxB;
    } else {
      _fariFail("F5-ARITH-OVERFLOW", "Fixed precision overflow");
    }
  }
  return _fariBrand("fixed", { kind: "fixed", value: val, scale, precision });
}
function _fariFixedToDecimal(f) {
  const neg = f.value < 0n;
  const av = (neg ? -f.value : f.value).toString();
  if (f.scale === 0) return (neg ? "-" : "") + av;
  const pad = av.padStart(f.scale + 1, "0");
  const split = pad.length - f.scale;
  return (neg ? "-" : "") + pad.slice(0, split) + "." + pad.slice(split);
}
function _fariFixedFromDecimalStr(lex, scale, precision, rounding, pol) {
  const m = /^(-?)([0-9]+)(?:\.([0-9]+))?(?:[eE]([+-]?[0-9]+))?$/.exec(String(lex).trim());
  if (!m) _fariFail("F5-JSON", "invalid decimal number: " + lex);
  const neg = m[1] === "-";
  const digits = m[2] + (m[3] || "");
  let exp10 = -(m[3] ? m[3].length : 0) + (m[4] ? parseInt(m[4], 10) : 0) + scale;
  let num = BigInt(digits);
  if (neg) num = -num;
  let den = 1n;
  if (exp10 >= 0) {
    num *= _fariPow10(exp10);
  } else {
    den = _fariPow10(-exp10);
  }
  const q = _fariDivRound(num, den, rounding || "half_even", pol || "checked");
  return _fariFixedMake(q, scale, precision, pol || "checked");
}
const _FARI_F64_BUF = new ArrayBuffer(8);
const _FARI_F64_VIEW = new DataView(_FARI_F64_BUF);
function _fariFloatToRat(x) {
  if (typeof x !== "number" || !Number.isFinite(x)) {
    _fariFail("F5-FLOAT", "non-finite Float64 cannot be cast cleanly");
  }
  if (x === 0) return [0n, 1n];
  _FARI_F64_VIEW.setFloat64(0, x, false);
  const bits = _FARI_F64_VIEW.getBigUint64(0, false);
  const neg = (bits >> 63n) !== 0n;
  const expBits = Number((bits >> 52n) & 0x7ffn);
  const fracBits = bits & 0xfffffffffffffn;
  let mant, exp;
  if (expBits === 0) {
    mant = fracBits;
    exp = -1074;
  } else {
    mant = (1n << 52n) | fracBits;
    exp = expBits - 1075;
  }
  let num = neg ? -mant : mant;
  let den = 1n;
  if (exp >= 0) num <<= BigInt(exp);
  else den <<= BigInt(-exp);
  return [num, den];
}
function _fariCastNumeric(val, srcKind, dstKind, scale, precision, rounding, pol, nanPol, infPol) {
  let num, den;
  if (srcKind === "Float64" || (typeof val === "number" && (srcKind === "" || !_FARI_INT_LIMITS[srcKind]))) {
    if (dstKind === "Float64") return _fariFloatGuard(val, nanPol || "reject", infPol || "reject");
    [num, den] = _fariFloatToRat(val);
  } else if (srcKind === "Fixed" || (val !== null && typeof val === "object" && _fariBrandOf(val) === "fixed")) {
    num = val.value;
    den = _fariPow10(val.scale);
  } else if (typeof val === "bigint") {
    num = val;
    den = 1n;
  } else if (typeof val === "number") {
    if (!Number.isFinite(val) || !Number.isInteger(val)) _fariFail("F5-TYPE", "expected integer value in cast");
    num = BigInt(val);
    den = 1n;
  } else {
    _fariFail("F5-TYPE", "cannot cast non-numeric value to " + dstKind);
  }
  const rm = rounding || "half_even";
  const policy = pol || "checked";
  if (_FARI_INT_LIMITS[dstKind]) {
    const q = _fariDivRound(num, den, rm, policy);
    return _fariFitInt(dstKind, q, policy);
  }
  if (dstKind === "Fixed") {
    const q = _fariDivRound(num * _fariPow10(scale), den, rm, policy);
    return _fariFixedMake(q, scale, precision, policy);
  }
  if (dstKind === "Float64") {
    let f;
    if (den === 1n) {
      f = Number(num);
    } else if (srcKind === "Fixed" || (val !== null && typeof val === "object" && _fariBrandOf(val) === "fixed")) {
      f = Number(_fariFixedToDecimal(val));
    } else {
      f = Number(num) / Number(den);
    }
    return _fariFloatGuard(f, nanPol || "reject", infPol || "reject");
  }
  _fariFail("F5-TYPE", "unsupported numeric cast target " + dstKind);
}
function _fariFixedAdd(a, b, rounding, pol) {
  return _fariFixedMake(a.value + b.value, a.scale, a.precision, pol);
}
function _fariFixedSub(a, b, rounding, pol) {
  return _fariFixedMake(a.value - b.value, a.scale, a.precision, pol);
}
function _fariFixedMul(a, b, rounding, pol) {
  const scaled = _fariDivRound(a.value * b.value, _fariPow10(a.scale), rounding, pol);
  return _fariFixedMake(scaled, a.scale, a.precision, pol);
}
function _fariFixedDiv(a, b, rounding, pol) {
  if (b.value === 0n) _fariFail("F5-DIV-ZERO", "Fixed division by zero");
  const scaled = _fariDivRound(a.value * _fariPow10(a.scale), b.value, rounding, pol);
  return _fariFixedMake(scaled, a.scale, a.precision, pol);
}
function _fariFixedMod(a, b, pol) {
  if (b.value === 0n) _fariFail("F5-DIV-ZERO", "Fixed modulo by zero");
  return _fariFixedMake(a.value % b.value, a.scale, a.precision, pol);
}
function _fariFixedNeg(a, pol) { return _fariFixedMake(-a.value, a.scale, a.precision, pol); }
function _fariFixedAbs(a, pol) { return _fariFixedMake(a.value < 0n ? -a.value : a.value, a.scale, a.precision, pol); }

// --- Option, Result, JsonPresence constructors ---
const _FARI_NONE = Object.freeze(_fariBrand("option", { tag: "none" }));
function _fariSome(v) { return _fariBrand("option", { tag: "some", value: v }); }
function _fariNone() { return _FARI_NONE; }
function _fariOk(v) { return _fariBrand("result", { ok: true, value: v }); }
function _fariErr(e) { return _fariBrand("result", { ok: false, error: e }); }
function _fariProp(res) {
  const b = _fariBrandOf(res);
  if (res && (b === "result" || b === undefined) && res.ok === true) return res.value;
  if (res && (b === "result" || b === undefined) && res.ok === false) throw new _FariPropagate(res.error);
  _fariFail("F5-TYPE", "propagate requires Result value");
}

// --- Explicit-unit Timestamp & Duration helpers ---
const _FARI_TIME_NS = { ns: 1n, us: 1000n, ms: 1000000n, s: 1000000000n };
function _fariScaleUnit(val, fromUnit, toUnit) {
  if (fromUnit === toUnit) return val;
  const f = _FARI_TIME_NS[fromUnit], t = _FARI_TIME_NS[toUnit];
  if (!f || !t) _fariFail("F5-UNIT", "invalid time unit");
  if (f >= t) {
    return _fariFitInt("Int64", val * (f / t), "checked");
  }
  return _fariFitInt("Int64", val / (t / f), "checked");
}
function _fariTimeMake(kind, value, unit) {
  return _fariBrand(kind, { kind, value: _fariFitInt("Int64", _fariAsBigInt("Int64", value), "checked"), unit });
}
function _fariTimeAdd(ts, dur) {
  const delta = _fariScaleUnit(dur.value, dur.unit, ts.unit);
  return _fariTimeMake("timestamp", ts.value + delta, ts.unit);
}
function _fariTimeSub(ts, dur) {
  if (dur && dur.kind === "timestamp") {
    return _fariTimeDiff(ts, dur, ts.unit);
  }
  const delta = _fariScaleUnit(dur.value, dur.unit, ts.unit);
  return _fariTimeMake("timestamp", ts.value - delta, ts.unit);
}
function _fariTimeDiff(a, b, outUnit) {
  const u = outUnit || a.unit;
  const va = _fariScaleUnit(a.value, a.unit, u);
  const vb = _fariScaleUnit(b.value, b.unit, u);
  return _fariTimeMake("duration", va - vb, u);
}
function _fariTimeCompare(a, b) {
  const na = _fariAsBigInt("Int64", a.value) * _FARI_TIME_NS[a.unit];
  const nb = _fariAsBigInt("Int64", b.value) * _FARI_TIME_NS[b.unit];
  return na < nb ? -1 : na > nb ? 1 : 0;
}
function _fariTimeUnixMillis(ts) {
  return _fariScaleUnit(ts.value, ts.unit, "ms");
}
function _fariTimeFromUnixMillis(ms, unit) {
  const v = _fariScaleUnit(_fariAsBigInt("Int64", ms), "ms", unit || "ms");
  return _fariTimeMake("timestamp", v, unit || "ms");
}
function _fariDurationAdd(a, b) {
  const vb = _fariScaleUnit(b.value, b.unit, a.unit);
  return _fariTimeMake("duration", a.value + vb, a.unit);
}
function _fariDurationSub(a, b) {
  const vb = _fariScaleUnit(b.value, b.unit, a.unit);
  return _fariTimeMake("duration", a.value - vb, a.unit);
}
function _fariDurationMul(d, k) {
  return _fariTimeMake("duration", d.value * _fariAsBigInt("Int64", k), d.unit);
}
function _fariDurationNeg(d, pol) {
  return _fariTimeMake("duration", _fariIntNeg("Int64", d.value, pol), d.unit);
}
function _fariDurationAbs(d, pol) {
  return _fariTimeMake("duration", _fariIntAbs("Int64", d.value, pol), d.unit);
}
function _fariDurationDiv(d, k) {
  if (k !== null && typeof k === "object" && k.kind === "duration") {
    if (k.value === 0n) _fariFail("F5-DIV-ZERO", "duration division by zero");
    const rhs = _fariScaleUnit(k.value, k.unit, d.unit);
    if (rhs === 0n) _fariFail("F5-DIV-ZERO", "duration division by zero");
    return _fariFitInt("Int64", d.value / rhs, "checked");
  }
  const bk = _fariAsBigInt("Int64", k);
  if (bk === 0n) _fariFail("F5-DIV-ZERO", "duration division by zero");
  return _fariTimeMake("duration", d.value / bk, d.unit);
}

// --- Canonical total order & structural equality ---
function _fariCmpStr(a, b) {
  if (a === b) return 0;
  let ia = 0, ib = 0;
  while (ia < a.length && ib < b.length) {
    const ca = a.codePointAt(ia), cb = b.codePointAt(ib);
    if (ca !== cb) return ca < cb ? -1 : 1;
    ia += ca > 0xffff ? 2 : 1;
    ib += cb > 0xffff ? 2 : 1;
  }
  return ia < a.length ? 1 : ib < b.length ? -1 : 0;
}
function _fariCmp(a, b) {
  if (a === b) return 0;
  if (a === null || a === undefined) return (b === null || b === undefined) ? 0 : -1;
  if (b === null || b === undefined) return 1;
  const ta = typeof a, tb = typeof b;
  if (ta === "boolean" && tb === "boolean") return a === b ? 0 : (a ? 1 : -1);
  if (ta === "number" && tb === "number") {
    if (Number.isNaN(a) && Number.isNaN(b)) return 0;
    if (Number.isNaN(a)) return 1;
    if (Number.isNaN(b)) return -1;
    return a < b ? -1 : a > b ? 1 : 0;
  }
  if (ta === "bigint" && tb === "bigint") return a < b ? -1 : a > b ? 1 : 0;
  if (ta === "string" && tb === "string") return _fariCmpStr(a, b);
  if (a instanceof Uint8Array && b instanceof Uint8Array) {
    const n = Math.min(a.length, b.length);
    for (let i = 0; i < n; i++) {
      if (a[i] !== b[i]) return a[i] < b[i] ? -1 : 1;
    }
    return a.length < b.length ? -1 : a.length > b.length ? 1 : 0;
  }
  if (Array.isArray(a) && Array.isArray(b)) {
    const n = Math.min(a.length, b.length);
    for (let i = 0; i < n; i++) {
      const c = _fariCmp(a[i], b[i]);
      if (c !== 0) return c;
    }
    return a.length < b.length ? -1 : a.length > b.length ? 1 : 0;
  }
  if (ta === "object" && tb === "object") {
    const ba = _fariBrandOf(a), bb = _fariBrandOf(b);
    if (ba === "fixed" && bb === "fixed") return a.value < b.value ? -1 : a.value > b.value ? 1 : 0;
    if ((ba === "timestamp" && bb === "timestamp") || (ba === "duration" && bb === "duration")) {
      return _fariTimeCompare(a, b);
    }
    if (ba === "ref" && bb === "ref") {
      const c = _fariCmpStr(a.arena, b.arena);
      return c !== 0 ? c : (a.index < b.index ? -1 : a.index > b.index ? 1 : 0);
    }
    if (ba === "option" && bb === "option") {
      if (a.tag === "none") return b.tag === "none" ? 0 : -1;
      if (b.tag === "none") return 1;
      return _fariCmp(a.value, b.value);
    }
    if (ba === "result" && bb === "result") {
      if (a.ok !== b.ok) return a.ok ? -1 : 1;
      return a.ok ? _fariCmp(a.value, b.value) : _fariCmp(a.error, b.error);
    }
    if (ba === "map" && bb === "map") return _fariCmp(a.entries, b.entries);
    if ((ba === "set" && bb === "set") || (ba === "queue" && bb === "queue") || (ba === "arena" && bb === "arena")) {
      return _fariCmp(a.items, b.items);
    }
    if (ba === "pqueue" && bb === "pqueue") {
      const n = Math.min(a.items.length, b.items.length);
      for (let i = 0; i < n; i++) {
        const c = _fariCmp([a.items[i].elem, a.items[i].prio], [b.items[i].elem, b.items[i].prio]);
        if (c !== 0) return c;
      }
      return a.items.length < b.items.length ? -1 : a.items.length > b.items.length ? 1 : 0;
    }
    if (ba === "presence" && bb === "presence") {
      const rank = { missing: 0, null: 1, value: 2 };
      if (rank[a.state] !== rank[b.state]) return rank[a.state] < rank[b.state] ? -1 : 1;
      return a.state === "value" ? _fariCmp(a.value, b.value) : 0;
    }
    if (ba === "json" && bb === "json") {
      if (a.kind !== b.kind) return _fariCmpStr(a.kind, b.kind);
      if (a.kind === "object") return _fariCmp(a.entries, b.entries);
      if (a.kind === "number") {
        const ra = typeof a.raw === "string" ? a.raw : String(a.value);
        const rb = typeof b.raw === "string" ? b.raw : String(b.value);
        if (/^-?[0-9]+$/.test(ra) && /^-?[0-9]+$/.test(rb)) {
          const ia = BigInt(ra), ib = BigInt(rb);
          return ia < ib ? -1 : ia > ib ? 1 : 0;
        }
        const c = _fariCmp(a.value, b.value);
        return c !== 0 ? c : _fariCmpStr(ra, rb);
      }
      return _fariCmp(a.value, b.value);
    }
    if (ba === "choice" && bb === "choice") {
      if (a.__tag !== b.__tag) return a.__tag < b.__tag ? -1 : 1;
      const ka = Object.keys(a).filter((k) => k !== "__tag" && k !== "tag").sort();
      const kb = Object.keys(b).filter((k) => k !== "__tag" && k !== "tag").sort();
      const nk = Math.min(ka.length, kb.length);
      for (let i = 0; i < nk; i++) {
        const kc = _fariCmpStr(ka[i], kb[i]);
        if (kc !== 0) return kc;
        const vc = _fariCmp(a[ka[i]], b[kb[i]]);
        if (vc !== 0) return vc;
      }
      return ka.length < kb.length ? -1 : ka.length > kb.length ? 1 : 0;
    }
    if (ba !== undefined && bb !== undefined && ba !== bb) {
      return _fariCmpStr(ba, bb);
    }
    const ka = Object.keys(a).sort();
    const kb = Object.keys(b).sort();
    const nk = Math.min(ka.length, kb.length);
    for (let i = 0; i < nk; i++) {
      const kc = _fariCmpStr(ka[i], kb[i]);
      if (kc !== 0) return kc;
      const vc = _fariCmp(a[ka[i]], b[kb[i]]);
      if (vc !== 0) return vc;
    }
    return ka.length < kb.length ? -1 : ka.length > kb.length ? 1 : 0;
  }
  return _fariCmpStr(String(a), String(b));
}
function _fariEq(a, b) {
  return _fariCmp(a, b) === 0;
}
function _fariCmpTyped(schema, a, b) {
  const s = schema ? _fariResolveSchema(schema) : null;
  if (!s) return _fariCmp(a, b);
  switch (s.kind) {
    case "Unit": case "Never":
      return 0;
    case "Bool": case "Int8": case "Int16": case "Int32": case "Int64":
    case "UInt8": case "UInt16": case "UInt32": case "UInt64":
    case "Float64": case "Utf8": case "Bytes":
      return _fariCmp(a, b);
    case "Fixed": {
      const va = _fariAsBigInt("Int64", a.value), vb = _fariAsBigInt("Int64", b.value);
      return va < vb ? -1 : va > vb ? 1 : 0;
    }
    case "Timestamp": case "Duration":
      return _fariTimeCompare(a, b);
    case "Ref": {
      const c = _fariCmpStr(a.arena, b.arena);
      return c !== 0 ? c : (a.index < b.index ? -1 : a.index > b.index ? 1 : 0);
    }
    case "Option":
      if (a.tag === "none") return b.tag === "none" ? 0 : -1;
      if (b.tag === "none") return 1;
      return _fariCmpTyped(s.elem, a.value, b.value);
    case "Result":
      if (Boolean(a.ok) !== Boolean(b.ok)) return a.ok ? -1 : 1;
      return a.ok ? _fariCmpTyped(s.elem, a.value, b.value) : _fariCmpTyped(s.err, a.error, b.error);
    case "Tuple":
      for (let i = 0; i < s.elems.length; i++) {
        const c = _fariCmpTyped(s.elems[i], a[i], b[i]);
        if (c !== 0) return c;
      }
      return 0;
    case "Seq": {
      const n = Math.min(a.length, b.length);
      for (let i = 0; i < n; i++) {
        const c = _fariCmpTyped(s.elem, a[i], b[i]);
        if (c !== 0) return c;
      }
      return a.length < b.length ? -1 : a.length > b.length ? 1 : 0;
    }
    case "Map": {
      const n = Math.min(a.entries.length, b.entries.length);
      for (let i = 0; i < n; i++) {
        const kc = _fariCmpTyped(s.key, a.entries[i][0], b.entries[i][0]);
        if (kc !== 0) return kc;
        const vc = _fariCmpTyped(s.elem, a.entries[i][1], b.entries[i][1]);
        if (vc !== 0) return vc;
      }
      return a.entries.length < b.entries.length ? -1 : a.entries.length > b.entries.length ? 1 : 0;
    }
    case "Set": case "Queue": case "Arena": {
      const n = Math.min(a.items.length, b.items.length);
      for (let i = 0; i < n; i++) {
        const c = _fariCmpTyped(s.elem, a.items[i], b.items[i]);
        if (c !== 0) return c;
      }
      return a.items.length < b.items.length ? -1 : a.items.length > b.items.length ? 1 : 0;
    }
    case "PQueue": {
      const n = Math.min(a.items.length, b.items.length);
      for (let i = 0; i < n; i++) {
        let c = _fariCmpTyped(s.elem, a.items[i].elem, b.items[i].elem);
        if (c !== 0) return c;
        if (s.priority) {
          c = _fariCmpTyped(s.priority, a.items[i].prio, b.items[i].prio);
          if (c !== 0) return c;
        }
      }
      return a.items.length < b.items.length ? -1 : a.items.length > b.items.length ? 1 : 0;
    }
    case "Record": {
      const fs = s.fields.slice().sort((x, y) => _fariCmpStr(x.name, y.name));
      for (const f of fs) {
        const c = _fariCmpTyped(f.type, a[f.name], b[f.name]);
        if (c !== 0) return c;
      }
      return 0;
    }
    case "Choice": {
      const na = _fariChoiceVariant(a), nb = _fariChoiceVariant(b);
      const va = s.variants.find((v) => v.name === na);
      const vb = s.variants.find((v) => v.name === nb);
      const ta = va ? va.tag : (typeof a.__tag === "number" ? a.__tag : 0);
      const tb = vb ? vb.tag : (typeof b.__tag === "number" ? b.__tag : 0);
      if (ta !== tb) return ta < tb ? -1 : 1;
      if (va) {
        const fs = va.fields.slice().sort((x, y) => _fariCmpStr(x.name, y.name));
        for (const f of fs) {
          const c = _fariCmpTyped(f.type, a[f.name], b[f.name]);
          if (c !== 0) return c;
        }
      }
      return 0;
    }
    case "JsonPresence": {
      const rank = { missing: 0, null: 1, value: 2 };
      if (rank[a.state] !== rank[b.state]) return rank[a.state] < rank[b.state] ? -1 : 1;
      return a.state === "value" ? _fariCmpTyped(s.elem, a.value, b.value) : 0;
    }
    default:
      return _fariCmp(a, b);
  }
}
function _fariEqTyped(schema, a, b) {
  return _fariCmpTyped(schema, a, b) === 0;
}
`
