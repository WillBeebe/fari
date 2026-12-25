package emitpy_test

import (
	"bytes"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func makePureAddPyProgram() *ir.Program {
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

func TestEmitPyWithPreverifiedMatchesFresh(t *testing.T) {
	p := makePureAddPyProgram()
	vr, vdiags := ir.Verify(p)
	if vdiags.HasErrors() || !vr.Valid {
		t.Fatalf("ir.Verify failed: %v", vdiags)
	}

	outFresh, err := emitpy.Emit(p, emitpy.Options{IncludeMetadata: true})
	if err != nil {
		t.Fatalf("Emit(fresh) failed: %v", err)
	}
	outPre, err := emitpy.Emit(p, emitpy.Options{IncludeMetadata: true, Verified: vr})
	if err != nil {
		t.Fatalf("Emit(preverified) failed: %v", err)
	}

	if outPre.Verify != vr {
		t.Fatalf("expected outPre.Verify to reuse caller VerifyResult pointer")
	}
	if !bytes.Equal(outFresh.Py, outPre.Py) || !bytes.Equal(outFresh.Pyi, outPre.Pyi) {
		t.Fatalf("preverified Py/Pyi differs from fresh Emit")
	}

	badOut, badErr := emitpy.Emit(p, emitpy.Options{Verified: &ir.VerifyResult{Valid: false}})
	if badErr == nil || badOut.Report == nil || badOut.Report.Admitted {
		t.Fatalf("expected fail-closed on invalid preverified VerifyResult, got err=%v report=%+v", badErr, badOut.Report)
	}
}
