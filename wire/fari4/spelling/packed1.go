package spelling

import (
	"encoding/binary"
	"errors"
	"fmt"
	"maps"
	"math"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
)

// ChoiceValue is a runtime value for a closed choice, Option, or Result in Packed1.
type ChoiceValue struct {
	Tag    uint32
	Fields []any
}

// BytesToNibbles encodes raw bytes into the two-nibbles-per-byte carrier (high nibble first).
func BytesToNibbles(b []byte) []uint16 {
	out := make([]uint16, len(b)*2)
	for i, v := range b {
		out[2*i], out[2*i+1] = notation.ByteSymbols(v)
	}
	return out
}

// NibblesToBytes decodes the two-nibbles-per-byte carrier (high nibble first) into raw bytes.
// Rejects odd length and any symbol > 15.
func NibblesToBytes(tokens []uint16) ([]byte, error) {
	if len(tokens)%2 != 0 {
		return nil, fmt.Errorf("nibble carrier requires even symbol count, got %d", len(tokens))
	}
	out := make([]byte, len(tokens)/2)
	for i := 0; i < len(tokens); i += 2 {
		hi, lo := tokens[i], tokens[i+1]
		if hi > notation.MaxSymbol {
			return nil, fmt.Errorf("nibble carrier non-nibble symbol %d at index %d", hi, i)
		}
		if lo > notation.MaxSymbol {
			return nil, fmt.Errorf("nibble carrier non-nibble symbol %d at index %d", lo, i+1)
		}
		out[i/2] = byte(hi<<4 | lo)
	}
	return out, nil
}

func uvarintLen(v uint64) uint64 {
	var n uint64 = 1
	for v >= 0x80 {
		v >>= 7
		n++
	}
	return n
}

func safeAdd(a, b uint64) (uint64, bool) {
	if a > math.MaxUint64-b {
		return 0, false
	}
	return a + b, true
}

func safeMul(a, b uint64) (uint64, bool) {
	if a == 0 || b == 0 {
		return 0, true
	}
	if a > math.MaxUint64/b {
		return 0, false
	}
	return a * b, true
}

func constUint64(n spec.NatExpr) (uint64, bool) {
	c, ok := spec.NormalizeNat(n.Const, n.Terms).IsConst()
	if !ok || c.Sign() < 0 || !c.IsUint64() {
		return 0, false
	}
	return c.Uint64(), true
}

func constUint32(n spec.NatExpr) (uint32, bool) {
	v, ok := constUint64(n)
	if !ok || v > math.MaxUint32 {
		return 0, false
	}
	return uint32(v), true
}

// Packed1FieldPlan describes one canonical ordered field in a compiled Packed1Plan.
type Packed1FieldPlan struct {
	Name    string       `json:"name"`
	FieldID uint32       `json:"field_id,omitempty"`
	Plan    *Packed1Plan `json:"plan"`
}

// Packed1VariantPlan describes one closed choice variant in a compiled Packed1Plan.
type Packed1VariantPlan struct {
	Name   string             `json:"name"`
	Tag    uint32             `json:"tag"` // canonical wire tag (uvarint)
	Fields []Packed1FieldPlan `json:"fields,omitempty"`
}

// Packed1Plan is a compiled, canonical, immutable Packed1 schema and codec plan
// cached in Registry across DerivePacked1, EncodePacked1, DecodePacked1, and
// multi-target BackendPlan lowering.
type Packed1Plan struct {
	Kind         string               `json:"kind"` // unit, bool, glyph, token, quantity, bytes, vec, seq, tuple, struct_record, nominal_record, option, result, nominal_choice, opaque
	TypeName     string               `json:"type_name"`
	MinBytes     uint64               `json:"min_bytes"`
	MaxBytes     uint64               `json:"max_bytes"`
	Alphabet     int                  `json:"alphabet,omitempty"`
	BytesKind    spec.BytesKind       `json:"bytes_kind,omitempty"`
	MinBound     uint64               `json:"min_bound,omitempty"`
	MaxBound     uint64               `json:"max_bound,omitempty"`
	FixedSeq     bool                 `json:"fixed_seq,omitempty"`
	NominalID    spec.NominalID       `json:"nominal_id,omitempty"`
	OpaqueDigest string               `json:"opaque_digest,omitempty"`
	Elem         *Packed1Plan         `json:"elem,omitempty"`
	Ok           *Packed1Plan         `json:"ok,omitempty"`
	Err          *Packed1Plan         `json:"err,omitempty"`
	Elems        []*Packed1Plan       `json:"elems,omitempty"`
	Fields       []Packed1FieldPlan   `json:"fields,omitempty"`      // sorted by Name (struct_record) or FieldID (nominal_record)
	FieldOrder   []string             `json:"field_order,omitempty"` // canonical field order
	Variants     []Packed1VariantPlan `json:"variants,omitempty"`    // sorted by wire Tag
	TagMap       map[uint32]string    `json:"tag_map,omitempty"`     // wire Tag -> variant Name
	Digests      map[string]string    `json:"digests,omitempty"`     // carrier -> SHA-256 (bytes, nibbles, tokens)

	schema       spec.CanonNode
	fieldSet     map[string]struct{}
	variantByTag map[uint32]Packed1VariantPlan
}

// Descriptor returns a frozen spec.CodecDescriptor for carrier ("bytes", "nibbles", "tokens").
func (p *Packed1Plan) Descriptor(carrier string, span spec.Span) (spec.CodecDescriptor, *spec.Diag) {
	if p == nil {
		return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "cannot derive descriptor from nil Packed1Plan")
	}
	if carrier == "" {
		carrier = "bytes"
	}
	var carrierMult uint64
	switch carrier {
	case "bytes", "tokens":
		carrierMult = 1
	case "nibbles":
		carrierMult = 2
	default:
		return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "unsupported Packed1 carrier %q", carrier)
	}
	minUnits, ok1 := safeMul(p.MinBytes, carrierMult)
	maxUnits, ok2 := safeMul(p.MaxBytes, carrierMult)
	if !ok1 || !ok2 {
		return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 size overflows uint64 under carrier %q", carrier)
	}
	digest, ok := p.Digests[carrier]
	if !ok {
		root := spec.CList(spec.CText("Packed1"), spec.CText("1"), spec.CText(carrier), p.schema)
		var err error
		digest, err = spec.DomainHash(spec.DomainCodec, root)
		if err != nil {
			return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "compute Packed1 digest: %v", err)
		}
	}
	var fieldOrder []string
	if len(p.FieldOrder) > 0 {
		fieldOrder = append([]string(nil), p.FieldOrder...)
	}
	var tags map[uint32]string
	if len(p.TagMap) > 0 {
		tags = maps.Clone(p.TagMap)
	}
	return spec.CodecDescriptor{
		Family:     "Packed1",
		Version:    "1",
		TypeName:   p.TypeName,
		Carrier:    carrier,
		Canonical:  true,
		MinUnits:   minUnits,
		MaxUnits:   maxUnits,
		Digest:     digest,
		FieldOrder: fieldOrder,
		Tags:       tags,
	}, nil
}

