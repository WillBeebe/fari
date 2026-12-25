package core

import (
	"fmt"
	"math"
	"math/big"
	"math/bits"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// checkFrameStmt checks a base Fari 9-act conversation turn (Chapter 05, T05-01..T05-18),
// enforcing frame/stream wire limits, normal citations, peer constraints, affine
// Answer<C,I,Peer> rights, linear Tail<C,S,I,N> streams, and IFC labels.
func (c *checker) checkFrameStmt(s *spec.FrameStmt, ctx *checkCtx) spec.ExprIR {
	frameCap := uint64(c.prof.Wire.FrameSymbols)
	streamCap := uint64(c.prof.Wire.StreamSymbols)

	// Record send<C> effect.
	c.recordEffect(ctx, spec.Effect{Kind: spec.EffSend, Index: string(ctx.circuit)}, s.Span)
	c.chargePrimCost(ctx, s.Kind, 0, s.Span)
	ctx.control.SendsMessage = true

	// Actor handler prohibition (T05-21).
	if c.inActorRole != "" {
		c.addDiag(spec.NewDiag(
			spec.ErrRole,
			s.Span,
			"actor handler %q cannot perform frame send <%s>",
			c.inActorRole, s.Kind,
		))
	}

	// Determine incoming payload IR, symbol length bounds [minLen, maxLen], and label.
	var payloadIR spec.ExprIR
	var minLen, maxLen uint64
	bounded := true
	payloadLbl := spec.PublicLabel()

	if len(s.Glyphs) > 0 {
		minLen = uint64(len(s.Glyphs))
		maxLen = uint64(len(s.Glyphs))
		alp := 16
		for _, g := range s.Glyphs {
			if g >= 16 {
				alp = 64
			}
		}
		gTy := &spec.TSeq{
			Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: alp},
			Low:  spec.NatConst(minLen),
			High: spec.NatConst(maxLen),
		}
		payloadIR = &spec.IRConst{
			Kind:   spec.ConstGlyphWord,
			Glyphs: append([]uint16(nil), s.Glyphs...),
			Type:   gTy,
			Span:   s.Span,
		}
	} else if s.Payload != nil {
		// Check if payload is $part (provisional incomplete part -> F4-PROTOCOL T05-12).
		if id, ok := s.Payload.(*spec.IdentExpr); ok && id.Prefix == '$' {
			if b, okB := ctx.gamma[id.Name]; okB {
				if b.IsPart {
					c.addDiag(spec.NewDiag(
						spec.ErrProtocol,
						id.Span,
						"cannot project payload $%s from incomplete <part> receipt",
						id.Name,
					))
				} else if b.IsCancel {
					c.addDiag(spec.NewDiag(
						spec.ErrProtocol,
						id.Span,
						"cannot project payload $%s from <cancel> receipt",
						id.Name,
					))
				}
			}
		}
		var pTy spec.Type
		payloadIR, pTy = c.synthExpr(s.Payload, ctx)
		var inner spec.Type
		inner, payloadLbl = spec.UnwrapLabel(c.resolveType(pTy, ctx.k))
		minLen, maxLen, bounded = c.payloadSymbolBounds(inner, ctx.facts, frameCap, s.Span)
	}

	// IFC check: frame presence and payload are visible to Public circuit unless narrowed.
	if d := c.checkFlow(payloadLbl, ctx.pc, spec.PublicLabel(), s.Span, fmt.Sprintf("frame <%s>", s.Kind)); d != nil {
		c.addDiag(d)
	}
	ctx.control.HasLatentSink = true
	if ctx.control.RequiredSink.Kind != spec.LabelPublic {
		ctx.control.RequiredSink = spec.PublicLabel()
	}

	// Resolve optional @ref citation.
	var refBind *varBinding
	if s.Ref != "" {
		b, ok := ctx.gamma[s.Ref]
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrProtocol, s.Span, "unknown frame reference @%s", s.Ref))
		} else {
			refBind = b
			if b.RefTyp != nil && b.RefTyp.Circuit != "" && ctx.circuit != "" && b.RefTyp.Circuit != ctx.circuit {
				// T05-11: cross-circuit receipt citation -> F4-SCOPE.
				c.addDiag(spec.NewDiag(
					spec.ErrScope,
					s.Span,
					"cannot cite receipt @%s from circuit %s inside circuit %s",
					s.Ref, b.RefTyp.Circuit, ctx.circuit,
				))
			}
			// Check T06-15 if a DecodedEvent or SimulatedReceipt is somehow bound as ref.
			innerRef := unwrapNoLabel(b.Type)
			if _, isDec := innerRef.(*spec.TDecodedEvent); isDec {
				c.addDiag(spec.NewDiag(spec.ErrAuth, s.Span, "decoded recorded event @%s is not a live receipt", s.Ref))
			}
			if _, isSim := innerRef.(*spec.TSimulatedReceipt); isSim {
				c.addDiag(spec.NewDiag(spec.ErrAuth, s.Span, "simulated receipt @%s is not a live receipt", s.Ref))
			}
		}
	}

	// Check single-frame ceiling (0 <= len <= F).
	if bounded && maxLen > frameCap {
		c.addDiag(spec.NewDiag(
			spec.ErrSize,
			s.Span,
			"frame <%s> payload may require %d symbols, exceeding frame maximum %d",
			s.Kind, maxLen, frameCap,
		))
	}

	frameID := c.freshFrameID(s.Kind)
	var spentAns, newAns, spentTail, newTail spec.OriginID
	isPart := false
	isCancel := false
	resLow := minLen
	resHigh := maxLen

	checkNormalCitation := func(required bool) bool {
		if refBind == nil {
			if required {
				c.addDiag(spec.NewDiag(spec.ErrProtocol, s.Span, "<%s> requires a normal earlier citation", s.Kind))
			}
			return false
		}
		if refBind.IsPart || refBind.IsCancel {
			c.addDiag(spec.NewDiag(
				spec.ErrProtocol,
				s.Span,
				"<%s> cannot cite <%s> receipt @%s as a normal citation",
				s.Kind, refBind.RefTyp.Kind, s.Ref,
			))
			return false
		}
		return true
	}

	switch s.Kind {
	case "say", "teach":
		if minLen == 0 {
			// T05-02: say length 0 -> F4-SIZE.
			c.addDiag(spec.NewDiag(spec.ErrSize, s.Span, "<%s> requires a nonempty payload (min length 1, got %d)", s.Kind, minLen))
		}
		if s.Ref != "" {
			checkNormalCitation(false)
		}

	case "refer", "echo":
		// T05-03: echo without reference -> F4-PROTOCOL; T05-04 empty echo with ref -> admit.
		checkNormalCitation(true)

	case "which":
		if checkNormalCitation(true) && refBind.RefTyp != nil {
			// T05-06: which citing own say -> F4-PROTOCOL.
			if refBind.RefTyp.Sender == s.Sender {
				c.addDiag(spec.NewDiag(
					spec.ErrProtocol,
					s.Span,
					"<which> by %q must cite a peer's frame, not own frame @%s",
					s.Sender, s.Ref,
				))
			}
			// T05-07: which citing peer which -> F4-PROTOCOL.
			if refBind.RefTyp.Kind == "which" {
				c.addDiag(spec.NewDiag(
					spec.ErrProtocol,
					s.Span,
					"<which> cannot cite another <which> frame @%s",
					s.Ref,
				))
			}
			// Issue one affine Answer<C, frameID, peer> right for the peer!
			ansPeer := refBind.RefTyp.Sender
			ansOrig := c.freshOrigin("ans_" + frameID)
			ansTy := &spec.TAnswer{Circuit: ctx.circuit, FrameID: frameID, Peer: ansPeer}
			putMap(&ctx.delta, ansOrig, spec.ResourceEntry{
				Origin:     ansOrig,
				Binding:    "answer@" + frameID,
				Type:       ansTy,
				Discipline: spec.UseAffine,
				Scope:      ctx.circuit,
				Span:       s.Span,
			})
			putMap(&ctx.questionAns, frameID, ansOrig)
			newAns = ansOrig
			c.recordOwnership(s.Span, "bind", ansOrig, "answer@"+frameID, "affine Answer right")
		}

	case "clarify":
		if minLen == 0 {
			c.addDiag(spec.NewDiag(spec.ErrSize, s.Span, "<clarify> requires a nonempty payload"))
		}
		if checkNormalCitation(true) && refBind.RefTyp != nil {
			if refBind.RefTyp.Kind != "which" {
				c.addDiag(spec.NewDiag(
					spec.ErrProtocol,
					s.Span,
					"<clarify> must cite a peer's <which> frame, got <%s>",
					refBind.RefTyp.Kind,
				))
			} else if refBind.RefTyp.Sender == s.Sender {
				c.addDiag(spec.NewDiag(
					spec.ErrProtocol,
					s.Span,
					"<clarify> by %q must cite a peer's <which>, not own question",
					s.Sender,
				))
			} else {
				// Spend the affine Answer right keyed by the question's FrameID (T05-09, T05-10)!
				qID := refBind.RefID
				ansOrig, hasQ := ctx.questionAns[qID]
				if !hasQ {
					c.addDiag(spec.NewDiag(spec.ErrUse, s.Span, "no available Answer right for question @%s", s.Ref))
				} else {
					entry, live := ctx.delta[ansOrig]
					if !live || entry.Consumed {
						diag := spec.NewDiag(
							spec.ErrUse,
							s.Span,
							"question @%s has already been answered (Answer right spent)",
							s.Ref,
						).WithOrigin(string(ansOrig))
						if prev, okPrev := ctx.consumed[ansOrig]; okPrev && !prev.ConsumedAt.IsZero() {
							diag.WithRelated(prev.ConsumedAt, "Answer right spent here")
						}
						c.addDiag(diag)
					} else {
						entry.Consumed = true
						entry.ConsumedAt = s.Span
						entry.ConsumedMsg = "clarified"
						putMap(&ctx.consumed, ansOrig, entry)
						delete(ctx.delta, ansOrig)
						spentAns = ansOrig
						c.recordOwnership(s.Span, "spend", ansOrig, s.Ref, "Answer right spent")
					}
				}
			}
		}

	case "part":
		isPart = true
		if minLen == 0 {
			c.addDiag(spec.NewDiag(spec.ErrSize, s.Span, "<part> requires a nonempty payload"))
		}
		curTailOrig, hasOpenTail := ctx.senderTail[s.Sender]
		var prevAcc uint64
		if hasOpenTail {
			// Continuation <part>: MUST cite and spend the latest tail for this sender (T05-13)!
			if refBind == nil || !refBind.IsPart {
				c.addDiag(spec.NewDiag(
					spec.ErrProtocol,
					s.Span,
					"sender %q already has an open <part> chain and must cite its latest tail",
					s.Sender,
				))
			} else if refBind.TailOrig != curTailOrig {
				// T05-13: continuing after newer tail using earlier tail -> F4-USE!
				c.addDiag(spec.NewDiag(
					spec.ErrUse,
					s.Span,
					"stale stream tail @%s: sender %q must cite its latest open tail",
					s.Ref, s.Sender,
				).WithOrigin(string(refBind.TailOrig)))
			} else {
				entry, live := ctx.delta[curTailOrig]
				if !live || entry.Consumed {
					c.addDiag(spec.NewDiag(spec.ErrUse, s.Span, "stream tail @%s already consumed", s.Ref).
						WithOrigin(string(curTailOrig)))
				} else {
					if tl, ok := entry.Type.(*spec.TTail); ok {
						prevAcc = maxConstUint64(tl.AccLen)
					}
					entry.Consumed = true
					entry.ConsumedAt = s.Span
					entry.ConsumedMsg = "advanced by part"
					putMap(&ctx.consumed, curTailOrig, entry)
					delete(ctx.delta, curTailOrig)
					spentTail = curTailOrig
					c.recordOwnership(s.Span, "spend", curTailOrig, s.Ref, "Tail advanced")
				}
			}
		} else if s.Ref != "" {
			// First <part> may carry an optional normal citation.
			checkNormalCitation(false)
		}

		accMax, carryAcc := bits.Add64(prevAcc, maxLen, 0)
		if carryAcc != 0 || accMax > streamCap {
			c.addDiag(spec.NewDiag(
				spec.ErrSize,
				s.Span,
				"assembled stream length exceeds maximum %d symbols",
				streamCap,
			))
			if carryAcc != 0 {
				accMax = math.MaxUint64
			}
		}
		tailOrig := c.freshOrigin("tail_" + s.Sender + "_" + frameID)
		tailTy := &spec.TTail{
			Circuit: ctx.circuit,
			Sender:  s.Sender,
			FrameID: frameID,
			AccLen:  spec.NatConst(accMax),
		}
		putMap(&ctx.delta, tailOrig, spec.ResourceEntry{
			Origin:     tailOrig,
			Binding:    s.Target,
			Type:       tailTy,
			Discipline: spec.UseLinear,
			Scope:      ctx.circuit,
			Span:       s.Span,
		})
		putMap(&ctx.senderTail, s.Sender, tailOrig)
		newTail = tailOrig
		resLow = prevAcc + minLen
		resHigh = accMax
		c.recordOwnership(s.Span, "bind", tailOrig, s.Target, "linear Tail opened")

	case "end":
		curTailOrig, hasOpenTail := ctx.senderTail[s.Sender]
		var prevAcc uint64
		if !hasOpenTail {
			c.addDiag(spec.NewDiag(spec.ErrProtocol, s.Span, "<end> requires an open <part> tail for sender %q", s.Sender))
		} else if refBind == nil || !refBind.IsPart {
			c.addDiag(spec.NewDiag(spec.ErrProtocol, s.Span, "<end> must cite the latest open <part> tail for sender %q", s.Sender))
		} else if refBind.TailOrig != curTailOrig {
			c.addDiag(spec.NewDiag(
				spec.ErrUse,
				s.Span,
				"stale stream tail @%s: <end> must cite sender %q's latest tail",
				s.Ref, s.Sender,
			).WithOrigin(string(refBind.TailOrig)))
		} else {
			entry, live := ctx.delta[curTailOrig]
			if !live || entry.Consumed {
				c.addDiag(spec.NewDiag(spec.ErrUse, s.Span, "stream tail @%s already consumed", s.Ref).
					WithOrigin(string(curTailOrig)))
			} else {
				if tl, ok := entry.Type.(*spec.TTail); ok {
					prevAcc = maxConstUint64(tl.AccLen)
				}
				entry.Consumed = true
				entry.ConsumedAt = s.Span
				entry.ConsumedMsg = "ended"
				putMap(&ctx.consumed, curTailOrig, entry)
				delete(ctx.delta, curTailOrig)
				delete(ctx.senderTail, s.Sender)
				spentTail = curTailOrig
				c.recordOwnership(s.Span, "spend", curTailOrig, s.Ref, "Tail closed by end")
			}
		}
		totalMax, carryTotal := bits.Add64(prevAcc, maxLen, 0)
		// T05-15 (65536 admit) vs T05-16 (65537 -> F4-SIZE).
		if carryTotal != 0 || totalMax > streamCap {
			c.addDiag(spec.NewDiag(
				spec.ErrSize,
				s.Span,
				"assembled stream length exceeds stream limit %d symbols",
				streamCap,
			))
			if carryTotal != 0 {
				totalMax = math.MaxUint64
			}
		}
		resLow = prevAcc + minLen
		resHigh = totalMax

	case "cancel":
		isCancel = true
		// T05-14: cancel with one glyph -> F4-PROTOCOL ("must be empty").
		if maxLen > 0 {
			c.addDiag(spec.NewDiag(
				spec.ErrProtocol,
				s.Span,
				"<cancel> payload must be empty (got %d symbols)",
				maxLen,
			))
		}
		curTailOrig, hasOpenTail := ctx.senderTail[s.Sender]
		if !hasOpenTail {
			c.addDiag(spec.NewDiag(spec.ErrProtocol, s.Span, "<cancel> requires an open <part> tail for sender %q", s.Sender))
		} else if refBind == nil || !refBind.IsPart {
			c.addDiag(spec.NewDiag(spec.ErrProtocol, s.Span, "<cancel> must cite the latest open <part> tail for sender %q", s.Sender))
		} else if refBind.TailOrig != curTailOrig {
			c.addDiag(spec.NewDiag(spec.ErrUse, s.Span, "stale stream tail @%s on <cancel>", s.Ref).
				WithOrigin(string(refBind.TailOrig)))
		} else {
			entry, live := ctx.delta[curTailOrig]
			if live && !entry.Consumed {
				entry.Consumed = true
				entry.ConsumedAt = s.Span
				entry.ConsumedMsg = "cancelled"
				putMap(&ctx.consumed, curTailOrig, entry)
				delete(ctx.delta, curTailOrig)
				delete(ctx.senderTail, s.Sender)
				spentTail = curTailOrig
				c.recordOwnership(s.Span, "spend", curTailOrig, s.Ref, "Tail closed by cancel")
			}
		}
		resLow = 0
		resHigh = 0

	default:
		c.addDiag(spec.NewDiag(spec.ErrProtocol, s.Span, "unknown base frame act <%s>", s.Kind))
	}

	refTy := &spec.TRef{
		Circuit: ctx.circuit,
		FrameID: frameID,
		Sender:  s.Sender,
		Kind:    s.Kind,
		Low:     spec.NatConst(resLow),
		High:    spec.NatConst(resHigh),
	}

	// Bind receipt target in Γ so $target and @target work on subsequent lines.
	if s.Target != "" {
		b := &varBinding{
			Name:     s.Target,
			Type:     refTy,
			RefID:    frameID,
			RefTyp:   refTy,
			IsPart:   isPart,
			IsCancel: isCancel,
			TailOrig: newTail,
			Span:     s.Span,
		}
		putMap(&ctx.gamma, s.Target, b)
		putMap(&ctx.frameRefs, frameID, b)
	}

	return &spec.IRFrameSend{
		Target:   s.Target,
		Circuit:  ctx.circuit,
		Sender:   s.Sender,
		Kind:     s.Kind,
		Glyphs:   append([]uint16(nil), s.Glyphs...),
		Payload:  payloadIR,
		Ref:      s.Ref,
		FrameID:  frameID,
		SpentAns: spentAns,
		NewAns:   newAns,
		SpentTil: spentTail,
		NewTil:   newTail,
		Type:     refTy,
		Span:     s.Span,
	}
}

