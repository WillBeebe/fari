package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"maps"
	"slices"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/surface"
)

// EmitPythonSurface checks a Fari 4 surface via surface.Compile and TargetCaps
// admission, then lowers it to deterministic stdlib-only Python 3.11+ with
// strict boundary codecs, render(), thread-safe MachineStore (threading.Lock),
// async-safe AsyncMachineStore (asyncio.Lock), optional .pyi stubs, and a
// FARI_CONTRACT_SHA256 byte-identical to EmitGoHTML and EmitSwiftSurface.
func EmitPythonSurface(src []byte, opt PythonOptions) (*PythonOutput, *spec.Diag) {
	if !pyValidPackage(opt.Package) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "invalid Python package identifier %q", opt.Package)
	}
	p, err := surface.Compile(src)
	if err != nil {
		if d, ok := err.(*spec.Diag); ok {
			return nil, d
		}
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "%s", err.Error())
	}
	if _, d := CheckTargetAdmission(p.Module, spec.TargetPython); d != nil {
		return nil, d
	}
	if p.Profile != surface.Profile && p.Profile != surface.ProfileV3 {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "unsupported surface profile %q", p.Profile)
	}

	var plan struct {
		Body   []any
		Tables map[string]map[string]string
		Types  map[string]any
	}
	if err := json.Unmarshal(p.PlanJSON, &plan); err != nil {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "surface plan decode: %v", err)
	}

	srcDigest := opt.SourceDigest
	if srcDigest == "" {
		srcDigest = fmt.Sprintf("%x", sha256.Sum256(src))
	}
	planDigest := fmt.Sprintf("%x", sha256.Sum256(p.PlanJSON))

	e := &pySurfEmitter{
		prog:          p,
		opt:           opt,
		sourceDigest:  srcDigest,
		planDigest:    planDigest,
		planTypes:     plan.Types,
		planTables:    plan.Tables,
		types:         map[string]spec.TypeDefIR{},
		choices:       map[string]spec.ChoiceDefIR{},
		records:       map[string]spec.RecordDefIR{},
		tables:        map[string]string{},
		matchBindings: map[string]string{},
	}
	for _, td := range p.Module.Types {
		e.types[td.ID.Name] = td
	}
	for _, cd := range p.Module.Choices {
		e.choices[cd.ID.Name] = cd
	}
	for _, rd := range p.Module.Records {
		e.records[rd.ID.Name] = rd
	}
	e.variantAliases = e.computeSurfVariantAliases()

	e.emitHeader()
	e.emitMetadata()
	emitPythonErrorAndJSONRuntime(&e.out, nil)
	e.emitTables()
	e.emitTypes()
	e.emitBoundaryCodecs()
	if d := e.emitFrameAndRender(plan.Body); d != nil {
		return nil, d
	}
	if p.Machine != nil {
		if d := e.emitMachineAndStores(); d != nil {
			return nil, d
		}
	}
	e.emitExports()

	res := &PythonOutput{
		Code:               bytes.Clone(e.out.Bytes()),
		SourceSHA256:       srcDigest,
		FARIContractSHA256: planDigest,
		PlanJSON:           bytes.Clone(p.PlanJSON),
	}
	if opt.Stubs {
		e.emitStubs()
		res.Stubs = bytes.Clone(e.stubs.Bytes())
	}
	return res, nil
}

type pySurfEmitter struct {
	prog           *surface.Program
	opt            PythonOptions
	sourceDigest   string
	planDigest     string
	planTypes      map[string]any
	planTables     map[string]map[string]string
	types          map[string]spec.TypeDefIR
	choices        map[string]spec.ChoiceDefIR
	records        map[string]spec.RecordDefIR
	tables         map[string]string
	variantAliases map[string]string
	exports        []string

	loop           string
	loopWindowPath string
	loopOrdinal    int
	matchBindings  map[string]string
	ordinal        int
	matchCounter   int
	tmpSeq         int

	out   bytes.Buffer
	stubs bytes.Buffer
}

func (e *pySurfEmitter) freshTmp() string {
	e.tmpSeq++
	return fmt.Sprintf("_s4_t%d", e.tmpSeq)
}

func (e *pySurfEmitter) addExport(sym string) {
	if sym == "" || slices.Contains(e.exports, sym) {
		return
	}
	e.exports = append(e.exports, sym)
}

func (e *pySurfEmitter) line(format string, args ...any) {
	if len(args) == 0 {
		e.out.WriteString(format)
		e.out.WriteByte('\n')
		return
	}
	fmt.Fprintf(&e.out, format+"\n", args...)
}

func (e *pySurfEmitter) isTaggedChoice(cd spec.ChoiceDefIR) bool {
	if !isNullaryChoice(cd) {
		return true
	}
	if cd.ID.Name == e.prog.Intent {
		return true
	}
	if e.prog.Machine != nil && cd.ID.Name == e.prog.Machine.State {
		return true
	}
	return false
}

func (e *pySurfEmitter) computeSurfVariantAliases() map[string]string {
	blocked := map[string]bool{
		"Binding": true, "Frame": true, "Node": true, "NodeKind": true,
		"SurfaceSink": true, "AsyncSurfaceSink": true, "MachineStore": true,
		"AsyncMachineStore": true, "SurfaceError": true,
	}
	for k := range pyReservedTopNames {
		blocked[k] = true
	}
	for _, td := range e.prog.Module.Types {
		if _, ok := e.planTypes[td.ID.Name]; ok {
			blocked[pyTypeIdent(td.ID.Name)] = true
		}
	}
	for _, rd := range e.prog.Module.Records {
		if _, ok := e.planTypes[rd.ID.Name]; ok {
			blocked[pyTypeIdent(rd.ID.Name)] = true
		}
	}
	counts := map[string]int{}
	for _, cd := range e.prog.Module.Choices {
		if _, ok := e.planTypes[cd.ID.Name]; !ok {
			continue
		}
		blocked[pyTypeIdent(cd.ID.Name)] = true
		blocked[pyChoiceTagEnumName(cd.ID.Name)] = true
		if e.isTaggedChoice(cd) {
			for _, v := range cd.Variants {
				blocked[pyVariantClassName(cd.ID.Name, v.Name)] = true
				counts[pySanitizeIdent(v.Name)]++
			}
		}
	}
	aliases := map[string]string{}
	for _, cd := range e.prog.Module.Choices {
		if _, ok := e.planTypes[cd.ID.Name]; !ok || !e.isTaggedChoice(cd) {
			continue
		}
		for _, v := range cd.Variants {
			al := pySanitizeIdent(v.Name)
			if counts[al] == 1 && !blocked[al] {
				aliases[cd.ID.Name+"."+v.Name] = al
			}
		}
	}
	return aliases
}

func (e *pySurfEmitter) unwrapType(t spec.Type) spec.Type {
	for depth := 0; depth < 64 && t != nil; depth++ {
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
		t = td.Body
	}
	return t
}

func (e *pySurfEmitter) pyType(t spec.Type) string {
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)
	switch x := t.(type) {
	case *spec.TPrim:
		if x.Kind == spec.PrimBool {
			return "bool"
		}
	case *spec.TBytes:
		return "str"
	case *spec.TQuantity:
		return "int"
	case *spec.TSeq:
		return "tuple[" + e.pyType(x.Elem) + ", ...]"
	case *spec.TNominal:
		if _, ok := e.planTypes[x.ID.Name]; ok {
			return pyTypeIdent(x.ID.Name)
		}
		if td, ok := e.types[x.ID.Name]; ok {
			return e.pyType(td.Body)
		}
		return pyTypeIdent(x.ID.Name)
	}
	return "str"
}

func (e *pySurfEmitter) isV3() bool { return e.prog.Profile == surface.ProfileV3 }

func (e *pySurfEmitter) emitHeader() {
	e.line("# Code generated by fari4/codegen.EmitPythonSurface; DO NOT EDIT.")
	e.line("# Source SHA256: %s", e.sourceDigest)
	e.line("# Contract SHA256: %s", e.planDigest)
	e.line("")
	e.line("from __future__ import annotations")
	e.line("")
	e.line("import asyncio")
	e.line("import hashlib")
	e.line("import json")
	e.line("import math")
	if e.isV3() {
		e.line("import re")
	}
	e.line("import threading")
	if e.isV3() {
		e.line("from dataclasses import dataclass, replace")
	} else {
		e.line("from dataclasses import dataclass")
	}
	e.line("from enum import IntEnum, StrEnum")
	e.line("from typing import Any, Callable, ClassVar, Final, Literal, NoReturn, Protocol, TypeAlias, assert_never, runtime_checkable")
	e.line("")
}

func (e *pySurfEmitter) emitMetadata() {
	e.line("FARI_TARGET: Final[Literal[\"python\"]] = \"python\"")
	e.line("FARI_ABI: Final[str] = %s", pyQuote(e.prog.ABI))
	e.line("FARI_PROFILE: Final[str] = %s", pyQuote(e.prog.Profile))
	e.line("FARI_ENTRY: Final[str] = %s", pyQuote(e.prog.Entry))
	if e.opt.Package != "" {
		e.line("FARI_PACKAGE: Final[str] = %s", pyQuote(e.opt.Package))
		e.addExport("FARI_PACKAGE")
	}
	e.line("FARI_CONTRACT_SHA256: Final[str] = %s", pyQuote(e.planDigest))
	e.line("SOURCE_SHA256: Final[str] = %s", pyQuote(e.sourceDigest))
	e.line("PLAN_JSON: Final[str] = %s", pyQuote(string(e.prog.PlanJSON)))
	e.line("")
	for _, s := range []string{
		"FARI_TARGET", "FARI_ABI", "FARI_PROFILE", "FARI_ENTRY",
		"FARI_CONTRACT_SHA256", "SOURCE_SHA256", "PLAN_JSON",
		"FariError", "FariValidationError", "FariBoundaryError",
		"FariBudgetError", "FariRuntimeError",
		"parse_strict_json", "canonical_json", "sha256_hex",
		"NodeKind", "Binding", "Node", "Frame", "SurfaceSink", "AsyncSurfaceSink",
		"render", "decode_model", "encode_model", "decode_intent", "encode_intent",
	} {
		e.addExport(s)
	}
}

func (e *pySurfEmitter) emitTables() {
	for i, name := range slices.Sorted(maps.Keys(e.planTables)) {
		fn := fmt.Sprintf("_f4_table_%d", i)
		e.tables[name] = fn
		table := e.planTables[name]
		e.line("def %s(tag: str) -> str:", fn)
		e.line("    match tag:")
		for _, k := range slices.Sorted(maps.Keys(table)) {
			e.line("        case %s:", pyQuote(k))
			e.line("            return %s", pyQuote(table[k]))
		}
		e.line("        case _:")
		e.line("            return \"\"")
		e.line("")
	}
	e.line("def _f4_flag(cond: bool, name: str) -> str:")
	e.line("    return name if cond else \"\"")
	e.line("")
	e.line("def _f4_class_list(parts: list[str]) -> tuple[str, ...]:")
	e.line("    out: list[str] = []")
	e.line("    for part in parts:")
	e.line("        for tok in part.split():")
	e.line("            if tok:")
	e.line("                out.append(tok)")
	e.line("    return tuple(out)")
	e.line("")
}