// CompilePacked1 compiles and caches the canonical Packed1Plan for t.
func (r *Registry) CompilePacked1(t spec.Type, span spec.Span) (*Packed1Plan, *spec.Diag) {
	t = spec.Deref(t)
	if t == nil {
		return nil, spec.NewDiag(spec.ErrCodec, span, "cannot derive Packed1 for nil type")
	}
	key := packedTypeCacheKey(t)

	if r != nil {
		r.mu.RLock()
		countsMatch := r.cachedRecCount == len(r.Records) && r.cachedChCount == len(r.Choices) && r.cachedOpCount == len(r.OpaqueCodecs)
		if countsMatch && r.packedPlans != nil {
			if plan, ok := r.packedPlans[key]; ok {
				r.mu.RUnlock()
				return plan, nil
			}
		}
		r.mu.RUnlock()

		r.mu.Lock()
		defer r.mu.Unlock()
		if r.packedPlans == nil {
			r.packedPlans = make(map[string]*Packed1Plan)
		}
		if r.cachedRecCount != len(r.Records) || r.cachedChCount != len(r.Choices) || r.cachedOpCount != len(r.OpaqueCodecs) {
			r.invalidatePackedCacheLocked()
			r.cachedRecCount = len(r.Records)
			r.cachedChCount = len(r.Choices)
			r.cachedOpCount = len(r.OpaqueCodecs)
		} else if plan, ok := r.packedPlans[key]; ok {
			return plan, nil
		}

		visiting := make(map[spec.NominalID]bool)
		plan, diag := r.compilePacked1Plan(t, span, visiting)
		if diag != nil {
			return nil, diag
		}
		r.packedPlans[key] = plan
		return plan, nil
	}

	visiting := make(map[spec.NominalID]bool)
	return r.compilePacked1Plan(t, span, visiting)
}

func packedTypeCacheKey(t spec.Type) string {
	var b strings.Builder
	b.Grow(64)
	appendPackedKey(&b, t)
	return b.String()
}

func appendPackedKey(b *strings.Builder, t spec.Type) {
	t = spec.Deref(t)
	if t == nil {
		b.WriteString("nil")
		return
	}
	t, _ = spec.UnwrapLabel(t)
	t = spec.Deref(t)
	if t == nil {
		b.WriteString("nil")
		return
	}
	switch x := t.(type) {
	case *spec.TPrim:
		b.WriteString("P:")
		b.WriteString(strconv.Itoa(int(x.Kind)))
		if x.Kind == spec.PrimGlyph {
			b.WriteByte(':')
			b.WriteString(strconv.Itoa(x.Alphabet))
		}
	case *spec.TQuantity:
		b.WriteString("Q:")
		b.WriteString(spec.NormalizeDim(x.Dim.Entries).String())
		b.WriteByte('|')
		b.WriteString(x.Dim.Var)
		b.WriteByte('[')
		b.WriteString(x.Low.String())
		b.WriteByte(',')
		b.WriteString(x.High.String())
		b.WriteByte(']')
	case *spec.TBytes:
		b.WriteString("B:")
		b.WriteString(strconv.Itoa(int(x.Kind)))
		b.WriteByte('[')
		b.WriteString(x.Low.String())
		b.WriteByte(',')
		b.WriteString(x.High.String())
		b.WriteByte(']')
	case *spec.TSeq:
		b.WriteString("S[")
		b.WriteString(x.Low.String())
		b.WriteByte(',')
		b.WriteString(x.High.String())
		b.WriteString("](")
		appendPackedKey(b, x.Elem)
		b.WriteByte(')')
	case *spec.TTuple:
		b.WriteString("T(")
		for i, el := range x.Elems {
			if i > 0 {
				b.WriteByte(',')
			}
			appendPackedKey(b, el)
		}
		b.WriteByte(')')
	case *spec.TRecord:
		b.WriteString("R{")
		for i, f := range x.Fields {
			if i > 0 {
				b.WriteByte(',')
			}
			b.WriteString(f.Name)
			b.WriteByte(':')
			appendPackedKey(b, f.Type)
		}
		b.WriteString("}t:")
		b.WriteString(x.Tail)
		b.WriteByte(':')
		b.WriteString(strconv.Itoa(x.TailID))
	case *spec.TOption:
		b.WriteString("O(")
		appendPackedKey(b, x.Elem)
		b.WriteByte(')')
	case *spec.TResult:
		b.WriteString("E(")
		appendPackedKey(b, x.Ok)
		b.WriteByte(',')
		appendPackedKey(b, x.Err)
		b.WriteByte(')')
	case *spec.TNominal:
		b.WriteString("N(")
		b.WriteString(x.ID.Module)
		b.WriteByte('|')
		b.WriteString(x.ID.Name)
		b.WriteByte('|')
		b.WriteString(strconv.FormatUint(x.ID.Lineage, 10))
		b.WriteByte('|')
		if x.Opaque {
			b.WriteByte('1')
		} else {
			b.WriteByte('0')
		}
		for _, a := range x.Args {
			b.WriteByte(',')
			b.WriteString(a.String())
		}
		b.WriteByte(')')
	default:
		b.WriteString("X:")
		b.WriteString(t.String())
	}
}

func (r *Registry) finalizePlanDigests(plan *Packed1Plan, span spec.Span) (*Packed1Plan, *spec.Diag) {
	digests := make(map[string]string, 3)
	for _, carrier := range []string{"bytes", "nibbles", "tokens"} {
		root := spec.CList(spec.CText("Packed1"), spec.CText("1"), spec.CText(carrier), plan.schema)
		d, err := spec.DomainHash(spec.DomainCodec, root)
		if err != nil {
			return nil, spec.NewDiag(spec.ErrCodec, span, "compute Packed1 digest: %v", err)
		}
		digests[carrier] = d
	}
	plan.Digests = digests
	return plan, nil
}

// DerivePacked1 computes the canonical Packed1 descriptor and size bounds for a closed type.
func (r *Registry) DerivePacked1(t spec.Type, carrier string, span spec.Span) (spec.CodecDescriptor, *spec.Diag) {
	if carrier == "" {
		carrier = "bytes"
	}
	switch carrier {
	case "bytes", "tokens", "nibbles":
	default:
		return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "unsupported Packed1 carrier %q", carrier)
	}
	plan, diag := r.CompilePacked1(t, span)
	if diag != nil {
		return spec.CodecDescriptor{}, diag
	}
	return plan.Descriptor(carrier, span)
}

