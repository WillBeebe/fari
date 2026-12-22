package emitjs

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
	jsLabel  string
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

type schemaEntry struct {
	id      string
	rawJSON string
}

type emitter struct {
	prog         *ir.Program
	verify       *ir.VerifyResult
	opts         Options
	diags        ir.DiagList
	tempCounter  int
	labelCount   int
	closures     []*closureInfo
	closureByID  map[*ir.Expr]*closureInfo
	schemaByJSON map[string]string
	schemaList   []schemaEntry
}

func newEmitter(prog *ir.Program, vr *ir.VerifyResult, opts Options) *emitter {
	return &emitter{
		prog:         prog,
		verify:       vr,
		opts:         opts,
		closureByID:  make(map[*ir.Expr]*closureInfo),
		schemaByJSON: make(map[string]string),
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
			if tSeq.Kind == ir.TypeMap {
				elemT = ir.TTuple(tSeq.Key, tSeq.Elem)
			} else {
				elemT = tSeq.Elem
			}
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
	em         *emitter
	buf        *bytes.Buffer
	indent     int
	vars       map[string]string
	types      map[string]*ir.Type
	usedJS     map[string]int
	loopStack  []*loopFrame
	retType    *ir.Type
	terminated bool
}

func newFnScope(em *emitter, buf *bytes.Buffer, retType *ir.Type) *fnScope {
	used := map[string]int{
		"Boolean": 1, "BigInt": 1, "Number": 1, "String": 1, "Array": 1,
		"Object": 1, "Uint8Array": 1, "RegExp": 1, "Math": 1, "JSON": 1,
		"Map": 1, "Set": 1, "Error": 1, "DataView": 1, "ArrayBuffer": 1,
		"FariRuntimeError": 1, "Infinity": 1, "NaN": 1, "undefined": 1,
	}
	if em != nil && em.prog != nil {
		for _, fn := range em.prog.Functions {
			used[fn.Name] = 1
		}
		for _, cl := range em.closures {
			used[cl.fnName] = 1
		}
	}
	return &fnScope{
		em:      em,
		buf:     buf,
		indent:  1,
		vars:    make(map[string]string),
		types:   make(map[string]*ir.Type),
		usedJS:  used,
		retType: retType,
	}
}

func (sc *fnScope) line(format string, args ...any) {
	sc.buf.WriteString(strings.Repeat("  ", sc.indent))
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
	if !isValidJSIdent(base) {
		base = "_v_" + cleanIdent(fariName)
	}
	jsName := base
	for {
		if _, taken := sc.usedJS[jsName]; !taken && isValidJSIdent(jsName) {
			break
		}
		sc.usedJS[base]++
		jsName = fmt.Sprintf("%s_%d", base, sc.usedJS[base])
	}
	sc.usedJS[jsName] = 1
	sc.vars[fariName] = jsName
	if typ != nil {
		sc.types[fariName] = typ
	}
	return jsName
}

func (em *emitter) emitClosures(buf *bytes.Buffer) {
	for _, cl := range em.closures {
		params := make([]string, 0, len(cl.params)+1)
		params = append(params, "_env")
		sc := newFnScope(em, buf, cl.retType)
		sc.usedJS["_env"] = 1
		for _, p := range cl.params {
			pn := sc.bindVar(p.Name, p.Type)
			params = append(params, pn)
		}
		fmt.Fprintf(buf, "function %s(%s) {\n", cl.fnName, strings.Join(params, ", "))
		for _, capb := range cl.captures {
			ct := capb.Type
			if ct == nil {
				ct = cl.env[capb.Name]
			}
			cn := sc.bindVar(capb.Name, ct)
			sc.line("const %s = %s;", cn, propAccess("_env", capb.Name))
		}
		useProp := exprUsesPropagate(cl.body)
		if useProp {
			sc.line("try {")
			sc.indent++
		}
		resExpr := sc.emitExpr(cl.body, cl.retType)
		if !sc.terminated {
			sc.line("return %s;", resExpr)
		}
		if useProp {
			sc.indent--
			sc.terminated = false
			sc.line("} catch (_p) {")
			sc.indent++
			sc.line("if (_p instanceof _FariPropagate) return _fariErr(_p.error);")
			sc.line("throw _p;")
			sc.indent--
			sc.line("}")
		}
		buf.WriteString("}\n\n")
	}

	buf.WriteString("function _fariCallClosure(cl, ...args) {\n")
	buf.WriteString("  if (!cl || !cl.__closure) _fariFail(\"F5-TYPE\", \"expected closure\");\n")
	if len(em.closures) > 0 {
		buf.WriteString("  switch (cl.id) {\n")
		for _, cl := range em.closures {
			fmt.Fprintf(buf, "    case %s: return %s(cl.env, ...args);\n", jsQuote(cl.id), cl.fnName)
		}
		buf.WriteString("  }\n")
	}
	buf.WriteString("  _fariFail(\"F5-TARGET\", \"unknown closure id \" + cl.id);\n")
	buf.WriteString("}\n\n")
}

func (em *emitter) emitFunction(buf *bytes.Buffer, fn *ir.FuncDecl) {
	if !isValidJSIdent(fn.Name) {
		em.diags.Add(ir.NewDiag(ir.ErrTarget, fn.Span, "function name %q is not a valid JS identifier", fn.Name).WithTarget(string(caps.TargetJSESM)))
		return
	}
	sc := newFnScope(em, buf, fn.Return)
	sc.usedJS[fn.Name] = 1
	pJS := make([]string, len(fn.Params))
	for i, p := range fn.Params {
		pJS[i] = sc.bindVar(p.Name, p.Type)
	}
	exportKw := ""
	if fn.Export {
		exportKw = "export "
	}
	if em.opts.SourceComments && fn.Span.File != "" {
		fmt.Fprintf(buf, "// %s:%d:%d\n", fn.Span.File, fn.Span.Start.Line, fn.Span.Start.Col)
	}
	fmt.Fprintf(buf, "%sfunction %s(%s) {\n", exportKw, fn.Name, strings.Join(pJS, ", "))
	if fn.Export {
		for i, p := range fn.Params {
			sc.emitParamBoundCheck(pJS[i], p.Type, p.Name)
		}
	}
	useProp := exprUsesPropagate(fn.Body)
	if useProp {
		sc.line("try {")
		sc.indent++
	}
	resExpr := sc.emitExpr(fn.Body, fn.Return)
	if !sc.terminated {
		sc.line("return %s;", resExpr)
	}
	if useProp {
		sc.indent--
		sc.terminated = false
		sc.line("} catch (_p) {")
		sc.indent++
		sc.line("if (_p instanceof _FariPropagate) return _fariErr(_p.error);")
		sc.line("throw _p;")
		sc.indent--
		sc.line("}")
	}
	buf.WriteString("}\n\n")
}

func (sc *fnScope) emitParamBoundCheck(jsExpr string, t *ir.Type, name string) {
	if t == nil {
		return
	}
	sch := sc.em.schemaRef(t)
	sc.line("%s = _fariValidate(%s, %s, %s);", jsExpr, sch, jsExpr, jsQuote(name))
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
			return ir.TFloat64(em.effectiveFloatPolicy(nil))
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
	case ir.ExprJsonLit:
		if e.JsonKind == ir.JsonMissing {
			return ir.TJsonPresence(ir.TJsonValue(32, 1024))
		}
		return ir.TJsonValue(32, 1024)
	case ir.ExprUnary:
		if e.UnaryOp == ir.OpNot || e.UnaryOp == ir.OpFloatIsNaN || e.UnaryOp == ir.OpFloatIsInf {
			return ir.TBool()
		}
		return em.inferExpr(env, unaryOperand(e))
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
	case ir.ExprRecord, ir.ExprChoice:
		if e.TypeName != "" {
			return em.resolveType(ir.TNamed(e.TypeName))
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
	case ir.ExprOptionNone:
		return ir.TOption(ir.TUnit())
	case ir.ExprOptionIsSome:
		return ir.TBool()
	case ir.ExprOptionUnwrapOr:
		if ot := em.resolveType(em.inferExpr(env, e.Target)); ot != nil && ot.Kind == ir.TypeOption {
			return em.resolveType(ot.Elem)
		}
		return em.inferExpr(env, e.Value)
	case ir.ExprResultOk:
		if vt := em.inferExpr(env, e.Value); vt != nil {
			return ir.TResult(vt, ir.TUnit())
		}
	case ir.ExprResultErr:
		if vt := em.inferExpr(env, e.Value); vt != nil {
			return ir.TResult(ir.TUnit(), vt)
		}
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
		if e.Else == nil {
			return ir.TUnit()
		}
		tt := em.inferExpr(env, e.Then)
		rtt := em.resolveType(tt)
		if tt == nil || (rtt != nil && rtt.Kind == ir.TypeNever) {
			return em.inferExpr(env, e.Else)
		}
		return tt
	case ir.ExprReturn:
		return ir.TNever()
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
		if stmtsAlwaysTransferControl(e.Stmts) {
			return ir.TNever()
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
	case ir.ExprFoldContinue, ir.ExprFoldBreak, ir.ExprBreak, ir.ExprContinue:
		return ir.TNever()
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
	case ir.ExprSeqLit:
		var elemT *ir.Type
		for _, a := range e.Args {
			at := em.inferExpr(env, a)
			rat := em.resolveType(at)
			if rat != nil && rat.Kind != ir.TypeNever {
				elemT = at
				break
			}
			if elemT == nil && at != nil {
				elemT = at
			}
		}
		if elemT != nil {
			return ir.TSeq(elemT, 0, e.Capacity)
		}
	case ir.ExprCollectionOp:
		tt := em.resolveType(em.inferExpr(env, e.Target))
		switch e.CollOp {
		case ir.CollSeqLen, ir.CollMapLen, ir.CollSetLen, ir.CollQueueLen, ir.CollPQueueLen, ir.CollArenaLen:
			return ir.TUInt64()
		case ir.CollMapHas, ir.CollSetHas:
			return ir.TBool()
		case ir.CollSeqGet, ir.CollMapGet, ir.CollArenaGet, ir.CollQueuePeek, ir.CollPQueuePeek:
			if tt != nil {
				return ir.TOption(tt.Elem)
			}
		case ir.CollQueuePop, ir.CollPQueuePop:
			if tt != nil {
				return ir.TTuple(ir.TOption(tt.Elem), tt)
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
		case ir.CollSeqFilter, ir.CollSeqSort, ir.CollSeqSlice, ir.CollSeqAppend, ir.CollSeqConcat,
			ir.CollSeqReverse, ir.CollSeqDistinct,
			ir.CollMapPut, ir.CollMapDelete, ir.CollSetAdd, ir.CollSetRemove, ir.CollSetUnion, ir.CollSetIntersect, ir.CollSetDiff,
			ir.CollQueuePush, ir.CollPQueuePush:
			if tt != nil {
				return tt
			}
		case ir.CollSeqPartition:
			if tt != nil {
				return ir.TTuple(ir.TSeq(tt.Elem, 0, tt.Max), ir.TSeq(tt.Elem, 0, tt.Max))
			}
		case ir.CollSeqMap:
			if tt != nil {
				var outElem *ir.Type
				if e.Closure != nil {
					if ct := em.resolveType(em.inferExpr(env, e.Closure)); ct != nil && ct.Kind == ir.TypeClosure {
						outElem = ct.Return
					}
				} else if e.KeyFn != nil {
					if kt := em.resolveType(em.inferExpr(env, e.KeyFn)); kt != nil && kt.Kind == ir.TypeClosure {
						outElem = kt.Return
					} else if e.KeyFn.Kind == ir.ExprVar {
						if fd := em.prog.LookupFunc(e.KeyFn.Name); fd != nil {
							outElem = fd.Return
						}
					}
				} else if e.Name != "" {
					if fd := em.prog.LookupFunc(e.Name); fd != nil {
						outElem = fd.Return
					}
				}
				if outElem != nil {
					return ir.TSeq(outElem, tt.Min, tt.Max)
				}
			}
		case ir.CollSeqZip:
			if tt != nil && len(e.Args) > 0 {
				if at := em.resolveType(em.inferExpr(env, e.Args[0])); at != nil && at.Kind == ir.TypeSeq {
					return ir.TSeq(ir.TTuple(tt.Elem, at.Elem), 0, tt.Max)
				}
			}
		}
	case ir.ExprJsonOp:
		switch e.JsonOp {
		case ir.JsonEncode:
			return ir.TResult(ir.TUtf8(0, 4096), ir.TUnit())
		case ir.JsonDecode:
			if len(e.TypeArgs) > 0 && e.TypeArgs[0] != nil {
				return em.resolveType(ir.TResult(e.TypeArgs[0], ir.TUnit()))
			}
		case ir.JsonPresenceOf, ir.JsonGetField:
			inp := e.Target
			if inp == nil {
				inp = e.Value
			}
			if inp == nil && len(e.Args) > 0 {
				inp = e.Args[0]
			}
			if r0 := em.resolveType(em.inferExpr(env, inp)); r0 != nil && r0.Kind == ir.TypeJsonValue {
				return ir.TJsonPresence(ir.TJsonValue(r0.MaxDepth, r0.Max))
			}
			return ir.TJsonPresence(ir.TJsonValue(32, 1024))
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
		case ir.StrSplit:
			return ir.TSeq(ir.TUtf8(0, 0), 0, e.Capacity)
		case ir.StrFromBytes:
			return ir.TResult(ir.TUtf8(0, 0), ir.TUnit())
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
		case ir.BytesHexDecode:
			return ir.TResult(ir.TBytes(0, 0), ir.TUnit())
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
		case ir.TimeAdd, ir.TimeSub, ir.TimeDiff:
			t0 := em.resolveType(em.inferExpr(env, opAtExpr(e, 0)))
			t1 := em.resolveType(em.inferExpr(env, opAtExpr(e, 1)))
			u := ir.TimeMS
			if t0 != nil && t0.Unit != "" {
				u = t0.Unit
			}
			if e.TimeOp == ir.TimeDiff || (e.TimeOp == ir.TimeSub && t1 != nil && t1.Kind == ir.TypeTimestamp) {
				return ir.TDuration(u)
			}
			return ir.TTimestamp(u)
		case ir.TimeFromUnixMS:
			u := e.TimeUnit
			if u == "" {
				u = ir.TimeMS
			}
			return ir.TTimestamp(u)
		case ir.DurationAdd, ir.DurationSub, ir.DurationMul:
			t0 := em.resolveType(em.inferExpr(env, opAtExpr(e, 0)))
			u := ir.TimeMS
			if t0 != nil && t0.Unit != "" {
				u = t0.Unit
			}
			return ir.TDuration(u)
		case ir.DurationDiv:
			t0 := em.resolveType(em.inferExpr(env, opAtExpr(e, 0)))
			t1 := em.resolveType(em.inferExpr(env, opAtExpr(e, 1)))
			if t1 != nil && t1.Kind == ir.TypeDuration {
				return ir.TInt64()
			}
			u := ir.TimeMS
			if t0 != nil && t0.Unit != "" {
				u = t0.Unit
			}
			return ir.TDuration(u)
		case ir.DurationFromUnit:
			u := e.TimeUnit
			if u == "" {
				u = ir.TimeMS
			}
			return ir.TDuration(u)
		}
	case ir.ExprMatch:
		scrut := e.Target
		if scrut == nil {
			scrut = e.Value
		}
		scrutT := em.inferExpr(env, scrut)
		for _, arm := range e.Arms {
			armEnv := cloneEnv(env)
			em.bindPatternTypes(arm.Pattern, scrutT, armEnv)
			at := em.inferExpr(armEnv, arm.Body)
			rat := em.resolveType(at)
			if at != nil && (rat == nil || rat.Kind != ir.TypeNever) {
				return at
			}
		}
		if len(e.Arms) > 0 {
			return ir.TNever()
		}
	}
	return nil
}

func opAtExpr(e *ir.Expr, idx int) *ir.Expr {
	var all []*ir.Expr
	if e.Target != nil {
		all = append(all, e.Target)
	}
	if e.Value != nil {
		all = append(all, e.Value)
	}
	all = append(all, e.Args...)
	if idx >= 0 && idx < len(all) {
		return all[idx]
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

func (sc *fnScope) emitExpr(e *ir.Expr, hint *ir.Type) string {
	if e == nil || sc.terminated {
		return "null"
	}
	targetType := sc.em.resolveType(hint)
	if e.Type != nil {
		targetType = sc.em.resolveType(e.Type)
	}
	switch e.Kind {
	case ir.ExprConst:
		return sc.emitConst(e, targetType)
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		if jsName, ok := sc.vars[e.Name]; ok {
			return jsName
		}
		if fd := sc.em.prog.LookupFunc(e.Name); fd != nil {
			return fd.Name
		}
		sc.em.diags.Add(ir.NewDiag(ir.ErrScope, e.Span, "unbound variable %q in emitjs", e.Name))
		return "undefined"
	case ir.ExprDrop:
		if e.Value != nil {
			_ = sc.emitExpr(e.Value, nil)
		}
		return "null"
	case ir.ExprLet:
		vt := sc.em.letBindType(sc.types, e)
		val := sc.emitExpr(e.Value, vt)
		if sc.terminated {
			return "null"
		}
		if e.Body == nil {
			if e.Name != "" {
				jn := sc.bindVar(e.Name, vt)
				kw := "const"
				if e.Mutable {
					kw = "let"
				}
				sc.line("%s %s = %s;", kw, jn, val)
			}
			return "null"
		}
		pv, pt := sc.pushScope()
		if e.Name != "" {
			jn := sc.bindVar(e.Name, vt)
			kw := "const"
			if e.Mutable {
				kw = "let"
			}
			sc.line("%s %s = %s;", kw, jn, val)
		}
		res := sc.emitExpr(e.Body, targetType)
		sc.popScope(pv, pt)
		return res
	case ir.ExprBlock:
		pv, pt := sc.pushScope()
		sc.emitStmts(e.Stmts)
		res := "null"
		if !sc.terminated {
			if e.Body != nil {
				res = sc.emitExpr(e.Body, targetType)
			} else if e.Value != nil {
				res = sc.emitExpr(e.Value, targetType)
			}
		}
		sc.popScope(pv, pt)
		return res
	case ir.ExprIf:
		cond := sc.emitExpr(e.Cond, ir.TBool())
		if sc.terminated {
			return "null"
		}
		res := sc.em.nextTemp("if")
		sc.line("let %s;", res)
		sc.line("if (%s) {", cond)
		sc.indent++
		tVal := sc.emitExpr(e.Then, targetType)
		tTerm := sc.terminated
		if !tTerm {
			sc.line("%s = %s;", res, tVal)
		}
		sc.indent--
		sc.line("} else {")
		sc.indent++
		sc.terminated = false
		var eTerm bool
		if e.Else != nil {
			eVal := sc.emitExpr(e.Else, targetType)
			eTerm = sc.terminated
			if !eTerm {
				sc.line("%s = %s;", res, eVal)
			}
		} else {
			sc.line("%s = null;", res)
		}
		sc.indent--
		sc.line("}")
		sc.terminated = tTerm && eTerm
		return res
	case ir.ExprMatch:
		return sc.emitMatchExpr(e, targetType)
	case ir.ExprReturn:
		val := sc.emitExpr(e.Value, sc.retType)
		if !sc.terminated {
			sc.line("return %s;", val)
			sc.terminated = true
		}
		return "null"
	case ir.ExprTuple:
		els := make([]string, len(e.Args))
		for i, a := range e.Args {
			var elH *ir.Type
			if targetType != nil && targetType.Kind == ir.TypeTuple && i < len(targetType.Elems) {
				elH = targetType.Elems[i]
			}
			if i < len(e.Args)-1 {
				els[i] = sc.emitOperand(a, elH)
			} else {
				els[i] = sc.emitExpr(a, elH)
			}
			if sc.terminated {
				return "null"
			}
		}
		tmp := sc.em.nextTemp("tup")
		sc.line("const %s = [%s];", tmp, strings.Join(els, ", "))
		return tmp
	case ir.ExprTupleIndex:
		tgt := sc.emitExpr(e.Target, nil)
		if sc.terminated {
			return "null"
		}
		return fmt.Sprintf("%s[%d]", tgt, e.Index)
	case ir.ExprRecord:
		parts := make([]string, len(e.Fields))
		rt := targetType
		if rt == nil {
			rt = sc.em.resolveType(ir.TNamed(e.TypeName))
		}
		fmap := map[string]*ir.Type{}
		if rt != nil && rt.Kind == ir.TypeRecord {
			for _, f := range rt.Fields {
				fmap[f.Name] = f.Type
			}
		}
		for i, f := range e.Fields {
			var fv string
			if i < len(e.Fields)-1 {
				fv = sc.emitOperand(f.Value, fmap[f.Name])
			} else {
				fv = sc.emitExpr(f.Value, fmap[f.Name])
			}
			if sc.terminated {
				return "null"
			}
			parts[i] = fmt.Sprintf("%s: %s", propKey(f.Name), fv)
		}
		tmp := sc.em.nextTemp("rec")
		sc.line("const %s = _fariBrand(\"record\", { %s });", tmp, strings.Join(parts, ", "))
		return tmp
	case ir.ExprRecordUpdate:
		base := sc.emitOperand(e.Target, targetType)
		if sc.terminated {
			return "null"
		}
		parts := []string{"..." + base}
		rt := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Target))
		fmap := map[string]*ir.Type{}
		if rt != nil && rt.Kind == ir.TypeRecord {
			for _, f := range rt.Fields {
				fmap[f.Name] = f.Type
			}
		}
		for i, f := range e.Fields {
			var fv string
			if i < len(e.Fields)-1 {
				fv = sc.emitOperand(f.Value, fmap[f.Name])
			} else {
				fv = sc.emitExpr(f.Value, fmap[f.Name])
			}
			if sc.terminated {
				return "null"
			}
			parts = append(parts, fmt.Sprintf("%s: %s", propKey(f.Name), fv))
		}
		tmp := sc.em.nextTemp("recu")
		sc.line("const %s = _fariBrand(\"record\", { %s });", tmp, strings.Join(parts, ", "))
		return tmp
	case ir.ExprField:
		tgt := sc.emitExpr(e.Target, nil)
		if sc.terminated {
			return "null"
		}
		return propAccess(tgt, e.Field)
	case ir.ExprChoice:
		ct := sc.em.resolveType(ir.TNamed(e.TypeName))
		if ct == nil || ct.Kind != ir.TypeChoice {
			ct = targetType
		}
		var tag uint32 = 1
		fmap := map[string]*ir.Type{}
		var vfields []ir.FieldDecl
		hasTagField := false
		if ct != nil && ct.Kind == ir.TypeChoice {
			for _, v := range ct.Variants {
				if v.Name == e.Variant {
					tag = v.Tag
					vfields = v.Fields
					for _, f := range v.Fields {
						fmap[f.Name] = f.Type
						if f.Name == "tag" {
							hasTagField = true
						}
					}
					break
				}
			}
		}
		for _, f := range e.Fields {
			if f.Name == "tag" {
				hasTagField = true
			}
		}
		var parts []string
		if !hasTagField {
			parts = append(parts, fmt.Sprintf("tag: %s", jsQuote(e.Variant)))
		}
		parts = append(parts, fmt.Sprintf("__tag: %d", tag))
		if len(e.Fields) > 0 {
			for i, f := range e.Fields {
				var fv string
				if i < len(e.Fields)-1 {
					fv = sc.emitOperand(f.Value, fmap[f.Name])
				} else {
					fv = sc.emitExpr(f.Value, fmap[f.Name])
				}
				if sc.terminated {
					return "null"
				}
				parts = append(parts, fmt.Sprintf("%s: %s", propKey(f.Name), fv))
			}
		} else if len(e.Args) > 0 {
			for i, a := range e.Args {
				fname := fmt.Sprintf("f%d", i)
				var ftype *ir.Type
				if i < len(vfields) {
					fname = vfields[i].Name
					ftype = vfields[i].Type
				}
				var fv string
				if i < len(e.Args)-1 {
					fv = sc.emitOperand(a, ftype)
				} else {
					fv = sc.emitExpr(a, ftype)
				}
				if sc.terminated {
					return "null"
				}
				parts = append(parts, fmt.Sprintf("%s: %s", propKey(fname), fv))
			}
		}
		tmp := sc.em.nextTemp("ch")
		sc.line("const %s = _fariChoiceBrand(%s, { %s });", tmp, jsQuote(e.Variant), strings.Join(parts, ", "))
		return tmp
	case ir.ExprOptionSome:
		var eh *ir.Type
		if targetType != nil && targetType.Kind == ir.TypeOption {
			eh = targetType.Elem
		}
		v := sc.emitExpr(e.Value, eh)
		if sc.terminated {
			return "null"
		}
		return fmt.Sprintf("_fariSome(%s)", v)
	case ir.ExprOptionNone:
		return "_fariNone()"
	case ir.ExprOptionIsSome:
		tgt := e.Target
		if tgt == nil {
			tgt = e.Value
		}
		ov := sc.emitOperand(tgt, nil)
		if sc.terminated {
			return "null"
		}
		return fmt.Sprintf("(%s && (_fariBrandOf(%s) === \"option\" || _fariBrandOf(%s) === undefined) && %s.tag === \"some\")", ov, ov, ov, ov)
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
		optT := sc.emitOperand(e.Target, optHint)
		if sc.terminated {
			return "null"
		}
		fb := sc.emitOperand(e.Value, eh)
		if sc.terminated {
			return "null"
		}
		tmp := sc.em.nextTemp("uwo")
		sc.line("let %s;", tmp)
		sc.line("if (%s && (_fariBrandOf(%s) === \"option\" || _fariBrandOf(%s) === undefined) && %s.tag === \"some\") {", optT, optT, optT, optT)
		sc.indent++
		sc.line("%s = %s.value;", tmp, optT)
		sc.indent--
		sc.line("} else {")
		sc.indent++
		sc.line("%s = %s;", tmp, fb)
		sc.indent--
		sc.line("}")
		return tmp
	case ir.ExprResultOk:
		var eh *ir.Type
		if targetType != nil && targetType.Kind == ir.TypeResult {
			eh = targetType.Elem
		}
		v := sc.emitExpr(e.Value, eh)
		if sc.terminated {
			return "null"
		}
		return fmt.Sprintf("_fariOk(%s)", v)
	case ir.ExprResultErr:
		var eh *ir.Type
		if targetType != nil && targetType.Kind == ir.TypeResult {
			eh = targetType.Err
		}
		v := sc.emitExpr(e.Value, eh)
		if sc.terminated {
			return "null"
		}
		return fmt.Sprintf("_fariErr(%s)", v)
	case ir.ExprPropagate:
		v := sc.emitExpr(e.Value, nil)
		if sc.terminated {
			return "null"
		}
		return fmt.Sprintf("_fariProp(%s)", v)
	case ir.ExprJsonLit:
		return sc.emitJsonLit(e, targetType)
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
			if i < len(e.Args)-1 {
				els[i] = sc.emitOperand(a, eh)
			} else {
				els[i] = sc.emitExpr(a, eh)
			}
			if sc.terminated {
				return "null"
			}
		}
		tmp := sc.em.nextTemp("seq")
		sc.line("const %s = [%s];", tmp, strings.Join(els, ", "))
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
			if i < len(e.Args)-1 {
				args[i] = sc.emitOperand(a, ph)
			} else {
				args[i] = sc.emitExpr(a, ph)
			}
			if sc.terminated {
				return "null"
			}
		}
		tmp := sc.em.nextTemp("call")
		sc.line("const %s = %s(%s);", tmp, e.Name, strings.Join(args, ", "))
		return tmp
	case ir.ExprMakeClosure:
		info, ok := sc.em.closureByID[e]
		if !ok {
			sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "unregistered closure in emitjs"))
			return "null"
		}
		capParts := make([]string, len(e.Captures))
		for i, cb := range e.Captures {
			var cv string
			if i < len(e.Captures)-1 {
				cv = sc.emitOperand(cb.Value, cb.Type)
			} else {
				cv = sc.emitExpr(cb.Value, cb.Type)
			}
			if sc.terminated {
				return "null"
			}
			capParts[i] = fmt.Sprintf("%s: %s", propKey(cb.Name), cv)
		}
		tmp := sc.em.nextTemp("cl")
		sc.line("const %s = _fariBrand(\"closure\", { __closure: true, id: %s, tag: %s, env: { %s } });",
			tmp, jsQuote(info.id), jsQuote(info.tag), strings.Join(capParts, ", "))
		return tmp
	case ir.ExprCallClosure:
		var clExpr string
		if len(e.Args) > 0 {
			clExpr = sc.emitOperand(e.Target, nil)
		} else {
			clExpr = sc.emitExpr(e.Target, nil)
		}
		if sc.terminated {
			return "null"
		}
		ct := sc.em.resolveType(sc.em.inferExpr(sc.types, e.Target))
		args := []string{clExpr}
		for i, a := range e.Args {
			var ph *ir.Type
			if ct != nil && ct.Kind == ir.TypeClosure && i < len(ct.Params) {
				ph = ct.Params[i]
			}
			var av string
			if i < len(e.Args)-1 {
				av = sc.emitOperand(a, ph)
			} else {
				av = sc.emitExpr(a, ph)
			}
			if sc.terminated {
				return "null"
			}
			args = append(args, av)
		}
		tmp := sc.em.nextTemp("ccall")
		sc.line("const %s = _fariCallClosure(%s);", tmp, strings.Join(args, ", "))
		return tmp
	default:
		sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, e.Span, "expression kind %q is not admitted for JS ESM", e.Kind).WithTarget(string(caps.TargetJSESM)))
		return "undefined"
	}
}

