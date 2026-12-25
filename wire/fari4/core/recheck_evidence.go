package core

import (
	"math/big"
	"sort"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func codecKey(carrier, typeName string) string {
	return carrier + "\x00" + typeName
}

func (r *rechecker) recordExpectedCodec(desc spec.CodecDescriptor) {
	if desc.TypeName == "" {
		return
	}
	r.expectedCodecs[codecKey(desc.Carrier, desc.TypeName)] = desc
}

func encodeFamilyAndStream(e *spec.IRPrim) (family string, isStream bool) {
	family = "Packed1"
	if len(e.TypeArgs) > 0 && e.TypeArgs[0].State != "" {
		family = e.TypeArgs[0].State
	}
	if len(e.Args) >= 2 {
		if sc, ok := e.Args[1].(*spec.IRConst); ok && sc.Kind == spec.ConstString {
			if sc.Str == "stream" {
				isStream = true
			} else {
				family = sc.Str
			}
		}
	}
	return family, isStream
}

// verifyProtocolCodecs independently derives Packed1 descriptors for closed
// protocol transition payloads and rejects mismatched CodecIDs.
func (r *rechecker) verifyProtocolCodecs() {
	if r.deps.Codecs == nil {
		return
	}
	for _, p := range r.mod.Protocols {
		for _, tr := range p.Transitions {
			if tr.Payload == nil || containsStaticVars(tr.Payload) {
				continue
			}
			desc, diag := r.deps.Codecs.DerivePacked1(tr.Payload, "nibbles", tr.Span)
			if diag != nil {
				continue
			}
			r.recordExpectedCodec(desc)
			if tr.CodecID != "" && tr.CodecID != desc.Digest {
				r.proofsOK = false
				r.addDiag(spec.NewDiag(
					spec.ErrProof,
					tr.Span,
					"Recheck: protocol %s transition %s CodecID %q != derived digest %q",
					p.ID.Name, tr.Act, tr.CodecID, desc.Digest,
				))
			}
		}
	}
}

// verifyCodecDescs validates every embedded CodecDescriptor independently
// (bounds, canonicality, digest format, DerivedPacked1 match when derivable,
// and consistency with Interface.CodecDigests) before buildInterfaceAndExplain.
func (r *rechecker) verifyCodecDescs() {
	seenByKey := make(map[string]spec.CodecDescriptor, len(r.mod.CodecDescs))
	seenByTypeName := make(map[string]string, len(r.mod.CodecDescs))

	for i, cd := range r.mod.CodecDescs {
		if cd.Family == "" {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, spec.Span{}, "Recheck: CodecDescs[%d] has empty Family", i))
		}
		if cd.MinUnits > cd.MaxUnits {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				spec.Span{},
				"Recheck: CodecDescs[%d] (%s) has inverted bounds [%d, %d]",
				i, cd.TypeName, cd.MinUnits, cd.MaxUnits,
			))
		}
		if cd.Digest == "" || !isLowerHexSHA256(cd.Digest) {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				spec.Span{},
				"Recheck: CodecDescs[%d] (%s) has invalid or empty Digest %q",
				i, cd.TypeName, cd.Digest,
			))
		}
		if cd.Family == "Packed1" {
			if !cd.Canonical {
				r.proofsOK = false
				r.addDiag(spec.NewDiag(spec.ErrProof, spec.Span{}, "Recheck: CodecDescs[%d] (%s) Packed1 descriptor is not canonical", i, cd.TypeName))
			}
			if cd.Carrier != "bytes" && cd.Carrier != "nibbles" && cd.Carrier != "tokens" {
				r.proofsOK = false
				r.addDiag(spec.NewDiag(spec.ErrProof, spec.Span{}, "Recheck: CodecDescs[%d] (%s) has invalid Packed1 carrier %q", i, cd.TypeName, cd.Carrier))
			}
			want, hasWant := r.expectedCodecs[codecKey(cd.Carrier, cd.TypeName)]
			if !hasWant && r.deps.Codecs != nil {
				if ty := r.tryResolveCodecType(cd.TypeName); ty != nil {
					if d, diag := r.deps.Codecs.DerivePacked1(ty, cd.Carrier, spec.Span{}); diag == nil {
						want, hasWant = d, true
					}
				}
			}
			if hasWant {
				if cd.Digest != want.Digest {
					r.proofsOK = false
					r.addDiag(spec.NewDiag(
						spec.ErrProof,
						spec.Span{},
						"Recheck: CodecDescs[%d] (%s) digest %q != derived %q",
						i, cd.TypeName, cd.Digest, want.Digest,
					))
				}
				if cd.MinUnits != want.MinUnits || cd.MaxUnits != want.MaxUnits {
					r.proofsOK = false
					r.addDiag(spec.NewDiag(
						spec.ErrProof,
						spec.Span{},
						"Recheck: CodecDescs[%d] (%s) bounds [%d, %d] != derived [%d, %d]",
						i, cd.TypeName, cd.MinUnits, cd.MaxUnits, want.MinUnits, want.MaxUnits,
					))
				}
				if want.Version != "" && cd.Version != want.Version {
					r.proofsOK = false
					r.addDiag(spec.NewDiag(
						spec.ErrProof,
						spec.Span{},
						"Recheck: CodecDescs[%d] (%s) version %q != derived %q",
						i, cd.TypeName, cd.Version, want.Version,
					))
				}
				if !stringSlicesEqual(cd.FieldOrder, want.FieldOrder) {
					r.proofsOK = false
					r.addDiag(spec.NewDiag(
						spec.ErrProof,
						spec.Span{},
						"Recheck: CodecDescs[%d] (%s) field order %v != derived %v",
						i, cd.TypeName, cd.FieldOrder, want.FieldOrder,
					))
				}
				if !tagMapsEqual(cd.Tags, want.Tags) {
					r.proofsOK = false
					r.addDiag(spec.NewDiag(
						spec.ErrProof,
						spec.Span{},
						"Recheck: CodecDescs[%d] (%s) tags %v != derived %v",
						i, cd.TypeName, cd.Tags, want.Tags,
					))
				}
			}
		}

		key := codecKey(cd.Carrier, cd.TypeName)
		if prev, dup := seenByKey[key]; dup {
			if prev.Family != cd.Family || prev.Digest != cd.Digest || prev.MinUnits != cd.MinUnits || prev.MaxUnits != cd.MaxUnits {
				r.proofsOK = false
				r.addDiag(spec.NewDiag(spec.ErrProof, spec.Span{}, "Recheck: conflicting CodecDescs entries for %s (%s)", cd.TypeName, cd.Carrier))
			}
		} else {
			seenByKey[key] = cd
		}
		if cd.TypeName != "" && cd.Digest != "" {
			seenByTypeName[cd.TypeName] = cd.Digest
		}
	}

	if len(r.expectedCodecs) > 0 {
		keys := make([]string, 0, len(r.expectedCodecs))
		for k := range r.expectedCodecs {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if _, present := seenByKey[k]; !present {
				want := r.expectedCodecs[k]
				r.proofsOK = false
				r.addDiag(spec.NewDiag(
					spec.ErrProof,
					spec.Span{},
					"Recheck: missing CodecDescs entry for %s (%s)",
					want.TypeName, want.Carrier,
				))
			}
		}
	}

	if len(r.mod.Interface.CodecDigests) > 0 {
		ifaceKeys := make([]string, 0, len(r.mod.Interface.CodecDigests))
		for tn := range r.mod.Interface.CodecDigests {
			ifaceKeys = append(ifaceKeys, tn)
		}
		sort.Strings(ifaceKeys)
		for _, tn := range ifaceKeys {
			wantDig := r.mod.Interface.CodecDigests[tn]
			gotDig, ok := seenByTypeName[tn]
			if !ok || gotDig != wantDig {
				r.proofsOK = false
				r.addDiag(spec.NewDiag(
					spec.ErrProof,
					spec.Span{},
					"Recheck: Interface.CodecDigests[%q] = %q disagrees with CodecDescs (%q)",
					tn, wantDig, gotDig,
				))
			}
		}
		descKeys := make([]string, 0, len(seenByTypeName))
		for tn := range seenByTypeName {
			descKeys = append(descKeys, tn)
		}
		sort.Strings(descKeys)
		for _, tn := range descKeys {
			if _, ok := r.mod.Interface.CodecDigests[tn]; !ok {
				r.proofsOK = false
				r.addDiag(spec.NewDiag(
					spec.ErrProof,
					spec.Span{},
					"Recheck: CodecDescs entry %q missing from Interface.CodecDigests",
					tn,
				))
			}
		}
	}
}

