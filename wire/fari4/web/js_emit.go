package web

import (
	"bytes"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

type slotDepTracker struct {
	nextBit  int
	slotMask map[string]uint64 // dependency key -> bitmask (up to 64 bits; fallback words if >64)
	slots    []reactiveSlot
}

type reactiveSlot struct {
	bit       int
	hk        string
	kind      string // "text", "flag", "pressed", "current", "when", "each", "aria_invalid"
	pgIdx     int
	nd        *node
	fl        *flagMod
	deps      []string
	loopVar   string
	loopStore *storeDecl
}

func newSlotTracker() *slotDepTracker {
	return &slotDepTracker{slotMask: map[string]uint64{}}
}

func (t *slotDepTracker) addSlot(hk, kind string, pgIdx int, nd *node, fl *flagMod, deps []string) int {
	bit := t.nextBit
	t.nextBit++
	t.slots = append(t.slots, reactiveSlot{
		bit:   bit,
		hk:    hk,
		kind:  kind,
		pgIdx: pgIdx,
		nd:    nd,
		fl:    fl,
		deps:  deps,
	})
	if bit < 64 {
		for _, d := range deps {
			t.slotMask[d] |= (uint64(1) << bit)
		}
	}
	return bit
}

func collectCondDeps(c *condExpr, pg *pageDecl, out map[string]bool) {
	if c == nil {
		return
	}
	if c.kind == "atom" {
		collectValDeps(c.atom, pg, out)
		return
	}
	collectValDeps(c.lhs, pg, out)
	collectValDeps(c.rhs, pg, out)
}

func collectValDeps(v *valExpr, pg *pageDecl, out map[string]bool) {
	if v == nil {
		return
	}
	switch v.kind {
	case "state":
		out["state_"+v.name] = true
	case "query":
		out["query_"+pg.path+"_"+v.name] = true
	case "route":
		out["route_"+pg.path+"_"+v.name] = true
	case "count":
		out["store_"+v.store.name] = true
	case "loop_field", "loop_id":
		// Loop-scoped dependency handled by parent each store.
	}
}

func collectTemplateDeps(tmpl string, pg *pageDecl, out map[string]bool) {
	for _, m := range interpRe.FindAllStringSubmatch(tmpl, -1) {
		toks, err := tokenizeLine(m[1])
		if err != nil || len(toks) == 0 {
			continue
		}
		if toks[0].text == "count" && len(toks) >= 2 {
			out["store_"+toks[1].text] = true
			continue
		}
		t := toks[0]
		if t.quoted || strings.Contains(t.text, ".") {
			continue
		}
		if pg != nil && pg.queryMap[t.text] != nil {
			out["query_"+pg.path+"_"+t.text] = true
		} else if pg != nil && pg.routeParamMap[t.text] != nil {
			out["route_"+pg.path+"_"+t.text] = true
		} else {
			out["state_"+t.text] = true
		}
	}
}

func sortedKeys(m map[string]bool) []string {
	ks := make([]string, 0, len(m))
	for k := range m {
		ks = append(ks, k)
	}
	slices.Sort(ks)
	return ks
}

func assignHydrationAnchors(a *app) *slotDepTracker {
	tr := newSlotTracker()
	hkSeq := 0
	nextHK := func(prefix string) string {
		id := fmt.Sprintf("%s%d", prefix, hkSeq)
		hkSeq++
		return id
	}
	var walk func(pgIdx int, pg *pageDecl, ns []*node, inLoop bool, formIdx *int)
	walk = func(pgIdx int, pg *pageDecl, ns []*node, inLoop bool, formIdx *int) {
		for _, nd := range ns {
			switch nd.kind {
			case "container", "a":
				if len(nd.flags) > 0 || nd.ariaCurrent != nil || nd.ariaLive != "" {
					nd.hk = nextHK("c")
					if !inLoop {
						for i := range nd.flags {
							deps := map[string]bool{}
							collectCondDeps(nd.flags[i].cond, pg, deps)
							tr.addSlot(nd.hk, "flag", pgIdx, nd, &nd.flags[i], sortedKeys(deps))
						}
						if nd.ariaCurrent != nil {
							deps := map[string]bool{}
							collectCondDeps(nd.ariaCurrent, pg, deps)
							tr.addSlot(nd.hk, "current", pgIdx, nd, nil, sortedKeys(deps))
						}
					}
				}
				walk(pgIdx, pg, nd.children, inLoop, formIdx)
			case "leaf", "link":
				if interpRe.MatchString(nd.tmpl) || nd.ariaCurrent != nil {
					nd.hk = nextHK("t")
					if !inLoop && interpRe.MatchString(nd.tmpl) {
						deps := map[string]bool{}
						collectTemplateDeps(nd.tmpl, pg, deps)
						tr.addSlot(nd.hk, "text", pgIdx, nd, nil, sortedKeys(deps))
					}
					if !inLoop && nd.ariaCurrent != nil {
						deps := map[string]bool{}
						collectCondDeps(nd.ariaCurrent, pg, deps)
						tr.addSlot(nd.hk, "current", pgIdx, nd, nil, sortedKeys(deps))
					}
				}
			case "form":
				nd.hk = nextHK("f")
				*formIdx++
				nd.formIdx = *formIdx
				walk(pgIdx, pg, nd.children, inLoop, formIdx)
			case "submit":
				if len(nd.flags) > 0 || nd.pressed != nil || interpRe.MatchString(nd.aria) {
					nd.hk = nextHK("b")
					if !inLoop {
						for i := range nd.flags {
							deps := map[string]bool{}
							collectCondDeps(nd.flags[i].cond, pg, deps)
							tr.addSlot(nd.hk, "flag", pgIdx, nd, &nd.flags[i], sortedKeys(deps))
						}
						if nd.pressed != nil {
							deps := map[string]bool{}
							collectCondDeps(nd.pressed, pg, deps)
							tr.addSlot(nd.hk, "pressed", pgIdx, nd, nil, sortedKeys(deps))
						}
					}
				}
				walk(pgIdx, pg, nd.children, inLoop, formIdx)
			case "button":
				if interpRe.MatchString(nd.tmpl) {
					nd.hk = nextHK("btn")
					if !inLoop {
						deps := map[string]bool{}
						collectTemplateDeps(nd.tmpl, pg, deps)
						tr.addSlot(nd.hk, "text", pgIdx, nd, nil, sortedKeys(deps))
					}
				}
			case "when":
				nd.hk = nextHK("w")
				if !inLoop {
					deps := map[string]bool{}
					collectCondDeps(nd.cond, pg, deps)
					tr.addSlot(nd.hk, "when", pgIdx, nd, nil, sortedKeys(deps))
				}
				walk(pgIdx, pg, nd.children, inLoop, formIdx)
				walk(pgIdx, pg, nd.elseNodes, inLoop, formIdx)
			case "each":
				nd.hk = nextHK("e")
				if !inLoop {
					deps := map[string]bool{"store_" + nd.loopStore.name: true}
					tr.addSlot(nd.hk, "each", pgIdx, nd, nil, sortedKeys(deps))
				}
				walk(pgIdx, pg, nd.children, true, formIdx)
			case "select":
				nd.hk = nextHK("sel")
				walk(pgIdx, pg, nd.children, inLoop, formIdx)
			}
		}
	}
	formIdx := 0
	for i, pg := range a.pages {
		walk(i, pg, pg.nodes, false, &formIdx)
	}
	return tr
}

func buildContractJSON(a *app) []byte {
	type cRouteParam struct {
		Name    string   `json:"name"`
		Kind    string   `json:"kind"`
		Min     int      `json:"min,omitempty"`
		Max     int      `json:"max,omitempty"`
		Choices []string `json:"choices,omitempty"`
	}
	type cField struct {
		Name   string `json:"name"`
		Type   string `json:"type"`
		Format string `json:"format,omitempty"`
		MinLen int    `json:"min_len,omitempty"`
		MaxLen int    `json:"max_len,omitempty"`
	}
	type cStore struct {
		Name   string   `json:"name"`
		Limit  int      `json:"limit"`
		Fields []cField `json:"fields"`
	}
	type cParam struct {
		Name    string   `json:"name"`
		Type    string   `json:"type"`
		Format  string   `json:"format,omitempty"`
		MinLen  int      `json:"min_len,omitempty"`
		MaxLen  int      `json:"max_len,omitempty"`
		Choices []string `json:"choices,omitempty"`
	}
	type cAction struct {
		Path        string        `json:"path"`
		RouteParams []cRouteParam `json:"route_params,omitempty"`
		Params      []cParam      `json:"params,omitempty"`
		Redirect    string        `json:"redirect"`
	}
	type cQuery struct {
		Name    string   `json:"name"`
		Type    string   `json:"type"`
		Default string   `json:"default"`
		Choices []string `json:"choices,omitempty"`
	}
	type cPage struct {
		Path        string        `json:"path"`
		Title       string        `json:"title"`
		RouteParams []cRouteParam `json:"route_params,omitempty"`
		Queries     []cQuery      `json:"queries,omitempty"`
	}
	type contract struct {
		Schema  string            `json:"schema"`
		Entry   string            `json:"entry"`
		Title   string            `json:"title"`
		States  map[string]string `json:"states,omitempty"`
		Stores  []cStore          `json:"stores,omitempty"`
		Actions []cAction         `json:"actions,omitempty"`
		Pages   []cPage           `json:"pages"`
	}

	c := contract{
		Schema: "fari.web.contract/v2",
		Entry:  a.entry,
		Title:  a.title,
	}
	if len(a.states) > 0 {
		c.States = make(map[string]string, len(a.states))
		for _, sd := range a.states {
			c.States[sd.name] = string(sd.ty) + "=" + sd.lit
		}
	}
	for _, st := range a.stores {
		cs := cStore{Name: st.name, Limit: st.limit}
		for _, fd := range st.fields {
			cs.Fields = append(cs.Fields, cField{
				Name: fd.name, Type: string(fd.ty), Format: fd.format, MinLen: fd.minLen, MaxLen: fd.maxLen,
			})
		}
		c.Stores = append(c.Stores, cs)
	}
	for _, ac := range a.actions {
		ca := cAction{Path: ac.path, Redirect: ac.redirect.tmpl}
		for _, rp := range ac.routeParams {
			ca.RouteParams = append(ca.RouteParams, cRouteParam{
				Name: rp.name, Kind: rp.kind, Min: rp.minVal, Max: rp.maxVal, Choices: rp.choices,
			})
		}
		for _, pd := range ac.params {
			ca.Params = append(ca.Params, cParam{
				Name: pd.name, Type: string(pd.ty), Format: pd.format, MinLen: pd.minLen, MaxLen: pd.maxLen, Choices: pd.choices,
			})
		}
		c.Actions = append(c.Actions, ca)
	}
	for _, pg := range a.pages {
		cp := cPage{Path: pg.path, Title: pg.title}
		for _, rp := range pg.routeParams {
			cp.RouteParams = append(cp.RouteParams, cRouteParam{
				Name: rp.name, Kind: rp.kind, Min: rp.minVal, Max: rp.maxVal, Choices: rp.choices,
			})
		}
		for _, qd := range pg.queries {
			cp.Queries = append(cp.Queries, cQuery{
				Name: qd.name, Type: string(qd.ty), Default: qd.defVal, Choices: qd.choices,
			})
		}
		c.Pages = append(c.Pages, cp)
	}
	raw, _ := json.Marshal(c)
	return raw
}

// jsSafeQuote encodes s as a JSON string with HTML-sensitive characters escaped
// so embedded JS can never break out of inline <script> blocks.
func jsSafeQuote(s string) string {
	var b strings.Builder
	b.Grow(len(s) + 2)
	b.WriteByte('"')
	for _, r := range s {
		switch r {
		case '\\':
			b.WriteString(`\\`)
		case '"':
			b.WriteString(`\"`)
		case '\n':
			b.WriteString(`\n`)
		case '\r':
			b.WriteString(`\r`)
		case '\t':
			b.WriteString(`\t`)
		case '<':
			b.WriteString(`\u003c`)
		case '>':
			b.WriteString(`\u003e`)
		case '&':
			b.WriteString(`\u0026`)
		case '\u2028':
			b.WriteString(`\u2028`)
		case '\u2029':
			b.WriteString(`\u2029`)
		default:
			if r < 0x20 || r == 0x7f {
				fmt.Fprintf(&b, `\u%04x`, r)
			} else {
				b.WriteRune(r)
			}
		}
	}
	b.WriteByte('"')
	return b.String()
}

func emitWebClientJS(a *app, tr *slotDepTracker, opt CompileWebOptions, contractSHA, sourceSHA, wasmPath string) (code []byte, sourceMap []byte) {
	var b strings.Builder
	w := func(f string, args ...any) { fmt.Fprintf(&b, f+"\n", args...) }

	isIIFE := opt.Mode == ModeSPA && opt.SingleFile
	if !isIIFE {
		w("// Code generated by faric web from %s. DO NOT EDIT.", a.entry)
		w("// Mode: %s | Runtime: %s", opt.Mode, opt.Runtime)
		w("// Source SHA256: %s", sourceSHA)
		w("// Contract SHA256: %s", contractSHA)
		b.WriteString(jsRuntimePrelude)
		b.WriteByte('\n')
	} else {
		w("// Code generated by faric web (SPA single-file) from %s. DO NOT EDIT.", a.entry)
		w("(function (globalScope) {")
		// Strip `export ` prefixes for classic IIFE execution inside offline <script>.
		cleanPrelude := strings.ReplaceAll(jsRuntimePrelude, "\nexport ", "\n")
		b.WriteString(cleanPrelude)
		b.WriteByte('\n')
	}

	exp := "export "
	if isIIFE {
		exp = ""
	}

	w("%sconst FARI_TARGET = \"web\";", exp)
	w("%sconst FARI_MODE = %s;", exp, jsSafeQuote(string(opt.Mode)))
	w("%sconst FARI_RUNTIME = %s;", exp, jsSafeQuote(string(opt.Runtime)))
	w("%sconst FARI_ENTRY = %s;", exp, jsSafeQuote(a.entry))
	w("%sconst SOURCE_SHA256 = %s;", exp, jsSafeQuote(sourceSHA))
	w("%sconst FARI_CONTRACT_SHA256 = %s;", exp, jsSafeQuote(contractSHA))
	if wasmPath != "" {
		w("%sconst FARI_WASM_PATH = %s;", exp, jsSafeQuote(wasmPath))
	} else {
		w("%sconst FARI_WASM_PATH = \"\";", exp)
	}
	w("")

	// Emit defaultState() for SPA and client fallbacks.
	w("%sfunction defaultState() {", exp)
	w("  const state = Object.create(null);")
	for _, sd := range a.states {
		if sd.ty == tyText {
			w("  state[%s] = %s;", jsSafeQuote(sd.name), jsSafeQuote(sd.lit))
		} else {
			w("  state[%s] = %s;", jsSafeQuote(sd.name), sd.lit)
		}
	}
	w("  const stores = Object.create(null);")
	w("  const nextIds = Object.create(null);")
	for _, st := range a.stores {
		w("  stores[%s] = [];", jsSafeQuote(st.name))
		w("  nextIds[%s] = 1;", jsSafeQuote(st.name))
	}
	for _, seed := range a.seeds {
		sn := jsSafeQuote(seed.store.name)
		w("  {")
		w("    const id = nextIds[%s]++;", sn)
		fmt.Fprintf(&b, "    stores[%s].push(Object.freeze({ id", sn)
		for _, fd := range seed.store.fields {
			v := seed.values[fd.name]
			if fd.ty == tyText {
				fmt.Fprintf(&b, ", %s: %s", jsSafeQuote(fd.name), jsSafeQuote(v))
			} else {
				fmt.Fprintf(&b, ", %s: %s", jsSafeQuote(fd.name), v)
			}
		}
		w(" }));")
		w("  }")
	}
	w("  return { state, stores, nextIds };")
	w("}")
	w("")

	// Emit store limits table.
	w("const _STORE_LIMITS = Object.freeze(Object.assign(Object.create(null), {")
	for _, st := range a.stores {
		w("  %s: %d,", jsSafeQuote(st.name), st.limit)
	}
	w("}));")
	w("")

	// Emit expression helpers for client reactive slots & reconcilers.
	w("function _countStore(snap, name, field, want) {")
	w("  const rows = (snap && snap.stores && snap.stores[name]) ? snap.stores[name] : [];")
	w("  if (!field) return rows.length;")
	w("  let n = 0;")
	w("  for (let i = 0; i < rows.length; i++) { if (rows[i][field] === want) n++; }")
	w("  return n;")
	w("}")
	w("")
	w("function _filterStore(snap, name, field, want, rev) {")
	w("  const rows = (snap && snap.stores && snap.stores[name]) ? snap.stores[name] : [];")
	w("  const out = [];")
	w("  if (rev) {")
	w("    for (let i = rows.length - 1; i >= 0; i--) {")
	w("      if (!field || rows[i][field] === want) out.push(rows[i]);")
	w("    }")
	w("  } else {")
	w("    for (let i = 0; i < rows.length; i++) {")
	w("      if (!field || rows[i][field] === want) out.push(rows[i]);")
	w("    }")
	w("  }")
	w("  return out;")
	w("}")
	w("")

	// Emit dependency mask table and dirty mask computer.
	wordCount := (tr.nextBit + 31) / 32
	if wordCount < 1 {
		wordCount = 1
	}
	w("const _SLOT_WORDS = %d;", wordCount)
	w("const _DEPS = Object.freeze(Object.assign(Object.create(null), {")
	depKeys := make([]string, 0, len(tr.slotMask))
	for k := range tr.slotMask {
		depKeys = append(depKeys, k)
	}
	slices.Sort(depKeys)
	for _, k := range depKeys {
		words := make([]string, wordCount)
		for wi := 0; wi < wordCount; wi++ {
			var word uint32
			for _, sl := range tr.slots {
				if (sl.bit >> 5) == wi && slices.Contains(sl.deps, k) {
					word |= uint32(1) << (sl.bit & 31)
				}
			}
			words[wi] = fmt.Sprintf("%d", word)
		}
		w("  %s: [%s],", jsSafeQuote(k), strings.Join(words, ", "))
	}
	w("}));")
	w("")
	w("%sfunction computeDirtyMask(prevCtx, nextCtx) {", exp)
	w("  const mask = createDirtyMask(_SLOT_WORDS);")
	w("  if (!prevCtx) { mask.fill(0xffffffff); return mask; }")
	w("  const ps = prevCtx.state || Object.create(null), ns = nextCtx.state || Object.create(null);")
	for _, sd := range a.states {
		k := jsSafeQuote(sd.name)
		dk := jsSafeQuote("state_" + sd.name)
		w("  if (ps[%s] !== ns[%s] && _DEPS[%s]) { for (let i=0;i<_SLOT_WORDS;i++) mask[i] |= _DEPS[%s][i]; }", k, k, dk, dk)
	}
	w("  const pt = prevCtx.stores || Object.create(null), nt = nextCtx.stores || Object.create(null);")
	for _, st := range a.stores {
		k := jsSafeQuote(st.name)
		dk := jsSafeQuote("store_" + st.name)
		w("  if (pt[%s] !== nt[%s] && _DEPS[%s]) { for (let i=0;i<_SLOT_WORDS;i++) mask[i] |= _DEPS[%s][i]; }", k, k, dk, dk)
	}
	w("  const pq = prevCtx.query || Object.create(null), nq = nextCtx.query || Object.create(null);")
	w("  for (const qk of Object.keys(nq)) {")
	w("    if (pq[qk] !== nq[qk]) {")
	w("      const dk = 'query_' + (nextCtx.route || '/') + '_' + qk;")
	w("      if (_DEPS[dk]) { for (let i=0;i<_SLOT_WORDS;i++) mask[i] |= _DEPS[dk][i]; }")
	w("    }")
	w("  }")
	w("  return mask;")
	w("}")
	w("")

	// Emit compiled slot updater function.
	w("%sfunction applyDirtyMask(mask, ctx, anchors, opts = {}) {", exp)
	w("  if (!anchors) return 0;")
	w("  let updated = 0;")
	for _, sl := range tr.slots {
		pg := a.pages[sl.pgIdx]
		w("  if (hasDirtyBit(mask, %d)) {", sl.bit)
		w("    const el = anchors.get(%s);", jsSafeQuote(sl.hk))
		w("    if (el) {")
		switch sl.kind {
		case "text":
			w("      el.textContent = %s;", jsTemplateExpr(sl.nd.tmpl, pg, ""))
			w("      updated++;")
		case "flag":
			w("      if (el.classList && typeof el.classList.toggle === 'function') {")
			w("        el.classList.toggle(%s, Boolean(%s));", jsSafeQuote(sl.fl.cls), jsCondExpr(sl.fl.cond, pg, ""))
			w("      }")
			w("      updated++;")
		case "pressed":
			w("      el.setAttribute('aria-pressed', (%s) ? 'true' : 'false');", jsCondExpr(sl.nd.pressed, pg, ""))
			w("      updated++;")
		case "current":
			w("      if (%s) { el.setAttribute('aria-current', 'page'); } else { el.removeAttribute('aria-current'); }", jsCondExpr(sl.nd.ariaCurrent, pg, ""))
			w("      updated++;")
		case "when":
			w("      const show = Boolean(%s);", jsCondExpr(sl.nd.cond, pg, ""))
			w("      const thenEl = anchors.get(%s);", jsSafeQuote(sl.hk+"_then"))
			w("      const elseEl = anchors.get(%s);", jsSafeQuote(sl.hk+"_else"))
			w("      if (thenEl) thenEl.hidden = !show;")
			w("      if (elseEl) elseEl.hidden = show;")
			w("      updated++;")
		case "each":
			nd := sl.nd
			sn := jsSafeQuote(nd.loopStore.name)
			fieldArg := "''"
			if nd.loopHasWh {
				fieldArg = jsSafeQuote(nd.loopField)
			}
			w("      const rows = _filterStore(ctx, %s, %s, %v, %v);", sn, fieldArg, nd.loopBool, nd.loopRev)
			w("      if (typeof opts.reconcileEach === 'function') {")
			w("        opts.reconcileEach(%s, el, rows, ctx);", jsSafeQuote(sl.hk))
			w("      } else if (typeof document !== 'undefined') {")
			w("        reconcileKeyedList(el, rows, (r) => r.id, (r) => _buildRow_%s(r, ctx, opts), (rec, r) => _updateRow_%s(rec, r, ctx));", sl.hk, sl.hk)
			w("      }")
			w("      updated++;")
		}
		w("    }")
		w("  }")
	}
	w("  return updated;")
	w("}")
	w("")

	// Emit keyed row builders/updaters for each `each` block (zero innerHTML!).
	for _, sl := range tr.slots {
		if sl.kind != "each" {
			continue
		}
		pg := a.pages[sl.pgIdx]
		nd := sl.nd
		w("function _buildRow_%s(row, ctx, opts) {", sl.hk)
		w("  const frag = _buildNodes_%s(row, ctx, opts);", sl.hk)
		w("  const root = frag.firstChild || frag;")
		w("  if (root && typeof root.setAttribute === 'function') root.setAttribute('data-fari-key', String(row.id));")
		w("  return { node: root, row };")
		w("}")
		w("function _updateRow_%s(rec, row, ctx) {", sl.hk)
		w("  if (rec._ssr && rec.node && rec.node.parentNode) {")
		w("    const fresh = _buildRow_%s(row, ctx, {});", sl.hk)
		w("    rec.node.parentNode.replaceChild(fresh.node, rec.node);")
		w("    rec.node = fresh.node; rec._ssr = false;")
		w("  }")
		w("  rec.row = row;")
		w("  if (rec._updaters) { for (let i = 0; i < rec._updaters.length; i++) rec._updaters[i](row, ctx); }")
		w("}")
		w("function _buildNodes_%s(row, ctx, opts) {", sl.hk)
		w("  const root = document.createDocumentFragment();")
		rowSeq := 0
		emitJSRowBuilder(&b, nd.children, pg, nd.loopVar, "root", &rowSeq)
		w("  return root;")
		w("}")
		w("")
	}

	// Emit local action reducer for SPA / optimistic / offline mode.
	w("%sfunction applyLocalAction(snapshot, actionPath, rawParams, routeParams) {", exp)
	w("  const params = sanitizePlainObject(rawParams || Object.create(null));")
	w("  const rparams = sanitizePlainObject(routeParams || Object.create(null));")
	w("  const nextState = Object.assign(Object.create(null), snapshot.state);")
	w("  const nextStores = Object.create(null);")
	w("  for (const k of Object.keys(snapshot.stores || Object.create(null))) {")
	w("    nextStores[k] = snapshot.stores[k].slice();")
	w("  }")
	w("  const nextIds = Object.assign(Object.create(null), snapshot.nextIds);")
	w("  const errs = Object.create(null);")
	w("  switch (actionPath) {")
	for _, ac := range a.actions {
		w("    case %s: {", jsSafeQuote(ac.path))
		for _, pd := range ac.params {
			vn := "p_" + pd.name
			pn := jsSafeQuote(pd.name)
			w("      const raw_%s = (params[%s] !== undefined ? String(params[%s]) : (rparams[%s] !== undefined ? String(rparams[%s]) : '')).trim();", pd.name, pn, pn, pn, pn)
			switch {
			case len(pd.choices) > 0:
				if pd.hasDef {
					w("      let %s = raw_%s || %s;", vn, pd.name, jsSafeQuote(pd.defVal))
				} else {
					w("      const %s = raw_%s;", vn, pd.name)
				}
				w("      if (![%s].includes(%s)) errs[%s] = 'invalid choice';", quoteJoin(pd.choices), vn, pn)
			case pd.ty == tyInt:
				w("      const %s = Number(raw_%s);", vn, pd.name)
				w("      if (!raw_%s || !Number.isSafeInteger(%s)) errs[%s] = 'expected integer';", pd.name, vn, pn)
				if pd.hasNumBounds {
					w("      else if (%s < %d || %s > %d) errs[%s] = 'out of range [%d..%d]';", vn, int(pd.minNum), vn, int(pd.maxNum), pn, int(pd.minNum), int(pd.maxNum))
				}
			case pd.ty == tyBool:
				w("      const %s = (raw_%s === 'true' || raw_%s === '1' || raw_%s === 'on');", vn, pd.name, pd.name, pd.name)
			case pd.format == "email":
				w("      const %s = raw_%s;", vn, pd.name)
				w("      if (!/^[^@\\s<>]+@[^@\\s<>]+\\.[^@\\s<>]+$/.test(%s) || %s.length > 254) errs[%s] = 'invalid email address';", vn, vn, pn)
			case pd.format == "date":
				w("      const %s = raw_%s;", vn, pd.name)
				w("      if (!/^\\d{4}-\\d{2}-\\d{2}$/.test(%s)) errs[%s] = 'expected YYYY-MM-DD date';", vn, pn)
			case pd.format == "number":
				w("      const %s = raw_%s;", vn, pd.name)
				w("      const num_%s = Number(%s);", pd.name, vn)
				w("      if (!raw_%s || !Number.isFinite(num_%s)) errs[%s] = 'expected number';", pd.name, pd.name, pn)
			default:
				w("      const %s = raw_%s;", vn, pd.name)
				w("      if (%s.length < %d || %s.length > %d) errs[%s] = 'length must be %d..%d';", vn, pd.minLen, vn, pd.maxLen, pn, pd.minLen, pd.maxLen)
			}
		}
		w("      if (Object.keys(errs).length > 0) return { ok: false, status: 422, message: 'Validation failed', errors: errs };")
		for _, st := range ac.stmts {
			emitJSActionStmt(&b, st)
		}
		w("      return { ok: true, status: 200, state: { state: nextState, stores: nextStores, nextIds }, redirect: %s };", jsSafeQuote(ac.redirect.tmpl))
		w("    }")
	}
	w("    default:")
	w("      return { ok: false, status: 404, message: 'Unknown action' };")
	w("  }")
	w("}")
	w("")

	// Emit form error / ARIA helpers (zero innerHTML!).
	w("function _applyFieldErrors(form, errs) {")
	w("  if (!form || typeof form.querySelectorAll !== 'function') return;")
	w("  const fields = form.querySelectorAll('input, select, textarea');")
	w("  for (let i = 0; i < fields.length; i++) {")
	w("    const f = fields[i];")
	w("    const name = f.getAttribute('name');")
	w("    if (!name) continue;")
	w("    const errMsg = errs && _HAS_OWN.call(errs, name) ? errs[name] : '';")
	w("    if (errMsg) {")
	w("      f.setAttribute('aria-invalid', 'true');")
	w("      const errId = f.getAttribute('data-fari-errid') || ('err_' + name);")
	w("      f.setAttribute('aria-describedby', errId);")
	w("      let errEl = typeof document !== 'undefined' ? document.getElementById(errId) : null;")
	w("      if (!errEl && typeof document !== 'undefined' && f.parentNode) {")
	w("        errEl = document.createElement('span');")
	w("        errEl.id = errId;")
	w("        errEl.className = 'fari-error';")
	w("        errEl.setAttribute('role', 'alert');")
	w("        errEl.setAttribute('aria-live', 'polite');")
	w("        f.parentNode.insertBefore(errEl, f.nextSibling);")
	w("      }")
	w("      if (errEl) errEl.textContent = String(errMsg);")
	w("    } else {")
	w("      f.removeAttribute('aria-invalid');")
	w("      const errId = f.getAttribute('data-fari-errid');")
	w("      if (errId && typeof document !== 'undefined') {")
	w("        const errEl = document.getElementById(errId);")
	w("        if (errEl) errEl.textContent = '';")
	w("      }")
	w("    }")
	w("  }")
	w("}")
	w("")

	// Emit fetch transport for hydrate/embed modes.
	w("%sfunction createFetchTransport(fetchFn = (typeof fetch !== 'undefined' ? fetch.bind(globalThis) : null)) {", exp)
	w("  return async function(actionPath, params, meta) {")
	w("    if (!fetchFn) throw FariWebError.boundary('fetch unavailable');")
	w("    const body = new URLSearchParams();")
	w("    for (const k of Object.keys(params)) body.append(k, String(params[k]));")
	w("    const resp = await fetchFn(actionPath, {")
	w("      method: 'POST',")
	w("      headers: {")
	w("        'Accept': 'application/vnd.fari.v2+json',")
	w("        'Content-Type': 'application/x-www-form-urlencoded',")
	w("        'X-Fari-Revision': String(meta.revision || 1),")
	w("        'Idempotency-Key': String(meta.idempotencyKey || ''),")
	w("      },")
	w("      body: body.toString(),")
	w("      signal: meta.signal,")
	w("    });")
	w("    const text = await resp.text();")
	w("    let data = Object.create(null);")
	w("    if (text) { try { data = parseStrictJSON(text); } catch { data = Object.create(null); } }")
	w("    return Object.assign(Object.create(null), data, { status: resp.status, ok: resp.ok });")
	w("  };")
	w("}")
	w("")

	// Emit hydrate(root, opts) entrypoint.
	w("%sfunction hydrate(root = (typeof document !== 'undefined' ? document : null), opts = {}) {", exp)
	w("  const chk = checkHydrationContract(FARI_CONTRACT_SHA256);")
	w("  if (!chk.ok) {")
	w("    return Object.freeze({ hydrated: false, reason: chk.reason, elapsedMs: chk.elapsedMs });")
	w("  }")
	w("  const payload = chk.payload;")
	w("  const initial = { state: payload.state || defaultState().state, stores: payload.stores || defaultState().stores, nextIds: Object.create(null) };")
	w("  const store = new MachineStore(initial, { revision: payload.revision || 1, transport: opts.transport || createFetchTransport(opts.fetch) });")
	w("  const anchors = new Map();")
	w("  if (root && typeof root.querySelectorAll === 'function') {")
	w("    const els = root.querySelectorAll('[data-fari-hk]');")
	w("    for (let i = 0; i < els.length; i++) {")
	w("      const el = els[i];")
	w("      anchors.set(el.getAttribute('data-fari-hk'), el);")
	w("      if (el.children && el.children.length > 0 && typeof el.children[0].getAttribute === 'function' && el.children[0].getAttribute('data-fari-key')) {")
	w("        const byKey = new Map();")
	w("        const order = [];")
	w("        for (let j = 0; j < el.children.length; j++) {")
	w("          const ch = el.children[j];")
	w("          const k = ch.getAttribute('data-fari-key');")
	w("          if (k) { byKey.set(k, { node: ch, _ssr: true }); order.push(k); }")
	w("        }")
	w("        el._fariKeyed = { byKey, order };")
	w("      }")
	w("    }")
	w("  }")
	w("  let prevCtx = { state: initial.state, stores: initial.stores, query: payload.query || Object.create(null), route: payload.route || '/' };")
	w("  store.subscribe((nextSnap) => {")
	w("    const nextCtx = { state: nextSnap.state, stores: nextSnap.stores, query: prevCtx.query, route: prevCtx.route };")
	w("    const mask = computeDirtyMask(prevCtx, nextCtx);")
	w("    applyDirtyMask(mask, nextCtx, anchors, opts);")
	w("    prevCtx = nextCtx;")
	w("  });")
	w("  if (root && typeof root.querySelectorAll === 'function') {")
	w("    const forms = root.querySelectorAll('form[data-fari-action]');")
	w("    for (let i = 0; i < forms.length; i++) {")
	w("      const form = forms[i];")
	w("      form.addEventListener('submit', async (ev) => {")
	w("        ev.preventDefault();")
	w("        const actionPath = form.getAttribute('action') || form.getAttribute('data-fari-action');")
	w("        const fd = new FormData(form);")
	w("        const params = Object.create(null);")
	w("        for (const [k, v] of fd.entries()) params[k] = String(v);")
	w("        const btn = form.querySelector('button[type=submit]');")
	w("        if (btn) btn.setAttribute('aria-busy', 'true');")
	w("        try {")
	w("          const res = await store.submitAction(actionPath, params, { retryOn409: true });")
	w("          if (res.status === 422) { _applyFieldErrors(form, res.errors); }")
	w("          else if (res.ok) { _applyFieldErrors(form, null); if (form.reset && !form.dataset.fariKeep) form.reset(); }")
	w("        } finally {")
	w("          if (btn) btn.removeAttribute('aria-busy');")
	w("        }")
	w("      });")
	w("    }")
	w("  }")
	w("  return Object.freeze({ hydrated: true, store, contract: FARI_CONTRACT_SHA256, elapsedMs: chk.elapsedMs, anchors });")
	w("}")
	w("")

	// Emit SPA mount entrypoint.
	storageKey := fmt.Sprintf("fari_spa_%s_%s", a.entry, contractSHA[:12])
	w("%sfunction mountSPA(root = (typeof document !== 'undefined' ? document.body : null), opts = {}) {", exp)
	w("  const storage = opts.storage || (typeof localStorage !== 'undefined' ? localStorage : null);")
	w("  const loaded = loadBoundedStorage(storage, %s, defaultState());", jsSafeQuote(storageKey))
	w("  const store = new MachineStore(loaded.state, {")
	w("    revision: loaded.revision,")
	w("    storage,")
	w("    storageKey: %s,", jsSafeQuote(storageKey))
	w("    transport: async (actionPath, params) => applyLocalAction(store.getSnapshot(), actionPath, params, opts.routeParams),")
	w("  });")
	w("  if (root && typeof document !== 'undefined') {")
	w("    root.textContent = '';")
	w("    const shell = document.createElement('div');")
	w("    shell.setAttribute('data-fari-spa', FARI_ENTRY);")
	w("    const anchors = new Map();")
	w("    _renderSPAPage0(shell, { state: store.getSnapshot().state, stores: store.getSnapshot().stores, query: opts.query || Object.create(null), route: '/' }, store, anchors);")
	w("    root.appendChild(shell);")
	w("    let prevCtx = { state: store.getSnapshot().state, stores: store.getSnapshot().stores, query: opts.query || Object.create(null), route: '/' };")
	w("    store.subscribe((nextSnap) => {")
	w("      const nextCtx = { state: nextSnap.state, stores: nextSnap.stores, query: prevCtx.query, route: prevCtx.route };")
	w("      const mask = computeDirtyMask(prevCtx, nextCtx);")
	w("      applyDirtyMask(mask, nextCtx, anchors, opts);")
	w("      prevCtx = nextCtx;")
	w("    });")
	w("  }")
	w("  return Object.freeze({ store, contract: FARI_CONTRACT_SHA256 });")
	w("}")
	w("")
	w("function _renderSPAPage0(parent, ctx, store, anchors) {")
	if len(a.pages) > 0 {
		emitJSSPAPage(&b, a.pages[0], "parent")
	}
	w("}")
	w("")

	if wasmPath != "" {
		w("%sasync function initWasm(url = FARI_WASM_PATH) {", exp)
		w("  if (typeof WebAssembly === 'undefined' || !url || typeof fetch === 'undefined') return null;")
		w("  const resp = await fetch(url);")
		w("  const bytes = await resp.arrayBuffer();")
		w("  const mod = await WebAssembly.instantiate(bytes, Object.create(null));")
		w("  return mod.instance.exports;")
		w("}")
		w("")
	}

	if isIIFE {
		w("  if (typeof document !== 'undefined') {")
		w("    if (document.readyState === 'loading') {")
		w("      document.addEventListener('DOMContentLoaded', () => mountSPA(document.body));")
		w("    } else if (document.body) {")
		w("      mountSPA(document.body);")
		w("    }")
		w("  }")
		w("  globalScope.__FARI_APP__ = Object.freeze({")
		w("    FARI_TARGET, FARI_MODE, FARI_RUNTIME, FARI_ENTRY, SOURCE_SHA256, FARI_CONTRACT_SHA256,")
		w("    FariWebError, parseStrictJSON, sanitizePlainObject, computeLIS, reconcileKeyedList,")
		w("    createDirtyMask, markDirtyBit, hasDirtyBit, orDirtyMask, GestureGuard, MachineStore,")
		w("    defaultState, computeDirtyMask, applyDirtyMask, applyLocalAction, loadBoundedStorage, checkHydrationContract, hydrate, mountSPA,")
		w("  });")
		w("})(typeof globalThis !== 'undefined' ? globalThis : this);")
	}

	rawCode := []byte(b.String())
	var sm []byte
	if opt.SourceMap {
		srcName := opt.SourceFile
		if srcName == "" {
			srcName = a.entry + ".fari"
		}
		sm = buildWebSourceMapV3(srcName)
	}
	return rawCode, sm
}

func emitJSActionStmt(b *strings.Builder, st actionStmt) {
	w := func(f string, args ...any) { fmt.Fprintf(b, "      "+f+"\n", args...) }
	switch st.kind {
	case "insert":
		sn := jsSafeQuote(st.store.name)
		w("if (nextStores[%s].length >= %d) return { ok: false, status: 409, message: 'Store limit reached' };", sn, st.store.limit)
		w("const id = nextIds[%s]++;", sn)
		fmt.Fprintf(b, "      nextStores[%s].push(Object.freeze({ id", sn)
		for _, fd := range st.store.fields {
			ev := st.values[fd.name]
			valExpr := ""
			if ev.kind == "param" {
				valExpr = "p_" + ev.val
			} else if fd.ty == tyText {
				valExpr = jsSafeQuote(ev.val)
			} else {
				valExpr = ev.val
			}
			fmt.Fprintf(b, ", %s: %s", jsSafeQuote(fd.name), valExpr)
		}
		fmt.Fprint(b, " }));\n")
	case "toggle":
		sn := jsSafeQuote(st.store.name)
		fn := jsSafeQuote(st.field.name)
		w("nextStores[%s] = nextStores[%s].map((r) => r.id === p_%s ? Object.freeze(Object.assign(Object.create(null), r, { %s: !r[%s] })) : r);", sn, sn, st.idParam, fn, fn)
	case "set_field":
		sn := jsSafeQuote(st.store.name)
		fn := jsSafeQuote(st.field.name)
		valExpr := st.exprVal
		if st.exprKind == "param" {
			valExpr = "p_" + st.exprVal
		} else if st.field.ty == tyText {
			valExpr = jsSafeQuote(st.exprVal)
		}
		w("nextStores[%s] = nextStores[%s].map((r) => r.id === p_%s ? Object.freeze(Object.assign(Object.create(null), r, { %s: %s })) : r);", sn, sn, st.idParam, fn, valExpr)
	case "delete":
		sn := jsSafeQuote(st.store.name)
		w("nextStores[%s] = nextStores[%s].filter((r) => r.id !== p_%s);", sn, sn, st.idParam)
	case "delete_where":
		sn := jsSafeQuote(st.store.name)
		fn := jsSafeQuote(st.field.name)
		w("nextStores[%s] = nextStores[%s].filter((r) => r[%s] !== %v);", sn, sn, fn, st.boolVal)
	case "set":
		valExpr := st.exprVal
		if st.exprKind == "param" {
			valExpr = "p_" + st.exprVal
		} else if st.state.ty == tyText {
			valExpr = jsSafeQuote(st.exprVal)
		}
		w("nextState[%s] = %s;", jsSafeQuote(st.state.name), valExpr)
	case "inc":
		w("nextState[%s] = (nextState[%s] || 0) + 1;", jsSafeQuote(st.state.name), jsSafeQuote(st.state.name))
	case "dec":
		w("nextState[%s] = (nextState[%s] || 0) - 1;", jsSafeQuote(st.state.name), jsSafeQuote(st.state.name))
	}
}

func jsValExpr(v *valExpr, pg *pageDecl, loopVar string) string {
	switch v.kind {
	case "state":
		return fmt.Sprintf("ctx.state[%s]", jsSafeQuote(v.name))
	case "query":
		return fmt.Sprintf("(ctx.query[%s] !== undefined ? ctx.query[%s] : %s)", jsSafeQuote(v.name), jsSafeQuote(v.name), jsSafeQuote(pg.queryMap[v.name].defVal))
	case "route":
		return fmt.Sprintf("ctx.params[%s]", jsSafeQuote(v.name))
	case "loop_id":
		return "row.id"
	case "loop_field":
		return fmt.Sprintf("row[%s]", jsSafeQuote(v.field))
	case "count":
		if v.hasFilt {
			return fmt.Sprintf("_countStore(ctx, %s, %s, %v)", jsSafeQuote(v.store.name), jsSafeQuote(v.filtFld), v.filtVal)
		}
		return fmt.Sprintf("_countStore(ctx, %s, '', false)", jsSafeQuote(v.store.name))
	case "lit_text":
		return jsSafeQuote(v.lit)
	case "lit_int", "lit_bool":
		return v.lit
	}
	return "''"
}

func jsCondExpr(c *condExpr, pg *pageDecl, loopVar string) string {
	if c == nil {
		return "false"
	}
	if c.kind == "atom" {
		v := jsValExpr(c.atom, pg, loopVar)
		if c.neg {
			return "!(" + v + ")"
		}
		return v
	}
	op := c.op
	if op == "==" {
		op = "==="
	} else if op == "!=" {
		op = "!=="
	}
	return fmt.Sprintf("(%s %s %s)", jsValExpr(c.lhs, pg, loopVar), op, jsValExpr(c.rhs, pg, loopVar))
}

func jsTemplateExpr(tmpl string, pg *pageDecl, loopVar string) string {
	var parts []string
	last := 0
	for _, loc := range interpRe.FindAllStringSubmatchIndex(tmpl, -1) {
		if loc[0] > last {
			parts = append(parts, jsSafeQuote(tmpl[last:loc[0]]))
		}
		toks, _ := tokenizeLine(tmpl[loc[2]:loc[3]])
		parts = append(parts, "String("+jsInterpExpr(toks, pg, loopVar)+")")
		last = loc[1]
	}
	if last < len(tmpl) {
		parts = append(parts, jsSafeQuote(tmpl[last:]))
	}
	if len(parts) == 0 {
		return `""`
	}
	return strings.Join(parts, " + ")
}

func jsInterpExpr(toks []tokenRec, pg *pageDecl, loopVar string) string {
	if len(toks) == 0 {
		return `""`
	}
	if toks[0].text == "count" && len(toks) >= 2 {
		sn := jsSafeQuote(toks[1].text)
		if len(toks) == 3 {
			f := toks[2].text
			val := true
			if strings.HasPrefix(f, "!") {
				val = false
				f = f[1:]
			}
			return fmt.Sprintf("_countStore(ctx, %s, %s, %v)", sn, jsSafeQuote(f), val)
		}
		return fmt.Sprintf("_countStore(ctx, %s, '', false)", sn)
	}
	t := toks[0]
	if t.quoted {
		return jsSafeQuote(t.text)
	}
	if _, fname, ok := strings.Cut(t.text, "."); ok {
		if fname == "id" {
			return "row.id"
		}
		return fmt.Sprintf("row[%s]", jsSafeQuote(fname))
	}
	if pg != nil && pg.queryMap[t.text] != nil {
		return fmt.Sprintf("(ctx.query[%s] !== undefined ? ctx.query[%s] : %s)", jsSafeQuote(t.text), jsSafeQuote(t.text), jsSafeQuote(pg.queryMap[t.text].defVal))
	}
	if pg != nil && pg.routeParamMap[t.text] != nil {
		return fmt.Sprintf("ctx.params[%s]", jsSafeQuote(t.text))
	}
	return fmt.Sprintf("ctx.state[%s]", jsSafeQuote(t.text))
}

func emitJSRowBuilder(b *strings.Builder, nodes []*node, pg *pageDecl, loopVar, parentVar string, seq *int) {
	w := func(f string, args ...any) { fmt.Fprintf(b, "  "+f+"\n", args...) }
	for _, nd := range nodes {
		v := fmt.Sprintf("n_%d", *seq)
		*seq++
		switch nd.kind {
		case "container":
			w("const %s = document.createElement(%s);", v, jsSafeQuote(nd.tag))
			if len(nd.classes) > 0 {
				w("%s.className = %s;", v, jsSafeQuote(strings.Join(nd.classes, " ")))
			}
			for _, fl := range nd.flags {
				w("if (%s && %s.classList) %s.classList.toggle(%s, Boolean(%s));", v, v, v, jsSafeQuote(fl.cls), jsCondExpr(fl.cond, pg, loopVar))
			}
			emitJSRowBuilder(b, nd.children, pg, loopVar, v, seq)
			w("%s.appendChild(%s);", parentVar, v)
		case "leaf":
			w("const %s = document.createElement(%s);", v, jsSafeQuote(nd.tag))
			if len(nd.classes) > 0 {
				w("%s.className = %s;", v, jsSafeQuote(strings.Join(nd.classes, " ")))
			}
			w("%s.textContent = %s;", v, jsTemplateExpr(nd.tmpl, pg, loopVar))
			w("%s.appendChild(%s);", parentVar, v)
		case "text":
			w("%s.appendChild(document.createTextNode(%s));", parentVar, jsTemplateExpr(nd.tmpl, pg, loopVar))
		case "form":
			w("const %s = document.createElement('form');", v)
			w("%s.setAttribute('method', 'post');", v)
			w("%s.setAttribute('action', %s);", v, jsTemplateExpr(nd.actionPath, pg, loopVar))
			w("%s.setAttribute('data-fari-action', %s);", v, jsTemplateExpr(nd.actionPath, pg, loopVar))
			if len(nd.classes) > 0 {
				w("%s.className = %s;", v, jsSafeQuote(strings.Join(nd.classes, " ")))
			}
			emitJSRowBuilder(b, nd.children, pg, loopVar, v, seq)
			w("%s.appendChild(%s);", parentVar, v)
		case "hidden":
			w("const %s = document.createElement('input');", v)
			w("%s.type = 'hidden'; %s.name = %s; %s.value = %s;", v, v, jsSafeQuote(nd.inputName), v, jsTemplateExpr(nd.tmpl, pg, loopVar))
			w("%s.appendChild(%s);", parentVar, v)
		case "submit", "button":
			w("const %s = document.createElement('button');", v)
			w("%s.type = 'submit';", v)
			if len(nd.classes) > 0 {
				w("%s.className = %s;", v, jsSafeQuote(strings.Join(nd.classes, " ")))
			}
			if nd.kind == "submit" {
				w("%s.setAttribute('aria-label', %s);", v, jsTemplateExpr(nd.aria, pg, loopVar))
				if nd.pressed != nil {
					w("%s.setAttribute('aria-pressed', (%s) ? 'true' : 'false');", v, jsCondExpr(nd.pressed, pg, loopVar))
				}
				emitJSRowBuilder(b, nd.children, pg, loopVar, v, seq)
			} else {
				w("%s.textContent = %s;", v, jsTemplateExpr(nd.tmpl, pg, loopVar))
			}
			w("%s.appendChild(%s);", parentVar, v)
		case "when":
			w("if (%s) {", jsCondExpr(nd.cond, pg, loopVar))
			emitJSRowBuilder(b, nd.children, pg, loopVar, parentVar, seq)
			if len(nd.elseNodes) > 0 {
				w("} else {")
				emitJSRowBuilder(b, nd.elseNodes, pg, loopVar, parentVar, seq)
			}
			w("}")
		}
	}
}

func emitJSSPAPage(b *strings.Builder, pg *pageDecl, parentVar string) {
	w := func(f string, args ...any) { fmt.Fprintf(b, "  "+f+"\n", args...) }
	seq := 0
	var emit func(ns []*node, pVar string)
	emit = func(ns []*node, pVar string) {
		for _, nd := range ns {
			v := fmt.Sprintf("s_%d", seq)
			seq++
			switch nd.kind {
			case "container":
				w("const %s = document.createElement(%s);", v, jsSafeQuote(nd.tag))
				if len(nd.classes) > 0 {
					w("%s.className = %s;", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				if nd.hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
				}
				emit(nd.children, v)
				w("%s.appendChild(%s);", pVar, v)
			case "leaf":
				w("const %s = document.createElement(%s);", v, jsSafeQuote(nd.tag))
				if len(nd.classes) > 0 {
					w("%s.className = %s;", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				if nd.hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
				}
				w("%s.textContent = %s;", v, jsTemplateExpr(nd.tmpl, pg, ""))
				w("%s.appendChild(%s);", pVar, v)
			case "text":
				w("%s.appendChild(document.createTextNode(%s));", pVar, jsTemplateExpr(nd.tmpl, pg, ""))
			case "form":
				w("const %s = document.createElement('form');", v)
				w("%s.setAttribute('method', 'post'); %s.setAttribute('action', %s);", v, v, jsSafeQuote(nd.actionPath))
				if len(nd.classes) > 0 {
					w("%s.className = %s;", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				w("%s.addEventListener('submit', async (ev) => {", v)
				w("  ev.preventDefault();")
				w("  const fd = new FormData(%s);", v)
				w("  const params = Object.create(null);")
				w("  for (const [k, val] of fd.entries()) params[k] = String(val);")
				w("  const res = await store.submitAction(%s, params);", jsSafeQuote(nd.actionPath))
				w("  if (res.status === 422) _applyFieldErrors(%s, res.errors);", v)
				w("  else if (res.ok) { _applyFieldErrors(%s, null); if (%s.reset) %s.reset(); }", v, v, v)
				w("});")
				emit(nd.children, v)
				w("%s.appendChild(%s);", pVar, v)
			case "input":
				w("const %s = document.createElement('input');", v)
				t := nd.inputType
				if t == "" {
					t = "text"
				}
				w("%s.type = %s; %s.name = %s; %s.placeholder = %s;", v, jsSafeQuote(t), v, jsSafeQuote(nd.inputName), v, jsSafeQuote(nd.placeholder))
				if nd.required {
					w("%s.required = true;", v)
				}
				if len(nd.classes) > 0 {
					w("%s.className = %s;", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				w("%s.appendChild(%s);", pVar, v)
			case "button":
				w("const %s = document.createElement('button');", v)
				w("%s.type = 'submit';", v)
				if len(nd.classes) > 0 {
					w("%s.className = %s;", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				w("%s.textContent = %s;", v, jsTemplateExpr(nd.tmpl, pg, ""))
				w("%s.appendChild(%s);", pVar, v)
			case "each":
				w("const %s = document.createElement('div');", v)
				if nd.hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
					w("reconcileKeyedList(%s, _filterStore(ctx, %s, %s, %v, %v), (r) => r.id, (r) => _buildRow_%s(r, ctx, {}), (rec, r) => _updateRow_%s(rec, r, ctx));",
						v, jsSafeQuote(nd.loopStore.name), jsSafeQuote(nd.loopField), nd.loopBool, nd.loopRev, nd.hk, nd.hk)
				}
				w("%s.appendChild(%s);", pVar, v)
			case "when":
				w("const %s_t = document.createElement('div');", v)
				w("const %s_e = document.createElement('div');", v)
				w("const %s_show = Boolean(%s);", v, jsCondExpr(nd.cond, pg, ""))
				w("%s_t.hidden = !%s_show; %s_e.hidden = %s_show;", v, v, v, v)
				if nd.hk != "" {
					w("anchors.set(%s, %s_t); anchors.set(%s, %s_e);", jsSafeQuote(nd.hk+"_then"), v, jsSafeQuote(nd.hk+"_else"), v)
				}
				emit(nd.children, v+"_t")
				emit(nd.elseNodes, v+"_e")
				w("%s.appendChild(%s_t); %s.appendChild(%s_e);", pVar, v, pVar, v)
			}
		}
	}
	emit(pg.nodes, parentVar)
}

func buildWebSourceMapV3(sourceFile string) []byte {
	payload := struct {
		Version  int      `json:"version"`
		Sources  []string `json:"sources"`
		Names    []string `json:"names"`
		Mappings string   `json:"mappings"`
	}{
		Version:  3,
		Sources:  []string{sourceFile},
		Names:    []string{},
		Mappings: "AAAA",
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetEscapeHTML(false)
	_ = enc.Encode(payload)
	return buf.Bytes()
}

// buildWebWasmModule builds a minimal, valid, deterministic WebAssembly binary
// module exporting contract_tag() -> i32 and next_revision(i32) -> i32.
func buildWebWasmModule(contractSHA string) []byte {
	tag := uint32(0)
	if len(contractSHA) >= 8 {
		if v, err := strconv.ParseUint(contractSHA[:8], 16, 32); err == nil {
			tag = uint32(v) & 0x7fffffff
		}
	}
	var lebTag []byte
	v := tag
	for {
		b := byte(v & 0x7f)
		v >>= 7
		if v == 0 {
			lebTag = append(lebTag, b)
			break
		}
		lebTag = append(lebTag, b|0x80)
	}

	var mod bytes.Buffer
	// Magic + version 1
	mod.Write([]byte{0x00, 0x61, 0x73, 0x6d, 0x01, 0x00, 0x00, 0x00})
	// Type section (id=1): 2 types: ()->i32, (i32)->i32
	mod.Write([]byte{0x01, 0x0a, 0x02, 0x60, 0x00, 0x01, 0x7f, 0x60, 0x01, 0x7f, 0x01, 0x7f})
	// Function section (id=3): func 0 -> type 0, func 1 -> type 1
	mod.Write([]byte{0x03, 0x03, 0x02, 0x00, 0x01})
	// Export section (id=7): "contract_tag" -> func 0, "next_revision" -> func 1
	exp := []byte{
		0x02,
		0x0c, 'c', 'o', 'n', 't', 'r', 'a', 'c', 't', '_', 't', 'a', 'g', 0x00, 0x00,
		0x0d, 'n', 'e', 'x', 't', '_', 'r', 'e', 'v', 'i', 's', 'i', 'o', 'n', 0x00, 0x01,
	}
	mod.WriteByte(0x07)
	mod.WriteByte(byte(len(exp)))
	mod.Write(exp)
	// Code section (id=10):
	body0 := append([]byte{0x00, 0x41}, lebTag...)
	body0 = append(body0, 0x0b)
	body1 := []byte{0x00, 0x20, 0x00, 0x41, 0x01, 0x6a, 0x0b}
	codeLen := 1 + 1 + len(body0) + 1 + len(body1)
	mod.WriteByte(0x0a)
	mod.WriteByte(byte(codeLen))
	mod.WriteByte(0x02)
	mod.WriteByte(byte(len(body0)))
	mod.Write(body0)
	mod.WriteByte(byte(len(body1)))
	mod.Write(body1)
	return mod.Bytes()
}

// scopeCSS prefixes CSS selectors under [data-fari-scope="<scope>"] for embed mode.
func scopeCSS(css []byte, scope string) []byte {
	src := strings.TrimSpace(string(css))
	if src == "" {
		return nil
	}
	attrSel := fmt.Sprintf(`[data-fari-scope=%q]`, scope)
	var out strings.Builder
	i := 0
	n := len(src)
	var scopeBlock func(endAtClose bool)
	scopeBlock = func(endAtClose bool) {
		for i < n {
			for i < n && (src[i] == ' ' || src[i] == '\t' || src[i] == '\n' || src[i] == '\r') {
				out.WriteByte(src[i])
				i++
			}
			if i >= n {
				break
			}
			if endAtClose && src[i] == '}' {
				out.WriteByte('}')
				i++
				return
			}
			if strings.HasPrefix(src[i:], "/*") {
				end := strings.Index(src[i+2:], "*/")
				if end < 0 {
					out.WriteString(src[i:])
					i = n
					return
				}
				out.WriteString(src[i : i+2+end+2])
				i += 2 + end + 2
				continue
			}
			brace := strings.IndexByte(src[i:], '{')
			if brace < 0 {
				out.WriteString(src[i:])
				i = n
				return
			}
			hdr := strings.TrimSpace(src[i : i+brace])
			i += brace + 1
			if strings.HasPrefix(hdr, "@media") || strings.HasPrefix(hdr, "@supports") {
				out.WriteString(hdr)
				out.WriteString(" {\n")
				scopeBlock(true)
				out.WriteByte('\n')
				continue
			}
			if strings.HasPrefix(hdr, "@") {
				out.WriteString(hdr)
				out.WriteByte('{')
				depth := 1
				for i < n && depth > 0 {
					ch := src[i]
					i++
					out.WriteByte(ch)
					if ch == '{' {
						depth++
					} else if ch == '}' {
						depth--
					}
				}
				continue
			}
			// Scope comma-separated selectors.
			sels := strings.Split(hdr, ",")
			scoped := make([]string, 0, len(sels))
			for _, sel := range sels {
				s := strings.TrimSpace(sel)
				if s == "" {
					continue
				}
				if s == ":root" || s == "body" || s == "html" {
					scoped = append(scoped, attrSel)
				} else if strings.HasPrefix(s, "body ") {
					scoped = append(scoped, attrSel+" "+strings.TrimPrefix(s, "body "))
				} else {
					scoped = append(scoped, attrSel+" "+s)
				}
			}
			out.WriteString(strings.Join(scoped, ", "))
			out.WriteString(" {")
			depth := 1
			for i < n && depth > 0 {
				ch := src[i]
				i++
				out.WriteByte(ch)
				if ch == '{' {
					depth++
				} else if ch == '}' {
					depth--
				}
			}
		}
	}
	scopeBlock(false)
	res := strings.TrimSpace(out.String())
	if res != "" {
		res += "\n"
	}
	return []byte(res)
}

func sha256Base64(data []byte) string {
	sum := sha256.Sum256(data)
	return base64.StdEncoding.EncodeToString(sum[:])
}

func shortHash12(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])[:12]
}

// buildSingleFileSPAHTML emits an offline single-file HTML document with
// SHA-256 CSP <meta> hashes for inline <style> and <script> (no unsafe-inline).
func buildSingleFileSPAHTML(a *app, css, jsCode []byte, contractSHA string) []byte {
	title := htmlEscapeStatic(a.title)
	if len(a.pages) > 0 && a.pages[0].title != "" {
		title = htmlEscapeStatic(a.pages[0].title)
	}
	cssText := string(css)
	jsText := string(jsCode)
	styleCSP := ""
	if len(bytes.TrimSpace(css)) > 0 {
		styleCSP = fmt.Sprintf("style-src 'sha256-%s'; ", sha256Base64(css))
	} else {
		styleCSP = "style-src 'none'; "
	}
	scriptHash := sha256Base64([]byte(jsText))
	csp := fmt.Sprintf("default-src 'none'; %sscript-src 'sha256-%s'; img-src 'self' data:; form-action 'self'; base-uri 'none'", styleCSP, scriptHash)

	var b strings.Builder
	fmt.Fprintf(&b, "<!doctype html><html lang=\"en\"><head><meta charset=\"utf-8\"><meta name=\"viewport\" content=\"width=device-width,initial-scale=1\"><meta http-equiv=\"Content-Security-Policy\" content=\"%s\"><meta name=\"fari-contract\" content=\"%s\"><title>%s</title>",
		htmlEscapeStatic(csp), contractSHA, title)
	if len(bytes.TrimSpace(css)) > 0 {
		b.WriteString("<style>")
		b.WriteString(cssText)
		b.WriteString("</style>")
	}
	b.WriteString("</head><body><noscript>Enable JavaScript to run this offline Fari SPA.</noscript><script>")
	b.WriteString(jsText)
	b.WriteString("</script></body></html>\n")
	return []byte(b.String())
}

func buildWebManifestJSON(a *app, opt CompileWebOptions, prog *Program, scope string) []byte {
	routes := make([]string, len(a.pages))
	for i, pg := range a.pages {
		routes[i] = pg.path
	}
	actions := make([]string, len(a.actions))
	for i, ac := range a.actions {
		actions[i] = ac.path
	}
	stores := make([]string, len(a.stores))
	for i, st := range a.stores {
		stores[i] = st.name
	}
	assets := map[string]string{}
	if prog.ClientJSPath != "" {
		assets["js"] = strings.TrimPrefix(prog.ClientJSPath, "/")
	}
	if prog.CSSPath != "" && len(bytes.TrimSpace(prog.CSS)) > 0 {
		assets["css"] = strings.TrimPrefix(prog.CSSPath, "/")
	}
	if prog.WasmPath != "" {
		assets["wasm"] = strings.TrimPrefix(prog.WasmPath, "/")
	}
	if len(prog.SourceMap) > 0 && prog.ClientJSPath != "" {
		assets["sourcemap"] = strings.TrimPrefix(prog.ClientJSPath, "/") + ".map"
	}
	m := struct {
		Schema         string            `json:"schema"`
		Entry          string            `json:"entry"`
		Mode           string            `json:"mode"`
		Runtime        string            `json:"runtime"`
		ContractSHA256 string            `json:"contract_sha256"`
		SourceSHA256   string            `json:"source_sha256"`
		Package        string            `json:"package,omitempty"`
		Scope          string            `json:"scope,omitempty"`
		Assets         map[string]string `json:"assets,omitempty"`
		Routes         []string          `json:"routes"`
		Actions        []string          `json:"actions"`
		Stores         []string          `json:"stores"`
	}{
		Schema:         "fari.web.manifest/v2",
		Entry:          a.entry,
		Mode:           string(opt.Mode),
		Runtime:        string(opt.Runtime),
		ContractSHA256: prog.ContractSHA256,
		SourceSHA256:   prog.SourceSHA256,
		Package:        prog.EmbedPackage,
		Scope:          scope,
		Assets:         assets,
		Routes:         routes,
		Actions:        actions,
		Stores:         stores,
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	enc.SetIndent("", "  ")
	enc.SetEscapeHTML(false)
	_ = enc.Encode(m)
	return buf.Bytes()
}
