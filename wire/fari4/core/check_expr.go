package core

import (
	"fmt"
	"math"
	"math/big"
	"sort"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// synthExpr synthesizes a type and elaborates e into explicit ANF spec.ExprIR.
func (c *checker) synthExpr(e spec.Expr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	return c.elaborateExpr(e, ctx, nil)
}

// wrapCoerce wraps ir in an explicit IRCoerce (or an equivalent `+ 0` IRPrim for
// Fin<N> -> Quantity<One,L,H> so Recheck verifies the interval proof cleanly).
func (c *checker) wrapCoerce(ir spec.ExprIR, actual, expected spec.Type, pids []string, ctx *checkCtx, span spec.Span) spec.ExprIR {
	if ir == nil || actual == nil || expected == nil {
		return ir
	}
	var k *staticEnv
	var facts []spec.Constraint
	if ctx != nil {
		k = ctx.k
		facts = ctx.facts
	}
	actRes := c.resolveType(actual, k)
	expRes := c.resolveType(expected, k)
	actIn, _ := spec.UnwrapLabel(actRes)
	expIn, expLbl := spec.UnwrapLabel(expRes)
	if fs, okF := actIn.(*spec.TFin); okF {
		if qt, okQ := expIn.(*spec.TQuantity); okQ {
			zeroTy := &spec.TQuantity{Dim: spec.DimOne(), Low: spec.NatConst(0), High: spec.NatConst(0)}
			zeroIR := &spec.IRConst{Kind: spec.ConstInt, Uint: 0, Dim: spec.DimOne(), Type: zeroTy, Span: span}
			allPids := append([]string(nil), pids...)
			goal := spec.CLeq(fs.N.Sub(spec.NatConst(1)), spec.NatConst(math.MaxUint64))
			if pid, okP, _ := c.proveConstraint(facts, goal, span); okP && pid != "" {
				allPids = append(allPids, pid)
			}
			return &spec.IRPrim{
				Op:       "+",
				Args:     []spec.ExprIR{ir, zeroIR},
				ProofIDs: allPids,
				Type:     spec.WrapLabel(qt, expLbl),
				Span:     span,
			}
		}
	}
	return &spec.IRCoerce{
		Value: ir,
		From:  actRes,
		To:    expRes,
		Span:  span,
	}
}

// checkExpr checks e against expected type, inserting explicit IRCoerce when
// safe subtyping applies, and returns explicit ANF spec.ExprIR.
func (c *checker) checkExpr(e spec.Expr, expected spec.Type, ctx *checkCtx) spec.ExprIR {
	if expected == nil {
		ir, _ := c.synthExpr(e, ctx)
		return ir
	}
	expected = c.resolveType(expected, ctx.k)
	ir, actual := c.elaborateExpr(e, ctx, expected)
	actual = c.resolveType(actual, ctx.k)
	if ir == nil || actual == nil {
		return ir
	}
	coerced, pids, diag := c.isSubtype(actual, expected, ctx.k, ctx.facts, e.ExprSpan())
	if diag != nil {
		c.addDiag(diag)
		return ir
	}
	if coerced {
		return c.wrapCoerce(ir, actual, expected, pids, ctx, e.ExprSpan())
	}
	return ir
}

func (c *checker) elaborateExpr(e spec.Expr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	if e == nil {
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRConst{Kind: spec.ConstUnit, Type: u}, u
	}
	switch x := e.(type) {
	case *spec.UnitLitExpr:
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: x.Span}, u

	case *spec.BoolLitExpr:
		b := &spec.TPrim{Kind: spec.PrimBool}
		return &spec.IRConst{Kind: spec.ConstBool, Bool: x.Value, Type: b, Span: x.Span}, b

	case *spec.IntLitExpr:
		return c.elabIntLit(x, ctx, expected)

	case *spec.StringLitExpr:
		n := uint64(len(x.Value))
		isAscii := true
		for i := 0; i < len(x.Value); i++ {
			if x.Value[i] < 32 || x.Value[i] > 126 {
				isAscii = false
				break
			}
		}
		bk := spec.BytesUtf8
		if isAscii {
			bk = spec.BytesAscii
		}
		// If expected explicitly requests Utf8 or Bytes, adopt compatible family when valid.
		if expected != nil {
			if eb, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TBytes); ok {
				if eb.Kind == spec.BytesUtf8 || eb.Kind == spec.BytesRaw {
					bk = eb.Kind
				}
			}
		}
		ty := &spec.TBytes{Kind: bk, Low: spec.NatConst(n), High: spec.NatConst(n)}
		return &spec.IRConst{Kind: spec.ConstString, Str: x.Value, Type: ty, Span: x.Span}, ty

	case *spec.GlyphWordExpr:
		// T01-04: <32> in expr position -> Word<64, 1, 1>. Empty word needs expected alphabet.
		n := uint64(len(x.Glyphs))
		alp := 16
		if n == 0 {
			if expected != nil {
				if sq, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TSeq); ok {
					if gp, okG := unwrapNoLabel(sq.Elem).(*spec.TPrim); okG && gp.Kind == spec.PrimGlyph {
						alp = gp.Alphabet
					}
				}
			} else {
				c.addDiag(spec.NewDiag(spec.ErrInfer, x.Span, "empty glyph word requires an expected alphabet"))
			}
		} else {
			for _, g := range x.Glyphs {
				if g >= 64 {
					c.addDiag(spec.NewDiag(spec.ErrBound, x.Span, "glyph value %d exceeds 64-symbol alphabet", g))
				}
				if g >= 16 {
					alp = 64
				}
			}
		}
		ty := &spec.TSeq{
			Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: alp},
			Low:  spec.NatConst(n),
			High: spec.NatConst(n),
		}
		return &spec.IRConst{Kind: spec.ConstGlyphWord, Glyphs: append([]uint16(nil), x.Glyphs...), Type: ty, Span: x.Span}, ty

	case *spec.IdentExpr:
		return c.elabIdent(x, ctx, expected)

	case *spec.QualIdentExpr:
		return c.elabQualIdent(x, ctx, expected)

	case *spec.TupleExpr:
		var expElems []spec.Type
		if expected != nil {
			if tt, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TTuple); ok && len(tt.Elems) == len(x.Elems) {
				expElems = tt.Elems
			}
		}
		irs := make([]spec.ExprIR, len(x.Elems))
		tys := make([]spec.Type, len(x.Elems))
		var tempOrigins []spec.OriginID
		for i, el := range x.Elems {
			if expElems != nil {
				irs[i] = c.checkExpr(el, expElems[i], ctx)
				tys[i] = expElems[i]
			} else {
				irs[i], tys[i] = c.synthExpr(el, ctx)
			}
			if i < len(x.Elems)-1 {
				c.stageCompositeTemp(ctx, irs[i], tys[i], i, "tuple", el.ExprSpan(), &tempOrigins)
			}
		}
		releaseCompositeTemps(ctx, tempOrigins)
		ty := &spec.TTuple{Elems: tys}
		return &spec.IRTuple{Elems: irs, Type: ty, Span: x.Span}, ty

	case *spec.ListExpr:
		return c.elabList(x, ctx, expected)

	case *spec.RecordExpr:
		return c.elabRecord(x, ctx, expected)

	case *spec.FieldAccessExpr:
		return c.elabFieldAccess(x, ctx)

	case *spec.CallExpr:
		return c.elabCall(x, ctx, expected)

	case *spec.UnaryExpr:
		return c.checkUnaryExpr(x, ctx)

	case *spec.BinaryExpr:
		return c.checkBinaryExpr(x, ctx)

	case *spec.IfExpr:
		return c.elabIfExpr(x, ctx, expected)

	case *spec.MatchExpr:
		return c.elabMatchExpr(x, ctx, expected)

	case *spec.ClosureExpr:
		return c.elabClosure(x, ctx, expected)

	case *spec.PackExpr:
		return c.elabPack(x, ctx, expected)

	case *spec.OpenExpr:
		return c.elabOpenExpr(x, ctx, expected)

	case *spec.AscribeExpr:
		ty := c.resolveTypeExpr(x.Type, ctx.k, 0)
		ir := c.checkExpr(x.Expr, ty, ctx)
		return ir, ty

	case *spec.FrameExpr:
		fs := &spec.FrameStmt{
			Sender:  x.Sender,
			Kind:    x.Kind,
			Glyphs:  x.Glyphs,
			Payload: x.Payload,
			Ref:     x.Ref,
			Span:    x.Span,
		}
		ir := c.checkFrameStmt(fs, ctx)
		return ir, ir.IRType()

	case *spec.PreviousExpr:
		ctx.control.ReadsPrevious = true
		if c.inActorRole != "" && c.inActorMode == "threaded" {
			// T05-20: reading previous in threaded role -> F4-ROLE.
			c.addDiag(spec.NewDiag(spec.ErrRole, x.Span, "previous is unavailable in threaded actor role %q", c.inActorRole))
		}
		ty := &spec.TOption{Elem: &spec.TSeq{
			Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64},
			Low:  spec.NatConst(0),
			High: spec.NatConst(uint64(c.prof.Wire.FrameSymbols)),
		}}
		return &spec.IRPrim{Op: "previous", Type: ty, Span: x.Span}, ty

	case *spec.SendActorExpr:
		return c.elabSendActor(x, ctx)

	case *spec.AwaitExpr:
		return c.elabAwait(x, ctx)

	case *spec.TallyExpr:
		return c.checkTallyExpr(x, ctx)
	}

	u := &spec.TPrim{Kind: spec.PrimUnit}
	c.addDiag(spec.NewDiag(spec.ErrType, e.ExprSpan(), "unsupported expression %T", e))
	return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: e.ExprSpan()}, u
}

