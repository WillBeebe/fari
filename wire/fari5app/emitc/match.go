package emitc

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (c *fnCompiler) emitMatch(scope *cScope, scrutExpr *ir.Expr, arms []ir.MatchArm, resT *ir.Type, indent string, sp ir.Span) (string, bool) {
	sv, exited := c.emitExpr(scope, scrutExpr, nil, indent)
	if exited {
		return "", true
	}
	st := c.inferType(scope, scrutExpr, nil)
	isUnit := c.em.isUnitType(resT)
	var outVar string
	if !isUnit {
		outVar = c.tmp(resT, indent)
	}
	endLabel := fmt.Sprintf("f5_mend_%d", c.em.allocID())
	usedEnd := false
	allExit := len(arms) > 0
	for _, arm := range arms {
		armScope := newCScope(scope)
		curIndent, closes := c.emitPattern(armScope, sv, st, arm.Pattern, indent)
		if arm.Guard != nil {
			gv, gExit := c.emitExpr(armScope, arm.Guard, ir.TBool(), curIndent)
			if gExit {
				for k := closes - 1; k >= 0; k-- {
					fmt.Fprintf(&c.body, "%s}\n", indent+strings.Repeat("    ", k))
				}
				continue
			}
			fmt.Fprintf(&c.body, "%sif (%s) {\n", curIndent, gv)
			curIndent += "    "
			closes++
		}
		bv, bExit := c.emitExpr(armScope, arm.Body, resT, curIndent)
		if !bExit {
			allExit = false
			if !isUnit {
				c.assignValue(outVar, resT, bv, c.inferType(armScope, arm.Body, resT), curIndent, arm.Span)
			}
			usedEnd = true
			fmt.Fprintf(&c.body, "%sgoto %s;\n", curIndent, endLabel)
		}
		for k := closes - 1; k >= 0; k-- {
			fmt.Fprintf(&c.body, "%s}\n", indent+strings.Repeat("    ", k))
		}
	}
	c.fail(c.em.statusConst("ERR_MATCH_FAILED"), indent)
	if usedEnd {
		fmt.Fprintf(&c.body, "%s%s: (void)0;\n", indent, endLabel)
		allExit = false
	}
	_ = sp
	if allExit {
		return "", true
	}
	if isUnit {
		return "0", false
	}
	return outVar, false
}

