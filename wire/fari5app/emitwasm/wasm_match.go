package emitwasm

import (
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func (f *w5FnCompiler) emitDataOperands(e *ir.Expr) []*ir.Expr {
	var ops []*ir.Expr
	if e.Target != nil {
		ops = append(ops, e.Target)
	}
	if e.Value != nil {
		ops = append(ops, e.Value)
	}
	ops = append(ops, e.Args...)
	return ops
}

func (f *w5FnCompiler) emitIndexToI32(idxExpr *ir.Expr) (int, error) {
	idxTy := f.c.resolveType(f.inferType(idxExpr))
	idxWT, err := f.c.valType(idxTy, idxExpr.Span)
	if err != nil {
		return 0, err
	}
	if err := f.emitExpr(idxExpr, idxWT); err != nil {
		return 0, err
	}
	idxLoc := f.allocLocal(wasmTypeI32)
	if idxWT == wasmTypeI64 {
		i64Loc := f.allocLocal(wasmTypeI64)
		f.emitLocalSet(i64Loc)
		f.emitLocalGet(i64Loc)
		f.code = appendI64Const(f.code, 0xffffffff)
		f.emitOp(0x56, 0x04, byte(wasmTypeI32)) // gt_u -> -1 (OOB)
		f.labels++
		f.code = appendI32Const(f.code, -1)
		f.emitOp(0x05)
		f.emitLocalGet(i64Loc)
		f.emitOp(0xa7)
		f.labels--
		f.emitOp(0x0b)
	}
	f.emitLocalSet(idxLoc)
	return idxLoc, nil
}

func (f *w5FnCompiler) emitByteAt(bufExpr, idxExpr *ir.Expr) error {
	if err := f.emitExpr(bufExpr, wasmTypeI32); err != nil {
		return err
	}
	bufLoc := f.allocLocal(wasmTypeI32)
	f.emitLocalSet(bufLoc)
	idxLoc, err := f.emitIndexToI32(idxExpr)
	if err != nil {
		return err
	}
	// if idx >=u len { return None } else { return Some(buf[4+idx]) }
	f.emitLocalGet(idxLoc)
	f.emitLocalGet(bufLoc)
	f.emitLoad(wasmTypeI32, 0)
	f.emitOp(0x4f, 0x04, byte(wasmTypeI32))
	f.labels++
	ptrNone := f.allocLocal(wasmTypeI32)
	f.code = appendI32Const(f.code, 8)
	f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc)
	f.emitLocalTee(ptrNone)
	f.code = appendI32Const(f.code, 0)
	f.emitStore(wasmTypeI32, 0)
	f.emitLocalGet(ptrNone)
	f.emitOp(0x05)
	ptrSome := f.allocLocal(wasmTypeI32)
	f.code = appendI32Const(f.code, 16)
	f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc)
	f.emitLocalTee(ptrSome)
	f.code = appendI32Const(f.code, 1)
	f.emitStore(wasmTypeI32, 0)
	f.emitLocalGet(ptrSome)
	f.emitLocalGet(bufLoc)
	f.emitLocalGet(idxLoc)
	f.emitOp(0x6a, 0x2d, 0, 4) // i32.load8_u offset=4
	f.emitStore(wasmTypeI32, 8)
	f.emitLocalGet(ptrSome)
	f.labels--
	f.emitOp(0x0b)
	return nil
}

func (f *w5FnCompiler) emitStringOp(e *ir.Expr) error {
	ops := f.emitDataOperands(e)
	switch e.StringOp {
	case ir.StrByteLen:
		if err := f.emitExpr(ops[0], wasmTypeI32); err != nil {
			return err
		}
		f.emitLoad(wasmTypeI32, 0)
		f.emitOp(0xad)
		return nil
	case ir.StrByteAt:
		return f.emitByteAt(ops[0], ops[1])
	case ir.StrEq:
		if err := f.emitExpr(ops[0], wasmTypeI32); err != nil {
			return err
		}
		if err := f.emitExpr(ops[1], wasmTypeI32); err != nil {
			return err
		}
		f.code = wasmUint(append(f.code, 0x10), f.c.eqFunc)
		return nil
	default:
		return ir.NewDiag(ir.ErrTarget, e.Span, "wasm target does not support string op %q", e.StringOp).WithTarget(targetName)
	}
}

