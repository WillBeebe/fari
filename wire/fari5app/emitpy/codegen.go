package emitpy

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

type closureInfo struct {
	id       string
	tag      string
	fnName   string
	params   []ir.ParamDecl
	captures []ir.CaptureBinding
	retType  *ir.Type
	body     *ir.Expr
	span     ir.Span
	env      map[string]*ir.Type
}

type loopFrame struct {
	pyLabel  string
	fariName string
	isFold   bool
	accVar   string
	accType  *ir.Type
	resVar   string
	resType  *ir.Type
	vars     []string
	varTypes []*ir.Type
	brokeVar string
}

type emitter struct {
	prog        *ir.Program
	verify      *ir.VerifyResult
	opts        Options
	diags       ir.DiagList
	tempCounter int
	labelCount  int
	closures    []*closureInfo
	closureByID map[*ir.Expr]*closureInfo
}

func newEmitter(prog *ir.Program, vr *ir.VerifyResult, opts Options) *emitter {
	return &emitter{
		prog:        prog,
		verify:      vr,
		opts:        opts,
		closureByID: make(map[*ir.Expr]*closureInfo),
	}
}

func (em *emitter) nextTemp(prefix string) string {
	em.tempCounter++
	return fmt.Sprintf("_fari_%s_%d", prefix, em.tempCounter)
}

func (em *emitter) nextLabel(prefix string) string {
	em.labelCount++
	return fmt.Sprintf("_fari_%s_%d", prefix, em.labelCount)
}

func (em *emitter) resolveType(t *ir.Type) *ir.Type {
	seen := map[string]bool{}
	cur := t
	for cur != nil && cur.Kind == ir.TypeNamed {
		if seen[cur.Name] {
			return cur
		}
		seen[cur.Name] = true
		td := em.prog.LookupType(cur.Name)
		if td == nil || td.Body == nil {
			return cur
		}
		cur = td.Body
	}
	return cur
}

func (em *emitter) collectClosures() {
	for i := range em.prog.Functions {
		fn := &em.prog.Functions[i]
		env := make(map[string]*ir.Type, len(fn.Params))
		for _, p := range fn.Params {
			env[p.Name] = p.Type
		}
		em.walkForClosures(fn.Body, env)
	}
}

func (em *emitter) walkForClosures(e *ir.Expr, env map[string]*ir.Type) {
	if e == nil {
		return
	}
	if e.Kind == ir.ExprMakeClosure {
		idx := len(em.closures)
		cenv := make(map[string]*ir.Type, len(e.Captures)+len(e.Params))
		for _, capb := range e.Captures {
			em.walkForClosures(capb.Value, env)
			ct := capb.Type
			if ct == nil {
				ct = em.inferExpr(env, capb.Value)
			}
			cenv[capb.Name] = ct
		}
		for _, p := range e.Params {
			cenv[p.Name] = p.Type
		}
		var rt *ir.Type
		if e.Type != nil {
			ct := em.resolveType(e.Type)
			if ct != nil && ct.Kind == ir.TypeClosure {
				rt = ct.Return
			}
		}
		if rt == nil {
			rt = em.inferExpr(cenv, e.Body)
		}
		id := fmt.Sprintf("cl_%d", idx)
		tag := e.ClosureTag
		if tag == "" {
			tag = id
		}
		info := &closureInfo{
			id:       id,
			tag:      tag,
			fnName:   fmt.Sprintf("_fari_clfn_%d", idx),
			params:   e.Params,
			captures: e.Captures,
			retType:  rt,
			body:     e.Body,
			span:     e.Span,
			env:      cenv,
		}
		em.closures = append(em.closures, info)
		em.closureByID[e] = info
		em.walkForClosures(e.Body, cenv)
		return
	}

	childEnv := env
	switch e.Kind {
	case ir.ExprLet:
		em.walkForClosures(e.Value, env)
		vt := em.letBindType(env, e)
		if e.Body != nil {
			childEnv = cloneEnv(env)
			if e.Name != "" {
				childEnv[e.Name] = vt
			}
			em.walkForClosures(e.Body, childEnv)
		} else if e.Name != "" {
			env[e.Name] = vt
		}
		return
	case ir.ExprBlock:
		childEnv = cloneEnv(env)
		em.walkStmtsClosures(e.Stmts, childEnv)
		em.walkForClosures(e.Body, childEnv)
		em.walkForClosures(e.Value, childEnv)
		return
	case ir.ExprFold:
		em.walkForClosures(e.Target, env)
		em.walkForClosures(e.Init, env)
		foldEnv := cloneEnv(env)
		tSeq := em.resolveType(em.inferExpr(env, e.Target))
		var elemT *ir.Type
		if tSeq != nil {
			elemT = tSeq.Elem
		}
		accT := em.inferExpr(env, e.Init)
		if e.ElemVar != "" {
			foldEnv[e.ElemVar] = elemT
		}
		if e.AccVar != "" {
			foldEnv[e.AccVar] = accT
		}
		if e.IndexVar != "" {
			foldEnv[e.IndexVar] = ir.TUInt64()
		}
		em.walkForClosures(e.Step, foldEnv)
		return
	case ir.ExprRepeat:
		repEnv := cloneEnv(env)
		for _, b := range e.Inits {
			em.walkForClosures(b.Value, repEnv)
			bt := b.Type
			if bt == nil {
				bt = em.inferExpr(repEnv, b.Value)
			}
			repEnv[b.Name] = bt
		}
		em.walkForClosures(e.Body, repEnv)
		return
	case ir.ExprMatch:
		scrut := e.Target
		if scrut == nil {
			scrut = e.Value
		}
		em.walkForClosures(scrut, env)
		scrutT := em.inferExpr(env, scrut)
		for _, arm := range e.Arms {
			armEnv := cloneEnv(env)
			em.bindPatternTypes(arm.Pattern, scrutT, armEnv)
			em.walkForClosures(arm.Guard, armEnv)
			em.walkForClosures(arm.Body, armEnv)
		}
		return
	}

	for _, sub := range []*ir.Expr{e.Target, e.Cond, e.Then, e.Else, e.Value, e.Left, e.Right, e.Body, e.Init, e.Step, e.Closure, e.KeyFn} {
		em.walkForClosures(sub, childEnv)
	}
	for _, a := range e.Args {
		em.walkForClosures(a, childEnv)
	}
	for _, fi := range e.Fields {
		em.walkForClosures(fi.Value, childEnv)
	}
}

