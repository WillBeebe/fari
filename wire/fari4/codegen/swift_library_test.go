package codegen

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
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

func swiftLibTestCompileAndRun(t *testing.T, libSrc []byte, mainSrc string) string {
	t.Helper()
	if runtime.GOOS != "darwin" {
		t.Skip("macOS swiftc compile-and-run check requires darwin")
	}
	swiftc, err := exec.LookPath("swiftc")
	if err != nil {
		t.Fatalf("swiftc not found on darwin: %v", err)
	}
	dir := t.TempDir()
	libPath := filepath.Join(dir, "Library.swift")
	mainPath := filepath.Join(dir, "main.swift")
	binPath := filepath.Join(dir, "runner")
	if err := os.WriteFile(libPath, libSrc, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(mainPath, []byte(mainSrc), 0o644); err != nil {
		t.Fatal(err)
	}
	compileCmd := exec.Command(swiftc, "-swift-version", "6", "-warnings-as-errors", libPath, mainPath, "-o", binPath)
	compileOut, err := compileCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("swiftc -swift-version 6 failed: %v\n%s\n--- Library.swift ---\n%s\n--- main.swift ---\n%s",
			err, compileOut, libSrc, mainSrc)
	}
	runCmd := exec.Command(binPath)
	runOut, err := runCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("compiled Swift binary failed: %v\n%s\n--- Library.swift ---\n%s", err, runOut, libSrc)
	}
	return string(runOut)
}

func swiftLibTestCheckFari(t *testing.T, src string) *spec.ModuleIR {
	t.Helper()
	prof := spec.DefaultProfile()
	prof.Target = spec.TargetGoLibrary
	file, parseDiags := syntax.Parse([]byte(src), "test.fari", prof)
	if parseDiags.HasErrors() {
		t.Fatalf("syntax.Parse failed: %v", parseDiags.Err())
	}
	deps := spec.CheckerDeps{
		Bounds:   bounds.NewProver(),
		Uses:     uses.NewChecker(),
		Sessions: sessions.NewChecker(),
		Codecs:   spelling.NewRegistry(),
		Cost:     cost.NewAnalyzer(),
	}
	mod, checkDiags := core.Check(file, deps, prof)
	if checkDiags.HasErrors() {
		t.Fatalf("core.Check failed: %v", checkDiags.Err())
	}
	return mod
}

func TestSwiftLibraryEffectRejection(t *testing.T) {
	if _, diag := EmitSwiftLibrary(nil, SwiftOptions{}); diag == nil || diag.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for nil ModuleIR, got %v", diag)
	}

	forbidden := []string{
		"send", "await", "supervise", "clock", "present", "play",
		"record", "publish", "propose", "commit", "release", "read",
	}
	for _, eff := range forbidden {
		mod := &spec.ModuleIR{
			Module: "swift_eff_test",
			Refrains: []spec.RefrainIR{
				{
					Name: "do_" + eff,
					Effects: spec.EffectRow{
						Items: []spec.Effect{{Kind: spec.EffectKind(eff)}},
					},
					Ret:  &spec.TPrim{Kind: spec.PrimUnit},
					Body: &spec.IRConst{Kind: spec.ConstUnit, Type: &spec.TPrim{Kind: spec.PrimUnit}},
				},
			},
		}
		_, diag := EmitSwiftLibrary(mod, SwiftOptions{})
		if diag == nil {
			t.Fatalf("expected F4-TARGET for effect %q, got nil", eff)
		}
		if diag.Code != spec.ErrTarget {
			t.Fatalf("effect %q: got diag code %s, want %s", eff, diag.Code, spec.ErrTarget)
		}
	}
}

