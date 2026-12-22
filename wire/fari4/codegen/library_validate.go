package codegen

import (
	"fmt"
	"math"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const maxAliasDepth = 64

// unwrapAlias resolves meta variables, security labels, and transparent
// (non-opaque) nominal type aliases, stopping at bounded-integer defined types
// (which carry their own Go type & Validate method) and guarding against cycles.
func (e *libEmitter) unwrapAlias(t spec.Type) spec.Type {
	for depth := 0; depth < maxAliasDepth && t != nil; depth++ {
		t = spec.Deref(t)
		t, _ = spec.UnwrapLabel(t)
		nom, ok := t.(*spec.TNominal)
		if !ok {
			return t
		}
		td, ok := e.types[nom.ID.Name]
		if !ok || td.Opaque {
			return t
		}
		body := spec.Deref(td.Body)
		body, _ = spec.UnwrapLabel(body)
		if _, isQty := body.(*spec.TQuantity); isQty {
			return t
		}
		if len(td.Params) > 0 && len(nom.Args) == len(td.Params) {
			body = substType(body, makeParamSubst(td.Params, nom.Args))
		}
		t = body
	}
	return t
}

func (e *libEmitter) needsCopy(t spec.Type) bool {
	if t == nil {
		return false
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TBytes:
		return x.Kind == spec.BytesRaw
	case *spec.TSeq:
		return true
	case *spec.TTuple:
		for _, el := range x.Elems {
			if e.needsCopy(el) {
				return true
			}
		}
		return false
	case *spec.TRecord:
		return true
	case *spec.TOption:
		return e.needsCopy(x.Elem)
	case *spec.TResult:
		return e.needsCopy(x.Ok) || e.needsCopy(x.Err)
	case *spec.TNominal:
		if x.ID.Name == "Verdict" {
			if _, defined := e.choices["Verdict"]; !defined {
				for _, a := range typeArgsOf(x) {
					if e.needsCopy(a) {
						return true
					}
				}
			}
		}
		return false
	default:
		return false
	}
}

// copyExpr returns a Go expression producing a defensive copy of expr when t
// (after unwrapping transparent aliases) contains exposed mutable slices.
func (e *libEmitter) copyExpr(expr string, t spec.Type) string {
	if t == nil {
		return expr
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return fmt.Sprintf("append([]byte(nil), %s...)", expr)
		}
	case *spec.TSeq:
		elemTy := e.goType(x.Elem)
		if e.needsCopy(x.Elem) {
			return fmt.Sprintf("func(s []%s) []%s {\n\tif len(s) == 0 {\n\t\treturn nil\n\t}\n\tcp := make([]%s, len(s))\n\tfor i, v := range s {\n\t\tcp[i] = %s\n\t}\n\treturn cp\n}(%s)",
				elemTy, elemTy, elemTy, e.copyExpr("v", x.Elem), expr)
		}
		return fmt.Sprintf("append([]%s(nil), %s...)", elemTy, expr)
	case *spec.TTuple:
		if e.needsCopy(x) {
			tupGo := e.goType(x)
			fields := make([]string, len(x.Elems))
			for i, el := range x.Elems {
				fields[i] = fmt.Sprintf("F%d: %s", i, e.copyExpr(fmt.Sprintf("t.F%d", i), el))
			}
			return fmt.Sprintf("func(t %s) %s { return %s{%s} }(%s)", tupGo, tupGo, tupGo, strings.Join(fields, ", "), expr)
		}
	case *spec.TRecord:
		return fmt.Sprintf("func(m map[string]any) map[string]any {\n\tif m == nil {\n\t\treturn nil\n\t}\n\tcp := make(map[string]any, len(m))\n\tfor k, v := range m {\n\t\tcp[k] = v\n\t}\n\treturn cp\n}(%s)", expr)
	case *spec.TOption:
		if e.needsCopy(x.Elem) {
			elemTy := e.goType(x.Elem)
			return fmt.Sprintf(e.prelude("func(o @Option[%s]) @Option[%s] {\n\tif v, ok := o.Unwrap(); ok {\n\t\treturn @Some[%s](%s)\n\t}\n\treturn o\n}(%s)"),
				elemTy, elemTy, elemTy, e.copyExpr("v", x.Elem), expr)
		}
	case *spec.TResult:
		if e.needsCopy(x.Ok) || e.needsCopy(x.Err) {
			okTy, errTy := e.goType(x.Ok), e.goType(x.Err)
			return fmt.Sprintf(e.prelude("func(r @Result[%s, %s]) @Result[%s, %s] {\n\tif v, ok := r.OkValue(); ok {\n\t\treturn @Ok[%s, %s](%s)\n\t}\n\tif v, ok := r.ErrValue(); ok {\n\t\treturn @Err[%s, %s](%s)\n\t}\n\treturn r\n}(%s)"),
				okTy, errTy, okTy, errTy, okTy, errTy, e.copyExpr("v", x.Ok), okTy, errTy, e.copyExpr("v", x.Err), expr)
		}
	case *spec.TNominal:
		if x.ID.Name == "Verdict" {
			if _, defined := e.choices["Verdict"]; !defined {
				targs := typeArgsOf(x)
				if len(targs) >= 3 && (e.needsCopy(targs[0]) || e.needsCopy(targs[1]) || e.needsCopy(targs[2])) {
					gTy, wTy, eTy := e.goType(targs[0]), e.goType(targs[1]), e.goType(targs[2])
					return fmt.Sprintf(e.prelude("func(vd @Verdict[%s, %s, %s]) @Verdict[%s, %s, %s] {\n\tif v, ok := vd.GrantValue(); ok {\n\t\treturn @VerdictGrant[%s, %s, %s](%s)\n\t}\n\tif v, ok := vd.DeferValue(); ok {\n\t\treturn @VerdictDefer[%s, %s, %s](%s)\n\t}\n\tif v, ok := vd.EscalateValue(); ok {\n\t\treturn @VerdictEscalate[%s, %s, %s](%s)\n\t}\n\treturn vd\n}(%s)"),
						gTy, wTy, eTy, gTy, wTy, eTy,
						gTy, wTy, eTy, e.copyExpr("v", targs[0]),
						gTy, wTy, eTy, e.copyExpr("v", targs[1]),
						gTy, wTy, eTy, e.copyExpr("v", targs[2]),
						expr)
				}
			}
		}
	}
	return expr
}

