package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"math/big"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari4/uses"
)

func checkTestModule(t *testing.T, src string, target spec.TargetKind) *spec.ModuleIR {
	t.Helper()
	prof := spec.DefaultProfile()
	prof.Target = target
	file, pDiags := syntax.Parse([]byte(src), "test.fari", prof)
	if pDiags.HasErrors() {
		t.Fatalf("parse failed: %v", pDiags.Err())
	}
	deps := spec.CheckerDeps{
		Bounds:   bounds.NewProver(),
		Uses:     uses.NewChecker(),
		Sessions: sessions.NewChecker(),
		Codecs:   spelling.NewRegistry(),
		Cost:     cost.NewAnalyzer(),
	}
	mod, cDiags := core.Check(file, deps, prof)
	if cDiags.HasErrors() {
		t.Fatalf("check failed: %v", cDiags.Err())
	}
	if reg, ok := deps.Codecs.(*spelling.Registry); ok {
		reg.RegisterModule(mod)
	}
	if rDiags := core.Recheck(mod, deps, prof); rDiags.HasErrors() {
		t.Fatalf("recheck failed: %v", rDiags.Err())
	}
	return mod
}

func TestTargetCapsForAndEffectMasks(t *testing.T) {
	jsKeys := []string{"__proto__", "constructor", "prototype"}
	pyKeys := []string{"__class__", "__dict__"}
	const motion = EffectBitFail | EffectBitClock | EffectBitPresent | EffectBitPlay
	cases := []struct {
		target                            spec.TargetKind
		nativeU64, boolIsInt, switchTable bool
		reserved                          []string
		mask                              uint32
	}{
		{spec.TargetGoLibrary, true, false, true, nil, EffectMaskPureLibrary},
		{spec.TargetGoExec, true, false, true, nil, EffectMaskGoExec},
		{spec.TargetGoHTML, true, false, true, nil, EffectMaskPureLibrary},
		{spec.TargetGoCustody, true, false, false, nil, EffectMaskGoCustody},
		{spec.TargetSwift, true, false, true, nil, EffectMaskPureLibrary},
		{spec.TargetJS, false, false, true, jsKeys, EffectMaskPureLibrary},
		{spec.TargetPython, true, true, true, pyKeys, EffectMaskPureLibrary},
		{spec.TargetWeb, false, false, true, jsKeys, EffectBitFail | EffectBitPresent},
		{spec.TargetGame, false, false, true, jsKeys, motion},
		{spec.TargetCanvas, false, false, true, jsKeys, motion},
		{spec.TargetAnimation, false, false, true, jsKeys, motion},
		{spec.TargetCSS, false, false, false, nil, 0},
		{spec.TargetCheck, true, false, true, nil, EffectMaskAll},
		{spec.TargetPlay, true, false, true, nil, EffectMaskAll},
	}
	// Stable bit order in the public TargetCaps mask.
	effects := []spec.EffectKind{
		spec.EffRead, spec.EffPropose, spec.EffCommit, spec.EffSend, spec.EffAwait,
		spec.EffSupervise, spec.EffClock, spec.EffPresent, spec.EffPlay, spec.EffRecord,
		spec.EffPublish, spec.EffFail, spec.EffRelease,
	}
	for _, tc := range cases {
		caps, diag := TargetCapsFor(tc.target)
		if diag != nil {
			t.Fatalf("TargetCapsFor(%s) unexpected error: %v", tc.target, diag)
		}
		if !caps.Supported || caps.Target != tc.target || caps.HasNativeU64 != tc.nativeU64 ||
			caps.BoolIsInt != tc.boolIsInt || caps.SupportsSwitchTable != tc.switchTable ||
			!slices.Equal(caps.ReservedKeys, tc.reserved) || caps.EffectMask != tc.mask {
			t.Fatalf("TargetCapsFor(%s) caps mismatch: %+v, want %+v", tc.target, caps, tc)
		}
		for i, effect := range effects {
			bit, known := EffectBitOf(effect)
			if !known || bit != 1<<i {
				t.Fatalf("effect %s: expected bit %d, got %#x", effect, i, bit)
			}
			allowed := tc.mask&bit != 0
			mod := &spec.ModuleIR{Refrains: []spec.RefrainIR{{Name: "probe", Effects: spec.NewEffectRow([]spec.Effect{{Kind: effect}}, "")}}}
			diag := CheckTargetEffects(mod, caps)
			if caps.AllowsEffect(effect) != allowed || (diag == nil) != allowed {
				t.Errorf("target %s, effect %s: want allowed=%t, got %v", tc.target, effect, allowed, diag)
			}
		}
		// Mutating returned ReservedKeys slice must not corrupt future TargetCapsFor calls.
		if len(caps.ReservedKeys) > 0 {
			caps.ReservedKeys[0] = "mutated"
			fresh, _ := TargetCapsFor(tc.target)
			if fresh.IsReservedKey("mutated") {
				t.Fatalf("TargetCapsFor(%s) shared mutable ReservedKeys slice", tc.target)
			}
		}
	}
}

