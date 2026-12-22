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
  const sa = String(a);
  const sb = String(b);
  return sa < sb ? -1 : (sa > sb ? 1 : 0);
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
        this._lastCommittedSeq = ev.seq;
        this._committedCount++;
        committed.push(ev);
        while (!this._cancelled) {
          const nextSeq = this._lastCommittedSeq + 1;
          if (!this._reorder.has(nextSeq)) break;
          const bufEv = this._reorder.get(nextSeq);
          this._reorder.delete(nextSeq);
          if (bufEv.epoch > 0 && bufEv.epoch < this._epoch) {
            this._staleEpochIgnored++;
            continue;
          }
          if (commitFn) commitFn(bufEv);
          this._lastCommittedSeq = bufEv.seq;
          this._committedCount++;
          committed.push(bufEv);
        }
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

// Safe DOM builder & LIS keyed reconciler (textContent/setAttribute only, zero raw HTML injection).
function _applyCommonDOMAttrs(el, vn) {
  if (vn.key) el.setAttribute('data-fari-key', vn.key);
  if (vn.classes && vn.classes.length > 0) {
    el.setAttribute('class', vn.classes.join(' '));
    el._fariHasClass = true;
  } else if (el._fariHasClass) {
    el.removeAttribute('class');
    el._fariHasClass = false;
  }
  if (vn.attrs) {
    for (const k of Object.keys(vn.attrs).sort()) {
      _validateAttr(k, vn.attrs[k]);
      el.setAttribute(k, vn.attrs[k]);
    }
  }
  if (vn.aria_attrs) {
    for (const k of Object.keys(vn.aria_attrs).sort()) {
      el.setAttribute(k, vn.aria_attrs[k]);
    }
  }
  if (vn.events) {
    for (const k of Object.keys(vn.events).sort()) {
      el.setAttribute('data-fari-on-' + k, vn.events[k]);
    }
  }
}

function _createElement(doc, tag, ns) {
  if (ns && typeof doc.createElementNS === 'function') {
    return doc.createElementNS(ns, tag);
  }
  return doc.createElement(tag);
}

