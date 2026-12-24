package emitgo

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/emitgo/internal/emitgow5"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

type lexBinding struct {
	irName  string
	goVar   string
	typ     *ir.Type
	mutable bool
}

type loopFrame struct {
	kind      string // "fold", "repeat", "stmt_repeat"
	irLabel   string
	goLabel   string
	labelUsed bool
	accVar    string
	accType   *ir.Type
	resVar    string
	brokenVar string
	retType   *ir.Type
	inits     []lexBinding
}

type lexScope struct {
	parent *lexScope
	vars   map[string]*lexBinding
	loop   *loopFrame
}

func newLexScope(parent *lexScope) *lexScope {
	var lp *loopFrame
	if parent != nil {
		lp = parent.loop
	}
	return &lexScope{
		parent: parent,
		vars:   make(map[string]*lexBinding),
		loop:   lp,
	}
}

func (s *lexScope) declare(em *emitter, irName string, typ *ir.Type, mutable bool) *lexBinding {
	goVar := fmt.Sprintf("v_%s_%d", toSafeFrag(irName), em.allocID())
	b := &lexBinding{
		irName:  irName,
		goVar:   goVar,
		typ:     typ,
		mutable: mutable,
	}
	s.vars[irName] = b
	return b
}

func (s *lexScope) lookup(irName string) *lexBinding {
	for cur := s; cur != nil; cur = cur.parent {
		if b, ok := cur.vars[irName]; ok {
			return b
		}
	}
	return nil
}

func (s *lexScope) lookupLoop(label string) *loopFrame {
	for cur := s; cur != nil; cur = cur.parent {
		if cur.loop != nil && (label == "" || cur.loop.irLabel == label) {
			return cur.loop
		}
	}
	return nil
}

type exprCompiler struct {
	em            *emitter
	fn            *ir.FuncDecl
	retType       *ir.Type
	hasRT         bool
	compVar       string
	compFailedVar string
	out           *strings.Builder
}

func (c *exprCompiler) newTemp(typ *ir.Type, prefix string) string {
	id := c.em.allocID()
	name := fmt.Sprintf("_%s_%d", prefix, id)
	fmt.Fprintf(c.out, "var %s %s\n_ = %s\n", name, c.em.goType(typ), name)
	return name
}

func (c *exprCompiler) emitCheckResultCompensate(valVar string, typ *ir.Type) {
	if c.compFailedVar == "" || typ == nil {
		return
	}
	rt := c.em.resolveAlias(typ)
	if rt != nil && rt.Kind == ir.TypeResult {
		fmt.Fprintf(c.out, "if !%s.Ok { %s = true }\n", valVar, c.compFailedVar)
	}
}

// emitExpr evaluates e, emitting prerequisite statements into c.out and returning a Go expression.
// Must NOT be used if e always diverges (`ExprReturn`, `ExprBreak`, etc.) unless caller ignores unreachable value.
func (c *exprCompiler) emitExpr(scope *lexScope, e *ir.Expr) (string, bool) {
	if e == nil {
		c.em.useHelper("unit")
		return "F5Unit{}", false
	}
	et := c.exprType(scope, e)
	switch e.Kind {
	case ir.ExprConst:
		return c.emitConst(e, et), false
	case ir.ExprVar, ir.ExprMove:
		b := scope.lookup(e.Name)
		if b == nil {
			return c.em.zeroExpr(et), false
		}
		return b.goVar, false
	case ir.ExprCopy:
		b := scope.lookup(e.Name)
		if b == nil {
			return c.em.zeroExpr(et), false
		}
		rt := c.em.resolveAlias(b.typ)
		if rt != nil && (rt.Kind == ir.TypeBytes || rt.Kind == ir.TypeSeq) {
			f5slices := c.em.useImport("f5slices", "slices")
			return fmt.Sprintf("%s.Clone(%s)", f5slices, b.goVar), false
		}
		return b.goVar, false
	case ir.ExprDrop:
		c.em.useHelper("unit")
		return "F5Unit{}", false
	case ir.ExprOptionNone:
		return fmt.Sprintf("F5Option[%s]{Some: false}", c.em.goType(c.em.resolveAlias(et).Elem)), false
	}

	tmp := c.newTemp(et, "tmp")
	term := c.emitExprTo(scope, tmp, e, et)
	return tmp, term
}

