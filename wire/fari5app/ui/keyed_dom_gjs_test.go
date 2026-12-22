package ui

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestKeyedDOMClearRepopulateModeSwitchAndTagChangeInGJS(t *testing.T) {
	gjsPath, err := exec.LookPath("gjs")
	if err != nil {
		if _, statErr := os.Stat("/usr/bin/gjs"); statErr == nil {
			gjsPath = "/usr/bin/gjs"
		} else {
			t.Fatalf("required /usr/bin/gjs runtime not found: %v", err)
		}
	}

	sp := ir.Span{File: "keyed_dom.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 1}}
	prog := ir.NewProgram("keyed_dom_transitions")

	itemT := ir.TRecord("Item",
		ir.FieldDecl{Name: "id", Type: ir.TUtf8(0, 32)},
		ir.FieldDecl{Name: "label", Type: ir.TUtf8(0, 64)},
	)
	stateT := ir.TRecord("ListState",
		ir.FieldDecl{Name: "items", Type: ir.TSeq(ir.TNamed("Item"), 0, 16)},
		ir.FieldDecl{Name: "mode", Type: ir.TUtf8(0, 32)}, // "keyed" | "positional" | "alt_tag"
	)
	prog.Types = []ir.TypeDecl{
		{Name: "Item", Body: itemT, Span: sp},
		{Name: "ListState", Body: stateT, Span: sp},
	}

	tItem := ir.TNamed("Item")
	tItemSeq := ir.TSeq(tItem, 0, 16)
	tState := ir.TNamed("ListState")
	stVar := ir.EVar("state", tState, sp)

	field := func(target *ir.Expr, name string, typ *ir.Type) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprField, Target: target, Field: name, Type: typ, Span: sp}
	}
	eqStr := func(a, b *ir.Expr) *ir.Expr {
		return &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrEq, Target: a, Args: []*ir.Expr{b}, Type: ir.TBool(), Span: sp}
	}

	// Build a UI where:
	// - mode == "keyed": <ul class="list"><li key="id">label</li>...</ul> (can be [a] or [])
	// - mode == "positional": <ul class="list"><p>empty-banner</p></ul>
	// - mode == "alt_tag": <div class="tag-host"><article key="k1">After</article></div> vs <span key="k1">Before</span>
	prog.UIs = []ir.UISpec{{
		Name:          "keyed_transitions",
		Interactive:   true,
		RootComponent: "TransitionRoot",
		EscapeHTML:    true,
		Components: []ir.UIComponentSpec{{
			Name:          "TransitionRoot",
			StateType:     tState,
			KeyedPatching: true,
			InitExpr: &ir.Expr{
				Kind: ir.ExprRecord,
				Type: tState,
				Fields: []ir.FieldInit{
					{
						Name: "items",
						Value: &ir.Expr{
							Kind: ir.ExprSeqLit,
							Type: tItemSeq,
							Args: []*ir.Expr{{
								Kind: ir.ExprRecord,
								Type: tItem,
								Fields: []ir.FieldInit{
									{Name: "id", Value: ir.EStr("a", 32, sp)},
									{Name: "label", Value: ir.EStr("Item a", 64, sp)},
								},
							}},
						},
					},
					{Name: "mode", Value: ir.EStr("keyed", 32, sp)},
				},
			},
			Handlers: []ir.UIEventHandler{
				{
					EventName: "clear_items",
					Body: &ir.Expr{
						Kind:   ir.ExprRecordUpdate,
						Target: stVar,
						Fields: []ir.FieldInit{
							{Name: "items", Value: &ir.Expr{Kind: ir.ExprSeqLit, Type: tItemSeq, Span: sp}},
						},
						Type: tState,
					},
				},
				{
					EventName: "repopulate_a",
					Body: &ir.Expr{
						Kind:   ir.ExprRecordUpdate,
						Target: stVar,
						Fields: []ir.FieldInit{
							{Name: "mode", Value: ir.EStr("keyed", 32, sp)},
							{
								Name: "items",
								Value: &ir.Expr{
									Kind: ir.ExprSeqLit,
									Type: tItemSeq,
									Args: []*ir.Expr{{
										Kind: ir.ExprRecord,
										Type: tItem,
										Fields: []ir.FieldInit{
											{Name: "id", Value: ir.EStr("a", 32, sp)},
											{Name: "label", Value: ir.EStr("Item a repopulated", 64, sp)},
										},
									}},
								},
							},
						},
						Type: tState,
					},
				},
				{
					EventName: "set_mode",
					ParamName: "m",
					ParamType: ir.TUtf8(0, 32),
					Body: &ir.Expr{
						Kind:   ir.ExprRecordUpdate,
						Target: stVar,
						Fields: []ir.FieldInit{
							{Name: "mode", Value: ir.EVar("m", ir.TUtf8(0, 32), sp)},
						},
						Type: tState,
					},
				},
			},
			View: &ir.VNodeSpec{
				Kind: ir.VNodeElement,
				Tag:  "main",
				Children: []*ir.VNodeSpec{
					{
						Kind: ir.VNodeIf,
						Cond: eqStr(field(stVar, "mode", ir.TUtf8(0, 32)), ir.EStr("positional", 32, sp)),
						Children: []*ir.VNodeSpec{{
							Kind:    ir.VNodeElement,
							Tag:     "div",
							Classes: []string{"host-box"},
							Children: []*ir.VNodeSpec{{
								Kind:     ir.VNodeElement,
								Tag:      "p",
								Classes:  []string{"pos-empty"},
								Children: []*ir.VNodeSpec{{Kind: ir.VNodeText, Text: "Positional empty state"}},
							}},
						}},
						Else: []*ir.VNodeSpec{{
							Kind:      ir.VNodeKeyedEach,
							Tag:       "div",
							Classes:   []string{"host-box"},
							ItemsExpr: field(stVar, "items", tItemSeq),
							ItemVar:   "it",
							KeyExpr:   field(ir.EVar("it", tItem, sp), "id", ir.TUtf8(0, 32)),
							Children: []*ir.VNodeSpec{{
								Kind:    ir.VNodeElement,
								Tag:     "li",
								Classes: []string{"row"},
								Children: []*ir.VNodeSpec{
									{Kind: ir.VNodeBoundText, Expr: field(ir.EVar("it", tItem, sp), "label", ir.TUtf8(0, 64))},
								},
							}},
						}},
					},
					// Same-key tag change slot: key "k1" switches between <span> and <article>.
					{
						Kind:    ir.VNodeElement,
						Tag:     "section",
						Classes: []string{"tag-slot"},
						Children: []*ir.VNodeSpec{{
							Kind: ir.VNodeIf,
							Cond: eqStr(field(stVar, "mode", ir.TUtf8(0, 32)), ir.EStr("alt_tag", 32, sp)),
							Children: []*ir.VNodeSpec{{
								Kind:     ir.VNodeElement,
								Tag:      "article",
								KeyExpr:  ir.EStr("k1", 32, sp),
								Children: []*ir.VNodeSpec{{Kind: ir.VNodeText, Text: "Second tag article"}},
							}},
							Else: []*ir.VNodeSpec{{
								Kind:     ir.VNodeElement,
								Tag:      "span",
								KeyExpr:  ir.EStr("k1", 32, sp),
								Children: []*ir.VNodeSpec{{Kind: ir.VNodeText, Text: "First tag span"}},
							}},
						}},
					},
				},
			},
		}},
	}}

	compiled, err := CompileWebUI(prog, CompileOptions{AllowInteractive: true})
	if err != nil {
		t.Fatalf("CompileWebUI: %v", err)
	}
	jsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(jsDir, "app.mjs"), compiled.ClientJS, 0600); err != nil {
		t.Fatal(err)
	}

	script := `
import * as mod from './app.mjs';

const HTML_NS = 'http://www.w3.org/1999/xhtml';

class TestNode {
  constructor(tagName, text, ns) {
    this.tagName = tagName;
    this.namespaceURI = ns;
    this.attrs = Object.create(null);
    this.childNodes = [];
    this.parentNode = null;
    this._text = text || '';
  }
  get textContent() { return this._text; }
  set textContent(v) { this._text = String(v); }
  get nextSibling() {
    if (!this.parentNode) return null;
    const i = this.parentNode.childNodes.indexOf(this);
    return (i >= 0 && i + 1 < this.parentNode.childNodes.length) ? this.parentNode.childNodes[i + 1] : null;
  }
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k]; }
  removeAttribute(k) { delete this.attrs[k]; }
  appendChild(ch) {
    if (ch.parentNode) ch.parentNode.removeChild(ch);
    ch.parentNode = this;
    this.childNodes.push(ch);
    return ch;
  }
  insertBefore(ch, ref) {
    if (ch.parentNode) ch.parentNode.removeChild(ch);
    ch.parentNode = this;
    if (!ref) { this.childNodes.push(ch); return ch; }
    const idx = this.childNodes.indexOf(ref);
    if (idx < 0) this.childNodes.push(ch);
    else this.childNodes.splice(idx, 0, ch);
    return ch;
  }
  removeChild(ch) {
    const idx = this.childNodes.indexOf(ch);
    if (idx >= 0) this.childNodes.splice(idx, 1);
    ch.parentNode = null;
    return ch;
  }
}

const doc = {
  createElement: (tag) => new TestNode(String(tag).toUpperCase(), '', HTML_NS),
  createElementNS: (ns, tag) => new TestNode(String(tag).toUpperCase(), '', ns),
  createTextNode: (txt) => new TestNode('#TEXT', String(txt), null),
};

function findByClass(node, cls) {
  if (!node) return null;
  if (node.attrs && node.attrs['class'] === cls) return node;
  for (const ch of (node.childNodes || [])) {
    const f = findByClass(ch, cls);
    if (f) return f;
  }
  return null;
}

const container = doc.createElement('div');
const app = mod.createApp();
app.mount(container, doc);

// 1. Initial keyed [a]
let host = findByClass(app.getRootDOM(), 'host-box');
if (!host || host.childNodes.length !== 1 || host.childNodes[0].getAttribute('data-fari-key') !== 'a') {
  throw new Error('initial [a] mismatch: len=' + (host && host.childNodes.length));
}

// 2. Clear [a] -> []
app.dispatch('clear_items', null);
host = findByClass(app.getRootDOM(), 'host-box');
if (!host || host.childNodes.length !== 0) {
  throw new Error('clear [a]->[] failed, remaining children=' + (host && host.childNodes.length));
}

// 3. Repopulate [] -> [a] (regression: previously stayed empty due to stale _fariKeyed + LIS skip!)
app.dispatch('repopulate_a', null);
host = findByClass(app.getRootDOM(), 'host-box');
if (!host || host.childNodes.length !== 1 || host.childNodes[0].getAttribute('data-fari-key') !== 'a') {
  throw new Error('repopulate []->[a] failed: len=' + (host && host.childNodes.length));
}
if (host.childNodes[0].childNodes[0].textContent !== 'Item a repopulated') {
  throw new Error('repopulated item text mismatch: ' + host.childNodes[0].childNodes[0].textContent);
}

// 4. Mode switch: keyed [a] -> positional [<p>] -> keyed [a]
app.dispatch('set_mode', 'positional');
host = findByClass(app.getRootDOM(), 'host-box');
if (!host || host.childNodes.length !== 1 || host.childNodes[0].tagName !== 'P') {
  throw new Error('mode switch keyed->positional failed: ' + (host && host.childNodes.map(c => c.tagName)));
}
app.dispatch('repopulate_a', null);
host = findByClass(app.getRootDOM(), 'host-box');
if (!host || host.childNodes.length !== 1 || host.childNodes[0].tagName !== 'LI' || host.childNodes[0].getAttribute('data-fari-key') !== 'a') {
  throw new Error('mode switch positional->keyed failed: ' + (host && host.childNodes.map(c => c.tagName)));
}

// 5. Same-key tag change: key="k1" transitions from <SPAN> to <ARTICLE> and back to <SPAN>
let slot = findByClass(app.getRootDOM(), 'tag-slot');
const spanBefore = slot.childNodes[0];
if (!spanBefore || spanBefore.tagName !== 'SPAN' || spanBefore.getAttribute('data-fari-key') !== 'k1') {
  throw new Error('expected initial SPAN with key k1, got ' + (spanBefore && spanBefore.tagName));
}
app.dispatch('set_mode', 'alt_tag');
slot = findByClass(app.getRootDOM(), 'tag-slot');
const articleAfter = slot.childNodes[0];
if (!articleAfter || slot.childNodes.length !== 1 || articleAfter === spanBefore || articleAfter.tagName !== 'ARTICLE' || articleAfter.getAttribute('data-fari-key') !== 'k1') {
  throw new Error('same-key tag change SPAN->ARTICLE failed: tag=' + (articleAfter && articleAfter.tagName) + ' len=' + slot.childNodes.length);
}
if (articleAfter.childNodes[0].textContent !== 'Second tag article') {
  throw new Error('article text mismatch: ' + articleAfter.childNodes[0].textContent);
}
app.dispatch('set_mode', 'keyed');
slot = findByClass(app.getRootDOM(), 'tag-slot');
const spanBack = slot.childNodes[0];
if (!spanBack || spanBack === articleAfter || spanBack.tagName !== 'SPAN' || spanBack.getAttribute('data-fari-key') !== 'k1') {
  throw new Error('same-key tag change ARTICLE->SPAN failed');
}

// 6. Detached cached node in LIS still reattaches cleanly
const rowA = host.childNodes[0];
host.removeChild(rowA);
if (host.childNodes.length !== 0 || rowA.parentNode !== null) {
  throw new Error('expected rowA detached before render check');
}
app.dispatch('repopulate_a', null);
host = findByClass(app.getRootDOM(), 'host-box');
if (host.childNodes.length !== 1 || host.childNodes[0] !== rowA || rowA.parentNode !== host) {
  throw new Error('detached node with matching key+tag failed to reattach');
}

print(JSON.stringify({
  clear_repopulate_ok: true,
  mode_switch_ok: true,
  same_key_tag_change_ok: true,
  final_row_tag: host.childNodes[0].tagName,
  final_row_text: host.childNodes[0].childNodes[0].textContent,
}));
`
	scriptPath := filepath.Join(jsDir, "keyed_test.mjs")
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	outBytes, err := exec.Command(gjsPath, "-m", scriptPath).CombinedOutput()
	if err != nil {
		t.Fatalf("gjs keyed DOM regression test failed: %v\n%s", err, string(outBytes))
	}
	var res map[string]any
	if err := json.Unmarshal(outBytes, &res); err != nil {
		t.Fatalf("invalid JSON from gjs: %v\n%s", err, string(outBytes))
	}
	if res["clear_repopulate_ok"] != true || res["mode_switch_ok"] != true || res["same_key_tag_change_ok"] != true {
		t.Fatalf("unexpected gjs result: %+v", res)
	}
}