func (c *checker) elabIntLit(x *spec.IntLitExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	var val *big.Int
	dim := spec.DimOne()
	if x.Suffix != "" {
		if c.deps.Bounds != nil {
			var diag *spec.Diag
			val, dim, diag = c.deps.Bounds.ParseUnitLiteral(x.Raw, x.Suffix, x.Span)
			if diag != nil {
				c.addDiag(diag)
				u := spec.NewUInt()
				return &spec.IRConst{Kind: spec.ConstInt, Type: u, Span: x.Span}, u
			}
		} else {
			val, dim = fallbackParseUnit(x.Raw, x.Suffix)
		}
	} else {
		var ok bool
		val, ok = new(big.Int).SetString(x.Raw, 10)
		if !ok || val.Sign() < 0 {
			c.addDiag(spec.NewDiag(spec.ErrBound, x.Span, "invalid integer literal %q", x.Raw))
			u := spec.NewUInt()
			return &spec.IRConst{Kind: spec.ConstInt, Type: u, Span: x.Span}, u
		}
	}
	if val == nil || val.Sign() < 0 || val.Cmp(maxUInt64Big) > 0 {
		c.addDiag(spec.NewDiag(spec.ErrBound, x.Span, "integer literal %s%s overflows UInt64 range", x.Raw, x.Suffix))
		u := &spec.TQuantity{Dim: dim, Low: spec.NatConst(0), High: spec.NatConst(0)}
		return &spec.IRConst{Kind: spec.ConstInt, Dim: dim, Type: u, Span: x.Span}, u
	}
	u64 := val.Uint64()
	n := spec.NatConst(u64)
	ty := &spec.TQuantity{Dim: dim, Low: n, High: n}
	if !dim.IsOne() {
		c.explainDims[x.Span.String()] = fmt.Sprintf("%d %s", u64, dim)
	}
	return &spec.IRConst{Kind: spec.ConstInt, Uint: u64, Dim: dim, Type: ty, Span: x.Span}, ty
}

func fallbackParseUnit(raw, suffix string) (*big.Int, spec.Dim) {
	v, ok := new(big.Int).SetString(raw, 10)
	if !ok {
		return big.NewInt(0), spec.DimOne()
	}
	mul := int64(1)
	dim := spec.DimOne()
	switch suffix {
	case "ms":
		dim = spec.DimBase(spec.DimBaseMS)
	case "s":
		mul = 1000
		dim = spec.DimBase(spec.DimBaseMS)
	case "m":
		mul = 60000
		dim = spec.DimBase(spec.DimBaseMS)
	case "h":
		mul = 3600000
		dim = spec.DimBase(spec.DimBaseMS)
	case "d":
		mul = 86400000
		dim = spec.DimBase(spec.DimBaseMS)
	case "k":
		mul = 1000
	case "M":
		mul = 1000000
	case "G":
		mul = 1000000000
	case "KiB":
		mul = 1024
		dim = spec.DimBase(spec.DimBaseBytes)
	case "MiB":
		mul = 1024 * 1024
		dim = spec.DimBase(spec.DimBaseBytes)
	case "GiB":
		mul = 1024 * 1024 * 1024
		dim = spec.DimBase(spec.DimBaseBytes)
	case "%":
		dim = spec.DimBase(spec.DimBasePercent)
	}
	return new(big.Int).Mul(v, big.NewInt(mul)), dim
}

func (c *checker) elabIdent(x *spec.IdentExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	// Payload projection `$r`: projects complete word from receipt or input.
	if x.Prefix == '$' {
		if b, ok := ctx.gamma[x.Name]; ok && b.RefTyp != nil {
			if b.IsPart {
				c.addDiag(spec.NewDiag(spec.ErrProtocol, x.Span, "cannot read payload $%s from incomplete <part>", x.Name))
			} else if b.IsCancel {
				c.addDiag(spec.NewDiag(spec.ErrProtocol, x.Span, "cannot read payload $%s from <cancel>", x.Name))
			}
			wordTy := &spec.TSeq{
				Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64},
				Low:  b.RefTyp.Low,
				High: b.RefTyp.High,
			}
			return &spec.IRVar{Name: "$" + x.Name, Type: wordTy, Span: x.Span}, wordTy
		}
		return c.useVar(ctx, x.Name, x.Span)
	}

	// Reference projection `@r`.
	if x.Prefix == '@' {
		return c.useVar(ctx, x.Name, x.Span)
	}

	// Nullary built-in constructors (`None`).
	if x.Name == "None" {
		var elem spec.Type
		if expected != nil {
			if opt, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TOption); ok {
				elem = opt.Elem
			}
		}
		if elem == nil {
			elem = c.freshMeta(spec.Kind{Tag: spec.KindType})
		}
		ty := &spec.TOption{Elem: elem}
		return &spec.IRCtor{
			Choice:  spec.NominalID{Module: "prelude", Name: "Option"},
			Variant: "None",
			Tag:     0,
			Type:    ty,
			Span:    x.Span,
		}, ty
	}

	// Nullary choice constructor (uppercase initial).
	if len(x.Name) > 0 && x.Name[0] >= 'A' && x.Name[0] <= 'Z' {
		if entries := c.ctorIndex[x.Name]; len(entries) > 0 {
			return c.elabCtorCall("", x.Name, nil, ctx, expected, x.Span)
		}
	}

	// Unqualified imported refrain referenced as a first-class function value.
	if x.Prefix == 0 && !hasLexicalVar(ctx, x.Name) {
		if _, okIn := c.inputTypes[x.Name]; !okIn {
			if _, isLocalRef := c.refrainDecls[x.Name]; !isLocalRef {
				if sess := c.getImportSession(); sess != nil {
					if ri := sess.symOrigin["refrain:"+x.Name]; ri != nil {
						if sig, okFn := ri.ExportRef[x.Name]; okFn {
							return c.elabImportedRefrainValue(sess, ri, x.Name, sig, x.Span)
						}
					}
				}
			}
		}
	}

	return c.useVar(ctx, x.Name, x.Span)
}

func (c *checker) elabImportedRefrainValue(sess *importSession, ri *resolvedImport, name string, sig *refrainSig, span spec.Span) (spec.ExprIR, spec.Type) {
	sess.markUsedRefrain(ri, name)
	if len(sig.Params) > 0 {
		c.addDiag(spec.NewDiag(
			spec.ErrInfer,
			span,
			"polymorphic refrain %q requires explicit call or instantiation",
			name,
		))
	}
	ps := make([]spec.Type, len(sig.Args))
	for i, a := range sig.Args {
		ps[i] = a.Type
	}
	ft := &spec.TFn{
		Params:  ps,
		Ret:     sig.Ret,
		Effects: sig.Effects,
		Control: c.refrainControlFor(sig.Name, ri),
	}
	return &spec.IRVar{Name: importedRefrainName(ri.Path, sig.Name), Type: ft, Span: span}, ft
}

func (c *checker) elabQualIdent(x *spec.QualIdentExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	return c.elabCtorCall(x.Qualifier, x.Name, nil, ctx, expected, x.Span)
}

func (c *checker) elabList(x *spec.ListExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	var expElem spec.Type
	if expected != nil {
		if sq, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TSeq); ok {
			expElem = sq.Elem
		}
	}
	n := uint64(len(x.Elems))
	if n == 0 {
		if expElem == nil {
			c.addDiag(spec.NewDiag(spec.ErrInfer, x.Span, "empty list literal requires an expected element type"))
			expElem = &spec.TPrim{Kind: spec.PrimUnit}
		}
		ty := &spec.TSeq{Elem: expElem, Low: spec.NatConst(0), High: spec.NatConst(0)}
		return &spec.IRList{Type: ty, Span: x.Span}, ty
	}
	irs := make([]spec.ExprIR, n)
	var elemTys []spec.Type
	if expElem == nil {
		elemTys = make([]spec.Type, n)
	}
	var elemTy spec.Type
	outLbl := ctx.pc
	for i, el := range x.Elems {
		if expElem != nil {
			irs[i] = c.checkExpr(el, expElem, ctx)
			elemTy = expElem
		} else {
			var et spec.Type
			irs[i], et = c.synthExpr(el, ctx)
			elemTys[i] = et
			_, l := spec.UnwrapLabel(et)
			outLbl = outLbl.Meet(l)
			if i == 0 {
				elemTy = unwrapNoLabel(et)
			} else {
				joined, d := c.joinTypes(elemTy, unwrapNoLabel(et), ctx.k, ctx.facts, el.ExprSpan())
				if d != nil {
					c.addDiag(d)
				} else {
					elemTy = joined
				}
			}
		}
	}
	// Wrap strictly narrower unannotated elements in explicit IRCoerce so Recheck's
	// strict IRList equality holds without weakening Recheck (T05-26, T05-27).
	if expElem == nil && elemTy != nil {
		elemTy = c.resolveType(elemTy, ctx.k)
		elemInner := unwrapNoLabel(elemTy)
		for i, et := range elemTys {
			if irs[i] == nil || et == nil {
				continue
			}
			etRes := c.resolveType(et, ctx.k)
			etInner, etLbl := spec.UnwrapLabel(etRes)
			if !spec.EqualType(etInner, elemInner) {
				if coerced, ep, d := c.isSubtype(etInner, elemInner, ctx.k, ctx.facts, x.Elems[i].ExprSpan()); d == nil && coerced {
					irs[i] = c.wrapCoerce(irs[i], etRes, spec.WrapLabel(elemInner, etLbl), ep, ctx, x.Elems[i].ExprSpan())
				}
			}
		}
	}
	if !c.typeSatisfiesPredicate(elemTy, spec.PredData) {
		c.addDiag(spec.NewDiag(spec.ErrKind, x.Span, "sequence element type %s fails Data", elemTy))
	}
	ty := spec.WrapLabel(&spec.TSeq{Elem: elemTy, Low: spec.NatConst(n), High: spec.NatConst(n)}, outLbl)
	return &spec.IRList{Elems: irs, Type: ty, Span: x.Span}, ty
}

