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
	for _, inp := range mod.Inputs {
		collectTypeDimensions("input:"+inp.Name, inp.Type, &rep.Dimensions)
	}
	for _, ref := range mod.Refrains {
		for _, arg := range ref.Args {
			collectTypeDimensions("param:"+ref.Name+"."+arg.Name, arg.Type, &rep.Dimensions)
		}
		collectTypeDimensions("return:"+ref.Name, ref.Ret, &rep.Dimensions)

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

func collectTypeDimensions(key string, t spec.Type, out *map[string]string) {
	if t == nil {
		return
	}
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)
	switch x := t.(type) {
	case *spec.TQuantity:
		if !x.Dim.IsOne() && len(x.Dim.Entries) > 0 {
			if *out == nil {
				*out = map[string]string{}
			}
			if _, ok := (*out)[key]; !ok {
				(*out)[key] = x.String()
			}
		}
	case *spec.TOption:
		collectTypeDimensions(key, x.Elem, out)
	case *spec.TResult:
		collectTypeDimensions(key+".ok", x.Ok, out)
		collectTypeDimensions(key+".err", x.Err, out)
	case *spec.TSeq:
		collectTypeDimensions(key+"[]", x.Elem, out)
	case *spec.TTuple:
		for i, el := range x.Elems {
			collectTypeDimensions(fmt.Sprintf("%s.%d", key, i), el, out)
		}
	case *spec.TRecord:
		for _, f := range x.Fields {
			collectTypeDimensions(key+"."+f.Name, f.Type, out)
		}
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
