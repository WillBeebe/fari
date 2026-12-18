package spelling

import (
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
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

// DerivePacked1 computes the canonical Packed1 descriptor and size bounds for a closed type.
func (r *Registry) DerivePacked1(t spec.Type, carrier string, span spec.Span) (spec.CodecDescriptor, *spec.Diag) {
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

	var fieldOrder []string
	var tags map[uint32]string
	visiting := make(map[spec.NominalID]bool)
	minB, maxB, schemaNode, diag := r.derivePacked1Bytes(t, span, &fieldOrder, &tags, true, visiting)
	if diag != nil {
		return spec.CodecDescriptor{}, diag
	}
	minUnits, ok1 := safeMul(minB, carrierMult)
	maxUnits, ok2 := safeMul(maxB, carrierMult)
	if !ok1 || !ok2 {
		return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 size overflows uint64 under carrier %q", carrier)
	}

	desc := spec.CodecDescriptor{
		Family:     "Packed1",
		Version:    "1",
		TypeName:   t.String(),
		Carrier:    carrier,
		Canonical:  true,
		MinUnits:   minUnits,
		MaxUnits:   maxUnits,
		FieldOrder: fieldOrder,
		Tags:       tags,
	}

	root := spec.CList(
		spec.CText(desc.Family),
		spec.CText(desc.Version),
		spec.CText(desc.Carrier),
		schemaNode,
	)
	digest, err := spec.DomainHash(spec.DomainCodec, root)
	if err != nil {
		return spec.CodecDescriptor{}, spec.NewDiag(spec.ErrCodec, span, "compute Packed1 digest: %v", err)
	}
	desc.Digest = digest
	return desc, nil
}

func (r *Registry) derivePacked1Bytes(
	t spec.Type,
	span spec.Span,
	topFields *[]string,
	topTags *map[uint32]string,
	isTop bool,
	visiting map[spec.NominalID]bool,
) (minBytes, maxBytes uint64, schema spec.CanonNode, diag *spec.Diag) {
	t = spec.Deref(t)
	if t == nil {
		return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "cannot derive Packed1 for nil type")
	}
	t, _ = spec.UnwrapLabel(t)

	switch x := t.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			return 0, 0, spec.CList(spec.CText("unit")), nil
		case spec.PrimBool:
			return 1, 1, spec.CList(spec.CText("bool")), nil
		case spec.PrimGlyph:
			if x.Alphabet != 16 && x.Alphabet != 64 {
				return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "unsupported Glyph alphabet %d", x.Alphabet)
			}
			return 1, 1, spec.CList(spec.CText("glyph"), spec.CUint(uint64(x.Alphabet))), nil
		case spec.PrimToken:
			return 2, 2, spec.CList(spec.CText("token")), nil
		default:
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "cannot derive Packed1 for primitive %s", x)
		}

	case *spec.TQuantity:
		lo, lok := constUint64(x.Low)
		hi, hok := constUint64(x.High)
		if !lok || !hok {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 Quantity %s requires concrete uint64 bounds", x)
		}
		if lo > hi {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 Quantity %s has inverted bounds %d > %d", x, lo, hi)
		}
		return 8, 8, spec.CList(spec.CText("quantity"), canonDim(x.Dim, newAlphaEnv()), spec.CUint(lo), spec.CUint(hi)), nil

	case *spec.TBytes:
		lo, lok := constUint32(x.Low)
		hi, hok := constUint32(x.High)
		if !lok || !hok {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s requires concrete u32 length bounds", x)
		}
		if lo > hi {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s has inverted bounds %d > %d", x, lo, hi)
		}
		minB, ok1 := safeAdd(uvarintLen(uint64(lo)), uint64(lo))
		maxB, ok2 := safeAdd(uvarintLen(uint64(hi)), uint64(hi))
		if !ok1 || !ok2 {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s size sum overflows uint64", x)
		}
		return minB, maxB, spec.CList(spec.CText("bytes"), spec.CUint(uint64(x.Kind)), spec.CUint(uint64(lo)), spec.CUint(uint64(hi))), nil

	case *spec.TSeq:
		lo, lok := constUint32(x.Low)
		hi, hok := constUint32(x.High)
		if !lok || !hok {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s requires concrete u32 length bounds", x)
		}
		if lo > hi {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s has inverted bounds %d > %d", x, lo, hi)
		}
		eMin, eMax, eSchema, d := r.derivePacked1Bytes(x.Elem, span, nil, nil, false, visiting)
		if d != nil {
			return 0, 0, spec.CanonNode{}, d
		}
		minElem, ok1 := safeMul(uint64(lo), eMin)
		maxElem, ok2 := safeMul(uint64(hi), eMax)
		if !ok1 || !ok2 {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s size sum overflows uint64", x)
		}
		// Equal endpoints normalize to fixed Vec (no length prefix).
		if lo == hi {
			return minElem, maxElem, spec.CList(spec.CText("vec"), spec.CUint(uint64(lo)), eSchema), nil
		}
		minB, ok3 := safeAdd(uvarintLen(uint64(lo)), minElem)
		maxB, ok4 := safeAdd(uvarintLen(uint64(hi)), maxElem)
		if !ok3 || !ok4 {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 %s size sum overflows uint64", x)
		}
		return minB, maxB, spec.CList(spec.CText("seq"), spec.CUint(uint64(lo)), spec.CUint(uint64(hi)), eSchema), nil

	case *spec.TTuple:
		var minSum, maxSum uint64
		elems := make([]spec.CanonNode, len(x.Elems))
		for i, e := range x.Elems {
			eMin, eMax, eSchema, d := r.derivePacked1Bytes(e, span, nil, nil, false, visiting)
			if d != nil {
				return 0, 0, spec.CanonNode{}, d
			}
			var ok1, ok2 bool
			minSum, ok1 = safeAdd(minSum, eMin)
			maxSum, ok2 = safeAdd(maxSum, eMax)
			if !ok1 || !ok2 {
				return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 tuple size sum overflows uint64")
			}
			elems[i] = eSchema
		}
		return minSum, maxSum, spec.CList(spec.CText("tuple"), spec.CList(elems...)), nil

	case *spec.TRecord:
		// Open rows are rejected with F4-CODEC (T06-11).
		if x.Tail != "" || x.TailID > 0 {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 requires closed representation; open row %s rejected", x)
		}
		fs := make([]spec.RowField, len(x.Fields))
		copy(fs, x.Fields)
		sort.Slice(fs, func(i, j int) bool { return fs[i].Name < fs[j].Name })
		var minSum, maxSum uint64
		fNodes := make([]spec.CanonNode, len(fs))
		var order []string
		for i, f := range fs {
			if i > 0 && f.Name == fs[i-1].Name {
				return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 duplicate record field %q", f.Name)
			}
			fMin, fMax, fSchema, d := r.derivePacked1Bytes(f.Type, span, nil, nil, false, visiting)
			if d != nil {
				return 0, 0, spec.CanonNode{}, d
			}
			var ok1, ok2 bool
			minSum, ok1 = safeAdd(minSum, fMin)
			maxSum, ok2 = safeAdd(maxSum, fMax)
			if !ok1 || !ok2 {
				return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 record size sum overflows uint64")
			}
			fNodes[i] = spec.CList(spec.CText(f.Name), fSchema)
			order = append(order, f.Name)
		}
		if isTop && topFields != nil {
			*topFields = order
		}
		return minSum, maxSum, spec.CList(spec.CText("struct_record"), spec.CList(fNodes...)), nil

	case *spec.TOption:
		eMin, eMax, eSchema, d := r.derivePacked1Bytes(x.Elem, span, nil, nil, false, visiting)
		if d != nil {
			return 0, 0, spec.CanonNode{}, d
		}
		// Tag 0 = None (1 byte), Tag 1 = Some(elem) (1 + elem bytes).
		someMax, ok := safeAdd(1, eMax)
		if !ok {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 Option size sum overflows uint64")
		}
		_ = eMin
		if isTop && topTags != nil {
			*topTags = map[uint32]string{0: "None", 1: "Some"}
		}
		return 1, someMax, spec.CList(spec.CText("option"), eSchema), nil

	case *spec.TResult:
		okMin, okMax, okSchema, d := r.derivePacked1Bytes(x.Ok, span, nil, nil, false, visiting)
		if d != nil {
			return 0, 0, spec.CanonNode{}, d
		}
		errMin, errMax, errSchema, d := r.derivePacked1Bytes(x.Err, span, nil, nil, false, visiting)
		if d != nil {
			return 0, 0, spec.CanonNode{}, d
		}
		minA, ok1 := safeAdd(1, okMin)
		minB, ok2 := safeAdd(1, errMin)
		maxA, ok3 := safeAdd(1, okMax)
		maxB, ok4 := safeAdd(1, errMax)
		if !ok1 || !ok2 || !ok3 || !ok4 {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 Result size sum overflows uint64")
		}
		if isTop && topTags != nil {
			*topTags = map[uint32]string{0: "Ok", 1: "Err"}
		}
		return min(minA, minB), max(maxA, maxB), spec.CList(spec.CText("result"), okSchema, errSchema), nil

	case *spec.TNominal:
		if x.Opaque {
			if r != nil {
				if approved, ok := r.OpaqueCodecs[x.ID]; ok {
					minB, maxB, d := opaqueByteBounds(x.ID, approved, span)
					if d != nil {
						return 0, 0, spec.CanonNode{}, d
					}
					return minB, maxB, spec.CList(
						spec.CText("opaque"),
						spec.CText(x.ID.Module),
						spec.CText(x.ID.Name),
						spec.CUint(x.ID.Lineage),
						spec.CUint(minB),
						spec.CUint(maxB),
						spec.CText(approved.Digest),
					), nil
				}
			}
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "opaque type %s has no approved defining-module Packed1 codec", x.ID)
		}
		if r != nil {
			if visiting[x.ID] {
				return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 forbids recursive nominal type %s", x.ID)
			}
			if rec, ok := r.Records[x.ID]; ok {
				visiting[x.ID] = true
				defer delete(visiting, x.ID)
				return r.deriveNominalRecord(rec, span, topFields, isTop, visiting)
			}
			if ch, ok := r.Choices[x.ID]; ok {
				visiting[x.ID] = true
				defer delete(visiting, x.ID)
				return r.deriveNominalChoice(ch, span, topTags, isTop, visiting)
			}
		}
		return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "unknown nominal type %s for Packed1 derivation", x.ID)

	default:
		return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "cannot derive Packed1 for %s (functions, capabilities, and non-closed types are rejected)", t)
	}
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