function _buildDOMNode(doc, vn, metrics, ns = null) {
  if (!vn) return doc.createTextNode('');
  if (vn.kind === 'text') {
    const tn = doc.createTextNode(vn.text || '');
    return tn;
  }
  const tag = vn.tag || (vn.kind === 'svg' ? 'svg' : 'div');
  const elemNS = (vn.kind === 'svg' || tag.toLowerCase() === 'svg' || ns === _SVG_NS) ? _SVG_NS : ns;
  const el = _createElement(doc, tag, elemNS);
  metrics.totalCreates++;
  _applyCommonDOMAttrs(el, vn);

  if (vn.kind === 'table' && vn.table) {
    if (vn.table.caption) {
      const cap = doc.createElement('caption');
      cap.textContent = vn.table.caption;
      el.appendChild(cap);
    }
    const thead = doc.createElement('thead');
    const htr = doc.createElement('tr');
    for (const col of vn.table.columns) {
      const th = doc.createElement('th');
      th.setAttribute('scope', col.scope || 'col');
      th.textContent = col.header;
      htr.appendChild(th);
    }
    thead.appendChild(htr);
    el.appendChild(thead);
    const tbody = doc.createElement('tbody');
    _reconcileTableRows(doc, tbody, vn.table.rows, metrics, null);
    el.appendChild(tbody);
    el._fariTBody = tbody;
    return el;
  }

  if (vn.kind === 'dialog' && vn.dialog) {
    const titleID = vn.dialog.id + '-title';
    el.setAttribute('id', vn.dialog.id);
    el.setAttribute('role', 'dialog');
    el.setAttribute('aria-labelledby', titleID);
    el.setAttribute('aria-modal', vn.dialog.modal ? 'true' : 'false');
    if (vn.dialog.focus_trap) el.setAttribute('data-focus-trap', 'true');
    if (vn.dialog.open) el.setAttribute('open', '');
    const h2 = doc.createElement('h2');
    h2.setAttribute('id', titleID);
    h2.textContent = vn.dialog.title;
    el.appendChild(h2);
    for (const ch of (vn.children || [])) {
      el.appendChild(_buildDOMNode(doc, ch, metrics, elemNS));
    }
    if (vn.dialog.on_close_event) {
      const btn = doc.createElement('button');
      btn.setAttribute('type', 'button');
      btn.setAttribute('data-fari-action', vn.dialog.on_close_event);
      btn.textContent = 'Close';
      el.appendChild(btn);
    }
    return el;
  }

  if (vn.kind === 'form' && vn.form) {
    el.setAttribute('data-fari-submit', vn.form.on_submit_event || '');
    el.setAttribute('novalidate', '');
    for (const f of vn.form.fields) {
      const wrap = doc.createElement('div');
      wrap.setAttribute('class', 'form-field');
      const lbl = doc.createElement('label');
      lbl.setAttribute('for', f.id);
      lbl.textContent = f.label;
      wrap.appendChild(lbl);
      const inputTag = f.input_type === 'textarea' ? 'textarea' : (f.input_type === 'select' ? 'select' : 'input');
      const ctrl = doc.createElement(inputTag);
      ctrl.setAttribute('id', f.id);
      ctrl.setAttribute('name', f.name);
      if (inputTag === 'input') {
        ctrl.setAttribute('type', f.input_type || 'text');
        ctrl.setAttribute('value', f.value || '');
      } else if (inputTag === 'textarea') {
        ctrl.textContent = f.value || '';
      } else {
        const opt = doc.createElement('option');
        opt.setAttribute('value', f.value || '');
        opt.textContent = f.value || '';
        ctrl.appendChild(opt);
      }
      if (f.required) {
        ctrl.setAttribute('required', '');
        ctrl.setAttribute('aria-required', 'true');
      }
      if (f.error) {
        ctrl.setAttribute('aria-invalid', 'true');
        ctrl.setAttribute('aria-describedby', f.id + '-err');
        const sp = doc.createElement('span');
        sp.setAttribute('id', f.id + '-err');
        sp.setAttribute('role', 'alert');
        sp.textContent = f.error;
        wrap.appendChild(ctrl);
        wrap.appendChild(sp);
      } else {
        wrap.appendChild(ctrl);
      }
      el.appendChild(wrap);
    }
    const sub = doc.createElement('button');
    sub.setAttribute('type', 'submit');
    sub.textContent = vn.form.submit_label || 'Submit';
    el.appendChild(sub);
    return el;
  }

  if (vn.kind === 'virtual_list' && vn.virtual_list) {
    const w = vn.virtual_list.window;
    el.setAttribute('role', 'list');
    el.setAttribute('aria-rowcount', String(w.total_items));
    el.setAttribute('data-fari-virtual', 'true');
    el.setAttribute('data-start-index', String(w.start_index));
    el.setAttribute('data-end-index', String(w.end_index));
    const top = doc.createElement('div');
    top.setAttribute('data-fari-spacer', 'top');
    top.setAttribute('data-height-px', String(w.top_spacer_px));
    el.appendChild(top);
    const itemsBox = doc.createElement('div');
    itemsBox.setAttribute('data-fari-virtual-items', 'true');
    _reconcileKeyedDOMChildren(doc, itemsBox, vn.virtual_list.items || [], metrics, null, null);
    el.appendChild(itemsBox);
    const bot = doc.createElement('div');
    bot.setAttribute('data-fari-spacer', 'bottom');
    bot.setAttribute('data-height-px', String(w.bottom_spacer_px));
    el.appendChild(bot);
    el._fariVirtual = { top, itemsBox, bot };
    return el;
  }

  if (vn.kind === 'svg' && vn.svg) {
    el.setAttribute('width', String(vn.svg.width));
    el.setAttribute('height', String(vn.svg.height));
    el.setAttribute('viewBox', vn.svg.view_box || '');
    el.setAttribute('role', 'img');
    if (vn.svg.graph) {
      const ge = _createElement(doc, 'g', _SVG_NS);
      ge.setAttribute('class', 'graph-edges');
      for (const e of vn.svg.graph.edges) {
        const p = _createElement(doc, 'path', _SVG_NS);
        p.setAttribute('data-fari-edge', e.from + '->' + e.to);
        p.setAttribute('d', e.path_d);
        p.setAttribute('fill', 'none');
        p.setAttribute('stroke', '#64748b');
        ge.appendChild(p);
      }
      el.appendChild(ge);
      const gn = _createElement(doc, 'g', _SVG_NS);
      gn.setAttribute('class', 'graph-nodes');
      for (const n of vn.svg.graph.nodes) {
        const [fill, stroke] = _graphStatusColors(n.status, !!n.provisional);
        const g = _createElement(doc, 'g', _SVG_NS);
        g.setAttribute('class', 'graph-node');
        g.setAttribute('data-fari-key', n.id);
        g.setAttribute('data-status', n.status);
        g.setAttribute('data-provisional', n.provisional ? 'true' : 'false');
        const r = _createElement(doc, 'rect', _SVG_NS);
        r.setAttribute('x', String(n.x));
        r.setAttribute('y', String(n.y));
        r.setAttribute('width', String(n.width));
        r.setAttribute('height', String(n.height));
        r.setAttribute('rx', '8');
        r.setAttribute('fill', fill);
        r.setAttribute('stroke', stroke);
        const t = _createElement(doc, 'text', _SVG_NS);
        t.setAttribute('x', String(n.x + 12));
        t.setAttribute('y', String(n.y + 30));
        t.setAttribute('fill', '#f8fafc');
        t.textContent = n.label;
        g.appendChild(r);
        g.appendChild(t);
        gn.appendChild(g);
      }
      el.appendChild(gn);
    }
    for (const ch of (vn.children || [])) {
      el.appendChild(_buildDOMNode(doc, ch, metrics, _SVG_NS));
    }
    return el;
  }

  if (vn.kind === 'canvas' && vn.canvas) {
    el.setAttribute('width', String(vn.canvas.width));
    el.setAttribute('height', String(vn.canvas.height));
    el.setAttribute('role', 'img');
    el.setAttribute('data-fari-canvas-ops', JSON.stringify(vn.canvas.ops || []));
    return el;
  }

  const children = vn.children || [];
  if (children.length > 0 && children.every(c => c && c.key)) {
    _reconcileKeyedDOMChildren(doc, el, children, metrics, null, elemNS);
  } else {
    for (const ch of children) {
      el.appendChild(_buildDOMNode(doc, ch, metrics, elemNS));
    }
  }
  return el;
}

