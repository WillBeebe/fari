package web

// jsRuntimePrelude is the shared, zero-dependency, zero-eval, zero-innerHTML
// ES2022 runtime shared by hydrate, spa, and embed modes.
// It provides:
//   - FariWebError & strict bounded prototype-pollution-safe JSON parser
//   - compiled dirty-mask slot updater runner
//   - O(N log N) Longest Increasing Subsequence (LIS) keyed list reconciler
//     decoupled from array/slot index
//   - gesture guard for preventing re-entrant / double submissions
//   - MachineStore with X-Fari-Revision, Idempotency-Key, 409 retry, and 422 errors
//   - bounded localStorage persistence (for SPA mode)
//   - <1ms FARI_CONTRACT_SHA256 mismatch abort leaving SSR DOM intact
const jsRuntimePrelude = `'use strict';

const _HAS_OWN = Object.prototype.hasOwnProperty;
const _MAX_SAFE_INT = 9007199254740991;
const _MAX_JSON_BYTES = 524288;
const _MAX_STORAGE_BYTES = 262144;
const _TEXT_ENC = typeof TextEncoder !== 'undefined' ? new TextEncoder() : null;
const _TEXT_DEC = typeof TextDecoder !== 'undefined' ? new TextDecoder('utf-8', { fatal: true }) : null;

export class FariWebError extends Error {
  constructor(code, message, path = '') {
    super(path ? path + ': ' + message : message);
    this.name = 'FariWebError';
    this.code = code;
    this.path = path;
  }
  static boundary(message, path = '') { return new FariWebError('BOUNDARY', message, path); }
  static budget(message, path = '') { return new FariWebError('BUDGET', message, path); }
  static conflict(message, path = '') { return new FariWebError('CONFLICT', message, path); }
  static validation(message, path = '') { return new FariWebError('VALIDATION', message, path); }
  static contract(message, path = '') { return new FariWebError('CONTRACT', message, path); }
}

function _isUnsafeKey(k) {
  return k === '__proto__' || k === 'constructor' || k === 'prototype';
}

function _utf8ByteLen(s, path = '') {
  if (typeof s !== 'string') throw FariWebError.boundary('expected string', path);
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

export function parseStrictJSON(input, maxBytes = _MAX_JSON_BYTES, maxDepth = 32) {
  let src;
  if (input instanceof Uint8Array) {
    if (input.byteLength > maxBytes) throw FariWebError.budget('JSON exceeds maxBytes', 'json');
    if (!_TEXT_DEC) throw FariWebError.boundary('TextDecoder unavailable', 'json');
    try { src = _TEXT_DEC.decode(input); } catch { throw FariWebError.boundary('invalid UTF-8', 'json'); }
  } else if (typeof input === 'string') {
    if (_utf8ByteLen(input, 'json') > maxBytes) throw FariWebError.budget('JSON exceeds maxBytes', 'json');
    src = input;
  } else {
    throw FariWebError.boundary('expected JSON string or Uint8Array', 'json');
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
    if (src.charCodeAt(pos) !== 0x22) throw FariWebError.boundary('expected JSON string', 'json');
    pos++;
    let out = '';
    while (pos < len) {
      const c = src.charCodeAt(pos++);
      if (c === 0x22) return out;
      if (c < 0x20) throw FariWebError.boundary('control char in JSON string', 'json');
      if (c !== 0x5c) {
        out += String.fromCharCode(c);
        continue;
      }
      if (pos >= len) throw FariWebError.boundary('unterminated JSON escape', 'json');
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
          if (pos + 4 > len) throw FariWebError.boundary('truncated unicode escape', 'json');
          const hex = src.slice(pos, pos + 4);
          if (!/^[0-9a-fA-F]{4}$/.test(hex)) throw FariWebError.boundary('invalid unicode escape', 'json');
          const code = parseInt(hex, 16);
          pos += 4;
          if (code >= 0xd800 && code <= 0xdbff) {
            if (pos + 6 > len || src.charCodeAt(pos) !== 0x5c || src.charCodeAt(pos + 1) !== 0x75) {
              throw FariWebError.boundary('unpaired high surrogate', 'json');
            }
            const loHex = src.slice(pos + 2, pos + 6);
            if (!/^[0-9a-fA-F]{4}$/.test(loHex)) throw FariWebError.boundary('invalid low surrogate', 'json');
            const lo = parseInt(loHex, 16);
            if (lo < 0xdc00 || lo > 0xdfff) throw FariWebError.boundary('unpaired high surrogate', 'json');
            pos += 6;
            out += String.fromCharCode(code, lo);
          } else if (code >= 0xdc00 && code <= 0xdfff) {
            throw FariWebError.boundary('unpaired low surrogate', 'json');
          } else {
            out += String.fromCharCode(code);
          }
          break;
        }
        default:
          throw FariWebError.boundary('invalid JSON escape', 'json');
      }
    }
    throw FariWebError.boundary('unterminated JSON string', 'json');
  }

  function parseNumber() {
    const start = pos;
    if (src.charCodeAt(pos) === 0x2d) pos++;
    if (pos >= len) throw FariWebError.boundary('invalid JSON number', 'json');
    if (src.charCodeAt(pos) === 0x30) {
      pos++;
    } else if (src.charCodeAt(pos) >= 0x31 && src.charCodeAt(pos) <= 0x39) {
      pos++;
      while (pos < len && src.charCodeAt(pos) >= 0x30 && src.charCodeAt(pos) <= 0x39) pos++;
    } else {
      throw FariWebError.boundary('invalid JSON number', 'json');
    }
    if (pos < len && src.charCodeAt(pos) === 0x2e) {
      pos++;
      if (pos >= len || src.charCodeAt(pos) < 0x30 || src.charCodeAt(pos) > 0x39) {
        throw FariWebError.boundary('invalid JSON fraction', 'json');
      }
      while (pos < len && src.charCodeAt(pos) >= 0x30 && src.charCodeAt(pos) <= 0x39) pos++;
    }
    if (pos < len && (src.charCodeAt(pos) === 0x65 || src.charCodeAt(pos) === 0x45)) {
      pos++;
      if (pos < len && (src.charCodeAt(pos) === 0x2b || src.charCodeAt(pos) === 0x2d)) pos++;
      if (pos >= len || src.charCodeAt(pos) < 0x30 || src.charCodeAt(pos) > 0x39) {
        throw FariWebError.boundary('invalid JSON exponent', 'json');
      }
      while (pos < len && src.charCodeAt(pos) >= 0x30 && src.charCodeAt(pos) <= 0x39) pos++;
    }
    const num = Number(src.slice(start, pos));
    if (!Number.isFinite(num)) throw FariWebError.boundary('non-finite JSON number', 'json');
    return num;
  }

  function parseValue(depth) {
    if (depth > maxDepth) throw FariWebError.budget('JSON depth exceeded', 'json');
    skipWS();
    if (pos >= len) throw FariWebError.boundary('unexpected end of JSON', 'json');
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
        if (_isUnsafeKey(k)) throw FariWebError.boundary('forbidden key ' + k, 'json');
        if (seen.has(k)) throw FariWebError.boundary('duplicate key ' + k, 'json');
        seen.add(k);
        skipWS();
        if (pos >= len || src.charCodeAt(pos) !== 0x3a) throw FariWebError.boundary('expected ":"', 'json');
        pos++;
        obj[k] = parseValue(depth + 1);
        skipWS();
        if (pos >= len) throw FariWebError.boundary('unterminated object', 'json');
        const next = src.charCodeAt(pos++);
        if (next === 0x7d) return obj;
        if (next !== 0x2c) throw FariWebError.boundary('expected "," or "}"', 'json');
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
        if (pos >= len) throw FariWebError.boundary('unterminated array', 'json');
        const next = src.charCodeAt(pos++);
        if (next === 0x5d) return arr;
        if (next !== 0x2c) throw FariWebError.boundary('expected "," or "]"', 'json');
      }
    }
    if (c === 0x22) return parseString();
    if (c === 0x74 && src.slice(pos, pos + 4) === 'true') { pos += 4; return true; }
    if (c === 0x66 && src.slice(pos, pos + 5) === 'false') { pos += 5; return false; }
    if (c === 0x6e && src.slice(pos, pos + 4) === 'null') { pos += 4; return null; }
    if (c === 0x2d || (c >= 0x30 && c <= 0x39)) return parseNumber();
    throw FariWebError.boundary('unexpected JSON token', 'json');
  }

  const res = parseValue(0);
  skipWS();
  if (pos !== len) throw FariWebError.boundary('trailing JSON tokens', 'json');
  return res;
}

export function sanitizePlainObject(obj) {
  if (obj === null || typeof obj !== 'object' || Array.isArray(obj)) {
    throw FariWebError.boundary('expected object', 'input');
  }
  const out = Object.create(null);
  const keys = Object.keys(obj);
  for (let i = 0; i < keys.length; i++) {
    const k = keys[i];
    if (_isUnsafeKey(k)) throw FariWebError.boundary('forbidden key ' + k, 'input');
    out[k] = obj[k];
  }
  return out;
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

// Keyed list reconciler using LIS to minimize DOM moves.
// Node identity and per-row bindings are bound strictly to item key, never slot index.
export function reconcileKeyedList(container, items, getKey, createRow, updateRow) {
  if (!container) return { moves: 0, creates: 0, removes: 0 };
  if (!container._fariKeyed) {
    container._fariKeyed = { byKey: new Map(), order: [] };
  }
  const state = container._fariKeyed;
  const oldByKey = state.byKey;
  const oldOrder = state.order;
  const oldIndexMap = new Map();
  for (let i = 0; i < oldOrder.length; i++) {
    oldIndexMap.set(oldOrder[i], i);
  }

  const n = items.length;
  const newKeys = new Array(n);
  const newSet = new Set();
  for (let i = 0; i < n; i++) {
    const k = String(getKey(items[i], i));
    if (!k || _isUnsafeKey(k) || newSet.has(k)) {
      throw FariWebError.boundary('invalid or duplicate keyed item key: ' + k, 'each');
    }
    newSet.add(k);
    newKeys[i] = k;
  }

  let removes = 0;
  for (const [k, rec] of oldByKey.entries()) {
    if (!newSet.has(k)) {
      if (rec.node && rec.node.parentNode === container) {
        container.removeChild(rec.node);
      }
      oldByKey.delete(k);
      removes++;
    }
  }

  const seq = new Array(n);
  const nextByKey = new Map();
  const records = new Array(n);
  let creates = 0;

  for (let i = 0; i < n; i++) {
    const k = newKeys[i];
    const existing = oldByKey.get(k);
    if (existing) {
      seq[i] = oldIndexMap.has(k) ? oldIndexMap.get(k) : -1;
      updateRow(existing, items[i], k);
      records[i] = existing;
      nextByKey.set(k, existing);
    } else {
      seq[i] = -1;
      const rec = createRow(items[i], k);
      records[i] = rec;
      nextByKey.set(k, rec);
      creates++;
    }
  }

  const lis = computeLIS(seq);
  const lisSet = new Set(lis);
  let moves = 0;
  let nextSibling = null;
  for (let i = n - 1; i >= 0; i--) {
    const rec = records[i];
    const node = rec.node;
    if (seq[i] === -1 || !lisSet.has(i)) {
      if (node.parentNode !== container || node.nextSibling !== nextSibling) {
        container.insertBefore(node, nextSibling);
        if (seq[i] !== -1) moves++;
      }
    }
    nextSibling = node;
  }

  state.byKey = nextByKey;
  state.order = newKeys;
  return { moves, creates, removes };
}

export function createDirtyMask(words = 1) {
  return new Uint32Array(Math.max(1, words));
}

export function markDirtyBit(mask, bit) {
  const w = bit >>> 5;
  if (w < mask.length) mask[w] |= (1 << (bit & 31)) >>> 0;
}

export function hasDirtyBit(mask, bit) {
  const w = bit >>> 5;
  if (w >= mask.length) return false;
  return (mask[w] & ((1 << (bit & 31)) >>> 0)) !== 0;
}

export function orDirtyMask(dst, src) {
  const n = Math.min(dst.length, src.length);
  for (let i = 0; i < n; i++) dst[i] = (dst[i] | src[i]) >>> 0;
}

export class GestureGuard {
  constructor() {
    this._active = new Set();
  }
  tryEnter(key) {
    const k = String(key || 'default');
    if (this._active.has(k)) return false;
    this._active.add(k);
    return true;
  }
  leave(key) {
    this._active.delete(String(key || 'default'));
  }
  isBusy(key) {
    return this._active.has(String(key || 'default'));
  }
}

export function nextIdempotencyKey(seq) {
  return 'fari-' + Date.now().toString(36) + '-' + String(seq);
}

export class MachineStore {
  constructor(initialState, opts = {}) {
    this._state = initialState;
    this._revision = typeof opts.revision === 'number' && opts.revision > 0 ? opts.revision : 1;
    this._lastError = null;
    this._fieldErrors = Object.create(null);
    this._listeners = new Set();
    this._guard = new GestureGuard();
    this._seq = 0;
    this._transport = typeof opts.transport === 'function' ? opts.transport : null;
    this._storage = opts.storage || null;
    this._storageKey = opts.storageKey || '';
  }

  getSnapshot() {
    return this._state;
  }
  get revision() {
    return this._revision;
  }
  get lastError() {
    return this._lastError;
  }
  get fieldErrors() {
    return this._fieldErrors;
  }

  subscribe(listener) {
    if (typeof listener !== 'function') throw FariWebError.boundary('listener must be a function');
    this._listeners.add(listener);
    return () => { this._listeners.delete(listener); };
  }

  _notify(prev) {
    for (const fn of Array.from(this._listeners)) {
      fn(this._state, prev, this);
    }
  }

  _persist() {
    if (!this._storage || !this._storageKey) return;
    try {
      const encoded = JSON.stringify({ revision: this._revision, state: this._state });
      if (_utf8ByteLen(encoded) <= _MAX_STORAGE_BYTES) {
        this._storage.setItem(this._storageKey, encoded);
      }
    } catch {
      // Ignore storage quota / private mode failures cleanly.
    }
  }

  replaceState(nextState, nextRevision) {
    const prev = this._state;
    this._state = nextState;
    if (typeof nextRevision === 'number' && nextRevision > 0) {
      this._revision = nextRevision;
    } else {
      this._revision += 1;
    }
    this._lastError = null;
    this._fieldErrors = Object.create(null);
    this._persist();
    this._notify(prev);
    return this._state;
  }

  async submitAction(actionPath, params, opts = {}) {
    const guardKey = opts.guardKey || actionPath;
    if (!this._guard.tryEnter(guardKey)) {
      return { ok: false, status: 429, skipped: true, reason: 'gesture_guard' };
    }
    const maxRetries = typeof opts.maxRetries === 'number' && opts.maxRetries >= 0 ? Math.min(opts.maxRetries, 3) : 1;
    this._seq += 1;
    const idemKey = opts.idempotencyKey || nextIdempotencyKey(this._seq);
    const cleanParams = sanitizePlainObject(params || Object.create(null));

    try {
      for (let attempt = 0; attempt <= maxRetries; attempt++) {
        if (!this._transport) {
          throw FariWebError.boundary('no action transport configured');
        }
        const res = await this._transport(actionPath, cleanParams, {
          revision: this._revision,
          idempotencyKey: idemKey,
          attempt,
          signal: opts.signal,
        });
        if (res.status === 409) {
          if (typeof res.revision === 'number' && res.revision > this._revision) {
            this._revision = res.revision;
          }
          this._lastError = res.message || 'conflict (409)';
          if (attempt < maxRetries && opts.retryOn409) {
            continue;
          }
          this._notify(this._state);
          return { ok: false, status: 409, error: this._lastError, revision: this._revision };
        }
        if (res.status === 422) {
          this._lastError = res.message || 'validation failed (422)';
          this._fieldErrors = res.errors ? sanitizePlainObject(res.errors) : Object.create(null);
          this._notify(this._state);
          return { ok: false, status: 422, error: this._lastError, errors: this._fieldErrors };
        }
        if (!res.ok) {
          this._lastError = res.message || ('action failed (' + res.status + ')');
          this._notify(this._state);
          return { ok: false, status: res.status || 500, error: this._lastError };
        }
        if (res.state) {
          this.replaceState(res.state, res.revision);
        }
        return { ok: true, status: res.status || 200, redirect: res.redirect || '', revision: this._revision };
      }
      return { ok: false, status: 409, error: this._lastError, revision: this._revision };
    } finally {
      this._guard.leave(guardKey);
    }
  }
}

export function loadBoundedStorage(storage, key, fallbackState) {
  if (!storage || !key) return { revision: 1, state: fallbackState };
  try {
    const raw = storage.getItem(key);
    if (!raw || _utf8ByteLen(raw) > _MAX_STORAGE_BYTES) {
      return { revision: 1, state: fallbackState };
    }
    const parsed = parseStrictJSON(raw, _MAX_STORAGE_BYTES);
    if (!parsed || typeof parsed !== 'object' || !parsed.state) {
      return { revision: 1, state: fallbackState };
    }
    const rev = typeof parsed.revision === 'number' && parsed.revision > 0 ? parsed.revision : 1;
    return { revision: rev, state: parsed.state };
  } catch {
    return { revision: 1, state: fallbackState };
  }
}

export function checkHydrationContract(expectedContract) {
  const t0 = typeof performance !== 'undefined' && typeof performance.now === 'function' ? performance.now() : Date.now();
  if (typeof document === 'undefined') {
    const t1 = typeof performance !== 'undefined' && typeof performance.now === 'function' ? performance.now() : Date.now();
    return { ok: false, reason: 'no_document', elapsedMs: t1 - t0 };
  }
  const el = document.getElementById('__fari_state');
  if (!el) {
    const t1 = typeof performance !== 'undefined' && typeof performance.now === 'function' ? performance.now() : Date.now();
    return { ok: false, reason: 'missing_state', elapsedMs: t1 - t0 };
  }
  let payload;
  try {
    payload = parseStrictJSON(el.textContent || '');
  } catch {
    const t1 = typeof performance !== 'undefined' && typeof performance.now === 'function' ? performance.now() : Date.now();
    return { ok: false, reason: 'invalid_state_json', elapsedMs: t1 - t0 };
  }
  if (!payload || payload.contract !== expectedContract) {
    const t1 = typeof performance !== 'undefined' && typeof performance.now === 'function' ? performance.now() : Date.now();
    return { ok: false, reason: 'contract_mismatch', elapsedMs: t1 - t0 };
  }
  const t1 = typeof performance !== 'undefined' && typeof performance.now === 'function' ? performance.now() : Date.now();
  return { ok: true, payload, elapsedMs: t1 - t0 };
}
`