func (e *pySurfEmitter) emitTypes() {
	for _, td := range e.prog.Module.Types {
		if _, ok := e.planTypes[td.ID.Name]; !ok {
			continue
		}
		name := pyTypeIdent(td.ID.Name)
		e.addExport(name)
		e.line("%s: TypeAlias = %s", name, e.pyType(td.Body))
		e.line("def validate_%s(value: %s) -> None:", pySnakeIdent(td.ID.Name), name)
		e.emitSurfValidate("value", td.Body, td.ID.Name, "    ")
		e.line("    return None")
		e.line("")
	}
	for _, cd := range e.prog.Module.Choices {
		if _, ok := e.planTypes[cd.ID.Name]; !ok {
			continue
		}
		e.emitChoice(cd)
	}
	for _, rd := range e.prog.Module.Records {
		if _, ok := e.planTypes[rd.ID.Name]; !ok {
			continue
		}
		e.emitRecord(rd)
	}
}

func (e *pySurfEmitter) emitSurfValidate(expr string, t spec.Type, label, indent string) {
	u := e.unwrapType(t)
	switch x := u.(type) {
	case *spec.TPrim:
		e.line("%s_f4_check_bool(%s, %s)", indent, expr, pyQuote(label))
	case *spec.TQuantity:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, uint64(e.prog.Limits.MaxWindow)
		}
		e.line("%s_f4_check_int(%s, %d, %d, %s)", indent, expr, lo, hi, pyQuote(label))
	case *spec.TBytes:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, uint64(e.prog.Limits.MaxText)
		}
		if x.Kind == spec.BytesAscii {
			e.line("%s_f4_check_ascii(%s, %d, %d, %s, forbid_ctrl=True)", indent, expr, lo, hi, pyQuote(label))
		} else {
			e.line("%s_f4_check_utf8(%s, %d, %d, %s, forbid_ctrl=True)", indent, expr, lo, hi, pyQuote(label))
		}
	case *spec.TSeq:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, uint64(e.prog.Limits.MaxWindow)
		}
		sv := e.freshTmp()
		ev := e.freshTmp()
		e.line("%s%s = _f4_check_seq(%s, %d, %d, %s)", indent, sv, expr, lo, hi, pyQuote(label))
		e.line("%sfor %s in %s:", indent, ev, sv)
		e.emitSurfValidate(ev, x.Elem, label+"[]", indent+"    ")
	case *spec.TNominal:
		if cd, ok := e.choices[x.ID.Name]; ok {
			cls := pyTypeIdent(x.ID.Name)
			if !e.isTaggedChoice(cd) {
				e.line("%sif not isinstance(%s, %s):", indent, expr, cls)
				e.line("%s    raise FariValidationError(%s)", indent, pyQuote(label+": expected "+cls))
			} else {
				variants := make([]string, len(cd.Variants))
				for i, v := range cd.Variants {
					variants[i] = pyVariantClassName(x.ID.Name, v.Name)
				}
				e.line("%sif not isinstance(%s, (%s,)):", indent, expr, strings.Join(variants, ", "))
				e.line("%s    raise FariValidationError(%s)", indent, pyQuote(label+": expected "+cls))
				e.line("%s%s.validate()", indent, expr)
			}
		} else if _, ok := e.records[x.ID.Name]; ok {
			cls := pyTypeIdent(x.ID.Name)
			e.line("%sif not isinstance(%s, %s):", indent, expr, cls)
			e.line("%s    raise FariValidationError(%s)", indent, pyQuote(label+": expected "+cls))
			e.line("%s%s.validate()", indent, expr)
		}
	}
}

func (e *pySurfEmitter) emitSurfDecodeExpr(rawExpr string, t spec.Type, label string) string {
	u := e.unwrapType(t)
	switch x := u.(type) {
	case *spec.TPrim:
		return fmt.Sprintf("_f4_expect_bool(%s, %s)", rawExpr, pyQuote(label))
	case *spec.TQuantity:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, uint64(e.prog.Limits.MaxWindow)
		}
		return fmt.Sprintf("_f4_expect_int(%s, %s, %d, %d)", rawExpr, pyQuote(label), lo, hi)
	case *spec.TBytes:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, uint64(e.prog.Limits.MaxText)
		}
		if x.Kind == spec.BytesAscii {
			return fmt.Sprintf("_f4_check_ascii(_f4_expect_str(%s, %s), %d, %d, %s, forbid_ctrl=True)", rawExpr, pyQuote(label), lo, hi, pyQuote(label))
		}
		return fmt.Sprintf("_f4_check_utf8(_f4_expect_str(%s, %s), %d, %d, %s, forbid_ctrl=True)", rawExpr, pyQuote(label), lo, hi, pyQuote(label))
	case *spec.TSeq:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, uint64(e.prog.Limits.MaxWindow)
		}
		elDec := e.emitSurfDecodeExpr("_el", x.Elem, label+"[]")
		return fmt.Sprintf("_f4_check_seq(tuple(%s for _el in _f4_expect_list(%s, %s)), %d, %d, %s)", elDec, rawExpr, pyQuote(label), lo, hi, pyQuote(label))
	case *spec.TNominal:
		if cd, ok := e.choices[x.ID.Name]; ok {
			if !e.isTaggedChoice(cd) {
				return fmt.Sprintf("%s.from_json_obj(%s)", pyTypeIdent(x.ID.Name), rawExpr)
			}
			return fmt.Sprintf("_decode_%s_obj(%s)", pySnakeIdent(x.ID.Name), rawExpr)
		}
		if _, ok := e.records[x.ID.Name]; ok {
			return fmt.Sprintf("%s.from_json_obj(%s)", pyTypeIdent(x.ID.Name), rawExpr)
		}
	}
	return fmt.Sprintf("_f4_expect_str(%s, %s)", rawExpr, pyQuote(label))
}

func (e *pySurfEmitter) emitChoice(cd spec.ChoiceDefIR) {
	name := pyTypeIdent(cd.ID.Name)
	tagEnum := pyChoiceTagEnumName(cd.ID.Name)
	tagged := e.isTaggedChoice(cd)
	e.addExport(name)
	e.addExport(tagEnum)

	e.line("class %s(IntEnum):", tagEnum)
	for i, v := range cd.Variants {
		e.line("    %s = %d", pySanitizeIdent(v.Name), i+1)
	}
	e.line("")

	if !tagged {
		e.line("class %s(StrEnum):", name)
		for _, v := range cd.Variants {
			e.line("    %s = %s", pySanitizeIdent(v.Name), pyQuote(v.Name))
		}
		e.line("")
		e.line("    @property")
		e.line("    def fari_tag(self) -> %s:", tagEnum)
		for i, v := range cd.Variants {
			vid := pySanitizeIdent(v.Name)
			if i == len(cd.Variants)-1 {
				e.line("        return %s.%s", tagEnum, vid)
			} else {
				e.line("        if self is %s.%s:", name, vid)
				e.line("            return %s.%s", tagEnum, vid)
			}
		}
		e.line("")
		e.line("    @property")
		e.line("    def tag(self) -> str:")
		e.line("        return str(self)")
		e.line("")
		e.line("    def validate(self) -> None:")
		e.line("        return None")
		e.line("")
		e.line("    def to_json_obj(self) -> str:")
		e.line("        return str(self)")
		e.line("")
		e.line("    @classmethod")
		e.line("    def from_json_obj(cls, raw: Any) -> %s:", name)
		e.line("        s = _f4_expect_str(raw, %s)", pyQuote(cd.ID.Name))
		e.line("        try:")
		e.line("            return cls(s)")
		e.line("        except ValueError as exc:")
		e.line("            raise FariBoundaryError(f\"invalid %s tag {s!r}\") from exc", cd.ID.Name)
		e.line("")
		return
	}

	parts := make([]string, len(cd.Variants))
	for i, v := range cd.Variants {
		vCls := pyVariantClassName(cd.ID.Name, v.Name)
		vid := pySanitizeIdent(v.Name)
		parts[i] = vCls
		e.addExport(vCls)
		e.line("@dataclass(frozen=True, slots=True)")
		e.line("class %s:", vCls)
		for _, f := range v.Fields {
			e.line("    %s: %s", pyFieldIdent(f.Name), e.pyType(f.Type))
		}
		e.line("    fari_tag: ClassVar[Final[%s]] = %s.%s", tagEnum, tagEnum, vid)
		e.line("    tag: ClassVar[Final[Literal[%s]]] = %s", pyQuote(v.Name), pyQuote(v.Name))
		e.line("")
		e.line("    def __post_init__(self) -> None:")
		e.line("        self.validate()")
		e.line("")
		e.line("    def validate(self) -> None:")
		for _, f := range v.Fields {
			e.emitSurfValidate("self."+pyFieldIdent(f.Name), f.Type, cd.ID.Name+"."+v.Name+"."+f.Name, "        ")
		}
		e.line("        return None")
		e.line("")
		e.line("    def to_json_obj(self) -> dict[str, Any]:")
		e.line("        self.validate()")
		e.line("        return {")
		e.line("            \"tag\": %s,", pyQuote(v.Name))
		for _, f := range v.Fields {
			e.line("            %s: _f4_to_canonical_obj(self.%s),", pyQuote(f.Name), pyFieldIdent(f.Name))
		}
		e.line("        }")
		e.line("")
		if alias, ok := e.variantAliases[cd.ID.Name+"."+v.Name]; ok {
			e.line("%s = %s", alias, vCls)
			e.line("")
			e.addExport(alias)
		}
	}

	e.line("%s: TypeAlias = %s", name, strings.Join(parts, " | "))
	e.line("")
	decFn := "_decode_" + pySnakeIdent(cd.ID.Name) + "_obj"
	e.line("def %s(raw: Any) -> %s:", decFn, name)
	e.line("    obj = _f4_expect_object(raw, %s)", pyQuote(cd.ID.Name))
	e.line("    if \"tag\" not in obj:")
	e.line("        raise FariBoundaryError(%s)", pyQuote("missing tag for "+cd.ID.Name))
	e.line("    tag = _f4_expect_str(obj[\"tag\"], \"tag\")")
	for _, v := range cd.Variants {
		vCls := pyVariantClassName(cd.ID.Name, v.Name)
		allowed := []string{pyQuote("tag")}
		for _, f := range v.Fields {
			allowed = append(allowed, pyQuote(f.Name))
		}
		e.line("    if tag == %s:", pyQuote(v.Name))
		e.line("        _f4_expect_object(obj, %s, frozenset((%s,)))", pyQuote(cd.ID.Name+"."+v.Name), strings.Join(allowed, ", "))
		args := make([]string, len(v.Fields))
		for i, f := range v.Fields {
			e.line("        if %s not in obj:", pyQuote(f.Name))
			e.line("            raise FariBoundaryError(%s)", pyQuote("missing field "+f.Name))
			args[i] = fmt.Sprintf("%s=%s", pyFieldIdent(f.Name), e.emitSurfDecodeExpr("obj["+pyQuote(f.Name)+"]", f.Type, cd.ID.Name+"."+v.Name+"."+f.Name))
		}
		e.line("        return %s(%s)", vCls, strings.Join(args, ", "))
	}
	e.line("    raise FariBoundaryError(f\"invalid %s tag {tag!r}\")", cd.ID.Name)
	e.line("")
}