func (r *Registry) deriveNominalRecord(
	rec spec.RecordDefIR,
	span spec.Span,
	topFields *[]string,
	isTop bool,
	visiting map[spec.NominalID]bool,
) (uint64, uint64, spec.CanonNode, *spec.Diag) {
	fields := make([]spec.FieldIR, len(rec.Fields))
	copy(fields, rec.Fields)
	sort.Slice(fields, func(i, j int) bool { return fields[i].FieldID < fields[j].FieldID })
	var minSum, maxSum uint64
	fNodes := make([]spec.CanonNode, len(fields))
	order := make([]string, len(fields))
	for i, f := range fields {
		if i > 0 && f.FieldID == fields[i-1].FieldID {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 record %s has duplicate field ID %d", rec.ID, f.FieldID)
		}
		fMin, fMax, fSchema, d := r.derivePacked1Bytes(f.Type, span, nil, nil, false, visiting)
		if d != nil {
			return 0, 0, spec.CanonNode{}, d
		}
		var ok1, ok2 bool
		minSum, ok1 = safeAdd(minSum, fMin)
		maxSum, ok2 = safeAdd(maxSum, fMax)
		if !ok1 || !ok2 {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 record %s size sum overflows uint64", rec.ID)
		}
		fNodes[i] = spec.CList(spec.CUint(uint64(f.FieldID)), spec.CText(f.Name), fSchema)
		order[i] = f.Name
	}
	if isTop && topFields != nil {
		*topFields = order
	}
	schema := spec.CList(spec.CText("nominal_record"), spec.CText(rec.ID.String()), spec.CUint(rec.ID.Lineage), spec.CList(fNodes...))
	return minSum, maxSum, schema, nil
}