func stripLabelsForPackedName(t spec.Type, depth int) spec.Type {
	if t == nil || depth > 64 {
		return t
	}
	t = spec.Deref(t)
	if t == nil {
		return nil
	}
	t, _ = spec.UnwrapLabel(t)
	t = spec.Deref(t)
	if t == nil {
		return nil
	}
	switch x := t.(type) {
	case *spec.TOption:
		return &spec.TOption{Elem: stripLabelsForPackedName(x.Elem, depth+1)}
	case *spec.TResult:
		return &spec.TResult{Ok: stripLabelsForPackedName(x.Ok, depth+1), Err: stripLabelsForPackedName(x.Err, depth+1)}
	case *spec.TSeq:
		return &spec.TSeq{Elem: stripLabelsForPackedName(x.Elem, depth+1), Low: x.Low, High: x.High}
	case *spec.TTuple:
		elems := make([]spec.Type, len(x.Elems))
		for i, el := range x.Elems {
			elems[i] = stripLabelsForPackedName(el, depth+1)
		}
		return &spec.TTuple{Elems: elems}
	case *spec.TRecord:
		fields := make([]spec.RowField, len(x.Fields))
		for i, f := range x.Fields {
			fields[i] = spec.RowField{Name: f.Name, Type: stripLabelsForPackedName(f.Type, depth+1)}
		}
		return &spec.TRecord{Fields: fields, Tail: x.Tail, TailID: x.TailID}
	case *spec.TNominal:
		if len(x.Args) == 0 {
			return x
		}
		args := make([]spec.StaticVal, len(x.Args))
		changed := false
		for i, a := range x.Args {
			args[i] = a
			if (a.Kind.Tag == spec.KindType || a.Kind.Tag == spec.KindData) && a.Type != nil {
				nt := stripLabelsForPackedName(a.Type, depth+1)
				if nt != a.Type {
					args[i].Type = nt
					changed = true
				}
			}
		}
		if !changed {
			return x
		}
		cp := *x
		cp.Args = args
		return &cp
	default:
		return t
	}
}

