package ui

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"strconv"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Value represents a typed runtime value evaluated from Fari 5 IR expressions.
// It serializes cleanly to deterministic JSON matching the JS runtime representation.
type Value struct {
	Kind    ValueKind        `json:"kind"`
	Bool    bool             `json:"bool,omitempty"`
	Int     int64            `json:"int,omitempty"`
	Uint    uint64           `json:"uint,omitempty"`
	Float   float64          `json:"float,omitempty"`
	Str     string           `json:"str,omitempty"`
	Bytes   []byte           `json:"bytes,omitempty"`
	Seq     []Value          `json:"seq,omitempty"`
	Map     map[string]Value `json:"map,omitempty"`
	Record  map[string]Value `json:"record,omitempty"`
	Variant string           `json:"variant,omitempty"`
	Tag     string           `json:"tag,omitempty"` // "some", "none", "ok", "err"
	Inner   *Value           `json:"inner,omitempty"`
	Closure *ClosureValue    `json:"-"`
}

// ValueKind identifies the runtime kind of a Value.
type ValueKind string

const (
	ValUnit    ValueKind = "unit"
	ValBool    ValueKind = "bool"
	ValInt     ValueKind = "int"
	ValUint    ValueKind = "uint"
	ValFloat   ValueKind = "float"
	ValStr     ValueKind = "str"
	ValBytes   ValueKind = "bytes"
	ValSeq     ValueKind = "seq"
	ValMap     ValueKind = "map"
	ValRecord  ValueKind = "record"
	ValChoice  ValueKind = "choice"
	ValOption  ValueKind = "option"
	ValResult  ValueKind = "result"
	ValClosure ValueKind = "closure"
)

// ClosureValue holds a defunctionalized runtime closure for pure collection ops.
type ClosureValue struct {
	Params   []ir.ParamDecl
	Body     *ir.Expr
	Captures map[string]Value
}

func VUnit() Value                     { return Value{Kind: ValUnit} }
func VBool(b bool) Value               { return Value{Kind: ValBool, Bool: b} }
func VInt(v int64) Value               { return Value{Kind: ValInt, Int: v} }
func VUint(v uint64) Value             { return Value{Kind: ValUint, Uint: v} }
func VFloat(v float64) Value           { return Value{Kind: ValFloat, Float: v} }
func VStr(s string) Value              { return Value{Kind: ValStr, Str: s} }
func VBytes(b []byte) Value            { return Value{Kind: ValBytes, Bytes: append([]byte(nil), b...)} }
func VSeq(elems ...Value) Value        { return Value{Kind: ValSeq, Seq: elems} }
func VRecord(m map[string]Value) Value { return Value{Kind: ValRecord, Record: m} }
func VMap(m map[string]Value) Value    { return Value{Kind: ValMap, Map: m} }
func VSome(v Value) Value              { c := v; return Value{Kind: ValOption, Tag: "some", Inner: &c} }
func VNone() Value                     { return Value{Kind: ValOption, Tag: "none"} }
func VOk(v Value) Value                { c := v; return Value{Kind: ValResult, Tag: "ok", Inner: &c} }
func VErr(v Value) Value               { c := v; return Value{Kind: ValResult, Tag: "err", Inner: &c} }

// Clone returns a deep copy of v.
func (v Value) Clone() Value {
	out := v
	if v.Bytes != nil {
		out.Bytes = append([]byte(nil), v.Bytes...)
	}
	if v.Seq != nil {
		out.Seq = make([]Value, len(v.Seq))
		for i := range v.Seq {
			out.Seq[i] = v.Seq[i].Clone()
		}
	}
	if v.Map != nil {
		out.Map = make(map[string]Value, len(v.Map))
		for k, val := range v.Map {
			out.Map[k] = val.Clone()
		}
	}
	if v.Record != nil {
		out.Record = make(map[string]Value, len(v.Record))
		for k, val := range v.Record {
			out.Record[k] = val.Clone()
		}
	}
	if v.Inner != nil {
		c := v.Inner.Clone()
		out.Inner = &c
	}
	return out
}

// String renders v as a human-readable string matching JS String(val) semantics.
func (v Value) String() string {
	switch v.Kind {
	case ValUnit:
		return ""
	case ValBool:
		if v.Bool {
			return "true"
		}
		return "false"
	case ValInt:
		return strconv.FormatInt(v.Int, 10)
	case ValUint:
		return strconv.FormatUint(v.Uint, 10)
	case ValFloat:
		return formatECMAFloat64(v.Float)
	case ValStr:
		return v.Str
	case ValBytes:
		return hex.EncodeToString(v.Bytes)
	case ValChoice:
		return v.Variant
	case ValOption:
		if v.Tag == "some" && v.Inner != nil {
			return v.Inner.String()
		}
		return ""
	case ValResult:
		if v.Inner != nil {
			return v.Inner.String()
		}
		return v.Tag
	default:
		b, _ := json.Marshal(v.ToPlain())
		return string(b)
	}
}

// ToPlain converts a typed Value into a canonical JSON-compatible plain Go value
// identical to the JS runtime's plain object representation.
func (v Value) ToPlain() any {
	switch v.Kind {
	case ValUnit:
		return nil
	case ValBool:
		return v.Bool
	case ValInt:
		return v.Int
	case ValUint:
		return int64(v.Uint)
	case ValFloat:
		return v.Float
	case ValStr:
		return v.Str
	case ValBytes:
		return hex.EncodeToString(v.Bytes)
	case ValSeq:
		arr := make([]any, len(v.Seq))
		for i, e := range v.Seq {
			arr[i] = e.ToPlain()
		}
		return arr
	case ValMap:
		m := make(map[string]any, len(v.Map))
		for k, val := range v.Map {
			m[k] = val.ToPlain()
		}
		return m
	case ValRecord:
		m := make(map[string]any, len(v.Record))
		for k, val := range v.Record {
			m[k] = val.ToPlain()
		}
		return m
	case ValChoice:
		m := map[string]any{"_variant": v.Variant}
		for k, val := range v.Record {
			m[k] = val.ToPlain()
		}
		return m
	case ValOption:
		if v.Tag == "some" && v.Inner != nil {
			return map[string]any{"_opt": "some", "value": v.Inner.ToPlain()}
		}
		return map[string]any{"_opt": "none"}
	case ValResult:
		if v.Tag == "ok" && v.Inner != nil {
			return map[string]any{"ok": v.Inner.ToPlain()}
		}
		if v.Inner != nil {
			return map[string]any{"err": v.Inner.ToPlain()}
		}
		return map[string]any{"err": nil}
	default:
		return nil
	}
}