func (em *emitter) walkStmtsClosures(stmts []*ir.Stmt, env map[string]*ir.Type) {
	for _, st := range stmts {
		if st == nil {
			continue
		}
		switch st.Kind {
		case ir.StmtLet:
			em.walkForClosures(st.Value, env)
			vt := st.Type
			if vt == nil {
				vt = em.inferExpr(env, st.Value)
			}
			env[st.Name] = vt
		case ir.StmtAssign, ir.StmtExpr, ir.StmtReturn:
			em.walkForClosures(st.Expr, env)
			em.walkForClosures(st.Value, env)
		case ir.StmtIf:
			em.walkForClosures(st.Cond, env)
			em.walkStmtsClosures(st.Then, cloneEnv(env))
			em.walkStmtsClosures(st.Else, cloneEnv(env))
		case ir.StmtMatch:
			scrut := st.Expr
			if scrut == nil {
				scrut = st.Value
			}
			em.walkForClosures(scrut, env)
			scrutT := em.inferExpr(env, scrut)
			for _, arm := range st.Arms {
				armEnv := cloneEnv(env)
				em.bindPatternTypes(arm.Pattern, scrutT, armEnv)
				em.walkForClosures(arm.Guard, armEnv)
				em.walkForClosures(arm.Body, armEnv)
			}
		case ir.StmtRepeat:
			em.walkStmtsClosures(st.Body, cloneEnv(env))
		}
	}
}

type fnScope struct {
	em        *emitter
	buf       *bytes.Buffer
	indent    int
	vars      map[string]string
	types     map[string]*ir.Type
	usedPy    map[string]int
	loopStack []*loopFrame
	retType   *ir.Type
}

func newFnScope(em *emitter, buf *bytes.Buffer, retType *ir.Type) *fnScope {
	return &fnScope{
		em:      em,
		buf:     buf,
		indent:  1,
		vars:    make(map[string]string),
		types:   make(map[string]*ir.Type),
		usedPy:  make(map[string]int),
		retType: retType,
	}
}

func (sc *fnScope) line(format string, args ...any) {
	sc.buf.WriteString(strings.Repeat("    ", sc.indent))
	fmt.Fprintf(sc.buf, format, args...)
	sc.buf.WriteByte('\n')
}

func (sc *fnScope) pushScope() (map[string]string, map[string]*ir.Type) {
	return cloneStrMap(sc.vars), cloneEnv(sc.types)
}

func (sc *fnScope) popScope(prevVars map[string]string, prevTypes map[string]*ir.Type) {
	sc.vars = prevVars
	sc.types = prevTypes
}

func (sc *fnScope) bindVar(fariName string, typ *ir.Type) string {
	base := fariName
	if !isValidPyIdent(base) {
		base = "_v_" + cleanIdent(fariName)
	}
	pyName := base
	for {
		if _, taken := sc.usedPy[pyName]; !taken && isValidPyIdent(pyName) {
			break
		}
		sc.usedPy[base]++
		pyName = fmt.Sprintf("%s_%d", base, sc.usedPy[base])
	}
	sc.usedPy[pyName] = 1
	sc.vars[fariName] = pyName
	if typ != nil {
		sc.types[fariName] = typ
	}
	return pyName
}

func cleanIdent(s string) string {
	if s == "" {
		return "v"
	}
	var b strings.Builder
	for _, r := range s {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
	}
	return b.String()
}