func (c *exprCompiler) emitExprTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	if e == nil {
		if target != "" {
			c.em.useHelper("unit")
			fmt.Fprintf(c.out, "%s = F5Unit{}\n", target)
		}
		return false
	}
	if targetType == nil {
		targetType = c.exprType(scope, e)
	}
	assign := func(rhs string) {
		if target != "" {
			fmt.Fprintf(c.out, "%s = %s\n", target, rhs)
		} else {
			fmt.Fprintf(c.out, "_ = %s\n", rhs)
		}
	}

	switch e.Kind {
	case ir.ExprConst, ir.ExprVar, ir.ExprMove, ir.ExprCopy, ir.ExprDrop, ir.ExprOptionNone:
		val, term := c.emitExpr(scope, e)
		if !term {
			assign(val)
		}
		return term

	case ir.ExprLet:
		bindT := c.exprType(scope, e.Value)
		if len(e.TypeArgs) > 0 && e.TypeArgs[0] != nil {
			bindT = e.TypeArgs[0]
		} else if e.Body == nil && e.Type != nil && c.em.resolveAlias(e.Type).Kind != ir.TypeUnit {
			bindT = e.Type
		}
		val, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		if e.Body == nil {
			b := scope.declare(c.em, e.Name, bindT, e.Mutable)
			fmt.Fprintf(c.out, "var %s %s = %s\n_ = %s\n", b.goVar, c.em.goType(bindT), val, b.goVar)
			c.em.useHelper("unit")
			assign("F5Unit{}")
			return false
		}
		c.out.WriteString("{\n")
		sub := newLexScope(scope)
		b := sub.declare(c.em, e.Name, bindT, e.Mutable)
		fmt.Fprintf(c.out, "var %s %s = %s\n_ = %s\n", b.goVar, c.em.goType(bindT), val, b.goVar)
		bodyTerm := c.emitExprTo(sub, target, e.Body, targetType)
		c.out.WriteString("}\n")
		return bodyTerm

	case ir.ExprBlock:
		c.out.WriteString("{\n")
		sub := newLexScope(scope)
		var lastVal string
		term := false
		for i, st := range e.Stmts {
			isDiscarded := i < len(e.Stmts)-1 || e.Body != nil || e.Value != nil || target == ""
			var stTerm bool
			if isDiscarded && st.Kind == ir.StmtLet && st.Value != nil && st.Value.Kind == ir.ExprPerform &&
				!c.isTicketType(c.exprType(sub, st.Value)) && !irStmtsOrExprsUseVar(st.Name, e.Stmts[i+1:], e.Body, e.Value) {
				stTerm = c.emitUnusedPerformLet(sub, st)
			} else {
				lastVal, stTerm = c.emitStmtWithDiscard(sub, st, isDiscarded)
			}
			if stTerm {
				term = true
				break
			}
		}
		if !term {
			tail := e.Body
			if tail == nil {
				tail = e.Value
			}
			if tail != nil {
				term = c.emitExprTo(sub, target, tail, targetType)
			} else if lastVal != "" && target != "" && c.em.resolveAlias(targetType).Kind != ir.TypeUnit {
				assign(lastVal)
			} else if target != "" {
				c.em.useHelper("unit")
				assign("F5Unit{}")
			}
		}
		c.out.WriteString("}\n")
		return term

	case ir.ExprIf:
		condVal, condTerm := c.emitExpr(scope, e.Cond)
		if condTerm {
			return true
		}
		fmt.Fprintf(c.out, "if %s {\n", condVal)
		thenScope := newLexScope(scope)
		thenTerm := c.emitExprTo(thenScope, target, e.Then, targetType)
		c.out.WriteString("} else {\n")
		elseScope := newLexScope(scope)
		elseTerm := false
		if e.Else != nil {
			elseTerm = c.emitExprTo(elseScope, target, e.Else, targetType)
		} else {
			c.em.useHelper("unit")
			assign("F5Unit{}")
		}
		c.out.WriteString("}\n")
		return thenTerm && elseTerm

	case ir.ExprMatch:
		scrut := e.Target
		if scrut == nil {
			scrut = e.Value
		}
		return c.emitMatchExprTo(scope, target, scrut, e.Arms, targetType, true)

	case ir.ExprReturn:
		retGoT := c.em.goType(c.retType)
		if e.Value == nil {
			c.em.useHelper("unit")
			fmt.Fprintf(c.out, "return %s\n", c.em.zeroExpr(c.retType))
			return true
		}
		val, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		rv := fmt.Sprintf("_retV_%d", c.em.allocID())
		fmt.Fprintf(c.out, "var %s %s = %s\n", rv, retGoT, val)
		c.emitCheckResultCompensate(rv, c.retType)
		fmt.Fprintf(c.out, "return %s\n", rv)
		return true

	case ir.ExprTuple:
		if len(e.Args) == 0 {
			c.em.useHelper("unit")
			assign("F5Unit{}")
			return false
		}
		if len(e.Args) == 1 {
			return c.emitExprTo(scope, target, e.Args[0], targetType)
		}
		vals := make([]string, len(e.Args))
		for i, a := range e.Args {
			v, term := c.emitExpr(scope, a)
			if term {
				return true
			}
			vals[i] = v
		}
		rt := c.em.resolveAlias(targetType)
		c.em.tupleArities[len(vals)] = true
		fieldInits := make([]string, len(vals))
		for i, v := range vals {
			fieldInits[i] = fmt.Sprintf("F%d: %s", i, v)
		}
		assign(fmt.Sprintf("%s{%s}", c.em.goType(rt), strings.Join(fieldInits, ", ")))
		return false

	case ir.ExprTupleIndex:
		tv, term := c.emitExpr(scope, e.Target)
		if term {
			return true
		}
		rt := c.em.resolveAlias(c.exprType(scope, e.Target))
		if rt != nil && rt.Kind == ir.TypeTuple && len(rt.Elems) == 1 {
			assign(tv)
		} else {
			assign(fmt.Sprintf("%s.F%d", tv, e.Index))
		}
		return false

	case ir.ExprRecord:
		rt := c.em.resolveAlias(targetType)
		if rt == nil || rt.Kind != ir.TypeRecord {
			rt = c.em.resolveAlias(ir.TNamed(e.TypeName))
		}
		goRec := c.em.goType(rt)
		fMap := c.em.recordFieldMap(rt)
		var inits []string
		for _, f := range e.Fields {
			fv, term := c.emitExpr(scope, f.Value)
			if term {
				return true
			}
			inits = append(inits, fmt.Sprintf("%s: %s", fMap[f.Name], fv))
		}
		assign(fmt.Sprintf("%s{%s}", goRec, strings.Join(inits, ", ")))
		return false

	case ir.ExprRecordUpdate:
		tv, term := c.emitExpr(scope, e.Target)
		if term {
			return true
		}
		rt := c.em.resolveAlias(c.exprType(scope, e.Target))
		fMap := c.em.recordFieldMap(rt)
		up := fmt.Sprintf("_rec_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s := %s\n", up, tv)
		for _, f := range e.Fields {
			fv, fTerm := c.emitExpr(scope, f.Value)
			if fTerm {
				return true
			}
			fmt.Fprintf(c.out, "%s.%s = %s\n", up, fMap[f.Name], fv)
		}
		assign(up)
		return false

	case ir.ExprField:
		tv, term := c.emitExpr(scope, e.Target)
		if term {
			return true
		}
		rt := c.em.resolveAlias(c.exprType(scope, e.Target))
		fMap := c.em.recordFieldMap(rt)
		assign(fmt.Sprintf("%s.%s", tv, fMap[e.Field]))
		return false

	case ir.ExprChoice:
		rt := c.em.resolveAlias(targetType)
		if rt == nil || rt.Kind != ir.TypeChoice {
			rt = c.em.resolveAlias(ir.TNamed(e.TypeName))
		}
		goCh := c.em.goType(rt)
		meta := c.em.choiceMetaMap(rt)[e.Variant]
		if meta.PayloadStruct == "" {
			assign(fmt.Sprintf("%s{Tag: %q}", goCh, e.Variant))
			return false
		}
		var fieldInits []string
		if len(e.Fields) > 0 {
			for _, f := range e.Fields {
				fv, term := c.emitExpr(scope, f.Value)
				if term {
					return true
				}
				fieldInits = append(fieldInits, fmt.Sprintf("%s: %s", meta.FieldGo[f.Name], fv))
			}
		} else {
			for i, a := range e.Args {
				fv, term := c.emitExpr(scope, a)
				if term {
					return true
				}
				fn := meta.FieldGo[meta.Fields[i].Name]
				fieldInits = append(fieldInits, fmt.Sprintf("%s: %s", fn, fv))
			}
		}
		assign(fmt.Sprintf("%s{Tag: %q, %s: &%s{%s}}", goCh, e.Variant, meta.GoField, meta.PayloadStruct, strings.Join(fieldInits, ", ")))
		return false

	case ir.ExprOptionSome:
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		rt := c.em.resolveAlias(targetType)
		c.em.useHelper("option")
		assign(fmt.Sprintf("F5Option[%s]{Some: true, Val: %s}", c.em.goType(rt.Elem), v))
		return false

	case ir.ExprOptionIsSome:
		tv, term := c.emitExpr(scope, e.Target)
		if term {
			return true
		}
		assign(fmt.Sprintf("%s.Some", tv))
		return false

	case ir.ExprOptionUnwrapOr:
		tv, term := c.emitExpr(scope, e.Target)
		if term {
			return true
		}
		fmt.Fprintf(c.out, "if %s.Some {\n", tv)
		assign(fmt.Sprintf("%s.Val", tv))
		c.out.WriteString("} else {\n")
		fv, fTerm := c.emitExpr(scope, e.Value)
		if !fTerm {
			assign(fv)
		}
		c.out.WriteString("}\n")
		return false

	case ir.ExprResultOk:
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		rt := c.em.resolveAlias(targetType)
		c.em.useHelper("result")
		assign(fmt.Sprintf("F5Result[%s, %s]{Ok: true, Val: %s}", c.em.goType(rt.Elem), c.em.goType(rt.Err), v))
		return false

	case ir.ExprResultErr:
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		rt := c.em.resolveAlias(targetType)
		c.em.useHelper("result")
		assign(fmt.Sprintf("F5Result[%s, %s]{Ok: false, Err: %s}", c.em.goType(rt.Elem), c.em.goType(rt.Err), v))
		return false

	case ir.ExprPropagate:
		rv, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		retRT := c.em.resolveAlias(c.retType)
		fmt.Fprintf(c.out, "if !%s.Ok {\n", rv)
		if c.compFailedVar != "" {
			fmt.Fprintf(c.out, "%s = true\n", c.compFailedVar)
		}
		fmt.Fprintf(c.out, "return F5Result[%s, %s]{Ok: false, Err: %s.Err}\n", c.em.goType(retRT.Elem), c.em.goType(retRT.Err), rv)
		c.out.WriteString("}\n")
		assign(fmt.Sprintf("%s.Val", rv))
		return false

	case ir.ExprUnary:
		return c.emitUnaryTo(scope, target, e, targetType)
	case ir.ExprBinary:
		return c.emitBinaryTo(scope, target, e, targetType)
	case ir.ExprCast:
		return c.emitCastTo(scope, target, e, targetType)
	case ir.ExprFold:
		return c.emitFoldTo(scope, target, e, targetType)
	case ir.ExprFoldContinue:
		lf := scope.lookupLoop("")
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		fmt.Fprintf(c.out, "%s = %s\n", lf.accVar, v)
		lf.labelUsed = true
		fmt.Fprintf(c.out, "continue %s\n", lf.goLabel)
		return true
	case ir.ExprFoldBreak:
		lf := scope.lookupLoop("")
		v, term := c.emitExpr(scope, e.Value)
		if term {
			return true
		}
		fmt.Fprintf(c.out, "%s = %s\n", lf.accVar, v)
		lf.labelUsed = true
		fmt.Fprintf(c.out, "break %s\n", lf.goLabel)
		return true
	case ir.ExprRepeat:
		return c.emitRepeatTo(scope, target, e, targetType)
	case ir.ExprBreak:
		lf := scope.lookupLoop(e.Label)
		if e.Value != nil {
			v, term := c.emitExpr(scope, e.Value)
			if term {
				return true
			}
			if lf.resVar != "" {
				fmt.Fprintf(c.out, "%s = %s\n", lf.resVar, v)
			}
		}
		if lf.brokenVar != "" {
			fmt.Fprintf(c.out, "%s = true\n", lf.brokenVar)
		}
		lf.labelUsed = true
		fmt.Fprintf(c.out, "break %s\n", lf.goLabel)
		return true
	case ir.ExprContinue:
		lf := scope.lookupLoop(e.Label)
		if len(e.Args) > 0 {
			nArgs := len(e.Args)
			if len(lf.inits) < nArgs {
				nArgs = len(lf.inits)
			}
			nexts := make([]string, len(e.Args))
			for i, a := range e.Args {
				v, term := c.emitExpr(scope, a)
				if term {
					return true
				}
				nexts[i] = v
			}
			// Guard against bare-var / copy / alias read-after-write when an earlier init target
			// is read by a later arg in sequential Go reassignment.
			for k := 1; k < nArgs; k++ {
				aliased := e.Args[k] != nil && (e.Args[k].Kind == ir.ExprVar || e.Args[k].Kind == ir.ExprMove || e.Args[k].Kind == ir.ExprCopy)
				if !aliased {
					for m := 0; m < k; m++ {
						if containsGoIdent(nexts[k], lf.inits[m].goVar) {
							aliased = true
							break
						}
					}
				}
				if aliased {
					tmp := fmt.Sprintf("_cArg_%d", c.em.allocID())
					argT := lf.inits[k].typ
					if argT == nil {
						argT = c.exprType(scope, e.Args[k])
					}
					fmt.Fprintf(c.out, "var %s %s = %s\n", tmp, c.em.goType(argT), nexts[k])
					nexts[k] = tmp
				}
			}
			for i := 0; i < nArgs; i++ {
				if lf.inits[i].goVar == nexts[i] {
					continue
				}
				fmt.Fprintf(c.out, "%s = %s\n", lf.inits[i].goVar, nexts[i])
			}
		}
		lf.labelUsed = true
		fmt.Fprintf(c.out, "continue %s\n", lf.goLabel)
		return true
	case ir.ExprSeqLit:
		rt := c.em.resolveAlias(targetType)
		elemGo := c.em.goType(rt.Elem)
		vals := make([]string, len(e.Args))
		for i, a := range e.Args {
			v, term := c.emitExpr(scope, a)
			if term {
				return true
			}
			vals[i] = v
		}
		if len(vals) == 0 {
			assign(fmt.Sprintf("make([]%s, 0)", elemGo))
		} else {
			assign(fmt.Sprintf("[]%s{%s}", elemGo, strings.Join(vals, ", ")))
		}
		return false
	case ir.ExprCall:
		return c.emitCallTo(scope, target, e)
	case ir.ExprCollectionOp:
		return c.emitCollOpTo(scope, target, e, targetType)
	case ir.ExprStringOp:
		return c.emitStringOpTo(scope, target, e, targetType)
	case ir.ExprBytesOp:
		return c.emitBytesOpTo(scope, target, e, targetType)
	case ir.ExprRegexOp:
		return c.emitRegexOpTo(scope, target, e, targetType)
	case ir.ExprJsonLit:
		return c.emitJsonLitTo(scope, target, e, targetType)
	case ir.ExprJsonOp:
		return c.emitJsonOpTo(scope, target, e, targetType)
	case ir.ExprTimeOp:
		return c.emitTimeOpTo(scope, target, e, targetType)
	case ir.ExprMillion8Op:
		return c.emitMillion8OpTo(scope, target, e, targetType)
	case ir.ExprMakeClosure:
		return c.emitMakeClosureTo(scope, target, e, targetType)
	case ir.ExprCallClosure:
		return c.emitCallClosureTo(scope, target, e)
	case ir.ExprPerform, ir.ExprCheckpoint, ir.ExprRestore, ir.ExprReconcile:
		return c.emitP2ExprTo(scope, target, e, targetType)
	case ir.ExprSpawn, ir.ExprSend, ir.ExprAsk, ir.ExprSelect, ir.ExprRace, ir.ExprJoin,
		ir.ExprQuorum, ir.ExprDeadline, ir.ExprRetry, ir.ExprCompensate, ir.ExprCancel:
		return c.emitP3ExprTo(scope, target, e, targetType)
	default:
		assign(c.em.zeroExpr(targetType))
		return false
	}
}

