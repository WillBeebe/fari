package surface_test

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/surface"
)

func TestComponentGoEquivalent(t *testing.T) {
	for _, name := range []string{"task_steps.fari", "selection.fari"} {
		t.Run(name, func(t *testing.T) {
			raw, err := os.ReadFile("testdata/" + name)
			if err != nil {
				t.Fatal(err)
			}
			src := string(raw)
			var expanded string
			if name == "task_steps.fari" {
				start := strings.Index(src, "                match s.target")
				end := strings.Index(src[start:], "\n            end") + start
				body := src[start:end]
				expanded = strings.Replace(src[:start]+"                use segment(s)"+src[end:], "export surface", "component segment(s: Segment)\n"+body+"\nend\nexport surface", 1)
			} else {
				line := "    button(label=t.label, text=t.label, activate=ToggleTask(t.id, t.generation))"
				expanded = strings.Replace(src, line, "    use taskView(t)", 1)
				expanded = strings.Replace(expanded, "export surface", "component taskView(t: Task)\n"+line+"\nend\nexport surface", 1)
			}
			a, err := fari4.CompileGoHTML(raw, "example")
			if err != nil {
				t.Fatal(err)
			}
			b, err := fari4.CompileGoHTML([]byte(expanded), "example")
			if err != nil {
				t.Fatal(err)
			}
			// Source digest deliberately records the original source, while the
			// generated renderer, types, contract digest and embedded plan match.
			aDigest := []byte(fmt.Sprintf("%x", sha256.Sum256(raw)))
			bDigest := []byte(fmt.Sprintf("%x", sha256.Sum256([]byte(expanded))))
			if !bytes.Equal(bytes.ReplaceAll(a, aDigest, []byte("SOURCE")), bytes.ReplaceAll(b, bDigest, []byte("SOURCE"))) {
				t.Fatal("generated Go differs beyond source digest")
			}
		})
	}
}

// These identifiers were legal before surface components existed. The pure
// prefix, plan, and generated renderer must survive the new syntax unchanged.
func TestComponentIdentifierCompatibility(t *testing.T) {
	const src = `fari 4
record Prompt
    component : Bool
    label : Utf8<1,20>
end
choice Event
    Ready
end
refrain identity(value: Bool) -> Bool ! {}
    component = value
    return component
end
export surface view(m: Prompt) emits Event
    when m.component
        text(value=m.label)
    end
end
`
	const decl = `component unused(x: Prompt)
    text(value=x.label)
end
`
	withComponent := strings.Replace(src, "export surface", decl+"export surface", 1)
	original, err := surface.Compile([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	expanded, err := surface.Compile([]byte(withComponent))
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(original.Base, expanded.Base) || !bytes.Equal(original.PlanJSON, expanded.PlanJSON) || original.Bounds != expanded.Bounds {
		t.Fatal("ordinary identifier changed pure prefix or plan")
	}
	a, err := fari4.CompileGoHTML([]byte(src), "example")
	if err != nil {
		t.Fatal(err)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(original.PlanJSON)); got != "d31a0aa59aebcfd565d6a14a9d2f9db7017b8b723583eebace7c0e610a39b2c5" {
		t.Fatalf("identifier fixture plan changed: %s", got)
	}
	if got := fmt.Sprintf("%x", sha256.Sum256(a)); got != "4104b8f859cd057b3885b0ae923848bb283a2e84a7a87cf4396b0ebe24ec8e71" {
		t.Fatalf("identifier fixture Go changed: %s", got)
	}
	b, err := fari4.CompileGoHTML([]byte(withComponent), "example")
	if err != nil {
		t.Fatal(err)
	}
	digestA := []byte(fmt.Sprintf("%x", sha256.Sum256([]byte(src))))
	digestB := []byte(fmt.Sprintf("%x", sha256.Sum256([]byte(withComponent))))
	if !bytes.Equal(bytes.ReplaceAll(a, digestA, []byte("SOURCE")), bytes.ReplaceAll(b, digestB, []byte("SOURCE"))) {
		t.Fatal("ordinary identifier changed generated Go")
	}
}
