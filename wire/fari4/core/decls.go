package core

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"hash"
	"math/big"
	"path"
	"reflect"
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
		if e.FnName != "" {
			out[e.FnName] = true
		}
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

const (
	moduleInterfaceSentinelKey = "__module_interface__"
	importedRefrainSep         = "::"
)

func importedRefrainName(modPath, name string) string {
	if modPath == "" || strings.Contains(name, importedRefrainSep) {
		return name
	}
	return modPath + importedRefrainSep + name
}

type usedRefrainKey struct {
	ImportPath string
	Name       string
}

type moduleEmbedSnapshot struct {
	BaseModule       *spec.ModuleIR
	BaseCallEdges    map[string]map[string]spec.Span
	BaseNextProof    int
	BaseNominalSeeds []spec.NominalID
	UsedRefrainSeeds []usedRefrainKey
	ExplainDims      map[string]string
	ExplainEffects   map[string]string
	ExplainCosts     map[string]string
	OwnershipEvents  []spec.OwnershipEvent
	CoverageSums     []spec.CoverageSummary
}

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
	EmbeddedDigests map[usedRefrainKey]string    // (importPath, refrainName) -> transitive body/proof digest
	DeclDigests     map[string]string            // this module's per-decl interface digests
	Module          *spec.ModuleIR
	Snapshot        *moduleEmbedSnapshot // immutable pre-embedding snapshot for body-only refresh hits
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
	imports          []*resolvedImport
	byPath           map[string]*resolvedImport
	byAlias          map[string]*resolvedImport
	symOrigin        map[string]*resolvedImport // unqualified injected symbol -> source import
	usedDecls        map[string]map[string]string
	usedRefrains     map[usedRefrainKey]bool
	usedRefrainOrder []usedRefrainKey

	// Pre-embedding base counts/state captured right before attachUsedImportsToModule embeds imports.
	baseTypesLen     int
	baseRecsLen      int
	baseChLen        int
	baseProtoLen     int
	baseRefLen       int
	baseProofsLen    int
	baseNextProof    int
	baseCallEdges    map[string]map[string]spec.Span
	baseNominalSeeds []spec.NominalID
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

func (s *importSession) markUsedRefrain(imp *resolvedImport, name string) {
	if s == nil || imp == nil || name == "" {
		return
	}
	s.markUsed(imp, "refrain:"+name)
	if s.usedRefrains == nil {
		s.usedRefrains = map[usedRefrainKey]bool{}
	}
	k := usedRefrainKey{ImportPath: imp.Path, Name: name}
	if !s.usedRefrains[k] {
		s.usedRefrains[k] = true
		s.usedRefrainOrder = append(s.usedRefrainOrder, k)
	}
}

func (c *checker) refrainControlFor(name string, imp *resolvedImport) spec.ControlSummary {
	if imp != nil {
		if rf, ok := imp.ExportRefIR[name]; ok && rf != nil {
			return rf.Control
		}
	}
	return c.refrainControl(name)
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
	h := sha256.New()
	writeCanonicalValue(h, reflect.ValueOf(file))
	return hex.EncodeToString(h.Sum(nil))
}

func writeCanonicalValue(h hash.Hash, v reflect.Value) {
	writeCanonicalValueOpts(h, v, false)
}

func writeCanonicalValueNoSpan(h hash.Hash, v reflect.Value) {
	writeCanonicalValueOpts(h, v, true)
}

var spanReflectType = reflect.TypeOf(spec.Span{})

func writeCanonicalValueOpts(h hash.Hash, v reflect.Value, skipSpan bool) {
	if !v.IsValid() {
		_, _ = h.Write([]byte("<invalid>;"))
		return
	}
	if skipSpan && v.Type() == spanReflectType {
		return
	}
	switch v.Kind() {
	case reflect.Interface:
		if v.IsNil() {
			_, _ = h.Write([]byte("<nil-if>;"))
			return
		}
		el := v.Elem()
		fmt.Fprintf(h, "if(%s):", el.Type().String())
		writeCanonicalValueOpts(h, el, skipSpan)
	case reflect.Ptr:
		if v.IsNil() {
			_, _ = h.Write([]byte("<nil-ptr>;"))
			return
		}
		if v.CanInterface() {
			if bi, ok := v.Interface().(*big.Int); ok {
				fmt.Fprintf(h, "big:%s;", bi.String())
				return
			}
		}
		writeCanonicalValueOpts(h, v.Elem(), skipSpan)
	case reflect.Struct:
		t := v.Type()
		if t == reflect.TypeOf(big.Int{}) && v.CanAddr() {
			if bi, ok := v.Addr().Interface().(*big.Int); ok {
				fmt.Fprintf(h, "big:%s;", bi.String())
				return
			}
		}
		fmt.Fprintf(h, "struct(%s){", t.String())
		for i := 0; i < v.NumField(); i++ {
			sf := t.Field(i)
			if !sf.IsExported() {
				continue
			}
			if skipSpan && sf.Type == spanReflectType {
				continue
			}
			fmt.Fprintf(h, "%s=", sf.Name)
			writeCanonicalValueOpts(h, v.Field(i), skipSpan)
		}
		_, _ = h.Write([]byte("};"))
	case reflect.Slice, reflect.Array:
		fmt.Fprintf(h, "seq[%d]{", v.Len())
		for i := 0; i < v.Len(); i++ {
			writeCanonicalValueOpts(h, v.Index(i), skipSpan)
		}
		_, _ = h.Write([]byte("};"))
	case reflect.Map:
		keys := v.MapKeys()
		sort.Slice(keys, func(i, j int) bool {
			return fmt.Sprint(keys[i]) < fmt.Sprint(keys[j])
		})
		fmt.Fprintf(h, "map[%d]{", len(keys))
		for _, k := range keys {
			writeCanonicalValueOpts(h, k, skipSpan)
			_, _ = h.Write([]byte("=>"))
			writeCanonicalValueOpts(h, v.MapIndex(k), skipSpan)
		}
		_, _ = h.Write([]byte("};"))
	case reflect.Bool:
		if v.Bool() {
			_, _ = h.Write([]byte("true;"))
		} else {
			_, _ = h.Write([]byte("false;"))
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		fmt.Fprintf(h, "i:%d;", v.Int())
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64, reflect.Uintptr:
		fmt.Fprintf(h, "u:%d;", v.Uint())
	case reflect.Float32, reflect.Float64:
		fmt.Fprintf(h, "f:%g;", v.Float())
	case reflect.String:
		fmt.Fprintf(h, "s:%q;", v.String())
	default:
		fmt.Fprintf(h, "other(%s);", v.Kind())
	}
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
				if embeddedRefrainsValid(ent, byPath) {
					cache.stats.Hits++
					mod := ent.Module
					cache.mu.Unlock()
					inRun[modKey] = mod
					return mod, nil
				}
				// Interface digests are unchanged; only embedded imported bodies/proofs
				// changed. Refresh embedding from the immutable pre-embedding snapshot
				// without re-running Passes 1-3 so the returned ModuleIR matches a clean build.
				if ent.Snapshot != nil {
					snap := ent.Snapshot
					cache.mu.Unlock()
					refreshed, newEmbDigests := refreshCachedModuleFromSnapshot(snap, deps, prof, resolved, byPath)
					cache.mu.Lock()
					cache.stats.Hits++
					if cur, okCur := cache.entries[modKey]; okCur && cur == ent {
						cur.Module = refreshed
						cur.EmbeddedDigests = newEmbDigests
						cur.DeclDigests = ComputeDeclInterfaceDigests(refreshed)
					}
					cache.mu.Unlock()
					inRun[modKey] = refreshed
					return refreshed, nil
				}
			}
			cache.stats.Invalidations++
		}
		cache.stats.Misses++
		cache.mu.Unlock()
	}

	sess := &importSession{
		imports:      resolved,
		byPath:       byPath,
		byAlias:      byAlias,
		symOrigin:    map[string]*resolvedImport{},
		usedDecls:    map[string]map[string]string{},
		usedRefrains: map[usedRefrainKey]bool{},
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
		snap := buildModuleEmbedSnapshot(c, sess)
		ent := &cachedModuleEntry{
			RawSourceDigest: rawDigest,
			ProfileKey:      profKey,
			Imports:         bindings,
			UsedImportDecls: usedCopy,
			EmbeddedDigests: computeEmbeddedRefrainDigests(snap.UsedRefrainSeeds, byPath),
			DeclDigests:     ComputeDeclInterfaceDigests(c.mod),
			Module:          c.mod,
			Snapshot:        snap,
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
		} else if !strings.Contains(r.Name, importedRefrainSep) {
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

	// 2. Scan checked local ModuleIR for referenced imported nominals (refrain seeds
	// are already recorded as exact (importPath, name) pairs in sess.usedRefrainOrder).
	usedNominals := map[spec.NominalID]bool{}
	collectModuleNominals(c.mod, usedNominals)

	// Capture pre-embedding base snapshot metadata for body-only refresh hits.
	sess.baseTypesLen = len(c.mod.Types)
	sess.baseRecsLen = len(c.mod.Records)
	sess.baseChLen = len(c.mod.Choices)
	sess.baseProtoLen = len(c.mod.Protocols)
	sess.baseRefLen = len(c.mod.Refrains)
	sess.baseProofsLen = len(c.proofs)
	sess.baseNextProof = c.nextProof
	sess.baseCallEdges = cloneCallEdges(c.callEdges)
	sess.baseNominalSeeds = sortedNominalIDs(usedNominals)

	// Ensure c.mod.Proofs starts with c.proofs so embedUsedImportsIntoModule appends into it cleanly.
	c.mod.Proofs = append([]spec.ProofCert(nil), c.proofs...)

	embedUsedImportsIntoModule(
		c.mod,
		c.callEdges,
		c.proofByID,
		&c.nextProof,
		sess.byPath,
		sess.imports,
		sess.baseNominalSeeds,
		sess.usedRefrainOrder,
		sess.markUsed,
	)

	// Keep c.proofs synchronized so checkCallGraphAndAdmission preserves embedded proofs.
	c.proofs = c.mod.Proofs
}

func cloneCallEdges(src map[string]map[string]spec.Span) map[string]map[string]spec.Span {
	out := make(map[string]map[string]spec.Span, len(src))
	for caller, targets := range src {
		inner := make(map[string]spec.Span, len(targets))
		for dst, sp := range targets {
			inner[dst] = sp
		}
		out[caller] = inner
	}
	return out
}

func cloneStringMap(src map[string]string) map[string]string {
	if src == nil {
		return nil
	}
	out := make(map[string]string, len(src))
	for k, v := range src {
		out[k] = v
	}
	return out
}

func sortedNominalIDs(m map[spec.NominalID]bool) []spec.NominalID {
	out := make([]spec.NominalID, 0, len(m))
	for id := range m {
		out = append(out, id)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Module != out[j].Module {
			return out[i].Module < out[j].Module
		}
		if out[i].Name != out[j].Name {
			return out[i].Name < out[j].Name
		}
		return out[i].Lineage < out[j].Lineage
	})
	return out
}