func (r *Registry) compilePacked1Plan(
	t spec.Type,
	span spec.Span,
	visiting map[spec.NominalID]bool,
) (*Packed1Plan, *spec.Diag) {
	t = spec.Deref(t)
	if t != nil {
		t, _ = spec.UnwrapLabel(t)
		t = spec.Deref(t)
	}
	if t == nil {
		return nil, spec.NewDiag(spec.ErrCodec, span, "cannot derive Packed1 for nil type")
	}
	origTypeName := stripLabelsForPackedName(t, 0).String()

	var plan *Packed1Plan
	switch x := t.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			plan = &Packed1Plan{
				Kind: "unit", TypeName: origTypeName,
				schema: spec.CList(spec.CText("unit")),
			}
		case spec.PrimBool:
			plan = &Packed1Plan{
				Kind: "bool", TypeName: origTypeName, MinBytes: 1, MaxBytes: 1,
				schema: spec.CList(spec.CText("bool")),
			}
		case spec.PrimGlyph:
			if x.Alphabet != 16 && x.Alphabet != 64 {
				return nil, spec.NewDiag(spec.ErrCodec, span, "unsupported Glyph alphabet %d", x.Alphabet)
			}
			plan = &Packed1Plan{
				Kind: "glyph", TypeName: origTypeName, MinBytes: 1, MaxBytes: 1, Alphabet: x.Alphabet,
				schema: spec.CList(spec.CText("glyph"), spec.CUint(uint64(x.Alphabet))),
			}
		case spec.PrimToken:
			plan = &Packed1Plan{
				Kind: "token", TypeName: origTypeName, MinBytes: 2, MaxBytes: 2,
				schema: spec.CList(spec.CText("token")),
			}
		default:
			return nil, spec.NewDiag(spec.ErrCodec, span, "cannot derive Packed1 for primitive %s", x)
		}

	case *spec.TQuantity:
		lo, lok := constUint64(x.Low)
		hi, hok := constUint64(x.High)
		if !lok || !hok {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 Quantity %s requires concrete uint64 bounds", x)
		}
		if lo > hi {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 Quantity %s has inverted bounds %d > %d", x, lo, hi)
		}
		plan = &Packed1Plan{
			Kind: "quantity", TypeName: origTypeName, MinBytes: 8, MaxBytes: 8,
			MinBound: lo, MaxBound: hi,
			schema: spec.CList(spec.CText("quantity"), canonDim(x.Dim, newAlphaEnv()), spec.CUint(lo), spec.CUint(hi)),
		}

	case *spec.TBytes:
		lo, lok := constUint32(x.Low)
		hi, hok := constUint32(x.High)
		if !lok || !hok {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s requires concrete u32 length bounds", x)
		}
		if lo > hi {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s has inverted bounds %d > %d", x, lo, hi)
		}
		minB, ok1 := safeAdd(uvarintLen(uint64(lo)), uint64(lo))
		maxB, ok2 := safeAdd(uvarintLen(uint64(hi)), uint64(hi))
		if !ok1 || !ok2 {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s size sum overflows uint64", x)
		}
		plan = &Packed1Plan{
			Kind: "bytes", TypeName: origTypeName, MinBytes: minB, MaxBytes: maxB,
			BytesKind: x.Kind, MinBound: uint64(lo), MaxBound: uint64(hi),
			schema: spec.CList(spec.CText("bytes"), spec.CUint(uint64(x.Kind)), spec.CUint(uint64(lo)), spec.CUint(uint64(hi))),
		}

	case *spec.TSeq:
		lo, lok := constUint32(x.Low)
		hi, hok := constUint32(x.High)
		if !lok || !hok {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s requires concrete u32 length bounds", x)
		}
		if lo > hi {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s has inverted bounds %d > %d", x, lo, hi)
		}
		elemPlan, d := r.compilePacked1Plan(x.Elem, span, visiting)
		if d != nil {
			return nil, d
		}
		minElem, ok1 := safeMul(uint64(lo), elemPlan.MinBytes)
		maxElem, ok2 := safeMul(uint64(hi), elemPlan.MaxBytes)
		if !ok1 || !ok2 {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s size sum overflows uint64", x)
		}
		if lo == hi {
			plan = &Packed1Plan{
				Kind: "vec", TypeName: origTypeName, MinBytes: minElem, MaxBytes: maxElem,
				MinBound: uint64(lo), MaxBound: uint64(hi), FixedSeq: true, Elem: elemPlan,
				schema: spec.CList(spec.CText("vec"), spec.CUint(uint64(lo)), elemPlan.schema),
			}
		} else {
			minB, ok3 := safeAdd(uvarintLen(uint64(lo)), minElem)
			maxB, ok4 := safeAdd(uvarintLen(uint64(hi)), maxElem)
			if !ok3 || !ok4 {
				return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s size sum overflows uint64", x)
			}
			plan = &Packed1Plan{
				Kind: "seq", TypeName: origTypeName, MinBytes: minB, MaxBytes: maxB,
				MinBound: uint64(lo), MaxBound: uint64(hi), Elem: elemPlan,
				schema: spec.CList(spec.CText("seq"), spec.CUint(uint64(lo)), spec.CUint(uint64(hi)), elemPlan.schema),
			}
		}

	case *spec.TTuple:
		var minSum, maxSum uint64
		elems := make([]spec.CanonNode, len(x.Elems))
		elemPlans := make([]*Packed1Plan, len(x.Elems))
		for i, e := range x.Elems {
			ep, d := r.compilePacked1Plan(e, span, visiting)
			if d != nil {
				return nil, d
			}
			var ok1, ok2 bool
			minSum, ok1 = safeAdd(minSum, ep.MinBytes)
			maxSum, ok2 = safeAdd(maxSum, ep.MaxBytes)
			if !ok1 || !ok2 {
				return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 tuple size sum overflows uint64")
			}
			elemPlans[i] = ep
			elems[i] = ep.schema
		}
		plan = &Packed1Plan{
			Kind: "tuple", TypeName: origTypeName, MinBytes: minSum, MaxBytes: maxSum,
			Elems: elemPlans, schema: spec.CList(spec.CText("tuple"), spec.CList(elems...)),
		}

	case *spec.TRecord:
		// Open rows are rejected with F4-CODEC (T06-11).
		if x.Tail != "" || x.TailID > 0 {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 requires closed representation; open row %s rejected", x)
		}
		fs := make([]spec.RowField, len(x.Fields))
		copy(fs, x.Fields)
		sort.Slice(fs, func(i, j int) bool { return fs[i].Name < fs[j].Name })
		var minSum, maxSum uint64
		fNodes := make([]spec.CanonNode, len(fs))
		fieldPlans := make([]Packed1FieldPlan, len(fs))
		fieldSet := make(map[string]struct{}, len(fs))
		order := make([]string, len(fs))
		for i, f := range fs {
			if i > 0 && f.Name == fs[i-1].Name {
				return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 duplicate record field %q", f.Name)
			}
			fp, d := r.compilePacked1Plan(f.Type, span, visiting)
			if d != nil {
				return nil, d
			}
			var ok1, ok2 bool
			minSum, ok1 = safeAdd(minSum, fp.MinBytes)
			maxSum, ok2 = safeAdd(maxSum, fp.MaxBytes)
			if !ok1 || !ok2 {
				return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 record size sum overflows uint64")
			}
			fNodes[i] = spec.CList(spec.CText(f.Name), fp.schema)
			fieldPlans[i] = Packed1FieldPlan{Name: f.Name, Plan: fp}
			fieldSet[f.Name] = struct{}{}
			order[i] = f.Name
		}
		plan = &Packed1Plan{
			Kind: "struct_record", TypeName: origTypeName, MinBytes: minSum, MaxBytes: maxSum,
			Fields: fieldPlans, FieldOrder: order, fieldSet: fieldSet,
			schema: spec.CList(spec.CText("struct_record"), spec.CList(fNodes...)),
		}

	case *spec.TOption:
		ep, d := r.compilePacked1Plan(x.Elem, span, visiting)
		if d != nil {
			return nil, d
		}
		// Tag 0 = None (1 byte), Tag 1 = Some(elem) (1 + elem bytes).
		someMax, ok := safeAdd(1, ep.MaxBytes)
		if !ok {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 Option size sum overflows uint64")
		}
		plan = &Packed1Plan{
			Kind: "option", TypeName: origTypeName, MinBytes: 1, MaxBytes: someMax, Elem: ep,
			TagMap: map[uint32]string{0: "None", 1: "Some"},
			schema: spec.CList(spec.CText("option"), ep.schema),
		}

	case *spec.TResult:
		okP, d := r.compilePacked1Plan(x.Ok, span, visiting)
		if d != nil {
			return nil, d
		}
		errP, d := r.compilePacked1Plan(x.Err, span, visiting)
		if d != nil {
			return nil, d
		}
		minA, ok1 := safeAdd(1, okP.MinBytes)
		minB, ok2 := safeAdd(1, errP.MinBytes)
		maxA, ok3 := safeAdd(1, okP.MaxBytes)
		maxB, ok4 := safeAdd(1, errP.MaxBytes)
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 Result size sum overflows uint64")
		}
		plan = &Packed1Plan{
			Kind: "result", TypeName: origTypeName, MinBytes: min(minA, minB), MaxBytes: max(maxA, maxB),
			Ok: okP, Err: errP, TagMap: map[uint32]string{0: "Ok", 1: "Err"},
			schema: spec.CList(spec.CText("result"), okP.schema, errP.schema),
		}

	case *spec.TNominal:
		if spec.IsCustodyHandleType(x) {
			return nil, spec.NewDiag(spec.ErrCodec, span, "custody type %s cannot be serialized with Packed1", x.ID)
		}
		if x.Opaque {
			if r != nil {
				if approved, ok := r.OpaqueCodecs[x.ID]; ok {
					minB, maxB, d := opaqueByteBounds(x.ID, approved, span)
					if d != nil {
						return nil, d
					}
					plan = &Packed1Plan{
						Kind: "opaque", TypeName: origTypeName, MinBytes: minB, MaxBytes: maxB,
						NominalID: x.ID, MinBound: minB, MaxBound: maxB, OpaqueDigest: approved.Digest,
						schema: spec.CList(
							spec.CText("opaque"),
							spec.CText(x.ID.Module),
							spec.CText(x.ID.Name),
							spec.CUint(x.ID.Lineage),
							spec.CUint(minB),
							spec.CUint(maxB),
							spec.CText(approved.Digest),
						),
					}
					return r.finalizePlanDigests(plan, span)
				}
			}
			return nil, spec.NewDiag(spec.ErrCodec, span, "opaque type %s has no approved defining-module Packed1 codec", x.ID)
		}
		if r != nil {
			if visiting[x.ID] {
				return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 forbids recursive nominal type %s", x.ID)
			}
			if rec, ok := r.Records[x.ID]; ok {
				visiting[x.ID] = true
				defer delete(visiting, x.ID)
				var d *spec.Diag
				plan, d = r.compileNominalRecordPlan(rec, origTypeName, span, visiting)
				if d != nil {
					return nil, d
				}
				return r.finalizePlanDigests(plan, span)
			}
			if ch, ok := r.Choices[x.ID]; ok {
				visiting[x.ID] = true
				defer delete(visiting, x.ID)
				var d *spec.Diag
				plan, d = r.compileNominalChoicePlan(ch, origTypeName, span, visiting)
				if d != nil {
					return nil, d
				}
				return r.finalizePlanDigests(plan, span)
			}
		}
		return nil, spec.NewDiag(spec.ErrCodec, span, "unknown nominal type %s for Packed1 derivation", x.ID)

	default:
		return nil, spec.NewDiag(spec.ErrCodec, span, "cannot derive Packed1 for %s (functions, capabilities, and non-closed types are rejected)", t)
	}

	return r.finalizePlanDigests(plan, span)
}

