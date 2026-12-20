package core

import (
	"fmt"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"math"
	"math/big"
	"strings"
	"unicode/utf8"
)

// isBuiltinName reports whether name is a recognized Fari 4 primitive operation.
func isBuiltinName(name string) bool {
	if spec.IsReservedCustodyOp(name) {
		return true
	}
	switch name {
	case "len", "head", "first_of", "at", "get", "append", "map", "filter", "partition",
		"zip", "zip_checked", "zip_shortest", "freeze", "fields", "narrow",
		"eq", "same_tokens", "same_receipt", "same_source",
		"checked_add", "checked_sub", "checked_mul", "checked_div", "checked_percent", "checked_percent_of",
		"line", "parse_line", "contains", "contains_question",
		"encode", "decode", "decode_preserved", "reemit", "derive_packed1",
		"payload_pcm", "source_pcm",
		"inspect", "release", "move", "copy", "drop",
		"submit", "await", "all", "any", "count", "tally", "quorum", "majority", "unanimity", "veto",
		"plan_hedge", "compose_patch", "play_cue", "play", "publish", "checksum",
		"propose", "commit", "preview",
		"open_writer", "append_writer", "finish_writer",
		"remember", "recalled", "is_ready", "parse", "alloc", "free", "mount",
		"windowed_search", "verify_receipt":
		return true
	}
	return false
}

