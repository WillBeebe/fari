package fari4

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"maps"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/motion"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/fari4/stylesheet"
	"github.com/WillBeebe/fari/wire/fari4/surface"
	"github.com/WillBeebe/fari/wire/fari4/web"
)

// Explain parses, checks, and rechecks src under prof and returns its
// deterministic ExplainReport exposing erased dimensions, inferred effects,
// ownership transfers, coverage summaries, cost contributors, and proof count.
func Explain(src []byte, name string, prof spec.Profile) (spec.ExplainReport, error) {
	if target := motion.Detect(src); target != "" {
		p, err := motion.Compile(src, target)
		if err != nil {
			return spec.ExplainReport{}, err
		}
		sourceDigest := sha256.Sum256(src)
		jsDigest := sha256.Sum256(p.JS)
		module := name
		if module == "" {
			module = p.Entry
		}
		return spec.ExplainReport{
			Module:          module,
			SourceDigest:    hex.EncodeToString(sourceDigest[:]),
			InterfaceDigest: hex.EncodeToString(jsDigest[:]),
			Dimensions: map[string]string{
				"motion_target": p.Target,
				"inputs":        strings.Join(p.Inputs, ","),
				"outputs":       strings.Join(p.Outputs, ","),
			},
			InferredEffects:  map[string]string{p.Entry: "emit<javascript>"},
			CostContributors: map[string]string{p.Entry: fmt.Sprintf("target=%s statements=%d max_cells=%d output_bytes=%d output_sha256=%s", p.Target, p.Statements, p.MaxCells, len(p.JS), hex.EncodeToString(jsDigest[:]))},
		}, nil
	}
	if stylesheet.IsStylesheet(src) {
		p, err := stylesheet.Compile(src)
		if err != nil {
			return spec.ExplainReport{}, err
		}
		sourceDigest := sha256.Sum256(src)
		cssDigest := sha256.Sum256(p.CSS)
		cssHash := hex.EncodeToString(cssDigest[:])
		module := name
		if module == "" {
			module = p.Entry
		}
		return spec.ExplainReport{
			Module:          module,
			SourceDigest:    hex.EncodeToString(sourceDigest[:]),
			InterfaceDigest: cssHash,
			Dimensions:      map[string]string{"stylesheet_entry": p.Entry},
			InferredEffects: map[string]string{p.Entry: "emit<css>"},
			CostContributors: map[string]string{
				"stylesheet": fmt.Sprintf("target=%s rules=%d declarations=%d output_bytes=%d output_sha256=%s", spec.TargetCSS, p.Rules, p.Declarations, len(p.CSS), cssHash),
			},
		}, nil
	}
	if web.IsWeb(src) {
		p, err := web.Compile(src, web.Options{})
		if err != nil {
			return spec.ExplainReport{}, err
		}
		sourceDigest := sha256.Sum256(src)
		goDigest := sha256.Sum256(p.Go)
		goHash := hex.EncodeToString(goDigest[:])
		module := name
		if module == "" {
			module = p.Entry
		}
		return spec.ExplainReport{
			Module:          module,
			SourceDigest:    hex.EncodeToString(sourceDigest[:]),
			InterfaceDigest: goHash,
			Dimensions: map[string]string{
				"web_entry": p.Entry,
				"pages":     strings.Join(p.Pages, ","),
				"actions":   strings.Join(p.Actions, ","),
				"stores":    strings.Join(p.Stores, ","),
				"styles":    strings.Join(p.Styles, ","),
			},
			InferredEffects: map[string]string{p.Entry: "serve<http>"},
			CostContributors: map[string]string{
				"web": fmt.Sprintf("target=%s pages=%d actions=%d stores=%d output_bytes=%d output_sha256=%s", spec.TargetWeb, len(p.Pages), len(p.Actions), len(p.Stores), len(p.Go), goHash),
			},
		}, nil
	}
	if surface.IsSurface(src) {
		return explainSurface(src)
	}
	mod, err := CheckWithProfile(src, name, prof)
	if err != nil {
		return spec.ExplainReport{}, err
	}
	return ExplainModule(mod), nil
}