// ValueFromPlain converts a plain JSON-decoded Go value into a typed Value.
func ValueFromPlain(x any) Value {
	switch t := x.(type) {
	case nil:
		return VUnit()
	case bool:
		return VBool(t)
	case int:
		return VInt(int64(t))
	case int64:
		return VInt(t)
	case uint64:
		return VUint(t)
	case float64:
		if math.Trunc(t) == t && t >= math.MinInt64 && t <= math.MaxInt64 {
			return VInt(int64(t))
		}
		return VFloat(t)
	case string:
		return VStr(t)
	case []any:
		out := make([]Value, len(t))
		for i, e := range t {
			out[i] = ValueFromPlain(e)
		}
		return VSeq(out...)
	case map[string]any:
		if optTag, ok := t["_opt"].(string); ok {
			if optTag == "none" && len(t) == 1 {
				return VNone()
			}
			if optTag == "some" && len(t) == 2 {
				if val, hasVal := t["value"]; hasVal {
					return VSome(ValueFromPlain(val))
				}
			}
		}
		rec := make(map[string]Value, len(t))
		for k, v := range t {
			if isUnsafeJSKey(k) {
				continue
			}
			rec[k] = ValueFromPlain(v)
		}
		return VRecord(rec)
	default:
		return VStr(fmt.Sprintf("%v", x))
	}
}

func valueEqual(a, b Value) bool {
	if a.Kind == ValInt && b.Kind == ValUint {
		return a.Int >= 0 && uint64(a.Int) == b.Uint
	}
	if a.Kind == ValUint && b.Kind == ValInt {
		return b.Int >= 0 && a.Uint == uint64(b.Int)
	}
	if a.Kind != b.Kind {
		return false
	}
	switch a.Kind {
	case ValUnit:
		return true
	case ValBool:
		return a.Bool == b.Bool
	case ValInt:
		return a.Int == b.Int
	case ValUint:
		return a.Uint == b.Uint
	case ValFloat:
		return a.Float == b.Float
	case ValStr:
		return a.Str == b.Str
	case ValBytes:
		return string(a.Bytes) == string(b.Bytes)
	case ValSeq:
		if len(a.Seq) != len(b.Seq) {
			return false
		}
		for i := range a.Seq {
			if !valueEqual(a.Seq[i], b.Seq[i]) {
				return false
			}
		}
		return true
	case ValRecord:
		if len(a.Record) != len(b.Record) {
			return false
		}
		for k, av := range a.Record {
			bv, ok := b.Record[k]
			if !ok || !valueEqual(av, bv) {
				return false
			}
		}
		return true
	case ValMap:
		if len(a.Map) != len(b.Map) {
			return false
		}
		for k, av := range a.Map {
			bv, ok := b.Map[k]
			if !ok || !valueEqual(av, bv) {
				return false
			}
		}
		return true
	case ValChoice:
		if a.Variant != b.Variant || len(a.Record) != len(b.Record) {
			return false
		}
		for k, av := range a.Record {
			bv, ok := b.Record[k]
			if !ok || !valueEqual(av, bv) {
				return false
			}
		}
		return true
	case ValOption, ValResult:
		if a.Tag != b.Tag {
			return false
		}
		if a.Inner == nil && b.Inner == nil {
			return true
		}
		if a.Inner == nil || b.Inner == nil {
			return false
		}
		return valueEqual(*a.Inner, *b.Inner)
	default:
		return false
	}
}

func compareValues(a, b Value) int {
	if a.Kind == ValInt && b.Kind == ValInt {
		switch {
		case a.Int < b.Int:
			return -1
		case a.Int > b.Int:
			return 1
		default:
			return 0
		}
	}
	if a.Kind == ValUint && b.Kind == ValUint {
		switch {
		case a.Uint < b.Uint:
			return -1
		case a.Uint > b.Uint:
			return 1
		default:
			return 0
		}
	}
	if a.Kind == ValInt && b.Kind == ValUint {
		if a.Int < 0 {
			return -1
		}
		au := uint64(a.Int)
		switch {
		case au < b.Uint:
			return -1
		case au > b.Uint:
			return 1
		default:
			return 0
		}
	}
	if a.Kind == ValUint && b.Kind == ValInt {
		if b.Int < 0 {
			return 1
		}
		bu := uint64(b.Int)
		switch {
		case a.Uint < bu:
			return -1
		case a.Uint > bu:
			return 1
		default:
			return 0
		}
	}
	if a.Kind == ValFloat && b.Kind == ValFloat {
		switch {
		case a.Float < b.Float:
			return -1
		case a.Float > b.Float:
			return 1
		default:
			return 0
		}
	}
	if a.Kind == ValBool && b.Kind == ValBool {
		switch {
		case !a.Bool && b.Bool:
			return -1
		case a.Bool && !b.Bool:
			return 1
		default:
			return 0
		}
	}
	as, bs := a.String(), b.String()
	switch {
	case as < bs:
		return -1
	case as > bs:
		return 1
	default:
		return 0
	}
}

// Evaluator executes pure Fari 5 IR expressions deterministically within step bounds.
type Evaluator struct {
	prog     *ir.Program
	maxSteps int
	steps    int
	depth    int
}

