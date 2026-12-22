package ui

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestSVGNamespaceSingleNodeAndCustomChildrenInGJS(t *testing.T) {
	gjsPath, err := exec.LookPath("gjs")
	if err != nil {
		if _, statErr := os.Stat("/usr/bin/gjs"); statErr == nil {
			gjsPath = "/usr/bin/gjs"
		} else {
			t.Fatalf("required /usr/bin/gjs runtime not found: %v", err)
		}
	}

	sp := ir.Span{File: "svg_ns.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 1}}
	prog := ir.NewProgram("svg_ns_probe")

	jobT := ir.TRecord("SingleJob",
		ir.FieldDecl{Name: "id", Type: ir.TUtf8(0, 64)},
		ir.FieldDecl{Name: "title", Type: ir.TUtf8(0, 128)},
		ir.FieldDecl{Name: "status", Type: ir.TUtf8(0, 32)},
		ir.FieldDecl{Name: "provisional", Type: ir.TBool()},
		ir.FieldDecl{Name: "progress", Type: ir.TInt64()},
		ir.FieldDecl{Name: "parent_id", Type: ir.TUtf8(0, 64)},
	)
	stateT := ir.TRecord("SingleGraphState",
		ir.FieldDecl{Name: "jobs", Type: ir.TSeq(ir.TNamed("SingleJob"), 0, 16)},
	)
	prog.Types = []ir.TypeDecl{
		{Name: "SingleJob", Body: jobT, Span: sp},
		{Name: "SingleGraphState", Body: stateT, Span: sp},
	}

	tJob := ir.TNamed("SingleJob")
	tJobSeq := ir.TSeq(tJob, 0, 16)
	tState := ir.TNamed("SingleGraphState")
	stVar := ir.EVar("state", tState, sp)

	prog.UIs = []ir.UISpec{{
		Name:          "single_node_svg",
		Interactive:   true,
		RootComponent: "GraphRoot",
		EscapeHTML:    true,
		Components: []ir.UIComponentSpec{{
			Name:          "GraphRoot",
			StateType:     tState,
			KeyedPatching: true,
			InitExpr: &ir.Expr{
				Kind: ir.ExprRecord,
				Type: tState,
				Fields: []ir.FieldInit{{
					Name: "jobs",
					Value: &ir.Expr{
						Kind: ir.ExprSeqLit,
						Type: tJobSeq,
						Args: []*ir.Expr{{
							Kind: ir.ExprRecord,
							Type: tJob,
							Fields: []ir.FieldInit{
								{Name: "id", Value: ir.EStr("solo-1", 64, sp)},
								{Name: "title", Value: ir.EStr("Solo Job Node", 128, sp)},
								{Name: "status", Value: ir.EStr("running", 32, sp)},
								{Name: "provisional", Value: ir.EBool(false, sp)},
								{Name: "progress", Value: ir.EInt(10, ir.TInt64(), sp)},
								{Name: "parent_id", Value: ir.EStr("", 64, sp)},
							},
						}},
					},
				}},
			},
			Handlers: []ir.UIEventHandler{{
				EventName: "complete_solo",
				ParamName: "label",
				ParamType: ir.TUtf8(0, 128),
				Body: &ir.Expr{
					Kind:   ir.ExprRecordUpdate,
					Target: stVar,
					Fields: []ir.FieldInit{{
						Name: "jobs",
						Value: &ir.Expr{
							Kind: ir.ExprSeqLit,
							Type: tJobSeq,
							Args: []*ir.Expr{{
								Kind: ir.ExprRecord,
								Type: tJob,
								Fields: []ir.FieldInit{
									{Name: "id", Value: ir.EStr("solo-1", 64, sp)},
									{Name: "title", Value: ir.EVar("label", ir.TUtf8(0, 128), sp)},
									{Name: "status", Value: ir.EStr("completed", 32, sp)},
									{Name: "provisional", Value: ir.EBool(false, sp)},
									{Name: "progress", Value: ir.EInt(100, ir.TInt64(), sp)},
									{Name: "parent_id", Value: ir.EStr("", 64, sp)},
								},
							}},
						},
					}},
					Type: tState,
				},
			}},
			View: &ir.VNodeSpec{
				Kind: ir.VNodeElement,
				Tag:  "main",
				Children: []*ir.VNodeSpec{{
					Kind: ir.VNodeSVG,
					SVG: &ir.SVGSpec{
						Width:       320,
						Height:      160,
						MaxElements: 64,
						Elements: []*ir.VNodeSpec{{
							Kind: ir.VNodeElement,
							Tag:  "circle",
							Attrs: map[string]*ir.Expr{
								"cx": ir.EStr("12", 16, sp),
								"cy": ir.EStr("12", 16, sp),
								"r":  ir.EStr("4", 16, sp),
							},
						}},
					},
				}},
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
const SVG_NS = 'http://www.w3.org/2000/svg';

class NSNode {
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
  setAttribute(k, v) { this.attrs[k] = String(v); }
  getAttribute(k) { return this.attrs[k]; }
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
  createElement: (tag) => new NSNode(String(tag).toUpperCase(), '', HTML_NS),
  createElementNS: (ns, tag) => new NSNode(ns === SVG_NS ? String(tag) : String(tag).toUpperCase(), '', ns),
  createTextNode: (txt) => new NSNode('#TEXT', String(txt), null),
};

function checkOneNodeSVG(rootDom, wantLabel) {
  const main = rootDom;
  if (!main || main.namespaceURI !== HTML_NS) throw new Error('main must be HTML_NS');
  const svg = main.childNodes[0];
  if (!svg || svg.tagName !== 'svg' || svg.namespaceURI !== SVG_NS) {
    throw new Error('root svg must be SVG_NS, got ' + (svg && svg.tagName + ':' + svg.namespaceURI));
  }
  let rects = 0, texts = 0, circles = 0, labelText = '';
  function walk(n) {
    for (const c of n.childNodes) {
      if (c.tagName === '#TEXT') continue;
      if (c.namespaceURI !== SVG_NS) {
        throw new Error('SVG descendant ' + c.tagName + ' has bad namespace ' + c.namespaceURI);
      }
      if (c.tagName === 'rect') rects++;
      if (c.tagName === 'text') { texts++; labelText = c.textContent; }
      if (c.tagName === 'circle') circles++;
      walk(c);
    }
  }
  walk(svg);
  if (rects !== 1 || texts !== 1 || circles !== 1 || labelText !== wantLabel) {
    throw new Error('unexpected single-node SVG contents: rects=' + rects + ' texts=' + texts + ' circles=' + circles + ' label=' + labelText);
  }
  return { rects, texts, circles, labelText };
}

const container = doc.createElement('div');
const app = mod.createApp();
app.mount(container, doc);
const mounted = checkOneNodeSVG(app.getRootDOM(), 'Solo Job Node');

app.dispatch('complete_solo', 'Solo Job Done');
const updated = checkOneNodeSVG(app.getRootDOM(), 'Solo Job Done');

print(JSON.stringify({ mounted, updated }));
`
	scriptPath := filepath.Join(jsDir, "probe.mjs")
	if err := os.WriteFile(scriptPath, []byte(script), 0600); err != nil {
		t.Fatal(err)
	}
	outBytes, err := exec.Command(gjsPath, "-m", scriptPath).CombinedOutput()
	if err != nil {
		t.Fatalf("gjs probe failed: %v\n%s", err, string(outBytes))
	}
	var res struct {
		Mounted map[string]any `json:"mounted"`
		Updated map[string]any `json:"updated"`
	}
	if err := json.Unmarshal(outBytes, &res); err != nil {
		t.Fatalf("invalid probe JSON: %v\n%s", err, string(outBytes))
	}
	if res.Mounted["labelText"] != "Solo Job Node" || res.Updated["labelText"] != "Solo Job Done" {
		t.Fatalf("unexpected probe output: %+v", res)
	}
}