func (r *rechecker) tryResolveCodecType(typeName string) spec.Type {
	switch typeName {
	case "Unit":
		return &spec.TPrim{Kind: spec.PrimUnit}
	case "Bool":
		return &spec.TPrim{Kind: spec.PrimBool}
	case "Glyph<16>":
		return &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 16}
	case "Glyph<64>":
		return &spec.TPrim{Kind: spec.PrimGlyph, Alphabet: 64}
	case "Token":
		return &spec.TPrim{Kind: spec.PrimToken}
	}
	for _, rd := range r.mod.Records {
		if len(rd.Params) == 0 && (rd.ID.String() == typeName || rd.ID.Name == typeName) {
			return &spec.TNominal{ID: rd.ID, Derives: clonePredMap(rd.Derives), Use: rd.Use}
		}
	}
	for _, ch := range r.mod.Choices {
		if len(ch.Params) == 0 && (ch.ID.String() == typeName || ch.ID.Name == typeName) {
			return &spec.TNominal{ID: ch.ID, Derives: clonePredMap(ch.Derives), Use: ch.Use}
		}
	}
	return nil
}

func isLowerHexSHA256(s string) bool {
	if len(s) != 64 {
		return false
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f')) {
			return false
		}
	}
	return true
}

func stringSlicesEqual(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func tagMapsEqual(a, b map[uint32]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, va := range a {
		if vb, ok := b[k]; !ok || va != vb {
			return false
		}
	}
	return true
}

// verifyRefrainCost independently recomputes minimum CostSummary and Depth from
// rf.Body and re-checks EvalRecursionBound for recursive refrains against rf.Cost.
func (r *rechecker) verifyRefrainCost(rf spec.RefrainIR) {
	bodyCost := r.refrainBodyCost(rf, map[string]bool{rf.Name: true})
	bodyBranching := countIRSelfCallBranching(rf.Body, rf.Name)

	if rf.Cost.Cumulative != nil {
		for _, dim := range []string{"steps", "alloc_bytes"} {
			if v := rf.Cost.Cumulative[dim]; v != nil && v.Sign() < 0 {
				r.proofsOK = false
				r.addDiag(spec.NewDiag(spec.ErrProof, rf.Span, "Recheck: refrain %q has negative Cost.Cumulative[%s]=%s", rf.Name, dim, v))
			}
		}
	}
	if rf.Cost.Depth < bodyCost.Depth {
		r.proofsOK = false
		r.addDiag(spec.NewDiag(
			spec.ErrProof,
			rf.Span,
			"Recheck: refrain %q Cost.Depth=%d is below minimum body depth %d",
			rf.Name, rf.Cost.Depth, bodyCost.Depth,
		))
	}
	if minAlloc := costBigOrZero(bodyCost.Cumulative, "alloc_bytes"); minAlloc.Sign() > 0 {
		if gotAlloc := costBigOrZero(rf.Cost.Cumulative, "alloc_bytes"); gotAlloc.Cmp(minAlloc) < 0 {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				rf.Span,
				"Recheck: refrain %q Cost.Cumulative[alloc_bytes]=%s is below minimum body cost %s",
				rf.Name, gotAlloc, minAlloc,
			))
		}
	}
	if minPeak := costBigOrZero(bodyCost.Peak, "alloc_bytes"); minPeak.Sign() > 0 {
		if gotPeak := costBigOrZero(rf.Cost.Peak, "alloc_bytes"); gotPeak.Cmp(minPeak) < 0 {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				rf.Span,
				"Recheck: refrain %q Cost.Peak[alloc_bytes]=%s is below minimum body peak %s",
				rf.Name, gotPeak, minPeak,
			))
		}
	}

	gotSteps := costBigOrZero(rf.Cost.Cumulative, "steps")
	bodySteps := costBigOrZero(bodyCost.Cumulative, "steps")

	if bodyBranching > 0 && !rf.IsRecursive {
		r.proofsOK = false
		r.addDiag(spec.NewDiag(spec.ErrProof, rf.Span, "Recheck: refrain %q is self-recursive but IsRecursive is false", rf.Name))
	}

	if rf.IsRecursive || bodyBranching > 0 {
		minLocal := uint64(1)
		if !bodySteps.IsUint64() {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, rf.Span, "Recheck: recursive refrain %q body steps %s overflow uint64", rf.Name, bodySteps))
		} else if bodySteps.Uint64() > minLocal {
			minLocal = bodySteps.Uint64()
		}
		if rf.LocalCost < minLocal {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				rf.Span,
				"Recheck: recursive refrain %q LocalCost=%d is below minimum body steps %d",
				rf.Name, rf.LocalCost, minLocal,
			))
		}
		if rf.Branching < bodyBranching {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				rf.Span,
				"Recheck: recursive refrain %q Branching=%d is below body self-call branching %d",
				rf.Name, rf.Branching, bodyBranching,
			))
		}
		if rf.Fallback < 1 {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, rf.Span, "Recheck: recursive refrain %q Fallback=%d must be >= 1", rf.Name, rf.Fallback))
		}
		if rf.Depth == nil {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(spec.ErrProof, rf.Span, "Recheck: recursive refrain %q missing explicit Depth bound", rf.Name))
			return
		}
		var steps uint64
		var fits bool
		if r.deps.Bounds != nil {
			steps, fits = r.deps.Bounds.EvalRecursionBound(rf.LocalCost, rf.Branching, *rf.Depth, rf.Fallback, r.prof.MaxExpandedSteps)
		} else {
			steps, fits = fallbackEvalRecursionBound(rf.LocalCost, rf.Branching, *rf.Depth, rf.Fallback, r.prof.MaxExpandedSteps)
		}
		wantSteps := new(big.Int).SetUint64(steps)
		if gotSteps.Cmp(wantSteps) < 0 {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				rf.Span,
				"Recheck: recursive refrain %q Cost.Cumulative[steps]=%s is below EvalRecursionBound %d (local=%d, branching=%d, depth=%d, fallback=%d)",
				rf.Name, gotSteps, steps, rf.LocalCost, rf.Branching, *rf.Depth, rf.Fallback,
			))
		} else if !fits && r.prof.MaxExpandedSteps > 0 && gotSteps.Cmp(new(big.Int).SetUint64(r.prof.MaxExpandedSteps)) <= 0 {
			r.proofsOK = false
			r.addDiag(spec.NewDiag(
				spec.ErrProof,
				rf.Span,
				"Recheck: recursive refrain %q exceeds MaxExpandedSteps %d while Cost.Cumulative[steps]=%s",
				rf.Name, r.prof.MaxExpandedSteps, gotSteps,
			))
		} else if !fits && r.deps.Cost == nil {
			r.addDiag(spec.NewDiag(
				spec.ErrBudget,
				rf.Span,
				"Recheck: recursive refrain %q expanded work (%d steps) exceeds cap %d",
				rf.Name, steps, r.prof.MaxExpandedSteps,
			))
		}
		return
	}

	if gotSteps.Cmp(bodySteps) < 0 {
		r.proofsOK = false
		r.addDiag(spec.NewDiag(
			spec.ErrProof,
			rf.Span,
			"Recheck: refrain %q Cost.Cumulative[steps]=%s is below minimum body cost %s",
			rf.Name, gotSteps, bodySteps,
		))
	}
}