// checkBuiltinCall type-checks and elaborates a call to a built-in primitive,
// enforcing profile work-table membership, proof obligations, IFC, auth, and ownership.
func (c *checker) checkBuiltinCall(name string, e *spec.CallExpr, ctx *checkCtx, expected spec.Type) (spec.ExprIR, spec.Type) {
	if spec.IsReservedCustodyOp(name) {
		if c.prof.Target != spec.TargetGoCustody {
			c.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "custody operation %q requires the go_custody target", name))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: name, Type: u, Span: e.Span}, u
		}
		return c.checkCustodyBuiltinCall(name, e, ctx, expected)
	}
	if c.prof.Target == spec.TargetGoCustody && isGoCustodyBannedBuiltin(name) {
		c.addDiag(spec.NewDiag(spec.ErrTarget, e.Span, "primitive %q is forbidden under the go_custody target", name))
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRPrim{Op: name, Type: u, Span: e.Span}, u
	}

	// Map aliases onto canonical primitive work-table names.
	tableName := name
	switch name {
	case "play":
		tableName = "play_cue"
	case "checked_percent_of":
		tableName = "checked_percent"
	case "derive_packed1":
		tableName = "encode"
	case "payload_pcm", "source_pcm", "windowed_search", "verify_receipt":
		tableName = "inspect"
	}

	// Special non-consuming inspect(res): do NOT move the resource out of ctx.delta!
	if name == "inspect" {
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if len(e.Args) != 1 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "inspect expects 1 argument, got %d", len(e.Args)))
			u := &spec.TPrim{Kind: spec.PrimBool}
			return &spec.IRPrim{Op: "inspect", Type: u, Span: e.Span}, u
		}
		if id, ok := e.Args[0].(*spec.IdentExpr); ok {
			b, okB := c.lookupVar(ctx, id.Name, id.Span)
			if !okB {
				c.addDiag(spec.NewDiag(spec.ErrType, id.Span, "unbound identifier %q", id.Name))
				u := &spec.TPrim{Kind: spec.PrimBool}
				return &spec.IRPrim{Op: "inspect", Type: u, Span: e.Span}, u
			}
			// Reject inspecting a Credential or custody secret (Ch 04 line 70).
			if c.containsCredential(c.resolveType(b.Type, ctx.k)) {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "cannot inspect opaque Credential or custody secret %q", id.Name))
			}
			if b.Origin != "" {
				if entry, live := ctx.delta[b.Origin]; !live || entry.Consumed {
					c.addDiag(spec.NewDiag(spec.ErrUse, id.Span, "cannot inspect already-consumed resource %q", id.Name).
						WithOrigin(string(b.Origin)))
				}
			}
			_, lbl := spec.UnwrapLabel(b.Type)
			resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, lbl.Meet(ctx.pc))
			argIR := &spec.IRVar{Name: id.Name, Origin: b.Origin, Type: b.Type, Span: id.Span}
			return &spec.IRPrim{Op: "inspect", Args: []spec.ExprIR{argIR}, Type: resTy, Span: e.Span}, resTy
		}
		argIR, argTy := c.synthExpr(e.Args[0], ctx)
		_, lbl := spec.UnwrapLabel(argTy)
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, lbl.Meet(ctx.pc))
		return &spec.IRPrim{Op: "inspect", Args: []spec.ExprIR{argIR}, Type: resTy, Span: e.Span}, resTy
	}

	// Special zero-argument derive_packed1::<T>() check (T06-11).
	if name == "derive_packed1" {
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if len(e.TypeArgs) != 1 {
			c.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "derive_packed1 requires 1 type argument ::<T>"))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "derive_packed1", Type: u, Span: e.Span}, u
		}
		sv, ok := c.resolveStaticArg(e.TypeArgs[0], spec.Kind{Tag: spec.KindType}, ctx.k, 0)
		if !ok {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "derive_packed1", Type: u, Span: e.Span}, u
		}
		ty := c.resolveType(sv.Type, ctx.k)
		var desc spec.CodecDescriptor
		if c.deps.Codecs != nil {
			var diag *spec.Diag
			desc, diag = c.deps.Codecs.DerivePacked1(ty, "nibbles", e.Span)
			if diag != nil {
				c.addDiag(diag)
			} else {
				c.mod.CodecDescs = append(c.mod.CodecDescs, desc)
			}
		} else {
			if rec, isRec := unwrapNoLabel(ty).(*spec.TRecord); isRec && (rec.Tail != "" || rec.TailID > 0) {
				c.addDiag(spec.NewDiag(spec.ErrCodec, e.Span, "cannot derive Packed1 for open row %s", ty))
			}
		}
		codecTy := &spec.TCodec{
			Elem:     ty,
			Alphabet: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 16},
			Low:      spec.NatConst(desc.MinUnits),
			High:     spec.NatConst(desc.MaxUnits),
			DescID:   desc.Digest,
		}
		return &spec.IRPrim{Op: "derive_packed1", TypeArgs: []spec.StaticVal{sv}, Type: codecTy, Span: e.Span}, codecTy
	}

	// Evaluate call arguments left-to-right, tracking temporary linear origins for T04-03!
	argIRs, argTys := c.evalCallArgs(e.Args, ctx)
	combinedLbl := ctx.pc
	for _, at := range argTys {
		_, l := spec.UnwrapLabel(at)
		combinedLbl = combinedLbl.Meet(l)
	}

	checkArity := func(want int) bool {
		if len(argIRs) != want {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "builtin %s expects %d argument(s), got %d", name, want, len(argIRs)))
			return false
		}
		return true
	}

	switch name {
	case "len":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(1) {
			return &spec.IRPrim{Op: "len", Args: argIRs, Type: spec.NewUInt(), Span: e.Span}, spec.NewUInt()
		}
		in, lbl := spec.UnwrapLabel(c.resolveType(argTys[0], ctx.k))
		outLbl := lbl.Meet(ctx.pc)
		switch x := in.(type) {
		case *spec.TSeq:
			resTy := spec.WrapLabel(spec.NewRange(x.Low, x.High), outLbl)
			return &spec.IRPrim{Op: "len", Args: argIRs, Type: resTy, Span: e.Span}, resTy
		case *spec.TBytes:
			resTy := spec.WrapLabel(spec.NewRange(x.Low, x.High), outLbl)
			return &spec.IRPrim{Op: "len", Args: argIRs, Type: resTy, Span: e.Span}, resTy
		case *spec.TRef:
			resTy := spec.WrapLabel(spec.NewRange(x.Low, x.High), outLbl)
			return &spec.IRPrim{Op: "len", Args: argIRs, Type: resTy, Span: e.Span}, resTy
		default:
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "len requires a sequence or byte buffer, got %s", argTys[0]))
			resTy := spec.WrapLabel(spec.NewUInt(), outLbl)
			return &spec.IRPrim{Op: "len", Args: argIRs, Type: resTy, Span: e.Span}, resTy
		}

	case "head":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(1) {
			u := &spec.TOption{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "head", Args: argIRs, Type: u, Span: e.Span}, u
		}
		in, lbl := spec.UnwrapLabel(c.resolveType(argTys[0], ctx.k))
		sq, ok := in.(*spec.TSeq)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "head requires a Seq/Window/Vec, got %s", argTys[0]))
			u := &spec.TOption{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "head", Args: argIRs, Type: u, Span: e.Span}, u
		}
		resTy := spec.WrapLabel(&spec.TOption{Elem: sq.Elem}, lbl.Meet(ctx.pc))
		return &spec.IRPrim{Op: "head", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "first_of":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(1) {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "first_of", Args: argIRs, Type: u, Span: e.Span}, u
		}
		in, lbl := spec.UnwrapLabel(c.resolveType(argTys[0], ctx.k))
		sq, ok := in.(*spec.TSeq)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "first_of requires a Seq/Window/Vec, got %s", argTys[0]))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "first_of", Args: argIRs, Type: u, Span: e.Span}, u
		}
		// T03-02: first_of requires proving 1 <= len(xs) (fails on Window<T,32> with F4-BOUND).
		lenExpr, _, _ := c.seqLenExpr(e.Args[0], argTys[0], ctx)
		pid, okP, diag := c.proveConstraint(ctx.facts, spec.CLeq(spec.NatConst(1), lenExpr), e.Span)
		var pids []string
		if !okP {
			c.addDiag(diag)
		} else {
			pids = []string{pid}
		}
		resTy := spec.WrapLabel(sq.Elem, lbl.Meet(ctx.pc))
		return &spec.IRPrim{Op: "first_of", Args: argIRs, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case "at":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(2) {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "at", Args: argIRs, Type: u, Span: e.Span}, u
		}
		in, lbl := spec.UnwrapLabel(c.resolveType(argTys[0], ctx.k))
		sq, ok := in.(*spec.TSeq)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "at requires a Seq/Window/Vec, got %s", argTys[0]))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "at", Args: argIRs, Type: u, Span: e.Span}, u
		}
		idxIn, idxLbl := spec.UnwrapLabel(c.resolveType(argTys[1], ctx.k))
		lenExpr, _, _ := c.seqLenExpr(e.Args[0], argTys[0], ctx)
		var goal spec.Constraint
		switch ix := idxIn.(type) {
		case *spec.TFin:
			goal = spec.CLeq(ix.N, lenExpr)
		case *spec.TQuantity:
			if !ix.Dim.IsOne() {
				c.addDiag(spec.NewDiag(spec.ErrUnit, e.Args[1].ExprSpan(), "at index must be dimensionless, got %s", ix.Dim))
			}
			if idxNat, okN := c.exprToNat(e.Args[1], ctx); okN {
				goal = spec.CLt(idxNat, lenExpr)
			} else {
				goal = spec.CLt(ix.High, lenExpr)
			}
		default:
			c.addDiag(spec.NewDiag(spec.ErrType, e.Args[1].ExprSpan(), "at index must be Fin<L> or Range, got %s", argTys[1]))
			resTy := spec.WrapLabel(sq.Elem, lbl.Meet(idxLbl).Meet(ctx.pc))
			return &spec.IRPrim{Op: "at", Args: argIRs, Type: resTy, Span: e.Span}, resTy
		}
		// T03-03 (admit) vs T03-04 (F4-BOUND).
		pid, okP, diag := c.proveConstraint(ctx.facts, goal, e.Span)
		var pids []string
		if !okP {
			c.addDiag(diag)
		} else {
			pids = []string{pid}
		}
		resTy := spec.WrapLabel(sq.Elem, lbl.Meet(idxLbl).Meet(ctx.pc))
		return &spec.IRPrim{Op: "at", Args: argIRs, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case "get":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(2) {
			u := &spec.TOption{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "get", Args: argIRs, Type: u, Span: e.Span}, u
		}
		in, lbl := spec.UnwrapLabel(c.resolveType(argTys[0], ctx.k))
		sq, ok := in.(*spec.TSeq)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "get requires a Seq/Window/Vec, got %s", argTys[0]))
			u := &spec.TOption{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "get", Args: argIRs, Type: u, Span: e.Span}, u
		}
		resTy := spec.WrapLabel(&spec.TOption{Elem: sq.Elem}, lbl.Meet(combinedLbl))
		return &spec.IRPrim{Op: "get", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "append":
		if !checkArity(2) {
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "append", Args: argIRs, Type: u, Span: e.Span}, u
		}
		s1, ok1 := unwrapNoLabel(c.resolveType(argTys[0], ctx.k)).(*spec.TSeq)
		s2, ok2 := unwrapNoLabel(c.resolveType(argTys[1], ctx.k)).(*spec.TSeq)
		if !ok1 || !ok2 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "append requires two sequences, got %s and %s", argTys[0], argTys[1]))
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "append", Args: argIRs, Type: u, Span: e.Span}, u
		}
		elemTy, d := c.joinTypes(s1.Elem, s2.Elem, ctx.k, ctx.facts, e.Span)
		if d != nil {
			c.addDiag(d)
			elemTy = s1.Elem
		}
		// T03-01: Vec<T, N> appended to itself -> Vec<T, 2*N>.
		lo := s1.Low.Add(s2.Low)
		hi := s1.High.Add(s2.High)
		c.chargePrimCost(ctx, tableName, maxConstUint64(hi), e.Span)
		resTy := spec.WrapLabel(&spec.TSeq{Elem: elemTy, Low: lo, High: hi}, combinedLbl)
		return &spec.IRPrim{Op: "append", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "map":
		if !checkArity(2) {
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "map", Args: argIRs, Type: u, Span: e.Span}, u
		}
		sq, ok1 := unwrapNoLabel(c.resolveType(argTys[0], ctx.k)).(*spec.TSeq)
		fn, ok2 := unwrapNoLabel(c.resolveType(argTys[1], ctx.k)).(*spec.TFn)
		if !ok1 || !ok2 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "map expects (Seq<A,L,H>, Fn(A)->B!E), got (%s, %s)", argTys[0], argTys[1]))
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "map", Args: argIRs, Type: u, Span: e.Span}, u
		}
		if fn.Once {
			// T04-01: reusable callback required for map!
			c.addDiag(spec.NewDiag(spec.ErrUse, e.Args[1].ExprSpan(), "map requires a reusable Fn callback, not a linear Once closure"))
		}
		if len(fn.Params) != 1 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Args[1].ExprSpan(), "map callback must take 1 argument, got %d", len(fn.Params)))
		} else {
			if _, _, d := c.isSubtype(sq.Elem, fn.Params[0], ctx.k, ctx.facts, e.Args[1].ExprSpan()); d != nil {
				c.addDiag(d)
			}
		}
		retElem := c.resolveType(fn.Ret, ctx.k)
		if !c.typeSatisfiesPredicate(retElem, spec.PredData) {
			c.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "map output element type %s must satisfy Data", retElem))
		}
		c.recordEffectRow(ctx, fn.Effects, e.Span)
		c.checkClosureInvocationControl(fn, combinedLbl, ctx, e.Span)
		c.chargePrimCost(ctx, tableName, maxConstUint64(sq.High), e.Span)
		resTy := spec.WrapLabel(&spec.TSeq{Elem: retElem, Low: sq.Low, High: sq.High}, combinedLbl)
		return &spec.IRPrim{Op: "map", Args: argIRs, Effects: fn.Effects, Type: resTy, Span: e.Span}, resTy

	case "filter":
		if !checkArity(2) {
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "filter", Args: argIRs, Type: u, Span: e.Span}, u
		}
		sq, ok1 := unwrapNoLabel(c.resolveType(argTys[0], ctx.k)).(*spec.TSeq)
		fn, ok2 := unwrapNoLabel(c.resolveType(argTys[1], ctx.k)).(*spec.TFn)
		if !ok1 || !ok2 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "filter expects (Seq<A,L,H>, Fn(A)->Bool!E)"))
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "filter", Args: argIRs, Type: u, Span: e.Span}, u
		}
		if fn.Once {
			c.addDiag(spec.NewDiag(spec.ErrUse, e.Args[1].ExprSpan(), "filter requires a reusable Fn predicate"))
		}
		if len(fn.Params) == 1 {
			if _, _, d := c.isSubtype(sq.Elem, fn.Params[0], ctx.k, ctx.facts, e.Span); d != nil {
				c.addDiag(d)
			}
		}
		if d := c.unify(unwrapNoLabel(fn.Ret), &spec.TPrim{Kind: spec.PrimBool}, ctx.k, ctx.facts, e.Span); d != nil {
			c.addDiag(d)
		}
		c.recordEffectRow(ctx, fn.Effects, e.Span)
		c.checkClosureInvocationControl(fn, combinedLbl, ctx, e.Span)
		c.chargePrimCost(ctx, tableName, maxConstUint64(sq.High), e.Span)
		resTy := spec.WrapLabel(&spec.TSeq{Elem: sq.Elem, Low: spec.NatConst(0), High: sq.High}, combinedLbl)
		return &spec.IRPrim{Op: "filter", Args: argIRs, Effects: fn.Effects, Type: resTy, Span: e.Span}, resTy

	case "partition":
		if !checkArity(2) {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "partition", Args: argIRs, Type: u, Span: e.Span}, u
		}
		sq, ok1 := unwrapNoLabel(c.resolveType(argTys[0], ctx.k)).(*spec.TSeq)
		fn, ok2 := unwrapNoLabel(c.resolveType(argTys[1], ctx.k)).(*spec.TFn)
		if !ok1 || !ok2 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "partition expects (Seq<A,L,H>, Fn(A)->Bool!E)"))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "partition", Args: argIRs, Type: u, Span: e.Span}, u
		}
		if fn.Once {
			c.addDiag(spec.NewDiag(spec.ErrUse, e.Args[1].ExprSpan(), "partition requires a reusable Fn predicate"))
		}
		if len(fn.Params) != 1 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Args[1].ExprSpan(), "partition predicate expects 1 parameter, got %d", len(fn.Params)))
		} else if _, _, d := c.isSubtype(sq.Elem, fn.Params[0], ctx.k, ctx.facts, e.Args[1].ExprSpan()); d != nil {
			c.addDiag(d)
		}
		retIn, retLbl := spec.UnwrapLabel(c.resolveType(fn.Ret, ctx.k))
		if d := c.unify(retIn, &spec.TPrim{Kind: spec.PrimBool}, ctx.k, ctx.facts, e.Args[1].ExprSpan()); d != nil {
			c.addDiag(d)
		}
		combinedLbl = combinedLbl.Meet(retLbl)
		c.recordEffectRow(ctx, fn.Effects, e.Span)
		c.checkClosureInvocationControl(fn, combinedLbl, ctx, e.Span)
		c.chargePrimCost(ctx, tableName, maxConstUint64(sq.High), e.Span)

		// When caller expects a plain 2-tuple (e.g. (Window<T,H>, Window<T,H>)),
		// synthesize the bounded window pair directly; otherwise return the Chapter 03
		// existential length-sum witness `exists K: Nat where K <= len . (Vec<T,K>, Vec<T,len-K>)`.
		if expected != nil {
			if _, isTup := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TTuple); isTup {
				win := &spec.TSeq{Elem: sq.Elem, Low: spec.NatConst(0), High: sq.High}
				resTy := spec.WrapLabel(&spec.TTuple{Elems: []spec.Type{win, win}}, combinedLbl)
				return &spec.IRPrim{Op: "partition", Args: argIRs, Effects: fn.Effects, Type: resTy, Span: e.Span}, resTy
			}
		}

		kName := "K"
		wantWindowRight := false
		if expected != nil {
			if expEx, okEx := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TExists); okEx {
				if expEx.Binder.Kind.Tag == spec.KindNat && expEx.Binder.Name != "" {
					kName = expEx.Binder.Name
				}
				if tup, okT := unwrapNoLabel(expEx.Body).(*spec.TTuple); okT && len(tup.Elems) == 2 {
					if rSeq, okR := unwrapNoLabel(tup.Elems[1]).(*spec.TSeq); okR {
						if lo, isC := rSeq.Low.IsConst(); isC && lo.Sign() == 0 && !rSeq.Low.Equal(rSeq.High) {
							wantWindowRight = true
						}
					}
				}
			}
		}
		kVar := spec.NatVar(kName)
		inLen, _, _ := c.seqLenExpr(e.Args[0], argTys[0], ctx)
		var con spec.Constraint
		var rightSeq *spec.TSeq
		if sq.Low.Equal(sq.High) {
			con = spec.CLeq(kVar, sq.High)
			rem := sq.High.Sub(kVar)
			rightSeq = &spec.TSeq{Elem: sq.Elem, Low: rem, High: rem}
		} else if wantWindowRight || inLen.Equal(sq.Low) {
			con = spec.CLeq(kVar, sq.High)
			rightSeq = &spec.TSeq{Elem: sq.Elem, Low: spec.NatConst(0), High: sq.High.Sub(kVar)}
		} else {
			con = spec.CLeq(kVar, inLen)
			rem := inLen.Sub(kVar)
			rightSeq = &spec.TSeq{Elem: sq.Elem, Low: rem, High: rem}
		}
		ex := &spec.TExists{
			Binder: spec.Binder{Name: kName, Kind: spec.Kind{Tag: spec.KindNat}, Span: e.Span},
			Where:  []spec.Predicate{{Constraint: &con, Span: e.Span}},
			Body: &spec.TTuple{Elems: []spec.Type{
				&spec.TSeq{Elem: sq.Elem, Low: kVar, High: kVar},
				rightSeq,
			}},
		}
		resTy := spec.WrapLabel(ex, combinedLbl)
		return &spec.IRPrim{Op: "partition", Args: argIRs, Effects: fn.Effects, Type: resTy, Span: e.Span}, resTy

	case "zip":
		if !checkArity(2) {
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "zip", Args: argIRs, Type: u, Span: e.Span}, u
		}
		s1, ok1 := unwrapNoLabel(c.resolveType(argTys[0], ctx.k)).(*spec.TSeq)
		s2, ok2 := unwrapNoLabel(c.resolveType(argTys[1], ctx.k)).(*spec.TSeq)
		if !ok1 || !ok2 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "zip requires two sequences, got %s and %s", argTys[0], argTys[1]))
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "zip", Args: argIRs, Type: u, Span: e.Span}, u
		}
		// T03-05 (checked equal lengths) vs T03-06 (two unproved Windows -> F4-BOUND!).
		l1, _, _ := c.seqLenExpr(e.Args[0], argTys[0], ctx)
		l2, _, _ := c.seqLenExpr(e.Args[1], argTys[1], ctx)
		// If neither is exact-length Vec and there's no length witness equality,
		// proving l1 == l2 directly from ctx.facts catches T03-06!
		if !s1.Low.Equal(s1.High) && l1.Equal(s1.Low) {
			// Anonymous window expression (not a named var with LenVar): fresh unknown length.
			l1 = spec.NatVar(c.freshSkolem("wlen1"))
		}
		if !s2.Low.Equal(s2.High) && l2.Equal(s2.Low) {
			l2 = spec.NatVar(c.freshSkolem("wlen2"))
		}
		pid, okP, diag := c.proveConstraint(ctx.facts, spec.CEq(l1, l2), e.Span)
		var pids []string
		if !okP {
			c.addDiag(diag)
		} else {
			pids = []string{pid}
		}
		c.chargePrimCost(ctx, tableName, maxConstUint64(s1.High), e.Span)
		outLow := s1.Low
		outHigh := s1.High
		if s1.Low.Equal(s1.High) {
			outLow, outHigh = s1.Low, s1.High
		} else if s2.Low.Equal(s2.High) {
			outLow, outHigh = s2.Low, s2.High
		}
		resTy := spec.WrapLabel(&spec.TSeq{
			Elem: &spec.TTuple{Elems: []spec.Type{s1.Elem, s2.Elem}},
			Low:  outLow,
			High: outHigh,
		}, combinedLbl)
		return &spec.IRPrim{Op: "zip", Args: argIRs, ProofIDs: pids, Type: resTy, Span: e.Span}, resTy

	case "zip_checked":
		if !checkArity(2) {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "zip_checked", Args: argIRs, Type: u, Span: e.Span}, u
		}
		s1, ok1 := unwrapNoLabel(c.resolveType(argTys[0], ctx.k)).(*spec.TSeq)
		s2, ok2 := unwrapNoLabel(c.resolveType(argTys[1], ctx.k)).(*spec.TSeq)
		if !ok1 || !ok2 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "zip_checked requires two sequences"))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "zip_checked", Args: argIRs, Type: u, Span: e.Span}, u
		}
		c.chargePrimCost(ctx, tableName, maxConstUint64(s1.High), e.Span)
		kName := "K"
		con := spec.CLeq(spec.NatVar(kName), s1.High)
		ex := &spec.TExists{
			Binder: spec.Binder{Name: kName, Kind: spec.Kind{Tag: spec.KindNat}},
			Where:  []spec.Predicate{{Constraint: &con}},
			Body: &spec.TSeq{
				Elem: &spec.TTuple{Elems: []spec.Type{s1.Elem, s2.Elem}},
				Low:  spec.NatVar(kName),
				High: spec.NatVar(kName),
			},
		}
		resTy := spec.WrapLabel(&spec.TResult{Ok: ex, Err: builtinNominalType("RangeError")}, combinedLbl)
		return &spec.IRPrim{Op: "zip_checked", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "zip_shortest":
		if !checkArity(2) {
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "zip_shortest", Args: argIRs, Type: u, Span: e.Span}, u
		}
		s1, ok1 := unwrapNoLabel(c.resolveType(argTys[0], ctx.k)).(*spec.TSeq)
		s2, ok2 := unwrapNoLabel(c.resolveType(argTys[1], ctx.k)).(*spec.TSeq)
		if !ok1 || !ok2 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "zip_shortest requires two sequences"))
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimUnit}}
			return &spec.IRPrim{Op: "zip_shortest", Args: argIRs, Type: u, Span: e.Span}, u
		}
		hi := s1.High
		if v1, okA := s1.High.IsConst(); okA {
			if v2, okB := s2.High.IsConst(); okB && v2.Cmp(v1) < 0 {
				hi = s2.High
			}
		}
		c.chargePrimCost(ctx, tableName, maxConstUint64(hi), e.Span)
		resTy := spec.WrapLabel(&spec.TSeq{
			Elem: &spec.TTuple{Elems: []spec.Type{s1.Elem, s2.Elem}},
			Low:  spec.NatConst(0),
			High: hi,
		}, combinedLbl)
		return &spec.IRPrim{Op: "zip_shortest", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "freeze":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(1) {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "freeze", Args: argIRs, Type: u, Span: e.Span}, u
		}
		sq, ok := unwrapNoLabel(c.resolveType(argTys[0], ctx.k)).(*spec.TSeq)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "freeze requires a Seq/Window/Vec, got %s", argTys[0]))
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "freeze", Args: argIRs, Type: u, Span: e.Span}, u
		}
		kName := "K"
		c1 := spec.CLeq(sq.Low, spec.NatVar(kName))
		c2 := spec.CLeq(spec.NatVar(kName), sq.High)
		ex := &spec.TExists{
			Binder: spec.Binder{Name: kName, Kind: spec.Kind{Tag: spec.KindNat}},
			Where:  []spec.Predicate{{Constraint: &c1}, {Constraint: &c2}},
			Body: &spec.TSeq{
				Elem: sq.Elem,
				Low:  spec.NatVar(kName),
				High: spec.NatVar(kName),
			},
		}
		resTy := spec.WrapLabel(ex, combinedLbl)
		return &spec.IRPrim{Op: "freeze", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "fields":
		// T01-08: fields(task) projects transparent data record into closed structural TRecord.
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(1) {
			u := &spec.TRecord{}
			return &spec.IRPrim{Op: "fields", Args: argIRs, Type: u, Span: e.Span}, u
		}
		in, lbl := spec.UnwrapLabel(c.resolveType(argTys[0], ctx.k))
		if nom, ok := in.(*spec.TNominal); ok {
			if nom.Opaque {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "fields() is not available on opaque type %s", nom.ID))
				u := &spec.TRecord{}
				return &spec.IRPrim{Op: "fields", Args: argIRs, Type: u, Span: e.Span}, u
			}
			flds, okR := c.instantiateRecordFields(nom)
			if !okR {
				c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "fields() requires a transparent data record, got %s", in))
				u := &spec.TRecord{}
				return &spec.IRPrim{Op: "fields", Args: argIRs, Type: u, Span: e.Span}, u
			}
			if !c.typeSatisfiesPredicate(in, spec.PredData) {
				c.addDiag(spec.NewDiag(spec.ErrKind, e.Span, "fields() requires a Data record, got %s", in))
			}
			rfs := make([]spec.RowField, len(flds))
			for i, f := range flds {
				rfs[i] = spec.RowField{Name: f.Name, Type: f.Type}
			}
			sorted, _ := spec.SortRowFields(rfs)
			resTy := spec.WrapLabel(&spec.TRecord{Fields: sorted}, lbl.Meet(ctx.pc))
			return &spec.IRPrim{Op: "fields", Args: argIRs, Type: resTy, Span: e.Span}, resTy
		}
		if rec, ok := in.(*spec.TRecord); ok {
			resTy := spec.WrapLabel(rec, lbl.Meet(ctx.pc))
			return &spec.IRPrim{Op: "fields", Args: argIRs, Type: resTy, Span: e.Span}, resTy
		}
		c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "fields() requires a transparent data record, got %s", argTys[0]))
		u := &spec.TRecord{}
		return &spec.IRPrim{Op: "fields", Args: argIRs, Type: u, Span: e.Span}, u

	case "narrow":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(1) {
			u := &spec.TResult{Ok: spec.NewUInt(), Err: builtinNominalType("RangeError")}
			return &spec.IRPrim{Op: "narrow", Args: argIRs, Type: u, Span: e.Span}, u
		}
		if len(e.TypeArgs) != 1 {
			c.addDiag(spec.NewDiag(spec.ErrInfer, e.Span, "narrow requires explicit target type ::<T>"))
			u := &spec.TResult{Ok: argTys[0], Err: builtinNominalType("RangeError")}
			return &spec.IRPrim{Op: "narrow", Args: argIRs, Type: u, Span: e.Span}, u
		}
		sv, ok := c.resolveStaticArg(e.TypeArgs[0], spec.Kind{Tag: spec.KindData}, ctx.k, 0)
		if !ok {
			u := &spec.TResult{Ok: argTys[0], Err: builtinNominalType("RangeError")}
			return &spec.IRPrim{Op: "narrow", Args: argIRs, Type: u, Span: e.Span}, u
		}
		target := c.resolveType(sv.Type, ctx.k)
		// Chapter 03: narrow cannot create opaque values, permits, scopes, or capabilities.
		if nom, isNom := unwrapNoLabel(target).(*spec.TNominal); isNom && nom.Opaque {
			c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "narrow cannot construct opaque type %s", nom.ID))
		}
		if isCapabilityOrCredential(target) {
			c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "narrow cannot construct capability/resource %s", target))
		}
		// Check dimension compatibility if narrowing Quantity.
		if qt, okT := unwrapNoLabel(target).(*spec.TQuantity); okT {
			if qa, okA := unwrapNoLabel(argTys[0]).(*spec.TQuantity); okA {
				if d := c.unifyDim(qa.Dim, qt.Dim, e.Span); d != nil {
					c.addDiag(d)
				}
			}
		}
		resTy := spec.WrapLabel(&spec.TResult{Ok: target, Err: builtinNominalType("RangeError")}, combinedLbl)
		return &spec.IRPrim{Op: "narrow", TypeArgs: []spec.StaticVal{sv}, Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "eq":
		// T06-02: eq(65, "A") -> F4-TYPE; T01-09: eq(taskId, actorId) -> F4-TYPE.
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(2) {
			u := &spec.TPrim{Kind: spec.PrimBool}
			return &spec.IRPrim{Op: "eq", Args: argIRs, Type: u, Span: e.Span}, u
		}
		lIn := unwrapNoLabel(c.resolveType(argTys[0], ctx.k))
		rIn := unwrapNoLabel(c.resolveType(argTys[1], ctx.k))
		if ql, okL := lIn.(*spec.TQuantity); okL {
			if qr, okR := rIn.(*spec.TQuantity); okR {
				if d := c.unifyDim(ql.Dim, qr.Dim, e.Span); d != nil {
					c.addDiag(d)
				}
				resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, combinedLbl)
				return &spec.IRPrim{Op: "eq", Args: argIRs, Type: resTy, Span: e.Span}, resTy
			}
		}
		if d := c.unify(lIn, rIn, ctx.k, ctx.facts, e.Span); d != nil {
			c.addDiag(d)
		} else if !c.typeSatisfiesPredicate(c.resolveType(lIn, ctx.k), spec.PredEq) {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "type %s does not satisfy Eq", lIn))
		}
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, combinedLbl)
		return &spec.IRPrim{Op: "eq", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "same_tokens", "same_source":
		// T06-01: same_tokens of encodings of 65 and "A" -> Bool.
		c.chargePrimCost(ctx, tableName, 1, e.Span)
		checkArity(2)
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "same_receipt":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if checkArity(2) {
			r1, ok1 := unwrapNoLabel(argTys[0]).(*spec.TRef)
			r2, ok2 := unwrapNoLabel(argTys[1]).(*spec.TRef)
			if !ok1 || !ok2 {
				if _, isDec := unwrapNoLabel(argTys[0]).(*spec.TDecodedEvent); isDec {
					c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "same_receipt rejects decoded recorded event"))
				} else if _, isDec := unwrapNoLabel(argTys[1]).(*spec.TDecodedEvent); isDec {
					c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "same_receipt rejects decoded recorded event"))
				} else {
					c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "same_receipt requires live Ref receipts"))
				}
			} else if d := c.unifyScope(r1.Circuit, r2.Circuit, e.Span); d != nil {
				c.addDiag(d)
			}
		}
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, combinedLbl)
		return &spec.IRPrim{Op: "same_receipt", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "checked_add", "checked_sub", "checked_mul", "checked_div", "checked_percent", "checked_percent_of":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(2) {
			u := &spec.TResult{Ok: spec.NewUInt(), Err: builtinNominalType("RangeError")}
			return &spec.IRPrim{Op: tableName, Args: argIRs, Type: u, Span: e.Span}, u
		}
		ql, okL := unwrapNoLabel(c.resolveType(argTys[0], ctx.k)).(*spec.TQuantity)
		qr, okR := unwrapNoLabel(c.resolveType(argTys[1], ctx.k)).(*spec.TQuantity)
		resDim := spec.DimOne()
		if !okL || !okR {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "%s requires numeric Quantity arguments", name))
		} else {
			switch name {
			case "checked_add", "checked_sub":
				if d := c.unifyDim(ql.Dim, qr.Dim, e.Span); d != nil {
					c.addDiag(d)
				}
				resDim = ql.Dim
			case "checked_mul":
				resDim = ql.Dim.Mul(qr.Dim)
			case "checked_div":
				resDim = ql.Dim.Div(qr.Dim)
			case "checked_percent", "checked_percent_of":
				if !ql.Dim.IsPercent() {
					c.addDiag(spec.NewDiag(spec.ErrUnit, e.Span, "%s requires Percent on left, got %s", name, ql.Dim))
				}
				resDim = qr.Dim
			}
		}
		okTy := &spec.TQuantity{Dim: resDim, Low: spec.NatConst(0), High: spec.NatConst(math.MaxUint64)}
		resTy := spec.WrapLabel(&spec.TResult{Ok: okTy, Err: builtinNominalType("RangeError")}, combinedLbl)
		return &spec.IRPrim{Op: tableName, Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "line":
		c.chargePrimCost(ctx, tableName, 1, e.Span)
		if checkArity(1) {
			if sl, ok := e.Args[0].(*spec.StringLitExpr); ok {
				if len(sl.Value) == 0 || len(sl.Value) > 1024 || !utf8.ValidString(sl.Value) ||
					strings.ContainsAny(sl.Value, "\x00\r\n") {
					c.addDiag(spec.NewDiag(
						spec.ErrBound,
						e.Span,
						"line literal must be valid UTF-8 of 1..1024 bytes with no NUL, CR, or LF",
					))
				}
			} else {
				c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "line() requires a string literal; use parse_line() for dynamic text"))
			}
		}
		resTy := spec.WrapLabel(c.lineNominalType(), combinedLbl)
		return &spec.IRPrim{Op: "line", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "parse_line":
		c.chargePrimCost(ctx, tableName, 1, e.Span)
		checkArity(1)
		resTy := spec.WrapLabel(&spec.TResult{Ok: c.lineNominalType(), Err: builtinNominalType("RangeError")}, combinedLbl)
		return &spec.IRPrim{Op: "parse_line", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "contains", "contains_question", "is_ready":
		c.chargePrimCost(ctx, tableName, 1, e.Span)
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "encode":
		// T06-01, T06-11, T06-12: check wire fit and derive codec.
		if len(argIRs) == 0 {
			checkArity(1)
			u := &spec.TSeq{Elem: &spec.TPrim{Kind: spec.PrimToken}}
			return &spec.IRPrim{Op: "encode", Type: u, Span: e.Span}, u
		}
		valTy := unwrapNoLabel(c.resolveType(argTys[0], ctx.k))
		family := "Packed1"
		isStream := false
		var targs []spec.StaticVal
		if len(e.TypeArgs) > 0 {
			if raw := staticArgRawName(e.TypeArgs[0]); raw != "" {
				family = raw
				targs = append(targs, spec.StaticVal{Kind: spec.Kind{Tag: spec.KindState}, State: raw})
			}
		}
		if len(argIRs) >= 2 {
			if sl, ok := e.Args[1].(*spec.StringLitExpr); ok {
				if sl.Value == "stream" {
					isStream = true
				} else {
					family = sl.Value
				}
			}
		}
		var lo, hi uint64
		if c.deps.Codecs != nil {
			if family == "Packed1" {
				if desc, diag := c.deps.Codecs.DerivePacked1(valTy, "nibbles", e.Span); diag != nil {
					c.addDiag(diag)
				} else {
					lo, hi = desc.MinUnits, desc.MaxUnits
					c.mod.CodecDescs = append(c.mod.CodecDescs, desc)
				}
			}
			if d := c.deps.Codecs.CheckWireFit(valTy, family, isStream, c.prof, e.Span); d != nil {
				c.addDiag(d)
			}
		}
		c.chargePrimCost(ctx, tableName, hi, e.Span)
		resTy := spec.WrapLabel(&spec.TSeq{
			Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 16},
			Low:  spec.NatConst(lo),
			High: spec.NatConst(hi),
		}, combinedLbl)
		return &spec.IRPrim{Op: "encode", TypeArgs: targs, Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "decode":
		c.chargePrimCost(ctx, tableName, 1, e.Span)
		var target spec.Type = &spec.TPrim{Kind: spec.PrimUnit}
		var targs []spec.StaticVal
		if len(e.TypeArgs) >= 1 {
			if sv, ok := c.resolveStaticArg(e.TypeArgs[0], spec.Kind{Tag: spec.KindData}, ctx.k, 0); ok {
				target = sv.Type
				targs = append(targs, sv)
			}
		} else if expected != nil {
			if rt, ok := unwrapNoLabel(c.resolveType(expected, ctx.k)).(*spec.TResult); ok {
				target = rt.Ok
			}
		}
		resTy := spec.WrapLabel(&spec.TResult{Ok: target, Err: builtinNominalType("DecodeFault")}, combinedLbl)
		return &spec.IRPrim{Op: "decode", TypeArgs: targs, Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "decode_preserved":
		c.chargePrimCost(ctx, tableName, 1, e.Span)
		var target spec.Type = &spec.TPrim{Kind: spec.PrimUnit}
		descID := "default"
		var targs []spec.StaticVal
		if len(e.TypeArgs) >= 1 {
			if sv, ok := c.resolveStaticArg(e.TypeArgs[0], spec.Kind{Tag: spec.KindData}, ctx.k, 0); ok {
				target = sv.Type
				targs = append(targs, sv)
			}
		}
		if len(e.TypeArgs) >= 2 {
			descID = staticArgRawName(e.TypeArgs[1])
			targs = append(targs, spec.StaticVal{Kind: spec.Kind{Tag: spec.KindState}, State: descID})
		}
		resTy := spec.WrapLabel(&spec.TResult{
			Ok:  &spec.TPreserved{Elem: target, DescID: descID},
			Err: builtinNominalType("DecodeFault"),
		}, combinedLbl)
		return &spec.IRPrim{Op: "decode_preserved", TypeArgs: targs, Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "reemit":
		c.chargePrimCost(ctx, tableName, 1, e.Span)
		if checkArity(1) {
			if _, ok := unwrapNoLabel(argTys[0]).(*spec.TPreserved); !ok {
				c.addDiag(spec.NewDiag(spec.ErrCodec, e.Span, "reemit requires a Preserved<T, D> value, got %s", argTys[0]))
			}
		}
		resTy := spec.WrapLabel(&spec.TSeq{
			Elem: &spec.TPrim{Kind: spec.PrimToken},
			Low:  spec.NatConst(0),
			High: spec.NatConst(uint64(c.prof.Wire.StreamSymbols)),
		}, combinedLbl)
		return &spec.IRPrim{Op: "reemit", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "payload_pcm":
		// T06-13: payload score of 65536 tokens -> 67108864 PCM bytes.
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		var frames uint64
		if checkArity(1) {
			if qt, ok := unwrapNoLabel(argTys[0]).(*spec.TQuantity); ok {
				if v, okC := qt.High.IsConst(); okC && v.IsUint64() {
					tokens := v.Uint64()
					if c.deps.Codecs != nil {
						cells, pcmBytes, _, ok := c.deps.Codecs.PayloadPCMBytes(tokens)
						if !ok {
							c.addDiag(spec.NewDiag(spec.ErrSize, e.Span, "payload token count %d exceeds audio score maximum", tokens))
						} else {
							frames = cells * 128
							c.explainCosts["payload_pcm_bytes"] = fmt.Sprintf("%d", pcmBytes)
						}
					} else {
						frames = tokens * 256
					}
				}
			}
		}
		resTy := spec.WrapLabel(&spec.TAudio{
			Kind:     "PCM",
			Rate:     spec.NatConst(32000),
			Channels: spec.NatConst(2),
			Frames:   spec.NatConst(frames),
		}, combinedLbl)
		return &spec.IRPrim{Op: "payload_pcm", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "source_pcm":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		var frames uint64
		if c.deps.Codecs != nil && c.file.Source != nil {
			_, _, cells, pcmBytes, _ := c.deps.Codecs.SourcePCMBytes(c.file.Source.Bytes)
			frames = cells * 128
			c.explainCosts["source_pcm_bytes"] = fmt.Sprintf("%d", pcmBytes)
		}
		resTy := spec.WrapLabel(&spec.TAudio{
			Kind:     "PCM",
			Rate:     spec.NatConst(32000),
			Channels: spec.NatConst(2),
			Frames:   spec.NatConst(frames),
		}, combinedLbl)
		return &spec.IRPrim{Op: "source_pcm", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "play", "play_cue":
		// T04-05 (F4-EFFECT), T04-07 (F4-FLOW on private condition), T04-08 (latent sink in closure!).
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		eff := spec.Effect{Kind: spec.EffPlay, Index: string(ctx.circuit)}
		c.recordEffect(ctx, eff, e.Span)
		ctx.control.HasLatentSink = true
		ctx.control.RequiredSink = spec.PublicLabel()
		if d := c.checkFlow(combinedLbl, ctx.pc, spec.PublicLabel(), e.Span, name); d != nil {
			c.addDiag(d)
		}
		resTy := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRPrim{
			Op:      tableName,
			Args:    argIRs,
			Effects: spec.NewEffectRow([]spec.Effect{eff}, ""),
			Type:    resTy,
			Span:    e.Span,
		}, resTy

	case "publish":
		// T04-10 (checksum of private recording -> Public => F4-FLOW), T04-11 (public -> smaller audience with permit => admit).
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		sinkAudience := spec.PublicLabel()
		valLbl := spec.PublicLabel()
		effIdx := ""
		if len(argIRs) == 2 {
			if pm, ok := unwrapNoLabel(argTys[0]).(*spec.TPermit); ok {
				sinkAudience = pm.Audience
				effIdx = string(pm.Scope)
				_, valLbl = spec.UnwrapLabel(argTys[1])
			} else if pm2, ok2 := unwrapNoLabel(argTys[1]).(*spec.TPermit); ok2 {
				sinkAudience = pm2.Audience
				effIdx = string(pm2.Scope)
				_, valLbl = spec.UnwrapLabel(argTys[0])
			} else {
				_, valLbl = spec.UnwrapLabel(argTys[0])
			}
		} else if len(argIRs) == 1 {
			_, valLbl = spec.UnwrapLabel(argTys[0])
		}
		eff := spec.Effect{Kind: spec.EffPublish, Index: effIdx}
		c.recordEffect(ctx, eff, e.Span)
		if ctx.control.HasLatentSink {
			ctx.control.RequiredSink = unionSinkLabels(ctx.control.RequiredSink, sinkAudience)
		} else {
			ctx.control.HasLatentSink = true
			ctx.control.RequiredSink = sinkAudience
		}
		if d := c.checkFlow(valLbl, ctx.pc, sinkAudience, e.Span, "publish"); d != nil {
			c.addDiag(d)
		}
		resTy := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRPrim{
			Op:      "publish",
			Args:    argIRs,
			Effects: spec.NewEffectRow([]spec.Effect{eff}, ""),
			Type:    resTy,
			Span:    e.Span,
		}, resTy

	case "checksum":
		// T04-10: digest inherits restrictions of input!
		c.chargePrimCost(ctx, tableName, 1, e.Span)
		if checkArity(1) && c.containsCredential(c.resolveType(argTys[0], ctx.k)) {
			c.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "checksum cannot hash Credential or custody secret %s", argTys[0]))
		}
		resTy := spec.WrapLabel(&spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(32), High: spec.NatConst(32)}, combinedLbl)
		return &spec.IRPrim{Op: "checksum", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "release":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(2) {
			u := &spec.TPrim{Kind: spec.PrimUnit}
			return &spec.IRPrim{Op: "release", Args: argIRs, Type: u, Span: e.Span}, u
		}
		pm, ok := unwrapNoLabel(argTys[0]).(*spec.TPermit)
		if !ok || pm.Kind != "ReleasePermit" {
			c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "release requires a ReleasePermit, got %s", argTys[0]))
			return &spec.IRPrim{Op: "release", Args: argIRs, Type: argTys[1], Span: e.Span}, argTys[1]
		}
		_, pmLbl := spec.UnwrapLabel(argTys[0])
		if d := c.checkFlow(pmLbl, ctx.pc, pm.Audience, e.Span, "release"); d != nil {
			c.addDiag(d)
		}
		if c.containsCredential(c.resolveType(argTys[1], ctx.k)) {
			c.addDiag(spec.NewDiag(spec.ErrFlow, e.Span, "release cannot declassify opaque Credential in type %s", argTys[1]))
		}
		eff := spec.Effect{Kind: spec.EffRelease, Index: string(pm.Scope)}
		c.recordEffect(ctx, eff, e.Span)
		inner := unwrapNoLabel(argTys[1])
		resTy := spec.WrapLabel(inner, pm.Audience)
		return &spec.IRPrim{
			Op:      "release",
			Args:    argIRs,
			Effects: spec.NewEffectRow([]spec.Effect{eff}, ""),
			Type:    resTy,
			Span:    e.Span,
		}, resTy

	case "copy":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if checkArity(1) {
			if !c.typeSatisfiesPredicate(argTys[0], spec.PredCopy) {
				c.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "cannot copy type %s without Copy", argTys[0]))
			}
			return &spec.IRPrim{Op: "copy", Args: argIRs, Type: argTys[0], Span: e.Span}, argTys[0]
		}
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRPrim{Op: "copy", Args: argIRs, Type: u, Span: e.Span}, u

	case "drop":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		u := &spec.TPrim{Kind: spec.PrimUnit}
		if checkArity(1) {
			if !c.typeSatisfiesPredicate(argTys[0], spec.PredDrop) {
				c.addDiag(spec.NewDiag(spec.ErrUse, e.Span, "cannot drop linear type %s without Drop", argTys[0]))
			}
			var orig spec.OriginID
			var vname string
			if mv, ok := argIRs[0].(*spec.IRMove); ok {
				orig = mv.Origin
				vname = mv.Name
			}
			c.recordOwnership(e.Span, "drop", orig, vname, "explicit drop")
			return &spec.IRDrop{Name: vname, Origin: orig, Type: u, Span: e.Span}, u
		}
		return &spec.IRPrim{Op: "drop", Args: argIRs, Type: u, Span: e.Span}, u

	case "move":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if checkArity(1) {
			return argIRs[0], argTys[0]
		}
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRPrim{Op: "move", Args: argIRs, Type: u, Span: e.Span}, u

	case "propose":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		var sc spec.ScopeID
		if checkArity(2) {
			pm, ok := unwrapNoLabel(argTys[0]).(*spec.TPermit)
			if !ok || pm.Kind != "WritePermit" {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "propose requires a WritePermit, got %s", argTys[0]))
			} else {
				sc = pm.Scope
			}
		}
		eff := spec.Effect{Kind: spec.EffPropose, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TProposal{Scope: sc}, combinedLbl)
		return &spec.IRPrim{Op: "propose", Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "commit":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		var sc spec.ScopeID
		if checkArity(2) {
			pm, ok1 := unwrapNoLabel(argTys[0]).(*spec.TPermit)
			pr, ok2 := unwrapNoLabel(argTys[1]).(*spec.TProposal)
			if !ok1 || pm.Kind != "CommitPermit" {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "commit requires a CommitPermit, got %s", argTys[0]))
			} else {
				sc = pm.Scope
			}
			if !ok2 {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "commit requires a Proposal, got %s", argTys[1]))
			} else if sc != "" && pr.Scope != "" && sc != pr.Scope {
				c.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "commit permit scope %s does not match proposal scope %s", sc, pr.Scope))
			}
		}
		eff := spec.Effect{Kind: spec.EffCommit, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TResult{Ok: &spec.THead{Scope: sc}, Err: builtinNominalType("CommitError")}, combinedLbl)
		return &spec.IRPrim{Op: "commit", Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "preview":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		checkArity(1)
		resTy := spec.WrapLabel(&spec.TSeq{
			Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 16},
			Low:  spec.NatConst(1),
			High: spec.NatConst(15),
		}, combinedLbl)
		return &spec.IRPrim{Op: "preview", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "open_writer":
		// T08-11: requires Owner<S>, Start<S>, CaptureDecision! Missing Start -> F4-AUTH!
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		var sc spec.ScopeID
		if len(argIRs) != 3 {
			c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "open_writer requires (Owner<S>, Start<S>, CaptureDecision), got %d arg(s)", len(argIRs)))
		} else {
			ow, ok0 := unwrapNoLabel(argTys[0]).(*spec.TOwner)
			st, ok1 := unwrapNoLabel(argTys[1]).(*spec.TStart)
			if !ok0 {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Args[0].ExprSpan(), "open_writer requires live Owner<S>, got %s", argTys[0]))
			} else {
				sc = ow.Scope
			}
			if !ok1 {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Args[1].ExprSpan(), "open_writer requires explicit Start<S> operator gesture, got %s", argTys[1]))
			} else if sc != "" && st.Scope != "" && sc != st.Scope {
				c.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "Owner scope %s does not match Start scope %s", sc, st.Scope))
			}
		}
		eff := spec.Effect{Kind: spec.EffRecord, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TResult{Ok: &spec.TWriter{Scope: sc}, Err: builtinNominalType("Refusal")}, combinedLbl)
		return &spec.IRPrim{Op: "open_writer", Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "append_writer":
		// T04-06: write with record effect and Grant/CaptureDecision but no Writer -> F4-AUTH!
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		var sc spec.ScopeID
		if len(argIRs) < 1 {
			c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "append_writer requires a live Writer<S>"))
		} else {
			w, ok := unwrapNoLabel(argTys[0]).(*spec.TWriter)
			if !ok {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Args[0].ExprSpan(), "recording write requires a live Writer<S> handle, got %s", argTys[0]))
			} else {
				sc = w.Scope
			}
			if len(argIRs) >= 2 {
				if _, isDec := unwrapNoLabel(argTys[1]).(*spec.TDecodedEvent); isDec {
					c.addDiag(spec.NewDiag(spec.ErrAuth, e.Args[1].ExprSpan(), "cannot append offline DecodedEvent as a live verified event"))
				}
			}
		}
		eff := spec.Effect{Kind: spec.EffRecord, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TWriter{Scope: sc}, combinedLbl)
		return &spec.IRPrim{Op: "append_writer", Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "finish_writer":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		var sc spec.ScopeID
		if checkArity(1) {
			if w, ok := unwrapNoLabel(argTys[0]).(*spec.TWriter); !ok {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Args[0].ExprSpan(), "finish_writer requires a live Writer<S>, got %s", argTys[0]))
			} else {
				sc = w.Scope
			}
		}
		eff := spec.Effect{Kind: spec.EffRecord, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(builtinNominalType("Sealed"), combinedLbl)
		return &spec.IRPrim{Op: "finish_writer", Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "submit":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		ctx.control.SendsMessage = true
		if c.inActorRole != "" {
			c.addDiag(spec.NewDiag(spec.ErrRole, e.Span, "actor handler %q cannot submit new actor requests", c.inActorRole))
		}
		var sc spec.ScopeID
		var payload spec.Type = &spec.TPrim{Kind: spec.PrimUnit}
		if checkArity(2) {
			payload = argTys[0]
			if pm, ok := unwrapNoLabel(argTys[1]).(*spec.TPermit); !ok || pm.Kind != "SendPermit" {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Args[1].ExprSpan(), "submit requires a SendPermit, got %s", argTys[1]))
			} else {
				sc = pm.Scope
			}
		}
		eff := spec.Effect{Kind: spec.EffSend, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TTicket{Mesh: sc, ID: c.freshFrameID("tkt"), Payload: payload}, combinedLbl)
		return &spec.IRPrim{Op: "submit", Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "await", "all", "any":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		ctx.control.SendsMessage = true
		if c.inActorRole != "" {
			c.addDiag(spec.NewDiag(spec.ErrRole, e.Span, "actor handler %q cannot call %s", c.inActorRole, name))
		}
		var sc spec.ScopeID
		var payload spec.Type = &spec.TPrim{Kind: spec.PrimUnit}
		if len(argIRs) >= 1 {
			switch t := unwrapNoLabel(argTys[0]).(type) {
			case *spec.TTicket:
				sc = t.Mesh
				payload = t.Payload
			case *spec.TRound:
				sc = t.Mesh
				payload = t.Payload
			default:
				c.addDiag(spec.NewDiag(spec.ErrType, e.Args[0].ExprSpan(), "%s requires a live Ticket or Round, got %s", name, argTys[0]))
			}
		}
		eff := spec.Effect{Kind: spec.EffAwait, Index: string(sc)}
		c.recordEffect(ctx, eff, e.Span)
		var resTy spec.Type
		if name == "any" {
			resTy = spec.WrapLabel(&spec.TResult{
				Ok:  &spec.TOption{Elem: &spec.TReply{Mesh: sc, Payload: payload}},
				Err: builtinNominalType("Refusal"),
			}, combinedLbl)
		} else {
			resTy = spec.WrapLabel(&spec.TReply{Mesh: sc, Payload: payload}, combinedLbl)
		}
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy

	case "tally", "count", "quorum", "majority", "unanimity", "veto":
		te := &spec.TallyExpr{Op: name, Span: e.Span}
		if len(e.Args) >= 1 {
			te.Target = e.Args[0]
		}
		if len(e.Args) >= 2 {
			if name == "quorum" {
				te.Quorum = e.Args[1]
			} else {
				te.Word = e.Args[1]
			}
		}
		if len(e.Args) >= 3 {
			te.Quorum = e.Args[2]
		}
		// Avoid double-evaluating args by checking tally rules directly on already-evaluated args.
		return c.checkTallyBuiltin(name, argIRs, argTys, e.Args, ctx, e.Span)

	case "plan_hedge":
		// T08-07 (A=63, K=3, D=342 -> 65536 admit) vs T08-08 (D=343 -> 65728 F4-BUDGET).
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		var tickets uint64
		if checkArity(3) {
			a, okA := constQtyValue(argTys[0])
			k, okK := constQtyValue(argTys[1])
			d, okD := constQtyValue(argTys[2])
			if okA && okK && okD {
				capTickets := uint64(c.prof.Wire.Tickets)
				var nodes uint64
				var fits bool
				if c.deps.Bounds != nil {
					nodes, tickets, fits = c.deps.Bounds.EvalHedgeBound(a, k, d, capTickets)
				} else {
					if d >= 1 {
						nodes = 1 + k*(d-1)
						tickets = nodes * (a + 1)
						fits = tickets <= capTickets
					}
				}
				if !fits {
					c.addDiag(spec.NewDiag(
						spec.ErrBudget,
						e.Span,
						"hedge plan requires %d tickets (%d nodes), exceeding mesh cap %d",
						tickets, nodes, capTickets,
					))
				}
				c.explainCosts["hedge_nodes"] = fmt.Sprintf("%d", nodes)
				c.explainCosts["hedge_tickets"] = fmt.Sprintf("%d", tickets)
			}
		}
		resTy := spec.WrapLabel(&spec.TResult{
			Ok: &spec.TExists{
				Binder: spec.Binder{Name: "P", Kind: spec.Kind{Tag: spec.KindScope}},
				Body:   &spec.TReservation{PlanID: "P", Cap: tickets},
			},
			Err: builtinNominalType("Refusal"),
		}, combinedLbl)
		return &spec.IRPrim{Op: "plan_hedge", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "compose_patch":
		// T07-10: compose patch 1->2 with patch 3->4 -> F4-SCOPE.
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if !checkArity(2) {
			u := &spec.TPatch{}
			return &spec.IRPrim{Op: "compose_patch", Args: argIRs, Type: u, Span: e.Span}, u
		}
		p1, ok1 := unwrapNoLabel(c.resolveType(argTys[0], ctx.k)).(*spec.TPatch)
		p2, ok2 := unwrapNoLabel(c.resolveType(argTys[1], ctx.k)).(*spec.TPatch)
		if !ok1 || !ok2 {
			c.addDiag(spec.NewDiag(spec.ErrType, e.Span, "compose_patch requires two Patch values, got %s and %s", argTys[0], argTys[1]))
			u := &spec.TPatch{}
			return &spec.IRPrim{Op: "compose_patch", Args: argIRs, Type: u, Span: e.Span}, u
		}
		var out *spec.TPatch
		if c.deps.Uses != nil {
			var diag *spec.Diag
			out, diag = c.deps.Uses.CheckPatchCompose(p1, p2, e.Span)
			if diag != nil {
				c.addDiag(diag)
				out = p1
			}
		} else {
			if p1.Scope != p2.Scope || p1.To != p2.From {
				c.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "cannot compose patch %s->%s with %s->%s", p1.From, p1.To, p2.From, p2.To))
				out = p1
			} else {
				out = &spec.TPatch{Scope: p1.Scope, From: p1.From, To: p2.To, Elem: p1.Elem}
			}
		}
		resTy := spec.WrapLabel(out, combinedLbl)
		return &spec.IRPrim{Op: "compose_patch", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "alloc", "free":
		// T07-01: alloc 48, free 32, alloc 40, free 56 -> C=88, P=56, Δ=0.
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if checkArity(1) {
			if n, ok := constQtyValue(argTys[0]); ok {
				b := new(big.Int).SetUint64(n)
				delta := spec.ZeroCost()
				if name == "alloc" {
					delta.Cumulative["alloc_bytes"] = new(big.Int).Set(b)
					delta.DeltaLow["alloc_bytes"] = new(big.Int).Set(b)
					delta.DeltaHigh["alloc_bytes"] = new(big.Int).Set(b)
					delta.Peak["alloc_bytes"] = new(big.Int).Set(b)
				} else {
					neg := new(big.Int).Neg(b)
					delta.DeltaLow["alloc_bytes"] = new(big.Int).Set(neg)
					delta.DeltaHigh["alloc_bytes"] = new(big.Int).Set(neg)
					delta.Peak["alloc_bytes"] = big.NewInt(0)
				}
				ctx.cost = c.costSeq(ctx.cost, delta)
			}
		}
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRPrim{Op: name, Args: argIRs, Type: u, Span: e.Span}, u

	case "mount":
		// T07-02: 32 windows of 32 visible rows under cap 80 -> F4-BUDGET.
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if checkArity(2) {
			w, okW := constQtyValue(argTys[0])
			r, okR := constQtyValue(argTys[1])
			if okW && okR {
				if c.deps.Cost != nil {
					total, diag := c.deps.Cost.CheckMounted(w, r, c.prof, e.Span)
					if diag != nil {
						c.addDiag(diag)
					}
					c.explainCosts["mounted_occurrences"] = fmt.Sprintf("%d", total)
				} else if w*r > c.prof.MaxMountedOccurrences {
					c.addDiag(spec.NewDiag(spec.ErrBudget, e.Span, "mounted occurrences %d exceed cap %d", w*r, c.prof.MaxMountedOccurrences))
				}
			}
		}
		u := &spec.TPrim{Kind: spec.PrimUnit}
		return &spec.IRPrim{Op: "mount", Args: argIRs, Type: u, Span: e.Span}, u

	case "windowed_search":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if checkArity(4) {
			wb, ok0 := constQtyValue(argTys[0])
			ob, ok1 := constQtyValue(argTys[1])
			sb, ok2 := constQtyValue(argTys[2])
			pb, ok3 := constQtyValue(argTys[3])
			if ok0 && ok1 && ok2 && ok3 && c.deps.Cost != nil {
				if diag := c.deps.Cost.CheckWindowedSearch(wb, ob, sb, pb, e.Span); diag != nil {
					c.addDiag(diag)
				}
			}
		}
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, combinedLbl)
		return &spec.IRPrim{Op: "windowed_search", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "verify_receipt":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		if checkArity(1) {
			in := unwrapNoLabel(c.resolveType(argTys[0], ctx.k))
			if _, isDec := in.(*spec.TDecodedEvent); isDec {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "decoded recorded event cannot be used as a live receipt"))
			} else if _, isSim := in.(*spec.TSimulatedReceipt); isSim {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "simulated receipt cannot be used as a live receipt"))
			} else if _, isRef := in.(*spec.TRef); !isRef {
				c.addDiag(spec.NewDiag(spec.ErrAuth, e.Span, "verify_receipt requires a live Ref receipt, got %s", argTys[0]))
			}
		}
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, combinedLbl)
		return &spec.IRPrim{Op: "verify_receipt", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "parse":
		c.chargePrimCost(ctx, tableName, 1, e.Span)
		var okTy spec.Type = spec.NewUInt()
		if len(e.TypeArgs) >= 1 {
			if sv, ok := c.resolveStaticArg(e.TypeArgs[0], spec.Kind{Tag: spec.KindData}, ctx.k, 0); ok {
				okTy = sv.Type
			}
		}
		resTy := spec.WrapLabel(&spec.TResult{Ok: okTy, Err: builtinNominalType("DecodeFault")}, combinedLbl)
		return &spec.IRPrim{Op: "parse", Args: argIRs, Type: resTy, Span: e.Span}, resTy

	case "remember", "recalled":
		c.chargePrimCost(ctx, tableName, 0, e.Span)
		eff := spec.Effect{Kind: spec.EffRead, Index: string(ctx.circuit)}
		c.recordEffect(ctx, eff, e.Span)
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, combinedLbl)
		return &spec.IRPrim{Op: name, Args: argIRs, Effects: spec.NewEffectRow([]spec.Effect{eff}, ""), Type: resTy, Span: e.Span}, resTy
	}

	u := &spec.TPrim{Kind: spec.PrimUnit}
	return &spec.IRPrim{Op: name, Args: argIRs, Type: u, Span: e.Span}, u
}

