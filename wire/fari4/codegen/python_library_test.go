package codegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari4/uses"
)

func pyTestCheckFari(t *testing.T, src string) *spec.ModuleIR {
	t.Helper()
	prof := spec.DefaultProfile()
	prof.Target = spec.TargetPython
	file, parseDiags := syntax.Parse([]byte(src), "test.fari", prof)
	if parseDiags.HasErrors() {
		t.Fatalf("syntax.Parse failed: %v", parseDiags.Err())
	}
	reg := spelling.NewRegistry()
	deps := spec.CheckerDeps{
		Bounds:   bounds.NewProver(),
		Uses:     uses.NewChecker(),
		Sessions: sessions.NewChecker(),
		Codecs:   reg,
		Cost:     cost.NewAnalyzer(),
	}
	mod, checkDiags := core.Check(file, deps, prof)
	if checkDiags.HasErrors() {
		t.Fatalf("core.Check failed: %v", checkDiags.Err())
	}
	reg.RegisterModule(mod)
	if recheckDiags := core.Recheck(mod, deps, prof); recheckDiags.HasErrors() {
		t.Fatalf("core.Recheck failed: %v", recheckDiags.Err())
	}
	return mod
}

func pyTestCompileAndRun(t *testing.T, code, stubs []byte, script string) string {
	t.Helper()
	py3, err := exec.LookPath("python3")
	if err != nil {
		t.Fatalf("python3 not found: %v", err)
	}
	dir := t.TempDir()
	modPath := filepath.Join(dir, "fari_mod.py")
	if err := os.WriteFile(modPath, code, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(py3, "-m", "py_compile", modPath)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("python3 -m py_compile failed: %v\n%s\n--- fari_mod.py ---\n%s", err, out, code)
	}
	if len(stubs) > 0 {
		stubPath := filepath.Join(dir, "fari_mod.pyi")
		if err := os.WriteFile(stubPath, stubs, 0o600); err != nil {
			t.Fatal(err)
		}
		stubCheck := exec.Command(py3, "-c", fmt.Sprintf("import ast, pathlib; ast.parse(pathlib.Path(%q).read_text('utf-8'), filename='fari_mod.pyi')", stubPath))
		if out, err := stubCheck.CombinedOutput(); err != nil {
			t.Fatalf("stub ast.parse failed: %v\n%s\n--- fari_mod.pyi ---\n%s", err, out, stubs)
		}
	}
	if script == "" {
		return ""
	}
	runnerPath := filepath.Join(dir, "run_test.py")
	if err := os.WriteFile(runnerPath, []byte(script), 0o600); err != nil {
		t.Fatal(err)
	}
	runCmd := exec.Command(py3, runnerPath)
	runCmd.Dir = dir
	out, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("python3 test script failed: %v\n%s\n--- fari_mod.py ---\n%s\n--- run_test.py ---\n%s", err, out, code, script)
	}
	return string(out)
}

func TestPythonLibraryTargetAdmission(t *testing.T) {
	if _, d := EmitPythonLibrary(nil, PythonOptions{}); d == nil || d.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for nil ModuleIR, got %v", d)
	}

	okMod := pyTestCheckFari(t, `fari 4
export decision id(x: Bool) -> Bool
    return x
end
`)
	if _, d := EmitPythonLibrary(okMod, PythonOptions{Package: "def"}); d == nil || d.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for keyword package name, got %v", d)
	}
	if _, d := EmitPythonLibrary(okMod, PythonOptions{Package: "1bad"}); d == nil || d.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for invalid package name, got %v", d)
	}

	forbidden := []string{
		"send", "await", "supervise", "clock", "present", "play",
		"record", "publish", "propose", "commit", "release", "read",
	}
	for _, eff := range forbidden {
		mod := &spec.ModuleIR{
			Module: "py_eff_test",
			Refrains: []spec.RefrainIR{
				{
					Name:    "do_" + eff,
					Effects: spec.EffectRow{Items: []spec.Effect{{Kind: spec.EffectKind(eff)}}},
					Ret:     &spec.TPrim{Kind: spec.PrimUnit},
					Body:    &spec.IRConst{Kind: spec.ConstUnit, Type: &spec.TPrim{Kind: spec.PrimUnit}},
				},
			},
		}
		if _, d := EmitPythonLibrary(mod, PythonOptions{}); d == nil || d.Code != spec.ErrTarget {
			t.Fatalf("effect %q: expected F4-TARGET, got %v", eff, d)
		}
	}

	for _, badKey := range []string{"__class__", "__dict__"} {
		mod := &spec.ModuleIR{
			Module: "py_reserved_key",
			Records: []spec.RecordDefIR{
				{
					ID:     spec.NominalID{Name: "BadRec"},
					Fields: []spec.FieldIR{{Name: badKey, Type: &spec.TPrim{Kind: spec.PrimBool}}},
				},
			},
		}
		if _, d := EmitPythonLibrary(mod, PythonOptions{}); d == nil || d.Code != spec.ErrTarget {
			t.Fatalf("reserved key %q: expected F4-TARGET, got %v", badKey, d)
		}
	}
}