func (r *Registry) deriveNominalChoice(
	ch spec.ChoiceDefIR,
	span spec.Span,
	topTags *map[uint32]string,
	isTop bool,
	visiting map[spec.NominalID]bool,
) (uint64, uint64, spec.CanonNode, *spec.Diag) {
	if len(ch.Variants) == 0 {
		return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 choice %s has no variants", ch.ID)
	}
	variants := make([]spec.VariantIR, len(ch.Variants))
	copy(variants, ch.Variants)
	sort.Slice(variants, func(i, j int) bool { return variants[i].Tag < variants[j].Tag })

	var minAll uint64 = math.MaxUint64
	var maxAll uint64
	vNodes := make([]spec.CanonNode, len(variants))
	tagMap := make(map[uint32]string, len(variants))
	for i, v := range variants {
		if i > 0 && v.Tag == variants[i-1].Tag {
			return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 choice %s has duplicate tag %d", ch.ID, v.Tag)
		}
		tagMap[v.Tag] = v.Name
		vMin := uvarintLen(uint64(v.Tag))
		vMax := vMin
		fNodes := make([]spec.CanonNode, len(v.Fields))
		for j, f := range v.Fields {
			fMin, fMax, fSchema, d := r.derivePacked1Bytes(f.Type, span, nil, nil, false, visiting)
			if d != nil {
				return 0, 0, spec.CanonNode{}, d
			}
			var ok1, ok2 bool
			vMin, ok1 = safeAdd(vMin, fMin)
			vMax, ok2 = safeAdd(vMax, fMax)
			if !ok1 || !ok2 {
				return 0, 0, spec.CanonNode{}, spec.NewDiag(spec.ErrCodec, span, "Packed1 choice %s variant %s size sum overflows uint64", ch.ID, v.Name)
			}
			fNodes[j] = spec.CList(spec.CText(f.Name), fSchema)
		}
		if vMin < minAll {
			minAll = vMin
		}
		if vMax > maxAll {
			maxAll = vMax
		}
		vNodes[i] = spec.CList(spec.CUint(uint64(v.Tag)), spec.CText(v.Name), spec.CList(fNodes...))
	}
	if isTop && topTags != nil {
		*topTags = tagMap
	}
	schema := spec.CList(spec.CText("nominal_choice"), spec.CText(ch.ID.String()), spec.CUint(ch.ID.Lineage), spec.CList(vNodes...))
	return minAll, maxAll, schema, nil
}

