package hunt

import (
	"math"
	"slices"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/harness"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// texts are the strings backends are most likely to treat differently: empty,
// every kind of white space, combining marks, characters outside the BMP,
// control characters and text that needs escaping in some host language.
var texts = []string{
	"", "a", "0", "-1", "ab", "aa", "aba", "A", "z", " ", "  a ", "\t", "\n", "a\nb", "\r\n", "\x00", "\x7f", "\x1f",
	"\"", "\\", "'", "$", "#{x}", "%s", "</", "é", "e\u0301", "ß", "\u00a0a\u00a0", "\u0085", "\u2028", "\u3000", "\ufeff",
	"\u200b", "漢字", "😀", "a😀b", "\U0010ffff", "\ue000", "\uffff", "true", "null", "[]", "{}", "1e3", "ff", "0G", "a,b,,c", ",",
}

// inputs draws argument values, favouring the edges of each type.
type inputs struct {
	prog *ir.Program
	rng  *harness.RNG
}

func pick[T any](r *harness.RNG, from []T) T { return from[r.Uint64n(uint64(len(from)))] }

func (in inputs) value(t *ir.Type, depth int) eval.Value {
	name := t.Name
	for t.Kind == ir.TypeNamed {
		td := in.prog.LookupType(t.Name)
		if td == nil || td.Body == nil {
			return eval.UnitVal()
		}
		t = td.Body
	}
	r := in.rng
	size := func(limit uint64) uint64 {
		n := r.Uint64n(min(t.Max, limit) + 1)
		if t.Max <= limit && r.Uint64n(4) == 0 {
			n = t.Max
		}
		return max(n, t.Min)
	}
	switch t.Kind {
	case ir.TypeBool:
		return eval.BoolVal(r.Bool())
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64:
		return eval.IntValWithKind(signed(r, intBits(t.Kind)), t.Kind)
	case ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return eval.UIntValWithKind(unsigned(r, intBits(t.Kind)), t.Kind)
	case ir.TypeFixed:
		limit := int64(math.MaxInt64)
		if t.Precision > 0 && t.Precision < 19 {
			limit = 1
			for range t.Precision {
				limit *= 10
			}
			limit--
		}
		pool := []int64{0, 1, -1, 5, -5, 15, 25, -25, 99, 100, -100, limit, -limit, r.IntRange(-1000, 1000)}
		return eval.FixedVal(max(-limit, min(limit, pick(r, pool))), t.Scale, t.Precision, t.Rounding)
	case ir.TypeFloat64:
		return eval.Float64Val(pick(r, floats), *t.Float)
	case ir.TypeTimestamp:
		return eval.TimestampVal(pick(r, []int64{0, 1, -1, 1_700_000_000_123, math.MaxInt64, math.MinInt64, r.IntRange(-100000, 100000)}), t.Unit)
	case ir.TypeDuration:
		return eval.DurationVal(pick(r, []int64{0, 1, -1, 1000, -1500, math.MaxInt64, math.MinInt64, r.IntRange(-100000, 100000)}), t.Unit)
	case ir.TypeUtf8:
		return eval.StringVal(boundedText(r, t.Max))
	case ir.TypeBytes:
		b := make([]byte, size(8))
		for i := range b {
			b[i] = pick(r, []byte{0, 'a', '0', 0x7f, 0x80, 0xc3, 0xa9, 0xff, byte(r.NextUint64())})
		}
		if s := boundedText(r, t.Max); r.Bool() {
			b = []byte(s)
		}
		return eval.BytesVal(b)
	case ir.TypeOption:
		if r.Uint64n(3) == 0 {
			return eval.OptionNone()
		}
		return eval.OptionSome(in.value(t.Elem, depth+1))
	case ir.TypeResult:
		if r.Uint64n(3) == 0 {
			return eval.ResultErr(in.value(t.Err, depth+1))
		}
		return eval.ResultOk(in.value(t.Elem, depth+1))
	case ir.TypeSeq:
		return eval.SeqVal(t.Max, in.many(t.Elem, size(6), depth)...)
	case ir.TypeSet:
		return eval.SetVal(t.Max, distinct(in.many(t.Elem, size(4), depth))...)
	case ir.TypeMap:
		keys := distinct(in.many(t.Key, size(4), depth))
		entries := make([]eval.MapEntry, len(keys))
		for i, k := range keys {
			entries[i] = eval.MapEntry{Key: k, Value: in.value(t.Elem, depth+1)}
		}
		return eval.MapVal(t.Max, entries...)
	case ir.TypeTuple:
		elems := make([]eval.Value, len(t.Elems))
		for i, et := range t.Elems {
			elems[i] = in.value(et, depth+1)
		}
		return eval.TupleVal(elems...)
	case ir.TypeRecord:
		return eval.RecordVal(name, in.fields(t.Fields, depth)...)
	case ir.TypeChoice:
		i := int(r.Uint64n(uint64(len(t.Variants))))
		v := t.Variants[i]
		return eval.ChoiceVal(name, v.Name, v.Tag, in.fields(v.Fields, depth)...)
	}
	return eval.UnitVal()
}

func (in inputs) many(t *ir.Type, n uint64, depth int) []eval.Value {
	out := make([]eval.Value, n)
	for i := range out {
		out[i] = in.value(t, depth+1)
		if i > 0 && in.rng.Uint64n(4) == 0 { // repeats exercise distinct, sort and set
			out[i] = out[in.rng.Uint64n(uint64(i))].Clone()
		}
	}
	return out
}

func (in inputs) fields(fs []ir.FieldDecl, depth int) []eval.NamedValue {
	out := make([]eval.NamedValue, len(fs))
	for i, f := range fs {
		out[i] = eval.NamedValue{Name: f.Name, Value: in.value(f.Type, depth+1)}
	}
	return out
}

// distinct drops repeats and sorts, as Fari keeps the items of a set.
func distinct(vs []eval.Value) []eval.Value {
	out := vs[:0:0]
	for _, v := range vs {
		seen := false
		for _, o := range out {
			if eq, err := eval.EqualValue(o, v); err != nil || eq {
				seen = true
			}
		}
		if !seen {
			out = append(out, v)
		}
	}
	slices.SortFunc(out, func(a, b eval.Value) int {
		c, _ := eval.CompareValue(a, b)
		return c
	})
	return out
}

func intBits(k ir.TypeKind) int {
	switch k {
	case ir.TypeInt8, ir.TypeUInt8:
		return 8
	case ir.TypeInt16, ir.TypeUInt16:
		return 16
	case ir.TypeInt32, ir.TypeUInt32:
		return 32
	}
	return 64
}

var floats = []float64{0, math.Copysign(0, -1), 1, -1, 0.5, 1.5, 2.5, -2.5, 0.1, 0.2, 1e-7, 1e21, 1e300, 5e-324, 1 << 53, 255, 256, 3.999, -0.4}

func signed(r *harness.RNG, bits int) int64 {
	hi := int64(1)<<(bits-1) - 1
	return pick(r, []int64{0, 1, -1, 2, 3, 7, -7, hi, -hi - 1, hi - 1, hi / 2, min(hi, 1<<53+1), r.IntRange(-100, 100), r.IntRange(-hi-1, hi)})
}

func unsigned(r *harness.RNG, bits int) uint64 {
	hi := uint64(math.MaxUint64) >> (64 - bits)
	return pick(r, []uint64{0, 1, 2, 3, 7, hi, hi - 1, hi/2 + 1, min(hi, 1<<53+1), r.Uint64n(100), r.NextUint64() & hi})
}

// boundedText joins sample strings into at most limit bytes.
func boundedText(r *harness.RNG, limit uint64) string {
	var b strings.Builder
	for range 1 + r.Uint64n(3) {
		if s := pick(r, texts); uint64(b.Len()+len(s)) <= limit {
			b.WriteString(s)
		}
	}
	return b.String()
}