func TestPythonLibraryDeterminismAndContractParity(t *testing.T) {
	src := `fari 4

export choice VerdictKind derives Data, Eq
    Allow
    Block
    Review
end

export type Score = Range<0, 100>

export decision classify(s: Score, urgent: Bool) -> VerdictKind ! {}
    return match s | urgent
        0..39  | _     -> VerdictKind.Block
        40..79 | true  -> VerdictKind.Review
        40..79 | false -> VerdictKind.Block
        80..100 | _    -> VerdictKind.Allow
    end
end
`
	mod := pyTestCheckFari(t, src)
	digest := strings.Repeat("a", 64)
	out1, d1 := EmitPythonLibrary(mod, PythonOptions{Package: "demo.policy", Stubs: true, Async: true, SourceDigest: digest})
	if d1 != nil {
		t.Fatalf("EmitPythonLibrary(1): %v", d1)
	}
	out2, d2 := EmitPythonLibrary(mod, PythonOptions{Package: "demo.policy", Stubs: true, Async: true, SourceDigest: digest})
	if d2 != nil {
		t.Fatalf("EmitPythonLibrary(2): %v", d2)
	}
	if !bytes.Equal(out1.Code, out2.Code) {
		t.Fatalf("Python code emission is non-deterministic")
	}
	if !bytes.Equal(out1.Stubs, out2.Stubs) {
		t.Fatalf("Python stub emission is non-deterministic")
	}

	for _, tgt := range []spec.TargetKind{spec.TargetGoLibrary, spec.TargetSwift, spec.TargetJS} {
		plan, d := BuildBackendPlan(mod, PlanOptions{Target: tgt, SourceDigest: digest})
		if d != nil {
			t.Fatalf("BuildBackendPlan(%s): %v", tgt, d)
		}
		if out1.FARIContractSHA256 != plan.FARIContractSHA256() {
			t.Fatalf("FARI_CONTRACT_SHA256 mismatch vs %s: py=%s other=%s", tgt, out1.FARIContractSHA256, plan.FARIContractSHA256())
		}
	}

	pyTestCompileAndRun(t, out1.Code, out1.Stubs, fmt.Sprintf(`
import asyncio
import fari_mod as m

assert m.FARI_TARGET == "python"
assert m.FARI_ABI == "fari.plan/1"
assert m.FARI_PACKAGE == "demo.policy"
assert m.SOURCE_SHA256 == %q
assert m.FARI_CONTRACT_SHA256 == %q

assert m.Score.MIN_VALUE == 0
assert m.Score.MAX_VALUE == 100
assert isinstance(m.Score.DIM, str) and len(m.Score.DIM) > 0
s80 = m.Score(80)
assert int(s80) == 80
try:
    m.Score(101)
    raise AssertionError("expected FariValidationError")
except m.FariValidationError:
    pass
try:
    m.Score(True)
    raise AssertionError("expected FariValidationError for bool")
except m.FariValidationError:
    pass

assert m.VerdictKind.Allow == "Allow"
assert int(m.VerdictKind.Allow.fari_tag) == 1
assert int(m.VerdictKind.Block.fari_tag) == 2
assert int(m.VerdictKind.Review.fari_tag) == 3
assert m.VerdictKind.from_tag(2) is m.VerdictKind.Block
for bad_tag in (0, 4, True, False):
    try:
        m.VerdictKind.from_tag(bad_tag)
        raise AssertionError(f"expected error for tag {bad_tag!r}")
    except m.FariValidationError:
        pass

assert m.classify(m.Score(10), True) is m.VerdictKind.Block
assert m.classify(m.Score(50), True) is m.VerdictKind.Review
assert m.classify(m.Score(50), False) is m.VerdictKind.Block
assert m.classify(m.Score(95), False) is m.VerdictKind.Allow

class SyncImpl:
    def classify(self, s: m.Score, urgent: bool) -> m.VerdictKind:
        return m.classify(s, urgent)

class AsyncImpl:
    async def classify(self, s: m.Score, urgent: bool) -> m.VerdictKind:
        return m.classify(s, urgent)

assert isinstance(SyncImpl(), m.TestFariService)
assert isinstance(AsyncImpl(), m.AsyncTestFariService)
assert asyncio.run(AsyncImpl().classify(m.Score(85), False)) is m.VerdictKind.Allow
print("OK")
`, digest, out1.FARIContractSHA256))
}