// Keep the pure helpers' effects distinct from the presentation entry. Its
// interface digest binds the checked plan, including schemas and tables.
func explainSurface(src []byte) (spec.ExplainReport, error) {
	p, err := surface.Compile(src)
	if err != nil {
		return spec.ExplainReport{}, err
	}
	rep := ExplainModule(p.Module)
	rep.SourceDigest = spelling.ComputeSourceDigest(src)
	rep.InterfaceDigest = spelling.ComputeSourceDigest(p.PlanJSON)
	if rep.InferredEffects == nil {
		rep.InferredEffects = map[string]string{}
	}
	rep.InferredEffects[p.Entry] = "present<S>"
	if rep.Dimensions == nil {
		rep.Dimensions = map[string]string{}
	}
	rep.Dimensions["surface:"+p.Entry] = string(p.PlanJSON)
	if rep.CostContributors == nil {
		rep.CostContributors = map[string]string{}
	}
	if m := p.Machine; m != nil {
		pairs := 0
		for _, events := range m.Cases {
			pairs += len(events)
		}
		rep.Dimensions["machine:"+p.Entry] = fmt.Sprintf("%s, initial %s, %s(%s, %s) -> %s, %d state/event pairs", p.ABI, m.Initial["tag"], m.Update, m.State, p.Intent, m.State, pairs)
	}
	b := p.Bounds
	rep.CostContributors[p.Entry] = fmt.Sprintf("target=%s elements=%d text=%d depth=%d actions=%d steps=%d html_bytes=%d binding_bytes=%d", spec.TargetGoHTML, b.Elements, b.TextNodes, b.Depth, b.Actions, b.Steps, b.HTMLBytes, b.BindingBytes+2)
	return rep, nil
}

// ExplainModule produces a self-contained, deterministically ordered
// ExplainReport from a checked ModuleIR without mutating mod.
func ExplainModule(mod *spec.ModuleIR) spec.ExplainReport {
	if mod == nil {
		return spec.ExplainReport{}
	}
	rep := spec.ExplainReport{
		Module:          mod.Explain.Module,
		SourceDigest:    mod.Explain.SourceDigest,
		InterfaceDigest: mod.Explain.InterfaceDigest,
		ProofCount:      len(mod.Proofs),
	}
	if rep.Module == "" {
		rep.Module = mod.Module
	}
	if rep.SourceDigest == "" {
		rep.SourceDigest = moduleSourceDigest(mod, nil)
	}
	if rep.InterfaceDigest == "" {
		rep.InterfaceDigest = mod.Interface.InterfaceDigest
	}
	if mod.Explain.ProofCount > rep.ProofCount {
		rep.ProofCount = mod.Explain.ProofCount
	}

	if len(mod.Explain.Dimensions) > 0 {
		rep.Dimensions = maps.Clone(mod.Explain.Dimensions)
	}
	if len(mod.Explain.InferredEffects) > 0 {
		rep.InferredEffects = maps.Clone(mod.Explain.InferredEffects)
	}
	if len(mod.Explain.CostContributors) > 0 {
		rep.CostContributors = maps.Clone(mod.Explain.CostContributors)
	}

	// Ensure signature-level dimensional quantities, inferred effects, and
	// refrain cost summaries are exposed even when core didn't record a literal
	// expression entry for them.
	dc := newDimCollector(mod, &rep.Dimensions)
	for _, inp := range mod.Inputs {
		dc.collect("input:"+inp.Name, inp.Type)
	}
	for _, ref := range mod.Refrains {
		for _, arg := range ref.Args {
			dc.collect("param:"+ref.Name+"."+arg.Name, arg.Type)
		}
		dc.collect("return:"+ref.Name, ref.Ret)

		if rep.InferredEffects == nil {
			rep.InferredEffects = map[string]string{}
		}
		if _, ok := rep.InferredEffects[ref.Name]; !ok {
			rep.InferredEffects[ref.Name] = ref.Effects.String()
		}
		if rep.CostContributors == nil {
			rep.CostContributors = map[string]string{}
		}
		if _, ok := rep.CostContributors[ref.Name]; !ok {
			if summary := formatCostSummary(ref.Cost); summary != "" {
				rep.CostContributors[ref.Name] = summary
			}
		}
	}

	if len(mod.Explain.Ownership) > 0 {
		rep.Ownership = append([]spec.OwnershipEvent(nil), mod.Explain.Ownership...)
		sort.SliceStable(rep.Ownership, func(i, j int) bool {
			a, b := rep.Ownership[i], rep.Ownership[j]
			if a.Span.File != b.Span.File {
				return a.Span.File < b.Span.File
			}
			if a.Span.Start.Offset != b.Span.Start.Offset {
				return a.Span.Start.Offset < b.Span.Start.Offset
			}
			if a.Action != b.Action {
				return a.Action < b.Action
			}
			if a.Origin != b.Origin {
				return a.Origin < b.Origin
			}
			return a.Name < b.Name
		})
	}

	if len(mod.Explain.CoverageSummaries) > 0 {
		rep.CoverageSummaries = append([]spec.CoverageSummary(nil), mod.Explain.CoverageSummaries...)
		sort.SliceStable(rep.CoverageSummaries, func(i, j int) bool {
			a, b := rep.CoverageSummaries[i], rep.CoverageSummaries[j]
			if a.Span.File != b.Span.File {
				return a.Span.File < b.Span.File
			}
			return a.Span.Start.Offset < b.Span.Start.Offset
		})
	}

	return rep
}