func TestTargetPolicyUnknownNames(t *testing.T) {
	for _, target := range []spec.TargetKind{spec.TargetRust, "", "unknown", "é", spec.TargetKind(strings.Repeat("x", 33))} {
		caps, d := TargetCapsFor(target)
		if d == nil || d.Code != spec.ErrTarget || caps.Supported || caps.Target != target || caps.EffectMask != 0 {
			t.Fatalf("TargetCapsFor(%q) expected unsupported, got %+v, %v", target, caps, d)
		}
		if (target == spec.TargetRust) != strings.Contains(d.Message, "not implemented") {
			t.Errorf("wrong target diagnostic for %q: %v", target, d)
		}
	}
	// Before self-hosting the direct emitters checked a list of rejected
	// built-ins. A backend plan instead needs a known, permitted capability.
	mod := &spec.ModuleIR{Refrains: []spec.RefrainIR{{Name: "probe", Effects: spec.NewEffectRow([]spec.Effect{{Kind: "extension"}}, "")}}}
	if _, d := CheckTargetAdmission(mod, spec.TargetGoLibrary); d == nil || d.Code != spec.ErrTarget {
		t.Fatalf("backend plan should reject unknown effect: %v", d)
	}
	if d := checkModuleEffects(mod, spec.TargetGoLibrary, "go_library"); d != nil {
		t.Fatalf("direct emitter should filter built-in effects only: %v", d)
	}
	mod.Refrains[0].Effects = spec.NewEffectRow([]spec.Effect{{Kind: spec.EffSend}, {Kind: spec.EffClock}}, "")
	if _, d := EmitSwiftLibrary(mod, SwiftOptions{}); d == nil || d.Message != `swift_library target does not support effect "clock" in probe` {
		t.Fatalf("unexpected Swift diagnostic: %v", d)
	}
}

