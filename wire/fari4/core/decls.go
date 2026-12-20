package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"path"
	"sort"
	"strings"
	"sync"

	"github.com/WillBeebe/fari/wire/fari4/cost"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/uses"
)

// checkFile runs Passes 1–5 on c.file and populates c.mod.
func (c *checker) checkFile() {
	defer c.releaseAux()
	defer c.releaseImportSession()

	// Pass 1: Collect declarations and check basic caps / duplicates.
	c.collectDecls()

	// Pass 2: Kind-check declarations, normalize transparent aliases,
	// validate derives, build nominal/GADT/protocol/refrain/input definitions.
	c.checkDecls()

	// Pass 3: Type-check refrain bodies, input defaults, actor handlers,
	// and top-level statements; elaborate to explicit ANF ExprIR.
	c.checkBodies()

	// Record used imported declarations and attach referenced imported IR
	// definitions (non-exported) so inference-free Recheck remains self-contained.
	c.attachUsedImportsToModule()

	// Pass 4: Check actor mesh admission, call graph & recursion bounds,
	// cost admission, causal activation graph, and uses/sessions validation hooks,
	// then assemble Interface / ExplainReport / AdmissionReport.
	c.checkCallGraphAndAdmission()
	c.checkModuleCausalGraph()
	c.checkUsesAndSessionsHooks()
	c.mod.Admission.Admitted = !c.diags.HasErrors()
	c.finalizeReports()
}

func (c *checker) collectDecls() {
	if len(c.file.Decls) > c.prof.MaxDecls && c.prof.MaxDecls > 0 {
		c.addDiag(spec.NewDiag(
			spec.ErrLimit,
			c.file.Header,
			"declaration count %d exceeds profile cap %d",
			len(c.file.Decls), c.prof.MaxDecls,
		))
	}
	seenTypes := map[string]spec.Span{}
	seenValues := map[string]spec.Span{}
	seenImportPaths := map[string]spec.Span{}
	seenImportAliases := map[string]spec.Span{}

	if c.prof.Target == spec.TargetGoCustody && len(c.file.Stmts) > 0 {
		c.addDiag(spec.NewDiag(spec.ErrTarget, c.file.Stmts[0].StmtSpan(), "go_custody target forbids top-level statements"))
	}
	isReservedCustodyDeclType := func(name string) bool {
		if c.prof.Target != spec.TargetGoCustody {
			return false
		}
		return spec.IsReservedCustodyType(name) ||
			name == "CommitPermit" || name == "WritePermit" || name == "ReleasePermit" || name == "SendPermit"
	}

	for _, d := range c.file.Decls {
		if d == nil {
			continue
		}
		switch x := d.(type) {
		case *spec.ImportDecl:
			if strings.TrimSpace(x.Path) == "" {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "import path cannot be empty"))
				continue
			}
			if c.mod.Module != "" && x.Path == c.mod.Module {
				c.addDiag(spec.NewDiag(spec.ErrRecur, x.Span, "cyclic import: module %q cannot import itself", x.Path))
				continue
			}
			if prev, dup := seenImportPaths[x.Path]; dup {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "duplicate import %q", x.Path).
					WithRelated(prev, "previously imported here"))
				continue
			}
			seenImportPaths[x.Path] = x.Span
			if x.Alias != "" {
				if prev, dup := seenImportAliases[x.Alias]; dup {
					c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "duplicate import alias %q", x.Alias).
						WithRelated(prev, "previously bound here"))
					continue
				}
				seenImportAliases[x.Alias] = x.Span
			}
		case *spec.TypeDecl:
			if isReservedCustodyDeclType(x.Name) {
				c.addDiag(spec.NewDiag(spec.ErrAuth, x.Span, "cannot redeclare issuer-owned custody type %q", x.Name))
				continue
			}
			if prev, dup := seenTypes[x.Name]; dup {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "duplicate type declaration %q", x.Name).
					WithRelated(prev, "previously declared here"))
				continue
			}
			seenTypes[x.Name] = x.Span
			c.typeDecls[x.Name] = x
		case *spec.RecordDecl:
			if isReservedCustodyDeclType(x.Name) {
				c.addDiag(spec.NewDiag(spec.ErrAuth, x.Span, "cannot redeclare issuer-owned custody type %q as record", x.Name))
				continue
			}
			if prev, dup := seenTypes[x.Name]; dup {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "duplicate type declaration %q", x.Name).
					WithRelated(prev, "previously declared here"))
				continue
			}
			seenTypes[x.Name] = x.Span
			c.recordDecls[x.Name] = x
		case *spec.ChoiceDecl:
			if isReservedCustodyDeclType(x.Name) {
				c.addDiag(spec.NewDiag(spec.ErrAuth, x.Span, "cannot redeclare issuer-owned custody type %q as choice", x.Name))
				continue
			}
			if prev, dup := seenTypes[x.Name]; dup {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "duplicate type declaration %q", x.Name).
					WithRelated(prev, "previously declared here"))
				continue
			}
			seenTypes[x.Name] = x.Span
			c.choiceDecls[x.Name] = x
		case *spec.ProtocolDecl:
			if c.prof.Target == spec.TargetGoCustody {
				c.addDiag(spec.NewDiag(spec.ErrTarget, x.Span, "go_custody target forbids protocol declaration %q", x.Name))
				continue
			}
			if prev, dup := seenTypes[x.Name]; dup {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "duplicate protocol declaration %q", x.Name).
					WithRelated(prev, "previously declared here"))
				continue
			}
			seenTypes[x.Name] = x.Span
			c.protocolDecls[x.Name] = x
		case *spec.RefrainDecl:
			if c.prof.Target == spec.TargetGoCustody && spec.IsReservedCustodyOp(x.Name) {
				c.addDiag(spec.NewDiag(spec.ErrAuth, x.Span, "cannot redeclare reserved custody operation %q", x.Name))
				continue
			}
			if prev, dup := seenValues[x.Name]; dup {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "duplicate refrain declaration %q", x.Name).
					WithRelated(prev, "previously declared here"))
				continue
			}
			seenValues[x.Name] = x.Span
			c.refrainDecls[x.Name] = x
		case *spec.InputDecl:
			if c.prof.Target == spec.TargetGoCustody && spec.IsReservedCustodyOp(x.Name) {
				c.addDiag(spec.NewDiag(spec.ErrAuth, x.Span, "cannot redeclare reserved custody operation %q as input", x.Name))
				continue
			}
			if prev, dup := seenValues[x.Name]; dup {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "duplicate input declaration %q", x.Name).
					WithRelated(prev, "previously declared here"))
				continue
			}
			seenValues[x.Name] = x.Span
			c.inputDecls[x.Name] = x
		case *spec.PoolDecl:
			if c.prof.Target == spec.TargetGoCustody {
				c.addDiag(spec.NewDiag(spec.ErrTarget, x.Span, "go_custody target forbids actor pool declaration %q", x.Name))
				continue
			}
			c.poolDecls[x.Name] = x
		case *spec.ActorDecl:
			if c.prof.Target == spec.TargetGoCustody {
				c.addDiag(spec.NewDiag(spec.ErrTarget, x.Span, "go_custody target forbids actor declaration %q", x.Role))
				continue
			}
			c.actorDecls[x.Role] = x
		case *spec.PhrasesDecl:
			cp := append([]string(nil), x.Items...)
			c.phrases[x.Name] = cp
			c.mod.Phrases[x.Name] = cp
		}
	}
}

func (c *checker) checkDecls() {
	// Inject exported symbols from resolved acyclic imports (when invoked via CheckWithImports).
	c.injectImportedDecls()

	// Pre-register protocol shells so State<P> kind references work regardless of order.
	for _, d := range c.file.Decls {
		if pd, ok := d.(*spec.ProtocolDecl); ok && pd != nil {
			c.nextLineage++
			c.protocolDefs[pd.Name] = &spec.ProtocolDefIR{
				Export: pd.Export,
				ID:     spec.NominalID{Module: c.mod.Module, Name: pd.Name, Lineage: c.nextLineage},
				Roles:  append([]string(nil), pd.Roles...),
				Span:   pd.Span,
			}
		}
	}

	// Pre-register nominal shells for opaques, records, and choices so mutually
	// referencing nominal declarations resolve cleanly in order-independent fashion.
	for _, d := range c.file.Decls {
		switch x := d.(type) {
		case *spec.TypeDecl:
			if x == nil {
				continue
			}
			if !x.Opaque && len(x.Derives) > 0 {
				c.addDiag(spec.NewDiag(
					spec.ErrKind,
					x.Span,
					"transparent type alias %q cannot carry a derives clause",
					x.Name,
				))
			}
			params := c.resolveBinders(x.Params, x.Span)
			var lineage uint64
			if x.Opaque {
				c.nextLineage++
				lineage = c.nextLineage
			}
			c.typeDefs[x.Name] = &spec.TypeDefIR{
				Export:  x.Export,
				Opaque:  x.Opaque,
				ID:      spec.NominalID{Module: c.mod.Module, Name: x.Name, Lineage: lineage},
				Params:  params,
				Derives: map[spec.PredicateKind]bool{},
				Span:    x.Span,
			}
		case *spec.RecordDecl:
			if x == nil {
				continue
			}
			params := c.resolveBinders(x.Params, x.Span)
			c.nextLineage++
			c.recordDefs[x.Name] = &spec.RecordDefIR{
				Export:  x.Export,
				ID:      spec.NominalID{Module: c.mod.Module, Name: x.Name, Lineage: c.nextLineage},
				Params:  params,
				Derives: map[spec.PredicateKind]bool{},
				Span:    x.Span,
			}
		case *spec.ChoiceDecl:
			if x == nil {
				continue
			}
			params := c.resolveBinders(x.Params, x.Span)
			c.nextLineage++
			c.choiceDefs[x.Name] = &spec.ChoiceDefIR{
				Export:  x.Export,
				ID:      spec.NominalID{Module: c.mod.Module, Name: x.Name, Lineage: c.nextLineage},
				Params:  params,
				Derives: map[spec.PredicateKind]bool{},
				Span:    x.Span,
			}
		}
	}

	// Resolve declarations in dependency-friendly phases:
	// Phase 2a: Opaque type declarations and their derives (e.g. TaskId, Line).
	for _, d := range c.file.Decls {
		if td, ok := d.(*spec.TypeDecl); ok && td != nil && td.Opaque {
			c.resolveTypeDecl(td)
			c.validateOpaqueDerives(td)
		}
	}
	// Phase 2b: Non-GADT choices and records, computing their Data/Copy/Drop/Eq/Ord derives.
	isGADTDecl := func(cd *spec.ChoiceDecl) bool {
		for _, v := range cd.Variants {
			if v.Returns != nil {
				return true
			}
		}
		return false
	}
	for _, d := range c.file.Decls {
		switch x := d.(type) {
		case *spec.ChoiceDecl:
			if x != nil && !isGADTDecl(x) {
				c.resolveChoiceDecl(x)
				c.validateChoiceDerives(x)
			}
		case *spec.RecordDecl:
			if x != nil {
				c.resolveRecordDecl(x)
				c.validateRecordDerives(x)
			}
		}
	}
	// Phase 2c: GADT choices and transparent type aliases (which may reference Data records/choices).
	for _, d := range c.file.Decls {
		switch x := d.(type) {
		case *spec.ChoiceDecl:
			if x != nil && isGADTDecl(x) {
				c.resolveChoiceDecl(x)
				c.validateChoiceDerives(x)
			}
		case *spec.TypeDecl:
			if x != nil && !x.Opaque {
				c.resolveTypeDecl(x)
			}
		}
	}
	// Final reconciliation pass on derives & UseDiscipline for mutually referencing nominals.
	for _, d := range c.file.Decls {
		switch x := d.(type) {
		case *spec.RecordDecl:
			if x != nil {
				c.validateRecordDerives(x)
			}
		case *spec.ChoiceDecl:
			if x != nil {
				c.validateChoiceDerives(x)
			}
		}
	}

	// Reject unguarded cyclic nominal record/choice definitions with no finite inhabitants.
	c.checkNominalCycles()

	// Register collected module records/choices/types with the codec registry
	// before any DerivePacked1 calls in protocol transitions or refrain bodies (T06-09).
	registerModuleCodecs(c.deps.Codecs, c.mod)

	// Resolve protocols, inputs, and refrain signatures.
	for _, d := range c.file.Decls {
		switch x := d.(type) {
		case *spec.ProtocolDecl:
			if x != nil {
				c.resolveProtocolDecl(x)
			}
		case *spec.InputDecl:
			if x != nil {
				c.resolveInputDecl(x)
			}
		case *spec.RefrainDecl:
			if x != nil {
				c.resolveRefrainSig(x)
			}
		}
	}
}

func (c *checker) resolveBinders(bs []spec.BinderAST, declSpan spec.Span) []spec.Binder {
	if len(bs) > c.prof.MaxStaticBinders {
		c.addDiag(spec.NewDiag(
			spec.ErrLimit,
			declSpan,
			"declaration has %d static binders, exceeding profile cap %d",
			len(bs), c.prof.MaxStaticBinders,
		))
	}
	seen := map[string]spec.Span{}
	out := make([]spec.Binder, 0, len(bs))
	for _, b := range bs {
		if prev, dup := seen[b.Name]; dup {
			c.addDiag(spec.NewDiag(spec.ErrKind, b.Span, "duplicate static binder %q", b.Name).
				WithRelated(prev, "previously bound here"))
			continue
		}
		seen[b.Name] = b.Span
		k, ok := c.resolveKind(b.Kind)
		if !ok {
			k = spec.Kind{Tag: spec.KindType}
		}
		out = append(out, spec.Binder{Name: b.Name, Kind: k, Span: b.Span})
	}
	return out
}

func (c *checker) resolveKind(ka spec.KindAST) (spec.Kind, bool) {
	switch ka.Name {
	case "Type":
		return spec.Kind{Tag: spec.KindType}, true
	case "Data":
		return spec.Kind{Tag: spec.KindData}, true
	case "Nat":
		return spec.Kind{Tag: spec.KindNat}, true
	case "Dim":
		return spec.Kind{Tag: spec.KindDim}, true
	case "Row":
		return spec.Kind{Tag: spec.KindRow}, true
	case "Effects":
		return spec.Kind{Tag: spec.KindEffects}, true
	case "Label":
		return spec.Kind{Tag: spec.KindLabel}, true
	case "Scope":
		return spec.Kind{Tag: spec.KindScope}, true
	case "State":
		if ka.Protocol == "" {
			c.addDiag(spec.NewDiag(spec.ErrKind, ka.Span, "State kind requires a protocol argument: State<P>"))
			return spec.Kind{}, false
		}
		if _, ok := c.protocolDefs[ka.Protocol]; !ok {
			if _, okDecl := c.protocolDecls[ka.Protocol]; !okDecl {
				c.addDiag(spec.NewDiag(spec.ErrKind, ka.Span, "unknown protocol %q in State<%s>", ka.Protocol, ka.Protocol))
				return spec.Kind{}, false
			}
		}
		return spec.Kind{Tag: spec.KindState, Protocol: ka.Protocol}, true
	default:
		c.addDiag(spec.NewDiag(spec.ErrKind, ka.Span, "unknown kind %q", ka.Name))
		return spec.Kind{}, false
	}
}

