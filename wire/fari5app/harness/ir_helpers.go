package harness

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// EvalExprWithEnv evaluates expr inside prog via eval.EvalFunc by wrapping expr
// into a verified temporary function over a clone of prog. This guarantees exact
// semantic parity with eval (zero custom interpreter drift) and never mutates prog.
func EvalExprWithEnv(prog *ir.Program, expr *ir.Expr, bindings []NamedInput, expectedType *ir.Type, opts *eval.EvalOptions) (eval.Value, error) {
	if prog == nil {
		return eval.Value{}, fmt.Errorf("nil program")
	}
	if expr == nil {
		return eval.UnitVal(), nil
	}
	cloned := cloneProgram(prog)
	retT := expectedType
	if retT == nil {
		retT = expr.Type
	}
	if retT == nil {
		retT = ir.TBool()
	}

	params := make([]ir.ParamDecl, 0, len(bindings))
	args := make([]eval.Value, 0, len(bindings))
	envTypes := make(map[string]*ir.Type, len(bindings))
	for _, b := range bindings {
		pt := b.TypeFromValue()
		if pt == nil {
			pt = ir.TInt64()
		}
		params = append(params, ir.ParamDecl{Name: b.Name, Type: pt, Span: expr.Span})
		args = append(args, b.Value.Clone())
		envTypes[b.Name] = pt
	}

	exprCopy := resolveVarTypes(cloneExpr(expr), cloned, envTypes)
	const synthName = "__fari_harness_eval__"
	kept := make([]ir.FuncDecl, 0, len(cloned.Functions)+1)
	for _, f := range cloned.Functions {
		if f.Name != synthName {
			kept = append(kept, f)
		}
	}
	kept = append(kept, ir.FuncDecl{
		Name:   synthName,
		Export: false,
		Params: params,
		Return: retT,
		Body:   exprCopy,
		Span:   expr.Span,
	})
	cloned.Functions = kept
	cloned.Scenarios = nil
	cloned.Properties = nil

	res, err := eval.EvalFunc(cloned, synthName, args, opts)
	if err != nil {
		return eval.Value{}, err
	}
	return res.Value, nil
}

// TypeFromValue returns the declared type, or the IR type corresponding to b.Value when none is given.
func (b NamedInput) TypeFromValue() *ir.Type {
	if b.Type != nil {
		return b.Type
	}
	return irTypeOfValue(b.Value)
}

func irTypeOfValue(v eval.Value) *ir.Type {
	switch v.Kind {
	case eval.ValUnit:
		return ir.TUnit()
	case eval.ValBool:
		return ir.TBool()
	case eval.ValInt:
		switch v.Width {
		case ir.TypeInt8:
			return ir.TInt8()
		case ir.TypeInt16:
			return ir.TInt16()
		case ir.TypeInt32:
			return ir.TInt32()
		default:
			return ir.TInt64()
		}
	case eval.ValUInt:
		switch v.Width {
		case ir.TypeUInt8:
			return ir.TUInt8()
		case ir.TypeUInt16:
			return ir.TUInt16()
		case ir.TypeUInt32:
			return ir.TUInt32()
		default:
			return ir.TUInt64()
		}
	case eval.ValFloat64:
		return ir.TFloat64(v.FloatPolicy)
	case eval.ValFixed:
		return ir.TFixed(v.Scale, v.Precision, v.Rounding)
	case eval.ValTimestamp:
		return ir.TTimestamp(v.TimeUnit)
	case eval.ValDuration:
		return ir.TDuration(v.TimeUnit)
	case eval.ValString:
		maxB := maxU64(64, uint64(len(v.StrVal)))
		return ir.TUtf8(0, maxB)
	case eval.ValBytes:
		maxB := maxU64(64, uint64(len(v.BytesVal)))
		return ir.TBytes(0, maxB)
	case eval.ValSeq:
		maxL := maxU64(8, maxU64(v.Cap, uint64(len(v.Elems))))
		elemT := ir.TInt64()
		if len(v.Elems) > 0 {
			elemT = irTypeOfValue(v.Elems[0])
		}
		return ir.TSeq(elemT, 0, maxL)
	case eval.ValTuple:
		elems := make([]*ir.Type, len(v.Elems))
		for i, e := range v.Elems {
			elems[i] = irTypeOfValue(e)
		}
		return ir.TTuple(elems...)
	case eval.ValRecord, eval.ValChoice:
		if v.TypeName != "" {
			return ir.TNamed(v.TypeName)
		}
		fields := make([]ir.FieldDecl, len(v.Fields))
		for i, f := range v.Fields {
			fields[i] = ir.FieldDecl{Name: f.Name, Type: irTypeOfValue(f.Value)}
		}
		return ir.TRecord("", fields...)
	case eval.ValOption:
		if v.Inner != nil {
			return ir.TOption(irTypeOfValue(*v.Inner))
		}
		return ir.TOption(ir.TInt64())
	case eval.ValResult:
		okT := ir.TInt64()
		if v.IsOk && v.Inner != nil {
			okT = irTypeOfValue(*v.Inner)
		}
		return ir.TResult(okT, ir.TUtf8(0, 64))
	default:
		return ir.TUnit()
	}
}

