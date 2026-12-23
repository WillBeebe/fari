package ui

import (
	"fmt"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// evalScope tracks lexical variable frames so StmtAssign mutates the owning
// enclosing frame while inner StmtLet / match bindings never leak outward.
type evalScope struct {
	vars   map[string]Value
	parent *evalScope
}

func newRootScope(env map[string]Value) *evalScope {
	m := make(map[string]Value, len(env))
	for k, v := range env {
		m[k] = v
	}
	return &evalScope{vars: m}
}

func (s *evalScope) child() *evalScope {
	return &evalScope{vars: make(map[string]Value), parent: s}
}

func (s *evalScope) lookup(name string) (Value, bool) {
	for cur := s; cur != nil; cur = cur.parent {
		if v, ok := cur.vars[name]; ok {
			return v, true
		}
	}
	return Value{}, false
}

func (s *evalScope) define(name string, v Value) {
	s.vars[name] = v
}

func (s *evalScope) assign(name string, v Value) bool {
	for cur := s; cur != nil; cur = cur.parent {
		if _, ok := cur.vars[name]; ok {
			cur.vars[name] = v
			return true
		}
	}
	return false
}

// formatECMAFloat64 formats f identically to ECMAScript Number::toString
// (decimal for exponents in [-6, 20], scientific without leading exponent zero outside).
func formatECMAFloat64(f float64) string {
	switch {
	case math.IsNaN(f):
		return "NaN"
	case math.IsInf(f, 1):
		return "Infinity"
	case math.IsInf(f, -1):
		return "-Infinity"
	case f == 0:
		return "0"
	}
	neg := f < 0
	absF := math.Abs(f)
	sci := strconv.FormatFloat(absF, 'e', -1, 64)
	eIdx := strings.IndexByte(sci, 'e')
	if eIdx < 0 {
		if neg {
			return "-" + sci
		}
		return sci
	}
	mant := sci[:eIdx]
	exp, err := strconv.Atoi(sci[eIdx+1:])
	if err != nil {
		return strconv.FormatFloat(f, 'g', -1, 64)
	}
	digits := strings.ReplaceAll(mant, ".", "")
	var out string
	switch {
	case exp >= -6 && exp <= 20:
		if exp < 0 {
			out = "0." + strings.Repeat("0", -exp-1) + digits
		} else if exp+1 >= len(digits) {
			out = digits + strings.Repeat("0", exp+1-len(digits))
		} else {
			out = digits[:exp+1] + "." + digits[exp+1:]
		}
	default:
		if len(digits) > 1 {
			mant = digits[:1] + "." + digits[1:]
		} else {
			mant = digits
		}
		if exp >= 0 {
			out = mant + "e+" + strconv.Itoa(exp)
		} else {
			out = mant + "e" + strconv.Itoa(exp)
		}
	}
	if neg {
		return "-" + out
	}
	return out
}

func resolveChoiceVariantFields(prog *ir.Program, typ *ir.Type, typeName, variant string, arity int) ([]ir.FieldDecl, bool) {
	findInChoice := func(ct *ir.Type) ([]ir.FieldDecl, bool) {
		if ct == nil || ct.Kind != ir.TypeChoice {
			return nil, false
		}
		for _, v := range ct.Variants {
			if v.Name == variant {
				if arity >= 0 && len(v.Fields) != arity {
					return nil, false
				}
				return v.Fields, true
			}
		}
		return nil, false
	}
	if typ != nil {
		if fields, ok := findInChoice(resolveTypeShallow(prog, typ)); ok {
			return fields, true
		}
	}
	if typeName != "" && prog != nil {
		if td := prog.LookupType(typeName); td != nil {
			if fields, ok := findInChoice(resolveTypeShallow(prog, td.Body)); ok {
				return fields, true
			}
		}
	}
	if prog != nil && typ == nil && typeName == "" {
		var found []ir.FieldDecl
		matches := 0
		for _, td := range prog.Types {
			if fields, ok := findInChoice(resolveTypeShallow(prog, td.Body)); ok {
				found = fields
				matches++
			}
		}
		if matches == 1 {
			return found, true
		}
	}
	return nil, false
}

func castNumericInt(v Value, kind ir.TypeKind, span ir.Span) (Value, error) {
	var minV, maxV int64
	var minF, maxExclF float64
	switch kind {
	case ir.TypeInt8:
		minV, maxV = math.MinInt8, math.MaxInt8
		minF, maxExclF = -128, 128
	case ir.TypeInt16:
		minV, maxV = math.MinInt16, math.MaxInt16
		minF, maxExclF = -32768, 32768
	case ir.TypeInt32:
		minV, maxV = math.MinInt32, math.MaxInt32
		minF, maxExclF = -2147483648, 2147483648
	default:
		minV, maxV = math.MinInt64, math.MaxInt64
		minF, maxExclF = -9223372036854775808.0, 9223372036854775808.0
	}
	switch v.Kind {
	case ValInt:
		if v.Int < minV || v.Int > maxV {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "cast %d out of range for %s", v.Int, kind)
		}
		return VInt(v.Int), nil
	case ValUint:
		if v.Uint > uint64(maxV) {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "cast %d out of range for %s", v.Uint, kind)
		}
		return VInt(int64(v.Uint)), nil
	case ValFloat:
		if math.IsNaN(v.Float) || math.IsInf(v.Float, 0) {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "non-finite float cast to %s", kind)
		}
		t := math.Trunc(v.Float)
		if t < minF || t >= maxExclF {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "float cast %g out of range for %s", v.Float, kind)
		}
		return VInt(int64(t)), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, span, "unsupported cast from %s to %s", v.Kind, kind)
	}
}