func opaqueByteBounds(id spec.NominalID, approved spec.CodecDescriptor, span spec.Span) (uint64, uint64, *spec.Diag) {
	if approved.Family != "" && approved.Family != "Packed1" {
		return 0, 0, spec.NewDiag(spec.ErrCodec, span, "opaque type %s approved codec family %q is not Packed1", id, approved.Family)
	}
	if approved.Digest == "" {
		return 0, 0, spec.NewDiag(spec.ErrCodec, span, "opaque type %s approved codec requires a stable digest identity", id)
	}
	if approved.MinUnits > approved.MaxUnits {
		return 0, 0, spec.NewDiag(spec.ErrCodec, span, "opaque type %s approved codec has inverted bounds %d > %d", id, approved.MinUnits, approved.MaxUnits)
	}
	switch approved.Carrier {
	case "", "bytes", "tokens":
		return approved.MinUnits, approved.MaxUnits, nil
	case "nibbles":
		if approved.MinUnits%2 != 0 || approved.MaxUnits%2 != 0 {
			return 0, 0, spec.NewDiag(spec.ErrCodec, span, "opaque type %s nibble carrier bounds [%d,%d] must be even", id, approved.MinUnits, approved.MaxUnits)
		}
		return approved.MinUnits / 2, approved.MaxUnits / 2, nil
	default:
		return 0, 0, spec.NewDiag(spec.ErrCodec, span, "opaque type %s approved codec has unsupported carrier %q", id, approved.Carrier)
	}
}

func (r *Registry) compileNominalRecordPlan(
	rec spec.RecordDefIR,
	origTypeName string,
	span spec.Span,
	visiting map[spec.NominalID]bool,
) (*Packed1Plan, *spec.Diag) {
	fields := make([]spec.FieldIR, len(rec.Fields))
	copy(fields, rec.Fields)
	sort.Slice(fields, func(i, j int) bool { return fields[i].FieldID < fields[j].FieldID })
	var minSum, maxSum uint64
	fNodes := make([]spec.CanonNode, len(fields))
	fieldPlans := make([]Packed1FieldPlan, len(fields))
	fieldSet := make(map[string]struct{}, len(fields))
	order := make([]string, len(fields))
	for i, f := range fields {
		if i > 0 && f.FieldID == fields[i-1].FieldID {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 record %s has duplicate field ID %d", rec.ID, f.FieldID)
		}
		fp, d := r.compilePacked1Plan(f.Type, span, visiting)
		if d != nil {
			return nil, d
		}
		var ok1, ok2 bool
		minSum, ok1 = safeAdd(minSum, fp.MinBytes)
		maxSum, ok2 = safeAdd(maxSum, fp.MaxBytes)
		if !ok1 || !ok2 {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 record %s size sum overflows uint64", rec.ID)
		}
		fNodes[i] = spec.CList(spec.CUint(uint64(f.FieldID)), spec.CText(f.Name), fp.schema)
		fieldPlans[i] = Packed1FieldPlan{Name: f.Name, FieldID: f.FieldID, Plan: fp}
		fieldSet[f.Name] = struct{}{}
		order[i] = f.Name
	}
	schema := spec.CList(spec.CText("nominal_record"), spec.CText(rec.ID.String()), spec.CUint(rec.ID.Lineage), spec.CList(fNodes...))
	return &Packed1Plan{
		Kind: "nominal_record", TypeName: origTypeName, MinBytes: minSum, MaxBytes: maxSum,
		NominalID: rec.ID, Fields: fieldPlans, FieldOrder: order, fieldSet: fieldSet, schema: schema,
	}, nil
}

func (r *Registry) compileNominalChoicePlan(
	ch spec.ChoiceDefIR,
	origTypeName string,
	span spec.Span,
	visiting map[spec.NominalID]bool,
) (*Packed1Plan, *spec.Diag) {
	if len(ch.Variants) == 0 {
		return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 choice %s has no variants", ch.ID)
	}
	variants := make([]spec.VariantIR, len(ch.Variants))
	copy(variants, ch.Variants)
	sort.Slice(variants, func(i, j int) bool { return variants[i].Tag < variants[j].Tag })

	var minAll uint64 = math.MaxUint64
	var maxAll uint64
	vNodes := make([]spec.CanonNode, len(variants))
	vPlans := make([]Packed1VariantPlan, len(variants))
	vByTag := make(map[uint32]Packed1VariantPlan, len(variants))
	tagMap := make(map[uint32]string, len(variants))
	for i, v := range variants {
		if i > 0 && v.Tag == variants[i-1].Tag {
			return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 choice %s has duplicate tag %d", ch.ID, v.Tag)
		}
		tagMap[v.Tag] = v.Name
		vMin := uvarintLen(uint64(v.Tag))
		vMax := vMin
		fNodes := make([]spec.CanonNode, len(v.Fields))
		vfPlans := make([]Packed1FieldPlan, len(v.Fields))
		for j, f := range v.Fields {
			fp, d := r.compilePacked1Plan(f.Type, span, visiting)
			if d != nil {
				return nil, d
			}
			var ok1, ok2 bool
			vMin, ok1 = safeAdd(vMin, fp.MinBytes)
			vMax, ok2 = safeAdd(vMax, fp.MaxBytes)
			if !ok1 || !ok2 {
				return nil, spec.NewDiag(spec.ErrCodec, span, "Packed1 choice %s variant %s size sum overflows uint64", ch.ID, v.Name)
			}
			fNodes[j] = spec.CList(spec.CText(f.Name), fp.schema)
			vfPlans[j] = Packed1FieldPlan{Name: f.Name, FieldID: f.FieldID, Plan: fp}
		}
		if vMin < minAll {
			minAll = vMin
		}
		if vMax > maxAll {
			maxAll = vMax
		}
		vNodes[i] = spec.CList(spec.CUint(uint64(v.Tag)), spec.CText(v.Name), spec.CList(fNodes...))
		vp := Packed1VariantPlan{Name: v.Name, Tag: v.Tag, Fields: vfPlans}
		vPlans[i] = vp
		vByTag[v.Tag] = vp
	}
	schema := spec.CList(spec.CText("nominal_choice"), spec.CText(ch.ID.String()), spec.CUint(ch.ID.Lineage), spec.CList(vNodes...))
	return &Packed1Plan{
		Kind: "nominal_choice", TypeName: origTypeName, MinBytes: minAll, MaxBytes: maxAll,
		NominalID: ch.ID, Variants: vPlans, TagMap: tagMap, variantByTag: vByTag, schema: schema,
	}, nil
}