func (c *checker) elabRecord(x *spec.RecordExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	// Named nominal record construction: `Task { id: ..., status: ... }` or `Task { status: Done, ..base }`.
	if x.TypeName != "" {
		def, ok := c.recordDefs[x.TypeName]
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "unknown record type %q", x.TypeName))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRRecord{Type: u, Span: x.Span}, u
		}
		sub := newSubstMap()
		args := make([]spec.StaticVal, len(def.Params))
		// If expected matches this record, seed params from expected; else fresh metas.
		var expNom *spec.TNominal
		if expected != nil {
			if nm, okN := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TNominal); okN && nm.ID == def.ID {
				expNom = nm
			}
		}
		var spreadIR spec.ExprIR
		var spreadTy spec.Type
		spreadLbl := spec.PublicLabel()
		var spreadNom *spec.TNominal
		if x.Spread != nil {
			spreadIR, spreadTy = c.synthExpr(x.Spread, ctx)
			resSpread := c.resolveType(spreadTy, ctx.k)
			inS, sLbl := spec.UnwrapLabel(resSpread)
			spreadLbl = sLbl.Meet(ctx.pc)
			if nm, okN := inS.(*spec.TNominal); okN && nm.ID == def.ID {
				spreadNom = nm
			} else {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Spread.ExprSpan(), "nominal record spread requires %s, got %s", def.ID.Name, spreadTy))
			}
		}
		for i, p := range def.Params {
			if expNom != nil && i < len(expNom.Args) {
				args[i] = expNom.Args[i]
			} else if spreadNom != nil && i < len(spreadNom.Args) {
				args[i] = spreadNom.Args[i]
			} else {
				args[i] = c.freshStaticVal(p.Kind)
			}
			sub.bind(p.Name, args[i])
		}
		if spreadNom != nil && expNom != nil {
			for i := 0; i < len(spreadNom.Args) && i < len(args); i++ {
				if d := c.unifyStaticVal(spreadNom.Args[i], args[i], ctx.k, ctx.facts, x.Spread.ExprSpan()); d != nil {
					c.addDiag(d)
				}
			}
		}
		provided := map[string]spec.RecordFieldInit{}
		for _, f := range x.Fields {
			if _, dup := provided[f.Name]; dup {
				c.addDiag(spec.NewDiag(spec.ErrRow, f.Span, "duplicate field %q in record literal", f.Name))
				continue
			}
			provided[f.Name] = f
		}
		var spreadVarName string
		var spreadOrig spec.OriginID
		if spreadIR != nil {
			c.nextOrigin++
			spreadVarName = fmt.Sprintf("__spread_%d", c.nextOrigin)
			spreadOrig = spec.OriginID(fmt.Sprintf("spread#%d", c.nextOrigin))
		}
		inheritedCount := 0
		for _, df := range def.Fields {
			wantTy := sub.applyType(df.Type)
			if _, ok := provided[df.Name]; !ok && spreadNom != nil {
				inheritedCount++
			} else if ok && spreadNom != nil && !c.typeDiscipline(wantTy).CanDrop() {
				c.addDiag(spec.NewDiag(spec.ErrUse, provided[df.Name].Span, "record spread cannot override linear field %q of %s without consuming it", df.Name, def.ID.Name))
			}
		}
		if spreadNom != nil && inheritedCount == 0 && !c.typeDiscipline(spreadTy).CanDrop() {
			c.addDiag(spec.NewDiag(spec.ErrUse, x.Spread.ExprSpan(), "record spread overriding all fields drops linear base record %s", spreadTy))
		}
		if spreadNom != nil && inheritedCount > 1 && !c.typeDiscipline(spreadTy).CanCopy() {
			c.addDiag(spec.NewDiag(spec.ErrUse, x.Spread.ExprSpan(), "record spread inheriting %d fields requires Copy base record %s", inheritedCount, spreadTy))
		}
		irFields := make([]spec.IRFieldVal, 0, len(def.Fields))
		var tempOrigins []spec.OriginID
		for i, df := range def.Fields {
			wantTy := sub.applyType(df.Type)
			init, ok := provided[df.Name]
			if !ok {
				if spreadNom != nil {
					projTy := spec.WrapLabel(wantTy, spreadLbl)
					if _, _, d := c.isSubtype(projTy, wantTy, ctx.k, ctx.facts, x.Spread.ExprSpan()); d != nil {
						c.addDiag(d)
					}
					projIR := &spec.IRField{
						Target: &spec.IRVar{Name: spreadVarName, Type: c.resolveType(spreadTy, ctx.k), Span: x.Spread.ExprSpan()},
						Field:  df.Name,
						Type:   projTy,
						Span:   x.Spread.ExprSpan(),
					}
					irFields = append(irFields, spec.IRFieldVal{Name: df.Name, Value: projIR})
					continue
				}
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "missing required field %q in %s literal", df.Name, def.ID.Name))
				continue
			}
			valIR := c.checkExpr(init.Value, wantTy, ctx)
			irFields = append(irFields, spec.IRFieldVal{Name: df.Name, Value: valIR})
			delete(provided, df.Name)
			if i < len(def.Fields)-1 {
				c.stageCompositeTemp(ctx, valIR, wantTy, i, "field", init.Value.ExprSpan(), &tempOrigins)
			}
		}
		releaseCompositeTemps(ctx, tempOrigins)
		for extra, fi := range provided {
			c.addDiag(spec.NewDiag(spec.ErrRow, fi.Span, "unknown field %q for record %s", extra, def.ID.Name))
		}
		for i := range args {
			args[i] = c.resolveStaticVal(args[i], ctx.k)
		}
		nomID := def.ID
		ty := spec.WrapLabel(&spec.TNominal{
			ID:      nomID,
			Args:    args,
			Derives: clonePredMap(def.Derives),
			Use:     def.Use,
		}, spreadLbl)
		recIR := &spec.IRRecord{Nominal: &nomID, Fields: irFields, Type: ty, Span: x.Span}
		if spreadIR != nil {
			return &spec.IRLet{
				Name:   spreadVarName,
				Origin: spreadOrig,
				BindTy: c.resolveType(spreadTy, ctx.k),
				Value:  spreadIR,
				Body:   recIR,
				Type:   ty,
				Span:   x.Span,
			}, ty
		}
		return recIR, ty
	}

	// Anonymous structural record `{a: 1, b: 2}` or extension/update `{a: 1, ..base}`.
	var baseFields []spec.RowField
	var baseTail string
	var baseTailID int
	var spreadIR spec.ExprIR
	var spreadTy spec.Type
	spreadLbl := spec.PublicLabel()
	if x.Spread != nil {
		spreadIR, spreadTy = c.synthExpr(x.Spread, ctx)
		resSpread := c.resolveType(spreadTy, ctx.k)
		inS, sLbl := spec.UnwrapLabel(resSpread)
		spreadLbl = sLbl.Meet(ctx.pc)
		rec, ok := inS.(*spec.TRecord)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrRow, x.Spread.ExprSpan(), "record spread requires a structural record, got %s", spreadTy))
		} else {
			rec = c.resolveRecord(rec, ctx.k)
			baseFields = append(baseFields, rec.Fields...)
			baseTail = rec.Tail
			baseTailID = rec.TailID
		}
	}
	fieldMap := map[string]spec.Type{}
	for _, bf := range baseFields {
		fieldMap[bf.Name] = spec.WrapLabel(bf.Type, spreadLbl)
	}
	seenInit := map[string]bool{}
	irFields := make([]spec.IRFieldVal, 0, len(x.Fields)+len(baseFields))
	for _, fi := range x.Fields {
		if seenInit[fi.Name] {
			c.addDiag(spec.NewDiag(spec.ErrRow, fi.Span, "duplicate field %q in record literal", fi.Name))
			continue
		}
		seenInit[fi.Name] = true
		valIR, valTy := c.synthExpr(fi.Value, ctx)
		valTy = c.resolveType(valTy, ctx.k)
		if !c.typeSatisfiesPredicate(valTy, spec.PredData) {
			c.addDiag(spec.NewDiag(spec.ErrKind, fi.Span, "structural record field %q must be Data, got %s", fi.Name, valTy))
		}
		if existing, exists := fieldMap[fi.Name]; exists {
			// Chapter 01: Updating an existing field preserves its type (allowing safe subtyping coercion).
			if coerced, ep, d := c.isSubtype(valTy, existing, ctx.k, ctx.facts, fi.Span); d != nil {
				c.addDiag(d)
			} else if coerced {
				valIR = c.wrapCoerce(valIR, valTy, existing, ep, ctx, fi.Span)
			}
		} else {
			// Extending a row requires absence of the new field on open tail.
			if baseTail != "" && !c.recordLacks(baseTail, baseTailID, fi.Name, ctx.k) {
				c.addDiag(spec.NewDiag(spec.ErrRow, fi.Span, "extending open row %s with %q requires lacks(%s, %s)", baseTail, fi.Name, baseTail, fi.Name))
			}
			fieldMap[fi.Name] = valTy
		}
		irFields = append(irFields, spec.IRFieldVal{Name: fi.Name, Value: valIR})
	}
	var spreadVarName string
	var spreadOrig spec.OriginID
	if spreadIR != nil {
		c.nextOrigin++
		spreadVarName = fmt.Sprintf("__spread_%d", c.nextOrigin)
		spreadOrig = spec.OriginID(fmt.Sprintf("spread#%d", c.nextOrigin))
		resSpread := c.resolveType(spreadTy, ctx.k)
		inheritedCount := 0
		for _, bf := range baseFields {
			if seenInit[bf.Name] {
				if !c.typeDiscipline(bf.Type).CanDrop() {
					c.addDiag(spec.NewDiag(spec.ErrUse, x.Spread.ExprSpan(), "record spread cannot override linear field %q without consuming it", bf.Name))
				}
				continue
			}
			inheritedCount++
			projTy := fieldMap[bf.Name]
			irFields = append(irFields, spec.IRFieldVal{
				Name: bf.Name,
				Value: &spec.IRField{
					Target: &spec.IRVar{Name: spreadVarName, Type: resSpread, Span: x.Spread.ExprSpan()},
					Field:  bf.Name,
					Type:   projTy,
					Span:   x.Spread.ExprSpan(),
				},
			})
		}
		if inheritedCount == 0 && !c.typeDiscipline(resSpread).CanDrop() {
			c.addDiag(spec.NewDiag(spec.ErrUse, x.Spread.ExprSpan(), "record spread overriding all fields drops linear base record %s", resSpread))
		}
		if inheritedCount > 1 && !c.typeDiscipline(resSpread).CanCopy() {
			c.addDiag(spec.NewDiag(spec.ErrUse, x.Spread.ExprSpan(), "record spread inheriting %d fields requires Copy base record %s", inheritedCount, resSpread))
		}
	}
	sort.Slice(irFields, func(i, j int) bool { return irFields[i].Name < irFields[j].Name })
	rfs := make([]spec.RowField, 0, len(fieldMap))
	for n, t := range fieldMap {
		rfs = append(rfs, spec.RowField{Name: n, Type: t})
	}
	sorted, _ := spec.SortRowFields(rfs)
	ty := &spec.TRecord{Fields: sorted, Tail: baseTail, TailID: baseTailID}
	recIR := &spec.IRRecord{Fields: irFields, Type: ty, Span: x.Span}
	if spreadIR != nil {
		return &spec.IRLet{
			Name:   spreadVarName,
			Origin: spreadOrig,
			BindTy: c.resolveType(spreadTy, ctx.k),
			Value:  spreadIR,
			Body:   recIR,
			Type:   ty,
			Span:   x.Span,
		}, ty
	}
	return recIR, ty
}