func TestUnifiedAdmissionEffectsAndReservedKeys(t *testing.T) {
	sendMod := &spec.ModuleIR{
		Module:  "m",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name:    "emit_evt",
				Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffSend}}, ""),
				Ret:     &spec.TPrim{Kind: spec.PrimUnit},
				Body:    &spec.IRFrameSend{Kind: "say", Type: &spec.TPrim{Kind: spec.PrimUnit}},
			},
		},
	}
	for _, tgt := range []spec.TargetKind{spec.TargetGoLibrary, spec.TargetGoHTML, spec.TargetSwift, spec.TargetJS, spec.TargetPython, spec.TargetRust} {
		if _, d := BuildBackendPlan(sendMod, PlanOptions{Target: tgt}); d == nil || d.Code != spec.ErrTarget {
			t.Fatalf("BuildBackendPlan(send, %s) expected ErrTarget, got %v", tgt, d)
		}
	}
	if _, d := BuildBackendPlan(sendMod, PlanOptions{Target: spec.TargetGoExec}); d != nil {
		t.Fatalf("BuildBackendPlan(send, go_exec) unexpected error: %v", d)
	}

	protoHazardMod := &spec.ModuleIR{
		Module:  "hazard",
		Profile: spec.DefaultProfile(),
		Records: []spec.RecordDefIR{
			{
				ID: spec.NominalID{Module: "hazard", Name: "Payload"},
				Fields: []spec.FieldIR{
					{Name: "__proto__", Type: &spec.TPrim{Kind: spec.PrimBool}, FieldID: 0},
				},
			},
		},
	}
	if _, d := BuildBackendPlan(protoHazardMod, PlanOptions{Target: spec.TargetJS}); d == nil || d.Code != spec.ErrTarget || !strings.Contains(d.Message, "__proto__") {
		t.Fatalf("TargetJS should reject __proto__ field with F4-TARGET, got %v", d)
	}
	if _, d := BuildBackendPlan(protoHazardMod, PlanOptions{Target: spec.TargetWeb}); d == nil || d.Code != spec.ErrTarget {
		t.Fatalf("TargetWeb should reject __proto__ field with F4-TARGET, got %v", d)
	}
	if _, d := BuildBackendPlan(protoHazardMod, PlanOptions{Target: spec.TargetPython}); d != nil {
		t.Fatalf("TargetPython should allow non-Python reserved key __proto__, got %v", d)
	}

	pyHazardMod := &spec.ModuleIR{
		Module:  "pyhazard",
		Profile: spec.DefaultProfile(),
		Choices: []spec.ChoiceDefIR{
			{
				ID: spec.NominalID{Module: "pyhazard", Name: "Obj"},
				Variants: []spec.VariantIR{
					{
						Name: "Wrap",
						Tag:  0,
						Fields: []spec.FieldIR{
							{Name: "__class__", Type: &spec.TPrim{Kind: spec.PrimBool}, FieldID: 0},
						},
					},
				},
			},
		},
	}
	if _, d := BuildBackendPlan(pyHazardMod, PlanOptions{Target: spec.TargetPython}); d == nil || d.Code != spec.ErrTarget || !strings.Contains(d.Message, "__class__") {
		t.Fatalf("TargetPython should reject __class__ variant field, got %v", d)
	}

	// Verify core.Check enforces consistent target admission across TargetSwift, TargetJS, TargetPython.
	pureWithFail := `fari 4
export refrain ok(b: Bool) -> Bool ! {fail<Bad>}
    if b
        return true
    else
        fail Bad "nope"
    end
end
`
	for _, tgt := range []spec.TargetKind{spec.TargetGoLibrary, spec.TargetSwift, spec.TargetJS, spec.TargetPython} {
		checkTestModule(t, pureWithFail, tgt)
	}

	// Also verify check-level target admission rejects send effect in pure targets.
	sendIRMod := &spec.ModuleIR{
		Module:  "core_send",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name:    "emit_evt",
				Effects: spec.NewEffectRow([]spec.Effect{{Kind: spec.EffSend}}, ""),
				Ret:     &spec.TPrim{Kind: spec.PrimUnit},
			},
		},
	}
	for _, tgt := range []spec.TargetKind{spec.TargetSwift, spec.TargetJS, spec.TargetPython} {
		p := spec.DefaultProfile()
		p.Target = tgt
		sendIRMod.Profile = p
		recheckDiags := core.Recheck(sendIRMod, spec.CheckerDeps{
			Bounds:   bounds.NewProver(),
			Uses:     uses.NewChecker(),
			Sessions: sessions.NewChecker(),
			Codecs:   spelling.NewRegistry(),
			Cost:     cost.NewAnalyzer(),
		}, p)
		if !recheckDiags.HasErrors() || !strings.Contains(recheckDiags.Err().Error(), "F4-TARGET") {
			t.Fatalf("core.Recheck(%s) expected F4-TARGET on EffSend, got %v", tgt, recheckDiags.Err())
		}
	}
}

func TestClassifyNumericBoundary(t *testing.T) {
	safeMax := spec.NatConst(MaxSafeJSInt)
	u64Min := spec.NatConst(MaxSafeJSInt + 1)

	safeInfo := ClassifyNumericRange(spec.NatConst(0), safeMax, spec.DimOne())
	if safeInfo.Class != NumericSafe53 || safeInfo.JSType != "number" || !safeInfo.HasBounds || safeInfo.Max != MaxSafeJSInt {
		t.Fatalf("boundary 2^53-1 misclassified: %+v", safeInfo)
	}
	u64Info := ClassifyNumericRange(spec.NatConst(0), u64Min, spec.DimOne())
	if u64Info.Class != NumericU64 || u64Info.JSType != "bigint" || !u64Info.HasBounds || u64Info.Max != MaxSafeJSInt+1 {
		t.Fatalf("boundary 2^53 misclassified: %+v", u64Info)
	}
	finSafe, ok := ClassifyTypeNumeric(&spec.TFin{N: spec.NatConst(MaxSafeJSInt + 1)}, nil)
	if !ok || finSafe.Class != NumericSafe53 || finSafe.Max != MaxSafeJSInt {
		t.Fatalf("Fin<2^53> should fit safe53, got ok=%v %+v", ok, finSafe)
	}
	finBig, ok := ClassifyTypeNumeric(&spec.TFin{N: spec.NatConst(MaxSafeJSInt + 2)}, nil)
	if !ok || finBig.Class != NumericU64 || finBig.Max != MaxSafeJSInt+1 {
		t.Fatalf("Fin<2^53+1> should require u64, got ok=%v %+v", ok, finBig)
	}
	finZero, ok := ClassifyTypeNumeric(&spec.TFin{N: spec.NatConst(0)}, nil)
	if !ok || finZero.Class != NumericSafe53 || finZero.Max != 0 || finZero.Min != 1 {
		t.Fatalf("empty Fin<0> mismatch: ok=%v %+v", ok, finZero)
	}
}