func (c *exprCompiler) emitStmt(scope *lexScope, st *ir.Stmt) (string, bool) {
	return c.emitStmtWithDiscard(scope, st, false)
}

func (c *exprCompiler) emitStmtWithDiscard(scope *lexScope, st *ir.Stmt, discard bool) (string, bool) {
	if st == nil {
		return "", false
	}
	switch st.Kind {
	case ir.StmtLet:
		t := st.Type
		if t == nil {
			t = c.exprType(scope, st.Value)
		}
		v, term := c.emitExpr(scope, st.Value)
		if term {
			return "", true
		}
		b := scope.declare(c.em, st.Name, t, st.Mutable)
		fmt.Fprintf(c.out, "var %s %s = %s\n_ = %s\n", b.goVar, c.em.goType(t), v, b.goVar)
		return "", false

	case ir.StmtAssign:
		b := scope.lookup(st.Name)
		v, term := c.emitExpr(scope, st.Value)
		if term {
			return "", true
		}
		if b != nil {
			fmt.Fprintf(c.out, "%s = %s\n", b.goVar, v)
		}
		return "", false

	case ir.StmtExpr:
		if discard && c.isDiscardablePerformExpr(scope, st.Expr) {
			term := c.emitDiscardedPerformExpr(scope, st.Expr)
			return "", term
		}
		et := c.exprType(scope, st.Expr)
		v, term := c.emitExpr(scope, st.Expr)
		if !term {
			fmt.Fprintf(c.out, "_ = %s\n", v)
		}
		_ = et
		return v, term

	case ir.StmtReturn:
		retGoT := c.em.goType(c.retType)
		if st.Value == nil {
			fmt.Fprintf(c.out, "return %s\n", c.em.zeroExpr(c.retType))
			return "", true
		}
		v, term := c.emitExpr(scope, st.Value)
		if term {
			return "", true
		}
		rv := fmt.Sprintf("_retV_%d", c.em.allocID())
		fmt.Fprintf(c.out, "var %s %s = %s\n", rv, retGoT, v)
		c.emitCheckResultCompensate(rv, c.retType)
		fmt.Fprintf(c.out, "return %s\n", rv)
		return "", true

	case ir.StmtIf:
		cv, term := c.emitExpr(scope, st.Cond)
		if term {
			return "", true
		}
		fmt.Fprintf(c.out, "if %s {\n", cv)
		tScope := newLexScope(scope)
		tTerm := false
		for i, s := range st.Then {
			if s.Kind == ir.StmtLet && s.Value != nil && s.Value.Kind == ir.ExprPerform &&
				!c.isTicketType(c.exprType(tScope, s.Value)) && !irStmtsOrExprsUseVar(s.Name, st.Then[i+1:]) {
				tTerm = c.emitUnusedPerformLet(tScope, s)
			} else {
				_, tTerm = c.emitStmtWithDiscard(tScope, s, true)
			}
			if tTerm {
				break
			}
		}
		eTerm := false
		if len(st.Else) > 0 {
			c.out.WriteString("} else {\n")
			eScope := newLexScope(scope)
			for i, s := range st.Else {
				if s.Kind == ir.StmtLet && s.Value != nil && s.Value.Kind == ir.ExprPerform &&
					!c.isTicketType(c.exprType(eScope, s.Value)) && !irStmtsOrExprsUseVar(s.Name, st.Else[i+1:]) {
					eTerm = c.emitUnusedPerformLet(eScope, s)
				} else {
					_, eTerm = c.emitStmtWithDiscard(eScope, s, true)
				}
				if eTerm {
					break
				}
			}
		}
		c.out.WriteString("}\n")
		return "", tTerm && len(st.Else) > 0 && eTerm

	case ir.StmtMatch:
		scrut := st.Expr
		if scrut == nil {
			scrut = st.Value
		}
		c.emitMatchExprTo(scope, "", scrut, st.Arms, ir.TUnit(), false)
		return "", false

	case ir.StmtRepeat:
		goLabel := fmt.Sprintf("f5Loop_%d", c.em.allocID())
		lf := &loopFrame{kind: "stmt_repeat", irLabel: st.Label, goLabel: goLabel}
		lScope := newLexScope(scope)
		lScope.loop = lf
		iterVar := fmt.Sprintf("_iter_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s:\nfor %s := uint64(0); %s < uint64(%d); %s++ {\n", goLabel, iterVar, iterVar, st.MaxIters, iterVar)
		for i, s := range st.Body {
			var stTerm bool
			if s.Kind == ir.StmtLet && s.Value != nil && s.Value.Kind == ir.ExprPerform &&
				!c.isTicketType(c.exprType(lScope, s.Value)) && !irStmtsOrExprsUseVar(s.Name, st.Body[i+1:]) {
				stTerm = c.emitUnusedPerformLet(lScope, s)
			} else {
				_, stTerm = c.emitStmtWithDiscard(lScope, s, true)
			}
			if stTerm {
				break
			}
		}
		c.out.WriteString("}\n")
		return "", false

	case ir.StmtBreak:
		lf := scope.lookupLoop(st.Label)
		fmt.Fprintf(c.out, "break %s\n", lf.goLabel)
		return "", true

	case ir.StmtContinue:
		lf := scope.lookupLoop(st.Label)
		fmt.Fprintf(c.out, "continue %s\n", lf.goLabel)
		return "", true

	case ir.StmtDeferCompensate:
		c.emitPushCompensator(scope, st.Compensator, st.Value)
		return "", false
	}
	return "", false
}