func (f *w5FnCompiler) emitBytesOp(e *ir.Expr) error {
	ops := f.emitDataOperands(e)
	switch e.BytesOp {
	case ir.BytesLen:
		if err := f.emitExpr(ops[0], wasmTypeI32); err != nil {
			return err
		}
		f.emitLoad(wasmTypeI32, 0)
		f.emitOp(0xad)
		return nil
	case ir.BytesAt:
		return f.emitByteAt(ops[0], ops[1])
	case ir.BytesEq:
		if err := f.emitExpr(ops[0], wasmTypeI32); err != nil {
			return err
		}
		if err := f.emitExpr(ops[1], wasmTypeI32); err != nil {
			return err
		}
		f.code = wasmUint(append(f.code, 0x10), f.c.eqFunc)
		return nil
	default:
		return ir.NewDiag(ir.ErrTarget, e.Span, "wasm target does not support bytes op %q", e.BytesOp).WithTarget(targetName)
	}
}

func (f *w5FnCompiler) emitCollOp(e *ir.Expr) error {
	switch e.CollOp {
	case ir.CollSeqLen:
		if err := f.emitExpr(e.Target, wasmTypeI32); err != nil {
			return err
		}
		f.emitLoad(wasmTypeI32, 0)
		f.emitOp(0xad)
		return nil

	case ir.CollSeqGet:
		seqTy := f.c.resolveType(f.inferType(e.Target))
		elWT, err := f.c.valType(seqTy.Elem, e.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(e.Target, wasmTypeI32); err != nil {
			return err
		}
		seqLoc := f.allocLocal(wasmTypeI32)
		f.emitLocalSet(seqLoc)
		idxLoc, err := f.emitIndexToI32(e.Args[0])
		if err != nil {
			return err
		}
		f.emitLocalGet(idxLoc)
		f.emitLocalGet(seqLoc)
		f.emitLoad(wasmTypeI32, 0)
		f.emitOp(0x4f, 0x04, byte(wasmTypeI32))
		f.labels++
		ptrNone := f.allocLocal(wasmTypeI32)
		f.code = appendI32Const(f.code, 8)
		f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc)
		f.emitLocalTee(ptrNone)
		f.code = appendI32Const(f.code, 0)
		f.emitStore(wasmTypeI32, 0)
		f.emitLocalGet(ptrNone)
		f.emitOp(0x05)
		ptrSome := f.allocLocal(wasmTypeI32)
		f.code = appendI32Const(f.code, 16)
		f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc)
		f.emitLocalTee(ptrSome)
		f.code = appendI32Const(f.code, 1)
		f.emitStore(wasmTypeI32, 0)
		if elWT != wasmTypeVoid {
			f.emitLocalGet(ptrSome)
			f.emitLocalGet(seqLoc)
			f.emitLocalGet(idxLoc)
			f.code = appendI32Const(f.code, 8)
			f.emitOp(0x6c, 0x6a)
			f.emitLoad(elWT, 8)
			f.emitStore(elWT, 8)
		}
		f.emitLocalGet(ptrSome)
		f.labels--
		f.emitOp(0x0b)
		return nil

	case ir.CollSeqAppend:
		seqTy := f.c.resolveType(f.inferType(e.Target))
		outTy := f.c.resolveType(f.inferType(e))
		isResult := outTy != nil && outTy.Kind == ir.TypeResult
		elWT, err := f.c.valType(seqTy.Elem, e.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(e.Target, wasmTypeI32); err != nil {
			return err
		}
		oldLoc := f.allocLocal(wasmTypeI32)
		f.emitLocalSet(oldLoc)
		var elemLoc int
		if err := f.emitExpr(e.Args[0], elWT); err != nil {
			return err
		}
		if elWT != wasmTypeVoid {
			elemLoc = f.allocLocal(elWT)
			f.emitLocalSet(elemLoc)
		}
		lenLoc := f.allocLocal(wasmTypeI32)
		f.emitLocalGet(oldLoc)
		f.emitLoad(wasmTypeI32, 0)
		f.emitLocalSet(lenLoc)
		newLenLoc := f.allocLocal(wasmTypeI32)
		f.emitLocalGet(lenLoc)
		f.code = appendI32Const(f.code, 1)
		f.emitOp(0x6a)
		f.emitLocalSet(newLenLoc)

		maxCap := uint64(0)
		if isResult && outTy.Elem != nil {
			if okSeq := f.c.resolveType(outTy.Elem); okSeq != nil && okSeq.Max > 0 {
				maxCap = okSeq.Max
			}
		} else if outTy != nil && outTy.Kind == ir.TypeSeq && outTy.Max > 0 {
			maxCap = outTy.Max
		}
		if e.Capacity > 0 && (maxCap == 0 || e.Capacity < maxCap) {
			maxCap = e.Capacity
		}
		if maxCap == 0 && seqTy.Max > 0 {
			maxCap = seqTy.Max + 1
		}

		emitCopyNew := func() int {
			newLoc := f.allocLocal(wasmTypeI32)
			f.emitLocalGet(newLenLoc)
			f.code = appendI32Const(f.code, 8)
			f.emitOp(0x6c)
			f.code = appendI32Const(f.code, 8)
			f.emitOp(0x6a)
			f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc)
			f.emitLocalTee(newLoc)
			f.emitLocalGet(newLenLoc)
			f.emitStore(wasmTypeI32, 0)
			f.emitLocalGet(newLoc)
			f.emitLocalGet(newLenLoc)
			f.emitStore(wasmTypeI32, 4)
			iLoc := f.allocLocal(wasmTypeI32)
			f.code = appendI32Const(f.code, 0)
			f.emitLocalSet(iLoc)
			f.emitOp(0x02, 0x40, 0x03, 0x40)
			f.emitLocalGet(iLoc)
			f.emitLocalGet(lenLoc)
			f.emitOp(0x4f, 0x0d, 1)
			f.emitLocalGet(newLoc)
			f.emitLocalGet(iLoc)
			f.code = appendI32Const(f.code, 8)
			f.emitOp(0x6c, 0x6a)
			f.emitLocalGet(oldLoc)
			f.emitLocalGet(iLoc)
			f.code = appendI32Const(f.code, 8)
			f.emitOp(0x6c, 0x6a)
			f.emitLoad(wasmTypeI64, 8)
			f.emitStore(wasmTypeI64, 8)
			f.emitLocalGet(iLoc)
			f.code = appendI32Const(f.code, 1)
			f.emitOp(0x6a)
			f.emitLocalSet(iLoc)
			f.emitOp(0x0c, 0, 0x0b, 0x0b)
			if elWT != wasmTypeVoid {
				f.emitLocalGet(newLoc)
				f.emitLocalGet(lenLoc)
				f.code = appendI32Const(f.code, 8)
				f.emitOp(0x6c, 0x6a)
				f.emitLocalGet(elemLoc)
				f.emitStore(elWT, 8)
			}
			return newLoc
		}

		if maxCap > 0 {
			f.emitLocalGet(newLenLoc)
			f.code = appendI32Const(f.code, int32(min(maxCap, 0x0fffffff)))
			f.emitOp(0x4b) // gt_u
			if isResult {
				f.emitOp(0x04, byte(wasmTypeI32))
				errPtr := f.allocLocal(wasmTypeI32)
				f.code = appendI32Const(f.code, 16)
				f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc)
				f.emitLocalTee(errPtr)
				f.code = appendI32Const(f.code, 1)
				f.emitStore(wasmTypeI32, 0)
				if outTy.Err != nil && f.c.resolveType(outTy.Err).Kind == ir.TypeUtf8 {
					f.emitLocalGet(errPtr)
					f.code = appendI32Const(f.code, f.c.internBytes([]byte("seq_append capacity exceeded")))
					f.emitStore(wasmTypeI32, 8)
				}
				f.emitLocalGet(errPtr)
				f.emitOp(0x05)
				newLoc := emitCopyNew()
				okPtr := f.allocLocal(wasmTypeI32)
				f.code = appendI32Const(f.code, 16)
				f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc)
				f.emitLocalTee(okPtr)
				f.code = appendI32Const(f.code, 0)
				f.emitStore(wasmTypeI32, 0)
				f.emitLocalGet(okPtr)
				f.emitLocalGet(newLoc)
				f.emitStore(wasmTypeI32, 8)
				f.emitLocalGet(okPtr)
				f.emitOp(0x0b)
				return nil
			}
			f.emitOp(0x04, 0x40)
			f.emitTrap(errBounds)
			f.emitOp(0x0b)
		}
		newLoc := emitCopyNew()
		if isResult {
			okPtr := f.allocLocal(wasmTypeI32)
			f.code = appendI32Const(f.code, 16)
			f.code = wasmUint(append(f.code, 0x10), f.c.allocFunc)
			f.emitLocalTee(okPtr)
			f.code = appendI32Const(f.code, 0)
			f.emitStore(wasmTypeI32, 0)
			f.emitLocalGet(okPtr)
			f.emitLocalGet(newLoc)
			f.emitStore(wasmTypeI32, 8)
			f.emitLocalGet(okPtr)
		} else {
			f.emitLocalGet(newLoc)
		}
		return nil

	default:
		return ir.NewDiag(ir.ErrTarget, e.Span, "wasm target does not support collection op %q", e.CollOp).WithTarget(targetName)
	}
}