func (e *pySurfEmitter) emitRecord(rd spec.RecordDefIR) {
	name := pyTypeIdent(rd.ID.Name)
	e.addExport(name)
	e.line("@dataclass(frozen=True, slots=True)")
	e.line("class %s:", name)
	if len(rd.Fields) == 0 {
		e.line("    pass")
	} else {
		for _, f := range rd.Fields {
			e.line("    %s: %s", pyFieldIdent(f.Name), e.pyType(f.Type))
		}
	}
	e.line("")
	e.line("    def __post_init__(self) -> None:")
	e.line("        self.validate()")
	e.line("")
	e.line("    def validate(self) -> None:")
	for _, f := range rd.Fields {
		e.emitSurfValidate("self."+pyFieldIdent(f.Name), f.Type, rd.ID.Name+"."+f.Name, "        ")
	}
	e.line("        return None")
	e.line("")
	e.line("    def to_json_obj(self) -> dict[str, Any]:")
	e.line("        self.validate()")
	e.line("        return {")
	for _, f := range rd.Fields {
		e.line("            %s: _f4_to_canonical_obj(self.%s),", pyQuote(f.Name), pyFieldIdent(f.Name))
	}
	e.line("        }")
	e.line("")
	allowed := make([]string, len(rd.Fields))
	for i, f := range rd.Fields {
		allowed[i] = pyQuote(f.Name)
	}
	e.line("    @classmethod")
	e.line("    def from_json_obj(cls, raw: Any) -> %s:", name)
	if len(allowed) == 0 {
		e.line("        _f4_expect_object(raw, %s, frozenset())", pyQuote(rd.ID.Name))
		e.line("        return cls()")
	} else {
		e.line("        obj = _f4_expect_object(raw, %s, frozenset((%s,)))", pyQuote(rd.ID.Name), strings.Join(allowed, ", "))
		args := make([]string, len(rd.Fields))
		for i, f := range rd.Fields {
			e.line("        if %s not in obj:", pyQuote(f.Name))
			e.line("            raise FariBoundaryError(%s)", pyQuote("missing field "+f.Name))
			args[i] = fmt.Sprintf("%s=%s", pyFieldIdent(f.Name), e.emitSurfDecodeExpr("obj["+pyQuote(f.Name)+"]", f.Type, rd.ID.Name+"."+f.Name))
		}
		e.line("        return cls(%s)", strings.Join(args, ", "))
	}
	e.line("")
}

func (e *pySurfEmitter) emitBoundaryCodecs() {
	inName := pyTypeIdent(e.prog.Input)
	intentName := pyTypeIdent(e.prog.Intent)
	intentDec := "_decode_" + pySnakeIdent(e.prog.Intent) + "_obj"

	e.line("def decode_model(data: bytes | str) -> %s:", inName)
	e.line("    raw = parse_strict_json(data, max_bytes=%d, forbid_cr_nul=True)", e.prog.Limits.MaxModel)
	e.line("    return %s.from_json_obj(raw)", inName)
	e.line("")
	e.line("def encode_model(model: %s) -> bytes:", inName)
	e.line("    if not isinstance(model, %s):", inName)
	e.line("        raise FariValidationError(%s)", pyQuote("expected "+inName))
	e.line("    model.validate()")
	e.line("    encoded = canonical_json(model).encode(\"utf-8\", errors=\"strict\")")
	e.line("    if len(encoded) > %d:", e.prog.Limits.MaxModel)
	e.line("        raise FariBudgetError(\"encoded model exceeds %d bytes\")", e.prog.Limits.MaxModel)
	e.line("    return encoded")
	e.line("")

	e.line("def decode_intent(data: bytes | str) -> %s:", intentName)
	e.line("    raw = parse_strict_json(data, max_bytes=%d, forbid_cr_nul=True)", e.prog.Limits.MaxMachineBytes)
	e.line("    return %s(raw)", intentDec)
	e.line("")
	e.line("def encode_intent(intent: %s) -> bytes:", intentName)
	e.line("    intent.validate()")
	e.line("    encoded = canonical_json(intent).encode(\"utf-8\", errors=\"strict\")")
	e.line("    if len(encoded) > %d:", e.prog.Limits.MaxMachineBytes)
	e.line("        raise FariBudgetError(\"encoded intent exceeds %d bytes\")", e.prog.Limits.MaxMachineBytes)
	e.line("    return encoded")
	e.line("")

	if e.prog.Machine != nil {
		stName := pyTypeIdent(e.prog.Machine.State)
		stDec := "_decode_" + pySnakeIdent(e.prog.Machine.State) + "_obj"
		e.addExport("decode_state")
		e.addExport("encode_state")
		e.line("def decode_state(data: bytes | str) -> %s:", stName)
		e.line("    raw = parse_strict_json(data, max_bytes=%d, forbid_cr_nul=True)", e.prog.Limits.MaxMachineBytes)
		e.line("    return %s(raw)", stDec)
		e.line("")
		e.line("def encode_state(state: %s) -> bytes:", stName)
		e.line("    state.validate()")
		e.line("    encoded = canonical_json(state).encode(\"utf-8\", errors=\"strict\")")
		e.line("    if len(encoded) > %d:", e.prog.Limits.MaxMachineBytes)
		e.line("        raise FariBudgetError(\"encoded state exceeds %d bytes\")", e.prog.Limits.MaxMachineBytes)
		e.line("    return encoded")
		e.line("")
	}
}