func (c *checker) resolveTypeDecl(d *spec.TypeDecl) {
	def := c.typeDefs[d.Name]
	k := newStaticEnv(c.protocolDefs)
	for _, b := range def.Params {
		k.addBinder(b)
	}
	if !d.Opaque {
		c.aliasExpanding[d.Name] = true
		defer delete(c.aliasExpanding, d.Name)
	}
	body := c.resolveTypeExpr(d.Body, k, 0)
	def.Body = body
	c.mod.Types = append(c.mod.Types, *def)
}

func (c *checker) resolveRecordDecl(d *spec.RecordDecl) {
	def := c.recordDefs[d.Name]
	k := newStaticEnv(c.protocolDefs)
	for _, b := range def.Params {
		k.addBinder(b)
	}
	seenName := map[string]spec.Span{}
	seenID := map[uint32]spec.Span{}
	var nextID uint32
	fields := make([]spec.FieldIR, 0, len(d.Fields))
	for _, f := range d.Fields {
		if prev, dup := seenName[f.Name]; dup {
			c.addDiag(spec.NewDiag(spec.ErrRow, f.Span, "duplicate field %q in record %s", f.Name, d.Name).
				WithRelated(prev, "previously declared here"))
			continue
		}
		seenName[f.Name] = f.Span
		fid := nextID
		if f.FieldID != nil {
			fid = *f.FieldID
		}
		if prev, dup := seenID[fid]; dup {
			c.addDiag(spec.NewDiag(spec.ErrCodec, f.Span, "duplicate field ID %d in record %s", fid, d.Name).
				WithRelated(prev, "previously assigned here"))
		}
		seenID[fid] = f.Span
		if fid >= nextID {
			nextID = fid + 1
		}
		ft := c.resolveTypeExpr(f.Type, k, 0)
		fields = append(fields, spec.FieldIR{
			Name:    f.Name,
			Type:    ft,
			FieldID: fid,
			Span:    f.Span,
		})
	}
	def.Fields = fields
	c.mod.Records = append(c.mod.Records, *def)
}

func (c *checker) resolveChoiceDecl(d *spec.ChoiceDecl) {
	def := c.choiceDefs[d.Name]
	k := newStaticEnv(c.protocolDefs)
	for _, b := range def.Params {
		k.addBinder(b)
	}
	seenName := map[string]spec.Span{}
	seenTag := map[uint32]spec.Span{}
	var nextTag uint32
	variants := make([]spec.VariantIR, 0, len(d.Variants))

	for _, v := range d.Variants {
		if prev, dup := seenName[v.Name]; dup {
			c.addDiag(spec.NewDiag(spec.ErrType, v.Span, "duplicate variant %q in choice %s", v.Name, d.Name).
				WithRelated(prev, "previously declared here"))
			continue
		}
		seenName[v.Name] = v.Span
		tag := nextTag
		if v.Tag != nil {
			tag = *v.Tag
		}
		if prev, dup := seenTag[tag]; dup {
			c.addDiag(spec.NewDiag(spec.ErrCodec, v.Span, "duplicate tag %d in choice %s", tag, d.Name).
				WithRelated(prev, "previously assigned here"))
		}
		seenTag[tag] = v.Span
		if tag >= nextTag {
			nextTag = tag + 1
		}

		vk := k.clone()
		// Collect hidden existential uppercase variables in payload that are not
		// known types or declared choice binders.
		var existBinders []spec.Binder
		existSeen := map[string]bool{}
		for _, p := range v.Payload {
			c.collectHiddenExistentials(p.Type, vk, &existBinders, existSeen)
		}
		if len(existBinders) > 0 {
			def.IsGADT = true
		}

		fields := make([]spec.FieldIR, 0, len(v.Payload))
		for i, p := range v.Payload {
			fname := p.Name
			if fname == "" {
				fname = fmt.Sprintf("_%d", i)
			}
			ft := c.resolveTypeExpr(p.Type, vk, 0)
			fields = append(fields, spec.FieldIR{
				Name:    fname,
				Type:    ft,
				FieldID: uint32(i),
				Span:    p.Span,
			})
		}

		var retArgs []spec.StaticVal
		if v.Returns != nil {
			def.IsGADT = true
			retArgs = c.resolveGADTReturns(def, v.Returns, vk)
		}

		vir := spec.VariantIR{
			Name:    v.Name,
			Tag:     tag,
			Fields:  fields,
			RetArgs: retArgs,
			Exist:   existBinders,
			Span:    v.Span,
		}
		variants = append(variants, vir)
	}
	def.Variants = variants
	for i := range def.Variants {
		vptr := &def.Variants[i]
		c.ctorIndex[vptr.Name] = append(c.ctorIndex[vptr.Name], &ctorEntry{
			Choice:  def,
			Variant: vptr,
		})
	}
	c.mod.Choices = append(c.mod.Choices, *def)
}

// checkNominalCycles rejects unguarded value-level nominal cycles (records,
// opaque wrappers, or choices with no productive base case) that have no finite
// inhabitants, including cycles passing through parameterized nominal wrappers
// (e.g. Box<Loop>), opaque types, Result<A,A>, and non-empty Seq/Vec (Low >= 1).
// Well-founded recursive choices (e.g. RecTree with a Leaf base case) and
// indirection via Option/empty-Seq/Fn remain valid.
func (c *checker) checkNominalCycles() {
	productive := map[string]bool{}

	var isProdEnv func(t spec.Type, paramProd map[string]bool, active map[string]bool) bool
	isProdEnv = func(t spec.Type, paramProd map[string]bool, active map[string]bool) bool {
		t = spec.Deref(t)
		if t == nil {
			return true
		}
		switch x := t.(type) {
		case *spec.TVar:
			if v, ok := paramProd[x.Name]; ok {
				return v
			}
			return true
		case *spec.TLabeled:
			return isProdEnv(x.Inner, paramProd, active)
		case *spec.TTuple:
			for _, e := range x.Elems {
				if !isProdEnv(e, paramProd, active) {
					return false
				}
			}
			return true
		case *spec.TRecord:
			for _, f := range x.Fields {
				if !isProdEnv(f.Type, paramProd, active) {
					return false
				}
			}
			return true
		case *spec.TExists:
			return isProdEnv(x.Body, paramProd, active)
		case *spec.TSeq:
			// Sequences with a constant strictly positive lower bound (e.g. Vec<T,1>, NonEmpty<T,N>)
			// require at least one finite element inhabitant.
			if lo, ok := x.Low.IsConst(); ok && lo.Sign() > 0 {
				return isProdEnv(x.Elem, paramProd, active)
			}
			return true
		case *spec.TResult:
			return isProdEnv(x.Ok, paramProd, active) || isProdEnv(x.Err, paramProd, active)
		case *spec.TPreserved:
			return isProdEnv(x.Elem, paramProd, active)
		case *spec.TNominal:
			name := x.ID.Name
			if def, ok := c.recordDefs[name]; ok && def.ID == x.ID {
				if !productive[name] {
					return false
				}
				if len(def.Params) == 0 || len(x.Args) != len(def.Params) {
					return true
				}
				// Evaluate instantiated fields under argument productivity so Box<Loop> is caught.
				key := "rec:" + name
				if active[key] {
					return false
				}
				subEnv := make(map[string]bool, len(def.Params))
				for i, p := range def.Params {
					if p.Kind.Tag == spec.KindType || p.Kind.Tag == spec.KindData {
						subEnv[p.Name] = isProdEnv(x.Args[i].Type, paramProd, active)
					} else {
						subEnv[p.Name] = true
					}
				}
				active[key] = true
				defer delete(active, key)
				for _, f := range def.Fields {
					if !isProdEnv(f.Type, subEnv, active) {
						return false
					}
				}
				return true
			}
			if def, ok := c.choiceDefs[name]; ok && def.ID == x.ID {
				if !productive[name] {
					return false
				}
				if len(def.Params) == 0 || len(x.Args) != len(def.Params) || len(def.Variants) == 0 {
					return true
				}
				key := "choice:" + name
				if active[key] {
					return false
				}
				subEnv := make(map[string]bool, len(def.Params))
				for i, p := range def.Params {
					if p.Kind.Tag == spec.KindType || p.Kind.Tag == spec.KindData {
						subEnv[p.Name] = isProdEnv(x.Args[i].Type, paramProd, active)
					} else {
						subEnv[p.Name] = true
					}
				}
				active[key] = true
				defer delete(active, key)
				for _, v := range def.Variants {
					vOk := true
					for _, f := range v.Fields {
						if !isProdEnv(f.Type, subEnv, active) {
							vOk = false
							break
						}
					}
					if vOk {
						return true
					}
				}
				return false
			}
			if def, ok := c.typeDefs[name]; ok && def.Opaque && def.ID == x.ID {
				if !productive[name] {
					return false
				}
				if len(def.Params) == 0 || len(x.Args) != len(def.Params) {
					return true
				}
				key := "opaque:" + name
				if active[key] {
					return false
				}
				subEnv := make(map[string]bool, len(def.Params))
				for i, p := range def.Params {
					if p.Kind.Tag == spec.KindType || p.Kind.Tag == spec.KindData {
						subEnv[p.Name] = isProdEnv(x.Args[i].Type, paramProd, active)
					} else {
						subEnv[p.Name] = true
					}
				}
				active[key] = true
				defer delete(active, key)
				return isProdEnv(def.Body, subEnv, active)
			}
			return true
		default:
			return true
		}
	}

	changed := true
	for changed {
		changed = false
		for name, def := range c.typeDefs {
			if !def.Opaque || productive[name] {
				continue
			}
			if isProdEnv(def.Body, nil, map[string]bool{"opaque:" + name: true}) {
				productive[name] = true
				changed = true
			}
		}
		for name, def := range c.recordDefs {
			if productive[name] {
				continue
			}
			okAll := true
			for _, f := range def.Fields {
				if !isProdEnv(f.Type, nil, map[string]bool{"rec:" + name: true}) {
					okAll = false
					break
				}
			}
			if okAll {
				productive[name] = true
				changed = true
			}
		}
		for name, def := range c.choiceDefs {
			if productive[name] {
				continue
			}
			if len(def.Variants) == 0 {
				productive[name] = true
				changed = true
				continue
			}
			anyProd := false
			for _, v := range def.Variants {
				vOk := true
				for _, f := range v.Fields {
					if !isProdEnv(f.Type, nil, map[string]bool{"choice:" + name: true}) {
						vOk = false
						break
					}
				}
				if vOk {
					anyProd = true
					break
				}
			}
			if anyProd {
				productive[name] = true
				changed = true
			}
		}
	}

	// Report non-productive cyclic definitions in deterministic declaration order.
	for _, d := range c.file.Decls {
		switch x := d.(type) {
		case *spec.TypeDecl:
			if x != nil && x.Opaque && !productive[x.Name] {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "cyclic opaque type %q has no finite value representation", x.Name))
			}
		case *spec.RecordDecl:
			if x != nil && !productive[x.Name] {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "cyclic nominal record %q has no finite value representation", x.Name))
			}
		case *spec.ChoiceDecl:
			if x != nil && !productive[x.Name] {
				c.addDiag(spec.NewDiag(spec.ErrType, x.Span, "cyclic nominal choice %q has no productive base variant", x.Name))
			}
		}
	}
}

func (c *checker) collectHiddenExistentials(te spec.TypeExpr, vk *staticEnv, out *[]spec.Binder, seen map[string]bool) {
	if te == nil {
		return
	}
	switch x := te.(type) {
	case *spec.NamedTypeExpr:
		if x.Module == "" && len(x.Args) == 0 && !c.isKnownTypeName(x.Name, vk) && !seen[x.Name] {
			seen[x.Name] = true
			b := spec.Binder{Name: x.Name, Kind: spec.Kind{Tag: spec.KindType}, Span: x.Span}
			vk.addBinder(b)
			*out = append(*out, b)
		}
		for _, a := range x.Args {
			if a.Type != nil {
				c.collectHiddenExistentials(a.Type, vk, out, seen)
			}
		}
	case *spec.TupleTypeExpr:
		for _, e := range x.Elems {
			c.collectHiddenExistentials(e, vk, out, seen)
		}
	case *spec.RecordTypeExpr:
		for _, f := range x.Fields {
			c.collectHiddenExistentials(f.Type, vk, out, seen)
		}
	case *spec.FnTypeExpr:
		for _, p := range x.Params {
			c.collectHiddenExistentials(p, vk, out, seen)
		}
		c.collectHiddenExistentials(x.Ret, vk, out, seen)
	case *spec.LabeledTypeExpr:
		c.collectHiddenExistentials(x.Inner, vk, out, seen)
	case *spec.ExistsTypeExpr:
		sub := vk.clone()
		if kd, ok := c.resolveKind(x.Binder.Kind); ok {
			sub.addBinder(spec.Binder{Name: x.Binder.Name, Kind: kd, Span: x.Binder.Span})
		}
		c.collectHiddenExistentials(x.Body, sub, out, seen)
	}
}

func (c *checker) isKnownTypeName(name string, k *staticEnv) bool {
	if _, ok := k.lookupVar(name); ok {
		return true
	}
	if _, ok := c.typeDecls[name]; ok {
		return true
	}
	if _, ok := c.recordDecls[name]; ok {
		return true
	}
	if _, ok := c.choiceDecls[name]; ok {
		return true
	}
	if _, ok := c.protocolDecls[name]; ok {
		return true
	}
	switch name {
	case "Unit", "Never", "Bool", "Token", "Glyph", "UInt", "Range", "Percent", "Share",
		"Quantity", "Fin", "Seq", "Vec", "Window", "NonEmpty", "Bytes", "Ascii", "Utf8",
		"Text", "Word", "Tokens", "Option", "Result", "Index", "Set", "Tree", "Instant",
		"Ref", "Answer", "Tail", "Endpoint", "Actor", "Ticket", "Round", "Reply", "Tally",
		"WritePermit", "CommitPermit", "SendPermit", "ReleasePermit", "Writer", "Owner",
		"Start", "Proposal", "Head", "Credential", "Reservation", "Snapshot", "Patch",
		"Event", "SourceScore", "Performance", "PayloadScore", "Mix", "PCM", "Codec",
		"Preserved", "DecodedEvent", "SimulatedReceipt", "RangeError", "DecodeFault",
		"CommitError", "Refusal", "Lesson", "CaptureDecision", "VerifiedEvent",
		"Written", "Interrupted", "Sealed", "Partial", "Line", "One", "Public", "NoReaders":
		return true
	}
	return false
}