// payloadSymbolBounds computes conservative [min, max] symbol lengths for a
// frame payload type (Word, Tokens, Ascii, Bytes, Utf8, Ref, Quantity, Bool).
// Rejects unbounded symbolic NatExpr upper bounds and guards TBytes High*2 uint64 overflow.
func (c *checker) payloadSymbolBounds(t spec.Type, facts []spec.Constraint, frameCap uint64, span spec.Span) (uint64, uint64, bool) {
	boundPair := func(loExpr, hiExpr spec.NatExpr, mult uint64) (uint64, uint64, bool) {
		var lo uint64
		if lv, ok := loExpr.IsConst(); ok {
			if lv.Sign() < 0 || !lv.IsUint64() {
				c.addDiag(spec.NewDiag(spec.ErrSize, span, "frame payload lower bound %s overflows uint64", loExpr))
				return 0, frameCap, false
			}
			hiCarry, scaled := bits.Mul64(lv.Uint64(), mult)
			if hiCarry != 0 {
				c.addDiag(spec.NewDiag(spec.ErrSize, span, "frame payload lower bound %s*%d overflows uint64", loExpr, mult))
				return math.MaxUint64, math.MaxUint64, false
			}
			lo = scaled
		} else if c.deps.Bounds != nil {
			if _, ok1, _ := c.deps.Bounds.Prove(facts, spec.CLeq(spec.NatConst(1), loExpr), c.prof, span); ok1 {
				lo = mult
			}
		}

		if hv, ok := hiExpr.IsConst(); ok {
			if hv.Sign() < 0 || !hv.IsUint64() {
				c.addDiag(spec.NewDiag(spec.ErrSize, span, "frame payload upper bound %s overflows uint64", hiExpr))
				return lo, frameCap, false
			}
			hiCarry, scaled := bits.Mul64(hv.Uint64(), mult)
			if hiCarry != 0 {
				c.addDiag(spec.NewDiag(spec.ErrSize, span, "frame payload upper bound %s*%d overflows uint64", hiExpr, mult))
				return lo, frameCap, false
			}
			return lo, scaled, true
		}

		scaledHi := hiExpr
		if mult > 1 {
			scaledHi = hiExpr.Scale(big.NewInt(int64(mult)))
		}
		if c.deps.Bounds != nil && frameCap > 0 {
			if _, okFit, _ := c.deps.Bounds.Prove(facts, spec.CLeq(scaledHi, spec.NatConst(frameCap)), c.prof, span); okFit {
				return lo, frameCap, true
			}
		}
		c.addDiag(spec.NewDiag(
			spec.ErrSize,
			span,
			"frame payload upper bound %s is not statically bounded by frame limit %d",
			scaledHi, frameCap,
		))
		return lo, frameCap, false
	}

	switch x := t.(type) {
	case *spec.TSeq:
		return boundPair(x.Low, x.High, 1)
	case *spec.TRef:
		return boundPair(x.Low, x.High, 1)
	case *spec.TBytes:
		// Legacy two nibbles per byte (Chapter 06).
		return boundPair(x.Low, x.High, 2)
	case *spec.TPrim:
		if x.Kind == spec.PrimBool || x.Kind == spec.PrimGlyph || x.Kind == spec.PrimToken {
			return 1, 1, true
		}
	case *spec.TQuantity:
		return 1, 16, true
	}
	return 1, 1, true
}