func (c *checker) elabFieldAccess(x *spec.FieldAccessExpr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	// Module-alias qualified access (e.g. `lib.Done` or `lib.helper`) when not shadowed locally.
	if id, okID := x.Target.(*spec.IdentExpr); okID && id.Prefix == 0 {
		if _, isLocal := ctx.gamma[id.Name]; !isLocal {
			if sess := c.getImportSession(); sess != nil {
				if ri := sess.byAlias[id.Name]; ri != nil {
					if entries := ri.ExportCtors[x.Field]; len(entries) > 0 {
						sess.markUsed(ri, "choice:"+entries[0].Choice.ID.Name)
						return c.elabCtorCall(entries[0].Choice.ID.Name, x.Field, nil, ctx, nil, x.Span)
					}
					if sig, okFn := ri.ExportRef[x.Field]; okFn {
						return c.elabImportedRefrainValue(sess, ri, x.Field, sig, x.Span)
					}
					if ri.PrivateSyms[x.Field] {
						c.addDiag(spec.NewDiag(spec.ErrAuth, x.Span, "declaration %q in module %q is not exported", x.Field, ri.Path))
					} else {
						c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "module %q exports no symbol %q", ri.Path, x.Field))
					}
					u := &spec.TPrim{Kind: spec.PrimUnit}
					return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: x.Span}, u
				}
			}
		}
	}

	targetIR, targetTy := c.synthExpr(x.Target, ctx)
	in, outerLbl := spec.UnwrapLabel(c.resolveType(targetTy, ctx.k))
	effLbl := outerLbl.Meet(ctx.pc)

	switch t := in.(type) {
	case *spec.TRecord:
		rec := c.resolveRecord(t, ctx.k)
		for _, f := range rec.Fields {
			if f.Name == x.Field {
				if !c.typeDiscipline(rec).CanCopy() {
					for _, of := range rec.Fields {
						if of.Name != x.Field && c.typeDiscipline(of.Type) == spec.UseLinear {
							c.addDiag(spec.NewDiag(spec.ErrUse, x.Span, "partial move of field %q out of structural record with other linear field %q is forbidden", x.Field, of.Name))
							break
						}
					}
				}
				ft := spec.WrapLabel(f.Type, effLbl)
				return &spec.IRField{Target: targetIR, Field: x.Field, Type: ft, Span: x.Span}, ft
			}
		}
		c.addDiag(spec.NewDiag(spec.ErrRow, x.Span, "structural record %s has no field %q", rec, x.Field))
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRField{Target: targetIR, Field: x.Field, Type: u, Span: x.Span}, u

	case *spec.TNominal:
		if t.Opaque {
			c.addDiag(spec.NewDiag(spec.ErrAuth, x.Span, "cannot access field %q on opaque type %s", x.Field, t.ID))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRField{Target: targetIR, Field: x.Field, Type: u, Span: x.Span}, u
		}
		flds, ok := c.instantiateRecordFields(t)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "nominal type %s is not a record (cannot access .%s)", t.ID, x.Field))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRField{Target: targetIR, Field: x.Field, Type: u, Span: x.Span}, u
		}
		for _, f := range flds {
			if f.Name == x.Field {
				// Chapter 04: Field projection consumes the target record (via targetIR).
				// Whenever the record is non-Copy, projecting ANY field (even a Copy field
				// such as Bool) while any sibling field is UseLinear would silently discard
				// that linear obligation without cleanup.
				if !c.typeDiscipline(t).CanCopy() {
					otherLin := 0
					for _, of := range flds {
						if of.Name != x.Field && c.typeDiscipline(of.Type) == spec.UseLinear {
							otherLin++
						}
					}
					if otherLin > 0 {
						c.addDiag(spec.NewDiag(spec.ErrUse, x.Span, "partial move of field %q out of record %s with other linear fields is forbidden", x.Field, t.ID))
					}
				}
				ft := spec.WrapLabel(f.Type, effLbl)
				return &spec.IRField{Target: targetIR, Field: x.Field, Type: ft, Span: x.Span}, ft
			}
		}
		c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "record %s has no field %q", t.ID, x.Field))
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRField{Target: targetIR, Field: x.Field, Type: u, Span: x.Span}, u
	}

	c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "cannot access field %q on non-record type %s", x.Field, targetTy))
	u := &spec.TPrim{Kind: spec.PrimUnit}
	return &spec.IRField{Target: targetIR, Field: x.Field, Type: u, Span: x.Span}, u
}