// ExplainLegacy builds a Chapter 09 migration explanation for an already
// validated legacy Fari 1–3 source buffer without altering legacy semantics.
func ExplainLegacy(src []byte, name string) spec.ExplainReport {
	modName := name
	if modName == "" {
		modName = "<legacy>"
	}
	bytesLen, glyphMatches, cells, pcmBytes, durationMS := spelling.SourcePCMBytes(src)
	return spec.ExplainReport{
		Module:       modName,
		SourceDigest: spelling.ComputeSourceDigest(src),
		InferredEffects: map[string]string{
			"<legacy>": "legacy Fari 1-3 source; untagged values become raw data at the Fari 4 boundary",
		},
		CostContributors: map[string]string{
			"source_bytes":       fmt.Sprintf("%d", bytesLen),
			"source_cells":       fmt.Sprintf("%d", cells),
			"source_duration_ms": fmt.Sprintf("%d", durationMS),
			"source_glyphs":      fmt.Sprintf("%d", glyphMatches),
			"source_pcm_bytes":   fmt.Sprintf("%d", pcmBytes),
		},
		ProofCount: 0,
	}
}

// FormatExplain renders rep as a deterministic human-readable multi-section summary.
func FormatExplain(rep spec.ExplainReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "module: %s\n", rep.Module)
	if rep.SourceDigest != "" {
		fmt.Fprintf(&b, "source_digest: %s\n", rep.SourceDigest)
	}
	if rep.InterfaceDigest != "" {
		fmt.Fprintf(&b, "interface_digest: %s\n", rep.InterfaceDigest)
	}
	fmt.Fprintf(&b, "proof_count: %d\n", rep.ProofCount)

	writeSortedMap(&b, "imports", rep.Imports)
	writeSortedMap(&b, "dimensions", rep.Dimensions)
	writeSortedMap(&b, "inferred_effects", rep.InferredEffects)

	if len(rep.Ownership) > 0 {
		b.WriteString("ownership:\n")
		for _, ev := range rep.Ownership {
			loc := ev.Span.String()
			if ev.Detail != "" {
				fmt.Fprintf(&b, "  - %s %s %s (%s) [%s]\n", ev.Action, ev.Name, ev.Origin, loc, ev.Detail)
			} else {
				fmt.Fprintf(&b, "  - %s %s %s (%s)\n", ev.Action, ev.Name, ev.Origin, loc)
			}
		}
	}

	if len(rep.CoverageSummaries) > 0 {
		b.WriteString("coverage:\n")
		for _, cs := range rep.CoverageSummaries {
			fmt.Fprintf(&b, "  - %s: covered=%d/%d exhaustive=%t\n", cs.Span.String(), cs.Covered, cs.TotalTuples, cs.Exhaustive)
		}
	}

	writeSortedMap(&b, "cost_contributors", rep.CostContributors)
	return b.String()
}