func collectTypeNominals(t spec.Type, out map[spec.NominalID]bool) {
	if t == nil {
		return
	}
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)
	switch x := t.(type) {
	case *spec.TNominal:
		out[x.ID] = true
		for _, a := range x.Args {
			if a.Type != nil {
				collectTypeNominals(a.Type, out)
			}
			if a.Row != nil {
				collectTypeNominals(a.Row, out)
			}
		}
	case *spec.TOption:
		collectTypeNominals(x.Elem, out)
	case *spec.TResult:
		collectTypeNominals(x.Ok, out)
		collectTypeNominals(x.Err, out)
	case *spec.TSeq:
		collectTypeNominals(x.Elem, out)
	case *spec.TTuple:
		for _, e := range x.Elems {
			collectTypeNominals(e, out)
		}
	case *spec.TRecord:
		for _, f := range x.Fields {
			collectTypeNominals(f.Type, out)
		}
	case *spec.TFn:
		for _, p := range x.Params {
			collectTypeNominals(p, out)
		}
		collectTypeNominals(x.Ret, out)
	case *spec.TExists:
		for _, w := range x.Where {
			collectTypeNominals(w.TypeArg, out)
		}
		collectTypeNominals(x.Body, out)
	case *spec.TIndex:
		collectTypeNominals(x.Key, out)
		collectTypeNominals(x.Value, out)
	case *spec.TSet:
		collectTypeNominals(x.Key, out)
	case *spec.TTree:
		collectTypeNominals(x.Elem, out)
	case *spec.TCodec:
		collectTypeNominals(x.Elem, out)
		collectTypeNominals(x.Alphabet, out)
	case *spec.TPreserved:
		collectTypeNominals(x.Elem, out)
	case *spec.TTicket:
		collectTypeNominals(x.Payload, out)
	}
}

func collectIRNominals(ir spec.ExprIR, out map[spec.NominalID]bool) {
	if ir == nil {
		return
	}
	collectTypeNominals(ir.IRType(), out)
	switch e := ir.(type) {
	case *spec.IRApply:
		for _, ta := range e.TypeArgs {
			collectTypeNominals(ta.Type, out)
			if ta.Row != nil {
				collectTypeNominals(ta.Row, out)
			}
		}
		collectIRNominals(e.Callee, out)
		for _, a := range e.Args {
			collectIRNominals(a, out)
		}
	case *spec.IRCtor:
		out[e.Choice] = true
		for _, a := range e.Args {
			collectIRNominals(a, out)
		}
	case *spec.IRRecord:
		if e.Nominal != nil {
			out[*e.Nominal] = true
		}
		for _, f := range e.Fields {
			collectIRNominals(f.Value, out)
		}
	case *spec.IRLet:
		collectTypeNominals(e.BindTy, out)
		collectIRNominals(e.Value, out)
		collectIRNominals(e.Body, out)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			collectIRNominals(s, out)
		}
	case *spec.IRIf:
		collectIRNominals(e.Cond, out)
		collectIRNominals(e.Then, out)
		collectIRNominals(e.Else, out)
	case *spec.IRCase:
		for _, sc := range e.Scrutinees {
			collectIRNominals(sc, out)
		}
		for _, a := range e.Arms {
			for _, b := range a.Bindings {
				collectTypeNominals(b.Type, out)
			}
			collectIRNominals(a.Guard, out)
			collectIRNominals(a.Body, out)
		}
	case *spec.IRPrim:
		for _, ta := range e.TypeArgs {
			collectTypeNominals(ta.Type, out)
			if ta.Row != nil {
				collectTypeNominals(ta.Row, out)
			}
		}
		for _, a := range e.Args {
			collectIRNominals(a, out)
		}
	case *spec.IRTuple:
		for _, el := range e.Elems {
			collectIRNominals(el, out)
		}
	case *spec.IRList:
		for _, el := range e.Elems {
			collectIRNominals(el, out)
		}
	case *spec.IRField:
		collectIRNominals(e.Target, out)
	case *spec.IRCoerce:
		collectTypeNominals(e.From, out)
		collectTypeNominals(e.To, out)
		collectIRNominals(e.Value, out)
	case *spec.IRReturn:
		collectIRNominals(e.Value, out)
	case *spec.IRClosure:
		for _, p := range e.Params {
			collectTypeNominals(p.Type, out)
		}
		for _, cp := range e.Captures {
			collectTypeNominals(cp.Type, out)
		}
		collectIRNominals(e.Body, out)
	case *spec.IRPack:
		collectTypeNominals(e.Witness.Type, out)
		if e.Witness.Row != nil {
			collectTypeNominals(e.Witness.Row, out)
		}
		collectIRNominals(e.Value, out)
	case *spec.IROpen:
		collectIRNominals(e.Target, out)
		collectIRNominals(e.Body, out)
	case *spec.IRHandle:
		collectIRNominals(e.Body, out)
		collectIRNominals(e.Handler, out)
	case *spec.IREncore:
		collectIRNominals(e.Body, out)
		collectIRNominals(e.Handler, out)
	case *spec.IRRepeat:
		collectIRNominals(e.Body, out)
	case *spec.IRUsing:
		collectIRNominals(e.Value, out)
		collectIRNominals(e.Body, out)
	case *spec.IRScope:
		collectIRNominals(e.Issuer, out)
		collectIRNominals(e.Body, out)
	case *spec.IRFail:
		collectIRNominals(e.Message, out)
		collectIRNominals(e.Payload, out)
	case *spec.IRFrameSend:
		collectIRNominals(e.Payload, out)
	case *spec.IRServe:
		collectIRNominals(e.Value, out)
	}
}