func castNumericUint(v Value, kind ir.TypeKind, span ir.Span) (Value, error) {
	var maxV uint64
	var maxExclF float64
	switch kind {
	case ir.TypeUInt8:
		maxV, maxExclF = math.MaxUint8, 256
	case ir.TypeUInt16:
		maxV, maxExclF = math.MaxUint16, 65536
	case ir.TypeUInt32:
		maxV, maxExclF = math.MaxUint32, 4294967296
	default:
		maxV, maxExclF = math.MaxUint64, 18446744073709551616.0
	}
	switch v.Kind {
	case ValInt:
		if v.Int < 0 || uint64(v.Int) > maxV {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "cast %d out of range for %s", v.Int, kind)
		}
		return VUint(uint64(v.Int)), nil
	case ValUint:
		if v.Uint > maxV {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "cast %d out of range for %s", v.Uint, kind)
		}
		return VUint(v.Uint), nil
	case ValFloat:
		if math.IsNaN(v.Float) || math.IsInf(v.Float, 0) {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "non-finite float cast to %s", kind)
		}
		t := math.Trunc(v.Float)
		if t < 0 || t >= maxExclF {
			return VUnit(), ir.NewDiag(ir.ErrBound, span, "float cast %g out of range for %s", v.Float, kind)
		}
		return VUint(uint64(t)), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, span, "unsupported cast from %s to %s", v.Kind, kind)
	}
}

// checkedOutput returns the bounded type and error type of a collection or text op whose
// declared output is Result<T, E>, or nil when the output is plain.
func checkedOutput(prog *ir.Program, e *ir.Expr) (okT, errT *ir.Type) {
	rt := resolveTypeShallow(prog, e.Type)
	if rt == nil || rt.Kind != ir.TypeResult {
		return nil, nil
	}
	return resolveTypeShallow(prog, rt.Elem), rt.Err
}

// splitPartMax is the longest part a str_split with a Result output accepts, or 0 for no limit.
func splitPartMax(prog *ir.Program, e *ir.Expr) uint64 {
	okT, _ := checkedOutput(prog, e)
	if okT == nil {
		return 0
	}
	if el := resolveTypeShallow(prog, okT.Elem); el != nil && el.Kind == ir.TypeUtf8 {
		return el.Max
	}
	return 0
}

