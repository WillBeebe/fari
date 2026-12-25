package emitjs_test

import (
	"bytes"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func makePureAddJSProgram() *ir.Program {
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

func TestEmitJSWithPreverifiedMatchesFresh(t *testing.T) {
	p := makePureAddJSProgram()
	vr, vdiags := ir.Verify(p)
	if vdiags.HasErrors() || !vr.Valid {
		t.Fatalf("ir.Verify failed: %v", vdiags)
	}

	outFresh, err := emitjs.Emit(p, emitjs.Options{IncludeMetadata: true})
	if err != nil {
		t.Fatalf("Emit(fresh) failed: %v", err)
	}
	outPre, err := emitjs.Emit(p, emitjs.Options{IncludeMetadata: true, Verified: vr})
	if err != nil {
		t.Fatalf("Emit(preverified) failed: %v", err)
	}

	if outPre.Verify != vr {
		t.Fatalf("expected outPre.Verify to reuse caller VerifyResult pointer")
	}
	if !bytes.Equal(outFresh.JS, outPre.JS) || !bytes.Equal(outFresh.DTS, outPre.DTS) {
		t.Fatalf("preverified JS/DTS differs from fresh Emit")
	}

	badOut, badErr := emitjs.Emit(p, emitjs.Options{Verified: &ir.VerifyResult{Valid: false}})
	if badErr == nil || badOut.Report == nil || badOut.Report.Admitted {
		t.Fatalf("expected fail-closed on invalid preverified VerifyResult, got err=%v report=%+v", badErr, badOut.Report)
	}
}