func (c *exprCompiler) emitConst(e *ir.Expr, t *ir.Type) string {
	rt := c.em.resolveAlias(t)
	goT := c.em.goType(t)
	switch e.ConstKind {
	case ir.ConstUnit:
		c.em.useHelper("unit")
		return "F5Unit{}"
	case ir.ConstBool:
		if e.BoolVal {
			return "true"
		}
		return "false"
	case ir.ConstInt:
		return fmt.Sprintf("%s(%d)", goT, e.IntVal)
	case ir.ConstUInt:
		return fmt.Sprintf("%s(%d)", goT, e.UintVal)
	case ir.ConstFixed:
		c.em.useHelper("fixed")
		return fmt.Sprintf("F5Fixed(%d)", e.IntVal)
	case ir.ConstFloat64:
		f5math := c.em.useImport("f5math", "math")
		if math.IsNaN(e.FloatVal) {
			if rt != nil && rt.Float != nil && rt.Float.NaN == ir.NaNCanonical {
				return fmt.Sprintf("%s.Float64frombits(0x7ff8000000000000)", f5math)
			}
			return fmt.Sprintf("%s.NaN()", f5math)
		}
		if math.IsInf(e.FloatVal, 1) {
			return fmt.Sprintf("%s.Inf(1)", f5math)
		}
		if math.IsInf(e.FloatVal, -1) {
			return fmt.Sprintf("%s.Inf(-1)", f5math)
		}
		return fmt.Sprintf("float64(%s)", strconv.FormatFloat(e.FloatVal, 'g', -1, 64))
	case ir.ConstTimestamp:
		c.em.useHelper("time")
		return fmt.Sprintf("F5Timestamp(%d)", e.IntVal)
	case ir.ConstDuration:
		c.em.useHelper("time")
		return fmt.Sprintf("F5Duration(%d)", e.IntVal)
	case ir.ConstString:
		return strconv.Quote(e.StrVal)
	case ir.ConstBytes:
		if len(e.BytesVal) == 0 {
			return "[]byte{}"
		}
		parts := make([]string, len(e.BytesVal))
		for i, by := range e.BytesVal {
			parts[i] = fmt.Sprintf("0x%02x", by)
		}
		return fmt.Sprintf("[]byte{%s}", strings.Join(parts, ", "))
	case ir.ConstMillion8:
		c.em.useHelper("million8")
		if len(e.Million8IDs) != 8 {
			return "F5Million8{}"
		}
		return fmt.Sprintf("F5Million8{%d, %d, %d, %d, %d, %d, %d, %d}",
			e.Million8IDs[0], e.Million8IDs[1], e.Million8IDs[2], e.Million8IDs[3],
			e.Million8IDs[4], e.Million8IDs[5], e.Million8IDs[6], e.Million8IDs[7])
	default:
		return c.em.zeroExpr(t)
	}
}

