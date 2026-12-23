package caps_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func makeMillion8ProbeProgram(sp ir.Span) *ir.Program {
	p := ir.NewProgram("million8_probe")
	p.ABI = ir.ABI2
	lit := &ir.Expr{
		Kind:        ir.ExprConst,
		ConstKind:   ir.ConstMillion8,
		Million8IDs: []uint32{0, 1, 2, 3, 4, 5, 65536, 999999},
		Type:        ir.TMillion8("Raw"),
		Span:        sp,
	}
	audio := &ir.Expr{
		Kind:           ir.ExprMillion8Op,
		Million8Op:     ir.M8AsSchema,
		Target:         lit,
		Million8Schema: "AudioCausal1",
		Type:           ir.TMillion8("AudioCausal1"),
		Span:           sp,
	}
	bin := &ir.Expr{
		Kind:       ir.ExprMillion8Op,
		Million8Op: ir.M8BandBin,
		Target:     audio,
		Index:      23,
		Type:       ir.TBandBin(),
		Span:       sp,
	}
	val := &ir.Expr{
		Kind:       ir.ExprMillion8Op,
		Million8Op: ir.M8BinValue,
		Target:     bin,
		Type:       ir.TUInt32(),
		Span:       sp,
	}
	p.Functions = []ir.FuncDecl{{
		Name:   "probe",
		Export: true,
		Return: ir.TUInt32(),
		Body:   val,
		Span:   sp,
	}}
	return p
}

func TestMillion8TargetAdmissionsAndRejections(t *testing.T) {
	sp := testSpan(14, 5)
	prog := makeMillion8ProbeProgram(sp)

	for _, okTarget := range []caps.TargetKind{caps.TargetGoApp, caps.TargetGoLib, caps.TargetTestRunner} {
		rep, diags := caps.Admit(prog, okTarget)
		if !rep.Admitted || diags.HasErrors() {
			t.Fatalf("expected Million8 admitted on %s, got: %v", okTarget, diags)
		}
		if !slices.Contains(rep.FeaturesUsed, caps.FeatMillion8) {
			t.Fatalf("expected FeaturesUsed on %s to contain %q, got %v", okTarget, caps.FeatMillion8, rep.FeaturesUsed)
		}
	}

	for _, badTarget := range []caps.TargetKind{caps.TargetJSESM, caps.TargetPython, caps.TargetErlangOTP, caps.TargetWebUI, caps.TargetSwiftUI} {
		rep, diags := caps.Admit(prog, badTarget)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET rejection for Million8 on %s, got admitted=%v diags=%v", badTarget, rep.Admitted, diags)
		}
		var matchedSpan, matchedText bool
		for _, d := range diags {
			if d.Code == ir.ErrTarget {
				if d.Span == sp {
					matchedSpan = true
				}
				if strings.Contains(d.Message, "Million8") {
					matchedText = true
				}
			}
		}
		if !matchedSpan || !matchedText {
			t.Fatalf("expected exact span %s and Million8 message on %s, got %v", sp, badTarget, diags)
		}
	}

	// Verify ContainsMillion8Type / UsesMillion8 fallback gating on type declarations alone.
	spType := testSpan(22, 3)
	typeOnly := ir.NewProgram("m8_type_only")
	typeOnly.ABI = ir.ABI2
	typeOnly.Types = []ir.TypeDecl{{
		Name:   "WrappedID",
		Export: true,
		Body:   ir.TOption(ir.TMillionID()),
		Span:   spType,
	}}
	if !typeOnly.UsesMillion8() {
		t.Fatal("expected typeOnly.UsesMillion8() == true")
	}
	if hasM8, _ := ir.ContainsMillion8Type(typeOnly, typeOnly.Types[0].Body); !hasM8 {
		t.Fatal("expected ir.ContainsMillion8Type == true for Option<MillionID>")
	}
	for _, okTarget := range []caps.TargetKind{caps.TargetGoApp, caps.TargetGoLib, caps.TargetTestRunner} {
		if rep, diags := caps.Admit(typeOnly, okTarget); !rep.Admitted || diags.HasErrors() {
			t.Fatalf("expected type-only Million8 admitted on %s, got %v", okTarget, diags)
		}
	}
	for _, badTarget := range []caps.TargetKind{caps.TargetJSESM, caps.TargetPython, caps.TargetErlangOTP} {
		rep, diags := caps.Admit(typeOnly, badTarget)
		if rep.Admitted || !diags.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET on %s for Option<MillionID>, got %v", badTarget, diags)
		}
	}
}
