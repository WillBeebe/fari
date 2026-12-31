package emitwasm

import (
	"math"
	"slices"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (f *w5FnCompiler) emitComposite(e *ir.Expr) error {
	switch e.Kind {
	case ir.ExprChoice:
		ty := f.c.resolveType(f.inferType(e))
		var tag uint32 = 1
		for _, v := range ty.Variants {
			if v.Name == e.Variant {
				tag = v.Tag
				break
			}
		}
		if f.c.isFieldlessChoice(ty) {
			f.code = appendI32Const(f.code, int32(tag))
			return nil
		}
		layout, err := f.c.layoutType(ty, e.Variant, e.Span)
		if err != nil {
			return err
		}
		args := e.Args
		if len(args) == 0 && len(e.Fields) > 0 {
			byName := make(map[string]*ir.Expr, len(e.Fields))
			for _, fi := range e.Fields {
				byName[fi.Name] = fi.Value
			}
			args = make([]*ir.Expr, len(layout.fields))
			for i, fl := range layout.fields {
				args[i] = byName[fl.name]
			}
		}
		return f.emitAllocLayout(layout, tag, true, args)

	case ir.ExprOptionNone:
		layout, err := f.c.layoutType(f.inferType(e), "None", e.Span)
		if err != nil {
			return err
		}
		return f.emitAllocLayout(layout, 0, true, nil)

	case ir.ExprOptionSome:
		layout, err := f.c.layoutType(f.inferType(e), "Some", e.Span)
		if err != nil {
			return err
		}
		return f.emitAllocLayout(layout, 1, true, []*ir.Expr{e.Value})

	case ir.ExprOptionIsSome:
		if err := f.emitExpr(e.Target, wasmTypeI32); err != nil {
			return err
		}
		f.emitLoad(wasmTypeI32, 0)
		f.code = appendI32Const(f.code, 1)
		f.emitOp(0x46)
		return nil

	case ir.ExprOptionUnwrapOr:
		optTy := f.c.resolveType(f.inferType(e.Target))
		elWT, err := f.c.valType(optTy.Elem, e.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(e.Target, wasmTypeI32); err != nil {
			return err
		}
		ptrLoc := f.allocLocal(wasmTypeI32)
		f.emitLocalSet(ptrLoc)
		// The fallback is an argument like any other: it runs even when the
		// option holds a value.
		fb := e.Value
		if fb == nil {
			fb = e.Else
		}
		if err := f.emitExpr(fb, elWT); err != nil {
			return err
		}
		if elWT == wasmTypeVoid {
			return nil
		}
		fbLoc := f.allocLocal(elWT)
		f.emitLocalSet(fbLoc)
		f.emitLocalGet(ptrLoc)
		f.emitLoad(wasmTypeI32, 0)
		f.emitOp(0x04, byte(elWT))
		f.emitLocalGet(ptrLoc)
		f.emitLoad(elWT, 8)
		f.emitOp(0x05)
		f.emitLocalGet(fbLoc)
		f.emitOp(0x0b)
		return nil

	case ir.ExprResultOk:
		layout, err := f.c.layoutType(f.inferType(e), "Ok", e.Span)
		if err != nil {
			return err
		}
		return f.emitAllocLayout(layout, 0, true, []*ir.Expr{e.Value})

	case ir.ExprResultErr:
		layout, err := f.c.layoutType(f.inferType(e), "Err", e.Span)
		if err != nil {
			return err
		}
		return f.emitAllocLayout(layout, 1, true, []*ir.Expr{e.Value})

	case ir.ExprPropagate:
		resTy := f.c.resolveType(f.inferType(e.Value))
		okWT, err := f.c.valType(resTy.Elem, e.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(e.Value, wasmTypeI32); err != nil {
			return err
		}
		ptrLoc := f.allocLocal(wasmTypeI32)
		f.emitLocalTee(ptrLoc)
		f.emitLoad(wasmTypeI32, 0)
		f.emitOp(0x04, byte(wasmTypeVoid))
		f.labels++
		f.emitLocalGet(ptrLoc)
		f.emitOp(0x0f)
		f.labels--
		f.emitOp(0x0b)
		if okWT != wasmTypeVoid {
			f.emitLocalGet(ptrLoc)
			f.emitLoad(okWT, 8)
		}
		return nil

	case ir.ExprTuple:
		layout, err := f.c.layoutType(f.inferType(e), "", e.Span)
		if err != nil {
			return err
		}
		return f.emitAllocLayout(layout, 0, false, e.Args)

	case ir.ExprTupleIndex:
		layout, err := f.c.layoutType(f.inferType(e.Target), "", e.Span)
		if err != nil {
			return err
		}
		if e.Index < 0 || e.Index >= len(layout.fields) {
			return ir.NewDiag(ir.ErrType, e.Span, "tuple index %d out of range", e.Index)
		}
		if err := f.emitExpr(e.Target, wasmTypeI32); err != nil {
			return err
		}
		fl := layout.fields[e.Index]
		if fl.wt == wasmTypeVoid {
			f.emitOp(0x1a)
			return nil
		}
		f.emitLoad(fl.wt, fl.offset)
		return nil

	case ir.ExprRecord:
		layout, err := f.c.layoutType(f.inferType(e), "", e.Span)
		if err != nil {
			return err
		}
		locs, err := f.emitFieldInits(layout, e.Fields)
		if err != nil {
			return err
		}
		f.emitStoreLayout(layout, 0, false, locs)
		return nil

	case ir.ExprRecordUpdate:
		layout, err := f.c.layoutType(f.inferType(e.Target), "", e.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(e.Target, wasmTypeI32); err != nil {
			return err
		}
		srcLoc := f.allocLocal(wasmTypeI32)
		f.emitLocalSet(srcLoc)
		locs, err := f.emitFieldInits(layout, e.Fields)
		if err != nil {
			return err
		}
		for i, fl := range layout.fields {
			if fl.wt == wasmTypeVoid || locs[i] >= 0 {
				continue
			}
			f.emitLocalGet(srcLoc)
			f.emitLoad(fl.wt, fl.offset)
			locs[i] = f.allocLocal(fl.wt)
			f.emitLocalSet(locs[i])
		}
		f.emitStoreLayout(layout, 0, false, locs)
		return nil

	case ir.ExprField:
		layout, err := f.c.layoutType(f.inferType(e.Target), "", e.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(e.Target, wasmTypeI32); err != nil {
			return err
		}
		for _, fl := range layout.fields {
			if fl.name == e.Field {
				if fl.wt == wasmTypeVoid {
					f.emitOp(0x1a)
					return nil
				}
				f.emitLoad(fl.wt, fl.offset)
				return nil
			}
		}
		return ir.NewDiag(ir.ErrType, e.Span, "unknown record field %q", e.Field)

	case ir.ExprSeqLit:
		return f.emitSeqLit(e)
	}
	return ir.NewDiag(ir.ErrTarget, e.Span, "unsupported composite %q", e.Kind)
}

// emitFieldInits evaluates record fields in the order they are written, which
// need not be the order they are declared. It gives the local of each declared
// field, or -1 for one that is Unit or not written.
func (f *w5FnCompiler) emitFieldInits(layout w5Layout, inits []ir.FieldInit) ([]int, error) {
	locs := make([]int, len(layout.fields))
	for i := range locs {
		locs[i] = -1
	}
	for _, init := range inits {
		i := slices.IndexFunc(layout.fields, func(fl w5FieldLayout) bool { return fl.name == init.Name })
		if i < 0 {
			return nil, ir.NewDiag(ir.ErrType, init.Span, "unknown record field %q", init.Name)
		}
		fl := layout.fields[i]
		if err := f.emitExpr(init.Value, fl.wt); err != nil {
			return nil, err
		}
		if fl.wt != wasmTypeVoid {
			locs[i] = f.allocLocal(fl.wt)
			f.emitLocalSet(locs[i])
		}
	}
	return locs, nil
}

func (f *w5FnCompiler) emitAllocLayout(layout w5Layout, tag uint32, hasTag bool, args []*ir.Expr) error {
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
	f.emitStoreLayout(layout, tag, hasTag, argLocs)
	return nil
}

// emitStoreLayout allocates the layout and fills it from one local per field.
func (f *w5FnCompiler) emitStoreLayout(layout w5Layout, tag uint32, hasTag bool, argLocs []int) {
	ptrLoc := f.allocLocal(wasmTypeI32)
	f.code = appendI32Const(f.code, int32(max(layout.size, 8)))
	f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc)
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
}

func (f *w5FnCompiler) emitSeqLit(e *ir.Expr) error {
	seqTy := f.c.resolveType(f.inferType(e))
	elWT, err := f.c.valType(seqTy.Elem, e.Span)
	if err != nil {
		return err
	}
	elLocs := make([]int, len(e.Args))
	for i, arg := range e.Args {
		if err := f.emitExpr(arg, elWT); err != nil {
			return err
		}
		if elWT != wasmTypeVoid {
			loc := f.allocLocal(elWT)
			f.emitLocalSet(loc)
			elLocs[i] = loc
		}
	}
	ptrLoc := f.allocLocal(wasmTypeI32)
	capN := max(len(e.Args), 1)
	f.code = appendI32Const(f.code, int32(8+capN*8))
	f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc)
	f.emitLocalSet(ptrLoc)
	f.emitLocalGet(ptrLoc)
	f.code = appendI32Const(f.code, int32(len(e.Args)))
	f.emitStore(wasmTypeI32, 0)
	f.emitLocalGet(ptrLoc)
	f.code = appendI32Const(f.code, int32(capN))
	f.emitStore(wasmTypeI32, 4)
	for i := range e.Args {
		if elWT == wasmTypeVoid {
			continue
		}
		f.emitLocalGet(ptrLoc)
		f.emitLocalGet(elLocs[i])
		f.emitStore(elWT, 8+i*8)
	}
	f.emitLocalGet(ptrLoc)
	return nil
}

func (f *w5FnCompiler) emitFold(e *ir.Expr, wantWT wasmValType) error {
	seqTy := f.c.resolveType(f.inferType(e.Target))
	if seqTy.Kind != ir.TypeSeq {
		return ir.NewDiag(ir.ErrTarget, e.Span, "wasm fold requires Seq target, got %s", seqTy.Kind).WithTarget(targetName)
	}
	elWT, err := f.c.valType(seqTy.Elem, e.Span)
	if err != nil {
		return err
	}
	accTy := f.inferType(e.Init)
	accWT, err := f.c.valType(accTy, e.Span)
	if err != nil {
		return err
	}
	if err := f.emitExpr(e.Target, wasmTypeI32); err != nil {
		return err
	}
	seqLoc := f.allocLocal(wasmTypeI32)
	f.emitLocalSet(seqLoc)
	if err := f.emitExpr(e.Init, accWT); err != nil {
		return err
	}
	accLoc := -1
	if accWT != wasmTypeVoid {
		accLoc = f.allocLocal(accWT)
		f.emitLocalSet(accLoc)
	}
	lenLoc := f.allocLocal(wasmTypeI32)
	f.emitLocalGet(seqLoc)
	f.emitLoad(wasmTypeI32, 0)
	f.emitLocalSet(lenLoc)
	idxLoc := f.allocLocal(wasmTypeI32)
	f.code = appendI32Const(f.code, 0)
	f.emitLocalSet(idxLoc)

	f.emitOp(0x02, byte(wasmTypeVoid)) // outer break block
	f.labels++
	outerBreak := f.labels
	f.emitOp(0x03, byte(wasmTypeVoid)) // loop
	f.labels++
	f.emitLocalGet(idxLoc)
	f.emitLocalGet(lenLoc)
	f.emitOp(0x4f, 0x0d) // idx >=u len => break
	f.code = wasmUint(f.code, f.labels-outerBreak)
	if e.MaxSteps > 0 {
		f.emitLocalGet(idxLoc)
		f.code = appendI32Const(f.code, int32(min(e.MaxSteps, math.MaxInt32)))
		f.emitOp(0x4f, 0x04, 0x40) // idx >=u MaxSteps => trap budget exceeded
		f.emitTrap(errLoopBound)
		f.emitOp(0x0b)
	}
	if f.c.prog.Profile.MaxLoopSteps > 0 {
		f.emitLocalGet(idxLoc)
		f.code = appendI32Const(f.code, int32(min(f.c.prog.Profile.MaxLoopSteps, math.MaxInt32)))
		f.emitOp(0x4f, 0x04, 0x40)
		f.emitTrap(errLoopBound)
		f.emitOp(0x0b)
	}

	f.emitOp(0x02, byte(wasmTypeVoid)) // step continue block
	f.labels++
	stepCont := f.labels

	f.loops = append(f.loops, w5LoopFrame{
		isFold:     true,
		breakDepth: outerBreak,
		contDepth:  stepCont,
		accLoc:     accLoc,
		accWT:      accWT,
	})
	saved := f.cloneVars()
	if e.ElemVar != "" {
		if elWT != wasmTypeVoid {
			f.emitLocalGet(seqLoc)
			f.emitLocalGet(idxLoc)
			f.code = appendI32Const(f.code, 8)
			f.emitOp(0x6c, 0x6a)
			f.emitLoad(elWT, 8)
		}
		f.vars[e.ElemVar] = f.storeLocal(elWT, seqTy.Elem)
	}
	if e.AccVar != "" {
		f.vars[e.AccVar] = w5Local{idx: accLoc, wt: accWT, ty: accTy}
	}
	if e.IndexVar != "" {
		ivLoc := f.allocLocal(wasmTypeI64)
		f.emitLocalGet(idxLoc)
		f.emitOp(0xad)
		f.emitLocalSet(ivLoc)
		f.vars[e.IndexVar] = w5Local{idx: ivLoc, wt: wasmTypeI64, ty: ir.TUInt64()}
	}
	stepWT, err := f.c.valType(f.inferType(e.Step), e.Span)
	if err != nil {
		return err
	}
	if err := f.emitExpr(e.Step, stepWT); err != nil {
		return err
	}
	if stepWT != wasmTypeVoid {
		if accLoc >= 0 {
			f.emitLocalSet(accLoc)
		} else {
			f.emitOp(0x1a)
		}
	}
	f.vars = saved
	f.loops = f.loops[:len(f.loops)-1]

	f.labels--
	f.emitOp(0x0b)
	f.emitLocalGet(idxLoc)
	f.code = appendI32Const(f.code, 1)
	f.emitOp(0x6a)
	f.emitLocalSet(idxLoc)
	f.emitOp(0x0c, 0)
	f.labels--
	f.emitOp(0x0b)
	f.labels--
	f.emitOp(0x0b)
	if accLoc >= 0 && wantWT != wasmTypeVoid {
		f.emitLocalGet(accLoc)
	}
	return nil
}

func (f *w5FnCompiler) emitFoldCtrl(e *ir.Expr) error {
	for i := len(f.loops) - 1; i >= 0; i-- {
		if f.loops[i].isFold {
			lf := f.loops[i]
			if e.Value != nil {
				if err := f.emitExpr(e.Value, lf.accWT); err != nil {
					return err
				}
				if lf.accWT != wasmTypeVoid {
					f.emitLocalSet(lf.accLoc)
				}
			}
			target := lf.contDepth
			if e.Kind == ir.ExprFoldBreak {
				target = lf.breakDepth
			}
			f.code = wasmUint(append(f.code, 0x0c), f.labels-target)
			return nil
		}
	}
	return ir.NewDiag(ir.ErrTarget, e.Span, "%q outside fold", e.Kind)
}

func (f *w5FnCompiler) emitRepeatExpr(e *ir.Expr, wantWT wasmValType) error {
	saved := f.cloneVars()
	initLocs := make([]w5Local, len(e.Inits))
	for i, in := range e.Inits {
		vt := in.Type
		if vt == nil {
			vt = f.inferType(in.Value)
		}
		wt, err := f.c.valType(vt, in.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(in.Value, wt); err != nil {
			return err
		}
		locIdx := -1
		if wt != wasmTypeVoid {
			locIdx = f.allocLocal(wt)
			f.emitLocalSet(locIdx)
		}
		wl := w5Local{idx: locIdx, wt: wt, ty: vt}
		initLocs[i] = wl
		if in.Name != "" && in.Name != "_" {
			f.vars[in.Name] = wl
		}
	}
	resLoc := -1
	if wantWT != wasmTypeVoid {
		resLoc = f.allocLocal(wantWT)
	}
	iterLoc := f.allocLocal(wasmTypeI64)
	f.code = appendI64Const(f.code, 0)
	f.emitLocalSet(iterLoc)
	maxIters := e.MaxIters

	f.emitOp(0x02, byte(wasmTypeVoid))
	f.labels++
	breakDepth := f.labels
	f.emitOp(0x03, byte(wasmTypeVoid))
	f.labels++
	f.emitLocalGet(iterLoc)
	f.code = appendI64Const(f.code, int64(maxIters))
	f.emitOp(0x5a, 0x0d) // iter >=u maxIters => break
	f.code = wasmUint(f.code, f.labels-breakDepth)
	if f.c.prog.Profile.MaxLoopSteps > 0 && maxIters > f.c.prog.Profile.MaxLoopSteps {
		f.emitLocalGet(iterLoc)
		f.code = appendI64Const(f.code, int64(f.c.prog.Profile.MaxLoopSteps))
		f.emitOp(0x5a, 0x04, 0x40)
		f.emitTrap(errLoopBound)
		f.emitOp(0x0b)
	}
	f.emitOp(0x02, byte(wasmTypeVoid))
	f.labels++
	contDepth := f.labels
	f.loops = append(f.loops, w5LoopFrame{
		label:      e.Label,
		breakDepth: breakDepth,
		contDepth:  contDepth,
		isExpr:     true,
		resLoc:     resLoc,
		resWT:      wantWT,
		initLocs:   initLocs,
	})
	bodyWT, err := f.c.valType(f.inferType(e.Body), e.Span)
	if err != nil {
		return err
	}
	if err := f.emitExpr(e.Body, bodyWT); err != nil {
		return err
	}
	if bodyWT != wasmTypeVoid {
		if resLoc >= 0 && bodyWT == wantWT {
			f.emitLocalSet(resLoc)
		} else {
			f.emitOp(0x1a)
		}
	}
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
	f.vars = saved
	if resLoc >= 0 {
		f.emitLocalGet(resLoc)
	}
	return nil
}

func (f *w5FnCompiler) emitRepeatCtrl(e *ir.Expr) error {
	for i := len(f.loops) - 1; i >= 0; i-- {
		lf := f.loops[i]
		if lf.isFold {
			continue
		}
		if e.Label != "" && lf.label != e.Label {
			continue
		}
		if e.Kind == ir.ExprBreak {
			if lf.isExpr && lf.resLoc >= 0 && e.Value != nil {
				if err := f.emitExpr(e.Value, lf.resWT); err != nil {
					return err
				}
				f.emitLocalSet(lf.resLoc)
			} else if e.Value != nil {
				if err := f.emitArmBody(e.Value, wasmTypeVoid); err != nil {
					return err
				}
			}
			f.code = wasmUint(append(f.code, 0x0c), f.labels-lf.breakDepth)
			return nil
		}
		// ExprContinue: evaluate updated init args into temps first, then assign.
		if len(e.Args) > 0 && len(lf.initLocs) > 0 {
			tmps := make([]int, len(e.Args))
			for j, arg := range e.Args {
				if j >= len(lf.initLocs) {
					continue
				}
				if err := f.emitExpr(arg, lf.initLocs[j].wt); err != nil {
					return err
				}
				if lf.initLocs[j].wt == wasmTypeVoid {
					continue
				}
				t := f.allocLocal(lf.initLocs[j].wt)
				f.emitLocalSet(t)
				tmps[j] = t
			}
			for j := range e.Args {
				if j >= len(lf.initLocs) || lf.initLocs[j].idx < 0 {
					continue
				}
				f.emitLocalGet(tmps[j])
				f.emitLocalSet(lf.initLocs[j].idx)
			}
		}
		f.code = wasmUint(append(f.code, 0x0c), f.labels-lf.contDepth)
		return nil
	}
	return ir.NewDiag(ir.ErrTarget, e.Span, "%q outside repeat loop", e.Kind)
}