// EncodePacked1 encodes val into canonical Packed1 bytes according to type t.
func (r *Registry) EncodePacked1(t spec.Type, val any) ([]byte, error) {
	if _, diag := r.DerivePacked1(t, "bytes", spec.Span{}); diag != nil {
		return nil, diag
	}
	var dst []byte
	var err error
	dst, err = r.encodePacked1(dst, t, val)
	if err != nil {
		return nil, err
	}
	return dst, nil
}

func (r *Registry) encodePacked1(dst []byte, t spec.Type, val any) ([]byte, error) {
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)

	switch x := t.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			return dst, nil
		case spec.PrimBool:
			b, ok := val.(bool)
			if !ok {
				return nil, fmt.Errorf("expected bool, got %T", val)
			}
			if b {
				return append(dst, 1), nil
			}
			return append(dst, 0), nil
		case spec.PrimGlyph:
			g, ok := val.(uint8)
			if !ok {
				return nil, fmt.Errorf("expected uint8 glyph, got %T", val)
			}
			if int(g) >= x.Alphabet {
				return nil, fmt.Errorf("glyph %d out of range 0..%d", g, x.Alphabet-1)
			}
			return append(dst, g), nil
		case spec.PrimToken:
			tok, ok := val.(uint16)
			if !ok {
				return nil, fmt.Errorf("expected uint16 token, got %T", val)
			}
			return binary.BigEndian.AppendUint16(dst, tok), nil
		}

	case *spec.TQuantity:
		v, ok := val.(uint64)
		if !ok {
			return nil, fmt.Errorf("expected uint64 quantity, got %T", val)
		}
		lo, _ := constUint64(x.Low)
		hi, _ := constUint64(x.High)
		if v < lo || v > hi {
			return nil, fmt.Errorf("quantity %d outside interval [%d,%d]", v, lo, hi)
		}
		return binary.BigEndian.AppendUint64(dst, v), nil

	case *spec.TBytes:
		var raw []byte
		switch v := val.(type) {
		case []byte:
			raw = v
		case string:
			raw = []byte(v)
		default:
			return nil, fmt.Errorf("expected []byte or string for %s, got %T", x, val)
		}
		lo, _ := constUint32(x.Low)
		hi, _ := constUint32(x.High)
		if uint64(len(raw)) < uint64(lo) || uint64(len(raw)) > uint64(hi) {
			return nil, fmt.Errorf("%s length %d outside [%d,%d]", x, len(raw), lo, hi)
		}
		if x.Kind == spec.BytesAscii {
			for i, b := range raw {
				if b < 32 || b > 126 {
					return nil, fmt.Errorf("non-printable ASCII byte 0x%02x at offset %d", b, i)
				}
			}
		} else if x.Kind == spec.BytesUtf8 {
			if !utf8.Valid(raw) {
				return nil, errors.New("invalid UTF-8 bytes")
			}
		}
		dst = spec.AppendMinimalUvarint(dst, uint64(len(raw)))
		return append(dst, raw...), nil

	case *spec.TSeq:
		items, ok := val.([]any)
		if !ok {
			return nil, fmt.Errorf("expected []any for %s, got %T", x, val)
		}
		lo, _ := constUint32(x.Low)
		hi, _ := constUint32(x.High)
		if uint64(len(items)) < uint64(lo) || uint64(len(items)) > uint64(hi) {
			return nil, fmt.Errorf("%s length %d outside [%d,%d]", x, len(items), lo, hi)
		}
		if lo != hi {
			dst = spec.AppendMinimalUvarint(dst, uint64(len(items)))
		}
		var err error
		for _, item := range items {
			dst, err = r.encodePacked1(dst, x.Elem, item)
			if err != nil {
				return nil, err
			}
		}
		return dst, nil

	case *spec.TTuple:
		items, ok := val.([]any)
		if !ok || len(items) != len(x.Elems) {
			return nil, fmt.Errorf("expected tuple of %d elements", len(x.Elems))
		}
		var err error
		for i, e := range x.Elems {
			dst, err = r.encodePacked1(dst, e, items[i])
			if err != nil {
				return nil, err
			}
		}
		return dst, nil

	case *spec.TRecord:
		m, ok := val.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("expected map[string]any for record %s, got %T", x, val)
		}
		fields := make([]spec.RowField, len(x.Fields))
		copy(fields, x.Fields)
		sort.Slice(fields, func(i, j int) bool { return fields[i].Name < fields[j].Name })
		if err := checkNoExtraFields(m, func(k string) bool {
			for _, f := range fields {
				if f.Name == k {
					return true
				}
			}
			return false
		}, x.String()); err != nil {
			return nil, err
		}
		var err error
		for _, f := range fields {
			fv, exists := m[f.Name]
			if !exists {
				return nil, fmt.Errorf("missing required field %q in record %s", f.Name, x)
			}
			dst, err = r.encodePacked1(dst, f.Type, fv)
			if err != nil {
				return nil, err
			}
		}
		return dst, nil

	case *spec.TOption:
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
			return r.encodePacked1(dst, x.Elem, cv.Fields[0])
		default:
			return nil, fmt.Errorf("unknown Option tag %d", cv.Tag)
		}

	case *spec.TResult:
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
			return r.encodePacked1(dst, x.Ok, cv.Fields[0])
		case 1:
			if len(cv.Fields) != 1 {
				return nil, errors.New("Result Err takes 1 field")
			}
			dst = append(dst, 1)
			return r.encodePacked1(dst, x.Err, cv.Fields[0])
		default:
			return nil, fmt.Errorf("unknown Result tag %d", cv.Tag)
		}

	case *spec.TNominal:
		if r == nil {
			return nil, fmt.Errorf("nil registry cannot encode nominal type %s", x.ID)
		}
		if x.Opaque {
			approved, ok := r.OpaqueCodecs[x.ID]
			if !ok {
				return nil, fmt.Errorf("opaque type %s has no approved Packed1 codec", x.ID)
			}
			minB, maxB, d := opaqueByteBounds(x.ID, approved, spec.Span{})
			if d != nil {
				return nil, d
			}
			h, ok := r.OpaqueHandlers[x.ID]
			if !ok || h.Encode == nil {
				return nil, fmt.Errorf("opaque type %s has no runtime Packed1 encode handler registered", x.ID)
			}
			encoded, err := h.Encode(val)
			if err != nil {
				return nil, fmt.Errorf("encode opaque %s: %w", x.ID, err)
			}
			if uint64(len(encoded)) < minB || uint64(len(encoded)) > maxB {
				return nil, fmt.Errorf("opaque %s encoded length %d outside descriptor byte bounds [%d,%d]", x.ID, len(encoded), minB, maxB)
			}
			return append(dst, encoded...), nil
		}
		if rec, ok := r.Records[x.ID]; ok {
			m, ok := val.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("expected map[string]any for record %s, got %T", x.ID, val)
			}
			fields := make([]spec.FieldIR, len(rec.Fields))
			copy(fields, rec.Fields)
			sort.Slice(fields, func(i, j int) bool { return fields[i].FieldID < fields[j].FieldID })
			if err := checkNoExtraFields(m, func(k string) bool {
				for _, f := range fields {
					if f.Name == k {
						return true
					}
				}
				return false
			}, x.ID.String()); err != nil {
				return nil, err
			}
			var err error
			for _, f := range fields {
				fv, exists := m[f.Name]
				if !exists {
					return nil, fmt.Errorf("missing required field %q in record %s", f.Name, x.ID)
				}
				dst, err = r.encodePacked1(dst, f.Type, fv)
				if err != nil {
					return nil, err
				}
			}
			return dst, nil
		}
		if ch, ok := r.Choices[x.ID]; ok {
			cv, ok := val.(ChoiceValue)
			if !ok {
				return nil, fmt.Errorf("expected ChoiceValue for choice %s, got %T", x.ID, val)
			}
			for _, v := range ch.Variants {
				if v.Tag == cv.Tag {
					if len(cv.Fields) != len(v.Fields) {
						return nil, fmt.Errorf("choice %s variant %s expects %d fields, got %d", x.ID, v.Name, len(v.Fields), len(cv.Fields))
					}
					dst = spec.AppendMinimalUvarint(dst, uint64(v.Tag))
					var err error
					for i, f := range v.Fields {
						dst, err = r.encodePacked1(dst, f.Type, cv.Fields[i])
						if err != nil {
							return nil, err
						}
					}
					return dst, nil
				}
			}
			return nil, fmt.Errorf("unknown tag %d for choice %s", cv.Tag, x.ID)
		}
	}
	return nil, fmt.Errorf("unsupported Packed1 encode type %s", t)
}

