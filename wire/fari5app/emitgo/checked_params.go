package emitgo

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// A function checks its parameters against their declared bounds on entry. When
// it passes one of them on unchanged, the callee need not check it again: bound
// names are immutable and plain data has no interior mutation. That matters for
// Utf8, where each check scans the whole string.
//
// Call sites pass the callee a bit per parameter that is already checked. Any
// other argument, including the result of an operation or a call, is still
// checked by the callee, so this relies on nothing about how it was computed.

// maxCheckedParams is the number of parameters a uint64 mask can describe.
const maxCheckedParams = 64

// funcChunk defers the choice of a function's header until every call site has
// been emitted and it is known whether any of them passes a checked parameter.
type funcChunk struct {
	fnName string
	// plain and masked are alternative openings, up to and including the
	// parameter checks. Both are followed by rest.
	plain, masked, rest string
}

func (e *emitter) checkedImplFuncName(name string) string {
	if n, ok := e.checkedImplNames[name]; ok {
		return n
	}
	if e.checkedImplNames == nil {
		e.checkedImplNames = make(map[string]string)
	}
	n := e.allocTopName("f5Checked_"+toSafeFrag(name), false)
	e.checkedImplNames[name] = n
	return n
}

func (e *emitter) writeFuncChunks() {
	for _, ch := range e.funcChunks {
		if e.neededCheckedImpls[ch.fnName] {
			e.funcsBuf.WriteString(ch.masked)
		} else {
			e.funcsBuf.WriteString(ch.plain)
		}
		e.funcsBuf.WriteString(ch.rest)
	}
	e.funcChunks = nil
}

// emitParamChecks writes the entry checks for fn and marks each checked
// parameter so calls in the body can pass it on. With masked set, a check is
// skipped when the caller set the parameter's bit in f5Checked.
func (e *emitter) emitParamChecks(b *strings.Builder, fn *ir.FuncDecl, order []*lexBinding, masked bool) {
	for i, p := range fn.Params {
		vb := order[i]
		fmt.Fprintf(b, "\t_ = %s\n", vb.goVar)
		vFn := e.ensureValidator(p.Type)
		if vFn == "" {
			continue
		}
		vb.checked = e.isPlainData(p.Type, nil)
		guard := masked && vb.checked && i < maxCheckedParams
		if guard {
			fmt.Fprintf(b, "\tif f5Checked&%#x == 0 {\n", uint64(1)<<i)
		}
		fmt.Fprintf(b, "\tif err := %s(%s); err != nil {\n", vFn, vb.goVar)
		fmt.Fprintf(b, "\t\tpanic(F5TrapError{Code: %q, Message: err.Error()})\n", string(ir.ErrBound))
		b.WriteString("\t}\n")
		if guard {
			b.WriteString("\t}\n")
		}
	}
}

// checkedArgMask reports which arguments of a call are enclosing-function
// parameters whose entry check already covers the callee's.
func (c *exprCompiler) checkedArgMask(scope *lexScope, callee *ir.FuncDecl, args []*ir.Expr) uint64 {
	var mask uint64
	for i, a := range args {
		if i >= len(callee.Params) || i >= maxCheckedParams {
			break
		}
		if a == nil || (a.Kind != ir.ExprVar && a.Kind != ir.ExprMove) {
			continue
		}
		b := scope.lookup(a.Name)
		if b != nil && b.checked && !b.mutable && c.em.checkCovers(b.typ, callee.Params[i].Type) {
			mask |= uint64(1) << i
		}
	}
	return mask
}

// checkCovers reports whether every value that passes have's check passes want's.
func (e *emitter) checkCovers(have, want *ir.Type) bool {
	if e.ensureValidator(want) == "" {
		return false // Nothing to skip.
	}
	h, w := e.resolveAlias(have), e.resolveAlias(want)
	if h == nil || w == nil {
		return false
	}
	if h.Kind == w.Kind && (h.Kind == ir.TypeUtf8 || h.Kind == ir.TypeBytes) {
		// A Max of zero is unchecked.
		return h.Min >= w.Min && (w.Max == 0 || h.Max != 0 && h.Max <= w.Max)
	}
	return e.validatorTypeKey(have, map[string]bool{}) == e.validatorTypeKey(want, map[string]bool{})
}

// isPlainData reports whether t holds only immutable values. Arenas, closures,
// actors and other handles can change, or carry state no check looks at.
func (e *emitter) isPlainData(t *ir.Type, seen map[string]bool) bool {
	if t == nil {
		return false
	}
	if t.Kind == ir.TypeNamed {
		td := e.prog.LookupType(t.Name)
		if td == nil || td.Opaque || len(td.Params) > 0 || td.Body == nil || seen[t.Name] {
			return false
		}
		next := map[string]bool{t.Name: true}
		for n := range seen {
			next[n] = true
		}
		return e.isPlainData(td.Body, next)
	}
	all := func(ts ...*ir.Type) bool {
		for _, el := range ts {
			if !e.isPlainData(el, seen) {
				return false
			}
		}
		return true
	}
	fields := func(fs []ir.FieldDecl) bool {
		for _, f := range fs {
			if !e.isPlainData(f.Type, seen) {
				return false
			}
		}
		return true
	}
	switch t.Kind {
	case ir.TypeUnit, ir.TypeBool,
		ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeFixed, ir.TypeFloat64, ir.TypeTimestamp, ir.TypeDuration,
		ir.TypeUtf8, ir.TypeBytes:
		return true
	case ir.TypeOption, ir.TypeSeq, ir.TypeSet, ir.TypeQueue:
		return all(t.Elem)
	case ir.TypeResult:
		return all(t.Elem, t.Err)
	case ir.TypeMap:
		return all(t.Key, t.Elem)
	case ir.TypeTuple:
		return all(t.Elems...)
	case ir.TypeRecord:
		return fields(t.Fields)
	case ir.TypeChoice:
		for _, v := range t.Variants {
			if !fields(v.Fields) {
				return false
			}
		}
		return true
	default:
		return false
	}
}
