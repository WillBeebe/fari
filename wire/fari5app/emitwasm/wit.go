package emitwasm

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func emitWIT5(prog *ir.Program) ([]byte, error) {
	pkgName := toWITIdent(prog.Module, "module")
	ifaceName := pkgName

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "package fari:%s;\n\n", pkgName)
	fmt.Fprintf(&buf, "interface %s {\n", ifaceName)

	for _, td := range prog.Types {
		if td.Body == nil || len(td.Params) > 0 {
			continue
		}
		tname := toWITIdent(td.Name, "type")
		switch td.Body.Kind {
		case ir.TypeChoice:
			if isFieldlessChoice5(td.Body) {
				fmt.Fprintf(&buf, "  enum %s {\n", tname)
				for _, v := range td.Body.Variants {
					fmt.Fprintf(&buf, "    %s,\n", toWITIdent(v.Name, "case"))
				}
				buf.WriteString("  }\n\n")
			} else {
				fmt.Fprintf(&buf, "  variant %s {\n", tname)
				for _, v := range td.Body.Variants {
					vname := toWITIdent(v.Name, "case")
					if len(v.Fields) == 0 {
						fmt.Fprintf(&buf, "    %s,\n", vname)
					} else if len(v.Fields) == 1 {
						ft, err := witType5(prog, v.Fields[0].Type, v.Span)
						if err != nil {
							return nil, err
						}
						fmt.Fprintf(&buf, "    %s(%s),\n", vname, ft)
					} else {
						parts := make([]string, len(v.Fields))
						for i, fl := range v.Fields {
							ft, err := witType5(prog, fl.Type, v.Span)
							if err != nil {
								return nil, err
							}
							parts[i] = ft
						}
						fmt.Fprintf(&buf, "    %s(tuple<%s>),\n", vname, strings.Join(parts, ", "))
					}
				}
				buf.WriteString("  }\n\n")
			}
		case ir.TypeRecord:
			fmt.Fprintf(&buf, "  record %s {\n", tname)
			for _, fl := range td.Body.Fields {
				ft, err := witType5(prog, fl.Type, fl.Span)
				if err != nil {
					return nil, err
				}
				fmt.Fprintf(&buf, "    %s: %s,\n", toWITIdent(fl.Name, "field"), ft)
			}
			buf.WriteString("  }\n\n")
		default:
			if td.Export {
				ft, err := witType5(prog, td.Body, td.Span)
				if err != nil {
					return nil, err
				}
				fmt.Fprintf(&buf, "  type %s = %s;\n\n", tname, ft)
			}
		}
	}

	for _, fn := range prog.Functions {
		if !fn.Export {
			continue
		}
		params := make([]string, len(fn.Params))
		for i, p := range fn.Params {
			pt, err := witType5(prog, p.Type, p.Span)
			if err != nil {
				return nil, err
			}
			params[i] = fmt.Sprintf("%s: %s", toWITIdent(p.Name, "arg"), pt)
		}
		fname := toWITIdent(fn.Name, "fn")
		if isUnitType5(fn.Return) {
			fmt.Fprintf(&buf, "  %s: func(%s);\n", fname, strings.Join(params, ", "))
		} else {
			rt, err := witType5(prog, fn.Return, fn.Span)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&buf, "  %s: func(%s) -> %s;\n", fname, strings.Join(params, ", "), rt)
		}
	}

	buf.WriteString("}\n\n")
	fmt.Fprintf(&buf, "world %s {\n", pkgName)
	fmt.Fprintf(&buf, "  export %s;\n", ifaceName)
	buf.WriteString("}\n")
	return buf.Bytes(), nil
}

func isUnitType5(t *ir.Type) bool {
	return t == nil || t.Kind == ir.TypeUnit
}

func isFieldlessChoice5(t *ir.Type) bool {
	if t == nil || t.Kind != ir.TypeChoice || len(t.Variants) == 0 {
		return false
	}
	for _, v := range t.Variants {
		if len(v.Fields) > 0 {
			return false
		}
	}
	return true
}

func witType5(prog *ir.Program, t *ir.Type, sp ir.Span) (string, error) {
	if t == nil {
		return "tuple<>", nil
	}
	switch t.Kind {
	case ir.TypeUnit:
		return "tuple<>", nil
	case ir.TypeBool:
		return "bool", nil
	case ir.TypeInt8:
		return "s8", nil
	case ir.TypeInt16:
		return "s16", nil
	case ir.TypeInt32:
		return "s32", nil
	case ir.TypeInt64, ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration:
		return "s64", nil
	case ir.TypeUInt8:
		return "u8", nil
	case ir.TypeUInt16:
		return "u16", nil
	case ir.TypeUInt32:
		return "u32", nil
	case ir.TypeUInt64:
		return "u64", nil
	case ir.TypeFloat64:
		return "f64", nil
	case ir.TypeUtf8:
		return "string", nil
	case ir.TypeBytes:
		return "list<u8>", nil
	case ir.TypeSeq:
		el, err := witType5(prog, t.Elem, sp)
		if err != nil {
			return "", err
		}
		return "list<" + el + ">", nil
	case ir.TypeOption:
		el, err := witType5(prog, t.Elem, sp)
		if err != nil {
			return "", err
		}
		return "option<" + el + ">", nil
	case ir.TypeResult:
		okUnit := isUnitType5(t.Elem)
		errUnit := isUnitType5(t.Err)
		switch {
		case okUnit && errUnit:
			return "result", nil
		case errUnit:
			okS, err := witType5(prog, t.Elem, sp)
			if err != nil {
				return "", err
			}
			return "result<" + okS + ">", nil
		case okUnit:
			errS, err := witType5(prog, t.Err, sp)
			if err != nil {
				return "", err
			}
			return "result<_, " + errS + ">", nil
		default:
			okS, err := witType5(prog, t.Elem, sp)
			if err != nil {
				return "", err
			}
			errS, err := witType5(prog, t.Err, sp)
			if err != nil {
				return "", err
			}
			return "result<" + okS + ", " + errS + ">", nil
		}
	case ir.TypeTuple:
		parts := make([]string, len(t.Elems))
		for i, el := range t.Elems {
			s, err := witType5(prog, el, sp)
			if err != nil {
				return "", err
			}
			parts[i] = s
		}
		return "tuple<" + strings.Join(parts, ", ") + ">", nil
	case ir.TypeNamed:
		if td := prog.LookupType(t.Name); td != nil && td.Body != nil {
			if td.Body.Kind == ir.TypeChoice || td.Body.Kind == ir.TypeRecord || td.Export {
				return toWITIdent(t.Name, "type"), nil
			}
			return witType5(prog, td.Body, sp)
		}
		return toWITIdent(t.Name, "type"), nil
	default:
		return "", ir.NewDiag(ir.ErrTarget, sp, "wit does not support type %s", t.Kind)
	}
}

func toWITIdent(s, fallback string) string {
	if s == "" {
		return fallback
	}
	var b strings.Builder
	prevDash := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c >= 'A' && c <= 'Z' {
			if i > 0 && !prevDash && s[i-1] >= 'a' && s[i-1] <= 'z' {
				b.WriteByte('-')
			}
			b.WriteByte(c + ('a' - 'A'))
			prevDash = false
		} else if (c >= 'a' && c <= 'z') || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			prevDash = false
		} else if !prevDash && b.Len() > 0 {
			b.WriteByte('-')
			prevDash = true
		}
	}
	out := strings.Trim(b.String(), "-")
	if out == "" {
		return fallback
	}
	if out[0] >= '0' && out[0] <= '9' {
		return fallback + "-" + out
	}
	return out
}