func (c *checker) checkTallyBuiltin(op string, argIRs []spec.ExprIR, argTys []spec.Type, rawArgs []spec.Expr, ctx *checkCtx, span spec.Span) (spec.ExprIR, spec.Type) {
	c.chargePrimCost(ctx, op, 0, span)
	outLbl := ctx.pc
	for _, at := range argTys {
		_, l := spec.UnwrapLabel(at)
		outLbl = outLbl.Meet(l)
	}
	var roundA, roundB spec.ScopeID
	var hasRoundB bool
	var tallyN spec.NatExpr
	var quorumVal *uint64

	for i, at := range argTys {
		in := unwrapNoLabel(c.resolveType(at, ctx.k))
		if tl, ok := in.(*spec.TTally); ok {
			if roundA == "" {
				roundA = tl.RoundID
				tallyN = tl.N
			} else {
				roundB = tl.RoundID
				hasRoundB = true
			}
		} else if rd, ok := in.(*spec.TRound); ok && i == 0 {
			roundA = spec.ScopeID(rd.ID)
			if roundA == "" {
				roundA = rd.Mesh
			}
			tallyN = rd.N
		} else if q, ok := constQtyValue(at); ok && i == len(argTys)-1 && (op == "quorum" || op == "majority" || op == "unanimity") {
			qv := q
			quorumVal = &qv
		}
	}

	if op == "quorum" || op == "majority" || op == "unanimity" || hasRoundB {
		if c.deps.Sessions != nil {
			if d := c.deps.Sessions.CheckTallyQuorum(roundA, roundB, hasRoundB, quorumVal, span); d != nil {
				c.addDiag(d)
			}
		} else {
			if quorumVal != nil && *quorumVal == 0 {
				c.addDiag(spec.NewDiag(spec.ErrBound, span, "%s requires quorum >= 1", op))
			}
			if hasRoundB && roundA != roundB {
				c.addDiag(spec.NewDiag(spec.ErrScope, span, "tally round scopes differ: %s vs %s", roundA, roundB))
			}
		}
	}

	var resTy spec.Type
	switch op {
	case "tally":
		resTy = spec.WrapLabel(&spec.TTally{RoundID: roundA, N: tallyN}, outLbl)
	case "count":
		resTy = spec.WrapLabel(spec.NewRange(spec.NatConst(0), tallyN), outLbl)
	default:
		resTy = spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, outLbl)
	}
	return &spec.IRPrim{Op: op, Args: argIRs, Type: resTy, Span: span}, resTy
}