func TestSwiftLibraryNamespaceValidation(t *testing.T) {
	mod := &spec.ModuleIR{Module: "ns_test"}
	invalid := []string{"123Bad", "class", "struct", "Foundation", "Swift", "a-b", "_", "FariError"}
	for _, ns := range invalid {
		_, diag := EmitSwiftLibrary(mod, SwiftOptions{Namespace: ns})
		if diag == nil || diag.Code != spec.ErrTarget {
			t.Fatalf("namespace %q: expected F4-TARGET, got %v", ns, diag)
		}
	}
	out, diag := EmitSwiftLibrary(mod, SwiftOptions{Namespace: "MyPolicy"})
	if diag != nil {
		t.Fatalf("valid namespace failed: %v", diag)
	}
	if !strings.Contains(string(out), "public enum MyPolicy: Sendable {") {
		t.Fatalf("expected namespace wrapper in output:\n%s", out)
	}
	if !strings.Contains(string(out), "import Foundation") {
		t.Fatalf("expected import Foundation in output:\n%s", out)
	}
}

func TestSwiftLibraryDeterminism(t *testing.T) {
	mod, err := TranslateLegacyGuide("sample_guide", sampleGuideEntry())
	if err != nil {
		t.Fatalf("TranslateLegacyGuide: %v", err)
	}
	for _, opt := range []SwiftOptions{{}, {Namespace: "GuidePolicy"}} {
		src1, d1 := EmitSwiftLibrary(mod, opt)
		if d1 != nil {
			t.Fatalf("EmitSwiftLibrary #1 (%+v): %v", opt, d1)
		}
		src2, d2 := EmitSwiftLibrary(mod, opt)
		if d2 != nil {
			t.Fatalf("EmitSwiftLibrary #2 (%+v): %v", opt, d2)
		}
		if !bytes.Equal(src1, src2) {
			t.Fatalf("EmitSwiftLibrary (%+v) is not deterministic", opt)
		}
	}
}