// boundsErrExpr builds the E value a checked op reports, following the reference
// evaluator's defaults. The Go engine evaluates it and the client emits it, so they agree.
func boundsErrExpr(prog *ir.Program, errT *ir.Type, op string, sp ir.Span) *ir.Expr {
	fields := func(decls []ir.FieldDecl) []ir.FieldInit {
		inits := make([]ir.FieldInit, len(decls))
		for i, f := range decls {
			inits[i] = ir.FieldInit{Name: f.Name, Value: boundsErrExpr(prog, f.Type, op, sp), Span: sp}
		}
		return inits
	}
	rt := resolveTypeShallow(prog, errT)
	if rt != nil {
		switch rt.Kind {
		case ir.TypeBool:
			return ir.EBool(false, sp)
		case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
			return ir.EInt(-1, errT, sp)
		case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
			return ir.EUInt(1, errT, sp)
		case ir.TypeUtf8, ir.TypeBytes:
			msg := fmt.Sprintf("%s out of bounds", op)
			if rt.Max > 0 && uint64(len(msg)) > rt.Max {
				msg = msg[:rt.Max]
			}
			if uint64(len(msg)) < rt.Min {
				msg += strings.Repeat(" ", int(rt.Min)-len(msg))
			}
			if rt.Kind == ir.TypeBytes {
				return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstBytes, BytesVal: []byte(msg), Type: errT, Span: sp}
			}
			return ir.EStr(msg, rt.Max, sp)
		case ir.TypeRecord:
			return &ir.Expr{Kind: ir.ExprRecord, TypeName: rt.Name, Fields: fields(rt.Fields), Type: errT, Span: sp}
		case ir.TypeChoice:
			if len(rt.Variants) > 0 {
				v := rt.Variants[0]
				return &ir.Expr{Kind: ir.ExprChoice, TypeName: rt.Name, Variant: v.Name, Fields: fields(v.Fields), Type: errT, Span: sp}
			}
		}
	}
	return &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstUnit, Type: errT, Span: sp}
}

// opName is the collection or text op e performs, as named in its messages.
func opName(e *ir.Expr) string {
	if e.Kind == ir.ExprStringOp {
		return string(e.StringOp)
	}
	return string(e.CollOp)
}

// boundedOut wraps the collection or text an op produced in its declared Result, if it has one.
func (ev *Evaluator) boundedOut(e *ir.Expr, out Value) (Value, error) {
	okT, _ := checkedOutput(ev.prog, e)
	if okT == nil {
		return out, nil
	}
	n := uint64(len(out.Seq))
	switch out.Kind {
	case ValMap:
		n = uint64(len(out.Map))
	case ValStr:
		n = uint64(len(out.Str))
	}
	if n < okT.Min || n > okT.Max {
		return ev.boundsErr(e)
	}
	return VOk(out), nil
}

func (ev *Evaluator) boundsErr(e *ir.Expr) (Value, error) {
	_, errT := checkedOutput(ev.prog, e)
	v, err := ev.eval(boundsErrExpr(ev.prog, errT, opName(e), e.Span), newRootScope(nil))
	if err != nil {
		return VUnit(), err
	}
	return VErr(v), nil
}

// sliceRange evaluates the two indices of a slice op and clamps them to n. An inverted range
// gives ok=false for a Result output and an error for a plain one.
func (ev *Evaluator) sliceRange(e *ir.Expr, sc *evalScope, n int) (lo, hi uint64, ok bool, err error) {
	loV, err := ev.eval(e.Args[0], sc)
	if err != nil {
		return 0, 0, false, err
	}
	hiV, err := ev.eval(e.Args[1], sc)
	if err != nil {
		return 0, 0, false, err
	}
	lo, hi = uintIndexFromValue(loV), uintIndexFromValue(hiV)
	if lo > hi {
		if okT, _ := checkedOutput(ev.prog, e); okT != nil {
			return 0, 0, false, nil
		}
		return 0, 0, false, ir.NewDiag(ir.ErrBound, e.Span, "%s range [%d:%d] is inverted", opName(e), lo, hi)
	}
	return min(lo, uint64(n)), min(hi, uint64(n)), true, nil
}

func intIndexFromValue(v Value) int {
	if v.Kind == ValInt {
		return int(v.Int)
	}
	return int(v.Uint)
}

// uintIndexFromValue keeps the full UInt64 range, unlike intIndexFromValue; a negative index is 0.
func uintIndexFromValue(v Value) uint64 {
	if v.Kind == ValInt {
		return uint64(max(v.Int, 0))
	}
	return v.Uint
}

