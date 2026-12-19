package core

import (
	"fmt"
	"math/big"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// checkCallGraphAndAdmission runs Pass 4: builds the deterministic closed call
// graph, rejects mutual recursion and polymorphic self-recursion (F4-RECUR),
// evaluates bounded self-recursion work (EvalRecursionBound), checks cost
// admission, and checks target admission.
func (c *checker) checkCallGraphAndAdmission() {
	// 1. Populate deterministic sorted CallGraph in ModuleIR.
	names := make([]string, 0, len(c.mod.Refrains))
	refByName := make(map[string]*spec.RefrainIR, len(c.mod.Refrains))
	for i := range c.mod.Refrains {
		r := &c.mod.Refrains[i]
		names = append(names, r.Name)
		refByName[r.Name] = r
	}
	sort.Strings(names)
	for _, fn := range names {
		var targets []string
		for dst := range c.callEdges[fn] {
			targets = append(targets, dst)
		}
		sort.Strings(targets)
		c.mod.CallGraph[fn] = targets
	}

	// 2. Detect mutual recursion (cycles of length >= 2) via DFS.
	const (
		unvisited = 0
		visiting  = 1
		visited   = 2
	)
	state := map[string]int{}
	var stack []string
	var dfs func(u string)
	dfs = func(u string) {
		state[u] = visiting
		stack = append(stack, u)
		for _, v := range c.mod.CallGraph[u] {
			if v == u {
				continue // self-recursion checked separately below
			}
			if state[v] == visiting {
				// Mutual recursion cycle found!
				var span spec.Span
				if r, ok := refByName[u]; ok {
					span = r.Span
				}
				if sp, ok := c.callEdges[u][v]; ok && !sp.IsZero() {
					span = sp
				}
				c.addDiag(spec.NewDiag(
					spec.ErrRecur,
					span,
					"mutual recursion cycle detected involving %q and %q (forbidden in Fari 4)",
					u, v,
				))
				continue
			}
			if state[v] == unvisited {
				dfs(v)
			}
		}
		stack = stack[:len(stack)-1]
		state[u] = visited
	}
	for _, fn := range names {
		if state[fn] == unvisited {
			dfs(fn)
		}
	}

	// 3. Check self-recursion rules: explicit depth D, unchanged static instantiation
	// (T03-17 polymorphic recursion -> F4-RECUR), and EvalRecursionBound (T03-16).
	var totalExpanded uint64
	for i := range c.mod.Refrains {
		r := &c.mod.Refrains[i]
		if r.IsRecursive {
			if r.Depth == nil {
				c.addDiag(spec.NewDiag(
					spec.ErrRecur,
					r.Span,
					"recursive refrain %q must declare an explicit finite `depth D` bound",
					r.Name,
				))
			}
			// Check every self-call uses unchanged static instantiation (T03-17)!
			for _, sc := range c.selfCalls[r.Name] {
				if len(sc.TypeArgs) == len(r.Params) {
					for j, p := range r.Params {
						want := makeRigidStaticVal(p.Name, p.Kind)
						if !sc.TypeArgs[j].Equal(want) {
							c.addDiag(spec.NewDiag(
								spec.ErrRecur,
								sc.Span,
								"polymorphic recursion in %q: static parameter %s instantiated at %s instead of unchanged %s",
								r.Name, p.Name, sc.TypeArgs[j], p.Name,
							))
						}
					}
				}
			}
			// Evaluate recursion work bound: W(0)=fallback, W(d+1)=local + b*W(d).
			if r.Depth != nil {
				var steps uint64
				var fits bool
				if c.deps.Bounds != nil {
					steps, fits = c.deps.Bounds.EvalRecursionBound(r.LocalCost, r.Branching, *r.Depth, r.Fallback, c.prof.MaxExpandedSteps)
				} else {
					steps, fits = fallbackEvalRecursionBound(r.LocalCost, r.Branching, *r.Depth, r.Fallback, c.prof.MaxExpandedSteps)
				}
				if !fits {
					c.addDiag(spec.NewDiag(
						spec.ErrBudget,
						r.Span,
						"recursive refrain %q expanded work (%d steps) exceeds cap %d",
						r.Name, steps, c.prof.MaxExpandedSteps,
					))
				}
				r.Cost.Cumulative["steps"] = new(big.Int).SetUint64(steps)
				c.explainCosts[r.Name] = fmt.Sprintf("recursive_steps=%d (depth=%d, branching=%d, local=%d, fallback=%d)",
					steps, *r.Depth, r.Branching, r.LocalCost, r.Fallback)
				totalExpanded += steps
			}
		} else {
			if st := r.Cost.Cumulative["steps"]; st != nil && st.IsUint64() {
				totalExpanded += st.Uint64()
			}
		}

		// Cost admission via deps.Cost.CheckAdmission.
		if c.deps.Cost != nil {
			if d := c.deps.Cost.CheckAdmission(r.Cost, c.prof, r.Span); d != nil {
				c.addDiag(d)
			}
		}
	}

	// 4. Target admission check (e.g. TargetGoLibrary rejects live effects -> F4-TARGET T09-03).
	c.addDiags(checkTargetAdmission(c.mod, c.prof))

	c.mod.Proofs = c.proofs
	c.mod.Admission = spec.AdmissionReport{
		ProfileName:  c.prof.Name,
		Target:       c.prof.Target,
		Admitted:     !c.diags.HasErrors(),
		ProofsCount:  len(c.proofs),
		ProofsOK:     true,
		Rechecked:    false,
		TypeNodes:    c.typeNodes,
		Instances:    c.instances,
		ExpandedWork: totalExpanded,
	}
}

func fallbackEvalRecursionBound(localCost, branching, depth, fallback, capVal uint64) (uint64, bool) {
	w := fallback
	limit := capVal + 1
	for d := uint64(0); d < depth; d++ {
		if branching > 0 && w > limit/branching {
			return limit, false
		}
		prod := branching * w
		if prod > limit-localCost {
			return limit, false
		}
		w = localCost + prod
	}
	return w, w <= capVal
}

// finalizeReports builds mod.Interface (with digests via deps.Codecs) and mod.Explain.
func (c *checker) finalizeReports() {
	buildInterfaceAndExplain(c.mod, c.deps, c.prof, c.explainDims, c.explainEffects, c.ownershipEvents, c.coverageSums, c.explainCosts)
}

func buildInterfaceAndExplain(
	mod *spec.ModuleIR,
	deps spec.CheckerDeps,
	prof spec.Profile,
	dims map[string]string,
	inferredEff map[string]string,
	ownership []spec.OwnershipEvent,
	coverage []spec.CoverageSummary,
	costs map[string]string,
) {
	srcDigest := ""
	if mod.Source != nil {
		srcDigest = mod.Source.SHA256
	}

	exports := make([]spec.ExportedSig, 0, len(mod.Refrains))
	for _, r := range mod.Refrains {
		if !r.Export && !r.IsDecision {
			continue
		}
		binders := make([]string, len(r.Params))
		for i, b := range r.Params {
			binders[i] = fmt.Sprintf("%s:%s", b.Name, b.Kind)
		}
		constraints := make([]string, 0, len(r.Where))
		for _, w := range r.Where {
			if w.Constraint != nil {
				constraints = append(constraints, w.Constraint.String())
			} else if w.Kind == spec.PredLacks {
				constraints = append(constraints, fmt.Sprintf("lacks(%s,%s)", w.RowVar, w.Field))
			} else if w.TypeArg != nil {
				constraints = append(constraints, fmt.Sprintf("%s(%s)", w.Kind, w.TypeArg))
			}
		}
		inputs := make([]string, len(r.Args))
		var auth []string
		for i, a := range r.Args {
			inputs[i] = a.Type.String()
			if isCapabilityOrCredential(a.Type) {
				auth = append(auth, a.Type.String())
			}
		}
		costMap := map[string]string{}
		for k, v := range r.Cost.Cumulative {
			if v != nil {
				costMap["C:"+k] = v.String()
			}
		}
		for k, v := range r.Cost.Peak {
			if v != nil {
				costMap["P:"+k] = v.String()
			}
		}
		retStr := "Unit"
		if r.Ret != nil {
			retStr = r.Ret.String()
		}
		exports = append(exports, spec.ExportedSig{
			Name:        r.Name,
			IsDecision:  r.IsDecision,
			Binders:     binders,
			Constraints: constraints,
			Inputs:      inputs,
			Output:      retStr,
			Effects:     r.Effects.String(),
			Authority:   auth,
			Control:     fmt.Sprintf("capture=%s,sink=%s", r.Control.CaptureLabel, r.Control.RequiredSink),
			Cost:        costMap,
			Target:      prof.Target,
		})
	}
	sort.Slice(exports, func(i, j int) bool { return exports[i].Name < exports[j].Name })

	codecDigests := map[string]string{}
	for _, cd := range mod.CodecDescs {
		if cd.TypeName != "" && cd.Digest != "" {
			codecDigests[cd.TypeName] = cd.Digest
		}
	}

	var typeDigests map[string]string
	var ifaceDigest string
	if deps.Codecs != nil {
		if td, err := deps.Codecs.ComputeTypeDigests(mod); err == nil {
			typeDigests = td
		}
		if id, err := deps.Codecs.ComputeInterfaceDigest(mod); err == nil {
			ifaceDigest = id
		}
	}
	if typeDigests == nil {
		typeDigests = fallbackTypeDigests(mod)
	}
	if ifaceDigest == "" {
		ifaceDigest = fallbackInterfaceDigest(mod, exports)
	}

	mod.Interface = spec.Interface{
		Module:          mod.Module,
		SourceDigest:    srcDigest,
		TypeDigests:     typeDigests,
		InterfaceDigest: ifaceDigest,
		CodecDigests:    codecDigests,
		ProfileName:     prof.Name,
		Exports:         exports,
	}

	if dims == nil && mod.Explain.Dimensions != nil {
		dims = mod.Explain.Dimensions
	}
	if inferredEff == nil && mod.Explain.InferredEffects != nil {
		inferredEff = mod.Explain.InferredEffects
	}
	if ownership == nil && mod.Explain.Ownership != nil {
		ownership = mod.Explain.Ownership
	}
	if coverage == nil && mod.Explain.CoverageSummaries != nil {
		coverage = mod.Explain.CoverageSummaries
	}
	if costs == nil && mod.Explain.CostContributors != nil {
		costs = mod.Explain.CostContributors
	}

	mod.Explain = spec.ExplainReport{
		Module:            mod.Module,
		SourceDigest:      srcDigest,
		InterfaceDigest:   ifaceDigest,
		Dimensions:        dims,
		InferredEffects:   inferredEff,
		Ownership:         ownership,
		CoverageSummaries: coverage,
		CostContributors:  costs,
		ProofCount:        len(mod.Proofs),
	}
}

func fallbackTypeDigests(mod *spec.ModuleIR) map[string]string {
	out := map[string]string{}
	for _, td := range mod.Types {
		bodyStr := ""
		if td.Body != nil {
			bodyStr = td.Body.String()
		}
		node := spec.CList(spec.CText("type"), spec.CText(td.ID.Module), spec.CText(td.ID.Name), spec.CUint(td.ID.Lineage), spec.CText(bodyStr))
		if h, err := spec.DomainHash(spec.DomainTypes, node); err == nil {
			out[td.ID.Name] = h
		}
	}
	for _, rd := range mod.Records {
		ch := []spec.CanonNode{spec.CText("record"), spec.CText(rd.ID.Module), spec.CText(rd.ID.Name), spec.CUint(rd.ID.Lineage)}
		for _, f := range rd.Fields {
			ch = append(ch, spec.CList(spec.CText(f.Name), spec.CText(f.Type.String()), spec.CUint(uint64(f.FieldID))))
		}
		if h, err := spec.DomainHash(spec.DomainTypes, spec.CList(ch...)); err == nil {
			out[rd.ID.Name] = h
		}
	}
	for _, cd := range mod.Choices {
		ch := []spec.CanonNode{spec.CText("choice"), spec.CText(cd.ID.Module), spec.CText(cd.ID.Name), spec.CUint(cd.ID.Lineage)}
		for _, v := range cd.Variants {
			vch := []spec.CanonNode{spec.CText(v.Name), spec.CUint(uint64(v.Tag))}
			for _, f := range v.Fields {
				vch = append(vch, spec.CList(spec.CText(f.Name), spec.CText(f.Type.String())))
			}
			ch = append(ch, spec.CList(vch...))
		}
		if h, err := spec.DomainHash(spec.DomainTypes, spec.CList(ch...)); err == nil {
			out[cd.ID.Name] = h
		}
	}
	return out
}

func fallbackInterfaceDigest(mod *spec.ModuleIR, exports []spec.ExportedSig) string {
	ch := []spec.CanonNode{spec.CText("interface"), spec.CText(mod.Module)}
	for _, ex := range exports {
		ch = append(ch, spec.CList(
			spec.CText(ex.Name),
			spec.CText(strings.Join(ex.Binders, ",")),
			spec.CText(strings.Join(ex.Constraints, ",")),
			spec.CText(strings.Join(ex.Inputs, ",")),
			spec.CText(ex.Output),
			spec.CText(ex.Effects),
		))
	}
	// Also include non-exported normalized declarations so signature changes invalidate interface
	// while comment edits leave InterfaceDigest completely unchanged (T09-04)!
	for _, r := range mod.Refrains {
		if r.Export || r.IsDecision {
			continue
		}
		ins := make([]string, len(r.Args))
		for i, a := range r.Args {
			ins[i] = a.Type.String()
		}
		retStr := "Unit"
		if r.Ret != nil {
			retStr = r.Ret.String()
		}
		ch = append(ch, spec.CList(spec.CText("ref"), spec.CText(r.Name), spec.CText(strings.Join(ins, ",")), spec.CText(retStr), spec.CText(r.Effects.String())))
	}
	h, _ := spec.DomainHash(spec.DomainInterface, spec.CList(ch...))
	return h
}

// checkTargetAdmission enforces Chapter 09 target contracts (T09-03: library targets reject live effects).
func checkTargetAdmission(mod *spec.ModuleIR, prof spec.Profile) []*spec.Diag {
	var diags []*spec.Diag
	var disallowed map[spec.EffectKind]bool
	switch prof.Target {
	case spec.TargetRust:
		diags = append(diags, spec.NewDiag(spec.ErrTarget, spec.Span{}, "target %q is not supported in this edition", prof.Target))
		return diags
	case spec.TargetGoCustody:
		disallowed = map[spec.EffectKind]bool{
			spec.EffSend:      true,
			spec.EffAwait:     true,
			spec.EffSupervise: true,
			spec.EffClock:     true,
			spec.EffPresent:   true,
			spec.EffPlay:      true,
			spec.EffRecord:    true,
			spec.EffPublish:   true,
		}
	case spec.TargetGoLibrary, spec.TargetGoHTML, spec.TargetSwift, spec.TargetJS, spec.TargetPython:
		disallowed = map[spec.EffectKind]bool{
			spec.EffSend:      true,
			spec.EffAwait:     true,
			spec.EffSupervise: true,
			spec.EffClock:     true,
			spec.EffPresent:   true,
			spec.EffPlay:      true,
			spec.EffRecord:    true,
			spec.EffPublish:   true,
			spec.EffPropose:   true,
			spec.EffCommit:    true,
			spec.EffRelease:   true,
			spec.EffRead:      true,
		}
	case spec.TargetGoExec:
		disallowed = map[spec.EffectKind]bool{
			spec.EffAwait:     true,
			spec.EffSupervise: true,
			spec.EffClock:     true,
			spec.EffPresent:   true,
			spec.EffPlay:      true,
			spec.EffRecord:    true,
			spec.EffPublish:   true,
			spec.EffPropose:   true,
			spec.EffCommit:    true,
			spec.EffRelease:   true,
			spec.EffRead:      true,
		}
	case spec.TargetCheck, spec.TargetPlay, spec.TargetWeb, spec.TargetGame, spec.TargetCanvas, spec.TargetAnimation, spec.TargetCSS:
		// Known targets without additional disallowed effect filters here; still reject custody IR.
	default:
		diags = append(diags, spec.NewDiag(spec.ErrTarget, spec.Span{}, "unrecognized target %q", prof.Target))
		return diags
	}
	diags = append(diags, checkCustodyModuleAdmission(mod, prof)...)
	if len(disallowed) == 0 {
		return diags
	}
	checkRow := func(row spec.EffectRow, owner string, sp spec.Span) {
		for _, e := range row.Items {
			if disallowed[e.Kind] {
				diags = append(diags, spec.NewDiag(
					spec.ErrTarget,
					sp,
					"target %s does not permit effect %s in %s",
					prof.Target, e, owner,
				))
			}
		}
	}
	for _, r := range mod.Refrains {
		checkRow(r.Effects, r.Name, r.Span)
		walkExprEffects(r.Body, func(eff spec.EffectRow, sp spec.Span) {
			checkRow(eff, r.Name, sp)
		})
	}
	for _, tl := range mod.TopLevel {
		walkExprEffects(tl, func(eff spec.EffectRow, sp spec.Span) {
			checkRow(eff, "<top-level>", sp)
		})
	}
	return diags
}

func walkExprEffects(ir spec.ExprIR, fn func(spec.EffectRow, spec.Span)) {
	if ir == nil {
		return
	}
	switch e := ir.(type) {
	case *spec.IRLet:
		walkExprEffects(e.Value, fn)
		walkExprEffects(e.Body, fn)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			walkExprEffects(s, fn)
		}
	case *spec.IRTuple:
		for _, el := range e.Elems {
			walkExprEffects(el, fn)
		}
	case *spec.IRList:
		for _, el := range e.Elems {
			walkExprEffects(el, fn)
		}
	case *spec.IRRecord:
		for _, f := range e.Fields {
			walkExprEffects(f.Value, fn)
		}
	case *spec.IRCtor:
		for _, a := range e.Args {
			walkExprEffects(a, fn)
		}
	case *spec.IRField:
		walkExprEffects(e.Target, fn)
	case *spec.IRCase:
		for _, sc := range e.Scrutinees {
			walkExprEffects(sc, fn)
		}
		for _, arm := range e.Arms {
			walkExprEffects(arm.Guard, fn)
			walkExprEffects(arm.Body, fn)
		}
	case *spec.IRIf:
		walkExprEffects(e.Cond, fn)
		walkExprEffects(e.Then, fn)
		walkExprEffects(e.Else, fn)
	case *spec.IRApply:
		fn(e.Effects, e.Span)
		walkExprEffects(e.Callee, fn)
		for _, a := range e.Args {
			walkExprEffects(a, fn)
		}
	case *spec.IRPrim:
		fn(e.Effects, e.Span)
		for _, a := range e.Args {
			walkExprEffects(a, fn)
		}
	case *spec.IRClosure:
		fn(e.Effects, e.Span)
		walkExprEffects(e.Body, fn)
	case *spec.IRPack:
		walkExprEffects(e.Value, fn)
	case *spec.IROpen:
		walkExprEffects(e.Target, fn)
		walkExprEffects(e.Body, fn)
	case *spec.IRHandle:
		walkExprEffects(e.Body, fn)
		walkExprEffects(e.Handler, fn)
	case *spec.IREncore:
		walkExprEffects(e.Body, fn)
		walkExprEffects(e.Handler, fn)
	case *spec.IRRepeat:
		walkExprEffects(e.Body, fn)
	case *spec.IRUsing:
		walkExprEffects(e.Value, fn)
		walkExprEffects(e.Body, fn)
	case *spec.IRScope:
		walkExprEffects(e.Issuer, fn)
		walkExprEffects(e.Body, fn)
	case *spec.IRReturn:
		walkExprEffects(e.Value, fn)
	case *spec.IRFail:
		walkExprEffects(e.Message, fn)
		walkExprEffects(e.Payload, fn)
	case *spec.IRCoerce:
		walkExprEffects(e.Value, fn)
	case *spec.IRFrameSend:
		fn(spec.NewEffectRow([]spec.Effect{{Kind: spec.EffSend, Index: string(e.Circuit)}}, ""), e.Span)
		walkExprEffects(e.Payload, fn)
	case *spec.IRServe:
		walkExprEffects(e.Value, fn)
	}
}