func TestSwiftLibraryGuideCompileRunAndInterpParity(t *testing.T) {
	entry := sampleGuideEntry()
	mod, err := TranslateLegacyGuide("sample_guide", entry)
	if err != nil {
		t.Fatalf("TranslateLegacyGuide: %v", err)
	}
	mod.Records = append(mod.Records, spec.RecordDefIR{
		Export: true,
		ID:     spec.NominalID{Module: "sample_guide", Name: "Packet"},
		Fields: []spec.FieldIR{
			{Name: "payload", Type: &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(64)}},
			{Name: "opt", Type: &spec.TOption{Elem: &spec.TPrim{Kind: spec.PrimBool}}},
			{Name: "res", Type: &spec.TResult{Ok: &spec.TPrim{Kind: spec.PrimBool}, Err: &spec.TNominal{ID: spec.NominalID{Name: "Line"}}}},
		},
	})

	// Compute expected results for all 50 (Role x Tier x Bool) combinations via fari4/interp.
	roles := []string{"Implement", "Design", "Plan", "Research", "Review"}
	tiers := []string{"Unspecified", "Trivial", "Standard", "Complex", "Critical"}
	type guideExpected struct {
		Role     string `json:"role"`
		Tier     string `json:"tier"`
		ReadOnly bool   `json:"read_only"`
		Tag      string `json:"tag"`
		Text     string `json:"text"`
		Score    uint64 `json:"score"`
	}
	var expected []guideExpected
	cfg := interp.DefaultConfig()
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
				if v.Kind != interp.ValCtor {
					t.Fatalf("expected ctor result, got %v", v)
				}
				exp := guideExpected{Role: role, Tier: tier, ReadOnly: ro, Tag: v.Variant}
				switch v.Variant {
				case "Recommend":
					exp.Score = v.Elems[0].Uint
					exp.Text = v.Elems[1].Str
				case "Decline":
					exp.Text = v.Elems[0].Str
				default:
					t.Fatalf("unexpected Advice variant %q", v.Variant)
				}
				expected = append(expected, exp)
			}
		}
	}

	// Verify both top-level and namespaced Swift 6 outputs compile, run, and match interp.
	for _, tc := range []struct {
		name string
		opt  SwiftOptions
		pfx  string
	}{
		{name: "top_level", opt: SwiftOptions{}, pfx: ""},
		{name: "namespaced", opt: SwiftOptions{Namespace: "GuidePolicy"}, pfx: "GuidePolicy."},
	} {
		t.Run(tc.name, func(t *testing.T) {
			swiftSrc, diag := EmitSwiftLibrary(mod, tc.opt)
			if diag != nil {
				t.Fatalf("EmitSwiftLibrary: %v", diag)
			}
			if !strings.Contains(string(swiftSrc), "switch (") {
				t.Fatalf("expected native Swift tuple match switch in generated output:\n%s", swiftSrc)
			}

			driver := fmt.Sprintf(`import Foundation

struct Row: Codable {
    let role: String
    let tier: String
    let read_only: Bool
    let tag: String
    let text: String
    let score: UInt64
}

func checkLineValidation() throws {
    for bad in ["", "a\0b", "a\rb", "a\nb", String(repeating: "x", count: 1025)] {
        do {
            _ = try %sLine(bad)
            fatalError("expected Line(\(bad.debugDescription)) to throw")
        } catch {}
    }
    let ok = try %sLine("valid line")
    precondition(ok.rawValue == "valid line")
    precondition(ok.description == "valid line")
}

func checkCodableAndValidation() throws {
    let enc = JSONEncoder()
    let dec = JSONDecoder()

    let w = try %sWork(role: .design, tier: .standard, readOnly: true)
    let wData = try enc.encode(w)
    let w2 = try dec.decode(%sWork.self, from: wData)
    precondition(w == w2)
    precondition(Set([w, w2]).count == 1)

    let adv = try %sassignment(w: w)
    let advData = try enc.encode(adv)
    let advJSON = String(decoding: advData, as: UTF8.self)
    precondition(advJSON.contains("\"tag\":\"Recommend\"") || advJSON.contains("\"tag\" : \"Recommend\""))
    let adv2 = try dec.decode(%sAdvice.self, from: advData)
    precondition(adv == adv2)
    precondition(Set([adv, adv2]).count == 1)

    // Invalid tagged JSON must be rejected.
    do {
        _ = try dec.decode(%sAdvice.self, from: Data("{\"tag\":\"Unknown\"}".utf8))
        fatalError("expected unknown tag decode failure")
    } catch {}
    // Invalid Line inside Advice JSON must be rejected by validate().
    do {
        _ = try dec.decode(%sAdvice.self, from: Data("{\"tag\":\"Decline\",\"reason\":\"bad\\nline\"}".utf8))
        fatalError("expected invalid Line inside Advice JSON to fail decode")
    } catch {}

    // Packet with Data bounds + Option + Result.
    let pkt = try %sPacket(payload: Data([1, 2, 3]), opt: .some(true), res: .ok(true))
    let pkt2 = try dec.decode(%sPacket.self, from: try enc.encode(pkt))
    precondition(pkt == pkt2)
    do {
        _ = try %sPacket(payload: Data(repeating: 0, count: 65), opt: .none, res: .err(try %sLine("err")))
        fatalError("expected Packet >64 bytes to fail validation")
    } catch {}
}

func runAll() throws {
    try checkLineValidation()
    try checkCodableAndValidation()
    var rows: [Row] = []
    for role in %sRole.allCases {
        for tier in %sTier.allCases {
            for ro in [false, true] {
                let w = try %sWork(role: role, tier: tier, readOnly: ro)
                let adv = try %sassignment(w: w)
                switch adv {
                case .recommend(score: let s, brief: let b):
                    rows.append(Row(role: role.rawValue, tier: tier.rawValue, read_only: ro, tag: "Recommend", text: b.rawValue, score: s.rawValue))
                case .decline(reason: let r):
                    rows.append(Row(role: role.rawValue, tier: tier.rawValue, read_only: ro, tag: "Decline", text: r.rawValue, score: 0))
                }
            }
        }
    }
    let out = try JSONEncoder().encode(rows)
    print(String(decoding: out, as: UTF8.self))
}

try runAll()
`, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx, tc.pfx)

			out := swiftLibTestCompileAndRun(t, swiftSrc, driver)
			var got []guideExpected
			if err := json.Unmarshal([]byte(strings.TrimSpace(out)), &got); err != nil {
				t.Fatalf("unmarshal Swift output: %v\nraw: %s", err, out)
			}
			if len(got) != len(expected) {
				t.Fatalf("row count mismatch: got %d, want %d", len(got), len(expected))
			}
			for i := range expected {
				if got[i] != expected[i] {
					t.Fatalf("parity mismatch at %d:\n got: %+v\nwant: %+v", i, got[i], expected[i])
				}
			}
		})
	}
}