func (ev *Evaluator) evalCollOp(e *ir.Expr, sc *evalScope) (Value, error) {
	switch e.CollOp {
	case ir.CollSeqLen:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		return VUint(uint64(len(sv.Seq))), nil
	case ir.CollSeqGet:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		iv, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		idx := intIndexFromValue(iv)
		if idx < 0 || idx >= len(sv.Seq) {
			return VNone(), nil
		}
		return VSome(sv.Seq[idx].Clone()), nil
	case ir.CollSeqAppend:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		elem, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		out := append(append([]Value(nil), sv.Seq...), elem)
		return ev.boundedOut(e, VSeq(out...))
	case ir.CollSeqConcat:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		other, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, 0, len(sv.Seq)+len(other.Seq))
		out = append(out, sv.Seq...)
		out = append(out, other.Seq...)
		return ev.boundedOut(e, VSeq(out...))
	case ir.CollSeqReverse:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, len(sv.Seq))
		for i := range sv.Seq {
			out[len(sv.Seq)-1-i] = sv.Seq[i].Clone()
		}
		return VSeq(out...), nil
	case ir.CollSeqSlice:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		lo, hi, ok, err := ev.sliceRange(e, sc, len(sv.Seq))
		if err != nil {
			return VUnit(), err
		}
		if !ok {
			return ev.boundsErr(e)
		}
		out := make([]Value, hi-lo)
		for i := range out {
			out[i] = sv.Seq[lo+uint64(i)].Clone()
		}
		return ev.boundedOut(e, VSeq(out...))
	case ir.CollSeqFilter:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, 0, len(sv.Seq))
		for _, item := range sv.Seq {
			keep, err := ev.invokeCallable(e, sc, item)
			if err != nil {
				return VUnit(), err
			}
			if keep.Bool {
				out = append(out, item.Clone())
			}
		}
		return VSeq(out...), nil
	case ir.CollSeqMap:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, len(sv.Seq))
		for i, item := range sv.Seq {
			mapped, err := ev.invokeCallable(e, sc, item)
			if err != nil {
				return VUnit(), err
			}
			out[i] = mapped
		}
		return VSeq(out...), nil
	case ir.CollSeqZip:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		ov, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		n := min(len(sv.Seq), len(ov.Seq))
		out := make([]Value, n)
		for i := 0; i < n; i++ {
			out[i] = VSeq(sv.Seq[i].Clone(), ov.Seq[i].Clone())
		}
		return VSeq(out...), nil
	case ir.CollSeqPartition:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		yes := make([]Value, 0, len(sv.Seq))
		no := make([]Value, 0, len(sv.Seq))
		for _, item := range sv.Seq {
			keep, err := ev.invokeCallable(e, sc, item)
			if err != nil {
				return VUnit(), err
			}
			if keep.Bool {
				yes = append(yes, item.Clone())
			} else {
				no = append(no, item.Clone())
			}
		}
		return VSeq(VSeq(yes...), VSeq(no...)), nil
	case ir.CollSeqDistinct:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		hasKeyFn := e.KeyFn != nil || e.Closure != nil || e.Name != ""
		out := make([]Value, 0, len(sv.Seq))
		seenKeys := make([]Value, 0, len(sv.Seq))
		for _, item := range sv.Seq {
			key := item
			if hasKeyFn {
				key, err = ev.invokeSortKey(e, sc, item)
				if err != nil {
					return VUnit(), err
				}
			}
			dup := false
			for _, prev := range seenKeys {
				if valueEqual(prev, key) {
					dup = true
					break
				}
			}
			if !dup {
				seenKeys = append(seenKeys, key.Clone())
				out = append(out, item.Clone())
			}
		}
		return VSeq(out...), nil
	case ir.CollSeqSort:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, len(sv.Seq))
		for i := range sv.Seq {
			out[i] = sv.Seq[i].Clone()
		}
		desc := e.SortOrder == ir.OrderDesc
		arity := ev.sortCallableArity(e)
		var sortErr error
		sort.SliceStable(out, func(i, j int) bool {
			if sortErr != nil {
				return false
			}
			a, b := out[i], out[j]
			if arity == 2 {
				if desc {
					a, b = b, a
				}
				cv, err := ev.invokeComparator(e, sc, a, b)
				if err != nil {
					sortErr = err
					return false
				}
				if cv.Kind == ValBool {
					return cv.Bool
				}
				return cv.Int < 0
			}
			if e.KeyFn != nil || e.Closure != nil || e.Name != "" {
				ka, err := ev.invokeSortKey(e, sc, a)
				if err != nil {
					sortErr = err
					return false
				}
				kb, err := ev.invokeSortKey(e, sc, b)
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
		mv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		return VUint(uint64(len(mv.Map))), nil
	case ir.CollMapHas:
		mv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		kv, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		_, ok := mv.Map[kv.String()]
		return VBool(ok), nil
	case ir.CollMapGet:
		mv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		kv, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		if v, ok := mv.Map[kv.String()]; ok {
			return VSome(v.Clone()), nil
		}
		return VNone(), nil
	case ir.CollMapPut:
		mv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		kv, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		keyStr := kv.String()
		if isUnsafeJSKey(keyStr) {
			return VUnit(), ir.NewDiag(ir.ErrSyntax, e.Span, "forbidden map key %q", keyStr)
		}
		vv, err := ev.eval(e.Args[1], sc)
		if err != nil {
			return VUnit(), err
		}
		cp := make(map[string]Value, len(mv.Map)+1)
		for k, v := range mv.Map {
			cp[k] = v.Clone()
		}
		cp[keyStr] = vv
		return ev.boundedOut(e, VMap(cp))
	case ir.CollMapDelete:
		mv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		kv, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		delKey := kv.String()
		cp := make(map[string]Value, len(mv.Map))
		for k, v := range mv.Map {
			if k != delKey {
				cp[k] = v.Clone()
			}
		}
		return VMap(cp), nil
	case ir.CollMapKeys:
		mv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		keys := make([]string, 0, len(mv.Map))
		for k := range mv.Map {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]Value, len(keys))
		for i, k := range keys {
			out[i] = VStr(k)
		}
		return VSeq(out...), nil
	case ir.CollMapEntries:
		mv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		keys := make([]string, 0, len(mv.Map))
		for k := range mv.Map {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		out := make([]Value, len(keys))
		for i, k := range keys {
			out[i] = VSeq(VStr(k), mv.Map[k].Clone())
		}
		return VSeq(out...), nil
	case ir.CollSetNew:
		return VSeq(), nil
	case ir.CollSetLen:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		return VUint(uint64(len(sv.Seq))), nil
	case ir.CollSetHas:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		elem, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		return VBool(setContains(sv.Seq, elem)), nil
	case ir.CollSetAdd:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		elem, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		return ev.boundedOut(e, VSeq(setInsertSorted(sv.Seq, elem)...))
	case ir.CollSetRemove:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		elem, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, 0, len(sv.Seq))
		for _, v := range sv.Seq {
			if !valueEqual(v, elem) {
				out = append(out, v.Clone())
			}
		}
		return VSeq(out...), nil
	case ir.CollSetUnion:
		av, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		bv, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, len(av.Seq))
		for i, v := range av.Seq {
			out[i] = v.Clone()
		}
		for _, v := range bv.Seq {
			out = setInsertSorted(out, v)
		}
		return ev.boundedOut(e, VSeq(out...))
	case ir.CollSetIntersect:
		av, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		bv, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, 0, min(len(av.Seq), len(bv.Seq)))
		for _, v := range av.Seq {
			if setContains(bv.Seq, v) {
				out = setInsertSorted(out, v)
			}
		}
		return ev.boundedOut(e, VSeq(out...))
	case ir.CollSetDiff:
		av, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		bv, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, 0, len(av.Seq))
		for _, v := range av.Seq {
			if !setContains(bv.Seq, v) {
				out = setInsertSorted(out, v)
			}
		}
		return ev.boundedOut(e, VSeq(out...))
	case ir.CollSetItems:
		sv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, len(sv.Seq))
		for i, v := range sv.Seq {
			out[i] = v.Clone()
		}
		return VSeq(out...), nil
	case ir.CollQueueNew:
		return VSeq(), nil
	case ir.CollQueueLen:
		qv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		return VUint(uint64(len(qv.Seq))), nil
	case ir.CollQueuePush:
		qv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		elem, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		out := make([]Value, 0, len(qv.Seq)+1)
		for _, v := range qv.Seq {
			out = append(out, v.Clone())
		}
		out = append(out, elem)
		return ev.boundedOut(e, VSeq(out...))
	case ir.CollQueuePeek:
		qv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		if len(qv.Seq) == 0 {
			return VNone(), nil
		}
		return VSome(qv.Seq[0].Clone()), nil
	case ir.CollQueuePop:
		qv, err := ev.eval(e.Target, sc)
		if err != nil {
			return VUnit(), err
		}
		mode := queuePopMode(ev.prog, e.Type)
		if len(qv.Seq) == 0 {
			if mode == "option_elem" || mode == "option_pair" {
				return VNone(), nil
			}
			return VSeq(VNone(), VSeq()), nil
		}
		head := qv.Seq[0].Clone()
		rest := make([]Value, len(qv.Seq)-1)
		for i := 1; i < len(qv.Seq); i++ {
			rest[i-1] = qv.Seq[i].Clone()
		}
		switch mode {
		case "option_elem":
			return VSome(head), nil
		case "option_pair":
			return VSome(VSeq(head, VSeq(rest...))), nil
		default:
			return VSeq(VSome(head), VSeq(rest...)), nil
		}
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI collection op %q", e.CollOp)
	}
}