func (f *w5FnCompiler) emitMatchArms(arms []ir.MatchArm, scrut w5Local, wantWT wasmValType, sp ir.Span) error {
	if len(arms) == 0 {
		f.emitTrap(errBounds)
		return nil
	}
	arm := arms[0]
	binds := make(map[string]w5Local)
	always, err := f.emitPat(arm.Pattern, scrut, binds)
	if err != nil {
		return err
	}
	emitBody := func() error {
		saved := f.cloneVars()
		for k, v := range binds {
			f.vars[k] = v
		}
		if arm.Guard != nil {
			if err := f.emitExpr(arm.Guard, wasmTypeI32); err != nil {
				return err
			}
			f.emitOp(0x04, byte(wantWT))
			f.labels++
			if err := f.emitArmBody(arm.Body, wantWT); err != nil {
				return err
			}
			f.emitOp(0x05)
			f.vars = saved
			if err := f.emitMatchArms(arms[1:], scrut, wantWT, sp); err != nil {
				return err
			}
			f.labels--
			f.emitOp(0x0b)
			return nil
		}
		if err := f.emitArmBody(arm.Body, wantWT); err != nil {
			return err
		}
		f.vars = saved
		return nil
	}
	if always {
		return emitBody()
	}
	f.emitOp(0x04, byte(wantWT))
	f.labels++
	if err := emitBody(); err != nil {
		return err
	}
	f.emitOp(0x05)
	if err := f.emitMatchArms(arms[1:], scrut, wantWT, sp); err != nil {
		return err
	}
	f.labels--
	f.emitOp(0x0b)
	return nil
}