func costBigOrZero(m map[string]*big.Int, k string) *big.Int {
	if m == nil || m[k] == nil {
		return big.NewInt(0)
	}
	return new(big.Int).Set(m[k])
}

func (r *rechecker) refrainBodyCost(rf spec.RefrainIR, visiting map[string]bool) spec.CostSummary {
	body := r.computeMinExprCost(rf.Body, rf.Name, visiting)
	// Apply the one-step minimum from the local work estimate to callable
	// Go library bodies too. Otherwise repeatedly composing a function with
	// no charged primitives can hide arbitrarily large fan-out at zero cost.
	if r.prof.Target == spec.TargetGoLibrary && costBigOrZero(body.Cumulative, "steps").Sign() == 0 {
		if body.Cumulative == nil {
			body.Cumulative = make(map[string]*big.Int, 1)
		}
		body.Cumulative["steps"] = big.NewInt(1)
	}
	return body
}

func (r *rechecker) computeRefrainMinCost(rf spec.RefrainIR, visiting map[string]bool) spec.CostSummary {
	// Imported contracts have no local body. Charge the entire pinned
	// summary at every call, including calls nested inside local helpers.
	if cost, imported := r.importCosts[rf.Name]; imported && rf.Body == nil {
		return cost.Clone()
	}
	// A shared helper can occur exponentially many times in a small call
	// graph. Derive its summary once per pass and charge it at every use.
	// Mutual recursion is forbidden and self calls use the bound below.
	if cost, seen := r.calleeCosts[rf.Name]; seen {
		return cost.Clone()
	}
	visiting[rf.Name] = true
	defer delete(visiting, rf.Name)
	cBody := r.refrainBodyCost(rf, visiting)
	if rf.IsRecursive && rf.Depth != nil {
		local := uint64(1)
		if st := costBigOrZero(cBody.Cumulative, "steps"); st.IsUint64() && st.Uint64() > local {
			local = st.Uint64()
		}
		if rf.LocalCost > local {
			local = rf.LocalCost
		}
		br := countIRSelfCallBranching(rf.Body, rf.Name)
		if rf.Branching > br {
			br = rf.Branching
		}
		fb := rf.Fallback
		if fb < 1 {
			fb = 1
		}
		var steps uint64
		if r.deps.Bounds != nil {
			steps, _ = r.deps.Bounds.EvalRecursionBound(local, br, *rf.Depth, fb, r.prof.MaxExpandedSteps)
		} else {
			steps, _ = fallbackEvalRecursionBound(local, br, *rf.Depth, fb, r.prof.MaxExpandedSteps)
		}
		wBig := new(big.Int).SetUint64(steps)
		if cur := costBigOrZero(cBody.Cumulative, "steps"); wBig.Cmp(cur) > 0 {
			if cBody.Cumulative == nil {
				cBody.Cumulative = make(map[string]*big.Int, 1)
			}
			cBody.Cumulative["steps"] = wBig
		}
	}
	r.calleeCosts[rf.Name] = cBody
	return cBody
}