func (c *checker) resolveGADTReturns(choice *spec.ChoiceDefIR, ret spec.TypeExpr, k *staticEnv) []spec.StaticVal {
	nt, ok := ret.(*spec.NamedTypeExpr)
	if !ok || nt.Name != choice.ID.Name {
		c.addDiag(spec.NewDiag(
			spec.ErrKind,
			ret.TypeSpan(),
			"GADT constructor return type must refine %s, got %T",
			choice.ID.Name, ret,
		))
		return nil
	}
	if len(nt.Args) != len(choice.Params) {
		c.addDiag(spec.NewDiag(
			spec.ErrKind,
			nt.Span,
			"GADT constructor return %s expects %d static arguments, got %d",
			choice.ID.Name, len(choice.Params), len(nt.Args),
		))
		return nil
	}
	out := make([]spec.StaticVal, len(choice.Params))
	for i, param := range choice.Params {
		sv, ok := c.resolveStaticArg(nt.Args[i], param.Kind, k, 0)
		if !ok {
			continue
		}
		// Chapter 01: Index patterns use first-order types, closed constructors,
		// rigid names and supported affine expressions. No equations on arbitrary functions.
		if (param.Kind.Tag == spec.KindType || param.Kind.Tag == spec.KindData) && sv.Type != nil {
			if _, isFn := spec.Deref(sv.Type).(*spec.TFn); isFn {
				c.addDiag(spec.NewDiag(
					spec.ErrKind,
					nt.Args[i].Span,
					"GADT index refinement cannot use a function type %s",
					sv.Type,
				))
			}
		}
		out[i] = sv
	}
	return out
}

func (c *checker) validateOpaqueDerives(d *spec.TypeDecl) {
	def := c.typeDefs[d.Name]
	if def == nil {
		return
	}
	for _, name := range d.Derives {
		pred, ok := parsePredicateKind(name)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrKind, d.Span, "unknown derivable predicate %q on opaque %s", name, d.Name))
			continue
		}
		if !c.typeSatisfiesPredicate(def.Body, pred) {
			c.addDiag(spec.NewDiag(
				spec.ErrKind,
				d.Span,
				"opaque %s cannot derive %s: underlying type %s does not satisfy %s",
				d.Name, pred, def.Body, pred,
			))
			continue
		}
		addDerivedPred(def.Derives, pred)
	}
	// Sync into c.mod.Types slice.
	for i := range c.mod.Types {
		if c.mod.Types[i].ID == def.ID {
			c.mod.Types[i] = *def
		}
	}
}

func (c *checker) validateRecordDerives(d *spec.RecordDecl) {
	def := c.recordDefs[d.Name]
	if def == nil {
		return
	}
	use := spec.UseReusable
	allData := true
	allCopy := true
	allDrop := true
	allEq := true
	allOrd := true
	for _, f := range def.Fields {
		if f.Type == nil {
			continue
		}
		use = use.Combine(c.typeDiscipline(f.Type))
		if !c.typeSatisfiesPredicate(f.Type, spec.PredData) {
			allData = false
		}
		if !c.typeSatisfiesPredicate(f.Type, spec.PredCopy) {
			allCopy = false
		}
		if !c.typeSatisfiesPredicate(f.Type, spec.PredDrop) {
			allDrop = false
		}
		if !c.typeSatisfiesPredicate(f.Type, spec.PredEq) {
			allEq = false
		}
		if !c.typeSatisfiesPredicate(f.Type, spec.PredOrd) {
			allOrd = false
		}
	}
	def.Use = use
	// Chapter 01: Ordinary transparent records derive Data and their safe use ops automatically.
	if allData {
		addDerivedPred(def.Derives, spec.PredData)
	} else {
		if allCopy {
			addDerivedPred(def.Derives, spec.PredCopy)
		} else if allDrop {
			addDerivedPred(def.Derives, spec.PredDrop)
		}
	}
	for _, name := range d.Derives {
		pred, ok := parsePredicateKind(name)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrKind, d.Span, "unknown derivable predicate %q on record %s", name, d.Name))
			continue
		}
		allowed := false
		switch pred {
		case spec.PredData:
			allowed = allData
		case spec.PredCopy:
			allowed = allCopy
		case spec.PredDrop:
			allowed = allDrop
		case spec.PredEq:
			allowed = allEq
		case spec.PredOrd:
			allowed = allOrd
		}
		if !allowed {
			c.addDiag(spec.NewDiag(spec.ErrKind, d.Span, "record %s cannot derive %s", d.Name, pred))
			continue
		}
		addDerivedPred(def.Derives, pred)
	}
	for i := range c.mod.Records {
		if c.mod.Records[i].ID == def.ID {
			c.mod.Records[i] = *def
		}
	}
}

func (c *checker) validateChoiceDerives(d *spec.ChoiceDecl) {
	def := c.choiceDefs[d.Name]
	if def == nil {
		return
	}
	use := spec.UseReusable
	allData := true
	allCopy := true
	allDrop := true
	allEq := true
	allOrd := true
	for _, v := range def.Variants {
		for _, f := range v.Fields {
			if f.Type == nil {
				continue
			}
			use = use.Combine(c.typeDiscipline(f.Type))
			if !c.typeSatisfiesPredicate(f.Type, spec.PredData) {
				allData = false
			}
			if !c.typeSatisfiesPredicate(f.Type, spec.PredCopy) {
				allCopy = false
			}
			if !c.typeSatisfiesPredicate(f.Type, spec.PredDrop) {
				allDrop = false
			}
			if !c.typeSatisfiesPredicate(f.Type, spec.PredEq) {
				allEq = false
			}
			if !c.typeSatisfiesPredicate(f.Type, spec.PredOrd) {
				allOrd = false
			}
		}
	}
	def.Use = use
	if allData {
		addDerivedPred(def.Derives, spec.PredData)
	} else {
		if allCopy {
			addDerivedPred(def.Derives, spec.PredCopy)
		} else if allDrop {
			addDerivedPred(def.Derives, spec.PredDrop)
		}
	}
	for _, name := range d.Derives {
		pred, ok := parsePredicateKind(name)
		if !ok {
			c.addDiag(spec.NewDiag(spec.ErrKind, d.Span, "unknown derivable predicate %q on choice %s", name, d.Name))
			continue
		}
		allowed := false
		switch pred {
		case spec.PredData:
			allowed = allData
		case spec.PredCopy:
			allowed = allCopy
		case spec.PredDrop:
			allowed = allDrop
		case spec.PredEq:
			allowed = allEq
		case spec.PredOrd:
			allowed = allOrd
		}
		if !allowed {
			c.addDiag(spec.NewDiag(spec.ErrKind, d.Span, "choice %s cannot derive %s", d.Name, pred))
			continue
		}
		addDerivedPred(def.Derives, pred)
	}
	for i := range c.mod.Choices {
		if c.mod.Choices[i].ID == def.ID {
			c.mod.Choices[i] = *def
		}
	}
}

func parsePredicateKind(name string) (spec.PredicateKind, bool) {
	switch name {
	case "Copy":
		return spec.PredCopy, true
	case "Drop":
		return spec.PredDrop, true
	case "Data":
		return spec.PredData, true
	case "Eq":
		return spec.PredEq, true
	case "Ord":
		return spec.PredOrd, true
	default:
		return "", false
	}
}

func addDerivedPred(m map[spec.PredicateKind]bool, pred spec.PredicateKind) {
	if m == nil {
		return
	}
	m[pred] = true
	switch pred {
	case spec.PredData:
		m[spec.PredCopy] = true
		m[spec.PredDrop] = true
	case spec.PredCopy:
		m[spec.PredDrop] = true
	case spec.PredOrd:
		m[spec.PredEq] = true
	}
}

func (c *checker) resolveProtocolDecl(d *spec.ProtocolDecl) {
	def := c.protocolDefs[d.Name]
	def.Params = c.resolveBinders(d.Params, d.Span)
	def.Terminals = append([]string(nil), d.Terminals...)
	k := newStaticEnv(c.protocolDefs)
	for _, b := range def.Params {
		k.addBinder(b)
	}
	transitions := make([]spec.ProtocolTransitionIR, 0, len(d.Transitions))
	for _, tr := range d.Transitions {
		var payload spec.Type
		var codecID string
		if tr.Payload != nil {
			payload = c.resolveTypeExpr(tr.Payload, k, 0)
			if c.deps.Codecs != nil && payload != nil && !containsStaticVars(payload) {
				if desc, diag := c.deps.Codecs.DerivePacked1(payload, "nibbles", tr.Span); diag == nil {
					codecID = desc.Digest
					c.mod.CodecDescs = append(c.mod.CodecDescs, desc)
				}
			}
		}
		transitions = append(transitions, spec.ProtocolTransitionIR{
			From:     tr.From,
			Deadline: tr.Deadline,
			Sender:   tr.Sender,
			Receiver: tr.Receiver,
			Act:      tr.Act,
			Payload:  payload,
			CodecID:  codecID,
			RefLabel: tr.RefName,
			To:       tr.To,
			Span:     tr.Span,
		})
	}
	def.Transitions = transitions
	if c.deps.Sessions != nil {
		c.addDiags(c.deps.Sessions.CheckProtocol(*def, c.deps.Codecs, c.prof))
	}
	c.mod.Protocols = append(c.mod.Protocols, *def)
}

func (c *checker) resolveInputDecl(d *spec.InputDecl) {
	k := newStaticEnv(c.protocolDefs)
	ty := c.resolveTypeExpr(d.Type, k, 0)
	c.inputTypes[d.Name] = ty
}

func (c *checker) resolveRefrainSig(d *spec.RefrainDecl) {
	params := c.resolveBinders(d.Params, d.Span)
	k := newStaticEnv(c.protocolDefs)
	for _, b := range params {
		k.addBinder(b)
	}
	// Resolve where predicates first so Copy/Drop/Data/Eq/Ord/lacks are active on TVars in args/ret.
	where := c.resolvePredicates(d.Where, k)

	args := make([]spec.ParamIR, 0, len(d.Args))
	seenArgs := map[string]bool{}
	for _, a := range d.Args {
		if seenArgs[a.Name] {
			c.addDiag(spec.NewDiag(spec.ErrType, a.Span, "duplicate parameter %q in %s", a.Name, d.Name))
			continue
		}
		seenArgs[a.Name] = true
		at := c.resolveTypeExpr(a.Type, k, 0)
		args = append(args, spec.ParamIR{Name: a.Name, Type: at, Span: a.Span})
	}
	ret := c.resolveTypeExpr(d.Ret, k, 0)
	if ret == nil {
		ret = &spec.TPrim{Kind: spec.PrimUnit}
	}
	// Promote any implicit row lacks constraints collected from parameter/return types into where.
	seenLacks := map[string]bool{}
	for _, w := range where {
		if w.Kind == spec.PredLacks {
			seenLacks[w.RowVar+"."+w.Field] = true
		}
	}
	for rv, fields := range k.lacks {
		for fld := range fields {
			key := rv + "." + fld
			if !seenLacks[key] {
				seenLacks[key] = true
				where = append(where, spec.Predicate{
					Kind:   spec.PredLacks,
					RowVar: rv,
					Field:  fld,
					Span:   d.Span,
				})
			}
		}
	}
	eff := spec.PureEffects()
	if d.Effects != nil {
		eff = c.resolveEffectRow(d.Effects, k)
	}
	var depthPtr *uint64
	if d.Depth != nil {
		ne, ok := c.resolveNatAST(d.Depth, k)
		if ok {
			if v, isConst := ne.IsConst(); isConst && v.Sign() >= 0 && v.IsUint64() {
				u := v.Uint64()
				depthPtr = &u
			} else {
				c.addDiag(spec.NewDiag(spec.ErrBound, d.Depth.Span, "depth bound must be a nonnegative constant integer"))
			}
		}
	}
	c.refrainSigs[d.Name] = &refrainSig{
		Name:       d.Name,
		Export:     d.Export,
		IsDecision: d.IsDecision,
		Params:     params,
		Where:      where,
		Args:       args,
		Ret:        ret,
		Effects:    eff,
		Depth:      depthPtr,
		Span:       d.Span,
	}
}

func (c *checker) resolvePredicates(ps []spec.PredicateAST, k *staticEnv) []spec.Predicate {
	out := make([]spec.Predicate, 0, len(ps))
	for _, p := range ps {
		if p.Name != "" {
			if p.Name == "Even" {
				if len(p.Args) != 1 {
					c.addDiag(spec.NewDiag(spec.ErrKind, p.Span, "Even predicate requires 1 Nat argument"))
					continue
				}
				sv, ok := c.resolveStaticArg(p.Args[0], spec.Kind{Tag: spec.KindNat}, k, 0)
				if !ok {
					continue
				}
				con := spec.CMod(sv.Nat, 2, 0)
				out = append(out, spec.Predicate{
					Constraint: &con,
					Span:       p.Span,
				})
				continue
			}
			if p.Name == "lacks" {
				if len(p.Args) != 2 {
					c.addDiag(spec.NewDiag(spec.ErrRow, p.Span, "lacks predicate requires 2 arguments (Row, field)"))
					continue
				}
				rv := staticArgRawName(p.Args[0])
				fld := staticArgRawName(p.Args[1])
				if b, ok := k.lookupVar(rv); !ok || b.Kind.Tag != spec.KindRow {
					c.addDiag(spec.NewDiag(spec.ErrKind, p.Span, "lacks first argument %q must have kind Row", rv))
					continue
				}
				k.addLacks(rv, fld)
				out = append(out, spec.Predicate{
					Kind:   spec.PredLacks,
					RowVar: rv,
					Field:  fld,
					Span:   p.Span,
				})
				continue
			}
			pk, ok := parsePredicateKind(p.Name)
			if !ok {
				c.addDiag(spec.NewDiag(spec.ErrKind, p.Span, "unknown predicate %q", p.Name))
				continue
			}
			if len(p.Args) != 1 {
				c.addDiag(spec.NewDiag(spec.ErrKind, p.Span, "predicate %s requires 1 type argument", p.Name))
				continue
			}
			sv, ok := c.resolveStaticArg(p.Args[0], spec.Kind{Tag: spec.KindType}, k, 0)
			if !ok {
				continue
			}
			if tv, isVar := sv.Type.(*spec.TVar); isVar {
				k.addPred(tv.Name, pk)
			}
			out = append(out, spec.Predicate{
				Kind:    pk,
				TypeArg: sv.Type,
				Span:    p.Span,
			})
			continue
		}
		// Arithmetic constraint: Left op Right
		lhs, lok := c.resolveNatAST(p.Left, k)
		rhs, rok := c.resolveNatAST(p.Right, k)
		if !lok || !rok {
			continue
		}
		var con spec.Constraint
		switch p.Op {
		case "<=":
			con = spec.CLeq(lhs, rhs)
		case "<":
			con = spec.CLt(lhs, rhs)
		case ">=":
			con = spec.CGeq(lhs, rhs)
		case ">":
			con = spec.CLt(rhs, lhs)
		case "==":
			con = spec.CEq(lhs, rhs)
		case "!=":
			con = spec.CNeq(lhs, rhs)
		default:
			c.addDiag(spec.NewDiag(spec.ErrBound, p.Span, "unsupported predicate operator %q", p.Op))
			continue
		}
		out = append(out, spec.Predicate{
			Constraint: &con,
			Span:       p.Span,
		})
	}
	return out
}