// hasValidateMethod reports whether Go values of type t carry a Validate() error method.
func (e *libEmitter) hasValidateMethod(t spec.Type) bool {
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
			if q, ok := spec.Deref(td.Body).(*spec.TQuantity); ok {
				_, _, hasBounds := constUint64Bounds(q.Low, q.High)
				return hasBounds
			}
		}
		return x.ID.Name == "Line" || x.ID.Name == "Verdict" || x.ID.Name == "Ruling"
	default:
		return false
	}
}

// needsValidation reports whether emitting validation for t produces any check.
func (e *libEmitter) needsValidation(t spec.Type) bool {
	return e.needsValidationDepth(t, 0)
}

func (e *libEmitter) needsValidationDepth(t spec.Type, depth int) bool {
	if t == nil || depth > maxAliasDepth {
		return false
	}
	if e.hasValidateMethod(t) {
		return true
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TQuantity:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		return ok && uint64RangeCond("x", lo, hi) != ""
	case *spec.TFin:
		c, ok := x.N.IsConst()
		return ok && c.IsUint64()
	case *spec.TBytes:
		if x.Kind == spec.BytesUtf8 || x.Kind == spec.BytesAscii {
			return true
		}
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		return ok && uint64RangeCond("x", lo, hi) != ""
	case *spec.TSeq:
		if lo, hi, ok := constUint64Bounds(x.Low, x.High); ok && uint64RangeCond("x", lo, hi) != "" {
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

// needsInlineValidation reports whether a type requires checks that are NOT
// satisfied by a Validate() error method on the Go value itself (e.g. raw
// Ascii/Utf8 strings, slices, Range, Fin, or transparent aliases to them).
func (e *libEmitter) needsInlineValidation(t spec.Type) bool {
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
				for _, a := range typeArgsOf(x) {
					if e.needsInlineValidation(a) {
						return true
					}
				}
			}
		}
		if x.ID.Name == "Ruling" {
			if _, defined := e.records["Ruling"]; !defined {
				for _, a := range typeArgsOf(x) {
					if e.needsInlineValidation(a) {
						return true
					}
				}
				if _, ok := rulingMaxRecourse(x); ok {
					return true
				}
			}
		}
		return false
	default:
		return !e.hasValidateMethod(t) && e.needsValidation(t)
	}
}

