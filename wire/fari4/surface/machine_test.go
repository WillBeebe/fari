package surface

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestMachineOptIn(t *testing.T) {
	ordinary, err := Compile(fixture(t, "task_steps.fari"))
	if err != nil {
		t.Fatal(err)
	}
	if ordinary.ABI != ABI || ordinary.Machine != nil || fmt.Sprintf("%x", sha256.Sum256(ordinary.PlanJSON)) != "d4c8013893eaa4e9d59a0233069fd85b87b70429a8b6ea658dd9322bdf7f2442" {
		t.Fatal("v1 plan bytes changed")
	}
	source := fixture(t, "selection.fari")
	p, err := Compile(source)
	if err != nil {
		t.Fatal(err)
	}
	if p.ABI != MachineABI || p.Machine == nil {
		t.Fatal("missing machine")
	}
	const want = `{"state":"Selection","update":"update","initial":{"tag":"Empty"},"cases":{
      "Empty":{"ToggleTask":["make","Selected",{"id":["get","event.id"]}],"ClearSelection":["make","Empty",{}]},
      "Selected":{"ToggleTask":["ifEq",["get","state.id"],["get","event.id"],["make","Empty",{}],["make","Selected",{"id":["get","event.id"]}]],"ClearSelection":["make","Empty",{}]}
    }}`
	var expected Machine
	if err := json.Unmarshal([]byte(want), &expected); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(*p.Machine, expected) {
		t.Fatalf("unexpected machine: %s", p.PlanJSON)
	}
	renamed := strings.NewReplacer("state:", "prior:", "event:", "message:", "state | event", "prior | message", "(old)", "(saved)", "old ==", "saved ==").Replace(string(source))
	p2, err := Compile([]byte(renamed))
	if err != nil || !bytes.Equal(p.PlanJSON, p2.PlanJSON) {
		t.Fatalf("local names escaped into the ABI: %v", err)
	}
	// Cross-check every pair and both outcomes of payload equality against
	// the checked decision in the independent Fari reference interpreter.
	st := spec.NominalID{Module: p.Module.Module, Name: "Selection"}
	ev := spec.NominalID{Module: p.Module.Module, Name: "Intent"}
	empty := interp.CtorVal(st, "Empty", 1)
	selected := func(id string) interp.Value { return interp.CtorVal(st, "Selected", 2, interp.StringVal(id)) }
	toggle := func(id string) interp.Value {
		return interp.CtorVal(ev, "ToggleTask", 1, interp.StringVal(id), interp.StringVal("42"))
	}
	clear := interp.CtorVal(ev, "ClearSelection", 2)
	for _, test := range []struct{ prev, event, next interp.Value }{
		{empty, clear, empty}, {empty, toggle("x"), selected("x")},
		{selected("x"), toggle("x"), empty}, {selected("x"), toggle("y"), selected("y")}, {selected("x"), clear, empty},
	} {
		res, err := interp.Eval(p.Module, p.Machine.Update, []interp.Value{test.prev, test.event}, interp.DefaultConfig())
		if err != nil {
			t.Fatal(err)
		}
		if res.Value.Variant != test.next.Variant || len(res.Value.Elems) != len(test.next.Elems) || len(test.next.Elems) > 0 && res.Value.Elems[0].Str != test.next.Elems[0].Str {
			t.Fatalf("%v with %v returned %v, want %v", test.prev, test.event, res.Value, test.next)
		}
	}
}

const switchSource = `fari 4
choice Phase
    Idle
    Active
end
choice Event
    Start
    Stop
end
record View
    busy : Bool
end
decision reduce(prior: Phase, input: Event) -> Phase ! {}
    return match prior | input
        Idle | Start -> Active
        _ | Stop -> Idle
        _ | _ -> prior
    end
end
export surface monitor(m: View) emits Event using reduce from Idle
    button(label="Start", disabled=m.busy, activate=Start)
end
`

func TestNullaryMachine(t *testing.T) {
	p, err := Compile([]byte(switchSource))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(p.PlanJSON, []byte(`"Phase":["choice",{"Active":{},"Idle":{}}]`)) ||
		!reflect.DeepEqual(p.Machine.Cases["Active"]["Start"], []any{"state"}) ||
		!reflect.DeepEqual(p.Machine.Cases["Idle"]["Start"], []any{"make", "Active", map[string]any{}}) {
		t.Fatalf("wrong wildcard expansion: %s", p.PlanJSON)
	}
}