func (r *Registry) lookupOpaqueHandler(id spec.NominalID) (OpaqueCodecHandler, bool) {
	if r == nil {
		return OpaqueCodecHandler{}, false
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	h, ok := r.OpaqueHandlers[id]
	return h, ok
}

// EncodePacked1 encodes val into canonical Packed1 bytes according to type t.
func (r *Registry) EncodePacked1(t spec.Type, val any) ([]byte, error) {
	plan, diag := r.CompilePacked1(t, spec.Span{})
	if diag != nil {
		return nil, diag
	}
	var dst []byte
	return r.encodeWithPlan(dst, plan, val)
}

func (r *Registry) encodeWithPlan(dst []byte, plan *Packed1Plan, val any) ([]byte, error) {
	switch plan.Kind {
	case "unit":
		return dst, nil
	case "bool":
		b, ok := val.(bool)
		if !ok {
			return nil, fmt.Errorf("expected bool, got %T", val)
		}
		if b {
			return append(dst, 1), nil
		}
		return append(dst, 0), nil
	case "glyph":
		g, ok := val.(uint8)
		if !ok {
			return nil, fmt.Errorf("expected uint8 glyph, got %T", val)
		}
		if int(g) >= plan.Alphabet {
			return nil, fmt.Errorf("glyph %d out of range 0..%d", g, plan.Alphabet-1)
		}
		return append(dst, g), nil
	case "token":
		tok, ok := val.(uint16)
		if !ok {
			return nil, fmt.Errorf("expected uint16 token, got %T", val)
		}
		return binary.BigEndian.AppendUint16(dst, tok), nil

	case "quantity":
		v, ok := val.(uint64)
		if !ok {
			return nil, fmt.Errorf("expected uint64 quantity, got %T", val)
		}
		if v < plan.MinBound || v > plan.MaxBound {
			return nil, fmt.Errorf("quantity %d outside interval [%d,%d]", v, plan.MinBound, plan.MaxBound)
		}
		return binary.BigEndian.AppendUint64(dst, v), nil

	case "bytes":
		var raw []byte
		switch v := val.(type) {
		case []byte:
			raw = v
		case string:
			raw = []byte(v)
		default:
			return nil, fmt.Errorf("expected []byte or string for %s, got %T", plan.TypeName, val)
		}
		if uint64(len(raw)) < plan.MinBound || uint64(len(raw)) > plan.MaxBound {
			return nil, fmt.Errorf("%s length %d outside [%d,%d]", plan.TypeName, len(raw), plan.MinBound, plan.MaxBound)
		}
		if plan.BytesKind == spec.BytesAscii {
			for i, b := range raw {
				if b < 32 || b > 126 {
					return nil, fmt.Errorf("non-printable ASCII byte 0x%02x at offset %d", b, i)
				}
			}
		} else if plan.BytesKind == spec.BytesUtf8 {
			if !utf8.Valid(raw) {
				return nil, errors.New("invalid UTF-8 bytes")
			}
		}
		dst = spec.AppendMinimalUvarint(dst, uint64(len(raw)))
		return append(dst, raw...), nil

	case "vec", "seq":
		items, ok := val.([]any)
		if !ok {
			return nil, fmt.Errorf("expected []any for %s, got %T", plan.TypeName, val)
		}
		if uint64(len(items)) < plan.MinBound || uint64(len(items)) > plan.MaxBound {
			return nil, fmt.Errorf("%s length %d outside [%d,%d]", plan.TypeName, len(items), plan.MinBound, plan.MaxBound)
		}
		if !plan.FixedSeq {
			dst = spec.AppendMinimalUvarint(dst, uint64(len(items)))
		}
		var err error
		for _, item := range items {
			dst, err = r.encodeWithPlan(dst, plan.Elem, item)
			if err != nil {
				return nil, err
			}
		}
		return dst, nil

	case "tuple":
		items, ok := val.([]any)
		if !ok || len(items) != len(plan.Elems) {
			return nil, fmt.Errorf("expected tuple of %d elements", len(plan.Elems))
		}
		var err error
		for i, ep := range plan.Elems {
			dst, err = r.encodeWithPlan(dst, ep, items[i])
			if err != nil {
				return nil, err
			}
		}
		return dst, nil

	case "struct_record", "nominal_record":
		m, ok := val.(map[string]any)
		if !ok {
			label := plan.TypeName
			if plan.Kind == "nominal_record" {
				label = plan.NominalID.String()
			}
			return nil, fmt.Errorf("expected map[string]any for record %s, got %T", label, val)
		}
		recName := plan.TypeName
		if plan.Kind == "nominal_record" {
			recName = plan.NominalID.String()
		}
		if err := checkNoExtraFieldsSet(m, plan.fieldSet, recName); err != nil {
			return nil, err
		}
		var err error
		for _, f := range plan.Fields {
			fv, exists := m[f.Name]
			if !exists {
				return nil, fmt.Errorf("missing required field %q in record %s", f.Name, recName)
			}
			dst, err = r.encodeWithPlan(dst, f.Plan, fv)
			if err != nil {
				return nil, err
			}
		}
		return dst, nil

	case "option":
		cv, ok := val.(ChoiceValue)
		if !ok {
			return nil, fmt.Errorf("expected ChoiceValue for Option, got %T", val)
		}
		switch cv.Tag {
		case 0:
			if len(cv.Fields) != 0 {
				return nil, errors.New("Option None takes 0 fields")
			}
			return append(dst, 0), nil
		case 1:
			if len(cv.Fields) != 1 {
				return nil, errors.New("Option Some takes 1 field")
			}
			dst = append(dst, 1)
			return r.encodeWithPlan(dst, plan.Elem, cv.Fields[0])
		default:
			return nil, fmt.Errorf("unknown Option tag %d", cv.Tag)
		}

	case "result":
		cv, ok := val.(ChoiceValue)
		if !ok {
			return nil, fmt.Errorf("expected ChoiceValue for Result, got %T", val)
		}
		switch cv.Tag {
		case 0:
			if len(cv.Fields) != 1 {
				return nil, errors.New("Result Ok takes 1 field")
			}
			dst = append(dst, 0)
			return r.encodeWithPlan(dst, plan.Ok, cv.Fields[0])
		case 1:
			if len(cv.Fields) != 1 {
				return nil, errors.New("Result Err takes 1 field")
			}
			dst = append(dst, 1)
			return r.encodeWithPlan(dst, plan.Err, cv.Fields[0])
		default:
			return nil, fmt.Errorf("unknown Result tag %d", cv.Tag)
		}

	case "nominal_choice":
		cv, ok := val.(ChoiceValue)
		if !ok {
			return nil, fmt.Errorf("expected ChoiceValue for choice %s, got %T", plan.NominalID, val)
		}
		v, found := plan.variantByTag[cv.Tag]
		if !found {
			return nil, fmt.Errorf("unknown tag %d for choice %s", cv.Tag, plan.NominalID)
		}
		if len(cv.Fields) != len(v.Fields) {
			return nil, fmt.Errorf("choice %s variant %s expects %d fields, got %d", plan.NominalID, v.Name, len(v.Fields), len(cv.Fields))
		}
		dst = spec.AppendMinimalUvarint(dst, uint64(v.Tag))
		var err error
		for i, f := range v.Fields {
			dst, err = r.encodeWithPlan(dst, f.Plan, cv.Fields[i])
			if err != nil {
				return nil, err
			}
		}
		return dst, nil

	case "opaque":
		if r == nil {
			return nil, fmt.Errorf("nil registry cannot encode nominal type %s", plan.NominalID)
		}
		h, ok := r.lookupOpaqueHandler(plan.NominalID)
		if !ok || h.Encode == nil {
			return nil, fmt.Errorf("opaque type %s has no runtime Packed1 encode handler registered", plan.NominalID)
		}
		encoded, err := h.Encode(val)
		if err != nil {
			return nil, fmt.Errorf("encode opaque %s: %w", plan.NominalID, err)
		}
		if uint64(len(encoded)) < plan.MinBound || uint64(len(encoded)) > plan.MaxBound {
			return nil, fmt.Errorf("opaque %s encoded length %d outside descriptor byte bounds [%d,%d]", plan.NominalID, len(encoded), plan.MinBound, plan.MaxBound)
		}
		return append(dst, encoded...), nil
	}
	return nil, fmt.Errorf("unsupported Packed1 encode type %s", plan.TypeName)
}

// DecodePacked1 decodes canonical Packed1 bytes according to type t, requiring full consumption.
func (r *Registry) DecodePacked1(t spec.Type, src []byte) (any, error) {
	plan, diag := r.CompilePacked1(t, spec.Span{})
	if diag != nil {
		return nil, diag
	}
	zeroBudget := r.maxZeroSizeElements()
	val, rest, err := r.decodeWithPlan(plan, src, &zeroBudget)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, fmt.Errorf("Packed1 trailing bytes: %d unconsumed", len(rest))
	}
	return val, nil
}