// checkOpenTailsClosed enforces the Chapter 05 rule that all open <part> tails
// must be closed before conditional / iteration boundaries.
func (c *checker) checkOpenTailsClosed(ctx *checkCtx, where string, span spec.Span) {
	for sender, orig := range ctx.senderTail {
		if e, live := ctx.delta[orig]; live && !e.Consumed {
			c.addDiag(spec.NewDiag(
				spec.ErrUse,
				span,
				"open <part> tail for sender %q must be ended or cancelled before %s",
				sender, where,
			).WithOrigin(string(orig)))
		}
	}
}

// checkActorDecls checks all actor handlers (T05-20, T05-21) and runs mesh admission
// via deps.Sessions.CheckActorMesh (T05-22, T05-23).
func (c *checker) checkActorDecls() {
	if len(c.actorDecls) == 0 && len(c.poolDecls) == 0 {
		return
	}
	meshScope := c.freshScope("mesh")

	for _, d := range c.file.Decls {
		ad, ok := d.(*spec.ActorDecl)
		if !ok || ad == nil {
			continue
		}
		mode := ad.Mode
		if mode == "" {
			mode = "serial"
		}
		c.inActorRole = ad.Role
		c.inActorMode = mode
		for _, h := range ad.Handlers {
			k := newStaticEnv(c.protocolDefs)
			putMap(&k.scopes, meshScope, true)
			ctx := newCheckCtx(k, &spec.TPrim{Kind: spec.PrimUnit}, spec.PureEffects(), meshScope)
			ctx.control.InActorHandler = true
			if h.Arg != "" {
				c.bindVar(ctx, h.Arg, &spec.TSeq{
					Elem: &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64},
					Low:  spec.NatConst(0),
					High: spec.NatConst(uint64(c.prof.Wire.FrameSymbols)),
				}, "", h.Span)
			}
			c.checkStmtBlock(h.Body, ctx, nil)
			if mode == "threaded" && ctx.control.ReadsPrevious {
				c.addDiag(spec.NewDiag(
					spec.ErrRole,
					h.Span,
					"threaded actor role %q cannot read previous (requires serial mode)",
					ad.Role,
				))
			}
			if ctx.control.SendsMessage {
				c.addDiag(spec.NewDiag(
					spec.ErrRole,
					h.Span,
					"actor handler %q cannot send or await other actors",
					ad.Role,
				))
			}
			_, diags := c.checkDischarged(ctx.delta, nil, h.Span)
			c.addDiags(diags)
		}
		c.inActorRole = ""
		c.inActorMode = ""
	}

	if c.deps.Sessions != nil {
		req := spec.ActorMeshReq{
			Pools:          make(map[string]uint64, len(c.poolDecls)),
			PendingPerRecv: make(map[string]uint64, len(c.pendingQueue)),
			Sends:          c.actorSends,
		}
		for name, pd := range c.poolDecls {
			req.Pools[name] = pd.Threads
			if req.Span.IsZero() {
				req.Span = pd.Span
			}
		}
		for _, d := range c.file.Decls {
			if ad, ok := d.(*spec.ActorDecl); ok && ad != nil {
				cnt := ad.Count
				if cnt == 0 {
					cnt = 1
				}
				thr := ad.Threads
				if thr == 0 {
					thr = 1
				}
				req.Deployments = append(req.Deployments, spec.ActorDeploySpec{
					Name:    ad.Role,
					Count:   cnt,
					Pool:    ad.Pool,
					Threads: thr,
					Serial:  ad.Mode != "threaded",
				})
				if req.Span.IsZero() {
					req.Span = ad.Span
				}
			}
		}
		for r, q := range c.pendingQueue {
			req.PendingPerRecv[r] = q
		}
		adm, diag := c.deps.Sessions.CheckActorMesh(req, c.prof)
		if diag != nil {
			c.addDiag(diag)
		} else {
			c.explainCosts["mesh_actors"] = fmt.Sprintf("%d", adm.Actors)
			c.explainCosts["mesh_workers"] = fmt.Sprintf("%d", adm.Workers)
			c.explainCosts["mesh_tickets"] = fmt.Sprintf("%d", adm.TotalTickets)
			c.explainCosts["mesh_max_outstanding"] = fmt.Sprintf("%d", adm.MaxOutstanding)
		}
	}
}