func (c *checker) elabCall(x *spec.CallExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	// 0. Module-alias qualified call: `lib.helper(...)`, `lib.Ctor(...)`, `lib.Rec(...)`
	if fa, ok := x.Callee.(*spec.FieldAccessExpr); ok {
		if id, okID := fa.Target.(*spec.IdentExpr); okID && id.Prefix == 0 {
			if _, isLocal := ctx.gamma[id.Name]; !isLocal {
				if sess := c.getImportSession(); sess != nil {
					if ri := sess.byAlias[id.Name]; ri != nil {
						if sig, okFn := ri.ExportRef[fa.Field]; okFn {
							sess.markUsedRefrain(ri, fa.Field)
							return c.elabRefrainCallFrom(sig, ri, x, ctx, expected)
						}
						if entries := ri.ExportCtors[fa.Field]; len(entries) > 0 {
							sess.markUsed(ri, "choice:"+entries[0].Choice.ID.Name)
							return c.elabCtorCall(entries[0].Choice.ID.Name, fa.Field, x.Args, ctx, expected, x.Span)
						}
						if def, okRec := ri.ExportRec[fa.Field]; okRec {
							sess.markUsed(ri, "record:"+fa.Field)
							return c.elabPositionalRecordCtor(def, x, ctx, expected)
						}
						if ri.PrivateSyms[fa.Field] {
							c.addDiag(spec.NewDiag(spec.ErrAuth, x.Span, "declaration %q in module %q is not exported", fa.Field, ri.Path))
						} else {
							c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "module %q exports no callable %q", ri.Path, fa.Field))
						}
						u := &spec.TPrim{Kind: spec.PrimUnit}
						return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: x.Span}, u
					}
				}
			}
		}
	}

	// 1. Qualified constructor call: `Status.Blocked("...")`
	if qi, ok := x.Callee.(*spec.QualIdentExpr); ok {
		return c.elabCtorCall(qi.Qualifier, qi.Name, x.Args, ctx, expected, x.Span)
	}

	if id, ok := x.Callee.(*spec.IdentExpr); ok && id.Prefix == 0 {
		// 2. Built-in Option/Result constructors: Some(v), Ok(v), Err(e).
		switch id.Name {
		case "Some":
			return c.elabOptionSome(x, ctx, expected)
		case "Ok", "Err":
			return c.elabResultCtor(id.Name, x, ctx, expected)
		}

		// 3. Declared choice constructor: `Recommend(90, line(...))`, `StatusOf(id)`.
		if len(id.Name) > 0 && id.Name[0] >= 'A' && id.Name[0] <= 'Z' {
			if entries := c.ctorIndex[id.Name]; len(entries) > 0 {
				return c.elabCtorCall("", id.Name, x.Args, ctx, expected, x.Span)
			}
			// Nominal record positional construction (e.g. `Work(Implement, Standard, false)`).
			if def, okR := c.recordDefs[id.Name]; okR {
				return c.elabPositionalRecordCtor(def, x, ctx, expected)
			}
			c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "unknown constructor %q", id.Name))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: x.Span}, u
		}

		// 4a. Reserved go_custody operations cannot be shadowed by user refrains or locals.
		if c.prof.Target == spec.TargetGoCustody && spec.IsReservedCustodyOp(id.Name) {
			return c.checkBuiltinCall(id.Name, x, ctx, expected)
		}

		// 4. Built-in primitive call (when not shadowed by a user refrain or local binding).
		if _, isLocal := ctx.gamma[id.Name]; !isLocal {
			if _, isRefrain := c.refrainSigs[id.Name]; !isRefrain && isBuiltinName(id.Name) {
				return c.checkBuiltinCall(id.Name, x, ctx, expected)
			}
		}

		// 5. Named top-level refrain/decision call (with rank-1 instantiation + ::<...>).
		if _, isLocal := ctx.gamma[id.Name]; !isLocal {
			if sig, okFn := c.refrainSigs[id.Name]; okFn {
				var imp *resolvedImport
				if _, isLocalDecl := c.refrainDecls[id.Name]; !isLocalDecl {
					if sess := c.getImportSession(); sess != nil {
						imp = sess.symOrigin["refrain:"+id.Name]
						if imp != nil {
							sess.markUsedRefrain(imp, id.Name)
						}
					}
				}
				return c.elabRefrainCallFrom(sig, imp, x, ctx, expected)
			}
		}
	}

	// 6. General higher-order function / closure value call.
	calleeIR, calleeTy := c.synthExpr(x.Callee, ctx)
	fnIn, calleeLbl := spec.UnwrapLabel(c.resolveType(calleeTy, ctx.k))
	fn, ok := fnIn.(*spec.TFn)
	if !ok {
		c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "cannot call non-function value of type %s", calleeTy))
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRApply{Callee: calleeIR, Type: u, Span: x.Span}, u
	}
	argIRs, argTys := c.evalCallArgs(x.Args, ctx)
	if len(argIRs) != len(fn.Params) {
		c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "function expects %d argument(s), got %d", len(fn.Params), len(argIRs)))
	}
	callLbl := calleeLbl
	var pids []string
	for i := 0; i < len(argIRs) && i < len(fn.Params); i++ {
		_, l := spec.UnwrapLabel(argTys[i])
		callLbl = callLbl.Meet(l)
		coerced, ep, d := c.isSubtype(argTys[i], fn.Params[i], ctx.k, ctx.facts, x.Args[i].ExprSpan())
		if d != nil {
			c.addDiag(d)
		} else if coerced {
			argIRs[i] = c.wrapCoerce(argIRs[i], argTys[i], fn.Params[i], ep, ctx, x.Args[i].ExprSpan())
			pids = append(pids, ep...)
		}
	}
	c.recordEffectRow(ctx, fn.Effects, x.Span)
	c.checkClosureInvocationControl(fn, calleeLbl, ctx, x.Span)
	resTy := spec.WrapLabel(c.resolveType(fn.Ret, ctx.k), callLbl.Meet(ctx.pc).Meet(fn.Control.CaptureLabel))
	return &spec.IRApply{
		Callee:   calleeIR,
		Args:     argIRs,
		Effects:  c.resolveEffectRowVal(fn.Effects),
		ProofIDs: pids,
		Type:     resTy,
		Span:     x.Span,
	}, resTy
}

func (c *checker) elabOptionSome(x *spec.CallExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	if len(x.Args) != 1 {
		c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "Some expects 1 argument, got %d", len(x.Args)))
		u := &spec.TOption{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
		return &spec.IRCtor{Choice: spec.NominalID{Module: "prelude", Name: "Option"}, Variant: "Some", Tag: 1, Type: u, Span: x.Span}, u
	}
	var expElem spec.Type
	if expected != nil {
		if opt, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TOption); ok {
			expElem = opt.Elem
		}
	}
	var valIR spec.ExprIR
	var valTy spec.Type
	if expElem != nil {
		valIR = c.checkExpr(x.Args[0], expElem, ctx)
		valTy = expElem
	} else {
		valIR, valTy = c.synthExpr(x.Args[0], ctx)
	}
	ty := &spec.TOption{Elem: valTy}
	return &spec.IRCtor{
		Choice:  spec.NominalID{Module: "prelude", Name: "Option"},
		Variant: "Some",
		Tag:     1,
		Args:    []spec.ExprIR{valIR},
		Type:    ty,
		Span:    x.Span,
	}, ty
}

func (c *checker) elabResultCtor(variant string, x *spec.CallExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	tag := uint32(0)
	if variant == "Err" {
		tag = 1
	}
	if len(x.Args) != 1 {
		c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "%s expects 1 argument, got %d", variant, len(x.Args)))
		u := &spec.TResult{Ok: &spec.TPrim{Kind: spec.PrimUnit}, Err: &spec.TPrim{Kind: spec.PrimUnit}}
		return &spec.IRCtor{Choice: spec.NominalID{Module: "prelude", Name: "Result"}, Variant: variant, Tag: tag, Type: u, Span: x.Span}, u
	}
	var expOk, expErr spec.Type
	if expected != nil {
		if rt, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TResult); ok {
			expOk = rt.Ok
			expErr = rt.Err
		}
	}
	var argIR spec.ExprIR
	var okTy, errTy spec.Type
	if variant == "Ok" {
		if expOk != nil {
			argIR = c.checkExpr(x.Args[0], expOk, ctx)
			okTy = expOk
		} else {
			argIR, okTy = c.synthExpr(x.Args[0], ctx)
		}
		if expErr != nil {
			errTy = expErr
		} else {
			errTy = c.freshMeta(spec.Kind{Tag: spec.KindType})
		}
	} else {
		if expErr != nil {
			argIR = c.checkExpr(x.Args[0], expErr, ctx)
			errTy = expErr
		} else {
			argIR, errTy = c.synthExpr(x.Args[0], ctx)
		}
		if expOk != nil {
			okTy = expOk
		} else {
			okTy = c.freshMeta(spec.Kind{Tag: spec.KindType})
		}
	}
	ty := &spec.TResult{Ok: okTy, Err: errTy}
	return &spec.IRCtor{
		Choice:  spec.NominalID{Module: "prelude", Name: "Result"},
		Variant: variant,
		Tag:     tag,
		Args:    []spec.ExprIR{argIR},
		Type:    ty,
		Span:    x.Span,
	}, ty
}

func (c *checker) elabCtorCall(qual, name string, args []spec.Expr, ctx *checkCtx, expected spec.Type, span spec.Span) (spec.ExprIR, spec.Type) {
	entries := c.ctorIndex[name]
	var chosen *ctorEntry
	if qual != "" {
		for _, e := range entries {
			if e.Choice.ID.Name == qual {
				chosen = e
				break
			}
		}
	} else if len(entries) == 1 {
		chosen = entries[0]
	} else if len(entries) > 1 && expected != nil {
		if nm, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TNominal); ok {
			for _, e := range entries {
				if e.Choice.ID == nm.ID {
					chosen = e
					break
				}
			}
		}
	}
	if chosen == nil {
		if len(entries) > 1 {
			c.addDiag(spec.NewDiag(spec.ErrInfer, span, "ambiguous constructor %q; qualify as Choice.%s", name, name))
		} else {
			c.addDiag(spec.NewDiag(spec.ErrType, span, "unknown constructor %q", name))
		}
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: span}, u
	}

	ch := chosen.Choice
	v := chosen.Variant
	if len(args) != len(v.Fields) {
		// T08-03: Decline(0, valid line) fails arity -> F4-TYPE!
		c.addDiag(spec.NewDiag(
			spec.ErrType,
			span,
			"constructor %s.%s expects %d argument(s), got %d",
			ch.ID.Name, v.Name, len(v.Fields), len(args),
		))
	}

	sub := newSubstMap()
	targs := make([]spec.StaticVal, len(ch.Params))
	var expNom *spec.TNominal
	if expected != nil {
		if nm, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TNominal); ok && nm.ID == ch.ID {
			expNom = nm
		}
	}
	for i, p := range ch.Params {
		if expNom != nil && i < len(expNom.Args) {
			targs[i] = expNom.Args[i]
		} else {
			targs[i] = c.freshStaticVal(p.Kind)
		}
		sub.bind(p.Name, targs[i])
	}
	for _, ex := range v.Exist {
		sub.bind(ex.Name, c.freshStaticVal(ex.Kind))
	}

	// Evaluate arguments and check against field types (T08-01/T08-02 Score range check!).
	argIRs := make([]spec.ExprIR, 0, len(args))
	var tempOrigins []spec.OriginID
	for i, a := range args {
		var argIR spec.ExprIR
		var argTy spec.Type
		if i < len(v.Fields) {
			argTy = sub.applyType(v.Fields[i].Type)
			argIR = c.checkExpr(a, argTy, ctx)
		} else {
			argIR, argTy = c.synthExpr(a, ctx)
		}
		argIRs = append(argIRs, argIR)
		if i < len(args)-1 {
			c.stageCompositeTemp(ctx, argIR, argTy, i, "ctor", a.ExprSpan(), &tempOrigins)
		}
	}
	releaseCompositeTemps(ctx, tempOrigins)

	// For GADT variants with explicit RetArgs, result args come from RetArgs.
	resArgs := make([]spec.StaticVal, len(ch.Params))
	if len(v.RetArgs) == len(ch.Params) {
		for i, ra := range v.RetArgs {
			resArgs[i] = c.resolveStaticVal(sub.applyStaticVal(ra), ctx.k)
		}
	} else {
		for i := range targs {
			resArgs[i] = c.resolveStaticVal(targs[i], ctx.k)
		}
	}
	ty := &spec.TNominal{
		ID:      ch.ID,
		Args:    resArgs,
		Derives: clonePredMap(ch.Derives),
		Use:     ch.Use,
	}
	return &spec.IRCtor{
		Choice:  ch.ID,
		Variant: v.Name,
		Tag:     v.Tag,
		Args:    argIRs,
		Type:    ty,
		Span:    span,
	}, ty
}