func (sc *fnScope) emitStmts(stmts []*ir.Stmt) {
	for _, st := range stmts {
		if st == nil || sc.terminated {
			continue
		}
		switch st.Kind {
		case ir.StmtLet:
			vt := st.Type
			if vt == nil {
				vt = sc.em.inferExpr(sc.types, st.Value)
			}
			val := sc.emitExpr(st.Value, vt)
			if sc.terminated {
				return
			}
			jn := sc.bindVar(st.Name, vt)
			kw := "const"
			if st.Mutable {
				kw = "let"
			}
			sc.line("%s %s = %s;", kw, jn, val)
		case ir.StmtAssign:
			vt := sc.types[st.Name]
			valExpr := st.Expr
			if valExpr == nil {
				valExpr = st.Value
			}
			val := sc.emitExpr(valExpr, vt)
			if sc.terminated {
				return
			}
			jn, ok := sc.vars[st.Name]
			if !ok {
				sc.em.diags.Add(ir.NewDiag(ir.ErrScope, st.Span, "assign to unbound var %q", st.Name))
				continue
			}
			sc.line("%s = %s;", jn, val)
		case ir.StmtExpr:
			e := st.Expr
			if e == nil {
				e = st.Value
			}
			v := sc.emitExpr(e, nil)
			if sc.terminated {
				return
			}
			sc.line("void (%s);", v)
		case ir.StmtReturn:
			e := st.Value
			if e == nil {
				e = st.Expr
			}
			v := sc.emitExpr(e, sc.retType)
			if !sc.terminated {
				sc.line("return %s;", v)
				sc.terminated = true
			}
			return
		case ir.StmtIf:
			cond := sc.emitExpr(st.Cond, ir.TBool())
			if sc.terminated {
				return
			}
			sc.line("if (%s) {", cond)
			sc.indent++
			pv, pt := sc.pushScope()
			sc.terminated = false
			sc.emitStmts(st.Then)
			tTerm := sc.terminated
			sc.popScope(pv, pt)
			sc.indent--
			var eTerm bool
			if len(st.Else) > 0 {
				sc.line("} else {")
				sc.indent++
				pv, pt := sc.pushScope()
				sc.terminated = false
				sc.emitStmts(st.Else)
				eTerm = sc.terminated
				sc.popScope(pv, pt)
				sc.indent--
			}
			sc.line("}")
			sc.terminated = len(st.Else) > 0 && tTerm && eTerm
		case ir.StmtMatch:
			sc.emitMatchStmt(st)
		case ir.StmtRepeat:
			lbl := sc.em.nextLabel("srep")
			max := st.MaxIters
			if max == 0 {
				max = sc.em.prog.Profile.MaxLoopSteps
			}
			sc.loopStack = append(sc.loopStack, &loopFrame{jsLabel: lbl, fariName: st.Label})
			iterVar := sc.em.nextTemp("it")
			sc.line("%s: for (let %s = 0n; %s < %dn; %s++) {", lbl, iterVar, iterVar, max, iterVar)
			sc.indent++
			pv, pt := sc.pushScope()
			sc.terminated = false
			sc.emitStmts(st.Body)
			sc.popScope(pv, pt)
			sc.indent--
			sc.line("}")
			sc.terminated = false
			sc.loopStack = sc.loopStack[:len(sc.loopStack)-1]
		case ir.StmtBreak:
			frame := sc.findLoop(st.Label)
			if frame == nil {
				sc.line("break;")
			} else {
				sc.line("break %s;", frame.jsLabel)
			}
			sc.terminated = true
			return
		case ir.StmtContinue:
			frame := sc.findLoop(st.Label)
			if frame == nil {
				sc.line("continue;")
			} else {
				sc.line("continue %s;", frame.jsLabel)
			}
			sc.terminated = true
			return
		default:
			sc.em.diags.Add(ir.NewDiag(ir.ErrTarget, st.Span, "statement kind %q is not admitted for JS ESM", st.Kind).WithTarget(string(caps.TargetJSESM)))
		}
	}
}