// FormatExplainJSON encodes rep as deterministic indented JSON with a trailing newline.
func FormatExplainJSON(rep spec.ExplainReport) ([]byte, error) {
	b, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(b, '\n'), nil
}

func writeSortedMap(b *strings.Builder, heading string, m map[string]string) {
	if len(m) == 0 {
		return
	}
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	fmt.Fprintf(b, "%s:\n", heading)
	for _, k := range keys {
		fmt.Fprintf(b, "  %s: %s\n", k, m[k])
	}
}

type dimCollector struct {
	mod     *spec.ModuleIR
	out     *map[string]string
	records map[spec.NominalID]spec.RecordDefIR
	choices map[spec.NominalID]spec.ChoiceDefIR
	types   map[spec.NominalID]spec.TypeDefIR
}

func newDimCollector(mod *spec.ModuleIR, out *map[string]string) *dimCollector {
	dc := &dimCollector{
		mod: mod,
		out: out,
	}
	if mod != nil {
		if len(mod.Records) > 0 {
			dc.records = make(map[spec.NominalID]spec.RecordDefIR, len(mod.Records))
			for _, r := range mod.Records {
				dc.records[r.ID] = r
			}
		}
		if len(mod.Choices) > 0 {
			dc.choices = make(map[spec.NominalID]spec.ChoiceDefIR, len(mod.Choices))
			for _, c := range mod.Choices {
				dc.choices[c.ID] = c
			}
		}
		if len(mod.Types) > 0 {
			dc.types = make(map[spec.NominalID]spec.TypeDefIR, len(mod.Types))
			for _, td := range mod.Types {
				dc.types[td.ID] = td
			}
		}
	}
	return dc
}

func (dc *dimCollector) record(key, val string) {
	if *dc.out == nil {
		*dc.out = map[string]string{}
	}
	if _, ok := (*dc.out)[key]; !ok {
		(*dc.out)[key] = val
	}
}

func (dc *dimCollector) collect(key string, t spec.Type) {
	dc.walk(key, t, nil, nil, map[string]bool{})
}

func (dc *dimCollector) lookupNominal(id spec.NominalID) (rec *spec.RecordDefIR, ch *spec.ChoiceDefIR, td *spec.TypeDefIR) {
	if r, ok := dc.records[id]; ok {
		return &r, nil, nil
	}
	if c, ok := dc.choices[id]; ok {
		return nil, &c, nil
	}
	if t, ok := dc.types[id]; ok {
		return nil, nil, &t
	}
	// Fallback match by bare name when Module was left empty in synthetic IR.
	if id.Module == "" && dc.mod != nil {
		for _, r := range dc.mod.Records {
			if r.ID.Name == id.Name {
				rr := r
				return &rr, nil, nil
			}
		}
		for _, c := range dc.mod.Choices {
			if c.ID.Name == id.Name {
				cc := c
				return nil, &cc, nil
			}
		}
		for _, t := range dc.mod.Types {
			if t.ID.Name == id.Name {
				tt := t
				return nil, nil, &tt
			}
		}
	}
	return nil, nil, nil
}

