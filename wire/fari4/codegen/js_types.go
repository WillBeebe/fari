package codegen

import (
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func (e *jsLibEmitter) emitTypesAndRecords() {
	exp := e.exportPrefix()

	// Always emit Line validator using canonical BackendPlan LineSpec.
	ls := DefaultLineSpec()
	if e.plan.Schema().Line != nil {
		ls = *e.plan.Schema().Line
	}
	fmt.Fprintf(&e.body, "%sconst LINE_SPEC = Object.freeze({ minBytes: %d, maxBytes: %d, requireUTF8: true, forbidBytes: Object.freeze([0, 10, 13]) });\n", exp, ls.MinBytes, ls.MaxBytes)
	fmt.Fprintf(&e.body, "%sfunction parseLine(s) { return _checkLine(s, %d, %d, 'Line'); }\n", exp, ls.MinBytes, ls.MaxBytes)
	fmt.Fprintf(&e.body, "%sfunction isValidLine(s) { try { parseLine(s); return true; } catch { return false; } }\n\n", exp)
	e.addExport("LINE_SPEC")
	e.addExport("parseLine")
	e.addExport("isValidLine")

	// Option & Result frozen constructors.
	fmt.Fprintf(&e.body, "%sconst None = Object.freeze({ tag: 'None' });\n", exp)
	fmt.Fprintf(&e.body, "%sfunction Some(value) { return Object.freeze({ tag: 'Some', value }); }\n", exp)
	fmt.Fprintf(&e.body, "%sfunction Ok(value) { return Object.freeze({ tag: 'Ok', value }); }\n", exp)
	fmt.Fprintf(&e.body, "%sfunction Err(error) { return Object.freeze({ tag: 'Err', error }); }\n\n", exp)
	e.addExport("None")
	e.addExport("Some")
	e.addExport("Ok")
	e.addExport("Err")

	// Opaque nominal types (other than Line).
	for _, td := range e.mod.Types {
		if !td.Opaque || td.ID.Name == "Line" {
			continue
		}
		e.emitOpaqueType(td)
	}

	// Choices (using normalized 1-based tags from BackendPlan).
	for _, cd := range e.mod.Choices {
		e.emitChoiceType(cd)
	}

	// Records (using FieldID-sorted normalized fields from BackendPlan).
	for _, rd := range e.mod.Records {
		e.emitRecordType(rd)
	}
}

func (e *jsLibEmitter) emitOpaqueType(td spec.TypeDefIR) {
	exp := e.exportPrefix()
	name := jsPascalIdent(td.ID.Name)
	check := e.jsValidateExpr("v", td.Body, "path")
	fmt.Fprintf(&e.body, "%sfunction validate%s(v, path = %s) {\n  return %s;\n}\n\n", exp, name, jsQuote(td.ID.Name), check)
	e.addExport("validate" + name)
}

func (e *jsLibEmitter) emitChoiceType(cd spec.ChoiceDefIR) {
	exp := e.exportPrefix()
	name := jsPascalIdent(cd.ID.Name)
	pChoice, _ := e.plan.LookupChoice(cd.ID.Name)

	// 1-based tag table matching BackendPlan (0 is never valid).
	fmt.Fprintf(&e.body, "%sconst %sTags = Object.freeze({\n", exp, name)
	for i, v := range cd.Variants {
		tag := uint32(i + 1)
		if i < len(pChoice.Variants) {
			tag = pChoice.Variants[i].Tag
		}
		fmt.Fprintf(&e.body, "  %s: %d,\n", jsQuote(v.Name), tag)
	}
	e.body.WriteString("});\n")
	e.addExport(name + "Tags")

	// Frozen constructors / singletons per variant.
	for i, v := range cd.Variants {
		tag := uint32(i + 1)
		if i < len(pChoice.Variants) {
			tag = pChoice.Variants[i].Tag
		}
		vIdent := jsSafeIdent(v.Name)
		if len(v.Fields) == 0 {
			fmt.Fprintf(&e.body, "%sconst %s = Object.freeze({ tag: %s, _tag: %d });\n", exp, vIdent, jsQuote(v.Name), tag)
			e.addExport(vIdent)
		} else {
			params := make([]string, len(v.Fields))
			assigns := make([]string, len(v.Fields))
			for j, f := range v.Fields {
				pn := jsSafeIdent(f.Name)
				params[j] = pn
				assigns[j] = fmt.Sprintf("%s: %s", jsQuote(f.Name), e.jsValidateExpr(pn, f.Type, jsQuote(cd.ID.Name+"."+v.Name+"."+f.Name)))
			}
			fmt.Fprintf(&e.body, "%sfunction %s(%s) {\n  return Object.freeze({ tag: %s, _tag: %d, %s });\n}\n",
				exp, vIdent, strings.Join(params, ", "), jsQuote(v.Name), tag, strings.Join(assigns, ", "))
			e.addExport(vIdent)
		}
	}

	// Validator validate<Choice>(v, path)
	fmt.Fprintf(&e.body, "%sfunction validate%s(v, path = %s) {\n", exp, name, jsQuote(cd.ID.Name))
	e.body.WriteString("  const _ks = _expectPlainObject(v, path);\n")
	e.body.WriteString("  switch (v.tag) {\n")
	for i, v := range cd.Variants {
		tag := uint32(i + 1)
		if i < len(pChoice.Variants) {
			tag = pChoice.Variants[i].Tag
		}
		fmt.Fprintf(&e.body, "    case %s: {\n", jsQuote(v.Name))
		if len(v.Fields) == 0 {
			fmt.Fprintf(&e.body, "      const _hasTag = _HAS_OWN.call(v, '_tag');\n")
			fmt.Fprintf(&e.body, "      if (_hasTag && v._tag !== %d) throw FariError.boundary('invalid _tag for %s.%s', path);\n", tag, cd.ID.Name, v.Name)
			fmt.Fprintf(&e.body, "      if (_ks.length !== (_hasTag ? 2 : 1)) throw FariError.boundary('unexpected fields for %s.%s', path);\n", cd.ID.Name, v.Name)
			fmt.Fprintf(&e.body, "      return %s;\n", jsSafeIdent(v.Name))
		} else {
			fmt.Fprintf(&e.body, "      const _hasTag = _HAS_OWN.call(v, '_tag');\n")
			fmt.Fprintf(&e.body, "      if (_hasTag && v._tag !== %d) throw FariError.boundary('invalid _tag for %s.%s', path);\n", tag, cd.ID.Name, v.Name)
			fmt.Fprintf(&e.body, "      if (_ks.length !== (_hasTag ? %d : %d)) throw FariError.boundary('wrong field count for %s.%s', path);\n", len(v.Fields)+2, len(v.Fields)+1, cd.ID.Name, v.Name)
			args := make([]string, len(v.Fields))
			for j, f := range v.Fields {
				fmt.Fprintf(&e.body, "      if (!_HAS_OWN.call(v, %s)) throw FariError.boundary('missing field %s', path);\n", jsQuote(f.Name), f.Name)
				args[j] = fmt.Sprintf("v[%s]", jsQuote(f.Name))
			}
			fmt.Fprintf(&e.body, "      return %s(%s);\n", jsSafeIdent(v.Name), strings.Join(args, ", "))
		}
		e.body.WriteString("    }\n")
	}
	fmt.Fprintf(&e.body, "    default:\n      throw FariError.boundary(`invalid %s tag ${String(v.tag)}`, path);\n", cd.ID.Name)
	e.body.WriteString("  }\n}\n")
	e.addExport("validate" + name)

	// Strict JSON decoder/encoder for Choice.
	fmt.Fprintf(&e.body, "function _decode%sObj(raw, path = %s) {\n", name, jsQuote(cd.ID.Name))
	if isNullaryChoice(cd) {
		e.body.WriteString("  if (typeof raw === 'string') {\n")
		e.body.WriteString("    switch (raw) {\n")
		for _, v := range cd.Variants {
			fmt.Fprintf(&e.body, "      case %s: return %s;\n", jsQuote(v.Name), jsSafeIdent(v.Name))
		}
		fmt.Fprintf(&e.body, "      default: throw FariError.boundary(`invalid %s tag ${raw}`, path);\n", cd.ID.Name)
		e.body.WriteString("    }\n  }\n")
	}
	e.body.WriteString("  const _ks = _expectPlainObject(raw, path);\n")
	e.body.WriteString("  switch (raw.tag) {\n")
	for i, v := range cd.Variants {
		tag := uint32(i + 1)
		if i < len(pChoice.Variants) {
			tag = pChoice.Variants[i].Tag
		}
		fmt.Fprintf(&e.body, "    case %s: {\n", jsQuote(v.Name))
		fmt.Fprintf(&e.body, "      const _hasTag = _HAS_OWN.call(raw, '_tag');\n")
		fmt.Fprintf(&e.body, "      if (_hasTag && raw._tag !== %d) throw FariError.boundary('invalid _tag for %s.%s', path);\n", tag, cd.ID.Name, v.Name)
		fmt.Fprintf(&e.body, "      if (_ks.length !== (_hasTag ? %d : %d)) throw FariError.boundary('wrong field count for %s.%s', path);\n", len(v.Fields)+2, len(v.Fields)+1, cd.ID.Name, v.Name)
		if len(v.Fields) == 0 {
			fmt.Fprintf(&e.body, "      return %s;\n", jsSafeIdent(v.Name))
		} else {
			args := make([]string, len(v.Fields))
			for j, f := range v.Fields {
				fmt.Fprintf(&e.body, "      if (!_HAS_OWN.call(raw, %s)) throw FariError.boundary('missing field %s', path);\n", jsQuote(f.Name), f.Name)
				args[j] = e.jsDecodeFromJSONExpr(fmt.Sprintf("raw[%s]", jsQuote(f.Name)), f.Type, fmt.Sprintf("`${path}.%s`", f.Name))
			}
			fmt.Fprintf(&e.body, "      return %s(%s);\n", jsSafeIdent(v.Name), strings.Join(args, ", "))
		}
		e.body.WriteString("    }\n")
	}
	fmt.Fprintf(&e.body, "    default: throw FariError.boundary(`invalid %s tag ${String(raw.tag)}`, path);\n", cd.ID.Name)
	e.body.WriteString("  }\n}\n")
	fmt.Fprintf(&e.body, "%sfunction decode%s(input, maxBytes = 262144) {\n  return _decode%sObj(typeof input === 'string' || input instanceof Uint8Array ? _parseStrictJSON(input, maxBytes) : input, %s);\n}\n\n",
		exp, name, name, jsQuote(cd.ID.Name))
	e.addExport("decode" + name)
}

func (e *jsLibEmitter) emitRecordType(rd spec.RecordDefIR) {
	exp := e.exportPrefix()
	name := jsPascalIdent(rd.ID.Name)

	// Normalize fields strictly in FieldID order via BackendPlan.
	pRec, hasPlan := e.plan.LookupRecord(rd.ID.Name)
	fields := make([]spec.FieldIR, 0, len(rd.Fields))
	if hasPlan && len(pRec.Fields) == len(rd.Fields) {
		for _, pf := range pRec.Fields {
			fields = append(fields, rd.Fields[pf.DeclIndex])
		}
	} else {
		fields = append(fields, rd.Fields...)
	}

	fmt.Fprintf(&e.body, "%sfunction validate%s(v, path = %s) {\n", exp, name, jsQuote(rd.ID.Name))
	e.body.WriteString("  const _ks = _expectPlainObject(v, path);\n")
	fmt.Fprintf(&e.body, "  if (_ks.length !== %d) throw FariError.boundary('wrong field count for %s', path);\n", len(fields), rd.ID.Name)
	assigns := make([]string, len(fields))
	for i, f := range fields {
		fmt.Fprintf(&e.body, "  if (!_HAS_OWN.call(v, %s)) throw FariError.boundary('missing field %s', path);\n", jsQuote(f.Name), f.Name)
		assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), e.jsValidateExpr(fmt.Sprintf("v[%s]", jsQuote(f.Name)), f.Type, fmt.Sprintf("`${path}.%s`", f.Name)))
	}
	fmt.Fprintf(&e.body, "  return Object.freeze({ %s });\n}\n", strings.Join(assigns, ", "))
	e.addExport("validate" + name)

	fmt.Fprintf(&e.body, "%sfunction create%s(v) { return validate%s(v, %s); }\n", exp, name, name, jsQuote(rd.ID.Name))
	e.addExport("create" + name)

	// Strict JSON decoder for Record.
	fmt.Fprintf(&e.body, "function _decode%sObj(raw, path = %s) {\n", name, jsQuote(rd.ID.Name))
	e.body.WriteString("  const _ks = _expectPlainObject(raw, path);\n")
	fmt.Fprintf(&e.body, "  if (_ks.length !== %d) throw FariError.boundary('wrong field count for %s', path);\n", len(fields), rd.ID.Name)
	decAssigns := make([]string, len(fields))
	for i, f := range fields {
		fmt.Fprintf(&e.body, "  if (!_HAS_OWN.call(raw, %s)) throw FariError.boundary('missing field %s', path);\n", jsQuote(f.Name), f.Name)
		decAssigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), e.jsDecodeFromJSONExpr(fmt.Sprintf("raw[%s]", jsQuote(f.Name)), f.Type, fmt.Sprintf("`${path}.%s`", f.Name)))
	}
	fmt.Fprintf(&e.body, "  return Object.freeze({ %s });\n}\n", strings.Join(decAssigns, ", "))
	fmt.Fprintf(&e.body, "%sfunction decode%s(input, maxBytes = 262144) {\n  return _decode%sObj(typeof input === 'string' || input instanceof Uint8Array ? _parseStrictJSON(input, maxBytes) : input, %s);\n}\n\n",
		exp, name, name, jsQuote(rd.ID.Name))
	e.addExport("decode" + name)
}