func (f *w5FnCompiler) emitArmBody(body *ir.Expr, wantWT wasmValType) error {
	if wantWT == wasmTypeVoid && body != nil {
		bwt, err := f.c.valType(f.inferType(body), body.Span)
		if err != nil {
			return err
		}
		if err := f.emitExpr(body, bwt); err != nil {
			return err
		}
		if bwt != wasmTypeVoid {
			f.emitOp(0x1a)
		}
		return nil
	}
	return f.emitExpr(body, wantWT)
}

func (f *w5FnCompiler) emitPat(pat *ir.Pattern, loc w5Local, binds map[string]w5Local) (bool, error) {
	if pat == nil {
		return true, nil
	}
	switch pat.Kind {
	case ir.PatWildcard:
		return true, nil
	case ir.PatVar:
		if pat.Name != "" && pat.Name != "_" {
			binds[pat.Name] = loc
		}
		return true, nil
	case ir.PatConst:
		if loc.wt == wasmTypeVoid { // Unit has one value
			return true, nil
		}
		ty := f.c.resolveType(loc.ty)
		if ty != nil && (ty.Kind == ir.TypeUtf8 || ty.Kind == ir.TypeBytes) {
			if err := f.emitConst(pat.Const); err != nil {
				return false, err
			}
			f.emitLocalGet(loc.idx)
			f.code = wasmUint(append(f.code, 0x10), f.c.eqFunc)
			return false, nil
		}
		if err := f.emitConst(pat.Const); err != nil {
			return false, err
		}
		f.emitLocalGet(loc.idx)
		if loc.wt == wasmTypeI32 {
			f.emitOp(0x46)
		} else if loc.wt == wasmTypeI64 {
			f.emitOp(0x51)
		} else {
			f.emitOp(0x61)
		}
		return false, nil
	case ir.PatRange:
		unsigned := ir.IsUInt(f.c.resolveType(loc.ty))
		f.emitLocalGet(loc.idx)
		if err := f.emitConst(pat.Low); err != nil {
			return false, err
		}
		f.emitOp(pickCmpOp(loc.wt, unsigned, 0x4e, 0x4f, 0x59, 0x5a))
		f.emitLocalGet(loc.idx)
		if err := f.emitConst(pat.High); err != nil {
			return false, err
		}
		f.emitOp(pickCmpOp(loc.wt, unsigned, 0x4c, 0x4d, 0x57, 0x58))
		f.emitOp(0x71)
		return false, nil
	case ir.PatTuple:
		layout, err := f.c.layoutType(loc.ty, "", pat.Span)
		if err != nil {
			return false, err
		}
		all := true
		for i, fl := range layout.fields {
			if i >= len(pat.Sub) {
				break
			}
			elIdx := -1
			if fl.wt != wasmTypeVoid {
				elIdx = f.allocLocal(fl.wt)
				f.emitLocalGet(loc.idx)
				f.emitLoad(fl.wt, fl.offset)
				f.emitLocalSet(elIdx)
			}
			subAll, err := f.emitPat(pat.Sub[i], w5Local{idx: elIdx, wt: fl.wt, ty: fl.ty}, binds)
			if err != nil {
				return false, err
			}
			if !subAll {
				if all {
					all = false
				} else {
					f.emitOp(0x71)
				}
			}
		}
		return all, nil
	case ir.PatRecord:
		layout, err := f.c.layoutType(loc.ty, "", pat.Span)
		if err != nil {
			return false, err
		}
		byName := make(map[string]w5FieldLayout, len(layout.fields))
		for _, fl := range layout.fields {
			byName[fl.name] = fl
		}
		all := true
		for _, fp := range pat.Fields {
			fl, ok := byName[fp.Name]
			if !ok {
				return false, ir.NewDiag(ir.ErrType, fp.Span, "unknown field %q in record pattern", fp.Name)
			}
			elIdx := -1
			if fl.wt != wasmTypeVoid {
				elIdx = f.allocLocal(fl.wt)
				f.emitLocalGet(loc.idx)
				f.emitLoad(fl.wt, fl.offset)
				f.emitLocalSet(elIdx)
			}
			subAll, err := f.emitPat(fp.Pattern, w5Local{idx: elIdx, wt: fl.wt, ty: fl.ty}, binds)
			if err != nil {
				return false, err
			}
			if !subAll {
				if all {
					all = false
				} else {
					f.emitOp(0x71)
				}
			}
		}
		return all, nil
	case ir.PatNone, ir.PatSome, ir.PatOk, ir.PatErr, ir.PatChoice:
		return f.emitCtorPat(pat, loc, binds)
	default:
		return false, ir.NewDiag(ir.ErrTarget, pat.Span, "wasm target does not support pattern %q", pat.Kind).WithTarget(targetName)
	}
}