func (c *checker) elabPositionalRecordCtor(def *spec.RecordDefIR, x *spec.CallExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	if len(x.Args) != len(def.Fields) {
		c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "record %s expects %d field(s), got %d", def.ID.Name, len(def.Fields), len(x.Args)))
	}
	sub := newSubstMap()
	targs := make([]spec.StaticVal, len(def.Params))
	var expNom *spec.TNominal
	if expected != nil {
		if nm, okN := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TNominal); okN && nm.ID == def.ID {
			expNom = nm
		}
	}
	for i, p := range def.Params {
		if expNom != nil && i < len(expNom.Args) {
			targs[i] = expNom.Args[i]
		} else {
			targs[i] = c.freshStaticVal(p.Kind)
		}
		sub.bind(p.Name, targs[i])
	}
	fields := make([]spec.IRFieldVal, 0, len(def.Fields))
	var tempOrigins []spec.OriginID
	for i, df := range def.Fields {
		if i < len(x.Args) {
			want := sub.applyType(df.Type)
			valIR := c.checkExpr(x.Args[i], want, ctx)
			fields = append(fields, spec.IRFieldVal{Name: df.Name, Value: valIR})
			if i < len(def.Fields)-1 && i < len(x.Args)-1 {
				c.stageCompositeTemp(ctx, valIR, want, i, "field", x.Args[i].ExprSpan(), &tempOrigins)
			}
		}
	}
	releaseCompositeTemps(ctx, tempOrigins)
	for i := range targs {
		targs[i] = c.resolveStaticVal(targs[i], ctx.k)
	}
	id := def.ID
	ty := &spec.TNominal{ID: id, Args: targs, Derives: clonePredMap(def.Derives), Use: def.Use}
	return &spec.IRRecord{Nominal: &id, Fields: fields, Type: ty, Span: x.Span}, ty
}

func (c *checker) elabRefrainCall(sig *refrainSig, x *spec.CallExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	return c.elabRefrainCallFrom(sig, nil, x, ctx, expected)
}

func (c *checker) elabRefrainCallFrom(sig *refrainSig, imp *resolvedImport, x *spec.CallExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	irName := sig.Name
	if imp != nil {
		irName = importedRefrainName(imp.Path, sig.Name)
	}
	// Record call graph edge.
	if c.currentFn != "" {
		if c.callEdges[c.currentFn] == nil {
			c.callEdges[c.currentFn] = map[string]spec.Span{}
		}
		c.callEdges[c.currentFn][irName] = x.Span
	}

	// Instantiate rank-1 static binders.
	sub := newSubstMap()
	targs := make([]spec.StaticVal, len(sig.Params))
	if len(x.TypeArgs) > 0 {
		if len(x.TypeArgs) != len(sig.Params) {
			c.addDiag(spec.NewDiag(
				spec.ErrKind,
				x.Span,
				"refrain %s expects %d static argument(s), got %d",
				sig.Name, len(sig.Params), len(x.TypeArgs),
			))
		}
		for i, p := range sig.Params {
			if i < len(x.TypeArgs) {
				sv, ok := c.resolveStaticArg(x.TypeArgs[i], p.Kind, ctx.k, 0)
				if ok {
					targs[i] = sv
				} else {
					targs[i] = c.freshStaticVal(p.Kind)
				}
			} else {
				targs[i] = c.freshStaticVal(p.Kind)
			}
			sub.bind(p.Name, targs[i])
		}
	} else {
		for i, p := range sig.Params {
			targs[i] = c.freshStaticVal(p.Kind)
			sub.bind(p.Name, targs[i])
		}
	}

	// Evaluate arguments left-to-right (holding linear temps for T04-03!).
	argIRs, argTys := c.evalCallArgs(x.Args, ctx)
	if len(argIRs) != len(sig.Args) {
		c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "refrain %s expects %d argument(s), got %d", sig.Name, len(sig.Args), len(argIRs)))
	}

	var pids []string
	callLbl := ctx.pc
	for i := 0; i < len(argIRs) && i < len(sig.Args); i++ {
		_, l := spec.UnwrapLabel(argTys[i])
		callLbl = callLbl.Meet(l)
		formal := c.resolveType(sub.applyType(sig.Args[i].Type), ctx.k)
		// Row check: if formal is an open record with explicit row arg, check duplicate labels (T01-07).
		c.validateSubstitutedRows(formal, x.Args[i].ExprSpan())
		coerced, ep, d := c.isSubtype(argTys[i], formal, ctx.k, ctx.facts, x.Args[i].ExprSpan())
		if d != nil {
			c.addDiag(d)
		} else {
			pids = append(pids, ep...)
			if coerced {
				argIRs[i] = c.wrapCoerce(argIRs[i], argTys[i], formal, ep, ctx, x.Args[i].ExprSpan())
			}
		}
	}

	retTy := c.resolveType(sub.applyType(sig.Ret), ctx.k)
	if expected != nil {
		// Propagate expected type to help solve return-only metas (never inventing unused params!).
		_, _, _ = c.isSubtype(retTy, expected, ctx.k, ctx.facts, x.Span)
		retTy = c.resolveType(retTy, ctx.k)
	}

	// Resolve all static arguments and reject ANY remaining unsolved meta (T02-05 -> F4-INFER)!
	for i, p := range sig.Params {
		targs[i] = c.resolveStaticVal(targs[i], ctx.k)
		if staticValHasMeta(targs[i]) {
			// If an effect row meta was constrained to nothing by a pure callback, leave error
			// ONLY if the effect param never appeared in any arg/ret constraint!
			c.addDiag(spec.NewDiag(
				spec.ErrInfer,
				x.Span,
				"cannot infer static argument %s (%s) in call to %s; pass explicit ::<...>",
				p.Name, p.Kind, sig.Name,
			))
		}
		// Validate Data kind after meta resolution (T01-06).
		if p.Kind.Tag == spec.KindData && targs[i].Type != nil && !containsUnsolvedMeta(targs[i].Type) {
			if !c.typeSatisfiesPredicate(targs[i].Type, spec.PredData) {
				c.addDiag(spec.NewDiag(
					spec.ErrKind,
					x.Span,
					"inferred type %s for %s does not satisfy Data",
					targs[i].Type, p.Name,
				))
			}
		}
	}

	// Check where predicates (Copy/Drop/Data/Eq/Ord/lacks/arithmetic -> T02-02, T01-07).
	if wpids, d := c.checkWherePredicates(sig.Where, sub, ctx.k, ctx.facts, x.Span); d != nil {
		c.addDiag(d)
	} else {
		pids = append(pids, wpids...)
	}

	// Record closed specialization against MaxClosedInstances (4096 -> F4-LIMIT).
	if len(targs) > 0 {
		allClosed := true
		for _, a := range targs {
			if staticValHasMeta(a) {
				allClosed = false
				break
			}
		}
		if allClosed {
			key := closedInstanceKey(irName, targs)
			if !c.instanceSeen[key] {
				c.instanceSeen[key] = true
				c.instances++
				if c.instances > c.prof.MaxClosedInstances {
					c.addDiag(spec.NewDiag(
						spec.ErrLimit,
						x.Span,
						"closed generic instances (%d) exceed profile cap %d",
						c.instances, c.prof.MaxClosedInstances,
					))
				}
			}
		}
	}

	// Record self-call instantiation for polymorphic recursion check (T03-17)!
	if imp == nil && sig.Name == c.currentFn {
		c.selfCalls[sig.Name] = append(c.selfCalls[sig.Name], selfCallInfo{
			TypeArgs: append([]spec.StaticVal(nil), targs...),
			Span:     x.Span,
		})
	}

	// Check & propagate callee effects and control summary.
	eff := c.resolveEffectRowVal(sub.applyEffects(sig.Effects))
	c.recordEffectRow(ctx, eff, x.Span)
	ctrl := c.refrainControlFor(sig.Name, imp)
	if ctrl.HasLatentSink {
		ctrl.RequiredSink = c.resolveLabel(sub.applyLabel(ctrl.RequiredSink))
	}
	fakeFn := &spec.TFn{Control: ctrl}
	c.checkClosureInvocationControl(fakeFn, ctx.pc, ctx, x.Span)

	// Re-resolve final return type after all metas solved.
	retTy = c.resolveType(sub.applyType(sig.Ret), ctx.k)
	retTy = spec.WrapLabel(retTy, callLbl)
	return &spec.IRApply{
		FnName:   irName,
		TypeArgs: targs,
		Args:     argIRs,
		Effects:  eff,
		ProofIDs: pids,
		Type:     retTy,
		Span:     x.Span,
	}, retTy
}

func (c *checker) freshStaticVal(k spec.Kind) spec.StaticVal {
	sv := spec.StaticVal{Kind: k}
	switch k.Tag {
	case spec.KindType, spec.KindData:
		sv.Type = c.freshMeta(k)
	case spec.KindNat:
		sv.Nat = spec.NatVar(c.freshNatMeta())
	case spec.KindDim:
		sv.Dim = spec.DimVar(c.freshDimMeta())
	case spec.KindRow:
		sv.Row = &spec.TRecord{TailID: c.freshRowMeta()}
	case spec.KindEffects:
		sv.Effects = spec.EffectRow{Tail: c.freshEffMeta()}
	case spec.KindLabel:
		sv.Label = spec.VarLabel(c.freshLabelMeta())
	case spec.KindScope:
		sv.Scope = c.freshScopeMeta()
	case spec.KindState:
		sv.State = c.freshStateMeta()
	}
	return sv
}