// checkTallyExpr checks tally/count/quorum/majority/unanimity/veto expressions (T05-26..T05-29).
func (c *checker) checkTallyExpr(e *spec.TallyExpr, ctx *checkCtx) (spec.ExprIR, spec.Type) {
	c.chargePrimCost(ctx, e.Op, 0, e.Span)
	targetIR, targetTy := c.synthExpr(e.Target, ctx)
	targetInner, targetLbl := spec.UnwrapLabel(c.resolveType(targetTy, ctx.k))

	var args []spec.ExprIR
	args = append(args, targetIR)
	outLbl := targetLbl.Meet(ctx.pc)

	var roundA, roundB spec.ScopeID
	var hasRoundB bool
	var tallyN spec.NatExpr
	if tl, ok := targetInner.(*spec.TTally); ok {
		roundA = tl.RoundID
		tallyN = tl.N
	} else if rd, ok := targetInner.(*spec.TRound); ok {
		roundA = spec.ScopeID(rd.ID)
		if roundA == "" {
			roundA = rd.Mesh
		}
		tallyN = rd.N
	}

	if e.Word != nil {
		wIR, wTy := c.synthExpr(e.Word, ctx)
		args = append(args, wIR)
		_, wLbl := spec.UnwrapLabel(wTy)
		outLbl = outLbl.Meet(wLbl)
		if tl2, ok := unwrapNoLabel(wTy).(*spec.TTally); ok {
			roundB = tl2.RoundID
			hasRoundB = true
		}
	}

	var quorumVal *uint64
	if e.Quorum != nil {
		qIR, qTy := c.synthExpr(e.Quorum, ctx)
		args = append(args, qIR)
		_, qLbl := spec.UnwrapLabel(qTy)
		outLbl = outLbl.Meet(qLbl)
		if tl2, ok := unwrapNoLabel(qTy).(*spec.TTally); ok {
			roundB = tl2.RoundID
			hasRoundB = true
		} else if lit, ok := e.Quorum.(*spec.IntLitExpr); ok {
			if v, okBig := new(big.Int).SetString(lit.Raw, 10); okBig && v.IsUint64() {
				u := v.Uint64()
				quorumVal = &u
			}
		} else if qt, ok := unwrapNoLabel(qTy).(*spec.TQuantity); ok {
			if lv, okL := qt.Low.IsConst(); okL && lv.IsUint64() {
				if hv, okH := qt.High.IsConst(); okH && lv.Cmp(hv) == 0 {
					u := lv.Uint64()
					quorumVal = &u
				}
			}
		}
	}

	switch e.Op {
	case "quorum", "majority", "unanimity":
		if c.deps.Sessions != nil {
			if d := c.deps.Sessions.CheckTallyQuorum(roundA, roundB, hasRoundB, quorumVal, e.Span); d != nil {
				c.addDiag(d)
			}
		} else {
			if quorumVal != nil && *quorumVal == 0 {
				c.addDiag(spec.NewDiag(spec.ErrBound, e.Span, "%s requires literal quorum >= 1", e.Op))
			}
			if hasRoundB && roundA != roundB {
				c.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "tally round scopes differ: %s vs %s", roundA, roundB))
			}
		}
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, outLbl)
		return &spec.IRPrim{Op: e.Op, Args: args, Type: resTy, Span: e.Span}, resTy

	case "veto":
		resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, outLbl)
		return &spec.IRPrim{Op: e.Op, Args: args, Type: resTy, Span: e.Span}, resTy

	case "tally":
		resTy := spec.WrapLabel(&spec.TTally{RoundID: roundA, N: tallyN}, outLbl)
		return &spec.IRPrim{Op: "tally", Args: args, Type: resTy, Span: e.Span}, resTy

	case "count":
		if hasRoundB && roundA != roundB {
			c.addDiag(spec.NewDiag(spec.ErrScope, e.Span, "cannot combine tally count from round %s with round %s", roundA, roundB))
		}
		resTy := spec.WrapLabel(spec.NewRange(spec.NatConst(0), tallyN), outLbl)
		return &spec.IRPrim{Op: "count", Args: args, Type: resTy, Span: e.Span}, resTy
	}

	resTy := spec.WrapLabel(&spec.TPrim{Kind: spec.PrimBool}, outLbl)
	return &spec.IRPrim{Op: e.Op, Args: args, Type: resTy, Span: e.Span}, resTy
}
