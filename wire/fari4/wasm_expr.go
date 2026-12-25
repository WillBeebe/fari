package fari4

import (
	"bytes"
	"fmt"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
)

type wasmValType byte

const (
	wasmTypeVoid wasmValType = 0x40
	wasmTypeI32  wasmValType = 0x7f
	wasmTypeI64  wasmValType = 0x7e
	wasmTypeF64  wasmValType = 0x7c
)

// CompileWIT checks a pure Fari 4 module and emits a standalone WebAssembly
// Interface Types (WIT) contract describing its exported types and functions.
func CompileWIT(src []byte) ([]byte, error) {
	mod, err := checkPureWasmModule(src)
	if err != nil {
		return nil, err
	}
	return emitFari4WIT(mod)
}

func checkPureWasmModule(src []byte) (*spec.ModuleIR, error) {
	if !syntax.IsFari4(src) {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "the wasm target requires a fari 4 module")
	}
	p := normalizeProfile(spec.Profile{}, spec.TargetPlay)
	p.Target = spec.TargetPlay
	mod, err := CheckWithProfile(src, "", p)
	if err != nil {
		return nil, err
	}
	if len(mod.TopLevel) > 0 {
		return nil, spec.NewDiag(spec.ErrTarget, mod.TopLevel[0].IRSpan(), "wasm target requires a pure library module")
	}
	exported := 0
	for _, ref := range mod.Refrains {
		if len(ref.Effects.Items) > 0 || ref.Effects.Tail != "" {
			return nil, spec.NewDiag(spec.ErrTarget, ref.Span, "wasm target does not support effectful refrain %q", ref.Name)
		}
		if ref.IsRecursive {
			return nil, spec.NewDiag(spec.ErrTarget, ref.Span, "wasm target does not support recursive refrain %q", ref.Name)
		}
		if len(ref.Params) != 0 {
			if ref.Export {
				return nil, spec.NewDiag(spec.ErrTarget, ref.Span, "exported %q is generic and cannot be compiled to wasm", ref.Name)
			}
			continue
		}
		if ref.Export {
			exported++
		}
	}
	if err := checkNoCallCycle(mod); err != nil {
		return nil, err
	}
	if exported == 0 {
		return nil, spec.NewDiag(spec.ErrTarget, spec.Span{}, "the wasm target requires an exported refrain or decision")
	}
	return mod, nil
}

func checkNoCallCycle(mod *spec.ModuleIR) error {
	// 0 = unvisited, 1 = visiting, 2 = done
	state := make(map[string]int, len(mod.Refrains))
	spans := make(map[string]spec.Span, len(mod.Refrains))
	for _, r := range mod.Refrains {
		spans[r.Name] = r.Span
	}
	var visit func(name string) error
	visit = func(name string) error {
		state[name] = 1
		for _, callee := range mod.CallGraph[name] {
			if state[callee] == 1 {
				return spec.NewDiag(spec.ErrTarget, spans[name], "wasm target does not support recursive call cycle involving %q", callee)
			}
			if state[callee] == 0 {
				if err := visit(callee); err != nil {
					return err
				}
			}
		}
		state[name] = 2
		return nil
	}
	for _, r := range mod.Refrains {
		if state[r.Name] == 0 {
			if err := visit(r.Name); err != nil {
				return err
			}
		}
	}
	return nil
}

func compileWasmExpr(src []byte) ([]byte, error) {
	mod, err := checkPureWasmModule(src)
	if err != nil {
		return nil, err
	}
	c := &f4WasmCompiler{
		mod:      mod,
		choices:  make(map[string]spec.ChoiceDefIR, len(mod.Choices)),
		records:  make(map[string]spec.RecordDefIR, len(mod.Records)),
		typeDefs: make(map[string]spec.TypeDefIR, len(mod.Types)),
		funcIdx:  make(map[string]int, len(mod.Refrains)),
		refrains: make(map[string]spec.RefrainIR, len(mod.Refrains)),
	}
	for _, ch := range mod.Choices {
		c.choices[ch.ID.Name] = ch
		c.choices[ch.ID.String()] = ch
	}
	for _, rc := range mod.Records {
		c.records[rc.ID.Name] = rc
		c.records[rc.ID.String()] = rc
	}
	for _, td := range mod.Types {
		c.typeDefs[td.ID.Name] = td
		c.typeDefs[td.ID.String()] = td
	}
	return c.compile()
}

type f4WasmCompiler struct {
	mod       *spec.ModuleIR
	choices   map[string]spec.ChoiceDefIR
	records   map[string]spec.RecordDefIR
	typeDefs  map[string]spec.TypeDefIR
	funcIdx   map[string]int
	refrains  map[string]spec.RefrainIR
	ordered   []spec.RefrainIR
	usesMem   bool
	allocFunc int
}

type f4FieldLayout struct {
	name   string
	offset int
	ty     spec.Type
	wt     wasmValType
}

type f4CompositeLayout struct {
	size   int
	fields []f4FieldLayout
}

func (c *f4WasmCompiler) unwrapType(t spec.Type) spec.Type {
	for i := 0; i < 64 && t != nil; i++ {
		switch ty := t.(type) {
		case *spec.TMeta:
			if ty.Solution != nil {
				t = ty.Solution
				continue
			}
			return t
		case *spec.TNominal:
			if td, ok := c.typeDefs[ty.ID.String()]; ok && !td.Opaque && td.Body != nil && len(ty.Args) == 0 {
				t = td.Body
				continue
			}
			if td, ok := c.typeDefs[ty.ID.Name]; ok && !td.Opaque && td.Body != nil && len(ty.Args) == 0 {
				t = td.Body
				continue
			}
			return t
		default:
			return t
		}
	}
	return t
}

func (c *f4WasmCompiler) isFieldlessChoice(ch spec.ChoiceDefIR) bool {
	if ch.IsGADT || len(ch.Params) != 0 || len(ch.Variants) == 0 {
		return false
	}
	for _, v := range ch.Variants {
		if len(v.Fields) != 0 || len(v.Exist) != 0 {
			return false
		}
	}
	return true
}

func (c *f4WasmCompiler) isCompositeType(t spec.Type) bool {
	t = c.unwrapType(t)
	switch ty := t.(type) {
	case *spec.TRecord, *spec.TTuple, *spec.TOption, *spec.TResult:
		return true
	case *spec.TNominal:
		if _, ok := c.lookupRecord(ty.ID); ok {
			return true
		}
		if ch, ok := c.lookupChoice(ty.ID); ok {
			return !c.isFieldlessChoice(ch)
		}
	}
	return false
}