func collectRefrainNominals(r spec.RefrainIR, out map[spec.NominalID]bool) {
	for _, a := range r.Args {
		collectTypeNominals(a.Type, out)
	}
	for _, w := range r.Where {
		collectTypeNominals(w.TypeArg, out)
	}
	collectTypeNominals(r.Ret, out)
	collectIRNominals(r.Body, out)
}

func collectModuleNominals(mod *spec.ModuleIR, out map[spec.NominalID]bool) {
	if mod == nil {
		return
	}
	for _, r := range mod.Refrains {
		collectRefrainNominals(r, out)
	}
	for _, in := range mod.Inputs {
		collectTypeNominals(in.Type, out)
		collectIRNominals(in.Default, out)
	}
	for _, tl := range mod.TopLevel {
		collectIRNominals(tl, out)
	}
	for _, rd := range mod.Records {
		for _, f := range rd.Fields {
			collectTypeNominals(f.Type, out)
		}
	}
	for _, cd := range mod.Choices {
		for _, v := range cd.Variants {
			for _, f := range v.Fields {
				collectTypeNominals(f.Type, out)
			}
			for _, ra := range v.RetArgs {
				collectTypeNominals(ra.Type, out)
				if ra.Row != nil {
					collectTypeNominals(ra.Row, out)
				}
			}
		}
	}
	for _, td := range mod.Types {
		collectTypeNominals(td.Body, out)
	}
	for _, pd := range mod.Protocols {
		for _, tr := range pd.Transitions {
			collectTypeNominals(tr.Payload, out)
		}
	}
}

func paramBoundSet(args []spec.ParamIR) map[string]bool {
	b := make(map[string]bool, len(args))
	for _, a := range args {
		if a.Name != "" && a.Name != "_" {
			b[a.Name] = true
		}
	}
	return b
}

func cloneBoundSet(src map[string]bool, extra ...string) map[string]bool {
	out := make(map[string]bool, len(src)+len(extra))
	for k, v := range src {
		out[k] = v
	}
	for _, e := range extra {
		if e != "" && e != "_" {
			out[e] = true
		}
	}
	return out
}

// collectIRRefrainRefsAndProofs walks ir with lexical binding tracking and returns
// all referenced refrain names present in knownRefs plus all referenced ProofCert IDs
// in deterministic traversal order.
func collectIRRefrainRefsAndProofs(
	ir spec.ExprIR,
	knownRefs map[string]spec.RefrainIR,
	initBound map[string]bool,
) ([]string, []string) {
	var refOrder []string
	refSeen := map[string]bool{}
	var proofOrder []string
	proofSeen := map[string]bool{}

	addRef := func(name string) {
		if name == "" || refSeen[name] {
			return
		}
		if _, ok := knownRefs[name]; ok {
			refSeen[name] = true
			refOrder = append(refOrder, name)
		}
	}
	addProof := func(id string) {
		if id == "" || proofSeen[id] {
			return
		}
		proofSeen[id] = true
		proofOrder = append(proofOrder, id)
	}

	var walk func(spec.ExprIR, map[string]bool)
	walk = func(node spec.ExprIR, bound map[string]bool) {
		if node == nil {
			return
		}
		switch e := node.(type) {
		case *spec.IRVar:
			if !bound[e.Name] {
				addRef(e.Name)
			}
		case *spec.IRCopy:
			if !bound[e.Name] {
				addRef(e.Name)
			}
		case *spec.IRApply:
			if e.FnName != "" {
				addRef(e.FnName)
			}
			for _, pid := range e.ProofIDs {
				addProof(pid)
			}
			walk(e.Callee, bound)
			for _, a := range e.Args {
				walk(a, bound)
			}
		case *spec.IRPrim:
			for _, pid := range e.ProofIDs {
				addProof(pid)
			}
			for _, a := range e.Args {
				walk(a, bound)
			}
		case *spec.IRPack:
			addProof(e.ProofID)
			walk(e.Value, bound)
		case *spec.IRLet:
			walk(e.Value, bound)
			walk(e.Body, cloneBoundSet(bound, e.Name))
		case *spec.IRSeq:
			for _, s := range e.Steps {
				walk(s, bound)
			}
		case *spec.IRIf:
			walk(e.Cond, bound)
			walk(e.Then, bound)
			walk(e.Else, bound)
		case *spec.IRCase:
			for _, sc := range e.Scrutinees {
				walk(sc, bound)
			}
			for _, a := range e.Arms {
				ab := cloneBoundSet(bound)
				for _, b := range a.Bindings {
					if b.Name != "" && b.Name != "_" {
						ab[b.Name] = true
					}
				}
				walk(a.Guard, ab)
				walk(a.Body, ab)
			}
		case *spec.IRTuple:
			for _, el := range e.Elems {
				walk(el, bound)
			}
		case *spec.IRList:
			for _, el := range e.Elems {
				walk(el, bound)
			}
		case *spec.IRRecord:
			for _, f := range e.Fields {
				walk(f.Value, bound)
			}
		case *spec.IRCtor:
			for _, a := range e.Args {
				walk(a, bound)
			}
		case *spec.IRField:
			walk(e.Target, bound)
		case *spec.IRCoerce:
			walk(e.Value, bound)
		case *spec.IRReturn:
			walk(e.Value, bound)
		case *spec.IRClosure:
			cb := cloneBoundSet(bound)
			for _, p := range e.Params {
				if p.Name != "" && p.Name != "_" {
					cb[p.Name] = true
				}
			}
			walk(e.Body, cb)
		case *spec.IROpen:
			walk(e.Target, bound)
			walk(e.Body, cloneBoundSet(bound, e.Binding))
		case *spec.IRHandle:
			walk(e.Body, bound)
			walk(e.Handler, cloneBoundSet(bound, e.ErrVar))
		case *spec.IREncore:
			walk(e.Body, bound)
			walk(e.Handler, cloneBoundSet(bound, e.ErrVar))
		case *spec.IRRepeat:
			walk(e.Body, bound)
		case *spec.IRUsing:
			walk(e.Value, bound)
			walk(e.Body, cloneBoundSet(bound, e.Name))
		case *spec.IRScope:
			walk(e.Issuer, bound)
			walk(e.Body, bound)
		case *spec.IRFail:
			walk(e.Message, bound)
			walk(e.Payload, bound)
		case *spec.IRFrameSend:
			walk(e.Payload, bound)
		case *spec.IRServe:
			walk(e.Value, bound)
		}
	}
	walk(ir, initBound)
	return refOrder, proofOrder
}