func queuePopMode(prog *ir.Program, t *ir.Type) string {
	rt := resolveTypeShallow(prog, t)
	if rt == nil {
		return "pair"
	}
	if rt.Kind == ir.TypeOption {
		inner := resolveTypeShallow(prog, rt.Elem)
		if inner != nil && inner.Kind == ir.TypeTuple && len(inner.Elems) == 2 {
			if q := resolveTypeShallow(prog, inner.Elems[1]); q != nil && q.Kind == ir.TypeQueue {
				return "option_pair"
			}
		}
		return "option_elem"
	}
	return "pair"
}

func resolveTypeShallow(prog *ir.Program, t *ir.Type) *ir.Type {
	for depth := 0; depth < 32 && t != nil && t.Kind == ir.TypeNamed && prog != nil; depth++ {
		td := prog.LookupType(t.Name)
		if td == nil || td.Body == nil {
			break
		}
		t = td.Body
	}
	return t
}

func setContains(seq []Value, elem Value) bool {
	for _, v := range seq {
		if valueEqual(v, elem) {
			return true
		}
	}
	return false
}

func setInsertSorted(seq []Value, elem Value) []Value {
	if setContains(seq, elem) {
		out := make([]Value, len(seq))
		for i, v := range seq {
			out[i] = v.Clone()
		}
		return out
	}
	out := make([]Value, 0, len(seq)+1)
	inserted := false
	for _, v := range seq {
		if !inserted && compareValues(elem, v) < 0 {
			out = append(out, elem.Clone())
			inserted = true
		}
		out = append(out, v.Clone())
	}
	if !inserted {
		out = append(out, elem.Clone())
	}
	return out
}