// NewEvaluator creates a bounded pure IR evaluator for prog.
func NewEvaluator(prog *ir.Program) *Evaluator {
	maxSteps := MaxEvalSteps
	if prog != nil && prog.Profile.MaxLoopSteps > 0 && prog.Profile.MaxLoopSteps < uint64(maxSteps) {
		maxSteps = int(prog.Profile.MaxLoopSteps)
	}
	return &Evaluator{prog: prog, maxSteps: maxSteps}
}

type breakSignal struct {
	val   Value
	label string
}

type continueSignal struct {
	args  []Value
	label string
}

type returnSignal struct {
	val Value
}

type foldBreakSignal struct {
	val Value
}

func (ev *Evaluator) tick(span ir.Span) error {
	ev.steps++
	if ev.steps > ev.maxSteps {
		return ir.NewDiag(ir.ErrBudget, span, "UI expression evaluation exceeded step budget %d", ev.maxSteps)
	}
	return nil
}

// Eval evaluates e in env (returning a Value or a diagnostic error).
func (ev *Evaluator) Eval(e *ir.Expr, env map[string]Value) (Value, error) {
	return ev.eval(e, newRootScope(env))
}

func (ev *Evaluator) eval(e *ir.Expr, sc *evalScope) (Value, error) {
	if e == nil {
		return VUnit(), nil
	}
	if err := ev.tick(e.Span); err != nil {
		return VUnit(), err
	}
	switch e.Kind {
	case ir.ExprConst:
		return ev.evalConst(e)
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		name := e.Name
		if e.Target != nil && e.Target.Kind == ir.ExprVar {
			name = e.Target.Name
		}
		if v, ok := sc.lookup(name); ok {
			return v.Clone(), nil
		}
		return VUnit(), ir.NewDiag(ir.ErrScope, e.Span, "undefined UI variable %q", name)
	case ir.ExprDrop:
		return VUnit(), nil
	case ir.ExprLet:
		val, err := ev.eval(e.Value, sc)
		if err != nil {
			return VUnit(), err
		}
		childScope := sc.child()
		childScope.define(e.Name, val)
		return ev.eval(e.Body, childScope)
	case ir.ExprBlock:
		blkScope := sc.child()
		var last Value = VUnit()
		for _, st := range e.Stmts {
			val, sig, err := ev.evalStmt(st, blkScope)
			if err != nil {
				return VUnit(), err
			}
			if sig != nil {
				if rs, ok := sig.(returnSignal); ok {
					return rs.val, nil
				}
				return val, nil
			}
			last = val
		}
		if e.Body != nil {
			return ev.eval(e.Body, blkScope)
		}
		if e.Value != nil {
			return ev.eval(e.Value, blkScope)
		}
		return last, nil
	case ir.ExprIf:
		cv, err := ev.eval(e.Cond, sc)
		if err != nil {
			return VUnit(), err
		}
		if cv.Bool {
			return ev.eval(e.Then, sc)
		}
		if e.Else != nil {
			return ev.eval(e.Else, sc)
		}
		return VUnit(), nil
	case ir.ExprMatch:
		scrutExpr := e.Target
		if scrutExpr == nil {
			scrutExpr = e.Value
		}
		sv, err := ev.eval(scrutExpr, sc)
		if err != nil {
			return VUnit(), err
		}
		var scrutType *ir.Type
		if scrutExpr != nil {
			scrutType = scrutExpr.Type
		}
		for _, arm := range e.Arms {
			armScope := sc.child()
			matched, err := ev.matchPattern(arm.Pattern, sv, scrutType, armScope)
			if err != nil {
				return VUnit(), err
			}
			if !matched {
				continue
			}
			if arm.Guard != nil {
				gv, err := ev.eval(arm.Guard, armScope)
				if err != nil {
					return VUnit(), err
				}
				if !gv.Bool {
					continue
				}
			}
			return ev.eval(arm.Body, armScope)
		}
		return VUnit(), ir.NewDiag(ir.ErrCover, e.Span, "non-exhaustive match at runtime")
	case ir.ExprReturn:
		return ev.eval(e.Value, sc)
	case ir.ExprTuple:
		out := make([]Value, len(e.Args))
		for i, a := range e.Args {
			v, err := ev.eval(a, sc)
			if err != nil {
				return VUnit(), err
			}
			out[i] = v
		}
		return VSeq(out...), nil
	case ir.ExprTupleIndex:
		tv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		if e.Index < 0 || e.Index >= len(tv.Seq) {
			return VUnit(), ir.NewDiag(ir.ErrBound, e.Span, "tuple index %d out of range", e.Index)
		}
		return tv.Seq[e.Index].Clone(), nil
	case ir.ExprRecord:
		rec := make(map[string]Value, len(e.Fields))
		for _, f := range e.Fields {
			if isUnsafeJSKey(f.Name) {
				return VUnit(), ir.NewDiag(ir.ErrSyntax, f.Span, "forbidden record key %q", f.Name)
			}
			fv, err := ev.eval(f.Value, sc)
			if err != nil {
				return VUnit(), err
			}
			rec[f.Name] = fv
		}
		return VRecord(rec), nil
	case ir.ExprRecordUpdate:
		base, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		rec := make(map[string]Value, len(base.Record)+len(e.Fields))
		for k, v := range base.Record {
			rec[k] = v.Clone()
		}
		for _, f := range e.Fields {
			if isUnsafeJSKey(f.Name) {
				return VUnit(), ir.NewDiag(ir.ErrSyntax, f.Span, "forbidden record key %q", f.Name)
			}
			fv, err := ev.eval(f.Value, sc)
			if err != nil {
				return VUnit(), err
			}
			rec[f.Name] = fv
		}
		return VRecord(rec), nil
	case ir.ExprField:
		tv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		if tv.Kind == ValRecord || tv.Kind == ValChoice {
			if v, ok := tv.Record[e.Field]; ok {
				return v.Clone(), nil
			}
		}
		if tv.Kind == ValMap {
			if v, ok := tv.Map[e.Field]; ok {
				return v.Clone(), nil
			}
		}
		return VUnit(), ir.NewDiag(ir.ErrScope, e.Span, "field %q not found on %s", e.Field, tv.Kind)
	case ir.ExprChoice:
		rec := make(map[string]Value, len(e.Fields)+len(e.Args))
		for _, f := range e.Fields {
			if isUnsafeJSKey(f.Name) {
				return VUnit(), ir.NewDiag(ir.ErrSyntax, f.Span, "forbidden choice field key %q", f.Name)
			}
			fv, err := ev.eval(f.Value, sc)
			if err != nil {
				return VUnit(), err
			}
			rec[f.Name] = fv
		}
		if len(e.Args) > 0 {
			vFields, ok := resolveChoiceVariantFields(ev.prog, e.Type, e.TypeName, e.Variant, len(e.Args))
			if !ok {
				return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "cannot resolve positional choice %q.%q with %d args", e.TypeName, e.Variant, len(e.Args))
			}
			for i, a := range e.Args {
				if isUnsafeJSKey(vFields[i].Name) {
					return VUnit(), ir.NewDiag(ir.ErrSyntax, e.Span, "forbidden choice field key %q", vFields[i].Name)
				}
				av, err := ev.eval(a, sc)
				if err != nil {
					return VUnit(), err
				}
				rec[vFields[i].Name] = av
			}
		}
		return Value{Kind: ValChoice, Variant: e.Variant, Record: rec}, nil
	case ir.ExprOptionSome:
		v, err := ev.eval(e.Value, sc)
		if err != nil {
			return VUnit(), err
		}
		return VSome(v), nil
	case ir.ExprOptionNone:
		return VNone(), nil
	case ir.ExprOptionIsSome:
		v, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		return VBool(v.Kind == ValOption && v.Tag == "some"), nil
	case ir.ExprOptionUnwrapOr:
		opt, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		if opt.Kind == ValOption && opt.Tag == "some" && opt.Inner != nil {
			return opt.Inner.Clone(), nil
		}
		defExpr := e.Value
		if defExpr == nil && len(e.Args) > 0 {
			defExpr = e.Args[0]
		}
		return ev.eval(defExpr, sc)
	case ir.ExprResultOk:
		v, err := ev.eval(e.Value, sc)
		if err != nil {
			return VUnit(), err
		}
		return VOk(v), nil
	case ir.ExprResultErr:
		v, err := ev.eval(e.Value, sc)
		if err != nil {
			return VUnit(), err
		}
		return VErr(v), nil
	case ir.ExprUnary:
		return ev.evalUnary(e, sc)
	case ir.ExprBinary:
		return ev.evalBinary(e, sc)
	case ir.ExprCast:
		return ev.evalCast(e, sc)
	case ir.ExprSeqLit:
		out := make([]Value, len(e.Args))
		for i, a := range e.Args {
			v, err := ev.eval(a, sc)
			if err != nil {
				return VUnit(), err
			}
			out[i] = v
		}
		return VSeq(out...), nil
	case ir.ExprFold:
		return ev.evalFold(e, sc)
	case ir.ExprFoldContinue:
		return ev.eval(e.Value, sc)
	case ir.ExprFoldBreak:
		v, err := ev.eval(e.Value, sc)
		if err != nil {
			return VUnit(), err
		}
		return v, foldBreakErr{val: v}
	case ir.ExprCollectionOp:
		return ev.evalCollOp(e, sc)
	case ir.ExprStringOp:
		return ev.evalStringOp(e, sc)
	case ir.ExprCall:
		return ev.evalCall(e, sc)
	case ir.ExprMakeClosure:
		caps := make(map[string]Value, len(e.Captures))
		for _, c := range e.Captures {
			v, err := ev.eval(c.Value, sc)
			if err != nil {
				return VUnit(), err
			}
			caps[c.Name] = v
		}
		return Value{
			Kind: ValClosure,
			Closure: &ClosureValue{
				Params:   e.Params,
				Body:     e.Body,
				Captures: caps,
			},
		}, nil
	case ir.ExprCallClosure:
		cv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		if cv.Kind != ValClosure || cv.Closure == nil {
			return VUnit(), ir.NewDiag(ir.ErrType, e.Span, "expected closure value")
		}
		callScope := newRootScope(cv.Closure.Captures)
		for i, p := range cv.Closure.Params {
			if i < len(e.Args) {
				av, err := ev.eval(e.Args[i], sc)
				if err != nil {
					return VUnit(), err
				}
				callScope.define(p.Name, av)
			}
		}
		return ev.eval(cv.Closure.Body, callScope)
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI IR expression kind %q", e.Kind)
	}
}