func TestBackendPlanCrossTargetDeterminismAndSchema(t *testing.T) {
	const src = `fari 4

record WirePacket
    big   : Range<0, 9007199254740992>
    id    : Range<0, 9007199254740991>
    total : UInt
    note  : Utf8<1,64>
end

record Metrics
    slot  : Fin<8>
    title : Line
end

choice Verdict2
    Clear
    Flagged(reason: Utf8<1,64>)
    Blocked
end

protocol Consult roles caller worker
    Idle  caller -> worker say   WirePacket Asked
    Asked worker -> caller teach Verdict2   Done
    terminal Done
end

export refrain inspect_metrics(m: Metrics) -> Fin<8> ! {}
    return m.slot
end

export decision classify_uint(x: UInt) -> Bool ! {}
    return match x
        0 -> true
        _ -> false
    end
end
`
	mod := checkTestModule(t, src, spec.TargetCheck)

	targets := []spec.TargetKind{
		spec.TargetGoLibrary,
		spec.TargetSwift,
		spec.TargetJS,
		spec.TargetPython,
		spec.TargetGoHTML,
	}
	plans := make(map[spec.TargetKind]*BackendPlan, len(targets))
	for _, tgt := range targets {
		pl, d := BuildBackendPlan(mod, PlanOptions{Target: tgt, Source: []byte(src)})
		if d != nil {
			t.Fatalf("BuildBackendPlan(%s) failed: %v", tgt, d)
		}
		plans[tgt] = pl
	}

	base := plans[spec.TargetGoLibrary]
	for _, tgt := range targets[1:] {
		pl := plans[tgt]
		if pl.SourceSHA256() != base.SourceSHA256() {
			t.Fatalf("SourceSHA256 mismatch for %s: %s vs %s", tgt, pl.SourceSHA256(), base.SourceSHA256())
		}
		if !bytes.Equal(pl.PlanJSONBytes(), base.PlanJSONBytes()) {
			t.Fatalf("PlanJSON mismatch between go_library and %s", tgt)
		}
		if pl.FARIContractSHA256() != base.FARIContractSHA256() {
			t.Fatalf("FARIContractSHA256 mismatch between go_library and %s", tgt)
		}
	}

	// Verify normalized choice tags are 1-based while preserving WireTag.
	ch, ok := base.LookupChoice("Verdict2")
	if !ok || len(ch.Variants) != 3 {
		t.Fatalf("Verdict2 missing or unexpected: ok=%v %+v", ok, ch)
	}
	for i, name := range []string{"Clear", "Flagged", "Blocked"} {
		v := ch.Variants[i]
		if v.Name != name || v.Tag != uint32(i+1) || v.WireTag != uint32(i) {
			t.Fatalf("variant %d mismatch: %+v", i, v)
		}
	}
	if ch.Packed1 == nil || len(ch.Packed1.TagMap) != 3 {
		t.Fatalf("Verdict2 missing Packed1Plan: %+v", ch.Packed1)
	}

	// Verify WirePacket numeric classes, Packed1Plan cache, and Metrics Fin/Line rule.
	rec, ok := base.LookupRecord("WirePacket")
	if !ok || len(rec.Fields) != 4 {
		t.Fatalf("WirePacket missing or unexpected: ok=%v %+v", ok, rec)
	}
	if rec.Fields[0].Name != "big" || rec.Fields[0].Type.Numeric == nil || rec.Fields[0].Type.Numeric.Class != NumericU64 {
		t.Fatalf("big field expected u64 numeric: %+v", rec.Fields[0])
	}
	if rec.Fields[1].Name != "id" || rec.Fields[1].Type.Numeric == nil || rec.Fields[1].Type.Numeric.Class != NumericSafe53 {
		t.Fatalf("id field expected safe53 numeric: %+v", rec.Fields[1])
	}
	if rec.Fields[2].Name != "total" || rec.Fields[2].Type.Numeric == nil || rec.Fields[2].Type.Numeric.Class != NumericU64 {
		t.Fatalf("total field expected u64 numeric: %+v", rec.Fields[2])
	}
	if rec.Packed1 == nil {
		t.Fatal("WirePacket missing Packed1Plan")
	}

	metrics, ok := base.LookupRecord("Metrics")
	if !ok || len(metrics.Fields) != 2 {
		t.Fatalf("Metrics missing or unexpected: ok=%v %+v", ok, metrics)
	}
	if metrics.Fields[0].Name != "slot" || metrics.Fields[0].Type.Numeric == nil || metrics.Fields[0].Type.Numeric.Class != NumericSafe53 || metrics.Fields[0].Type.Numeric.Max != 7 {
		t.Fatalf("slot field expected safe53 [0..7]: %+v", metrics.Fields[0])
	}
	if metrics.Fields[1].Name != "title" || metrics.Fields[1].Type.Line == nil || !metrics.Fields[1].Type.Line.RequireUTF8 || metrics.Fields[1].Type.Line.MaxBytes != 1024 {
		t.Fatalf("title field expected LineSpec: %+v", metrics.Fields[1])
	}

	// Verify Protocol host role projections.
	pr, ok := base.LookupProtocol("Consult")
	if !ok || len(pr.HostRoles) != 2 {
		t.Fatalf("Consult protocol missing or unexpected: ok=%v %+v", ok, pr)
	}
	if pr.HostRoles[0].Role != "caller" || !pr.HostRoles[0].IsHost || strings.Join(pr.HostRoles[0].OutboundActs, ",") != "say" || strings.Join(pr.HostRoles[0].InboundActs, ",") != "teach" {
		t.Fatalf("caller host role mismatch: %+v", pr.HostRoles[0])
	}
	if pr.HostRoles[1].Role != "worker" || !pr.HostRoles[1].IsHost || strings.Join(pr.HostRoles[1].OutboundActs, ",") != "teach" || strings.Join(pr.HostRoles[1].InboundActs, ",") != "say" {
		t.Fatalf("worker host role mismatch: %+v", pr.HostRoles[1])
	}

	// Verify UInt match SwitchDAG has no 4096 F4-LIMIT cliff and is shared across pointers & names.
	cd, ok := base.CaseDAG("classify_uint", 0)
	if !ok || cd.DAG == nil || !cd.Coverage.Exhaustive {
		t.Fatalf("classify_uint SwitchDAG missing or non-exhaustive: ok=%v %+v", ok, cd)
	}
	if cd.DAG.Nodes[cd.DAG.Root].Kind != bounds.SwitchNodeIntRange {
		t.Fatalf("classify_uint root kind = %s, want int_range", cd.DAG.Nodes[cd.DAG.Root].Kind)
	}
	var irCase *spec.IRCase
	for _, r := range mod.Refrains {
		if r.Name == "classify_uint" {
			_ = walkExprIR(r.Body, func(e spec.ExprIR) *spec.Diag {
				if c, ok := e.(*spec.IRCase); ok && irCase == nil {
					irCase = c
				}
				return nil
			})
		}
	}
	if dagByPtr, ok := base.SwitchDAGFor(irCase); !ok || len(dagByPtr.Nodes) != len(cd.DAG.Nodes) {
		t.Fatalf("SwitchDAGFor pointer lookup failed: ok=%v", ok)
	}

	// Verify PlanJSON parses cleanly with ABI and immmutability under caller mutation.
	var parsed PlanContract
	if err := json.Unmarshal(base.PlanJSONBytes(), &parsed); err != nil {
		t.Fatalf("unmarshal PlanJSON: %v", err)
	}
	if parsed.ABI != BackendPlanABI || parsed.Schema.Line == nil {
		t.Fatalf("parsed contract missing ABI/Line: %+v", parsed)
	}
	ch.Variants[0].Name = "Tampered"
	rec.Fields[0].Name = "Tampered"
	cd.DAG.Nodes[0].ArmIndex = 99
	if d := base.Validate(); d != nil {
		t.Fatalf("caller mutations corrupted BackendPlan: %v", d)
	}
	freshCh, _ := base.LookupChoice("Verdict2")
	if freshCh.Variants[0].Name != "Clear" {
		t.Fatalf("BackendPlan was mutated through LookupChoice copy: %+v", freshCh)
	}
}

