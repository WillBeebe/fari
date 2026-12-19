package interp

import "github.com/WillBeebe/fari/wire/fari4/spec"

// rejectCustodyModule ensures the reference interpreter never executes go_custody
// modules, issuer-owned custody types, or custody operations.
func rejectCustodyModule(mod *spec.ModuleIR) error {
	if mod == nil {
		return nil
	}
	if mod.Profile.Target == spec.TargetGoCustody ||
		mod.Profile.Name == spec.CustodyProfileName ||
		mod.Admission.Target == spec.TargetGoCustody {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "interpreter forbids go_custody modules; use faric go -custody -package <pkg>")
	}
	for _, td := range mod.Types {
		if spec.ContainsCustodyType(td.Body) {
			return spec.NewDiag(spec.ErrTarget, td.Span, "interpreter forbids custody type %s in %s", td.Body, td.ID.Name)
		}
	}
	for _, rd := range mod.Records {
		for _, f := range rd.Fields {
			if spec.ContainsCustodyType(f.Type) {
				return spec.NewDiag(spec.ErrTarget, f.Span, "interpreter forbids custody type %s in %s.%s", f.Type, rd.ID.Name, f.Name)
			}
		}
	}
	for _, cd := range mod.Choices {
		for _, v := range cd.Variants {
			for _, f := range v.Fields {
				if spec.ContainsCustodyType(f.Type) {
					return spec.NewDiag(spec.ErrTarget, f.Span, "interpreter forbids custody type %s in %s.%s", f.Type, cd.ID.Name, v.Name)
				}
			}
		}
	}
	for _, in := range mod.Inputs {
		if spec.ContainsCustodyType(in.Type) {
			return spec.NewDiag(spec.ErrTarget, in.Span, "interpreter forbids custody type %s in input %s", in.Type, in.Name)
		}
	}
	for _, rf := range mod.Refrains {
		for _, a := range rf.Args {
			if spec.ContainsCustodyType(a.Type) {
				return spec.NewDiag(spec.ErrTarget, a.Span, "interpreter forbids custody type %s in %s", a.Type, rf.Name)
			}
		}
		if spec.ContainsCustodyType(rf.Ret) {
			return spec.NewDiag(spec.ErrTarget, rf.Span, "interpreter forbids custody type %s in %s", rf.Ret, rf.Name)
		}
		if err := rejectCustodyExpr(rf.Body, rf.Name); err != nil {
			return err
		}
	}
	for _, tl := range mod.TopLevel {
		if err := rejectCustodyExpr(tl, "<top-level>"); err != nil {
			return err
		}
	}
	return nil
}

func rejectCustodyExpr(expr spec.ExprIR, owner string) error {
	if expr == nil {
		return nil
	}
	if spec.ContainsCustodyType(expr.IRType()) {
		return spec.NewDiag(spec.ErrTarget, expr.IRSpan(), "interpreter forbids custody type %s in %s", expr.IRType(), owner)
	}
	switch e := expr.(type) {
	case *spec.IRPrim:
		if spec.IsReservedCustodyOp(e.Op) {
			return spec.NewDiag(spec.ErrTarget, e.Span, "interpreter forbids custody operation %q in %s", e.Op, owner)
		}
		for _, a := range e.Args {
			if err := rejectCustodyExpr(a, owner); err != nil {
				return err
			}
		}
	case *spec.IRLet:
		if err := rejectCustodyExpr(e.Value, owner); err != nil {
			return err
		}
		return rejectCustodyExpr(e.Body, owner)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			if err := rejectCustodyExpr(s, owner); err != nil {
				return err
			}
		}
	case *spec.IRTuple:
		for _, el := range e.Elems {
			if err := rejectCustodyExpr(el, owner); err != nil {
				return err
			}
		}
	case *spec.IRList:
		for _, el := range e.Elems {
			if err := rejectCustodyExpr(el, owner); err != nil {
				return err
			}
		}
	case *spec.IRRecord:
		for _, f := range e.Fields {
			if err := rejectCustodyExpr(f.Value, owner); err != nil {
				return err
			}
		}
	case *spec.IRCtor:
		for _, a := range e.Args {
			if err := rejectCustodyExpr(a, owner); err != nil {
				return err
			}
		}
	case *spec.IRField:
		return rejectCustodyExpr(e.Target, owner)
	case *spec.IRCase:
		for _, sc := range e.Scrutinees {
			if err := rejectCustodyExpr(sc, owner); err != nil {
				return err
			}
		}
		for _, arm := range e.Arms {
			if err := rejectCustodyExpr(arm.Guard, owner); err != nil {
				return err
			}
			if err := rejectCustodyExpr(arm.Body, owner); err != nil {
				return err
			}
		}
	case *spec.IRIf:
		if err := rejectCustodyExpr(e.Cond, owner); err != nil {
			return err
		}
		if err := rejectCustodyExpr(e.Then, owner); err != nil {
			return err
		}
		return rejectCustodyExpr(e.Else, owner)
	case *spec.IRApply:
		if err := rejectCustodyExpr(e.Callee, owner); err != nil {
			return err
		}
		for _, a := range e.Args {
			if err := rejectCustodyExpr(a, owner); err != nil {
				return err
			}
		}
	case *spec.IRClosure:
		return rejectCustodyExpr(e.Body, owner)
	case *spec.IRPack:
		return rejectCustodyExpr(e.Value, owner)
	case *spec.IROpen:
		if err := rejectCustodyExpr(e.Target, owner); err != nil {
			return err
		}
		return rejectCustodyExpr(e.Body, owner)
	case *spec.IRHandle:
		if err := rejectCustodyExpr(e.Body, owner); err != nil {
			return err
		}
		return rejectCustodyExpr(e.Handler, owner)
	case *spec.IREncore:
		if err := rejectCustodyExpr(e.Body, owner); err != nil {
			return err
		}
		return rejectCustodyExpr(e.Handler, owner)
	case *spec.IRRepeat:
		return rejectCustodyExpr(e.Body, owner)
	case *spec.IRUsing:
		if err := rejectCustodyExpr(e.Value, owner); err != nil {
			return err
		}
		return rejectCustodyExpr(e.Body, owner)
	case *spec.IRScope:
		if err := rejectCustodyExpr(e.Issuer, owner); err != nil {
			return err
		}
		return rejectCustodyExpr(e.Body, owner)
	case *spec.IRReturn:
		return rejectCustodyExpr(e.Value, owner)
	case *spec.IRFail:
		if err := rejectCustodyExpr(e.Message, owner); err != nil {
			return err
		}
		return rejectCustodyExpr(e.Payload, owner)
	case *spec.IRCoerce:
		return rejectCustodyExpr(e.Value, owner)
	case *spec.IRFrameSend:
		return rejectCustodyExpr(e.Payload, owner)
	case *spec.IRServe:
		return rejectCustodyExpr(e.Value, owner)
	}
	return nil
}