func TestPythonLibraryStreamPolicyParity(t *testing.T) {
	policyPath := filepath.Join("..", "..", "grammar", "stream_policy.fari")
	srcBytes, err := os.ReadFile(policyPath)
	if err != nil {
		t.Fatalf("read stream_policy.fari: %v", err)
	}
	mod := pyTestCheckFari(t, string(srcBytes))

	cfg := interp.DefaultConfig()
	choiceByName := map[string]spec.ChoiceDefIR{}
	for _, cd := range mod.Choices {
		choiceByName[cd.ID.Name] = cd
	}

	for _, optimize := range []bool{false, true} {
		name := "switchdag"
		if optimize {
			name = "lut"
		}
		t.Run(name, func(t *testing.T) {
			out, d := EmitPythonLibrary(mod, PythonOptions{
				Stubs:         true,
				OptimizeTable: optimize,
			})
			if d != nil {
				t.Fatalf("EmitPythonLibrary(optimize=%v): %v", optimize, d)
			}
			if optimize && !strings.Contains(string(out.Code), "_F4_LUT_") {
				t.Fatalf("expected _F4_LUT_ tuple table under -optimize-table")
			}

			var checks strings.Builder
			checks.WriteString("import fari_mod as m\n")
			checkedDecisions := 0
			for _, ref := range mod.Refrains {
				if !ref.IsDecision || len(ref.Params) > 0 {
					continue
				}
				type domVal struct {
					interpVal interp.Value
					pyExpr    string
				}
				domains := make([][]domVal, len(ref.Args))
				okFinite := true
				total := 1
				for i, a := range ref.Args {
					u, _ := spec.UnwrapLabel(spec.Deref(a.Type))
					if p, ok := u.(*spec.TPrim); ok && p.Kind == spec.PrimBool {
						domains[i] = []domVal{
							{interpVal: interp.BoolVal(false), pyExpr: "False"},
							{interpVal: interp.BoolVal(true), pyExpr: "True"},
						}
					} else if nom, ok := u.(*spec.TNominal); ok {
						if cd, ok := choiceByName[nom.ID.Name]; ok && isNullaryChoice(cd) {
							for vi, v := range cd.Variants {
								domains[i] = append(domains[i], domVal{
									interpVal: interp.CtorVal(cd.ID, v.Name, uint32(vi+1)),
									pyExpr:    fmt.Sprintf("m.%s.%s", pyTypeIdent(cd.ID.Name), pySanitizeIdent(v.Name)),
								})
							}
						} else {
							okFinite = false
						}
					} else {
						okFinite = false
					}
					if !okFinite || len(domains[i]) == 0 || total*len(domains[i]) > 256 {
						okFinite = false
						break
					}
					total *= len(domains[i])
				}
				if !okFinite {
					continue
				}
				checkedDecisions++
				coords := make([]int, len(domains))
				for idx := 0; idx < total; idx++ {
					iArgs := make([]interp.Value, len(domains))
					pyArgs := make([]string, len(domains))
					for i := range domains {
						iArgs[i] = domains[i][coords[i]].interpVal
						pyArgs[i] = domains[i][coords[i]].pyExpr
					}
					res, err := interp.Eval(mod, ref.Name, iArgs, cfg)
					if err != nil {
						t.Fatalf("interp.Eval(%s): %v", ref.Name, err)
					}
					var wantPy string
					switch res.Value.Kind {
					case interp.ValBool:
						if res.Value.Bool {
							wantPy = "True"
						} else {
							wantPy = "False"
						}
					case interp.ValUint:
						wantPy = fmt.Sprintf("%d", res.Value.Uint)
					case interp.ValString:
						wantPy = pyQuote(res.Value.Str)
					case interp.ValCtor:
						if nom, ok := spec.Deref(ref.Ret).(*spec.TNominal); ok {
							wantPy = fmt.Sprintf("m.%s.%s", pyTypeIdent(nom.ID.Name), pySanitizeIdent(res.Value.Variant))
						}
					}
					if wantPy != "" {
						fmt.Fprintf(&checks, "assert m.%s(%s) == %s\n", pyFuncIdent(ref.Name), strings.Join(pyArgs, ", "), wantPy)
					}
					for d := len(domains) - 1; d >= 0; d-- {
						coords[d]++
						if coords[d] < len(domains[d]) {
							break
						}
						coords[d] = 0
					}
				}
			}
			if checkedDecisions == 0 {
				t.Fatalf("expected at least one finite decision in stream_policy.fari")
			}
			checks.WriteString("print('STREAM_POLICY_OK')\n")
			outStr := pyTestCompileAndRun(t, out.Code, out.Stubs, checks.String())
			if !strings.Contains(outStr, "STREAM_POLICY_OK") {
				t.Fatalf("unexpected output: %s", outStr)
			}
		})
	}
}