func (e *pySurfEmitter) emitFrameAndRender(body []any) *spec.Diag {
	inName := pyTypeIdent(e.prog.Input)
	intentName := pyTypeIdent(e.prog.Intent)

	e.line("class NodeKind(StrEnum):")
	e.line("    GROUP = \"group\"")
	e.line("    PROGRESS = \"progress\"")
	e.line("    BUTTON = \"button\"")
	e.line("    IMAGE = \"image\"")
	e.line("    TEXT = \"text\"")
	if e.isV3() {
		for _, k := range []struct{ c, v string }{
			{"LANDMARK", "landmark"}, {"HEADING", "heading"}, {"PRE", "pre"}, {"CODE", "code"},
			{"STATUS", "status"}, {"DISCLOSURE", "disclosure"}, {"LINK", "link"},
			{"FORM", "form"}, {"LABEL", "label"}, {"INPUT", "input"}, {"SELECT", "select"}, {"CHECKBOX", "checkbox"},
			{"TABLE", "table"}, {"THEAD", "thead"}, {"TBODY", "tbody"}, {"TR", "tr"}, {"TH", "th"}, {"TD", "td"},
			{"DIALOG", "dialog"},
			{"SVG", "svg"}, {"SVG_RECT", "svg_rect"}, {"SVG_CIRCLE", "svg_circle"}, {"SVG_LINE", "svg_line"},
			{"SVG_PATH", "svg_path"}, {"SVG_TEXT", "svg_text"}, {"SVG_G", "svg_g"},
			{"SLOT", "slot"},
		} {
			e.line("    %s = %s", k.c, pyQuote(k.v))
		}
	}
	e.line("")

	if e.isV3() {
		e.addExport("SelectOption")
		e.addExport("resolve_binding")
		e.line("@dataclass(frozen=True, slots=True)")
		e.line("class SelectOption:")
		e.line("    value: str")
		e.line("    label: str")
		e.line("    disabled: bool = False")
		e.line("")
		e.line("    def to_json_obj(self) -> dict[str, Any]:")
		e.line("        return {\"value\": self.value, \"label\": self.label, \"disabled\": self.disabled}")
		e.line("")
	}

	e.line("@dataclass(frozen=True, slots=True)")
	e.line("class Binding:")
	e.line("    slot: int")
	e.line("    key: str")
	e.line("    intent: %s", intentName)
	if e.isV3() {
		e.line("    event: str = \"activate\"")
		e.line("    value_field: str | None = None")
		e.line("")
		e.line("    def to_json_obj(self) -> dict[str, Any]:")
		e.line("        obj: dict[str, Any] = {\"slot\": self.slot, \"key\": self.key, \"event\": self.event, \"intent\": self.intent.to_json_obj()}")
		e.line("        if self.value_field is not None:")
		e.line("            obj[\"valueField\"] = self.value_field")
		e.line("        return obj")
	} else {
		e.line("")
		e.line("    def to_json_obj(self) -> dict[str, Any]:")
		e.line("        return {\"slot\": self.slot, \"key\": self.key, \"intent\": self.intent.to_json_obj()}")
	}
	e.line("")

	e.line("@dataclass(frozen=True, slots=True)")
	e.line("class Node:")
	e.line("    kind: NodeKind")
	e.line("    key: str")
	e.line("    classes: tuple[str, ...] = ()")
	e.line("    label: str | None = None")
	e.line("    title: str | None = None")
	e.line("    text: str | None = None")
	if e.isV3() {
		e.line("    value: int | str | None = None")
		e.line("    max: int | str | None = None")
	} else {
		e.line("    value: int | None = None")
		e.line("    max: int | None = None")
	}
	e.line("    pressed: bool | None = None")
	e.line("    disabled: bool = False")
	e.line("    binding_slot: int | None = None")
	e.line("    children: tuple[Node, ...] = ()")
	if e.isV3() {
		for _, fld := range pyV3NodeFields {
			e.line("    %s: %s = %s", fld[0], fld[1], fld[2])
		}
	}
	e.line("")
	e.line("    def to_json_obj(self) -> dict[str, Any]:")
	e.line("        return {")
	e.line("            \"kind\": str(self.kind),")
	e.line("            \"key\": self.key,")
	e.line("            \"classes\": list(self.classes),")
	e.line("            \"label\": self.label,")
	e.line("            \"title\": self.title,")
	e.line("            \"text\": self.text,")
	e.line("            \"value\": self.value,")
	e.line("            \"max\": self.max,")
	e.line("            \"pressed\": self.pressed,")
	e.line("            \"disabled\": self.disabled,")
	e.line("            \"binding_slot\": self.binding_slot,")
	e.line("            \"children\": [c.to_json_obj() for c in self.children],")
	if e.isV3() {
		for _, fld := range pyV3NodeFields {
			switch fld[0] {
			case "options":
				e.line("            \"options\": [o.to_json_obj() for o in self.options],")
			case "event_slots":
				e.line("            \"event_slots\": dict(self.event_slots) if self.event_slots is not None else None,")
			case "params":
				e.line("            \"params\": _f4_to_canonical_obj(self.params),")
			default:
				e.line("            %s: self.%s,", pyQuote(fld[0]), fld[0])
			}
		}
	}
	e.line("        }")
	e.line("")

	e.line("@dataclass(frozen=True, slots=True)")
	e.line("class Frame:")
	e.line("    nodes: tuple[Node, ...] = ()")
	e.line("    bindings: tuple[Binding, ...] = ()")
	e.line("")
	e.line("    def binding(self, slot: int) -> Binding | None:")
	e.line("        if isinstance(slot, bool) or not isinstance(slot, int):")
	e.line("            return None")
	e.line("        if 0 <= slot < len(self.bindings) and self.bindings[slot].slot == slot:")
	e.line("            return self.bindings[slot]")
	e.line("        for b in self.bindings:")
	e.line("            if b.slot == slot:")
	e.line("                return b")
	e.line("        return None")
	e.line("")
	e.line("    def to_json_obj(self) -> dict[str, Any]:")
	e.line("        return {")
	e.line("            \"nodes\": [n.to_json_obj() for n in self.nodes],")
	e.line("            \"bindings\": [b.to_json_obj() for b in self.bindings],")
	e.line("        }")
	e.line("")

	e.line("@runtime_checkable")
	e.line("class SurfaceSink(Protocol):")
	e.line("    def present(self, frame: Frame) -> None: ...")
	e.line("")
	e.line("@runtime_checkable")
	e.line("class AsyncSurfaceSink(Protocol):")
	e.line("    async def present(self, frame: Frame) -> None: ...")
	e.line("")

	e.line("def _f4_bump_elements(count: int, depth: int) -> int:")
	e.line("    count += 1")
	e.line("    if count > %d:", e.prog.Limits.MaxElements)
	e.line("        raise FariBudgetError(\"surface element count exceeds %d\")", e.prog.Limits.MaxElements)
	e.line("    if depth > %d:", e.prog.Limits.MaxDepth)
	e.line("        raise FariBudgetError(\"surface depth exceeds %d\")", e.prog.Limits.MaxDepth)
	e.line("    return count")
	e.line("")

	if e.isV3() {
		e.line("_F4_ROUTE_RE = re.compile(r\"^[a-zA-Z0-9_-]{1,64}$\")")
		e.line("_F4_SLOT_RE = re.compile(r\"^[a-zA-Z_][a-zA-Z0-9_-]{0,63}$\")")
		e.line("_F4_SVG_PATH_RE = re.compile(r\"^[MmLlHhVvCcSsQqTtAaZz0-9., +-]{1,1024}$\")")
		e.line("_F4_UNSET: Final[Any] = object()")
		intentCD := e.choices[e.prog.Intent]
		fieldAttrMap := map[string]string{}
		enumFields := map[string]string{}
		var enumKeys []string
		for _, v := range intentCD.Variants {
			for _, f := range v.Fields {
				pyAttr := pyFieldIdent(f.Name)
				if pyAttr != f.Name {
					fieldAttrMap[f.Name] = pyAttr
				}
				if nom, ok := e.unwrapType(f.Type).(*spec.TNominal); ok {
					if enumCD, ok := e.choices[nom.ID.Name]; ok && !e.isTaggedChoice(enumCD) {
						k := fmt.Sprintf("(%s, %s)", pyQuote(v.Name), pyQuote(pyAttr))
						if _, dup := enumFields[k]; !dup {
							enumFields[k] = pyTypeIdent(enumCD.ID.Name)
							enumKeys = append(enumKeys, k)
						}
					}
				}
			}
		}
		if len(fieldAttrMap) == 0 {
			e.line("_F4_INTENT_FIELD_ATTRS: Final[dict[str, str]] = {}")
		} else {
			parts := make([]string, 0, len(fieldAttrMap))
			for _, k := range slices.Sorted(maps.Keys(fieldAttrMap)) {
				parts = append(parts, fmt.Sprintf("%s: %s", pyQuote(k), pyQuote(fieldAttrMap[k])))
			}
			e.line("_F4_INTENT_FIELD_ATTRS: Final[dict[str, str]] = {%s}", strings.Join(parts, ", "))
		}
		if len(enumKeys) == 0 {
			e.line("_F4_INTENT_ENUM_FIELDS: Final[dict[tuple[str, str], Any]] = {}")
		} else {
			slices.Sort(enumKeys)
			parts := make([]string, 0, len(enumKeys))
			for _, k := range enumKeys {
				parts = append(parts, fmt.Sprintf("%s: %s", k, enumFields[k]))
			}
			e.line("_F4_INTENT_ENUM_FIELDS: Final[dict[tuple[str, str], Any]] = {%s}", strings.Join(parts, ", "))
		}
		e.line("")
		e.line("def _f4_append_binding(key: str, intent: %s, bindings: list[Binding], event: str = \"activate\", value_field: str | None = None) -> int:", intentName)
		e.line("    intent.validate()")
		e.line("    if len(bindings) >= %d:", e.prog.Limits.MaxActions)
		e.line("        raise FariBudgetError(\"surface action count exceeds %d\")", e.prog.Limits.MaxActions)
		e.line("    slot = len(bindings)")
		e.line("    bindings.append(Binding(slot=slot, key=key, intent=intent, event=event, value_field=value_field))")
		e.line("    return slot")
		e.line("")
		e.line("def resolve_binding(binding: Binding, raw_value: Any = _F4_UNSET) -> %s:", intentName)
		e.line("    if not isinstance(binding, Binding):")
		e.line("        raise FariBoundaryError(\"expected Binding\")")
		e.line("    binding.intent.validate()")
		e.line("    if binding.value_field is None or raw_value is _F4_UNSET:")
		e.line("        return binding.intent")
		e.line("    if not isinstance(binding.value_field, str) or not binding.value_field:")
		e.line("        raise FariBoundaryError(\"invalid binding value_field\")")
		e.line("    attr_name = _F4_INTENT_FIELD_ATTRS.get(binding.value_field, binding.value_field)")
		e.line("    if attr_name not in type(binding.intent).__dataclass_fields__ or attr_name.startswith(\"_\"):")
		e.line("        raise FariBoundaryError(\"invalid binding value_field\")")
		e.line("    enum_cls = _F4_INTENT_ENUM_FIELDS.get((binding.intent.tag, attr_name))")
		e.line("    val = raw_value")
		e.line("    if enum_cls is not None and isinstance(val, str) and not isinstance(val, enum_cls):")
		e.line("        val = enum_cls.from_json_obj(val)")
		e.line("    next_intent = replace(binding.intent, **{attr_name: val})")
		e.line("    next_intent.validate()")
		e.line("    return next_intent")
		e.line("")
	} else {
		e.line("def _f4_append_binding(key: str, intent: %s, bindings: list[Binding]) -> int:", intentName)
		e.line("    intent.validate()")
		e.line("    if len(bindings) >= %d:", e.prog.Limits.MaxActions)
		e.line("        raise FariBudgetError(\"surface action count exceeds %d\")", e.prog.Limits.MaxActions)
		e.line("    slot = len(bindings)")
		e.line("    bindings.append(Binding(slot=slot, key=key, intent=intent))")
		e.line("    return slot")
		e.line("")
	}

	e.line("def _f4_check_frame_budgets(elements: int, bindings: list[Binding]) -> None:")
	e.line("    if elements > %d or len(bindings) > %d:", e.prog.Limits.MaxElements, e.prog.Limits.MaxActions)
	e.line("        raise FariBudgetError(\"surface budget exceeded\")")
	e.line("    bind_bytes = canonical_json([b.to_json_obj() for b in bindings]).encode(\"utf-8\", errors=\"strict\")")
	e.line("    if len(bind_bytes) > %d:", e.prog.Limits.MaxBindings)
	e.line("        raise FariBudgetError(\"surface bindings exceed %d bytes\")", e.prog.Limits.MaxBindings)
	e.line("")

	e.line("def render(m: %s) -> Frame:", inName)
	e.line("    if not isinstance(m, %s):", inName)
	e.line("        raise FariValidationError(%s)", pyQuote("expected "+inName))
	e.line("    m.validate()")
	e.line("    _ = encode_model(m)")
	e.line("    _root_nodes: list[Node] = []")
	e.line("    _bindings: list[Binding] = []")
	e.line("    _elements: int = 0")
	if d := e.emitBodyNodes(body, "_root_nodes", 1, "    "); d != nil {
		return d
	}
	e.line("    _f4_check_frame_budgets(_elements, _bindings)")
	e.line("    return Frame(nodes=tuple(_root_nodes), bindings=tuple(_bindings))")
	e.line("")
	return nil
}

func (e *pySurfEmitter) pyPath(path string) string {
	parts := strings.Split(path, ".")
	for n := len(parts); n >= 1; n-- {
		prefix := strings.Join(parts[:n], ".")
		if bound, ok := e.matchBindings[prefix]; ok {
			out := bound
			for _, field := range parts[n:] {
				out += "." + pyFieldIdent(field)
			}
			return out
		}
	}
	out := "m"
	if parts[0] == e.loop {
		out = "_item"
	}
	for _, field := range parts[1:] {
		out += "." + pyFieldIdent(field)
	}
	return out
}

func (e *pySurfEmitter) pyValue(val any) string {
	switch x := val.(type) {
	case string:
		return pyQuote(x)
	case bool:
		if x {
			return "True"
		}
		return "False"
	case float64:
		return strconv.FormatInt(int64(x), 10)
	case int:
		return strconv.Itoa(x)
	case []any:
		switch x[0] {
		case "get":
			return e.pyPath(x[1].(string))
		case "value":
			return e.pyValue(x[1])
		case "lookup":
			return e.tables[x[1].(string)] + "(" + e.pyPath(x[2].(string)) + ".tag)"
		case "flag":
			return fmt.Sprintf("_f4_flag(%s, %s)", e.pyPath(x[1].(string)), pyQuote(x[2].(string)))
		case "classes":
			parts := make([]string, 0, len(x)-1)
			for _, part := range x[1:] {
				parts = append(parts, e.pyValue(part))
			}
			return "_f4_class_list([" + strings.Join(parts, ", ") + "])"
		}
	}
	panic("unrecognized checked surface value")
}

func (e *pySurfEmitter) pyClassesExpr(val any) string {
	if arr, ok := val.([]any); ok && len(arr) > 0 && arr[0] == "classes" {
		return e.pyValue(val)
	}
	return "_f4_class_list([" + e.pyValue(val) + "])"
}

func (e *pySurfEmitter) resolvePathType(path string) spec.Type {
	parts := strings.Split(path, ".")
	var cur spec.Type
	if parts[0] == e.loop {
		cur = e.loopElemType()
	} else {
		cur = &spec.TNominal{ID: spec.NominalID{Name: e.prog.Input}}
	}
	for _, field := range parts[1:] {
		if cur == nil {
			return nil
		}
		nom, ok := e.unwrapType(cur).(*spec.TNominal)
		if !ok {
			return nil
		}
		if rd, ok := e.records[nom.ID.Name]; ok {
			var found spec.Type
			for _, f := range rd.Fields {
				if f.Name == field {
					found = f.Type
					break
				}
			}
			cur = found
		} else {
			return nil
		}
	}
	return cur
}

func (e *pySurfEmitter) loopElemType() spec.Type {
	if e.loopWindowPath == "" {
		return nil
	}
	wt := e.resolvePathType(e.loopWindowPath)
	if wt == nil {
		return nil
	}
	if sq, ok := e.unwrapType(wt).(*spec.TSeq); ok {
		return sq.Elem
	}
	return nil
}