func (e *libEmitter) emitValidationStmt(expr string, t spec.Type, indent string) {
	e.emitValidation(expr, t, "", indent, 0)
}

func (e *libEmitter) emitValidationReturnZero(expr string, t spec.Type, zeroRet, indent string) {
	e.emitValidation(expr, t, zeroRet, indent, 0)
}

func (e *libEmitter) retErr(zeroRet, errExpr string) string {
	if zeroRet == "" {
		return "return " + errExpr
	}
	return fmt.Sprintf("return %s, %s", zeroRet, errExpr)
}

func (e *libEmitter) emitValidation(expr string, t spec.Type, zeroRet, indent string, depth int) {
	if t == nil || depth > maxAliasDepth {
		return
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TNominal:
		if e.hasValidateMethod(u) {
			fmt.Fprintf(&e.body, "%sif err := %s.Validate(); err != nil {\n%s\t%s\n%s}\n",
				indent, expr, indent, e.retErr(zeroRet, "err"), indent)
		}
		if x.ID.Name == "Verdict" {
			if _, defined := e.choices["Verdict"]; !defined {
				targs := typeArgsOf(x)
				methods := []string{"GrantValue", "DeferValue", "EscalateValue"}
				for i, m := range methods {
					if i < len(targs) && e.needsInlineValidation(targs[i]) {
						iv := e.freshTmp()
						fmt.Fprintf(&e.body, "%sif %s, ok := %s.%s(); ok {\n", indent, iv, expr, m)
						e.emitValidation(iv, targs[i], zeroRet, indent+"\t", depth+1)
						fmt.Fprintf(&e.body, "%s}\n", indent)
					}
				}
			}
		}
		if x.ID.Name == "Ruling" {
			if _, defined := e.records["Ruling"]; !defined {
				targs := typeArgsOf(x)
				if len(targs) >= 3 && (e.needsInlineValidation(targs[0]) || e.needsInlineValidation(targs[1]) || e.needsInlineValidation(targs[2])) {
					vv := e.freshTmp()
					fmt.Fprintf(&e.body, "%s%s := %s.Verdict()\n", indent, vv, expr)
					vMethods := []string{"GrantValue", "DeferValue", "EscalateValue"}
					for i, m := range vMethods {
						if e.needsInlineValidation(targs[i]) {
							iv := e.freshTmp()
							fmt.Fprintf(&e.body, "%sif %s, ok := %s.%s(); ok {\n", indent, iv, vv, m)
							e.emitValidation(iv, targs[i], zeroRet, indent+"\t", depth+1)
							fmt.Fprintf(&e.body, "%s}\n", indent)
						}
					}
				}
				maxN, hasMaxN := rulingMaxRecourse(x)
				needElem := len(targs) >= 4 && e.needsInlineValidation(targs[3])
				if hasMaxN || needElem {
					rv := e.freshTmp()
					fmt.Fprintf(&e.body, "%s%s := %s.Recourse()\n", indent, rv, expr)
					if hasMaxN {
						e.useImport("fmt")
						fmt.Fprintf(&e.body, "%sif uint64(len(%s)) > %d {\n%s\t%s\n%s}\n",
							indent, rv, maxN, indent, e.retErr(zeroRet, fmt.Sprintf("fmt.Errorf(\"recourse length %%d exceeds %d\", len(%s))", maxN, rv)), indent)
					}
					if needElem {
						ev := e.freshTmp()
						fmt.Fprintf(&e.body, "%sfor _, %s := range %s {\n", indent, ev, rv)
						e.emitValidation(ev, targs[3], zeroRet, indent+"\t", depth+1)
						fmt.Fprintf(&e.body, "%s}\n", indent)
					}
				}
			}
		}
	case *spec.TOption:
		fmt.Fprintf(&e.body, "%sif err := %s.Validate(); err != nil {\n%s\t%s\n%s}\n",
			indent, expr, indent, e.retErr(zeroRet, "err"), indent)
		if e.needsInlineValidation(x.Elem) {
			iv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.Unwrap(); ok {\n", indent, iv, expr)
			e.emitValidation(iv, x.Elem, zeroRet, indent+"\t", depth+1)
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
	case *spec.TResult:
		fmt.Fprintf(&e.body, "%sif err := %s.Validate(); err != nil {\n%s\t%s\n%s}\n",
			indent, expr, indent, e.retErr(zeroRet, "err"), indent)
		if e.needsInlineValidation(x.Ok) {
			iv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.OkValue(); ok {\n", indent, iv, expr)
			e.emitValidation(iv, x.Ok, zeroRet, indent+"\t", depth+1)
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
		if e.needsInlineValidation(x.Err) {
			iv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sif %s, ok := %s.ErrValue(); ok {\n", indent, iv, expr)
			e.emitValidation(iv, x.Err, zeroRet, indent+"\t", depth+1)
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
	case *spec.TQuantity:
		if lo, hi, ok := constUint64Bounds(x.Low, x.High); ok {
			if cond := uint64RangeCond(expr, lo, hi); cond != "" {
				e.useImport("fmt")
				fmt.Fprintf(&e.body, "%sif %s {\n%s\t%s\n%s}\n",
					indent, cond, indent, e.retErr(zeroRet, fmt.Sprintf("fmt.Errorf(\"value %%d outside [%d,%d]\", %s)", lo, hi, expr)), indent)
			}
		}
	case *spec.TFin:
		if c, ok := x.N.IsConst(); ok && c.IsUint64() {
			n := c.Uint64()
			if n == 0 {
				e.useImport("errors")
				fmt.Fprintf(&e.body, "%s%s\n", indent, e.retErr(zeroRet, `errors.New("uninhabited Fin<0>")`))
			} else {
				e.useImport("fmt")
				fmt.Fprintf(&e.body, "%sif %s >= %d {\n%s\t%s\n%s}\n",
					indent, expr, n, indent, e.retErr(zeroRet, fmt.Sprintf("fmt.Errorf(\"Fin index %%d out of range [0,%d)\", %s)", n, expr)), indent)
			}
		}
	case *spec.TBytes:
		if lo, hi, ok := constUint64Bounds(x.Low, x.High); ok {
			if cond := uint64RangeCond(fmt.Sprintf("uint64(len(%s))", expr), lo, hi); cond != "" {
				e.useImport("fmt")
				fmt.Fprintf(&e.body, "%sif %s {\n%s\t%s\n%s}\n",
					indent, cond, indent, e.retErr(zeroRet, fmt.Sprintf("fmt.Errorf(\"length %%d outside [%d,%d]\", len(%s))", lo, hi, expr)), indent)
			}
		}
		if x.Kind == spec.BytesUtf8 {
			e.useImport("unicode/utf8")
			e.useImport("errors")
			fmt.Fprintf(&e.body, "%sif !utf8.ValidString(%s) {\n%s\t%s\n%s}\n",
				indent, expr, indent, e.retErr(zeroRet, `errors.New("invalid UTF-8 string")`), indent)
		} else if x.Kind == spec.BytesAscii {
			e.useImport("errors")
			iv := e.freshTmp()
			fmt.Fprintf(&e.body, "%sfor %s := 0; %s < len(%s); %s++ {\n%s\tif %s[%s] < 32 || %s[%s] > 126 {\n%s\t\t%s\n%s\t}\n%s}\n",
				indent, iv, iv, expr, iv, indent, expr, iv, expr, iv, indent, e.retErr(zeroRet, `errors.New("invalid ASCII string: expected printable ASCII")`), indent, indent)
		}
	case *spec.TSeq:
		if lo, hi, ok := constUint64Bounds(x.Low, x.High); ok {
			if cond := uint64RangeCond(fmt.Sprintf("uint64(len(%s))", expr), lo, hi); cond != "" {
				e.useImport("fmt")
				fmt.Fprintf(&e.body, "%sif %s {\n%s\t%s\n%s}\n",
					indent, cond, indent, e.retErr(zeroRet, fmt.Sprintf("fmt.Errorf(\"sequence length %%d outside [%d,%d]\", len(%s))", lo, hi, expr)), indent)
			}
		}
		if e.needsValidationDepth(x.Elem, depth+1) {
			ev := e.freshTmp()
			fmt.Fprintf(&e.body, "%sfor _, %s := range %s {\n", indent, ev, expr)
			e.emitValidation(ev, x.Elem, zeroRet, indent+"\t", depth+1)
			fmt.Fprintf(&e.body, "%s}\n", indent)
		}
	case *spec.TTuple:
		if e.needsValidationDepth(x, depth) {
			tv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n", indent, tv, expr)
			for i, el := range x.Elems {
				if e.needsValidationDepth(el, depth+1) {
					e.emitValidation(fmt.Sprintf("%s.F%d", tv, i), el, zeroRet, indent, depth+1)
				}
			}
		}
	case *spec.TRecord:
		if len(x.Fields) > 0 {
			e.useImport("errors")
			mv := e.freshTmp()
			fmt.Fprintf(&e.body, "%s%s := %s\n", indent, mv, expr)
			for _, f := range x.Fields {
				fGo := e.goType(f.Type)
				rv := e.freshTmp()
				ok1 := e.freshTmp()
				fmt.Fprintf(&e.body, "%s%s, %s := %s[%q]\n%sif !%s {\n%s\t%s\n%s}\n",
					indent, rv, ok1, mv, f.Name, indent, ok1, indent,
					e.retErr(zeroRet, fmt.Sprintf("errors.New(%q)", "missing required record field "+f.Name)), indent)
				vv := rv
				if fGo != "any" {
					vv = e.freshTmp()
					ok2 := e.freshTmp()
					fmt.Fprintf(&e.body, "%s%s, %s := %s.(%s)\n%sif !%s {\n%s\t%s\n%s}\n",
						indent, vv, ok2, rv, fGo, indent, ok2, indent,
						e.retErr(zeroRet, fmt.Sprintf("errors.New(%q)", "invalid type for record field "+f.Name)), indent)
				}
				if e.needsValidationDepth(f.Type, depth+1) {
					e.emitValidation(vv, f.Type, zeroRet, indent, depth+1)
				} else {
					fmt.Fprintf(&e.body, "%s_ = %s\n", indent, vv)
				}
			}
		}
	case *spec.TVar:
		e.needValidateAny = true
		fmt.Fprintf(&e.body, "%sif err := f4ValidateAny(%s); err != nil {\n%s\t%s\n%s}\n",
			indent, expr, indent, e.retErr(zeroRet, "err"), indent)
	}
}

func typeArgsOf(nom *spec.TNominal) []spec.Type {
	var out []spec.Type
	for _, a := range nom.Args {
		if a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData {
			out = append(out, a.Type)
		}
	}
	return out
}

func rulingMaxRecourse(nom *spec.TNominal) (uint64, bool) {
	for _, a := range nom.Args {
		if a.Kind.Tag == spec.KindNat {
			if c, ok := a.Nat.IsConst(); ok && c.IsUint64() {
				return c.Uint64(), true
			}
		}
	}
	return 0, false
}

func constUint64Bounds(low, high spec.NatExpr) (uint64, uint64, bool) {
	lo, lok := low.IsConst()
	hi, hok := high.IsConst()
	if !lok || !hok || !lo.IsUint64() || !hi.IsUint64() {
		return 0, 0, false
	}
	return lo.Uint64(), hi.Uint64(), true
}

func uint64RangeCond(expr string, lo, hi uint64) string {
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