func (c *f4WasmCompiler) valType(t spec.Type, sp spec.Span) (wasmValType, error) {
	t = c.unwrapType(t)
	if t == nil {
		return wasmTypeVoid, spec.NewDiag(spec.ErrTarget, sp, "wasm target requires concrete types")
	}
	switch ty := t.(type) {
	case *spec.TPrim:
		switch ty.Kind {
		case spec.PrimUnit:
			return wasmTypeVoid, nil
		case spec.PrimBool, spec.PrimGlyph:
			return wasmTypeI32, nil
		default:
			return wasmTypeVoid, spec.NewDiag(spec.ErrTarget, sp, "wasm target does not support primitive type %s", ty.String())
		}
	case *spec.TQuantity, *spec.TFin:
		return wasmTypeI64, nil
	case *spec.TNominal:
		if ch, ok := c.lookupChoice(ty.ID); ok && len(ty.Args) == 0 {
			if c.isFieldlessChoice(ch) {
				return wasmTypeI32, nil
			}
			return wasmTypeI32, nil // pointer into linear memory
		}
		if _, ok := c.lookupRecord(ty.ID); ok && len(ty.Args) == 0 {
			return wasmTypeI32, nil // pointer into linear memory
		}
		return wasmTypeVoid, spec.NewDiag(spec.ErrTarget, sp, "wasm target does not support nominal type %s", ty.String())
	case *spec.TRecord:
		if ty.Tail != "" || ty.TailID > 0 {
			return wasmTypeVoid, spec.NewDiag(spec.ErrTarget, sp, "wasm target does not support open record type %s", ty.String())
		}
		return wasmTypeI32, nil
	case *spec.TTuple, *spec.TOption, *spec.TResult:
		return wasmTypeI32, nil
	default:
		return wasmTypeVoid, spec.NewDiag(spec.ErrTarget, sp, "wasm target does not support type %s", t.String())
	}
}

func (c *f4WasmCompiler) lookupChoice(id spec.NominalID) (spec.ChoiceDefIR, bool) {
	if ch, ok := c.choices[id.String()]; ok {
		return ch, true
	}
	ch, ok := c.choices[id.Name]
	return ch, ok
}

func (c *f4WasmCompiler) lookupRecord(id spec.NominalID) (spec.RecordDefIR, bool) {
	if rc, ok := c.records[id.String()]; ok {
		return rc, true
	}
	rc, ok := c.records[id.Name]
	return rc, ok
}

func wasmTypeSizeAlign(wt wasmValType) (int, int) {
	switch wt {
	case wasmTypeI64, wasmTypeF64:
		return 8, 8
	case wasmTypeI32:
		return 4, 4
	default:
		return 0, 1
	}
}

func alignUp(n, align int) int {
	if align <= 1 {
		return n
	}
	return (n + align - 1) &^ (align - 1)
}

func (c *f4WasmCompiler) layoutFields(fields []spec.FieldIR, startOffset int, sp spec.Span) (f4CompositeLayout, error) {
	off := startOffset
	out := make([]f4FieldLayout, 0, len(fields))
	for _, f := range fields {
		wt, err := c.valType(f.Type, sp)
		if err != nil {
			return f4CompositeLayout{}, err
		}
		if wt == wasmTypeVoid {
			out = append(out, f4FieldLayout{name: f.Name, offset: off, ty: f.Type, wt: wt})
			continue
		}
		sz, al := wasmTypeSizeAlign(wt)
		off = alignUp(off, al)
		out = append(out, f4FieldLayout{name: f.Name, offset: off, ty: f.Type, wt: wt})
		off += sz
	}
	return f4CompositeLayout{size: alignUp(off, 8), fields: out}, nil
}

func (c *f4WasmCompiler) layoutType(t spec.Type, variantTag uint32, sp spec.Span) (f4CompositeLayout, error) {
	t = c.unwrapType(t)
	switch ty := t.(type) {
	case *spec.TTuple:
		fields := make([]spec.FieldIR, len(ty.Elems))
		for i, el := range ty.Elems {
			fields[i] = spec.FieldIR{Name: fmt.Sprintf("%d", i), Type: el}
		}
		return c.layoutFields(fields, 0, sp)
	case *spec.TRecord:
		fields := make([]spec.FieldIR, len(ty.Fields))
		for i, f := range ty.Fields {
			fields[i] = spec.FieldIR{Name: f.Name, Type: f.Type}
		}
		return c.layoutFields(fields, 0, sp)
	case *spec.TOption:
		if variantTag == 0 {
			return f4CompositeLayout{size: 8}, nil
		}
		return c.layoutFields([]spec.FieldIR{{Name: "0", Type: ty.Elem}}, 8, sp)
	case *spec.TResult:
		if variantTag == 0 {
			return c.layoutFields([]spec.FieldIR{{Name: "0", Type: ty.Ok}}, 8, sp)
		}
		return c.layoutFields([]spec.FieldIR{{Name: "0", Type: ty.Err}}, 8, sp)
	case *spec.TNominal:
		if rc, ok := c.lookupRecord(ty.ID); ok {
			return c.layoutFields(rc.Fields, 0, sp)
		}
		if ch, ok := c.lookupChoice(ty.ID); ok {
			for _, v := range ch.Variants {
				if v.Tag == variantTag {
					return c.layoutFields(v.Fields, 8, sp)
				}
			}
		}
	}
	return f4CompositeLayout{}, spec.NewDiag(spec.ErrTarget, sp, "unsupported composite layout for %v", t)
}

