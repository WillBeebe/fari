package ui

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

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
		return strconv.FormatFloat(v.Float, 'g', -1, 64)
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
			return v.Inner.ToPlain()
		}
		return nil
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
	if e == nil {
		return VUnit(), nil
	}
	if err := ev.tick(e.Span); err != nil {
		return VUnit(), err
	}
	switch e.Kind {
	case ir.ExprConst:
		return ev.evalConst(e), nil
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		name := e.Name
		if e.Target != nil && e.Target.Kind == ir.ExprVar {
			name = e.Target.Name
		}
		if v, ok := env[name]; ok {
			return v.Clone(), nil
		}
		return VUnit(), ir.NewDiag(ir.ErrScope, e.Span, "undefined UI variable %q", name)
	case ir.ExprDrop:
		return VUnit(), nil
	case ir.ExprLet:
		val, err := ev.Eval(e.Value, env)
		if err != nil {
			return VUnit(), err
		}
		childEnv := cloneEnv(env)
		childEnv[e.Name] = val
		return ev.Eval(e.Body, childEnv)
	case ir.ExprBlock:
		childEnv := cloneEnv(env)
		var last Value = VUnit()
		for _, st := range e.Stmts {
			val, sig, err := ev.evalStmt(st, childEnv)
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
			return ev.Eval(e.Body, childEnv)
		}
		if e.Value != nil {
			return ev.Eval(e.Value, childEnv)
		}
		return last, nil
	case ir.ExprIf:
		cv, err := ev.Eval(e.Cond, env)
		if err != nil {
			return VUnit(), err
		}
		if cv.Bool {
			return ev.Eval(e.Then, env)
		}
		if e.Else != nil {
			return ev.Eval(e.Else, env)
		}
		return VUnit(), nil
	case ir.ExprMatch:
		scrutExpr := e.Target
		if scrutExpr == nil {
			scrutExpr = e.Value
		}
		sv, err := ev.Eval(scrutExpr, env)
		if err != nil {
			return VUnit(), err
		}
		for _, arm := range e.Arms {
			armEnv := cloneEnv(env)
			if !ev.matchPattern(arm.Pattern, sv, armEnv) {
				continue
			}
			if arm.Guard != nil {
				gv, err := ev.Eval(arm.Guard, armEnv)
				if err != nil {
					return VUnit(), err
				}
				if !gv.Bool {
					continue
				}
			}
			return ev.Eval(arm.Body, armEnv)
		}
		return VUnit(), ir.NewDiag(ir.ErrCover, e.Span, "non-exhaustive match at runtime")
	case ir.ExprReturn:
		return ev.Eval(e.Value, env)
	case ir.ExprTuple:
		out := make([]Value, len(e.Args))
		for i, a := range e.Args {
			v, err := ev.Eval(a, env)
			if err != nil {
				return VUnit(), err
			}
			out[i] = v
		}
		return VSeq(out...), nil
	case ir.ExprTupleIndex:
		tv, err := ev.Eval(e.Target, env)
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
			fv, err := ev.Eval(f.Value, env)
			if err != nil {
				return VUnit(), err
			}
			rec[f.Name] = fv
		}
		return VRecord(rec), nil
	case ir.ExprRecordUpdate:
		base, err := ev.Eval(e.Target, env)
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
			fv, err := ev.Eval(f.Value, env)
			if err != nil {
				return VUnit(), err
			}
			rec[f.Name] = fv
		}
		return VRecord(rec), nil
	case ir.ExprField:
		tv, err := ev.Eval(e.Target, env)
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
		rec := make(map[string]Value, len(e.Fields))
		for _, f := range e.Fields {
			fv, err := ev.Eval(f.Value, env)
			if err != nil {
				return VUnit(), err
			}
			rec[f.Name] = fv
		}
		return Value{Kind: ValChoice, Variant: e.Variant, Record: rec}, nil
	case ir.ExprOptionSome:
		v, err := ev.Eval(e.Value, env)
		if err != nil {
			return VUnit(), err
		}
		return VSome(v), nil
	case ir.ExprOptionNone:
		return VNone(), nil
	case ir.ExprOptionIsSome:
		v, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		return VBool(v.Kind == ValOption && v.Tag == "some"), nil
	case ir.ExprOptionUnwrapOr:
		opt, err := ev.Eval(e.Target, env)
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
		return ev.Eval(defExpr, env)
	case ir.ExprResultOk:
		v, err := ev.Eval(e.Value, env)
		if err != nil {
			return VUnit(), err
		}
		return VOk(v), nil
	case ir.ExprResultErr:
		v, err := ev.Eval(e.Value, env)
		if err != nil {
			return VUnit(), err
		}
		return VErr(v), nil
	case ir.ExprUnary:
		return ev.evalUnary(e, env)
	case ir.ExprBinary:
		return ev.evalBinary(e, env)
	case ir.ExprCast:
		return ev.evalCast(e, env)
	case ir.ExprSeqLit:
		out := make([]Value, len(e.Args))
		for i, a := range e.Args {
			v, err := ev.Eval(a, env)
			if err != nil {
				return VUnit(), err
			}
			out[i] = v
		}
		return VSeq(out...), nil
	case ir.ExprFold:
		return ev.evalFold(e, env)
	case ir.ExprFoldContinue:
		return ev.Eval(e.Value, env)
	case ir.ExprFoldBreak:
		v, err := ev.Eval(e.Value, env)
		if err != nil {
			return VUnit(), err
		}
		return v, foldBreakErr{val: v}
	case ir.ExprCollectionOp:
		return ev.evalCollOp(e, env)
	case ir.ExprStringOp:
		return ev.evalStringOp(e, env)
	case ir.ExprCall:
		return ev.evalCall(e, env)
	case ir.ExprMakeClosure:
		caps := make(map[string]Value, len(e.Captures))
		for _, c := range e.Captures {
			v, err := ev.Eval(c.Value, env)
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
		cv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		if cv.Kind != ValClosure || cv.Closure == nil {
			return VUnit(), ir.NewDiag(ir.ErrType, e.Span, "expected closure value")
		}
		callEnv := cloneEnv(cv.Closure.Captures)
		for i, p := range cv.Closure.Params {
			if i < len(e.Args) {
				av, err := ev.Eval(e.Args[i], env)
				if err != nil {
					return VUnit(), err
				}
				callEnv[p.Name] = av
			}
		}
		return ev.Eval(cv.Closure.Body, callEnv)
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI IR expression kind %q", e.Kind)
	}
}