func (c *exprCompiler) emitUnaryTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	arg := e.Value
	if arg == nil && len(e.Args) > 0 {
		arg = e.Args[0]
	}
	av, term := c.emitExpr(scope, arg)
	if term {
		return true
	}
	rt := c.em.resolveAlias(c.exprType(scope, arg))
	switch e.UnaryOp {
	case ir.OpNot:
		fmt.Fprintf(c.out, "%s = !%s\n", target, av)
	case ir.OpBitNot:
		fmt.Fprintf(c.out, "%s = ^%s\n", target, av)
	case ir.OpFloatIsNaN:
		f5math := c.em.useImport("f5math", "math")
		fmt.Fprintf(c.out, "%s = %s.IsNaN(%s)\n", target, f5math, av)
	case ir.OpFloatIsInf:
		f5math := c.em.useImport("f5math", "math")
		fmt.Fprintf(c.out, "%s = %s.IsInf(%s, 0)\n", target, f5math, av)
	case ir.OpNeg:
		switch {
		case rt.Kind == ir.TypeFloat64:
			fmt.Fprintf(c.out, "%s = %s(-%s)\n", target, c.emitCheckFloat64Call(rt), av)
		case rt.Kind == ir.TypeFixed:
			c.em.useHelper("math")
			fmt.Fprintf(c.out, "%s = F5Fixed(f5SignedNeg(int64(%s), %q))\n", target, av, string(ir.OverflowChecked))
		case rt.Kind == ir.TypeDuration:
			c.em.useHelper("math")
			fmt.Fprintf(c.out, "%s = F5Duration(f5SignedNeg(int64(%s), %q))\n", target, av, string(ir.OverflowChecked))
		default:
			c.em.useHelper("math")
			fmt.Fprintf(c.out, "%s = f5SignedNeg(%s, %q)\n", target, av, string(ir.OverflowChecked))
		}
	case ir.OpAbs:
		switch {
		case rt.Kind == ir.TypeFloat64:
			f5math := c.em.useImport("f5math", "math")
			fmt.Fprintf(c.out, "%s = %s(%s.Abs(%s))\n", target, c.emitCheckFloat64Call(rt), f5math, av)
		case rt.Kind == ir.TypeFixed:
			c.em.useHelper("math")
			fmt.Fprintf(c.out, "%s = F5Fixed(f5SignedAbs(int64(%s), %q))\n", target, av, string(ir.OverflowChecked))
		case rt.Kind == ir.TypeDuration:
			c.em.useHelper("math")
			fmt.Fprintf(c.out, "%s = F5Duration(f5SignedAbs(int64(%s), %q))\n", target, av, string(ir.OverflowChecked))
		default:
			c.em.useHelper("math")
			fmt.Fprintf(c.out, "%s = f5SignedAbs(%s, %q)\n", target, av, string(ir.OverflowChecked))
		}
	}
	return false
}

func (c *exprCompiler) emitCheckFloat64Call(t *ir.Type) string {
	c.em.useHelper("math")
	nanP := string(c.em.prog.Profile.Float64.NaN)
	infP := string(c.em.prog.Profile.Float64.Inf)
	if t != nil && t.Float != nil {
		nanP = string(t.Float.NaN)
		infP = string(t.Float.Inf)
	}
	if nanP == "" {
		nanP = string(ir.NaNReject)
	}
	if infP == "" {
		infP = string(ir.InfReject)
	}
	return fmt.Sprintf("func(v float64) float64 { return f5CheckFloat64(v, %q, %q) }", nanP, infP)
}

func (c *exprCompiler) emitBinaryTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	if e.BinOp == ir.OpAnd {
		lv, term := c.emitExpr(scope, e.Left)
		if term {
			return true
		}
		fmt.Fprintf(c.out, "if %s {\n", lv)
		rTerm := c.emitExprTo(scope, target, e.Right, targetType)
		c.out.WriteString("} else {\n")
		fmt.Fprintf(c.out, "%s = false\n}\n", target)
		_ = rTerm
		return false
	}
	if e.BinOp == ir.OpOr {
		lv, term := c.emitExpr(scope, e.Left)
		if term {
			return true
		}
		fmt.Fprintf(c.out, "if %s {\n", lv)
		fmt.Fprintf(c.out, "%s = true\n} else {\n", target)
		_ = c.emitExprTo(scope, target, e.Right, targetType)
		c.out.WriteString("}\n")
		return false
	}

	lv, lTerm := c.emitExpr(scope, e.Left)
	if lTerm {
		return true
	}
	rv, rTerm := c.emitExpr(scope, e.Right)
	if rTerm {
		return true
	}

	lt := c.exprType(scope, e.Left)
	rlt := c.em.resolveAlias(lt)
	pol := e.Overflow
	if pol == "" {
		pol = ir.OverflowChecked
	}

	switch e.BinOp {
	case ir.OpEq:
		fmt.Fprintf(c.out, "%s = %s(%s, %s)\n", target, c.em.ensureEqFunc(lt), lv, rv)
	case ir.OpNe:
		fmt.Fprintf(c.out, "%s = !%s(%s, %s)\n", target, c.em.ensureEqFunc(lt), lv, rv)
	case ir.OpLt:
		fmt.Fprintf(c.out, "%s = %s(%s, %s) < 0\n", target, c.em.ensureCmpFunc(lt), lv, rv)
	case ir.OpLe:
		fmt.Fprintf(c.out, "%s = %s(%s, %s) <= 0\n", target, c.em.ensureCmpFunc(lt), lv, rv)
	case ir.OpGt:
		fmt.Fprintf(c.out, "%s = %s(%s, %s) > 0\n", target, c.em.ensureCmpFunc(lt), lv, rv)
	case ir.OpGe:
		fmt.Fprintf(c.out, "%s = %s(%s, %s) >= 0\n", target, c.em.ensureCmpFunc(lt), lv, rv)
	case ir.OpBitAnd:
		fmt.Fprintf(c.out, "%s = %s & %s\n", target, lv, rv)
	case ir.OpBitOr:
		fmt.Fprintf(c.out, "%s = %s | %s\n", target, lv, rv)
	case ir.OpBitXor:
		fmt.Fprintf(c.out, "%s = %s ^ %s\n", target, lv, rv)
	case ir.OpShl, ir.OpShr:
		c.em.useHelper("math")
		bw := bitWidthForKind(rlt.Kind)
		fmt.Fprintf(c.out, "%s = f5ShiftOp(%s, int64(%s), %d, %q)\n", target, lv, rv, bw, string(e.BinOp))
	case ir.OpAdd, ir.OpSub, ir.OpMul, ir.OpDiv, ir.OpMod:
		switch {
		case rlt.Kind == ir.TypeFloat64:
			var opExpr string
			switch e.BinOp {
			case ir.OpAdd:
				opExpr = fmt.Sprintf("(%s + %s)", lv, rv)
			case ir.OpSub:
				opExpr = fmt.Sprintf("(%s - %s)", lv, rv)
			case ir.OpMul:
				opExpr = fmt.Sprintf("(%s * %s)", lv, rv)
			case ir.OpDiv:
				c.em.useHelper("trap")
				fmt.Fprintf(c.out, "if %s == 0 { panic(F5TrapError{Code: %q, Message: \"division by zero\"}) }\n", rv, string(ir.ErrBound))
				opExpr = fmt.Sprintf("(%s / %s)", lv, rv)
			}
			fmt.Fprintf(c.out, "%s = %s(%s)\n", target, c.emitCheckFloat64Call(rlt), opExpr)
		case rlt.Kind == ir.TypeFixed:
			c.em.useHelper("fixed")
			rnd := string(rlt.Rounding)
			if rnd == "" {
				rnd = string(ir.RoundHalfEven)
			}
			fmt.Fprintf(c.out, "%s = F5Fixed(f5FixedBinOp(%q, int64(%s), int64(%s), %d, %d, %q, %q))\n",
				target, string(e.BinOp), lv, rv, rlt.Scale, rlt.Precision, rnd, string(pol))
		case ir.IsSignedInt(rlt):
			c.em.useHelper("math")
			fmt.Fprintf(c.out, "%s = f5SignedBinOp(%q, %s, %s, %q)\n", target, string(e.BinOp), lv, rv, string(pol))
		case ir.IsUInt(rlt):
			c.em.useHelper("math")
			fmt.Fprintf(c.out, "%s = f5UIntBinOp(%q, %s, %s, %q)\n", target, string(e.BinOp), lv, rv, string(pol))
		}
	}
	return false
}