func TestPythonLibraryLegacyGuide50CaseParity(t *testing.T) {
	mod, err := TranslateLegacyGuide("sample_guide", sampleGuideEntry())
	if err != nil {
		t.Fatalf("TranslateLegacyGuide: %v", err)
	}
	roles := []string{"Implement", "Design", "Plan", "Research", "Review"}
	tiers := []string{"Unspecified", "Trivial", "Standard", "Complex", "Critical"}
	cfg := interp.DefaultConfig()

	type row struct {
		Role     string `json:"role"`
		Tier     string `json:"tier"`
		ReadOnly bool   `json:"read_only"`
		Tag      string `json:"tag"`
		Text     string `json:"text"`
		Score    uint64 `json:"score"`
	}
	var want []row
	for ri, role := range roles {
		for ti, tier := range tiers {
			for _, ro := range []bool{false, true} {
				workVal := interp.RecordVal(map[string]interp.Value{
					"role":      interp.CtorVal(spec.NominalID{Name: "Role"}, role, uint32(ri+1)),
					"tier":      interp.CtorVal(spec.NominalID{Name: "Tier"}, tier, uint32(ti+1)),
					"read_only": interp.BoolVal(ro),
				})
				res, err := interp.Eval(mod, "assignment", []interp.Value{workVal}, cfg)
				if err != nil {
					t.Fatalf("interp.Eval(%s,%s,%v): %v", role, tier, ro, err)
				}
				v := res.Value
				r := row{Role: role, Tier: tier, ReadOnly: ro, Tag: v.Variant}
				switch v.Variant {
				case "Recommend":
					r.Score = v.Elems[0].Uint
					r.Text = v.Elems[1].Str
				case "Decline":
					r.Text = v.Elems[0].Str
				default:
					t.Fatalf("unexpected Advice variant %q", v.Variant)
				}
				want = append(want, r)
			}
		}
	}
	wantJSON, _ := json.Marshal(want)

	out, d := EmitPythonLibrary(mod, PythonOptions{Stubs: true, OptimizeTable: true})
	if d != nil {
		t.Fatalf("EmitPythonLibrary(guide): %v", d)
	}

	script := fmt.Sprintf(`
import json
import fari_mod as m

want = json.loads(%q)
assert len(want) == 50
for row in want:
    w = m.Work(
        role=m.Role(row["role"]),
        tier=m.Tier(row["tier"]),
        read_only=row["read_only"],
    )
    adv = m.assignment(w)
    assert adv.tag == row["tag"], f"mismatch for {row}: got {adv}"
    if isinstance(adv, m.Recommend):
        assert int(adv.score) == row["score"]
        assert str(adv.brief) == row["text"]
    elif isinstance(adv, m.Decline):
        assert str(adv.reason) == row["text"]
    else:
        raise AssertionError(f"unexpected Advice {adv}")
print("GUIDE_50_OK")
`, string(wantJSON))

	resStr := pyTestCompileAndRun(t, out.Code, out.Stubs, script)
	if !strings.Contains(resStr, "GUIDE_50_OK") {
		t.Fatalf("unexpected guide output: %s", resStr)
	}
}