func (ev *Evaluator) sortCallableArity(e *ir.Expr) int {
	if e.Closure != nil && e.Closure.Kind == ir.ExprMakeClosure {
		return len(e.Closure.Params)
	}
	if e.Name != "" && ev.prog != nil {
		if fn := ev.prog.LookupFunc(e.Name); fn != nil {
			return len(fn.Params)
		}
	}
	return 1
}

func (ev *Evaluator) invokeCallable(e *ir.Expr, sc *evalScope, arg Value) (Value, error) {
	if e.Closure != nil {
		cv, err := ev.eval(e.Closure, sc)
		if err != nil {
			return VUnit(), err
		}
		callScope := newRootScope(cv.Closure.Captures)
		if len(cv.Closure.Params) > 0 {
			callScope.define(cv.Closure.Params[0].Name, arg.Clone())
		}
		return ev.eval(cv.Closure.Body, callScope)
	}
	if e.Name != "" && ev.prog != nil {
		if fn := ev.prog.LookupFunc(e.Name); fn != nil {
			return ev.callFunc(fn, []Value{arg}, e.Span)
		}
	}
	return VUnit(), ir.NewDiag(ir.ErrScope, e.Span, "missing callable for %s", e.CollOp)
}

func (ev *Evaluator) invokeComparator(e *ir.Expr, sc *evalScope, a, b Value) (Value, error) {
	if e.Closure != nil {
		cv, err := ev.eval(e.Closure, sc)
		if err != nil {
			return VUnit(), err
		}
		callScope := newRootScope(cv.Closure.Captures)
		if len(cv.Closure.Params) >= 2 {
			callScope.define(cv.Closure.Params[0].Name, a.Clone())
			callScope.define(cv.Closure.Params[1].Name, b.Clone())
		}
		return ev.eval(cv.Closure.Body, callScope)
	}
	if e.Name != "" && ev.prog != nil {
		if fn := ev.prog.LookupFunc(e.Name); fn != nil {
			return ev.callFunc(fn, []Value{a, b}, e.Span)
		}
	}
	return VUnit(), ir.NewDiag(ir.ErrScope, e.Span, "missing comparator for %s", e.CollOp)
}