type foldBreakErr struct {
	val Value
}

func (f foldBreakErr) Error() string { return "fold_break" }

func (ev *Evaluator) evalConst(e *ir.Expr) (Value, error) {
	switch e.ConstKind {
	case ir.ConstUnit:
		return VUnit(), nil
	case ir.ConstBool:
		return VBool(e.BoolVal), nil
	case ir.ConstInt, ir.ConstFixed, ir.ConstTimestamp, ir.ConstDuration:
		return VInt(e.IntVal), nil
	case ir.ConstUInt:
		return VUint(e.UintVal), nil
	case ir.ConstFloat64:
		return VFloat(e.FloatVal), nil
	case ir.ConstString:
		return VStr(e.StrVal), nil
	case ir.ConstBytes:
		return VBytes(e.BytesVal), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI constant kind %q", e.ConstKind)
	}
}

func (ev *Evaluator) evalStmt(st *ir.Stmt, sc *evalScope) (Value, any, error) {
	if st == nil {
		return VUnit(), nil, nil
	}
	if err := ev.tick(st.Span); err != nil {
		return VUnit(), nil, err
	}
	switch st.Kind {
	case ir.StmtLet:
		v, err := ev.eval(st.Value, sc)
		if err != nil {
			return VUnit(), nil, err
		}
		sc.define(st.Name, v)
		return VUnit(), nil, nil
	case ir.StmtAssign:
		v, err := ev.eval(st.Value, sc)
		if err != nil {
			return VUnit(), nil, err
		}
		if !sc.assign(st.Name, v) {
			return VUnit(), nil, ir.NewDiag(ir.ErrScope, st.Span, "undefined UI variable %q in assignment", st.Name)
		}
		return VUnit(), nil, nil
	case ir.StmtExpr:
		v, err := ev.eval(st.Expr, sc)
		return v, nil, err
	case ir.StmtReturn:
		v, err := ev.eval(st.Value, sc)
		if err != nil {
			return VUnit(), nil, err
		}
		return v, returnSignal{val: v}, nil
	case ir.StmtIf:
		cv, err := ev.eval(st.Cond, sc)
		if err != nil {
			return VUnit(), nil, err
		}
		branch := st.Else
		if cv.Bool {
			branch = st.Then
		}
		branchScope := sc.child()
		var last Value = VUnit()
		for _, sub := range branch {
			v, sig, err := ev.evalStmt(sub, branchScope)
			if err != nil || sig != nil {
				return v, sig, err
			}
			last = v
		}
		return last, nil, nil
	case ir.StmtMatch:
		scrut := st.Expr
		if scrut == nil {
			scrut = st.Value
		}
		sv, err := ev.eval(scrut, sc)
		if err != nil {
			return VUnit(), nil, err
		}
		var scrutType *ir.Type
		if scrut != nil {
			scrutType = scrut.Type
		}
		for _, arm := range st.Arms {
			armScope := sc.child()
			matched, err := ev.matchPattern(arm.Pattern, sv, scrutType, armScope)
			if err != nil {
				return VUnit(), nil, err
			}
			if !matched {
				continue
			}
			if arm.Guard != nil {
				gv, err := ev.eval(arm.Guard, armScope)
				if err != nil {
					return VUnit(), nil, err
				}
				if !gv.Bool {
					continue
				}
			}
			v, err := ev.eval(arm.Body, armScope)
			return v, nil, err
		}
		return VUnit(), nil, ir.NewDiag(ir.ErrCover, st.Span, "non-exhaustive match statement at runtime")
	case ir.StmtRepeat:
		limit := st.MaxIters
		if limit == 0 || limit > uint64(ev.maxSteps) {
			return VUnit(), nil, ir.NewDiag(ir.ErrBound, st.Span, "repeat statement requires finite max_iters in 1..%d", ev.maxSteps)
		}
		var last Value = VUnit()
		for iter := uint64(0); iter < limit; iter++ {
			if err := ev.tick(st.Span); err != nil {
				return VUnit(), nil, err
			}
			iterScope := sc.child()
			broke := false
			for _, sub := range st.Body {
				v, sig, err := ev.evalStmt(sub, iterScope)
				if err != nil {
					return VUnit(), nil, err
				}
				last = v
				if sig != nil {
					switch s := sig.(type) {
					case returnSignal:
						return v, s, nil
					case breakSignal:
						if s.label == "" || s.label == st.Label {
							broke = true
						} else {
							return v, s, nil
						}
					case continueSignal:
						if s.label == "" || s.label == st.Label {
							goto nextIter
						}
						return v, s, nil
					}
					break
				}
			}
			if broke {
				break
			}
		nextIter:
		}
		return last, nil, nil
	case ir.StmtBreak:
		return VUnit(), breakSignal{label: st.Label}, nil
	case ir.StmtContinue:
		return VUnit(), continueSignal{label: st.Label}, nil
	default:
		return VUnit(), nil, ir.NewDiag(ir.ErrTarget, st.Span, "unsupported UI statement kind %q", st.Kind)
	}
}