func (e *pySurfEmitter) resolveChoiceForPath(path string) (spec.ChoiceDefIR, bool) {
	parts := strings.Split(path, ".")
	var cur spec.Type
	if parts[0] == e.loop {
		cur = e.loopElemType()
	} else {
		cur = &spec.TNominal{ID: spec.NominalID{Name: e.prog.Input}}
	}
	for _, field := range parts[1:] {
		if cur == nil {
			return spec.ChoiceDefIR{}, false
		}
		nom, ok := e.unwrapType(cur).(*spec.TNominal)
		if !ok {
			return spec.ChoiceDefIR{}, false
		}
		if rd, ok := e.records[nom.ID.Name]; ok {
			var found spec.Type
			for _, f := range rd.Fields {
				if f.Name == field {
					found = f.Type
					break
				}
			}
			cur = found
			continue
		}
		if cd, ok := e.choices[nom.ID.Name]; ok {
			var found spec.Type
			for _, v := range cd.Variants {
				for _, f := range v.Fields {
					if f.Name == field {
						found = f.Type
						break
					}
				}
			}
			cur = found
			continue
		}
		return spec.ChoiceDefIR{}, false
	}
	if cur == nil {
		return spec.ChoiceDefIR{}, false
	}
	if nom, ok := e.unwrapType(cur).(*spec.TNominal); ok {
		cd, ok := e.choices[nom.ID.Name]
		return cd, ok
	}
	return spec.ChoiceDefIR{}, false
}

var pyV3NodeFields = [][3]string{
	{"expanded", "bool | None", "None"}, {"role", "str | None", "None"}, {"level", "int | None", "None"},
	{"live", "str | None", "None"}, {"atomic", "bool | None", "None"}, {"open", "bool | None", "None"},
	{"modal", "bool | None", "None"}, {"summary", "str | None", "None"}, {"route", "str | None", "None"},
	{"params", "Any", "None"}, {"current", "bool | None", "None"}, {"external", "bool | None", "None"},
	{"for_key", "str | None", "None"}, {"input_kind", "str | None", "None"}, {"placeholder", "str | None", "None"},
	{"min", "int | str | None", "None"}, {"step", "int | None", "None"}, {"event_slots", "dict[str, int] | None", "None"},
	{"options", "tuple[SelectOption, ...]", "()"}, {"checked", "bool | None", "None"},
	{"scope", "str | None", "None"}, {"sort", "str | None", "None"}, {"colspan", "int | None", "None"},
	{"width", "int | str | None", "None"}, {"height", "int | str | None", "None"},
	{"view_box", "str | None", "None"}, {"preserve_aspect_ratio", "str | None", "None"},
	{"hidden", "bool | None", "None"}, {"fill", "str | None", "None"}, {"stroke", "str | None", "None"},
	{"stroke_width", "int | str | None", "None"}, {"opacity", "int | str | None", "None"},
	{"stroke_linecap", "str | None", "None"}, {"stroke_linejoin", "str | None", "None"},
	{"x", "int | str | None", "None"}, {"y", "int | str | None", "None"},
	{"x1", "int | str | None", "None"}, {"y1", "int | str | None", "None"},
	{"x2", "int | str | None", "None"}, {"y2", "int | str | None", "None"},
	{"cx", "int | str | None", "None"}, {"cy", "int | str | None", "None"},
	{"r", "int | str | None", "None"}, {"rx", "int | str | None", "None"}, {"ry", "int | str | None", "None"},
	{"d", "str | None", "None"}, {"text_anchor", "str | None", "None"}, {"font_size", "int | str | None", "None"},
	{"transform", "str | None", "None"}, {"slot_name", "str | None", "None"}, {"slot_param", "str | None", "None"},
}

func (e *pySurfEmitter) emitBodyNodes(body []any, targetList string, depth int, indent string) *spec.Diag {
	emitted := false
	for _, child := range body {
		n := child.([]any)
		switch n[0] {
		case "nonempty", "when":
			cond := e.pyPath(n[1].(string))
			if n[0] == "nonempty" {
				cond = "len(" + cond + ") > 0"
			}
			e.line("%sif %s:", indent, cond)
			if d := e.emitBodyNodes(n[2].([]any), targetList, depth, indent+"    "); d != nil {
				return d
			}
			emitted = true
		case "each":
			winPath := n[1].(string)
			seenVar := e.freshTmp()
			e.line("%s%s: set[str] = set()", indent, seenVar)
			e.line("%sfor _item in %s:", indent, e.pyPath(winPath))
			prevLoop, prevWin := e.loop, e.loopWindowPath
			e.loop = n[2].(string)
			e.loopWindowPath = winPath
			e.line("%s    _item_key = %s", indent, e.pyPath(n[3].(string)))
			e.line("%s    _item_key_bytes = _item_key.encode(\"utf-8\", errors=\"strict\")", indent)
			e.line("%s    if not _item_key or len(_item_key_bytes) > 96 or _item_key.startswith(\"@\") or _item_key in %s:", indent, seenVar)
			e.line("%s        raise FariRuntimeError(\"invalid or duplicate item key\")", indent)
			e.line("%s    %s.add(_item_key)", indent, seenVar)
			if e.isV3() {
				ord := e.loopOrdinal
				e.loopOrdinal++
				e.line("%s    _b_key = f\"%d:{_item_key}\"", indent, ord)
			}
			if d := e.emitBodyNodes(n[4].([]any), targetList, depth, indent+"    "); d != nil {
				return d
			}
			e.loop, e.loopWindowPath = prevLoop, prevWin
			emitted = true
		case "match":
			path := n[1].(string)
			arms := n[2].(map[string]any)
			cd, hasCD := e.resolveChoiceForPath(path)
			e.matchCounter++
			mid := e.matchCounter
			subj := e.freshTmp()
			e.line("%s%s = %s", indent, subj, e.pyPath(path))
			e.line("%smatch %s:", indent, subj)
			for _, vName := range slices.Sorted(maps.Keys(arms)) {
				armBody := arms[vName].([]any)
				saved := map[string]string{}
				if hasCD && !e.isTaggedChoice(cd) {
					e.line("%s    case %s.%s:", indent, pyTypeIdent(cd.ID.Name), pySanitizeIdent(vName))
				} else if hasCD {
					vCls := pyVariantClassName(cd.ID.Name, vName)
					e.line("%s    case %s():", indent, vCls)
					for _, v := range cd.Variants {
						if v.Name == vName {
							for _, f := range v.Fields {
								fullPath := path + "." + f.Name
								vvar := fmt.Sprintf("_m%d_%s", mid, pyFieldIdent(f.Name))
								e.line("%s        %s = %s.%s", indent, vvar, subj, pyFieldIdent(f.Name))
								saved[fullPath] = e.matchBindings[fullPath]
								e.matchBindings[fullPath] = vvar
							}
							break
						}
					}
				} else {
					e.line("%s    case _ if getattr(%s, \"tag\", None) == %s:", indent, subj, pyQuote(vName))
				}
				if d := e.emitBodyNodes(armBody, targetList, depth, indent+"        "); d != nil {
					return d
				}
				for k, old := range saved {
					if old == "" {
						delete(e.matchBindings, k)
					} else {
						e.matchBindings[k] = old
					}
				}
			}
			if hasCD {
				e.line("%s    case _ as _s4_never:", indent)
				e.line("%s        assert_never(_s4_never)", indent)
			}
			emitted = true
		case "slot":
			e.emitSlot(n, targetList, depth, indent)
			emitted = true
		case "el":
			if d := e.emitElement(n, targetList, depth, indent); d != nil {
				return d
			}
			emitted = true
		case "text":
			// Handled inside elements.
		default:
			return spec.NewDiag(spec.ErrTarget, spec.Span{}, "unrecognized surface node %v", n[0])
		}
	}
	if !emitted {
		e.line("%spass", indent)
	}
	return nil
}

func (e *pySurfEmitter) emitSlot(n []any, targetList string, depth int, indent string) {
	attrs := n[2].(map[string]any)
	keyExpr := pyQuote(fmt.Sprintf("@%d", e.ordinal))
	e.ordinal++
	if e.loop != "" {
		keyExpr = "_b_key"
	}
	e.line("%s_elements = _f4_bump_elements(_elements, %d)", indent, depth)
	sVar := e.freshTmp()
	e.line("%s%s = str(%s)", indent, sVar, e.pyValue(n[1]))
	e.line("%sif not _F4_SLOT_RE.match(%s):", indent, sVar)
	e.line("%s    raise FariRuntimeError(\"invalid slot name\")", indent)
	clsExpr := "()"
	if cls, ok := attrs["class"]; ok {
		clsExpr = e.pyClassesExpr(cls)
	}
	prmExpr := "None"
	if prm, ok := attrs["param"]; ok {
		prmExpr = e.pyValue(prm)
	}
	e.line("%s%s.append(Node(kind=NodeKind.SLOT, key=%s, classes=%s, slot_name=%s, slot_param=%s))", indent, targetList, keyExpr, clsExpr, sVar, prmExpr)
}

func (e *pySurfEmitter) pyIntentFieldExpr(ft spec.Type, raw any) string {
	if lit, ok := extractSurfaceStringLit(raw); ok {
		if nom, ok := e.unwrapType(ft).(*spec.TNominal); ok {
			if cd, ok := e.choices[nom.ID.Name]; ok && !e.isTaggedChoice(cd) {
				return fmt.Sprintf("%s.%s", pyTypeIdent(cd.ID.Name), pySanitizeIdent(lit))
			}
		}
	}
	return e.pyValue(raw)
}

func (e *pySurfEmitter) pyIntentExpr(a []any) string {
	vName := a[0].(string)
	cd := e.choices[e.prog.Intent]
	vCls := pyVariantClassName(cd.ID.Name, vName)
	var vFields []spec.FieldIR
	for _, v := range cd.Variants {
		if v.Name == vName {
			vFields = v.Fields
			break
		}
	}
	if len(vFields) == 0 {
		return vCls + "()"
	}
	argMap := a[1].(map[string]any)
	args := make([]string, len(vFields))
	for i, f := range vFields {
		args[i] = fmt.Sprintf("%s=%s", pyFieldIdent(f.Name), e.pyIntentFieldExpr(f.Type, argMap[f.Name]))
	}
	return fmt.Sprintf("%s(%s)", vCls, strings.Join(args, ", "))
}

func pyNodeKindEnum(tag string, attrs map[string]any) (string, string) {
	switch tag {
	case "div":
		if role, ok := attrs["role"].(string); ok && role == "status" {
			return "NodeKind.STATUS", ""
		}
		return "NodeKind.GROUP", ""
	case "span":
		if role, ok := attrs["role"].(string); ok && role == "img" {
			return "NodeKind.IMAGE", ""
		}
		return "NodeKind.TEXT", ""
	case "main", "nav", "header", "footer", "section", "article", "aside", "search":
		if r, ok := attrs["role"].(string); ok && r == "region" {
			return "NodeKind.LANDMARK", "region"
		}
		return "NodeKind.LANDMARK", tag
	case "h1", "h2", "h3", "h4", "h5", "h6":
		return "NodeKind.HEADING", tag[1:]
	case "details":
		return "NodeKind.DISCLOSURE", ""
	case "a":
		return "NodeKind.LINK", ""
	default:
		return "NodeKind." + strings.ToUpper(tag), ""
	}
}