func staticArgRawName(a spec.StaticArgAST) string {
	if a.Raw != "" {
		return a.Raw
	}
	if nt, ok := a.Type.(*spec.NamedTypeExpr); ok && nt.Module == "" && len(nt.Args) == 0 {
		return nt.Name
	}
	if a.Nat != nil && a.Nat.Op == "var" {
		return a.Nat.Value
	}
	return ""
}

func registerModuleCodecs(reg spec.CodecRegistry, mod *spec.ModuleIR) {
	if reg == nil || mod == nil {
		return
	}
	if r, ok := reg.(interface{ RegisterModule(*spec.ModuleIR) }); ok && r != nil {
		r.RegisterModule(mod)
	}
}

func (c *checker) hasDiagCodeAt(code spec.DiagCode, span spec.Span) bool {
	for _, d := range c.diags {
		if d != nil && d.Code == code && (span.IsZero() || d.Span == span) {
			return true
		}
	}
	return false
}

// checkModuleCausalGraph builds the module's deterministic reactive/activation
// graph (external roots, refrains, ambient clock obligations, and actor sends)
// and validates it via deps.Cost.CheckCausalGraph (or cost.NewAnalyzer fallback).
func (c *checker) checkModuleCausalGraph() {
	if len(c.mod.Refrains) == 0 && len(c.mod.Inputs) == 0 && len(c.actorDecls) == 0 {
		return
	}
	var an spec.CostAnalyzer = c.deps.Cost
	if an == nil {
		an = cost.NewAnalyzer()
	}

	var nodes []spec.ActivationNode
	var edges []spec.ActivationEdge
	hasEntry := false
	ensureEntry := func() {
		if !hasEntry {
			hasEntry = true
			nodes = append(nodes, spec.ActivationNode{
				ID:           "__entry__",
				ExternalRoot: true,
				Span:         c.file.Header,
			})
		}
	}

	for _, in := range c.mod.Inputs {
		nodes = append(nodes, spec.ActivationNode{
			ID:           "input:" + in.Name,
			ExternalRoot: true,
			Span:         in.Span,
		})
	}

	// Track which refrains are called by other refrains or top-level code.
	calledBy := make(map[string]bool, len(c.mod.Refrains))
	for caller, targets := range c.mod.CallGraph {
		for _, callee := range targets {
			if callee != caller {
				calledBy[callee] = true
			}
		}
	}
	topCalled := make(map[string]bool)
	for _, tl := range c.mod.TopLevel {
		collectIRCalls(tl, topCalled)
	}

	refByName := make(map[string]*spec.RefrainIR, len(c.mod.Refrains))
	for i := range c.mod.Refrains {
		r := &c.mod.Refrains[i]
		refByName[r.Name] = r
		hasClockEff := false
		for _, ef := range r.Effects.Items {
			if ef.Kind == spec.EffClock {
				hasClockEff = true
				break
			}
		}
		hasClockParam := false
		for _, p := range r.Params {
			if p.Kind.Tag == spec.KindScope {
				hasClockParam = true
				break
			}
		}
		for _, a := range r.Args {
			if _, ok := unwrapNoLabel(a.Type).(*spec.TInstant); ok {
				hasClockParam = true
				break
			}
		}
		ambientClock := hasClockEff && !hasClockParam && !r.Export && !r.IsDecision
		nodes = append(nodes, spec.ActivationNode{
			ID:           "fn:" + r.Name,
			AmbientClock: ambientClock,
			Label:        r.Control.CaptureLabel,
			Span:         r.Span,
		})
		// Exported refrains, decisions, top-level callees, and ordinary root refrains
		// (other than unrooted ambient clock helpers) are reachable from __entry__.
		if r.Export || r.IsDecision || topCalled[r.Name] || (!calledBy[r.Name] && !ambientClock) {
			ensureEntry()
			edges = append(edges, spec.ActivationEdge{
				From:          "__entry__",
				To:            "fn:" + r.Name,
				DecreasesRank: true,
				FanOut:        1,
				Span:          r.Span,
			})
		}
	}

	// Add inter-refrain activation edges (excluding bounded self-recursion already
	// validated by callgraph.go and skipping mutual cycles already rejected as F4-RECUR).
	if !c.diags.HasCode(spec.ErrRecur) {
		callers := make([]string, 0, len(c.mod.CallGraph))
		for k := range c.mod.CallGraph {
			callers = append(callers, k)
		}
		sort.Strings(callers)
		for _, caller := range callers {
			if _, ok := refByName[caller]; !ok {
				continue
			}
			for _, callee := range c.mod.CallGraph[caller] {
				if callee == caller {
					continue
				}
				if _, ok := refByName[callee]; !ok {
					continue
				}
				edges = append(edges, spec.ActivationEdge{
					From:          "fn:" + caller,
					To:            "fn:" + callee,
					DecreasesRank: true,
					FanOut:        1,
					Span:          c.callEdges[caller][callee],
				})
			}
		}
	}

	if len(nodes) == 0 {
		return
	}
	if diag := an.CheckCausalGraph(nodes, edges, c.file.Header); diag != nil {
		c.addDiag(diag)
	}
}

func collectIRCalls(ir spec.ExprIR, out map[string]bool) {
	if ir == nil {
		return
	}
	switch e := ir.(type) {
	case *spec.IRApply:
		if v, ok := e.Callee.(*spec.IRVar); ok {
			out[v.Name] = true
		}
		collectIRCalls(e.Callee, out)
		for _, a := range e.Args {
			collectIRCalls(a, out)
		}
	case *spec.IRLet:
		collectIRCalls(e.Value, out)
		collectIRCalls(e.Body, out)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			collectIRCalls(s, out)
		}
	case *spec.IRIf:
		collectIRCalls(e.Cond, out)
		collectIRCalls(e.Then, out)
		collectIRCalls(e.Else, out)
	case *spec.IRCase:
		for _, sc := range e.Scrutinees {
			collectIRCalls(sc, out)
		}
		for _, a := range e.Arms {
			collectIRCalls(a.Guard, out)
			collectIRCalls(a.Body, out)
		}
	case *spec.IRPrim:
		for _, a := range e.Args {
			collectIRCalls(a, out)
		}
	case *spec.IRTuple:
		for _, el := range e.Elems {
			collectIRCalls(el, out)
		}
	case *spec.IRList:
		for _, el := range e.Elems {
			collectIRCalls(el, out)
		}
	case *spec.IRRecord:
		for _, f := range e.Fields {
			collectIRCalls(f.Value, out)
		}
	case *spec.IRCtor:
		for _, a := range e.Args {
			collectIRCalls(a, out)
		}
	case *spec.IRField:
		collectIRCalls(e.Target, out)
	case *spec.IRCoerce:
		collectIRCalls(e.Value, out)
	case *spec.IRPack:
		collectIRCalls(e.Value, out)
	case *spec.IROpen:
		collectIRCalls(e.Target, out)
		collectIRCalls(e.Body, out)
	case *spec.IRHandle:
		collectIRCalls(e.Body, out)
		collectIRCalls(e.Handler, out)
	case *spec.IREncore:
		collectIRCalls(e.Body, out)
		collectIRCalls(e.Handler, out)
	case *spec.IRRepeat:
		collectIRCalls(e.Body, out)
	case *spec.IRUsing:
		collectIRCalls(e.Value, out)
		collectIRCalls(e.Body, out)
	case *spec.IRScope:
		collectIRCalls(e.Issuer, out)
		collectIRCalls(e.Body, out)
	case *spec.IRReturn:
		collectIRCalls(e.Value, out)
	case *spec.IRFail:
		collectIRCalls(e.Message, out)
		collectIRCalls(e.Payload, out)
	case *spec.IRFrameSend:
		collectIRCalls(e.Payload, out)
	case *spec.IRServe:
		collectIRCalls(e.Value, out)
	}
}

func (c *checker) expandNominalTypes(x *spec.TNominal) []spec.Type {
	if x == nil {
		return nil
	}
	var out []spec.Type
	if rd, ok := c.recordDefs[x.ID.Name]; ok && rd.ID == x.ID {
		for _, f := range rd.Fields {
			out = append(out, f.Type)
		}
	}
	if cd, ok := c.choiceDefs[x.ID.Name]; ok && cd.ID == x.ID {
		for _, v := range cd.Variants {
			for _, f := range v.Fields {
				out = append(out, f.Type)
			}
		}
	}
	if td, ok := c.typeDefs[x.ID.Name]; ok && td.ID == x.ID && td.Body != nil {
		out = append(out, td.Body)
	}
	return out
}

// checkUsesAndSessionsHooks runs the authoritative Package D (uses) and
// Package E (sessions) validation hooks over the elaborated module:
//   - uses.Checker.CheckCredentialUse (with NominalResolver) on closure captures
//   - uses.Checker.CheckClosureCall on latent-sink closure invocations
//   - uses.Checker.CheckAuthority on permit-gated primitives
//   - uses.Checker.CheckRetry on encore retry blocks
//   - sessions.HandlerContext on actor handler bodies
//   - sessions.StreamState on straight-line top-level frame sequences
func (c *checker) checkUsesAndSessionsHooks() {
	// Per-check stack-local uses.Checker with NominalResolver (race-free).
	uc := &uses.Checker{
		NominalResolver: c.expandNominalTypes,
	}

	var walkIR func(ir spec.ExprIR)
	walkIR = func(ir spec.ExprIR) {
		if ir == nil {
			return
		}
		switch e := ir.(type) {
		case *spec.IRClosure:
			if !e.Once {
				for _, cp := range e.Captures {
					if d := uc.CheckCredentialUse(cp.Type, uses.CredOpEscapeClosure, e.Span); d != nil {
						if !c.hasDiagCodeAt(spec.ErrFlow, e.Span) && !c.hasDiagCodeAt(spec.ErrUse, e.Span) {
							c.addDiag(d)
						}
					}
				}
			}
			walkIR(e.Body)
		case *spec.IRApply:
			walkIR(e.Callee)
			for _, a := range e.Args {
				walkIR(a)
			}
			if e.Callee != nil {
				if fn, ok := unwrapNoLabel(e.Callee.IRType()).(*spec.TFn); ok && fn.Control.HasLatentSink {
					if d := uc.CheckClosureCall(fn, spec.PublicLabel(), e.Span); d != nil {
						if !c.hasDiagCodeAt(spec.ErrFlow, e.Span) {
							c.addDiag(d)
						}
					}
				}
			}
		case *spec.IRPrim:
			for _, a := range e.Args {
				walkIR(a)
			}
			if (e.Op == "propose" || e.Op == "commit") && len(e.Args) >= 2 && e.Args[0] != nil {
				wantKind := "WritePermit"
				var reqScope spec.ScopeID
				if e.Op == "commit" {
					wantKind = "CommitPermit"
					if e.Args[1] != nil {
						if pr, ok := unwrapNoLabel(e.Args[1].IRType()).(*spec.TProposal); ok {
							reqScope = pr.Scope
						}
					}
				}
				var pm *spec.TPermit
				if p, ok := unwrapNoLabel(e.Args[0].IRType()).(*spec.TPermit); ok {
					pm = p
				}
				if d := uc.CheckAuthority(e.Op, wantKind, reqScope, pm, e.Span); d != nil {
					if !c.hasDiagCodeAt(spec.ErrAuth, e.Span) && !c.hasDiagCodeAt(spec.ErrScope, e.Span) {
						c.addDiag(d)
					}
				}
			}
		case *spec.IREncore:
			walkIR(e.Body)
			walkIR(e.Handler)
			// Validate retry admissibility via uses.Checker.CheckRetry for outer origins
			// moved inside a retrying encore body (Retries > 0) without restoration.
			if e.Retries > 0 {
				outerMoved := collectOuterMovedOrigins(e.Body)
				if len(outerMoved) > 0 {
					if d := uc.CheckRetry(uses.RetrySpec{
						MaxRetries:     e.Retries,
						EntryResources: outerMoved,
					}, e.Span); d != nil && !c.hasDiagCodeAt(spec.ErrRetry, e.Span) {
						c.addDiag(d)
					}
				}
			}
		case *spec.IRLet:
			walkIR(e.Value)
			walkIR(e.Body)
		case *spec.IRSeq:
			for _, s := range e.Steps {
				walkIR(s)
			}
		case *spec.IRIf:
			walkIR(e.Cond)
			walkIR(e.Then)
			walkIR(e.Else)
		case *spec.IRCase:
			for _, sc := range e.Scrutinees {
				walkIR(sc)
			}
			for _, a := range e.Arms {
				walkIR(a.Guard)
				walkIR(a.Body)
			}
		case *spec.IRTuple:
			for _, el := range e.Elems {
				walkIR(el)
			}
		case *spec.IRList:
			for _, el := range e.Elems {
				walkIR(el)
			}
		case *spec.IRRecord:
			for _, f := range e.Fields {
				walkIR(f.Value)
			}
		case *spec.IRCtor:
			for _, a := range e.Args {
				walkIR(a)
			}
		case *spec.IRField:
			walkIR(e.Target)
		case *spec.IRCoerce:
			walkIR(e.Value)
		case *spec.IRPack:
			walkIR(e.Value)
		case *spec.IROpen:
			walkIR(e.Target)
			walkIR(e.Body)
		case *spec.IRHandle:
			walkIR(e.Body)
			walkIR(e.Handler)
		case *spec.IRRepeat:
			walkIR(e.Body)
		case *spec.IRUsing:
			walkIR(e.Value)
			walkIR(e.Body)
		case *spec.IRScope:
			walkIR(e.Issuer)
			walkIR(e.Body)
		case *spec.IRReturn:
			walkIR(e.Value)
		case *spec.IRFail:
			walkIR(e.Message)
			walkIR(e.Payload)
		case *spec.IRFrameSend:
			walkIR(e.Payload)
		case *spec.IRServe:
			walkIR(e.Value)
		}
	}

	for i := range c.mod.Refrains {
		walkIR(c.mod.Refrains[i].Body)
	}
	for _, tl := range c.mod.TopLevel {
		walkIR(tl)
	}

	// Validate actor handlers with Package E sessions.HandlerContext.
	for _, d := range c.file.Decls {
		ad, ok := d.(*spec.ActorDecl)
		if !ok || ad == nil {
			continue
		}
		mode := ad.Mode
		if mode == "" {
			mode = "serial"
		}
		for _, h := range ad.Handlers {
			hc := sessions.NewHandlerContext(ad.Role, mode)
			c.validateHandlerStmts(h.Body, hc)
		}
	}

	// Replay straight-line top-level IRFrameSend sequences through Package E sessions.StreamState.
	c.validateTopLevelStreamState()
}