type foldBreakErr struct {
	val Value
}

func (f foldBreakErr) Error() string { return "fold_break" }

func (ev *Evaluator) evalConst(e *ir.Expr) Value {
	switch e.ConstKind {
	case ir.ConstUnit:
		return VUnit()
	case ir.ConstBool:
		return VBool(e.BoolVal)
	case ir.ConstInt, ir.ConstFixed, ir.ConstTimestamp, ir.ConstDuration:
		return VInt(e.IntVal)
	case ir.ConstUInt:
		return VUint(e.UintVal)
	case ir.ConstFloat64:
		return VFloat(e.FloatVal)
	case ir.ConstString:
		return VStr(e.StrVal)
	case ir.ConstBytes:
		return VBytes(e.BytesVal)
	default:
		return VUnit()
	}
}

func (ev *Evaluator) evalStmt(st *ir.Stmt, env map[string]Value) (Value, any, error) {
	if st == nil {
		return VUnit(), nil, nil
	}
	if err := ev.tick(st.Span); err != nil {
		return VUnit(), nil, err
	}
	switch st.Kind {
	case ir.StmtLet:
		v, err := ev.Eval(st.Value, env)
		if err != nil {
			return VUnit(), nil, err
		}
		env[st.Name] = v
		return VUnit(), nil, nil
	case ir.StmtAssign:
		v, err := ev.Eval(st.Value, env)
		if err != nil {
			return VUnit(), nil, err
		}
		env[st.Name] = v
		return VUnit(), nil, nil
	case ir.StmtExpr:
		v, err := ev.Eval(st.Expr, env)
		return v, nil, err
	case ir.StmtReturn:
		v, err := ev.Eval(st.Value, env)
		if err != nil {
			return VUnit(), nil, err
		}
		return v, returnSignal{val: v}, nil
	case ir.StmtIf:
		cv, err := ev.Eval(st.Cond, env)
		if err != nil {
			return VUnit(), nil, err
		}
		branch := st.Else
		if cv.Bool {
			branch = st.Then
		}
		var last Value = VUnit()
		for _, sub := range branch {
			v, sig, err := ev.evalStmt(sub, env)
			if err != nil || sig != nil {
				return v, sig, err
			}
			last = v
		}
		return last, nil, nil
	default:
		return VUnit(), nil, ir.NewDiag(ir.ErrTarget, st.Span, "unsupported UI statement kind %q", st.Kind)
	}
}

