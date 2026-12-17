package hedge

import (
	"bufio"
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
)

func TestPolicyGeneratedUpToDate(t *testing.T) {
	policyPath := filepath.Join("..", "..", "examples", "fari2", "hedge_policy.fari")
	src, err := os.ReadFile(policyPath)
	if err != nil {
		t.Fatalf("read %s: %v", policyPath, err)
	}
	want, err := compiler.CompileGoLibrary(src, compiler.GoLibraryOptions{Package: "hedge"})
	if err != nil {
		t.Fatalf("CompileGoLibrary(%s): %v", policyPath, err)
	}
	got, err := os.ReadFile("policy_gen.go")
	if err != nil {
		t.Fatalf("read policy_gen.go: %v", err)
	}
	if !bytes.Equal(got, want) {
		t.Fatalf("policy_gen.go differs from compiler.CompileGoLibrary(%s); run go generate ./hedge", policyPath)
	}
}

func TestPolicyGenStdlibOnly(t *testing.T) {
	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, "policy_gen.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse policy_gen.go: %v", err)
	}
	for _, imp := range f.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		if strings.Contains(path, ".") {
			t.Fatalf("policy_gen.go imports non-stdlib package %q", path)
		}
	}
}

func expectedScreen(sound, floor uint64) (ruling string) {
	if sound > 100 {
		return "deny"
	}
	if sound < floor {
		return "deny"
	}
	return "defer"
}

func expectedTriage(survivors, nobody, lead, done, depthLeft, widenAt, clear, stop uint64) (ruling, value string) {
	if nobody > 100 || done > 100 || lead > 100 {
		return "escalate", "caller"
	}
	var verdict string
	switch {
	case survivors == 0:
		verdict = "widen"
	case nobody >= widenAt:
		verdict = "widen"
	case done >= stop:
		verdict = "stop"
	case lead >= clear:
		verdict = "refine"
	default:
		verdict = "split"
	}
	switch {
	case verdict == "stop":
		return "grant", "top"
	case verdict == "widen" && depthLeft == 0:
		return "escalate", "caller"
	case depthLeft == 0:
		return "defer", "top"
	case verdict == "widen":
		return "escalate", "next-tier"
	case verdict == "refine":
		return "defer", "top"
	default:
		return "defer", "keep"
	}
}

func TestPolicyOracleParity(t *testing.T) {
	rows := make(map[string]string, 26547)

	for _, floor := range []uint64{20, 40, 60} {
		for sound := uint64(0); sound <= 100; sound++ {
			in := DefaultScreenInput()
			in.Sound, in.Floor = sound, floor
			r, err := Screen(in)
			if err != nil {
				t.Fatalf("Screen(%+v): %v", in, err)
			}
			want := expectedScreen(sound, floor)
			if r.Ruling != want {
				t.Fatalf("Screen(%d, %d) = %q, want %q", sound, floor, r.Ruling, want)
			}
			key := fmt.Sprintf("screen %d %d", sound, floor)
			rows[key] = r.Ruling
		}
	}

	thresholds := [][3]uint64{{50, 25, 80}, {60, 15, 90}, {35, 40, 70}}
	for _, th := range thresholds {
		for _, survivors := range []uint64{0, 1, 2, 5} {
			for _, nobody := range []uint64{0, 34, 35, 49, 50, 51, 59, 60, 100} {
				for _, lead := range []uint64{0, 14, 15, 24, 25, 26, 39, 40, 100} {
					for _, done := range []uint64{0, 69, 70, 79, 80, 81, 89, 90, 100} {
						for _, depthLeft := range []uint64{0, 1, 3} {
							in := DefaultTriageInput()
							in.Survivors, in.Nobody, in.Lead, in.Done, in.DepthLeft = survivors, nobody, lead, done, depthLeft
							in.WidenAt, in.Clear, in.Stop = th[0], th[1], th[2]
							r, err := Triage(in)
							if err != nil {
								t.Fatalf("Triage(%+v): %v", in, err)
							}
							wantR, wantV := expectedTriage(survivors, nobody, lead, done, depthLeft, th[0], th[1], th[2])
							if r.Ruling != wantR || r.Value != wantV {
								t.Fatalf("Triage(%+v) = (%q, %q), want (%q, %q)", in, r.Ruling, r.Value, wantR, wantV)
							}
							key := fmt.Sprintf("triage %d %d %d %d %d %d %d %d",
								survivors, nobody, lead, done, depthLeft, th[0], th[1], th[2])
							rows[key] = r.Ruling + " " + r.Value
						}
					}
				}
			}
		}
	}

	if len(rows) != 26547 {
		t.Fatalf("generated %d grid rows, want 26547", len(rows))
	}

	// Verify recourse paths for out-of-range inputs.
	for _, bad := range []uint64{101, 255, math.MaxUint64} {
		sr, err := Screen(ScreenInput{Sound: bad, Floor: 40})
		if err != nil || sr.Ruling != "deny" {
			t.Fatalf("Screen(sound=%d) = (%+v, %v), want deny via recourse", bad, sr, err)
		}
		for _, tc := range []TriageInput{
			{Survivors: 1, Nobody: bad, Done: 90, Lead: 50, DepthLeft: 2, WidenAt: 50, Stop: 80, Clear: 25},
			{Survivors: 1, Nobody: 10, Done: bad, Lead: 50, DepthLeft: 2, WidenAt: 50, Stop: 80, Clear: 25},
			{Survivors: 1, Nobody: 10, Done: 50, Lead: bad, DepthLeft: 2, WidenAt: 50, Stop: 80, Clear: 25},
		} {
			tr, err := Triage(tc)
			if err != nil || tr.Ruling != "escalate" || tr.Value != "caller" {
				t.Fatalf("Triage(%+v) = (%+v, %v), want escalate caller via recourse", tc, tr, err)
			}
		}
	}

	// Optional external oracle file parity check via FARI_HEDGE_ORACLE.
	if oraclePath := os.Getenv("FARI_HEDGE_ORACLE"); oraclePath != "" {
		f, err := os.Open(oraclePath)
		if err != nil {
			t.Fatalf("open FARI_HEDGE_ORACLE %q: %v", oraclePath, err)
		}
		defer f.Close()

		sc := bufio.NewScanner(f)
		seen := 0
		for sc.Scan() {
			line := sc.Text()
			lhs, rhs, ok := strings.Cut(line, " = ")
			if !ok {
				t.Fatalf("malformed oracle line %d: %q", seen+1, line)
			}
			got, ok := rows[lhs]
			if !ok {
				t.Fatalf("oracle line %d unknown key %q", seen+1, lhs)
			}
			if got != rhs {
				t.Fatalf("oracle mismatch at %q: got %q, want %q", lhs, got, rhs)
			}
			seen++
		}
		if err := sc.Err(); err != nil {
			t.Fatalf("scan oracle: %v", err)
		}
		if seen != len(rows) {
			t.Fatalf("oracle had %d lines, want %d", seen, len(rows))
		}
	}
}