func collectOuterMovedOrigins(ir spec.ExprIR) []spec.OriginID {
	local := map[spec.OriginID]bool{}
	seen := map[spec.OriginID]bool{}
	var out []spec.OriginID
	var walk func(spec.ExprIR)
	walk = func(node spec.ExprIR) {
		if node == nil {
			return
		}
		switch e := node.(type) {
		case *spec.IRLet:
			walk(e.Value)
			if e.Origin != "" {
				local[e.Origin] = true
			}
			walk(e.Body)
		case *spec.IRUsing:
			walk(e.Value)
			if e.Origin != "" {
				local[e.Origin] = true
			}
			walk(e.Body)
		case *spec.IRMove:
			if e.Origin != "" && !local[e.Origin] && !seen[e.Origin] {
				seen[e.Origin] = true
				out = append(out, e.Origin)
			}
		case *spec.IRSeq:
			for _, s := range e.Steps {
				walk(s)
			}
		case *spec.IRIf:
			walk(e.Cond)
			walk(e.Then)
			walk(e.Else)
		case *spec.IRCase:
			for _, sc := range e.Scrutinees {
				walk(sc)
			}
			for _, a := range e.Arms {
				for _, b := range a.Bindings {
					if b.Origin != "" {
						local[b.Origin] = true
					}
				}
				walk(a.Guard)
				walk(a.Body)
			}
		case *spec.IRApply:
			walk(e.Callee)
			for _, a := range e.Args {
				walk(a)
			}
		case *spec.IRPrim:
			for _, a := range e.Args {
				walk(a)
			}
		case *spec.IRTuple:
			for _, el := range e.Elems {
				walk(el)
			}
		case *spec.IRList:
			for _, el := range e.Elems {
				walk(el)
			}
		case *spec.IRRecord:
			for _, f := range e.Fields {
				walk(f.Value)
			}
		case *spec.IRCtor:
			for _, a := range e.Args {
				walk(a)
			}
		case *spec.IRField:
			walk(e.Target)
		case *spec.IRCoerce:
			walk(e.Value)
		case *spec.IRReturn:
			walk(e.Value)
		case *spec.IRFail:
			walk(e.Message)
			walk(e.Payload)
		case *spec.IRFrameSend:
			walk(e.Payload)
		case *spec.IRServe:
			walk(e.Value)
		}
	}
	walk(ir)
	return out
}

func (c *checker) validateHandlerStmts(stmts []spec.Stmt, hc *sessions.HandlerContext) {
	var walkExpr func(spec.Expr)
	walkExpr = func(e spec.Expr) {
		if e == nil {
			return
		}
		switch x := e.(type) {
		case *spec.PreviousExpr:
			if d := hc.CheckReadPrevious(x.Span); d != nil && !c.hasDiagCodeAt(spec.ErrRole, spec.Span{}) {
				c.addDiag(d)
			}
		case *spec.SendActorExpr:
			if d := hc.CheckSendOrAwait("send", false, x.Span); d != nil && !c.hasDiagCodeAt(spec.ErrRole, spec.Span{}) {
				c.addDiag(d)
			}
			walkExpr(x.Target)
			walkExpr(x.Payload)
		case *spec.AwaitExpr:
			if d := hc.CheckSendOrAwait("await", false, x.Span); d != nil && !c.hasDiagCodeAt(spec.ErrRole, spec.Span{}) {
				c.addDiag(d)
			}
			walkExpr(x.Target)
			walkExpr(x.Timeout)
		case *spec.CallExpr:
			walkExpr(x.Callee)
			for _, a := range x.Args {
				walkExpr(a)
			}
		case *spec.BinaryExpr:
			walkExpr(x.Left)
			walkExpr(x.Right)
		case *spec.UnaryExpr:
			walkExpr(x.Expr)
		case *spec.IfExpr:
			walkExpr(x.Cond)
			walkExpr(x.Then)
			walkExpr(x.Else)
		case *spec.TupleExpr:
			for _, el := range x.Elems {
				walkExpr(el)
			}
		case *spec.ListExpr:
			for _, el := range x.Elems {
				walkExpr(el)
			}
		}
	}
	for _, st := range stmts {
		switch s := st.(type) {
		case *spec.BindStmt:
			walkExpr(s.Value)
		case *spec.ExprStmt:
			walkExpr(s.Expr)
		case *spec.ReturnStmt:
			walkExpr(s.Value)
		case *spec.IfStmt:
			walkExpr(s.Cond)
			c.validateHandlerStmts(s.Then, hc.Clone())
			c.validateHandlerStmts(s.Else, hc.Clone())
		case *spec.RepeatStmt:
			c.validateHandlerStmts(s.Body, hc.Clone())
		case *spec.FrameStmt:
			walkExpr(s.Payload)
		}
	}
}

func (c *checker) validateTopLevelStreamState() {
	if len(c.mod.TopLevel) == 0 || c.diags.HasErrors() {
		return
	}
	type streamOp struct {
		send       *spec.IRFrameSend
		aliasDst   string
		aliasSrc   string
		aliasSpan  spec.Span
	}
	var ops []streamOp
	pureLinear := true
	var collect func(spec.ExprIR)
	collect = func(ir spec.ExprIR) {
		if ir == nil || !pureLinear {
			return
		}
		switch e := ir.(type) {
		case *spec.IRFrameSend:
			ops = append(ops, streamOp{send: e})
		case *spec.IRSeq:
			for _, st := range e.Steps {
				collect(st)
			}
		case *spec.IRLet:
			collect(e.Value)
			if e.Name != "" && e.Name != "_" {
				switch v := e.Value.(type) {
				case *spec.IRVar:
					ops = append(ops, streamOp{aliasDst: e.Name, aliasSrc: v.Name, aliasSpan: e.Span})
				case *spec.IRCopy:
					ops = append(ops, streamOp{aliasDst: e.Name, aliasSrc: v.Name, aliasSpan: e.Span})
				case *spec.IRMove:
					ops = append(ops, streamOp{aliasDst: e.Name, aliasSrc: v.Name, aliasSpan: e.Span})
				case *spec.IRFrameSend:
					if v.Target != "" && v.Target != e.Name {
						ops = append(ops, streamOp{aliasDst: e.Name, aliasSrc: v.Target, aliasSpan: e.Span})
					}
				}
			}
			collect(e.Body)
		case *spec.IRIf, *spec.IRCase, *spec.IRRepeat, *spec.IREncore, *spec.IRHandle:
			pureLinear = false
		}
	}
	for _, tl := range c.mod.TopLevel {
		collect(tl)
	}
	if !pureLinear || len(ops) == 0 {
		return
	}
	states := map[spec.ScopeID]*sessions.StreamState{}
	targetToID := map[string]string{}
	targetToCircuit := map[string]spec.ScopeID{}
	for _, op := range ops {
		if op.send == nil {
			if fid, ok := targetToID[op.aliasSrc]; ok {
				targetToID[op.aliasDst] = fid
				if circ, okC := targetToCircuit[op.aliasSrc]; okC {
					targetToCircuit[op.aliasDst] = circ
					if st := states[circ]; st != nil {
						_ = st.BindAlias(op.aliasDst, fid, op.aliasSpan)
					}
				}
			}
			continue
		}
		fs := op.send
		if fs.Circuit == "" || fs.FrameID == "" {
			continue
		}
		if fs.Sender != "a" && fs.Sender != "b" {
			continue
		}
		st := states[fs.Circuit]
		if st == nil {
			st = sessions.NewStreamState(fs.Circuit, c.prof.Wire)
			states[fs.Circuit] = st
		}
		refID := fs.Ref
		if mapped, ok := targetToID[refID]; ok {
			refID = mapped
		}
		minLen, maxLen := uint64(len(fs.Glyphs)), uint64(len(fs.Glyphs))
		if len(fs.Glyphs) == 0 && fs.Payload != nil {
			if ref, ok := unwrapNoLabel(fs.Type).(*spec.TRef); ok {
				if lo, okL := ref.Low.IsConst(); okL && lo.Sign() >= 0 && lo.IsUint64() {
					minLen = lo.Uint64()
				}
				if hi, okH := ref.High.IsConst(); okH && hi.Sign() >= 0 && hi.IsUint64() {
					maxLen = hi.Uint64()
				}
			}
		}
		if fs.Kind == "cancel" {
			minLen, maxLen = 0, 0
		}
		req := spec.FrameStepReq{
			Circuit: fs.Circuit,
			Sender:  fs.Sender,
			Kind:    fs.Kind,
			MinLen:  minLen,
			MaxLen:  maxLen,
			RefID:   refID,
			FrameID: fs.FrameID,
			Span:    fs.Span,
		}
		if _, d := st.Step(req); d != nil {
			c.addDiag(d)
			return
		}
		if fs.Target != "" {
			targetToID[fs.Target] = fs.FrameID
			targetToCircuit[fs.Target] = fs.Circuit
			_ = st.BindAlias(fs.Target, fs.FrameID, fs.Span)
		}
	}
	for _, st := range states {
		if d := st.Finish(c.file.Header); d != nil {
			c.addDiag(d)
		}
	}
}

// ModuleResolver resolves an import path to a parsed Fari 4 source file.
type ModuleResolver func(importPath string) (*spec.File, error)

// MapModuleResolver returns a ModuleResolver backed by an in-memory path->file map.
func MapModuleResolver(files map[string]*spec.File) ModuleResolver {
	return func(importPath string) (*spec.File, error) {
		if f, ok := files[importPath]; ok && f != nil {
			return f, nil
		}
		return nil, fmt.Errorf("module %q not found", importPath)
	}
}

// CacheStats reports incremental compilation reuse metrics for DeclInterfaceCache.
type CacheStats struct {
	Hits          int
	Misses        int
	Invalidations int
}

type cachedImportBinding struct {
	Path                string
	Alias               string
	Hash                string
	ExportedNamesDigest string
}

const moduleInterfaceSentinelKey = "__module_interface__"

func declInterfaceKey(modName, kind string, id spec.NominalID) string {
	if id.Module != "" && id.Module != modName {
		return "foreign:" + kind + ":" + id.Module + "." + id.Name
	}
	return kind + ":" + id.Name
}

type cachedModuleEntry struct {
	RawSourceDigest string
	ProfileKey      string
	Imports         []cachedImportBinding
	UsedImportDecls map[string]map[string]string // importPath -> declKey -> interface digest
	DeclDigests     map[string]string            // this module's per-decl interface digests
	Module          *spec.ModuleIR
}

// DeclInterfaceCache caches checked modules keyed by raw source digest, profile,
// and the per-declaration interface digests of the imported declarations each
// module actually references. Comment edits, private body edits, and changes to
// unreferenced declarations in imported modules hit the cache without rechecking
// downstream importers.
type DeclInterfaceCache struct {
	mu      sync.RWMutex
	entries map[string]*cachedModuleEntry
	stats   CacheStats
}

// NewDeclInterfaceCache constructs an empty per-decl interface-digest cache.
func NewDeclInterfaceCache() *DeclInterfaceCache {
	return &DeclInterfaceCache{
		entries: map[string]*cachedModuleEntry{},
	}
}

// Stats returns a snapshot of cache hit, miss, and invalidation counters.
func (dc *DeclInterfaceCache) Stats() CacheStats {
	if dc == nil {
		return CacheStats{}
	}
	dc.mu.RLock()
	defer dc.mu.RUnlock()
	return dc.stats
}

// DeclDigests returns a copy of the cached per-declaration interface digests for module.
func (dc *DeclInterfaceCache) DeclDigests(module string) map[string]string {
	if dc == nil {
		return nil
	}
	dc.mu.RLock()
	defer dc.mu.RUnlock()
	ent, ok := dc.entries[module]
	if !ok || ent == nil {
		return nil
	}
	out := make(map[string]string, len(ent.DeclDigests))
	for k, v := range ent.DeclDigests {
		out[k] = v
	}
	return out
}

// Invalidate drops any cached entry for module.
func (dc *DeclInterfaceCache) Invalidate(module string) {
	if dc == nil {
		return
	}
	dc.mu.Lock()
	defer dc.mu.Unlock()
	if _, ok := dc.entries[module]; ok {
		delete(dc.entries, module)
		dc.stats.Invalidations++
	}
}