func (c *checker) lineNominalType() *spec.TNominal {
	if def, ok := c.typeDefs["Line"]; ok && def.Opaque {
		return &spec.TNominal{
			ID:      def.ID,
			Opaque:  true,
			Derives: clonePredMap(def.Derives),
			Use:     opaqueUseFromDerives(def.Derives),
		}
	}
	return builtinNominalType("Line")
}

func constQtyValue(t spec.Type) (uint64, bool) {
	qt, ok := unwrapNoLabel(t).(*spec.TQuantity)
	if !ok {
		return 0, false
	}
	lv, lok := qt.Low.IsConst()
	hv, hok := qt.High.IsConst()
	if lok && hok && lv.Cmp(hv) == 0 && lv.Sign() >= 0 && lv.IsUint64() {
		return lv.Uint64(), true
	}
	return 0, false
}

// evalCallArgs evaluates call arguments left-to-right, holding any moved
// affine/linear temporary in ctx.delta while later arguments evaluate so that
// a failure exit (e.g. `try parse(text)`) in a later argument sees the prior
// live temporary (Chapter 04, T04-03)!
func (c *checker) evalCallArgs(args []spec.Expr, ctx *checkCtx) ([]spec.ExprIR, []spec.Type) {
	irs := make([]spec.ExprIR, len(args))
	tys := make([]spec.Type, len(args))
	var tempOrigins []spec.OriginID

	for i, a := range args {
		ir, ty := c.synthExpr(a, ctx)
		irs[i] = ir
		tys[i] = ty
		// If this argument produced a linear/affine value, hold it as a live
		// temporary until all remaining arguments finish evaluating!
		disc := c.typeDiscipline(ty)
		if disc != spec.UseReusable && i < len(args)-1 {
			var orig spec.OriginID
			if mv, ok := ir.(*spec.IRMove); ok && mv.Origin != "" {
				orig = mv.Origin
			} else {
				orig = c.freshOrigin(fmt.Sprintf("arg%d", i))
			}
			sc, _ := typeScopeID(ty)
			ctx.delta[orig] = spec.ResourceEntry{
				Origin:     orig,
				Binding:    fmt.Sprintf("arg#%d", i),
				Type:       ty,
				Discipline: disc,
				Scope:      sc,
				Span:       a.ExprSpan(),
			}
			tempOrigins = append(tempOrigins, orig)
		}
	}

	// On normal completion of all arguments, release the temporary argument slots
	// to the callee (consuming them from caller's normal-path delta).
	for _, orig := range tempOrigins {
		delete(ctx.delta, orig)
	}
	return irs, tys
}