// rewriteIRRefrainsAndProofs clones ir while rewriting unshadowed refrain names
// according to refRename and remapping all ProofCert IDs according to proofRemap.
func rewriteIRRefrainsAndProofs(
	ir spec.ExprIR,
	refRename map[string]string,
	proofRemap map[string]string,
	bound map[string]bool,
) spec.ExprIR {
	if ir == nil || (len(refRename) == 0 && len(proofRemap) == 0) {
		return ir
	}
	remapProof := func(id string) string {
		if id == "" {
			return ""
		}
		if n, ok := proofRemap[id]; ok {
			return n
		}
		return id
	}
	remapSlice := func(ids []string) []string {
		if len(ids) == 0 {
			return ids
		}
		out := make([]string, len(ids))
		for i, id := range ids {
			out[i] = remapProof(id)
		}
		return out
	}

	switch e := ir.(type) {
	case *spec.IRVar:
		if !bound[e.Name] {
			if n, ok := refRename[e.Name]; ok {
				cp := *e
				cp.Name = n
				return &cp
			}
		}
		return e
	case *spec.IRCopy:
		if !bound[e.Name] {
			if n, ok := refRename[e.Name]; ok {
				cp := *e
				cp.Name = n
				return &cp
			}
		}
		return e
	case *spec.IRPrim:
		cp := *e
		cp.ProofIDs = remapSlice(e.ProofIDs)
		cp.Args = make([]spec.ExprIR, len(e.Args))
		for i, a := range e.Args {
			cp.Args[i] = rewriteIRRefrainsAndProofs(a, refRename, proofRemap, bound)
		}
		return &cp
	case *spec.IRCoerce:
		cp := *e
		cp.Value = rewriteIRRefrainsAndProofs(e.Value, refRename, proofRemap, bound)
		return &cp
	case *spec.IRApply:
		cp := *e
		if e.FnName != "" {
			if n, ok := refRename[e.FnName]; ok {
				cp.FnName = n
			}
		}
		cp.ProofIDs = remapSlice(e.ProofIDs)
		cp.Callee = rewriteIRRefrainsAndProofs(e.Callee, refRename, proofRemap, bound)
		cp.Args = make([]spec.ExprIR, len(e.Args))
		for i, a := range e.Args {
			cp.Args[i] = rewriteIRRefrainsAndProofs(a, refRename, proofRemap, bound)
		}
		return &cp
	case *spec.IRPack:
		cp := *e
		cp.ProofID = remapProof(e.ProofID)
		cp.Value = rewriteIRRefrainsAndProofs(e.Value, refRename, proofRemap, bound)
		return &cp
	case *spec.IRLet:
		cp := *e
		cp.Value = rewriteIRRefrainsAndProofs(e.Value, refRename, proofRemap, bound)
		cp.Body = rewriteIRRefrainsAndProofs(e.Body, refRename, proofRemap, cloneBoundSet(bound, e.Name))
		return &cp
	case *spec.IRSeq:
		cp := *e
		cp.Steps = make([]spec.ExprIR, len(e.Steps))
		for i, s := range e.Steps {
			cp.Steps[i] = rewriteIRRefrainsAndProofs(s, refRename, proofRemap, bound)
		}
		return &cp
	case *spec.IRIf:
		cp := *e
		cp.Cond = rewriteIRRefrainsAndProofs(e.Cond, refRename, proofRemap, bound)
		cp.Then = rewriteIRRefrainsAndProofs(e.Then, refRename, proofRemap, bound)
		cp.Else = rewriteIRRefrainsAndProofs(e.Else, refRename, proofRemap, bound)
		return &cp
	case *spec.IRReturn:
		cp := *e
		cp.Value = rewriteIRRefrainsAndProofs(e.Value, refRename, proofRemap, bound)
		return &cp
	case *spec.IRTuple:
		cp := *e
		cp.Elems = make([]spec.ExprIR, len(e.Elems))
		for i, el := range e.Elems {
			cp.Elems[i] = rewriteIRRefrainsAndProofs(el, refRename, proofRemap, bound)
		}
		return &cp
	case *spec.IRList:
		cp := *e
		cp.Elems = make([]spec.ExprIR, len(e.Elems))
		for i, el := range e.Elems {
			cp.Elems[i] = rewriteIRRefrainsAndProofs(el, refRename, proofRemap, bound)
		}
		return &cp
	case *spec.IRRecord:
		cp := *e
		cp.Fields = make([]spec.IRFieldVal, len(e.Fields))
		for i, f := range e.Fields {
			cp.Fields[i] = spec.IRFieldVal{Name: f.Name, Value: rewriteIRRefrainsAndProofs(f.Value, refRename, proofRemap, bound)}
		}
		return &cp
	case *spec.IRCtor:
		cp := *e
		cp.Args = make([]spec.ExprIR, len(e.Args))
		for i, a := range e.Args {
			cp.Args[i] = rewriteIRRefrainsAndProofs(a, refRename, proofRemap, bound)
		}
		return &cp
	case *spec.IRField:
		cp := *e
		cp.Target = rewriteIRRefrainsAndProofs(e.Target, refRename, proofRemap, bound)
		return &cp
	case *spec.IRCase:
		cp := *e
		cp.Scrutinees = make([]spec.ExprIR, len(e.Scrutinees))
		for i, sc := range e.Scrutinees {
			cp.Scrutinees[i] = rewriteIRRefrainsAndProofs(sc, refRename, proofRemap, bound)
		}
		cp.Arms = make([]spec.IRCaseArm, len(e.Arms))
		for i, a := range e.Arms {
			ab := cloneBoundSet(bound)
			for _, b := range a.Bindings {
				if b.Name != "" && b.Name != "_" {
					ab[b.Name] = true
				}
			}
			cp.Arms[i] = a
			cp.Arms[i].Guard = rewriteIRRefrainsAndProofs(a.Guard, refRename, proofRemap, ab)
			cp.Arms[i].Body = rewriteIRRefrainsAndProofs(a.Body, refRename, proofRemap, ab)
		}
		return &cp
	case *spec.IRClosure:
		cp := *e
		cb := cloneBoundSet(bound)
		for _, p := range e.Params {
			if p.Name != "" && p.Name != "_" {
				cb[p.Name] = true
			}
		}
		cp.Body = rewriteIRRefrainsAndProofs(e.Body, refRename, proofRemap, cb)
		return &cp
	case *spec.IROpen:
		cp := *e
		cp.Target = rewriteIRRefrainsAndProofs(e.Target, refRename, proofRemap, bound)
		cp.Body = rewriteIRRefrainsAndProofs(e.Body, refRename, proofRemap, cloneBoundSet(bound, e.Binding))
		return &cp
	case *spec.IRHandle:
		cp := *e
		cp.Body = rewriteIRRefrainsAndProofs(e.Body, refRename, proofRemap, bound)
		cp.Handler = rewriteIRRefrainsAndProofs(e.Handler, refRename, proofRemap, cloneBoundSet(bound, e.ErrVar))
		return &cp
	case *spec.IREncore:
		cp := *e
		cp.Body = rewriteIRRefrainsAndProofs(e.Body, refRename, proofRemap, bound)
		cp.Handler = rewriteIRRefrainsAndProofs(e.Handler, refRename, proofRemap, cloneBoundSet(bound, e.ErrVar))
		return &cp
	case *spec.IRRepeat:
		cp := *e
		cp.Body = rewriteIRRefrainsAndProofs(e.Body, refRename, proofRemap, bound)
		return &cp
	case *spec.IRUsing:
		cp := *e
		cp.Value = rewriteIRRefrainsAndProofs(e.Value, refRename, proofRemap, bound)
		cp.Body = rewriteIRRefrainsAndProofs(e.Body, refRename, proofRemap, cloneBoundSet(bound, e.Name))
		return &cp
	case *spec.IRScope:
		cp := *e
		cp.Issuer = rewriteIRRefrainsAndProofs(e.Issuer, refRename, proofRemap, bound)
		cp.Body = rewriteIRRefrainsAndProofs(e.Body, refRename, proofRemap, bound)
		return &cp
	case *spec.IRFail:
		cp := *e
		cp.Message = rewriteIRRefrainsAndProofs(e.Message, refRename, proofRemap, bound)
		cp.Payload = rewriteIRRefrainsAndProofs(e.Payload, refRename, proofRemap, bound)
		return &cp
	case *spec.IRFrameSend:
		cp := *e
		cp.Payload = rewriteIRRefrainsAndProofs(e.Payload, refRename, proofRemap, bound)
		return &cp
	case *spec.IRServe:
		cp := *e
		cp.Value = rewriteIRRefrainsAndProofs(e.Value, refRename, proofRemap, bound)
		return &cp
	default:
		return ir
	}
}