func (c *fnCompiler) emitPattern(scope *cScope, valExpr string, valT *ir.Type, p *ir.Pattern, indent string) (string, int) {
	if p == nil || p.Kind == ir.PatWildcard {
		return indent, 0
	}
	rt := c.em.resolveAlias(valT)
	switch p.Kind {
	case ir.PatVar:
		if p.Name != "" && p.Name != "_" {
			cv := fmt.Sprintf("v_%s_%d", sanitizeFrag(p.Name), c.em.allocID())
			fmt.Fprintf(&c.body, "%s{\n", indent)
			inner := indent + "    "
			fmt.Fprintf(&c.body, "%s%s %s = %s;\n%s(void)%s;\n", inner, c.em.cType(valT), cv, valExpr, inner, cv)
			scope.vars[p.Name] = &cBinding{cVar: cv, typ: valT}
			return inner, 1
		}
		return indent, 0
	case ir.PatConst:
		if p.Const == nil {
			c.em.reject(p.Span, "constant pattern missing literal")
			return indent, 0
		}
		cv := c.emitConst(p.Const, valT, indent)
		eq := c.emitEqExpr(valExpr, valT, cv, c.inferType(scope, p.Const, valT), indent)
		fmt.Fprintf(&c.body, "%sif (%s) {\n", indent, eq)
		return indent + "    ", 1
	case ir.PatRange:
		lv := c.emitConst(p.Low, valT, indent)
		hv := c.emitConst(p.High, valT, indent)
		ge := c.emitOrdExpr(ir.OpGe, valExpr, valT, lv, valT, indent)
		le := c.emitOrdExpr(ir.OpLe, valExpr, valT, hv, valT, indent)
		fmt.Fprintf(&c.body, "%sif (%s && %s) {\n", indent, ge, le)
		return indent + "    ", 1
	case ir.PatTuple:
		if rt == nil || rt.Kind != ir.TypeTuple || len(rt.Elems) != len(p.Sub) {
			c.em.reject(p.Span, "tuple pattern arity mismatch")
			return indent, 0
		}
		cur := indent
		closes := 0
		for i, sub := range p.Sub {
			next, cl := c.emitPattern(scope, fmt.Sprintf("%s.f%d", valExpr, i), rt.Elems[i], sub, cur)
			cur = next
			closes += cl
		}
		return cur, closes
	case ir.PatRecord:
		if rt == nil || rt.Kind != ir.TypeRecord {
			c.em.reject(p.Span, "record pattern on non-record type")
			return indent, 0
		}
		ti := c.em.registerType(rt, p.Span)
		ftMap := make(map[string]*ir.Type, len(rt.Fields))
		for _, f := range rt.Fields {
			ftMap[f.Name] = f.Type
		}
		cur := indent
		closes := 0
		for _, fp := range p.Fields {
			next, cl := c.emitPattern(scope, fmt.Sprintf("%s.%s", valExpr, ti.fieldNames[fp.Name]), ftMap[fp.Name], fp.Pattern, cur)
			cur = next
			closes += cl
		}
		return cur, closes
	case ir.PatChoice:
		if rt == nil || rt.Kind != ir.TypeChoice {
			if p.TypeName != "" {
				rt = c.em.resolveAlias(ir.TNamed(p.TypeName))
			}
		}
		if rt == nil || rt.Kind != ir.TypeChoice {
			c.em.reject(p.Span, "choice pattern on non-choice type")
			return indent, 0
		}
		ti := c.em.registerType(rt, p.Span)
		vi := ti.variants[p.Name]
		if vi == nil {
			c.em.reject(p.Span, "unknown variant %q in choice pattern", p.Name)
			return indent, 0
		}
		if ti.nullaryChoice {
			fmt.Fprintf(&c.body, "%sif (%s == %s) {\n", indent, valExpr, vi.cTag)
			return indent + "    ", 1
		}
		fmt.Fprintf(&c.body, "%sif (%s.tag == %s) {\n", indent, valExpr, vi.cTag)
		cur := indent + "    "
		closes := 1
		if len(p.Sub) > 0 {
			for i, sub := range p.Sub {
				if i >= len(vi.fields) {
					break
				}
				f := vi.fields[i]
				next, cl := c.emitPattern(scope, fmt.Sprintf("%s.data.%s.%s", valExpr, vi.cUnionField, vi.fieldNames[f.Name]), f.Type, sub, cur)
				cur = next
				closes += cl
			}
		} else {
			ftMap := make(map[string]*ir.Type, len(vi.fields))
			for _, f := range vi.fields {
				ftMap[f.Name] = f.Type
			}
			for _, fp := range p.Fields {
				next, cl := c.emitPattern(scope, fmt.Sprintf("%s.data.%s.%s", valExpr, vi.cUnionField, vi.fieldNames[fp.Name]), ftMap[fp.Name], fp.Pattern, cur)
				cur = next
				closes += cl
			}
		}
		return cur, closes
	case ir.PatSome:
		fmt.Fprintf(&c.body, "%sif (%s.is_some) {\n", indent, valExpr)
		cur := indent + "    "
		closes := 1
		if len(p.Sub) > 0 && rt != nil && rt.Kind == ir.TypeOption {
			next, cl := c.emitPattern(scope, valExpr+".value", rt.Elem, p.Sub[0], cur)
			cur = next
			closes += cl
		}
		return cur, closes
	case ir.PatNone:
		fmt.Fprintf(&c.body, "%sif (!%s.is_some) {\n", indent, valExpr)
		return indent + "    ", 1
	case ir.PatOk:
		fmt.Fprintf(&c.body, "%sif (%s.is_ok) {\n", indent, valExpr)
		cur := indent + "    "
		closes := 1
		if len(p.Sub) > 0 && rt != nil && rt.Kind == ir.TypeResult {
			next, cl := c.emitPattern(scope, valExpr+".data.ok", rt.Elem, p.Sub[0], cur)
			cur = next
			closes += cl
		}
		return cur, closes
	case ir.PatErr:
		fmt.Fprintf(&c.body, "%sif (!%s.is_ok) {\n", indent, valExpr)
		cur := indent + "    "
		closes := 1
		if len(p.Sub) > 0 && rt != nil && rt.Kind == ir.TypeResult {
			next, cl := c.emitPattern(scope, valExpr+".data.err", rt.Err, p.Sub[0], cur)
			cur = next
			closes += cl
		}
		return cur, closes
	default:
		c.em.reject(p.Span, "target c99 does not support pattern kind %q", p.Kind)
		return indent, 0
	}
}