func TestBackendPlanFieldIDSortingAndValidateTamper(t *testing.T) {
	mod := &spec.ModuleIR{
		Module:  "order",
		Profile: spec.DefaultProfile(),
		Types: []spec.TypeDefIR{
			{
				Opaque:  true,
				ID:      spec.NominalID{Module: "order", Name: "Line"},
				Body:    &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(2), High: spec.NatConst(80)},
				Derives: map[spec.PredicateKind]bool{spec.PredData: true},
			},
		},
		Records: []spec.RecordDefIR{
			{
				ID: spec.NominalID{Module: "order", Name: "OutOfOrder"},
				Fields: []spec.FieldIR{
					{Name: "third", FieldID: 9, Type: spec.NewUInt()},
					{Name: "first", FieldID: 1, Type: &spec.TNominal{ID: spec.NominalID{Module: "order", Name: "Line"}, Opaque: true}},
					{Name: "second", FieldID: 4, Type: spec.NewRange(spec.NatConst(0), spec.NatConst(100))},
				},
				Derives: map[spec.PredicateKind]bool{spec.PredData: true},
			},
		},
		Choices: []spec.ChoiceDefIR{
			{
				ID: spec.NominalID{Module: "order", Name: "Mode"},
				Variants: []spec.VariantIR{
					{Name: "Fast", Tag: 0},
					{Name: "Safe", Tag: 1},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			{
				Name:       "open_range",
				Args:       []spec.ParamIR{{Name: "n", Type: &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatExpr{Const: big.NewInt(100000)}}}},
				Ret:        &spec.TPrim{Kind: spec.PrimBool},
				IsDecision: true,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "n", Type: spec.NewRange(spec.NatConst(0), spec.NatConst(100000))}},
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.IntLitExpr{Raw: "42"}}}, Body: &spec.IRConst{Kind: spec.ConstBool, Bool: true}},
						{Patterns: []spec.Pattern{&spec.WildPat{}}, Body: &spec.IRConst{Kind: spec.ConstBool, Bool: false}},
					},
				},
			},
		},
	}

	plan, d := BuildBackendPlan(mod, PlanOptions{Target: spec.TargetJS})
	if d != nil {
		t.Fatalf("BuildBackendPlan failed: %v", d)
	}
	rec, ok := plan.LookupRecord("OutOfOrder")
	if !ok || len(rec.Fields) != 3 {
		t.Fatalf("OutOfOrder missing: %+v", rec)
	}
	if rec.Fields[0].Name != "first" || rec.Fields[0].FieldID != 1 || rec.Fields[0].DeclIndex != 1 ||
		rec.Fields[1].Name != "second" || rec.Fields[1].FieldID != 4 || rec.Fields[1].DeclIndex != 2 ||
		rec.Fields[2].Name != "third" || rec.Fields[2].FieldID != 9 || rec.Fields[2].DeclIndex != 0 {
		t.Fatalf("FieldID sort or DeclIndex wrong: %+v", rec.Fields)
	}
	if rec.Fields[0].Type.Line == nil || rec.Fields[0].Type.Line.MinBytes != 2 || rec.Fields[0].Type.Line.MaxBytes != 80 {
		t.Fatalf("custom LineSpec bounds lost: %+v", rec.Fields[0].Type.Line)
	}
	if plan.Schema().Line.MaxBytes != 80 {
		t.Fatalf("schema LineSpec max bytes = %d, want 80", plan.Schema().Line.MaxBytes)
	}

	// Verify ValidatePlan detects tampering cleanly across invariants (even if PlanJSON/hash are re-signed).
	resyncContract := func(p *BackendPlan) {
		raw, err := marshalCanonicalPlan(p.contract)
		if err != nil {
			t.Fatal(err)
		}
		p.planJSON = raw
	}
	_ = resyncContract
	rehash := func(p *BackendPlan) {
		raw, err := marshalCanonicalPlan(p.contract)
		if err != nil {
			t.Fatal(err)
		}
		p.planJSON = raw
		sum := sha256SumHex(raw)
		p.contractSHA256 = sum
	}

	// 1. Tampered choice zero tag with re-signed hash
	badTag, _ := BuildBackendPlan(mod, PlanOptions{Target: spec.TargetJS})
	badTag.contract.Schema.Choices[0].Variants[0].Tag = 0
	rehash(badTag)
	if d := ValidatePlan(badTag); d == nil || !strings.Contains(d.Message, "1-based") {
		t.Fatalf("ValidatePlan accepted zero choice tag: %v", d)
	}

	// 2. Reversed FieldID sort fails ValidatePlan even with matching JSON hash
	badRec, _ := BuildBackendPlan(mod, PlanOptions{Target: spec.TargetJS})
	badRec.contract.Schema.Records[0].Fields[0], badRec.contract.Schema.Records[0].Fields[1] =
		badRec.contract.Schema.Records[0].Fields[1], badRec.contract.Schema.Records[0].Fields[0]
	rehash(badRec)
	if d := ValidatePlan(badRec); d == nil || !strings.Contains(d.Message, "FieldID") {
		t.Fatalf("ValidatePlan accepted unsorted FieldID record: %v", d)
	}

	// 3. Out-of-bounds SwitchDAG child target fails ValidatePlan
	badDAG, _ := BuildBackendPlan(mod, PlanOptions{Target: spec.TargetPython})
	badDAG.contract.Refrains[0].Cases[0].DAG.Root = 999
	rehash(badDAG)
	if d := ValidatePlan(badDAG); d == nil || d.Code != spec.ErrCover {
		t.Fatalf("ValidatePlan accepted out-of-range SwitchDAG root: %v", d)
	}

	// 4. Stale/mismatched FARIContractSHA256 fails ValidatePlan
	badHash, _ := BuildBackendPlan(mod, PlanOptions{Target: spec.TargetJS})
	badHash.contractSHA256 = strings.Repeat("0", 64)
	if d := ValidatePlan(badHash); d == nil {
		t.Fatal("ValidatePlan accepted mismatched FARIContractSHA256")
	}
}