function _reconcileTableRows(doc, tbody, rows, metrics, activeFocusKey) {
  if (!tbody._fariKeyed) tbody._fariKeyed = { byKey: new Map(), order: [] };
  const state = tbody._fariKeyed;
  const oldByKey = state.byKey;
  const oldIndex = new Map();
  for (let i = 0; i < state.order.length; i++) oldIndex.set(state.order[i], i);

  const n = rows.length;
  const newKeys = new Array(n);
  const newSet = new Set();
  for (let i = 0; i < n; i++) {
    const k = rows[i].key;
    if (!k || _isUnsafeKey(k) || newSet.has(k)) throw FariUIError.boundary('invalid or duplicate table key ' + k, 'table');
    newSet.add(k);
    newKeys[i] = k;
  }
  for (const [k, tr] of oldByKey.entries()) {
    if (!newSet.has(k)) {
      if (tr.parentNode === tbody) tbody.removeChild(tr);
      oldByKey.delete(k);
      metrics.totalRemoves++;
    }
  }

  const seq = new Array(n);
  const nextByKey = new Map();
  const nodes = new Array(n);
  for (let i = 0; i < n; i++) {
    const row = rows[i];
    const k = newKeys[i];
    let tr = oldByKey.get(k);
    if (tr) {
      seq[i] = (tr.parentNode === tbody && oldIndex.has(k)) ? oldIndex.get(k) : -1;
      metrics.reusedNodes++;
      const tds = tr.childNodes || [];
      for (let c = 0; c < row.cells.length; c++) {
        if (tds[c]) {
          tds[c].textContent = row.cells[c].text;
        }
      }
      if (activeFocusKey && k === activeFocusKey) metrics.preservedFocusCount++;
    } else {
      seq[i] = -1;
      tr = doc.createElement('tr');
      tr.setAttribute('data-fari-key', k);
      tr.setAttribute('tabindex', '0');
      metrics.totalCreates++;
      for (const cell of row.cells) {
        const td = doc.createElement('td');
        td.setAttribute('data-col', cell.col_key);
        td.textContent = cell.text;
        tr.appendChild(td);
      }
    }
    nodes[i] = tr;
    nextByKey.set(k, tr);
  }

  const lisSet = new Set(computeLIS(seq));
  let nextSibling = null;
  for (let i = n - 1; i >= 0; i--) {
    const tr = nodes[i];
    const isDetached = tr.parentNode !== tbody;
    if (seq[i] === -1 || isDetached || !lisSet.has(i)) {
      if (isDetached || tr.nextSibling !== nextSibling) {
        tbody.insertBefore(tr, nextSibling);
        if (seq[i] !== -1 && !isDetached) {
          metrics.totalMoves++;
        }
        if (activeFocusKey && newKeys[i] === activeFocusKey && typeof tr.focus === 'function') {
          tr.focus();
        }
      }
    }
    nextSibling = tr;
  }
  state.byKey = nextByKey;
  state.order = newKeys;
}