func (r *rechecker) computeMinExprCost(ir spec.ExprIR, currentFn string, visiting map[string]bool) spec.CostSummary {
	if ir == nil {
		return spec.CostSummary{}
	}
	switch e := ir.(type) {
	case *spec.IRLet:
		return r.costSeq(r.computeMinExprCost(e.Value, currentFn, visiting), r.computeMinExprCost(e.Body, currentFn, visiting))
	case *spec.IRSeq:
		var acc spec.CostSummary
		for _, s := range e.Steps {
			acc = r.costSeq(acc, r.computeMinExprCost(s, currentFn, visiting))
		}
		return acc
	case *spec.IRTuple:
		var acc spec.CostSummary
		for _, el := range e.Elems {
			acc = r.costSeq(acc, r.computeMinExprCost(el, currentFn, visiting))
		}
		return acc
	case *spec.IRList:
		var acc spec.CostSummary
		for _, el := range e.Elems {
			acc = r.costSeq(acc, r.computeMinExprCost(el, currentFn, visiting))
		}
		return acc
	case *spec.IRRecord:
		var acc spec.CostSummary
		for _, f := range e.Fields {
			acc = r.costSeq(acc, r.computeMinExprCost(f.Value, currentFn, visiting))
		}
		return acc
	case *spec.IRCtor:
		var acc spec.CostSummary
		for _, a := range e.Args {
			acc = r.costSeq(acc, r.computeMinExprCost(a, currentFn, visiting))
		}
		return acc
	case *spec.IRField:
		return r.computeMinExprCost(e.Target, currentFn, visiting)
	case *spec.IRCoerce:
		return r.computeMinExprCost(e.Value, currentFn, visiting)
	case *spec.IRApply:
		acc := r.computeMinExprCost(e.Callee, currentFn, visiting)
		for _, a := range e.Args {
			acc = r.costSeq(acc, r.computeMinExprCost(a, currentFn, visiting))
		}
		if e.Callee == nil && e.FnName != "" && e.FnName != currentFn {
			if callee, ok := r.refrainByName[e.FnName]; ok && !visiting[e.FnName] {
				acc = r.costSeq(acc, r.computeRefrainMinCost(callee, visiting))
			}
		}
		return acc
	case *spec.IRPrim:
		if (e.Op == "and" || e.Op == "or") && len(e.Args) == 2 {
			return r.costSeq(
				r.computeMinExprCost(e.Args[0], currentFn, visiting),
				r.costBranch(spec.CostSummary{}, r.computeMinExprCost(e.Args[1], currentFn, visiting)),
			)
		}
		var acc spec.CostSummary
		for _, a := range e.Args {
			acc = r.costSeq(acc, r.computeMinExprCost(a, currentFn, visiting))
		}
		return r.costSeq(acc, r.recheckPrimCost(e))
	case *spec.IRClosure:
		// Constructing a closure does not execute its body.
		return spec.CostSummary{}
	case *spec.IRPack:
		return r.computeMinExprCost(e.Value, currentFn, visiting)
	case *spec.IROpen:
		return r.costSeq(r.computeMinExprCost(e.Target, currentFn, visiting), r.computeMinExprCost(e.Body, currentFn, visiting))
	case *spec.IRIf:
		cond := r.computeMinExprCost(e.Cond, currentFn, visiting)
		return r.costSeq(cond, r.costBranch(r.computeMinExprCost(e.Then, currentFn, visiting), r.computeMinExprCost(e.Else, currentFn, visiting)))
	case *spec.IRCase:
		var acc spec.CostSummary
		for _, sc := range e.Scrutinees {
			acc = r.costSeq(acc, r.computeMinExprCost(sc, currentFn, visiting))
		}
		if len(e.Arms) == 0 {
			return acc
		}
		// A failed guard still spends its budget before the next arm.
		// A pattern miss skips the guard, and only one body can run.
		var arms spec.CostSummary
		for i := len(e.Arms) - 1; i >= 0; i-- {
			arm := e.Arms[i]
			body := r.computeMinExprCost(arm.Body, currentFn, visiting)
			if i == len(e.Arms)-1 {
				arms = body
			} else {
				arms = r.costBranch(body, arms)
			}
			if arm.Guard != nil {
				guard := r.computeMinExprCost(arm.Guard, currentFn, visiting)
				arms = r.costSeq(r.costBranch(spec.CostSummary{}, guard), arms)
			}
		}
		return r.costSeq(acc, arms)
	case *spec.IRHandle:
		bc := r.computeMinExprCost(e.Body, currentFn, visiting)
		hc := r.computeMinExprCost(e.Handler, currentFn, visiting)
		return r.costBranch(bc, r.costSeq(bc, hc))
	case *spec.IREncore:
		c := r.costLoop(r.computeMinExprCost(e.Body, currentFn, visiting), e.Retries+1)
		if e.Handler != nil {
			c = r.costSeq(c, r.computeMinExprCost(e.Handler, currentFn, visiting))
		}
		return c
	case *spec.IRRepeat:
		return r.costLoop(r.computeMinExprCost(e.Body, currentFn, visiting), e.Count)
	case *spec.IRUsing:
		return r.costSeq(r.computeMinExprCost(e.Value, currentFn, visiting), r.computeMinExprCost(e.Body, currentFn, visiting))
	case *spec.IRScope:
		return r.costSeq(r.computeMinExprCost(e.Issuer, currentFn, visiting), r.computeMinExprCost(e.Body, currentFn, visiting))
	case *spec.IRReturn:
		return r.computeMinExprCost(e.Value, currentFn, visiting)
	case *spec.IRFail:
		return r.costSeq(r.computeMinExprCost(e.Message, currentFn, visiting), r.computeMinExprCost(e.Payload, currentFn, visiting))
	case *spec.IRFrameSend:
		return r.costSeq(r.primTableDelta(e.Kind, 0), r.computeMinExprCost(e.Payload, currentFn, visiting))
	case *spec.IRServe:
		return r.computeMinExprCost(e.Value, currentFn, visiting)
	}
	return spec.CostSummary{}
}