// intWidth returns the size of an integer type, or ok=false for any other type.
func intWidth(prog *ir.Program, t *ir.Type) (bits uint, signed, ok bool) {
	rt := resolveTypeShallow(prog, t)
	if rt == nil {
		return 0, false, false
	}
	switch rt.Kind {
	case ir.TypeInt8:
		return 8, true, true
	case ir.TypeInt16:
		return 16, true, true
	case ir.TypeInt32:
		return 32, true, true
	case ir.TypeInt64:
		return 64, true, true
	case ir.TypeUInt8:
		return 8, false, true
	case ir.TypeUInt16:
		return 16, false, true
	case ir.TypeUInt32:
		return 32, false, true
	case ir.TypeUInt64:
		return 64, false, true
	default:
		return 0, false, false
	}
}

// wrapInt keeps the low bits of v that fit the integer type t, as shifts and ~ do.
func (ev *Evaluator) wrapInt(v Value, t *ir.Type) Value {
	bits, signed, ok := intWidth(ev.prog, t)
	switch {
	case !ok:
		return v
	case signed && v.Kind == ValInt:
		return VInt(v.Int << (64 - bits) >> (64 - bits))
	case !signed && v.Kind == ValUint:
		return VUint(v.Uint << (64 - bits) >> (64 - bits))
	default:
		return v
	}
}

// checkInt reports an error when v is outside the integer type t. Values hold 64 bits at run
// time, so arithmetic on a narrower type has to be checked against its declared width.
func (ev *Evaluator) checkInt(v Value, err error, t *ir.Type, span ir.Span) (Value, error) {
	if err != nil {
		return VUnit(), err
	}
	if w := ev.wrapInt(v, t); w.Int != v.Int || w.Uint != v.Uint {
		return VUnit(), ir.NewDiag(ir.ErrBound, span, "%s is out of range for %s", v.String(), t)
	}
	return v, nil
}

