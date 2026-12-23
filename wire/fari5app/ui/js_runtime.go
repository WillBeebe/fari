package ui

// jsRuntimePrelude is the zero-dependency, zero-eval, zero-innerHTML,
// zero-network-escape-hatch ES2022 runtime emitted for opt-in interactive
// P5 Web UIs. It executes identically in browsers and headless /usr/bin/gjs.
const jsRuntimePrelude = `'use strict';

const _MAX_JSON_BYTES = 524288;
const _MAX_GRAPH_NODES = 512;
const _MAX_GRAPH_EDGES = 2048;
const _HTML_NS = 'http://www.w3.org/1999/xhtml';
const _SVG_NS = 'http://www.w3.org/2000/svg';
const _TEXT_ENC = typeof TextEncoder !== 'undefined' ? new TextEncoder() : null;
const _TEXT_DEC = typeof TextDecoder !== 'undefined' ? new TextDecoder('utf-8', { fatal: true }) : null;

export class FariUIError extends Error {
  constructor(code, message, path = '') {
    super(path ? path + ': ' + message : message);
    this.name = 'FariUIError';
    this.code = code;
    this.path = path;
  }
  static boundary(message, path = '') { return new FariUIError('BOUNDARY', message, path); }
  static budget(message, path = '') { return new FariUIError('BUDGET', message, path); }
  static auth(message, path = '') { return new FariUIError('AUTH', message, path); }
}

function _isUnsafeKey(k) {
  return k === '__proto__' || k === 'constructor' || k === 'prototype';
}

function _utf8ByteLen(s) {
  if (typeof s !== 'string') throw FariUIError.boundary('expected string', 'utf8');
  if (_TEXT_ENC) return _TEXT_ENC.encode(s).byteLength;
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 0x80) n += 1;
    else if (c < 0x800) n += 2;
    else if (c >= 0xd800 && c <= 0xdbff) { i++; n += 4; }
    else n += 3;
  }
  return n;
}

function _isSafeLocalPath(p) {
  if (typeof p !== 'string' || p.length === 0 || p.length > 256 || p[0] !== '/') return false;
  if (p.startsWith('//') || /[\r\n\t "'<>\\]/.test(p)) return false;
  const low = p.toLowerCase();
  if (low.includes('javascript:') || low.includes('data:') || low.includes('http:') || low.includes('https:')) return false;
  const pathPart = p.includes('?') ? p.slice(0, p.indexOf('?')) : p;
  for (const seg of pathPart.slice(1).split('/')) {
    if (seg === '.' || seg === '..') return false;
  }
  return true;
}

function _validateAttr(name, value) {
  const low = String(name || '').toLowerCase();
  if (!low || low.startsWith('on') || low === 'srcdoc' || low === 'style' || _isUnsafeKey(low)) {
    throw FariUIError.auth('forbidden attribute ' + name, 'dom');
  }
  if (low === 'href' || low === 'src' || low === 'action' || low === 'xlink:href') {
    if (!_isSafeLocalPath(String(value || ''))) {
      throw FariUIError.auth('unsafe URL in attribute ' + name, 'dom');
    }
  }
}

export function parseStrictJSON(input, maxBytes = _MAX_JSON_BYTES, maxDepth = 32) {
  if (typeof input !== 'string') throw FariUIError.boundary('expected JSON string', 'json');
  if (_utf8ByteLen(input) > maxBytes) throw FariUIError.budget('JSON exceeds maxBytes', 'json');
  const src = input;
  const len = src.length;
  let pos = 0;

  function skipWS() {
    while (pos < len) {
      const c = src.charCodeAt(pos);
      if (c === 0x20 || c === 0x09 || c === 0x0a || c === 0x0d) pos++;
      else break;
    }
  }

  function parseString() {
    if (src.charCodeAt(pos) !== 0x22) throw FariUIError.boundary('expected JSON string', 'json');
    pos++;
    let out = '';
    while (pos < len) {
      const c = src.charCodeAt(pos++);
      if (c === 0x22) return out;
      if (c < 0x20) throw FariUIError.boundary('control char in JSON string', 'json');
      if (c !== 0x5c) {
        out += String.fromCharCode(c);
        continue;
      }
      if (pos >= len) throw FariUIError.boundary('unterminated JSON escape', 'json');
      const e = src.charCodeAt(pos++);
      switch (e) {
        case 0x22: out += '"'; break;
        case 0x5c: out += '\\'; break;
        case 0x2f: out += '/'; break;
        case 0x62: out += '\b'; break;
        case 0x66: out += '\f'; break;
        case 0x6e: out += '\n'; break;
        case 0x72: out += '\r'; break;
        case 0x74: out += '\t'; break;
        case 0x75: {
          if (pos + 4 > len) throw FariUIError.boundary('truncated unicode escape', 'json');
          const hex = src.slice(pos, pos + 4);
          if (!/^[0-9a-fA-F]{4}$/.test(hex)) throw FariUIError.boundary('invalid unicode escape', 'json');
          const code = parseInt(hex, 16);
          pos += 4;
          if (code >= 0xd800 && code <= 0xdbff) {
            if (pos + 6 > len || src.charCodeAt(pos) !== 0x5c || src.charCodeAt(pos + 1) !== 0x75) {
              throw FariUIError.boundary('unpaired high surrogate', 'json');
            }
            const loHex = src.slice(pos + 2, pos + 6);
            if (!/^[0-9a-fA-F]{4}$/.test(loHex)) throw FariUIError.boundary('invalid low surrogate', 'json');
            const lo = parseInt(loHex, 16);
            if (lo < 0xdc00 || lo > 0xdfff) throw FariUIError.boundary('unpaired high surrogate', 'json');
            pos += 6;
            out += String.fromCharCode(code, lo);
          } else if (code >= 0xdc00 && code <= 0xdfff) {
            throw FariUIError.boundary('unpaired low surrogate', 'json');
          } else {
            out += String.fromCharCode(code);
          }
          break;
        }
        default:
          throw FariUIError.boundary('invalid JSON escape', 'json');
      }
    }
    throw FariUIError.boundary('unterminated JSON string', 'json');
  }

  function parseNumber() {
    const start = pos;
    if (src.charCodeAt(pos) === 0x2d) pos++;
    if (pos >= len) throw FariUIError.boundary('invalid JSON number', 'json');
    if (src.charCodeAt(pos) === 0x30) pos++;
    else if (src.charCodeAt(pos) >= 0x31 && src.charCodeAt(pos) <= 0x39) {
      pos++;
      while (pos < len && src.charCodeAt(pos) >= 0x30 && src.charCodeAt(pos) <= 0x39) pos++;
    } else throw FariUIError.boundary('invalid JSON number', 'json');
    if (pos < len && src.charCodeAt(pos) === 0x2e) {
      pos++;
      if (pos >= len || src.charCodeAt(pos) < 0x30 || src.charCodeAt(pos) > 0x39) throw FariUIError.boundary('invalid fraction', 'json');
      while (pos < len && src.charCodeAt(pos) >= 0x30 && src.charCodeAt(pos) <= 0x39) pos++;
    }
    if (pos < len && (src.charCodeAt(pos) === 0x65 || src.charCodeAt(pos) === 0x45)) {
      pos++;
      if (pos < len && (src.charCodeAt(pos) === 0x2b || src.charCodeAt(pos) === 0x2d)) pos++;
      if (pos >= len || src.charCodeAt(pos) < 0x30 || src.charCodeAt(pos) > 0x39) throw FariUIError.boundary('invalid exponent', 'json');
      while (pos < len && src.charCodeAt(pos) >= 0x30 && src.charCodeAt(pos) <= 0x39) pos++;
    }
    const num = Number(src.slice(start, pos));
    if (!Number.isFinite(num)) throw FariUIError.boundary('non-finite number', 'json');
    return num;
  }

  function parseValue(depth) {
    if (depth > maxDepth) throw FariUIError.budget('JSON depth exceeded', 'json');
    skipWS();
    if (pos >= len) throw FariUIError.boundary('unexpected end of JSON', 'json');
    const c = src.charCodeAt(pos);
    if (c === 0x7b) {
      pos++;
      const obj = Object.create(null);
      const seen = new Set();
      skipWS();
      if (pos < len && src.charCodeAt(pos) === 0x7d) { pos++; return obj; }
      while (true) {
        skipWS();
        const k = parseString();
        if (_isUnsafeKey(k)) throw FariUIError.boundary('forbidden key ' + k, 'json');
        if (seen.has(k)) throw FariUIError.boundary('duplicate key ' + k, 'json');
        seen.add(k);
        skipWS();
        if (pos >= len || src.charCodeAt(pos) !== 0x3a) throw FariUIError.boundary('expected ":"', 'json');
        pos++;
        obj[k] = parseValue(depth + 1);
        skipWS();
        if (pos >= len) throw FariUIError.boundary('unterminated object', 'json');
        const next = src.charCodeAt(pos++);
        if (next === 0x7d) return obj;
        if (next !== 0x2c) throw FariUIError.boundary('expected "," or "}"', 'json');
      }
    }
    if (c === 0x5b) {
      pos++;
      const arr = [];
      skipWS();
      if (pos < len && src.charCodeAt(pos) === 0x5d) { pos++; return arr; }
      while (true) {
        arr.push(parseValue(depth + 1));
        skipWS();
        if (pos >= len) throw FariUIError.boundary('unterminated array', 'json');
        const next = src.charCodeAt(pos++);
        if (next === 0x5d) return arr;
        if (next !== 0x2c) throw FariUIError.boundary('expected "," or "]"', 'json');
      }
    }
    if (c === 0x22) return parseString();
    if (c === 0x74 && src.slice(pos, pos + 4) === 'true') { pos += 4; return true; }
    if (c === 0x66 && src.slice(pos, pos + 5) === 'false') { pos += 5; return false; }
    if (c === 0x6e && src.slice(pos, pos + 4) === 'null') { pos += 4; return null; }
    if (c === 0x2d || (c >= 0x30 && c <= 0x39)) return parseNumber();
    throw FariUIError.boundary('unexpected JSON token', 'json');
  }

  const res = parseValue(0);
  skipWS();
  if (pos !== len) throw FariUIError.boundary('trailing JSON tokens', 'json');
  return res;
}

export function sanitizePlainObject(obj) {
  if (obj === null || typeof obj !== 'object' || Array.isArray(obj)) {
    throw FariUIError.boundary('expected object', 'input');
  }
  const out = Object.create(null);
  const keys = Object.keys(obj);
  for (let i = 0; i < keys.length; i++) {
    const k = keys[i];
    if (_isUnsafeKey(k)) throw FariUIError.boundary('forbidden key ' + k, 'input');
    out[k] = obj[k];
  }
  return out;
}

function _rec(entries) {
  const obj = Object.create(null);
  for (let i = 0; i < entries.length; i++) {
    const k = entries[i][0];
    if (_isUnsafeKey(k)) throw FariUIError.boundary('forbidden key ' + k, 'record');
    obj[k] = entries[i][1];
  }
  return obj;
}

function _recUpdate(base, updates) {
  const obj = Object.create(null);
  if (base && typeof base === 'object') {
    for (const k of Object.keys(base)) {
      if (!_isUnsafeKey(k)) obj[k] = base[k];
    }
  }
  for (let i = 0; i < updates.length; i++) {
    const k = updates[i][0];
    if (_isUnsafeKey(k)) throw FariUIError.boundary('forbidden key ' + k, 'record');
    obj[k] = updates[i][1];
  }
  return obj;
}

function _deepEqual(a, b) {
  if (a === b) return true;
  if (a === null || b === null || typeof a !== 'object' || typeof b !== 'object') return false;
  if (Array.isArray(a) !== Array.isArray(b)) return false;
  if (Array.isArray(a)) {
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (!_deepEqual(a[i], b[i])) return false;
    }
    return true;
  }
  const ka = Object.keys(a);
  const kb = Object.keys(b);
  if (ka.length !== kb.length) return false;
  for (let i = 0; i < ka.length; i++) {
    const k = ka[i];
    if (!Object.prototype.hasOwnProperty.call(b, k) || !_deepEqual(a[k], b[k])) return false;
  }
  return true;
}

function _cmpVals(a, b) {
  if (typeof a === 'number' && typeof b === 'number') {
    return a < b ? -1 : (a > b ? 1 : 0);
  }
  if (typeof a === 'boolean' && typeof b === 'boolean') {
    return a === b ? 0 : (a ? 1 : -1);
  }
  if (typeof a === 'string' && typeof b === 'string') {
    return a < b ? -1 : (a > b ? 1 : 0);
  }
  const sa = _valStr(a);
  const sb = _valStr(b);
  return sa < sb ? -1 : (sa > sb ? 1 : 0);
}

function _checkedDiv(a, b, isFloat) {
  if (b === 0) throw FariUIError.boundary('division by zero', 'arith');
  return isFloat ? (a / b) : Math.trunc(a / b);
}

function _checkedMod(a, b) {
  if (b === 0) throw FariUIError.boundary('modulo by zero', 'arith');
  return a % b;
}

// Checks a result against its integer type.
function _checkInt(v, min, max) {
  if (!(v >= min && v <= max)) throw FariUIError.boundary('integer out of range', 'arith');
  return v === 0 ? 0 : Number(v);
}

// Numbers here are float64, which rounds past 2^53, so a result that large is checked exactly.
function _intBin(op, a, b, min, max) {
  const calc = (x, y) => (op === '+' ? x + y : op === '-' ? x - y : x * y);
  const v = calc(a, b);
  const rounded = Number.isInteger(v) && !Number.isSafeInteger(v);
  return _checkInt(rounded ? calc(BigInt(a), BigInt(b)) : v, min, max);
}

function _castInt(v, minVal, maxExcl) {
  if (typeof v !== 'number' || !Number.isFinite(v)) {
    throw FariUIError.boundary('non-finite cast to signed integer', 'cast');
  }
  const t = Math.trunc(v);
  if (t < minVal || t >= maxExcl) {
    throw FariUIError.boundary('cast out of signed integer range', 'cast');
  }
  return t === 0 ? 0 : t;
}

function _castUint(v, maxExcl) {
  if (typeof v !== 'number' || !Number.isFinite(v)) {
    throw FariUIError.boundary('non-finite cast to unsigned integer', 'cast');
  }
  const t = Math.trunc(v);
  if (t < 0 || (maxExcl !== undefined && t >= maxExcl)) {
    throw FariUIError.boundary('cast out of unsigned integer range', 'cast');
  }
  return t === 0 ? 0 : t;
}

function _wrapInt(big, bits, signed) {
  return Number(signed ? BigInt.asIntN(bits, big) : BigInt.asUintN(bits, big));
}

function _bitNot(a, bits = 64, signed = true) {
  return _wrapInt(~BigInt(Math.trunc(a)), bits, signed);
}

function _bitBin(op, a, b, bits = 64, signed = true) {
  const ba = BigInt(Math.trunc(a));
  const bb = BigInt(Math.trunc(b));
  if (op === '&') return Number(ba & bb);
  if (op === '|') return Number(ba | bb);
  if (op === '^') return Number(ba ^ bb);
  if (b < 0 || b >= bits) throw FariUIError.boundary('invalid shift amount', 'arith');
  return _wrapInt(op === '<<' ? ba << bb : ba >> bb, bits, signed);
}

function _utf8Encode(s) {
  if (_TEXT_ENC) return _TEXT_ENC.encode(s);
  const out = [];
  for (let i = 0; i < s.length; i++) {
    let cp = s.codePointAt(i);
    if (cp > 0xffff) i++;
    if (cp < 0x80) out.push(cp);
    else if (cp < 0x800) out.push(0xc0 | (cp >> 6), 0x80 | (cp & 0x3f));
    else if (cp < 0x10000) out.push(0xe0 | (cp >> 12), 0x80 | ((cp >> 6) & 0x3f), 0x80 | (cp & 0x3f));
    else out.push(0xf0 | (cp >> 18), 0x80 | ((cp >> 12) & 0x3f), 0x80 | ((cp >> 6) & 0x3f), 0x80 | (cp & 0x3f));
  }
  return new Uint8Array(out);
}

function _utf8Decode(bytes) {
  if (_TEXT_DEC) {
    try { return _TEXT_DEC.decode(bytes); } catch { throw FariUIError.boundary('invalid UTF-8 slice', 'utf8'); }
  }
  let out = '';
  for (let i = 0; i < bytes.length;) {
    const b0 = bytes[i++];
    if (b0 < 0x80) { out += String.fromCodePoint(b0); continue; }
    if ((b0 & 0xe0) === 0xc0 && i < bytes.length) {
      const b1 = bytes[i++];
      if ((b1 & 0xc0) !== 0x80) throw FariUIError.boundary('invalid UTF-8 slice', 'utf8');
      const cp = ((b0 & 0x1f) << 6) | (b1 & 0x3f);
      if (cp < 0x80) throw FariUIError.boundary('overlong UTF-8', 'utf8');
      out += String.fromCodePoint(cp);
      continue;
    }
    if ((b0 & 0xf0) === 0xe0 && i + 1 < bytes.length) {
      const b1 = bytes[i++], b2 = bytes[i++];
      if ((b1 & 0xc0) !== 0x80 || (b2 & 0xc0) !== 0x80) throw FariUIError.boundary('invalid UTF-8 slice', 'utf8');
      const cp = ((b0 & 0x0f) << 12) | ((b1 & 0x3f) << 6) | (b2 & 0x3f);
      if (cp < 0x800 || (cp >= 0xd800 && cp <= 0xdfff)) throw FariUIError.boundary('invalid UTF-8 scalar', 'utf8');
      out += String.fromCodePoint(cp);
      continue;
    }
    if ((b0 & 0xf8) === 0xf0 && i + 2 < bytes.length) {
      const b1 = bytes[i++], b2 = bytes[i++], b3 = bytes[i++];
      if ((b1 & 0xc0) !== 0x80 || (b2 & 0xc0) !== 0x80 || (b3 & 0xc0) !== 0x80) throw FariUIError.boundary('invalid UTF-8 slice', 'utf8');
      const cp = ((b0 & 0x07) << 18) | ((b1 & 0x3f) << 12) | ((b2 & 0x3f) << 6) | (b3 & 0x3f);
      if (cp < 0x10000 || cp > 0x10ffff) throw FariUIError.boundary('invalid UTF-8 scalar', 'utf8');
      out += String.fromCodePoint(cp);
      continue;
    }
    throw FariUIError.boundary('invalid UTF-8 slice', 'utf8');
  }
  return out;
}

// partMax limits the bytes in each part for a Result output; null means one is too long.
function _strSplit(s, sep, partMax = 0) {
  const parts = sep === '' ? Array.from(s) : s.split(sep);
  return partMax > 0 && parts.some((p) => _utf8ByteLen(p) > partMax) ? null : parts;
}

function _strByteAt(s, idx) {
  const b = _utf8Encode(s);
  return (idx >= 0 && idx < b.length) ? { _opt: 'some', value: b[idx] } : { _opt: 'none' };
}

function _strByteSlice(s, lo, hi) {
  return _utf8Decode(_seqSlice(_utf8Encode(s), lo, hi, 'byte_slice'));
}

function _strScalarAt(s, idx) {
  const arr = Array.from(s);
  return (idx >= 0 && idx < arr.length) ? { _opt: 'some', value: arr[idx].codePointAt(0) } : { _opt: 'none' };
}

function _strScalarSlice(s, lo, hi) {
  return _seqSlice(Array.from(s), lo, hi, 'scalar_slice').join('');
}

// Indices past the end are clamped to it; an inverted range is an error.
function _seqSlice(s, lo, hi, op = 'seq_slice') {
  const a = Math.max(lo, 0), z = Math.max(hi, 0);
  if (a > z) throw FariUIError.boundary(op + ' range [' + lo + ':' + hi + '] is inverted', op);
  return (s || []).slice(a, z);
}

// Runs a slice for a Result output: null stands for the error a plain output would throw.
function _trySlice(slice, s, lo, hi) {
  try {
    return slice(s, lo, hi);
  } catch (e) {
    if (e instanceof FariUIError) return null;
    throw e;
  }
}

// Wraps a collection or text in the op's declared Result<T<min..max>, E>; null is always Err.
function _bounded(out, min, max, err) {
  if (out === null) return { err };
  const n = typeof out === 'string' ? _utf8ByteLen(out) : Array.isArray(out) ? out.length : Object.keys(out).length;
  return n < min || n > max ? { err } : { ok: out };
}

function _seqZip(a, b) {
  const sa = a || [], sb = b || [];
  const n = sa.length < sb.length ? sa.length : sb.length;
  const out = new Array(n);
  for (let i = 0; i < n; i++) out[i] = [sa[i], sb[i]];
  return out;
}

function _seqPartition(s, fn) {
  const arr = s || [];
  const yes = [], no = [];
  for (let i = 0; i < arr.length; i++) {
    if (fn(arr[i])) yes.push(arr[i]);
    else no.push(arr[i]);
  }
  return [yes, no];
}

function _seqDistinct(s, kfn) {
  const arr = s || [];
  const out = [], seen = [];
  for (let i = 0; i < arr.length; i++) {
    const key = kfn ? kfn(arr[i]) : arr[i];
    let dup = false;
    for (let j = 0; j < seen.length; j++) {
      if (_deepEqual(seen[j], key)) { dup = true; break; }
    }
    if (!dup) { seen.push(key); out.push(arr[i]); }
  }
  return out;
}

function _seqSortCmp(s, cmpFn, desc) {
  return [...(s || [])].sort((a, b) => {
    const r = cmpFn(a, b);
    if (typeof r === 'boolean') {
      const ab = r;
      const ba = !!cmpFn(b, a);
      const c = ab === ba ? 0 : (ab ? -1 : 1);
      return desc ? -c : c;
    }
    const c = r < 0 ? -1 : (r > 0 ? 1 : 0);
    return desc ? -c : c;
  });
}

function _mapDelete(m, k) {
  const out = Object.create(null);
  if (m && typeof m === 'object') {
    for (const key of Object.keys(m)) {
      if (!_isUnsafeKey(key) && key !== k) out[key] = m[key];
    }
  }
  return out;
}

function _mapKeys(m) {
  return Object.keys(m || {}).sort((a, b) => (a < b ? -1 : (a > b ? 1 : 0)));
}

function _mapEntries(m) {
  const src = m || {};
  return _mapKeys(src).map((k) => [k, src[k]]);
}

function _setHas(s, v) {
  const arr = s || [];
  for (let i = 0; i < arr.length; i++) if (_deepEqual(arr[i], v)) return true;
  return false;
}

function _setAdd(s, v) {
  const arr = s || [];
  if (_setHas(arr, v)) return arr.slice();
  const out = [];
  let inserted = false;
  for (let i = 0; i < arr.length; i++) {
    if (!inserted && _cmpVals(v, arr[i]) < 0) { out.push(v); inserted = true; }
    out.push(arr[i]);
  }
  if (!inserted) out.push(v);
  return out;
}

function _setRemove(s, v) {
  return (s || []).filter((x) => !_deepEqual(x, v));
}

function _setUnion(a, b) {
  let out = (a || []).slice();
  const sb = b || [];
  for (let i = 0; i < sb.length; i++) out = _setAdd(out, sb[i]);
  return out;
}

function _setIntersect(a, b) {
  const sa = a || [], sb = b || [];
  let out = [];
  for (let i = 0; i < sa.length; i++) if (_setHas(sb, sa[i])) out = _setAdd(out, sa[i]);
  return out;
}

function _setDiff(a, b) {
  const sa = a || [], sb = b || [];
  let out = [];
  for (let i = 0; i < sa.length; i++) if (!_setHas(sb, sa[i])) out = _setAdd(out, sa[i]);
  return out;
}

function _queuePop(q, mode) {
  const arr = q || [];
  if (arr.length === 0) {
    if (mode === 'option_elem' || mode === 'option_pair') return { _opt: 'none' };
    return [{ _opt: 'none' }, []];
  }
  const head = arr[0];
  const rest = arr.slice(1);
  if (mode === 'option_elem') return { _opt: 'some', value: head };
  if (mode === 'option_pair') return { _opt: 'some', value: [head, rest] };
  return [{ _opt: 'some', value: head }, rest];
}

function _valStr(v) {
  if (v === null || v === undefined) return '';
  if (typeof v === 'boolean') return v ? 'true' : 'false';
  if (typeof v === 'object' && Object.prototype.hasOwnProperty.call(v, '_opt')) {
    return v._opt === 'some' ? _valStr(v.value) : '';
  }
  if (typeof v === 'object' && Object.prototype.hasOwnProperty.call(v, '_variant')) {
    return String(v._variant);
  }
  if (typeof v === 'object' && !Array.isArray(v)) {
    const keys = Object.keys(v);
    if (keys.length === 1 && (keys[0] === 'ok' || keys[0] === 'err')) {
      return _valStr(v[keys[0]]);
    }
  }
  return String(v);
}

function _sanitizeDOMID(s) {
  let out = '';
  for (let i = 0; i < s.length; i++) {
    const c = s[i];
    if ((c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c === '_' || c === '-') {
      out += c;
    } else {
      out += '_';
    }
  }
  return out || 'id';
}

// Compute Longest Increasing Subsequence indices of seq (ignoring -1 entries) in O(N log N).
export function computeLIS(seq) {
  const n = seq.length;
  if (n === 0) return [];
  const tails = [];
  const tailIndices = [];
  const prev = new Int32Array(n);
  prev.fill(-1);
  for (let i = 0; i < n; i++) {
    const v = seq[i];
    if (v < 0) continue;
    let lo = 0;
    let hi = tails.length;
    while (lo < hi) {
      const mid = (lo + hi) >> 1;
      if (tails[mid] < v) lo = mid + 1;
      else hi = mid;
    }
    if (lo > 0) prev[i] = tailIndices[lo - 1];
    tails[lo] = v;
    tailIndices[lo] = i;
  }
  const out = new Array(tailIndices.length);
  let k = tailIndices.length > 0 ? tailIndices[tailIndices.length - 1] : -1;
  for (let j = out.length - 1; j >= 0; j--) {
    out[j] = k;
    k = prev[k];
  }
  return out;
}

// Exact integer bounded virtual-list window calculation matching Go ComputeVirtualWindow.
export function computeVirtualWindow(totalRaw, maxItems, scrollTopPX, itemHeightPX, viewportItems, overscan) {
  if (itemHeightPX <= 0) itemHeightPX = 32;
  if (viewportItems <= 0) viewportItems = 10;
  if (overscan < 0) overscan = 0;
  if (maxItems <= 0) maxItems = 1024;
  let total = totalRaw;
  if (total > maxItems) total = maxItems;
  if (total < 0) total = 0;
  if (scrollTopPX < 0) scrollTopPX = 0;
  const totalHeight = total * itemHeightPX;
  let maxScroll = totalHeight - viewportItems * itemHeightPX;
  if (maxScroll < 0) maxScroll = 0;
  if (scrollTopPX > maxScroll) scrollTopPX = maxScroll;
  const firstVisible = Math.floor(scrollTopPX / itemHeightPX);
  let startIdx = firstVisible - overscan;
  if (startIdx < 0) startIdx = 0;
  let endIdx = firstVisible + viewportItems + overscan;
  if (endIdx > total) endIdx = total;
  if (endIdx < startIdx) endIdx = startIdx;
  return {
    total_items: total,
    start_index: startIdx,
    end_index: endIdx,
    visible_count: endIdx - startIdx,
    item_height_px: itemHeightPX,
    viewport_items: viewportItems,
    overscan: overscan,
    scroll_top_px: scrollTopPX,
    top_spacer_px: startIdx * itemHeightPX,
    bottom_spacer_px: (total - endIdx) * itemHeightPX,
    total_height_px: totalHeight,
    max_items: maxItems,
  };
}

function _graphStatusColors(status, provisional) {
  if (provisional) return ['#3b2f10', '#f59e0b'];
  switch (status) {
    case 'completed': return ['#0f2e24', '#10b981'];
    case 'running': return ['#172554', '#3b82f6'];
    case 'failed': return ['#3b1116', '#ef4444'];
    case 'cancelled': return ['#1e293b', '#94a3b8'];
    default: return ['#1e293b', '#475569'];
  }
}

function _insertSorted(arr, item) {
  let lo = 0, hi = arr.length;
  while (lo < hi) {
    const mid = (lo + hi) >> 1;
    if (arr[mid] < item) lo = mid + 1;
    else hi = mid;
  }
  arr.splice(lo, 0, item);
}

// Exact integer layered DAG layout matching Go LayoutGraph byte-for-byte.
export function layoutGraph(nodes, edges, opts = {}) {
  const nodeWidth = opts.node_width > 0 ? opts.node_width : 168;
  const nodeHeight = opts.node_height > 0 ? opts.node_height : 52;
  const colGap = opts.col_gap > 0 ? opts.col_gap : 64;
  const rowGap = opts.row_gap > 0 ? opts.row_gap : 24;
  const padding = opts.padding > 0 ? opts.padding : 24;
  const maxOps = opts.max_ops > 0 ? opts.max_ops : 4096;

  if (nodes.length > _MAX_GRAPH_NODES) throw FariUIError.budget('graph node count exceeded', 'graph');
  if (edges.length > _MAX_GRAPH_EDGES) throw FariUIError.budget('graph edge count exceeded', 'graph');

  const nodeMap = new Map();
  const ids = [];
  for (let i = 0; i < nodes.length; i++) {
    const n = nodes[i];
    if (!n.id || _isUnsafeKey(n.id) || nodeMap.has(n.id)) {
      throw FariUIError.boundary('invalid or duplicate graph node id: ' + n.id, 'graph');
    }
    nodeMap.set(n.id, n);
    ids.push(n.id);
  }
  ids.sort((a, b) => (a < b ? -1 : a > b ? 1 : 0));

  const adj = new Map();
  const inDeg = new Map();
  for (const id of ids) {
    adj.set(id, []);
    inDeg.set(id, 0);
  }
  const cleanEdges = [];
  for (let i = 0; i < edges.length; i++) {
    const e = edges[i];
    if (!nodeMap.has(e.from) || !nodeMap.has(e.to)) continue;
    cleanEdges.push(e);
  }
  cleanEdges.sort((a, b) => {
    if (a.from !== b.from) return a.from < b.from ? -1 : 1;
    if (a.to !== b.to) return a.to < b.to ? -1 : 1;
    const al = a.label || '', bl = b.label || '';
    return al < bl ? -1 : al > bl ? 1 : 0;
  });
  for (const e of cleanEdges) {
    adj.get(e.from).push(e.to);
    inDeg.set(e.to, inDeg.get(e.to) + 1);
  }

  const layer = new Map();
  const ready = [];
  for (const id of ids) {
    layer.set(id, 0);
    if (inDeg.get(id) === 0) ready.push(id);
  }
  let processed = 0;
  while (ready.length > 0) {
    const curr = ready.shift();
    processed++;
    for (const nxt of adj.get(curr)) {
      if (layer.get(curr) + 1 > layer.get(nxt)) {
        layer.set(nxt, layer.get(curr) + 1);
      }
      const d = inDeg.get(nxt) - 1;
      inDeg.set(nxt, d);
      if (d === 0) _insertSorted(ready, nxt);
    }
  }

  const cycleFound = processed < ids.length;
  if (cycleFound) {
    let maxL = 0;
    for (const l of layer.values()) if (l > maxL) maxL = l;
    for (const id of ids) {
      if (inDeg.get(id) > 0) layer.set(id, maxL + 1);
    }
  }

  let maxLayer = 0;
  const byLayer = new Map();
  for (const id of ids) {
    const l = layer.get(id);
    if (l > maxLayer) maxLayer = l;
    if (!byLayer.has(l)) byLayer.set(l, []);
    byLayer.get(l).push(id);
  }
  let maxRows = 0;
  for (let l = 0; l <= maxLayer; l++) {
    const col = byLayer.get(l) || [];
    if (col.length > maxRows) maxRows = col.length;
  }
  if (maxRows === 0) maxRows = 1;
  const numCols = ids.length === 0 ? 1 : maxLayer + 1;
  const width = padding * 2 + numCols * nodeWidth + (numCols - 1) * colGap;
  const height = padding * 2 + maxRows * nodeHeight + (maxRows - 1) * rowGap;

  const placedByID = new Map();
  const placedNodes = [];
  for (let l = 0; l <= maxLayer; l++) {
    const col = byLayer.get(l) || [];
    for (let rowIdx = 0; rowIdx < col.length; rowIdx++) {
      const id = col[rowIdx];
      const inp = nodeMap.get(id);
      const x = padding + l * (nodeWidth + colGap);
      const y = padding + rowIdx * (nodeHeight + rowGap);
      const pn = {
        id: inp.id,
        label: inp.label,
        status: inp.status,
        layer: l,
        row: rowIdx,
        x, y,
        width: nodeWidth,
        height: nodeHeight,
      };
      if (inp.provisional) pn.provisional = true;
      if (inp.progress) pn.progress = inp.progress;
      placedByID.set(id, pn);
      placedNodes.push(pn);
    }
  }

  const placedEdges = [];
  for (const e of cleanEdges) {
    const src = placedByID.get(e.from);
    const dst = placedByID.get(e.to);
    const x1 = src.x + src.width;
    const y1 = src.y + Math.trunc(src.height / 2);
    const x2 = dst.x;
    const y2 = dst.y + Math.trunc(dst.height / 2);
    const midX = Math.trunc((x1 + x2) / 2);
    const pe = {
      from: e.from,
      to: e.to,
      x1, y1,
      cx1: midX, cy1: y1,
      cx2: midX, cy2: y2,
      x2, y2,
      path_d: 'M ' + x1 + ' ' + y1 + ' C ' + midX + ' ' + y1 + ' ' + midX + ' ' + y2 + ' ' + x2 + ' ' + y2,
    };
    if (e.label) pe.label = e.label;
    placedEdges.push(pe);
  }

  const ops = [{ op: 'clear', x: 0, y: 0, w: width, h: height, fill: '#0f172a' }];
  for (const e of placedEdges) {
    if (ops.length >= maxOps) break;
    ops.push({
      op: 'bezier', x: e.x1, y: e.y1, cx1: e.cx1, cy1: e.cy1, cx2: e.cx2, cy2: e.cy2,
      x2: e.x2, y2: e.y2, stroke: '#64748b', key: e.from + '->' + e.to,
    });
  }
  for (const n of placedNodes) {
    if (ops.length + 2 > maxOps) break;
    const [fill, stroke] = _graphStatusColors(n.status, !!n.provisional);
    ops.push({ op: 'rect', x: n.x, y: n.y, w: n.width, h: n.height, fill, stroke, key: n.id });
    ops.push({ op: 'text', x: n.x + 12, y: n.y + 30, fill: '#f8fafc', text: n.label, key: n.id + ':label' });
  }

  const out = { width, height, view_box: '0 0 ' + width + ' ' + height, nodes: placedNodes, edges: placedEdges, canvas_ops: ops };
  if (cycleFound) out.cycle_found = true;
  return out;
}

// Explicit host-supplied bounded-queue stream channel controller matching Go StreamController.
export class StreamChannelController {
  constructor(spec) {
    if (!spec || !(spec.queue_limit > 0)) throw FariUIError.budget('stream requires positive queue_limit', 'stream');
    if (spec.transport !== 'sse' && spec.transport !== 'websocket') {
      throw FariUIError.boundary('invalid stream transport: ' + spec.transport, 'stream');
    }
    this._spec = spec;
    this._connected = true;
    this._cancelled = false;
    this._epoch = 1;
    this._lastCommittedSeq = 0;
    this._ingress = [];
    this._reorder = new Map();
    this._committedCount = 0;
    this._duplicatesIgnored = 0;
    this._staleEpochIgnored = 0;
    this._droppedCount = 0;
    this._reconnectCount = 0;
  }

  enqueue(ev) {
    if (!ev || typeof ev !== 'object') return { ok: false, reason: 'invalid_event' };
    if (this._cancelled) return { ok: false, reason: 'cancelled' };
    if (!this._connected) return { ok: false, reason: 'disconnected' };
    if (this._spec.sequence_ordered && !(ev.seq > 0)) return { ok: false, reason: 'invalid_seq' };
    if (ev.epoch > 0 && ev.epoch < this._epoch) {
      this._staleEpochIgnored++;
      return { ok: false, reason: 'stale_epoch' };
    }
    if (this._ingress.length >= this._spec.queue_limit) {
      this._droppedCount++;
      return { ok: false, reason: 'queue_full' };
    }
    this._ingress.push(ev);
    return { ok: true, reason: '' };
  }

  drain(commitFn) {
    if (this._cancelled) {
      this._ingress = [];
      this._reorder.clear();
      return [];
    }
    const queue = this._ingress;
    this._ingress = [];
    const committed = [];
    const flushReady = () => {
      while (!this._cancelled) {
        const nextSeq = this._lastCommittedSeq + 1;
        if (!this._reorder.has(nextSeq)) break;
        const bufEv = this._reorder.get(nextSeq);
        if (bufEv.epoch > 0 && bufEv.epoch < this._epoch) {
          this._reorder.delete(nextSeq);
          this._staleEpochIgnored++;
          continue;
        }
        if (commitFn) commitFn(bufEv);
        this._reorder.delete(nextSeq);
        this._lastCommittedSeq = bufEv.seq;
        this._committedCount++;
        committed.push(bufEv);
      }
    };
    if (this._spec.sequence_ordered) flushReady();

    for (let i = 0; i < queue.length; i++) {
      if (this._cancelled) break;
      const ev = queue[i];
      if (ev.epoch > 0 && ev.epoch < this._epoch) {
        this._staleEpochIgnored++;
        continue;
      }
      if (!this._spec.sequence_ordered) {
        if (commitFn) commitFn(ev);
        if (ev.seq > this._lastCommittedSeq) this._lastCommittedSeq = ev.seq;
        this._committedCount++;
        committed.push(ev);
        continue;
      }
      if (ev.seq <= this._lastCommittedSeq) {
        this._duplicatesIgnored++;
        continue;
      }
      const expected = this._lastCommittedSeq + 1;
      if (ev.seq === expected) {
        if (commitFn) commitFn(ev);
        this._reorder.delete(ev.seq);
        this._lastCommittedSeq = ev.seq;
        this._committedCount++;
        committed.push(ev);
        flushReady();
        continue;
      }
      if (this._reorder.has(ev.seq)) {
        this._duplicatesIgnored++;
        continue;
      }
      if (this._reorder.size >= this._spec.queue_limit) {
        this._droppedCount++;
        continue;
      }
      this._reorder.set(ev.seq, ev);
    }
    return committed;
  }

  disconnect() {
    this._connected = false;
    this._ingress = [];
    this._reorder.clear();
  }

  reconnect(newEpoch) {
    if (this._cancelled) return this._lastCommittedSeq + 1;
    let nextEpoch = newEpoch;
    if (!(nextEpoch > this._epoch)) nextEpoch = this._epoch + 1;
    this._epoch = nextEpoch;
    this._connected = true;
    this._reconnectCount++;
    this._ingress = [];
    this._reorder.clear();
    return this._lastCommittedSeq + 1;
  }

  cancel() {
    this._cancelled = true;
    this._connected = false;
    this._ingress = [];
    this._reorder.clear();
  }

  stats() {
    return {
      name: this._spec.name,
      transport: this._spec.transport,
      channel: this._spec.channel,
      connected: this._connected,
      cancelled: this._cancelled,
      epoch: this._epoch,
      last_committed_seq: this._lastCommittedSeq,
      queue_limit: this._spec.queue_limit,
      ingress_len: this._ingress.length,
      reorder_len: this._reorder.size,
      committed_count: this._committedCount,
      duplicates_ignored: this._duplicatesIgnored,
      stale_epoch_ignored: this._staleEpochIgnored,
      dropped_count: this._droppedCount,
      reconnect_count: this._reconnectCount,
    };
  }
}
`