func (c *fnCompiler) emitEqExpr(a string, at *ir.Type, b string, bt *ir.Type, indent string) string {
	art := c.em.resolveAlias(at)
	brt := c.em.resolveAlias(bt)
	if art != nil && art.Kind == ir.TypeFloat64 {
		c.em.needFloat = true
		npa, _ := c.em.floatPolicyOf(art)
		npb, _ := c.em.floatPolicyOf(brt)
		res := c.tmp(ir.TBool(), indent)
		if npa == 2 || npb == 2 {
			fmt.Fprintf(&c.body, "%sif (f5_f64_isnan(%s) || f5_f64_isnan(%s)) { %s = false; } else {\n", indent, a, b, res)
			cmp := fmt.Sprintf("c_%d", c.em.allocID())
			fmt.Fprintf(&c.body, "%s    int %s = 0;\n", indent, cmp)
			c.checkSt(fmt.Sprintf("f5_f64_cmp(%s, %s, %d, %d, &%s)", a, b, npa, npb, cmp), indent+"    ")
			fmt.Fprintf(&c.body, "%s    %s = (%s == 0);\n%s}\n", indent, res, cmp, indent)
			return res
		}
		cmp := fmt.Sprintf("c_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%sint %s = 0;\n", indent, cmp)
		c.checkSt(fmt.Sprintf("f5_f64_cmp(%s, %s, %d, %d, &%s)", a, b, npa, npb, cmp), indent)
		fmt.Fprintf(&c.body, "%s%s = (%s == 0);\n", indent, res, cmp)
		return res
	}
	if art != nil && c.em.isScalarC(art) {
		return fmt.Sprintf("(%s == %s)", a, b)
	}
	if art != nil && (art.Kind == ir.TypeUtf8 || art.Kind == ir.TypeBytes) {
		return fmt.Sprintf("f5_mem_eq(%s.data, %s.len, %s.data, %s.len)", a, a, b, b)
	}
	cf := c.em.ensureCompare(at)
	cmp := fmt.Sprintf("c_%d", c.em.allocID())
	fmt.Fprintf(&c.body, "%sint %s = 0;\n", indent, cmp)
	c.checkSt(fmt.Sprintf("%s(%s, %s, &%s)", cf, a, b, cmp), indent)
	return fmt.Sprintf("(%s == 0)", cmp)
}

func (c *fnCompiler) emitOrdExpr(op ir.BinOp, a string, at *ir.Type, b string, bt *ir.Type, indent string) string {
	sym := "<"
	switch op {
	case ir.OpLe:
		sym = "<="
	case ir.OpGt:
		sym = ">"
	case ir.OpGe:
		sym = ">="
	}
	art := c.em.resolveAlias(at)
	brt := c.em.resolveAlias(bt)
	if art != nil && art.Kind == ir.TypeFloat64 {
		c.em.needFloat = true
		npa, _ := c.em.floatPolicyOf(art)
		npb, _ := c.em.floatPolicyOf(brt)
		res := c.tmp(ir.TBool(), indent)
		if npa == 2 || npb == 2 {
			fmt.Fprintf(&c.body, "%sif (f5_f64_isnan(%s) || f5_f64_isnan(%s)) { %s = false; } else {\n", indent, a, b, res)
			cmp := fmt.Sprintf("c_%d", c.em.allocID())
			fmt.Fprintf(&c.body, "%s    int %s = 0;\n", indent, cmp)
			c.checkSt(fmt.Sprintf("f5_f64_cmp(%s, %s, %d, %d, &%s)", a, b, npa, npb, cmp), indent+"    ")
			fmt.Fprintf(&c.body, "%s    %s = (%s %s 0);\n%s}\n", indent, res, cmp, sym, indent)
			return res
		}
		cmp := fmt.Sprintf("c_%d", c.em.allocID())
		fmt.Fprintf(&c.body, "%sint %s = 0;\n", indent, cmp)
		c.checkSt(fmt.Sprintf("f5_f64_cmp(%s, %s, %d, %d, &%s)", a, b, npa, npb, cmp), indent)
		fmt.Fprintf(&c.body, "%s%s = (%s %s 0);\n", indent, res, cmp, sym)
		return res
	}
	if art != nil && c.em.isScalarC(art) && art.Kind != ir.TypeBool {
		return fmt.Sprintf("(%s %s %s)", a, sym, b)
	}
	cf := c.em.ensureCompare(at)
	cmp := fmt.Sprintf("c_%d", c.em.allocID())
	fmt.Fprintf(&c.body, "%sint %s = 0;\n", indent, cmp)
	c.checkSt(fmt.Sprintf("%s(%s, %s, &%s)", cf, a, b, cmp), indent)
	return fmt.Sprintf("(%s %s 0)", cmp, sym)
}
