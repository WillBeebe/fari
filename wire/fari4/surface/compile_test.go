package surface

import (
	"bytes"
	"encoding/json"
	"os"
	"reflect"
	"strings"
	"testing"
)

func fixture(t *testing.T, name string) []byte {
	t.Helper()
	b, e := os.ReadFile("testdata/" + name)
	if e != nil {
		t.Fatal(e)
	}
	return b
}

func TestTaskSteps(t *testing.T) {
	src := fixture(t, "task_steps.fari")
	if !IsSurface(src) {
		t.Fatal("surface not recognized")
	}
	p, e := Compile(src)
	if e != nil {
		t.Fatal(e)
	}
	if !bytes.Equal(p.Base, src[:bytes.Index(src, []byte("export surface"))]) || p.Module == nil || !p.Module.Admission.Rechecked {
		t.Fatal("lost or unchecked base Fari module")
	}
	if p.Bounds.Elements != 66 || p.Bounds.Actions != 64 || p.Bounds.Depth != 2 || p.Bounds.HTMLBytes < 2*256*6*64 || p.Bounds.BindingBytes > MaxBindings {
		t.Fatalf("incorrect resource summary: %+v", p.Bounds)
	}
	var want, got any
	if err := json.Unmarshal(fixture(t, "task_steps.plan.golden"), &want); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(p.PlanJSON, &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(want, got) {
		t.Fatalf("unexpected plan: %s", p.PlanJSON)
	}
	again, e := Compile(src)
	if e != nil || !bytes.Equal(p.PlanJSON, again.PlanJSON) {
		t.Fatal("nondeterministic compiler output", e)
	}
	changed, e := Compile(bytes.Replace(src, []byte("is-ok"), []byte("is-done"), 1))
	if e != nil || !bytes.Contains(changed.PlanJSON, []byte(`"Done":"is-done"`)) {
		t.Fatal("did not lower edited helper", e)
	}
}

const simple = `fari 4
record Prompt
    body : Utf8<1,128>
    active : Bool
    busy : Bool
end
choice Reply
    Allow
    Deny
end
export surface permission(prompt: Prompt) emits Reply
    group(label="Review", class="review")
        text(value=prompt.body)
        when prompt.active
            button(label="Allow", text="Allow", disabled=prompt.busy, activate=Allow)
            button(label="Deny", text="Deny", activate=Deny())
        end
    end
end
`

func TestPermissionSurface(t *testing.T) {
	p, err := Compile([]byte(simple))
	if err != nil {
		t.Fatal(err)
	}
	if p.Entry != "permission" || p.Input != "Prompt" || p.Intent != "Reply" || p.Bounds.Actions != 2 || p.Bounds.Elements != 4 || p.Bounds.TextNodes != 3 {
		t.Fatalf("incorrect surface summary: %+v", p.Bounds)
	}
	for _, s := range []string{`["choice",{"Allow":{},"Deny":{}}]`, `["when","m.active",`, `["text",["get","m.body"]]`, `"disabled":["get","m.busy"]`, `["Allow",{}]`} {
		if !bytes.Contains(p.PlanJSON, []byte(s)) {
			t.Errorf("missing %s in %s", s, p.PlanJSON)
		}
	}
}

func TestNoSurface(t *testing.T) {
	for _, s := range []string{"", "fari 2\nexport surface x", "fari 4\n# export surface x\n", "fari 4\ninput greeting : Ascii<1,64> = \"export surface x\""} {
		if IsSurface([]byte(s)) {
			t.Fatalf("misidentified %q", s)
		}
		if _, e := Compile([]byte(s)); e == nil {
			t.Fatalf("admitted %q", s)
		}
	}
}

func TestReject(t *testing.T) {
	source := string(fixture(t, "task_steps.fari"))
	tests := []struct{ name, from, to, code string }{
		{"unknown field", "s.label", "s.missing", "F4-TYPE"},
		{"labeled field", "Utf8<1,256>", "Utf8<1,256> @ {operator}", "F4-FLOW"},
		{"labeled control", "selected : Bool", "selected : Bool @ {operator}", "F4-FLOW"},
		{"unsafe integer", "Range<0,100>", "Range<0,9007199254740992>", "F4-BOUND"},
		{"encoded model budget", "    style    : Style", "    huge : Window<Utf8<1,256>,64>\n    style : Style", "F4-BUDGET"},
		{"validation steps", "    style    : Style", "    huge : Window<Window<Bool,64>,64>\n    second : Window<Window<Bool,64>,64>\n    style : Style", "F4-BUDGET"},
		{"unreachable branch", "Passive ->", "Task(other, rev) ->", "F4-SHADOW"},
		{"NUL escape", "Plan steps", "Plan\\x00steps", "F4-TYPE"},
		{"wrong case", "Task(id, g) ->", "Unknown(id, g) ->", "F4-TYPE"},
		{"incomplete", "Passive ->\n                        image(class=classes(\"board-step-seg\", tone(s.bucket)),\n                              label=s.label, title=s.label)", "", "F4-COVER"},
		{"wrong target", "ToggleTask(id, g)", "Delete(id, g)", "F4-TYPE"},
		{"wrong argument", "ToggleTask(id, g)", "ToggleTask(s.selected, g)", "F4-TYPE"},
		{"incompatible bound", "ToggleTask(id, g)", "ToggleTask(g, id)", "F4-TYPE"},
		{"wrong arity", "ToggleTask(id, g)", "ToggleTask(id)", "F4-SYNTAX"},
		{"branch leakage", "label=s.label, title=s.label)", "label=g, title=s.label)", "F4-TYPE"},
		{"unrefined field", "s.label", "s.target.id", "F4-TYPE"},
		{"reserved path", "s.label", "s.constructor", "F4-TYPE"},
		{"shadow", "Task(id, g) ->", "Task(m, g) ->", "F4-SHADOW"},
		{"repeated match", "Task(id, g) ->", "Task(id, g) ->\n                        match s.target", "F4-SHADOW"},
		{"unknown operation", "image(", "script(", "F4-TARGET"},
		{"inline handler", "title=s.label", "onclick=s.label", "F4-TYPE"},
		{"duplicate property", "title=s.label", "label=s.label", "F4-TYPE"},
		{"empty label", "label=s.label", "label=\" \"", "F4-TYPE"},
		{"missing label", "label=s.label, title=s.label", "title=s.label", "F4-TYPE"},
		{"bad maximum", "max=100", "max=99", "F4-BOUND"},
		{"wrong progress type", "value=m.percent", "value=m.style", "F4-TYPE"},
		{"bad key", "key s.key", "key s.label", "F4-TYPE"},
		{"window", "Window<Segment,64>", "Window<Segment,65>", "F4-BUDGET"},
		{"too many actions", "when nonempty(m.segments)", "button(label=\"Static\", activate=ToggleTask(\"task\", \"1\"))\n    when nonempty(m.segments)", "F4-BUDGET"},
		{"too much escaped text", "pressed=s.selected", "text=s.label, pressed=s.selected", "F4-BUDGET"},
		{"overlong label", "Utf8<1,256>", "Utf8<1,257>", "F4-BUDGET"},
		{"overlarge model", "Utf8<1,256>", "Utf8<1,1024>", "F4-BUDGET"},
		{"unsupported guard", "when nonempty(m.segments)", "when m.percent", "F4-TYPE"},
		{"nested loop", "match s.target", "each t in m.segments key t.key\n                match s.target", "F4-BUDGET"},
		{"multiple roots", "match s.target", "text(value=s.label)\n                match s.target", "F4-TYPE"},
		{"missing root", "match s.target", "when s.selected\n                match s.target", "F4-TYPE"},
		{"unchecked class", "class=\"sr-only\"", "class=m.style", "F4-SYNTAX"},
		{"unsafe class literal", "is-ok", "unsafe class", "F4-TYPE"},
		{"wrong table input", "tone(s.bucket)", "tone(m.style)", "F4-TYPE"},
		{"effectful helper", "! {}", "! {present}", "F4-TARGET"},
		{"extra declaration", "export surface", "export surface other(m: Steps) emits Intent\ntext(value=\"A\")\nend\nexport surface", "F4-SYNTAX"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			s := strings.Replace(source, test.from, test.to, 1)
			if s == source {
				t.Fatal("test mutation missed source")
			}
			if test.name == "missing root" {
				s = strings.Replace(s, "                end\n", "                end\n                end\n", 1)
			}
			got, err := Compile([]byte(s))
			if got != nil || err == nil || !strings.Contains(err.Error(), test.code) {
				t.Fatalf("expected %s, got %v", test.code, err)
			}
		})
	}
}

func TestDepthAndMountedLimits(t *testing.T) {
	base := strings.Split(simple, "export surface")[0] + "export surface permission(m: Prompt) emits Reply\n"
	for _, body := range []string{
		strings.Repeat("group(label=\"Group\")\n", 8) + "text(value=m.body)\n" + strings.Repeat("end\n", 8),
		strings.Repeat("text(value=m.body)\n", MaxElements+1),
	} {
		if _, err := Compile([]byte(base + body + "end\n")); err == nil || !strings.Contains(err.Error(), "F4-BUDGET") {
			t.Fatalf("expected budget rejection, got %v", err)
		}
	}
}