func embedUsedImportsIntoModule(
	mod *spec.ModuleIR,
	callEdges map[string]map[string]spec.Span,
	proofByID map[string]spec.ProofCert,
	nextProof *int,
	byPath map[string]*resolvedImport,
	imports []*resolvedImport,
	initialNominals []spec.NominalID,
	initialRefrains []usedRefrainKey,
	onMarkUsed func(ri *resolvedImport, declKey string),
) {
	hasType := map[spec.NominalID]bool{}
	for _, td := range mod.Types {
		hasType[td.ID] = true
	}
	hasRec := map[spec.NominalID]bool{}
	for _, rd := range mod.Records {
		hasRec[rd.ID] = true
	}
	hasCh := map[spec.NominalID]bool{}
	for _, cd := range mod.Choices {
		hasCh[cd.ID] = true
	}
	hasProto := map[spec.NominalID]bool{}
	for _, pd := range mod.Protocols {
		hasProto[pd.ID] = true
	}
	hasRef := map[string]bool{}
	for _, r := range mod.Refrains {
		hasRef[r.Name] = true
	}

	usedNominals := make(map[spec.NominalID]bool, len(initialNominals))
	for _, nid := range initialNominals {
		usedNominals[nid] = true
	}

	type impIndex struct {
		refByName  map[string]spec.RefrainIR
		renameMap  map[string]string
		proofByID  map[string]spec.ProofCert
		proofRemap map[string]string
	}
	indexes := map[string]*impIndex{}
	getIndex := func(ri *resolvedImport) *impIndex {
		if idx, ok := indexes[ri.Path]; ok {
			return idx
		}
		idx := &impIndex{
			refByName:  make(map[string]spec.RefrainIR, len(ri.Mod.Refrains)),
			renameMap:  make(map[string]string, len(ri.Mod.Refrains)),
			proofByID:  make(map[string]spec.ProofCert, len(ri.Mod.Proofs)),
			proofRemap: map[string]string{},
		}
		for _, r := range ri.Mod.Refrains {
			idx.refByName[r.Name] = r
			if q := importedRefrainName(ri.Path, r.Name); q != r.Name {
				idx.renameMap[r.Name] = q
			}
		}
		for _, pc := range ri.Mod.Proofs {
			idx.proofByID[pc.ID] = pc
		}
		indexes[ri.Path] = idx
		return idx
	}

	refQueue := make([]usedRefrainKey, 0, len(initialRefrains))
	seenRefKey := make(map[usedRefrainKey]bool, len(initialRefrains))
	for _, rk := range initialRefrains {
		if !seenRefKey[rk] {
			seenRefKey[rk] = true
			refQueue = append(refQueue, rk)
		}
	}

	changed := true
	for changed || len(refQueue) > 0 {
		changed = false
		for len(refQueue) > 0 {
			rk := refQueue[0]
			refQueue = refQueue[1:]
			ri := byPath[rk.ImportPath]
			if ri == nil || ri.Mod == nil {
				continue
			}
			idx := getIndex(ri)
			origRef, ok := idx.refByName[rk.Name]
			if !ok {
				continue
			}
			if onMarkUsed != nil {
				onMarkUsed(ri, "refrain:"+origRef.Name)
			}
			embeddedName := importedRefrainName(ri.Path, origRef.Name)
			if hasRef[embeddedName] {
				continue
			}

			bound := paramBoundSet(origRef.Args)
			calleeOrigs, usedProofIDs := collectIRRefrainRefsAndProofs(origRef.Body, idx.refByName, bound)
			for _, pid := range usedProofIDs {
				if _, already := idx.proofRemap[pid]; already {
					continue
				}
				pc, okP := idx.proofByID[pid]
				if !okP {
					continue
				}
				if _, exists := proofByID[pid]; exists {
					var newID string
					for {
						*nextProof++
						newID = fmt.Sprintf("p%d", *nextProof)
						if _, dup := proofByID[newID]; !dup {
							break
						}
					}
					pcCopy := pc
					pcCopy.ID = newID
					mod.Proofs = append(mod.Proofs, pcCopy)
					proofByID[newID] = pcCopy
					idx.proofRemap[pid] = newID
				} else {
					mod.Proofs = append(mod.Proofs, pc)
					proofByID[pid] = pc
					idx.proofRemap[pid] = pid
				}
			}

			for _, calleeOrig := range calleeOrigs {
				nextKey := usedRefrainKey{ImportPath: ri.Path, Name: calleeOrig}
				if !seenRefKey[nextKey] {
					seenRefKey[nextKey] = true
					refQueue = append(refQueue, nextKey)
				}
				if callEdges != nil {
					if callEdges[embeddedName] == nil {
						callEdges[embeddedName] = map[string]spec.Span{}
					}
					callEdges[embeddedName][importedRefrainName(ri.Path, calleeOrig)] = origRef.Span
				}
			}

			cp := origRef
			cp.Name = embeddedName
			cp.Export = false
			cp.IsDecision = false
			cp.Body = rewriteIRRefrainsAndProofs(origRef.Body, idx.renameMap, idx.proofRemap, bound)
			mod.Refrains = append(mod.Refrains, cp)
			hasRef[embeddedName] = true
			collectRefrainNominals(cp, usedNominals)
			changed = true
		}

		for _, ri := range imports {
			if ri == nil || ri.Mod == nil {
				continue
			}
			for _, td := range ri.Mod.Types {
				if usedNominals[td.ID] {
					if onMarkUsed != nil {
						onMarkUsed(ri, declInterfaceKey(ri.Mod.Module, "type", td.ID))
					}
					if !hasType[td.ID] {
						cp := td
						cp.Export = false
						mod.Types = append(mod.Types, cp)
						hasType[td.ID] = true
						collectTypeNominals(cp.Body, usedNominals)
						changed = true
					}
				}
			}
			for _, rd := range ri.Mod.Records {
				if usedNominals[rd.ID] {
					if onMarkUsed != nil {
						onMarkUsed(ri, declInterfaceKey(ri.Mod.Module, "record", rd.ID))
					}
					if !hasRec[rd.ID] {
						cp := rd
						cp.Export = false
						mod.Records = append(mod.Records, cp)
						hasRec[rd.ID] = true
						for _, f := range cp.Fields {
							collectTypeNominals(f.Type, usedNominals)
						}
						changed = true
					}
				}
			}
			for _, cd := range ri.Mod.Choices {
				if usedNominals[cd.ID] {
					if onMarkUsed != nil {
						onMarkUsed(ri, declInterfaceKey(ri.Mod.Module, "choice", cd.ID))
					}
					if !hasCh[cd.ID] {
						cp := cd
						cp.Export = false
						mod.Choices = append(mod.Choices, cp)
						hasCh[cd.ID] = true
						for _, v := range cp.Variants {
							for _, f := range v.Fields {
								collectTypeNominals(f.Type, usedNominals)
							}
							for _, ra := range v.RetArgs {
								collectTypeNominals(ra.Type, usedNominals)
								if ra.Row != nil {
									collectTypeNominals(ra.Row, usedNominals)
								}
							}
						}
						changed = true
					}
				}
			}
			for _, pd := range ri.Mod.Protocols {
				if usedNominals[pd.ID] {
					if onMarkUsed != nil {
						onMarkUsed(ri, declInterfaceKey(ri.Mod.Module, "protocol", pd.ID))
					}
					if !hasProto[pd.ID] {
						cp := pd
						cp.Export = false
						mod.Protocols = append(mod.Protocols, cp)
						hasProto[pd.ID] = true
						for _, tr := range cp.Transitions {
							collectTypeNominals(tr.Payload, usedNominals)
						}
						changed = true
					}
				}
			}
		}
	}
}

