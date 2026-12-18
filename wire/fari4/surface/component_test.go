package surface

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
)

func TestComponentsEquivalentPlans(t *testing.T) {
	src := string(fixture(t, "task_steps.fari"))
	start := strings.Index(src, "                match s.target")
	end := strings.Index(src[start:], "\n            end") + start
	body := src[start:end]
	component := "component segment(s: Segment)\n" + body + "\nend\n"
	transformed := strings.Replace(src[:start]+"                use segment(s)"+src[end:], "export surface", component+"export surface", 1)
	a, err := Compile([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Compile([]byte(transformed))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.PlanJSON, b.PlanJSON) || a.Bounds != b.Bounds || !bytes.Equal(a.Base, b.Base) {
		t.Fatalf("v1 output changed: %s", b.PlanJSON)
	}

	machine := strings.Replace(switchSource, "export surface", "component start(v: View)\n    button(label=\"Start\", disabled=v.busy, activate=Start)\nend\nexport surface", 1)
	machine = strings.Replace(machine, "    button(label=\"Start\", disabled=m.busy, activate=Start)\nend\n", "    use start(m)\nend\n", 1)
	a, err = Compile([]byte(switchSource))
	if err != nil {
		t.Fatal(err)
	}
	b, err = Compile([]byte(machine))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.PlanJSON, b.PlanJSON) || a.Bounds != b.Bounds || !bytes.Equal(a.Base, b.Base) {
		t.Fatalf("v2 output changed: %s", b.PlanJSON)
	}
}

func TestComponentsNestedAndHygienic(t *testing.T) {
	source := strings.Replace(simple, "export surface", `component inner(x: Prompt)
    text(value=x.body)
end
component outer(prompt: Prompt)
    use inner(prompt)
end
export surface`, 1)
	source = strings.Replace(source, "text(value=prompt.body)", "use outer(prompt)", 1)
	a, err := Compile([]byte(simple))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Compile([]byte(source))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.PlanJSON, b.PlanJSON) || a.Bounds != b.Bounds {
		t.Fatalf("nested expansion differs: %s", b.PlanJSON)
	}
}

func TestComponentsRejectInvalid(t *testing.T) {
	cases := []struct{ name, decl, call string }{
		{"unknown", "", "use absent(prompt)"},
		{"arity", "component part(x: Prompt)\n text(value=x.body)\nend\n", "use part()"},
		{"type", "component part(x: Reply)\n text(value=\"ok\")\nend\n", "use part(prompt)"},
		{"unbound unused", "component part(x: Prompt)\n text(value=prompt.body)\nend\n", "text(value=prompt.body)"},
		{"unknown type unused", "component part(x: Missing)\n text(value=\"ok\")\nend\n", "text(value=prompt.body)"},
		{"recursive unused", "component part(x: Prompt)\n use part(x)\nend\n", "text(value=prompt.body)"},
		{"mutual recursion", "component a(x: Prompt)\n use b(x)\nend\ncomponent b(x: Prompt)\n use a(x)\nend\n", "text(value=prompt.body)"},
		{"duplicate", "component part(x: Prompt)\n text(value=x.body)\nend\ncomponent part(x: Prompt)\n text(value=x.body)\nend\n", "text(value=prompt.body)"},
		{"duplicate param", "component part(x: Prompt, x: Prompt)\n text(value=x.body)\nend\n", "text(value=prompt.body)"},
		{"empty unused", "component part(x: Prompt)\nend\n", "text(value=prompt.body)"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := strings.Replace(simple, "export surface", tc.decl+"export surface", 1)
			src = strings.Replace(src, "text(value=prompt.body)", tc.call, 1)
			if _, err := Compile([]byte(src)); err == nil {
				t.Fatal("invalid component accepted")
			}
		})
	}
}

func TestComponentExpansionLimits(t *testing.T) {
	var decl strings.Builder
	for i := 0; i < maxComponentDepth+1; i++ {
		fmt.Fprintf(&decl, "component c%d(x: Prompt)\n", i)
		if i == maxComponentDepth {
			decl.WriteString(" text(value=x.body)\n")
		} else {
			fmt.Fprintf(&decl, " use c%d(x)\n", i+1)
		}
		decl.WriteString("end\n")
	}
	src := strings.Replace(simple, "export surface", decl.String()+"export surface", 1)
	if _, err := Compile([]byte(src)); err == nil {
		t.Fatal("excessive component nesting accepted")
	}
}

func TestComponentPathArgumentsAndBounds(t *testing.T) {
	src := `fari 4
record Child
    label : Utf8<1,10>
end
record Parent
    child : Child
end
choice Event
    Ready
end
component leaf(c: Child)
    text(value=c.label)
end
export surface view(m: Parent) emits Event
    use leaf(m.child)
end
`
	direct := strings.Replace(src, "component leaf(c: Child)\n    text(value=c.label)\nend\n", "", 1)
	direct = strings.Replace(direct, "use leaf(m.child)", "text(value=m.child.label)", 1)
	a, err := Compile([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Compile([]byte(direct))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(a.PlanJSON, b.PlanJSON) {
		t.Fatal("path argument changed plan")
	}
	repeated := strings.Replace(src, "    use leaf(m.child)", strings.Repeat("    use leaf(m.child)\n", MaxElements+1), 1)
	if _, err := Compile([]byte(repeated)); err == nil {
		t.Fatal("expanded mounted element bound not enforced")
	}
}