func (r *Registry) decodeWithPlan(plan *Packed1Plan, src []byte, zeroBudget *uint64) (any, []byte, error) {
	switch plan.Kind {
	case "unit":
		return struct{}{}, src, nil
	case "bool":
		if len(src) < 1 {
			return nil, nil, errors.New("Packed1 truncated Bool")
		}
		switch src[0] {
		case 0:
			return false, src[1:], nil
		case 1:
			return true, src[1:], nil
		default:
			return nil, nil, fmt.Errorf("Packed1 non-canonical Bool byte 0x%02x", src[0])
		}
	case "glyph":
		if len(src) < 1 {
			return nil, nil, errors.New("Packed1 truncated Glyph")
		}
		if int(src[0]) >= plan.Alphabet {
			return nil, nil, fmt.Errorf("Packed1 glyph %d out of range 0..%d", src[0], plan.Alphabet-1)
		}
		return src[0], src[1:], nil
	case "token":
		if len(src) < 2 {
			return nil, nil, errors.New("Packed1 truncated Token")
		}
		return binary.BigEndian.Uint16(src[:2]), src[2:], nil

	case "quantity":
		if len(src) < 8 {
			return nil, nil, errors.New("Packed1 truncated Quantity")
		}
		v := binary.BigEndian.Uint64(src[:8])
		if v < plan.MinBound || v > plan.MaxBound {
			return nil, nil, fmt.Errorf("Packed1 quantity %d outside [%d,%d]", v, plan.MinBound, plan.MaxBound)
		}
		return v, src[8:], nil

	case "bytes":
		n, used, err := spec.DecodeMinimalUvarint(src)
		if err != nil {
			return nil, nil, fmt.Errorf("Packed1 %s length: %w", plan.TypeName, err)
		}
		if n > math.MaxUint32 {
			return nil, nil, fmt.Errorf("Packed1 %s length %d overflows u32", plan.TypeName, n)
		}
		if n < plan.MinBound || n > plan.MaxBound {
			return nil, nil, fmt.Errorf("Packed1 %s length %d outside [%d,%d]", plan.TypeName, n, plan.MinBound, plan.MaxBound)
		}
		src = src[used:]
		if uint64(len(src)) < n {
			return nil, nil, fmt.Errorf("Packed1 truncated %s: need %d bytes, have %d", plan.TypeName, n, len(src))
		}
		raw := append([]byte(nil), src[:n]...)
		if plan.BytesKind == spec.BytesAscii {
			for i, b := range raw {
				if b < 32 || b > 126 {
					return nil, nil, fmt.Errorf("Packed1 non-printable ASCII byte 0x%02x at offset %d", b, i)
				}
			}
			return string(raw), src[n:], nil
		}
		if plan.BytesKind == spec.BytesUtf8 {
			if !utf8.Valid(raw) {
				return nil, nil, errors.New("Packed1 invalid UTF-8 bytes")
			}
			return string(raw), src[n:], nil
		}
		return raw, src[n:], nil

	case "vec", "seq":
		var count uint64
		if plan.FixedSeq {
			count = plan.MinBound
		} else {
			n, used, err := spec.DecodeMinimalUvarint(src)
			if err != nil {
				return nil, nil, fmt.Errorf("Packed1 %s length: %w", plan.TypeName, err)
			}
			if n > math.MaxUint32 || n < plan.MinBound || n > plan.MaxBound {
				return nil, nil, fmt.Errorf("Packed1 %s length %d outside [%d,%d]", plan.TypeName, n, plan.MinBound, plan.MaxBound)
			}
			count = n
			src = src[used:]
		}
		eMin := plan.Elem.MinBytes
		if eMin > 0 {
			if count > uint64(len(src))/eMin {
				return nil, nil, fmt.Errorf("Packed1 truncated %s: need %d elements (>= %d bytes each), have %d bytes", plan.TypeName, count, eMin, len(src))
			}
		} else if count > *zeroBudget {
			return nil, nil, fmt.Errorf("Packed1 %s zero-size element count %d exceeds remaining decode work cap %d", plan.TypeName, count, *zeroBudget)
		} else {
			*zeroBudget -= count
		}
		if count > uint64(math.MaxInt) {
			return nil, nil, fmt.Errorf("Packed1 %s length %d overflows int", plan.TypeName, count)
		}
		initCap := count
		if initCap > 256 {
			initCap = 256
		}
		items := make([]any, 0, initCap)
		for i := uint64(0); i < count; i++ {
			var elem any
			var err error
			elem, src, err = r.decodeWithPlan(plan.Elem, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
			items = append(items, elem)
		}
		return items, src, nil

	case "tuple":
		items := make([]any, len(plan.Elems))
		for i, ep := range plan.Elems {
			var err error
			items[i], src, err = r.decodeWithPlan(ep, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
		}
		return items, src, nil

	case "struct_record", "nominal_record":
		out := make(map[string]any, len(plan.Fields))
		for _, f := range plan.Fields {
			var err error
			out[f.Name], src, err = r.decodeWithPlan(f.Plan, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
		}
		return out, src, nil

	case "option":
		tag, used, err := spec.DecodeMinimalUvarint(src)
		if err != nil {
			return nil, nil, fmt.Errorf("Packed1 Option tag: %w", err)
		}
		src = src[used:]
		switch tag {
		case 0:
			return ChoiceValue{Tag: 0}, src, nil
		case 1:
			v, rest, err := r.decodeWithPlan(plan.Elem, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
			return ChoiceValue{Tag: 1, Fields: []any{v}}, rest, nil
		default:
			return nil, nil, fmt.Errorf("Packed1 unknown Option tag %d", tag)
		}

	case "result":
		tag, used, err := spec.DecodeMinimalUvarint(src)
		if err != nil {
			return nil, nil, fmt.Errorf("Packed1 Result tag: %w", err)
		}
		src = src[used:]
		switch tag {
		case 0:
			v, rest, err := r.decodeWithPlan(plan.Ok, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
			return ChoiceValue{Tag: 0, Fields: []any{v}}, rest, nil
		case 1:
			v, rest, err := r.decodeWithPlan(plan.Err, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
			return ChoiceValue{Tag: 1, Fields: []any{v}}, rest, nil
		default:
			return nil, nil, fmt.Errorf("Packed1 unknown Result tag %d", tag)
		}

	case "nominal_choice":
		tag, used, err := spec.DecodeMinimalUvarint(src)
		if err != nil {
			return nil, nil, fmt.Errorf("Packed1 choice %s tag: %w", plan.NominalID, err)
		}
		if tag > math.MaxUint32 {
			return nil, nil, fmt.Errorf("Packed1 choice %s tag %d overflows u32", plan.NominalID, tag)
		}
		src = src[used:]
		v, ok := plan.variantByTag[uint32(tag)]
		if !ok {
			return nil, nil, fmt.Errorf("Packed1 unknown tag %d for choice %s", tag, plan.NominalID)
		}
		fields := make([]any, len(v.Fields))
		for i, f := range v.Fields {
			fields[i], src, err = r.decodeWithPlan(f.Plan, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
		}
		return ChoiceValue{Tag: v.Tag, Fields: fields}, src, nil

	case "opaque":
		if r == nil {
			return nil, nil, fmt.Errorf("nil registry cannot decode nominal type %s", plan.NominalID)
		}
		h, ok := r.lookupOpaqueHandler(plan.NominalID)
		if !ok || h.Decode == nil {
			return nil, nil, fmt.Errorf("opaque type %s has no runtime Packed1 decode handler registered", plan.NominalID)
		}
		val, rest, err := h.Decode(src)
		if err != nil {
			return nil, nil, fmt.Errorf("decode opaque %s: %w", plan.NominalID, err)
		}
		if len(rest) > len(src) {
			return nil, nil, fmt.Errorf("opaque %s decode handler returned tail longer than input", plan.NominalID)
		}
		consumed := uint64(len(src) - len(rest))
		if consumed < plan.MinBound || consumed > plan.MaxBound {
			return nil, nil, fmt.Errorf("opaque %s decoded length %d outside descriptor byte bounds [%d,%d]", plan.NominalID, consumed, plan.MinBound, plan.MaxBound)
		}
		return val, rest, nil
	}
	return nil, nil, fmt.Errorf("unsupported Packed1 decode type %s", plan.TypeName)
}

func checkNoExtraFieldsSet(m map[string]any, allowed map[string]struct{}, recName string) error {
	var extras []string
	for k := range m {
		if _, ok := allowed[k]; !ok {
			extras = append(extras, k)
		}
	}
	if len(extras) > 0 {
		sort.Strings(extras)
		return fmt.Errorf("unexpected extra field %q in record %s", extras[0], recName)
	}
	return nil
}

// CheckWireFit verifies whether a type encoded with family fits in frame or stream limits.
// Rejects Ascii<1,65536> in one stream (131072 > 65536, F4-SIZE T06-12) and
// Ascii<1,2049> in one frame (4098 > 4096, F4-SIZE).
func (r *Registry) CheckWireFit(t spec.Type, family string, isStream bool, prof spec.Profile, span spec.Span) *spec.Diag {
	lim := prof.Wire
	if lim.FrameSymbols == 0 {
		lim.FrameSymbols = limits.V1.FrameSymbols
	}
	if lim.StreamSymbols == 0 {
		lim.StreamSymbols = limits.V1.StreamSymbols
	}
	capSymbols := uint64(lim.FrameSymbols)
	scopeName := "frame"
	if isStream {
		capSymbols = uint64(lim.StreamSymbols)
		scopeName = "stream"
	}

	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)

	var maxSymbols uint64
	switch family {
	case "", "legacy_ascii":
		tb, ok := t.(*spec.TBytes)
		if !ok {
			return spec.NewDiag(spec.ErrCodec, span, "legacy_ascii expects Bytes/Ascii/Utf8, got %s", t)
		}
		hi, hok := constUint64(tb.High)
		if !hok {
			return spec.NewDiag(spec.ErrSize, span, "%s has unconstrained upper bound", t)
		}
		var okMul bool
		maxSymbols, okMul = safeMul(hi, 2)
		if !okMul {
			return spec.NewDiag(spec.ErrSize, span, "%s encoded symbol count overflows uint64", t)
		}
	case "legacy_bool":
		maxSymbols = 1
	case "legacy_uint":
		maxSymbols = 16
	case "nectere_grammar":
		tb, ok := t.(*spec.TBytes)
		if !ok {
			return spec.NewDiag(spec.ErrCodec, span, "nectere_grammar expects Bytes/Ascii/Utf8, got %s", t)
		}
		hi, hok := constUint64(tb.High)
		if !hok {
			return spec.NewDiag(spec.ErrSize, span, "%s has unconstrained upper bound", t)
		}
		maxSymbols = hi/2 + hi%2
	case "Packed1", "packed1", "packed1_nibbles":
		desc, diag := r.DerivePacked1(t, "nibbles", span)
		if diag != nil {
			return diag
		}
		maxSymbols = desc.MaxUnits
	case "packed1_bytes", "packed1_tokens":
		desc, diag := r.DerivePacked1(t, "bytes", span)
		if diag != nil {
			return diag
		}
		maxSymbols = desc.MaxUnits
	default:
		return spec.NewDiag(spec.ErrCodec, span, "unknown codec family %q", family)
	}

	if maxSymbols > capSymbols {
		return spec.NewDiag(spec.ErrSize, span,
			"encoded %s (%s) may require %d symbols, exceeding %s limit %d",
			t, family, maxSymbols, scopeName, capSymbols).
			WithConstraint(fmt.Sprintf("%d <= %d", maxSymbols, capSymbols))
	}
	return nil
}