// DecodePacked1 decodes canonical Packed1 bytes according to type t, requiring full consumption.
func (r *Registry) DecodePacked1(t spec.Type, src []byte) (any, error) {
	if _, diag := r.DerivePacked1(t, "bytes", spec.Span{}); diag != nil {
		return nil, diag
	}
	zeroBudget := r.maxZeroSizeElements()
	val, rest, err := r.decodePacked1(t, src, &zeroBudget)
	if err != nil {
		return nil, err
	}
	if len(rest) != 0 {
		return nil, fmt.Errorf("Packed1 trailing bytes: %d unconsumed", len(rest))
	}
	return val, nil
}

func (r *Registry) decodePacked1(t spec.Type, src []byte, zeroBudget *uint64) (any, []byte, error) {
	t = spec.Deref(t)
	t, _ = spec.UnwrapLabel(t)

	switch x := t.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			return struct{}{}, src, nil
		case spec.PrimBool:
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
		case spec.PrimGlyph:
			if len(src) < 1 {
				return nil, nil, errors.New("Packed1 truncated Glyph")
			}
			if int(src[0]) >= x.Alphabet {
				return nil, nil, fmt.Errorf("Packed1 glyph %d out of range 0..%d", src[0], x.Alphabet-1)
			}
			return src[0], src[1:], nil
		case spec.PrimToken:
			if len(src) < 2 {
				return nil, nil, errors.New("Packed1 truncated Token")
			}
			return binary.BigEndian.Uint16(src[:2]), src[2:], nil
		}

	case *spec.TQuantity:
		if len(src) < 8 {
			return nil, nil, errors.New("Packed1 truncated Quantity")
		}
		v := binary.BigEndian.Uint64(src[:8])
		lo, _ := constUint64(x.Low)
		hi, _ := constUint64(x.High)
		if v < lo || v > hi {
			return nil, nil, fmt.Errorf("Packed1 quantity %d outside [%d,%d]", v, lo, hi)
		}
		return v, src[8:], nil

	case *spec.TBytes:
		n, used, err := spec.DecodeMinimalUvarint(src)
		if err != nil {
			return nil, nil, fmt.Errorf("Packed1 %s length: %w", x, err)
		}
		if n > math.MaxUint32 {
			return nil, nil, fmt.Errorf("Packed1 %s length %d overflows u32", x, n)
		}
		lo, _ := constUint32(x.Low)
		hi, _ := constUint32(x.High)
		if n < uint64(lo) || n > uint64(hi) {
			return nil, nil, fmt.Errorf("Packed1 %s length %d outside [%d,%d]", x, n, lo, hi)
		}
		src = src[used:]
		if uint64(len(src)) < n {
			return nil, nil, fmt.Errorf("Packed1 truncated %s: need %d bytes, have %d", x, n, len(src))
		}
		raw := append([]byte(nil), src[:n]...)
		if x.Kind == spec.BytesAscii {
			for i, b := range raw {
				if b < 32 || b > 126 {
					return nil, nil, fmt.Errorf("Packed1 non-printable ASCII byte 0x%02x at offset %d", b, i)
				}
			}
			return string(raw), src[n:], nil
		}
		if x.Kind == spec.BytesUtf8 {
			if !utf8.Valid(raw) {
				return nil, nil, errors.New("Packed1 invalid UTF-8 bytes")
			}
			return string(raw), src[n:], nil
		}
		return raw, src[n:], nil

	case *spec.TSeq:
		lo, _ := constUint32(x.Low)
		hi, _ := constUint32(x.High)
		var count uint64
		if lo == hi {
			count = uint64(lo)
		} else {
			n, used, err := spec.DecodeMinimalUvarint(src)
			if err != nil {
				return nil, nil, fmt.Errorf("Packed1 %s length: %w", x, err)
			}
			if n > math.MaxUint32 || n < uint64(lo) || n > uint64(hi) {
				return nil, nil, fmt.Errorf("Packed1 %s length %d outside [%d,%d]", x, n, lo, hi)
			}
			count = n
			src = src[used:]
		}
		eMin, d := r.minPacked1Bytes(x.Elem)
		if d != nil {
			return nil, nil, d
		}
		if eMin > 0 {
			if count > uint64(len(src))/eMin {
				return nil, nil, fmt.Errorf("Packed1 truncated %s: need %d elements (>= %d bytes each), have %d bytes", x, count, eMin, len(src))
			}
		} else if count > *zeroBudget {
			return nil, nil, fmt.Errorf("Packed1 %s zero-size element count %d exceeds remaining decode work cap %d", x, count, *zeroBudget)
		} else {
			*zeroBudget -= count
		}
		if count > uint64(math.MaxInt) {
			return nil, nil, fmt.Errorf("Packed1 %s length %d overflows int", x, count)
		}
		initCap := count
		if initCap > 256 {
			initCap = 256
		}
		items := make([]any, 0, initCap)
		for i := uint64(0); i < count; i++ {
			var elem any
			var err error
			elem, src, err = r.decodePacked1(x.Elem, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
			items = append(items, elem)
		}
		return items, src, nil

	case *spec.TTuple:
		items := make([]any, len(x.Elems))
		for i, e := range x.Elems {
			var err error
			items[i], src, err = r.decodePacked1(e, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
		}
		return items, src, nil

	case *spec.TRecord:
		fields := make([]spec.RowField, len(x.Fields))
		copy(fields, x.Fields)
		sort.Slice(fields, func(i, j int) bool { return fields[i].Name < fields[j].Name })
		out := make(map[string]any, len(fields))
		for _, f := range fields {
			var err error
			out[f.Name], src, err = r.decodePacked1(f.Type, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
		}
		return out, src, nil

	case *spec.TOption:
		tag, used, err := spec.DecodeMinimalUvarint(src)
		if err != nil {
			return nil, nil, fmt.Errorf("Packed1 Option tag: %w", err)
		}
		src = src[used:]
		switch tag {
		case 0:
			return ChoiceValue{Tag: 0}, src, nil
		case 1:
			v, rest, err := r.decodePacked1(x.Elem, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
			return ChoiceValue{Tag: 1, Fields: []any{v}}, rest, nil
		default:
			return nil, nil, fmt.Errorf("Packed1 unknown Option tag %d", tag)
		}

	case *spec.TResult:
		tag, used, err := spec.DecodeMinimalUvarint(src)
		if err != nil {
			return nil, nil, fmt.Errorf("Packed1 Result tag: %w", err)
		}
		src = src[used:]
		switch tag {
		case 0:
			v, rest, err := r.decodePacked1(x.Ok, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
			return ChoiceValue{Tag: 0, Fields: []any{v}}, rest, nil
		case 1:
			v, rest, err := r.decodePacked1(x.Err, src, zeroBudget)
			if err != nil {
				return nil, nil, err
			}
			return ChoiceValue{Tag: 1, Fields: []any{v}}, rest, nil
		default:
			return nil, nil, fmt.Errorf("Packed1 unknown Result tag %d", tag)
		}

	case *spec.TNominal:
		if r == nil {
			return nil, nil, fmt.Errorf("nil registry cannot decode nominal type %s", x.ID)
		}
		if x.Opaque {
			approved, ok := r.OpaqueCodecs[x.ID]
			if !ok {
				return nil, nil, fmt.Errorf("opaque type %s has no approved Packed1 codec", x.ID)
			}
			minB, maxB, d := opaqueByteBounds(x.ID, approved, spec.Span{})
			if d != nil {
				return nil, nil, d
			}
			h, ok := r.OpaqueHandlers[x.ID]
			if !ok || h.Decode == nil {
				return nil, nil, fmt.Errorf("opaque type %s has no runtime Packed1 decode handler registered", x.ID)
			}
			val, rest, err := h.Decode(src)
			if err != nil {
				return nil, nil, fmt.Errorf("decode opaque %s: %w", x.ID, err)
			}
			if len(rest) > len(src) {
				return nil, nil, fmt.Errorf("opaque %s decode handler returned tail longer than input", x.ID)
			}
			consumed := uint64(len(src) - len(rest))
			if consumed < minB || consumed > maxB {
				return nil, nil, fmt.Errorf("opaque %s decoded length %d outside descriptor byte bounds [%d,%d]", x.ID, consumed, minB, maxB)
			}
			return val, rest, nil
		}
		if rec, ok := r.Records[x.ID]; ok {
			fields := make([]spec.FieldIR, len(rec.Fields))
			copy(fields, rec.Fields)
			sort.Slice(fields, func(i, j int) bool { return fields[i].FieldID < fields[j].FieldID })
			out := make(map[string]any, len(fields))
			for _, f := range fields {
				var err error
				out[f.Name], src, err = r.decodePacked1(f.Type, src, zeroBudget)
				if err != nil {
					return nil, nil, err
				}
			}
			return out, src, nil
		}
		if ch, ok := r.Choices[x.ID]; ok {
			tag, used, err := spec.DecodeMinimalUvarint(src)
			if err != nil {
				return nil, nil, fmt.Errorf("Packed1 choice %s tag: %w", x.ID, err)
			}
			if tag > math.MaxUint32 {
				return nil, nil, fmt.Errorf("Packed1 choice %s tag %d overflows u32", x.ID, tag)
			}
			src = src[used:]
			for _, v := range ch.Variants {
				if uint64(v.Tag) == tag {
					fields := make([]any, len(v.Fields))
					for i, f := range v.Fields {
						fields[i], src, err = r.decodePacked1(f.Type, src, zeroBudget)
						if err != nil {
							return nil, nil, err
						}
					}
					return ChoiceValue{Tag: v.Tag, Fields: fields}, src, nil
				}
			}
			return nil, nil, fmt.Errorf("Packed1 unknown tag %d for choice %s", tag, x.ID)
		}
	}
	return nil, nil, fmt.Errorf("unsupported Packed1 decode type %s", t)
}

func checkNoExtraFields(m map[string]any, hasField func(string) bool, recName string) error {
	var extras []string
	for k := range m {
		if !hasField(k) {
			extras = append(extras, k)
		}
	}
	if len(extras) > 0 {
		sort.Strings(extras)
		return fmt.Errorf("unexpected extra field %q in record %s", extras[0], recName)
	}
	return nil
}

func (r *Registry) minPacked1Bytes(t spec.Type) (uint64, *spec.Diag) {
	minB, _, _, d := r.derivePacked1Bytes(t, spec.Span{}, nil, nil, false, make(map[spec.NominalID]bool))
	return minB, d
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