func cloneStrMap(m map[string]string) map[string]string {
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneEnv(m map[string]*ir.Type) map[string]*ir.Type {
	out := make(map[string]*ir.Type, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func exprUsesPropagate(e *ir.Expr) bool {
	found := false
	ir.WalkExpr(e, func(cur *ir.Expr) bool {
		if cur.Kind == ir.ExprMakeClosure {
			return false
		}
		if cur.Kind == ir.ExprPropagate {
			found = true
			return false
		}
		return true
	})
	return found
}

func (em *emitter) emitClosures(buf *bytes.Buffer) {
	for _, cl := range em.closures {
		params := make([]string, 0, len(cl.params)+1)
		params = append(params, "_env: dict[str, Any]")
		sc := newFnScope(em, buf, cl.retType)
		sc.usedPy["_env"] = 1
		for _, p := range cl.params {
			pn := sc.bindVar(p.Name, p.Type)
			params = append(params, fmt.Sprintf("%s: Any", pn))
		}
		fmt.Fprintf(buf, "def %s(%s) -> Any:\n", cl.fnName, strings.Join(params, ", "))
		for _, capb := range cl.captures {
			ct := capb.Type
			if ct == nil {
				ct = cl.env[capb.Name]
			}
			cn := sc.bindVar(capb.Name, ct)
			sc.line("%s = _env[%s]", cn, pyQuote(capb.Name))
		}
		useProp := exprUsesPropagate(cl.body)
		if useProp {
			sc.line("try:")
			sc.indent++
		}
		resExpr := sc.emitExpr(cl.body, cl.retType)
		sc.line("return %s", resExpr)
		if useProp {
			sc.indent--
			sc.line("except _FariPropagate as _p:")
			sc.indent++
			sc.line("return _fari_err(_p.error)")
			sc.indent--
		}
		buf.WriteByte('\n')
	}

	buf.WriteString("def _fari_call_closure(cl: FariClosure, *args: Any) -> Any:\n")
	buf.WriteString("    if not isinstance(cl, FariClosure):\n")
	buf.WriteString("        _fari_fail(\"F5-TYPE\", \"expected closure\")\n")
	for i, cl := range em.closures {
		kw := "if"
		if i > 0 {
			kw = "elif"
		}
		fmt.Fprintf(buf, "    %s cl.id == %s:\n", kw, pyQuote(cl.id))
		fmt.Fprintf(buf, "        return %s(cl.env, *args)\n", cl.fnName)
	}
	buf.WriteString("    _fari_fail(\"F5-TARGET\", f\"unknown closure id {cl.id}\")\n\n")
}

func (em *emitter) emitFunction(buf *bytes.Buffer, fn *ir.FuncDecl) {
	if !isValidPyIdent(fn.Name) {
		em.diags.Add(ir.NewDiag(ir.ErrTarget, fn.Span, "function name %q is not a valid Python identifier", fn.Name).WithTarget(string(caps.TargetPython)))
		return
	}
	sc := newFnScope(em, buf, fn.Return)
	sc.usedPy[fn.Name] = 1
	pPy := make([]string, len(fn.Params))
	pSigs := make([]string, len(fn.Params))
	for i, p := range fn.Params {
		pPy[i] = sc.bindVar(p.Name, p.Type)
		pSigs[i] = fmt.Sprintf("%s: %s", pPy[i], pyTypeHint(em.prog, p.Type))
	}
	if em.opts.SourceComments && fn.Span.File != "" {
		fmt.Fprintf(buf, "# %s:%d:%d\n", fn.Span.File, fn.Span.Start.Line, fn.Span.Start.Col)
	}
	fmt.Fprintf(buf, "def %s(%s) -> %s:\n", fn.Name, strings.Join(pSigs, ", "), pyTypeHint(em.prog, fn.Return))
	if fn.Export {
		for i, p := range fn.Params {
			sc.emitParamBoundCheck(pPy[i], p.Type)
		}
	}
	useProp := exprUsesPropagate(fn.Body)
	if useProp {
		sc.line("try:")
		sc.indent++
	}
	resExpr := sc.emitExpr(fn.Body, fn.Return)
	sc.line("return %s", resExpr)
	if useProp {
		sc.indent--
		sc.line("except _FariPropagate as _p:")
		sc.indent++
		sc.line("return _fari_err(_p.error)")
		sc.indent--
	}
	buf.WriteByte('\n')
}

func (sc *fnScope) emitParamBoundCheck(pyExpr string, t *ir.Type) {
	r := sc.em.resolveType(t)
	if r == nil {
		return
	}
	switch r.Kind {
	case ir.TypeSeq:
		if r.Min > 0 {
			sc.line("if not isinstance(%s, list) or len(%s) < %d: _fari_fail(\"F5-BOUND\", \"input seq shorter than min %d\")", pyExpr, pyExpr, r.Min, r.Min)
		}
		if r.Max > 0 {
			sc.line("if not isinstance(%s, list) or len(%s) > %d: _fari_fail(\"F5-BOUND\", \"input seq exceeds max %d\")", pyExpr, pyExpr, r.Max, r.Max)
		}
	case ir.TypeUtf8:
		if r.Min > 0 || r.Max > 0 {
			bl := sc.em.nextTemp("bl")
			sc.line("%s = len(%s.encode(\"utf-8\"))", bl, pyExpr)
			if r.Min > 0 {
				sc.line("if %s < %d: _fari_fail(\"F5-BOUND\", \"input utf8 shorter than min %d\")", bl, r.Min, r.Min)
			}
			if r.Max > 0 {
				sc.line("if %s > %d: _fari_fail(\"F5-BOUND\", \"input utf8 exceeds max %d\")", bl, r.Max, r.Max)
			}
		}
	case ir.TypeBytes:
		if r.Min > 0 {
			sc.line("if not isinstance(%s, bytes) or len(%s) < %d: _fari_fail(\"F5-BOUND\", \"input bytes shorter than min %d\")", pyExpr, pyExpr, r.Min, r.Min)
		}
		if r.Max > 0 {
			sc.line("if not isinstance(%s, bytes) or len(%s) > %d: _fari_fail(\"F5-BOUND\", \"input bytes exceeds max %d\")", pyExpr, pyExpr, r.Max, r.Max)
		}
	case ir.TypeFloat64:
		pol := ir.DefaultFloat64Policy()
		if r.Float != nil {
			pol = *r.Float
		}
		if pol.NaN == ir.NaNReject || pol.Inf == ir.InfReject {
			sc.line("%s = _fari_float_guard(%s, %s, %s)", pyExpr, pyExpr, pyQuote(string(pol.NaN)), pyQuote(string(pol.Inf)))
		}
	}
}

func (em *emitter) inferExpr(env map[string]*ir.Type, e *ir.Expr) *ir.Type {
	if e == nil {
		return ir.TUnit()
	}
	if e.Type != nil {
		return em.resolveType(e.Type)
	}
	switch e.Kind {
	case ir.ExprConst:
		switch e.ConstKind {
		case ir.ConstUnit:
			return ir.TUnit()
		case ir.ConstBool:
			return ir.TBool()
		case ir.ConstInt:
			return ir.TInt64()
		case ir.ConstUInt:
			return ir.TUInt64()
		case ir.ConstFixed:
			return ir.TFixed(e.Scale, 18, e.Rounding)
		case ir.ConstFloat64:
			return ir.TFloat64(ir.DefaultFloat64Policy())
		case ir.ConstTimestamp:
			u := e.TimeUnit
			if u == "" {
				u = ir.TimeMS
			}
			return ir.TTimestamp(u)
		case ir.ConstDuration:
			u := e.TimeUnit
			if u == "" {
				u = ir.TimeMS
			}
			return ir.TDuration(u)
		case ir.ConstString:
			return ir.TUtf8(0, uint64(len(e.StrVal)))
		case ir.ConstBytes:
			return ir.TBytes(0, uint64(len(e.BytesVal)))
		}
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		if t, ok := env[e.Name]; ok && t != nil {
			return em.resolveType(t)
		}
	case ir.ExprUnary:
		if e.UnaryOp == ir.OpNot || e.UnaryOp == ir.OpFloatIsNaN || e.UnaryOp == ir.OpFloatIsInf {
			return ir.TBool()
		}
		return em.inferExpr(env, e.Value)
	case ir.ExprBinary:
		switch e.BinOp {
		case ir.OpEq, ir.OpNe, ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe, ir.OpAnd, ir.OpOr:
			return ir.TBool()
		default:
			return em.inferExpr(env, e.Left)
		}
	case ir.ExprTupleIndex:
		tt := em.resolveType(em.inferExpr(env, e.Target))
		if tt != nil && tt.Kind == ir.TypeTuple && e.Index >= 0 && e.Index < len(tt.Elems) {
			return em.resolveType(tt.Elems[e.Index])
		}
	case ir.ExprField:
		rt := em.resolveType(em.inferExpr(env, e.Target))
		if rt != nil && rt.Kind == ir.TypeRecord {
			for _, f := range rt.Fields {
				if f.Name == e.Field {
					return em.resolveType(f.Type)
				}
			}
		}
	case ir.ExprRecordUpdate:
		return em.inferExpr(env, e.Target)
	case ir.ExprTuple:
		els := make([]*ir.Type, len(e.Args))
		for i, a := range e.Args {
			els[i] = em.inferExpr(env, a)
		}
		return ir.TTuple(els...)
	case ir.ExprOptionSome:
		return ir.TOption(em.inferExpr(env, e.Value))
	case ir.ExprOptionIsSome:
		return ir.TBool()
	case ir.ExprOptionUnwrapOr:
		if ot := em.resolveType(em.inferExpr(env, e.Target)); ot != nil && ot.Kind == ir.TypeOption {
			return em.resolveType(ot.Elem)
		}
		return em.inferExpr(env, e.Value)
	case ir.ExprPropagate:
		rt := em.resolveType(em.inferExpr(env, e.Value))
		if rt != nil && rt.Kind == ir.TypeResult {
			return em.resolveType(rt.Elem)
		}
	case ir.ExprCall:
		if fd := em.prog.LookupFunc(e.Name); fd != nil {
			return em.resolveType(fd.Return)
		}
	case ir.ExprCallClosure:
		ct := em.resolveType(em.inferExpr(env, e.Target))
		if ct != nil && ct.Kind == ir.TypeClosure {
			return em.resolveType(ct.Return)
		}
	case ir.ExprIf:
		return em.inferExpr(env, e.Then)
	case ir.ExprBlock:
		benv := cloneEnv(env)
		for _, st := range e.Stmts {
			if st == nil {
				continue
			}
			switch {
			case st.Kind == ir.StmtLet:
				t := st.Type
				if t == nil {
					t = em.inferExpr(benv, st.Value)
				}
				benv[st.Name] = t
			case st.Kind == ir.StmtExpr && st.Expr != nil && st.Expr.Kind == ir.ExprLet && st.Expr.Body == nil:
				if st.Expr.Name != "" {
					benv[st.Expr.Name] = em.letBindType(benv, st.Expr)
				}
			}
		}
		if e.Body != nil {
			return em.inferExpr(benv, e.Body)
		}
		if e.Value != nil {
			return em.inferExpr(benv, e.Value)
		}
		return ir.TUnit()
	case ir.ExprLet:
		if e.Body == nil {
			return ir.TUnit()
		}
		lenv := cloneEnv(env)
		if e.Name != "" {
			lenv[e.Name] = em.letBindType(env, e)
		}
		return em.inferExpr(lenv, e.Body)
	case ir.ExprFold:
		return em.inferExpr(env, e.Init)
	case ir.ExprFoldContinue, ir.ExprFoldBreak:
		return em.inferExpr(env, e.Value)
	case ir.ExprRepeat:
		renv := cloneEnv(env)
		for _, b := range e.Inits {
			bt := b.Type
			if bt == nil {
				bt = em.inferExpr(renv, b.Value)
			} else {
				bt = em.resolveType(bt)
			}
			renv[b.Name] = bt
		}
		if brT := em.inferRepeatBreakType(e.Body, e.Label, renv); brT != nil {
			return brT
		}
		return em.inferExpr(renv, e.Body)
	case ir.ExprBreak:
		if e.Value != nil {
			return em.inferExpr(env, e.Value)
		}
		return ir.TUnit()
	case ir.ExprContinue:
		return ir.TUnit()
	case ir.ExprCollectionOp:
		tt := em.resolveType(em.inferExpr(env, e.Target))
		switch e.CollOp {
		case ir.CollSeqLen, ir.CollMapLen, ir.CollSetLen, ir.CollQueueLen, ir.CollPQueueLen, ir.CollArenaLen:
			return ir.TUInt64()
		case ir.CollMapHas, ir.CollSetHas:
			return ir.TBool()
		case ir.CollSeqGet, ir.CollMapGet, ir.CollArenaGet, ir.CollQueuePeek:
			if tt != nil {
				return ir.TOption(tt.Elem)
			}
		case ir.CollPQueuePeek:
			if tt != nil {
				return ir.TOption(ir.TTuple(tt.Elem, tt.Priority))
			}
		case ir.CollMapKeys:
			if tt != nil {
				return ir.TSeq(tt.Key, 0, tt.Max)
			}
		case ir.CollMapEntries:
			if tt != nil {
				return ir.TSeq(ir.TTuple(tt.Key, tt.Elem), 0, tt.Max)
			}
		case ir.CollSetItems:
			if tt != nil {
				return ir.TSeq(tt.Elem, 0, tt.Max)
			}
		}
	case ir.ExprStringOp:
		switch e.StringOp {
		case ir.StrByteLen, ir.StrScalarLen:
			return ir.TUInt64()
		case ir.StrByteAt:
			return ir.TOption(ir.TUInt8())
		case ir.StrScalarAt:
			return ir.TOption(ir.TUInt32())
		case ir.StrContains, ir.StrStartsWith, ir.StrEndsWith, ir.StrEq:
			return ir.TBool()
		case ir.StrToBytes:
			return ir.TBytes(0, 0)
		case ir.StrByteSlice, ir.StrScalarSlice, ir.StrJoin, ir.StrTrim, ir.StrConcat:
			return ir.TUtf8(0, 0)
		}
	case ir.ExprBytesOp:
		switch e.BytesOp {
		case ir.BytesLen:
			return ir.TUInt64()
		case ir.BytesAt:
			return ir.TOption(ir.TUInt8())
		case ir.BytesEq:
			return ir.TBool()
		case ir.BytesSlice, ir.BytesConcat:
			return ir.TBytes(0, 0)
		case ir.BytesHexEncode:
			return ir.TUtf8(0, 0)
		}
	case ir.ExprRegexOp:
		switch e.RegexOp {
		case ir.RegexMatch:
			return ir.TBool()
		case ir.RegexFind:
			return ir.TOption(ir.TUtf8(0, 0))
		case ir.RegexCapture:
			return ir.TOption(ir.TSeq(ir.TUtf8(0, 0), 0, 0))
		case ir.RegexReplace:
			return ir.TUtf8(0, 0)
		}
	case ir.ExprTimeOp:
		switch e.TimeOp {
		case ir.TimeCompare:
			return ir.TInt32()
		case ir.TimeUnixMillis, ir.DurationToUnit:
			return ir.TInt64()
		}
	case ir.ExprMatch:
		if len(e.Arms) > 0 {
			armEnv := cloneEnv(env)
			scrut := e.Target
			if scrut == nil {
				scrut = e.Value
			}
			em.bindPatternTypes(e.Arms[0].Pattern, em.inferExpr(env, scrut), armEnv)
			return em.inferExpr(armEnv, e.Arms[0].Body)
		}
	case ir.ExprJsonLit:
		return ir.TJsonValue(0, 0)
	}
	return nil
}

func (em *emitter) letBindType(env map[string]*ir.Type, e *ir.Expr) *ir.Type {
	if e == nil {
		return nil
	}
	if len(e.TypeArgs) > 0 && e.TypeArgs[0] != nil {
		return em.resolveType(e.TypeArgs[0])
	}
	if e.Body == nil && e.Type != nil {
		if rt := em.resolveType(e.Type); rt != nil && rt.Kind != ir.TypeUnit {
			return rt
		}
	}
	return em.resolveType(em.inferExpr(env, e.Value))
}

func (em *emitter) inferRepeatBreakType(body *ir.Expr, label string, env map[string]*ir.Type) *ir.Type {
	if body == nil {
		return nil
	}
	var walk func(cur *ir.Expr, curEnv map[string]*ir.Type) *ir.Type
	var walkStmts func(stmts []*ir.Stmt, curEnv map[string]*ir.Type) *ir.Type
	walkStmts = func(stmts []*ir.Stmt, curEnv map[string]*ir.Type) *ir.Type {
		for _, st := range stmts {
			if st == nil {
				continue
			}
			switch st.Kind {
			case ir.StmtLet:
				if t := walk(st.Value, curEnv); t != nil {
					return t
				}
				bt := st.Type
				if bt == nil {
					bt = em.inferExpr(curEnv, st.Value)
				}
				curEnv[st.Name] = bt
			case ir.StmtAssign, ir.StmtExpr, ir.StmtReturn:
				for _, sub := range []*ir.Expr{st.Expr, st.Value} {
					if t := walk(sub, curEnv); t != nil {
						return t
					}
				}
			case ir.StmtIf:
				if t := walk(st.Cond, curEnv); t != nil {
					return t
				}
				if t := walkStmts(st.Then, cloneEnv(curEnv)); t != nil {
					return t
				}
				if t := walkStmts(st.Else, cloneEnv(curEnv)); t != nil {
					return t
				}
			case ir.StmtMatch:
				scrut := st.Expr
				if scrut == nil {
					scrut = st.Value
				}
				if t := walk(scrut, curEnv); t != nil {
					return t
				}
				scrutT := em.inferExpr(curEnv, scrut)
				for _, arm := range st.Arms {
					aEnv := cloneEnv(curEnv)
					em.bindPatternTypes(arm.Pattern, scrutT, aEnv)
					if t := walk(arm.Guard, aEnv); t != nil {
						return t
					}
					if t := walk(arm.Body, aEnv); t != nil {
						return t
					}
				}
			case ir.StmtRepeat:
				if label != "" {
					if t := walkStmts(st.Body, cloneEnv(curEnv)); t != nil {
						return t
					}
				}
			}
		}
		return nil
	}
	walk = func(cur *ir.Expr, curEnv map[string]*ir.Type) *ir.Type {
		if cur == nil || cur.Kind == ir.ExprMakeClosure {
			return nil
		}
		if cur.Kind == ir.ExprRepeat {
			if label == "" {
				return nil
			}
			rEnv := cloneEnv(curEnv)
			for _, b := range cur.Inits {
				bt := b.Type
				if bt == nil {
					bt = em.inferExpr(rEnv, b.Value)
				}
				rEnv[b.Name] = bt
			}
			return walk(cur.Body, rEnv)
		}
		if cur.Kind == ir.ExprBreak && cur.Label == label {
			if cur.Value == nil {
				return nil
			}
			bt := em.resolveType(em.inferExpr(curEnv, cur.Value))
			if bt != nil && bt.Kind != ir.TypeNever && bt.Kind != ir.TypeUnit {
				return bt
			}
			return nil
		}
		if cur.Kind == ir.ExprLet {
			if t := walk(cur.Value, curEnv); t != nil {
				return t
			}
			bt := em.letBindType(curEnv, cur)
			if cur.Body != nil {
				lEnv := cloneEnv(curEnv)
				if cur.Name != "" {
					lEnv[cur.Name] = bt
				}
				return walk(cur.Body, lEnv)
			}
			if cur.Name != "" {
				curEnv[cur.Name] = bt
			}
			return nil
		}
		if cur.Kind == ir.ExprBlock {
			bEnv := cloneEnv(curEnv)
			if t := walkStmts(cur.Stmts, bEnv); t != nil {
				return t
			}
			if t := walk(cur.Body, bEnv); t != nil {
				return t
			}
			return walk(cur.Value, bEnv)
		}
		if cur.Kind == ir.ExprMatch {
			scrut := cur.Target
			if scrut == nil {
				scrut = cur.Value
			}
			if t := walk(scrut, curEnv); t != nil {
				return t
			}
			scrutT := em.inferExpr(curEnv, scrut)
			for _, arm := range cur.Arms {
				aEnv := cloneEnv(curEnv)
				em.bindPatternTypes(arm.Pattern, scrutT, aEnv)
				if t := walk(arm.Guard, aEnv); t != nil {
					return t
				}
				if t := walk(arm.Body, aEnv); t != nil {
					return t
				}
			}
			return nil
		}
		if cur.Kind == ir.ExprFold {
			for _, sub := range []*ir.Expr{cur.Target, cur.Init} {
				if t := walk(sub, curEnv); t != nil {
					return t
				}
			}
			fEnv := cloneEnv(curEnv)
			if cur.AccVar != "" {
				fEnv[cur.AccVar] = em.inferExpr(curEnv, cur.Init)
			}
			if tSeq := em.resolveType(em.inferExpr(curEnv, cur.Target)); tSeq != nil && cur.ElemVar != "" {
				fEnv[cur.ElemVar] = tSeq.Elem
			}
			return walk(cur.Step, fEnv)
		}
		for _, sub := range []*ir.Expr{cur.Target, cur.Cond, cur.Then, cur.Else, cur.Value, cur.Left, cur.Right, cur.Body, cur.Init, cur.Closure, cur.KeyFn} {
			if t := walk(sub, curEnv); t != nil {
				return t
			}
		}
		for _, a := range cur.Args {
			if t := walk(a, curEnv); t != nil {
				return t
			}
		}
		for _, fi := range cur.Fields {
			if t := walk(fi.Value, curEnv); t != nil {
				return t
			}
		}
		return nil
	}
	return walk(body, cloneEnv(env))
}

func (em *emitter) bindPatternTypes(p *ir.Pattern, t *ir.Type, env map[string]*ir.Type) {
	if p == nil {
		return
	}
	rt := em.resolveType(t)
	switch p.Kind {
	case ir.PatVar:
		env[p.Name] = rt
	case ir.PatTuple:
		if rt != nil && rt.Kind == ir.TypeTuple {
			for i, s := range p.Sub {
				if i < len(rt.Elems) {
					em.bindPatternTypes(s, rt.Elems[i], env)
				}
			}
		}
	case ir.PatRecord:
		if rt != nil && rt.Kind == ir.TypeRecord {
			fmap := make(map[string]*ir.Type, len(rt.Fields))
			for _, f := range rt.Fields {
				fmap[f.Name] = f.Type
			}
			for _, fp := range p.Fields {
				em.bindPatternTypes(fp.Pattern, fmap[fp.Name], env)
			}
		}
	case ir.PatChoice:
		if (rt == nil || rt.Kind != ir.TypeChoice) && p.TypeName != "" {
			rt = em.resolveType(ir.TNamed(p.TypeName))
		}
		if rt != nil && rt.Kind == ir.TypeChoice {
			for _, v := range rt.Variants {
				if v.Name == p.Name {
					for i, s := range p.Sub {
						if i < len(v.Fields) {
							em.bindPatternTypes(s, v.Fields[i].Type, env)
						}
					}
					fmap := make(map[string]*ir.Type, len(v.Fields))
					for _, f := range v.Fields {
						fmap[f.Name] = f.Type
					}
					for _, fp := range p.Fields {
						em.bindPatternTypes(fp.Pattern, fmap[fp.Name], env)
					}
					break
				}
			}
		}
	case ir.PatSome:
		if rt != nil && rt.Kind == ir.TypeOption && len(p.Sub) > 0 {
			em.bindPatternTypes(p.Sub[0], rt.Elem, env)
		}
	case ir.PatOk:
		if rt != nil && rt.Kind == ir.TypeResult && len(p.Sub) > 0 {
			em.bindPatternTypes(p.Sub[0], rt.Elem, env)
		}
	case ir.PatErr:
		if rt != nil && rt.Kind == ir.TypeResult && len(p.Sub) > 0 {
			em.bindPatternTypes(p.Sub[0], rt.Err, env)
		}
	case ir.PatJsonPresence:
		if rt != nil && rt.Kind == ir.TypeJsonPresence && len(p.Sub) > 0 {
			em.bindPatternTypes(p.Sub[0], rt.Elem, env)
		} else if len(p.Sub) > 0 {
			em.bindPatternTypes(p.Sub[0], rt, env)
		}
	}
}

func (sc *fnScope) emitExpr(e *ir.Expr, hint *ir.Type) string {
	if e == nil {
		return "None"
	}
	targetType := sc.em.resolveType(hint)
	if e.Type != nil {
		targetType = sc.em.resolveType(e.Type)
	}
	switch e.Kind {
	case ir.ExprConst:
		return sc.emitConst(e, targetType)
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		if pyName, ok := sc.vars[e.Name]; ok {
			return pyName
		}
		if fd := sc.em.prog.LookupFunc(e.Name); fd != nil {
			return fd.Name
		}
		sc.em.diags.Add(ir.NewDiag(ir.ErrScope, e.Span, "unbound variable %q in emitpy", e.Name))
		return "None"
	case ir.ExprDrop:
		if e.Value != nil {
			_ = sc.emitExpr(e.Value, nil)
		}
		return "None"
	case ir.ExprLet:
		vt := sc.em.letBindType(sc.types, e)
		val := sc.emitExpr(e.Value, vt)
		if e.Body == nil {
			if e.Name != "" {
				pn := sc.bindVar(e.Name, vt)
				sc.line("%s = %s", pn, val)
			}
			return "None"
		}
		pv, pt := sc.pushScope()
		if e.Name != "" {
			pn := sc.bindVar(e.Name, vt)
			sc.line("%s = %s", pn, val)
		}
		res := sc.emitExpr(e.Body, targetType)
		sc.popScope(pv, pt)
		return res
	case ir.ExprBlock:
		pv, pt := sc.pushScope()
		sc.emitStmts(e.Stmts)
		var res string
		if e.Body != nil {
			res = sc.emitExpr(e.Body, targetType)
		} else if e.Value != nil {
			res = sc.emitExpr(e.Value, targetType)
		} else {
			res = "None"
		}
		sc.popScope(pv, pt)
		return res
	case ir.ExprIf:
		cond := sc.emitExpr(e.Cond, ir.TBool())
		res := sc.em.nextTemp("if")
		sc.line("if %s:", cond)
		sc.indent++
		tVal := sc.emitExpr(e.Then, targetType)
		sc.line("%s = %s", res, tVal)
		sc.indent--
		sc.line("else:")
		sc.indent++
		if e.Else != nil {
			eVal := sc.emitExpr(e.Else, targetType)
			sc.line("%s = %s", res, eVal)
		} else {
			sc.line("%s = None", res)
		}
		sc.indent--
		return res
	case ir.ExprMatch:
		return sc.emitMatchExpr(e, targetType)
	case ir.ExprReturn:
		val := sc.emitExpr(e.Value, sc.retType)
		sc.line("return %s", val)
		return "None"
	case ir.ExprTuple:
		els := make([]string, len(e.Args))
		for i, a := range e.Args {
			var elH *ir.Type
			if targetType != nil && targetType.Kind == ir.TypeTuple && i < len(targetType.Elems) {
				elH = targetType.Elems[i]
			}
			els[i] = sc.emitExpr(a, elH)
		}
		tmp := sc.em.nextTemp("tup")
		if len(els) == 1 {
			sc.line("%s = (%s,)", tmp, els[0])
		} else {
			sc.line("%s = (%s)", tmp, strings.Join(els, ", "))
		}
		return tmp
	case ir.ExprTupleIndex:
		tgt := sc.emitExpr(e.Target, nil)
		return fmt.Sprintf("%s[%d]", tgt, e.Index)
	case ir.ExprRecord:
		rt := targetType
		if rt == nil || rt.Kind != ir.TypeRecord {
			rt = sc.em.resolveType(ir.TNamed(e.TypeName))
		}
		rname := e.TypeName
		if rname == "" && rt != nil {
			rname = rt.Name
		}
		fmap := map[string]*ir.Type{}
		if rt != nil && rt.Kind == ir.TypeRecord {
			for _, f := range rt.Fields {
				fmap[f.Name] = f.Type
			}
		}
		useDict := rname == "" || sc.em.prog.LookupType(rname) == nil
		parts := make([]string, len(e.Fields))
		for i, f := range e.Fields {
			fv := sc.emitExpr(f.Value, fmap[f.Name])
			if useDict {
				parts[i] = fmt.Sprintf("%s: %s", pyQuote(f.Name), fv)
			} else {
				parts[i] = fmt.Sprintf("%s=%s", f.Name, fv)
			}
		}
		tmp := sc.em.nextTemp("rec")
		if useDict {
			sc.line("%s = {%s}", tmp, strings.Join(parts, ", "))
		} else {
			sc.line("%s = %s(%s)", tmp, rname, strings.Join(parts, ", "))
		}
		return tmp
	case ir.ExprRecordUpdate:
		base := sc.emitExpr(e.Target, targetType)
		rt := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Target))
		fmap := map[string]*ir.Type{}
		if rt != nil && rt.Kind == ir.TypeRecord {
			for _, f := range rt.Fields {
				fmap[f.Name] = f.Type
			}
		}
		parts := make([]string, len(e.Fields))
		for i, f := range e.Fields {
			fv := sc.emitExpr(f.Value, fmap[f.Name])
			parts[i] = fmt.Sprintf("%s=%s", f.Name, fv)
		}
		tmp := sc.em.nextTemp("recu")
		sc.line("%s = _fari_record_update(%s, %s)", tmp, base, strings.Join(parts, ", "))
		return tmp
	case ir.ExprField:
		tgt := sc.emitExpr(e.Target, nil)
		return fmt.Sprintf("_fari_field(%s, %s)", tgt, pyQuote(e.Field))
	case ir.ExprChoice:
		ct := sc.em.resolveType(ir.TNamed(e.TypeName))
		if ct == nil || ct.Kind != ir.TypeChoice {
			ct = targetType
		}
		cname := e.TypeName
		if cname == "" && ct != nil {
			cname = ct.Name
		}
		var vfields []ir.FieldDecl
		fmap := map[string]*ir.Type{}
		if ct != nil && ct.Kind == ir.TypeChoice {
			for _, v := range ct.Variants {
				if v.Name == e.Variant {
					vfields = v.Fields
					for _, f := range v.Fields {
						fmap[f.Name] = f.Type
					}
					break
				}
			}
		}
		var args []string
		if len(e.Fields) > 0 {
			for _, f := range e.Fields {
				args = append(args, fmt.Sprintf("%s=%s", f.Name, sc.emitExpr(f.Value, fmap[f.Name])))
			}
		} else if len(e.Args) > 0 {
			for i, a := range e.Args {
				var ft *ir.Type
				if i < len(vfields) {
					ft = vfields[i].Type
				}
				args = append(args, sc.emitExpr(a, ft))
			}
		}
		tmp := sc.em.nextTemp("ch")
		cls := choiceVariantClass(cname, e.Variant)
		sc.line("%s = %s(%s)", tmp, cls, strings.Join(args, ", "))
		return tmp
	case ir.ExprOptionSome:
		var eh *ir.Type
		if targetType != nil && targetType.Kind == ir.TypeOption {
			eh = targetType.Elem
		}
		return fmt.Sprintf("_fari_some(%s)", sc.emitExpr(e.Value, eh))
	case ir.ExprOptionNone:
		return "_fari_none()"
	case ir.ExprOptionIsSome:
		tgt := e.Target
		if tgt == nil {
			tgt = e.Value
		}
		return fmt.Sprintf("isinstance(%s, FariSome)", sc.emitExpr(tgt, nil))
	case ir.ExprOptionUnwrapOr:
		eh := targetType
		if eh == nil {
			if ot := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Target)); ot != nil && ot.Kind == ir.TypeOption {
				eh = ot.Elem
			}
		}
		var optHint *ir.Type
		if eh != nil {
			optHint = ir.TOption(eh)
		}
		optT := sc.emitExpr(e.Target, optHint)
		tmp := sc.em.nextTemp("uwo")
		sc.line("if isinstance(%s, FariSome):", optT)
		sc.indent++
		sc.line("%s = %s.value", tmp, optT)
		sc.indent--
		sc.line("else:")
		sc.indent++
		sc.line("%s = %s", tmp, sc.emitExpr(e.Value, eh))
		sc.indent--
		return tmp
	case ir.ExprResultOk:
		var eh *ir.Type
		if targetType != nil && targetType.Kind == ir.TypeResult {
			eh = targetType.Elem
		}
		return fmt.Sprintf("_fari_ok(%s)", sc.emitExpr(e.Value, eh))
	case ir.ExprResultErr:
		var eh *ir.Type
		if targetType != nil && targetType.Kind == ir.TypeResult {
			eh = targetType.Err
		}
		return fmt.Sprintf("_fari_err(%s)", sc.emitExpr(e.Value, eh))
	case ir.ExprPropagate:
		v := sc.emitExpr(e.Value, nil)
		return fmt.Sprintf("_fari_prop(%s)", v)
	case ir.ExprJsonLit:
		return sc.emitJsonLit(e)
	case ir.ExprJsonOp:
		return sc.emitJsonOp(e, targetType)
	case ir.ExprUnary:
		return sc.emitUnary(e, targetType)
	case ir.ExprBinary:
		return sc.emitBinary(e, targetType)
	case ir.ExprCast:
		return sc.emitCast(e, targetType)
	case ir.ExprFold:
		return sc.emitFold(e, targetType)
	case ir.ExprFoldContinue, ir.ExprFoldBreak:
		return sc.emitFoldControl(e)
	case ir.ExprRepeat:
		return sc.emitRepeatExpr(e, targetType)
	case ir.ExprBreak, ir.ExprContinue:
		return sc.emitLoopControl(e)
	case ir.ExprSeqLit:
		var eh *ir.Type
		if targetType != nil && targetType.Kind == ir.TypeSeq {
			eh = targetType.Elem
		}
		els := make([]string, len(e.Args))
		for i, a := range e.Args {
			els[i] = sc.emitExpr(a, eh)
		}
		tmp := sc.em.nextTemp("seq")
		sc.line("%s = [%s]", tmp, strings.Join(els, ", "))
		return tmp
	case ir.ExprCollectionOp:
		return sc.emitCollOp(e, targetType)
	case ir.ExprStringOp:
		return sc.emitStringOp(e, targetType)
	case ir.ExprBytesOp:
		return sc.emitBytesOp(e, targetType)
	case ir.ExprRegexOp:
		return sc.emitRegexOp(e, targetType)
	case ir.ExprTimeOp:
		return sc.emitTimeOp(e, targetType)
	case ir.ExprCall:
		fd := sc.em.prog.LookupFunc(e.Name)
		args := make([]string, len(e.Args))
		for i, a := range e.Args {
			var ph *ir.Type
			if fd != nil && i < len(fd.Params) {
				ph = fd.Params[i].Type
			}
			args[i] = sc.emitExpr(a, ph)
		}
		tmp := sc.em.nextTemp("call")
		sc.line("%s = %s(%s)", tmp, e.Name, strings.Join(args, ", "))
		return tmp
	case ir.ExprMakeClosure:
		info, ok := sc.em.closureByID[e]
		if !ok {
			sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "unregistered closure in emitpy"))
			return "None"
		}
		capParts := make([]string, len(e.Captures))
		for i, cb := range e.Captures {
			capParts[i] = fmt.Sprintf("%s: %s", pyQuote(cb.Name), sc.emitExpr(cb.Value, cb.Type))
		}
		tmp := sc.em.nextTemp("cl")
		sc.line("%s = FariClosure(id=%s, tag=%s, env={%s})",
			tmp, pyQuote(info.id), pyQuote(info.tag), strings.Join(capParts, ", "))
		return tmp
	case ir.ExprCallClosure:
		clExpr := sc.emitExpr(e.Target, nil)
		ct := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Target))
		args := []string{clExpr}
		for i, a := range e.Args {
			var ph *ir.Type
			if ct != nil && ct.Kind == ir.TypeClosure && i < len(ct.Params) {
				ph = ct.Params[i]
			}
			args = append(args, sc.emitExpr(a, ph))
		}
		tmp := sc.em.nextTemp("ccall")
		sc.line("%s = _fari_call_closure(%s)", tmp, strings.Join(args, ", "))
		return tmp
	default:
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "expression kind %q is not admitted for Python", e.Kind).WithTarget(string(caps.TargetPython)))
		return "None"
	}
}

