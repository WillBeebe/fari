package emitgo_test

import (
	"bytes"
	"regexp"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestEmitGoClosureVarOrderDeterministic(t *testing.T) {
	sp := testSpan("closure_det.fari", 1, 1)
	captures := []ir.FieldDecl{
		{Name: "z_cap", Type: ir.TInt64(), Span: sp},
		{Name: "a_cap", Type: ir.TInt64(), Span: sp},
		{Name: "m_cap", Type: ir.TInt64(), Span: sp},
		{Name: "b_cap", Type: ir.TInt64(), Span: sp},
	}
	clT := ir.TClosure(
		"multi",
		[]*ir.Type{ir.TInt64(), ir.TInt64(), ir.TInt64(), ir.TInt64()},
		ir.TInt64(),
		nil,
		8,
		false,
		ir.ClosureVariant{Tag: "multi", EnvFields: captures, Span: sp},
	)
	buildProg := func() *ir.Program {
		p := ir.NewProgram("closuredet")
		p.Functions = []ir.FuncDecl{
			{
				Name:   "make_multi",
				Export: true,
				Params: []ir.ParamDecl{
					{Name: "z_cap", Type: ir.TInt64(), Span: sp},
					{Name: "a_cap", Type: ir.TInt64(), Span: sp},
					{Name: "m_cap", Type: ir.TInt64(), Span: sp},
					{Name: "b_cap", Type: ir.TInt64(), Span: sp},
				},
				Return: clT,
				Body: &ir.Expr{
					Kind:       ir.ExprMakeClosure,
					ClosureTag: "multi",
					Captures: []ir.CaptureBinding{
						{Name: "z_cap", Type: ir.TInt64(), Value: ir.EVar("z_cap", ir.TInt64(), sp), Span: sp},
						{Name: "a_cap", Type: ir.TInt64(), Value: ir.EVar("a_cap", ir.TInt64(), sp), Span: sp},
						{Name: "m_cap", Type: ir.TInt64(), Value: ir.EVar("m_cap", ir.TInt64(), sp), Span: sp},
						{Name: "b_cap", Type: ir.TInt64(), Value: ir.EVar("b_cap", ir.TInt64(), sp), Span: sp},
					},
					Params: []ir.ParamDecl{
						{Name: "y_param", Type: ir.TInt64(), Span: sp},
						{Name: "c_param", Type: ir.TInt64(), Span: sp},
						{Name: "x_param", Type: ir.TInt64(), Span: sp},
						{Name: "d_param", Type: ir.TInt64(), Span: sp},
					},
					Body: ir.EBinary(
						ir.OpAdd,
						ir.EVar("z_cap", ir.TInt64(), sp),
						ir.EVar("y_param", ir.TInt64(), sp),
						ir.TInt64(),
						sp,
					),
					Type: clT,
					Span: sp,
				},
				Span: sp,
			},
		}
		return p
	}

	first, err := emitgo.Emit(buildProg(), emitgo.Options{Package: "closuredet"})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	src := string(first.Code)

	fnRe := regexp.MustCompile(`(?s)func f5ClFn_multi_\d+\(([^)]*)\)[^{]*\{(.*?)\n\}`)
	matches := fnRe.FindAllStringSubmatch(src, -1)
	if len(matches) != 1 {
		t.Fatalf("expected 1 emitted f5ClFn_multi_* helper, got %d", len(matches))
	}
	sigParams, fnBody := matches[0][1], matches[0][2]

	paramRe := regexp.MustCompile(`\b(v_(y_param|c_param|x_param|d_param)_\d+)\b`)
	paramVars := make(map[string]string, 4)
	for _, m := range paramRe.FindAllStringSubmatch(sigParams, -1) {
		paramVars[m[2]] = m[1]
	}
	for _, name := range []string{"c_param", "d_param", "x_param", "y_param"} {
		if paramVars[name] == "" {
			t.Fatalf("missing generated parameter for %q in signature %q", name, sigParams)
		}
	}

	// clScope.vars must be emitted in sorted IR-name order:
	// a_cap, b_cap, c_param, d_param, m_cap, x_param, y_param, z_cap.
	wantBlock := strings.Join([]string{
		"\t_ = f5Depth",
		"\t_ = _env.ACap",
		"\t_ = _env.BCap",
		"\t_ = " + paramVars["c_param"],
		"\t_ = " + paramVars["d_param"],
		"\t_ = _env.MCap",
		"\t_ = " + paramVars["x_param"],
		"\t_ = " + paramVars["y_param"],
		"\t_ = _env.ZCap",
		"\tvar _clRet_",
	}, "\n")
	if !strings.Contains(fnBody, wantBlock) {
		t.Fatalf("closure suppression lines missing or out of order;\nwant block:\n%s\n\ngot body:\n%s", wantBlock, fnBody)
	}
	if gotCount := strings.Count(fnBody, "\n\t_ = "); gotCount != 9 {
		t.Fatalf("expected 9 suppression lines (f5Depth + 8 vars) in closure body, got %d:\n%s", gotCount, fnBody)
	}

	for i := 1; i < 64; i++ {
		got, err := emitgo.Emit(buildProg(), emitgo.Options{Package: "closuredet"})
		if err != nil {
			t.Fatalf("Emit iteration %d failed: %v", i, err)
		}
		if !bytes.Equal(first.Code, got.Code) {
			t.Fatalf("non-deterministic emitted Go output on iteration %d", i)
		}
	}
}