func TestPythonLibraryTypesStrictJSONAndSwitchDAGIntervals(t *testing.T) {
	src := `fari 4

export type Tag = Range<0, 100000>

export choice Shape derives Data, Eq
    Circle(radius: Range<1, 1000>)
    Rect(w: Range<1, 1000>, h: Range<1, 1000>)
    Empty
end

export record Item
    name  : Utf8<1, 64>
    code  : Ascii<1, 16>
    raw   : Bytes<0, 16>
    tags  : Window<Range<0, 100>, 8>
    note  : Line
    shape : Shape
end

export decision bucket(t: Tag) -> Range<0, 3> ! {}
    return match t
        0..999 -> 0
        1000..49999 -> 1
        50000..99999 -> 2
        100000 -> 3
    end
end

export decision area(sh: Shape) -> UInt ! {}
    return match sh
        Circle(r) -> r * r
        Rect(w, h) -> w * h
        Empty -> 0
    end
end

export refrain safe_div(a: Range<0, 1000>, b: Range<1, 100>) -> UInt ! {}
    return a / b
end

export decision check_opt(x: Option<Range<0, 10>>) -> Range<0, 10> ! {}
    return match x
        None -> 0
        Some(v) -> v
    end
end
`
	mod := pyTestCheckFari(t, src)
	out, d := EmitPythonLibrary(mod, PythonOptions{Stubs: true, Async: true})
	if d != nil {
		t.Fatalf("EmitPythonLibrary: %v", d)
	}

	pyTestCompileAndRun(t, out.Code, out.Stubs, `
import json
import fari_mod as m

# Interval-partitioned SwitchDAG beyond 4096 ceiling (0..100000!)
assert m.bucket(m.Tag(0)) == 0
assert m.bucket(m.Tag(999)) == 0
assert m.bucket(m.Tag(1000)) == 1
assert m.bucket(m.Tag(49999)) == 1
assert m.bucket(m.Tag(50000)) == 2
assert m.bucket(m.Tag(99999)) == 2
assert m.bucket(m.Tag(100000)) == 3

# Frozen slotted payload choices + safe aliases + match/case
c = m.Circle(radius=5)
assert c.fari_tag == 1 and c.tag == "Circle"
assert m.area(c) == 25
assert m.area(m.Rect(w=4, h=7)) == 28
assert m.area(m.Empty()) == 0
try:
    c.radius = 9
    raise AssertionError("expected frozen error")
except AttributeError:
    pass

# Checked division + boundary validation on Range<1, 100> + Option
assert m.safe_div(10, 2) == 5
try:
    m.safe_div(10, 0)
    raise AssertionError("expected FariValidationError for denominator 0 outside Range<1, 100>")
except m.FariValidationError:
    pass
try:
    m.safe_div(10, True)  # bool-as-int rejected
    raise AssertionError("expected FariValidationError for bool")
except m.FariValidationError:
    pass
assert m.check_opt(m.NONE) == 0
assert m.check_opt(m.Some(7)) == 7

# Line rejects NUL, LF, CR
for bad_line in ("a\nb", "a\rb", "a\x00b"):
    try:
        m.Line(bad_line)
        raise AssertionError(f"expected Line validation failure for {bad_line!r}")
    except m.FariValidationError:
        pass

# Record round-trip + canonical_json + sha256_hex
item = m.Item(
    name="widget",
    code="W1",
    raw=b"\xde\xad",
    tags=(1, 2, 3),
    note=m.Line("ok line"),
    shape=m.Rect(w=3, h=4),
)
cj = m.canonical_json(item)
item2 = m.Item.from_json(cj)
assert item2 == item
assert m.canonical_json(item2) == cj
assert len(m.sha256_hex(cj)) == 64

# Strict JSON rejections
for bad_json in (
    '{"a":1,"a":2}',
    '{"a":NaN}',
    '{"a":Infinity}',
    '{"a":-Infinity}',
    '{"s":"\\ud800"}',
):
    try:
        m.parse_strict_json(bad_json)
        raise AssertionError(f"expected FariBoundaryError for {bad_json}")
    except m.FariBoundaryError:
        pass

try:
    m.parse_strict_json('{"a":1}', max_bytes=3)
    raise AssertionError("expected FariBudgetError")
except m.FariBudgetError:
    pass

obj = json.loads(cj)
obj["extra"] = 1
try:
    m.Item.from_json(json.dumps(obj))
    raise AssertionError("expected FariBoundaryError for unknown key")
except m.FariBoundaryError:
    pass

try:
    m.decode_shape('{"tag":"Circle","radius":true}')
    raise AssertionError("expected FariBoundaryError for bool-as-int")
except m.FariBoundaryError:
    pass

print("SHOWCASE_OK")
`)
}