func (e *jsLibEmitter) tsType(t spec.Type) string {
	if t == nil {
		return "unknown"
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			return "void"
		case spec.PrimNever:
			return "never"
		case spec.PrimBool:
			return "boolean"
		case spec.PrimToken, spec.PrimGlyph:
			return "number"
		}
	case *spec.TQuantity:
		num := ClassifyNumericRange(x.Low, x.High, x.Dim)
		return num.JSType
	case *spec.TFin:
		num, _ := ClassifyTypeNumeric(x, nil)
		return num.JSType
	case *spec.TBytes:
		if x.Kind == spec.BytesRaw {
			return "Uint8Array"
		}
		return "string"
	case *spec.TSeq:
		return fmt.Sprintf("readonly (%s)[]", e.tsType(x.Elem))
	case *spec.TTuple:
		els := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			els[i] = e.tsType(el)
		}
		return fmt.Sprintf("readonly [%s]", strings.Join(els, ", "))
	case *spec.TRecord:
		fs := make([]string, len(x.Fields))
		for i, f := range x.Fields {
			fs[i] = fmt.Sprintf("readonly %s: %s", jsQuote(f.Name), e.tsType(f.Type))
		}
		return fmt.Sprintf("Readonly<{ %s }>", strings.Join(fs, "; "))
	case *spec.TOption:
		return fmt.Sprintf("Option<%s>", e.tsType(x.Elem))
	case *spec.TResult:
		return fmt.Sprintf("Result<%s, %s>", e.tsType(x.Ok), e.tsType(x.Err))
	case *spec.TNominal:
		if x.ID.Name == "Line" {
			return "Line"
		}
		return jsPascalIdent(x.ID.Name)
	case *spec.TVar:
		return x.Name
	}
	return "unknown"
}