func (e *pySurfEmitter) emitElement(n []any, targetList string, depth int, indent string) *spec.Diag {
	tag := n[1].(string)
	attrs := n[2].(map[string]any)
	children := n[3].([]any)

	if !e.isV3() {
		kind := "NodeKind.TEXT"
		switch tag {
		case "div":
			kind = "NodeKind.GROUP"
		case "progress":
			kind = "NodeKind.PROGRESS"
		case "button":
			kind = "NodeKind.BUTTON"
		case "span":
			if role, ok := attrs["role"].(string); ok && role == "img" {
				kind = "NodeKind.IMAGE"
			} else {
				kind = "NodeKind.TEXT"
			}
		}

		keyExpr := pyQuote(fmt.Sprintf("@%d", e.ordinal))
		e.ordinal++
		if e.loop != "" {
			keyExpr = "_item_key"
		}

		e.line("%s_elements = _f4_bump_elements(_elements, %d)", indent, depth)
		keyVar := e.freshTmp()
		e.line("%s%s = %s", indent, keyVar, keyExpr)

		classesExpr := "()"
		if cls, ok := attrs["class"]; ok {
			classesExpr = e.pyClassesExpr(cls)
		}

		labelExpr := "None"
		if lbl, ok := attrs["aria-label"]; ok {
			lblVar := e.freshTmp()
			e.line("%s%s = %s", indent, lblVar, e.pyValue(lbl))
			e.line("%sif not %s.strip():", indent, lblVar)
			e.line("%s    raise FariRuntimeError(\"blank accessible label\")", indent)
			labelExpr = lblVar
		}

		titleExpr := "None"
		if ttl, ok := attrs["title"]; ok {
			titleExpr = e.pyValue(ttl)
		}

		textExpr := "None"
		if kind == "NodeKind.TEXT" || kind == "NodeKind.BUTTON" {
			for _, ch := range children {
				cn := ch.([]any)
				if cn[0] == "text" {
					textExpr = e.pyValue(cn[1])
					break
				}
			}
		}

		valExpr, maxExpr := "None", "None"
		if kind == "NodeKind.PROGRESS" {
			if v, ok := attrs["value"]; ok {
				valExpr = e.pyValue(v)
			}
			if mv, ok := attrs["max"]; ok {
				maxExpr = e.pyValue(mv)
			}
		}

		pressedExpr := "None"
		if pr, ok := attrs["aria-pressed"]; ok {
			pressedExpr = e.pyValue(pr)
		}

		disabledExpr := "False"
		if dis, ok := attrs["disabled"]; ok {
			disVar := e.freshTmp()
			e.line("%s%s = %s", indent, disVar, e.pyValue(dis))
			disabledExpr = disVar
		}

		slotExpr := "None"
		if len(n) > 4 {
			actExpr := e.pyIntentExpr(n[4].([]any))
			slotVar := e.freshTmp()
			if disabledExpr != "False" {
				e.line("%s%s: int | None = None", indent, slotVar)
				e.line("%sif not %s:", indent, disabledExpr)
				e.line("%s    %s = _f4_append_binding(%s, %s, _bindings)", indent, slotVar, keyVar, actExpr)
			} else {
				e.line("%s%s = _f4_append_binding(%s, %s, _bindings)", indent, slotVar, keyVar, actExpr)
			}
			slotExpr = slotVar
		}

		childrenExpr := "()"
		if kind == "NodeKind.GROUP" {
			chVar := e.freshTmp()
			e.line("%s%s: list[Node] = []", indent, chVar)
			if d := e.emitBodyNodes(children, chVar, depth+1, indent); d != nil {
				return d
			}
			childrenExpr = fmt.Sprintf("tuple(%s)", chVar)
		}

		e.line("%s%s.append(Node(kind=%s, key=%s, classes=%s, label=%s, title=%s, text=%s, value=%s, max=%s, pressed=%s, disabled=%s, binding_slot=%s, children=%s))",
			indent, targetList, kind, keyVar, classesExpr, labelExpr, titleExpr, textExpr, valExpr, maxExpr, pressedExpr, disabledExpr, slotExpr, childrenExpr)
		return nil
	}

	kind, extra := pyNodeKindEnum(tag, attrs)
	keyExpr := pyQuote(fmt.Sprintf("@%d", e.ordinal))
	e.ordinal++
	if e.loop != "" {
		keyExpr = "_b_key"
	}
	e.line("%s_elements = _f4_bump_elements(_elements, %d)", indent, depth)
	keyVar := e.freshTmp()
	e.line("%s%s = %s", indent, keyVar, keyExpr)
	kwargs := []string{fmt.Sprintf("kind=%s", kind), fmt.Sprintf("key=%s", keyVar)}
	if cls, ok := attrs["class"]; ok {
		kwargs = append(kwargs, "classes="+e.pyClassesExpr(cls))
	}
	if lbl, ok := attrs["aria-label"]; ok {
		lblVar := e.freshTmp()
		e.line("%s%s = %s", indent, lblVar, e.pyValue(lbl))
		e.line("%sif not %s.strip():", indent, lblVar)
		e.line("%s    raise FariRuntimeError(\"blank accessible label\")", indent)
		kwargs = append(kwargs, "label="+lblVar)
	}
	if ttl, ok := attrs["title"]; ok {
		kwargs = append(kwargs, "title="+e.pyValue(ttl))
	}
	var inlineText string
	for _, ch := range children {
		cn := ch.([]any)
		if cn[0] == "text" {
			inlineText = e.pyValue(cn[1])
			break
		}
	}
	if inlineText != "" {
		kwargs = append(kwargs, "text="+inlineText)
	}
	disabledExpr := "False"
	if dis, ok := attrs["disabled"]; ok {
		disVar := e.freshTmp()
		e.line("%s%s = %s", indent, disVar, e.pyValue(dis))
		disabledExpr = disVar
		kwargs = append(kwargs, "disabled="+disVar)
	}
	if extra != "" && kind == "NodeKind.LANDMARK" {
		kwargs = append(kwargs, "role="+pyQuote(extra))
	}
	if extra != "" && kind == "NodeKind.HEADING" {
		kwargs = append(kwargs, "level="+extra)
	}
	for _, p := range [][2]string{
		{"aria-pressed", "pressed"}, {"aria-expanded", "expanded"}, {"aria-live", "live"},
		{"aria-atomic", "atomic"}, {"open", "open"}, {"modal", "modal"}, {"aria-current", "current"},
		{"external", "external"}, {"for", "for_key"}, {"type", "input_kind"}, {"placeholder", "placeholder"},
		{"min", "min"}, {"max", "max"}, {"step", "step"}, {"checked", "checked"}, {"scope", "scope"},
		{"colspan", "colspan"}, {"width", "width"}, {"height", "height"}, {"viewBox", "view_box"},
		{"preserveAspectRatio", "preserve_aspect_ratio"}, {"hidden", "hidden"}, {"fill", "fill"},
		{"stroke", "stroke"}, {"strokeWidth", "stroke_width"}, {"opacity", "opacity"},
		{"strokeLinecap", "stroke_linecap"}, {"strokeLinejoin", "stroke_linejoin"},
		{"x", "x"}, {"y", "y"}, {"x1", "x1"}, {"y1", "y1"}, {"x2", "x2"}, {"y2", "y2"},
		{"cx", "cx"}, {"cy", "cy"}, {"r", "r"}, {"rx", "rx"}, {"ry", "ry"},
		{"textAnchor", "text_anchor"}, {"fontSize", "font_size"}, {"transform", "transform"}, {"params", "params"},
	} {
		if v, ok := attrs[p[0]]; ok {
			if p[0] == "type" && tag != "input" {
				continue
			}
			kwargs = append(kwargs, p[1]+"="+e.pyValue(v))
		}
	}
	if v, ok := attrs["value"]; ok && tag != "select" {
		kwargs = append(kwargs, "value="+e.pyValue(v))
	}
	if tag == "select" {
		kwargs = append(kwargs, "value=str("+e.pyValue(attrs["value"])+")")
		opts := attrs["options"].([]any)
		if opts[0] == "enum_options" {
			cls := pyTypeIdent(opts[1].(string))
			kwargs = append(kwargs, fmt.Sprintf("options=tuple(SelectOption(value=str(_v), label=str(_v), disabled=False) for _v in %s)", cls))
		} else {
			kwargs = append(kwargs, fmt.Sprintf("options=tuple(SelectOption(value=_o.value, label=_o.label, disabled=getattr(_o, \"disabled\", False)) for _o in %s)", e.pyPath(opts[1].(string))))
		}
	}
	if sum, ok := attrs["summary"]; ok {
		sVar := e.freshTmp()
		e.line("%s%s = %s", indent, sVar, e.pyValue(sum))
		e.line("%sif not %s.strip():", indent, sVar)
		e.line("%s    raise FariRuntimeError(\"blank disclosure summary\")", indent)
		kwargs = append(kwargs, "summary="+sVar)
	}
	if rt, ok := attrs["route"]; ok {
		rVar := e.freshTmp()
		e.line("%s%s = str(%s)", indent, rVar, e.pyValue(rt))
		e.line("%sif not _F4_ROUTE_RE.match(%s):", indent, rVar)
		e.line("%s    raise FariRuntimeError(\"invalid link route\")", indent)
		kwargs = append(kwargs, "route="+rVar)
	}
	if srt, ok := attrs["sort"]; ok {
		sVar := e.freshTmp()
		e.line("%s%s = str(%s).lower()", indent, sVar, e.pyValue(srt))
		e.line("%sif %s not in (\"none\", \"ascending\", \"descending\"):", indent, sVar)
		e.line("%s    raise FariRuntimeError(\"invalid sort direction\")", indent)
		kwargs = append(kwargs, "sort="+sVar)
	}
	if dVal, ok := attrs["d"]; ok {
		dVar := e.freshTmp()
		e.line("%s%s = str(%s)", indent, dVar, e.pyValue(dVal))
		e.line("%sif not _F4_SVG_PATH_RE.match(%s):", indent, dVar)
		e.line("%s    raise FariRuntimeError(\"invalid svg path d\")", indent)
		kwargs = append(kwargs, "d="+dVar)
	}
	if len(n) > 4 {
		if tag == "input" {
			slotVar := e.freshTmp()
			evVar := e.freshTmp()
			e.line("%s%s: int | None = None", indent, slotVar)
			e.line("%s%s: dict[str, int] | None = None", indent, evVar)
			subIn := indent
			if disabledExpr != "False" {
				e.line("%sif not %s:", indent, disabledExpr)
				subIn = indent + "    "
			}
			e.line("%s%s = {}", subIn, evVar)
			for _, rawAct := range n[4:] {
				a := rawAct.([]any)
				evName := "activate"
				if len(a) > 2 {
					evName = a[2].(string)
				}
				vfExpr := "None"
				if len(a) > 3 {
					vfExpr = pyQuote(a[3].(string))
				}
				sv := e.freshTmp()
				e.line("%s%s = _f4_append_binding(%s, %s, _bindings, %s, %s)", subIn, sv, keyVar, e.pyIntentExpr(a), pyQuote(evName), vfExpr)
				e.line("%s%s[%s] = %s", subIn, evVar, pyQuote(evName), sv)
				e.line("%sif %s is None:", subIn, slotVar)
				e.line("%s    %s = %s", subIn, slotVar, sv)
			}
			kwargs = append(kwargs, "binding_slot="+slotVar, "event_slots="+evVar)
		} else {
			a := n[4].([]any)
			evName := "activate"
			if len(a) > 2 {
				evName = a[2].(string)
			}
			vfExpr := "None"
			if len(a) > 3 {
				vfExpr = pyQuote(a[3].(string))
			}
			slotVar := e.freshTmp()
			if disabledExpr != "False" {
				e.line("%s%s: int | None = None", indent, slotVar)
				e.line("%sif not %s:", indent, disabledExpr)
				e.line("%s    %s = _f4_append_binding(%s, %s, _bindings, %s, %s)", indent, slotVar, keyVar, e.pyIntentExpr(a), pyQuote(evName), vfExpr)
			} else {
				e.line("%s%s = _f4_append_binding(%s, %s, _bindings, %s, %s)", indent, slotVar, keyVar, e.pyIntentExpr(a), pyQuote(evName), vfExpr)
			}
			kwargs = append(kwargs, "binding_slot="+slotVar)
		}
	}
	hasChildEls := false
	for _, ch := range children {
		if ch.([]any)[0] != "text" {
			hasChildEls = true
			break
		}
	}
	if hasChildEls {
		svgBase := ""
		if tag == "svg" {
			svgBase = e.freshTmp()
			e.line("%s%s = _elements", indent, svgBase)
		}
		chVar := e.freshTmp()
		e.line("%s%s: list[Node] = []", indent, chVar)
		if d := e.emitBodyNodes(children, chVar, depth+1, indent); d != nil {
			return d
		}
		if tag == "svg" {
			e.line("%sif _elements - %s > %d:", indent, svgBase, e.prog.Limits.MaxSvgChildren)
			e.line("%s    raise FariBudgetError(\"svg children exceed %d\")", indent, e.prog.Limits.MaxSvgChildren)
		}
		kwargs = append(kwargs, fmt.Sprintf("children=tuple(%s)", chVar))
	}
	e.line("%s%s.append(Node(%s))", indent, targetList, strings.Join(kwargs, ", "))
	return nil
}