func bitWidthForKind(k ir.TypeKind) int {
	ks := string(k)
	if len(ks) > 32 || !utf8.ValidString(ks) {
		return 64
	}
	w, err := emitgow5.TryBitWidthForKind(ks)
	if err != nil {
		panic(fmt.Sprintf("emitgow5.TryBitWidthForKind: %v", err))
	}
	return int(w)
}

func (c *exprCompiler) emitCastTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	fromT := c.exprType(scope, e.Value)
	fv, term := c.emitExpr(scope, e.Value)
	if term {
		return true
	}
	rf := c.em.resolveAlias(fromT)
	rt := c.em.resolveAlias(targetType)
	if c.em.validatorTypeKey(rf, map[string]bool{}) == c.em.validatorTypeKey(rt, map[string]bool{}) {
		fmt.Fprintf(c.out, "%s = %s\n", target, fv)
		return false
	}

	isRes := rt != nil && rt.Kind == ir.TypeResult
	var destT *ir.Type = rt
	var errT *ir.Type
	if isRes {
		destT = c.em.resolveAlias(rt.Elem)
		errT = rt.Err
	}

	emitOk := func(vExpr string) {
		if isRes {
			c.em.useHelper("result")
			fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: true, Val: %s}\n", target, c.em.goType(rt.Elem), c.em.goType(errT), vExpr)
		} else {
			fmt.Fprintf(c.out, "%s = %s\n", target, vExpr)
		}
	}
	emitFail := func(code ir.DiagCode, msgExpr string) {
		if isRes {
			c.em.useHelper("result")
			fmt.Fprintf(c.out, "%s = F5Result[%s, %s]{Ok: false, Err: %s}\n", target, c.em.goType(rt.Elem), c.em.goType(errT), c.em.defaultErrExpr(errT, "cast failed"))
		} else {
			c.em.useHelper("trap")
			fmt.Fprintf(c.out, "panic(F5TrapError{Code: %q, Message: %s})\n", string(code), msgExpr)
		}
	}

	// Numeric casts.
	if ir.IsNumeric(rf) && ir.IsNumeric(destT) {
		// Handle Float64/Fixed/Int/UInt cleanly with explicit rounding and bounds checks.
		c.em.useHelper("cast")
		destGo := c.em.goType(destT)
		srcVal, errExpr := c.buildNumericCastExpr(rf, destT, fv)
		if errExpr == "" {
			emitOk(srcVal)
			return false
		}
		resVar := fmt.Sprintf("_castV_%d", c.em.allocID())
		errVar := fmt.Sprintf("_castE_%d", c.em.allocID())
		fmt.Fprintf(c.out, "var %s %s\nvar %s error\n%s, %s = %s\n", resVar, destGo, errVar, resVar, errVar, srcVal)
		fmt.Fprintf(c.out, "if %s != nil {\n", errVar)
		emitFail(ir.ErrBound, errVar+".Error()")
		c.out.WriteString("} else {\n")
		emitOk(resVar)
		c.out.WriteString("}\n")
		return false
	}

	// Timestamp / Duration unit casts.
	if (rf.Kind == ir.TypeTimestamp && destT.Kind == ir.TypeTimestamp) ||
		(rf.Kind == ir.TypeDuration && destT.Kind == ir.TypeDuration) {
		c.em.useHelper("time")
		destGo := c.em.goType(destT)
		vVar := fmt.Sprintf("_tcastV_%d", c.em.allocID())
		eVar := fmt.Sprintf("_tcastE_%d", c.em.allocID())
		fmt.Fprintf(c.out, "%s, %s := f5ScaleTimeUnit(int64(%s), %q, %q)\n", vVar, eVar, fv, string(rf.Unit), string(destT.Unit))
		fmt.Fprintf(c.out, "if %s != nil {\n", eVar)
		emitFail(ir.ErrBound, eVar+".Error()")
		c.out.WriteString("} else {\n")
		emitOk(fmt.Sprintf("%s(%s)", destGo, vVar))
		c.out.WriteString("}\n")
		return false
	}

	// Collection / string / bytes narrowing or widening casts.
	vFn := c.em.ensureValidator(destT)
	if vFn != "" {
		errVar := fmt.Sprintf("_cval_%d", c.em.allocID())
		fmt.Fprintf(c.out, "if %s := %s(%s); %s != nil {\n", errVar, vFn, fv, errVar)
		emitFail(ir.ErrBound, errVar+".Error()")
		c.out.WriteString("} else {\n")
		emitOk(fv)
		c.out.WriteString("}\n")
		return false
	}
	emitOk(fv)
	return false
}