func (r *rechecker) recheckPrimCost(e *spec.IRPrim) spec.CostSummary {
	// ops.go emits same_tokens (for Ref ==) and contains (for `contains` infix)
	// without calling chargePrimCost, so leave their minimum cost at 0.
	if e.Op == "same_tokens" || e.Op == "contains" {
		return spec.CostSummary{}
	}
	tableOp := canonicalPrimTableOp(e.Op)
	if tableOp == "" {
		return spec.CostSummary{}
	}
	out := r.primTableDelta(tableOp, r.primElemBound(e))
	if (e.Op == "alloc" || e.Op == "free") && len(e.Args) == 1 && e.Args[0] != nil {
		if n, ok := constQtyValue(e.Args[0].IRType()); ok {
			b := new(big.Int).SetUint64(n)
			var delta spec.CostSummary
			if e.Op == "alloc" {
				delta.Cumulative = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(b)}
				delta.DeltaLow = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(b)}
				delta.DeltaHigh = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(b)}
				delta.Peak = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(b)}
			} else {
				neg := new(big.Int).Neg(b)
				delta.DeltaLow = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(neg)}
				delta.DeltaHigh = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(neg)}
				delta.Peak = map[string]*big.Int{"alloc_bytes": big.NewInt(0)}
			}
			out = r.costSeq(out, delta)
		}
	}
	return out
}

func (r *rechecker) primElemBound(e *spec.IRPrim) uint64 {
	switch e.Op {
	case "same_source", "line", "parse_line", "contains_question",
		"decode", "decode_preserved", "reemit", "checksum", "parse":
		return 1
	case "append":
		if sq, ok := unwrapNoLabel(e.Type).(*spec.TSeq); ok {
			return maxConstUint64(sq.High)
		}
	case "map", "filter", "partition", "zip", "zip_checked":
		if len(e.Args) >= 1 && e.Args[0] != nil {
			if sq, ok := unwrapNoLabel(e.Args[0].IRType()).(*spec.TSeq); ok {
				return maxConstUint64(sq.High)
			}
		}
	case "zip_shortest":
		if len(e.Args) >= 2 && e.Args[0] != nil && e.Args[1] != nil {
			s1, ok1 := unwrapNoLabel(e.Args[0].IRType()).(*spec.TSeq)
			s2, ok2 := unwrapNoLabel(e.Args[1].IRType()).(*spec.TSeq)
			if ok1 && ok2 {
				hi := s1.High
				if v1, okA := s1.High.IsConst(); okA {
					if v2, okB := s2.High.IsConst(); okB && v2.Cmp(v1) < 0 {
						hi = s2.High
					}
				}
				return maxConstUint64(hi)
			}
		}
	case "encode":
		family, _ := encodeFamilyAndStream(e)
		if family == "Packed1" && r.deps.Codecs != nil && len(e.Args) >= 1 && e.Args[0] != nil {
			valTy := unwrapNoLabel(e.Args[0].IRType())
			if valTy != nil {
				if desc, ok := r.expectedCodecs[codecKey("nibbles", valTy.String())]; ok {
					return desc.MaxUnits
				}
				if desc, diag := r.deps.Codecs.DerivePacked1(valTy, "nibbles", e.Span); diag == nil {
					return desc.MaxUnits
				}
			}
		}
	}
	return 0
}

