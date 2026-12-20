package surface

import (
	"bytes"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const v3KitchenSink = `fari 4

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
    PickDate(d: Ascii<0,10>)
    PickMachine(id: Ascii<0,64>)
    PickStatus(st: StatusEnum)
    ToggleChildren(on: Bool)
    ToggleGoal(open: Bool)
    SubmitFilter
    SortCol(col: Ascii<1,32>)
    SelectRow(id: Ascii<1,64>)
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
    status : StatusEnum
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
    long_prompt : Utf8<0,4096>
    code_snip : Ascii<0,4096>
    status_msg : Utf8<0,256>
    sort_dir : SortDir
    route_params : RouteParams
    rows : Window<TableRow,16>
    svg_d : Ascii<1,1024>
end

decision reduce(s: State, e: Intent) -> State ! {}
    return match s | e
        _ | DismissModal -> Closed
        _ | _ -> Open
    end
end

component row_view(r: TableRow)
    tr(activate=SelectRow(r.id))
        td(text=r.title)
        end
        td()
            link(route=Visualizer, params=r.id, text="Open", activate=NavLink(r.id))
        end
    end
end

export surface archive_v3(m: Model) emits Intent using reduce from Closed profile "surface-v3"
    landmark(role="main", label="Archive workspace", class="archive-main")
        heading(level=1, value="Archive Explorer", class="page-title")
        status(live="polite", atomic=true, value=m.status_msg, class="toast")
        form(label="Filters", submit=SubmitFilter, class="filter-form")
            label(for_key="q", text="Search")
            input(kind="search", label="Search runs", value=m.query, placeholder="Filter...", input=SearchInput(value), submit=SearchSubmit(value))
            input(kind="range", label="Brightness", value=m.brightness, min=20, max=200, step=1, input=PickBrightness(value))
            input(kind="date", label="From date", value=m.from_date, min="2020-01-01", max="2030-12-31", change=PickDate(value))
            select(label="Machine", value=m.machine, options=m.machines, change=PickMachine(value))
            select(label="Status", value=m.status, options=StatusEnum, change=PickStatus(value))
            checkbox(label="Include sub-swarms", checked=m.include_children, change=ToggleChildren(value))
        end
        disclosure(open=m.goal_open, label="Goal details", summary="GoalSpec", toggle=ToggleGoal(value))
            pre(value=m.long_prompt, class="prompt-pre")
            code(value=m.code_snip, class="prompt-code")
        end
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
                    use row_view(r)
                end
            end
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

func TestSurfaceV3CompileAndAllElements(t *testing.T) {
	p, err := Compile([]byte(v3KitchenSink))
	if err != nil {
		t.Fatalf("Compile(v3KitchenSink): %v", err)
	}
	if p.ABI != SurfaceV3ABI {
		t.Fatalf("ABI = %q, want %q", p.ABI, SurfaceV3ABI)
	}
	if p.Profile != ProfileV3 {
		t.Fatalf("Profile = %q, want %q", p.Profile, ProfileV3)
	}
	if p.Limits != LimitsFor(ProfileV3) {
		t.Fatalf("Limits mismatch: %+v", p.Limits)
	}
	if p.Machine == nil {
		t.Fatal("expected machine metadata on stateful surface-v3")
	}

	var decoded map[string]any
	if err := json.Unmarshal(p.PlanJSON, &decoded); err != nil {
		t.Fatalf("PlanJSON unmarshal: %v", err)
	}
	if decoded["abi"] != SurfaceV3ABI || decoded["profile"] != ProfileV3 {
		t.Fatalf("unexpected plan header: abi=%v profile=%v", decoded["abi"], decoded["profile"])
	}
	for _, needle := range []string{
		`["slot","kpi_strip"`,
		`["slot","model_badge"`,
		`"valueField"`, // not in PlanJSON; action tuple uses 4th arg:
	} {
		if needle == `"valueField"` {
			continue
		}
		if !bytes.Contains(p.PlanJSON, []byte(needle)) {
			t.Errorf("PlanJSON missing %s", needle)
		}
	}
	for _, actionNeedle := range []string{
		`"SearchInput",{"q":["value",["get","m.query"]]},"input","q"`,
		`"PickBrightness",{"val":["value",["get","m.brightness"]]},"input","val"`,
		`"PickStatus",{"st":["value",["get","m.status"]]},"change","st"`,
		`"ToggleChildren",{"on":["value",["get","m.include_children"]]},"change","on"`,
		`"ToggleGoal",{"open":["value",["get","m.goal_open"]]},"change","open"`,
		`"SubmitFilter",{},"submit"`,
		`"DismissModal",{},"dismiss"`,
	} {
		if !bytes.Contains(p.PlanJSON, []byte(actionNeedle)) {
			t.Errorf("PlanJSON missing action %s", actionNeedle)
		}
	}

	// Stateless surface-v3 must also emit fari.html/3.
	stateless := strings.Replace(v3KitchenSink, "using reduce from Closed profile \"surface-v3\"", "profile \"surface-v3\"", 1)
	ps, err := Compile([]byte(stateless))
	if err != nil {
		t.Fatalf("Compile(stateless v3): %v", err)
	}
	if ps.ABI != SurfaceV3ABI || ps.Profile != ProfileV3 || ps.Machine != nil {
		t.Fatalf("unexpected stateless v3 metadata: abi=%q profile=%q machine=%v", ps.ABI, ps.Profile, ps.Machine)
	}
}

func TestSurfaceV3DashboardCompatAndOptInRejections(t *testing.T) {
	// Default profile without `profile` clause must stay dashboard-v1 and reject v3 features.
	v1Base := `fari 4
choice Intent
    Act(q: Ascii<0,64>)
end
record Model
    label : Utf8<1,64>
    flag : Bool
    q : Ascii<0,64>
end
export surface v1(m: Model) emits Intent
%s
end
`
	p, err := Compile([]byte(fmt.Sprintf(v1Base, `    button(label=m.label, activate=Act(m.q))`)))
	if err != nil {
		t.Fatal(err)
	}
	if p.ABI != ABI || p.Profile != Profile || p.Limits != LimitsFor(Profile) {
		t.Fatalf("unexpected v1 metadata: %+v", p)
	}

	for _, tc := range []struct {
		name string
		body string
		code string
	}{
		{"v3 landmark rejected in v1", `landmark(role="main")
    text(value=m.label)
end`, "F4-TARGET"},
		{"v3 input rejected in v1", `input(kind="search", label="Search", value=m.q)`, "F4-TARGET"},
		{"v3 slot rejected in v1", `slot(name="kpi_strip")`, "F4-TARGET"},
		{"v3 expanded prop rejected in v1", `button(label=m.label, expanded=m.flag, activate=Act(m.q))`, "F4-TYPE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(fmt.Sprintf(v1Base, tc.body))); err == nil || !strings.Contains(err.Error(), tc.code) {
				t.Fatalf("want %s, got %v", tc.code, err)
			}
		})
	}

	// Unsupported profile rejected.
	badProf := strings.Replace(v3KitchenSink, `profile "surface-v3"`, `profile "surface-v4"`, 1)
	if _, err := Compile([]byte(badProf)); err == nil || !strings.Contains(err.Error(), "F4-TARGET") {
		t.Fatalf("expected F4-TARGET for unknown profile, got %v", err)
	}
}

func TestSurfaceV3BoundsAndLoops(t *testing.T) {
	head := `fari 4
choice Intent
    Ping(id: Ascii<1,16>)
end
record Item
    key : Ascii<1,16>
    lbl : Utf8<1,64>
end
record Model
    items : Window<Item,64>
    big_text : Utf8<0,4096>
    lbl : Utf8<1,64>
    wide : Utf8<1,256>
end
export surface bounds_v3(m: Model) emits Intent profile "surface-v3"
`
	// 8 sequential loops ok; 9 sequential loops rejected; nested loop rejected.
	loopSnippet := `each x in m.items key x.key
    text(value=x.lbl)
end
`
	// Use smaller windows so total elements stay within 512 (8 * 64 = 512).
	if _, err := Compile([]byte(head + strings.Repeat(loopSnippet, 8) + "end\n")); err != nil {
		t.Fatalf("expected 8 loops (512 elements) to pass: %v", err)
	}
	if _, err := Compile([]byte(head + strings.Repeat(loopSnippet, 9) + "end\n")); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
		t.Fatalf("expected 9th loop budget failure, got %v", err)
	}
	nested := head + `each a in m.items key a.key
    each b in m.items key b.key
        text(value=b.lbl)
    end
end
end
`
	if _, err := Compile([]byte(nested)); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
		t.Fatalf("expected nested loop failure, got %v", err)
	}

	// MaxElements=512 vs 513; MaxDepth=16 vs 17; MaxActions=256 vs 257.
	if _, err := Compile([]byte(head + strings.Repeat("text(value=m.lbl)\n", 512) + "end\n")); err != nil {
		t.Fatalf("512 elements should pass: %v", err)
	}
	if _, err := Compile([]byte(head + strings.Repeat("text(value=m.lbl)\n", 513) + "end\n")); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
		t.Fatalf("513 elements should fail: %v", err)
	}
	if _, err := Compile([]byte(head + strings.Repeat("group(label=\"G\")\n", 15) + "image(label=\"leaf\")\n" + strings.Repeat("end\n", 15) + "end\n")); err != nil {
		t.Fatalf("depth 16 should pass: %v", err)
	}
	if _, err := Compile([]byte(head + strings.Repeat("group(label=\"G\")\n", 16) + "image(label=\"leaf\")\n" + strings.Repeat("end\n", 16) + "end\n")); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
		t.Fatalf("depth 17 should fail: %v", err)
	}
	if _, err := Compile([]byte(head + strings.Repeat("button(label=m.lbl, activate=Ping(\"a\"))\n", 256) + "end\n")); err != nil {
		t.Fatalf("256 actions should pass: %v", err)
	}
	if _, err := Compile([]byte(head + strings.Repeat("button(label=m.lbl, activate=Ping(\"a\"))\n", 257) + "end\n")); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
		t.Fatalf("257 actions should fail: %v", err)
	}

	// MaxText=4096 allowed on text/pre/code, rejected on label; 4097 rejected in schema.
	if _, err := Compile([]byte(head + "pre(value=m.big_text)\ncode(value=m.big_text)\ntext(value=m.big_text)\nend\n")); err != nil {
		t.Fatalf("4096 text on pre/code/text should pass: %v", err)
	}
	if _, err := Compile([]byte(head + "button(label=m.big_text, activate=Ping(\"a\"))\nend\n")); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
		t.Fatalf("4096 text on button label should fail MaxLabel=256: %v", err)
	}
	if _, err := Compile([]byte(head + strings.Repeat("text(value=m.wide)\n", 400) + "end\n")); err == nil || !strings.Contains(err.Error(), "HTML bytes") {
		t.Fatalf("expected 512 KiB HTML bytes budget failure, got %v", err)
	}
	overText := strings.Replace(head, "Utf8<0,4096>", "Utf8<0,4097>", 1)
	if _, err := Compile([]byte(overText + "text(value=m.lbl)\nend\n")); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
		t.Fatalf("4097 text should fail: %v", err)
	}

	// MaxSvgChildren=64 ok, 65 fails.
	svgHead := head + `svg(viewBox="0 0 100 100", label="Chart")
`
	if _, err := Compile([]byte(svgHead + strings.Repeat("svg_rect(x=0, y=0, width=10, height=10)\n", 64) + "end\nend\n")); err != nil {
		t.Fatalf("64 svg children should pass: %v", err)
	}
	if _, err := Compile([]byte(svgHead + strings.Repeat("svg_rect(x=0, y=0, width=10, height=10)\n", 65) + "end\nend\n")); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
		t.Fatalf("65 svg children should fail: %v", err)
	}
}

func TestSurfaceV3ValidationRejections(t *testing.T) {
	base := `fari 4
choice Intent
    SetQ(q: Ascii<0,32>)
    SetB(v: Range<20,200>)
    SetFlag(on: Bool)
end
record Model
    q : Ascii<0,32>
    b : Range<20,200>
    on : Bool
end
export surface v3_neg(m: Model) emits Intent profile "surface-v3"
%s
end
`
	cases := []struct {
		name string
		body string
		code string
	}{
		{"table direct tr", `table(label="T")
    tr()
        td(text="x")
        end
    end
end`, "F4-TYPE"},
		{"tr outside table", `tr()
    td(text="x")
    end
end`, "F4-TYPE"},
		{"td outside tr", `td(text="x")
end`, "F4-TYPE"},
		{"svg html child", `svg(viewBox="0 0 10 10", label="S")
    text(value="bad")
end`, "F4-TYPE"},
		{"svg_rect outside svg", `svg_rect(x=0, y=0, width=1, height=1)`, "F4-TYPE"},
		{"svg missing label when not hidden", `svg(viewBox="0 0 10 10")
    svg_rect(x=0, y=0, width=1, height=1)
end`, "F4-TYPE"},
		{"bad svg_path d", `svg(viewBox="0 0 10 10", hidden=true)
    svg_path(d="M0 0 <script>")
end`, "F4-TYPE"},
		{"bad link route", `link(route="https://evil.example", text="Click")`, "F4-TYPE"},
		{"bad heading level", `heading(level=7, value="Title")`, "F4-BOUND"},
		{"range min > max", `input(kind="range", label="B", value=m.b, min=100, max=50, input=SetB(value))`, "F4-BOUND"},
		{"range value exceeds intent max", `input(kind="range", label="B", value=m.b, min=20, max=250, input=SetB(value))`, "F4-BOUND"},
		{"checkbox value sentinel type mismatch", `checkbox(label="On", checked=m.on, change=SetQ(value))`, "F4-TYPE"},
		{"button value sentinel forbidden", `button(label="Go", activate=SetQ(value))`, "F4-TYPE"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Compile([]byte(fmt.Sprintf(base, tc.body))); err == nil || !strings.Contains(err.Error(), tc.code) {
				t.Fatalf("want %s, got %v", tc.code, err)
			}
		})
	}
}

func TestSurfaceV3CausalGraphNonCollidingRoots(t *testing.T) {
	mask := evActivate | evInput | evChange | evSubmit | evDismiss
	nodes, edges := buildAdapterGraph(spec.Span{}, true, true, ProfileV3, mask)
	if d := cost.NewAnalyzer().CheckCausalGraph(nodes, edges, spec.Span{}); d != nil {
		t.Fatalf("CheckCausalGraph failed: %v", d)
	}
	byID := map[string]spec.ActivationNode{}
	for _, n := range nodes {
		byID[n.ID] = n
	}
	for _, id := range []string{"attach", "input", "show", "loss", "activate", "event:input", "event:change", "event:submit", "event:dismiss", "external-event"} {
		n, ok := byID[id]
		if !ok || !n.ExternalRoot {
			t.Fatalf("expected ExternalRoot %q in graph: %+v", id, n)
		}
	}
	edgeSet := map[string]bool{}
	for _, e := range edges {
		edgeSet[e.From+"->"+e.To] = true
	}
	if !edgeSet["input->tick"] {
		t.Fatal("lifecycle root 'input' must edge to 'tick'")
	}
	for _, ev := range []string{"event:input", "event:change", "event:submit", "event:dismiss"} {
		if !edgeSet[ev+"->intent"] {
			t.Fatalf("expected edge %s->intent", ev)
		}
	}
}