// checkClosureInvocationControl verifies IFC latent sinks and actor handler restrictions
// when calling a function/closure value.
func (c *checker) checkClosureInvocationControl(fn *spec.TFn, callLbl spec.Label, ctx *checkCtx, span spec.Span) {
	effPC := ctx.pc.Meet(callLbl).Meet(fn.Control.CaptureLabel)
	if fn.Control.HasLatentSink {
		// T04-08: selecting a zero-argument public-sink closure by a private bit fails F4-FLOW!
		if d := c.checkFlow(effPC, effPC, fn.Control.RequiredSink, span, "closure invocation latent sink"); d != nil {
			c.addDiag(d)
		}
		ctx.control.HasLatentSink = true
		ctx.control = mergeControlSummaries(ctx.control, fn.Control)
	}
	if fn.Control.ReadsPrevious {
		ctx.control.ReadsPrevious = true
		if c.inActorRole != "" && c.inActorMode == "threaded" {
			// T05-20: read previous through a helper in a threaded role -> F4-ROLE!
			c.addDiag(spec.NewDiag(spec.ErrRole, span, "threaded actor role %q cannot call helper reading previous", c.inActorRole))
		}
	}
	if fn.Control.SendsMessage {
		ctx.control.SendsMessage = true
		if c.inActorRole != "" {
			// T05-21: send from an actor handler through a callback -> F4-ROLE!
			c.addDiag(spec.NewDiag(spec.ErrRole, span, "actor handler %q cannot invoke callback that sends messages", c.inActorRole))
		}
	}
}

// containsCredential reports whether t is or contains a *spec.TCredential,
// expanding nominal records, choices, and opaque/alias definitions (including zero-arg wrappers).
func (c *checker) containsCredential(t spec.Type) bool {
	return containsCredentialWith(t, func(x *spec.TNominal) []spec.Type {
		var out []spec.Type
		if def, ok := c.recordDefs[x.ID.Name]; ok && def.ID == x.ID {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			for _, f := range def.Fields {
				out = append(out, sub.applyType(f.Type))
			}
		}
		if def, ok := c.choiceDefs[x.ID.Name]; ok && def.ID == x.ID {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			for _, v := range def.Variants {
				for _, f := range v.Fields {
					out = append(out, sub.applyType(f.Type))
				}
			}
		}
		if def, ok := c.typeDefs[x.ID.Name]; ok && def.ID == x.ID && def.Body != nil {
			sub := newSubstMap()
			for i, p := range def.Params {
				if i < len(x.Args) {
					sub.bind(p.Name, x.Args[i])
				}
			}
			out = append(out, sub.applyType(def.Body))
		}
		return out
	})
}
