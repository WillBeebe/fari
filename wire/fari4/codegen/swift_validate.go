package codegen

import (
	"fmt"
	"math"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const swiftLibMaxAliasDepth = 64

func swiftLibConstUint64Bounds(low, high spec.NatExpr) (uint64, uint64, bool) {
	lo, lok := low.IsConst()
	hi, hok := high.IsConst()
	if !lok || !hok || !lo.IsUint64() || !hi.IsUint64() {
		return 0, 0, false
	}
	return lo.Uint64(), hi.Uint64(), true
}

func swiftLibUint64RangeCond(expr string, lo, hi uint64) string {
	if lo == 0 && hi == math.MaxUint64 {
		return ""
	}
	if lo == 0 {
		return fmt.Sprintf("%s > %d", expr, hi)
	}
	if hi == math.MaxUint64 {
		return fmt.Sprintf("%s < %d", expr, lo)
	}
	return fmt.Sprintf("%s < %d || %s > %d", expr, lo, expr, hi)
}

func (e *swiftLibEmitter) hasValidateMethod(t spec.Type) bool {
	if t == nil {
		return false
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TOption, *spec.TResult:
		return true
	case *spec.TNominal:
		if _, ok := e.choices[x.ID.Name]; ok {
			return true
		}
		if _, ok := e.records[x.ID.Name]; ok {
			return true
		}
		if td, ok := e.types[x.ID.Name]; ok {
			if td.Opaque {
				return true
			}
			body, _ := spec.UnwrapLabel(spec.Deref(td.Body))
			if _, isQty := body.(*spec.TQuantity); isQty {
				return true
			}
		}
		return x.ID.Name == "Line" || x.ID.Name == "Verdict" || x.ID.Name == "Ruling" ||
			x.ID.Name == "RangeError" || x.ID.Name == "ArithError"
	default:
		return false
	}
}

func (e *swiftLibEmitter) needsValidation(t spec.Type) bool {
	return e.needsValidationDepth(t, 0)
}

func (e *swiftLibEmitter) needsValidationDepth(t spec.Type, depth int) bool {
	if t == nil || depth > swiftLibMaxAliasDepth {
		return false
	}
	if e.hasValidateMethod(t) {
		return true
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TQuantity:
		lo, hi, ok := swiftLibConstUint64Bounds(x.Low, x.High)
		return ok && swiftLibUint64RangeCond("x", lo, hi) != ""
	case *spec.TFin:
		c, ok := x.N.IsConst()
		return ok && c.IsUint64()
	case *spec.TBytes:
		if x.Kind == spec.BytesAscii {
			return true
		}
		lo, hi, ok := swiftLibConstUint64Bounds(x.Low, x.High)
		return ok && swiftLibUint64RangeCond("x", lo, hi) != ""
	case *spec.TSeq:
		if lo, hi, ok := swiftLibConstUint64Bounds(x.Low, x.High); ok && swiftLibUint64RangeCond("x", lo, hi) != "" {
			return true
		}
		return e.needsValidationDepth(x.Elem, depth+1)
	case *spec.TTuple:
		for _, el := range x.Elems {
			if e.needsValidationDepth(el, depth+1) {
				return true
			}
		}
		return false
	case *spec.TRecord:
		return len(x.Fields) > 0
	case *spec.TVar:
		return true
	default:
		return false
	}
}

func (e *swiftLibEmitter) needsInlineValidation(t spec.Type) bool {
	if t == nil {
		return false
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TOption:
		return e.needsInlineValidation(x.Elem)
	case *spec.TResult:
		return e.needsInlineValidation(x.Ok) || e.needsInlineValidation(x.Err)
	case *spec.TNominal:
		if x.ID.Name == "Verdict" {
			if _, defined := e.choices["Verdict"]; !defined {
				for _, a := range swiftLibTypeArgsOf(x) {
					if e.needsInlineValidation(a) {
						return true
					}
				}
			}
		}
		if x.ID.Name == "Ruling" {
			if _, defined := e.records["Ruling"]; !defined {
				for _, a := range swiftLibTypeArgsOf(x) {
					if e.needsInlineValidation(a) {
						return true
					}
				}
				if _, ok := swiftLibRulingMaxRecourse(x); ok {
					return true
				}
			}
		}
		return false
	default:
		return !e.hasValidateMethod(t) && e.needsValidation(t)
	}
}

func (e *swiftLibEmitter) emitValidationStmt(expr string, t spec.Type, indent string) {
	e.emitValidation(expr, t, indent, 0)
}

func (e *swiftLibEmitter) emitValidation(expr string, t spec.Type, indent string, depth int) {
	if t == nil || depth > swiftLibMaxAliasDepth {
		return
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TNominal:
		if e.hasValidateMethod(u) {
			fmt.Fprintf(&e.body, "%stry %s.validate()\n", indent, expr)
		}
		if x.ID.Name == "Verdict" {
			if _, defined := e.choices["Verdict"]; !defined {
				targs := swiftLibTypeArgsOf(x)
				cases := []string{"grant", "`defer`", "escalate"}
				for i, c := range cases {
					if i < len(targs) && e.needsInlineValidation(targs[i]) {
						iv := e.freshTmp()
						fmt.Fprintf(&e.body, "%sif case .%s(let %s) = %s {\n", indent, c, iv, expr)
						e.emitValidation(iv, targs[i], indent+"    ", depth+1)
						fmt.Fprintf(&e.body, "%s}\n", indent)
					}
				}
			}
		}
		if x.ID.Name == "Ruling" {
			if _, defined := e.records["Ruling"]; !defined {
				targs := swiftLibTypeArgsOf(x)
				if len(targs) >= 3 && (e.needsInlineValidation(targs[0]) || e.needsInlineValidation(targs[1]) || e.needsInlineValidation(targs[2])) {
					vv := e.freshTmp()
					fmt.Fprintf(&e.body, "%slet %s = %s.verdict\n", indent, vv, expr)
					cases := []string{"grant", "`defer`", "escalate"}
					for i, c := range cases {
						if e.needsInlineValidation(targs[i]) {
							iv := e.freshTmp()
							fmt.Fprintf(&e.body, "%sif case .%s(let %s) = %s {\n", indent, c, iv, vv)
							e.emitValidation(iv, targs[i], indent+"    ", depth+1)
							fmt.Fprintf(&e.body, "%s}\n", indent)
						}
					}
				}
				maxN, hasMaxN := swiftLibRulingMaxRecourse(x)
				needElem := len(targs) >= 4 && e.needsInlineValidation(targs[3])
				if hasMaxN || needElem {
					rv := e.freshTmp()
					fmt.Fprintf(&e.body, "%slet %s = %s.recourse\n", indent, rv, expr)
					if hasMaxN {
						fmt.Fprintf(&e.body, "%sif UInt64(%s.count) > %d {\n%s    throw %s.validation(\"recourse length \\(%s.count) exceeds %d\")\n%s}\n",
							indent, rv, maxN, indent, e.errorTypeRef(), rv, maxN, indent)
					}
					if needElem {
						ev := e.freshTmp()
						fmt.Fprintf(&e.body, "%sfor %s in %s {\n", indent, ev, rv)
						e.emitValidation(ev, targs[3], indent+"    ", depth+1)
						fmt.Fprintf(&e.body, "%s}\n", indent)
					}
				}
			}
		}
	case *spec.TOption:
		fmt.Fprintf(&e.body, "%stry %s.validate()\n", indent, expr)
		if e.needsInlineValidation(x.Elem) {
			iv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif case .some(let %s) = %s {\n", indent, iv, expr)
			e.emitValidation(iv, x.Elem, indent+"    ", depth+1)
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
	case *spec.TResult:
		fmt.Fprintf(&e.body, "%stry %s.validate()\n", indent, expr)
		if e.needsInlineValidation(x.Ok) {
			iv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif case .ok(let %s) = %s {\n", indent, iv, expr)
			e.emitValidation(iv, x.Ok, indent+"    ", depth+1)
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
		if e.needsInlineValidation(x.Err) {
			iv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif case .err(let %s) = %s {\n", indent, iv, expr)
			e.emitValidation(iv, x.Err, indent+"    ", depth+1)
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
	case *spec.TQuantity:
		if lo, hi, ok := swiftLibConstUint64Bounds(x.Low, x.High); ok {
			if cond := swiftLibUint64RangeCond(expr, lo, hi); cond != "" {
				fmt.Fprintf(&e.body, "%sif %s {\n%s    throw %s.validation(\"value \\(%s) outside [%d,%d]\")\n%s}\n",
					indent, cond, indent, e.errorTypeRef(), expr, lo, hi, indent)
			}
		}
	case *spec.TFin:
		if c, ok := x.N.IsConst(); ok && c.IsUint64() {
			n := c.Uint64()
			if n == 0 {
				fmt.Fprintf(&e.body, "%sthrow %s.validation(\"uninhabited Fin<0>\")\n", indent, e.errorTypeRef())
			} else {
				fmt.Fprintf(&e.body, "%sif %s >= %d {\n%s    throw %s.validation(\"Fin index \\(%s) out of range [0,%d)\")\n%s}\n",
					indent, expr, n, indent, e.errorTypeRef(), expr, n, indent)
			}
		}
	case *spec.TBytes:
		lenExpr := fmt.Sprintf("UInt64(%s.utf8.count)", expr)
		if x.Kind == spec.BytesRaw {
			lenExpr = fmt.Sprintf("UInt64(%s.count)", expr)
		}
		if lo, hi, ok := swiftLibConstUint64Bounds(x.Low, x.High); ok {
			if cond := swiftLibUint64RangeCond(lenExpr, lo, hi); cond != "" {
				fmt.Fprintf(&e.body, "%sif %s {\n%s    throw %s.validation(\"length \\(%s) outside [%d,%d]\")\n%s}\n",
					indent, cond, indent, e.errorTypeRef(), lenExpr, lo, hi, indent)
			}
		}
		if x.Kind == spec.BytesAscii {
			fmt.Fprintf(&e.body, "%sif !%s.utf8.allSatisfy({ $0 <= 0x7F }) {\n%s    throw %s.validation(\"invalid ASCII string: non-ASCII byte\")\n%s}\n",
				indent, expr, indent, e.errorTypeRef(), indent)
		}
	case *spec.TSeq:
		if lo, hi, ok := swiftLibConstUint64Bounds(x.Low, x.High); ok {
			if cond := swiftLibUint64RangeCond(fmt.Sprintf("UInt64(%s.count)", expr), lo, hi); cond != "" {
				fmt.Fprintf(&e.body, "%sif %s {\n%s    throw %s.validation(\"sequence length \\(%s.count) outside [%d,%d]\")\n%s}\n",
					indent, cond, indent, e.errorTypeRef(), expr, lo, hi, indent)
			}
		}
		if e.needsValidationDepth(x.Elem, depth+1) {
			ev := e.freshTmp()
			fmt.Fprintf(&e.body, "%sfor %s in %s {\n", indent, ev, expr)
			e.emitValidation(ev, x.Elem, indent+"    ", depth+1)
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
	case *spec.TTuple:
		if e.needsValidationDepth(x, depth) {
			tv := e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s = %s\n", indent, tv, expr)
			for i, el := range x.Elems {
				if e.needsValidationDepth(el, depth+1) {
					e.emitValidation(fmt.Sprintf("%s.f%d", tv, i), el, indent, depth+1)
				}
			}
		}
	case *spec.TRecord:
		if len(x.Fields) > 0 {
			mv := e.freshTmp()
			fmt.Fprintf(&e.body, "%slet %s = %s\n", indent, mv, expr)
			for _, f := range x.Fields {
				rv := e.freshTmp()
				fmt.Fprintf(&e.body, "%sguard let %s = %s[%s] else {\n%s    throw %s.validation(%s)\n%s}\n",
					indent, rv, mv, swiftLibQuoteString(f.Name), indent, e.errorTypeRef(), swiftLibQuoteString("missing required record field "+f.Name), indent)
				fSwift := e.swiftType(f.Type)
				vv := rv
				if fSwift != "any Sendable" {
					vv = e.freshTmp()
					fmt.Fprintf(&e.body, "%sguard let %s = %s as? %s else {\n%s    throw %s.validation(%s)\n%s}\n",
						indent, vv, rv, fSwift, indent, e.errorTypeRef(), swiftLibQuoteString("invalid type for record field "+f.Name), indent)
				}
				if e.needsValidationDepth(f.Type, depth+1) {
					e.emitValidation(vv, f.Type, indent, depth+1)
				} else {
					fmt.Fprintf(&e.body, "%s_ = %s\n", indent, vv)
				}
			}
		}
	case *spec.TVar:
		e.needValidateAny = true
		fmt.Fprintf(&e.body, "%stry _fariValidateAny(%s)\n", indent, expr)
	}
}