func buildModuleEmbedSnapshot(c *checker, sess *importSession) *moduleEmbedSnapshot {
	if c == nil || c.mod == nil || sess == nil {
		return nil
	}
	base := &spec.ModuleIR{
		Module:     c.mod.Module,
		Source:     c.mod.Source,
		Profile:    c.mod.Profile,
		Types:      append([]spec.TypeDefIR(nil), c.mod.Types[:sess.baseTypesLen]...),
		Records:    append([]spec.RecordDefIR(nil), c.mod.Records[:sess.baseRecsLen]...),
		Choices:    append([]spec.ChoiceDefIR(nil), c.mod.Choices[:sess.baseChLen]...),
		Protocols:  append([]spec.ProtocolDefIR(nil), c.mod.Protocols[:sess.baseProtoLen]...),
		Inputs:     append([]spec.InputDefIR(nil), c.mod.Inputs...),
		Refrains:   append([]spec.RefrainIR(nil), c.mod.Refrains[:sess.baseRefLen]...),
		TopLevel:   append([]spec.ExprIR(nil), c.mod.TopLevel...),
		Phrases:    c.mod.Phrases,
		Proofs:     append([]spec.ProofCert(nil), c.mod.Proofs[:sess.baseProofsLen]...),
		Admission:  c.mod.Admission,
		CallGraph:  map[string][]string{},
		CodecDescs: append([]spec.CodecDescriptor(nil), c.mod.CodecDescs...),
	}
	return &moduleEmbedSnapshot{
		BaseModule:       base,
		BaseCallEdges:    cloneCallEdges(sess.baseCallEdges),
		BaseNextProof:    sess.baseNextProof,
		BaseNominalSeeds: append([]spec.NominalID(nil), sess.baseNominalSeeds...),
		UsedRefrainSeeds: append([]usedRefrainKey(nil), sess.usedRefrainOrder...),
		ExplainDims:      cloneStringMap(c.explainDims),
		ExplainEffects:   cloneStringMap(c.explainEffects),
		ExplainCosts:     cloneStringMap(c.explainCosts),
		OwnershipEvents:  append([]spec.OwnershipEvent(nil), c.ownershipEvents...),
		CoverageSums:     append([]spec.CoverageSummary(nil), c.coverageSums...),
	}
}

func refreshCachedModuleFromSnapshot(
	snap *moduleEmbedSnapshot,
	deps spec.CheckerDeps,
	prof spec.Profile,
	resolved []*resolvedImport,
	byPath map[string]*resolvedImport,
) (*spec.ModuleIR, map[usedRefrainKey]string) {
	b := snap.BaseModule
	mod := &spec.ModuleIR{
		Module:     b.Module,
		Source:     b.Source,
		Profile:    b.Profile,
		Types:      append([]spec.TypeDefIR(nil), b.Types...),
		Records:    append([]spec.RecordDefIR(nil), b.Records...),
		Choices:    append([]spec.ChoiceDefIR(nil), b.Choices...),
		Protocols:  append([]spec.ProtocolDefIR(nil), b.Protocols...),
		Inputs:     append([]spec.InputDefIR(nil), b.Inputs...),
		Refrains:   append([]spec.RefrainIR(nil), b.Refrains...),
		TopLevel:   append([]spec.ExprIR(nil), b.TopLevel...),
		Phrases:    b.Phrases,
		Proofs:     append([]spec.ProofCert(nil), b.Proofs...),
		Admission:  b.Admission,
		CallGraph:  map[string][]string{},
		CodecDescs: append([]spec.CodecDescriptor(nil), b.CodecDescs...),
	}
	callEdges := cloneCallEdges(snap.BaseCallEdges)
	proofByID := make(map[string]spec.ProofCert, len(mod.Proofs))
	for _, pc := range mod.Proofs {
		proofByID[pc.ID] = pc
	}
	nextProof := snap.BaseNextProof

	embedUsedImportsIntoModule(
		mod,
		callEdges,
		proofByID,
		&nextProof,
		byPath,
		resolved,
		snap.BaseNominalSeeds,
		snap.UsedRefrainSeeds,
		nil,
	)

	// Rebuild deterministic CallGraph and Admission counters to match Pass 4.
	names := make([]string, 0, len(mod.Refrains))
	var totalExpanded uint64
	for _, r := range mod.Refrains {
		names = append(names, r.Name)
		if st := r.Cost.Cumulative["steps"]; st != nil && st.IsUint64() {
			totalExpanded += st.Uint64()
		}
	}
	sort.Strings(names)
	for _, fn := range names {
		var targets []string
		for dst := range callEdges[fn] {
			targets = append(targets, dst)
		}
		sort.Strings(targets)
		mod.CallGraph[fn] = targets
	}
	mod.Admission.ProofsCount = len(mod.Proofs)
	mod.Admission.ExpandedWork = totalExpanded

	buildInterfaceAndExplain(
		mod,
		deps,
		effectiveProfile(prof),
		cloneStringMap(snap.ExplainDims),
		cloneStringMap(snap.ExplainEffects),
		append([]spec.OwnershipEvent(nil), snap.OwnershipEvents...),
		append([]spec.CoverageSummary(nil), snap.CoverageSums...),
		cloneStringMap(snap.ExplainCosts),
	)
	return mod, computeEmbeddedRefrainDigests(snap.UsedRefrainSeeds, byPath)
}

func computeEmbeddedRefrainDigests(seeds []usedRefrainKey, byPath map[string]*resolvedImport) map[usedRefrainKey]string {
	out := make(map[usedRefrainKey]string, len(seeds))
	for _, rk := range seeds {
		ri := byPath[rk.ImportPath]
		if ri == nil || ri.Mod == nil {
			out[rk] = ""
			continue
		}
		out[rk] = computeRefrainTransitiveBodyDigest(ri.Mod, rk.Name)
	}
	return out
}