func (r *rechecker) primTableDelta(op string, elemBound uint64) spec.CostSummary {
	pc, ok := r.prof.PrimitiveCostOf(op)
	if !ok {
		return spec.CostSummary{}
	}
	steps := pc.Steps + pc.PerElement*elemBound
	delta := spec.CostSummary{
		Cumulative: map[string]*big.Int{"steps": new(big.Int).SetUint64(steps)},
		Depth:      1,
	}
	if pc.AllocBytes > 0 {
		b := new(big.Int).SetUint64(pc.AllocBytes)
		delta.Cumulative["alloc_bytes"] = new(big.Int).Set(b)
		delta.DeltaLow = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(b)}
		delta.DeltaHigh = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(b)}
		delta.Peak = map[string]*big.Int{"alloc_bytes": new(big.Int).Set(b)}
	}
	return delta
}

func (r *rechecker) costSeq(a, b spec.CostSummary) spec.CostSummary {
	if r.deps.Cost != nil {
		return r.deps.Cost.Seq(a, b)
	}
	if a.IsZero() {
		return b.Clone()
	}
	if b.IsZero() {
		return a.Clone()
	}
	out := a.Clone()
	if len(b.Cumulative) > 0 {
		if out.Cumulative == nil {
			out.Cumulative = make(map[string]*big.Int, len(b.Cumulative))
		}
		for k, v := range b.Cumulative {
			if out.Cumulative[k] == nil {
				out.Cumulative[k] = new(big.Int).Set(v)
			} else {
				out.Cumulative[k] = new(big.Int).Add(out.Cumulative[k], v)
			}
		}
	}
	if len(b.DeltaLow) > 0 {
		if out.DeltaLow == nil {
			out.DeltaLow = make(map[string]*big.Int, len(b.DeltaLow))
		}
		for k, v := range b.DeltaLow {
			if out.DeltaLow[k] == nil {
				out.DeltaLow[k] = new(big.Int).Set(v)
			} else {
				out.DeltaLow[k] = new(big.Int).Add(out.DeltaLow[k], v)
			}
		}
	}
	if len(b.DeltaHigh) > 0 {
		if out.DeltaHigh == nil {
			out.DeltaHigh = make(map[string]*big.Int, len(b.DeltaHigh))
		}
		for k, v := range b.DeltaHigh {
			if out.DeltaHigh[k] == nil {
				out.DeltaHigh[k] = new(big.Int).Set(v)
			} else {
				out.DeltaHigh[k] = new(big.Int).Add(out.DeltaHigh[k], v)
			}
		}
	}
	if len(b.Peak) > 0 {
		if out.Peak == nil {
			out.Peak = make(map[string]*big.Int, len(b.Peak))
		}
		for k, pb := range b.Peak {
			da := a.DeltaHigh[k]
			var cand *big.Int
			if da == nil {
				cand = new(big.Int).Set(pb)
			} else {
				cand = new(big.Int).Add(da, pb)
			}
			if out.Peak[k] == nil || cand.Cmp(out.Peak[k]) > 0 {
				out.Peak[k] = cand
			}
		}
	}
	out.Depth = a.Depth + b.Depth
	return out
}

func (r *rechecker) costBranch(a, b spec.CostSummary) spec.CostSummary {
	if r.deps.Cost != nil {
		return r.deps.Cost.Branch(a, b)
	}
	if a.IsZero() {
		return b.Clone()
	}
	if b.IsZero() {
		return a.Clone()
	}
	out := a.Clone()
	if len(b.Cumulative) > 0 {
		if out.Cumulative == nil {
			out.Cumulative = make(map[string]*big.Int, len(b.Cumulative))
		}
		for k, v := range b.Cumulative {
			if out.Cumulative[k] == nil || v.Cmp(out.Cumulative[k]) > 0 {
				out.Cumulative[k] = new(big.Int).Set(v)
			}
		}
	}
	if len(b.Peak) > 0 {
		if out.Peak == nil {
			out.Peak = make(map[string]*big.Int, len(b.Peak))
		}
		for k, v := range b.Peak {
			if out.Peak[k] == nil || v.Cmp(out.Peak[k]) > 0 {
				out.Peak[k] = new(big.Int).Set(v)
			}
		}
	}
	if b.Depth > out.Depth {
		out.Depth = b.Depth
	}
	return out
}

func (r *rechecker) costLoop(body spec.CostSummary, count uint64) spec.CostSummary {
	if r.deps.Cost != nil {
		return r.deps.Cost.Loop(body, count)
	}
	if count == 0 || body.IsZero() {
		return spec.CostSummary{}
	}
	var out spec.CostSummary
	cnt := new(big.Int).SetUint64(count)
	if len(body.Cumulative) > 0 {
		out.Cumulative = make(map[string]*big.Int, len(body.Cumulative))
		for k, v := range body.Cumulative {
			out.Cumulative[k] = new(big.Int).Mul(v, cnt)
		}
	}
	if len(body.DeltaLow) > 0 {
		out.DeltaLow = make(map[string]*big.Int, len(body.DeltaLow))
		for k, v := range body.DeltaLow {
			out.DeltaLow[k] = new(big.Int).Mul(v, cnt)
		}
	}
	if len(body.DeltaHigh) > 0 {
		out.DeltaHigh = make(map[string]*big.Int, len(body.DeltaHigh))
		for k, v := range body.DeltaHigh {
			out.DeltaHigh[k] = new(big.Int).Mul(v, cnt)
		}
	}
	if len(body.Peak) > 0 {
		out.Peak = make(map[string]*big.Int, len(body.Peak))
		for k, p := range body.Peak {
			pk := new(big.Int).Set(p)
			if dh := body.DeltaHigh[k]; dh != nil && dh.Sign() > 0 && count > 1 {
				pk.Add(pk, new(big.Int).Mul(dh, new(big.Int).SetUint64(count-1)))
			}
			out.Peak[k] = pk
		}
	}
	out.Depth = body.Depth * count
	return out
}

