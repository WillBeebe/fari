// Package core implements Package B of the Fari 4 compiler pipeline
// (docs/fari4/{01-surface..09-compiler}.md): declaration kind checking,
// transparent alias normalization, nominal and opaque lineage, row and effect
// unification, safe subtyping, GADT refinement, existentials, flow-sensitive
// refinement, ownership/IFC/effect/protocol/actor checking, ANF elaboration to
// spec.ModuleIR, and independent inference-free kernel Recheck.
package core

import "github.com/WillBeebe/fari/wire/fari4/spec"

// Check performs full kind checking, type checking, flow-sensitive refinement,
// resource/effect/IFC/session checking, recursion/cost verification, and ANF
// elaboration from a parsed surface AST into an explicit spec.ModuleIR.
// Diagnostics are returned deterministically sorted by source span.
func Check(file *spec.File, deps spec.CheckerDeps, prof spec.Profile) (*spec.ModuleIR, spec.DiagList) {
	return CheckWithImportedRefrains(file, deps, prof, nil)
}

// CheckWithImportedRefrains checks a resolved file against the public signatures read
// by the module loader. No implementation bodies enter the caller's scope.
func CheckWithImportedRefrains(file *spec.File, deps spec.CheckerDeps, prof spec.Profile, imports []spec.RefrainIR) (*spec.ModuleIR, spec.DiagList) {
	c := newChecker(file, deps, prof)
	if file == nil {
		c.addDiag(spec.NewDiag(spec.ErrSyntax, spec.Span{}, "nil source file"))
		c.diags.Sort()
		return nil, c.diags
	}
	c.imports = imports
	for _, rf := range imports {
		c.refrainSigs[rf.Name] = &refrainSig{Name: rf.Name, Args: rf.Args, Ret: rf.Ret, Effects: rf.Effects, IsDecision: rf.IsDecision, Span: rf.Span}
	}
	c.checkFile()
	c.diags.Sort()
	return c.mod, c.diags
}

// Recheck independently verifies an explicit ANF spec.ModuleIR with inference
// completely disabled. It rejects any unsolved TMeta (F4-INFER), verifies all
// embedded ProofCerts via deps.Bounds.VerifyProof (F4-PROOF), checks all types,
// linear/affine uses, effects, scopes, exits, primitive work table entries,
// and target admission, and populates Interface, ExplainReport, and AdmissionReport.
func Recheck(mod *spec.ModuleIR, deps spec.CheckerDeps, prof spec.Profile) spec.DiagList {
	return RecheckWithImports(mod, deps, prof, nil)
}

// RecheckWithImports replays argument, effect and resource checks against
// the resolved declarations, independent of the elaborator's symbol tables.
func RecheckWithImports(mod *spec.ModuleIR, deps spec.CheckerDeps, prof spec.Profile, imports []spec.RefrainIR) spec.DiagList {
	r := newRechecker(mod, deps, prof)
	if mod == nil {
		r.addDiag(spec.NewDiag(spec.ErrProof, spec.Span{}, "nil ModuleIR"))
		r.diags.Sort()
		return r.diags
	}
	r.addImports(imports)
	r.recheckModule()
	r.diags.Sort()
	return r.diags
}

func (r *rechecker) addImports(imports []spec.RefrainIR) {
	if len(imports) == 0 {
		return
	}
	r.importCosts = make(map[string]spec.CostSummary, len(imports))
	for _, rf := range imports {
		r.refrainByName[rf.Name] = rf
		r.refrainControl[rf.Name] = rf.Control
		r.importCosts[rf.Name] = rf.Cost
	}
}

// effectiveProfile normalizes zero numeric ceilings from prof using Chapter 09
// defaults while preserving prof.Primitives untouched so missing primitive
// work-table entries are faithfully rejected.
func effectiveProfile(prof spec.Profile) spec.Profile {
	out := prof
	if out.Name == "" {
		out.Name = "reference-v1"
	}
	if out.Target == "" {
		out.Target = spec.TargetCheck
	}
	if out.MaxTypeNesting <= 0 {
		out.MaxTypeNesting = spec.DefaultMaxTypeNesting
	}
	if out.MaxStaticBinders <= 0 {
		out.MaxStaticBinders = spec.DefaultMaxStaticBinders
	}
	if out.MaxOpenRowTails <= 0 {
		out.MaxOpenRowTails = spec.DefaultMaxOpenRowTails
	}
	if out.MaxTypeNodes <= 0 {
		out.MaxTypeNodes = spec.DefaultMaxTypeNodes
	}
	if out.MaxClosedInstances <= 0 {
		out.MaxClosedInstances = spec.DefaultMaxClosedInstances
	}
	if out.MaxCoeffBits <= 0 {
		out.MaxCoeffBits = spec.DefaultMaxCoeffBits
	}
	if out.MaxConstraintsPerBody <= 0 {
		out.MaxConstraintsPerBody = spec.DefaultMaxConstraintsPerBody
	}
	if out.MaxProofStepsAndSplits <= 0 {
		out.MaxProofStepsAndSplits = spec.DefaultMaxProofStepsAndSplits
	}
	if out.MaxFiniteEnum <= 0 {
		out.MaxFiniteEnum = spec.DefaultMaxFiniteEnum
	}
	if out.MaxExpandedSteps == 0 {
		out.MaxExpandedSteps = spec.DefaultMaxExpandedSteps
	}
	if out.MaxMountedOccurrences == 0 {
		out.MaxMountedOccurrences = spec.DefaultMaxMountedReference
	}
	if out.Wire.FrameSymbols == 0 {
		out.Wire = spec.DefaultProfile().Wire
	}
	return out
}