func substExplainDim(d spec.Dim, dimEnv map[string]spec.Dim) spec.Dim {
	if len(dimEnv) == 0 {
		return d
	}
	if d.Var != "" {
		if rep, ok := dimEnv[d.Var]; ok {
			return rep
		}
		return d
	}
	if len(d.Entries) == 0 {
		return d
	}
	acc := spec.DimOne()
	for _, e := range d.Entries {
		if strings.HasPrefix(e.Base, "$") {
			if rep, ok := dimEnv[e.Base[1:]]; ok {
				if e.Exp > 0 {
					for i := 0; i < e.Exp; i++ {
						acc = acc.Mul(rep)
					}
				} else if e.Exp < 0 {
					for i := 0; i < -e.Exp; i++ {
						acc = acc.Div(rep)
					}
				}
				continue
			}
		}
		acc = acc.Mul(spec.Dim{Entries: []spec.DimEntry{e}})
	}
	return acc
}

func (dc *dimCollector) walk(key string, t spec.Type, dimEnv map[string]spec.Dim, typeEnv map[string]spec.Type, visited map[string]bool) {
	if t == nil {
		return
	}
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)
	switch x := t.(type) {
	case *spec.TVar:
		if rep, ok := typeEnv[x.Name]; ok && rep != nil {
			if tv, isSelf := spec.Deref(rep).(*spec.TVar); isSelf && tv.Name == x.Name {
				return
			}
			nextTypeEnv := maps.Clone(typeEnv)
			delete(nextTypeEnv, x.Name)
			dc.walk(key, rep, dimEnv, nextTypeEnv, visited)
		}
	case *spec.TQuantity:
		dim := substExplainDim(x.Dim, dimEnv)
		if !dim.IsOne() {
			q := &spec.TQuantity{Dim: dim, Low: x.Low, High: x.High}
			dc.record(key, q.String())
		}
	case *spec.TOption:
		dc.walk(key, x.Elem, dimEnv, typeEnv, visited)
	case *spec.TResult:
		dc.walk(key+".ok", x.Ok, dimEnv, typeEnv, visited)
		dc.walk(key+".err", x.Err, dimEnv, typeEnv, visited)
	case *spec.TSeq:
		dc.walk(key+"[]", x.Elem, dimEnv, typeEnv, visited)
	case *spec.TTuple:
		for i, el := range x.Elems {
			dc.walk(fmt.Sprintf("%s.%d", key, i), el, dimEnv, typeEnv, visited)
		}
	case *spec.TRecord:
		for _, f := range x.Fields {
			dc.walk(key+"."+f.Name, f.Type, dimEnv, typeEnv, visited)
		}
	case *spec.TNominal:
		rec, ch, td := dc.lookupNominal(x.ID)
		var params []spec.Binder
		if rec != nil {
			params = rec.Params
		} else if ch != nil {
			params = ch.Params
		} else if td != nil {
			params = td.Params
		}

		var childDimEnv map[string]spec.Dim
		var childTypeEnv map[string]spec.Type
		for i, a := range x.Args {
			argLabel := fmt.Sprintf("%d", i)
			paramName := ""
			if i < len(params) && params[i].Name != "" {
				paramName = params[i].Name
				argLabel = paramName
			}
			argKey := fmt.Sprintf("%s<%s>", key, argLabel)
			switch a.Kind.Tag {
			case spec.KindType, spec.KindData:
				dc.walk(argKey, a.Type, dimEnv, typeEnv, visited)
				if paramName != "" && a.Type != nil {
					bound := substExplainType(a.Type, dimEnv, typeEnv)
					if tv, ok := spec.Deref(bound).(*spec.TVar); !ok || tv.Name != paramName {
						if childTypeEnv == nil {
							childTypeEnv = map[string]spec.Type{}
						}
						childTypeEnv[paramName] = bound
					}
				}
			case spec.KindRow:
				dc.walk(argKey, a.Row, dimEnv, typeEnv, visited)
			case spec.KindDim:
				d := substExplainDim(a.Dim, dimEnv)
				if paramName != "" && d.Var != paramName {
					if childDimEnv == nil {
						childDimEnv = map[string]spec.Dim{}
					}
					childDimEnv[paramName] = d
				}
				if !d.IsOne() {
					dc.record(argKey, d.String())
				}
			}
		}

		visitKey := x.String()
		if visited[visitKey] {
			return
		}
		visited[visitKey] = true
		defer delete(visited, visitKey)

		if rec != nil {
			for _, f := range rec.Fields {
				dc.walk(key+"."+f.Name, f.Type, childDimEnv, childTypeEnv, visited)
			}
		} else if ch != nil {
			for _, v := range ch.Variants {
				for i, f := range v.Fields {
					fname := f.Name
					if fname == "" {
						fname = fmt.Sprintf("%d", i)
					}
					dc.walk(key+"."+v.Name+"."+fname, f.Type, childDimEnv, childTypeEnv, visited)
				}
			}
		} else if td != nil && td.Body != nil {
			dc.walk(key, td.Body, childDimEnv, childTypeEnv, visited)
		}
	case *spec.TFn:
		for i, p := range x.Params {
			dc.walk(fmt.Sprintf("%s.arg%d", key, i), p, dimEnv, typeEnv, visited)
		}
		dc.walk(key+".ret", x.Ret, dimEnv, typeEnv, visited)
	case *spec.TExists:
		nextDimEnv := dimEnv
		nextTypeEnv := typeEnv
		if x.Binder.Kind.Tag == spec.KindDim && x.Binder.Name != "" {
			if _, ok := dimEnv[x.Binder.Name]; ok {
				nextDimEnv = maps.Clone(dimEnv)
				delete(nextDimEnv, x.Binder.Name)
			}
		} else if (x.Binder.Kind.Tag == spec.KindType || x.Binder.Kind.Tag == spec.KindData) && x.Binder.Name != "" {
			if _, ok := typeEnv[x.Binder.Name]; ok {
				nextTypeEnv = maps.Clone(typeEnv)
				delete(nextTypeEnv, x.Binder.Name)
			}
		}
		dc.walk(key, x.Body, nextDimEnv, nextTypeEnv, visited)
	case *spec.TIndex:
		dc.walk(key+".key", x.Key, dimEnv, typeEnv, visited)
		dc.walk(key+".val", x.Value, dimEnv, typeEnv, visited)
	case *spec.TSet:
		dc.walk(key+".key", x.Key, dimEnv, typeEnv, visited)
	case *spec.TTree:
		dc.walk(key+".elem", x.Elem, dimEnv, typeEnv, visited)
	case *spec.TTicket:
		dc.walk(key+".payload", x.Payload, dimEnv, typeEnv, visited)
	case *spec.TRound:
		dc.walk(key+".payload", x.Payload, dimEnv, typeEnv, visited)
	case *spec.TReply:
		dc.walk(key+".payload", x.Payload, dimEnv, typeEnv, visited)
	case *spec.TSnapshot:
		dc.walk(key+".elem", x.Elem, dimEnv, typeEnv, visited)
	case *spec.TPatch:
		dc.walk(key+".elem", x.Elem, dimEnv, typeEnv, visited)
	case *spec.TEvent:
		dc.walk(key+".elem", x.Elem, dimEnv, typeEnv, visited)
	case *spec.TCodec:
		dc.walk(key+".elem", x.Elem, dimEnv, typeEnv, visited)
	case *spec.TPreserved:
		dc.walk(key+".elem", x.Elem, dimEnv, typeEnv, visited)
	}
}