func cloneProgram(p *ir.Program) *ir.Program {
	if p == nil {
		return nil
	}
	cp := *p
	cp.Imports = append([]ir.ImportPin(nil), p.Imports...)
	cp.Types = append([]ir.TypeDecl(nil), p.Types...)
	cp.Functions = append([]ir.FuncDecl(nil), p.Functions...)
	cp.Effects = append([]ir.EffectDecl(nil), p.Effects...)
	cp.Actors = append([]ir.ActorDecl(nil), p.Actors...)
	cp.Supervisors = append([]ir.SupervisorSpec(nil), p.Supervisors...)
	cp.Generators = append([]ir.GeneratorSpec(nil), p.Generators...)
	cp.Properties = append([]ir.PropertySpec(nil), p.Properties...)
	cp.Scenarios = append([]ir.ScenarioSpec(nil), p.Scenarios...)
	if p.Metadata != nil {
		cp.Metadata = make(map[string]string, len(p.Metadata))
		for k, v := range p.Metadata {
			cp.Metadata[k] = v
		}
	}
	return &cp
}

func stripP7Specs(p *ir.Program) *ir.Program {
	cp := cloneProgram(p)
	if cp != nil {
		cp.Generators = nil
		cp.Properties = nil
		cp.Scenarios = nil
	}
	return cp
}

func cloneExpr(e *ir.Expr) *ir.Expr {
	if e == nil {
		return nil
	}
	cp := *e
	cp.Target = cloneExpr(e.Target)
	cp.Left = cloneExpr(e.Left)
	cp.Right = cloneExpr(e.Right)
	cp.Cond = cloneExpr(e.Cond)
	cp.Then = cloneExpr(e.Then)
	cp.Else = cloneExpr(e.Else)
	cp.Value = cloneExpr(e.Value)
	cp.Body = cloneExpr(e.Body)
	cp.Init = cloneExpr(e.Init)
	cp.Step = cloneExpr(e.Step)
	if len(e.Args) > 0 {
		cp.Args = make([]*ir.Expr, len(e.Args))
		for i, a := range e.Args {
			cp.Args[i] = cloneExpr(a)
		}
	}
	if len(e.Fields) > 0 {
		cp.Fields = make([]ir.FieldInit, len(e.Fields))
		for i, f := range e.Fields {
			cp.Fields[i] = ir.FieldInit{Name: f.Name, Value: cloneExpr(f.Value), Span: f.Span}
		}
	}
	if len(e.Arms) > 0 {
		cp.Arms = make([]ir.MatchArm, len(e.Arms))
		for i, arm := range e.Arms {
			cp.Arms[i] = ir.MatchArm{Pattern: arm.Pattern, Guard: cloneExpr(arm.Guard), Body: cloneExpr(arm.Body), Span: arm.Span}
		}
	}
	if len(e.Stmts) > 0 {
		cp.Stmts = make([]*ir.Stmt, len(e.Stmts))
		for i, st := range e.Stmts {
			if st != nil {
				stCp := *st
				stCp.Value = cloneExpr(st.Value)
				stCp.Cond = cloneExpr(st.Cond)
				stCp.Expr = cloneExpr(st.Expr)
				cp.Stmts[i] = &stCp
			}
		}
	}
	return &cp
}

func resolveVarTypes(e *ir.Expr, prog *ir.Program, env map[string]*ir.Type) *ir.Expr {
	if e == nil {
		return nil
	}
	switch e.Kind {
	case ir.ExprVar:
		if e.Type == nil && env != nil {
			if t, ok := env[e.Name]; ok {
				e.Type = t
			}
		}
	case ir.ExprCall:
		if fn := prog.LookupFunc(e.Name); fn != nil {
			if e.Type == nil {
				e.Type = fn.Return
			}
			for i, a := range e.Args {
				resolveVarTypes(a, prog, env)
				if a != nil && a.Kind == ir.ExprConst && (a.ConstKind == ir.ConstInt || a.ConstKind == ir.ConstUInt) && i < len(fn.Params) && fn.Params[i].Type != nil {
					a.Type = fn.Params[i].Type
				}
			}
		}
	case ir.ExprBinary:
		resolveVarTypes(e.Left, prog, env)
		resolveVarTypes(e.Right, prog, env)
		alignLiteralTypes(e.Left, e.Right)
		if e.Type == nil {
			switch e.BinOp {
			case ir.OpEq, ir.OpNe, ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe, ir.OpAnd, ir.OpOr:
				e.Type = ir.TBool()
			default:
				if e.Left != nil {
					e.Type = e.Left.Type
				}
			}
		}
	}
	for _, ch := range []*ir.Expr{e.Target, e.Cond, e.Then, e.Else, e.Value, e.Body, e.Init, e.Step} {
		resolveVarTypes(ch, prog, env)
	}
	if e.Kind != ir.ExprBinary {
		resolveVarTypes(e.Left, prog, env)
		resolveVarTypes(e.Right, prog, env)
	}
	for _, a := range e.Args {
		resolveVarTypes(a, prog, env)
	}
	return e
}

func maxU64(a, b uint64) uint64 {
	return w5MaxU64(a, b)
}

func max64(a, b int64) int64 {
	return w5MaxI64(a, b)
}
