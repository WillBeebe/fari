package emitgo

import (
	"fmt"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (c *exprCompiler) emitMatchExprTo(scope *lexScope, target string, scrut *ir.Expr, arms []ir.MatchArm, targetType *ir.Type, needValue bool) bool {
	scrutT := c.exprType(scope, scrut)
	scrutVal, term := c.emitExpr(scope, scrut)
	if term {
		return true
	}
	sv := fmt.Sprintf("_scrut_%d", c.em.allocID())
	fmt.Fprintf(c.out, "%s := %s\n_ = %s\n", sv, scrutVal, sv)
	matchedVar := fmt.Sprintf("_matched_%d", c.em.allocID())
	fmt.Fprintf(c.out, "%s := false\n", matchedVar)

	allArmTerm := len(arms) > 0
	hasUnconditional := false
	for _, arm := range arms {
		if hasUnconditional {
			break
		}
		if arm.Guard == nil && (arm.Pattern.Kind == ir.PatWildcard || arm.Pattern.Kind == ir.PatVar) {
			hasUnconditional = true
		}
		fmt.Fprintf(c.out, "if !%s {\n", matchedVar)
		armScope := newLexScope(scope)
		closes := c.emitPatternConds(armScope, sv, scrutT, arm.Pattern)
		if arm.Guard != nil {
			gv, gTerm := c.emitExpr(armScope, arm.Guard)
			if gTerm {
				for i := 0; i < closes; i++ {
					c.out.WriteString("}\n")
				}
				c.out.WriteString("}\n")
				continue
			}
			fmt.Fprintf(c.out, "if %s {\n", gv)
			closes++
		}
		fmt.Fprintf(c.out, "%s = true\n", matchedVar)
		var armTerm bool
		if needValue {
			armTerm = c.emitExprTo(armScope, target, arm.Body, targetType)
		} else if c.isDiscardablePerformExpr(armScope, arm.Body) {
			armTerm = c.emitDiscardedPerformExpr(armScope, arm.Body)
		} else {
			_, armTerm = c.emitExpr(armScope, arm.Body)
		}
		if !armTerm {
			allArmTerm = false
		}
		for i := 0; i < closes; i++ {
			c.out.WriteString("}\n")
		}
		c.out.WriteString("}\n")
	}

	if needValue && !hasUnconditional {
		c.em.useHelper("trap")
		fmt.Fprintf(c.out, "if !%s { panic(F5TrapError{Code: %q, Message: \"non-exhaustive match\"}) }\n", matchedVar, string(ir.ErrCover))
	}
	return hasUnconditional && allArmTerm
}

func (c *exprCompiler) emitPatternConds(scope *lexScope, valExpr string, valT *ir.Type, p *ir.Pattern) int {
	if p == nil {
		return 0
	}
	rt := c.em.resolveAlias(valT)
	switch p.Kind {
	case ir.PatWildcard:
		return 0
	case ir.PatVar:
		b := scope.declare(c.em, p.Name, valT, false)
		c.markIfUniqueBind(b)
		fmt.Fprintf(c.out, "var %s %s = %s\n_ = %s\n", b.goVar, c.em.goType(valT), valExpr, b.goVar)
		return 0
	case ir.PatConst:
		cv, _ := c.emitExpr(scope, p.Const)
		if isScalarEqDirect(rt) {
			fmt.Fprintf(c.out, "if %s == (%s) {\n", valExpr, cv)
		} else {
			eqFn := c.em.ensureEqFunc(valT)
			fmt.Fprintf(c.out, "if %s(%s, %s) {\n", eqFn, valExpr, cv)
		}
		return 1
	case ir.PatRange:
		lv, _ := c.emitExpr(scope, p.Low)
		hv, _ := c.emitExpr(scope, p.High)
		if isScalarOrdDirect(rt) {
			fmt.Fprintf(c.out, "if %s >= (%s) && %s <= (%s) {\n", valExpr, lv, valExpr, hv)
		} else {
			cmpFn := c.em.ensureCmpFunc(valT)
			fmt.Fprintf(c.out, "if %s(%s, %s) >= 0 && %s(%s, %s) <= 0 {\n", cmpFn, valExpr, lv, cmpFn, valExpr, hv)
		}
		return 1
	case ir.PatSome:
		fmt.Fprintf(c.out, "if %s.Some {\n", valExpr)
		closes := 1
		if len(p.Sub) == 1 && rt != nil && rt.Kind == ir.TypeOption {
			inner := fmt.Sprintf("_optV_%d", c.em.allocID())
			fmt.Fprintf(c.out, "%s := %s.Val\n_ = %s\n", inner, valExpr, inner)
			closes += c.emitPatternConds(scope, inner, rt.Elem, p.Sub[0])
		}
		return closes
	case ir.PatNone:
		fmt.Fprintf(c.out, "if !%s.Some {\n", valExpr)
		return 1
	case ir.PatOk:
		fmt.Fprintf(c.out, "if %s.Ok {\n", valExpr)
		closes := 1
		if len(p.Sub) == 1 && rt != nil && rt.Kind == ir.TypeResult {
			inner := fmt.Sprintf("_okV_%d", c.em.allocID())
			fmt.Fprintf(c.out, "%s := %s.Val\n_ = %s\n", inner, valExpr, inner)
			closes += c.emitPatternConds(scope, inner, rt.Elem, p.Sub[0])
		}
		return closes
	case ir.PatErr:
		fmt.Fprintf(c.out, "if !%s.Ok {\n", valExpr)
		closes := 1
		if len(p.Sub) == 1 && rt != nil && rt.Kind == ir.TypeResult {
			inner := fmt.Sprintf("_errV_%d", c.em.allocID())
			fmt.Fprintf(c.out, "%s := %s.Err\n_ = %s\n", inner, valExpr, inner)
			closes += c.emitPatternConds(scope, inner, rt.Err, p.Sub[0])
		}
		return closes
	case ir.PatTuple:
		if rt != nil && rt.Kind == ir.TypeTuple {
			if len(rt.Elems) == 1 && len(p.Sub) == 1 {
				return c.emitPatternConds(scope, valExpr, rt.Elems[0], p.Sub[0])
			}
			closes := 0
			for i, sp := range p.Sub {
				if i < len(rt.Elems) {
					subV := fmt.Sprintf("_tup_%d", c.em.allocID())
					fmt.Fprintf(c.out, "%s := %s.F%d\n_ = %s\n", subV, valExpr, i, subV)
					closes += c.emitPatternConds(scope, subV, rt.Elems[i], sp)
				}
			}
			return closes
		}
		return 0
	case ir.PatRecord:
		if rt != nil && rt.Kind == ir.TypeRecord {
			fMap := c.em.recordFieldMap(rt)
			closes := 0
			for _, fp := range p.Fields {
				var fType *ir.Type
				for _, df := range rt.Fields {
					if df.Name == fp.Name {
						fType = df.Type
						break
					}
				}
				subV := fmt.Sprintf("_recf_%d", c.em.allocID())
				fmt.Fprintf(c.out, "%s := %s.%s\n_ = %s\n", subV, valExpr, fMap[fp.Name], subV)
				closes += c.emitPatternConds(scope, subV, fType, fp.Pattern)
			}
			return closes
		}
		return 0
	case ir.PatChoice:
		fmt.Fprintf(c.out, "if %s.Tag == %q {\n", valExpr, p.Name)
		closes := 1
		if rt != nil && rt.Kind == ir.TypeChoice {
			meta := c.em.choiceMetaMap(rt)[p.Name]
			if len(p.Sub) > 0 && meta.PayloadStruct != "" {
				for i, sp := range p.Sub {
					if i < len(meta.Fields) {
						f := meta.Fields[i]
						subV := fmt.Sprintf("_chf_%d", c.em.allocID())
						fmt.Fprintf(c.out, "%s := %s.%s.%s\n_ = %s\n", subV, valExpr, meta.GoField, meta.FieldGo[f.Name], subV)
						closes += c.emitPatternConds(scope, subV, f.Type, sp)
					}
				}
			}
			if len(p.Fields) > 0 && meta.PayloadStruct != "" {
				for _, fp := range p.Fields {
					var fType *ir.Type
					for _, df := range meta.Fields {
						if df.Name == fp.Name {
							fType = df.Type
							break
						}
					}
					subV := fmt.Sprintf("_chf_%d", c.em.allocID())
					fmt.Fprintf(c.out, "%s := %s.%s.%s\n_ = %s\n", subV, valExpr, meta.GoField, meta.FieldGo[fp.Name], subV)
					closes += c.emitPatternConds(scope, subV, fType, fp.Pattern)
				}
			}
		}
		return closes
	case ir.PatJsonPresence:
		c.em.useHelper("json")
		var elR *ir.Type
		if rt != nil {
			elR = c.em.resolveAlias(rt.Elem)
		}
		elemIsJV := elR != nil && elR.Kind == ir.TypeJsonValue
		var stateConst string
		var checkKind bool
		var closes int
		switch p.JsonState {
		case ir.JsonMissing:
			stateConst, checkKind, closes = "F5JsonPresentMissing", false, 1
		case ir.JsonNull:
			stateConst, checkKind, closes = "F5JsonPresentNull", false, 1
		default:
			stateConst = "F5JsonPresentValue"
			if p.Name != "value" && elemIsJV {
				checkKind, closes = true, 2
			} else {
				checkKind, closes = false, 1
			}
		}
		fmt.Fprintf(c.out, "if %s.State == %s {\n", valExpr, stateConst)
		if checkKind {
			fmt.Fprintf(c.out, "if %s.Val.Kind == F5JsonKind(%q) {\n", valExpr, string(p.JsonState))
		}
		if len(p.Sub) == 1 && rt != nil && rt.Kind == ir.TypeJsonPresence {
			subV := fmt.Sprintf("_jpv_%d", c.em.allocID())
			fmt.Fprintf(c.out, "%s := %s.Val\n_ = %s\n", subV, valExpr, subV)
			closes += c.emitPatternConds(scope, subV, rt.Elem, p.Sub[0])
		}
		return closes
	}
	return 0
}