func (ev *Evaluator) evalUnary(e *ir.Expr, env map[string]Value) (Value, error) {
	op := e.Value
	if op == nil {
		op = e.Target
	}
	v, err := ev.Eval(op, env)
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
		return VInt(-v.Int), nil
	case ir.OpAbs:
		if v.Kind == ValFloat {
			return VFloat(math.Abs(v.Float)), nil
		}
		if v.Int < 0 {
			if v.Int == math.MinInt64 {
				return VUnit(), ir.NewDiag(ir.ErrBound, e.Span, "integer abs overflow")
			}
			return VInt(-v.Int), nil
		}
		return VInt(v.Int), nil
	case ir.OpFloatIsNaN:
		return VBool(math.IsNaN(v.Float)), nil
	case ir.OpFloatIsInf:
		return VBool(math.IsInf(v.Float, 0)), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "unsupported unary op %q", e.UnaryOp)
	}
}

func (ev *Evaluator) evalBinary(e *ir.Expr, env map[string]Value) (Value, error) {
	if e.BinOp == ir.OpAnd {
		lv, err := ev.Eval(e.Left, env)
		if err != nil {
			return VUnit(), err
		}
		if !lv.Bool {
			return VBool(false), nil
		}
		rv, err := ev.Eval(e.Right, env)
		if err != nil {
			return VUnit(), err
		}
		return VBool(rv.Bool), nil
	}
	if e.BinOp == ir.OpOr {
		lv, err := ev.Eval(e.Left, env)
		if err != nil {
			return VUnit(), err
		}
		if lv.Bool {
			return VBool(true), nil
		}
		rv, err := ev.Eval(e.Right, env)
		if err != nil {
			return VUnit(), err
		}
		return VBool(rv.Bool), nil
	}
	lv, err := ev.Eval(e.Left, env)
	if err != nil {
		return VUnit(), err
	}
	rv, err := ev.Eval(e.Right, env)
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
	if lv.Kind == ValUint && rv.Kind == ValUint {
		return ev.evalUintBin(e.BinOp, lv.Uint, rv.Uint, e.Span)
	}
	return ev.evalIntBin(e.BinOp, lv.Int, rv.Int, e.Span)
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
		return VInt(a / b), nil
	case ir.OpMod:
		if b == 0 {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "modulo by zero")
		}
		return VInt(a % b), nil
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
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, span, "unsupported uint binary op %q", op)
	}
}

func (ev *Evaluator) evalCast(e *ir.Expr, env map[string]Value) (Value, error) {
	src := e.Value
	if src == nil {
		src = e.Target
	}
	v, err := ev.Eval(src, env)
	if err != nil {
		return VUnit(), err
	}
	if e.Type == nil {
		return v, nil
	}
	switch e.Type.Kind {
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		if v.Kind == ValUint {
			return VInt(int64(v.Uint)), nil
		}
		return VInt(v.Int), nil
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		if v.Kind == ValInt {
			if v.Int < 0 {
				return VUnit(), ir.NewDiag(ir.ErrBound, e.Span, "negative cast to unsigned")
			}
			return VUint(uint64(v.Int)), nil
		}
		return VUint(v.Uint), nil
	case ir.TypeUtf8:
		return VStr(v.String()), nil
	default:
		return v, nil
	}
}