// countIRSelfCallBranching mirrors countSelfCallBranching in check_stmt.go.
func countIRSelfCallBranching(ir spec.ExprIR, fnName string) uint64 {
	if ir == nil || fnName == "" {
		return 0
	}
	switch e := ir.(type) {
	case *spec.IRApply:
		var n uint64
		if e.Callee == nil && e.FnName == fnName {
			n = 1
		}
		n = satAddUint64(n, countIRSelfCallBranching(e.Callee, fnName))
		for _, a := range e.Args {
			n = satAddUint64(n, countIRSelfCallBranching(a, fnName))
		}
		return n
	case *spec.IRIf:
		t := countIRSelfCallBranching(e.Then, fnName)
		el := countIRSelfCallBranching(e.Else, fnName)
		if el > t {
			t = el
		}
		return satAddUint64(countIRSelfCallBranching(e.Cond, fnName), t)
	case *spec.IRCase:
		var n uint64
		for _, sc := range e.Scrutinees {
			n = satAddUint64(n, countIRSelfCallBranching(sc, fnName))
		}
		var maxArm uint64
		for _, arm := range e.Arms {
			n = satAddUint64(n, countIRSelfCallBranching(arm.Guard, fnName))
			if a := countIRSelfCallBranching(arm.Body, fnName); a > maxArm {
				maxArm = a
			}
		}
		return satAddUint64(n, maxArm)
	case *spec.IRSeq:
		var n uint64
		for _, s := range e.Steps {
			n = satAddUint64(n, countIRSelfCallBranching(s, fnName))
		}
		return n
	case *spec.IRLet:
		return satAddUint64(countIRSelfCallBranching(e.Value, fnName), countIRSelfCallBranching(e.Body, fnName))
	case *spec.IRReturn:
		return countIRSelfCallBranching(e.Value, fnName)
	case *spec.IRRepeat:
		return satMulUint64(countIRSelfCallBranching(e.Body, fnName), e.Count)
	case *spec.IREncore:
		body := satMulUint64(countIRSelfCallBranching(e.Body, fnName), satAddUint64(e.Retries, 1))
		return satAddUint64(body, countIRSelfCallBranching(e.Handler, fnName))
	case *spec.IRHandle:
		return satAddUint64(countIRSelfCallBranching(e.Body, fnName), countIRSelfCallBranching(e.Handler, fnName))
	case *spec.IRScope:
		return satAddUint64(countIRSelfCallBranching(e.Issuer, fnName), countIRSelfCallBranching(e.Body, fnName))
	case *spec.IRUsing:
		return satAddUint64(countIRSelfCallBranching(e.Value, fnName), countIRSelfCallBranching(e.Body, fnName))
	case *spec.IROpen:
		return satAddUint64(countIRSelfCallBranching(e.Target, fnName), countIRSelfCallBranching(e.Body, fnName))
	case *spec.IRPrim:
		var n uint64
		for _, a := range e.Args {
			n = satAddUint64(n, countIRSelfCallBranching(a, fnName))
		}
		return n
	case *spec.IRTuple:
		var n uint64
		for _, el := range e.Elems {
			n = satAddUint64(n, countIRSelfCallBranching(el, fnName))
		}
		return n
	case *spec.IRList:
		var n uint64
		for _, el := range e.Elems {
			n = satAddUint64(n, countIRSelfCallBranching(el, fnName))
		}
		return n
	case *spec.IRRecord:
		var n uint64
		for _, f := range e.Fields {
			n = satAddUint64(n, countIRSelfCallBranching(f.Value, fnName))
		}
		return n
	case *spec.IRCtor:
		var n uint64
		for _, a := range e.Args {
			n = satAddUint64(n, countIRSelfCallBranching(a, fnName))
		}
		return n
	case *spec.IRField:
		return countIRSelfCallBranching(e.Target, fnName)
	case *spec.IRPack:
		return countIRSelfCallBranching(e.Value, fnName)
	case *spec.IRFail:
		return satAddUint64(countIRSelfCallBranching(e.Message, fnName), countIRSelfCallBranching(e.Payload, fnName))
	case *spec.IRFrameSend:
		return countIRSelfCallBranching(e.Payload, fnName)
	case *spec.IRServe:
		return countIRSelfCallBranching(e.Value, fnName)
	case *spec.IRCoerce:
		return countIRSelfCallBranching(e.Value, fnName)
	}
	return 0
}

func (r *rechecker) computeRefrainControls() {
	edges := map[string][]string{}
	for _, rf := range r.mod.Refrains {
		ctrl := rf.Control
		if !ctrl.HasLatentSink {
			ctrl.RequiredSink = spec.NoReadersLabel()
		}
		edgeSeen := map[string]bool{}
		collectIRDirectControl(rf.Body, &ctrl, &edges, rf.Name, edgeSeen)
		r.refrainControl[rf.Name] = ctrl
	}
	changed := true
	for changed {
		changed = false
		for _, rf := range r.mod.Refrains {
			cur := r.refrainControl[rf.Name]
			next := cur
			for _, callee := range edges[rf.Name] {
				if cc, ok := r.refrainControl[callee]; ok {
					next = mergeControlSummaries(next, cc)
				}
			}
			if !controlSummaryEqual(cur, next) {
				r.refrainControl[rf.Name] = next
				changed = true
			}
		}
	}
}