func (ev *Evaluator) invokeSortKey(e *ir.Expr, sc *evalScope, arg Value) (Value, error) {
	if e.KeyFn != nil {
		cv, err := ev.eval(e.KeyFn, sc)
		if err != nil {
			return VUnit(), err
		}
		if cv.Kind == ValClosure && cv.Closure != nil {
			callScope := newRootScope(cv.Closure.Captures)
			if len(cv.Closure.Params) > 0 {
				callScope.define(cv.Closure.Params[0].Name, arg.Clone())
			}
			return ev.eval(cv.Closure.Body, callScope)
		}
	}
	return ev.invokeCallable(e, sc, arg)
}

// withTarget returns e with its first argument as the target when it has none: the frontend
// lowers str_join(list, sep) to two arguments, and list.join(sep) to a target and one.
func withTarget(e *ir.Expr) *ir.Expr {
	if e.Target != nil || len(e.Args) == 0 {
		return e
	}
	out := *e
	out.Target, out.Args = e.Args[0], e.Args[1:]
	return &out
}

func (ev *Evaluator) evalStringOp(e *ir.Expr, sc *evalScope) (Value, error) {
	e = withTarget(e)
	sv, err := ev.eval(e.Target, sc)
	if err != nil {
		return VUnit(), err
	}
	s := sv.Str
	switch e.StringOp {
	case ir.StrByteLen:
		return VUint(uint64(len(s))), nil
	case ir.StrScalarLen:
		return VUint(uint64(utf8.RuneCountInString(s))), nil
	case ir.StrByteAt:
		iv, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		idx := intIndexFromValue(iv)
		if idx < 0 || idx >= len(s) {
			return VNone(), nil
		}
		return VSome(VUint(uint64(s[idx]))), nil
	case ir.StrScalarAt:
		iv, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		idx := intIndexFromValue(iv)
		runes := []rune(s)
		if idx < 0 || idx >= len(runes) {
			return VNone(), nil
		}
		return VSome(VUint(uint64(runes[idx]))), nil
	case ir.StrByteSlice:
		lo, hi, ok, err := ev.sliceRange(e, sc, len(s))
		if err != nil {
			return VUnit(), err
		}
		if !ok {
			return ev.boundsErr(e)
		}
		sub := s[lo:hi]
		if !utf8.ValidString(sub) {
			if okT, _ := checkedOutput(ev.prog, e); okT != nil {
				return ev.boundsErr(e)
			}
			return VUnit(), ir.NewDiag(ir.ErrBound, e.Span, "byte_slice [%d:%d] splits a UTF-8 scalar", lo, hi)
		}
		return ev.boundedOut(e, VStr(sub))
	case ir.StrScalarSlice:
		runes := []rune(s)
		lo, hi, ok, err := ev.sliceRange(e, sc, len(runes))
		if err != nil {
			return VUnit(), err
		}
		if !ok {
			return ev.boundsErr(e)
		}
		return ev.boundedOut(e, VStr(string(runes[lo:hi])))
	case ir.StrSplit:
		sep, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		parts := strings.Split(s, sep.Str)
		out := make([]Value, len(parts))
		partMax := splitPartMax(ev.prog, e)
		for i, p := range parts {
			if partMax > 0 && uint64(len(p)) > partMax {
				return ev.boundsErr(e)
			}
			out[i] = VStr(p)
		}
		return ev.boundedOut(e, VSeq(out...))
	case ir.StrJoin:
		sep, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		parts := make([]string, len(sv.Seq))
		for i, item := range sv.Seq {
			parts[i] = item.String()
		}
		return ev.boundedOut(e, VStr(strings.Join(parts, sep.Str)))
	case ir.StrTrim:
		return VStr(strings.TrimSpace(s)), nil
	case ir.StrConcat:
		other, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		return ev.boundedOut(e, VStr(s+other.Str))
	case ir.StrContains:
		sub, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		return VBool(strings.Contains(s, sub.Str)), nil
	case ir.StrStartsWith:
		sub, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		return VBool(strings.HasPrefix(s, sub.Str)), nil
	case ir.StrEndsWith:
		sub, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		return VBool(strings.HasSuffix(s, sub.Str)), nil
	case ir.StrEq:
		other, err := ev.eval(e.Args[0], sc)
		if err != nil {
			return VUnit(), err
		}
		return VBool(s == other.Str), nil
	default:
		return VUnit(), ir.NewDiag(ir.ErrTarget, e.Span, "unsupported UI string op %q", e.StringOp)
	}
}
