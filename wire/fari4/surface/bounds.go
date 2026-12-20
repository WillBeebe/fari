package surface

import "github.com/WillBeebe/fari/wire/fari4/spec"

// Bounds reports conservative maxima for a single projection. Output bytes,
// materializations and evaluation steps have independent units.
type Bounds struct {
	Elements, Actions, HTMLBytes, BindingBytes, Steps, Depth, TextNodes int
}

type work struct {
	Bounds
	minRoots, maxRoots int
	SvgChildren        int
	EventMask          uint8
}

// All dimensional limits are bounded well below int overflow while staying
// above the largest surface-v3 profile ceiling (512 KiB HTML bytes).
const satCap = (512 << 10) + 1

func sat(n int) int { return min(n, satCap) }

func (w work) sum(v work) work {
	return work{Bounds: Bounds{
		Elements: sat(w.Elements + v.Elements), Actions: sat(w.Actions + v.Actions),
		HTMLBytes: sat(w.HTMLBytes + v.HTMLBytes), BindingBytes: sat(w.BindingBytes + v.BindingBytes),
		Steps: sat(w.Steps + v.Steps), Depth: max(w.Depth, v.Depth), TextNodes: sat(w.TextNodes + v.TextNodes),
	}, minRoots: sat(w.minRoots + v.minRoots), maxRoots: sat(w.maxRoots + v.maxRoots),
		SvgChildren: sat(w.SvgChildren + v.SvgChildren), EventMask: w.EventMask | v.EventMask}
}

func (w work) branch(v work) work {
	return work{Bounds: Bounds{
		Elements: max(w.Elements, v.Elements), Actions: max(w.Actions, v.Actions),
		HTMLBytes: max(w.HTMLBytes, v.HTMLBytes), BindingBytes: max(w.BindingBytes, v.BindingBytes),
		Steps: max(w.Steps, v.Steps), Depth: max(w.Depth, v.Depth), TextNodes: max(w.TextNodes, v.TextNodes),
	}, minRoots: min(w.minRoots, v.minRoots), maxRoots: max(w.maxRoots, v.maxRoots),
		SvgChildren: max(w.SvgChildren, v.SvgChildren), EventMask: w.EventMask | v.EventMask}
}

func (w work) check(sp spec.Span, limits ProfileLimits) {
	for _, b := range []struct {
		name     string
		n, limit int
	}{
		{"mounted elements", w.Elements, limits.MaxElements}, {"depth", w.Depth, limits.MaxDepth},
		{"actions", w.Actions, limits.MaxActions}, {"text nodes", w.TextNodes, limits.MaxElements},
		{"HTML bytes", w.HTMLBytes, limits.MaxHTML}, {"binding bytes", w.BindingBytes + 2, limits.MaxBindings},
		{"expanded steps", w.Steps, spec.DefaultMaxExpandedSteps},
	} {
		if b.n > b.limit {
			fail(spec.ErrBudget, sp, "%s bound %d exceeds %d", b.name, b.n, b.limit)
		}
	}
}