func collectIRDirectControl(ir spec.ExprIR, ctrl *spec.ControlSummary, edges *map[string][]string, caller string, edgeSeen map[string]bool) {
	if ir == nil {
		return
	}
	switch e := ir.(type) {
	case *spec.IRLet:
		collectIRDirectControl(e.Value, ctrl, edges, caller, edgeSeen)
		collectIRDirectControl(e.Body, ctrl, edges, caller, edgeSeen)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			collectIRDirectControl(s, ctrl, edges, caller, edgeSeen)
		}
	case *spec.IRTuple:
		for _, el := range e.Elems {
			collectIRDirectControl(el, ctrl, edges, caller, edgeSeen)
		}
	case *spec.IRList:
		for _, el := range e.Elems {
			collectIRDirectControl(el, ctrl, edges, caller, edgeSeen)
		}
	case *spec.IRRecord:
		for _, f := range e.Fields {
			collectIRDirectControl(f.Value, ctrl, edges, caller, edgeSeen)
		}
	case *spec.IRCtor:
		for _, a := range e.Args {
			collectIRDirectControl(a, ctrl, edges, caller, edgeSeen)
		}
	case *spec.IRField:
		collectIRDirectControl(e.Target, ctrl, edges, caller, edgeSeen)
	case *spec.IRCoerce:
		collectIRDirectControl(e.Value, ctrl, edges, caller, edgeSeen)
	case *spec.IRApply:
		collectIRDirectControl(e.Callee, ctrl, edges, caller, edgeSeen)
		for _, a := range e.Args {
			collectIRDirectControl(a, ctrl, edges, caller, edgeSeen)
		}
		if e.Callee == nil && e.FnName != "" && !edgeSeen[e.FnName] {
			edgeSeen[e.FnName] = true
			(*edges)[caller] = append((*edges)[caller], e.FnName)
		} else if e.Callee != nil {
			if fn, ok := unwrapNoLabel(e.Callee.IRType()).(*spec.TFn); ok && fn.Control.HasLatentSink {
				*ctrl = mergeControlSummaries(*ctrl, fn.Control)
			}
		}
	case *spec.IRPrim:
		for _, a := range e.Args {
			collectIRDirectControl(a, ctrl, edges, caller, edgeSeen)
		}
		switch e.Op {
		case "play_cue", "play":
			ctrl.HasLatentSink = true
			ctrl.RequiredSink = spec.PublicLabel()
		case "publish", "releaseTally":
			sink := spec.PublicLabel()
			for _, a := range e.Args {
				if a != nil {
					if pm, ok := unwrapNoLabel(a.IRType()).(*spec.TPermit); ok {
						sink = pm.Audience
						break
					}
				}
			}
			if ctrl.HasLatentSink {
				ctrl.RequiredSink = unionSinkLabels(ctrl.RequiredSink, sink)
			} else {
				ctrl.HasLatentSink = true
				ctrl.RequiredSink = sink
			}
		case "submit", "await", "all", "any":
			ctrl.SendsMessage = true
		case "previous":
			ctrl.ReadsPrevious = true
		}
	case *spec.IRPack:
		collectIRDirectControl(e.Value, ctrl, edges, caller, edgeSeen)
	case *spec.IROpen:
		collectIRDirectControl(e.Target, ctrl, edges, caller, edgeSeen)
		collectIRDirectControl(e.Body, ctrl, edges, caller, edgeSeen)
	case *spec.IRIf:
		collectIRDirectControl(e.Cond, ctrl, edges, caller, edgeSeen)
		collectIRDirectControl(e.Then, ctrl, edges, caller, edgeSeen)
		collectIRDirectControl(e.Else, ctrl, edges, caller, edgeSeen)
	case *spec.IRCase:
		for _, sc := range e.Scrutinees {
			collectIRDirectControl(sc, ctrl, edges, caller, edgeSeen)
		}
		for _, arm := range e.Arms {
			collectIRDirectControl(arm.Guard, ctrl, edges, caller, edgeSeen)
			collectIRDirectControl(arm.Body, ctrl, edges, caller, edgeSeen)
		}
	case *spec.IRHandle:
		collectIRDirectControl(e.Body, ctrl, edges, caller, edgeSeen)
		collectIRDirectControl(e.Handler, ctrl, edges, caller, edgeSeen)
	case *spec.IREncore:
		collectIRDirectControl(e.Body, ctrl, edges, caller, edgeSeen)
		collectIRDirectControl(e.Handler, ctrl, edges, caller, edgeSeen)
	case *spec.IRRepeat:
		collectIRDirectControl(e.Body, ctrl, edges, caller, edgeSeen)
	case *spec.IRUsing:
		collectIRDirectControl(e.Value, ctrl, edges, caller, edgeSeen)
		collectIRDirectControl(e.Body, ctrl, edges, caller, edgeSeen)
	case *spec.IRScope:
		collectIRDirectControl(e.Issuer, ctrl, edges, caller, edgeSeen)
		collectIRDirectControl(e.Body, ctrl, edges, caller, edgeSeen)
	case *spec.IRReturn:
		collectIRDirectControl(e.Value, ctrl, edges, caller, edgeSeen)
	case *spec.IRFail:
		collectIRDirectControl(e.Message, ctrl, edges, caller, edgeSeen)
		collectIRDirectControl(e.Payload, ctrl, edges, caller, edgeSeen)
		ctrl.HasLatentSink = true
		ctrl.RequiredSink = spec.PublicLabel()
	case *spec.IRFrameSend:
		collectIRDirectControl(e.Payload, ctrl, edges, caller, edgeSeen)
		ctrl.HasLatentSink = true
		ctrl.RequiredSink = spec.PublicLabel()
		ctrl.SendsMessage = true
	case *spec.IRServe:
		collectIRDirectControl(e.Value, ctrl, edges, caller, edgeSeen)
		ctrl.HasLatentSink = true
		ctrl.RequiredSink = spec.PublicLabel()
	case *spec.IRClosure:
		// Constructing a closure does not execute its body immediately.
	}
}