func (ev *Evaluator) evalUnary(e *ir.Expr, sc *evalScope) (Value, error) {
	op := e.Value
	if op == nil {
		op = e.Target
	}
	v, err := ev.eval(op, sc)
	if err != nil {
		return VUnit(), err
	}
	switch e.UnaryOp {
	case ir.OpNot:
		return VBool(!v.Bool), nil
	case ir.OpNeg:
		if v.Kind == ValFloat {
			return VFloat(-v.Float), nil
		}
		if v.Int == math.MinInt64 {
			return VUnit(), ir.NewDiag(ir.ErrBound, e.Span, "integer negation overflow")
		}
		return ev.checkInt(VInt(-v.Int), nil, e.Type, e.Span)
	case ir.OpAbs:
		if v.Kind == ValFloat {
			return VFloat(math.Abs(v.Float)), nil
		}
		if v.Int < 0 {
			if v.Int == math.MinInt64 {
				return VUnit(), ir.NewDiag(ir.ErrBound, e.Span, "integer abs overflow")
			}
			return ev.checkInt(VInt(-v.Int), nil, e.Type, e.Span)
		}
		return VInt(v.Int), nil
	case ir.OpBitNot:
		if v.Kind == ValUint {
			return ev.wrapInt(VUint(^v.Uint), e.Type), nil
		}
		return VInt(^v.Int), nil
	case ir.OpFloatIsNaN:
		return VBool(math.IsNaN(v.Float)), nil
	case ir.OpFloatIsInf:
		return VBool(math.IsInf(v.Float, 0)), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "unsupported unary op %q", e.UnaryOp)
	}
}

func (ev *Evaluator) evalBinary(e *ir.Expr, sc *evalScope) (Value, error) {
	if e.BinOp == ir.OpAnd {
		lv, err := ev.eval(e.Left, sc)
		if err != nil {
			return VUnit(), err
		}
		if !lv.Bool {
			return VBool(false), nil
		}
		rv, err := ev.eval(e.Right, sc)
		if err != nil {
			return VUnit(), err
		}
		return VBool(rv.Bool), nil
	}
	if e.BinOp == ir.OpOr {
		lv, err := ev.eval(e.Left, sc)
		if err != nil {
			return VUnit(), err
		}
		if lv.Bool {
			return VBool(true), nil
		}
		rv, err := ev.eval(e.Right, sc)
		if err != nil {
			return VUnit(), err
		}
		return VBool(rv.Bool), nil
	}
	lv, err := ev.eval(e.Left, sc)
	if err != nil {
		return VUnit(), err
	}
	rv, err := ev.eval(e.Right, sc)
	if err != nil {
		return VUnit(), err
	}
	switch e.BinOp {
	case ir.OpEq:
		return VBool(valueEqual(lv, rv)), nil
	case ir.OpNe:
		return VBool(!valueEqual(lv, rv)), nil
	case ir.OpLt:
		return VBool(compareValues(lv, rv) < 0), nil
	case ir.OpLe:
		return VBool(compareValues(lv, rv) <= 0), nil
	case ir.OpGt:
		return VBool(compareValues(lv, rv) > 0), nil
	case ir.OpGe:
		return VBool(compareValues(lv, rv) >= 0), nil
	}
	if lv.Kind == ValFloat && rv.Kind == ValFloat {
		return ev.evalFloatBin(e.BinOp, lv.Float, rv.Float, e.Span)
	}
	if e.BinOp == ir.OpShl || e.BinOp == ir.OpShr {
		if bits, _, ok := intWidth(ev.prog, e.Type); ok && uintIndexFromValue(rv) >= uint64(bits) {
			return VUnit(), ir.NewDiag(ir.ErrBound, e.Span, "invalid shift amount %s", rv.String())
		}
	}
	v, err := ev.evalIntegerBin(e, lv, rv)
	if err == nil && e.BinOp == ir.OpShl {
		return ev.wrapInt(v, e.Type), nil
	}
	return ev.checkInt(v, err, e.Type, e.Span)
}

func (ev *Evaluator) evalIntegerBin(e *ir.Expr, lv, rv Value) (Value, error) {
	if lv.Kind == ValUint && rv.Kind == ValUint {
		return ev.evalUintBin(e.BinOp, lv.Uint, rv.Uint, e.Span)
	}
	if lv.Kind == ValInt && rv.Kind == ValUint {
		if rv.Uint > math.MaxInt64 {
			return VUnit(), ir.NewDiag(ir.ErrBound, e.Span, "uint64 operand exceeds int64 range")
		}
		return ev.evalIntBin(e.BinOp, lv.Int, int64(rv.Uint), e.Span)
	}
	if lv.Kind == ValUint && rv.Kind == ValInt {
		if lv.Uint > math.MaxInt64 {
			return VUnit(), ir.NewDiag(ir.ErrBound, e.Span, "uint64 operand exceeds int64 range")
		}
		return ev.evalIntBin(e.BinOp, int64(lv.Uint), rv.Int, e.Span)
	}
	return ev.evalIntBin(e.BinOp, lv.Int, rv.Int, e.Span)
}

func (ev *Evaluator) evalFloatBin(op ir.BinOp, a, b float64, span ir.Span) (Value, error) {
	switch op {
	case ir.OpAdd:
		return VFloat(a + b), nil
	case ir.OpSub:
		return VFloat(a - b), nil
	case ir.OpMul:
		return VFloat(a * b), nil
	case ir.OpDiv:
		if b == 0 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "division by zero")
		}
		return VFloat(a / b), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, span, "unsupported float64 binary op %q", op)
	}
}

