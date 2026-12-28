package codegen

import (
	"bytes"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

var (
	jsSurfGoContractRe    = regexp.MustCompile(`const FariContractSHA256 = "([0-9a-f]{64})"`)
	jsSurfGoSourceRe      = regexp.MustCompile(`const SourceSHA256 = "([0-9a-f]{64})"`)
	jsSurfSwiftContractRe = regexp.MustCompile(`public static let fariContractSHA256: Swift\.String = "([0-9a-f]{64})"`)
	jsSurfSwiftSourceRe   = regexp.MustCompile(`public static let sourceSHA256: Swift\.String = "([0-9a-f]{64})"`)
)

func jsSurfExtractDigest(t *testing.T, re *regexp.Regexp, src []byte, label string) string {
	t.Helper()
	m := re.FindSubmatch(src)
	if len(m) != 2 {
		t.Fatalf("could not extract %s from emitted source", label)
	}
	return string(m[1])
}

func TestEmitJSSurfaceSelectionAndTaskStepsParity(t *testing.T) {
	fixtures := []struct {
		file       string
		hasMachine bool
	}{
		{file: "selection.fari", hasMachine: true},
		{file: "task_steps.fari", hasMachine: false},
	}

	for _, fx := range fixtures {
		t.Run(fx.file, func(t *testing.T) {
			path := filepath.Join("..", "surface", "testdata", fx.file)
			src, err := os.ReadFile(path)
			if err != nil {
				t.Fatalf("read %s: %v", path, err)
			}

			// Emit Go HTML, Swift Surface, and JS Surface on the exact same input.
			goOut, err := EmitGoHTML(src, "surf")
			if err != nil {
				t.Fatalf("EmitGoHTML(%s): %v", fx.file, err)
			}
			swiftOut, err := EmitSwiftSurface(src, "Surf")
			if err != nil {
				t.Fatalf("EmitSwiftSurface(%s): %v", fx.file, err)
			}

			goContract := jsSurfExtractDigest(t, jsSurfGoContractRe, goOut, "Go FariContractSHA256")
			goSource := jsSurfExtractDigest(t, jsSurfGoSourceRe, goOut, "Go SourceSHA256")
			swiftContract := jsSurfExtractDigest(t, jsSurfSwiftContractRe, swiftOut, "Swift fariContractSHA256")
			swiftSource := jsSurfExtractDigest(t, jsSurfSwiftSourceRe, swiftOut, "Swift sourceSHA256")

			for _, format := range []JSFormat{JSFormatESM, JSFormatCJS, JSFormatIIFE} {
				opt := JSOptions{
					Format:    format,
					Global:    "TestSurface",
					EmitDTS:   true,
					JSDoc:     true,
					SourceMap: true,
				}
				js1, err := EmitJSSurface(src, opt)
				if err != nil {
					t.Fatalf("EmitJSSurface(%s, %s) #1: %v", fx.file, format, err)
				}
				js2, err := EmitJSSurface(src, opt)
				if err != nil {
					t.Fatalf("EmitJSSurface(%s, %s) #2: %v", fx.file, format, err)
				}
				if !bytes.Equal(js1.Code, js2.Code) {
					t.Fatalf("%s format=%s non-deterministic code", fx.file, format)
				}
				if !bytes.Equal(js1.DTS, js2.DTS) {
					t.Fatalf("%s format=%s non-deterministic .d.ts", fx.file, format)
				}
				assertSafeJSOutput(t, js1.Code)

				// Byte-identical FARI_CONTRACT_SHA256 & SOURCE_SHA256 against Go HTML & Swift Surface.
				if js1.FARIContractSHA256 != goContract {
					t.Fatalf("%s contract SHA-256 mismatch: JS=%s vs Go=%s", fx.file, js1.FARIContractSHA256, goContract)
				}
				if js1.FARIContractSHA256 != swiftContract {
					t.Fatalf("%s contract SHA-256 mismatch: JS=%s vs Swift=%s", fx.file, js1.FARIContractSHA256, swiftContract)
				}
				if js1.SourceSHA256 != goSource || js1.SourceSHA256 != swiftSource {
					t.Fatalf("%s source SHA-256 mismatch: JS=%s Go=%s Swift=%s", fx.file, js1.SourceSHA256, goSource, swiftSource)
				}

				code := string(js1.Code)
				dts := string(js1.DTS)
				for _, want := range []string{
					`FARI_CONTRACT_SHA256 = "` + goContract + `"`,
					`SOURCE_SHA256 = "` + goSource + `"`,
					"function decodeModel(",
					"function encodeModel(",
					"function decodeIntent(",
					"function encodeIntent(",
					"function render(",
					"bindingFor(slot)",
				} {
					if !strings.Contains(code, want) {
						t.Errorf("%s format=%s missing %q", fx.file, format, want)
					}
				}

				if fx.hasMachine {
					for _, want := range []string{
						"function decodeState(",
						"function encodeState(",
						"function initialState(",
						"function update(",
						"class MachineStore {",
						"getSnapshot()",
						"subscribe(listener)",
						"send(event)",
						"dispatch(event)",
						"dispatchWithSignal(event, signal)",
						"reset()",
						"get lastError()",
					} {
						if !strings.Contains(code, want) {
							t.Errorf("%s format=%s missing machine symbol %q", fx.file, format, want)
						}
					}
					if !strings.Contains(dts, "export declare class MachineStore {") {
						t.Errorf("%s format=%s .d.ts missing MachineStore declaration", fx.file, format)
					}
				} else {
					if strings.Contains(code, "class MachineStore") {
						t.Errorf("%s should not emit MachineStore for stateless surface", fx.file)
					}
					if !strings.Contains(code, "typeof _mv === 'string'") {
						t.Errorf("%s expected safe enum/tagged match dispatch in render()", fx.file)
					}
				}
			}
		})
	}
}

const testSurfaceV3Fixture = `fari 4

choice StatusEnum
    All
    Active
    Completed
end

choice SortDir
    None
    Ascending
    Descending
end

choice RouteId
    Visualizer
    Archive
end

choice State
    Closed
    Open
end

choice Intent
    SearchInput(q: Utf8<0,128>)
    SearchSubmit(q: Utf8<0,128>)
    PickBrightness(val: Range<20,200>)
    PickDate(from: Ascii<0,10>)
    PickMachine(id: Ascii<0,64>)
    PickStatus(st: StatusEnum)
    ToggleChildren(on: Bool)
    ToggleGoal(open: Bool)
    SubmitFilter
    SortCol(col: Ascii<1,32>)
    SelectRow(id: Ascii<1,64>)
    PickPill(id: Ascii<1,64>)
    DismissModal
    NavLink(id: Ascii<1,64>)
end

record OptionItem
    value : Ascii<0,64>
    label : Utf8<1,64>
    disabled : Bool
end

record RouteParams
    swarm : Ascii<1,64>
end

record TableRow
    id : Ascii<1,64>
    title : Utf8<1,128>
end

record PillItem
    id : Ascii<1,64>
    label : Ascii<1,32>
end

record Model
    query : Utf8<0,128>
    brightness : Range<20,200>
    from_date : Ascii<0,10>
    machine : Ascii<0,64>
    machines : Window<OptionItem,64>
    status : StatusEnum
    include_children : Bool
    goal_open : Bool
    modal_open : Bool
    is_current : Bool
    disabled_input : Bool
    long_prompt : Utf8<0,4096>
    code_snip : Ascii<0,4096>
    status_msg : Utf8<0,256>
    sort_dir : SortDir
    route_params : RouteParams
    rows : Window<TableRow,16>
    pills : Window<PillItem,16>
    svg_d : Ascii<1,1024>
end

decision reduce(s: State, e: Intent) -> State ! {}
    return match s | e
        _ | DismissModal -> Closed
        _ | _ -> Open
    end
end

export surface archive_v3(m: Model) emits Intent using reduce from Closed profile "surface-v3"
    landmark(role="main", label="Archive workspace", class="archive-main")
        heading(level=1, value="Archive Explorer", class="page-title")
        status(live="polite", atomic=true, value=m.status_msg, class="toast")
        form(label="Filters", submit=SubmitFilter, class="filter-form")
            label(for_key="q", text="Search")
            input(kind="search", label="Search runs", value=m.query, placeholder="Filter...", disabled=m.disabled_input, input=SearchInput(value), submit=SearchSubmit(value))
            input(kind="range", label="Brightness", value=m.brightness, min=20, max=200, step=1, input=PickBrightness(value))
            input(kind="date", label="From date", value=m.from_date, min="2020-01-01", max="2030-12-31", change=PickDate(value))
            select(label="Machine", value=m.machine, options=m.machines, change=PickMachine(value))
            select(label="Status", value=m.status, options=StatusEnum, change=PickStatus(value))
            select(label="Fixed", value=All, options=StatusEnum, change=PickStatus(value))
            button(label="All", text="All", activate=PickStatus(All))
            checkbox(label="Include sub-swarms", checked=m.include_children, change=ToggleChildren(value))
        end
        disclosure(open=m.goal_open, label="Goal details", summary="GoalSpec", toggle=ToggleGoal(value))
            pre(value=m.long_prompt, class="prompt-pre")
            code(value=m.code_snip, class="prompt-code")
        end
        button(label="Expand", text="Expand", expanded=m.goal_open, activate=ToggleGoal(true))
        slot(name="kpi_strip", class="kpi-slot")
        slot(name="model_badge", param="argon")
        table(label="Runs table", class="archive-table")
            thead()
                tr()
                    th(scope="col", text="Title", sort=m.sort_dir, activate=SortCol("title"))
                    th(scope="col", text="Actions")
                end
            end
            tbody()
                each r in m.rows key r.id
                    tr(activate=SelectRow(r.id))
                        td(text=r.title)
                        end
                        td()
                            link(route=Visualizer, params=r.id, text="Open", activate=NavLink(r.id))
                        end
                    end
                end
            end
        end
        each p in m.pills key p.id
            button(label=p.label, text=p.label, activate=PickPill(p.id))
        end
        svg(width=120, height=40, viewBox="0 0 120 40", preserveAspectRatio="xMidYMid meet", hidden=true, class="mini-dag")
            svg_g(transform="translate(0 0)")
                svg_rect(x=2, y=2, width=10, height=10, rx=2, fill="none", stroke="#5dd5b0", strokeWidth="1.5")
                svg_circle(cx=20, cy=20, r="4.5", fill="#ad9aff", opacity="0.5")
                svg_line(x1=0, y1=0, x2=10, y2=10, stroke="currentColor", strokeLinecap="round")
                svg_path(d=m.svg_d, fill="none", stroke="#60a5fa", strokeWidth="1.25")
                svg_text(x=110, y=34, textAnchor="end", fontSize=11, value="DAG")
            end
        end
        dialog(open=m.modal_open, modal=true, label="Privacy Notice", dismiss=DismissModal, class="privacy-dlg")
            link(route="archive", params=m.route_params, text="Explorer", current=m.is_current, external=false)
        end
    end
end
`

func TestEmitJSSurfaceV3AllElementsEventsAndGoHTMLParity(t *testing.T) {
	src := []byte(testSurfaceV3Fixture)

	goOut, err := EmitGoHTML(src, "surf")
	if err != nil {
		t.Fatalf("EmitGoHTML(v3): %v", err)
	}
	goStr := string(goOut)
	for _, want := range []string{
		`const FariABI = "fari.html/3"`,
		`const FariProfile = "surface-v3"`,
		`data-fari-slot-mount`,
		`data-fari-input-slot`,
		`data-fari-submit-slot`,
	} {
		if !strings.Contains(goStr, want) {
			t.Errorf("Go HTML output missing %q", want)
		}
	}

	// Compile and run the generated Go HTML package to verify real HTML rendering & bindings.
	goDir := t.TempDir()
	surfPkgDir := filepath.Join(goDir, "surf")
	if err := os.MkdirAll(surfPkgDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(goDir, "go.mod"), []byte("module example.org/v3test\n\ngo 1.24\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(surfPkgDir, "surface.go"), goOut, 0600); err != nil {
		t.Fatal(err)
	}
	mainGo := `package main

import (
	"fmt"
	"log"
	"strings"
	"example.org/v3test/surf"
)

func main() {
	longPrompt := strings.Repeat("A", 4096)
	raw := fmt.Sprintf(` + "`" + `{
		"query":"hello",
		"brightness":120,
		"from_date":"2026-01-01",
		"machine":"m1",
		"machines":[{"value":"m1","label":"Machine 1","disabled":false}],
		"status":"Active",
		"include_children":true,
		"goal_open":true,
		"modal_open":true,
		"is_current":true,
		"disabled_input":false,
		"long_prompt":%q,
		"code_snip":"code()",
		"status_msg":"Ready",
		"sort_dir":"Ascending",
		"route_params":{"swarm":"sw-1"},
		"rows":[{"id":"shared","title":"Row 1"}],
		"pills":[{"id":"shared","label":"Pill 1"}],
		"svg_d":"M0 0 L10 10"
	}` + "`" + `, longPrompt)
	m, err := surf.DecodeModel([]byte(raw))
	if err != nil {
		log.Fatal(err)
	}
	f, err := surf.Render(m)
	if err != nil {
		log.Fatal(err)
	}
	for _, want := range []string{
		"<main", "<h1", "role=\"status\"", "<form", "<label for=\"q\"",
		"type=\"search\"", "type=\"range\"", "type=\"date\"", "<select", "<input type=\"checkbox\"",
		"<details", "<summary>GoalSpec</summary>", "<pre", "<code",
		"data-fari-slot-mount=\"kpi_strip\"", "data-fari-slot-mount=\"model_badge\" data-fari-slot-param=\"argon\"",
		"<table", "<thead", "<tbody", "<tr", "aria-sort=\"ascending\"",
		"<svg", "<g", "<rect", "<circle", "<line", "<path", "<text", "<dialog",
		"data-fari-input-slot=", "data-fari-submit-slot=",
	} {
		if !strings.Contains(f.HTML, want) {
			log.Fatalf("HTML missing %s\n%s", want, f.HTML)
		}
	}
	if strings.Contains(f.HTML, "</input>") {
		log.Fatal("void <input> must not emit </input>")
	}
	// Verify loop-qualified keys differentiate colliding item keys across loops.
	keys := map[string]bool{}
	pickAllCount := 0
	for _, b := range f.Bindings {
		keys[b.Key] = true
		if b.Intent.Tag() == surf.IntentTagPickStatus && b.Intent == mustPickStatusAll() {
			pickAllCount++
		}
	}
	if !keys["0:shared"] || !keys["1:shared"] {
		log.Fatalf("expected loop-qualified keys 0:shared and 1:shared, got %+v", f.Bindings)
	}
	if pickAllCount < 2 {
		log.Fatalf("expected >=2 PickStatus(All) bindings from button and fixed select, got %d", pickAllCount)
	}
	if !strings.Contains(f.HTML, ` + "`" + `<option value="All" selected>All</option>` + "`" + `) {
		log.Fatalf("expected selected All option in HTML:\n%s", f.HTML)
	}
	fmt.Println("GO_V3_OK")
}

func mustPickStatusAll() surf.Intent {
	act, err := surf.NewIntentPickStatus(surf.StatusEnumAll)
	if err != nil {
		panic(err)
	}
	return act
}
`
	if err := os.WriteFile(filepath.Join(goDir, "main.go"), []byte(mainGo), 0600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "run", ".")
	cmd.Dir = goDir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil || !strings.Contains(string(out), "GO_V3_OK") {
		t.Fatalf("generated Go v3 run failed: err=%v\n%s", err, out)
	}

	goContract := jsSurfExtractDigest(t, jsSurfGoContractRe, goOut, "Go FariContractSHA256")
	goSource := jsSurfExtractDigest(t, jsSurfGoSourceRe, goOut, "Go SourceSHA256")

	var esmCode []byte
	for _, format := range []JSFormat{JSFormatESM, JSFormatCJS, JSFormatIIFE} {
		opt := JSOptions{
			Format:    format,
			Global:    "ArchiveV3",
			EmitDTS:   true,
			JSDoc:     true,
			SourceMap: true,
		}
		js1, err := EmitJSSurface(src, opt)
		if err != nil {
			t.Fatalf("EmitJSSurface(v3, %s) #1: %v", format, err)
		}
		js2, err := EmitJSSurface(src, opt)
		if err != nil {
			t.Fatalf("EmitJSSurface(v3, %s) #2: %v", format, err)
		}
		if !bytes.Equal(js1.Code, js2.Code) || !bytes.Equal(js1.DTS, js2.DTS) {
			t.Fatalf("v3 format=%s non-deterministic", format)
		}
		assertSafeJSOutput(t, js1.Code)
		if js1.FARIContractSHA256 != goContract {
			t.Fatalf("v3 format=%s contract SHA mismatch: %s vs %s", format, js1.FARIContractSHA256, goContract)
		}
		if js1.SourceSHA256 != goSource {
			t.Fatalf("v3 format=%s source SHA mismatch: %s vs %s", format, js1.SourceSHA256, goSource)
		}
		code := string(js1.Code)
		for _, want := range []string{
			`FARI_ABI = "fari.html/3"`,
			`FARI_PROFILE = "surface-v3"`,
			"function resolveBinding(",
		} {
			if !strings.Contains(code, want) {
				t.Errorf("v3 format=%s missing %q", format, want)
			}
		}
		for _, wantDTS := range []string{
			"export type BindingEvent =",
			"export interface SelectOption",
			"export declare function resolveBinding(",
		} {
			if !strings.Contains(string(js1.DTS), wantDTS) {
				t.Errorf("v3 format=%s .d.ts missing %q", format, wantDTS)
			}
		}
		if format == JSFormatESM {
			esmCode = js1.Code
		}
	}

	jsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(jsDir, "surf.mjs"), esmCode, 0600); err != nil {
		t.Fatal(err)
	}
	driver := `import * as S from './surf.mjs';

if (S.FARI_ABI !== 'fari.html/3' || S.FARI_PROFILE !== 'surface-v3') {
  throw new Error('wrong metadata');
}
const model = S.decodeModel({
  query: 'hello',
  brightness: 120,
  from_date: '2026-01-01',
  machine: 'm1',
  machines: [{ value: 'm1', label: 'Machine 1', disabled: false }],
  status: 'Active',
  include_children: true,
  goal_open: true,
  modal_open: true,
  is_current: true,
  disabled_input: false,
  long_prompt: 'A'.repeat(4096),
  code_snip: 'code()',
  status_msg: 'Ready',
  sort_dir: 'Ascending',
  route_params: { swarm: 'sw-1' },
  rows: [{ id: 'shared', title: 'Row 1' }],
  pills: [{ id: 'shared', label: 'Pill 1' }],
  svg_d: 'M0 0 L10 10',
});
const frame = S.render(model);
const kinds = new Set();
function walk(ns) {
  for (const n of ns) {
    kinds.add(n.kind);
    if (n.children) walk(n.children);
  }
}
walk(frame.nodes);
for (const k of [
  'landmark', 'heading', 'status', 'form', 'label', 'input', 'select',
  'checkbox', 'disclosure', 'pre', 'code', 'button', 'slot', 'table',
  'thead', 'tbody', 'tr', 'th', 'td', 'link', 'svg', 'svg_g',
  'svg_rect', 'svg_circle', 'svg_line', 'svg_path', 'svg_text', 'dialog',
]) {
  if (!kinds.has(k)) throw new Error('missing node kind ' + k);
}

// Check loop-qualified binding keys across sequential loops.
const bKeys = frame.bindings.map(b => b.key);
if (!bKeys.includes('0:shared') || !bKeys.includes('1:shared')) {
  throw new Error('missing loop-qualified keys: ' + JSON.stringify(bKeys));
}

// Check input eventSlots + resolveBinding with valid and invalid rawValue.
const searchBind = frame.bindings.find(b => b.event === 'input' && b.intent.tag === 'SearchInput');
if (!searchBind || searchBind.valueField !== 'q') throw new Error('bad search binding');
const resolvedSearch = S.resolveBinding(searchBind, 'updated query');
if (resolvedSearch.tag !== 'SearchInput' || resolvedSearch.q !== 'updated query') {
  throw new Error('resolveBinding search mismatch');
}

const rangeBind = frame.bindings.find(b => b.event === 'input' && b.intent.tag === 'PickBrightness');
const resolvedRange = S.resolveBinding(rangeBind, 150);
if (resolvedRange.val !== 150) throw new Error('resolveBinding range mismatch');

let rangeRejected = false;
try { S.resolveBinding(rangeBind, 999); } catch (e) { rangeRejected = e instanceof S.FariError; }
if (!rangeRejected) throw new Error('expected range rejection');

let boolRejected = false;
try { S.resolveBinding(rangeBind, true); } catch (e) { boolRejected = e instanceof S.FariError; }
if (!boolRejected) throw new Error('expected bool-for-range rejection');

// Check nullary enum literal intent args, select(value=EnumLit), and sanitized valueField ('from').
const fixedSelBind = frame.bindings.find(b => b.event === 'change' && b.valueField === 'st' && b.intent.st === 'All');
const btnAllBind = frame.bindings.find(b => b.event === 'activate' && b.intent.tag === 'PickStatus' && b.intent.st === 'All');
if (!fixedSelBind || !btnAllBind) {
  throw new Error('missing PickStatus(All) bindings in JS');
}
if (S.resolveBinding(fixedSelBind, 'Completed').st !== 'Completed') {
  throw new Error('resolveBinding select enum literal failed');
}
if (S.resolveBinding(fixedSelBind).st !== 'All') {
  throw new Error('resolveBinding undefined rawValue should preserve intent');
}
let nullRejected = false;
try { S.resolveBinding(searchBind, null); } catch (e) { nullRejected = e instanceof S.FariError; }
if (!nullRejected) throw new Error('expected null rejection in JS resolveBinding');

const dateBind = frame.bindings.find(b => b.event === 'change' && b.valueField === 'from');
if (!dateBind || S.resolveBinding(dateBind, '2026-03-01').from !== '2026-03-01') {
  throw new Error('resolveBinding date with field name from failed');
}

// Check disabled input suppresses its bindings.
const disabledModel = Object.assign({}, model, { disabled_input: true });
const disFrame = S.render(disabledModel);
if (disFrame.bindings.some(b => b.intent.tag === 'SearchInput' || b.intent.tag === 'SearchSubmit')) {
  throw new Error('disabled input must not emit bindings');
}

// Check MachineStore transitions from resolved binding.
const store = new S.MachineStore();
const openBind = frame.bindings.find(b => b.event === 'submit');
store.dispatch(S.resolveBinding(openBind));
if (store.getSnapshot().tag !== 'Open') throw new Error('expected Open state');
const dismissBind = frame.bindings.find(b => b.event === 'dismiss');
store.dispatch(S.resolveBinding(dismissBind));
if (store.getSnapshot().tag !== 'Closed') throw new Error('expected Closed state');

if (typeof print === 'function') print('JS_V3_OK');
else console.log('JS_V3_OK');
`
	driverPath := filepath.Join(jsDir, "driver.mjs")
	if err := os.WriteFile(driverPath, []byte(driver), 0600); err != nil {
		t.Fatal(err)
	}
	// Exercise the same ES module on every available engine. A failure on
	// one runtime must remain visible even if the other succeeds.
	ran := false
	for _, engine := range []string{"gjs", "node"} {
		path, err := exec.LookPath(engine)
		if errors.Is(err, exec.ErrNotFound) {
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		ran = true
		t.Run(engine, func(t *testing.T) {
			args := []string{driverPath}
			if engine == "gjs" {
				args = []string{"-m", driverPath}
			}
			out, err := exec.Command(path, args...).CombinedOutput()
			if err != nil || !bytes.Contains(out, []byte("JS_V3_OK")) {
				t.Fatalf("%s v3 runtime test failed: err=%v\n%s", engine, err, out)
			}
		})
	}
	if !ran {
		t.Skip("JS ESM runtime verification requires gjs or node")
	}
}