func sha256SumHex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func TestBackendPlanTupleAndNestedGenericSwitchDAG(t *testing.T) {
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	pairTy := &spec.TTuple{Elems: []spec.Type{boolTy, boolTy}}
	optPairTy := &spec.TOption{Elem: pairTy}

	bLit := func(v bool) spec.Pattern { return &spec.LitPat{Expr: &spec.BoolLitExpr{Value: v}} }
	tup := func(ps ...spec.Pattern) spec.Pattern { return &spec.TuplePat{Elems: ps} }
	ctor := func(name string, args ...spec.Pattern) spec.Pattern { return &spec.CtorPat{Name: name, Args: args} }
	wild := &spec.WildPat{}
	retB := func(v bool) spec.ExprIR { return &spec.IRConst{Kind: spec.ConstBool, Bool: v, Type: boolTy} }

	boxID := spec.NominalID{Module: "tup", Name: "Box"}
	wrapID := spec.NominalID{Module: "tup", Name: "Wrap"}
	aParam := spec.Binder{Name: "A", Kind: spec.Kind{Tag: spec.KindData}}
	aVar := &spec.TVar{Name: "A", Kind: spec.Kind{Tag: spec.KindData}}
	boxOfA := &spec.TNominal{
		ID:   boxID,
		Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: aVar}},
	}
	wrapOfBool := &spec.TNominal{
		ID:   wrapID,
		Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: boolTy}},
	}

	mod := &spec.ModuleIR{
		Module:  "tup",
		Profile: spec.DefaultProfile(),
		Choices: []spec.ChoiceDefIR{
			{
				ID:     boxID,
				Params: []spec.Binder{aParam},
				Variants: []spec.VariantIR{
					{Name: "Box", Tag: 0, Fields: []spec.FieldIR{{Name: "val", Type: aVar, FieldID: 0}}},
				},
			},
			{
				ID:     wrapID,
				Params: []spec.Binder{aParam},
				Variants: []spec.VariantIR{
					{Name: "Wrap", Tag: 0, Fields: []spec.FieldIR{{Name: "inner", Type: boxOfA, FieldID: 0}}},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			{
				Name:       "or_pair",
				Export:     true,
				IsDecision: true,
				Args:       []spec.ParamIR{{Name: "p", Type: pairTy}},
				Ret:        boolTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "p", Type: pairTy}},
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{tup(bLit(true), wild)}, Body: retB(true)},
						{Patterns: []spec.Pattern{tup(bLit(false), bLit(true))}, Body: retB(true)},
						{Patterns: []spec.Pattern{tup(bLit(false), bLit(false))}, Body: retB(false)},
					},
					Type: boolTy,
				},
			},
			{
				Name:       "opt_pair",
				Export:     true,
				IsDecision: true,
				Args:       []spec.ParamIR{{Name: "op", Type: optPairTy}},
				Ret:        boolTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "op", Type: optPairTy}},
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{ctor("None")}, Body: retB(false)},
						{Patterns: []spec.Pattern{ctor("Some", tup(bLit(true), wild))}, Body: retB(true)},
						{Patterns: []spec.Pattern{ctor("Some", tup(bLit(false), bLit(true)))}, Body: retB(true)},
						{Patterns: []spec.Pattern{ctor("Some", tup(bLit(false), bLit(false)))}, Body: retB(false)},
					},
					Type: boolTy,
				},
			},
			{
				Name:       "unwrap_nested_generic",
				Export:     true,
				IsDecision: true,
				Args:       []spec.ParamIR{{Name: "w", Type: wrapOfBool}},
				Ret:        boolTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "w", Type: wrapOfBool}},
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{ctor("Wrap", ctor("Box", bLit(true)))}, Body: retB(true)},
						{Patterns: []spec.Pattern{ctor("Wrap", ctor("Box", bLit(false)))}, Body: retB(false)},
					},
					Type: boolTy,
				},
			},
		},
	}

	plan, d := BuildBackendPlan(mod, PlanOptions{Target: spec.TargetJS})
	if d != nil {
		t.Fatalf("BuildBackendPlan failed on exhaustive tuple/nested-generic module: %v", d)
	}

	for _, name := range []string{"or_pair", "opt_pair", "unwrap_nested_generic"} {
		cd, ok := plan.CaseDAG(name, 0)
		if !ok || cd.DAG == nil || !cd.Coverage.Exhaustive || cd.DAG.HasUncovered {
			t.Fatalf("%s expected exhaustive SwitchDAG, got ok=%v cd=%+v", name, ok, cd)
		}
		if len(cd.DAG.Columns) != 1 || cd.DAG.Columns[0].IsOpen {
			t.Fatalf("%s column should be closed (not IsOpen), got %+v", name, cd.DAG.Columns)
		}
	}

	// Verify or_pair root projects Tuple as a closed Ctor node with IsTuple=true.
	pairDAG, _ := plan.CaseDAG("or_pair", 0)
	root := pairDAG.DAG.Nodes[pairDAG.DAG.Root]
	if root.Kind != bounds.SwitchNodeCtor || len(root.CtorCases) != 1 || !root.CtorCases[0].IsTuple || root.CtorCases[0].Arity != 2 {
		t.Fatalf("or_pair root expected closed Tuple ctor node, got %+v", root)
	}

	// Verify non-exhaustive (Bool, Bool) match still reports F4-COVER with concrete witness.
	incompleteCase := &spec.IRCase{
		Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "p", Type: pairTy}},
		Arms: []spec.IRCaseArm{
			{Patterns: []spec.Pattern{tup(bLit(true), wild)}, Body: retB(true)},
			{Patterns: []spec.Pattern{tup(bLit(false), bLit(true))}, Body: retB(true)},
		},
		Type: boolTy,
	}
	_, cov, diags := BuildCaseSwitchDAG(mod, incompleteCase, spec.DefaultProfile())
	if cov.Exhaustive || len(diags) != 1 || diags[0].Code != spec.ErrCover || len(cov.Witnesses) == 0 || cov.Witnesses[0] != "(false, false)" {
		t.Fatalf("incomplete (Bool, Bool) expected F4-COVER witness \"(false, false)\", got cov=%+v diags=%v", cov, diags)
	}
}