func TestSwiftLibraryPureExpressionsAndInterpParity(t *testing.T) {
	fariSrc := `fari 4

export type Score = Range<0, 100>

export choice Grade derives Data, Eq
    Low
    Mid
    High
end

export record Entry
    label  : Ascii<1, 16>
    score  : Score
    active : Bool
end

export refrain classify(n: Range<0, 500>, active: Bool) -> Grade ! {}
    let doubled = n * 2
    if not active
        return Grade.Low
    end
    return match doubled
        0..19  -> Grade.Low
        20..79 -> Grade.Mid
        _      -> Grade.High
    end
end

export refrain safe_ratio(num: Range<0, 1000>, den: Range<1, 100>) -> UInt ! {}
    let q = num / den
    let r = num mod den
    return q + r
end

export refrain score_bonus(e: Entry, bonus: Range<0, 50>) -> UInt ! {}
    let base = e.score
    if e.active and bonus <= 10
        return base + bonus
    end
    if base >= 5
        return base - 5
    end
    return base
end

export refrain pick_first(xs: Seq<Range<0, 1000>, 0, 8>) -> Option<Range<0, 1000>> ! {}
    return head(xs)
end

export refrain sum_pair(xs: Seq<Range<0, 1000>, 0, 8>, idx: Range<0, 16>) -> UInt ! {}
    return match get(xs, idx)
        Some(v) -> v + len(xs)
        None    -> 0
    end
end
`
	mod := swiftLibTestCheckFari(t, fariSrc)

	// Evaluate test vectors in fari4/interp.
	cfg := interp.DefaultConfig()
	type parityOut struct {
		Classify  []string `json:"classify"`
		Ratio     []uint64 `json:"ratio"`
		Bonus     []uint64 `json:"bonus"`
		PickFirst []string `json:"pick_first"`
		SumPair   []uint64 `json:"sum_pair"`
	}
	var want parityOut

	classifyInputs := []struct {
		n      uint64
		active bool
	}{{0, true}, {9, true}, {10, true}, {39, true}, {40, true}, {50, false}}
	for _, tc := range classifyInputs {
		res, err := interp.Eval(mod, "classify", []interp.Value{interp.UintVal(tc.n), interp.BoolVal(tc.active)}, cfg)
		if err != nil {
			t.Fatalf("interp classify(%+v): %v", tc, err)
		}
		want.Classify = append(want.Classify, res.Value.Variant)
	}

	ratioInputs := [][2]uint64{{10, 3}, {25, 5}, {0, 7}}
	for _, tc := range ratioInputs {
		res, err := interp.Eval(mod, "safe_ratio", []interp.Value{interp.UintVal(tc[0]), interp.UintVal(tc[1])}, cfg)
		if err != nil {
			t.Fatalf("interp safe_ratio(%v): %v", tc, err)
		}
		want.Ratio = append(want.Ratio, res.Value.Uint)
	}

	bonusInputs := []struct {
		score  uint64
		active bool
		bonus  uint64
	}{{50, true, 10}, {50, true, 15}, {3, false, 1}, {20, false, 0}}
	for _, tc := range bonusInputs {
		rec := interp.RecordVal(map[string]interp.Value{
			"label":  interp.StringVal("item"),
			"score":  interp.UintVal(tc.score),
			"active": interp.BoolVal(tc.active),
		})
		res, err := interp.Eval(mod, "score_bonus", []interp.Value{rec, interp.UintVal(tc.bonus)}, cfg)
		if err != nil {
			t.Fatalf("interp score_bonus(%+v): %v", tc, err)
		}
		want.Bonus = append(want.Bonus, res.Value.Uint)
	}

	listCases := [][]uint64{{}, {7, 8, 9}}
	for _, xs := range listCases {
		vals := make([]interp.Value, len(xs))
		for i, x := range xs {
			vals[i] = interp.UintVal(x)
		}
		res, err := interp.Eval(mod, "pick_first", []interp.Value{interp.ListVal(vals...)}, cfg)
		if err != nil {
			t.Fatalf("interp pick_first(%v): %v", xs, err)
		}
		if res.Value.Variant == "Some" {
			want.PickFirst = append(want.PickFirst, fmt.Sprintf("Some(%d)", res.Value.Elems[0].Uint))
		} else {
			want.PickFirst = append(want.PickFirst, "None")
		}
	}

	sumPairCases := []struct {
		xs  []uint64
		idx uint64
	}{{[]uint64{10, 20, 30}, 1}, {[]uint64{10, 20, 30}, 5}, {[]uint64{}, 0}}
	for _, tc := range sumPairCases {
		vals := make([]interp.Value, len(tc.xs))
		for i, x := range tc.xs {
			vals[i] = interp.UintVal(x)
		}
		res, err := interp.Eval(mod, "sum_pair", []interp.Value{interp.ListVal(vals...), interp.UintVal(tc.idx)}, cfg)
		if err != nil {
			t.Fatalf("interp sum_pair(%+v): %v", tc, err)
		}
		want.SumPair = append(want.SumPair, res.Value.Uint)
	}

	swiftSrc, diag := EmitSwiftLibrary(mod, SwiftOptions{Namespace: "PolicyMath"})
	if diag != nil {
		t.Fatalf("EmitSwiftLibrary: %v", diag)
	}

	driver := `import Foundation

struct ParityOut: Codable {
    let classify: [String]
    let ratio: [UInt64]
    let bonus: [UInt64]
    let pick_first: [String]
    let sum_pair: [UInt64]
}

// Validate bounded Score and Entry constraints on both init and Codable decode.
do {
    _ = try PolicyMath.Score(101)
    fatalError("expected Score(101) to throw")
} catch {}
do {
    _ = try JSONDecoder().decode(PolicyMath.Score.self, from: Data("101".utf8))
    fatalError("expected Score(101) JSON decode to throw")
} catch {}
do {
    _ = try PolicyMath.Entry(label: "café", score: 10, active: true)
    fatalError("expected non-ASCII Entry label to throw")
} catch {}
do {
    _ = try PolicyMath.Entry(label: "", score: 10, active: true)
    fatalError("expected empty Entry label to throw")
} catch {}
do {
    _ = try PolicyMath.Entry(label: "ok", score: 101, active: true)
    fatalError("expected out-of-range Entry score to throw")
} catch {}
do {
    _ = try JSONDecoder().decode(PolicyMath.Entry.self, from: Data("{\"label\":\"ok\",\"score\":101,\"active\":true}".utf8))
    fatalError("expected out-of-range Entry JSON decode to throw")
} catch {}
do {
    _ = try PolicyMath.safeRatio(num: 10, den: 0)
    fatalError("expected div by zero to throw")
} catch {}
do {
    _ = try PolicyMath.classify(n: UInt64.max, active: true)
    fatalError("expected overflow to throw")
} catch {}

let cInputs: [(UInt64, Bool)] = [(0, true), (9, true), (10, true), (39, true), (40, true), (50, false)]
let cOut = try cInputs.map { try PolicyMath.classify(n: $0.0, active: $0.1).rawValue }

let rInputs: [(UInt64, UInt64)] = [(10, 3), (25, 5), (0, 7)]
let rOut = try rInputs.map { try PolicyMath.safeRatio(num: $0.0, den: $0.1) }

let bInputs: [(UInt64, Bool, UInt64)] = [(50, true, 10), (50, true, 15), (3, false, 1), (20, false, 0)]
let bOut = try bInputs.map {
    let e = try PolicyMath.Entry(label: "item", score: $0.0, active: $0.1)
    return try PolicyMath.scoreBonus(e: e, bonus: $0.2)
}

let pInputs: [[UInt64]] = [[], [7, 8, 9]]
let pOut: [String] = try pInputs.map {
    switch try PolicyMath.pickFirst(xs: $0) {
    case .none: return "None"
    case .some(let v): return "Some(\(v))"
    }
}

let sInputs: [([UInt64], UInt64)] = [([10, 20, 30], 1), ([10, 20, 30], 5), ([], 0)]
let sOut = try sInputs.map { try PolicyMath.sumPair(xs: $0.0, idx: $0.1) }

let out = ParityOut(classify: cOut, ratio: rOut, bonus: bOut, pick_first: pOut, sum_pair: sOut)
print(String(decoding: try JSONEncoder().encode(out), as: UTF8.self))
`

	rawOut := swiftLibTestCompileAndRun(t, swiftSrc, driver)
	var got parityOut
	if err := json.Unmarshal([]byte(strings.TrimSpace(rawOut)), &got); err != nil {
		t.Fatalf("unmarshal Swift output: %v\nraw: %s", err, rawOut)
	}
	wantJSON, _ := json.Marshal(want)
	gotJSON, _ := json.Marshal(got)
	if !bytes.Equal(wantJSON, gotJSON) {
		t.Fatalf("interp vs Swift parity mismatch:\nwant: %s\n got: %s", wantJSON, gotJSON)
	}
}