func (f *w5FnCompiler) emitCtorPat(pat *ir.Pattern, loc w5Local, binds map[string]w5Local) (bool, error) {
	ty := f.c.resolveType(loc.ty)
	var tag uint32
	var variant string
	fieldless := false
	switch pat.Kind {
	case ir.PatNone:
		tag, variant = 0, "None"
	case ir.PatSome:
		tag, variant = 1, "Some"
	case ir.PatOk:
		tag, variant = 0, "Ok"
	case ir.PatErr:
		tag, variant = 1, "Err"
	case ir.PatChoice:
		variant = pat.Name
		fieldless = f.c.isFieldlessChoice(ty)
		for _, v := range ty.Variants {
			if v.Name == variant {
				tag = v.Tag
				break
			}
		}
	}
	if fieldless {
		f.emitLocalGet(loc.idx)
		f.code = appendI32Const(f.code, int32(tag))
		f.emitOp(0x46)
		return false, nil
	}
	f.emitLocalGet(loc.idx)
	f.emitLoad(wasmTypeI32, 0)
	f.code = appendI32Const(f.code, int32(tag))
	f.emitOp(0x46)
	if len(pat.Sub) == 0 && len(pat.Fields) == 0 {
		return false, nil
	}
	layout, err := f.c.layoutType(ty, variant, pat.Span)
	if err != nil {
		return false, err
	}
	f.emitOp(0x04, byte(wasmTypeI32))
	f.labels++
	all := true
	for i, fl := range layout.fields {
		var subPat *ir.Pattern
		if i < len(pat.Sub) {
			subPat = pat.Sub[i]
		} else {
			for _, fp := range pat.Fields {
				if fp.Name == fl.name {
					subPat = fp.Pattern
					break
				}
			}
		}
		if subPat == nil {
			continue
		}
		elIdx := -1
		if fl.wt != wasmTypeVoid {
			elIdx = f.allocLocal(fl.wt)
			f.emitLocalGet(loc.idx)
			f.emitLoad(fl.wt, fl.offset)
			f.emitLocalSet(elIdx)
		}
		subAll, err := f.emitPat(subPat, w5Local{idx: elIdx, wt: fl.wt, ty: fl.ty}, binds)
		if err != nil {
			return false, err
		}
		if !subAll {
			if all {
				all = false
			} else {
				f.emitOp(0x71)
			}
		}
	}
	if all {
		f.code = appendI32Const(f.code, 1)
	}
	f.emitOp(0x05)
	f.code = appendI32Const(f.code, 0)
	f.labels--
	f.emitOp(0x0b)
	return false, nil
}
