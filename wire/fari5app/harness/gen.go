package harness

import (
	"fmt"
	"math"
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// RNG is a deterministic SplitMix64/xorshift64* pseudo-random number generator.
// It carries zero global state so concurrent `-race` test runs remain reproducible.
type RNG struct {
	state uint64
}

// NewRNG initializes a deterministic RNG from seed.
func NewRNG(seed uint64) *RNG {
	s := seed
	if s == 0 {
		s = 0x9e3779b97f4a7c15
	}
	return &RNG{state: s}
}

// NextUint64 advances the RNG using SplitMix64 and returns a pseudo-random uint64.
func (r *RNG) NextUint64() uint64 {
	r.state += 0x9e3779b97f4a7c15
	z := r.state
	z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
	z = (z ^ (z >> 27)) * 0x94d049bb133111eb
	return z ^ (z >> 31)
}

// Fork derives an independent deterministic child RNG from salt.
func (r *RNG) Fork(salt uint64) *RNG {
	return NewRNG(r.NextUint64() ^ salt ^ 0x517cc1b727220a95)
}

// Bool returns a pseudo-random boolean.
func (r *RNG) Bool() bool {
	return (r.NextUint64() & 1) == 1
}

// Uint64n returns a uniform pseudo-random value in [0, n). Returns 0 if n == 0.
func (r *RNG) Uint64n(n uint64) uint64 {
	if n <= 1 {
		return 0
	}
	threshold := (-n) % n
	for {
		v := r.NextUint64()
		if v >= threshold {
			return v % n
		}
	}
}

// IntRange returns a deterministic pseudo-random int64 in [minV, maxV].
func (r *RNG) IntRange(minV, maxV int64) int64 {
	if maxV <= minV {
		return minV
	}
	// Overflow-safe span computation in uint64.
	span := uint64(maxV) - uint64(minV)
	if span == math.MaxUint64 {
		return int64(r.NextUint64())
	}
	off := r.Uint64n(span + 1)
	return int64(uint64(minV) + off)
}

// UIntRange returns a deterministic pseudo-random uint64 in [minV, maxV].
func (r *RNG) UIntRange(minV, maxV uint64) uint64 {
	if maxV <= minV {
		return minV
	}
	span := maxV - minV
	if span == math.MaxUint64 {
		return r.NextUint64()
	}
	return minV + r.Uint64n(span+1)
}

// GeneratorRegistry resolves declared ir.GeneratorSpecs and synthesizes bounded
// deterministic eval.Value inputs for P7 scenarios and properties.
type GeneratorRegistry struct {
	prog *ir.Program
	gens map[string]ir.GeneratorSpec
}

// NewGeneratorRegistry builds a generator lookup table from prog.Generators.
func NewGeneratorRegistry(prog *ir.Program) *GeneratorRegistry {
	gens := make(map[string]ir.GeneratorSpec)
	if prog != nil {
		for _, g := range prog.Generators {
			gens[g.Name] = g
		}
	}
	return &GeneratorRegistry{prog: prog, gens: gens}
}

// GenerateBinding draws a deterministic value for binding at caseIndex using rng.
func (gr *GeneratorRegistry) GenerateBinding(b ir.GeneratorBinding, caseIndex int, rng *RNG) (eval.Value, error) {
	if b.Generator != "" {
		if gs, ok := gr.gens[b.Generator]; ok {
			return gr.GenerateSpec(gs, b.Type, caseIndex, rng, 0)
		}
		return eval.Value{}, fmt.Errorf("undeclared generator %q", b.Generator)
	}
	if b.Type == nil {
		return eval.Value{}, fmt.Errorf("quantifier %q missing both generator and type", b.Name)
	}
	return gr.GenerateType(b.Type, caseIndex, rng, 0)
}

// GenerateSpec draws a bounded value according to gs.
func (gr *GeneratorRegistry) GenerateSpec(gs ir.GeneratorSpec, expectedType *ir.Type, caseIndex int, rng *RNG, depth int) (eval.Value, error) {
	if depth > 8 {
		return eval.UnitVal(), nil
	}
	outT := gs.OutputType
	if outT == nil {
		outT = expectedType
	}
	resolved := gr.resolveType(outT)

	switch gs.Kind {
	case ir.GenBool:
		if caseIndex == 0 {
			return eval.BoolVal(false), nil
		}
		if caseIndex == 1 {
			return eval.BoolVal(true), nil
		}
		return eval.BoolVal(rng.Bool()), nil

	case ir.GenIntRange:
		return gr.genIntFromBounds(resolved, gs.MinInt, gs.MaxInt, caseIndex, rng), nil

	case ir.GenUtf8:
		minL, maxL := clampStrLens(gs.MinLen, gs.MaxLen, resolved)
		return gr.genUtf8(minL, maxL, caseIndex, rng), nil

	case ir.GenBytes:
		minL, maxL := clampBytesLens(gs.MinLen, gs.MaxLen, resolved)
		return gr.genBytes(minL, maxL, caseIndex, rng), nil

	case ir.GenSeq:
		maxL := gs.MaxLen
		if resolved != nil && resolved.Kind == ir.TypeSeq && resolved.Max > 0 && (maxL == 0 || resolved.Max < maxL) {
			maxL = resolved.Max
		}
		if maxL == 0 {
			maxL = 8
		}
		minL := gs.MinLen
		if resolved != nil && resolved.Kind == ir.TypeSeq && resolved.Min > minL {
			minL = resolved.Min
		}
		if minL > maxL {
			maxL = minL
		}
		seqLen := int(rng.UIntRange(minL, maxL))
		if caseIndex == 0 {
			seqLen = int(minL)
		} else if caseIndex == 1 && maxL > minL {
			seqLen = int(minL + 1)
		}
		var elemT *ir.Type
		if resolved != nil && resolved.Kind == ir.TypeSeq {
			elemT = resolved.Elem
		}
		elems := make([]eval.Value, seqLen)
		for i := 0; i < seqLen; i++ {
			var ev eval.Value
			var err error
			if gs.ElemGen != "" {
				if sub, ok := gr.gens[gs.ElemGen]; ok {
					ev, err = gr.GenerateSpec(sub, elemT, caseIndex+i, rng, depth+1)
				} else {
					return eval.Value{}, fmt.Errorf("generator %q references unknown elem_gen %q", gs.Name, gs.ElemGen)
				}
			} else if elemT != nil {
				ev, err = gr.GenerateType(elemT, caseIndex+i, rng, depth+1)
			} else {
				ev = eval.Int64Val(rng.IntRange(-16, 16))
			}
			if err != nil {
				return eval.Value{}, err
			}
			elems[i] = ev
		}
		capBound := maxL
		if resolved != nil && resolved.Kind == ir.TypeSeq && resolved.Max > 0 {
			capBound = resolved.Max
		}
		return eval.SeqVal(capBound, elems...), nil

	case ir.GenChoice:
		if resolved == nil || resolved.Kind != ir.TypeChoice || len(resolved.Variants) == 0 {
			if len(gs.SubGens) > 0 {
				pick := gs.SubGens[rng.Uint64n(uint64(len(gs.SubGens)))]
				if sub, ok := gr.gens[pick]; ok {
					return gr.GenerateSpec(sub, expectedType, caseIndex, rng, depth+1)
				}
			}
			return eval.Value{}, fmt.Errorf("choice generator %q requires Choice output type or SubGens", gs.Name)
		}
		vIdx := int(rng.Uint64n(uint64(len(resolved.Variants))))
		if caseIndex < len(resolved.Variants) {
			vIdx = caseIndex
		}
		vd := resolved.Variants[vIdx]
		typeName := typeNameOrDefault(outT, resolved.Name)
		return gr.genChoiceVariant(typeName, vd, gs.SubGens, caseIndex, rng, depth+1)

	case ir.GenRecord:
		if resolved == nil || resolved.Kind != ir.TypeRecord {
			return eval.Value{}, fmt.Errorf("record generator %q requires Record output type", gs.Name)
		}
		typeName := typeNameOrDefault(outT, resolved.Name)
		return gr.genRecord(typeName, resolved, gs.SubGens, caseIndex, rng, depth+1)

	case ir.GenOneOf:
		if len(gs.SubGens) > 0 {
			idx := int(rng.Uint64n(uint64(len(gs.SubGens))))
			if caseIndex < len(gs.SubGens) {
				idx = caseIndex
			}
			pick := gs.SubGens[idx]
			sub, ok := gr.gens[pick]
			if !ok {
				return eval.Value{}, fmt.Errorf("one_of generator %q references unknown sub_gen %q", gs.Name, pick)
			}
			return gr.GenerateSpec(sub, outT, caseIndex, rng, depth+1)
		}
		if outT != nil {
			return gr.GenerateType(outT, caseIndex, rng, depth+1)
		}
		return eval.Value{}, fmt.Errorf("one_of generator %q has no SubGens or OutputType", gs.Name)

	case ir.GenCustom:
		if gr.prog == nil || gs.CustomFn == "" {
			return eval.Value{}, fmt.Errorf("custom generator %q missing CustomFn", gs.Name)
		}
		fn := gr.prog.LookupFunc(gs.CustomFn)
		if fn == nil {
			return eval.Value{}, fmt.Errorf("custom generator %q references unknown function %q", gs.Name, gs.CustomFn)
		}
		var args []eval.Value
		if len(fn.Params) == 1 {
			seedArg := eval.Int64Val(int64(rng.NextUint64()))
			if fn.Params[0].Type != nil && fn.Params[0].Type.Kind == ir.TypeUInt64 {
				seedArg = eval.UInt64Val(rng.NextUint64())
			}
			args = []eval.Value{seedArg}
		} else if len(fn.Params) != 0 {
			return eval.Value{}, fmt.Errorf("custom generator %q fn %q must take 0 or 1 seed param", gs.Name, gs.CustomFn)
		}
		res, err := eval.EvalFunc(gr.prog, gs.CustomFn, args, &eval.EvalOptions{ClockMS: int64(caseIndex)})
		if err != nil {
			return eval.Value{}, fmt.Errorf("custom generator %q eval error: %w", gs.Name, err)
		}
		return res.Value, nil

	default:
		return eval.Value{}, fmt.Errorf("unsupported generator kind %q", gs.Kind)
	}
}

// GenerateType synthesizes a valid bounded value matching t.
func (gr *GeneratorRegistry) GenerateType(t *ir.Type, caseIndex int, rng *RNG, depth int) (eval.Value, error) {
	if t == nil {
		return eval.UnitVal(), nil
	}
	if depth > 8 {
		return gr.defaultZeroValue(t)
	}
	rt := gr.resolveType(t)
	if rt == nil {
		return eval.UnitVal(), nil
	}

	switch rt.Kind {
	case ir.TypeUnit:
		return eval.UnitVal(), nil
	case ir.TypeBool:
		if caseIndex == 0 {
			return eval.BoolVal(false), nil
		}
		if caseIndex == 1 {
			return eval.BoolVal(true), nil
		}
		return eval.BoolVal(rng.Bool()), nil
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		minV, maxV := intWidthBounds(rt.Kind)
		// Keep auto-generated integers bounded around practical test boundaries,
		// with boundary cases first and wider draws afterwards.
		if maxV > 1000 {
			switch caseIndex {
			case 0:
				return eval.IntValWithKind(0, rt.Kind), nil
			case 1:
				return eval.IntValWithKind(1, rt.Kind), nil
			case 2:
				return eval.IntValWithKind(-1, rt.Kind), nil
			default:
				return eval.IntValWithKind(rng.IntRange(-128, 128), rt.Kind), nil
			}
		}
		return eval.IntValWithKind(rng.IntRange(minV, maxV), rt.Kind), nil
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		maxV := uintWidthMax(rt.Kind)
		switch caseIndex {
		case 0:
			return eval.UIntValWithKind(0, rt.Kind), nil
		case 1:
			return eval.UIntValWithKind(1, rt.Kind), nil
		default:
			lim := uint64(255)
			if maxV < lim {
				lim = maxV
			}
			return eval.UIntValWithKind(rng.UIntRange(0, lim), rt.Kind), nil
		}
	case ir.TypeFixed:
		scale := rt.Scale
		if scale == 0 {
			scale = 2
		}
		return eval.FixedVal(rng.IntRange(-10000, 10000), scale, rt.Precision, rt.Rounding), nil
	case ir.TypeFloat64:
		pol := ir.DefaultFloat64Policy()
		if rt.Float != nil {
			pol = *rt.Float
		}
		v := float64(rng.IntRange(-1000, 1000)) / 10.0
		return eval.Float64Val(v, pol), nil
	case ir.TypeTimestamp:
		return eval.TimestampVal(rng.IntRange(0, 1000000), rt.Unit), nil
	case ir.TypeDuration:
		return eval.DurationVal(rng.IntRange(0, 60000), rt.Unit), nil
	case ir.TypeUtf8:
		minL, maxL := clampStrLens(0, 24, rt)
		return gr.genUtf8(minL, maxL, caseIndex, rng), nil
	case ir.TypeBytes:
		minL, maxL := clampBytesLens(0, 16, rt)
		return gr.genBytes(minL, maxL, caseIndex, rng), nil
	case ir.TypeSeq:
		maxL := rt.Max
		if maxL == 0 || maxL > 12 {
			if rt.Max == 0 {
				maxL = 8
			} else if maxL > 12 && rt.Min <= 12 {
				maxL = 12
			}
		}
		minL := rt.Min
		n := int(rng.UIntRange(minL, maxL))
		if caseIndex == 0 {
			n = int(minL)
		}
		elems := make([]eval.Value, n)
		for i := 0; i < n; i++ {
			ev, err := gr.GenerateType(rt.Elem, caseIndex+i, rng, depth+1)
			if err != nil {
				return eval.Value{}, err
			}
			elems[i] = ev
		}
		return eval.SeqVal(rt.Max, elems...), nil
	case ir.TypeTuple:
		elems := make([]eval.Value, len(rt.Elems))
		for i, et := range rt.Elems {
			ev, err := gr.GenerateType(et, caseIndex+i, rng, depth+1)
			if err != nil {
				return eval.Value{}, err
			}
			elems[i] = ev
		}
		return eval.TupleVal(elems...), nil
	case ir.TypeOption:
		if caseIndex == 0 || rng.Uint64n(4) == 0 {
			return eval.OptionNone(), nil
		}
		inner, err := gr.GenerateType(rt.Elem, caseIndex, rng, depth+1)
		if err != nil {
			return eval.Value{}, err
		}
		return eval.OptionSome(inner), nil
	case ir.TypeResult:
		if caseIndex%2 == 0 {
			inner, err := gr.GenerateType(rt.Elem, caseIndex, rng, depth+1)
			if err != nil {
				return eval.Value{}, err
			}
			return eval.ResultOk(inner), nil
		}
		inner, err := gr.GenerateType(rt.Err, caseIndex, rng, depth+1)
		if err != nil {
			return eval.Value{}, err
		}
		return eval.ResultErr(inner), nil
	case ir.TypeRecord:
		typeName := typeNameOrDefault(t, rt.Name)
		return gr.genRecord(typeName, rt, nil, caseIndex, rng, depth+1)
	case ir.TypeChoice:
		if len(rt.Variants) == 0 {
			return eval.Value{}, fmt.Errorf("choice type %q has no variants", t.Name)
		}
		vIdx := int(rng.Uint64n(uint64(len(rt.Variants))))
		if caseIndex < len(rt.Variants) {
			vIdx = caseIndex
		}
		typeName := typeNameOrDefault(t, rt.Name)
		return gr.genChoiceVariant(typeName, rt.Variants[vIdx], nil, caseIndex, rng, depth+1)
	case ir.TypeMap:
		maxE := rt.Max
		if maxE == 0 || maxE > 4 {
			maxE = 4
		}
		n := int(rng.UIntRange(rt.Min, maxE))
		entries := make([]eval.MapEntry, 0, n)
		for i := 0; i < n; i++ {
			kv, err := gr.GenerateType(rt.Key, caseIndex+i, rng, depth+1)
			if err != nil {
				return eval.Value{}, err
			}
			vv, err := gr.GenerateType(rt.Elem, caseIndex+i, rng, depth+1)
			if err != nil {
				return eval.Value{}, err
			}
			entries = append(entries, eval.MapEntry{Key: kv, Value: vv})
		}
		return eval.MapVal(rt.Max, entries...), nil
	case ir.TypeSet:
		maxE := rt.Max
		if maxE == 0 || maxE > 6 {
			maxE = 6
		}
		n := int(rng.UIntRange(rt.Min, maxE))
		elems := make([]eval.Value, 0, n)
		for i := 0; i < n; i++ {
			ev, err := gr.GenerateType(rt.Elem, caseIndex+i, rng, depth+1)
			if err != nil {
				return eval.Value{}, err
			}
			elems = append(elems, ev)
		}
		return eval.SetVal(rt.Max, elems...), nil
	default:
		return eval.UnitVal(), nil
	}
}

func (gr *GeneratorRegistry) genRecord(typeName string, rt *ir.Type, subGens []string, caseIndex int, rng *RNG, depth int) (eval.Value, error) {
	fields := make([]eval.NamedValue, len(rt.Fields))
	for i, f := range rt.Fields {
		var fv eval.Value
		var err error
		if i < len(subGens) && subGens[i] != "" {
			if sub, ok := gr.gens[subGens[i]]; ok {
				fv, err = gr.GenerateSpec(sub, f.Type, caseIndex+i, rng, depth)
			} else {
				return eval.Value{}, fmt.Errorf("unknown sub_gen %q for field %q", subGens[i], f.Name)
			}
		} else {
			fv, err = gr.GenerateType(f.Type, caseIndex+i, rng, depth)
		}
		if err != nil {
			return eval.Value{}, err
		}
		fields[i] = eval.NamedValue{Name: f.Name, Value: fv}
	}
	return eval.RecordVal(typeName, fields...), nil
}

func (gr *GeneratorRegistry) genChoiceVariant(typeName string, vd ir.VariantDecl, subGens []string, caseIndex int, rng *RNG, depth int) (eval.Value, error) {
	fields := make([]eval.NamedValue, len(vd.Fields))
	for i, f := range vd.Fields {
		var fv eval.Value
		var err error
		if i < len(subGens) && subGens[i] != "" {
			if sub, ok := gr.gens[subGens[i]]; ok {
				fv, err = gr.GenerateSpec(sub, f.Type, caseIndex+i, rng, depth)
			} else {
				return eval.Value{}, fmt.Errorf("unknown sub_gen %q for variant %q field %q", subGens[i], vd.Name, f.Name)
			}
		} else {
			fv, err = gr.GenerateType(f.Type, caseIndex+i, rng, depth)
		}
		if err != nil {
			return eval.Value{}, err
		}
		fields[i] = eval.NamedValue{Name: f.Name, Value: fv}
	}
	tag := vd.Tag
	if tag == 0 {
		tag = 1
	}
	return eval.ChoiceVal(typeName, vd.Name, tag, fields...), nil
}

func (gr *GeneratorRegistry) defaultZeroValue(t *ir.Type) (eval.Value, error) {
	rt := gr.resolveType(t)
	if rt == nil {
		return eval.UnitVal(), nil
	}
	switch rt.Kind {
	case ir.TypeUnit:
		return eval.UnitVal(), nil
	case ir.TypeBool:
		return eval.BoolVal(false), nil
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		return eval.IntValWithKind(0, rt.Kind), nil
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return eval.UIntValWithKind(0, rt.Kind), nil
	case ir.TypeUtf8:
		return eval.StringVal(""), nil
	case ir.TypeBytes:
		return eval.BytesVal(nil), nil
	case ir.TypeSeq:
		return eval.SeqVal(rt.Max), nil
	case ir.TypeOption:
		return eval.OptionNone(), nil
	default:
		return eval.UnitVal(), nil
	}
}

func (gr *GeneratorRegistry) genIntFromBounds(resolved *ir.Type, minInt, maxInt int64, caseIndex int, rng *RNG) eval.Value {
	lo, hi := minInt, maxInt
	if hi < lo {
		hi = lo
	}
	kind := ir.TypeInt64
	if resolved != nil {
		switch resolved.Kind {
		case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
			kind = resolved.Kind
			wMin, wMax := intWidthBounds(kind)
			if lo < wMin {
				lo = wMin
			}
			if hi > wMax {
				hi = wMax
			}
		case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
			uLo := uint64(0)
			if lo > 0 {
				uLo = uint64(lo)
			}
			uMax := uintWidthMax(resolved.Kind)
			uHi := uMax
			if hi >= 0 && uint64(hi) < uHi {
				uHi = uint64(hi)
			}
			if uHi < uLo {
				uHi = uLo
			}
			var val uint64
			switch caseIndex {
			case 0:
				val = uLo
			case 1:
				val = uHi
			default:
				val = rng.UIntRange(uLo, uHi)
			}
			return eval.UIntValWithKind(val, resolved.Kind)
		}
	}
	var val int64
	switch caseIndex {
	case 0:
		val = lo
	case 1:
		val = hi
	case 2:
		if lo <= 0 && hi >= 0 {
			val = 0
		} else {
			val = rng.IntRange(lo, hi)
		}
	default:
		val = rng.IntRange(lo, hi)
	}
	return eval.IntValWithKind(val, kind)
}

func (gr *GeneratorRegistry) genUtf8(minLen, maxLen uint64, caseIndex int, rng *RNG) eval.Value {
	const alphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789-_"
	if caseIndex == 0 && minLen == 0 {
		return eval.StringVal("")
	}
	targetLen := int(rng.UIntRange(minLen, maxLen))
	if caseIndex == 1 && maxLen > minLen {
		targetLen = int(minLen)
	}
	buf := make([]byte, targetLen)
	for i := 0; i < targetLen; i++ {
		buf[i] = alphabet[int(rng.Uint64n(uint64(len(alphabet))))]
	}
	return eval.StringVal(string(buf))
}

func (gr *GeneratorRegistry) genBytes(minLen, maxLen uint64, caseIndex int, rng *RNG) eval.Value {
	if caseIndex == 0 && minLen == 0 {
		return eval.BytesVal(nil)
	}
	targetLen := int(rng.UIntRange(minLen, maxLen))
	buf := make([]byte, targetLen)
	for i := 0; i < targetLen; i++ {
		buf[i] = byte(rng.Uint64n(256))
	}
	return eval.BytesVal(buf)
}

func (gr *GeneratorRegistry) resolveType(t *ir.Type) *ir.Type {
	if gr == nil || gr.prog == nil || t == nil {
		return t
	}
	seen := make(map[string]bool)
	cur := t
	for cur != nil && cur.Kind == ir.TypeNamed {
		if seen[cur.Name] {
			return cur
		}
		seen[cur.Name] = true
		td := gr.prog.LookupType(cur.Name)
		if td == nil || td.Body == nil {
			return cur
		}
		cur = td.Body
	}
	return cur
}

func typeNameOrDefault(orig *ir.Type, resolvedName string) string {
	if orig != nil && orig.Name != "" {
		return orig.Name
	}
	return resolvedName
}

func clampStrLens(minL, maxL uint64, rt *ir.Type) (uint64, uint64) {
	if rt != nil && rt.Kind == ir.TypeUtf8 {
		if rt.Min > minL {
			minL = rt.Min
		}
		if rt.Max > 0 && (maxL == 0 || rt.Max < maxL) {
			maxL = rt.Max
		}
	}
	if maxL == 0 {
		maxL = 16
	}
	if maxL < minL {
		maxL = minL
	}
	return minL, maxL
}

func clampBytesLens(minL, maxL uint64, rt *ir.Type) (uint64, uint64) {
	if rt != nil && rt.Kind == ir.TypeBytes {
		if rt.Min > minL {
			minL = rt.Min
		}
		if rt.Max > 0 && (maxL == 0 || rt.Max < maxL) {
			maxL = rt.Max
		}
	}
	if maxL == 0 {
		maxL = 16
	}
	if maxL < minL {
		maxL = minL
	}
	return minL, maxL
}

func intWidthBounds(k ir.TypeKind) (int64, int64) {
	switch k {
	case ir.TypeInt8:
		return math.MinInt8, math.MaxInt8
	case ir.TypeInt16:
		return math.MinInt16, math.MaxInt16
	case ir.TypeInt32:
		return math.MinInt32, math.MaxInt32
	default:
		return math.MinInt64, math.MaxInt64
	}
}

func uintWidthMax(k ir.TypeKind) uint64 {
	switch k {
	case ir.TypeUInt8:
		return math.MaxUint8
	case ir.TypeUInt16:
		return math.MaxUint16
	case ir.TypeUInt32:
		return math.MaxUint32
	default:
		return math.MaxUint64
	}
}

// EnumerateEventOrders deterministically enumerates permutations of events[0..n-1]
// capped at maxOrders (default 24 if <= 0). Using Heap's algorithm plus sorted
// tie-breaking keeps concurrent interleaving exploration deterministic across runs.
func EnumerateEventOrders[T any](events []T, maxOrders int) [][]T {
	if maxOrders <= 0 {
		maxOrders = 24
	}
	n := len(events)
	if n == 0 {
		return [][]T{{}}
	}
	if n == 1 {
		return [][]T{{events[0]}}
	}

	idx := make([]int, n)
	for i := 0; i < n; i++ {
		idx[i] = i
	}
	var orders [][]int
	var gen func(k int)
	gen = func(k int) {
		if len(orders) >= maxOrders {
			return
		}
		if k == 1 {
			perm := make([]int, n)
			copy(perm, idx)
			orders = append(orders, perm)
			return
		}
		gen(k - 1)
		for i := 0; i < k-1 && len(orders) < maxOrders; i++ {
			if k%2 == 0 {
				idx[i], idx[k-1] = idx[k-1], idx[i]
			} else {
				idx[0], idx[k-1] = idx[k-1], idx[0]
			}
			gen(k - 1)
		}
	}
	gen(n)

	sort.Slice(orders, func(i, j int) bool {
		for k := 0; k < n; k++ {
			if orders[i][k] != orders[j][k] {
				return orders[i][k] < orders[j][k]
			}
		}
		return false
	})

	out := make([][]T, len(orders))
	for i, perm := range orders {
		row := make([]T, n)
		for j, p := range perm {
			row[j] = events[p]
		}
		out[i] = row
	}
	return out
}
