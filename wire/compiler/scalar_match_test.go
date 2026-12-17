package compiler

import (
	"bytes"
	"testing"
)

func TestScalarBoolMatch(t *testing.T) {
	const source = `fari 2
input disabled false
input active 0
input capacity 4
input override false
busy = match disabled | capacity | active | override
    true | _   | _              | _           -> true
    _    | _   | _              | not != true -> false
    _    | > 0 | >= capacity    | _           -> true
    _    | _   | 18446744073709551615 | _     -> true
    _    | _   | _              | _           -> false
end
answer = a <say> $busy
serve /busy $answer
`
	build := func(fn, route string) []byte {
		t.Helper()
		lib, err := CompileGoLibrary([]byte(source), GoLibraryOptions{Package: "policy", Function: fn, Route: route})
		if err != nil {
			t.Fatal(err)
		}
		return lib
	}
	direct := build("Busy", "/busy")
	if bytes.Contains(direct, []byte("[]uint16")) || !bytes.Contains(direct, []byte("in.Active >= in.Capacity")) {
		t.Fatalf("expected native comparisons:\n%s", direct)
	}
	if !bytes.Equal(direct, build("Busy", "/busy")) {
		t.Fatal("non-deterministic scalar decision output")
	}
	// Without -route the general emitter must still return Last and Routes.
	runTempGoTest(t, map[string][]byte{"busy.go": direct, "full.go": build("Full", "")}, `package policy_test
import (
	"testing"
	"example.org/t2nums/policy"
)
func TestParity(t *testing.T) {
	in := policy.DefaultBusyInput()
	if in.Capacity != 4 { t.Fatal(in) }
	for mask := range 4 {
		in.Disabled, in.Override = mask&1 != 0, mask&2 != 0
		for _, cap := range []uint64{0, 1, 4, ^uint64(0)} {
			in.Capacity = cap
			for _, n := range []uint64{0, 1, 3, 4, 5, ^uint64(0)} {
				in.Active = n
				got, err := policy.Busy(in)
				full, fullErr := policy.Full(policy.FullInput(in))
				if err != nil || fullErr != nil || got != full.Busy || len(full.Last) != 1 {
					t.Fatalf("%+v: direct=%v, %v full=%+v, %v", in, got, err, full, fullErr)
				}
			}
		}
	}
}
func TestNoAlloc(t *testing.T) {
	in := policy.DefaultBusyInput()
	if n := testing.AllocsPerRun(1000, func() {
		in.Active = (in.Active+1)%8
		got, err := policy.Busy(in)
		if err != nil || got != (in.Active >= in.Capacity) { t.Fatal(in, got, err) }
	}); n != 0 { t.Fatalf("allocations per decision: %v", n) }
}
`)
}

func TestScalarBoolMatchFallback(t *testing.T) {
	const tail = "\nend\nanswer = a <say> $result\nserve /ok $answer\n"
	cases := []struct{ name, body string }{
		{"glyph input", "input x <01>\nresult = match x\n<01> -> true\n_ -> false"},
		{"unused validated input", "input x 0\ninput s \"\"\nresult = match x\n1 -> true\n_ -> false"},
		{"glyph comparison", "input x 0\nresult = match x\n<00><01> -> true\n_ -> false"},
		{"computed wildcard column", "input x 0\nresult = match 1 divided by x\n_ -> false"},
		{"computed operand", "input x 0\nresult = match x\n== 1 divided by x -> true\n_ -> false"},
		{"recourse", "input x 0\nresult = match x\n1 -> true\n_ -> false\nrecourse -> false"},
		{"failure", "input x 0\nresult = match x\n1 -> fail \"bad\"\n_ -> false"},
		{"dynamic result", "input x true\nresult = match x\n_ -> x"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			src := []byte("fari 2\n" + tc.body + tail)
			lib, err := CompileGoLibrary(src, GoLibraryOptions{Package: "policy", Function: "Check", Route: "/ok"})
			if err != nil {
				t.Fatal(err)
			}
			if bytes.Contains(lib, []byte("\tswitch {")) || !bytes.Contains(lib, []byte("var l_result_")) {
				t.Fatalf("expected general emitter:\n%s", lib)
			}
		})
	}
}