func embeddedRefrainsValid(ent *cachedModuleEntry, byPath map[string]*resolvedImport) bool {
	for rk, want := range ent.EmbeddedDigests {
		ri := byPath[rk.ImportPath]
		if ri == nil || ri.Mod == nil {
			return false
		}
		if computeRefrainTransitiveBodyDigest(ri.Mod, rk.Name) != want {
			return false
		}
	}
	return true
}

// computeRefrainTransitiveBodyDigest hashes rootName together with all refrains,
// ProofCerts, and nominal definitions transitively reachable from rootName inside mod,
// excluding source Spans so comment/whitespace edits remain cache-stable while any
// body, proof, or transitive private dependency change invalidates embedded copies.
func computeRefrainTransitiveBodyDigest(mod *spec.ModuleIR, rootName string) string {
	if mod == nil || rootName == "" {
		return ""
	}
	refByName := make(map[string]spec.RefrainIR, len(mod.Refrains))
	for _, r := range mod.Refrains {
		refByName[r.Name] = r
	}
	proofByID := make(map[string]spec.ProofCert, len(mod.Proofs))
	for _, pc := range mod.Proofs {
		proofByID[pc.ID] = pc
	}
	typeByID := make(map[spec.NominalID]spec.TypeDefIR, len(mod.Types))
	for _, td := range mod.Types {
		typeByID[td.ID] = td
	}
	recByID := make(map[spec.NominalID]spec.RecordDefIR, len(mod.Records))
	for _, rd := range mod.Records {
		recByID[rd.ID] = rd
	}
	chByID := make(map[spec.NominalID]spec.ChoiceDefIR, len(mod.Choices))
	for _, cd := range mod.Choices {
		chByID[cd.ID] = cd
	}
	protoByID := make(map[spec.NominalID]spec.ProtocolDefIR, len(mod.Protocols))
	for _, pd := range mod.Protocols {
		protoByID[pd.ID] = pd
	}

	queue := []string{rootName}
	seenRef := map[string]bool{rootName: true}
	var visitedRefs []spec.RefrainIR
	seenProof := map[string]bool{}
	var visitedProofs []string
	usedNominals := map[spec.NominalID]bool{}

	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]
		rf, ok := refByName[cur]
		if !ok {
			continue
		}
		visitedRefs = append(visitedRefs, rf)
		collectRefrainNominals(rf, usedNominals)
		callees, pids := collectIRRefrainRefsAndProofs(rf.Body, refByName, paramBoundSet(rf.Args))
		for _, cName := range callees {
			if !seenRef[cName] {
				seenRef[cName] = true
				queue = append(queue, cName)
			}
		}
		for _, pid := range pids {
			if !seenProof[pid] {
				seenProof[pid] = true
				visitedProofs = append(visitedProofs, pid)
			}
		}
	}

	// Transitively close usedNominals through local/embedded nominal definitions in mod.
	closedNom := map[spec.NominalID]bool{}
	for {
		added := false
		for _, nid := range sortedNominalIDs(usedNominals) {
			if closedNom[nid] {
				continue
			}
			closedNom[nid] = true
			if td, ok := typeByID[nid]; ok {
				collectTypeNominals(td.Body, usedNominals)
				added = true
			}
			if rd, ok := recByID[nid]; ok {
				for _, f := range rd.Fields {
					collectTypeNominals(f.Type, usedNominals)
				}
				added = true
			}
			if cd, ok := chByID[nid]; ok {
				for _, v := range cd.Variants {
					for _, f := range v.Fields {
						collectTypeNominals(f.Type, usedNominals)
					}
					for _, ra := range v.RetArgs {
						collectTypeNominals(ra.Type, usedNominals)
						if ra.Row != nil {
							collectTypeNominals(ra.Row, usedNominals)
						}
					}
				}
				added = true
			}
			if pd, ok := protoByID[nid]; ok {
				for _, tr := range pd.Transitions {
					collectTypeNominals(tr.Payload, usedNominals)
				}
				added = true
			}
		}
		if !added {
			break
		}
	}

	h := sha256.New()
	for _, rf := range visitedRefs {
		fmt.Fprintf(h, "ref:%q|rec=%v|loc=%d|br=%d|fb=%d|", rf.Name, rf.IsRecursive, rf.LocalCost, rf.Branching, rf.Fallback)
		if rf.Depth != nil {
			fmt.Fprintf(h, "d=%d|", *rf.Depth)
		}
		for _, p := range rf.Params {
			fmt.Fprintf(h, "tp=%s:%s|", p.Name, p.Kind)
		}
		for _, w := range rf.Where {
			if w.Constraint != nil {
				fmt.Fprintf(h, "wc=%s|", w.Constraint)
			} else {
				fmt.Fprintf(h, "wp=%s:%s:%s:%v|", w.Kind, w.RowVar, w.Field, w.TypeArg)
			}
		}
		for _, a := range rf.Args {
			fmt.Fprintf(h, "arg=%s:%v|", a.Name, a.Type)
		}
		fmt.Fprintf(h, "ret=%v|eff=%s|ctrl=%s/%s/%v|", rf.Ret, rf.Effects, rf.Control.CaptureLabel, rf.Control.RequiredSink, rf.Control.HasLatentSink)
		writeCanonCost(h, rf.Cost)
		writeCanonExprIR(h, rf.Body)
		_, _ = h.Write([]byte(";"))
	}
	for _, pid := range visitedProofs {
		if pc, ok := proofByID[pid]; ok {
			_, _ = h.Write([]byte("proof:"))
			writeCanonicalValue(h, reflect.ValueOf(pc))
		}
	}
	declDigests := ComputeDeclInterfaceDigests(mod)
	for _, nid := range sortedNominalIDs(usedNominals) {
		if _, ok := typeByID[nid]; ok {
			fmt.Fprintf(h, "td:%s=%s|", nid.String(), declDigests[declInterfaceKey(mod.Module, "type", nid)])
		}
		if _, ok := recByID[nid]; ok {
			fmt.Fprintf(h, "rd:%s=%s|", nid.String(), declDigests[declInterfaceKey(mod.Module, "record", nid)])
		}
		if _, ok := chByID[nid]; ok {
			fmt.Fprintf(h, "cd:%s=%s|", nid.String(), declDigests[declInterfaceKey(mod.Module, "choice", nid)])
		}
		if _, ok := protoByID[nid]; ok {
			fmt.Fprintf(h, "pd:%s=%s|", nid.String(), declDigests[declInterfaceKey(mod.Module, "protocol", nid)])
		}
	}
	return hex.EncodeToString(h.Sum(nil))
}

func writeCanonCost(h hash.Hash, cs spec.CostSummary) {
	writeBigMap := func(tag string, m map[string]*big.Int) {
		if len(m) == 0 {
			return
		}
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintf(h, "%s{", tag)
		for _, k := range keys {
			if v := m[k]; v != nil {
				fmt.Fprintf(h, "%s=%s,", k, v.String())
			}
		}
		_, _ = h.Write([]byte("}"))
	}
	writeBigMap("C", cs.Cumulative)
	writeBigMap("DL", cs.DeltaLow)
	writeBigMap("DH", cs.DeltaHigh)
	writeBigMap("P", cs.Peak)
	fmt.Fprintf(h, "D=%d|", cs.Depth)
}

func writeCanonType(h hash.Hash, t spec.Type) {
	if t == nil {
		_, _ = h.Write([]byte("<nil>"))
		return
	}
	_, _ = h.Write([]byte(spec.Deref(t).String()))
}