func (c *f4WasmCompiler) compile() ([]byte, error) {
	for _, ref := range c.mod.Refrains {
		if len(ref.Params) != 0 {
			continue
		}
		c.funcIdx[ref.Name] = len(c.ordered)
		c.ordered = append(c.ordered, ref)
		c.refrains[ref.Name] = ref
	}
	c.allocFunc = len(c.ordered)

	// Compile all functions first so we know whether linear memory / $alloc is required.
	type compiledFn struct {
		ref    spec.RefrainIR
		params []wasmValType
		ret    wasmValType
		body   []byte
	}
	compiled := make([]compiledFn, len(c.ordered))
	for i, ref := range c.ordered {
		params := make([]wasmValType, len(ref.Args))
		for j, arg := range ref.Args {
			wt, err := c.valType(arg.Type, arg.Span)
			if err != nil {
				return nil, err
			}
			if wt == wasmTypeVoid {
				return nil, spec.NewDiag(spec.ErrTarget, arg.Span, "wasm target does not support Unit parameter %q", arg.Name)
			}
			params[j] = wt
		}
		retWT, err := c.valType(ref.Ret, ref.Span)
		if err != nil {
			return nil, err
		}
		fc := &f4FnCompiler{
			c:      c,
			ref:    ref,
			retWT:  retWT,
			params: params,
			vars:   make(map[string]f4Local, len(ref.Args)+8),
		}
		for j, arg := range ref.Args {
			fc.vars[arg.Name] = f4Local{idx: j, wt: params[j], ty: arg.Type}
		}
		fc.nextLocal = len(ref.Args)
		body, err := fc.emitFuncBody()
		if err != nil {
			return nil, err
		}
		compiled[i] = compiledFn{ref: ref, params: params, ret: retWT, body: body}
	}

	numFuncs := len(compiled)
	if c.usesMem {
		numFuncs++
	}

	types := wasmUint(nil, numFuncs)
	functions := wasmUint(nil, numFuncs)
	code := wasmUint(nil, numFuncs)

	for i, cf := range compiled {
		types = append(types, 0x60)
		types = wasmUint(types, len(cf.params))
		for _, pt := range cf.params {
			types = append(types, byte(pt))
		}
		if cf.ret == wasmTypeVoid {
			types = append(types, 0)
		} else {
			types = append(types, 1, byte(cf.ret))
		}
		functions = wasmUint(functions, i)
		code = wasmUint(code, len(cf.body))
		code = append(code, cf.body...)
	}

	if c.usesMem {
		// $alloc(size: i32) -> i32
		types = append(types, 0x60, 1, byte(wasmTypeI32), 1, byte(wasmTypeI32))
		functions = wasmUint(functions, c.allocFunc)
		allocBody := emitBumpAllocBody()
		code = wasmUint(code, len(allocBody))
		code = append(code, allocBody...)
	}

	// Build exports: primary name + fari_<name> alias (unique), plus memory if used.
	type expEntry struct {
		name string
		kind byte
		idx  int
	}
	var exportList []expEntry
	seenExports := make(map[string]bool)
	for i, cf := range compiled {
		if !cf.ref.Export {
			continue
		}
		if !seenExports[cf.ref.Name] {
			seenExports[cf.ref.Name] = true
			exportList = append(exportList, expEntry{name: cf.ref.Name, kind: 0, idx: i})
		}
	}
	for i, cf := range compiled {
		if !cf.ref.Export {
			continue
		}
		alias := "fari_" + cf.ref.Name
		if !seenExports[alias] {
			seenExports[alias] = true
			exportList = append(exportList, expEntry{name: alias, kind: 0, idx: i})
		}
	}
	if c.usesMem && !seenExports["memory"] {
		exportList = append(exportList, expEntry{name: "memory", kind: 2, idx: 0})
	}

	exports := wasmUint(nil, len(exportList))
	for _, ex := range exportList {
		exports = wasmUint(exports, len(ex.name))
		exports = append(exports, ex.name...)
		exports = append(exports, ex.kind)
		exports = wasmUint(exports, ex.idx)
	}

	out := []byte("\x00asm\x01\x00\x00\x00")
	out = wasmBlock(out, 1, types)
	out = wasmBlock(out, 3, functions)
	if c.usesMem {
		// Section 5: Memory (1 page min, no fixed max)
		out = wasmBlock(out, 5, []byte{1, 0, 1})
		// Section 6: Global $heap_ptr: i32 mut = 1024
		glob := []byte{1, byte(wasmTypeI32), 1, 0x41}
		glob = appendSleb128(glob, 1024)
		glob = append(glob, 0x0b)
		out = wasmBlock(out, 6, glob)
	}
	out = wasmBlock(out, 7, exports)
	out = wasmBlock(out, 10, code)
	return out, nil
}

// emitBumpAllocBody emits $alloc(size: i32) -> i32:
// local 0: size, local 1: aligned, local 2: old, local 3: next, local 4: curBytes, local 5: needPages
func emitBumpAllocBody() []byte {
	var b []byte
	// 1 local declaration run: 5 x i32
	b = append(b, 1, 5, byte(wasmTypeI32))
	// aligned = (size + 7) & ~7
	b = append(b, 0x20, 0) // local.get 0
	b = appendI32Const(b, 7)
	b = append(b, 0x6a) // i32.add
	b = appendI32Const(b, -8)
	b = append(b, 0x71) // i32.and
	b = append(b, 0x21, 1) // local.set 1
	// if aligned == 0 { aligned = 8 }
	b = append(b, 0x20, 1, 0x45, 0x04, 0x40) // local.get 1; i32.eqz; if
	b = appendI32Const(b, 8)
	b = append(b, 0x21, 1, 0x0b)
	// old = global.get 0
	b = append(b, 0x23, 0, 0x21, 2)
	// next = old + aligned
	b = append(b, 0x20, 2, 0x20, 1, 0x6a, 0x21, 3)
	// if next <u old (overflow) { unreachable }
	b = append(b, 0x20, 3, 0x20, 2, 0x49, 0x04, 0x40, 0x00, 0x0b)
	// curBytes = memory.size * 65536
	b = append(b, 0x3f, 0x00)
	b = appendI32Const(b, 65536)
	b = append(b, 0x6c, 0x21, 4)
	// if next >u curBytes
	b = append(b, 0x20, 3, 0x20, 4, 0x4b, 0x04, 0x40)
	// needPages = ((next - curBytes) + 65535) /u 65536
	b = append(b, 0x20, 3, 0x20, 4, 0x6b)
	b = appendI32Const(b, 65535)
	b = append(b, 0x6a)
	b = appendI32Const(b, 65536)
	b = append(b, 0x6e, 0x21, 5)
	// if memory.grow(needPages) == -1 { unreachable }
	b = append(b, 0x20, 5, 0x40, 0x00)
	b = appendI32Const(b, -1)
	b = append(b, 0x46, 0x04, 0x40, 0x00, 0x0b)
	b = append(b, 0x0b) // end if next >u curBytes
	// global.set 0 (next)
	b = append(b, 0x20, 3, 0x24, 0)
	// return old
	b = append(b, 0x20, 2, 0x0b)
	return b
}

type f4Local struct {
	idx int
	wt  wasmValType
	ty  spec.Type
}

type f4Label struct {
	name string
}

type f4FnCompiler struct {
	c         *f4WasmCompiler
	ref       spec.RefrainIR
	retWT     wasmValType
	params    []wasmValType
	vars      map[string]f4Local
	extraLocs []wasmValType
	nextLocal int
	labels    []f4Label
	code      []byte
}

func (f *f4FnCompiler) allocLocal(wt wasmValType) int {
	idx := f.nextLocal
	f.nextLocal++
	f.extraLocs = append(f.extraLocs, wt)
	return idx
}

func (f *f4FnCompiler) cloneVars() map[string]f4Local {
	m := make(map[string]f4Local, len(f.vars))
	for k, v := range f.vars {
		m[k] = v
	}
	return m
}

func (f *f4FnCompiler) emitOp(ops ...byte) {
	f.code = append(f.code, ops...)
}

func (f *f4FnCompiler) emitLocalGet(idx int) {
	f.code = wasmUint(append(f.code, 0x20), idx)
}

func (f *f4FnCompiler) emitLocalSet(idx int) {
	f.code = wasmUint(append(f.code, 0x21), idx)
}

func (f *f4FnCompiler) emitLocalTee(idx int) {
	f.code = wasmUint(append(f.code, 0x22), idx)
}

func (f *f4FnCompiler) pushLabel(name string) {
	f.labels = append(f.labels, f4Label{name: name})
}

func (f *f4FnCompiler) popLabel() {
	f.labels = f.labels[:len(f.labels)-1]
}

