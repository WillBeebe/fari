package codegen

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// jsValidateRuntime is the shared zero-dependency ES2022 validation, byte/UTF-8,
// prototype-safety, and bounded O(n) strict JSON parser prelude used by both
// EmitJSLibrary and EmitJSSurface.
const jsValidateRuntimeBody = `const _HAS_OWN = Object.prototype.hasOwnProperty;
const _MAX_SAFE_INT = 9007199254740991;
const _MAX_U64 = 18446744073709551615n;
const _TEXT_ENC = typeof TextEncoder !== 'undefined' ? new TextEncoder() : null;
const _TEXT_DEC = typeof TextDecoder !== 'undefined' ? new TextDecoder('utf-8', { fatal: true }) : null;

class FariError extends Error {
  constructor(code, message, path = '') {
    super(path ? path + ': ' + message : message);
    this.name = 'FariError';
    this.code = code;
    this.path = path;
  }
  static boundary(message, path = '') { return new FariError('BOUNDARY', message, path); }
  static range(message, path = '') { return new FariError('RANGE', message, path); }
  static arith(message, path = '') { return new FariError('ARITH', message, path); }
  static codec(message, path = '') { return new FariError('CODEC', message, path); }
  static budget(message, path = '') { return new FariError('BUDGET', message, path); }
  static render(message, path = '') { return new FariError('RENDER', message, path); }
  static runtime(message, path = '') { return new FariError('RUNTIME', message, path); }
}

function _isUnsafeKey(k) {
  return k === '__proto__' || k === 'constructor' || k === 'prototype';
}

function _expectPlainObject(v, path) {
  if (typeof v !== 'object' || v === null || Array.isArray(v) || ArrayBuffer.isView(v)) {
    throw FariError.boundary('expected plain object', path);
  }
  const proto = Object.getPrototypeOf(v);
  if (proto !== Object.prototype && proto !== null) {
    throw FariError.boundary('expected plain object', path);
  }
  const keys = Object.keys(v);
  for (let i = 0; i < keys.length; i++) {
    if (_isUnsafeKey(keys[i])) {
      throw FariError.boundary(` + "`forbidden key ${keys[i]}`" + `, path);
    }
  }
  return keys;
}

function _utf8ByteLen(s, path = '') {
  if (typeof s !== 'string') {
    throw FariError.boundary('expected string', path);
  }
  let n = 0;
  for (let i = 0; i < s.length; i++) {
    const c = s.charCodeAt(i);
    if (c < 0x80) {
      n += 1;
    } else if (c < 0x800) {
      n += 2;
    } else if (c >= 0xd800 && c <= 0xdbff) {
      if (i + 1 >= s.length) {
        throw FariError.boundary('unpaired high UTF-16 surrogate', path);
      }
      const lo = s.charCodeAt(i + 1);
      if (lo < 0xdc00 || lo > 0xdfff) {
        throw FariError.boundary('unpaired high UTF-16 surrogate', path);
      }
      i++;
      n += 4;
    } else if (c >= 0xdc00 && c <= 0xdfff) {
      throw FariError.boundary('unpaired low UTF-16 surrogate', path);
    } else {
      n += 3;
    }
  }
  return n;
}

function _encodeUTF8(s, path = '') {
  _utf8ByteLen(s, path);
  if (_TEXT_ENC) return _TEXT_ENC.encode(s);
  const out = [];
  for (let i = 0; i < s.length; i++) {
    let cp = s.codePointAt(i);
    if (cp > 0xffff) i++;
    if (cp < 0x80) {
      out.push(cp);
    } else if (cp < 0x800) {
      out.push(0xc0 | (cp >> 6), 0x80 | (cp & 0x3f));
    } else if (cp < 0x10000) {
      out.push(0xe0 | (cp >> 12), 0x80 | ((cp >> 6) & 0x3f), 0x80 | (cp & 0x3f));
    } else {
      out.push(0xf0 | (cp >> 18), 0x80 | ((cp >> 12) & 0x3f), 0x80 | ((cp >> 6) & 0x3f), 0x80 | (cp & 0x3f));
    }
  }
  return new Uint8Array(out);
}

function _decodeUTF8(bytes, path = '') {
  if (_TEXT_DEC) {
    try { return _TEXT_DEC.decode(bytes); } catch { throw FariError.codec('invalid UTF-8 bytes', path); }
  }
  let out = '';
  for (let i = 0; i < bytes.length;) {
    const b0 = bytes[i++];
    if (b0 < 0x80) { out += String.fromCharCode(b0); continue; }
    if ((b0 & 0xe0) === 0xc0 && i < bytes.length) {
      const b1 = bytes[i++];
      if ((b1 & 0xc0) !== 0x80) throw FariError.codec('invalid UTF-8', path);
      const cp = ((b0 & 0x1f) << 6) | (b1 & 0x3f);
      if (cp < 0x80) throw FariError.codec('overlong UTF-8', path);
      out += String.fromCharCode(cp);
      continue;
    }
    if ((b0 & 0xf0) === 0xe0 && i + 1 < bytes.length) {
      const b1 = bytes[i++], b2 = bytes[i++];
      if ((b1 & 0xc0) !== 0x80 || (b2 & 0xc0) !== 0x80) throw FariError.codec('invalid UTF-8', path);
      const cp = ((b0 & 0x0f) << 12) | ((b1 & 0x3f) << 6) | (b2 & 0x3f);
      if (cp < 0x800 || (cp >= 0xd800 && cp <= 0xdfff)) throw FariError.codec('invalid UTF-8', path);
      out += String.fromCharCode(cp);
      continue;
    }
    if ((b0 & 0xf8) === 0xf0 && i + 2 < bytes.length) {
      const b1 = bytes[i++], b2 = bytes[i++], b3 = bytes[i++];
      if ((b1 & 0xc0) !== 0x80 || (b2 & 0xc0) !== 0x80 || (b3 & 0xc0) !== 0x80) throw FariError.codec('invalid UTF-8', path);
      const cp = ((b0 & 0x07) << 18) | ((b1 & 0x3f) << 12) | ((b2 & 0x3f) << 6) | (b3 & 0x3f);
      if (cp < 0x10000 || cp > 0x10ffff) throw FariError.codec('invalid UTF-8', path);
      out += String.fromCodePoint(cp);
      continue;
    }
    throw FariError.codec('invalid UTF-8', path);
  }
  return out;
}

function _checkBool(v, path = '') {
  if (typeof v !== 'boolean') throw FariError.boundary('expected boolean', path);
  return v;
}

function _checkSafeInt(v, lo, hi, path = '') {
  if (typeof v !== 'number' || !Number.isSafeInteger(v)) {
    throw FariError.boundary('expected safe integer number', path);
  }
  if (v < lo || v > hi) {
    throw FariError.range(` + "`value ${v} outside [${lo}, ${hi}]`" + `, path);
  }
  return v;
}

function _checkU64(v, lo, hi, path = '') {
  if (typeof v !== 'bigint') {
    throw FariError.boundary('expected bigint for u64 value', path);
  }
  if (v < lo || v > hi) {
    throw FariError.range(` + "`value ${v} outside [${lo}, ${hi}]`" + `, path);
  }
  return v;
}

function _checkAscii(v, lo, hi, path = '') {
  if (typeof v !== 'string') throw FariError.boundary('expected string', path);
  const n = v.length;
  if (n < lo || n > hi) {
    throw FariError.range(` + "`ascii length ${n} outside [${lo}, ${hi}]`" + `, path);
  }
  for (let i = 0; i < n; i++) {
    const c = v.charCodeAt(i);
    if (c < 0x20 || c > 0x7e) {
      throw FariError.boundary('non-printable ASCII character', path);
    }
  }
  return v;
}

function _checkUtf8(v, lo, hi, path = '') {
  const n = _utf8ByteLen(v, path);
  if (n < lo || n > hi) {
    throw FariError.range(` + "`utf8 byte length ${n} outside [${lo}, ${hi}]`" + `, path);
  }
  for (let i = 0; i < v.length; i++) {
    const c = v.charCodeAt(i);
    if (c === 0x00 || c === 0x0d) {
      throw FariError.boundary('forbidden NUL or CR in UTF-8 text', path);
    }
  }
  return v;
}

function _checkLine(v, lo, hi, path = '') {
  const n = _utf8ByteLen(v, path);
  if (n < lo || n > hi) {
    throw FariError.range(` + "`line byte length ${n} outside [${lo}, ${hi}]`" + `, path);
  }
  for (let i = 0; i < v.length; i++) {
    const c = v.charCodeAt(i);
    if (c === 0x00 || c === 0x0a || c === 0x0d) {
      throw FariError.boundary('line contains forbidden NUL, CR, or LF', path);
    }
  }
  return v;
}

function _copyBytes(v, lo, hi, path = '') {
  if (!(v instanceof Uint8Array)) {
    throw FariError.boundary('expected Uint8Array', path);
  }
  if (v.byteLength < lo || v.byteLength > hi) {
    throw FariError.range(` + "`bytes length ${v.byteLength} outside [${lo}, ${hi}]`" + `, path);
  }
  return new Uint8Array(v.buffer, v.byteOffset, v.byteLength).slice();
}

function _bytesEqual(a, b) {
  if (!(a instanceof Uint8Array) || !(b instanceof Uint8Array) || a.byteLength !== b.byteLength) return false;
  for (let i = 0; i < a.byteLength; i++) {
    if (a[i] !== b[i]) return false;
  }
  return true;
}

function _deepEqual(a, b) {
  if (a === b) return true;
  if (a instanceof Uint8Array && b instanceof Uint8Array) return _bytesEqual(a, b);
  if (Array.isArray(a) && Array.isArray(b)) {
    if (a.length !== b.length) return false;
    for (let i = 0; i < a.length; i++) {
      if (!_deepEqual(a[i], b[i])) return false;
    }
    return true;
  }
  if (typeof a === 'object' && a !== null && typeof b === 'object' && b !== null) {
    const ka = Object.keys(a);
    const kb = Object.keys(b);
    if (ka.length !== kb.length) return false;
    for (let i = 0; i < ka.length; i++) {
      const k = ka[i];
      if (!_HAS_OWN.call(b, k) || !_deepEqual(a[k], b[k])) return false;
    }
    return true;
  }
  return false;
}

function _checkedAddSafe(a, b) {
  const r = a + b;
  if (!Number.isSafeInteger(r) || r < 0) throw FariError.arith('safe integer addition overflow');
  return r;
}

function _checkedSubSafe(a, b) {
  if (a < b) throw FariError.arith('safe integer subtraction underflow');
  return a - b;
}

function _checkedMulSafe(a, b) {
  const r = a * b;
  if (!Number.isSafeInteger(r) || r < 0) throw FariError.arith('safe integer multiplication overflow');
  return r;
}

function _checkedDivSafe(a, b) {
  if (b === 0) throw FariError.arith('division by zero');
  return Math.trunc(a / b);
}

function _checkedAddU64(a, b) {
  const r = a + b;
  if (r > _MAX_U64) throw FariError.arith('uint64 addition overflow');
  return r;
}

function _checkedSubU64(a, b) {
  if (a < b) throw FariError.arith('uint64 subtraction underflow');
  return a - b;
}

function _checkedMulU64(a, b) {
  const r = a * b;
  if (r > _MAX_U64) throw FariError.arith('uint64 multiplication overflow');
  return r;
}

function _checkedDivU64(a, b) {
  if (b === 0n) throw FariError.arith('division by zero');
  return a / b;
}

// Bounded O(n) pre-scan strict JSON decoder: rejects oversized input, unpaired
// UTF-16 surrogates, duplicate object keys, forbidden prototype keys, bare null,
// trailing tokens, and preserves large non-negative integers > 2^53-1 as bigint.
function _parseStrictJSON(input, maxBytes = 262144, maxDepth = 64) {
  let src;
  if (input instanceof Uint8Array) {
    if (input.byteLength > maxBytes) throw FariError.budget(` + "`JSON exceeds ${maxBytes} bytes`" + `);
    src = _decodeUTF8(input, 'json');
  } else if (typeof input === 'string') {
    if (_utf8ByteLen(input, 'json') > maxBytes) throw FariError.budget(` + "`JSON exceeds ${maxBytes} bytes`" + `);
    src = input;
  } else {
    throw FariError.boundary('expected JSON string or Uint8Array', 'json');
  }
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
    if (src.charCodeAt(pos) !== 0x22) throw FariError.boundary('expected JSON string', 'json');
    pos++;
    let out = '';
    while (pos < len) {
      const c = src.charCodeAt(pos++);
      if (c === 0x22) return out;
      if (c < 0x20) throw FariError.boundary('unescaped control character in JSON string', 'json');
      if (c !== 0x5c) {
        out += String.fromCharCode(c);
        continue;
      }
      if (pos >= len) throw FariError.boundary('unterminated JSON escape', 'json');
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
          if (pos + 4 > len) throw FariError.boundary('truncated unicode escape', 'json');
          const hex = src.slice(pos, pos + 4);
          if (!/^[0-9a-fA-F]{4}$/.test(hex)) throw FariError.boundary('invalid unicode escape', 'json');
          const code = parseInt(hex, 16);
          pos += 4;
          if (code >= 0xd800 && code <= 0xdbff) {
            if (pos + 6 > len || src.charCodeAt(pos) !== 0x5c || src.charCodeAt(pos + 1) !== 0x75) {
              throw FariError.boundary('unpaired high surrogate escape', 'json');
            }
            const loHex = src.slice(pos + 2, pos + 6);
            if (!/^[0-9a-fA-F]{4}$/.test(loHex)) throw FariError.boundary('invalid surrogate escape', 'json');
            const lo = parseInt(loHex, 16);
            if (lo < 0xdc00 || lo > 0xdfff) throw FariError.boundary('unpaired high surrogate escape', 'json');
            pos += 6;
            out += String.fromCharCode(code, lo);
          } else if (code >= 0xdc00 && code <= 0xdfff) {
            throw FariError.boundary('unpaired low surrogate escape', 'json');
          } else {
            out += String.fromCharCode(code);
          }
          break;
        }
        default:
          throw FariError.boundary('invalid JSON escape sequence', 'json');
      }
    }
    throw FariError.boundary('unterminated JSON string', 'json');
  }

  function parseNumber() {
    const start = pos;
    let isFloat = false;
    if (src.charCodeAt(pos) === 0x2d) pos++;
    if (pos >= len) throw FariError.boundary('invalid JSON number', 'json');
    if (src.charCodeAt(pos) === 0x30) {
      pos++;
    } else if (src.charCodeAt(pos) >= 0x31 && src.charCodeAt(pos) <= 0x39) {
      pos++;
      while (pos < len && src.charCodeAt(pos) >= 0x30 && src.charCodeAt(pos) <= 0x39) pos++;
    } else {
      throw FariError.boundary('invalid JSON number', 'json');
    }
    if (pos < len && src.charCodeAt(pos) === 0x2e) {
      isFloat = true;
      pos++;
      if (pos >= len || src.charCodeAt(pos) < 0x30 || src.charCodeAt(pos) > 0x39) {
        throw FariError.boundary('invalid JSON fraction', 'json');
      }
      while (pos < len && src.charCodeAt(pos) >= 0x30 && src.charCodeAt(pos) <= 0x39) pos++;
    }
    if (pos < len && (src.charCodeAt(pos) === 0x65 || src.charCodeAt(pos) === 0x45)) {
      isFloat = true;
      pos++;
      if (pos < len && (src.charCodeAt(pos) === 0x2b || src.charCodeAt(pos) === 0x2d)) pos++;
      if (pos >= len || src.charCodeAt(pos) < 0x30 || src.charCodeAt(pos) > 0x39) {
        throw FariError.boundary('invalid JSON exponent', 'json');
      }
      while (pos < len && src.charCodeAt(pos) >= 0x30 && src.charCodeAt(pos) <= 0x39) pos++;
    }
    const raw = src.slice(start, pos);
    if (!isFloat && raw.charCodeAt(0) !== 0x2d) {
      const bi = BigInt(raw);
      if (bi <= BigInt(_MAX_SAFE_INT)) return Number(bi);
      if (bi <= _MAX_U64) return bi;
      throw FariError.range('integer exceeds uint64 ceiling', 'json');
    }
    const num = Number(raw);
    if (!Number.isFinite(num)) throw FariError.boundary('non-finite JSON number', 'json');
    return num;
  }

  function parseValue(depth) {
    if (depth > maxDepth) throw FariError.budget(` + "`JSON depth exceeds ${maxDepth}`" + `, 'json');
    skipWS();
    if (pos >= len) throw FariError.boundary('unexpected end of JSON', 'json');
    const c = src.charCodeAt(pos);
    if (c === 0x7b) {
      pos++;
      const obj = Object.create(null);
      const seen = new Set();
      skipWS();
      if (pos < len && src.charCodeAt(pos) === 0x7d) {
        pos++;
        return obj;
      }
      while (true) {
        skipWS();
        const k = parseString();
        if (_isUnsafeKey(k)) throw FariError.boundary(` + "`forbidden JSON key ${k}`" + `, 'json');
        if (seen.has(k)) throw FariError.boundary(` + "`duplicate JSON key ${k}`" + `, 'json');
        seen.add(k);
        skipWS();
        if (pos >= len || src.charCodeAt(pos) !== 0x3a) throw FariError.boundary('expected ":" in JSON object', 'json');
        pos++;
        obj[k] = parseValue(depth + 1);
        skipWS();
        if (pos >= len) throw FariError.boundary('unterminated JSON object', 'json');
        const next = src.charCodeAt(pos++);
        if (next === 0x7d) return obj;
        if (next !== 0x2c) throw FariError.boundary('expected "," or "}" in JSON object', 'json');
      }
    }
    if (c === 0x5b) {
      pos++;
      const arr = [];
      skipWS();
      if (pos < len && src.charCodeAt(pos) === 0x5d) {
        pos++;
        return arr;
      }
      while (true) {
        arr.push(parseValue(depth + 1));
        skipWS();
        if (pos >= len) throw FariError.boundary('unterminated JSON array', 'json');
        const next = src.charCodeAt(pos++);
        if (next === 0x5d) return arr;
        if (next !== 0x2c) throw FariError.boundary('expected "," or "]" in JSON array', 'json');
      }
    }
    if (c === 0x22) return parseString();
    if (c === 0x74 && src.startsWith('true', pos)) { pos += 4; return true; }
    if (c === 0x66 && src.startsWith('false', pos)) { pos += 5; return false; }
    if (c === 0x6e && src.startsWith('null', pos)) {
      throw FariError.boundary('bare null is forbidden', 'json');
    }
    if (c === 0x2d || (c >= 0x30 && c <= 0x39)) return parseNumber();
    throw FariError.boundary('unexpected JSON token', 'json');
  }

  const value = parseValue(0);
  skipWS();
  if (pos !== len) throw FariError.boundary('trailing JSON tokens', 'json');
  return value;
}

function _encodeJSONString(s) {
  return JSON.stringify(s);
}
`