func (sc *fnScope) emitStmts(stmts []*ir.Stmt) {
	if len(stmts) == 0 {
		sc.line("pass")
		return
	}
	for _, st := range stmts {
		if st == nil {
			continue
		}
		switch st.Kind {
		case ir.StmtLet:
			vt := st.Type
			if vt == nil {
				vt = sc.em.inferExpr(sc.types, st.Value)
			}
			val := sc.emitExpr(st.Value, vt)
			pn := sc.bindVar(st.Name, vt)
			sc.line("%s = %s", pn, val)
		case ir.StmtAssign:
			vt := sc.types[st.Name]
			valExpr := st.Expr
			if valExpr == nil {
				valExpr = st.Value
			}
			val := sc.emitExpr(valExpr, vt)
			pn, ok := sc.vars[st.Name]
			if !ok {
				sc.em.diags.Add(ir.NewDiag(ir.ErrScope, st.Span, "assign to unbound var %q", st.Name))
				continue
			}
			sc.line("%s = %s", pn, val)
		case ir.StmtExpr:
			e := st.Expr
			if e == nil {
				e = st.Value
			}
			v := sc.emitExpr(e, nil)
			sc.line("_ = %s", v)
		case ir.StmtReturn:
			e := st.Value
			if e == nil {
				e = st.Expr
			}
			v := sc.emitExpr(e, sc.retType)
			sc.line("return %s", v)
		case ir.StmtIf:
			cond := sc.emitExpr(st.Cond, ir.TBool())
			sc.line("if %s:", cond)
			sc.indent++
			pv, pt := sc.pushScope()
			sc.emitStmts(st.Then)
			sc.popScope(pv, pt)
			sc.indent--
			if len(st.Else) > 0 {
				sc.line("else:")
				sc.indent++
				pv, pt := sc.pushScope()
				sc.emitStmts(st.Else)
				sc.popScope(pv, pt)
				sc.indent--
			}
		case ir.StmtMatch:
			sc.emitMatchStmt(st)
		case ir.StmtRepeat:
			lbl := sc.em.nextLabel("srep")
			max := st.MaxIters
			if max == 0 {
				max = sc.em.prog.Profile.MaxLoopSteps
			}
			sc.loopStack = append(sc.loopStack, &loopFrame{pyLabel: lbl, fariName: st.Label})
			iterVar := sc.em.nextTemp("it")
			sc.line("for %s in range(%d):", iterVar, max)
			sc.indent++
			sc.line("try:")
			sc.indent++
			pv, pt := sc.pushScope()
			sc.emitStmts(st.Body)
			sc.popScope(pv, pt)
			sc.indent--
			sc.line("except _FariLoopSignal as _sig:")
			sc.indent++
			sc.line("if _sig.label != %s: raise", pyQuote(lbl))
			sc.line("if _sig.is_break: break")
			sc.line("continue")
			sc.indent--
			sc.indent--
			sc.loopStack = sc.loopStack[:len(sc.loopStack)-1]
		case ir.StmtBreak:
			frame := sc.findLoop(st.Label)
			if frame == nil {
				sc.line("break")
			} else if len(sc.loopStack) > 0 && sc.loopStack[len(sc.loopStack)-1] == frame {
				sc.line("break")
			} else {
				sc.line("raise _FariLoopSignal(%s, True)", pyQuote(frame.pyLabel))
			}
		case ir.StmtContinue:
			frame := sc.findLoop(st.Label)
			if frame == nil {
				sc.line("continue")
			} else if len(sc.loopStack) > 0 && sc.loopStack[len(sc.loopStack)-1] == frame {
				sc.line("continue")
			} else {
				sc.line("raise _FariLoopSignal(%s, False)", pyQuote(frame.pyLabel))
			}
		default:
			sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, st.Span, "statement kind %q is not admitted for Python", st.Kind).WithTarget(string(caps.TargetPython)))
		}
	}
}