func (ev *Evaluator) evalFold(e *ir.Expr, env map[string]Value) (Value, error) {
	seqVal, err := ev.Eval(e.Target, env)
	if err != nil {
		return VUnit(), err
	}
	acc, err := ev.Eval(e.Init, env)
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
		stepEnv := cloneEnv(env)
		if e.AccVar != "" {
			stepEnv[e.AccVar] = acc
		}
		if e.ElemVar != "" {
			stepEnv[e.ElemVar] = item.Clone()
		}
		if e.IndexVar != "" {
			stepEnv[e.IndexVar] = VUint(uint64(i))
		}
		nextAcc, err := ev.Eval(e.Step, stepEnv)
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

func (ev *Evaluator) evalCollOp(e *ir.Expr, env map[string]Value) (Value, error) {
	switch e.CollOp {
	case ir.CollSeqLen:
		sv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		return VUint(uint64(len(sv.Seq))), nil
	case ir.CollSeqGet:
		sv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		iv, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		idx := int(iv.Uint)
		if iv.Kind == ValInt {
			idx = int(iv.Int)
		}
		if idx < 0 || idx >= len(sv.Seq) {
			return VNone(), nil
		}
		return VSome(sv.Seq[idx].Clone()), nil
	case ir.CollSeqAppend:
		sv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		elem, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		out := append(append([]Value(nil), sv.Seq...), elem)
		return VSeq(out...), nil
	case ir.CollSeqConcat:
		sv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		other, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, 0, len(sv.Seq)+len(other.Seq))
		out = append(out, sv.Seq...)
		out = append(out, other.Seq...)
		return VSeq(out...), nil
	case ir.CollSeqReverse:
		sv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, len(sv.Seq))
		for i := range sv.Seq {
			out[len(sv.Seq)-1-i] = sv.Seq[i].Clone()
		}
		return VSeq(out...), nil
	case ir.CollSeqSlice:
		sv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		startV, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		endV, err := ev.Eval(e.Args[1], env)
		if err != nil {
			return VUnit(), err
		}
		lo := int(startV.Uint)
		hi := int(endV.Uint)
		if lo > len(sv.Seq) {
			lo = len(sv.Seq)
		}
		if hi > len(sv.Seq) {
			hi = len(sv.Seq)
		}
		if lo > hi {
			lo = hi
		}
		out := make([]Value, hi-lo)
		for i := lo; i < hi; i++ {
			out[i-lo] = sv.Seq[i].Clone()
		}
		return VSeq(out...), nil
	case ir.CollSeqFilter:
		sv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, 0, len(sv.Seq))
		for _, item := range sv.Seq {
			keep, err := ev.invokeCallable(e, env, item)
			if err != nil {
				return VUnit(), err
			}
			if keep.Bool {
				out = append(out, item.Clone())
			}
		}
		return VSeq(out...), nil
	case ir.CollSeqMap:
		sv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, len(sv.Seq))
		for i, item := range sv.Seq {
			mapped, err := ev.invokeCallable(e, env, item)
			if err != nil {
				return VUnit(), err
			}
			out[i] = mapped
		}
		return VSeq(out...), nil
	case ir.CollSeqSort:
		sv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, len(sv.Seq))
		copy(out, sv.Seq)
		desc := e.SortOrder == ir.OrderDesc
		var sortErr error
		sort.SliceStable(out, func(i, j int) bool {
			if sortErr != nil {
				return false
			}
			a, b := out[i], out[j]
			if e.KeyFn != nil || e.Closure != nil || e.Name != "" {
				ka, err := ev.invokeSortKey(e, env, a)
				if err != nil {
					sortErr = err
					return false
				}
				kb, err := ev.invokeSortKey(e, env, b)
				if err != nil {
					sortErr = err
					return false
				}
				a, b = ka, kb
			}
			cmp := compareValues(a, b)
			if desc {
				return cmp > 0
			}
			return cmp < 0
		})
		if sortErr != nil {
			return VUnit(), sortErr
		}
		return VSeq(out...), nil
	case ir.CollMapNew:
		return VMap(map[string]Value{}), nil
	case ir.CollMapLen:
		mv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		return VUint(uint64(len(mv.Map))), nil
	case ir.CollMapHas:
		mv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		kv, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		_, ok := mv.Map[kv.String()]
		return VBool(ok), nil
	case ir.CollMapGet:
		mv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		kv, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		if v, ok := mv.Map[kv.String()]; ok {
			return VSome(v.Clone()), nil
		}
		return VNone(), nil
	case ir.CollMapPut:
		mv, err := ev.Eval(e.Target, env)
		if err != nil {
			return VUnit(), err
		}
		kv, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		vv, err := ev.Eval(e.Args[1], env)
		if err != nil {
			return VUnit(), err
		}
		cp := make(map[string]Value, len(mv.Map)+1)
		for k, v := range mv.Map {
			cp[k] = v.Clone()
		}
		cp[kv.String()] = vv
		return VMap(cp), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI collection op %q", e.CollOp)
	}
}

func (ev *Evaluator) invokeCallable(e *ir.Expr, env map[string]Value, arg Value) (Value, error) {
	if e.Closure != nil {
		cv, err := ev.Eval(e.Closure, env)
		if err != nil {
			return VUnit(), err
		}
		callEnv := cloneEnv(cv.Closure.Captures)
		if len(cv.Closure.Params) > 0 {
			callEnv[cv.Closure.Params[0].Name] = arg.Clone()
		}
		return ev.Eval(cv.Closure.Body, callEnv)
	}
	if e.Name != "" && ev.prog != nil {
		if fn := ev.prog.LookupFunc(e.Name); fn != nil {
			return ev.callFunc(fn, []Value{arg}, e.Span)
		}
	}
	return VUnit(), ir.NewDiag(ir.ErrScope, e.Span, "missing callable for %s", e.CollOp)
}