func (c *checker) elabClosure(x *spec.ClosureExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	var expFn *spec.TFn
	if expected != nil {
		if fn, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TFn); ok {
			expFn = fn
		}
	}

	params := make([]spec.ParamIR, len(x.Params))
	paramTys := make([]spec.Type, len(x.Params))
	for i, p := range x.Params {
		var pt spec.Type
		if p.Type != nil {
			pt = c.resolveTypeExpr(p.Type, ctx.k, 0)
		} else if expFn != nil && i < len(expFn.Params) {
			pt = expFn.Params[i]
		} else {
			pt = c.freshMeta(spec.Kind{Tag: spec.KindType})
		}
		params[i] = spec.ParamIR{Name: p.Name, Type: pt, Span: p.Span}
		paramTys[i] = pt
	}

	var retExp spec.Type
	if x.Ret != nil {
		retExp = c.resolveTypeExpr(x.Ret, ctx.k, 0)
	} else if expFn != nil {
		retExp = expFn.Ret
	}

	allowedEff := spec.EffectRow{Tail: c.freshEffMeta()}
	effExplicit := false
	if x.Effects != nil {
		allowedEff = c.resolveEffectRow(x.Effects, ctx.k)
		effExplicit = true
	} else if expFn != nil {
		allowedEff = expFn.Effects
		effExplicit = true
	}

	bodyCtx := newCheckCtx(ctx.k.clone(), retExp, allowedEff, ctx.circuit)
	bodyCtx.facts = append([]spec.Constraint(nil), ctx.facts...)
	bodyCtx.isClosure = true
	bodyCtx.closureOnce = x.Once
	bodyCtx.parentCtx = ctx
	bodyCtx.capturedSeen = map[string]bool{}
	for _, p := range params {
		c.bindVar(bodyCtx, p.Name, p.Type, "", p.Span)
	}
	// Pre-capture all free outer variables into bodyCtx once at closure construction
	// so every branch/match arm inherits the same captured linear/affine delta and
	// cloned branches never mutate parentCtx.delta (T04-02).
	for _, fv := range collectClosureFreeVars(x) {
		if _, ok := bodyCtx.gamma[fv.Name]; !ok && hasLexicalVar(ctx, fv.Name) {
			c.lookupVar(bodyCtx, fv.Name, fv.Span)
		}
	}
	bodyCtx.parentCtx = nil

	var bodyIR spec.ExprIR
	var bodyTy spec.Type
	if len(x.Stmts) > 0 {
		bodyIR, bodyTy = c.checkStmtBlock(x.Stmts, bodyCtx, retExp)
	} else if x.Body != nil {
		if retExp != nil {
			bodyIR = c.checkExpr(x.Body, retExp, bodyCtx)
			bodyTy = retExp
		} else {
			bodyIR, bodyTy = c.synthExpr(x.Body, bodyCtx)
		}
	} else {
		u := &spec.TPrim{Kind: spec.PrimUnit}
		bodyIR = &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: x.Span}
		bodyTy = u
	}

	// Reject capturing private custody secrets (even wrapped in nominals) in any closure (Fn or Once).
	for _, capEntry := range bodyCtx.capturedRes {
		if c.containsCustodySecret(capEntry.Type) {
			c.addDiag(spec.NewDiag(
				spec.ErrFlow,
				x.Span,
				"closure cannot capture private custody secret %q (%s)",
				capEntry.Binding, capEntry.Type,
			).WithOrigin(string(capEntry.Origin)))
		}
	}

	// Verify closure captures via deps.Uses.CheckClosureCapture (T04-01 F4-USE; T04-02 Once admit!).
	if c.deps.Uses != nil {
		if d := c.deps.Uses.CheckClosureCapture(x.Once, bodyCtx.capturedRes, x.Span); d != nil {
			c.addDiag(d)
		}
	} else if !x.Once {
		for _, capEntry := range bodyCtx.capturedRes {
			if capEntry.Discipline != spec.UseReusable {
				c.addDiag(spec.NewDiag(
					spec.ErrUse,
					x.Span,
					"reusable Fn closure cannot capture %s binding %q",
					capEntry.Discipline, capEntry.Binding,
				).WithOrigin(string(capEntry.Origin)))
			}
		}
	}

	// Verify all linear resources inside the closure body (including captured linear resources for Once!)
	// are discharged on every exit (T04-02), and enforce IFC PC flow on fallthrough return (G1).
	if !bodyCtx.unreachable {
		if retExp != nil {
			retIn, retLbl := spec.UnwrapLabel(c.resolveType(retExp, bodyCtx.k))
			if rp, isUnitOrNever := retIn.(*spec.TPrim); !isUnitOrNever || (rp.Kind != spec.PrimUnit && rp.Kind != spec.PrimNever) {
				_, bLbl := spec.UnwrapLabel(c.resolveType(bodyTy, bodyCtx.k))
				if d := c.checkFlow(bLbl, bodyCtx.pc, retLbl, x.Span, "closure return"); d != nil {
					c.addDiag(d)
				}
			}
		} else if bodyTy != nil {
			bIn, _ := spec.UnwrapLabel(c.resolveType(bodyTy, bodyCtx.k))
			if bp, isUnitOrNever := bIn.(*spec.TPrim); !isUnitOrNever || (bp.Kind != spec.PrimUnit && bp.Kind != spec.PrimNever) {
				bodyTy = spec.WrapLabel(bodyTy, bodyCtx.pc)
			}
		}
		_, diags := c.checkDischarged(bodyCtx.delta, nil, x.Span)
		c.addDiags(diags)
	}
	for _, ek := range bodyCtx.exits.SortedKeys() {
		es := bodyCtx.exits[ek]
		_, diags := c.checkDischarged(es.Live, nil, x.Span)
		c.addDiags(diags)
	}

	finalEff := bodyCtx.observedEff
	if effExplicit {
		finalEff = c.resolveEffectRowVal(allowedEff)
	}
	if retExp != nil {
		bodyTy = retExp
	}
	fnTy := &spec.TFn{
		Once:    x.Once,
		Params:  paramTys,
		Ret:     c.resolveType(bodyTy, bodyCtx.k),
		Effects: finalEff,
		Control: bodyCtx.control,
	}
	// If closure captures a scoped value, ensure we reflect scope visibility in fnTy.
	// Attach captured-scope metadata into fnTy.Effects/Control so CheckScopeEscape catches T02-11!
	for _, capEntry := range bodyCtx.capturedRes {
		if capEntry.Scope != "" && !containsStaticName(fnTy, string(capEntry.Scope)) {
			// Record scope dependency on closure via Control or effect index if scope-bound.
			if _, isCred := unwrapNoLabel(capEntry.Type).(*spec.TCredential); isCred {
				fnTy.Effects = spec.NewEffectRow(append(fnTy.Effects.Items, spec.Effect{Kind: spec.EffRead, Index: string(capEntry.Scope)}), fnTy.Effects.Tail)
			}
			if _, isEp := unwrapNoLabel(capEntry.Type).(*spec.TEndpoint); isEp {
				fnTy.Effects = spec.NewEffectRow(append(fnTy.Effects.Items, spec.Effect{Kind: spec.EffSend, Index: string(capEntry.Scope)}), fnTy.Effects.Tail)
			}
			if spec.IsCustodyHandleType(capEntry.Type) {
				fnTy.Effects = spec.NewEffectRow(append(fnTy.Effects.Items, spec.Effect{Kind: spec.EffRead, Index: string(capEntry.Scope)}), fnTy.Effects.Tail)
			}
		}
	}

	return &spec.IRClosure{
		Once:     x.Once,
		Params:   params,
		Captures: bodyCtx.capturedList,
		Body:     bodyIR,
		Effects:  fnTy.Effects,
		Type:     fnTy,
		Span:     x.Span,
	}, fnTy
}

func (c *checker) elabPack(x *spec.PackExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	if expected == nil {
		c.addDiag(spec.NewDiag(spec.ErrInfer, x.Span, "pack(...) requires an expected existential type"))
		vIR, vTy := c.synthExpr(x.Value, ctx)
		return vIR, vTy
	}
	exIn, exLbl := spec.UnwrapLabel(c.resolveType(expected, ctx.k))
	ex, ok := exIn.(*spec.TExists)
	if !ok {
		c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "pack(...) requires expected exists type, got %s", expected))
		vIR, vTy := c.synthExpr(x.Value, ctx)
		return vIR, vTy
	}
	sv, okW := c.resolveStaticArg(x.Witness, ex.Binder.Kind, ctx.k, 0)
	if !okW {
		vIR, _ := c.synthExpr(x.Value, ctx)
		return &spec.IRPack{Witness: sv, Value: vIR, Type: expected, Span: x.Span}, expected
	}
	sub := newSubstMap()
	sub.bind(ex.Binder.Name, sv)

	var pid string
	if pids, d := c.checkWherePredicates(ex.Where, sub, ctx.k, ctx.facts, x.Span); d != nil {
		c.addDiag(d)
	} else if len(pids) > 0 {
		pid = pids[0]
	}

	wantBody := spec.WrapLabel(sub.applyType(ex.Body), exLbl)
	valIR := c.checkExpr(x.Value, wantBody, ctx)
	return &spec.IRPack{
		Witness: sv,
		Value:   valIR,
		ProofID: pid,
		Type:    expected,
		Span:    x.Span,
	}, expected
}