function _reconcileKeyedDOMChildren(doc, container, items, metrics, activeFocusKey, ns = null) {
  if (!container._fariKeyed) {
    // Switching from positional mode (or uncached DOM): clear untracked leftover children.
    while (container.childNodes && container.childNodes.length > 0) {
      container.removeChild(container.childNodes[container.childNodes.length - 1]);
      metrics.totalRemoves++;
    }
    container._fariKeyed = { byKey: new Map(), order: [] };
  }
  const state = container._fariKeyed;
  const oldByKey = state.byKey;
  const oldIndex = new Map();
  for (let i = 0; i < state.order.length; i++) oldIndex.set(state.order[i], i);

  const n = items.length;
  const newKeys = new Array(n);
  const newSet = new Set();
  for (let i = 0; i < n; i++) {
    const k = items[i].key;
    if (!k || _isUnsafeKey(k) || newSet.has(k)) throw FariUIError.boundary('invalid or duplicate keyed item ' + k, 'each');
    newSet.add(k);
    newKeys[i] = k;
  }
  for (const [k, el] of oldByKey.entries()) {
    if (!newSet.has(k)) {
      if (el.parentNode === container) container.removeChild(el);
      oldByKey.delete(k);
      metrics.totalRemoves++;
    }
  }

  const seq = new Array(n);
  const nextByKey = new Map();
  const els = new Array(n);
  for (let i = 0; i < n; i++) {
    const vn = items[i];
    const k = newKeys[i];
    let el = oldByKey.get(k);
    const wantTag = (vn.tag || (vn.kind === 'text' ? '#text' : (vn.kind === 'svg' ? 'svg' : 'div'))).toUpperCase();
    const wantNS = (vn.kind === 'svg' || wantTag === 'SVG' || ns === _SVG_NS) ? _SVG_NS : ns;
    const tagCompatible = el && String(el.tagName || '').toUpperCase() === wantTag;
    const nsCompatible = el && (vn.kind === 'text' || !wantNS || !el.namespaceURI || el.namespaceURI === wantNS);
    if (tagCompatible && nsCompatible) {
      const wasAttached = el.parentNode === container;
      seq[i] = (wasAttached && oldIndex.has(k)) ? oldIndex.get(k) : -1;
      metrics.reusedNodes++;
      const patched = _patchDOMNode(doc, el, vn, metrics, activeFocusKey, ns);
      if (patched !== el) {
        if (el.parentNode === container) container.removeChild(el);
        el = patched;
        seq[i] = -1;
      }
      if (activeFocusKey && k === activeFocusKey) metrics.preservedFocusCount++;
    } else {
      if (el && el.parentNode === container) {
        container.removeChild(el);
        metrics.totalRemoves++;
      }
      seq[i] = -1;
      el = _buildDOMNode(doc, vn, metrics, ns);
    }
    els[i] = el;
    nextByKey.set(k, el);
  }

  const lisSet = new Set(computeLIS(seq));
  let nextSibling = null;
  for (let i = n - 1; i >= 0; i--) {
    const el = els[i];
    const isDetached = el.parentNode !== container;
    if (seq[i] === -1 || isDetached || !lisSet.has(i)) {
      if (isDetached || el.nextSibling !== nextSibling) {
        container.insertBefore(el, nextSibling);
        if (seq[i] !== -1 && !isDetached) {
          metrics.totalMoves++;
        }
        if (activeFocusKey && newKeys[i] === activeFocusKey && typeof el.focus === 'function') {
          el.focus();
        }
      }
    }
    nextSibling = el;
  }
  state.byKey = nextByKey;
  state.order = newKeys;
}