func (c *exprCompiler) buildNumericCastExpr(from, to *ir.Type, val string) (string, string) {
	fk, tk := string(from.Kind), string(to.Kind)
	fr, tr := string(from.Rounding), string(to.Rounding)
	ffr := ""
	if from.Float != nil {
		ffr = string(from.Float.Rounding)
	}
	if len(fk) > 32 || len(tk) > 32 || len(fr) > 32 || len(tr) > 32 || len(ffr) > 32 ||
		!utf8.ValidString(fk) || !utf8.ValidString(tk) || !utf8.ValidString(fr) || !utf8.ValidString(tr) || !utf8.ValidString(ffr) {
		return fmt.Sprintf("%s(%s)", c.em.goType(to), val), ""
	}
	plan, err := emitgow5.TryClassifyNumericCast(emitgow5.NumericCastIn{
		FromKind: fk, ToKind: tk, FromRounding: fr, ToRounding: tr, FromFloatRounding: ffr,
	})
	if err != nil {
		panic(fmt.Sprintf("emitgow5.TryClassifyNumericCast: %v", err))
	}
	if plan.NeedFixedHelper {
		c.em.useHelper("fixed")
	}
	switch plan.Mode {
	case "fixed_to_fixed":
		return fmt.Sprintf("f5FixedToFixed(int64(%s), %d, %d, %d, %q)", val, from.Scale, to.Scale, to.Precision, plan.Rounding), plan.RetKind
	case "fixed_to_signed":
		goTo := c.em.goType(to)
		return fmt.Sprintf("func() (%s, error) { x, err := f5FixedToInt64(int64(%s), %d, %d, %d, %q); return %s(x), err }()",
			goTo, val, from.Scale, plan.MinI64, plan.MaxI64, plan.Rounding, goTo), plan.RetKind
	case "fixed_to_uint":
		goTo := c.em.goType(to)
		return fmt.Sprintf("func() (%s, error) { x, err := f5FixedToUInt64(int64(%s), %d, %d, %q); return %s(x), err }()",
			goTo, val, from.Scale, plan.MaxU64, plan.Rounding, goTo), plan.RetKind
	case "signed_to_fixed":
		return fmt.Sprintf("f5Int64ToFixed(int64(%s), %d, %d)", val, to.Scale, to.Precision), plan.RetKind
	case "uint_to_fixed":
		return fmt.Sprintf("f5UInt64ToFixed(uint64(%s), %d, %d)", val, to.Scale, to.Precision), plan.RetKind
	case "float_to_fixed":
		return fmt.Sprintf("f5Float64ToFixed(%s, %d, %d, %q)", val, to.Scale, to.Precision, plan.Rounding), plan.RetKind
	case "fixed_to_float":
		return fmt.Sprintf("%s(f5FixedToFloat64(int64(%s), %d)), error(nil)", c.emitCheckFloat64Call(to), val, from.Scale), plan.RetKind
	case "float_to_signed":
		goTo := c.em.goType(to)
		return fmt.Sprintf("func() (%s, error) { x, err := f5FloatToInt64(%s, %d, %d, %q); return %s(x), err }()",
			goTo, val, plan.MinI64, plan.MaxI64, plan.Rounding, goTo), plan.RetKind
	case "float_to_uint":
		goTo := c.em.goType(to)
		return fmt.Sprintf("func() (%s, error) { x, err := f5FloatToUInt64(%s, %d, %q); return %s(x), err }()",
			goTo, val, plan.MaxU64, plan.Rounding, goTo), plan.RetKind
	case "any_to_float":
		return fmt.Sprintf("%s(float64(%s)), error(nil)", c.emitCheckFloat64Call(to), val), plan.RetKind
	case "signed_to_signed":
		return fmt.Sprintf("f5CastSigned[%s, %s](%s, %d, %d)", c.em.goType(from), c.em.goType(to), val, plan.MinI64, plan.MaxI64), plan.RetKind
	case "signed_to_uint":
		return fmt.Sprintf("f5CastSignedToUInt[%s, %s](%s, %d)", c.em.goType(from), c.em.goType(to), val, plan.MaxU64), plan.RetKind
	case "uint_to_signed":
		return fmt.Sprintf("f5CastUIntToSigned[%s, %s](%s, %d, %d)", c.em.goType(from), c.em.goType(to), val, plan.MinI64, plan.MaxI64), plan.RetKind
	case "uint_to_uint":
		return fmt.Sprintf("f5CastUInt[%s, %s](%s, %d)", c.em.goType(from), c.em.goType(to), val, plan.MaxU64), plan.RetKind
	default:
		return fmt.Sprintf("%s(%s)", c.em.goType(to), val), plan.RetKind
	}
}

func signedRange(k ir.TypeKind) (int64, int64) {
	ks := string(k)
	if len(ks) > 32 || !utf8.ValidString(ks) {
		return math.MinInt64, math.MaxInt64
	}
	sr, err := emitgow5.TrySignedRangeForKind(ks)
	if err != nil {
		panic(fmt.Sprintf("emitgow5.TrySignedRangeForKind: %v", err))
	}
	return sr.MinVal, sr.MaxVal
}

func uintMax(k ir.TypeKind) uint64 {
	ks := string(k)
	if len(ks) > 32 || !utf8.ValidString(ks) {
		return math.MaxUint64
	}
	mx, err := emitgow5.TryUintMaxForKind(ks)
	if err != nil {
		panic(fmt.Sprintf("emitgow5.TryUintMaxForKind: %v", err))
	}
	return mx
}

