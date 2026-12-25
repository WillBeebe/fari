package emitotp_test

import (
	"bytes"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func makePureAddOTPProgram() *ir.Program {
	s := sp("add.fari", 3, 1)
	p := ir.NewProgram("add_demo")
	p.Functions = []ir.FuncDecl{{
		Name:       "add_two",
		Export:     true,
		IsDecision: true,
		Params: []ir.ParamDecl{
			{Name: "a", Type: ir.TInt64(), Span: s},
			{Name: "b", Type: ir.TInt64(), Span: s},
		},
		Return: ir.TInt64(),
		Body:   ir.EBinary(ir.OpAdd, ir.EVar("a", ir.TInt64(), s), ir.EVar("b", ir.TInt64(), s), ir.TInt64(), s),
		Span:   s,
	}}
	return p
}

func TestEmitOTPWithPreverifiedMatchesFresh(t *testing.T) {
	p := makePureAddOTPProgram()
	vr, vdiags := ir.Verify(p)
	if vdiags.HasErrors() || !vr.Valid {
		t.Fatalf("ir.Verify failed: %v", vdiags)
	}

	outFresh, errFresh := emitotp.Emit(p, emitotp.Options{})
	if errFresh != nil {
		t.Fatalf("Emit(fresh) failed: %v", errFresh)
	}
	outPre, errPre := emitotp.Emit(p, emitotp.Options{Verified: vr})
	if errPre != nil {
		t.Fatalf("Emit(preverified) failed: %v", errPre)
	}

	if !bytes.Equal(outFresh.Erlang, outPre.Erlang) ||
		!bytes.Equal(outFresh.SupervisorErlang, outPre.SupervisorErlang) ||
		!bytes.Equal(outFresh.Elixir, outPre.Elixir) {
		t.Fatalf("preverified OTP output differs from fresh Emit")
	}
	if outFresh.PlanDigest != outPre.PlanDigest || outFresh.InterfaceDigest != outPre.InterfaceDigest {
		t.Fatalf("digest mismatch: fresh=(%s,%s) pre=(%s,%s)",
			outFresh.InterfaceDigest, outFresh.PlanDigest, outPre.InterfaceDigest, outPre.PlanDigest)
	}

	badOut, badErr := emitotp.Emit(p, emitotp.Options{Verified: &ir.VerifyResult{Valid: false}})
	if badOut != nil || badErr == nil {
		t.Fatalf("expected fail-closed on invalid preverified VerifyResult, got out=%+v err=%v", badOut, badErr)
	}
}
