package ui

import (
	"encoding/json"
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

type intKind struct {
	name string
	kind ir.TypeKind
	bits uint
}

var intKinds = []intKind{
	{"Int8", ir.TypeInt8, 8}, {"Int16", ir.TypeInt16, 16}, {"Int32", ir.TypeInt32, 32}, {"Int64", ir.TypeInt64, 64},
	{"UInt8", ir.TypeUInt8, 8}, {"UInt16", ir.TypeUInt16, 16}, {"UInt32", ir.TypeUInt32, 32}, {"UInt64", ir.TypeUInt64, 64},
}

func (k intKind) signed() bool { return strings.HasPrefix(k.name, "Int") }

var intOps = []struct{ name, body string }{
	{"add", "a + b"}, {"sub", "a - b"}, {"mul", "a * b"}, {"div", "a / b"}, {"rem", "a % b"},
	{"and", "a & b"}, {"or", "a | b"}, {"xor", "a ^ b"}, {"shl", "a << b"}, {"shr", "a >> b"},
	{"inv", "~a"}, {"neg", "-a"},
}

// TestIntegerOpsGoVsJSVsReference runs every integer operator on every integer width through
// the page's Go engine, the generated client and the reference evaluator. All three must give
// the same number, or all three must report an error: a UInt never drops below zero.
func TestIntegerOpsGoVsJSVsReference(t *testing.T) {
	var fields, fns, events, inits strings.Builder
	// The reference verifies its whole program on each call, so it gets one small program per function.
	reference := map[string]*ir.Program{}
	for i, k := range intKinds {
		fmt.Fprintf(&fields, "  a%d: %s\n  b%d: %s\n  r%d: %s\n", i, k.name, i, k.name, i, k.name)
		if i > 0 {
			inits.WriteString(", ")
		}
		fmt.Fprintf(&inits, "a%d: 0, b%d: 0, r%d: 0", i, i, i)
		for _, op := range intOps {
			if op.name == "neg" && !k.signed() {
				continue
			}
			name := fmt.Sprintf("%s%d", op.name, i)
			fn := fmt.Sprintf("export pure fn %s(a: %s, b: %s) -> %s\n  %s\nend\n", name, k.name, k.name, k.name, op.body)
			fns.WriteString(fn)
			alone, diags := frontend.Compile(name+".fari", []byte("fari 5\nexport application reference\n\n"+fn))
			if diags.HasErrors() {
				t.Fatalf("frontend.Compile(%s): %s", name, diags.Error())
			}
			reference[name] = alone.Program
			fmt.Fprintf(&events, "        on %s%d(x: Unit)\n            Page { ..state, r%d: %s%d(state.a%d, state.b%d) }\n        end\n",
				op.name, i, i, op.name, i, i, i)
		}
	}
	src := "fari 5\nexport application integers\n\nexport record Page\n" + fields.String() + "end\n\n" + fns.String() + `
ui numbers
    interactive true
    root Root
    escape_html true
    keyboard_nav true
    reduced_motion false
    component Root
        state Page
        init Page { ` + inits.String() + ` }
        on show(page: Page)
            page
        end
` + events.String() + `        view
            element "p" do
                text "numbers"
            end
    end
end
`
	compiled, diags := frontend.Compile("integers.fari", []byte(src))
	if diags.HasErrors() {
		t.Fatalf("frontend.Compile: %s", diags.Error())
	}
	opts := CompileOptions{AllowInteractive: true}
	out, err := CompileWebUI(compiled.Program, opts)
	if err != nil {
		t.Fatalf("CompileWebUI: %v", err)
	}

	type step struct {
		Event string `json:"event"`
		Kind  int    `json:"kind"`
		A     any    `json:"a"`
		B     any    `json:"b"`
	}
	var steps []step
	for i, k := range intKinds {
		var pairs [][2]any
		if k.signed() {
			// The client holds numbers as float64, so 64-bit operands stay on powers of two,
			// which it can represent exactly.
			top, low := int64(1)<<(k.bits-1)-1, -(int64(1) << (k.bits - 1))
			if k.bits == 64 {
				top = 1 << 62
			}
			for _, a := range []int64{0, 1, 7, -7, top, low} {
				for _, b := range []int64{0, 1, 2, 7, -1, -2, int64(k.bits), int64(k.bits) - 1, top, low} {
					pairs = append(pairs, [2]any{a, b})
				}
			}
		} else {
			top := uint64(math.MaxUint64) >> (64 - k.bits)
			if k.bits == 64 {
				top = 1 << 63
			}
			for _, a := range []uint64{0, 1, 7, top} {
				for _, b := range []uint64{0, 1, 2, 7, 8, uint64(k.bits), uint64(k.bits) - 1, top} {
					pairs = append(pairs, [2]any{a, b})
				}
			}
		}
		for _, op := range intOps {
			if op.name == "neg" && !k.signed() {
				continue
			}
			for _, p := range pairs {
				steps = append(steps, step{Event: fmt.Sprintf("%s%d", op.name, i), Kind: i, A: p[0], B: p[1]})
			}
		}
	}
	stepsJSON, err := json.Marshal(steps)
	if err != nil {
		t.Fatal(err)
	}
	raw := runGJSScript(t, out.ClientJS, `
import * as mod from './app.mjs';
const app = mod.createApp();
const blank = app.getViewModel().state;
print(JSON.stringify(`+string(stepsJSON)+`.map(({ event, kind, a, b }) => {
  app.dispatch('show', { ...blank, ['a' + kind]: a, ['b' + kind]: b });
  try {
    app.dispatch(event, null);
    return app.getViewModel().state['r' + kind];
  } catch (e) {
    return e.name + '.' + e.code;
  }
})));
`)
	var js []any
	if err := json.Unmarshal(raw, &js); err != nil {
		t.Fatalf("unmarshal gjs results: %v\nraw:\n%s", err, raw)
	}

	eng, err := NewEngine(compiled.Program, "numbers", opts)
	if err != nil {
		t.Fatalf("NewEngine: %v", err)
	}
	blank := eng.State().Record
	num := func(v any) Value {
		if u, ok := v.(uint64); ok {
			return VUint(u)
		}
		return VInt(v.(int64))
	}
	const trap = "FariUIError.BOUNDARY"
	bad := map[string]int{}
	for i, st := range steps {
		k := intKinds[st.Kind]
		refNum := func(v any) eval.Value {
			if u, ok := v.(uint64); ok {
				return eval.UIntValWithKind(u, k.kind)
			}
			return eval.IntValWithKind(v.(int64), k.kind)
		}
		var ref any = trap
		if res, err := eval.EvalFunc(reference[st.Event], st.Event, []eval.Value{refNum(st.A), refNum(st.B)}, nil); err == nil {
			ref = float64(res.Value.IntVal)
			if !k.signed() {
				ref = float64(res.Value.UintVal)
			}
		}

		state := map[string]Value{}
		for name, v := range blank {
			state[name] = v
		}
		state[fmt.Sprintf("a%d", st.Kind)], state[fmt.Sprintf("b%d", st.Kind)] = num(st.A), num(st.B)
		if err := eng.SetState(VRecord(state)); err != nil {
			t.Fatalf("SetState: %v", err)
		}
		var page any
		if err := eng.Dispatch(st.Event, VUnit()); err == nil {
			got := eng.State().Record[fmt.Sprintf("r%d", st.Kind)]
			page = float64(got.Int)
			if got.Kind == ValUint {
				page = float64(got.Uint)
			}
		} else if code, ok := ir.DiagCodeOf(err); ok && code == ir.ErrBound {
			page = trap
		} else {
			t.Fatalf("%s(%v, %v): %v", st.Event, st.A, st.B, err)
		}
		if page != ref || js[i] != ref {
			op := strings.TrimRight(st.Event, "0123456789")
			key := op + " " + k.name
			if bad[key]++; bad[key] <= 2 {
				t.Errorf("%s(%v, %v): reference %v, page Go %v, page JS %v", key, st.A, st.B, ref, page, js[i])
			}
		}
	}
	t.Logf("%d operations, %d operator and width pairs disagree", len(steps), len(bad))
}