func (ev *Evaluator) evalIntBin(op ir.BinOp, a, b int64, span ir.Span) (Value, error) {
	switch op {
	case ir.OpAdd:
		if (b > 0 && a > math.MaxInt64-b) || (b < 0 && a < math.MinInt64-b) {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "int64 addition overflow")
		}
		return VInt(a + b), nil
	case ir.OpSub:
		if (b < 0 && a > math.MaxInt64+b) || (b > 0 && a < math.MinInt64+b) {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "int64 subtraction overflow")
		}
		return VInt(a - b), nil
	case ir.OpMul:
		if a != 0 && b != 0 {
			if (a == math.MinInt64 && b == -1) || (b == math.MinInt64 && a == -1) {
				return VUnit(), ir.NewDiag(ir.ErrBound, span, "int64 multiply overflow")
			}
			res := a * b
			if res/a != b {
				return VUnit(), ir.NewDiag(ir.ErrBound, span, "int64 multiply overflow")
			}
			return VInt(res), nil
		}
		return VInt(0), nil
	case ir.OpDiv:
		if b == 0 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "division by zero")
		}
		if a == math.MinInt64 && b == -1 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "int64 division overflow")
		}
		return VInt(a / b), nil
	case ir.OpMod:
		if b == 0 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "modulo by zero")
		}
		return VInt(a % b), nil
	case ir.OpBitAnd:
		return VInt(a & b), nil
	case ir.OpBitOr:
		return VInt(a | b), nil
	case ir.OpBitXor:
		return VInt(a ^ b), nil
	case ir.OpShl:
		if b < 0 || b >= 64 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "invalid shift amount %d", b)
		}
		return VInt(a << uint(b)), nil
	case ir.OpShr:
		if b < 0 || b >= 64 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "invalid shift amount %d", b)
		}
		return VInt(a >> uint(b)), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, span, "unsupported binary op %q", op)
	}
}

func (ev *Evaluator) evalUintBin(op ir.BinOp, a, b uint64, span ir.Span) (Value, error) {
	switch op {
	case ir.OpAdd:
		if a > math.MaxUint64-b {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "uint64 addition overflow")
		}
		return VUint(a + b), nil
	case ir.OpSub:
		if a < b {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "uint64 subtraction underflow")
		}
		return VUint(a - b), nil
	case ir.OpMul:
		if a != 0 && b > math.MaxUint64/a {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "uint64 multiply overflow")
		}
		return VUint(a * b), nil
	case ir.OpDiv:
		if b == 0 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "division by zero")
		}
		return VUint(a / b), nil
	case ir.OpMod:
		if b == 0 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "modulo by zero")
		}
		return VUint(a % b), nil
	case ir.OpBitAnd:
		return VUint(a & b), nil
	case ir.OpBitOr:
		return VUint(a | b), nil
	case ir.OpBitXor:
		return VUint(a ^ b), nil
	case ir.OpShl:
		if b >= 64 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "invalid shift amount %d", b)
		}
		return VUint(a << uint(b)), nil
	case ir.OpShr:
		if b >= 64 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "invalid shift amount %d", b)
		}
		return VUint(a >> uint(b)), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, span, "unsupported uint binary op %q", op)
	}
}

func (ev *Evaluator) evalCast(e *ir.Expr, sc *evalScope) (Value, error) {
	src := e.Value
	if src == nil {
		src = e.Target
	}
	v, err := ev.eval(src, sc)
	if err != nil {
		return VUnit(), err
	}
	rt := resolveTypeShallow(ev.prog, e.Type)
	if rt == nil {
		return v, nil
	}
	switch rt.Kind {
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		return castNumericInt(v, rt.Kind, e.Span)
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return castNumericUint(v, rt.Kind, e.Span)
	case ir.TypeFloat64:
		switch v.Kind {
		case ValFloat:
			return v, nil
		case ValInt:
			return VFloat(float64(v.Int)), nil
		case ValUint:
			return VFloat(float64(v.Uint)), nil
		default:
			return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "unsupported cast from %s to Float64", v.Kind)
		}
	case ir.TypeUtf8:
		return VStr(v.String()), nil
	case ir.TypeResult:
		return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "checked Result cast is not supported in UI runtime")
	default:
		return v, nil
	}
}

func (ev *Evaluator) evalFold(e *ir.Expr, sc *evalScope) (Value, error) {
	seqVal, err := ev.eval(e.Target, sc)
	if err != nil {
		return VUnit(), err
	}
	acc, err := ev.eval(e.Init, sc)
	if err != nil {
		return VUnit(), err
	}
	limit := e.MaxSteps
	if limit == 0 {
		limit = uint64(ev.maxSteps)
	}
	if uint64(len(seqVal.Seq)) > limit {
		return VUnit(), ir.NewDiag(ir.ErrBound, e.Span, "fold input length %d exceeds MaxSteps %d", len(seqVal.Seq), limit)
	}
	for i, item := range seqVal.Seq {
		if err := ev.tick(e.Span); err != nil {
			return VUnit(), err
		}
		stepScope := sc.child()
		if e.AccVar != "" {
			stepScope.define(e.AccVar, acc)
		}
		if e.ElemVar != "" {
			stepScope.define(e.ElemVar, item.Clone())
		}
		if e.IndexVar != "" {
			stepScope.define(e.IndexVar, VUint(uint64(i)))
		}
		nextAcc, err := ev.eval(e.Step, stepScope)
		if err != nil {
			if brk, ok := err.(foldBreakErr); ok {
				return brk.val, nil
			}
			return VUnit(), err
		}
		acc = nextAcc
	}
	return acc, nil
}

func (ev *Evaluator) evalCall(e *ir.Expr, sc *evalScope) (Value, error) {
	args := make([]Value, len(e.Args))
	for i, a := range e.Args {
		v, err := ev.eval(a, sc)
		if err != nil {
			return VUnit(), err
		}
		args[i] = v
	}
	if ev.prog != nil {
		if fn := ev.prog.LookupFunc(e.Name); fn != nil {
			return ev.callFunc(fn, args, e.Span)
		}
	}
	return VUnit(), ir.NewDiag(ir.ErrScope, e.Span, "undefined UI function %q", e.Name)
}