func TestPythonLibraryProtocolAndGenerics(t *testing.T) {
	src := `fari 4

export choice Box<A: Data> derives Data
    Wrap(val: A)
    Nothing
end

export refrain unwrap_or<A: Data>(b: Box<A>, fallback: A) -> A ! {}
    return match b
        Wrap(v) -> v
        Nothing -> fallback
    end
end
`
	mod := pyTestCheckFari(t, src)
	out, d := EmitPythonLibrary(mod, PythonOptions{Stubs: true, Async: true})
	if d != nil {
		t.Fatalf("EmitPythonLibrary: %v", d)
	}
	var planCheck map[string]any
	if err := json.Unmarshal(out.PlanJSON, &planCheck); err != nil {
		t.Fatalf("invalid PlanJSON: %v", err)
	}
	pyTestCompileAndRun(t, out.Code, out.Stubs, `
import fari_mod as m
assert m.unwrap_or(m.Wrap(val=42), 0) == 42
assert m.unwrap_or(m.Nothing(), 99) == 99
print("GEN_OK")
`)
}

// Regression tests for gen-1 witness dissent fixes #1 (large shared SwitchDAG >32 nodes),
// #2 (symbolic Fin<N> vs Fin<0> vs Fin<K> JSON decode), and #3 (built-in Verdict & Ruling JSON decode).
func TestPythonLibraryLargeSharedSwitchDAGAndBuiltinsJSON(t *testing.T) {
	// 1. Large multi-column SwitchDAG with >32 nodes and shared subtrees + return in arms.
	dagSrc := `fari 4

export choice Tier derives Data, Eq
    T0
    T1
    T2
    T3
    T4
    T5
end

export choice Kind derives Data, Eq
    K0
    K1
    K2
    K3
    K4
    K5
end

export decision route_matrix(t: Tier, k: Kind, flag: Bool, n: Range<0, 100>) -> Range<0, 50> ! {}
    return match t | k | flag | n
        T0 | K0 | true  | 0..25   -> 1
        T0 | K1 | false | 26..50  -> 2
        T1 | K2 | true  | 10..40  -> 3
        T1 | K3 | false | 51..75  -> 4
        T2 | K4 | true  | 20..60  -> 5
        T2 | K5 | false | 76..100 -> 6
        T3 | K0 | _     | 0..10   -> 7
        T3 | K1 | _     | 11..20  -> 8
        T4 | K2 | _     | 21..30  -> 9
        T4 | K3 | _     | 31..40  -> 10
        T5 | K4 | _     | 41..50  -> 11
        T5 | K5 | _     | 51..60  -> 12
        _  | K0 | true  | 61..80  -> 13
        _  | K1 | false | 81..100 -> 14
        _  | _  | true  | 0..49   -> 15
        _  | _  | false | 50..100 -> 16
        _  | _  | _     | _       -> 0
    end
end
`
	dagMod := pyTestCheckFari(t, dagSrc)
	plan, diag := BuildBackendPlan(dagMod, PlanOptions{Target: spec.TargetPython})
	if diag != nil {
		t.Fatalf("BuildBackendPlan(dagMod): %v", diag)
	}
	csDAG, ok := plan.CaseDAG("route_matrix", 0)
	if !ok || csDAG == nil || csDAG.DAG == nil {
		t.Fatalf("expected SwitchDAG for route_matrix")
	}
	if len(csDAG.DAG.Nodes) <= 32 {
		t.Fatalf("expected SwitchDAG with >32 nodes to exercise shared DAG emission, got %d", len(csDAG.DAG.Nodes))
	}

	dagOut, d := EmitPythonLibrary(dagMod, PythonOptions{Stubs: true})
	if d != nil {
		t.Fatalf("EmitPythonLibrary(dagMod): %v", d)
	}
	if strings.Contains(string(dagOut.Code), "def _dag_") {
		t.Fatalf("did not expect buggy branch-local _dag_ helper functions in emitted Python")
	}

	// Verify representative inputs across all branches (including branch #2+ sharing subtrees) vs interp.Eval.
	cfg := interp.DefaultConfig()
	tiers := []string{"T0", "T1", "T2", "T3", "T4", "T5"}
	kinds := []string{"K0", "K1", "K2", "K3", "K4", "K5"}
	var checks strings.Builder
	checks.WriteString("import fari_mod as m\n")
	for ti, tr := range tiers {
		for ki, kn := range kinds {
			for _, fl := range []bool{false, true} {
				for _, nv := range []uint64{0, 15, 35, 55, 70, 90} {
					res, err := interp.Eval(dagMod, "route_matrix", []interp.Value{
						interp.CtorVal(spec.NominalID{Name: "Tier"}, tr, uint32(ti+1)),
						interp.CtorVal(spec.NominalID{Name: "Kind"}, kn, uint32(ki+1)),
						interp.BoolVal(fl),
						interp.UintVal(nv),
					}, cfg)
					if err != nil {
						t.Fatalf("interp.Eval(%s,%s,%v,%d): %v", tr, kn, fl, nv, err)
					}
					pyFl := "False"
					if fl {
						pyFl = "True"
					}
					fmt.Fprintf(&checks, "assert m.route_matrix(m.Tier.%s, m.Kind.%s, %s, %d) == %d\n", tr, kn, pyFl, nv, res.Value.Uint)
				}
			}
		}
	}
	checks.WriteString("print('LARGE_DAG_OK')\n")
	if outStr := pyTestCompileAndRun(t, dagOut.Code, dagOut.Stubs, checks.String()); !strings.Contains(outStr, "LARGE_DAG_OK") {
		t.Fatalf("unexpected large DAG output: %s", outStr)
	}

	// 2 & 3. Symbolic Fin<N>, concrete Fin<5>, uninhabited Fin<0>, and built-in Verdict & Ruling JSON codecs.
	u100 := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(100)}
	str32 := &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(1), High: spec.NatConst(32)}
	verdictTy := &spec.TNominal{
		ID: spec.NominalID{Name: "Verdict"},
		Args: []spec.StaticVal{
			{Kind: spec.Kind{Tag: spec.KindData}, Type: u100},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: str32},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: str32},
		},
	}
	rulingTy := &spec.TNominal{
		ID: spec.NominalID{Name: "Ruling"},
		Args: []spec.StaticVal{
			{Kind: spec.Kind{Tag: spec.KindData}, Type: u100},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: str32},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: str32},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: str32},
			{Kind: spec.Kind{Tag: spec.KindNat}, Nat: spec.NatConst(2)},
		},
	}
	builtinMod := &spec.ModuleIR{
		Module: "fin_ruling_json",
		Records: []spec.RecordDefIR{
			{
				Export: true,
				ID:     spec.NominalID{Name: "SymbolicFinRec"},
				Params: []spec.Binder{{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}}},
				Fields: []spec.FieldIR{
					{Name: "idx", Type: &spec.TFin{N: spec.NatVar("N")}},
					{Name: "small", Type: &spec.TFin{N: spec.NatConst(5)}},
				},
			},
			{
				Export: true,
				ID:     spec.NominalID{Name: "EmptyFinRec"},
				Fields: []spec.FieldIR{
					{Name: "never_idx", Type: &spec.TFin{N: spec.NatConst(0)}},
				},
			},
			{
				Export: true,
				ID:     spec.NominalID{Name: "DecisionEnvelope"},
				Fields: []spec.FieldIR{
					{Name: "verdict", Type: verdictTy},
					{Name: "ruling", Type: rulingTy},
				},
			},
		},
	}
	bOut, bDiag := EmitPythonLibrary(builtinMod, PythonOptions{Stubs: true})
	if bDiag != nil {
		t.Fatalf("EmitPythonLibrary(builtinMod): %v", bDiag)
	}

	outStr := pyTestCompileAndRun(t, bOut.Code, bOut.Stubs, `
import fari_mod as m

# Symbolic Fin<N> decodes cleanly, while concrete Fin<5> enforces [0, 4] and Fin<0> always rejects.
sr = m.SymbolicFinRec.from_json('{"idx": 42, "small": 4}')
assert sr.idx == 42 and sr.small == 4
for bad_sym in ('{"idx": true, "small": 1}', '{"idx": -1, "small": 1}', '{"idx": 1, "small": 5}'):
    try:
        m.SymbolicFinRec.from_json(bad_sym)
        raise AssertionError(f"expected error for {bad_sym}")
    except m.FariError:
        pass

try:
    m.EmptyFinRec.from_json('{"never_idx": 0}')
    raise AssertionError("expected FariValidationError for Fin<0>")
except m.FariValidationError:
    pass

# Built-in Verdict (all 4 variants) & Ruling JSON round-trip + strict boundary enforcement.
for v in (m.Grant(88), m.Deny(), m.Defer("later"), m.Escalate("sec")):
    env = m.DecisionEnvelope(
        verdict=v,
        ruling=m.Ruling(verdict=v, reason=m.Line("checked"), recourse=("step1", "step2")),
    )
    raw = m.canonical_json(env)
    decoded = m.DecisionEnvelope.from_json(raw)
    assert decoded == env

# Enforce Ruling max_recourse=2 and strict Verdict/Ruling keys.
try:
    m.DecisionEnvelope.from_json(
        '{"verdict":{"tag":"Deny"},"ruling":{"verdict":{"tag":"Deny"},"reason":"ok","recourse":["a","b","c"]}}'
    )
    raise AssertionError("expected FariValidationError when recourse exceeds max 2")
except m.FariValidationError:
    pass

for bad_env in (
    '{"verdict":{"tag":"Deny","extra":1},"ruling":{"verdict":{"tag":"Deny"},"reason":"ok","recourse":[]}}',
    '{"verdict":{"tag":"Unknown"},"ruling":{"verdict":{"tag":"Deny"},"reason":"ok","recourse":[]}}',
    '{"verdict":{"tag":"Grant","value":101},"ruling":{"verdict":{"tag":"Deny"},"reason":"ok","recourse":[]}}',
    '{"verdict":{"tag":"Deny"},"ruling":{"verdict":{"tag":"Deny"},"reason":"bad\\nline","recourse":[]}}',
):
    try:
        m.DecisionEnvelope.from_json(bad_env)
        raise AssertionError(f"expected FariError for {bad_env}")
    except m.FariError:
        pass

print("FIN_VERDICT_RULING_OK")
`)
	if !strings.Contains(outStr, "FIN_VERDICT_RULING_OK") {
		t.Fatalf("unexpected builtin JSON output: %s", outStr)
	}
}