func (c *exprCompiler) emitFoldTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	collExpr := e.Target
	if collExpr == nil && len(e.Args) > 0 {
		collExpr = e.Args[0]
	}
	collT := c.exprType(scope, collExpr)
	collV, term := c.emitExpr(scope, collExpr)
	if term {
		return true
	}
	initV, iTerm := c.emitExpr(scope, e.Init)
	if iTerm {
		return true
	}
	rCollT := c.em.resolveAlias(collT)
	accT := c.exprType(scope, e.Init)

	var itemsSliceExpr string
	var elemT *ir.Type
	switch rCollT.Kind {
	case ir.TypeSeq:
		elemT = rCollT.Elem
		itemsSliceExpr = collV
	case ir.TypeMap:
		elemT = ir.TTuple(rCollT.Key, rCollT.Elem)
		c.em.tupleArities[2] = true
		c.em.useHelper("map")
		itemsSliceExpr = fmt.Sprintf("f5MapEntries(%s)", collV)
	case ir.TypeSet:
		elemT = rCollT.Elem
		itemsSliceExpr = fmt.Sprintf("%s.Items", collV)
	case ir.TypeQueue:
		elemT = rCollT.Elem
		itemsSliceExpr = fmt.Sprintf("%s.Items", collV)
	case ir.TypePQueue:
		elemT = rCollT.Elem
		c.em.useHelper("pqueue")
		itemsSliceExpr = fmt.Sprintf("f5PQueueOrderedElems(%s, %s, %q)", collV, c.em.ensureCmpFunc(c.pqueuePrioType(rCollT)), string(rCollT.Order))
	}

	itemsVar := fmt.Sprintf("_fItems_%d", c.em.allocID())
	fmt.Fprintf(c.out, "%s := %s\n", itemsVar, itemsSliceExpr)
	accVar := fmt.Sprintf("_fAcc_%d", c.em.allocID())
	fmt.Fprintf(c.out, "var %s %s = %s\n", accVar, c.em.goType(accT), initV)

	goLabel := fmt.Sprintf("f5Fold_%d", c.em.allocID())
	stepScope := newLexScope(scope)
	stepScope.loop = &loopFrame{
		kind:    "fold",
		goLabel: goLabel,
		accVar:  accVar,
		accType: accT,
	}

	idxVar := fmt.Sprintf("_fIdx_%d", c.em.allocID())
	var bodyBuf strings.Builder
	savedOut := c.out
	c.out = &bodyBuf
	if e.ElemVar != "" {
		eb := stepScope.declare(c.em, e.ElemVar, elemT, false)
		fmt.Fprintf(c.out, "var %s %s = %s[%s]\n_ = %s\n", eb.goVar, c.em.goType(elemT), itemsVar, idxVar, eb.goVar)
	}
	if e.AccVar != "" {
		ab := stepScope.declare(c.em, e.AccVar, accT, false)
		fmt.Fprintf(c.out, "var %s %s = %s\n_ = %s\n", ab.goVar, c.em.goType(accT), accVar, ab.goVar)
	}
	if e.IndexVar != "" {
		ib := stepScope.declare(c.em, e.IndexVar, ir.TUInt64(), false)
		fmt.Fprintf(c.out, "var %s uint64 = %s\n_ = %s\n", ib.goVar, idxVar, ib.goVar)
	}
	stepTerm := c.emitExprTo(stepScope, accVar, e.Step, accT)
	_ = stepTerm
	c.out = savedOut
	if stepScope.loop.labelUsed {
		fmt.Fprintf(c.out, "%s:\n", goLabel)
	}
	fmt.Fprintf(c.out, "for %s := uint64(0); %s < uint64(len(%s)) && %s < uint64(%d); %s++ {\n",
		idxVar, idxVar, itemsVar, idxVar, e.MaxSteps, idxVar)
	c.out.WriteString(bodyBuf.String())
	c.out.WriteString("}\n")
	if target != "" {
		fmt.Fprintf(c.out, "%s = %s\n", target, accVar)
	}
	return false
}

func isGoIdentChar(b byte) bool {
	ok, err := emitgow5.TryIsGoIdentChar(b)
	if err != nil {
		panic(fmt.Sprintf("emitgow5.TryIsGoIdentChar: %v", err))
	}
	return ok
}

func containsGoIdent(expr, ident string) bool {
	if ident == "" || expr == "" {
		return false
	}
	if len(expr) <= 4096 && len(ident) <= 256 && utf8.ValidString(expr) && utf8.ValidString(ident) {
		ok, err := emitgow5.TryContainsGoIdent(expr, ident)
		if err != nil {
			panic(fmt.Sprintf("emitgow5.TryContainsGoIdent: %v", err))
		}
		return ok
	}
	for start := 0; start <= len(expr)-len(ident); {
		idx := strings.Index(expr[start:], ident)
		if idx < 0 {
			return false
		}
		pos := start + idx
		leftOK := pos == 0 || !isGoIdentChar(expr[pos-1])
		rightPos := pos + len(ident)
		rightOK := rightPos == len(expr) || !isGoIdentChar(expr[rightPos])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
	return false
}

func (c *exprCompiler) emitRepeatTo(scope *lexScope, target string, e *ir.Expr, targetType *ir.Type) bool {
	c.out.WriteString("{\n")
	rScope := newLexScope(scope)
	var initBindings []lexBinding
	for _, in := range e.Inits {
		t := in.Type
		if t == nil {
			t = c.exprType(rScope, in.Value)
		}
		v, term := c.emitExpr(rScope, in.Value)
		if term {
			c.out.WriteString("}\n")
			return true
		}
		b := rScope.declare(c.em, in.Name, t, true)
		fmt.Fprintf(c.out, "var %s %s = %s\n_ = %s\n", b.goVar, c.em.goType(t), v, b.goVar)
		initBindings = append(initBindings, *b)
	}

	goLabel := fmt.Sprintf("f5Loop_%d", c.em.allocID())
	resVar := fmt.Sprintf("_repRes_%d", c.em.allocID())
	brokenVar := fmt.Sprintf("_repBrk_%d", c.em.allocID())
	fmt.Fprintf(c.out, "var %s %s = %s\n", resVar, c.em.goType(targetType), c.em.zeroExpr(targetType))
	fmt.Fprintf(c.out, "%s := false\n", brokenVar)

	lf := &loopFrame{
		kind:      "repeat",
		irLabel:   e.Label,
		goLabel:   goLabel,
		resVar:    resVar,
		brokenVar: brokenVar,
		retType:   targetType,
		inits:     initBindings,
	}
	rScope.loop = lf

	iterVar := fmt.Sprintf("_rIter_%d", c.em.allocID())
	var bodyBuf strings.Builder
	savedOut := c.out
	c.out = &bodyBuf
	bt := c.exprType(rScope, e.Body)
	if c.em.canonicalTypeKey(bt) == c.em.canonicalTypeKey(targetType) && c.em.resolveAlias(targetType).Kind != ir.TypeUnit {
		_ = c.emitExprTo(rScope, resVar, e.Body, targetType)
	} else {
		_, _ = c.emitExpr(rScope, e.Body)
	}
	c.out = savedOut
	if lf.labelUsed {
		fmt.Fprintf(c.out, "%s:\n", goLabel)
	}
	fmt.Fprintf(c.out, "for %s := uint64(0); %s < uint64(%d); %s++ {\n", iterVar, iterVar, e.MaxIters, iterVar)
	c.out.WriteString(bodyBuf.String())
	c.out.WriteString("}\n")

	rTarget := c.em.resolveAlias(targetType)
	if rTarget.Kind != ir.TypeUnit {
		c.em.useHelper("trap")
		fmt.Fprintf(c.out, "if !%s { panic(F5TrapError{Code: %q, Message: \"repeat loop exceeded MaxIters without break\"}) }\n", brokenVar, string(ir.ErrBound))
	} else {
		fmt.Fprintf(c.out, "_ = %s\n", brokenVar)
	}
	if target != "" {
		fmt.Fprintf(c.out, "%s = %s\n", target, resVar)
	}
	c.out.WriteString("}\n")
	return false
}

func (c *exprCompiler) emitCallTo(scope *lexScope, target string, e *ir.Expr) bool {
	callee := c.em.prog.LookupFunc(e.Name)
	var args []string
	calleeGo := c.em.implFuncName(e.Name)
	if callee != nil && !callee.Effects.IsPure() {
		if c.hasRT {
			args = append(args, "f5rt")
		} else {
			c.em.needsP2P3Runtime = true
			args = append(args, "newF5Runtime(nil)")
		}
	}
	args = append(args, "f5Depth")
	for _, a := range e.Args {
		av, term := c.emitExpr(scope, a)
		if term {
			return true
		}
		args = append(args, av)
	}
	callExpr := fmt.Sprintf("%s(%s)", calleeGo, strings.Join(args, ", "))
	if target != "" {
		fmt.Fprintf(c.out, "%s = %s\n", target, callExpr)
	} else {
		fmt.Fprintf(c.out, "_ = %s\n", callExpr)
	}
	return false
}