// ComputeDeclInterfaceDigests computes deterministic canonical per-declaration
// interface digests (domain "fari4.interface.v1") for mod. Implementation bodies,
// source spans, and comments are excluded so unrelated or internal-only edits
// keep exported declaration digests stable.
func ComputeDeclInterfaceDigests(mod *spec.ModuleIR) map[string]string {
	out := map[string]string{}
	if mod == nil {
		return out
	}
	derivesCanon := func(m map[spec.PredicateKind]bool) spec.CanonNode {
		keys := make([]string, 0, len(m))
		for k, v := range m {
			if v {
				keys = append(keys, string(k))
			}
		}
		sort.Strings(keys)
		ch := make([]spec.CanonNode, len(keys))
		for i, k := range keys {
			ch[i] = spec.CText(k)
		}
		return spec.CList(ch...)
	}
	bindersCanon := func(bs []spec.Binder) spec.CanonNode {
		ch := make([]spec.CanonNode, len(bs))
		for i, b := range bs {
			ch[i] = spec.CList(spec.CText(b.Name), spec.CText(b.Kind.String()))
		}
		return spec.CList(ch...)
	}
	boolText := func(b bool) spec.CanonNode {
		if b {
			return spec.CText("1")
		}
		return spec.CText("0")
	}

	for _, td := range mod.Types {
		ch := []spec.CanonNode{
			spec.CText("type"),
			boolText(td.Export),
			boolText(td.Opaque),
			spec.CText(td.ID.Module),
			spec.CText(td.ID.Name),
			bindersCanon(td.Params),
			derivesCanon(td.Derives),
		}
		// Transparent aliases expose their normalized body; opaques hide private representation.
		if !td.Opaque && td.Body != nil {
			ch = append(ch, spec.CText(td.Body.String()))
		}
		if h, err := spec.DomainHash(spec.DomainInterface, spec.CList(ch...)); err == nil {
			out[declInterfaceKey(mod.Module, "type", td.ID)] = h
		}
	}
	for _, rd := range mod.Records {
		ch := []spec.CanonNode{
			spec.CText("record"),
			boolText(rd.Export),
			spec.CText(rd.ID.Module),
			spec.CText(rd.ID.Name),
			bindersCanon(rd.Params),
			derivesCanon(rd.Derives),
			spec.CText(rd.Use.String()),
		}
		for _, f := range rd.Fields {
			ft := ""
			if f.Type != nil {
				ft = f.Type.String()
			}
			ch = append(ch, spec.CList(spec.CText(f.Name), spec.CText(ft), spec.CUint(uint64(f.FieldID))))
		}
		if h, err := spec.DomainHash(spec.DomainInterface, spec.CList(ch...)); err == nil {
			out[declInterfaceKey(mod.Module, "record", rd.ID)] = h
		}
	}
	for _, cd := range mod.Choices {
		ch := []spec.CanonNode{
			spec.CText("choice"),
			boolText(cd.Export),
			spec.CText(cd.ID.Module),
			spec.CText(cd.ID.Name),
			bindersCanon(cd.Params),
			derivesCanon(cd.Derives),
			spec.CText(cd.Use.String()),
			boolText(cd.IsGADT),
		}
		for _, v := range cd.Variants {
			vch := []spec.CanonNode{spec.CText(v.Name), spec.CUint(uint64(v.Tag)), bindersCanon(v.Exist)}
			for _, f := range v.Fields {
				ft := ""
				if f.Type != nil {
					ft = f.Type.String()
				}
				vch = append(vch, spec.CList(spec.CText(f.Name), spec.CText(ft), spec.CUint(uint64(f.FieldID))))
			}
			for _, ra := range v.RetArgs {
				vch = append(vch, spec.CText(ra.String()))
			}
			ch = append(ch, spec.CList(vch...))
		}
		if h, err := spec.DomainHash(spec.DomainInterface, spec.CList(ch...)); err == nil {
			out[declInterfaceKey(mod.Module, "choice", cd.ID)] = h
		}
	}
	for _, pd := range mod.Protocols {
		ch := []spec.CanonNode{
			spec.CText("protocol"),
			boolText(pd.Export),
			spec.CText(pd.ID.Module),
			spec.CText(pd.ID.Name),
			bindersCanon(pd.Params),
			spec.CText(strings.Join(pd.Roles, ",")),
			spec.CText(strings.Join(pd.Terminals, ",")),
		}
		for _, tr := range pd.Transitions {
			pt := ""
			if tr.Payload != nil {
				pt = tr.Payload.String()
			}
			ch = append(ch, spec.CList(
				spec.CText(tr.From),
				boolText(tr.Deadline),
				spec.CText(tr.Sender),
				spec.CText(tr.Receiver),
				spec.CText(tr.Act),
				spec.CText(pt),
				spec.CText(tr.CodecID),
				spec.CText(tr.RefLabel),
				spec.CText(tr.To),
			))
		}
		if h, err := spec.DomainHash(spec.DomainInterface, spec.CList(ch...)); err == nil {
			out[declInterfaceKey(mod.Module, "protocol", pd.ID)] = h
		}
	}
	for _, r := range mod.Refrains {
		ch := []spec.CanonNode{
			spec.CText("refrain"),
			boolText(r.Export),
			boolText(r.IsDecision),
			spec.CText(r.Name),
			bindersCanon(r.Params),
		}
		for _, w := range r.Where {
			if w.Constraint != nil {
				ch = append(ch, spec.CList(spec.CText("c"), spec.CText(w.Constraint.String())))
			} else if w.Kind == spec.PredLacks {
				ch = append(ch, spec.CList(spec.CText("lacks"), spec.CText(w.RowVar), spec.CText(w.Field)))
			} else {
				ta := ""
				if w.TypeArg != nil {
					ta = w.TypeArg.String()
				}
				ch = append(ch, spec.CList(spec.CText(string(w.Kind)), spec.CText(ta)))
			}
		}
		for _, a := range r.Args {
			at := ""
			if a.Type != nil {
				at = a.Type.String()
			}
			ch = append(ch, spec.CList(spec.CText(a.Name), spec.CText(at)))
		}
		retStr := "Unit"
		if r.Ret != nil {
			retStr = r.Ret.String()
		}
		ch = append(ch, spec.CText(retStr), spec.CText(r.Effects.String()))
		if r.Depth != nil {
			ch = append(ch, spec.CUint(*r.Depth))
		}
		ch = append(ch,
			spec.CText(r.Control.CaptureLabel.String()),
			spec.CText(r.Control.RequiredSink.String()),
			boolText(r.Control.HasLatentSink),
		)
		if len(r.Cost.Cumulative) > 0 {
			cks := make([]string, 0, len(r.Cost.Cumulative))
			for k := range r.Cost.Cumulative {
				cks = append(cks, k)
			}
			sort.Strings(cks)
			for _, k := range cks {
				if v := r.Cost.Cumulative[k]; v != nil {
					ch = append(ch, spec.CList(spec.CText("cost:"+k), spec.CText(v.String())))
				}
			}
		}
		if h, err := spec.DomainHash(spec.DomainInterface, spec.CList(ch...)); err == nil {
			out["refrain:"+r.Name] = h
		}
	}
	for _, in := range mod.Inputs {
		it := ""
		if in.Type != nil {
			it = in.Type.String()
		}
		if h, err := spec.DomainHash(spec.DomainInterface, spec.CList(spec.CText("input"), spec.CText(in.Name), spec.CText(it))); err == nil {
			out["input:"+in.Name] = h
		}
	}
	return out
}

type resolvedImport struct {
	Path                string
	Alias               string
	Hash                string
	Span                spec.Span
	Mod                 *spec.ModuleIR
	DeclDigests         map[string]string
	ExportedNamesDigest string
	ExportRef           map[string]*refrainSig
	ExportRefIR         map[string]*spec.RefrainIR
	ExportRec           map[string]*spec.RecordDefIR
	ExportCh            map[string]*spec.ChoiceDefIR
	ExportTy            map[string]*spec.TypeDefIR
	ExportProto         map[string]*spec.ProtocolDefIR
	ExportCtors         map[string][]*ctorEntry
	PrivateSyms         map[string]bool
}

type importSession struct {
	imports     []*resolvedImport
	byPath      map[string]*resolvedImport
	byAlias     map[string]*resolvedImport
	symOrigin   map[string]*resolvedImport // unqualified injected symbol -> source import
	usedDecls   map[string]map[string]string
}

var checkerImportStore sync.Map // *checker -> *importSession

func (c *checker) setImportSession(sess *importSession) {
	if sess != nil {
		checkerImportStore.Store(c, sess)
	}
}

func (c *checker) getImportSession() *importSession {
	if v, ok := checkerImportStore.Load(c); ok {
		return v.(*importSession)
	}
	return nil
}

func (c *checker) releaseImportSession() {
	checkerImportStore.Delete(c)
}

func (s *importSession) markUsed(imp *resolvedImport, declKey string) {
	if s == nil || imp == nil || declKey == "" {
		return
	}
	if s.usedDecls == nil {
		s.usedDecls = map[string]map[string]string{}
	}
	if s.usedDecls[imp.Path] == nil {
		s.usedDecls[imp.Path] = map[string]string{}
	}
	if d, ok := imp.DeclDigests[declKey]; ok {
		s.usedDecls[imp.Path][declKey] = d
		return
	}
	// Sound fallback: if a referenced decl key is absent from per-decl digests,
	// depend on the imported module's full InterfaceDigest instead of dropping it.
	if imp.Mod != nil {
		s.usedDecls[imp.Path][moduleInterfaceSentinelKey] = imp.Mod.Interface.InterfaceDigest
	}
}

func defaultImportAlias(impPath string) string {
	base := path.Base(strings.TrimSuffix(impPath, ".fari"))
	if base == "" || base == "." || base == "/" {
		return impPath
	}
	return base
}

func fileModuleKey(file *spec.File) string {
	if file == nil {
		return ""
	}
	if file.Module != "" {
		return file.Module
	}
	if file.Source != nil && file.Source.Name != "" {
		return file.Source.Name
	}
	return "main"
}

func rawFileDigest(file *spec.File) string {
	if file != nil && file.Source != nil {
		if file.Source.SHA256 != "" {
			return file.Source.SHA256
		}
		if len(file.Source.Bytes) > 0 {
			sum := sha256.Sum256(file.Source.Bytes)
			return hex.EncodeToString(sum[:])
		}
	}
	// Fallback structural digest when synthetic AST has no Raw bytes.
	var b strings.Builder
	if file != nil {
		b.WriteString(file.Module)
		for _, d := range file.Decls {
			fmt.Fprintf(&b, "|%T", d)
		}
		fmt.Fprintf(&b, "|stmts=%d", len(file.Stmts))
	}
	sum := sha256.Sum256([]byte(b.String()))
	return hex.EncodeToString(sum[:])
}

func profileCacheKey(prof spec.Profile) string {
	p := effectiveProfile(prof)
	return fmt.Sprintf("%s|%s|%d|%d|%d|%d", p.Name, p.Target, p.MaxDecls, p.MaxStaticBinders, p.MaxTypeNesting, p.MaxTypeNodes)
}

// CheckWithImports checks file together with its transitive acyclic ImportDecl
// graph resolved via resolve. When cache is non-nil, modules whose source bytes,
// profile, import bindings, and referenced imported per-declaration interface
// digests are unchanged are reused without rechecking.
func CheckWithImports(
	file *spec.File,
	deps spec.CheckerDeps,
	prof spec.Profile,
	resolve ModuleResolver,
	cache *DeclInterfaceCache,
) (*spec.ModuleIR, spec.DiagList) {
	if file == nil {
		return nil, spec.DiagList{spec.NewDiag(spec.ErrSyntax, spec.Span{}, "nil source file")}
	}
	rootKey := fileModuleKey(file)
	return checkWithImportsDFS(rootKey, file, deps, prof, resolve, cache, map[string]int{}, nil, map[string]*spec.ModuleIR{})
}

func checkWithImportsDFS(
	modKey string,
	file *spec.File,
	deps spec.CheckerDeps,
	prof spec.Profile,
	resolve ModuleResolver,
	cache *DeclInterfaceCache,
	state map[string]int, // 0=unvisited, 1=visiting, 2=done
	stack []string,
	inRun map[string]*spec.ModuleIR,
) (*spec.ModuleIR, spec.DiagList) {
	state[modKey] = 1
	stack = append(stack, modKey)
	defer func() {
		state[modKey] = 2
	}()

	var diags spec.DiagList
	var bindings []cachedImportBinding
	resolved := make([]*resolvedImport, 0)
	byPath := map[string]*resolvedImport{}
	byAlias := map[string]*resolvedImport{}
	seenPaths := map[string]spec.Span{}
	seenAliases := map[string]spec.Span{}

	for _, d := range file.Decls {
		imp, ok := d.(*spec.ImportDecl)
		if !ok || imp == nil {
			continue
		}
		if strings.TrimSpace(imp.Path) == "" {
			diags.Add(spec.NewDiag(spec.ErrType, imp.Span, "import path cannot be empty"))
			continue
		}
		if prev, dup := seenPaths[imp.Path]; dup {
			diags.Add(spec.NewDiag(spec.ErrType, imp.Span, "duplicate import %q", imp.Path).
				WithRelated(prev, "previously imported here"))
			continue
		}
		seenPaths[imp.Path] = imp.Span
		alias := imp.Alias
		if alias == "" {
			alias = defaultImportAlias(imp.Path)
		}
		if imp.Alias != "" {
			if prev, dup := seenAliases[imp.Alias]; dup {
				diags.Add(spec.NewDiag(spec.ErrType, imp.Span, "duplicate import alias %q", imp.Alias).
					WithRelated(prev, "previously bound here"))
				continue
			}
			seenAliases[imp.Alias] = imp.Span
		}

		// Acyclic DFS check (F4-RECUR).
		if state[imp.Path] == 1 {
			cycleStart := 0
			for i, s := range stack {
				if s == imp.Path {
					cycleStart = i
					break
				}
			}
			chain := append(append([]string(nil), stack[cycleStart:]...), imp.Path)
			diags.Add(spec.NewDiag(spec.ErrRecur, imp.Span, "cyclic module import: %s", strings.Join(chain, " -> ")))
			continue
		}

		var impMod *spec.ModuleIR
		if prevMod, ok := inRun[imp.Path]; ok {
			impMod = prevMod
		} else {
			if resolve == nil {
				diags.Add(spec.NewDiag(spec.ErrType, imp.Span, "unresolved import %q: no module resolver configured", imp.Path))
				continue
			}
			impFile, err := resolve(imp.Path)
			if err != nil || impFile == nil {
				diags.Add(spec.NewDiag(spec.ErrType, imp.Span, "unresolved import %q: %v", imp.Path, err))
				continue
			}
			if impFile.Module == "" {
				impFile.Module = imp.Path
			}
			m, subDiags := checkWithImportsDFS(imp.Path, impFile, deps, prof, resolve, cache, state, stack, inRun)
			if subDiags.HasErrors() {
				diags.Add(subDiags...)
				continue
			}
			impMod = m
			inRun[imp.Path] = impMod
		}

		// Verify optional locked hash against imported module's InterfaceDigest or SourceDigest.
		if imp.Hash != "" {
			if imp.Hash != impMod.Interface.InterfaceDigest && imp.Hash != impMod.Interface.SourceDigest {
				diags.Add(spec.NewDiag(
					spec.ErrProof,
					imp.Span,
					"import %q hash mismatch: locked %s, got interface %s",
					imp.Path, imp.Hash, impMod.Interface.InterfaceDigest,
				))
				continue
			}
		}

		ri := buildResolvedImport(imp, alias, impMod)
		resolved = append(resolved, ri)
		byPath[imp.Path] = ri
		byAlias[alias] = ri
		bindings = append(bindings, cachedImportBinding{
			Path:                imp.Path,
			Alias:               alias,
			Hash:                imp.Hash,
			ExportedNamesDigest: ri.ExportedNamesDigest,
		})
	}

	if diags.HasErrors() {
		return nil, diags.GroupSecondary()
	}

	rawDigest := rawFileDigest(file)
	profKey := profileCacheKey(prof)

	// Incremental per-decl interface-digest cache lookup.
	if cache != nil {
		cache.mu.Lock()
		if ent, ok := cache.entries[modKey]; ok && ent != nil {
			if cacheEntryValid(ent, rawDigest, profKey, bindings, byPath) {
				cache.stats.Hits++
				mod := ent.Module
				cache.mu.Unlock()
				inRun[modKey] = mod
				return mod, nil
			}
			cache.stats.Invalidations++
		}
		cache.stats.Misses++
		cache.mu.Unlock()
	}

	sess := &importSession{
		imports:   resolved,
		byPath:    byPath,
		byAlias:   byAlias,
		symOrigin: map[string]*resolvedImport{},
		usedDecls: map[string]map[string]string{},
	}

	c := newChecker(file, deps, prof)
	c.setImportSession(sess)
	defer c.releaseImportSession()
	c.checkFile()
	c.diags.Sort()
	if c.diags.HasErrors() {
		return c.mod, c.diags.GroupSecondary()
	}

	inRun[modKey] = c.mod
	if cache != nil {
		usedCopy := make(map[string]map[string]string, len(sess.usedDecls))
		for p, dm := range sess.usedDecls {
			inner := make(map[string]string, len(dm))
			for k, v := range dm {
				inner[k] = v
			}
			usedCopy[p] = inner
		}
		ent := &cachedModuleEntry{
			RawSourceDigest: rawDigest,
			ProfileKey:      profKey,
			Imports:         bindings,
			UsedImportDecls: usedCopy,
			DeclDigests:     ComputeDeclInterfaceDigests(c.mod),
			Module:          c.mod,
		}
		cache.mu.Lock()
		cache.entries[modKey] = ent
		cache.mu.Unlock()
	}
	return c.mod, nil
}