func TestSwiftLibraryGenericsVerdictAndKeywordEscaping(t *testing.T) {
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	uintTy := spec.NewUInt()
	strTy := &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(0), High: spec.NatConst(64)}
	lineTy := &spec.TNominal{ID: spec.NominalID{Name: "Line"}}
	raw16Ty := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(4), High: spec.NatConst(4)}
	taskIdTy := &spec.TNominal{ID: spec.NominalID{Name: "TaskId"}, Opaque: true}
	tVar := &spec.TVar{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}
	reqTTy := &spec.TNominal{
		ID:   spec.NominalID{Name: "Request"},
		Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: tVar}},
	}
	verdictTy := &spec.TNominal{
		ID: spec.NominalID{Name: "Verdict"},
		Args: []spec.StaticVal{
			{Kind: spec.Kind{Tag: spec.KindData}, Type: uintTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: boolTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
		},
	}
	rulingTy := &spec.TNominal{
		ID: spec.NominalID{Name: "Ruling"},
		Args: []spec.StaticVal{
			{Kind: spec.Kind{Tag: spec.KindData}, Type: uintTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: boolTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: uintTy},
			{Kind: spec.Kind{Tag: spec.KindNat}, Nat: spec.NatConst(3)},
		},
	}
	kwChoiceTy := &spec.TNominal{ID: spec.NominalID{Name: "default"}}
	kwRecTy := &spec.TNominal{ID: spec.NominalID{Name: "switch"}}

	mod := &spec.ModuleIR{
		Module: "generics_kw_test",
		Phrases: map[string][]string{
			"urgent": {"now", "asap"},
		},
		Types: []spec.TypeDefIR{
			{Export: true, Opaque: true, ID: taskIdTy.ID, Body: raw16Ty},
		},
		Choices: []spec.ChoiceDefIR{
			{
				Export: true,
				ID:     kwChoiceTy.ID,
				Variants: []spec.VariantIR{
					{Name: "default", Tag: 1},
					{Name: "class", Tag: 2},
					{Name: "defer", Tag: 3},
					{Name: "in", Tag: 4},
					{Name: "self", Tag: 5},
				},
			},
			{
				Export: true,
				ID:     spec.NominalID{Name: "Request"},
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				IsGADT: true,
				Variants: []spec.VariantIR{
					{
						Name:    "CountOf",
						Tag:     1,
						Fields:  []spec.FieldIR{{Name: "_0", Type: taskIdTy}},
						RetArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: uintTy}},
					},
					{
						Name:    "IsReady",
						Tag:     2,
						Fields:  []spec.FieldIR{{Name: "_0", Type: taskIdTy}},
						RetArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: boolTy}},
					},
				},
			},
		},
		Records: []spec.RecordDefIR{
			{
				Export: true,
				ID:     kwRecTy.ID,
				Fields: []spec.FieldIR{
					{Name: "case", Type: kwChoiceTy},
					{Name: "return", Type: strTy},
					{Name: "protocol", Type: boolTy},
					{Name: "self", Type: uintTy},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			{
				Export: true,
				Name:   "where",
				Args: []spec.ParamIR{
					{Name: "class", Type: kwRecTy},
					{Name: "in", Type: kwChoiceTy},
				},
				Ret: boolTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{
						&spec.IRField{Target: &spec.IRVar{Name: "class", Type: kwRecTy}, Field: "case", Type: kwChoiceTy},
						&spec.IRVar{Name: "in", Type: kwChoiceTy},
					},
					Type: boolTy,
					Arms: []spec.IRCaseArm{
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Qualifier: "default", Name: "default"}, &spec.CtorPat{Qualifier: "default", Name: "class"}},
							Body:     &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy},
						},
						{
							Patterns: []spec.Pattern{&spec.WildPat{}, &spec.WildPat{}},
							Body:     &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy},
						},
					},
				},
			},
			{
				Export: true,
				Name:   "answer",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				Args:   []spec.ParamIR{{Name: "r", Type: reqTTy}},
				Ret:    &spec.TOption{Elem: tVar},
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "r", Type: reqTTy}},
					Type:       &spec.TOption{Elem: tVar},
					Arms: []spec.IRCaseArm{
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Qualifier: "Request", Name: "CountOf", Args: []spec.Pattern{&spec.WildPat{}}}},
							Body: &spec.IRCtor{
								Choice:  spec.NominalID{Name: "Option"},
								Variant: "Some",
								Args:    []spec.ExprIR{&spec.IRConst{Kind: spec.ConstInt, Uint: 42, Type: uintTy}},
								Type:    &spec.TOption{Elem: uintTy},
							},
						},
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Qualifier: "Request", Name: "IsReady", Args: []spec.Pattern{&spec.WildPat{}}}},
							Body: &spec.IRCtor{
								Choice:  spec.NominalID{Name: "Option"},
								Variant: "Some",
								Args:    []spec.ExprIR{&spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy}},
								Type:    &spec.TOption{Elem: boolTy},
							},
						},
					},
				},
			},
			{
				Export: true,
				Name:   "make_ruling",
				Args:   []spec.ParamIR{{Name: "grant", Type: boolTy}, {Name: "msg", Type: strTy}},
				Ret:    rulingTy,
				Body: &spec.IRLet{
					Name:   "v",
					BindTy: verdictTy,
					Value: &spec.IRIf{
						Cond: &spec.IRVar{Name: "grant", Type: boolTy},
						Then: &spec.IRCtor{
							Choice:  spec.NominalID{Name: "Verdict"},
							Variant: "Grant",
							Args:    []spec.ExprIR{&spec.IRConst{Kind: spec.ConstInt, Uint: 7, Type: uintTy}},
							Type:    verdictTy,
						},
						Else: &spec.IRCtor{
							Choice:  spec.NominalID{Name: "Verdict"},
							Variant: "Defer",
							Args:    []spec.ExprIR{&spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy}},
							Type:    verdictTy,
						},
						Type: verdictTy,
					},
					Body: &spec.IRRecord{
						Nominal: &spec.NominalID{Name: "Ruling"},
						Type:    rulingTy,
						Fields: []spec.IRFieldVal{
							{Name: "verdict", Value: &spec.IRVar{Name: "v", Type: verdictTy}},
							{Name: "reason", Value: &spec.IRPrim{Op: "line", Args: []spec.ExprIR{&spec.IRConst{Kind: spec.ConstString, Str: "policy ok", Type: strTy}}, Type: lineTy}},
							{Name: "recourse", Value: &spec.IRList{Elems: []spec.ExprIR{&spec.IRConst{Kind: spec.ConstInt, Uint: 1, Type: uintTy}}, Type: &spec.TSeq{Elem: uintTy}}},
						},
					},
					Type: rulingTy,
				},
			},
			{
				Export: true,
				Name:   "is_urgent",
				Args:   []spec.ParamIR{{Name: "text", Type: strTy}},
				Ret:    boolTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "text", Type: strTy}},
					Type:       boolTy,
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{&spec.ContainsPat{SetName: "urgent"}}, Body: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy}},
						{Patterns: []spec.Pattern{&spec.WildPat{}}, Body: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy}},
					},
				},
			},
		},
	}

	swiftSrc, diag := EmitSwiftLibrary(mod, SwiftOptions{Namespace: "KeywordSuite"})
	if diag != nil {
		t.Fatalf("EmitSwiftLibrary: %v", diag)
	}

	driver := `import Foundation

let id = try KeywordSuite.TaskId(Data([1, 2, 3, 4]))
let rec = try KeywordSuite.Switch(case: .` + "`default`" + `, return: "ok", protocol: true, f4_self: 9)
let w1 = try KeywordSuite.` + "`where`" + `(class: rec, in: .` + "`class`" + `)
precondition(w1 == true)
let w2 = try KeywordSuite.` + "`where`" + `(class: rec, in: .` + "`defer`" + `)
precondition(w2 == false)

let ansCount: KeywordSuite.Option<UInt64> = try KeywordSuite.answer(r: KeywordSuite.Request<UInt64>.countOf(id))
precondition(ansCount == .some(42))
let ansReady: KeywordSuite.Option<Bool> = try KeywordSuite.answer(r: KeywordSuite.Request<Bool>.isReady(id))
precondition(ansReady == .some(true))

let rGrant = try KeywordSuite.makeRuling(grant: true, msg: "hi")
precondition(rGrant.verdict == .grant(7))
precondition(rGrant.reason.rawValue == "policy ok")
let rDefer = try KeywordSuite.makeRuling(grant: false, msg: "hi")
precondition(rDefer.verdict == .` + "`defer`" + `(true))
let rRoundTrip = try JSONDecoder().decode(KeywordSuite.Ruling<UInt64, Bool, KeywordSuite.Line, UInt64>.self, from: try JSONEncoder().encode(rDefer))
precondition(rDefer == rRoundTrip)

let u1 = try KeywordSuite.isUrgent(text: "please handle asap")
precondition(u1 == true)
let u2 = try KeywordSuite.isUrgent(text: "later")
precondition(u2 == false)
print("OK")
`

	out := swiftLibTestCompileAndRun(t, swiftSrc, driver)
	if strings.TrimSpace(out) != "OK" {
		t.Fatalf("unexpected output: %q", out)
	}
}
