package emitwasm

import (
	"encoding/binary"
	"encoding/json"
	"fmt"
	"math"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

type wasmValType byte

const (
	wasmTypeVoid wasmValType = 0x40
	wasmTypeI32  wasmValType = 0x7f
	wasmTypeI64  wasmValType = 0x7e
	wasmTypeF64  wasmValType = 0x7c
)

// Global indices in every emitted Wasm 1.0 module.
const (
	globHeapPtr   = 0
	globCallDepth = 1
	globLastError = 2
)

// Error codes written to fari_last_error immediately before an unreachable trap.
const (
	errOK          int32 = 0
	errOverflow    int32 = 1
	errDivByZero   int32 = 2
	errShiftRange  int32 = 3
	errFloatPolicy int32 = 4
	errCallDepth   int32 = 5
	errOutOfMemory int32 = 6
	errLoopBound   int32 = 7
	errBounds      int32 = 8
)

const dataBaseOffset = 1024

type wasmMetaPayload struct {
	ABI             string `json:"abi"`
	Module          string `json:"module"`
	SourceDigest    string `json:"source_digest"`
	InterfaceDigest string `json:"interface_digest"`
	PlanDigest      string `json:"plan_digest"`
}

func compileWasm5(prog *ir.Program, vr *ir.VerifyResult) ([]byte, error) {
	maxDepth := prog.Profile.MaxCallDepth
	if maxDepth <= 0 {
		maxDepth = ir.DefaultMaxCallDepth
	}
	maxAlloc := prog.Profile.MaxAllocBytes
	if maxAlloc == 0 {
		maxAlloc = ir.DefaultMaxAllocBytes
	}
	c := &w5Compiler{
		prog:      prog,
		vr:        vr,
		funcIdx:   make(map[string]int, len(prog.Functions)),
		funcs:     make(map[string]*ir.FuncDecl, len(prog.Functions)),
		maxDepth:  maxDepth,
		maxAlloc:  maxAlloc,
		allocFunc: len(prog.Functions),
		resetFunc: len(prog.Functions) + 1,
		eqFunc:    len(prog.Functions) + 2,
	}
	for i := range prog.Functions {
		fn := &prog.Functions[i]
		c.funcIdx[fn.Name] = i
		c.funcs[fn.Name] = fn
	}
	return c.compile()
}

type w5Compiler struct {
	prog      *ir.Program
	vr        *ir.VerifyResult
	funcIdx   map[string]int
	funcs     map[string]*ir.FuncDecl
	maxDepth  int
	maxAlloc  uint64
	allocFunc int
	resetFunc int
	eqFunc    int
	dataBytes []byte
	strCache  map[string]int32
}

type w5FieldLayout struct {
	name   string
	offset int
	ty     *ir.Type
	wt     wasmValType
}

type w5Layout struct {
	size   int
	fields []w5FieldLayout
}

func (c *w5Compiler) resolveType(t *ir.Type) *ir.Type {
	seen := make(map[string]bool)
	cur := t
	for cur != nil && cur.Kind == ir.TypeNamed {
		if seen[cur.Name] {
			return cur
		}
		seen[cur.Name] = true
		td := c.prog.LookupType(cur.Name)
		if td == nil || td.Body == nil {
			return cur
		}
		cur = td.Body
	}
	return cur
}

func (c *w5Compiler) isFieldlessChoice(t *ir.Type) bool {
	t = c.resolveType(t)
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

func (c *w5Compiler) valType(t *ir.Type, sp ir.Span) (wasmValType, error) {
	t = c.resolveType(t)
	if t == nil {
		return wasmTypeVoid, nil
	}
	switch t.Kind {
	case ir.TypeUnit, ir.TypeNever:
		return wasmTypeVoid, nil
	case ir.TypeBool,
		ir.TypeInt8, ir.TypeInt16, ir.TypeInt32,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32:
		return wasmTypeI32, nil
	case ir.TypeInt64, ir.TypeUInt64, ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration:
		return wasmTypeI64, nil
	case ir.TypeFloat64:
		return wasmTypeF64, nil
	case ir.TypeChoice, ir.TypeRecord, ir.TypeTuple, ir.TypeOption, ir.TypeResult,
		ir.TypeSeq, ir.TypeUtf8, ir.TypeBytes:
		return wasmTypeI32, nil
	default:
		return wasmTypeVoid, ir.NewDiag(ir.ErrTarget, sp, "wasm target does not support type %s", t.Kind).WithTarget(targetName)
	}
}

func alignUp(n, align int) int {
	if align <= 1 {
		return n
	}
	return (n + align - 1) &^ (align - 1)
}

func typeSizeAlign(wt wasmValType) (int, int) {
	switch wt {
	case wasmTypeI64, wasmTypeF64:
		return 8, 8
	case wasmTypeI32:
		return 4, 4
	default:
		return 0, 1
	}
}

func (c *w5Compiler) layoutFields(fields []ir.FieldDecl, startOffset int, sp ir.Span) (w5Layout, error) {
	off := startOffset
	out := make([]w5FieldLayout, 0, len(fields))
	for _, fl := range fields {
		wt, err := c.valType(fl.Type, sp)
		if err != nil {
			return w5Layout{}, err
		}
		if wt == wasmTypeVoid {
			out = append(out, w5FieldLayout{name: fl.Name, offset: off, ty: fl.Type, wt: wt})
			continue
		}
		sz, al := typeSizeAlign(wt)
		off = alignUp(off, al)
		out = append(out, w5FieldLayout{name: fl.Name, offset: off, ty: fl.Type, wt: wt})
		off += sz
	}
	return w5Layout{size: alignUp(off, 8), fields: out}, nil
}

func (c *w5Compiler) layoutType(t *ir.Type, variant string, sp ir.Span) (w5Layout, error) {
	t = c.resolveType(t)
	if t == nil {
		return w5Layout{}, ir.NewDiag(ir.ErrTarget, sp, "nil type in composite layout").WithTarget(targetName)
	}
	switch t.Kind {
	case ir.TypeTuple:
		fields := make([]ir.FieldDecl, len(t.Elems))
		for i, el := range t.Elems {
			fields[i] = ir.FieldDecl{Name: fmt.Sprintf("%d", i), Type: el}
		}
		return c.layoutFields(fields, 0, sp)
	case ir.TypeRecord:
		return c.layoutFields(t.Fields, 0, sp)
	case ir.TypeOption:
		if variant == "None" {
			return w5Layout{size: 8}, nil
		}
		return c.layoutFields([]ir.FieldDecl{{Name: "0", Type: t.Elem}}, 8, sp)
	case ir.TypeResult:
		if variant == "Err" {
			return c.layoutFields([]ir.FieldDecl{{Name: "0", Type: t.Err}}, 8, sp)
		}
		return c.layoutFields([]ir.FieldDecl{{Name: "0", Type: t.Elem}}, 8, sp)
	case ir.TypeChoice:
		for _, v := range t.Variants {
			if v.Name == variant {
				return c.layoutFields(v.Fields, 8, sp)
			}
		}
	}
	return w5Layout{}, ir.NewDiag(ir.ErrTarget, sp, "unsupported composite layout for %s", t.Kind).WithTarget(targetName)
}

func (c *w5Compiler) internBytes(raw []byte) int32 {
	if c.strCache == nil {
		c.strCache = make(map[string]int32)
	}
	key := string(raw)
	if ptr, ok := c.strCache[key]; ok {
		return ptr
	}
	off := alignUp(len(c.dataBytes), 8)
	for len(c.dataBytes) < off {
		c.dataBytes = append(c.dataBytes, 0)
	}
	ptr := int32(dataBaseOffset + len(c.dataBytes))
	c.dataBytes = binary.LittleEndian.AppendUint32(c.dataBytes, uint32(len(raw)))
	c.dataBytes = append(c.dataBytes, raw...)
	c.strCache[key] = ptr
	return ptr
}

func (c *w5Compiler) effectiveFloatPolicy(ty *ir.Type) ir.Float64Policy {
	pol := c.prog.Profile.Float64
	if ty != nil && ty.Float != nil {
		if ty.Float.NaN != "" {
			pol.NaN = ty.Float.NaN
		}
		if ty.Float.Inf != "" {
			pol.Inf = ty.Float.Inf
		}
		if ty.Float.Rounding != "" {
			pol.Rounding = ty.Float.Rounding
		}
	}
	if pol.NaN == "" {
		pol.NaN = ir.NaNReject
	}
	if pol.Inf == "" {
		pol.Inf = ir.InfReject
	}
	return pol
}

func (c *w5Compiler) compile() ([]byte, error) {
	type compiledFn struct {
		fn     *ir.FuncDecl
		params []wasmValType
		ret    wasmValType
		body   []byte
	}
	compiled := make([]compiledFn, len(c.prog.Functions))
	var exportIndices []int
	for i := range c.prog.Functions {
		fn := &c.prog.Functions[i]
		params := make([]wasmValType, len(fn.Params))
		for j, p := range fn.Params {
			wt, err := c.valType(p.Type, p.Span)
			if err != nil {
				return nil, err
			}
			if wt == wasmTypeVoid {
				return nil, ir.NewDiag(ir.ErrTarget, p.Span, "wasm target does not support Unit parameter %q", p.Name).WithTarget(targetName)
			}
			params[j] = wt
		}
		retWT, err := c.valType(fn.Return, fn.Span)
		if err != nil {
			return nil, err
		}
		fc := &w5FnCompiler{
			c:      c,
			fn:     fn,
			retWT:  retWT,
			params: params,
			vars:   make(map[string]w5Local, len(fn.Params)+8),
		}
		for j, p := range fn.Params {
			fc.vars[p.Name] = w5Local{idx: j, wt: params[j], ty: p.Type}
		}
		fc.nextLocal = len(fn.Params)
		body, err := fc.emitFuncBody()
		if err != nil {
			return nil, err
		}
		compiled[i] = compiledFn{fn: fn, params: params, ret: retWT, body: body}
		if fn.Export {
			exportIndices = append(exportIndices, i)
		}
	}

	heapBase := alignUp(dataBaseOffset+len(c.dataBytes), 8)
	limit64 := uint64(heapBase) + c.maxAlloc
	if limit64 > math.MaxInt32 {
		limit64 = math.MaxInt32
	}
	heapLimit := uint32(limit64)
	minPages := max((heapBase+65535)/65536, 1)
	maxPages := max(int((uint64(heapLimit)+65535)/65536), minPages)
	if maxPages > 32767 {
		maxPages = 32767
	}

	// Functions: impl[0..N-1], fari_alloc (N), fari_reset (N+1), $bytes_eq (N+2), wrap[0..E-1]
	numFuncs := len(compiled) + 3 + len(exportIndices)
	types := wasmUint(nil, numFuncs)
	functions := wasmUint(nil, numFuncs)
	code := wasmUint(nil, numFuncs)

	appendFuncType := func(params []wasmValType, ret wasmValType) {
		types = append(types, 0x60)
		types = wasmUint(types, len(params))
		for _, pt := range params {
			types = append(types, byte(pt))
		}
		if ret == wasmTypeVoid {
			types = append(types, 0)
		} else {
			types = append(types, 1, byte(ret))
		}
	}
	appendCode := func(idx int, body []byte) {
		functions = wasmUint(functions, idx)
		code = wasmUint(code, len(body))
		code = append(code, body...)
	}

	for i, cf := range compiled {
		appendFuncType(cf.params, cf.ret)
		appendCode(i, cf.body)
	}
	// fari_alloc(size: i32) -> i32
	appendFuncType([]wasmValType{wasmTypeI32}, wasmTypeI32)
	appendCode(c.allocFunc, emitBumpAllocBody(heapLimit))
	// fari_reset() -> ()
	appendFuncType(nil, wasmTypeVoid)
	appendCode(c.resetFunc, emitResetBody(int32(heapBase)))
	// $bytes_eq(a: i32, b: i32) -> i32
	appendFuncType([]wasmValType{wasmTypeI32, wasmTypeI32}, wasmTypeI32)
	appendCode(c.eqFunc, emitBytesEqBody())

	type expEntry struct {
		name string
		kind byte
		idx  int
	}
	exportList := []expEntry{
		{name: "memory", kind: 2, idx: 0},
		{name: "fari_last_error", kind: 3, idx: globLastError},
		{name: "fari_alloc", kind: 0, idx: c.allocFunc},
		{name: "fari_reset", kind: 0, idx: c.resetFunc},
	}
	for k, implIdx := range exportIndices {
		cf := compiled[implIdx]
		wrapIdx := len(compiled) + 3 + k
		appendFuncType(cf.params, cf.ret)
		appendCode(wrapIdx, emitExportWrapperBody(implIdx, len(cf.params)))
		exportList = append(exportList, expEntry{name: cf.fn.Name, kind: 0, idx: wrapIdx})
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
	// Section 5: bounded memory (1, minPages, maxPages)
	mem := wasmUint([]byte{1, 1}, minPages)
	mem = wasmUint(mem, maxPages)
	out = wasmBlock(out, 5, mem)
	// Section 6: globals ($heap_ptr, $call_depth, $last_error)
	glob := []byte{3}
	glob = append(glob, byte(wasmTypeI32), 1, 0x41)
	glob = appendSleb128(glob, int64(heapBase))
	glob = append(glob, 0x0b)
	glob = append(glob, byte(wasmTypeI32), 1, 0x41, 0, 0x0b)
	glob = append(glob, byte(wasmTypeI32), 1, 0x41, 0, 0x0b)
	out = wasmBlock(out, 6, glob)
	out = wasmBlock(out, 7, exports)
	out = wasmBlock(out, 10, code)
	if len(c.dataBytes) > 0 {
		data := []byte{1, 0, 0x41}
		data = appendSleb128(data, dataBaseOffset)
		data = append(data, 0x0b)
		data = wasmUint(data, len(c.dataBytes))
		data = append(data, c.dataBytes...)
		out = wasmBlock(out, 11, data)
	}
	// Custom section 0: "fari.meta" with deterministic digest JSON
	metaJSON, err := json.Marshal(wasmMetaPayload{
		ABI:             "fari.wasm.meta/1",
		Module:          c.prog.Module,
		SourceDigest:    c.vr.SourceDigest,
		InterfaceDigest: c.vr.InterfaceDigest,
		PlanDigest:      c.vr.PlanDigest,
	})
	if err != nil {
		return nil, err
	}
	const secName = "fari.meta"
	custom := wasmUint(nil, len(secName))
	custom = append(custom, secName...)
	custom = append(custom, metaJSON...)
	out = wasmBlock(out, 0, custom)
	return out, nil
}

func appendTrapCode(b []byte, code int32) []byte {
	b = appendI32Const(b, code)
	b = append(b, 0x24, globLastError, 0x00) // global.set $last_error; unreachable
	return b
}

func emitBumpAllocBody(heapLimit uint32) []byte {
	var b []byte
	// local 0: size; 1: aligned, 2: old, 3: next, 4: curBytes, 5: needPages
	b = append(b, 1, 5, byte(wasmTypeI32))
	// if size <s 0 { trap OOM }
	b = append(b, 0x20, 0, 0x41, 0, 0x48, 0x04, 0x40)
	b = appendTrapCode(b, errOutOfMemory)
	b = append(b, 0x0b)
	// if size >u heapLimit { trap OOM }
	b = append(b, 0x20, 0)
	b = appendI32Const(b, int32(heapLimit))
	b = append(b, 0x4b, 0x04, 0x40)
	b = appendTrapCode(b, errOutOfMemory)
	b = append(b, 0x0b)
	// aligned = (size + 7) & ~7
	b = append(b, 0x20, 0)
	b = appendI32Const(b, 7)
	b = append(b, 0x6a)
	b = appendI32Const(b, -8)
	b = append(b, 0x71, 0x21, 1)
	b = append(b, 0x20, 1, 0x45, 0x04, 0x40)
	b = appendI32Const(b, 8)
	b = append(b, 0x21, 1, 0x0b)
	// old = $heap_ptr; next = old + aligned
	b = append(b, 0x23, globHeapPtr, 0x21, 2)
	b = append(b, 0x20, 2, 0x20, 1, 0x6a, 0x21, 3)
	// if next <u old || next >u heapLimit { trap OOM }
	b = append(b, 0x20, 3, 0x20, 2, 0x49, 0x20, 3)
	b = appendI32Const(b, int32(heapLimit))
	b = append(b, 0x4b, 0x72, 0x04, 0x40)
	b = appendTrapCode(b, errOutOfMemory)
	b = append(b, 0x0b)
	// curBytes = memory.size * 65536
	b = append(b, 0x3f, 0x00)
	b = appendI32Const(b, 65536)
	b = append(b, 0x6c, 0x21, 4)
	// if next >u curBytes { grow }
	b = append(b, 0x20, 3, 0x20, 4, 0x4b, 0x04, 0x40)
	b = append(b, 0x20, 3, 0x20, 4, 0x6b)
	b = appendI32Const(b, 65535)
	b = append(b, 0x6a)
	b = appendI32Const(b, 65536)
	b = append(b, 0x6e, 0x21, 5)
	b = append(b, 0x20, 5, 0x40, 0x00)
	b = appendI32Const(b, -1)
	b = append(b, 0x46, 0x04, 0x40)
	b = appendTrapCode(b, errOutOfMemory)
	b = append(b, 0x0b, 0x0b)
	// $heap_ptr = next; return old
	b = append(b, 0x20, 3, 0x24, globHeapPtr)
	b = append(b, 0x20, 2, 0x0b)
	return b
}

func emitResetBody(heapBase int32) []byte {
	b := []byte{0} // 0 locals
	b = appendI32Const(b, heapBase)
	b = append(b, 0x24, globHeapPtr)
	b = appendI32Const(b, 0)
	b = append(b, 0x24, globCallDepth)
	b = appendI32Const(b, errOK)
	b = append(b, 0x24, globLastError, 0x0b)
	return b
}

func emitExportWrapperBody(implIdx, numParams int) []byte {
	b := []byte{0} // 0 locals
	b = appendI32Const(b, errOK)
	b = append(b, 0x24, globLastError)
	b = appendI32Const(b, 1)
	b = append(b, 0x24, globCallDepth)
	for i := 0; i < numParams; i++ {
		b = wasmUint(append(b, 0x20), i)
	}
	b = wasmUint(append(b, 0x10), implIdx)
	b = appendI32Const(b, 0)
	b = append(b, 0x24, globCallDepth, 0x0b)
	return b
}

// emitBytesEqBody emits $bytes_eq(a: i32, b: i32) -> i32 for [len: i32, bytes...].
func emitBytesEqBody() []byte {
	// local 0: a, local 1: b, local 2: len, local 3: i
	b := []byte{1, 2, byte(wasmTypeI32)}
	// if a == b { return 1 }
	b = append(b, 0x20, 0, 0x20, 1, 0x46, 0x04, 0x40, 0x41, 1, 0x0f, 0x0b)
	// len = a.len; if len != b.len { return 0 }
	b = append(b, 0x20, 0, 0x28, 2, 0, 0x22, 2)
	b = append(b, 0x20, 1, 0x28, 2, 0, 0x47, 0x04, 0x40, 0x41, 0, 0x0f, 0x0b)
	// i = 0; block { loop { if i >=u len { br 1 }; if a[4+i] != b[4+i] { return 0 }; i++; br 0 } }
	b = append(b, 0x41, 0, 0x21, 3, 0x02, 0x40, 0x03, 0x40)
	b = append(b, 0x20, 3, 0x20, 2, 0x4f, 0x0d, 1)
	b = append(b, 0x20, 0, 0x20, 3, 0x6a, 0x2d, 0, 4) // i32.load8_u offset=4
	b = append(b, 0x20, 1, 0x20, 3, 0x6a, 0x2d, 0, 4)
	b = append(b, 0x47, 0x04, 0x40, 0x41, 0, 0x0f, 0x0b)
	b = append(b, 0x20, 3, 0x41, 1, 0x6a, 0x21, 3, 0x0c, 0, 0x0b, 0x0b)
	b = append(b, 0x41, 1, 0x0b)
	return b
}

type w5Local struct {
	idx int
	wt  wasmValType
	ty  *ir.Type
}

type w5LoopFrame struct {
	label      string
	breakDepth int
	contDepth  int
	isFold     bool
	isExpr     bool
	accLoc     int
	accWT      wasmValType
	resLoc     int
	resWT      wasmValType
	initLocs   []w5Local
}

type w5FnCompiler struct {
	c         *w5Compiler
	fn        *ir.FuncDecl
	retWT     wasmValType
	params    []wasmValType
	vars      map[string]w5Local
	extraLocs []wasmValType
	nextLocal int
	labels    int
	loops     []w5LoopFrame
	code      []byte
}

func (f *w5FnCompiler) allocLocal(wt wasmValType) int {
	idx := f.nextLocal
	f.nextLocal++
	f.extraLocs = append(f.extraLocs, wt)
	return idx
}

func (f *w5FnCompiler) cloneVars() map[string]w5Local {
	m := make(map[string]w5Local, len(f.vars))
	for k, v := range f.vars {
		m[k] = v
	}
	return m
}

func (f *w5FnCompiler) emitOp(ops ...byte) { f.code = append(f.code, ops...) }
func (f *w5FnCompiler) emitLocalGet(i int) { f.code = wasmUint(append(f.code, 0x20), i) }
func (f *w5FnCompiler) emitLocalSet(i int) { f.code = wasmUint(append(f.code, 0x21), i) }
func (f *w5FnCompiler) emitLocalTee(i int) { f.code = wasmUint(append(f.code, 0x22), i) }
func (f *w5FnCompiler) emitTrap(code int32) {
	f.code = appendTrapCode(f.code, code)
}

func (f *w5FnCompiler) emitLoad(wt wasmValType, offset int) {
	switch wt {
	case wasmTypeI32:
		f.emitOp(0x28, 2)
	case wasmTypeI64:
		f.emitOp(0x29, 3)
	case wasmTypeF64:
		f.emitOp(0x2b, 3)
	}
	f.code = wasmUint(f.code, offset)
}

func (f *w5FnCompiler) emitStore(wt wasmValType, offset int) {
	switch wt {
	case wasmTypeI32:
		f.emitOp(0x36, 2)
	case wasmTypeI64:
		f.emitOp(0x37, 3)
	case wasmTypeF64:
		f.emitOp(0x39, 3)
	}
	f.code = wasmUint(f.code, offset)
}

func (f *w5FnCompiler) emitFuncBody() ([]byte, error) {
	if f.fn.Body != nil {
		if err := f.emitExpr(f.fn.Body, f.retWT); err != nil {
			return nil, err
		}
	}
	f.emitOp(0x0b)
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

func (f *w5FnCompiler) inferType(e *ir.Expr) *ir.Type {
	if e == nil {
		return ir.TUnit()
	}
	if e.Type != nil {
		return e.Type
	}
	switch e.Kind {
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		if loc, ok := f.vars[e.Name]; ok && loc.ty != nil {
			return loc.ty
		}
	case ir.ExprConst:
		switch e.ConstKind {
		case ir.ConstUnit:
			return ir.TUnit()
		case ir.ConstBool:
			return ir.TBool()
		case ir.ConstInt:
			return ir.TInt64()
		case ir.ConstUInt:
			return ir.TUInt64()
		case ir.ConstFloat64:
			return ir.TFloat64(f.c.prog.Profile.Float64)
		case ir.ConstString:
			return ir.TUtf8(0, uint64(len(e.StrVal)))
		case ir.ConstBytes:
			return ir.TBytes(0, uint64(len(e.BytesVal)))
		}
	case ir.ExprCall:
		if callee, ok := f.c.funcs[e.Name]; ok {
			return callee.Return
		}
	case ir.ExprUnary:
		if e.UnaryOp == ir.OpNot || e.UnaryOp == ir.OpFloatIsNaN || e.UnaryOp == ir.OpFloatIsInf {
			return ir.TBool()
		}
		if e.Value != nil {
			return f.inferType(e.Value)
		}
	case ir.ExprBinary:
		switch e.BinOp {
		case ir.OpEq, ir.OpNe, ir.OpLt, ir.OpLe, ir.OpGt, ir.OpGe, ir.OpAnd, ir.OpOr:
			return ir.TBool()
		default:
			if e.Left != nil {
				return f.inferType(e.Left)
			}
		}
	case ir.ExprIf:
		if e.Then != nil {
			return f.inferType(e.Then)
		}
	case ir.ExprLet:
		if e.Body != nil {
			return f.inferType(e.Body)
		}
	case ir.ExprBlock:
		if e.Body != nil {
			return f.inferType(e.Body)
		}
		if e.Value != nil {
			return f.inferType(e.Value)
		}
		return f.fn.Return
	case ir.ExprRepeat:
		if e.Body != nil {
			return f.inferType(e.Body)
		}
	}
	return ir.TUnit()
}

func (f *w5FnCompiler) emitExpr(e *ir.Expr, wantWT wasmValType) error {
	if e == nil {
		return nil
	}
	switch e.Kind {
	case ir.ExprConst:
		return f.emitConst(e)
	case ir.ExprVar, ir.ExprMove, ir.ExprCopy:
		loc, ok := f.vars[e.Name]
		if !ok {
			return ir.NewDiag(ir.ErrType, e.Span, "unbound variable %q", e.Name)
		}
		if loc.wt != wasmTypeVoid {
			f.emitLocalGet(loc.idx)
		}
		return nil
	case ir.ExprDrop:
		return nil
	case ir.ExprCast:
		return f.emitCast(e)
	case ir.ExprUnary:
		return f.emitUnary(e)
	case ir.ExprBinary:
		return f.emitBinary(e)
	case ir.ExprStringOp:
		return f.emitStringOp(e)
	case ir.ExprBytesOp:
		return f.emitBytesOp(e)
	case ir.ExprCollectionOp:
		return f.emitCollOp(e)
	case ir.ExprLet:
		return f.emitLet(e, wantWT)
	case ir.ExprBlock:
		return f.emitBlock(e, wantWT)
	case ir.ExprReturn:
		if e.Value != nil {
			if err := f.emitExpr(e.Value, f.retWT); err != nil {
				return err
			}
		}
		f.emitOp(0x0f)
		return nil
	case ir.ExprIf:
		if err := f.emitExpr(e.Cond, wasmTypeI32); err != nil {
			return err
		}
		f.emitOp(0x04, byte(wantWT))
		f.labels++
		if err := f.emitExpr(e.Then, wantWT); err != nil {
			return err
		}
		f.emitOp(0x05)
		if e.Else != nil {
			if err := f.emitExpr(e.Else, wantWT); err != nil {
				return err
			}
		}
		f.labels--
		f.emitOp(0x0b)
		return nil
	case ir.ExprCall:
		return f.emitCall(e)
	case ir.ExprChoice, ir.ExprOptionNone, ir.ExprOptionSome, ir.ExprOptionIsSome,
		ir.ExprOptionUnwrapOr, ir.ExprResultOk, ir.ExprResultErr, ir.ExprPropagate,
		ir.ExprTuple, ir.ExprTupleIndex, ir.ExprRecord, ir.ExprRecordUpdate, ir.ExprField,
		ir.ExprSeqLit:
		return f.emitComposite(e)
	case ir.ExprFold:
		return f.emitFold(e, wantWT)
	case ir.ExprFoldContinue, ir.ExprFoldBreak:
		return f.emitFoldCtrl(e)
	case ir.ExprRepeat:
		return f.emitRepeatExpr(e, wantWT)
	case ir.ExprBreak, ir.ExprContinue:
		return f.emitRepeatCtrl(e)
	case ir.ExprMatch:
		scrut := e.Target
		if scrut == nil {
			scrut = e.Value
		}
		scrutTy := f.inferType(scrut)
		scrutWT, err := f.c.valType(scrutTy, scrut.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(scrut, scrutWT); err != nil {
			return err
		}
		scrutIdx := -1
		if scrutWT != wasmTypeVoid {
			scrutIdx = f.allocLocal(scrutWT)
			f.emitLocalSet(scrutIdx)
		}
		return f.emitMatchArms(e.Arms, w5Local{idx: scrutIdx, wt: scrutWT, ty: scrutTy}, wantWT, e.Span)
	default:
		return ir.NewDiag(ir.ErrTarget, e.Span, "wasm target does not support expression %q", e.Kind).WithTarget(targetName)
	}
}

// storeLocal moves the value on the stack to a new local. A Unit value is not
// on the stack and has no local, but it still needs an entry in vars.
func (f *w5FnCompiler) storeLocal(wt wasmValType, ty *ir.Type) w5Local {
	if wt == wasmTypeVoid {
		return w5Local{idx: -1, wt: wt, ty: ty}
	}
	idx := f.allocLocal(wt)
	f.emitLocalSet(idx)
	return w5Local{idx: idx, wt: wt, ty: ty}
}

func (f *w5FnCompiler) emitLet(e *ir.Expr, wantWT wasmValType) error {
	valTy := f.inferType(e.Value)
	valWT, err := f.c.valType(valTy, e.Span)
	if err != nil {
		return err
	}
	if err := f.emitExpr(e.Value, valWT); err != nil {
		return err
	}
	if e.Name == "" || e.Name == "_" {
		if valWT != wasmTypeVoid {
			f.emitOp(0x1a)
		}
		if e.Body != nil {
			return f.emitExpr(e.Body, wantWT)
		}
		return nil
	}
	saved := f.cloneVars()
	f.vars[e.Name] = f.storeLocal(valWT, valTy)
	if e.Body != nil {
		err = f.emitExpr(e.Body, wantWT)
		f.vars = saved
		return err
	}
	return nil
}

func (f *w5FnCompiler) emitBlock(e *ir.Expr, wantWT wasmValType) error {
	saved := f.cloneVars()
	for _, st := range e.Stmts {
		if err := f.emitStmt(st); err != nil {
			return err
		}
	}
	var err error
	if e.Body != nil {
		err = f.emitExpr(e.Body, wantWT)
	} else if e.Value != nil {
		err = f.emitExpr(e.Value, wantWT)
	} else if wantWT != wasmTypeVoid {
		f.emitTrap(errBounds)
	}
	f.vars = saved
	return err
}

func (f *w5FnCompiler) emitCall(e *ir.Expr) error {
	idx, ok := f.c.funcIdx[e.Name]
	if !ok {
		return ir.NewDiag(ir.ErrTarget, e.Span, "wasm target cannot find function %q", e.Name).WithTarget(targetName)
	}
	callee := f.c.funcs[e.Name]
	// Evaluate arguments first, storing in temp locals if needed, or push then check depth.
	// Checking $call_depth >= maxDepth before incrementing guarantees depth never exceeds MaxCallDepth.
	f.emitOp(0x23, globCallDepth)
	f.code = appendI32Const(f.code, int32(f.c.maxDepth))
	f.emitOp(0x4e, 0x04, 0x40) // i32.ge_s; if
	f.emitTrap(errCallDepth)
	f.emitOp(0x0b)
	for i, arg := range e.Args {
		awt, err := f.c.valType(callee.Params[i].Type, arg.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(arg, awt); err != nil {
			return err
		}
	}
	f.emitOp(0x23, globCallDepth)
	f.code = appendI32Const(f.code, 1)
	f.emitOp(0x6a, 0x24, globCallDepth)
	f.code = wasmUint(append(f.code, 0x10), idx)
	f.emitOp(0x23, globCallDepth)
	f.code = appendI32Const(f.code, 1)
	f.emitOp(0x6b, 0x24, globCallDepth)
	return nil
}

func (f *w5FnCompiler) emitStmt(st *ir.Stmt) error {
	if st == nil {
		return nil
	}
	switch st.Kind {
	case ir.StmtLet:
		vt := st.Type
		if vt == nil {
			vt = f.inferType(st.Value)
		}
		wt, err := f.c.valType(vt, st.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(st.Value, wt); err != nil {
			return err
		}
		f.vars[st.Name] = f.storeLocal(wt, vt)
		return nil

	case ir.StmtAssign:
		loc, ok := f.vars[st.Name]
		if !ok {
			return ir.NewDiag(ir.ErrType, st.Span, "unbound variable %q in assign", st.Name)
		}
		val := st.Value
		if val == nil {
			val = st.Expr
		}
		if err := f.emitExpr(val, loc.wt); err != nil {
			return err
		}
		if loc.wt != wasmTypeVoid {
			f.emitLocalSet(loc.idx)
		}
		return nil

	case ir.StmtExpr:
		ex := st.Expr
		if ex == nil {
			ex = st.Value
		}
		wt, err := f.c.valType(f.inferType(ex), st.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(ex, wt); err != nil {
			return err
		}
		if wt != wasmTypeVoid {
			f.emitOp(0x1a)
		}
		return nil

	case ir.StmtReturn:
		val := st.Value
		if val == nil {
			val = st.Expr
		}
		if val != nil {
			if err := f.emitExpr(val, f.retWT); err != nil {
				return err
			}
		}
		f.emitOp(0x0f)
		return nil

	case ir.StmtIf:
		if err := f.emitExpr(st.Cond, wasmTypeI32); err != nil {
			return err
		}
		f.emitOp(0x04, byte(wasmTypeVoid))
		f.labels++
		saved := f.cloneVars()
		for _, s := range st.Then {
			if err := f.emitStmt(s); err != nil {
				return err
			}
		}
		f.vars = saved
		if len(st.Else) > 0 {
			f.emitOp(0x05)
			savedElse := f.cloneVars()
			for _, s := range st.Else {
				if err := f.emitStmt(s); err != nil {
					return err
				}
			}
			f.vars = savedElse
		}
		f.labels--
		f.emitOp(0x0b)
		return nil

	case ir.StmtMatch:
		scrut := st.Expr
		if scrut == nil {
			scrut = st.Value
		}
		scrutTy := f.inferType(scrut)
		scrutWT, err := f.c.valType(scrutTy, st.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(scrut, scrutWT); err != nil {
			return err
		}
		scrutIdx := -1
		if scrutWT != wasmTypeVoid {
			scrutIdx = f.allocLocal(scrutWT)
			f.emitLocalSet(scrutIdx)
		}
		return f.emitMatchArms(st.Arms, w5Local{idx: scrutIdx, wt: scrutWT, ty: scrutTy}, wasmTypeVoid, st.Span)

	case ir.StmtRepeat:
		iterLoc := f.allocLocal(wasmTypeI64)
		f.code = appendI64Const(f.code, 0)
		f.emitLocalSet(iterLoc)
		f.emitOp(0x02, byte(wasmTypeVoid))
		f.labels++
		breakDepth := f.labels
		f.emitOp(0x03, byte(wasmTypeVoid))
		f.labels++
		f.emitLocalGet(iterLoc)
		f.code = appendI64Const(f.code, int64(st.MaxIters))
		f.emitOp(0x5a, 0x0d)
		f.code = wasmUint(f.code, f.labels-breakDepth)
		if f.c.prog.Profile.MaxLoopSteps > 0 && st.MaxIters > f.c.prog.Profile.MaxLoopSteps {
			f.emitLocalGet(iterLoc)
			f.code = appendI64Const(f.code, int64(f.c.prog.Profile.MaxLoopSteps))
			f.emitOp(0x5a, 0x04, 0x40)
			f.emitTrap(errLoopBound)
			f.emitOp(0x0b)
		}
		f.emitOp(0x02, byte(wasmTypeVoid))
		f.labels++
		contDepth := f.labels
		f.loops = append(f.loops, w5LoopFrame{label: st.Label, breakDepth: breakDepth, contDepth: contDepth})
		saved := f.cloneVars()
		for _, s := range st.Body {
			if err := f.emitStmt(s); err != nil {
				return err
			}
		}
		f.vars = saved
		f.loops = f.loops[:len(f.loops)-1]
		f.labels--
		f.emitOp(0x0b)
		f.emitLocalGet(iterLoc)
		f.code = appendI64Const(f.code, 1)
		f.emitOp(0x7c)
		f.emitLocalSet(iterLoc)
		f.emitOp(0x0c, 0)
		f.labels--
		f.emitOp(0x0b)
		f.labels--
		f.emitOp(0x0b)
		return nil

	case ir.StmtBreak, ir.StmtContinue:
		for i := len(f.loops) - 1; i >= 0; i-- {
			if !f.loops[i].isFold && (st.Label == "" || f.loops[i].label == st.Label) {
				target := f.loops[i].breakDepth
				if st.Kind == ir.StmtContinue {
					target = f.loops[i].contDepth
				}
				f.code = wasmUint(append(f.code, 0x0c), f.labels-target)
				return nil
			}
		}
		return ir.NewDiag(ir.ErrTarget, st.Span, "loop control %q outside repeat loop", st.Kind)

	default:
		return ir.NewDiag(ir.ErrTarget, st.Span, "wasm target does not support statement %q", st.Kind).WithTarget(targetName)
	}
}