func writeCanonExprIR(h hash.Hash, ir spec.ExprIR) {
	if ir == nil {
		_, _ = h.Write([]byte("<nil>;"))
		return
	}
	switch e := ir.(type) {
	case *spec.IRConst:
		fmt.Fprintf(h, "const(%d,%v,%d,%s,%q,%x,%v,", e.Kind, e.Bool, e.Uint, e.Dim, e.Str, e.Bytes, e.Glyphs)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRVar:
		fmt.Fprintf(h, "var(%q,%s,", e.Name, e.Origin)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRMove:
		fmt.Fprintf(h, "move(%q,%s,", e.Name, e.Origin)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRCopy:
		fmt.Fprintf(h, "copy(%q,", e.Name)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRDrop:
		fmt.Fprintf(h, "drop(%q,%s,", e.Name, e.Origin)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRLet:
		fmt.Fprintf(h, "let(%q,%s,", e.Name, e.Origin)
		writeCanonType(h, e.BindTy)
		_, _ = h.Write([]byte(","))
		writeCanonExprIR(h, e.Value)
		writeCanonExprIR(h, e.Body)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRSeq:
		fmt.Fprintf(h, "seq[%d](", len(e.Steps))
		for _, s := range e.Steps {
			writeCanonExprIR(h, s)
		}
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRTuple:
		fmt.Fprintf(h, "tup[%d](", len(e.Elems))
		for _, el := range e.Elems {
			writeCanonExprIR(h, el)
		}
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRList:
		fmt.Fprintf(h, "list[%d](", len(e.Elems))
		for _, el := range e.Elems {
			writeCanonExprIR(h, el)
		}
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRRecord:
		nom := ""
		if e.Nominal != nil {
			nom = e.Nominal.String()
		}
		fmt.Fprintf(h, "rec(%s,%d,", nom, len(e.Fields))
		for _, f := range e.Fields {
			fmt.Fprintf(h, "%q:", f.Name)
			writeCanonExprIR(h, f.Value)
		}
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRCtor:
		fmt.Fprintf(h, "ctor(%s,%q,%d,", e.Choice.String(), e.Variant, e.Tag)
		for _, a := range e.Args {
			writeCanonExprIR(h, a)
		}
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRField:
		fmt.Fprintf(h, "field(%q,", e.Field)
		writeCanonExprIR(h, e.Target)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRCase:
		fmt.Fprintf(h, "case(%d,%d,", len(e.Scrutinees), len(e.Arms))
		for _, sc := range e.Scrutinees {
			writeCanonExprIR(h, sc)
		}
		for _, a := range e.Arms {
			fmt.Fprintf(h, "arm(%v,%v,", a.IsRest, a.Dropped)
			writeCanonicalValueNoSpan(h, reflect.ValueOf(a.Patterns))
			for _, b := range a.Bindings {
				fmt.Fprintf(h, "b(%q,%s,", b.Name, b.Origin)
				writeCanonType(h, b.Type)
				_, _ = h.Write([]byte(")"))
			}
			writeCanonExprIR(h, a.Guard)
			writeCanonExprIR(h, a.Body)
			_, _ = h.Write([]byte(")"))
		}
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRIf:
		_, _ = h.Write([]byte("if("))
		writeCanonExprIR(h, e.Cond)
		writeCanonExprIR(h, e.Then)
		writeCanonExprIR(h, e.Else)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRApply:
		fmt.Fprintf(h, "apply(%q,%s,%v,", e.FnName, e.Effects, e.ProofIDs)
		for _, ta := range e.TypeArgs {
			fmt.Fprintf(h, "ta(%s),", ta.String())
		}
		writeCanonExprIR(h, e.Callee)
		for _, a := range e.Args {
			writeCanonExprIR(h, a)
		}
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRPrim:
		fmt.Fprintf(h, "prim(%q,%s,%v,", e.Op, e.Effects, e.ProofIDs)
		for _, ta := range e.TypeArgs {
			fmt.Fprintf(h, "ta(%s),", ta.String())
		}
		for _, a := range e.Args {
			writeCanonExprIR(h, a)
		}
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRClosure:
		fmt.Fprintf(h, "closure(%v,%s,", e.Once, e.Effects)
		for _, p := range e.Params {
			fmt.Fprintf(h, "p(%q,", p.Name)
			writeCanonType(h, p.Type)
			_, _ = h.Write([]byte(")"))
		}
		for _, cp := range e.Captures {
			fmt.Fprintf(h, "c(%q,%s,%v,", cp.Name, cp.Origin, cp.Move)
			writeCanonType(h, cp.Type)
			_, _ = h.Write([]byte(")"))
		}
		writeCanonExprIR(h, e.Body)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRPack:
		fmt.Fprintf(h, "pack(%s,%s,", e.Witness.String(), e.ProofID)
		writeCanonExprIR(h, e.Value)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IROpen:
		fmt.Fprintf(h, "open(%q,%q,%s,", e.Skolem, e.Binding, e.Origin)
		writeCanonExprIR(h, e.Target)
		writeCanonExprIR(h, e.Body)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRHandle:
		fmt.Fprintf(h, "handle(%q,%s,%v,", e.ErrVar, e.ErrOrig, e.Codes)
		writeCanonExprIR(h, e.Body)
		writeCanonExprIR(h, e.Handler)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IREncore:
		fmt.Fprintf(h, "encore(%d,%q,", e.Retries, e.ErrVar)
		writeCanonExprIR(h, e.Body)
		writeCanonExprIR(h, e.Handler)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRRepeat:
		fmt.Fprintf(h, "repeat(%q,%d,", e.Label, e.Count)
		writeCanonExprIR(h, e.Body)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRUsing:
		fmt.Fprintf(h, "using(%q,%s,%d,", e.Name, e.Origin, e.Slot)
		writeCanonExprIR(h, e.Value)
		writeCanonExprIR(h, e.Body)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRScope:
		fmt.Fprintf(h, "scope(%s,", e.Scope)
		writeCanonExprIR(h, e.Issuer)
		writeCanonExprIR(h, e.Body)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRReturn:
		_, _ = h.Write([]byte("ret("))
		writeCanonExprIR(h, e.Value)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRBreak:
		fmt.Fprintf(h, "break(%q,", e.Label)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRFail:
		fmt.Fprintf(h, "fail(%q,", e.Code)
		writeCanonExprIR(h, e.Message)
		writeCanonExprIR(h, e.Payload)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRAbort:
		fmt.Fprintf(h, "abort(%q,", e.Reason)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRCoerce:
		_, _ = h.Write([]byte("coerce("))
		writeCanonType(h, e.From)
		_, _ = h.Write([]byte("->"))
		writeCanonType(h, e.To)
		_, _ = h.Write([]byte(","))
		writeCanonExprIR(h, e.Value)
		_, _ = h.Write([]byte(");"))
	case *spec.IRFrameSend:
		fmt.Fprintf(h, "frame(%q,%s,%q,%q,%v,%q,%q,%s,%s,%s,%s,", e.Target, e.Circuit, e.Sender, e.Kind, e.Glyphs, e.Ref, e.FrameID, e.SpentAns, e.NewAns, e.SpentTil, e.NewTil)
		writeCanonExprIR(h, e.Payload)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	case *spec.IRServe:
		fmt.Fprintf(h, "serve(%q,", e.Route)
		writeCanonExprIR(h, e.Value)
		writeCanonType(h, e.Type)
		_, _ = h.Write([]byte(");"))
	default:
		fmt.Fprintf(h, "expr(%T);", ir)
	}
}

// resolveTypeExpr resolves a surface TypeExpr into a normalized spec.Type while