func cacheEntryValid(
	ent *cachedModuleEntry,
	rawDigest, profKey string,
	bindings []cachedImportBinding,
	byPath map[string]*resolvedImport,
) bool {
	if ent.RawSourceDigest != rawDigest || ent.ProfileKey != profKey {
		return false
	}
	if len(ent.Imports) != len(bindings) {
		return false
	}
	for i := range bindings {
		if ent.Imports[i] != bindings[i] {
			return false
		}
	}
	for impPath, used := range ent.UsedImportDecls {
		ri, ok := byPath[impPath]
		if !ok {
			return false
		}
		for declKey, wantDigest := range used {
			if declKey == moduleInterfaceSentinelKey {
				if ri.Mod == nil || ri.Mod.Interface.InterfaceDigest != wantDigest {
					return false
				}
				continue
			}
			if gotDigest, ok := ri.DeclDigests[declKey]; !ok || gotDigest != wantDigest {
				return false
			}
		}
	}
	return true
}

func buildResolvedImport(imp *spec.ImportDecl, alias string, mod *spec.ModuleIR) *resolvedImport {
	ri := &resolvedImport{
		Path:        imp.Path,
		Alias:       alias,
		Hash:        imp.Hash,
		Span:        imp.Span,
		Mod:         mod,
		DeclDigests: ComputeDeclInterfaceDigests(mod),
		ExportRef:   map[string]*refrainSig{},
		ExportRefIR: map[string]*spec.RefrainIR{},
		ExportRec:   map[string]*spec.RecordDefIR{},
		ExportCh:    map[string]*spec.ChoiceDefIR{},
		ExportTy:    map[string]*spec.TypeDefIR{},
		ExportProto: map[string]*spec.ProtocolDefIR{},
		ExportCtors: map[string][]*ctorEntry{},
		PrivateSyms: map[string]bool{},
	}
	for i := range mod.Types {
		td := mod.Types[i]
		if td.Export {
			cp := td
			ri.ExportTy[td.ID.Name] = &cp
		} else if td.ID.Module == mod.Module {
			ri.PrivateSyms[td.ID.Name] = true
		}
	}
	for i := range mod.Records {
		rd := mod.Records[i]
		if rd.Export {
			cp := rd
			ri.ExportRec[rd.ID.Name] = &cp
		} else if rd.ID.Module == mod.Module {
			ri.PrivateSyms[rd.ID.Name] = true
		}
	}
	for i := range mod.Choices {
		cd := mod.Choices[i]
		if cd.Export {
			cp := cd
			ri.ExportCh[cd.ID.Name] = &cp
			for vi := range cp.Variants {
				vptr := &cp.Variants[vi]
				ri.ExportCtors[vptr.Name] = append(ri.ExportCtors[vptr.Name], &ctorEntry{Choice: &cp, Variant: vptr})
			}
		} else if cd.ID.Module == mod.Module {
			ri.PrivateSyms[cd.ID.Name] = true
		}
	}
	for i := range mod.Protocols {
		pd := mod.Protocols[i]
		if pd.Export {
			cp := pd
			ri.ExportProto[pd.ID.Name] = &cp
		} else if pd.ID.Module == mod.Module {
			ri.PrivateSyms[pd.ID.Name] = true
		}
	}
	for i := range mod.Refrains {
		r := mod.Refrains[i]
		if r.Export || r.IsDecision {
			cp := r
			ri.ExportRefIR[r.Name] = &cp
			ri.ExportRef[r.Name] = &refrainSig{
				Name:       r.Name,
				Export:     false,
				IsDecision: r.IsDecision,
				Params:     append([]spec.Binder(nil), r.Params...),
				Where:      append([]spec.Predicate(nil), r.Where...),
				Args:       append([]spec.ParamIR(nil), r.Args...),
				Ret:        r.Ret,
				Effects:    r.Effects,
				Depth:      r.Depth,
				Span:       r.Span,
			}
		} else {
			ri.PrivateSyms[r.Name] = true
		}
	}
	ri.ExportedNamesDigest = computeExportedNamesDigest(ri)
	return ri
}

// computeExportedNamesDigest hashes the exact set of exported symbol names
// (types, records, choices, variant constructors, protocols, refrains) of ri.
// Comparing this per import prevents stale cache hits on unqualified name
// capture while still allowing cache hits when an import edits comments,
// private bodies, private decls, or signatures of existing unused exports.
func computeExportedNamesDigest(ri *resolvedImport) string {
	names := make([]string, 0, len(ri.ExportTy)+len(ri.ExportRec)+len(ri.ExportCh)+len(ri.ExportCtors)+len(ri.ExportProto)+len(ri.ExportRef))
	for name := range ri.ExportTy {
		names = append(names, "type:"+name)
	}
	for name := range ri.ExportRec {
		names = append(names, "record:"+name)
	}
	for name := range ri.ExportCh {
		names = append(names, "choice:"+name)
	}
	for ctorName, entries := range ri.ExportCtors {
		for _, e := range entries {
			choiceName := ""
			if e != nil && e.Choice != nil {
				choiceName = e.Choice.ID.Name
			}
			names = append(names, "ctor:"+ctorName+":"+choiceName)
		}
	}
	for name := range ri.ExportProto {
		names = append(names, "protocol:"+name)
	}
	for name := range ri.ExportRef {
		names = append(names, "refrain:"+name)
	}
	sort.Strings(names)
	ch := make([]spec.CanonNode, 0, len(names)+1)
	ch = append(ch, spec.CText("exported_names"))
	for _, n := range names {
		ch = append(ch, spec.CText(n))
	}
	h, err := spec.DomainHash(spec.DomainInterface, spec.CList(ch...))
	if err != nil {
		return strings.Join(names, "|")
	}
	return h
}

func (c *checker) injectImportedDecls() {
	sess := c.getImportSession()
	if sess == nil {
		return
	}
	localTypeName := func(name string) bool {
		if _, ok := c.typeDecls[name]; ok {
			return true
		}
		if _, ok := c.recordDecls[name]; ok {
			return true
		}
		if _, ok := c.choiceDecls[name]; ok {
			return true
		}
		if _, ok := c.protocolDecls[name]; ok {
			return true
		}
		return false
	}
	localValName := func(name string) bool {
		if _, ok := c.refrainDecls[name]; ok {
			return true
		}
		if _, ok := c.inputDecls[name]; ok {
			return true
		}
		return false
	}

	for _, ri := range sess.imports {
		for name, td := range ri.ExportTy {
			if localTypeName(name) {
				continue
			}
			if _, exists := c.typeDefs[name]; !exists {
				cp := *td
				cp.Export = false
				c.typeDefs[name] = &cp
				c.typeDecls[name] = &spec.TypeDecl{Name: name, Opaque: cp.Opaque, Span: cp.Span}
				sess.symOrigin["type:"+name] = ri
			}
		}
		for name, rd := range ri.ExportRec {
			if localTypeName(name) {
				continue
			}
			if _, exists := c.recordDefs[name]; !exists {
				cp := *rd
				cp.Export = false
				c.recordDefs[name] = &cp
				sess.symOrigin["record:"+name] = ri
			}
		}
		for name, cd := range ri.ExportCh {
			if localTypeName(name) {
				continue
			}
			if _, exists := c.choiceDefs[name]; !exists {
				cp := *cd
				cp.Export = false
				c.choiceDefs[name] = &cp
				sess.symOrigin["choice:"+name] = ri
				for vi := range cp.Variants {
					vptr := &cp.Variants[vi]
					c.ctorIndex[vptr.Name] = append(c.ctorIndex[vptr.Name], &ctorEntry{Choice: &cp, Variant: vptr})
					sess.symOrigin["ctor:"+vptr.Name] = ri
				}
			}
		}
		for name, pd := range ri.ExportProto {
			if localTypeName(name) {
				continue
			}
			if _, exists := c.protocolDefs[name]; !exists {
				cp := *pd
				cp.Export = false
				c.protocolDefs[name] = &cp
				sess.symOrigin["protocol:"+name] = ri
			}
		}
		for name, sig := range ri.ExportRef {
			if localValName(name) {
				continue
			}
			if _, exists := c.refrainSigs[name]; !exists {
				c.refrainSigs[name] = sig
				sess.symOrigin["refrain:"+name] = ri
			}
		}
	}
}