func (c *checker) stageCompositeTemp(ctx *checkCtx, ir spec.ExprIR, ty spec.Type, idx int, prefix string, span spec.Span, temps *[]spec.OriginID) {
	if ty == nil {
		return
	}
	disc := c.typeDiscipline(ty)
	if disc == spec.UseReusable {
		return
	}
	// Always allocate a fresh temp origin rather than reusing mv.Origin so a
	// moved linear binding stays consumed for remaining sibling arguments (e.g. (r, r)).
	orig := c.freshOrigin(fmt.Sprintf("%s%d", prefix, idx))
	sc, _ := typeScopeID(ty)
	ctx.delta[orig] = spec.ResourceEntry{
		Origin:     orig,
		Binding:    fmt.Sprintf("%s#%d", prefix, idx),
		Type:       ty,
		Discipline: disc,
		Scope:      sc,
		Span:       span,
	}
	*temps = append(*temps, orig)
}

func releaseCompositeTemps(ctx *checkCtx, temps []spec.OriginID) {
	for _, orig := range temps {
		delete(ctx.delta, orig)
	}
}

func (c *checker) elabOpenExpr(x *spec.OpenExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	targetIR, targetTy := c.synthExpr(x.Target, ctx)
	in, lbl := spec.UnwrapLabel(c.resolveType(targetTy, ctx.k))
	ex, ok := in.(*spec.TExists)
	if !ok {
		c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "open requires an existential value, got %s", targetTy))
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRConst{Kind: spec.ConstUnit, Type: u, Span: x.Span}, u
	}

	bodyCtx := ctx.clone()
	bodyCtx.exits = spec.ExitMap{}
	bodyCtx.pc = ctx.pc.Meet(lbl)
	skName := c.freshSkolem(x.Static)
	c.skolemDepth++
	defer func() { c.skolemDepth-- }()
	c.registerSkolem(skName, c.skolemDepth)
	bodyCtx.k.skolems[skName] = ex.Binder.Kind
	bodyCtx.k.addBinder(spec.Binder{Name: skName, Kind: ex.Binder.Kind, Span: x.Span})
	if x.Static != "" && x.Static != skName {
		bodyCtx.k.skAliases[x.Static] = skName
		bodyCtx.k.addBinder(spec.Binder{Name: x.Static, Kind: ex.Binder.Kind, Span: x.Span})
		switch ex.Binder.Kind.Tag {
		case spec.KindType, spec.KindData:
			bodyCtx.k.typeEqs[x.Static] = &spec.TVar{Name: skName, Kind: ex.Binder.Kind, Skolem: true}
		case spec.KindNat:
			bodyCtx.k.natEqs[x.Static] = spec.NatVar(skName)
		}
	}

	sub := newSubstMap()
	sub.bind(ex.Binder.Name, makeRigidStaticVal(skName, ex.Binder.Kind))
	for _, w := range ex.Where {
		sw := sub.applyPredicate(w)
		if sw.Constraint != nil {
			bodyCtx.facts = append(bodyCtx.facts, *sw.Constraint)
		} else if sw.Kind == spec.PredLacks {
			bodyCtx.k.addLacks(sw.RowVar, sw.Field)
		} else if tv, okT := sw.TypeArg.(*spec.TVar); okT {
			bodyCtx.k.addPred(tv.Name, sw.Kind)
		}
	}

	unpackedTy := spec.WrapLabel(sub.applyType(ex.Body), lbl)
	bnd := c.bindVar(bodyCtx, x.Binding, unpackedTy, "", x.Span)

	var bodyIR spec.ExprIR
	var resTy spec.Type
	if expected != nil {
		bodyIR = c.checkExpr(x.Body, expected, bodyCtx)
		resTy = expected
	} else {
		bodyIR, resTy = c.synthExpr(x.Body, bodyCtx)
	}
	resTy = c.resolveType(resTy, bodyCtx.k)

	// Skolem escape check (T02-07 -> F4-ESCAPE; T02-11 scope -> F4-SCOPE)!
	checkEscape := func(t spec.Type) {
		if containsStaticName(t, skName) || effMentions(bodyCtx.observedEff, skName) {
			code := spec.ErrEscape
			if ex.Binder.Kind.Tag == spec.KindScope {
				code = spec.ErrScope
			}
			c.addDiag(spec.NewDiag(
				code,
				x.Span,
				"existential witness %q escapes open block in type %s",
				skName, t,
			))
		}
	}
	checkEscape(resTy)
	if _, hasRet := bodyCtx.exits[spec.ReturnExit()]; hasRet && ctx.retType != nil {
		checkEscape(ctx.retType)
	}
	c.checkReturnSkolemEscape(bodyIR, skName, ex.Binder.Kind.Tag == spec.KindScope)
	if ex.Binder.Kind.Tag == spec.KindScope {
		c.checkScopeSmuggleIR(bodyIR, spec.ScopeID(skName))
	}

	// Ensure unpacked linear binding and any open-local bindings were discharged on all exits.
	allowed := map[spec.OriginID]bool{}
	for o := range ctx.delta {
		allowed[o] = true
	}
	if !bodyCtx.unreachable {
		_, diags := c.checkDischarged(bodyCtx.delta, allowed, x.Span)
		c.addDiags(diags)
	}
	for _, ek := range bodyCtx.exits.SortedKeys() {
		es := bodyCtx.exits[ek]
		_, diags := c.checkDischarged(es.Live, allowed, x.Span)
		c.addDiags(diags)
		c.addExit(ctx, ek, es, x.Span)
	}
	// Propagate outer resource consumption, consumed records, effects, reachability, and costs.
	for o := range ctx.delta {
		if _, stillLive := bodyCtx.delta[o]; !stillLive {
			delete(ctx.delta, o)
		}
	}
	for o, ce := range bodyCtx.consumed {
		ctx.consumed[o] = ce
	}
	if uEff, ok := ctx.observedEff.Union(bodyCtx.observedEff); ok {
		ctx.observedEff = uEff
	}
	ctx.control = mergeControlSummaries(ctx.control, bodyCtx.control)
	ctx.cost = bodyCtx.cost
	if bodyCtx.unreachable {
		ctx.unreachable = true
	} else {
		ctx.pc = bodyCtx.pc
	}

	return &spec.IROpen{
		Target:  targetIR,
		Skolem:  skName,
		Binding: x.Binding,
		Origin:  bnd.Origin,
		Body:    bodyIR,
		Type:    resTy,
		Span:    x.Span,
	}, resTy
}

func (c *checker) elabSendActor(x *spec.SendActorExpr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	ctx.control.SendsMessage = true
	if c.inActorRole != "" {
		c.addDiag(spec.NewDiag(spec.ErrRole, x.Span, "actor handler %q cannot send to another actor", c.inActorRole))
	}
	targetIR, targetTy := c.synthExpr(x.Target, ctx)
	payIR, payTy := c.synthExpr(x.Payload, ctx)
	var mesh spec.ScopeID
	toName := ""
	if ac, ok := unwrapNoLabel(c.resolveType(targetTy, ctx.k)).(*spec.TActor); ok {
		mesh = ac.Mesh
		toName = ac.Role
	}
	c.recordEffect(ctx, spec.Effect{Kind: spec.EffSend, Index: string(mesh)}, x.Span)
	c.chargePrimCost(ctx, "submit", 0, x.Span)
	if toName != "" {
		c.actorSends = append(c.actorSends, spec.ActorSendSpec{Recipients: []string{toName}})
	}
	if x.IsPool {
		ty := &spec.TRound{Mesh: mesh, ID: c.freshFrameID("rnd"), Pool: toName, N: spec.NatConst(1), Payload: payTy}
		return &spec.IRPrim{Op: "submit", Args: []spec.ExprIR{targetIR, payIR}, Type: ty, Span: x.Span}, ty
	}
	ty := &spec.TTicket{Mesh: mesh, ID: c.freshFrameID("tkt"), To: toName, Payload: payTy}
	return &spec.IRPrim{Op: "submit", Args: []spec.ExprIR{targetIR, payIR}, Type: ty, Span: x.Span}, ty
}

func (c *checker) elabAwait(x *spec.AwaitExpr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	ctx.control.SendsMessage = true
	if c.inActorRole != "" {
		c.addDiag(spec.NewDiag(spec.ErrRole, x.Span, "actor handler %q cannot await another actor", c.inActorRole))
	}
	targetIR, targetTy := c.synthExpr(x.Target, ctx)
	args := []spec.ExprIR{targetIR}
	if x.Timeout != nil {
		toIR, toTy := c.synthExpr(x.Timeout, ctx)
		if qt, ok := unwrapNoLabel(c.resolveType(toTy, ctx.k)).(*spec.TQuantity); ok {
			if d := c.unifyDim(qt.Dim, spec.DimBase(spec.DimBaseMS), x.Timeout.ExprSpan()); d != nil {
				c.addDiag(d)
			}
		}
		args = append(args, toIR)
	}
	op := x.Kind
	if op == "" {
		op = "await"
	}
	c.chargePrimCost(ctx, op, 0, x.Span)
	var mesh spec.ScopeID
	var payload spec.Type = &spec.TPrim{Kind: spec.PrimUnit}
	switch t := unwrapNoLabel(c.resolveType(targetTy, ctx.k)).(type) {
	case *spec.TTicket:
		mesh = t.Mesh
		payload = t.Payload
	case *spec.TRound:
		mesh = t.Mesh
		payload = t.Payload
	default:
		c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "%s requires Ticket or Round, got %s", op, targetTy))
	}
	eff := spec.Effect{Kind: spec.EffAwait, Index: string(mesh)}
	c.recordEffect(ctx, eff, x.Span)
	var resTy spec.Type
	if op == "any" {
		resTy = &spec.TResult{
			Ok:  &spec.TOption{Elem: &spec.TReply{Mesh: mesh, Payload: payload}},
			Err: builtinNominalType("Refusal"),
		}
	} else {
		resTy = &spec.TReply{Mesh: mesh, Payload: payload}
	}
	return &spec.IRPrim{Op: op, Args: args, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: x.Span}, resTy
}
