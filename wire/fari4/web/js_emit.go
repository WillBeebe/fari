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

	"github.com/WillBeebe/fari/wire/fari4/web/internal/webw5"
)

type slotDepTracker struct {
	nextBit int
	depKeys map[string]bool
	slots   []reactiveSlot
}

type reactiveSlot struct {
	bit       int
	hk        string
	rhk       string
	kind      string // "text", "flag", "pressed", "current", "when", "each", "href", "action"
	pgIdx     int
	nd        *node
	fl        *flagMod
	deps      []string
	loopVar   string
	loopStore *storeDecl
}

func newSlotTracker() *slotDepTracker {
	return &slotDepTracker{depKeys: map[string]bool{}}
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
	for _, d := range deps {
		t.depKeys[d] = true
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
	var walk func(pgIdx int, pg *pageDecl, ns []*node, inLoop bool, loopRHK *int, loopDeps map[string]bool, formIdx *int)
	walk = func(pgIdx int, pg *pageDecl, ns []*node, inLoop bool, loopRHK *int, loopDeps map[string]bool, formIdx *int) {
		nextRHK := func() string {
			id := fmt.Sprintf("r%d", *loopRHK)
			*loopRHK++
			return id
		}
		for _, nd := range ns {
			switch nd.kind {
			case "container", "a":
				hasHrefInterp := nd.kind == "a" && interpRe.MatchString(nd.href)
				if len(nd.flags) > 0 || nd.ariaCurrent != nil || nd.ariaLive != "" || hasHrefInterp {
					if !inLoop {
						nd.hk = nextHK("c")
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
						if hasHrefInterp {
							deps := map[string]bool{}
							collectTemplateDeps(nd.href, pg, deps)
							tr.addSlot(nd.hk, "href", pgIdx, nd, nil, sortedKeys(deps))
						}
					} else {
						nd.rhk = nextRHK()
						for i := range nd.flags {
							collectCondDeps(nd.flags[i].cond, pg, loopDeps)
						}
						if nd.ariaCurrent != nil {
							collectCondDeps(nd.ariaCurrent, pg, loopDeps)
						}
						if hasHrefInterp {
							collectTemplateDeps(nd.href, pg, loopDeps)
						}
					}
				}
				walk(pgIdx, pg, nd.children, inLoop, loopRHK, loopDeps, formIdx)
			case "leaf", "link":
				hasHrefInterp := nd.kind == "link" && interpRe.MatchString(nd.href)
				if interpRe.MatchString(nd.tmpl) || nd.ariaCurrent != nil || hasHrefInterp {
					if !inLoop {
						nd.hk = nextHK("t")
						if interpRe.MatchString(nd.tmpl) {
							deps := map[string]bool{}
							collectTemplateDeps(nd.tmpl, pg, deps)
							tr.addSlot(nd.hk, "text", pgIdx, nd, nil, sortedKeys(deps))
						}
						if nd.ariaCurrent != nil {
							deps := map[string]bool{}
							collectCondDeps(nd.ariaCurrent, pg, deps)
							tr.addSlot(nd.hk, "current", pgIdx, nd, nil, sortedKeys(deps))
						}
						if hasHrefInterp {
							deps := map[string]bool{}
							collectTemplateDeps(nd.href, pg, deps)
							tr.addSlot(nd.hk, "href", pgIdx, nd, nil, sortedKeys(deps))
						}
					} else {
						nd.rhk = nextRHK()
						if interpRe.MatchString(nd.tmpl) {
							collectTemplateDeps(nd.tmpl, pg, loopDeps)
						}
						if nd.ariaCurrent != nil {
							collectCondDeps(nd.ariaCurrent, pg, loopDeps)
						}
						if hasHrefInterp {
							collectTemplateDeps(nd.href, pg, loopDeps)
						}
					}
				}
			case "text":
				if interpRe.MatchString(nd.tmpl) {
					if !inLoop {
						nd.hk = nextHK("tx")
						deps := map[string]bool{}
						collectTemplateDeps(nd.tmpl, pg, deps)
						tr.addSlot(nd.hk, "text", pgIdx, nd, nil, sortedKeys(deps))
					} else {
						nd.rhk = nextRHK()
						collectTemplateDeps(nd.tmpl, pg, loopDeps)
					}
				}
			case "form":
				*formIdx++
				nd.formIdx = *formIdx
				if !inLoop {
					nd.hk = nextHK("f")
					if interpRe.MatchString(nd.actionPath) {
						deps := map[string]bool{}
						collectTemplateDeps(nd.actionPath, pg, deps)
						tr.addSlot(nd.hk, "action", pgIdx, nd, nil, sortedKeys(deps))
					}
				} else if interpRe.MatchString(nd.actionPath) {
					nd.rhk = nextRHK()
					collectTemplateDeps(nd.actionPath, pg, loopDeps)
				}
				walk(pgIdx, pg, nd.children, inLoop, loopRHK, loopDeps, formIdx)
			case "hidden":
				if inLoop && interpRe.MatchString(nd.tmpl) {
					nd.rhk = nextRHK()
					collectTemplateDeps(nd.tmpl, pg, loopDeps)
				}
			case "submit":
				if len(nd.flags) > 0 || nd.pressed != nil || interpRe.MatchString(nd.aria) {
					if !inLoop {
						nd.hk = nextHK("b")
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
					} else {
						nd.rhk = nextRHK()
						for i := range nd.flags {
							collectCondDeps(nd.flags[i].cond, pg, loopDeps)
						}
						if nd.pressed != nil {
							collectCondDeps(nd.pressed, pg, loopDeps)
						}
						if interpRe.MatchString(nd.aria) {
							collectTemplateDeps(nd.aria, pg, loopDeps)
						}
					}
				}
				walk(pgIdx, pg, nd.children, inLoop, loopRHK, loopDeps, formIdx)
			case "button":
				if interpRe.MatchString(nd.tmpl) {
					if !inLoop {
						nd.hk = nextHK("btn")
						deps := map[string]bool{}
						collectTemplateDeps(nd.tmpl, pg, deps)
						tr.addSlot(nd.hk, "text", pgIdx, nd, nil, sortedKeys(deps))
					} else {
						nd.rhk = nextRHK()
						collectTemplateDeps(nd.tmpl, pg, loopDeps)
					}
				}
			case "when":
				if !inLoop {
					nd.hk = nextHK("w")
					deps := map[string]bool{}
					collectCondDeps(nd.cond, pg, deps)
					tr.addSlot(nd.hk, "when", pgIdx, nd, nil, sortedKeys(deps))
				} else {
					nd.rhk = nextRHK()
					collectCondDeps(nd.cond, pg, loopDeps)
				}
				walk(pgIdx, pg, nd.children, inLoop, loopRHK, loopDeps, formIdx)
				walk(pgIdx, pg, nd.elseNodes, inLoop, loopRHK, loopDeps, formIdx)
			case "each":
				if !inLoop {
					nd.hk = nextHK("e")
					subRHK := 0
					subDeps := map[string]bool{"store_" + nd.loopStore.name: true}
					walk(pgIdx, pg, nd.children, true, &subRHK, subDeps, formIdx)
					tr.addSlot(nd.hk, "each", pgIdx, nd, nil, sortedKeys(subDeps))
				} else {
					walk(pgIdx, pg, nd.children, true, loopRHK, loopDeps, formIdx)
				}
			case "input":
				if nd.checked != nil {
					if !inLoop {
						nd.hk = nextHK("chk")
						deps := map[string]bool{}
						collectCondDeps(nd.checked, pg, deps)
						tr.addSlot(nd.hk, "checked", pgIdx, nd, nil, sortedKeys(deps))
					} else {
						nd.rhk = nextRHK()
						collectCondDeps(nd.checked, pg, loopDeps)
					}
				}
			case "select":
				hasSelected := false
				for _, opt := range nd.options {
					if opt.selected != nil {
						hasSelected = true
						break
					}
				}
				if hasSelected {
					if !inLoop {
						nd.hk = nextHK("sel")
						deps := map[string]bool{}
						for _, opt := range nd.options {
							if opt.selected != nil {
								collectCondDeps(opt.selected, pg, deps)
							}
						}
						tr.addSlot(nd.hk, "selected", pgIdx, nd, nil, sortedKeys(deps))
					} else {
						nd.rhk = nextRHK()
						for _, opt := range nd.options {
							if opt.selected != nil {
								collectCondDeps(opt.selected, pg, loopDeps)
							}
						}
					}
				}
			}
		}
	}
	formIdx := 0
	for i, pg := range a.pages {
		walk(i, pg, pg.nodes, false, nil, nil, &formIdx)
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
	if w5ValidUTF8Cap(s, 2048) {
		if res, err := webw5.TryJsSafeQuoteUtf8(s); err == nil && res.Ok {
			return string(res.Out)
		}
	}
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

func eachRowNeedsWrapper(nd *node) bool {
	if len(nd.children) == 1 && w5ValidUTF8Cap(nd.children[0].kind, 64) {
		if need, err := webw5.TryEachRowWrapperNeeded(1, nd.children[0].kind); err == nil {
			return need
		}
	}
	if len(nd.children) != 1 {
		return true
	}
	switch nd.children[0].kind {
	case "container", "leaf", "link", "a", "form", "submit", "button", "svg":
		return false
	default:
		return true
	}
}

func emitWebClientJS(a *app, tr *slotDepTracker, opt CompileWebOptions, contractSHA, sourceSHA, wasmPath string, wasmBytes []byte, embedScope string) (code []byte, sourceMap []byte) {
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
	w("%sconst FARI_SCOPE = %s;", exp, jsSafeQuote(embedScope))
	w("%sconst SOURCE_SHA256 = %s;", exp, jsSafeQuote(sourceSHA))
	w("%sconst FARI_CONTRACT_SHA256 = %s;", exp, jsSafeQuote(contractSHA))
	if wasmPath != "" {
		w("%sconst FARI_WASM_PATH = %s;", exp, jsSafeQuote(wasmPath))
	} else {
		w("%sconst FARI_WASM_PATH = \"\";", exp)
	}
	wasmB64 := ""
	if opt.Mode == ModeSPA && len(wasmBytes) > 0 {
		wasmB64 = base64.StdEncoding.EncodeToString(wasmBytes)
		w("%sconst FARI_WASM_B64 = %s;", exp, jsSafeQuote(wasmB64))
	} else {
		w("%sconst FARI_WASM_B64 = \"\";", exp)
	}
	w("")

	// Emit DOM/SVG/prefix helpers.
	w("const _SVG_NS = 'http://www.w3.org/2000/svg';")
	w("function _mkEl(tag, isSvg) {")
	w("  return (isSvg && typeof document.createElementNS === 'function') ? document.createElementNS(_SVG_NS, tag) : document.createElement(tag);")
	w("}")
	w("function _setClass(el, cls) {")
	w("  if (!cls || !el) return;")
	w("  if (typeof el.setAttribute === 'function') el.setAttribute('class', cls);")
	w("  if (typeof el.className === 'string') el.className = cls;")
	w("}")
	w("function _withPrefix(ctx, path) {")
	w("  const p = (ctx && ctx.prefix) ? String(ctx.prefix) : '';")
	w("  if (!p || !path || path.charCodeAt(0) !== 47) return path;")
	w("  return p + path;")
	w("}")
	w("function _collectRowAnchors(root) {")
	w("  const m = new Map();")
	w("  if (!root) return m;")
	w("  if (typeof root.getAttribute === 'function') { const k = root.getAttribute('data-fari-rhk'); if (k) m.set(k, root); }")
	w("  if (typeof root.querySelectorAll === 'function') {")
	w("    const els = root.querySelectorAll('[data-fari-rhk]');")
	w("    for (let i = 0; i < els.length; i++) { const k = els[i].getAttribute('data-fari-rhk'); if (k) m.set(k, els[i]); }")
	w("  }")
	w("  return m;")
	w("}")
	w("function _findFormOrLink(target, attr, stopAt) {")
	w("  if (!target) return null;")
	w("  if (typeof target.closest === 'function') return target.closest('[' + attr + ']');")
	w("  let cur = target;")
	w("  while (cur) {")
	w("    if (typeof cur.getAttribute === 'function' && cur.getAttribute(attr) !== null) return cur;")
	w("    if (cur === stopAt) break;")
	w("    cur = cur.parentNode;")
	w("  }")
	w("  return null;")
	w("}")
	w("function _readFormParams(form) {")
	w("  const params = Object.create(null);")
	w("  if (typeof FormData !== 'undefined') {")
	w("    const fd = new FormData(form);")
	w("    for (const [k, v] of fd.entries()) params[k] = String(v);")
	w("    return params;")
	w("  }")
	w("  if (typeof form.querySelectorAll === 'function') {")
	w("    const fields = form.querySelectorAll('input, select, textarea');")
	w("    for (let i = 0; i < fields.length; i++) {")
	w("      const f = fields[i];")
	w("      const n = f.getAttribute ? f.getAttribute('name') : f.name;")
	w("      if (!n) continue;")
	w("      const ty = f.getAttribute ? f.getAttribute('type') : f.type;")
	w("      if ((ty === 'checkbox' || ty === 'radio') && !f.checked) continue;")
	w("      params[n] = String(f.value !== undefined ? f.value : (f.getAttribute ? (f.getAttribute('value') || '') : ''));")
	w("    }")
	w("  }")
	w("  return params;")
	w("}")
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
	depKeys := sortedKeys(tr.depKeys)
	for _, k := range depKeys {
		words := make([]string, wordCount)
		for wi := 0; wi < wordCount; wi++ {
			var word uint32
			for _, sl := range tr.slots {
				if (sl.bit>>5) == wi && slices.Contains(sl.deps, k) {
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
	w("  if (!prevCtx || (prevCtx.route || '/') !== (nextCtx.route || '/') || prevCtx.params !== nextCtx.params) { mask.fill(0xffffffff); return mask; }")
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
	w("  const qKeys = new Set([...Object.keys(pq), ...Object.keys(nq)]);")
	w("  for (const qk of qKeys) {")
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
		if sl.kind == "when" {
			w("    const thenEl = anchors.get(%s);", jsSafeQuote(sl.hk+"_then"))
			w("    const elseEl = anchors.get(%s);", jsSafeQuote(sl.hk+"_else"))
			w("    if (thenEl || elseEl) {")
			w("      const show = Boolean(%s);", jsCondExpr(sl.nd.cond, pg, ""))
			w("      if (thenEl) thenEl.hidden = !show;")
			w("      if (elseEl) elseEl.hidden = show;")
			w("      updated++;")
			w("    }")
		} else {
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
			case "href":
				w("      el.setAttribute('href', _withPrefix(ctx, %s));", jsHrefTemplateExpr(sl.nd.href, pg, ""))
				w("      updated++;")
			case "action":
				w("      const act = %s;", jsHrefTemplateExpr(sl.nd.actionPath, pg, ""))
				w("      el.setAttribute('action', _withPrefix(ctx, act));")
				w("      el.setAttribute('data-fari-action', act);")
				w("      updated++;")
			case "checked":
				w("      { const on = Boolean(%s); el.checked = on; if (on) el.setAttribute('checked', ''); else el.removeAttribute('checked'); }", jsCondExpr(sl.nd.checked, pg, ""))
				w("      updated++;")
			case "selected":
				w("      { const optsEl = el.options || el.children || [];")
				for oi, opt := range sl.nd.options {
					if opt.selected != nil {
						w("        if (optsEl[%d]) { const on = Boolean(%s); optsEl[%d].selected = on; if (on) { optsEl[%d].setAttribute('selected', ''); el.value = %s; } else optsEl[%d].removeAttribute('selected'); }",
							oi, jsCondExpr(opt.selected, pg, ""), oi, oi, jsSafeQuote(opt.val), oi)
					}
				}
				w("      }")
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
		}
		w("  }")
	}
	w("  return updated;")
	w("}")
	w("")

	// Emit keyed row builders/hydrators/updaters for each `each` block (zero innerHTML!).
	for _, sl := range tr.slots {
		if sl.kind != "each" {
			continue
		}
		pg := a.pages[sl.pgIdx]
		nd := sl.nd
		needsWrap := eachRowNeedsWrapper(nd)
		w("function _buildRow_%s(row, ctx, opts) {", sl.hk)
		w("  const updaters = [];")
		if needsWrap {
			w("  const root = _buildNodes_%s(row, ctx, opts, updaters);", sl.hk)
		} else {
			w("  const frag = _buildNodes_%s(row, ctx, opts, updaters);", sl.hk)
			w("  const root = frag.firstChild || frag;")
		}
		w("  if (root && typeof root.setAttribute === 'function') root.setAttribute('data-fari-key', String(row.id));")
		w("  return { node: root, row, _updaters: updaters };")
		w("}")
		w("function _hydrateRow_%s(rec, ctx) {", sl.hk)
		w("  const rmap = _collectRowAnchors(rec.node);")
		w("  const updaters = [];")
		emitJSRowHydrate(&b, nd.children, pg, nd.loopVar)
		w("  rec._updaters = updaters;")
		w("}")
		w("function _updateRow_%s(rec, row, ctx) {", sl.hk)
		w("  if (rec._ssr) {")
		w("    _hydrateRow_%s(rec, ctx);", sl.hk)
		w("    rec._ssr = false;")
		w("  }")
		w("  rec.row = row;")
		w("  if (rec._updaters) { for (let i = 0; i < rec._updaters.length; i++) rec._updaters[i](row, ctx); }")
		w("}")
		w("function _buildNodes_%s(row, ctx, opts, updaters) {", sl.hk)
		if needsWrap {
			w("  const root = _mkEl('div', false);")
		} else {
			w("  const root = document.createDocumentFragment();")
		}
		rowSeq := 0
		emitJSNodeTree(&b, nd.children, pg, nd.loopVar, "root", &rowSeq, true)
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
	w("  const qIdx = String(actionPath || '').indexOf('?');")
	w("  const cleanPath = qIdx >= 0 ? String(actionPath).slice(0, qIdx) : String(actionPath || '');")
	w("  const segs = cleanPath.length > 1 ? cleanPath.slice(1).split('/') : [];")
	w("  let matchedAct = -1;")
	w("  const matchedRP = Object.create(null);")
	w("  switch (cleanPath) {")
	for idx, ac := range a.actions {
		if !ac.isDynamic {
			w("    case %s: matchedAct = %d; break;", jsSafeQuote(ac.path), idx)
		} else {
			w("    case %s: matchedAct = %d; Object.assign(matchedRP, rparams); break;", jsSafeQuote(ac.path), idx)
		}
	}
	w("  }")
	hasDynAct := false
	for _, ac := range a.actions {
		if ac.isDynamic {
			hasDynAct = true
			break
		}
	}
	if hasDynAct {
		w("  if (matchedAct < 0 && cleanPath.length > 1) {")
		for idx, ac := range a.actions {
			if !ac.isDynamic {
				continue
			}
			w("    if (matchedAct < 0) {")
			emitJSDynActionMatch(&b, idx, ac)
			w("    }")
		}
		w("  }")
	}
	w("  switch (matchedAct) {")
	for idx, ac := range a.actions {
		w("    case %d: {", idx)
		for _, rp := range ac.routeParams {
			vn := "p_" + rp.name
			rn := jsSafeQuote(rp.name)
			w("      const raw_%s = (matchedRP[%s] !== undefined ? String(matchedRP[%s]) : (rparams[%s] !== undefined ? String(rparams[%s]) : '')).trim();", rp.name, rn, rn, rn, rn)
			switch rp.kind {
			case "range":
				w("      const %s = Number(raw_%s);", vn, rp.name)
				w("      if (!/^-?\\d+$/.test(raw_%s) || !Number.isSafeInteger(%s) || %s < %d || %s > %d) return { ok: false, status: 404, message: 'Invalid route parameter' };", rp.name, vn, vn, rp.minVal, vn, rp.maxVal)
			case "int":
				w("      const %s = Number(raw_%s);", vn, rp.name)
				w("      if (!/^-?\\d+$/.test(raw_%s) || !Number.isSafeInteger(%s)) return { ok: false, status: 404, message: 'Invalid route parameter' };", rp.name, vn)
			case "choice":
				w("      const %s = raw_%s;", vn, rp.name)
				w("      if (![%s].includes(%s)) return { ok: false, status: 404, message: 'Invalid route parameter' };", quoteJoin(rp.choices), vn)
			default:
				w("      const %s = raw_%s;", vn, rp.name)
				w("      if (%s.length < %d || %s.length > %d) return { ok: false, status: 404, message: 'Invalid route parameter' };", vn, rp.minVal, vn, rp.maxVal)
			}
		}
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
				w("      if (!/^-?\\d+$/.test(raw_%s) || !Number.isSafeInteger(%s)) errs[%s] = 'expected integer';", pd.name, vn, pn)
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
				if pd.hasNumBounds {
					w("      else if (num_%s < %s || num_%s > %s) errs[%s] = 'out of range';", pd.name, strconv.FormatFloat(pd.minNum, 'g', -1, 64), pd.name, strconv.FormatFloat(pd.maxNum, 'g', -1, 64), pn)
				}
			default:
				w("      const %s = raw_%s;", vn, pd.name)
				w("      if (%s.length < %d || %s.length > %d) errs[%s] = 'length must be %d..%d';", vn, pd.minLen, vn, pd.maxLen, pn, pd.minLen, pd.maxLen)
			}
		}
		w("      if (Object.keys(errs).length > 0) return { ok: false, status: 422, message: 'Validation failed', errors: errs };")
		for _, st := range ac.stmts {
			emitJSActionStmt(&b, st)
		}
		w("      return { ok: true, status: 200, state: { state: nextState, stores: nextStores, nextIds }, redirect: %s };", emitJSRedirectExpr(ac.redirect))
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
	w("        if (typeof errEl.setAttribute === 'function') errEl.setAttribute('id', errId);")
	w("        errEl.className = 'fari-error';")
	w("        errEl.setAttribute('role', 'alert');")
	w("        errEl.setAttribute('aria-live', 'polite');")
	w("        f.parentNode.insertBefore(errEl, f.nextSibling);")
	w("      }")
	w("      if (errEl) errEl.textContent = String(errMsg);")
	w("    } else {")
	w("      f.removeAttribute('aria-invalid');")
	w("      const errId = f.getAttribute('data-fari-errid') || ('err_' + name);")
	w("      if (f.getAttribute('aria-describedby') === errId) f.removeAttribute('aria-describedby');")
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
	w("    const parts = [];")
	w("    for (const k of Object.keys(params)) parts.push(encodeURIComponent(k) + '=' + encodeURIComponent(String(params[k])));")
	w("    const resp = await fetchFn(actionPath, {")
	w("      method: 'POST',")
	w("      headers: {")
	w("        'Accept': 'application/vnd.fari.v2+json',")
	w("        'Content-Type': 'application/x-www-form-urlencoded',")
	w("        'X-Fari-Revision': String(meta.revision || 1),")
	w("        'Idempotency-Key': String(meta.idempotencyKey || ''),")
	w("      },")
	w("      body: parts.join('&'),")
	w("      signal: meta.signal,")
	w("    });")
	w("    const text = await resp.text();")
	w("    let data = Object.create(null);")
	w("    if (text) { try { data = parseStrictJSON(text); } catch { data = Object.create(null); } }")
	w("    return Object.assign(Object.create(null), data, { status: resp.status, ok: resp.ok });")
	w("  };")
	w("}")
	w("")

	w("function _currentURL(ctx) {")
	w("  if (typeof location !== 'undefined' && location && typeof location.pathname === 'string') {")
	w("    return (location.pathname || '/') + (location.search || '');")
	w("  }")
	w("  if (ctx && ctx.url) return String(ctx.url);")
	w("  return (ctx && ctx.prefix ? String(ctx.prefix) : '') + ((ctx && ctx.route) || '/');")
	w("}")
	w("")
	// Emit delegated submit helper shared by hydrate and SPA.
	w("function _bindDelegatedSubmit(root, store, onSuccess, allowNativeFallback = true) {")
	w("  if (!root || typeof root.addEventListener !== 'function') return;")
	w("  root.addEventListener('submit', async (ev) => {")
	w("    const form = _findFormOrLink(ev && ev.target, 'data-fari-action', root);")
	w("    if (!form) return;")
	w("    if (ev && typeof ev.preventDefault === 'function') ev.preventDefault();")
	w("    const actionPath = form.getAttribute('action') || form.getAttribute('data-fari-action');")
	w("    const params = _readFormParams(form);")
	w("    const btn = typeof form.querySelector === 'function' ? form.querySelector('button[type=submit]') : null;")
	w("    if (btn) btn.setAttribute('aria-busy', 'true');")
	w("    let fallback = false;")
	w("    try {")
	w("      const res = await store.submitAction(actionPath, params, { retryOn409: true });")
	w("      if (res.skipped) return;")
	w("      if (res.status === 422) {")
	w("        _applyFieldErrors(form, res.errors);")
	w("      } else if (res.status === 409) {")
	w("        // Leave inline on conflict (409) after retries.")
	w("      } else if (res.ok) {")
	w("        _applyFieldErrors(form, null);")
	w("        if (form.reset && !(form.dataset && form.dataset.fariKeep)) form.reset();")
	w("        if (typeof onSuccess === 'function') onSuccess(res, form);")
	w("      } else {")
	w("        fallback = true;")
	w("      }")
	w("    } catch {")
	w("      fallback = true;")
	w("    } finally {")
	w("      if (btn) btn.removeAttribute('aria-busy');")
	w("    }")
	w("    if (fallback && allowNativeFallback && typeof form.submit === 'function') {")
	w("      form.submit();")
	w("    }")
	w("  });")
	w("}")
	w("")

	// Emit hydrate(root, opts) entrypoint.
	w("%sfunction hydrate(root = (typeof document !== 'undefined' ? document : null), opts = {}) {", exp)
	w("  const chk = checkHydrationContract(FARI_CONTRACT_SHA256, root);")
	w("  if (!chk.ok) {")
	w("    return Object.freeze({ hydrated: false, reason: chk.reason, elapsedMs: chk.elapsedMs });")
	w("  }")
	w("  const payload = chk.payload;")
	w("  const initial = { state: payload.state || defaultState().state, stores: payload.stores || defaultState().stores, nextIds: Object.create(null) };")
	w("  for (const sn of Object.keys(initial.stores)) {")
	w("    let maxId = 0;")
	w("    const rows = initial.stores[sn] || [];")
	w("    for (let i = 0; i < rows.length; i++) {")
	w("      if (typeof rows[i].id === 'number' && rows[i].id > maxId) maxId = rows[i].id;")
	w("    }")
	w("    initial.nextIds[sn] = maxId + 1;")
	w("  }")
	w("  const store = new MachineStore(initial, { revision: payload.revision || 1, transport: opts.transport || createFetchTransport(opts.fetch), wasm: opts.wasm || null });")
	if wasmPath != "" {
		w("  if (!store._wasm && typeof WebAssembly !== 'undefined' && typeof fetch === 'function') {")
		w("    initWasm(opts.wasmUrl || payload.wasmPath || FARI_WASM_PATH).then((ex) => { if (ex) store._wasm = ex; }).catch(() => null);")
		w("  }")
	}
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
	w("  let prevCtx = { state: initial.state, stores: initial.stores, query: payload.query || Object.create(null), route: payload.route || '/', url: payload.url || '', params: payload.params || Object.create(null), prefix: payload.prefix || '' };")
	w("  store.subscribe((nextSnap) => {")
	w("    const nextCtx = { state: nextSnap.state, stores: nextSnap.stores, query: prevCtx.query, route: prevCtx.route, url: prevCtx.url, params: prevCtx.params, prefix: prevCtx.prefix };")
	w("    const mask = computeDirtyMask(prevCtx, nextCtx);")
	w("    applyDirtyMask(mask, nextCtx, anchors, opts);")
	w("    prevCtx = nextCtx;")
	w("  });")
	w("  _bindDelegatedSubmit(root, store, (res) => {")
	w("    if (res.redirect) {")
	w("      const target = String(res.redirect);")
	w("      const cur = _currentURL(prevCtx);")
	w("      if (target !== cur && target.charCodeAt(0) === 47 && !target.startsWith('//')) {")
	w("        if (typeof opts.navigate === 'function') {")
	w("          opts.navigate(target);")
	w("        } else if (typeof location !== 'undefined' && location && typeof location.assign === 'function') {")
	w("          location.assign(target);")
	w("        } else if (typeof location !== 'undefined' && location && 'href' in location) {")
	w("          location.href = target;")
	w("        }")
	w("      }")
	w("    }")
	w("  }, opts.allowNativeFallback !== false);")
	w("  return Object.freeze({ hydrated: true, store, contract: FARI_CONTRACT_SHA256, elapsedMs: chk.elapsedMs, anchors });")
	w("}")
	w("")

	// Emit SPA route matcher & query parser.
	w("function _parseSearch(searchStr) {")
	w("  const m = Object.create(null);")
	w("  let s = String(searchStr || '');")
	w("  if (s.charCodeAt(0) === 63) s = s.slice(1);")
	w("  if (!s) return m;")
	w("  const pairs = s.split('&');")
	w("  for (let i = 0; i < pairs.length; i++) {")
	w("    const p = pairs[i];")
	w("    if (!p) continue;")
	w("    const eq = p.indexOf('=');")
	w("    const rk = eq >= 0 ? p.slice(0, eq) : p;")
	w("    const rv = eq >= 0 ? p.slice(eq + 1) : '';")
	w("    let k = rk, v = rv;")
	w("    try { k = decodeURIComponent(rk.replace(/\\+/g, ' ')); v = decodeURIComponent(rv.replace(/\\+/g, ' ')); } catch {}")
	w("    if (k && k !== '__proto__' && k !== 'constructor' && k !== 'prototype') m[k] = v;")
	w("  }")
	w("  return m;")
	w("}")
	w("function _parseSPAQuery(pageIdx, searchStr) {")
	w("  const out = Object.create(null);")
	w("  const raw = _parseSearch(searchStr);")
	w("  switch (pageIdx) {")
	for i, pg := range a.pages {
		w("    case %d: {", i)
		for _, qd := range pg.queries {
			qn := jsSafeQuote(qd.name)
			switch qd.ty {
			case tyInt:
				w("      let q_%s = %s;", qd.name, qd.defVal)
				w("      if (_HAS_OWN.call(raw, %s)) {", qn)
				w("        const rv = raw[%s].trim();", qn)
				w("        const nv = Number(rv);")
				if qd.hasRange {
					w("        if (/^-?\\d+$/.test(rv) && Number.isSafeInteger(nv) && nv >= %d && nv <= %d) q_%s = nv;", qd.minVal, qd.maxVal, qd.name)
				} else {
					w("        if (/^-?\\d+$/.test(rv) && Number.isSafeInteger(nv)) q_%s = nv;", qd.name)
				}
				w("      }")
				w("      out[%s] = q_%s;", qn, qd.name)
			case tyBool:
				w("      let q_%s = %s;", qd.name, qd.defVal)
				w("      if (_HAS_OWN.call(raw, %s)) { const rv = raw[%s]; if (rv === 'true' || rv === '1') q_%s = true; else if (rv === 'false' || rv === '0') q_%s = false; }", qn, qn, qd.name, qd.name)
				w("      out[%s] = q_%s;", qn, qd.name)
			default:
				w("      const rv_%s = _HAS_OWN.call(raw, %s) ? raw[%s] : '';", qd.name, qn, qn)
				w("      out[%s] = [%s].includes(rv_%s) ? rv_%s : %s;", qn, quoteJoin(qd.choices), qd.name, qd.name, jsSafeQuote(qd.defVal))
			}
		}
		w("      break;")
		w("    }")
	}
	w("  }")
	w("  return out;")
	w("}")
	w("")
	w("function _matchSPAPage(urlStr) {")
	w("  const s = String(urlStr || '/');")
	w("  const qi = s.indexOf('?');")
	w("  const path = qi >= 0 ? (s.slice(0, qi) || '/') : (s || '/');")
	w("  const search = qi >= 0 ? s.slice(qi) : '';")
	w("  const params = Object.create(null);")
	w("  switch (path) {")
	for i, pg := range a.pages {
		if !pg.isDynamic {
			w("    case %s: return { pageIdx: %d, route: %s, params, query: _parseSPAQuery(%d, search) };", jsSafeQuote(pg.path), i, jsSafeQuote(pg.path), i)
		}
	}
	w("  }")
	hasDynPg := false
	for _, pg := range a.pages {
		if pg.isDynamic {
			hasDynPg = true
			break
		}
	}
	if hasDynPg {
		w("  if (path.length > 1) {")
		w("    const segs = path.slice(1).split('/');")
		for i, pg := range a.pages {
			if !pg.isDynamic {
				continue
			}
			emitJSDynPageMatch(&b, i, pg)
		}
		w("  }")
	}
	w("  return { pageIdx: 0, route: %s, params, query: _parseSPAQuery(0, search) };", jsSafeQuote(a.pages[0].path))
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
	w("    wasm: opts.wasm || null,")
	w("    transport: async (actionPath, params) => applyLocalAction(store.getSnapshot(), actionPath, params, opts.routeParams),")
	w("  });")
	if wasmPath != "" || wasmB64 != "" {
		w("  if (!store._wasm && typeof WebAssembly !== 'undefined' && (FARI_WASM_B64 || typeof fetch === 'function')) {")
		w("    initWasm(opts.wasmUrl || FARI_WASM_PATH).then((ex) => { if (ex) store._wasm = ex; }).catch(() => null);")
		w("  }")
	}
	w("  const initURL = opts.url || (typeof location !== 'undefined' && location.protocol !== 'file:' ? (location.pathname + location.search) : '/');")
	w("  let matched = _matchSPAPage(initURL);")
	w("  if (opts.query) Object.assign(matched.query, opts.query);")
	w("  if (opts.routeParams) Object.assign(matched.params, opts.routeParams);")
	w("  let prevCtx = { state: store.getSnapshot().state, stores: store.getSnapshot().stores, query: matched.query, route: matched.route, params: matched.params, pageIdx: matched.pageIdx };")
	w("  const anchors = new Map();")
	w("  let shell = null;")
	w("  function renderCurrent() {")
	w("    if (!shell) return;")
	w("    shell.textContent = '';")
	w("    anchors.clear();")
	w("    const fn = _SPA_PAGES[prevCtx.pageIdx] || _SPA_PAGES[0];")
	w("    if (fn) fn(shell, prevCtx, store, anchors);")
	w("  }")
	w("  function navigate(urlStr, push = true) {")
	w("    const nextM = _matchSPAPage(urlStr);")
	w("    const snap = store.getSnapshot();")
	w("    prevCtx = { state: snap.state, stores: snap.stores, query: nextM.query, route: nextM.route, params: nextM.params, pageIdx: nextM.pageIdx };")
	w("    if (push) { try { if (typeof location !== 'undefined' && location.protocol !== 'file:' && typeof history !== 'undefined' && typeof history.pushState === 'function') history.pushState(null, '', urlStr); } catch {} }")
	w("    renderCurrent();")
	w("    return prevCtx;")
	w("  }")
	w("  if (root && typeof document !== 'undefined') {")
	w("    root.textContent = '';")
	w("    shell = document.createElement('div');")
	w("    shell.setAttribute('data-fari-spa', FARI_ENTRY);")
	w("    renderCurrent();")
	w("    root.appendChild(shell);")
	w("    store.subscribe((nextSnap) => {")
	w("      const nextCtx = { state: nextSnap.state, stores: nextSnap.stores, query: prevCtx.query, route: prevCtx.route, params: prevCtx.params, pageIdx: prevCtx.pageIdx };")
	w("      const mask = computeDirtyMask(prevCtx, nextCtx);")
	w("      applyDirtyMask(mask, nextCtx, anchors, opts);")
	w("      prevCtx = nextCtx;")
	w("    });")
	w("    _bindDelegatedSubmit(shell, store, (res) => {")
	w("      if (res.redirect) {")
	w("        const nextM = _matchSPAPage(res.redirect);")
	w("        if (nextM.pageIdx !== prevCtx.pageIdx || JSON.stringify(nextM.query) !== JSON.stringify(prevCtx.query) || JSON.stringify(nextM.params) !== JSON.stringify(prevCtx.params)) {")
	w("          navigate(res.redirect);")
	w("        }")
	w("      }")
	w("    }, false);")
	w("    shell.addEventListener('click', (ev) => {")
	w("      const link = _findFormOrLink(ev && ev.target, 'href', shell);")
	w("      if (!link) return;")
	w("      const href = link.getAttribute('href');")
	w("      if (!href || href.charCodeAt(0) !== 47 || href.startsWith('//')) return;")
	w("      if (ev && typeof ev.preventDefault === 'function') ev.preventDefault();")
	w("      navigate(href);")
	w("    });")
	w("  }")
	w("  return Object.freeze({ store, navigate, getContext: () => prevCtx, contract: FARI_CONTRACT_SHA256 });")
	w("}")
	w("")
	for i, pg := range a.pages {
		w("function _renderSPAPage%d(parent, ctx, store, anchors) {", i)
		spaSeq := 0
		emitJSNodeTree(&b, pg.nodes, pg, "", "parent", &spaSeq, false)
		w("}")
		w("")
	}
	w("const _SPA_PAGES = [%s];", func() string {
		names := make([]string, len(a.pages))
		for i := range a.pages {
			names[i] = fmt.Sprintf("_renderSPAPage%d", i)
		}
		return strings.Join(names, ", ")
	}())
	w("")

	if wasmPath != "" || wasmB64 != "" {
		w("%sasync function initWasm(url = FARI_WASM_PATH) {", exp)
		w("  if (typeof WebAssembly === 'undefined') return null;")
		w("  let bytes = null;")
		w("  if (FARI_WASM_B64 && (!url || url === FARI_WASM_PATH) && typeof atob === 'function') {")
		w("    const raw = atob(FARI_WASM_B64);")
		w("    const u8 = new Uint8Array(raw.length);")
		w("    for (let i = 0; i < raw.length; i++) u8[i] = raw.charCodeAt(i);")
		w("    bytes = u8.buffer;")
		w("  } else {")
		w("    if (!url || typeof fetch === 'undefined') return null;")
		w("    const resp = await fetch(url);")
		w("    bytes = await resp.arrayBuffer();")
		w("  }")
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
		w("    FARI_TARGET, FARI_MODE, FARI_RUNTIME, FARI_ENTRY, FARI_SCOPE, SOURCE_SHA256, FARI_CONTRACT_SHA256,")
		w("    FariWebError, parseStrictJSON, sanitizePlainObject, computeLIS, reconcileKeyedList,")
		w("    createDirtyMask, markDirtyBit, hasDirtyBit, orDirtyMask, GestureGuard, MachineStore,")
		w("    defaultState, computeDirtyMask, applyDirtyMask, applyLocalAction, loadBoundedStorage, checkHydrationContract, hydrate, mountSPA,")
		w("  });")
		w("})(typeof globalThis !== 'undefined' ? globalThis : this);")
	} else {
		w("if (typeof globalThis !== 'undefined' && !globalThis.__FARI_NO_AUTO__ && typeof document !== 'undefined') {")
		w("  const _autoStart = () => {")
		w("    if (FARI_MODE === 'spa') {")
		w("      if (document.body) mountSPA(document.body);")
		w("    } else {")
		w("      const scopeEl = (FARI_SCOPE && typeof document.querySelector === 'function') ? document.querySelector('[data-fari-scope=\"' + FARI_SCOPE + '\"]') : null;")
		w("      const targetRoot = scopeEl || document;")
		w("      if (scopeEl || (typeof document.getElementById === 'function' && document.getElementById('__fari_state'))) {")
		w("        hydrate(targetRoot);")
		w("      }")
		w("    }")
		w("  };")
		w("  if (document.readyState === 'loading' && typeof document.addEventListener === 'function') {")
		w("    document.addEventListener('DOMContentLoaded', _autoStart, { once: true });")
		w("  } else {")
		w("    _autoStart();")
		w("  }")
		w("}")
	}

	rawCode := []byte(b.String())
	var sm []byte
	if opt.SourceMap {
		srcName := opt.SourceFile
		if srcName == "" {
			srcName = a.entry + ".fari"
		}
		sm = buildWebSourceMapV3(srcName, rawCode)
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

func jsHrefTemplateExpr(tmpl string, pg *pageDecl, loopVar string) string {
	var parts []string
	last := 0
	for _, loc := range interpRe.FindAllStringSubmatchIndex(tmpl, -1) {
		if loc[0] > last {
			parts = append(parts, jsSafeQuote(tmpl[last:loc[0]]))
		}
		toks, _ := tokenizeLine(tmpl[loc[2]:loc[3]])
		parts = append(parts, "encodeURIComponent(String("+jsInterpExpr(toks, pg, loopVar)+"))")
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

func emitJSDynRouteSegs(b *strings.Builder, segs []string, rparams []*routeParam, targetVar string, onMatch string) {
	w := func(f string, args ...any) { fmt.Fprintf(b, "    "+f+"\n", args...) }
	paramByIdx := map[int]*routeParam{}
	for _, rp := range rparams {
		paramByIdx[rp.index] = rp
	}
	conds := []string{fmt.Sprintf("segs.length === %d", len(segs))}
	for idx, s := range segs {
		if !strings.HasPrefix(s, ":") {
			conds = append(conds, fmt.Sprintf("segs[%d] === %s", idx, jsSafeQuote(s)))
		}
	}
	w("if (%s) {", strings.Join(conds, " && "))
	w("  let ok = true;")
	for idx := range segs {
		rp := paramByIdx[idx]
		if rp == nil {
			continue
		}
		seg := fmt.Sprintf("segs[%d]", idx)
		switch rp.kind {
		case "int":
			w("  if (!/^-?\\d+$/.test(%s) || !Number.isSafeInteger(Number(%s))) ok = false;", seg, seg)
		case "range":
			w("  { const nv = Number(%s); if (!/^-?\\d+$/.test(%s) || !Number.isSafeInteger(nv) || nv < %d || nv > %d) ok = false; }", seg, seg, rp.minVal, rp.maxVal)
		case "choice":
			w("  if (![%s].includes(%s)) ok = false;", quoteJoin(rp.choices), seg)
		default:
			w("  if (%s.length < %d || %s.length > %d) ok = false;", seg, rp.minVal, seg, rp.maxVal)
		}
	}
	w("  if (ok) {")
	for idx := range segs {
		rp := paramByIdx[idx]
		if rp == nil {
			continue
		}
		if rp.ty == tyInt {
			w("    %s[%s] = Number(segs[%d]);", targetVar, jsSafeQuote(rp.name), idx)
		} else {
			w("    %s[%s] = segs[%d];", targetVar, jsSafeQuote(rp.name), idx)
		}
	}
	w("    %s", onMatch)
	w("  }")
	w("}")
}

func emitJSDynActionMatch(b *strings.Builder, idx int, ac *actionDecl) {
	emitJSDynRouteSegs(b, ac.segments, ac.routeParams, "matchedRP", fmt.Sprintf("matchedAct = %d;", idx))
	// Wrap inside `if (matchedAct < 0)` implicitly by guarding in the caller or checking matchedAct < 0:
}

func emitJSDynPageMatch(b *strings.Builder, idx int, pg *pageDecl) {
	emitJSDynRouteSegs(b, pg.segments, pg.routeParams, "params", fmt.Sprintf("return { pageIdx: %d, route: %s, params, query: _parseSPAQuery(%d, search) };", idx, jsSafeQuote(pg.path), idx))
}

func emitJSRedirectExpr(rt *redirectTarget) string {
	if len(rt.params) == 0 {
		return jsSafeQuote(rt.tmpl)
	}
	var parts []string
	last := 0
	for _, loc := range interpRe.FindAllStringSubmatchIndex(rt.tmpl, -1) {
		if loc[0] > last {
			parts = append(parts, jsSafeQuote(rt.tmpl[last:loc[0]]))
		}
		pname := rt.tmpl[loc[2]:loc[3]]
		parts = append(parts, fmt.Sprintf("encodeURIComponent(String(p_%s))", pname))
		last = loc[1]
	}
	if last < len(rt.tmpl) {
		parts = append(parts, jsSafeQuote(rt.tmpl[last:]))
	}
	return strings.Join(parts, " + ")
}

func emitJSNodeUpdaters(b *strings.Builder, elVar string, nd *node, pg *pageDecl, loopVar string, inBuild bool) {
	w := func(f string, args ...any) { fmt.Fprintf(b, "  "+f+"\n", args...) }
	if nd.rhk == "" {
		return
	}
	w("if (%s) {", elVar)
	w("  updaters.push((row, ctx) => {")
	switch nd.kind {
	case "container":
		for _, fl := range nd.flags {
			w("    if (%s.classList) %s.classList.toggle(%s, Boolean(%s));", elVar, elVar, jsSafeQuote(fl.cls), jsCondExpr(fl.cond, pg, loopVar))
		}
	case "a":
		if interpRe.MatchString(nd.href) {
			w("    %s.setAttribute('href', _withPrefix(ctx, %s));", elVar, jsHrefTemplateExpr(nd.href, pg, loopVar))
		}
		for _, fl := range nd.flags {
			w("    if (%s.classList) %s.classList.toggle(%s, Boolean(%s));", elVar, elVar, jsSafeQuote(fl.cls), jsCondExpr(fl.cond, pg, loopVar))
		}
		if nd.ariaCurrent != nil {
			w("    if (%s) %s.setAttribute('aria-current', 'page'); else %s.removeAttribute('aria-current');", jsCondExpr(nd.ariaCurrent, pg, loopVar), elVar, elVar)
		}
	case "leaf", "text":
		if interpRe.MatchString(nd.tmpl) {
			w("    %s.textContent = %s;", elVar, jsTemplateExpr(nd.tmpl, pg, loopVar))
		}
	case "link":
		if interpRe.MatchString(nd.href) {
			w("    %s.setAttribute('href', _withPrefix(ctx, %s));", elVar, jsHrefTemplateExpr(nd.href, pg, loopVar))
		}
		if interpRe.MatchString(nd.tmpl) {
			w("    %s.textContent = %s;", elVar, jsTemplateExpr(nd.tmpl, pg, loopVar))
		}
		if nd.ariaCurrent != nil {
			w("    if (%s) %s.setAttribute('aria-current', 'page'); else %s.removeAttribute('aria-current');", jsCondExpr(nd.ariaCurrent, pg, loopVar), elVar, elVar)
		}
	case "form":
		if interpRe.MatchString(nd.actionPath) {
			w("    const act = %s;", jsHrefTemplateExpr(nd.actionPath, pg, loopVar))
			w("    %s.setAttribute('action', _withPrefix(ctx, act));", elVar)
			w("    %s.setAttribute('data-fari-action', act);", elVar)
		}
	case "input":
		if nd.checked != nil {
			w("    { const on = Boolean(%s); %s.checked = on; if (on) %s.setAttribute('checked', ''); else %s.removeAttribute('checked'); }", jsCondExpr(nd.checked, pg, loopVar), elVar, elVar, elVar)
		}
	case "select":
		w("    { const optsEl = %s.options || %s.children || [];", elVar, elVar)
		for oi, opt := range nd.options {
			if opt.selected != nil {
				w("      if (optsEl[%d]) { const on = Boolean(%s); optsEl[%d].selected = on; if (on) { optsEl[%d].setAttribute('selected', ''); %s.value = %s; } else optsEl[%d].removeAttribute('selected'); }",
					oi, jsCondExpr(opt.selected, pg, loopVar), oi, oi, elVar, jsSafeQuote(opt.val), oi)
			}
		}
		w("    }")
	case "hidden":
		if interpRe.MatchString(nd.tmpl) {
			w("    const hv = %s; %s.value = hv; %s.setAttribute('value', hv);", jsTemplateExpr(nd.tmpl, pg, loopVar), elVar, elVar)
		}
	case "button":
		if interpRe.MatchString(nd.tmpl) {
			w("    %s.textContent = %s;", elVar, jsTemplateExpr(nd.tmpl, pg, loopVar))
		}
	case "submit":
		for _, fl := range nd.flags {
			w("    if (%s.classList) %s.classList.toggle(%s, Boolean(%s));", elVar, elVar, jsSafeQuote(fl.cls), jsCondExpr(fl.cond, pg, loopVar))
		}
		if nd.pressed != nil {
			w("    %s.setAttribute('aria-pressed', (%s) ? 'true' : 'false');", elVar, jsCondExpr(nd.pressed, pg, loopVar))
		}
		if interpRe.MatchString(nd.aria) {
			w("    %s.setAttribute('aria-label', %s);", elVar, jsTemplateExpr(nd.aria, pg, loopVar))
		}
	}
	w("  });")
	w("}")
	_ = inBuild
}

func emitJSRowHydrate(b *strings.Builder, nodes []*node, pg *pageDecl, loopVar string) {
	w := func(f string, args ...any) { fmt.Fprintf(b, "  "+f+"\n", args...) }
	for _, nd := range nodes {
		if nd.kind == "when" {
			if nd.rhk != "" {
				w("const t_%s = rmap.get(%s);", nd.rhk, jsSafeQuote(nd.rhk+"_then"))
				w("const e_%s = rmap.get(%s);", nd.rhk, jsSafeQuote(nd.rhk+"_else"))
				w("if (t_%s || e_%s) {", nd.rhk, nd.rhk)
				w("  updaters.push((row, ctx) => {")
				w("    const show = Boolean(%s);", jsCondExpr(nd.cond, pg, loopVar))
				w("    if (t_%s) t_%s.hidden = !show;", nd.rhk, nd.rhk)
				w("    if (e_%s) e_%s.hidden = show;", nd.rhk, nd.rhk)
				w("  });")
				w("}")
			}
			emitJSRowHydrate(b, nd.children, pg, loopVar)
			emitJSRowHydrate(b, nd.elseNodes, pg, loopVar)
			continue
		}
		if nd.rhk != "" {
			v := "rh_" + nd.rhk
			w("const %s = rmap.get(%s);", v, jsSafeQuote(nd.rhk))
			emitJSNodeUpdaters(b, v, nd, pg, loopVar, false)
		}
		if len(nd.children) > 0 {
			emitJSRowHydrate(b, nd.children, pg, loopVar)
		}
	}
}

func emitJSNodeTree(b *strings.Builder, nodes []*node, pg *pageDecl, loopVar, parentVar string, seq *int, inRow bool) {
	w := func(f string, args ...any) { fmt.Fprintf(b, "  "+f+"\n", args...) }
	prefix := "s_"
	if inRow {
		prefix = "n_"
	}
	var walk func(ns []*node, pVar string, curFormIdx int, skipEachHK bool)
	walk = func(ns []*node, pVar string, curFormIdx int, skipEachHK bool) {
		for _, nd := range ns {
			v := fmt.Sprintf("%s%d", prefix, *seq)
			*seq++
			switch nd.kind {
			case "container":
				w("const %s = _mkEl(%s, false);", v, jsSafeQuote(nd.tag))
				if len(nd.classes) > 0 {
					w("_setClass(%s, %s);", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				for _, fl := range nd.flags {
					w("if (%s.classList) %s.classList.toggle(%s, Boolean(%s));", v, v, jsSafeQuote(fl.cls), jsCondExpr(fl.cond, pg, loopVar))
				}
				if nd.ariaLive != "" {
					w("%s.setAttribute('aria-live', %s);", v, jsSafeQuote(nd.ariaLive))
				}
				if nd.ariaCurrent != nil {
					w("if (%s) %s.setAttribute('aria-current', 'page');", jsCondExpr(nd.ariaCurrent, pg, loopVar), v)
				}
				hk := nd.hk
				hostEach := !inRow && hk == "" && len(nd.children) == 1 && nd.children[0].kind == "each" && nd.children[0].hk != ""
				if hostEach {
					hk = nd.children[0].hk
				}
				if !inRow && hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(hk), jsSafeQuote(hk), v)
				}
				if inRow && nd.rhk != "" {
					w("%s.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk))
					emitJSNodeUpdaters(b, v, nd, pg, loopVar, true)
				}
				walk(nd.children, v, curFormIdx, hostEach)
				w("%s.appendChild(%s);", pVar, v)
			case "leaf":
				w("const %s = _mkEl(%s, false);", v, jsSafeQuote(nd.tag))
				if len(nd.classes) > 0 {
					w("_setClass(%s, %s);", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				if nd.labelFor != "" {
					w("%s.setAttribute('for', %s);", v, jsSafeQuote(fmt.Sprintf("f_%d_%s", curFormIdx, nd.labelFor)))
				}
				if !inRow && nd.hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
				}
				if inRow && nd.rhk != "" {
					w("%s.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk))
					emitJSNodeUpdaters(b, v, nd, pg, loopVar, true)
				}
				w("%s.textContent = %s;", v, jsTemplateExpr(nd.tmpl, pg, loopVar))
				w("%s.appendChild(%s);", pVar, v)
			case "text":
				if (!inRow && nd.hk != "") || (inRow && nd.rhk != "") {
					w("const %s = _mkEl('span', false);", v)
					if !inRow && nd.hk != "" {
						w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
					}
					if inRow && nd.rhk != "" {
						w("%s.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk))
						emitJSNodeUpdaters(b, v, nd, pg, loopVar, true)
					}
					w("%s.textContent = %s;", v, jsTemplateExpr(nd.tmpl, pg, loopVar))
					w("%s.appendChild(%s);", pVar, v)
				} else {
					w("%s.appendChild(document.createTextNode(%s));", pVar, jsTemplateExpr(nd.tmpl, pg, loopVar))
				}
			case "link":
				w("const %s = _mkEl('a', false);", v)
				w("%s.setAttribute('href', _withPrefix(ctx, %s));", v, jsHrefTemplateExpr(nd.href, pg, loopVar))
				if len(nd.classes) > 0 {
					w("_setClass(%s, %s);", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				if nd.ariaCurrent != nil {
					w("if (%s) %s.setAttribute('aria-current', 'page');", jsCondExpr(nd.ariaCurrent, pg, loopVar), v)
				}
				if !inRow && nd.hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
				}
				if inRow && nd.rhk != "" {
					w("%s.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk))
					emitJSNodeUpdaters(b, v, nd, pg, loopVar, true)
				}
				w("%s.textContent = %s;", v, jsTemplateExpr(nd.tmpl, pg, loopVar))
				w("%s.appendChild(%s);", pVar, v)
			case "a":
				w("const %s = _mkEl('a', false);", v)
				w("%s.setAttribute('href', _withPrefix(ctx, %s));", v, jsHrefTemplateExpr(nd.href, pg, loopVar))
				if len(nd.classes) > 0 {
					w("_setClass(%s, %s);", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				for _, fl := range nd.flags {
					w("if (%s.classList) %s.classList.toggle(%s, Boolean(%s));", v, v, jsSafeQuote(fl.cls), jsCondExpr(fl.cond, pg, loopVar))
				}
				if nd.ariaCurrent != nil {
					w("if (%s) %s.setAttribute('aria-current', 'page');", jsCondExpr(nd.ariaCurrent, pg, loopVar), v)
				}
				if !inRow && nd.hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
				}
				if inRow && nd.rhk != "" {
					w("%s.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk))
					emitJSNodeUpdaters(b, v, nd, pg, loopVar, true)
				}
				walk(nd.children, v, curFormIdx, false)
				w("%s.appendChild(%s);", pVar, v)
			case "form":
				w("const %s = _mkEl('form', false);", v)
				w("%s.setAttribute('method', 'post');", v)
				w("{ const act = %s; %s.setAttribute('action', _withPrefix(ctx, act)); %s.setAttribute('data-fari-action', act); }", jsHrefTemplateExpr(nd.actionPath, pg, loopVar), v, v)
				if len(nd.classes) > 0 {
					w("_setClass(%s, %s);", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				if !inRow && nd.hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
				}
				if inRow && nd.rhk != "" {
					w("%s.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk))
					emitJSNodeUpdaters(b, v, nd, pg, loopVar, true)
				}
				walk(nd.children, v, nd.formIdx, false)
				w("%s.appendChild(%s);", pVar, v)
			case "hidden":
				w("const %s = _mkEl('input', false);", v)
				w("%s.type = 'hidden'; %s.setAttribute('type', 'hidden');", v, v)
				w("%s.name = %s; %s.setAttribute('name', %s);", v, jsSafeQuote(nd.inputName), v, jsSafeQuote(nd.inputName))
				w("{ const hv = %s; %s.value = hv; %s.setAttribute('value', hv); }", jsTemplateExpr(nd.tmpl, pg, loopVar), v, v)
				if inRow && nd.rhk != "" {
					w("%s.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk))
					emitJSNodeUpdaters(b, v, nd, pg, loopVar, true)
				}
				w("%s.appendChild(%s);", pVar, v)
			case "input":
				it := nd.inputType
				if it == "" {
					it = "text"
				}
				fid := fmt.Sprintf("f_%d_%s", curFormIdx, nd.inputName)
				if nd.inputValue != "" && it == "radio" {
					fid += "_" + nd.inputValue
				}
				if nd.inputLabel != "" {
					lbl := v + "_lbl"
					w("const %s = _mkEl('label', false);", lbl)
					w("%s.setAttribute('for', %s); %s.textContent = %s;", lbl, jsSafeQuote(fid), lbl, jsSafeQuote(nd.inputLabel))
					w("%s.appendChild(%s);", pVar, lbl)
				}
				w("const %s = _mkEl('input', false);", v)
				w("%s.type = %s; %s.setAttribute('type', %s);", v, jsSafeQuote(it), v, jsSafeQuote(it))
				w("%s.name = %s; %s.setAttribute('name', %s);", v, jsSafeQuote(nd.inputName), v, jsSafeQuote(nd.inputName))
				w("%s.id = %s; %s.setAttribute('id', %s);", v, jsSafeQuote(fid), v, jsSafeQuote(fid))
				w("%s.setAttribute('data-fari-errid', %s);", v, jsSafeQuote(fmt.Sprintf("err_%d_%s", curFormIdx, nd.inputName)))
				if nd.placeholder != "" && it != "checkbox" && it != "radio" {
					w("%s.placeholder = %s; %s.setAttribute('placeholder', %s);", v, jsSafeQuote(nd.placeholder), v, jsSafeQuote(nd.placeholder))
				}
				if it != "checkbox" && it != "radio" {
					w("%s.setAttribute('autocomplete', 'off');", v)
				}
				if it == "checkbox" {
					val := nd.inputValue
					if val == "" {
						val = "true"
					}
					w("%s.value = %s; %s.setAttribute('value', %s);", v, jsSafeQuote(val), v, jsSafeQuote(val))
					if nd.checked != nil {
						w("if (%s) { %s.checked = true; %s.setAttribute('checked', ''); }", jsCondExpr(nd.checked, pg, loopVar), v, v)
					}
				} else if it == "radio" {
					w("%s.value = %s; %s.setAttribute('value', %s);", v, jsSafeQuote(nd.inputValue), v, jsSafeQuote(nd.inputValue))
				}
				if nd.required {
					w("%s.required = true; %s.setAttribute('required', '');", v, v)
				}
				if nd.maxLen > 0 {
					w("%s.setAttribute('maxlength', '%d');", v, nd.maxLen)
				}
				if nd.minNum != "" {
					w("%s.setAttribute('min', %s);", v, jsSafeQuote(nd.minNum))
				}
				if nd.maxNum != "" {
					w("%s.setAttribute('max', %s);", v, jsSafeQuote(nd.maxNum))
				}
				if nd.stepNum != "" {
					w("%s.setAttribute('step', %s);", v, jsSafeQuote(nd.stepNum))
				}
				if nd.describedBy != "" {
					w("%s.setAttribute('aria-describedby', %s);", v, jsSafeQuote(nd.describedBy))
				}
				if len(nd.classes) > 0 {
					w("_setClass(%s, %s);", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				if !inRow && nd.hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
				}
				if inRow && nd.rhk != "" {
					w("%s.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk))
					emitJSNodeUpdaters(b, v, nd, pg, loopVar, true)
				}
				w("%s.appendChild(%s);", pVar, v)
			case "textarea":
				fid := fmt.Sprintf("f_%d_%s", curFormIdx, nd.inputName)
				if nd.inputLabel != "" {
					lbl := v + "_lbl"
					w("const %s = _mkEl('label', false);", lbl)
					w("%s.setAttribute('for', %s); %s.textContent = %s;", lbl, jsSafeQuote(fid), lbl, jsSafeQuote(nd.inputLabel))
					w("%s.appendChild(%s);", pVar, lbl)
				}
				w("const %s = _mkEl('textarea', false);", v)
				w("%s.id = %s; %s.setAttribute('id', %s);", v, jsSafeQuote(fid), v, jsSafeQuote(fid))
				w("%s.setAttribute('data-fari-errid', %s);", v, jsSafeQuote(fmt.Sprintf("err_%d_%s", curFormIdx, nd.inputName)))
				w("%s.name = %s; %s.setAttribute('name', %s);", v, jsSafeQuote(nd.inputName), v, jsSafeQuote(nd.inputName))
				w("%s.placeholder = %s; %s.setAttribute('placeholder', %s);", v, jsSafeQuote(nd.placeholder), v, jsSafeQuote(nd.placeholder))
				w("%s.setAttribute('rows', '%d');", v, nd.rows)
				if nd.required {
					w("%s.required = true; %s.setAttribute('required', '');", v, v)
				}
				if nd.maxLen > 0 {
					w("%s.setAttribute('maxlength', '%d');", v, nd.maxLen)
				}
				if len(nd.classes) > 0 {
					w("_setClass(%s, %s);", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				w("%s.appendChild(%s);", pVar, v)
			case "select":
				fid := fmt.Sprintf("f_%d_%s", curFormIdx, nd.inputName)
				if nd.inputLabel != "" {
					lbl := v + "_lbl"
					w("const %s = _mkEl('label', false);", lbl)
					w("%s.setAttribute('for', %s); %s.textContent = %s;", lbl, jsSafeQuote(fid), lbl, jsSafeQuote(nd.inputLabel))
					w("%s.appendChild(%s);", pVar, lbl)
				}
				w("const %s = _mkEl('select', false);", v)
				w("%s.id = %s; %s.setAttribute('id', %s);", v, jsSafeQuote(fid), v, jsSafeQuote(fid))
				w("%s.setAttribute('data-fari-errid', %s);", v, jsSafeQuote(fmt.Sprintf("err_%d_%s", curFormIdx, nd.inputName)))
				w("%s.name = %s; %s.setAttribute('name', %s);", v, jsSafeQuote(nd.inputName), v, jsSafeQuote(nd.inputName))
				if nd.required {
					w("%s.required = true; %s.setAttribute('required', '');", v, v)
				}
				if len(nd.classes) > 0 {
					w("_setClass(%s, %s);", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				if !inRow && nd.hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
				}
				if inRow && nd.rhk != "" {
					w("%s.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk))
					emitJSNodeUpdaters(b, v, nd, pg, loopVar, true)
				}
				for oi, opt := range nd.options {
					ov := fmt.Sprintf("%s_o%d", v, oi)
					w("const %s = _mkEl('option', false);", ov)
					w("%s.value = %s; %s.setAttribute('value', %s); %s.textContent = %s;", ov, jsSafeQuote(opt.val), ov, jsSafeQuote(opt.val), ov, jsSafeQuote(opt.label))
					if opt.selected != nil {
						w("if (%s) { %s.selected = true; %s.setAttribute('selected', ''); %s.value = %s; }", jsCondExpr(opt.selected, pg, loopVar), ov, ov, v, jsSafeQuote(opt.val))
					}
					w("%s.appendChild(%s);", v, ov)
				}
				w("%s.appendChild(%s);", pVar, v)
			case "submit", "button":
				w("const %s = _mkEl('button', false);", v)
				w("%s.type = 'submit'; %s.setAttribute('type', 'submit');", v, v)
				if len(nd.classes) > 0 {
					w("_setClass(%s, %s);", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				for _, fl := range nd.flags {
					w("if (%s.classList) %s.classList.toggle(%s, Boolean(%s));", v, v, jsSafeQuote(fl.cls), jsCondExpr(fl.cond, pg, loopVar))
				}
				if !inRow && nd.hk != "" {
					w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
				}
				if inRow && nd.rhk != "" {
					w("%s.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk))
					emitJSNodeUpdaters(b, v, nd, pg, loopVar, true)
				}
				if nd.kind == "submit" {
					if nd.aria != "" {
						w("%s.setAttribute('aria-label', %s);", v, jsTemplateExpr(nd.aria, pg, loopVar))
					}
					if nd.pressed != nil {
						w("%s.setAttribute('aria-pressed', (%s) ? 'true' : 'false');", v, jsCondExpr(nd.pressed, pg, loopVar))
					}
					walk(nd.children, v, curFormIdx, false)
				} else {
					w("%s.textContent = %s;", v, jsTemplateExpr(nd.tmpl, pg, loopVar))
				}
				w("%s.appendChild(%s);", pVar, v)
			case "svg":
				w("const %s = _mkEl('svg', true);", v)
				w("%s.setAttribute('width', %s); %s.setAttribute('height', %s); %s.setAttribute('viewBox', %s);", v, jsSafeQuote(nd.svgW), v, jsSafeQuote(nd.svgH), v, jsSafeQuote("0 0 "+nd.svgW+" "+nd.svgH))
				if len(nd.classes) > 0 {
					w("_setClass(%s, %s);", v, jsSafeQuote(strings.Join(nd.classes, " ")))
				}
				if nd.svgLabel != "" {
					w("%s.setAttribute('role', 'img'); %s.setAttribute('aria-label', %s);", v, v, jsSafeQuote(nd.svgLabel))
					w("{ const t = _mkEl('title', true); t.textContent = %s; %s.appendChild(t); }", jsSafeQuote(nd.svgLabel), v)
				} else {
					w("%s.setAttribute('aria-hidden', 'true');", v)
				}
				walk(nd.children, v, curFormIdx, false)
				w("%s.appendChild(%s);", pVar, v)
			case "path":
				w("const %s = _mkEl('path', true); %s.setAttribute('d', %s); %s.appendChild(%s);", v, v, jsSafeQuote(nd.svgArgs[0]), pVar, v)
			case "rect":
				w("const %s = _mkEl('rect', true); %s.setAttribute('x', %s); %s.setAttribute('y', %s); %s.setAttribute('width', %s); %s.setAttribute('height', %s);",
					v, v, jsSafeQuote(nd.svgArgs[0]), v, jsSafeQuote(nd.svgArgs[1]), v, jsSafeQuote(nd.svgArgs[2]), v, jsSafeQuote(nd.svgArgs[3]))
				if len(nd.svgArgs) == 5 {
					w("%s.setAttribute('rx', %s);", v, jsSafeQuote(nd.svgArgs[4]))
				}
				w("%s.appendChild(%s);", pVar, v)
			case "circle":
				w("const %s = _mkEl('circle', true); %s.setAttribute('cx', %s); %s.setAttribute('cy', %s); %s.setAttribute('r', %s); %s.appendChild(%s);",
					v, v, jsSafeQuote(nd.svgArgs[0]), v, jsSafeQuote(nd.svgArgs[1]), v, jsSafeQuote(nd.svgArgs[2]), pVar, v)
			case "line":
				w("const %s = _mkEl('line', true); %s.setAttribute('x1', %s); %s.setAttribute('y1', %s); %s.setAttribute('x2', %s); %s.setAttribute('y2', %s); %s.appendChild(%s);",
					v, v, jsSafeQuote(nd.svgArgs[0]), v, jsSafeQuote(nd.svgArgs[1]), v, jsSafeQuote(nd.svgArgs[2]), v, jsSafeQuote(nd.svgArgs[3]), pVar, v)
			case "each":
				targetVar := pVar
				if !skipEachHK {
					w("const %s = _mkEl('div', false);", v)
					if nd.hk != "" {
						w("%s.setAttribute('data-fari-hk', %s); anchors.set(%s, %s);", v, jsSafeQuote(nd.hk), jsSafeQuote(nd.hk), v)
					}
					w("%s.appendChild(%s);", pVar, v)
					targetVar = v
				}
				if nd.hk != "" {
					fieldArg := "''"
					if nd.loopHasWh {
						fieldArg = jsSafeQuote(nd.loopField)
					}
					w("reconcileKeyedList(%s, _filterStore(ctx, %s, %s, %v, %v), (r) => r.id, (r) => _buildRow_%s(r, ctx, {}), (rec, r) => _updateRow_%s(rec, r, ctx));",
						targetVar, jsSafeQuote(nd.loopStore.name), fieldArg, nd.loopBool, nd.loopRev, nd.hk, nd.hk)
				}
			case "when":
				if inRow {
					w("const %s_t = _mkEl('span', false);", v)
					w("const %s_show = Boolean(%s);", v, jsCondExpr(nd.cond, pg, loopVar))
					w("%s_t.hidden = !%s_show;", v, v)
					if nd.rhk != "" {
						w("%s_t.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk+"_then"))
					}
					walk(nd.children, v+"_t", curFormIdx, false)
					w("%s.appendChild(%s_t);", pVar, v)
					if len(nd.elseNodes) > 0 {
						w("const %s_e = _mkEl('span', false);", v)
						w("%s_e.hidden = %s_show;", v, v)
						if nd.rhk != "" {
							w("%s_e.setAttribute('data-fari-rhk', %s);", v, jsSafeQuote(nd.rhk+"_else"))
						}
						walk(nd.elseNodes, v+"_e", curFormIdx, false)
						w("%s.appendChild(%s_e);", pVar, v)
						w("updaters.push((row, ctx) => { const show = Boolean(%s); %s_t.hidden = !show; %s_e.hidden = show; });", jsCondExpr(nd.cond, pg, loopVar), v, v)
					} else {
						w("updaters.push((row, ctx) => { %s_t.hidden = !Boolean(%s); });", v, jsCondExpr(nd.cond, pg, loopVar))
					}
				} else {
					w("const %s_t = _mkEl('div', false);", v)
					w("const %s_e = _mkEl('div', false);", v)
					w("const %s_show = Boolean(%s);", v, jsCondExpr(nd.cond, pg, loopVar))
					w("%s_t.hidden = !%s_show; %s_e.hidden = %s_show;", v, v, v, v)
					if nd.hk != "" {
						w("%s_t.setAttribute('data-fari-hk', %s); %s_e.setAttribute('data-fari-hk', %s);", v, jsSafeQuote(nd.hk+"_then"), v, jsSafeQuote(nd.hk+"_else"))
						w("anchors.set(%s, %s_t); anchors.set(%s, %s_e);", jsSafeQuote(nd.hk+"_then"), v, jsSafeQuote(nd.hk+"_else"), v)
					}
					walk(nd.children, v+"_t", curFormIdx, false)
					walk(nd.elseNodes, v+"_e", curFormIdx, false)
					w("%s.appendChild(%s_t); %s.appendChild(%s_e);", pVar, v, pVar, v)
				}
			}
		}
	}
	walk(nodes, parentVar, 0, false)
}

func encodeVLQ(v int) string {
	if v >= -(1<<62)+1 && v <= (1<<62)-1 {
		res, err := webw5.TryVlqEncode(int64(v))
		if err == nil && res.Ok {
			return string(res.Out)
		}
	}
	const b64 = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var u uint32
	if v < 0 {
		u = uint32((-v)<<1) | 1
	} else {
		u = uint32(v << 1)
	}
	var out strings.Builder
	for {
		digit := u & 0x1f
		u >>= 5
		if u > 0 {
			digit |= 0x20
		}
		out.WriteByte(b64[digit])
		if u == 0 {
			break
		}
	}
	return out.String()
}

func buildWebSourceMapV3(sourceFile string, jsCode []byte) []byte {
	lineCount := bytes.Count(jsCode, []byte{'\n'}) + 1
	var mappingsStr string
	if lineCount <= 2048 {
		if res, err := webw5.TryBuildWebSourcemapMappings(uint64(lineCount)); err == nil && res.Ok {
			mappingsStr = string(res.Out)
		}
	}
	if mappingsStr == "" && lineCount > 0 {
		var mappings strings.Builder
		prevSrcLine := 0
		for i := 0; i < lineCount; i++ {
			if i > 0 {
				mappings.WriteByte(';')
			}
			// Map every generated line's col 0 -> source 0, col 0, advancing source line periodically.
			srcLine := i / 8
			deltaLine := srcLine - prevSrcLine
			prevSrcLine = srcLine
			mappings.WriteString("AA")
			mappings.WriteString(encodeVLQ(deltaLine))
			mappings.WriteByte('A')
		}
		mappingsStr = mappings.String()
	}
	payload := struct {
		Version  int      `json:"version"`
		Sources  []string `json:"sources"`
		Names    []string `json:"names"`
		Mappings string   `json:"mappings"`
	}{
		Version:  3,
		Sources:  []string{sourceFile},
		Names:    []string{},
		Mappings: mappingsStr,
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
	shaPrefix := contractSHA
	if len(shaPrefix) > 128 {
		shaPrefix = shaPrefix[:8]
	}
	if w5ValidUTF8Cap(shaPrefix, 128) {
		if res, err := webw5.TryBuildWebWasmModule(shaPrefix); err == nil && res.Ok {
			return res.Out
		}
	}
	return nil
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
			hdrKind := uint8(0)
			if w5ValidUTF8Cap(hdr, 2048) {
				if k, err := webw5.TryClassifyCssHdr(hdr); err == nil {
					hdrKind = k
				} else if strings.HasPrefix(hdr, "@media") || strings.HasPrefix(hdr, "@supports") {
					hdrKind = 1
				} else if strings.HasPrefix(hdr, "@") {
					hdrKind = 2
				}
			} else if strings.HasPrefix(hdr, "@media") || strings.HasPrefix(hdr, "@supports") {
				hdrKind = 1
			} else if strings.HasPrefix(hdr, "@") {
				hdrKind = 2
			}
			if hdrKind == 1 {
				out.WriteString(hdr)
				out.WriteString(" {\n")
				scopeBlock(true)
				out.WriteByte('\n')
				continue
			}
			if hdrKind == 2 {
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
			wroteScoped := false
			if w5ValidUTF8Cap(hdr, 2048) && w5ValidUTF8Cap(attrSel, 256) {
				if res, err := webw5.TryScopeCssSelectorList(hdr, attrSel); err == nil && res.Ok {
					out.Write(res.Out)
					wroteScoped = true
				}
			}
			if !wroteScoped {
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
			}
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
func buildSingleFileSPAHTML(a *app, css, jsCode []byte, contractSHA string, hasWasm bool) []byte {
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
	scriptExtra := ""
	if hasWasm {
		scriptExtra = " 'wasm-unsafe-eval'"
	}
	csp := fmt.Sprintf("default-src 'none'; %sscript-src 'sha256-%s'%s; img-src 'self' data:; form-action 'self'; base-uri 'none'", styleCSP, scriptHash, scriptExtra)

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