func (ev *Evaluator) invokeSortKey(e *ir.Expr, env map[string]Value, arg Value) (Value, error) {
	if e.KeyFn != nil {
		cv, err := ev.Eval(e.KeyFn, env)
		if err != nil {
			return VUnit(), err
		}
		if cv.Kind == ValClosure && cv.Closure != nil {
			callEnv := cloneEnv(cv.Closure.Captures)
			if len(cv.Closure.Params) > 0 {
				callEnv[cv.Closure.Params[0].Name] = arg.Clone()
			}
			return ev.Eval(cv.Closure.Body, callEnv)
		}
	}
	return ev.invokeCallable(e, env, arg)
}

func (ev *Evaluator) evalStringOp(e *ir.Expr, env map[string]Value) (Value, error) {
	sv, err := ev.Eval(e.Target, env)
	if err != nil {
		return VUnit(), err
	}
	s := sv.Str
	switch e.StringOp {
	case ir.StrByteLen:
		return VUint(uint64(len(s))), nil
	case ir.StrScalarLen:
		return VUint(uint64(utf8.RuneCountInString(s))), nil
	case ir.StrTrim:
		return VStr(strings.TrimSpace(s)), nil
	case ir.StrConcat:
		other, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		return VStr(s + other.Str), nil
	case ir.StrContains:
		sub, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		return VBool(strings.Contains(s, sub.Str)), nil
	case ir.StrStartsWith:
		sub, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		return VBool(strings.HasPrefix(s, sub.Str)), nil
	case ir.StrEndsWith:
		sub, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		return VBool(strings.HasSuffix(s, sub.Str)), nil
	case ir.StrEq:
		other, err := ev.Eval(e.Args[0], env)
		if err != nil {
			return VUnit(), err
		}
		return VBool(s == other.Str), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI string op %q", e.StringOp)
	}
}

func (ev *Evaluator) evalCall(e *ir.Expr, env map[string]Value) (Value, error) {
	args := make([]Value, len(e.Args))
	for i, a := range e.Args {
		v, err := ev.Eval(a, env)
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
	callEnv := make(map[string]Value, len(fn.Params))
	for i, p := range fn.Params {
		if i < len(args) {
			callEnv[p.Name] = args[i].Clone()
		}
	}
	return ev.Eval(fn.Body, callEnv)
}

func (ev *Evaluator) matchPattern(p *ir.Pattern, v Value, env map[string]Value) bool {
	if p == nil {
		return false
	}
	switch p.Kind {
	case ir.PatWildcard:
		return true
	case ir.PatVar:
		env[p.Name] = v.Clone()
		return true
	case ir.PatConst:
		cv, err := ev.Eval(p.Const, env)
		return err == nil && valueEqual(cv, v)
	case ir.PatRange:
		lo, err1 := ev.Eval(p.Low, env)
		hi, err2 := ev.Eval(p.High, env)
		return err1 == nil && err2 == nil && compareValues(v, lo) >= 0 && compareValues(v, hi) <= 0
	case ir.PatSome:
		if v.Kind != ValOption || v.Tag != "some" || v.Inner == nil {
			return false
		}
		if len(p.Sub) == 0 {
			return true
		}
		return ev.matchPattern(p.Sub[0], *v.Inner, env)
	case ir.PatNone:
		return v.Kind == ValOption && v.Tag == "none"
	case ir.PatOk:
		if v.Kind != ValResult || v.Tag != "ok" || v.Inner == nil {
			return false
		}
		if len(p.Sub) == 0 {
			return true
		}
		return ev.matchPattern(p.Sub[0], *v.Inner, env)
	case ir.PatErr:
		if v.Kind != ValResult || v.Tag != "err" || v.Inner == nil {
			return false
		}
		if len(p.Sub) == 0 {
			return true
		}
		return ev.matchPattern(p.Sub[0], *v.Inner, env)
	case ir.PatChoice:
		if v.Kind != ValChoice || v.Variant != p.Name {
			return false
		}
		for _, fp := range p.Fields {
			fv, ok := v.Record[fp.Name]
			if !ok || !ev.matchPattern(fp.Pattern, fv, env) {
				return false
			}
		}
		return true
	case ir.PatRecord:
		if v.Kind != ValRecord {
			return false
		}
		for _, fp := range p.Fields {
			fv, ok := v.Record[fp.Name]
			if !ok || !ev.matchPattern(fp.Pattern, fv, env) {
				return false
			}
		}
		return true
	case ir.PatTuple:
		if v.Kind != ValSeq || len(v.Seq) != len(p.Sub) {
			return false
		}
		for i, sub := range p.Sub {
			if !ev.matchPattern(sub, v.Seq[i], env) {
				return false
			}
		}
		return true
	default:
		return false
	}
}

func cloneEnv(src map[string]Value) map[string]Value {
	out := make(map[string]Value, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}