func (ev *Evaluator) callFunc(fn *ir.FuncDecl, args []Value, span ir.Span) (Value, error) {
	ev.depth++
	defer func() { ev.depth-- }()
	maxDepth := 64
	if ev.prog != nil && ev.prog.Profile.MaxCallDepth > 0 {
		maxDepth = int(ev.prog.Profile.MaxCallDepth)
	}
	if ev.depth > maxDepth {
		return VUnit(), ir.NewDiag(ir.ErrLimit, span, "call depth %d exceeds limit %d", ev.depth, maxDepth)
	}
	callScope := newRootScope(nil)
	for i, p := range fn.Params {
		if i < len(args) {
			callScope.define(p.Name, args[i].Clone())
		}
	}
	return ev.eval(fn.Body, callScope)
}

func (ev *Evaluator) matchPattern(p *ir.Pattern, v Value, scrutType *ir.Type, sc *evalScope) (bool, error) {
	if p == nil {
		return false, nil
	}
	rt := resolveTypeShallow(ev.prog, scrutType)
	switch p.Kind {
	case ir.PatWildcard:
		return true, nil
	case ir.PatVar:
		sc.define(p.Name, v.Clone())
		return true, nil
	case ir.PatConst:
		cv, err := ev.eval(p.Const, sc)
		if err != nil {
			return false, err
		}
		return valueEqual(cv, v), nil
	case ir.PatRange:
		lo, err := ev.eval(p.Low, sc)
		if err != nil {
			return false, err
		}
		hi, err := ev.eval(p.High, sc)
		if err != nil {
			return false, err
		}
		return compareValues(v, lo) >= 0 && compareValues(v, hi) <= 0, nil
	case ir.PatSome:
		if v.Kind != ValOption || v.Tag != "some" || v.Inner == nil {
			return false, nil
		}
		if len(p.Sub) == 0 {
			return true, nil
		}
		var elemT *ir.Type
		if rt != nil && rt.Kind == ir.TypeOption {
			elemT = rt.Elem
		}
		return ev.matchPattern(p.Sub[0], *v.Inner, elemT, sc)
	case ir.PatNone:
		return v.Kind == ValOption && v.Tag == "none", nil
	case ir.PatOk:
		if v.Kind != ValResult || v.Tag != "ok" || v.Inner == nil {
			return false, nil
		}
		if len(p.Sub) == 0 {
			return true, nil
		}
		var okT *ir.Type
		if rt != nil && rt.Kind == ir.TypeResult {
			okT = rt.Elem
		}
		return ev.matchPattern(p.Sub[0], *v.Inner, okT, sc)
	case ir.PatErr:
		if v.Kind != ValResult || v.Tag != "err" || v.Inner == nil {
			return false, nil
		}
		if len(p.Sub) == 0 {
			return true, nil
		}
		var errT *ir.Type
		if rt != nil && rt.Kind == ir.TypeResult {
			errT = rt.Err
		}
		return ev.matchPattern(p.Sub[0], *v.Inner, errT, sc)
	case ir.PatChoice:
		var vFields []ir.FieldDecl
		if len(p.Sub) > 0 {
			var ok bool
			vFields, ok = resolveChoiceVariantFields(ev.prog, scrutType, p.TypeName, p.Name, len(p.Sub))
			if !ok {
				return false, ir.NewDiag(ir.ErrTarget, p.Span, "cannot resolve positional choice pattern %q with %d subpatterns", p.Name, len(p.Sub))
			}
		}
		if v.Kind != ValChoice || v.Variant != p.Name {
			return false, nil
		}
		for i, sub := range p.Sub {
			fv, ok := v.Record[vFields[i].Name]
			if !ok {
				return false, nil
			}
			m, err := ev.matchPattern(sub, fv, vFields[i].Type, sc)
			if err != nil || !m {
				return false, err
			}
		}
		var namedFields []ir.FieldDecl
		if len(p.Fields) > 0 {
			namedFields, _ = resolveChoiceVariantFields(ev.prog, scrutType, p.TypeName, p.Name, -1)
		}
		for _, fp := range p.Fields {
			fv, ok := v.Record[fp.Name]
			if !ok {
				return false, nil
			}
			var ft *ir.Type
			for _, fd := range namedFields {
				if fd.Name == fp.Name {
					ft = fd.Type
					break
				}
			}
			m, err := ev.matchPattern(fp.Pattern, fv, ft, sc)
			if err != nil || !m {
				return false, err
			}
		}
		return true, nil
	case ir.PatRecord:
		if v.Kind != ValRecord {
			return false, nil
		}
		for _, fp := range p.Fields {
			fv, ok := v.Record[fp.Name]
			if !ok {
				return false, nil
			}
			var ft *ir.Type
			if rt != nil && rt.Kind == ir.TypeRecord {
				for _, fd := range rt.Fields {
					if fd.Name == fp.Name {
						ft = fd.Type
						break
					}
				}
			}
			m, err := ev.matchPattern(fp.Pattern, fv, ft, sc)
			if err != nil || !m {
				return false, err
			}
		}
		return true, nil
	case ir.PatTuple:
		if v.Kind != ValSeq || len(v.Seq) != len(p.Sub) {
			return false, nil
		}
		for i, sub := range p.Sub {
			var et *ir.Type
			if rt != nil && rt.Kind == ir.TypeTuple && i < len(rt.Elems) {
				et = rt.Elems[i]
			}
			m, err := ev.matchPattern(sub, v.Seq[i], et, sc)
			if err != nil || !m {
				return false, err
			}
		}
		return true, nil
	default:
		return false, ir.NewDiag(ir.ErrTarget, p.Span, "unsupported UI match pattern kind %q", p.Kind)
	}
}

func cloneEnv(src map[string]Value) map[string]Value {
	out := make(map[string]Value, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}