function _patchDOMNode(doc, domNode, vn, metrics, activeFocusKey, ns = null) {
  if (!domNode || !vn) return domNode;
  if (vn.kind === 'text') {
    if (domNode.textContent !== (vn.text || '')) domNode.textContent = vn.text || '';
    return domNode;
  }
  if (vn.kind === 'table' && vn.table && domNode._fariTBody) {
    _reconcileTableRows(doc, domNode._fariTBody, vn.table.rows, metrics, activeFocusKey);
    return domNode;
  }
  if (vn.kind === 'virtual_list' && vn.virtual_list && domNode._fariVirtual) {
    const w = vn.virtual_list.window;
    domNode.setAttribute('aria-rowcount', String(w.total_items));
    domNode.setAttribute('data-start-index', String(w.start_index));
    domNode.setAttribute('data-end-index', String(w.end_index));
    domNode._fariVirtual.top.setAttribute('data-height-px', String(w.top_spacer_px));
    domNode._fariVirtual.bot.setAttribute('data-height-px', String(w.bottom_spacer_px));
    _reconcileKeyedDOMChildren(doc, domNode._fariVirtual.itemsBox, vn.virtual_list.items || [], metrics, activeFocusKey, null);
    return domNode;
  }
  const childNS = (vn.kind === 'svg' || (vn.tag || '').toLowerCase() === 'svg' || ns === _SVG_NS || domNode.namespaceURI === _SVG_NS) ? _SVG_NS : ns;
  if (vn.kind === 'dialog' || vn.kind === 'form' || vn.kind === 'svg' || vn.kind === 'canvas') {
    const fresh = _buildDOMNode(doc, vn, metrics, childNS);
    if (domNode.parentNode) {
      domNode.parentNode.insertBefore(fresh, domNode);
      domNode.parentNode.removeChild(domNode);
    }
    return fresh;
  }
  _applyCommonDOMAttrs(domNode, vn);
  const children = vn.children || [];
  const allKeyed = children.length > 0 && children.every(c => c && c.key);
  if (allKeyed || (children.length === 0 && domNode._fariKeyed)) {
    _reconcileKeyedDOMChildren(doc, domNode, children, metrics, activeFocusKey, childNS);
  } else {
    if (domNode._fariKeyed) {
      domNode._fariKeyed = null;
    }
    while (domNode.childNodes && domNode.childNodes.length > children.length) {
      domNode.removeChild(domNode.childNodes[domNode.childNodes.length - 1]);
      metrics.totalRemoves++;
    }
    for (let i = 0; i < children.length; i++) {
      const wantTag = (children[i].tag || (children[i].kind === 'text' ? '#text' : (children[i].kind === 'svg' ? 'svg' : 'div'))).toUpperCase();
      const curTag = domNode.childNodes && i < domNode.childNodes.length ? String(domNode.childNodes[i].tagName || '').toUpperCase() : '';
      const wantChildNS = (children[i].kind === 'svg' || wantTag === 'SVG') ? _SVG_NS : childNS;
      const nsMatch = children[i].kind === 'text' || !wantChildNS || !domNode.childNodes[i] || !domNode.childNodes[i].namespaceURI || domNode.childNodes[i].namespaceURI === wantChildNS;
      if (domNode.childNodes && i < domNode.childNodes.length && curTag === wantTag && nsMatch) {
        _patchDOMNode(doc, domNode.childNodes[i], children[i], metrics, activeFocusKey, wantChildNS);
      } else {
        const fresh = _buildDOMNode(doc, children[i], metrics, wantChildNS);
        if (domNode.childNodes && i < domNode.childNodes.length) {
          const old = domNode.childNodes[i];
          domNode.insertBefore(fresh, old);
          domNode.removeChild(old);
        } else {
          domNode.appendChild(fresh);
        }
      }
    }
  }
  return domNode;
}

function _countDOMNodes(node) {
  if (!node) return 0;
  let c = 1;
  const kids = node.childNodes || [];
  for (let i = 0; i < kids.length; i++) c += _countDOMNodes(kids[i]);
  return c;
}
`