func collectTypeDimensions(key string, t spec.Type, out *map[string]string) {
	newDimCollector(nil, out).collect(key, t)
}

func substExplainType(t spec.Type, dimEnv map[string]spec.Dim, typeEnv map[string]spec.Type) spec.Type {
	if t == nil || (len(dimEnv) == 0 && len(typeEnv) == 0) {
		return t
	}
	t = spec.Deref(t)
	if t == nil {
		return nil
	}
	switch x := t.(type) {
	case *spec.TVar:
		if rep, ok := typeEnv[x.Name]; ok && rep != nil {
			return rep
		}
		return x
	case *spec.TLabeled:
		inner := substExplainType(x.Inner, dimEnv, typeEnv)
		if inner == x.Inner {
			return x
		}
		cp := *x
		cp.Inner = inner
		return &cp
	case *spec.TQuantity:
		dim := substExplainDim(x.Dim, dimEnv)
		if dim.Equal(x.Dim) {
			return x
		}
		cp := *x
		cp.Dim = dim
		return &cp
	case *spec.TOption:
		elem := substExplainType(x.Elem, dimEnv, typeEnv)
		if elem == x.Elem {
			return x
		}
		return &spec.TOption{Elem: elem}
	case *spec.TResult:
		okT := substExplainType(x.Ok, dimEnv, typeEnv)
		errT := substExplainType(x.Err, dimEnv, typeEnv)
		if okT == x.Ok && errT == x.Err {
			return x
		}
		return &spec.TResult{Ok: okT, Err: errT}
	case *spec.TSeq:
		elem := substExplainType(x.Elem, dimEnv, typeEnv)
		if elem == x.Elem {
			return x
		}
		cp := *x
		cp.Elem = elem
		return &cp
	case *spec.TTuple:
		elems := make([]spec.Type, len(x.Elems))
		changed := false
		for i, el := range x.Elems {
			elems[i] = substExplainType(el, dimEnv, typeEnv)
			if elems[i] != el {
				changed = true
			}
		}
		if !changed {
			return x
		}
		return &spec.TTuple{Elems: elems}
	case *spec.TRecord:
		flds := make([]spec.RowField, len(x.Fields))
		changed := false
		for i, f := range x.Fields {
			ft := substExplainType(f.Type, dimEnv, typeEnv)
			flds[i] = spec.RowField{Name: f.Name, Type: ft}
			if ft != f.Type {
				changed = true
			}
		}
		if !changed {
			return x
		}
		cp := *x
		cp.Fields = flds
		return &cp
	case *spec.TNominal:
		if len(x.Args) == 0 {
			return x
		}
		args := make([]spec.StaticVal, len(x.Args))
		changed := false
		for i, a := range x.Args {
			na := a
			switch a.Kind.Tag {
			case spec.KindType, spec.KindData:
				na.Type = substExplainType(a.Type, dimEnv, typeEnv)
				if na.Type != a.Type {
					changed = true
				}
			case spec.KindRow:
				if a.Row != nil {
					if r, ok := substExplainType(a.Row, dimEnv, typeEnv).(*spec.TRecord); ok && r != a.Row {
						na.Row = r
						changed = true
					}
				}
			case spec.KindDim:
				na.Dim = substExplainDim(a.Dim, dimEnv)
				if !na.Dim.Equal(a.Dim) {
					changed = true
				}
			}
			args[i] = na
		}
		if !changed {
			return x
		}
		cp := *x
		cp.Args = args
		return &cp
	case *spec.TFn:
		params := make([]spec.Type, len(x.Params))
		changed := false
		for i, p := range x.Params {
			params[i] = substExplainType(p, dimEnv, typeEnv)
			if params[i] != p {
				changed = true
			}
		}
		ret := substExplainType(x.Ret, dimEnv, typeEnv)
		if ret != x.Ret {
			changed = true
		}
		if !changed {
			return x
		}
		cp := *x
		cp.Params = params
		cp.Ret = ret
		return &cp
	case *spec.TExists:
		nextDimEnv := dimEnv
		nextTypeEnv := typeEnv
		if x.Binder.Kind.Tag == spec.KindDim && x.Binder.Name != "" {
			if _, ok := dimEnv[x.Binder.Name]; ok {
				nextDimEnv = maps.Clone(dimEnv)
				delete(nextDimEnv, x.Binder.Name)
			}
		} else if (x.Binder.Kind.Tag == spec.KindType || x.Binder.Kind.Tag == spec.KindData) && x.Binder.Name != "" {
			if _, ok := typeEnv[x.Binder.Name]; ok {
				nextTypeEnv = maps.Clone(typeEnv)
				delete(nextTypeEnv, x.Binder.Name)
			}
		}
		body := substExplainType(x.Body, nextDimEnv, nextTypeEnv)
		if body == x.Body {
			return x
		}
		cp := *x
		cp.Body = body
		return &cp
	case *spec.TIndex:
		k := substExplainType(x.Key, dimEnv, typeEnv)
		v := substExplainType(x.Value, dimEnv, typeEnv)
		if k == x.Key && v == x.Value {
			return x
		}
		cp := *x
		cp.Key = k
		cp.Value = v
		return &cp
	case *spec.TSet:
		k := substExplainType(x.Key, dimEnv, typeEnv)
		if k == x.Key {
			return x
		}
		cp := *x
		cp.Key = k
		return &cp
	case *spec.TTree:
		el := substExplainType(x.Elem, dimEnv, typeEnv)
		if el == x.Elem {
			return x
		}
		cp := *x
		cp.Elem = el
		return &cp
	case *spec.TTicket:
		p := substExplainType(x.Payload, dimEnv, typeEnv)
		if p == x.Payload {
			return x
		}
		cp := *x
		cp.Payload = p
		return &cp
	case *spec.TRound:
		p := substExplainType(x.Payload, dimEnv, typeEnv)
		if p == x.Payload {
			return x
		}
		cp := *x
		cp.Payload = p
		return &cp
	case *spec.TReply:
		p := substExplainType(x.Payload, dimEnv, typeEnv)
		if p == x.Payload {
			return x
		}
		cp := *x
		cp.Payload = p
		return &cp
	case *spec.TSnapshot:
		el := substExplainType(x.Elem, dimEnv, typeEnv)
		if el == x.Elem {
			return x
		}
		cp := *x
		cp.Elem = el
		return &cp
	case *spec.TPatch:
		el := substExplainType(x.Elem, dimEnv, typeEnv)
		if el == x.Elem {
			return x
		}
		cp := *x
		cp.Elem = el
		return &cp
	case *spec.TEvent:
		el := substExplainType(x.Elem, dimEnv, typeEnv)
		if el == x.Elem {
			return x
		}
		cp := *x
		cp.Elem = el
		return &cp
	case *spec.TCodec:
		el := substExplainType(x.Elem, dimEnv, typeEnv)
		if el == x.Elem {
			return x
		}
		cp := *x
		cp.Elem = el
		return &cp
	case *spec.TPreserved:
		el := substExplainType(x.Elem, dimEnv, typeEnv)
		if el == x.Elem {
			return x
		}
		cp := *x
		cp.Elem = el
		return &cp
	default:
		return x
	}
}

func formatCostSummary(cs spec.CostSummary) string {
	var parts []string
	if len(cs.Cumulative) > 0 {
		keys := make([]string, 0, len(cs.Cumulative))
		for k := range cs.Cumulative {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			if v := cs.Cumulative[k]; v != nil {
				parts = append(parts, fmt.Sprintf("%s<=%s", k, v.String()))
			}
		}
	}
	if cs.Depth > 0 || len(parts) > 0 {
		parts = append(parts, fmt.Sprintf("depth<=%d", cs.Depth))
	}
	return strings.Join(parts, ", ")
}