func (e *pySurfEmitter) emitMachineAndStores() *spec.Diag {
	m := e.prog.Machine
	stateCD, ok := e.choices[m.State]
	if !ok {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "missing checked machine state %s", m.State)
	}
	intentCD, ok := e.choices[e.prog.Intent]
	if !ok {
		return spec.NewDiag(spec.ErrTarget, spec.Span{}, "missing checked machine intent %s", e.prog.Intent)
	}
	initTag, ok := m.Initial["tag"].(string)
	if !ok || initTag == "" {
		return spec.NewDiag(spec.ErrTarget, stateCD.Span, "missing initial state tag")
	}

	stName := pyTypeIdent(m.State)
	intentName := pyTypeIdent(e.prog.Intent)
	initCls := pyVariantClassName(m.State, initTag)

	stateVariants := map[string]spec.VariantIR{}
	for _, v := range stateCD.Variants {
		stateVariants[v.Name] = v
	}
	intentVariants := map[string]spec.VariantIR{}
	for _, v := range intentCD.Variants {
		intentVariants[v.Name] = v
	}

	e.addExport("initial_state")
	e.addExport("update")
	e.addExport("MachineStore")
	e.addExport("AsyncMachineStore")

	e.line("def initial_state() -> %s:", stName)
	e.line("    return %s()", initCls)
	e.line("")

	e.line("def update(state: %s, event: %s) -> %s:", stName, intentName, stName)
	e.line("    state.validate()")
	e.line("    event.validate()")
	e.line("    next_state: %s", stName)
	e.line("    match (state, event):")
	for _, sTag := range slices.Sorted(maps.Keys(m.Cases)) {
		sCls := pyVariantClassName(m.State, sTag)
		for _, eTag := range slices.Sorted(maps.Keys(m.Cases[sTag])) {
			eCls := pyVariantClassName(e.prog.Intent, eTag)
			e.line("        case (%s(), %s()):", sCls, eCls)
			e.emitPyMachineExpr(m.Cases[sTag][eTag], m.State, stateVariants, "            ")
		}
	}
	e.line("        case _ as _s4_never:")
	e.line("            assert_never(_s4_never)")
	e.line("    next_state.validate()")
	e.line("    return next_state")
	e.line("")

	// Synchronous thread-safe MachineStore with threading.Lock.
	e.line("class MachineStore:")
	e.line("    \"\"\"Thread-safe state machine store backed by threading.Lock.\"\"\"")
	e.line("")
	e.line("    def __init__(self, initial: %s | None = None) -> None:", stName)
	e.line("        st = initial_state() if initial is None else initial")
	e.line("        st.validate()")
	e.line("        self._lock = threading.Lock()")
	e.line("        self._state: %s = st", stName)
	e.line("        self._last_error: str | None = None")
	e.line("")
	e.line("    @property")
	e.line("    def state(self) -> %s:", stName)
	e.line("        with self._lock:")
	e.line("            return self._state")
	e.line("")
	e.line("    @property")
	e.line("    def last_error(self) -> str | None:")
	e.line("        with self._lock:")
	e.line("            return self._last_error")
	e.line("")
	e.line("    def snapshot(self) -> tuple[%s, str | None]:", stName)
	e.line("        with self._lock:")
	e.line("            return (self._state, self._last_error)")
	e.line("")
	e.line("    def send(self, event: %s) -> %s:", intentName, stName)
	e.line("        with self._lock:")
	e.line("            try:")
	e.line("                next_state = update(self._state, event)")
	e.line("            except FariError as exc:")
	e.line("                self._last_error = str(exc)")
	e.line("                raise")
	e.line("            self._state = next_state")
	e.line("            self._last_error = None")
	e.line("            return self._state")
	e.line("")
	e.line("    def dispatch(self, slot: int, frame: Frame) -> %s:", stName)
	e.line("        binding = frame.binding(slot)")
	e.line("        if binding is None:")
	e.line("            with self._lock:")
	e.line("                self._last_error = f\"unknown binding slot {slot}\"")
	e.line("            raise FariRuntimeError(f\"unknown binding slot {slot}\")")
	e.line("        return self.send(binding.intent)")
	e.line("")
	e.line("    def reset(self, initial: %s | None = None) -> %s:", stName, stName)
	e.line("        st = initial_state() if initial is None else initial")
	e.line("        st.validate()")
	e.line("        with self._lock:")
	e.line("            self._state = st")
	e.line("            self._last_error = None")
	e.line("            return self._state")
	e.line("")

	// Asynchronous coroutine-safe AsyncMachineStore with asyncio.Lock.
	e.line("class AsyncMachineStore:")
	e.line("    \"\"\"Asyncio-safe state machine store backed by asyncio.Lock.\"\"\"")
	e.line("")
	e.line("    def __init__(self, initial: %s | None = None) -> None:", stName)
	e.line("        st = initial_state() if initial is None else initial")
	e.line("        st.validate()")
	e.line("        self._lock = asyncio.Lock()")
	e.line("        self._state: %s = st", stName)
	e.line("        self._last_error: str | None = None")
	e.line("")
	e.line("    @property")
	e.line("    def state(self) -> %s:", stName)
	e.line("        return self._state")
	e.line("")
	e.line("    @property")
	e.line("    def last_error(self) -> str | None:")
	e.line("        return self._last_error")
	e.line("")
	e.line("    async def snapshot(self) -> tuple[%s, str | None]:", stName)
	e.line("        async with self._lock:")
	e.line("            return (self._state, self._last_error)")
	e.line("")
	e.line("    async def send(self, event: %s) -> %s:", intentName, stName)
	e.line("        async with self._lock:")
	e.line("            try:")
	e.line("                next_state = update(self._state, event)")
	e.line("            except FariError as exc:")
	e.line("                self._last_error = str(exc)")
	e.line("                raise")
	e.line("            self._state = next_state")
	e.line("            self._last_error = None")
	e.line("            return self._state")
	e.line("")
	e.line("    async def dispatch(self, slot: int, frame: Frame) -> %s:", stName)
	e.line("        binding = frame.binding(slot)")
	e.line("        if binding is None:")
	e.line("            async with self._lock:")
	e.line("                self._last_error = f\"unknown binding slot {slot}\"")
	e.line("            raise FariRuntimeError(f\"unknown binding slot {slot}\")")
	e.line("        return await self.send(binding.intent)")
	e.line("")
	e.line("    async def reset(self, initial: %s | None = None) -> %s:", stName, stName)
	e.line("        st = initial_state() if initial is None else initial")
	e.line("        st.validate()")
	e.line("        async with self._lock:")
	e.line("            self._state = st")
	e.line("            self._last_error = None")
	e.line("            return self._state")
	e.line("")
	return nil
}

func pySurfMachineGet(expr any) string {
	arr := expr.([]any)
	path := arr[1].(string)
	if strings.HasPrefix(path, "state.") {
		return "state." + pyFieldIdent(strings.TrimPrefix(path, "state."))
	}
	return "event." + pyFieldIdent(strings.TrimPrefix(path, "event."))
}

func (e *pySurfEmitter) emitPyMachineExpr(expr any, stateChoice string, stateVariants map[string]spec.VariantIR, indent string) {
	arr := expr.([]any)
	switch arr[0] {
	case "state":
		e.line("%snext_state = state", indent)
	case "make":
		tag := arr[1].(string)
		fields := arr[2].(map[string]any)
		sv := stateVariants[tag]
		vCls := pyVariantClassName(stateChoice, tag)
		if len(sv.Fields) == 0 {
			e.line("%snext_state = %s()", indent, vCls)
		} else {
			args := make([]string, len(sv.Fields))
			for i, f := range sv.Fields {
				args[i] = fmt.Sprintf("%s=%s", pyFieldIdent(f.Name), pySurfMachineGet(fields[f.Name]))
			}
			e.line("%snext_state = %s(%s)", indent, vCls, strings.Join(args, ", "))
		}
	case "ifEq":
		lhs := pySurfMachineGet(arr[1])
		rhs := pySurfMachineGet(arr[2])
		e.line("%sif %s == %s:", indent, lhs, rhs)
		e.emitPyMachineExpr(arr[3], stateChoice, stateVariants, indent+"    ")
		e.line("%selse:", indent)
		e.emitPyMachineExpr(arr[4], stateChoice, stateVariants, indent+"    ")
	}
}

func (e *pySurfEmitter) emitExports() {
	e.line("__all__: Final[tuple[str, ...]] = (")
	for _, sym := range e.exports {
		e.line("    %s,", pyQuote(sym))
	}
	e.line(")")
}