func TestMachineScalarFields(t *testing.T) {
	const source = `fari 4
choice Color
    Blue
    Green
end
choice Mode
    Blank
    Pref(c: Color, enabled: Bool, count: Range<0,99>, label: Utf8<1,64>)
end
choice Action
    SetPref(c: Color, enabled: Bool, count: Range<0,99>, label: Utf8<1,64>)
end
record Settings
    c: Color
    enabled: Bool
    count: Range<0,99>
    label: Utf8<1,64>
end
decision apply(old: Mode, action: Action) -> Mode ! {}
    return match old | action
        _ | SetPref(c, b, n, s) -> Pref(c, b, n, s)
    end
end
export surface settings(m: Settings) emits Action using apply from Blank
    button(label=m.label, activate=SetPref(m.c, m.enabled, m.count, m.label))
end
`
	p, err := Compile([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"c", "enabled", "count", "label"} {
		if !bytes.Contains(p.PlanJSON, []byte(`["get","event.`+name+`"]`)) {
			t.Fatalf("missing %s in %s", name, p.PlanJSON)
		}
	}
}

func TestMachineRejects(t *testing.T) {
	src := string(fixture(t, "selection.fari"))
	for _, tc := range []struct{ name, from, to, code string }{
		{"missing reducer", "using update", "using absent", "F4-TYPE"},
		{"refrain", "decision update", "refrain update", "F4-TYPE"},
		{"initial payload", "from Empty", "from Selected", "F4-TYPE"},
		{"unknown initial", "from Empty", "from Lost", "F4-TYPE"},
		{"missing pair", "_             | ClearSelection", "Empty         | ClearSelection", "F4-COVER"},
		{"wrong condition", "old == id", "old != id", "F4-TYPE"},
		{"literal comparison", "old == id", "old == \"x\"", "F4-TYPE"},
		{"literal constructor", "Selected(id)", "Selected(\"fixed\")", "F4-TYPE"},
		{"too deep", "if old == id then Empty else Selected(id)", strings.Repeat("if old == id then Empty else ", 9) + "Selected(id)", "F4-BUDGET"},
		{"non-scalar", "generation: Attempt)", "generation: Window<Attempt,2>)", "F4-TYPE"},
		{"hidden effect", "! {}", "! {clock}", "F4-TARGET"},
		{"type mismatch", "Selected(id: Key)", "Selected(id: Ascii<1,100>)", "F4-TYPE"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			text := strings.Replace(src, tc.from, tc.to, 1)
			if text == src {
				t.Fatal("fixture drift")
			}
			p, err := Compile([]byte(text))
			if p != nil || err == nil || !strings.Contains(err.Error(), tc.code) {
				t.Fatalf("want %s, got %v", tc.code, err)
			}
		})
	}
}

func TestMachineBudgets(t *testing.T) {
	cases := func(prefix string, n int) string {
		var b strings.Builder
		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "    %s%d\n", prefix, i)
		}
		return b.String()
	}
	product := func(n int) []byte {
		text := strings.Replace(switchSource, "    Active\n", "    Active\n"+cases("S", n-2), 1)
		text = strings.Replace(text, "    Stop\n", "    Stop\n"+cases("E", 14), 1)
		return []byte(text)
	}
	if _, err := Compile(product(16)); err != nil {
		t.Fatal(err)
	}
	if _, err := Compile(product(17)); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
		t.Fatalf("expected pair budget, got %v", err)
	}
	// No rule may evade the schema budget by ignoring a large payload.
	for _, tc := range []struct {
		n  int
		ty string
	}{{22, "Utf8<1,256>"}, {256, "Ascii<1,1>"}} {
		fields := make([]string, tc.n)
		for i := range fields {
			fields[i] = fmt.Sprintf("f%d: %s", i, tc.ty)
		}
		text := strings.Replace(switchSource, "    Stop\n", "    Stop\n    Large("+strings.Join(fields, ", ")+")\n", 1)
		if _, err := Compile([]byte(text)); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
			t.Fatalf("expected %s payload budget, got %v", tc.ty, err)
		}
	}
}

func TestMachineWildcardExpansion(t *testing.T) {
	const source = `fari 4
choice Phase
    Idle
    Active
%send
choice Event
    Pick(a: Ascii<1,4>, b: Ascii<1,4>)
    Reset
end
record View
    title: Ascii<1,8>
end
decision step(s: Phase, e: Event) -> Phase ! {}
    return match s | e
        _ | Pick(a, b) -> %sActive
        _ | Reset -> Idle
    end
end
export surface app(m: View) emits Event using step from Idle
    button(label=m.title, activate=Reset)
end
`
	condition := strings.Repeat("if a == b then Idle else ", MaxMachineDepth)
	if _, err := Compile([]byte(fmt.Sprintf(source, "", condition))); err != nil {
		t.Fatal(err)
	}
	var extra strings.Builder
	for i := 0; i < 126; i++ {
		fmt.Fprintf(&extra, "    S%d\n", i)
	}
	// 128 x 2 is inside the tag-product budget. Expanding the wildcard
	// would repeat the same eight comparisons 128 times in the wire plan.
	if _, err := Compile([]byte(fmt.Sprintf(source, extra.String(), condition))); err == nil || !strings.Contains(err.Error(), "expanded transition table") {
		t.Fatalf("expected expanded plan budget, got %v", err)
	}
}