func (e *jsLibEmitter) emitValidateRuntime() {
	e.body.WriteString(jsValidateRuntimeBody)
	if e.opt.Format == JSFormatESM {
		e.body.WriteString("export { FariError };\n")
	}
	e.addExport("FariError")
	e.body.WriteString("\n")
}

// jsNumericClass returns NumericSafe53 or NumericU64 for a numeric Fari 4 type.
func (e *jsLibEmitter) jsNumericInfo(t spec.Type) (NumericInfo, bool) {
	return ClassifyTypeNumeric(t, e.types)
}

func (e *jsLibEmitter) isU64Type(t spec.Type) bool {
	info, ok := e.jsNumericInfo(t)
	return ok && info.Class == NumericU64
}

func (e *jsLibEmitter) unwrapAlias(t spec.Type) spec.Type {
	return unwrapAliasDepth(t, e.types, 0)
}

func unwrapAliasDepth(t spec.Type, types map[string]spec.TypeDefIR, depth int) spec.Type {
	if t == nil || depth > 64 {
		return t
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	if nom, ok := t.(*spec.TNominal); ok {
		if td, ok := types[nom.ID.Name]; ok && !td.Opaque && len(td.Params) == 0 {
			return unwrapAliasDepth(td.Body, types, depth+1)
		}
	}
	return t
}

// jsValidateExpr returns a JS expression validating valExpr against t and returning the normalized/copied value.
func (e *jsLibEmitter) jsValidateExpr(valExpr string, t spec.Type, pathExpr string) string {
	if t == nil {
		return valExpr
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimBool:
			return fmt.Sprintf("_checkBool(%s, %s)", valExpr, pathExpr)
		case spec.PrimGlyph:
			hi := x.Alphabet - 1
			if hi < 0 {
				hi = 15
			}
			return fmt.Sprintf("_checkSafeInt(%s, 0, %d, %s)", valExpr, hi, pathExpr)
		case spec.PrimToken:
			return fmt.Sprintf("_checkSafeInt(%s, 0, 65535, %s)", valExpr, pathExpr)
		default:
			return valExpr
		}
	case *spec.TQuantity:
		num := ClassifyNumericRange(x.Low, x.High, x.Dim)
		if num.Class == NumericSafe53 {
			return fmt.Sprintf("_checkSafeInt(%s, %d, %d, %s)", valExpr, num.Min, num.Max, pathExpr)
		}
		if num.HasBounds {
			return fmt.Sprintf("_checkU64(%s, %dn, %dn, %s)", valExpr, num.Min, num.Max, pathExpr)
		}
		return fmt.Sprintf("_checkU64(%s, 0n, _MAX_U64, %s)", valExpr, pathExpr)
	case *spec.TFin:
		num, _ := ClassifyTypeNumeric(x, nil)
		if num.Class == NumericSafe53 {
			return fmt.Sprintf("_checkSafeInt(%s, %d, %d, %s)", valExpr, num.Min, num.Max, pathExpr)
		}
		if num.HasBounds {
			return fmt.Sprintf("_checkU64(%s, %dn, %dn, %s)", valExpr, num.Min, num.Max, pathExpr)
		}
		return fmt.Sprintf("_checkU64(%s, 0n, _MAX_U64, %s)", valExpr, pathExpr)
	case *spec.TBytes:
		lo, hi := uint64(0), uint64(1<<20)
		if c, ok := x.Low.IsConst(); ok && c.IsUint64() {
			lo = c.Uint64()
		}
		if c, ok := x.High.IsConst(); ok && c.IsUint64() {
			hi = c.Uint64()
		}
		switch x.Kind {
		case spec.BytesRaw:
			return fmt.Sprintf("_copyBytes(%s, %d, %d, %s)", valExpr, lo, hi, pathExpr)
		case spec.BytesAscii:
			return fmt.Sprintf("_checkAscii(%s, %d, %d, %s)", valExpr, lo, hi, pathExpr)
		case spec.BytesUtf8:
			return fmt.Sprintf("_checkUtf8(%s, %d, %d, %s)", valExpr, lo, hi, pathExpr)
		}
	case *spec.TSeq:
		lo, hi := uint64(0), uint64(1<<20)
		if c, ok := x.Low.IsConst(); ok && c.IsUint64() {
			lo = c.Uint64()
		}
		if c, ok := x.High.IsConst(); ok && c.IsUint64() {
			hi = c.Uint64()
		}
		elemCheck := e.jsValidateExpr("_el", x.Elem, fmt.Sprintf("`${%s}[${_i}]`", pathExpr))
		return fmt.Sprintf("((_a) => { if (!Array.isArray(_a)) throw FariError.boundary('expected array', %s); if (_a.length < %d || _a.length > %d) throw FariError.range(`length ${_a.length} outside [%d, %d]`, %s); return Object.freeze(_a.map((_el, _i) => %s)); })(%s)",
			pathExpr, lo, hi, lo, hi, pathExpr, elemCheck, valExpr)
	case *spec.TTuple:
		checks := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			checks[i] = e.jsValidateExpr(fmt.Sprintf("_tp[%d]", i), el, fmt.Sprintf("`${%s}[%d]`", pathExpr, i))
		}
		return fmt.Sprintf("((_tp) => { if (!Array.isArray(_tp) || _tp.length !== %d) throw FariError.boundary('expected %d-tuple', %s); return Object.freeze([%s]); })(%s)",
			len(x.Elems), len(x.Elems), pathExpr, joinComma(checks), valExpr)
	case *spec.TRecord:
		checks := make([]string, len(x.Fields))
		assigns := make([]string, len(x.Fields))
		for i, f := range x.Fields {
			checks[i] = fmt.Sprintf("if (!_HAS_OWN.call(_rec, %s)) throw FariError.boundary('missing field %s', %s);", jsQuote(f.Name), f.Name, pathExpr)
			assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), e.jsValidateExpr(fmt.Sprintf("_rec[%s]", jsQuote(f.Name)), f.Type, fmt.Sprintf("`${%s}.%s`", pathExpr, f.Name)))
		}
		return fmt.Sprintf("((_rec) => { const _ks = _expectPlainObject(_rec, %s); if (_ks.length !== %d) throw FariError.boundary('wrong field count', %s); %s return Object.freeze({ %s }); })(%s)",
			pathExpr, len(x.Fields), pathExpr, joinSpace(checks), joinComma(assigns), valExpr)
	case *spec.TOption:
		someCheck := e.jsValidateExpr("_o.value", x.Elem, fmt.Sprintf("`${%s}.value`", pathExpr))
		return fmt.Sprintf("((_o) => { const _ks = _expectPlainObject(_o, %s); if (_o.tag === 'None' && _ks.length === 1) return Object.freeze({ tag: 'None' }); if (_o.tag === 'Some' && _ks.length === 2 && _HAS_OWN.call(_o, 'value')) return Object.freeze({ tag: 'Some', value: %s }); throw FariError.boundary('invalid Option', %s); })(%s)",
			pathExpr, someCheck, pathExpr, valExpr)
	case *spec.TResult:
		okCheck := e.jsValidateExpr("_r.value", x.Ok, fmt.Sprintf("`${%s}.value`", pathExpr))
		errCheck := e.jsValidateExpr("_r.error", x.Err, fmt.Sprintf("`${%s}.error`", pathExpr))
		return fmt.Sprintf("((_r) => { const _ks = _expectPlainObject(_r, %s); if (_r.tag === 'Ok' && _ks.length === 2 && _HAS_OWN.call(_r, 'value')) return Object.freeze({ tag: 'Ok', value: %s }); if (_r.tag === 'Err' && _ks.length === 2 && _HAS_OWN.call(_r, 'error')) return Object.freeze({ tag: 'Err', error: %s }); throw FariError.boundary('invalid Result', %s); })(%s)",
			pathExpr, okCheck, errCheck, pathExpr, valExpr)
	case *spec.TNominal:
		name := x.ID.Name
		if name == "Line" {
			return fmt.Sprintf("parseLine(%s)", valExpr)
		}
		if _, ok := e.choices[name]; ok {
			return fmt.Sprintf("validate%s(%s, %s)", jsPascalIdent(name), valExpr, pathExpr)
		}
		if _, ok := e.records[name]; ok {
			return fmt.Sprintf("validate%s(%s, %s)", jsPascalIdent(name), valExpr, pathExpr)
		}
		if td, ok := e.types[name]; ok && td.Opaque {
			return fmt.Sprintf("validate%s(%s, %s)", jsPascalIdent(name), valExpr, pathExpr)
		}
	}
	return valExpr
}

