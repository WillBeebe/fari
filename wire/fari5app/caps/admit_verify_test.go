package caps_test

import (
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestAdmitWithVerifyAndPreverified(t *testing.T) {
	p := makePureFoldProgram()

	repPlain, diagsPlain := caps.Admit(p, caps.TargetJSESM)
	if diagsPlain.HasErrors() || !repPlain.Admitted {
		t.Fatalf("baseline Admit failed: %v", diagsPlain)
	}

	repWith, vr, diagsWith := caps.AdmitWithVerify(p, caps.TargetJSESM)
	if diagsWith.HasErrors() || !repWith.Admitted {
		t.Fatalf("AdmitWithVerify failed: %v", diagsWith)
	}
	if vr == nil || !vr.Valid || vr.PlanDigest == "" {
		t.Fatalf("AdmitWithVerify returned invalid VerifyResult: %+v", vr)
	}

	repPre, diagsPre := caps.AdmitPreverified(p, caps.TargetJSESM, vr)
	if diagsPre.HasErrors() || !repPre.Admitted {
		t.Fatalf("AdmitPreverified with valid vr failed: %v", diagsPre)
	}
	if len(repPre.FeaturesUsed) != len(repPlain.FeaturesUsed) {
		t.Fatalf("FeaturesUsed length mismatch: %v vs %v", repPre.FeaturesUsed, repPlain.FeaturesUsed)
	}

	// nil vr falls back cleanly to ir.Verify.
	repNilFallback, diagsNil := caps.AdmitPreverified(p, caps.TargetJSESM, nil)
	if diagsNil.HasErrors() || !repNilFallback.Admitted {
		t.Fatalf("AdmitPreverified nil fallback failed: %v", diagsNil)
	}

	// Fail closed on synthetic invalid VerifyResult (Valid=false without diagnostics).
	repBadSynth, diagsBadSynth := caps.AdmitPreverified(p, caps.TargetJSESM, &ir.VerifyResult{Valid: false})
	if repBadSynth.Admitted || !diagsBadSynth.HasErrors() {
		t.Fatalf("expected fail-closed on Valid=false VerifyResult, got admitted=%v diags=%v", repBadSynth.Admitted, diagsBadSynth)
	}

	// Fail closed when preverified VerifyResult carries IR errors.
	badProg := ir.NewProgram("bad_ir")
	badProg.Functions = []ir.FuncDecl{{
		Name:   "bad_ret",
		Return: ir.TInt64(),
		Body:   ir.EBool(true, testSpan(2, 1)),
		Span:   testSpan(2, 1),
	}}
	badVR, badVRDiags := ir.Verify(badProg)
	if !badVRDiags.HasErrors() || badVR.Valid {
		t.Fatalf("expected invalid IR VerifyResult")
	}
	repBadVR, diagsBadVR := caps.AdmitPreverified(p, caps.TargetJSESM, badVR)
	if repBadVR.Admitted || !diagsBadVR.HasCode(ir.ErrType) {
		t.Fatalf("expected fail-closed preserving vr.Diagnostics, got admitted=%v diags=%v", repBadVR.Admitted, diagsBadVR)
	}

	// Registry nil and unsupported targets must fail closed even with a valid vr.
	var nilReg *caps.Registry
	repNilReg, diagsNilReg := nilReg.AdmitPreverified(p, caps.TargetJSESM, vr)
	if repNilReg.Admitted || !diagsNilReg.HasCode(ir.ErrTarget) {
		t.Fatalf("expected fail-closed on nil Registry, got %v", diagsNilReg)
	}
	repUnsup, diagsUnsup := caps.AdmitPreverified(p, caps.TargetKind("nonexistent_target"), vr)
	if repUnsup.Admitted || !diagsUnsup.HasCode(ir.ErrTarget) {
		t.Fatalf("expected fail-closed on unsupported target, got %v", diagsUnsup)
	}
}
