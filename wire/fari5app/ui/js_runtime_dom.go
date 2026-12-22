package ui

// jsRuntimeDOMPrelude contains the zero-innerHTML, namespace-aware DOM builder
// and LIS keyed reconciler appended after jsRuntimePrelude for opt-in
// interactive P5 Web UIs.
const jsRuntimeDOMPrelude = `// Safe DOM builder & LIS keyed reconciler (textContent/setAttribute only, zero raw HTML injection).
function _domNodeTag(el) {
  if (!el) return '';
  if (el.nodeType === 3 || String(el.nodeName || '').toLowerCase() === '#text') return '#TEXT';
  return String(el.tagName || el.nodeName || '').toUpperCase();
}

function _domNodeKindCompatible(el, vn) {
  if (!el || !vn) return false;
  if (vn.kind === 'virtual_list') return !!el._fariVirtual;
  if (el._fariVirtual) return false;
  if (vn.kind === 'table') return !!el._fariTBody;
  if (el._fariTBody) return false;
  return true;
}

function _applyCommonDOMAttrs(el, vn) {
  if (vn.key) {
    el.setAttribute('data-fari-key', vn.key);
    el._fariHasKey = true;
  } else if (el._fariHasKey) {
    el.removeAttribute('data-fari-key');
    el._fariHasKey = false;
  }
  if (vn.classes && vn.classes.length > 0) {
    el.setAttribute('class', vn.classes.join(' '));
    el._fariHasClass = true;
  } else if (el._fariHasClass) {
    el.removeAttribute('class');
    el._fariHasClass = false;
  }
  const prevAttrs = el._fariAttrs || [];
  const nextAttrs = vn.attrs ? Object.keys(vn.attrs).sort() : [];
  for (let i = 0; i < prevAttrs.length; i++) {
    const k = prevAttrs[i];
    if (!vn.attrs || !Object.prototype.hasOwnProperty.call(vn.attrs, k)) {
      el.removeAttribute(k);
    }
  }
  for (let i = 0; i < nextAttrs.length; i++) {
    const k = nextAttrs[i];
    _validateAttr(k, vn.attrs[k]);
    el.setAttribute(k, vn.attrs[k]);
  }
  el._fariAttrs = nextAttrs;

  const prevAria = el._fariAria || [];
  const nextAria = vn.aria_attrs ? Object.keys(vn.aria_attrs).sort() : [];
  for (let i = 0; i < prevAria.length; i++) {
    const k = prevAria[i];
    if (!vn.aria_attrs || !Object.prototype.hasOwnProperty.call(vn.aria_attrs, k)) {
      el.removeAttribute(k);
    }
  }
  for (let i = 0; i < nextAria.length; i++) {
    const k = nextAria[i];
    el.setAttribute(k, vn.aria_attrs[k]);
  }
  el._fariAria = nextAria;

  const prevEvents = el._fariEvents || [];
  const nextEvents = vn.events ? Object.keys(vn.events).sort() : [];
  for (let i = 0; i < prevEvents.length; i++) {
    const k = prevEvents[i];
    if (!vn.events || !Object.prototype.hasOwnProperty.call(vn.events, k)) {
      el.removeAttribute('data-fari-on-' + k);
    }
  }
  for (let i = 0; i < nextEvents.length; i++) {
    const k = nextEvents[i];
    el.setAttribute('data-fari-on-' + k, vn.events[k]);
  }
  el._fariEvents = nextEvents;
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
    el._fariTableCaption = vn.table.caption || '';
    el._fariTableCols = JSON.stringify(vn.table.columns || []);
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
    el.setAttribute('data-total-height-px', String(w.total_height_px));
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
      while (tds.length > row.cells.length) {
        tr.removeChild(tds[tds.length - 1]);
        metrics.totalRemoves++;
      }
      for (let c = 0; c < row.cells.length; c++) {
        if (c < tds.length && tds[c]) {
          tds[c].setAttribute('data-col', row.cells[c].col_key);
          tds[c].textContent = row.cells[c].text;
        } else {
          const td = doc.createElement('td');
          td.setAttribute('data-col', row.cells[c].col_key);
          td.textContent = row.cells[c].text;
          tr.appendChild(td);
          metrics.totalCreates++;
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
    const tagCompatible = el && _domNodeTag(el) === wantTag;
    const nsCompatible = el && (vn.kind === 'text' || !wantNS || !el.namespaceURI || el.namespaceURI === wantNS);
    const kindCompatible = _domNodeKindCompatible(el, vn);
    if (tagCompatible && nsCompatible && kindCompatible) {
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
    if (_domNodeTag(domNode) !== '#TEXT') {
      const fresh = doc.createTextNode(vn.text || '');
      if (domNode.parentNode) {
        domNode.parentNode.insertBefore(fresh, domNode);
        domNode.parentNode.removeChild(domNode);
      }
      metrics.totalCreates++;
      metrics.totalRemoves++;
      return fresh;
    }
    if (domNode.textContent !== (vn.text || '')) domNode.textContent = vn.text || '';
    return domNode;
  }
  if (vn.kind === 'table' && vn.table && domNode._fariTBody) {
    const colsKey = JSON.stringify(vn.table.columns || []);
    if (domNode._fariTableCaption !== (vn.table.caption || '') || domNode._fariTableCols !== colsKey) {
      const fresh = _buildDOMNode(doc, vn, metrics, ns);
      if (domNode.parentNode) {
        domNode.parentNode.insertBefore(fresh, domNode);
        domNode.parentNode.removeChild(domNode);
      }
      return fresh;
    }
    _applyCommonDOMAttrs(domNode, vn);
    _reconcileTableRows(doc, domNode._fariTBody, vn.table.rows, metrics, activeFocusKey);
    return domNode;
  }
  if (vn.kind === 'virtual_list' && vn.virtual_list && domNode._fariVirtual) {
    _applyCommonDOMAttrs(domNode, vn);
    const w = vn.virtual_list.window;
    domNode.setAttribute('aria-rowcount', String(w.total_items));
    domNode.setAttribute('data-start-index', String(w.start_index));
    domNode.setAttribute('data-end-index', String(w.end_index));
    domNode.setAttribute('data-total-height-px', String(w.total_height_px));
    domNode._fariVirtual.top.setAttribute('data-height-px', String(w.top_spacer_px));
    domNode._fariVirtual.bot.setAttribute('data-height-px', String(w.bottom_spacer_px));
    _reconcileKeyedDOMChildren(doc, domNode._fariVirtual.itemsBox, vn.virtual_list.items || [], metrics, activeFocusKey, null);
    return domNode;
  }
  const childNS = (vn.kind === 'svg' || (vn.tag || '').toLowerCase() === 'svg' || ns === _SVG_NS || domNode.namespaceURI === _SVG_NS) ? _SVG_NS : ns;
  if (!_domNodeKindCompatible(domNode, vn)) {
    const fresh = _buildDOMNode(doc, vn, metrics, childNS);
    if (domNode.parentNode) {
      domNode.parentNode.insertBefore(fresh, domNode);
      domNode.parentNode.removeChild(domNode);
    }
    metrics.totalRemoves++;
    return fresh;
  }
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
      const curTag = domNode.childNodes && i < domNode.childNodes.length ? _domNodeTag(domNode.childNodes[i]) : '';
      const wantChildNS = (children[i].kind === 'svg' || wantTag === 'SVG') ? _SVG_NS : childNS;
      const nsMatch = children[i].kind === 'text' || !wantChildNS || !domNode.childNodes[i] || !domNode.childNodes[i].namespaceURI || domNode.childNodes[i].namespaceURI === wantChildNS;
      const kindMatch = domNode.childNodes && i < domNode.childNodes.length && _domNodeKindCompatible(domNode.childNodes[i], children[i]);
      if (domNode.childNodes && i < domNode.childNodes.length && curTag === wantTag && nsMatch && kindMatch) {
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