// jsDecodeFromJSONExpr converts an already strictly-parsed JSON value rawExpr into a validated JS Fari value.
func (e *jsLibEmitter) jsDecodeFromJSONExpr(rawExpr string, t spec.Type, pathExpr string) string {
	if t == nil {
		return rawExpr
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TQuantity:
		num := ClassifyNumericRange(x.Low, x.High, x.Dim)
		if num.Class == NumericU64 {
			if num.HasBounds {
				return fmt.Sprintf("((_n) => _checkU64(typeof _n === 'number' && Number.isSafeInteger(_n) && _n >= 0 ? BigInt(_n) : _n, %dn, %dn, %s))(%s)",
					num.Min, num.Max, pathExpr, rawExpr)
			}
			return fmt.Sprintf("((_n) => _checkU64(typeof _n === 'number' && Number.isSafeInteger(_n) && _n >= 0 ? BigInt(_n) : _n, 0n, _MAX_U64, %s))(%s)",
				pathExpr, rawExpr)
		}
	case *spec.TFin:
		num, _ := ClassifyTypeNumeric(x, nil)
		if num.Class == NumericU64 {
			if num.HasBounds {
				return fmt.Sprintf("((_n) => _checkU64(typeof _n === 'number' && Number.isSafeInteger(_n) && _n >= 0 ? BigInt(_n) : _n, %dn, %dn, %s))(%s)",
					num.Min, num.Max, pathExpr, rawExpr)
			}
			return fmt.Sprintf("((_n) => _checkU64(typeof _n === 'number' && Number.isSafeInteger(_n) && _n >= 0 ? BigInt(_n) : _n, 0n, _MAX_U64, %s))(%s)",
				pathExpr, rawExpr)
		}
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			lo, hi := uint64(0), uint64(1<<20)
			if c, ok := x.Low.IsConst(); ok && c.IsUint64() {
				lo = c.Uint64()
			}
			if c, ok := x.High.IsConst(); ok && c.IsUint64() {
				hi = c.Uint64()
			}
			return fmt.Sprintf("((_b) => { if (_b instanceof Uint8Array) return _copyBytes(_b, %d, %d, %s); if (!Array.isArray(_b)) throw FariError.boundary('expected byte array', %s); if (_b.length < %d || _b.length > %d) throw FariError.range(`bytes length ${_b.length} outside [%d, %d]`, %s); const _u = new Uint8Array(_b.length); for (let _i = 0; _i < _b.length; _i++) _u[_i] = _checkSafeInt(_b[_i], 0, 255, %s); return _u; })(%s)",
				lo, hi, pathExpr, pathExpr, lo, hi, lo, hi, pathExpr, pathExpr, rawExpr)
		}
	case *spec.TSeq:
		lo, hi := uint64(0), uint64(1<<20)
		if c, ok := x.Low.IsConst(); ok && c.IsUint64() {
			lo = c.Uint64()
		}
		if c, ok := x.High.IsConst(); ok && c.IsUint64() {
			hi = c.Uint64()
		}
		elemDec := e.jsDecodeFromJSONExpr("_el", x.Elem, fmt.Sprintf("`${%s}[${_i}]`", pathExpr))
		return fmt.Sprintf("((_a) => { if (!Array.isArray(_a)) throw FariError.boundary('expected array', %s); if (_a.length < %d || _a.length > %d) throw FariError.range(`length ${_a.length} outside [%d, %d]`, %s); return Object.freeze(_a.map((_el, _i) => %s)); })(%s)",
			pathExpr, lo, hi, lo, hi, pathExpr, elemDec, rawExpr)
	case *spec.TTuple:
		elems := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			elems[i] = e.jsDecodeFromJSONExpr(fmt.Sprintf("_tp[%d]", i), el, fmt.Sprintf("`${%s}[%d]`", pathExpr, i))
		}
		return fmt.Sprintf("((_tp) => { if (!Array.isArray(_tp) || _tp.length !== %d) throw FariError.boundary('expected %d-tuple', %s); return Object.freeze([%s]); })(%s)",
			len(x.Elems), len(x.Elems), pathExpr, joinComma(elems), rawExpr)
	case *spec.TRecord:
		checks := make([]string, len(x.Fields))
		assigns := make([]string, len(x.Fields))
		for i, f := range x.Fields {
			checks[i] = fmt.Sprintf("if (!_HAS_OWN.call(_rec, %s)) throw FariError.boundary('missing field %s', %s);", jsQuote(f.Name), f.Name, pathExpr)
			assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), e.jsDecodeFromJSONExpr(fmt.Sprintf("_rec[%s]", jsQuote(f.Name)), f.Type, fmt.Sprintf("`${%s}.%s`", pathExpr, f.Name)))
		}
		return fmt.Sprintf("((_rec) => { const _ks = _expectPlainObject(_rec, %s); if (_ks.length !== %d) throw FariError.boundary('wrong field count', %s); %s return Object.freeze({ %s }); })(%s)",
			pathExpr, len(x.Fields), pathExpr, joinSpace(checks), joinComma(assigns), rawExpr)
	case *spec.TOption:
		someDec := e.jsDecodeFromJSONExpr("_o.value", x.Elem, fmt.Sprintf("`${%s}.value`", pathExpr))
		return fmt.Sprintf("((_o) => { const _ks = _expectPlainObject(_o, %s); if (_o.tag === 'None' && _ks.length === 1) return Object.freeze({ tag: 'None' }); if (_o.tag === 'Some' && _ks.length === 2 && _HAS_OWN.call(_o, 'value')) return Object.freeze({ tag: 'Some', value: %s }); throw FariError.boundary('invalid Option', %s); })(%s)",
			pathExpr, someDec, pathExpr, rawExpr)
	case *spec.TResult:
		okDec := e.jsDecodeFromJSONExpr("_r.value", x.Ok, fmt.Sprintf("`${%s}.value`", pathExpr))
		errDec := e.jsDecodeFromJSONExpr("_r.error", x.Err, fmt.Sprintf("`${%s}.error`", pathExpr))
		return fmt.Sprintf("((_r) => { const _ks = _expectPlainObject(_r, %s); if (_r.tag === 'Ok' && _ks.length === 2 && _HAS_OWN.call(_r, 'value')) return Object.freeze({ tag: 'Ok', value: %s }); if (_r.tag === 'Err' && _ks.length === 2 && _HAS_OWN.call(_r, 'error')) return Object.freeze({ tag: 'Err', error: %s }); throw FariError.boundary('invalid Result', %s); })(%s)",
			pathExpr, okDec, errDec, pathExpr, rawExpr)
	case *spec.TNominal:
		name := x.ID.Name
		if _, ok := e.choices[name]; ok {
			return fmt.Sprintf("_decode%sObj(%s, %s)", jsPascalIdent(name), rawExpr, pathExpr)
		}
		if _, ok := e.records[name]; ok {
			return fmt.Sprintf("_decode%sObj(%s, %s)", jsPascalIdent(name), rawExpr, pathExpr)
		}
		if td, ok := e.types[name]; ok && td.Opaque && len(td.Params) == 0 {
			return e.jsDecodeFromJSONExpr(rawExpr, td.Body, pathExpr)
		}
	}
	return e.jsValidateExpr(rawExpr, t, pathExpr)
}

func joinSpace(xs []string) string {
	out := ""
	for i, s := range xs {
		if i > 0 {
			out += " "
		}
		out += s
	}
	return out
}

func joinComma(xs []string) string {
	out := ""
	for i, s := range xs {
		if i > 0 {
			out += ", "
		}
		out += s
	}
	return out
}