// attachUsedImportsToModule records per-decl import dependencies used by c.file/c.mod
// and embeds non-exported copies of referenced imported declarations (with remapped
// proof certificates) so inference-free Recheck succeeds on the checked module.
func (c *checker) attachUsedImportsToModule() {
	sess := c.getImportSession()
	if sess == nil {
		return
	}

	// 1. Record AST-level type references (including transparent aliases that expand away in IR).
	var walkASTType func(spec.TypeExpr)
	walkASTType = func(te spec.TypeExpr) {
		if te == nil {
			return
		}
		switch x := te.(type) {
		case *spec.NamedTypeExpr:
			if x.Module != "" {
				if ri := sess.byAlias[x.Module]; ri != nil {
					for _, kind := range []string{"type:", "record:", "choice:", "protocol:"} {
						if _, ok := ri.DeclDigests[kind+x.Name]; ok {
							sess.markUsed(ri, kind+x.Name)
						}
					}
				}
			} else {
				for _, kind := range []string{"type:", "record:", "choice:", "protocol:"} {
					if ri := sess.symOrigin[kind+x.Name]; ri != nil {
						sess.markUsed(ri, kind+x.Name)
					}
				}
			}
			for _, a := range x.Args {
				walkASTType(a.Type)
			}
		case *spec.TupleTypeExpr:
			for _, e := range x.Elems {
				walkASTType(e)
			}
		case *spec.RecordTypeExpr:
			for _, f := range x.Fields {
				walkASTType(f.Type)
			}
		case *spec.FnTypeExpr:
			for _, p := range x.Params {
				walkASTType(p)
			}
			walkASTType(x.Ret)
		case *spec.LabeledTypeExpr:
			walkASTType(x.Inner)
		case *spec.ExistsTypeExpr:
			for _, w := range x.Where {
				for _, a := range w.Args {
					walkASTType(a.Type)
				}
			}
			walkASTType(x.Body)
		}
	}
	var walkASTExpr func(spec.Expr)
	var walkASTStmts func([]spec.Stmt)
	walkASTExpr = func(ex spec.Expr) {
		if ex == nil {
			return
		}
		switch e := ex.(type) {
		case *spec.AscribeExpr:
			walkASTType(e.Type)
			walkASTExpr(e.Expr)
		case *spec.ClosureExpr:
			for _, p := range e.Params {
				walkASTType(p.Type)
			}
			walkASTType(e.Ret)
			walkASTExpr(e.Body)
			walkASTStmts(e.Stmts)
		case *spec.PackExpr:
			walkASTType(e.Witness.Type)
			walkASTExpr(e.Value)
		case *spec.OpenExpr:
			walkASTExpr(e.Target)
			walkASTExpr(e.Body)
		case *spec.CallExpr:
			walkASTExpr(e.Callee)
			for _, ta := range e.TypeArgs {
				walkASTType(ta.Type)
			}
			for _, a := range e.Args {
				walkASTExpr(a)
			}
		case *spec.RecordExpr:
			if e.TypeName != "" {
				if ri := sess.symOrigin["record:"+e.TypeName]; ri != nil {
					sess.markUsed(ri, "record:"+e.TypeName)
				}
			}
			walkASTExpr(e.Spread)
			for _, f := range e.Fields {
				walkASTExpr(f.Value)
			}
		case *spec.TupleExpr:
			for _, el := range e.Elems {
				walkASTExpr(el)
			}
		case *spec.ListExpr:
			for _, el := range e.Elems {
				walkASTExpr(el)
			}
		case *spec.FieldAccessExpr:
			walkASTExpr(e.Target)
		case *spec.UnaryExpr:
			walkASTExpr(e.Expr)
		case *spec.BinaryExpr:
			walkASTExpr(e.Left)
			walkASTExpr(e.Right)
		case *spec.IfExpr:
			walkASTExpr(e.Cond)
			walkASTExpr(e.Then)
			walkASTExpr(e.Else)
		case *spec.MatchExpr:
			for _, sc := range e.Scrutinees {
				walkASTExpr(sc)
			}
			for _, arm := range e.Arms {
				walkASTExpr(arm.Guard)
				walkASTExpr(arm.Body)
				walkASTStmts(arm.Stmts)
			}
		case *spec.FrameExpr:
			walkASTExpr(e.Payload)
		case *spec.SendActorExpr:
			walkASTExpr(e.Target)
			walkASTExpr(e.Payload)
		}
	}
	walkASTStmts = func(stmts []spec.Stmt) {
		for _, st := range stmts {
			if st == nil {
				continue
			}
			switch s := st.(type) {
			case *spec.BindStmt:
				walkASTType(s.Type)
				walkASTExpr(s.Value)
			case *spec.ReturnStmt:
				walkASTExpr(s.Value)
			case *spec.ExprStmt:
				walkASTExpr(s.Expr)
			case *spec.IfStmt:
				walkASTExpr(s.Cond)
				walkASTStmts(s.Then)
				walkASTStmts(s.Else)
			case *spec.RepeatStmt:
				walkASTStmts(s.Body)
			case *spec.UsingStmt:
				walkASTExpr(s.Value)
				walkASTStmts(s.Body)
			case *spec.ScopeStmt:
				walkASTExpr(s.Issuer)
				walkASTStmts(s.Body)
			case *spec.OpenStmt:
				walkASTExpr(s.Target)
				walkASTStmts(s.Body)
			case *spec.ExpectStmt:
				walkASTExpr(s.Cond)
			case *spec.RecourseHandlerStmt:
				walkASTStmts(s.Body)
				walkASTStmts(s.Handler)
			case *spec.EncoreStmt:
				walkASTStmts(s.Body)
				walkASTStmts(s.Handler)
			case *spec.RulingStmt:
				walkASTExpr(s.Payload)
				walkASTExpr(s.Reason)
			case *spec.RecourseNoteStmt:
				walkASTExpr(s.Value)
			case *spec.FailStmt:
				walkASTExpr(s.Message)
			case *spec.FrameStmt:
				walkASTExpr(s.Payload)
			case *spec.ServeStmt:
				walkASTExpr(s.Value)
			}
		}
	}
	for _, d := range c.file.Decls {
		switch x := d.(type) {
		case *spec.TypeDecl:
			walkASTType(x.Body)
		case *spec.RecordDecl:
			for _, f := range x.Fields {
				walkASTType(f.Type)
			}
		case *spec.ChoiceDecl:
			for _, v := range x.Variants {
				for _, f := range v.Payload {
					walkASTType(f.Type)
				}
				walkASTType(v.Returns)
			}
		case *spec.ProtocolDecl:
			for _, tr := range x.Transitions {
				walkASTType(tr.Payload)
			}
		case *spec.RefrainDecl:
			for _, a := range x.Args {
				walkASTType(a.Type)
			}
			for _, w := range x.Where {
				for _, a := range w.Args {
					walkASTType(a.Type)
				}
			}
			walkASTType(x.Ret)
			walkASTStmts(x.Body)
		case *spec.InputDecl:
			walkASTType(x.Type)
			walkASTExpr(x.Default)
		case *spec.ActorDecl:
			for _, h := range x.Handlers {
				walkASTStmts(h.Body)
			}
		}
	}
	walkASTStmts(c.file.Stmts)

	// 2. Scan checked ModuleIR for referenced imported nominals and refrains.
	usedRefrains := map[string]bool{}
	usedNominals := map[spec.NominalID]bool{}
	var walkType func(spec.Type)
	walkType = func(t spec.Type) {
		if t == nil {
			return
		}
		t = spec.Deref(t)
		t, _ = spec.UnwrapLabel(t)
		switch x := t.(type) {
		case *spec.TNominal:
			usedNominals[x.ID] = true
			for _, a := range x.Args {
				if a.Type != nil {
					walkType(a.Type)
				}
				if a.Row != nil {
					walkType(a.Row)
				}
			}
		case *spec.TOption:
			walkType(x.Elem)
		case *spec.TResult:
			walkType(x.Ok)
			walkType(x.Err)
		case *spec.TSeq:
			walkType(x.Elem)
		case *spec.TTuple:
			for _, e := range x.Elems {
				walkType(e)
			}
		case *spec.TRecord:
			for _, f := range x.Fields {
				walkType(f.Type)
			}
		case *spec.TFn:
			for _, p := range x.Params {
				walkType(p)
			}
			walkType(x.Ret)
		case *spec.TExists:
			walkType(x.Body)
		}
	}
	var walkIR func(spec.ExprIR)
	walkIR = func(ir spec.ExprIR) {
		if ir == nil {
			return
		}
		walkType(ir.IRType())
		switch e := ir.(type) {
		case *spec.IRApply:
			if e.FnName != "" {
				usedRefrains[e.FnName] = true
			}
			if v, ok := e.Callee.(*spec.IRVar); ok {
				usedRefrains[v.Name] = true
			}
			walkIR(e.Callee)
			for _, a := range e.Args {
				walkIR(a)
			}
		case *spec.IRVar:
			if _, ok := sess.symOrigin["refrain:"+e.Name]; ok {
				usedRefrains[e.Name] = true
			}
		case *spec.IRCtor:
			usedNominals[e.Choice] = true
			for _, a := range e.Args {
				walkIR(a)
			}
		case *spec.IRRecord:
			if e.Nominal != nil {
				usedNominals[*e.Nominal] = true
			}
			for _, f := range e.Fields {
				walkIR(f.Value)
			}
		case *spec.IRLet:
			walkIR(e.Value)
			walkIR(e.Body)
		case *spec.IRSeq:
			for _, s := range e.Steps {
				walkIR(s)
			}
		case *spec.IRIf:
			walkIR(e.Cond)
			walkIR(e.Then)
			walkIR(e.Else)
		case *spec.IRCase:
			for _, sc := range e.Scrutinees {
				walkIR(sc)
			}
			for _, a := range e.Arms {
				walkIR(a.Guard)
				walkIR(a.Body)
			}
		case *spec.IRPrim:
			for _, a := range e.Args {
				walkIR(a)
			}
		case *spec.IRTuple:
			for _, el := range e.Elems {
				walkIR(el)
			}
		case *spec.IRList:
			for _, el := range e.Elems {
				walkIR(el)
			}
		case *spec.IRField:
			walkIR(e.Target)
		case *spec.IRCoerce:
			walkIR(e.Value)
		case *spec.IRReturn:
			walkIR(e.Value)
		case *spec.IRClosure:
			walkIR(e.Body)
		case *spec.IRPack:
			walkIR(e.Value)
		case *spec.IROpen:
			walkIR(e.Target)
			walkIR(e.Body)
		case *spec.IRHandle:
			walkIR(e.Body)
			walkIR(e.Handler)
		case *spec.IREncore:
			walkIR(e.Body)
			walkIR(e.Handler)
		case *spec.IRRepeat:
			walkIR(e.Body)
		case *spec.IRUsing:
			walkIR(e.Value)
			walkIR(e.Body)
		case *spec.IRScope:
			walkIR(e.Issuer)
			walkIR(e.Body)
		case *spec.IRFail:
			walkIR(e.Message)
			walkIR(e.Payload)
		case *spec.IRFrameSend:
			walkIR(e.Payload)
		case *spec.IRServe:
			walkIR(e.Value)
		}
	}
	for _, r := range c.mod.Refrains {
		for _, a := range r.Args {
			walkType(a.Type)
		}
		for _, w := range r.Where {
			walkType(w.TypeArg)
		}
		walkType(r.Ret)
		walkIR(r.Body)
	}
	for _, in := range c.mod.Inputs {
		walkType(in.Type)
		walkIR(in.Default)
	}
	for _, tl := range c.mod.TopLevel {
		walkIR(tl)
	}
	for _, rd := range c.mod.Records {
		for _, f := range rd.Fields {
			walkType(f.Type)
		}
	}
	for _, cd := range c.mod.Choices {
		for _, v := range cd.Variants {
			for _, f := range v.Fields {
				walkType(f.Type)
			}
			for _, ra := range v.RetArgs {
				walkType(ra.Type)
				walkType(ra.Row)
			}
		}
	}
	for _, td := range c.mod.Types {
		walkType(td.Body)
	}
	for _, pd := range c.mod.Protocols {
		for _, tr := range pd.Transitions {
			walkType(tr.Payload)
		}
	}

	// Index existing local module IR definitions to avoid duplicates.
	hasType := map[spec.NominalID]bool{}
	for _, td := range c.mod.Types {
		hasType[td.ID] = true
	}
	hasRec := map[spec.NominalID]bool{}
	for _, rd := range c.mod.Records {
		hasRec[rd.ID] = true
	}
	hasCh := map[spec.NominalID]bool{}
	for _, cd := range c.mod.Choices {
		hasCh[cd.ID] = true
	}
	hasProto := map[spec.NominalID]bool{}
	for _, pd := range c.mod.Protocols {
		hasProto[pd.ID] = true
	}
	hasRef := map[string]bool{}
	for _, r := range c.mod.Refrains {
		hasRef[r.Name] = true
	}

	// Transitively close over referenced imported refrains & nominals so Recheck has full definitions.
	changed := true
	for changed {
		changed = false
		for _, ri := range sess.imports {
			for _, td := range ri.Mod.Types {
				if usedNominals[td.ID] {
					sess.markUsed(ri, declInterfaceKey(ri.Mod.Module, "type", td.ID))
					if !hasType[td.ID] {
						cp := td
						cp.Export = false
						c.mod.Types = append(c.mod.Types, cp)
						hasType[td.ID] = true
						walkType(cp.Body)
						changed = true
					}
				}
			}
			for _, rd := range ri.Mod.Records {
				if usedNominals[rd.ID] {
					sess.markUsed(ri, declInterfaceKey(ri.Mod.Module, "record", rd.ID))
					if !hasRec[rd.ID] {
						cp := rd
						cp.Export = false
						c.mod.Records = append(c.mod.Records, cp)
						hasRec[rd.ID] = true
						for _, f := range cp.Fields {
							walkType(f.Type)
						}
						changed = true
					}
				}
			}
			for _, cd := range ri.Mod.Choices {
				if usedNominals[cd.ID] {
					sess.markUsed(ri, declInterfaceKey(ri.Mod.Module, "choice", cd.ID))
					if !hasCh[cd.ID] {
						cp := cd
						cp.Export = false
						c.mod.Choices = append(c.mod.Choices, cp)
						hasCh[cd.ID] = true
						for _, v := range cp.Variants {
							for _, f := range v.Fields {
								walkType(f.Type)
							}
							for _, ra := range v.RetArgs {
								walkType(ra.Type)
								walkType(ra.Row)
							}
						}
						changed = true
					}
				}
			}
			for _, pd := range ri.Mod.Protocols {
				if usedNominals[pd.ID] {
					sess.markUsed(ri, declInterfaceKey(ri.Mod.Module, "protocol", pd.ID))
					if !hasProto[pd.ID] {
						cp := pd
						cp.Export = false
						c.mod.Protocols = append(c.mod.Protocols, cp)
						hasProto[pd.ID] = true
						for _, tr := range cp.Transitions {
							walkType(tr.Payload)
						}
						changed = true
					}
				}
			}
			for _, r := range ri.Mod.Refrains {
				if usedRefrains[r.Name] {
					sess.markUsed(ri, "refrain:"+r.Name)
					if !hasRef[r.Name] {
						cp := r
						cp.Export = false
						cp.IsDecision = false
						// Copy referenced proof certs from imported module without ID collision.
						if len(ri.Mod.Proofs) > 0 {
							remap := map[string]string{}
							for _, pc := range ri.Mod.Proofs {
								if _, exists := c.proofByID[pc.ID]; exists {
									c.nextProof++
									newID := fmt.Sprintf("p%d", c.nextProof)
									remap[pc.ID] = newID
									pcCopy := pc
									pcCopy.ID = newID
									c.proofs = append(c.proofs, pcCopy)
									c.proofByID[newID] = pcCopy
								} else {
									c.proofs = append(c.proofs, pc)
									c.proofByID[pc.ID] = pc
								}
							}
							if len(remap) > 0 {
								cp.Body = remapIRProofIDs(cp.Body, remap)
							}
						}
						c.mod.Refrains = append(c.mod.Refrains, cp)
						hasRef[r.Name] = true
						for _, a := range cp.Args {
							walkType(a.Type)
						}
						walkType(cp.Ret)
						walkIR(cp.Body)
						changed = true
					}
				}
			}
		}
	}
}

func remapIRProofIDs(ir spec.ExprIR, remap map[string]string) spec.ExprIR {
	if ir == nil || len(remap) == 0 {
		return ir
	}
	remapSlice := func(ids []string) []string {
		if len(ids) == 0 {
			return ids
		}
		out := make([]string, len(ids))
		for i, id := range ids {
			if n, ok := remap[id]; ok {
				out[i] = n
			} else {
				out[i] = id
			}
		}
		return out
	}
	switch e := ir.(type) {
	case *spec.IRPrim:
		cp := *e
		cp.ProofIDs = remapSlice(e.ProofIDs)
		cp.Args = make([]spec.ExprIR, len(e.Args))
		for i, a := range e.Args {
			cp.Args[i] = remapIRProofIDs(a, remap)
		}
		return &cp
	case *spec.IRCoerce:
		cp := *e
		cp.Value = remapIRProofIDs(e.Value, remap)
		return &cp
	case *spec.IRApply:
		cp := *e
		cp.ProofIDs = remapSlice(e.ProofIDs)
		cp.Callee = remapIRProofIDs(e.Callee, remap)
		cp.Args = make([]spec.ExprIR, len(e.Args))
		for i, a := range e.Args {
			cp.Args[i] = remapIRProofIDs(a, remap)
		}
		return &cp
	case *spec.IRLet:
		cp := *e
		cp.Value = remapIRProofIDs(e.Value, remap)
		cp.Body = remapIRProofIDs(e.Body, remap)
		return &cp
	case *spec.IRSeq:
		cp := *e
		cp.Steps = make([]spec.ExprIR, len(e.Steps))
		for i, s := range e.Steps {
			cp.Steps[i] = remapIRProofIDs(s, remap)
		}
		return &cp
	case *spec.IRIf:
		cp := *e
		cp.Cond = remapIRProofIDs(e.Cond, remap)
		cp.Then = remapIRProofIDs(e.Then, remap)
		cp.Else = remapIRProofIDs(e.Else, remap)
		return &cp
	case *spec.IRReturn:
		cp := *e
		cp.Value = remapIRProofIDs(e.Value, remap)
		return &cp
	case *spec.IRTuple:
		cp := *e
		cp.Elems = make([]spec.ExprIR, len(e.Elems))
		for i, el := range e.Elems {
			cp.Elems[i] = remapIRProofIDs(el, remap)
		}
		return &cp
	case *spec.IRList:
		cp := *e
		cp.Elems = make([]spec.ExprIR, len(e.Elems))
		for i, el := range e.Elems {
			cp.Elems[i] = remapIRProofIDs(el, remap)
		}
		return &cp
	case *spec.IRRecord:
		cp := *e
		cp.Fields = make([]spec.IRFieldVal, len(e.Fields))
		for i, f := range e.Fields {
			cp.Fields[i] = spec.IRFieldVal{Name: f.Name, Value: remapIRProofIDs(f.Value, remap)}
		}
		return &cp
	case *spec.IRCtor:
		cp := *e
		cp.Args = make([]spec.ExprIR, len(e.Args))
		for i, a := range e.Args {
			cp.Args[i] = remapIRProofIDs(a, remap)
		}
		return &cp
	case *spec.IRField:
		cp := *e
		cp.Target = remapIRProofIDs(e.Target, remap)
		return &cp
	case *spec.IRCase:
		cp := *e
		cp.Scrutinees = make([]spec.ExprIR, len(e.Scrutinees))
		for i, sc := range e.Scrutinees {
			cp.Scrutinees[i] = remapIRProofIDs(sc, remap)
		}
		cp.Arms = make([]spec.IRCaseArm, len(e.Arms))
		for i, a := range e.Arms {
			cp.Arms[i] = a
			cp.Arms[i].Guard = remapIRProofIDs(a.Guard, remap)
			cp.Arms[i].Body = remapIRProofIDs(a.Body, remap)
		}
		return &cp
	default:
		return ir
	}
}

// resolveTypeExpr resolves a surface TypeExpr into a normalized spec.Type while