func (e *pySurfEmitter) emitStubs() {
	w := &e.stubs
	w.WriteString("# Type stubs generated by fari4/codegen.EmitPythonSurface; DO NOT EDIT.\n")
	fmt.Fprintf(w, "# Source SHA256: %s\n", e.sourceDigest)
	fmt.Fprintf(w, "# Contract SHA256: %s\n\n", e.planDigest)
	w.WriteString("from __future__ import annotations\n\n")
	w.WriteString("from dataclasses import dataclass\n")
	w.WriteString("from enum import IntEnum, StrEnum\n")
	w.WriteString("from typing import Any, ClassVar, Final, Literal, Protocol, TypeAlias, runtime_checkable\n\n")
	w.WriteString("FARI_TARGET: Final[Literal[\"python\"]]\n")
	w.WriteString("FARI_ABI: Final[str]\n")
	w.WriteString("FARI_PROFILE: Final[str]\n")
	w.WriteString("FARI_ENTRY: Final[str]\n")
	if e.opt.Package != "" {
		w.WriteString("FARI_PACKAGE: Final[str]\n")
	}
	w.WriteString("FARI_CONTRACT_SHA256: Final[str]\n")
	w.WriteString("SOURCE_SHA256: Final[str]\n")
	w.WriteString("PLAN_JSON: Final[str]\n\n")
	w.WriteString("class FariError(Exception): ...\n")
	w.WriteString("class FariValidationError(FariError): ...\n")
	w.WriteString("class FariBoundaryError(FariError): ...\n")
	w.WriteString("class FariBudgetError(FariError): ...\n")
	w.WriteString("class FariRuntimeError(FariError): ...\n\n")
	w.WriteString("def parse_strict_json(data: bytes | str, *, max_bytes: int = ..., max_depth: int = ..., forbid_cr_nul: bool = ...) -> Any: ...\n")
	w.WriteString("def canonical_json(value: Any) -> str: ...\n")
	w.WriteString("def sha256_hex(data: bytes | str) -> str: ...\n\n")

	for _, td := range e.prog.Module.Types {
		if _, ok := e.planTypes[td.ID.Name]; ok {
			fmt.Fprintf(w, "%s: TypeAlias = %s\n", pyTypeIdent(td.ID.Name), e.pyType(td.Body))
		}
	}
	for _, cd := range e.prog.Module.Choices {
		if _, ok := e.planTypes[cd.ID.Name]; !ok {
			continue
		}
		name := pyTypeIdent(cd.ID.Name)
		tagEnum := pyChoiceTagEnumName(cd.ID.Name)
		fmt.Fprintf(w, "\nclass %s(IntEnum):\n", tagEnum)
		for i, v := range cd.Variants {
			fmt.Fprintf(w, "    %s = %d\n", pySanitizeIdent(v.Name), i+1)
		}
		if !e.isTaggedChoice(cd) {
			fmt.Fprintf(w, "\nclass %s(StrEnum):\n", name)
			for _, v := range cd.Variants {
				fmt.Fprintf(w, "    %s = %s\n", pySanitizeIdent(v.Name), pyQuote(v.Name))
			}
			fmt.Fprintf(w, "    @property\n    def fari_tag(self) -> %s: ...\n    @property\n    def tag(self) -> str: ...\n    def validate(self) -> None: ...\n    def to_json_obj(self) -> str: ...\n    @classmethod\n    def from_json_obj(cls, raw: Any) -> %s: ...\n", tagEnum, name)
		} else {
			parts := make([]string, len(cd.Variants))
			for i, v := range cd.Variants {
				vCls := pyVariantClassName(cd.ID.Name, v.Name)
				parts[i] = vCls
				fmt.Fprintf(w, "\n@dataclass(frozen=True, slots=True)\nclass %s:\n", vCls)
				for _, f := range v.Fields {
					fmt.Fprintf(w, "    %s: %s\n", pyFieldIdent(f.Name), e.pyType(f.Type))
				}
				fmt.Fprintf(w, "    fari_tag: ClassVar[Final[%s]]\n    tag: ClassVar[Final[Literal[%s]]]\n    def validate(self) -> None: ...\n    def to_json_obj(self) -> dict[str, Any]: ...\n", tagEnum, pyQuote(v.Name))
				if al, ok := e.variantAliases[cd.ID.Name+"."+v.Name]; ok {
					fmt.Fprintf(w, "%s: TypeAlias = %s\n", al, vCls)
				}
			}
			fmt.Fprintf(w, "%s: TypeAlias = %s\n", name, strings.Join(parts, " | "))
		}
	}
	for _, rd := range e.prog.Module.Records {
		if _, ok := e.planTypes[rd.ID.Name]; !ok {
			continue
		}
		name := pyTypeIdent(rd.ID.Name)
		fmt.Fprintf(w, "\n@dataclass(frozen=True, slots=True)\nclass %s:\n", name)
		for _, f := range rd.Fields {
			fmt.Fprintf(w, "    %s: %s\n", pyFieldIdent(f.Name), e.pyType(f.Type))
		}
		fmt.Fprintf(w, "    def validate(self) -> None: ...\n    def to_json_obj(self) -> dict[str, Any]: ...\n    @classmethod\n    def from_json_obj(cls, raw: Any) -> %s: ...\n", name)
	}

	inName := pyTypeIdent(e.prog.Input)
	intentName := pyTypeIdent(e.prog.Intent)
	fmt.Fprintf(w, "\nclass NodeKind(StrEnum):\n    GROUP = \"group\"\n    PROGRESS = \"progress\"\n    BUTTON = \"button\"\n    IMAGE = \"image\"\n    TEXT = \"text\"\n")
	if e.isV3() {
		for _, k := range []struct{ c, v string }{
			{"LANDMARK", "landmark"}, {"HEADING", "heading"}, {"PRE", "pre"}, {"CODE", "code"},
			{"STATUS", "status"}, {"DISCLOSURE", "disclosure"}, {"LINK", "link"},
			{"FORM", "form"}, {"LABEL", "label"}, {"INPUT", "input"}, {"SELECT", "select"}, {"CHECKBOX", "checkbox"},
			{"TABLE", "table"}, {"THEAD", "thead"}, {"TBODY", "tbody"}, {"TR", "tr"}, {"TH", "th"}, {"TD", "td"},
			{"DIALOG", "dialog"},
			{"SVG", "svg"}, {"SVG_RECT", "svg_rect"}, {"SVG_CIRCLE", "svg_circle"}, {"SVG_LINE", "svg_line"},
			{"SVG_PATH", "svg_path"}, {"SVG_TEXT", "svg_text"}, {"SVG_G", "svg_g"},
			{"SLOT", "slot"},
		} {
			fmt.Fprintf(w, "    %s = %s\n", k.c, pyQuote(k.v))
		}
		w.WriteString("\n@dataclass(frozen=True, slots=True)\nclass SelectOption:\n    value: str\n    label: str\n    disabled: bool = ...\n    def to_json_obj(self) -> dict[str, Any]: ...\n")
	}
	w.WriteString("\n")
	if e.isV3() {
		fmt.Fprintf(w, "@dataclass(frozen=True, slots=True)\nclass Binding:\n    slot: int\n    key: str\n    intent: %s\n    event: str = ...\n    value_field: str | None = ...\n    def to_json_obj(self) -> dict[str, Any]: ...\n\n", intentName)
		w.WriteString("@dataclass(frozen=True, slots=True)\nclass Node:\n    kind: NodeKind\n    key: str\n    classes: tuple[str, ...] = ...\n    label: str | None = ...\n    title: str | None = ...\n    text: str | None = ...\n    value: int | str | None = ...\n    max: int | str | None = ...\n    pressed: bool | None = ...\n    disabled: bool = ...\n    binding_slot: int | None = ...\n    children: tuple[Node, ...] = ...\n")
		for _, fld := range pyV3NodeFields {
			fmt.Fprintf(w, "    %s: %s = ...\n", fld[0], fld[1])
		}
		w.WriteString("    def to_json_obj(self) -> dict[str, Any]: ...\n\n")
		fmt.Fprintf(w, "def resolve_binding(binding: Binding, raw_value: Any = ...) -> %s: ...\n", intentName)
	} else {
		fmt.Fprintf(w, "@dataclass(frozen=True, slots=True)\nclass Binding:\n    slot: int\n    key: str\n    intent: %s\n    def to_json_obj(self) -> dict[str, Any]: ...\n\n", intentName)
		w.WriteString("@dataclass(frozen=True, slots=True)\nclass Node:\n    kind: NodeKind\n    key: str\n    classes: tuple[str, ...] = ...\n    label: str | None = ...\n    title: str | None = ...\n    text: str | None = ...\n    value: int | None = ...\n    max: int | None = ...\n    pressed: bool | None = ...\n    disabled: bool = ...\n    binding_slot: int | None = ...\n    children: tuple[Node, ...] = ...\n    def to_json_obj(self) -> dict[str, Any]: ...\n\n")
	}
	w.WriteString("@dataclass(frozen=True, slots=True)\nclass Frame:\n    nodes: tuple[Node, ...] = ...\n    bindings: tuple[Binding, ...] = ...\n    def binding(self, slot: int) -> Binding | None: ...\n    def to_json_obj(self) -> dict[str, Any]: ...\n\n")
	w.WriteString("@runtime_checkable\nclass SurfaceSink(Protocol):\n    def present(self, frame: Frame) -> None: ...\n\n")
	w.WriteString("@runtime_checkable\nclass AsyncSurfaceSink(Protocol):\n    async def present(self, frame: Frame) -> None: ...\n\n")
	fmt.Fprintf(w, "def decode_model(data: bytes | str) -> %s: ...\n", inName)
	fmt.Fprintf(w, "def encode_model(model: %s) -> bytes: ...\n", inName)
	fmt.Fprintf(w, "def decode_intent(data: bytes | str) -> %s: ...\n", intentName)
	fmt.Fprintf(w, "def encode_intent(intent: %s) -> bytes: ...\n", intentName)
	fmt.Fprintf(w, "def render(m: %s) -> Frame: ...\n", inName)

	if e.prog.Machine != nil {
		stName := pyTypeIdent(e.prog.Machine.State)
		fmt.Fprintf(w, "def decode_state(data: bytes | str) -> %s: ...\n", stName)
		fmt.Fprintf(w, "def encode_state(state: %s) -> bytes: ...\n", stName)
		fmt.Fprintf(w, "def initial_state() -> %s: ...\n", stName)
		fmt.Fprintf(w, "def update(state: %s, event: %s) -> %s: ...\n\n", stName, intentName, stName)
		fmt.Fprintf(w, "class MachineStore:\n    def __init__(self, initial: %s | None = ...) -> None: ...\n    @property\n    def state(self) -> %s: ...\n    @property\n    def last_error(self) -> str | None: ...\n    def snapshot(self) -> tuple[%s, str | None]: ...\n    def send(self, event: %s) -> %s: ...\n    def dispatch(self, slot: int, frame: Frame) -> %s: ...\n    def reset(self, initial: %s | None = ...) -> %s: ...\n\n", stName, stName, stName, intentName, stName, stName, stName, stName)
		fmt.Fprintf(w, "class AsyncMachineStore:\n    def __init__(self, initial: %s | None = ...) -> None: ...\n    @property\n    def state(self) -> %s: ...\n    @property\n    def last_error(self) -> str | None: ...\n    async def snapshot(self) -> tuple[%s, str | None]: ...\n    async def send(self, event: %s) -> %s: ...\n    async def dispatch(self, slot: int, frame: Frame) -> %s: ...\n    async def reset(self, initial: %s | None = ...) -> %s: ...\n", stName, stName, stName, intentName, stName, stName, stName, stName)
	}
	w.WriteString("\n__all__: Final[tuple[str, ...]]\n")
}