func (f *f4FnCompiler) emitFuncBody() ([]byte, error) {
	if f.ref.Body == nil {
		if f.retWT != wasmTypeVoid {
			return nil, spec.NewDiag(spec.ErrTarget, f.ref.Span, "empty body in non-Unit refrain %q", f.ref.Name)
		}
	} else {
		if err := f.emitExpr(f.ref.Body, f.retWT); err != nil {
			return nil, err
		}
	}
	f.code = append(f.code, 0x0b)

	// Encode RLE locals + body.
	type rle struct {
		count int
		wt    wasmValType
	}
	var runs []rle
	for _, wt := range f.extraLocs {
		if len(runs) > 0 && runs[len(runs)-1].wt == wt {
			runs[len(runs)-1].count++
		} else {
			runs = append(runs, rle{count: 1, wt: wt})
		}
	}
	hdr := wasmUint(nil, len(runs))
	for _, r := range runs {
		hdr = wasmUint(hdr, r.count)
		hdr = append(hdr, byte(r.wt))
	}
	return append(hdr, f.code...), nil
}

func (f *f4FnCompiler) emitExpr(expr spec.ExprIR, wantWT wasmValType) error {
	if expr == nil {
		return nil
	}
	switch e := expr.(type) {
	case *spec.IRConst:
		switch e.Kind {
		case spec.ConstUnit:
			return nil
		case spec.ConstBool:
			if e.Bool {
				f.code = appendI32Const(f.code, 1)
			} else {
				f.code = appendI32Const(f.code, 0)
			}
		case spec.ConstInt:
			f.code = appendI64Const(f.code, int64(e.Uint))
		case spec.ConstGlyphWord:
			if len(e.Glyphs) == 1 {
				f.code = appendI32Const(f.code, int32(e.Glyphs[0]))
			} else {
				return spec.NewDiag(spec.ErrTarget, e.Span, "wasm target does not support multi-glyph constant")
			}
		default:
			return spec.NewDiag(spec.ErrTarget, e.Span, "wasm target does not support constant kind %d", e.Kind)
		}
		return nil

	case *spec.IRVar:
		loc, ok := f.vars[e.Name]
		if !ok {
			return spec.NewDiag(spec.ErrType, e.Span, "unbound variable %q in wasm", e.Name)
		}
		if loc.wt != wasmTypeVoid {
			f.emitLocalGet(loc.idx)
		}
		return nil

	case *spec.IRMove:
		loc, ok := f.vars[e.Name]
		if !ok {
			return spec.NewDiag(spec.ErrType, e.Span, "unbound variable %q in move", e.Name)
		}
		if loc.wt != wasmTypeVoid {
			f.emitLocalGet(loc.idx)
		}
		return nil

	case *spec.IRCopy:
		loc, ok := f.vars[e.Name]
		if !ok {
			return spec.NewDiag(spec.ErrType, e.Span, "unbound variable %q in copy", e.Name)
		}
		if loc.wt != wasmTypeVoid {
			f.emitLocalGet(loc.idx)
		}
		return nil

	case *spec.IRDrop:
		return nil

	case *spec.IRCoerce:
		return f.emitExpr(e.Value, wantWT)

	case *spec.IRLet:
		valWT, err := f.c.valType(e.Value.IRType(), e.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(e.Value, valWT); err != nil {
			return err
		}
		if e.Name == "" || e.Name == "_" || valWT == wasmTypeVoid {
			if valWT != wasmTypeVoid {
				f.code = append(f.code, 0x1a) // drop
			}
			return f.emitExpr(e.Body, wantWT)
		}
		locIdx := f.allocLocal(valWT)
		f.emitLocalSet(locIdx)
		saved := f.cloneVars()
		ty := e.BindTy
		if ty == nil {
			ty = e.Value.IRType()
		}
		f.vars[e.Name] = f4Local{idx: locIdx, wt: valWT, ty: ty}
		err = f.emitExpr(e.Body, wantWT)
		f.vars = saved
		return err

	case *spec.IRSeq:
		if len(e.Steps) == 0 {
			return nil
		}
		for i, st := range e.Steps {
			isLast := i == len(e.Steps)-1
			stepWT, err := f.c.valType(st.IRType(), st.IRSpan())
			if err != nil {
				return err
			}
			targetWT := stepWT
			if isLast {
				targetWT = wantWT
			}
			if err := f.emitExpr(st, targetWT); err != nil {
				return err
			}
			if !isLast && stepWT != wasmTypeVoid {
				f.code = append(f.code, 0x1a) // drop
			}
		}
		return nil

	case *spec.IRIf:
		if err := f.emitExpr(e.Cond, wasmTypeI32); err != nil {
			return err
		}
		f.code = append(f.code, 0x04, byte(wantWT))
		f.pushLabel("")
		if err := f.emitExpr(e.Then, wantWT); err != nil {
			return err
		}
		f.code = append(f.code, 0x05)
		if err := f.emitExpr(e.Else, wantWT); err != nil {
			return err
		}
		f.popLabel()
		f.code = append(f.code, 0x0b)
		return nil

	case *spec.IRReturn:
		if err := f.emitExpr(e.Value, f.retWT); err != nil {
			return err
		}
		f.code = append(f.code, 0x0f) // return
		return nil

	case *spec.IRApply:
		if e.Callee != nil {
			return spec.NewDiag(spec.ErrTarget, e.Span, "wasm target does not support dynamic closure calls")
		}
		idx, ok := f.c.funcIdx[e.FnName]
		if !ok {
			return spec.NewDiag(spec.ErrTarget, e.Span, "wasm target cannot find refrain %q", e.FnName)
		}
		callee := f.c.refrains[e.FnName]
		for i, arg := range e.Args {
			awt, err := f.c.valType(callee.Args[i].Type, arg.IRSpan())
			if err != nil {
				return err
			}
			if err := f.emitExpr(arg, awt); err != nil {
				return err
			}
		}
		f.code = append(f.code, 0x10) // call
		f.code = wasmUint(f.code, idx)
		return nil

	case *spec.IRCtor:
		ty := f.c.unwrapType(e.Type)
		if ch, ok := ty.(*spec.TNominal); ok {
			if cdef, ok := f.c.lookupChoice(ch.ID); ok && f.c.isFieldlessChoice(cdef) {
				f.code = appendI32Const(f.code, int32(e.Tag))
				return nil
			}
		}
		return f.emitAllocCtor(e.Type, e.Tag, e.Args, e.Span)

	case *spec.IRTuple:
		return f.emitAllocStruct(e.Type, e.Elems, e.Span)

	case *spec.IRRecord:
		ty := f.c.unwrapType(e.Type)
		layout, err := f.c.layoutType(ty, 0, e.Span)
		if err != nil {
			return err
		}
		byName := make(map[string]spec.ExprIR, len(e.Fields))
		for _, fv := range e.Fields {
			byName[fv.Name] = fv.Value
		}
		args := make([]spec.ExprIR, len(layout.fields))
		for i, fl := range layout.fields {
			args[i] = byName[fl.name]
		}
		return f.emitAllocLayout(layout, 0, false, args, e.Span)

	case *spec.IRField:
		if err := f.emitExpr(e.Target, wasmTypeI32); err != nil {
			return err
		}
		layout, err := f.c.layoutType(e.Target.IRType(), 0, e.Span)
		if err != nil {
			return err
		}
		for _, fl := range layout.fields {
			if fl.name == e.Field {
				if fl.wt == wasmTypeVoid {
					f.code = append(f.code, 0x1a) // drop ptr
					return nil
				}
				f.emitLoad(fl.wt, fl.offset)
				return nil
			}
		}
		return spec.NewDiag(spec.ErrTarget, e.Span, "unknown field %q in wasm", e.Field)

	case *spec.IRRepeat:
		cntIdx := f.allocLocal(wasmTypeI64)
		f.code = appendI64Const(f.code, int64(e.Count))
		f.emitLocalSet(cntIdx)
		// block (break target) { loop (continue target) { ... } }
		f.emitOp(0x02, byte(wasmTypeVoid))
		f.pushLabel(e.Label)
		f.emitOp(0x03, byte(wasmTypeVoid))
		f.pushLabel("")
		// if cnt == 0 { br 1 }
		f.emitLocalGet(cntIdx)
		f.emitOp(0x50, 0x0d, 1) // i64.eqz; br_if 1
		bodyWT, err := f.c.valType(e.Body.IRType(), e.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(e.Body, bodyWT); err != nil {
			return err
		}
		if bodyWT != wasmTypeVoid {
			f.emitOp(0x1a)
		}
		// cnt = cnt - 1
		f.emitLocalGet(cntIdx)
		f.code = appendI64Const(f.code, 1)
		f.emitOp(0x7d) // i64.sub
		f.emitLocalSet(cntIdx)
		f.emitOp(0x0c, 0) // br 0
		f.popLabel()
		f.code = append(f.code, 0x0b)
		f.popLabel()
		f.code = append(f.code, 0x0b)
		return nil

	case *spec.IRBreak:
		depth := -1
		for i := len(f.labels) - 1; i >= 0; i-- {
			if f.labels[i].name != "" && (e.Label == "" || f.labels[i].name == e.Label) {
				depth = len(f.labels) - 1 - i
				break
			}
		}
		if depth < 0 {
			return spec.NewDiag(spec.ErrTarget, e.Span, "break label %q not found in wasm", e.Label)
		}
		f.code = append(f.code, 0x0c)
		f.code = wasmUint(f.code, depth)
		return nil

	case *spec.IRPrim:
		return f.emitPrim(e, wantWT)

	case *spec.IRCase:
		return f.emitCase(e, wantWT)

	default:
		return spec.NewDiag(spec.ErrTarget, expr.IRSpan(), "wasm target does not support ExprIR %T", expr)
	}
}

func (f *f4FnCompiler) emitAllocCtor(ty spec.Type, tag uint32, args []spec.ExprIR, sp spec.Span) error {
	layout, err := f.c.layoutType(ty, tag, sp)
	if err != nil {
		return err
	}
	return f.emitAllocLayout(layout, tag, true, args, sp)
}

func (f *f4FnCompiler) emitAllocStruct(ty spec.Type, args []spec.ExprIR, sp spec.Span) error {
	layout, err := f.c.layoutType(ty, 0, sp)
	if err != nil {
		return err
	}
	return f.emitAllocLayout(layout, 0, false, args, sp)
}

func (f *f4FnCompiler) emitAllocLayout(layout f4CompositeLayout, tag uint32, hasTag bool, args []spec.ExprIR, sp spec.Span) error {
	f.c.usesMem = true
	// Evaluate all args first left-to-right into temp locals so nested allocations never clobber stack/ptrs.
	argLocs := make([]int, len(layout.fields))
	for i, fl := range layout.fields {
		if i < len(args) && args[i] != nil {
			if err := f.emitExpr(args[i], fl.wt); err != nil {
				return err
			}
			if fl.wt != wasmTypeVoid {
				loc := f.allocLocal(fl.wt)
				f.emitLocalSet(loc)
				argLocs[i] = loc
			}
		}
	}
	ptrLoc := f.allocLocal(wasmTypeI32)
	sz := layout.size
	if sz < 8 {
		sz = 8
	}
	f.code = appendI32Const(f.code, int32(sz))
	f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc) // call $alloc
	f.emitLocalSet(ptrLoc)

	if hasTag {
		f.emitLocalGet(ptrLoc)
		f.code = appendI32Const(f.code, int32(tag))
		f.emitStore(wasmTypeI32, 0)
	}
	for i, fl := range layout.fields {
		if fl.wt == wasmTypeVoid {
			continue
		}
		f.emitLocalGet(ptrLoc)
		f.emitLocalGet(argLocs[i])
		f.emitStore(fl.wt, fl.offset)
	}
	f.emitLocalGet(ptrLoc)
	return nil
}

func (f *f4FnCompiler) emitLoad(wt wasmValType, offset int) {
	switch wt {
	case wasmTypeI32:
		f.code = append(f.code, 0x28, 2) // i32.load align=4
	case wasmTypeI64:
		f.code = append(f.code, 0x29, 3) // i64.load align=8
	case wasmTypeF64:
		f.code = append(f.code, 0x2b, 3) // f64.load align=8
	}
	f.code = wasmUint(f.code, offset)
}

func (f *f4FnCompiler) emitStore(wt wasmValType, offset int) {
	switch wt {
	case wasmTypeI32:
		f.code = append(f.code, 0x36, 2) // i32.store align=4
	case wasmTypeI64:
		f.code = append(f.code, 0x37, 3) // i64.store align=8
	case wasmTypeF64:
		f.code = append(f.code, 0x39, 3) // f64.store align=8
	}
	f.code = wasmUint(f.code, offset)
}

func (f *f4FnCompiler) emitPrim(e *spec.IRPrim, wantWT wasmValType) error {
	switch e.Op {
	case "and", "&&":
		if len(e.Args) != 2 {
			return spec.NewDiag(spec.ErrType, e.Span, "%s expects 2 args", e.Op)
		}
		if err := f.emitExpr(e.Args[0], wasmTypeI32); err != nil {
			return err
		}
		f.code = append(f.code, 0x04, byte(wasmTypeI32))
		f.pushLabel("")
		if err := f.emitExpr(e.Args[1], wasmTypeI32); err != nil {
			return err
		}
		f.code = append(f.code, 0x05)
		f.code = appendI32Const(f.code, 0)
		f.popLabel()
		f.code = append(f.code, 0x0b)
		return nil

	case "or", "||":
		if len(e.Args) != 2 {
			return spec.NewDiag(spec.ErrType, e.Span, "%s expects 2 args", e.Op)
		}
		if err := f.emitExpr(e.Args[0], wasmTypeI32); err != nil {
			return err
		}
		f.code = append(f.code, 0x04, byte(wasmTypeI32))
		f.pushLabel("")
		f.code = appendI32Const(f.code, 1)
		f.code = append(f.code, 0x05)
		if err := f.emitExpr(e.Args[1], wasmTypeI32); err != nil {
			return err
		}
		f.popLabel()
		f.code = append(f.code, 0x0b)
		return nil

	case "not", "!":
		if len(e.Args) != 1 {
			return spec.NewDiag(spec.ErrType, e.Span, "%s expects 1 arg", e.Op)
		}
		if err := f.emitExpr(e.Args[0], wasmTypeI32); err != nil {
			return err
		}
		f.code = append(f.code, 0x45) // i32.eqz
		return nil

	case "+", "add", "-", "sub", "*", "mul", "/", "div", "%", "mod":
		if len(e.Args) != 2 {
			return spec.NewDiag(spec.ErrType, e.Span, "%s expects 2 args", e.Op)
		}
		if err := f.emitExpr(e.Args[0], wasmTypeI64); err != nil {
			return err
		}
		if err := f.emitExpr(e.Args[1], wasmTypeI64); err != nil {
			return err
		}
		aLoc := f.allocLocal(wasmTypeI64)
		bLoc := f.allocLocal(wasmTypeI64)
		f.emitLocalSet(bLoc)
		f.emitLocalSet(aLoc)

		switch e.Op {
		case "+", "add":
			resLoc := f.allocLocal(wasmTypeI64)
			f.emitLocalGet(aLoc)
			f.emitLocalGet(bLoc)
			f.emitOp(0x7c) // i64.add
			f.emitLocalTee(resLoc)
			f.emitLocalGet(aLoc)
			f.emitOp(0x54, 0x04, 0x40, 0x00, 0x0b) // i64.lt_u; if { unreachable }
			f.emitLocalGet(resLoc)
		case "-", "sub":
			f.emitLocalGet(aLoc)
			f.emitLocalGet(bLoc)
			f.emitOp(0x54, 0x04, 0x40, 0x00, 0x0b) // a <u b => unreachable
			f.emitLocalGet(aLoc)
			f.emitLocalGet(bLoc)
			f.emitOp(0x7d) // i64.sub
		case "*", "mul":
			// if a != 0 && (-1 /u a) <u b => unreachable
			f.emitLocalGet(aLoc)
			f.code = appendI64Const(f.code, 0)
			f.emitOp(0x52, 0x04, 0x40) // i64.ne; if
			f.code = appendI64Const(f.code, -1)
			f.emitLocalGet(aLoc)
			f.emitOp(0x80) // i64.div_u
			f.emitLocalGet(bLoc)
			f.emitOp(0x54, 0x04, 0x40, 0x00, 0x0b) // i64.lt_u; if { unreachable }
			f.emitOp(0x0b)
			f.emitLocalGet(aLoc)
			f.emitLocalGet(bLoc)
			f.emitOp(0x7e) // i64.mul
		case "/", "div":
			f.emitLocalGet(aLoc)
			f.emitLocalGet(bLoc)
			f.emitOp(0x80) // i64.div_u (traps on 0)
		case "%", "mod":
			f.emitLocalGet(aLoc)
			f.emitLocalGet(bLoc)
			f.emitOp(0x82) // i64.rem_u (traps on 0)
		}
		return nil

	case "==", "eq", "!=", "<", "<=", ">", ">=":
		if len(e.Args) != 2 {
			return spec.NewDiag(spec.ErrType, e.Span, "%s expects 2 args", e.Op)
		}
		argTy := f.c.unwrapType(e.Args[0].IRType())
		wt, err := f.c.valType(argTy, e.Span)
		if err != nil {
			return err
		}
		if wt == wasmTypeVoid {
			if e.Op == "==" || e.Op == "eq" || e.Op == "<=" || e.Op == ">=" {
				f.code = appendI32Const(f.code, 1)
			} else {
				f.code = appendI32Const(f.code, 0)
			}
			return nil
		}
		if f.c.isCompositeType(argTy) {
			return spec.NewDiag(spec.ErrTarget, e.Span, "wasm target does not support %q on composite type %s", e.Op, argTy.String())
		}
		if err := f.emitExpr(e.Args[0], wt); err != nil {
			return err
		}
		if err := f.emitExpr(e.Args[1], wt); err != nil {
			return err
		}
		var opMap = map[string][2]byte{
			"==": {0x46, 0x51}, "eq": {0x46, 0x51}, "!=": {0x47, 0x52},
			"<": {0x49, 0x54}, "<=": {0x4d, 0x58}, ">": {0x4b, 0x56}, ">=": {0x4f, 0x5a},
		}
		if wt == wasmTypeI32 {
			f.emitOp(opMap[e.Op][0])
		} else {
			f.emitOp(opMap[e.Op][1])
		}
		return nil

	default:
		return spec.NewDiag(spec.ErrTarget, e.Span, "wasm target does not support primitive %q", e.Op)
	}
}

func (f *f4FnCompiler) emitCase(e *spec.IRCase, wantWT wasmValType) error {
	scrutLocs := make([]f4Local, len(e.Scrutinees))
	for i, sc := range e.Scrutinees {
		ty := sc.IRType()
		wt, err := f.c.valType(ty, sc.IRSpan())
		if err != nil {
			return err
		}
		if err := f.emitExpr(sc, wt); err != nil {
			return err
		}
		idx := -1
		if wt != wasmTypeVoid {
			idx = f.allocLocal(wt)
			f.emitLocalSet(idx)
		}
		scrutLocs[i] = f4Local{idx: idx, wt: wt, ty: ty}
	}
	return f.emitCaseArms(e.Arms, scrutLocs, wantWT, e.Span)
}

func (f *f4FnCompiler) emitCaseArms(arms []spec.IRCaseArm, scrutLocs []f4Local, wantWT wasmValType, sp spec.Span) error {
	if len(arms) == 0 {
		f.code = append(f.code, 0x00) // unreachable
		return nil
	}
	arm := arms[0]
	if len(arm.Patterns) != len(scrutLocs) {
		return spec.NewDiag(spec.ErrType, arm.Span, "pattern arity mismatch")
	}
	binds := make(map[string]f4Local)
	alwaysMatch, err := f.emitPatternMatch(arm.Patterns, scrutLocs, binds)
	if err != nil {
		return err
	}

	emitArmBody := func() error {
		saved := f.cloneVars()
		for k, v := range binds {
			f.vars[k] = v
		}
		if arm.Guard != nil {
			if err := f.emitExpr(arm.Guard, wasmTypeI32); err != nil {
				return err
			}
			f.code = append(f.code, 0x04, byte(wantWT))
			f.pushLabel("")
			if arm.IsRest {
				// Unit
			} else if err := f.emitExpr(arm.Body, wantWT); err != nil {
				return err
			}
			f.code = append(f.code, 0x05)
			f.vars = saved
			if err := f.emitCaseArms(arms[1:], scrutLocs, wantWT, sp); err != nil {
				return err
			}
			f.popLabel()
			f.code = append(f.code, 0x0b)
			return nil
		}
		if !arm.IsRest {
			if err := f.emitExpr(arm.Body, wantWT); err != nil {
				return err
			}
		}
		f.vars = saved
		return nil
	}

	if alwaysMatch {
		return emitArmBody()
	}

	f.code = append(f.code, 0x04, byte(wantWT))
	f.pushLabel("")
	if err := emitArmBody(); err != nil {
		return err
	}
	f.code = append(f.code, 0x05)
	if err := f.emitCaseArms(arms[1:], scrutLocs, wantWT, sp); err != nil {
		return err
	}
	f.popLabel()
	f.code = append(f.code, 0x0b)
	return nil
}

func (f *f4FnCompiler) emitPatternMatch(pats []spec.Pattern, locs []f4Local, binds map[string]f4Local) (bool, error) {
	allTrue := true
	for i, pat := range pats {
		ok, err := f.emitSinglePattern(pat, locs[i], binds)
		if err != nil {
			return false, err
		}
		if !ok {
			if allTrue {
				allTrue = false
			} else {
				f.code = append(f.code, 0x71) // i32.and
			}
		}
	}
	return allTrue, nil
}

func (f *f4FnCompiler) emitSinglePattern(pat spec.Pattern, loc f4Local, binds map[string]f4Local) (bool, error) {
	switch p := pat.(type) {
	case *spec.WildPat:
		return true, nil
	case *spec.VarPat:
		if p.Name != "" && p.Name != "_" {
			binds[p.Name] = loc
		}
		return true, nil
	case *spec.LitPat:
		switch le := p.Expr.(type) {
		case *spec.BoolLitExpr:
			f.emitLocalGet(loc.idx)
			v := int32(0)
			if le.Value {
				v = 1
			}
			f.code = appendI32Const(f.code, v)
			f.emitOp(0x46)
			return false, nil
		case *spec.IntLitExpr:
			n, _, d := bounds.ParseUnitLiteral(le.Raw, le.Suffix, le.Span)
			if d != nil {
				return false, d
			}
			f.emitLocalGet(loc.idx)
			f.code = appendI64Const(f.code, int64(n.Uint64()))
			f.emitOp(0x51)
			return false, nil
		default:
			return false, spec.NewDiag(spec.ErrTarget, p.Span, "wasm target does not support literal pattern %T", p.Expr)
		}
	case *spec.RangePat:
		loExpr, ok1 := p.Low.(*spec.IntLitExpr)
		hiExpr, ok2 := p.High.(*spec.IntLitExpr)
		if !ok1 || !ok2 {
			return false, spec.NewDiag(spec.ErrTarget, p.Span, "wasm range pattern requires integer literals")
		}
		lo, _, d1 := bounds.ParseUnitLiteral(loExpr.Raw, loExpr.Suffix, loExpr.Span)
		if d1 != nil {
			return false, d1
		}
		hi, _, d2 := bounds.ParseUnitLiteral(hiExpr.Raw, hiExpr.Suffix, hiExpr.Span)
		if d2 != nil {
			return false, d2
		}
		f.emitLocalGet(loc.idx)
		f.code = appendI64Const(f.code, int64(lo.Uint64()))
		f.emitOp(0x5a)
		f.emitLocalGet(loc.idx)
		f.code = appendI64Const(f.code, int64(hi.Uint64()))
		f.emitOp(0x58, 0x71)
		return false, nil

	case *spec.TuplePat:
		layout, err := f.c.layoutType(loc.ty, 0, p.Span)
		if err != nil {
			return false, err
		}
		if len(p.Elems) != len(layout.fields) {
			return false, spec.NewDiag(spec.ErrType, p.Span, "tuple pattern arity mismatch")
		}
		subPats := make([]spec.Pattern, len(p.Elems))
		subLocs := make([]f4Local, len(p.Elems))
		for i, fl := range layout.fields {
			subPats[i] = p.Elems[i]
			elIdx := -1
			if fl.wt != wasmTypeVoid {
				elIdx = f.allocLocal(fl.wt)
				f.code = append(f.code, 0x20)
				f.code = wasmUint(f.code, loc.idx)
				f.emitLoad(fl.wt, fl.offset)
				f.code = append(f.code, 0x21)
				f.code = wasmUint(f.code, elIdx)
			}
			subLocs[i] = f4Local{idx: elIdx, wt: fl.wt, ty: fl.ty}
		}
		return f.emitPatternMatch(subPats, subLocs, binds)

	case *spec.CtorPat:
		ty := f.c.unwrapType(loc.ty)
		var tag uint32
		var fieldless bool
		switch t := ty.(type) {
		case *spec.TOption:
			if p.Name == "None" {
				tag = 0
			} else {
				tag = 1
			}
		case *spec.TResult:
			if p.Name == "Ok" {
				tag = 0
			} else {
				tag = 1
			}
		case *spec.TNominal:
			ch, ok := f.c.lookupChoice(t.ID)
			if !ok {
				return false, spec.NewDiag(spec.ErrTarget, p.Span, "unknown choice %s in pattern", t.ID)
			}
			fieldless = f.c.isFieldlessChoice(ch)
			found := false
			for _, v := range ch.Variants {
				if v.Name == p.Name {
					tag = v.Tag
					found = true
					break
				}
			}
			if !found {
				return false, spec.NewDiag(spec.ErrType, p.Span, "unknown variant %q", p.Name)
			}
		default:
			return false, spec.NewDiag(spec.ErrTarget, p.Span, "unsupported constructor pattern on %v", ty)
		}

		if fieldless {
			f.code = append(f.code, 0x20)
			f.code = wasmUint(f.code, loc.idx)
			f.code = appendI32Const(f.code, int32(tag))
			f.code = append(f.code, 0x46)
			return false, nil
		}

		// Memory-backed choice / Option / Result: load tag at offset 0.
		f.code = append(f.code, 0x20)
		f.code = wasmUint(f.code, loc.idx)
		f.emitLoad(wasmTypeI32, 0)
		f.code = appendI32Const(f.code, int32(tag))
		f.code = append(f.code, 0x46) // i32.eq
		if len(p.Args) == 0 {
			return false, nil
		}

		layout, err := f.c.layoutType(ty, tag, p.Span)
		if err != nil {
			return false, err
		}
		if len(p.Args) != len(layout.fields) {
			return false, spec.NewDiag(spec.ErrType, p.Span, "constructor %q field arity mismatch", p.Name)
		}
		// Only load payload fields if tag matches: if (tag == expected) { match args } else { 0 }.
		f.code = append(f.code, 0x04, byte(wasmTypeI32))
		f.pushLabel("")
		subLocs := make([]f4Local, len(p.Args))
		for i, fl := range layout.fields {
			elIdx := -1
			if fl.wt != wasmTypeVoid {
				elIdx = f.allocLocal(fl.wt)
				f.code = append(f.code, 0x20)
				f.code = wasmUint(f.code, loc.idx)
				f.emitLoad(fl.wt, fl.offset)
				f.code = append(f.code, 0x21)
				f.code = wasmUint(f.code, elIdx)
			}
			subLocs[i] = f4Local{idx: elIdx, wt: fl.wt, ty: fl.ty}
		}
		subAlways, err := f.emitPatternMatch(p.Args, subLocs, binds)
		if err != nil {
			return false, err
		}
		if subAlways {
			f.code = appendI32Const(f.code, 1)
		}
		f.code = append(f.code, 0x05)
		f.code = appendI32Const(f.code, 0)
		f.popLabel()
		f.code = append(f.code, 0x0b)
		return false, nil

	default:
		return false, spec.NewDiag(spec.ErrTarget, pat.PatSpan(), "wasm target does not support pattern %T", pat)
	}
}

func appendSleb128(b []byte, v int64) []byte {
	for {
		by := byte(v & 0x7f)
		v >>= 7
		if (v == 0 && (by&0x40) == 0) || (v == -1 && (by&0x40) != 0) {
			return append(b, by)
		}
		b = append(b, by|0x80)
	}
}

func appendI32Const(b []byte, v int32) []byte {
	b = append(b, 0x41)
	return appendSleb128(b, int64(v))
}

func appendI64Const(b []byte, v int64) []byte {
	b = append(b, 0x42)
	return appendSleb128(b, v)
}

// --- WIT emission for Fari 4 ---

func emitFari4WIT(mod *spec.ModuleIR) ([]byte, error) {
	pkgName := toWITIdent(mod.Module, "module")
	ifaceName := pkgName

	var buf bytes.Buffer
	fmt.Fprintf(&buf, "package fari:%s;\n\n", pkgName)
	fmt.Fprintf(&buf, "interface %s {\n", ifaceName)

	typeDefs := make(map[string]spec.TypeDefIR, len(mod.Types))
	for _, td := range mod.Types {
		typeDefs[td.ID.Name] = td
		typeDefs[td.ID.String()] = td
	}

	var witType func(spec.Type, spec.Span) (string, error)
	witType = func(t spec.Type, sp spec.Span) (string, error) {
		for i := 0; i < 64 && t != nil; i++ {
			if m, ok := t.(*spec.TMeta); ok && m.Solution != nil {
				t = m.Solution
				continue
			}
			break
		}
		if t == nil {
			return "", spec.NewDiag(spec.ErrTarget, sp, "wit target requires concrete types")
		}
		switch ty := t.(type) {
		case *spec.TPrim:
			switch ty.Kind {
			case spec.PrimUnit:
				return "tuple<>", nil
			case spec.PrimBool:
				return "bool", nil
			case spec.PrimGlyph:
				return "u16", nil
			default:
				return "", spec.NewDiag(spec.ErrTarget, sp, "wit does not support primitive %s", ty.String())
			}
		case *spec.TQuantity, *spec.TFin:
			return "u64", nil
		case *spec.TBytes:
			if ty.Kind == spec.BytesRaw {
				return "list<u8>", nil
			}
			return "string", nil
		case *spec.TSeq:
			el, err := witType(ty.Elem, sp)
			if err != nil {
				return "", err
			}
			return "list<" + el + ">", nil
		case *spec.TOption:
			el, err := witType(ty.Elem, sp)
			if err != nil {
				return "", err
			}
			return "option<" + el + ">", nil
		case *spec.TResult:
			okUnit := isUnitSpecType(ty.Ok)
			errUnit := isUnitSpecType(ty.Err)
			switch {
			case okUnit && errUnit:
				return "result", nil
			case errUnit:
				okS, err := witType(ty.Ok, sp)
				if err != nil {
					return "", err
				}
				return "result<" + okS + ">", nil
			case okUnit:
				errS, err := witType(ty.Err, sp)
				if err != nil {
					return "", err
				}
				return "result<_, " + errS + ">", nil
			default:
				okS, err := witType(ty.Ok, sp)
				if err != nil {
					return "", err
				}
				errS, err := witType(ty.Err, sp)
				if err != nil {
					return "", err
				}
				return "result<" + okS + ", " + errS + ">", nil
			}
		case *spec.TTuple:
			parts := make([]string, len(ty.Elems))
			for i, el := range ty.Elems {
				s, err := witType(el, sp)
				if err != nil {
					return "", err
				}
				parts[i] = s
			}
			return "tuple<" + strings.Join(parts, ", ") + ">", nil
		case *spec.TNominal:
			if td, ok := typeDefs[ty.ID.String()]; ok && !td.Opaque && td.Body != nil && len(ty.Args) == 0 {
				return witType(td.Body, sp)
			}
			return toWITIdent(ty.ID.Name, "type"), nil
		case *spec.TRecord:
			return toWITIdent("anon_record", "record"), nil
		default:
			return "", spec.NewDiag(spec.ErrTarget, sp, "wit does not support type %s", t.String())
		}
	}

	for _, ch := range mod.Choices {
		if ch.IsGADT || len(ch.Params) != 0 {
			continue
		}
		fieldless := true
		for _, v := range ch.Variants {
			if len(v.Fields) != 0 || len(v.Exist) != 0 {
				fieldless = false
				break
			}
		}
		cname := toWITIdent(ch.ID.Name, "choice")
		if fieldless {
			fmt.Fprintf(&buf, "  enum %s {\n", cname)
			for _, v := range ch.Variants {
				fmt.Fprintf(&buf, "    %s,\n", toWITIdent(v.Name, "case"))
			}
			buf.WriteString("  }\n\n")
		} else {
			fmt.Fprintf(&buf, "  variant %s {\n", cname)
			for _, v := range ch.Variants {
				vname := toWITIdent(v.Name, "case")
				if len(v.Fields) == 0 {
					fmt.Fprintf(&buf, "    %s,\n", vname)
				} else if len(v.Fields) == 1 {
					ft, err := witType(v.Fields[0].Type, v.Span)
					if err != nil {
						return nil, err
					}
					fmt.Fprintf(&buf, "    %s(%s),\n", vname, ft)
				} else {
					parts := make([]string, len(v.Fields))
					for i, fl := range v.Fields {
						ft, err := witType(fl.Type, v.Span)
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
	}

	for _, rc := range mod.Records {
		if len(rc.Params) != 0 {
			continue
		}
		rname := toWITIdent(rc.ID.Name, "record")
		fmt.Fprintf(&buf, "  record %s {\n", rname)
		for _, fl := range rc.Fields {
			ft, err := witType(fl.Type, fl.Span)
			if err != nil {
				return nil, err
			}
			fmt.Fprintf(&buf, "    %s: %s,\n", toWITIdent(fl.Name, "field"), ft)
		}
		buf.WriteString("  }\n\n")
	}

	for _, ref := range mod.Refrains {
		if !ref.Export || len(ref.Params) != 0 {
			continue
		}
		var params []string
		for _, arg := range ref.Args {
			at, err := witType(arg.Type, arg.Span)
			if err != nil {
				return nil, err
			}
			params = append(params, fmt.Sprintf("%s: %s", toWITIdent(arg.Name, "arg"), at))
		}
		fname := toWITIdent(ref.Name, "fn")
		if isUnitSpecType(ref.Ret) {
			fmt.Fprintf(&buf, "  %s: func(%s);\n", fname, strings.Join(params, ", "))
		} else {
			rt, err := witType(ref.Ret, ref.Span)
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

func isUnitSpecType(t spec.Type) bool {
	p, ok := t.(*spec.TPrim)
	return ok && p.Kind == spec.PrimUnit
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