func (e *jsLibEmitter) emitLibraryDTS() {
	b := &e.dts
	b.WriteString("// Code generated by faric from Fari source 4. DO NOT EDIT.\n")
	fmt.Fprintf(b, "// Source SHA256: %s\n", e.plan.SourceSHA256())
	fmt.Fprintf(b, "// Contract SHA256: %s\n\n", e.plan.FARIContractSHA256())

	fmt.Fprintf(b, "export declare const FARI_TARGET: %s;\n", jsQuote(string(spec.TargetJS)))
	fmt.Fprintf(b, "export declare const FARI_ABI: %s;\n", jsQuote(BackendPlanABI))
	fmt.Fprintf(b, "export declare const SOURCE_SHA256: %s;\n", jsQuote(e.plan.SourceSHA256()))
	fmt.Fprintf(b, "export declare const FARI_CONTRACT_SHA256: %s;\n", jsQuote(e.plan.FARIContractSHA256()))
	b.WriteString("export declare const PLAN_JSON: string;\n\n")

	b.WriteString("export declare class FariError extends Error {\n")
	b.WriteString("  readonly code: string;\n")
	b.WriteString("  readonly path: string;\n")
	b.WriteString("  constructor(code: string, message: string, path?: string);\n")
	b.WriteString("}\n\n")

	b.WriteString("export type Line = string;\n")
	b.WriteString("export declare const LINE_SPEC: Readonly<{ readonly minBytes: number; readonly maxBytes: number; readonly requireUTF8: true; readonly forbidBytes: readonly number[] }>;\n")
	b.WriteString("export declare function parseLine(s: string): Line;\n")
	b.WriteString("export declare function isValidLine(s: unknown): s is Line;\n")
	b.WriteString("export type Option<T> = Readonly<{ readonly tag: 'None' }> | Readonly<{ readonly tag: 'Some'; readonly value: T }>;\n")
	b.WriteString("export type Result<T, E> = Readonly<{ readonly tag: 'Ok'; readonly value: T }> | Readonly<{ readonly tag: 'Err'; readonly error: E }>;\n")
	b.WriteString("export declare const None: Readonly<{ readonly tag: 'None' }>;\n")
	b.WriteString("export declare function Some<T>(value: T): Readonly<{ readonly tag: 'Some'; readonly value: T }>;\n")
	b.WriteString("export declare function Ok<T>(value: T): Readonly<{ readonly tag: 'Ok'; readonly value: T }>;\n")
	b.WriteString("export declare function Err<E>(error: E): Readonly<{ readonly tag: 'Err'; readonly error: E }>;\n\n")

	for _, td := range e.mod.Types {
		if td.ID.Name == "Line" {
			continue
		}
		name := jsPascalIdent(td.ID.Name)
		fmt.Fprintf(b, "export type %s = %s;\n", name, e.tsType(td.Body))
		if td.Opaque {
			fmt.Fprintf(b, "export declare function validate%s(v: unknown, path?: string): %s;\n", name, name)
		}
	}
	if len(e.mod.Types) > 0 {
		b.WriteByte('\n')
	}

	for _, cd := range e.mod.Choices {
		name := jsPascalIdent(cd.ID.Name)
		pChoice, _ := e.plan.LookupChoice(cd.ID.Name)
		members := make([]string, len(cd.Variants))
		for i, v := range cd.Variants {
			tag := uint32(i + 1)
			if i < len(pChoice.Variants) {
				tag = pChoice.Variants[i].Tag
			}
			if len(v.Fields) == 0 {
				members[i] = fmt.Sprintf("Readonly<{ readonly tag: %s; readonly _tag: %d }>", jsQuote(v.Name), tag)
			} else {
				fs := make([]string, 0, len(v.Fields)+2)
				fs = append(fs, fmt.Sprintf("readonly tag: %s", jsQuote(v.Name)), fmt.Sprintf("readonly _tag: %d", tag))
				for _, f := range v.Fields {
					fs = append(fs, fmt.Sprintf("readonly %s: %s", jsQuote(f.Name), e.tsType(f.Type)))
				}
				members[i] = fmt.Sprintf("Readonly<{ %s }>", strings.Join(fs, "; "))
			}
		}
		fmt.Fprintf(b, "export type %s = %s;\n", name, strings.Join(members, " | "))
		tagFields := make([]string, len(cd.Variants))
		for i, v := range cd.Variants {
			tag := uint32(i + 1)
			if i < len(pChoice.Variants) {
				tag = pChoice.Variants[i].Tag
			}
			tagFields[i] = fmt.Sprintf("readonly %s: %d", jsQuote(v.Name), tag)
		}
		fmt.Fprintf(b, "export declare const %sTags: Readonly<{ %s }>;\n", name, strings.Join(tagFields, "; "))
		for i, v := range cd.Variants {
			vIdent := jsSafeIdent(v.Name)
			if len(v.Fields) == 0 {
				fmt.Fprintf(b, "export declare const %s: %s;\n", vIdent, members[i])
			} else {
				ps := make([]string, len(v.Fields))
				for j, f := range v.Fields {
					ps[j] = fmt.Sprintf("%s: %s", jsSafeIdent(f.Name), e.tsType(f.Type))
				}
				fmt.Fprintf(b, "export declare function %s(%s): %s;\n", vIdent, strings.Join(ps, ", "), members[i])
			}
		}
		fmt.Fprintf(b, "export declare function validate%s(v: unknown, path?: string): %s;\n", name, name)
		fmt.Fprintf(b, "export declare function decode%s(input: string | Uint8Array | unknown, maxBytes?: number): %s;\n\n", name, name)
	}

	for _, rd := range e.mod.Records {
		name := jsPascalIdent(rd.ID.Name)
		pRec, hasPlan := e.plan.LookupRecord(rd.ID.Name)
		fields := make([]spec.FieldIR, 0, len(rd.Fields))
		if hasPlan && len(pRec.Fields) == len(rd.Fields) {
			for _, pf := range pRec.Fields {
				fields = append(fields, rd.Fields[pf.DeclIndex])
			}
		} else {
			fields = append(fields, rd.Fields...)
		}
		fmt.Fprintf(b, "export interface %s {\n", name)
		for _, f := range fields {
			fmt.Fprintf(b, "  readonly %s: %s;\n", jsQuote(f.Name), e.tsType(f.Type))
		}
		b.WriteString("}\n")
		fmt.Fprintf(b, "export declare function create%s(v: %s): Readonly<%s>;\n", name, name, name)
		fmt.Fprintf(b, "export declare function validate%s(v: unknown, path?: string): Readonly<%s>;\n", name, name)
		fmt.Fprintf(b, "export declare function decode%s(input: string | Uint8Array | unknown, maxBytes?: number): Readonly<%s>;\n\n", name, name)
	}

	b.WriteString("export declare function bytesToNibbles(bytes: Uint8Array): Uint16Array;\n")
	b.WriteString("export declare function nibblesToBytes(nibbles: Uint16Array | readonly number[]): Uint8Array;\n")
	b.WriteString("export declare const PACKED1_DIGESTS: Readonly<Record<string, Readonly<{ readonly bytes: string; readonly nibbles: string }>>>;\n")
	for _, key := range e.packed1ExportOrder() {
		pn := jsPascalIdent(key)
		fmt.Fprintf(b, "export declare function encodePacked1%s(v: %s): Uint8Array;\n", pn, pn)
		fmt.Fprintf(b, "export declare function decodePacked1%s(bytes: Uint8Array): %s;\n", pn, pn)
		fmt.Fprintf(b, "export declare function encodePacked1Nibbles%s(v: %s): Uint16Array;\n", pn, pn)
		fmt.Fprintf(b, "export declare function decodePacked1Nibbles%s(nibbles: Uint16Array | readonly number[]): %s;\n", pn, pn)
	}
	b.WriteByte('\n')

	for _, ref := range e.mod.Refrains {
		if !ref.Export && !ref.IsDecision {
			continue
		}
		fnName := jsCamelIdent(ref.Name)
		ps := make([]string, len(ref.Args))
		for i, a := range ref.Args {
			ps[i] = fmt.Sprintf("%s: %s", jsSafeIdent(a.Name), e.tsType(a.Type))
		}
		fmt.Fprintf(b, "export declare function %s(%s): %s;\n", fnName, strings.Join(ps, ", "), e.tsType(ref.Ret))
	}
}
