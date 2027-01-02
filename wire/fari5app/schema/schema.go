// Package schema writes the JSON Schema of Fari types, so that whoever produces
// a value, such as a language model, can be held to the type while writing it.
//
// The schema describes the application JSON that json_decode reads, and it never
// allows a shape that json_decode refuses. It is stricter in a few places: no
// unknown object keys, which only a json "closed" record refuses when decoding,
// and no null where a key can be left out instead.
package schema

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math/big"
	"slices"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// Options selects what to write.
type Options struct {
	// Types names the types to describe. Empty means every exported record and choice.
	Types []string
	// ShapeOnly leaves out limits on size and range. Some hosts accept only the
	// keywords that describe a shape. The decoder still checks the limits.
	ShapeOnly bool
}

// Entry is one named schema.
type Entry struct {
	Type   string          // as declared, such as InferenceImages
	Name   string          // in snake case, such as inference_images
	Schema json.RawMessage // keys in declaration order
}

// Emit returns the schemas in declaration order, or in the order of opts.Types.
func Emit(prog *ir.Program, opts Options) ([]Entry, error) {
	names := opts.Types
	if len(names) == 0 {
		for _, td := range prog.Types {
			if td.Export && td.Body != nil && (td.Body.Kind == ir.TypeRecord || td.Body.Kind == ir.TypeChoice) {
				names = append(names, td.Name)
			}
		}
		if len(names) == 0 {
			return nil, fmt.Errorf("no exported record or choice to describe")
		}
	}
	var entries []Entry
	for _, name := range names {
		if prog.LookupType(name) == nil {
			return nil, fmt.Errorf("no type named %q", name)
		}
		w := &writer{prog: prog, shape: opts.ShapeOnly}
		s, err := w.schema(ir.TNamed(name), name)
		if err != nil {
			return nil, err
		}
		raw, err := json.Marshal(s)
		if err != nil {
			return nil, err
		}
		e := Entry{Type: name, Name: SnakeCase(name), Schema: raw}
		if slices.ContainsFunc(entries, func(o Entry) bool { return o.Name == e.Name }) {
			return nil, fmt.Errorf("two types are called %s", e.Name)
		}
		entries = append(entries, e)
	}
	return entries, nil
}

// Document joins entries into one JSON object, a schema per line.
func Document(entries []Entry) []byte {
	var b bytes.Buffer
	b.WriteString("{\n")
	for i, e := range entries {
		fmt.Fprintf(&b, "  %q: %s", e.Name, e.Schema)
		if i < len(entries)-1 {
			b.WriteByte(',')
		}
		b.WriteByte('\n')
	}
	b.WriteString("}\n")
	return b.Bytes()
}

// SnakeCase turns InferenceImages into inference_images and leaves names that
// have no capitals alone.
func SnakeCase(name string) string {
	var b strings.Builder
	upper := func(i int) bool { return i >= 0 && i < len(name) && name[i] >= 'A' && name[i] <= 'Z' }
	for i := range len(name) {
		if !upper(i) {
			b.WriteByte(name[i])
			continue
		}
		// A run of capitals is one word: JSONValue is json_value.
		if i > 0 && name[i-1] != '_' && (!upper(i-1) || i+1 < len(name) && !upper(i+1) && name[i+1] != '_') {
			b.WriteByte('_')
		}
		b.WriteByte(name[i] + 'a' - 'A')
	}
	return b.String()
}

// object is a JSON object that keeps its order. Order matters here: a model
// fills in properties in the order that the schema lists them.
type object []member

type member struct {
	key   string
	value any
}

func (o object) MarshalJSON() ([]byte, error) {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, m := range o {
		if i > 0 {
			b.WriteByte(',')
		}
		key, err := json.Marshal(m.key)
		if err != nil {
			return nil, err
		}
		value, err := json.Marshal(m.value)
		if err != nil {
			return nil, err
		}
		b.Write(key)
		b.WriteByte(':')
		b.Write(value)
	}
	b.WriteByte('}')
	return b.Bytes(), nil
}

func (o object) get(key string) any {
	for _, m := range o {
		if m.key == key {
			return m.value
		}
	}
	return nil
}

func typed(name string) object { return object{{"type", name}} }

// anyOf lists alternatives once each and flattens nested lists.
func anyOf(parts ...object) object {
	var list []object
	for _, p := range parts {
		if inner, ok := p.get("anyOf").([]object); ok && len(p) == 1 {
			list = append(list, inner...)
		} else {
			list = append(list, p)
		}
	}
	return object{{"anyOf", list}}
}

type writer struct {
	prog  *ir.Program
	shape bool
	open  []string // named types being described, to catch recursion
}

// limit adds a keyword that restricts size or range.
func (w *writer) limit(o object, key string, value any) object {
	if w.shape {
		return o
	}
	return append(o, member{key, value})
}

func (w *writer) schema(t *ir.Type, path string) (object, error) {
	if t == nil {
		return nil, fmt.Errorf("%s: unresolved type", path)
	}
	switch t.Kind {
	case ir.TypeNamed:
		td := w.prog.LookupType(t.Name)
		if td == nil || td.Body == nil {
			return nil, fmt.Errorf("%s: unresolved type %s", path, t.Name)
		}
		if slices.Contains(w.open, t.Name) {
			return nil, fmt.Errorf("%s: %s contains itself, so it has no finite schema", path, t.Name)
		}
		w.open = append(w.open, t.Name)
		defer func() { w.open = w.open[:len(w.open)-1] }()
		return w.schema(td.Body, path)
	case ir.TypeUnit:
		return typed("null"), nil
	case ir.TypeBool:
		return typed("boolean"), nil
	case ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64, ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeTimestamp, ir.TypeDuration:
		low, high := integerRange(t.Kind)
		return w.limit(w.limit(typed("integer"), "minimum", low), "maximum", high), nil
	case ir.TypeFixed:
		o := typed("number")
		if t.Precision > 0 {
			digits := strings.Repeat("9", int(t.Precision))
			if s := int(t.Scale); s > 0 {
				digits = strings.Repeat("0", max(s+1-len(digits), 0)) + digits
				digits = digits[:len(digits)-s] + "." + digits[len(digits)-s:]
			}
			o = w.limit(w.limit(o, "minimum", json.Number("-"+digits)), "maximum", json.Number(digits))
		}
		return o, nil
	case ir.TypeFloat64:
		return typed("number"), nil
	case ir.TypeUtf8:
		o := typed("string")
		if t.Min > 0 {
			o = w.limit(o, "minLength", t.Min)
		}
		// Fari counts bytes and JSON Schema counts characters.
		return w.limit(o, "maxLength", t.Max), nil
	case ir.TypeBytes:
		return w.limit(typed("string"), "pattern", fmt.Sprintf("^([0-9a-f]{2}){%d,%d}$", t.Min, t.Max)), nil
	case ir.TypeJsonValue:
		if t.MaxDepth != 1 {
			return object{}, nil
		}
		// A key that may be null is an Option.
		return anyOf(typed("boolean"), typed("integer"), typed("number"), typed("string")), nil
	case ir.TypeOption, ir.TypeJsonPresence:
		elem, err := w.schema(t.Elem, path)
		if err != nil || len(elem) == 0 {
			return elem, err
		}
		return anyOf(elem, typed("null")), nil
	case ir.TypeResult:
		ok, err := w.fields([]ir.FieldDecl{{Name: "ok", Type: t.Elem}}, nil, path)
		if err != nil {
			return nil, err
		}
		failed, err := w.fields([]ir.FieldDecl{{Name: "err", Type: t.Err}}, nil, path)
		if err != nil {
			return nil, err
		}
		return anyOf(ok, failed), nil
	case ir.TypeSeq, ir.TypeSet, ir.TypeQueue:
		elem, err := w.schema(t.Elem, path+"[]")
		if err != nil {
			return nil, err
		}
		o := append(typed("array"), member{"items", elem})
		if t.Min > 0 {
			o = w.limit(o, "minItems", t.Min)
		}
		return w.limit(o, "maxItems", t.Max), nil
	case ir.TypeTuple:
		items := make([]object, len(t.Elems))
		for i, el := range t.Elems {
			var err error
			if items[i], err = w.schema(el, fmt.Sprintf("%s.%d", path, i)); err != nil {
				return nil, err
			}
		}
		// The length is part of the shape.
		n := len(items)
		return append(typed("array"), member{"prefixItems", items}, member{"items", false}, member{"minItems", n}, member{"maxItems", n}), nil
	case ir.TypeMap:
		if key := w.resolve(t.Key); key == nil || key.Kind != ir.TypeUtf8 {
			return nil, fmt.Errorf("%s: a JSON object needs text keys", path)
		}
		elem, err := w.schema(t.Elem, path+"{}")
		if err != nil {
			return nil, err
		}
		key, err := w.schema(t.Key, path)
		if err != nil {
			return nil, err
		}
		o := append(typed("object"), member{"additionalProperties", elem})
		return w.limit(w.limit(o, "propertyNames", key), "maxProperties", t.Max), nil
	case ir.TypeRecord:
		return w.fields(t.Fields, nil, path)
	case ir.TypeChoice:
		return w.choice(t, path)
	}
	return nil, fmt.Errorf("%s: %s has no JSON form", path, t.Kind)
}

func (w *writer) choice(t *ir.Type, path string) (object, error) {
	var bare []string // variants without fields share one alternative
	var parts []object
	for _, v := range t.Variants {
		if len(v.Fields) == 0 {
			bare = append(bare, v.Name)
		}
	}
	if t.JSONString {
		return append(typed("string"), member{"enum", bare}), nil
	}
	tag := func(names ...string) *member {
		return &member{"variant", append(typed("string"), member{"enum", names})}
	}
	if len(bare) > 0 {
		o, err := w.fields(nil, tag(bare...), path)
		if err != nil {
			return nil, err
		}
		parts = append(parts, o)
	}
	for _, v := range t.Variants {
		if len(v.Fields) == 0 {
			continue
		}
		o, err := w.fields(v.Fields, tag(v.Name), path+"."+v.Name)
		if err != nil {
			return nil, err
		}
		parts = append(parts, o)
	}
	if len(parts) == 1 {
		return parts[0], nil
	}
	return anyOf(parts...), nil
}

func (w *writer) fields(fields []ir.FieldDecl, first *member, path string) (object, error) {
	required, properties := []string{}, object{}
	if first != nil {
		required, properties = append(required, first.key), append(properties, *first)
	}
	for _, f := range fields {
		key := f.JsonName
		if key == "" {
			key = f.Name
		}
		if properties.get(key) != nil {
			return nil, fmt.Errorf("%s: two fields are written as %q", path, key)
		}
		t := f.Type
		rt := w.resolve(t)
		optional := rt != nil && (rt.Kind == ir.TypeJsonPresence || f.OmitIfMissing && rt.Kind == ir.TypeOption)
		if optional && rt.Kind == ir.TypeOption {
			t = rt.Elem // leaving the key out already says none
		}
		s, err := w.schema(t, path+"."+f.Name)
		if err != nil {
			return nil, err
		}
		if !optional {
			required = append(required, key)
		}
		properties = append(properties, member{key, s})
	}
	return append(typed("object"), member{"additionalProperties", false}, member{"required", required}, member{"properties", properties}), nil
}

func (w *writer) resolve(t *ir.Type) *ir.Type {
	for range len(w.prog.Types) + 1 {
		if t == nil || t.Kind != ir.TypeNamed {
			return t
		}
		td := w.prog.LookupType(t.Name)
		if td == nil {
			return nil
		}
		t = td.Body
	}
	return nil
}

func integerRange(k ir.TypeKind) (low, high json.Number) {
	bits, signed := 64, true
	switch k {
	case ir.TypeInt8:
		bits = 8
	case ir.TypeInt16:
		bits = 16
	case ir.TypeInt32:
		bits = 32
	case ir.TypeUInt8:
		bits, signed = 8, false
	case ir.TypeUInt16:
		bits, signed = 16, false
	case ir.TypeUInt32:
		bits, signed = 32, false
	case ir.TypeUInt64:
		signed = false
	}
	one := big.NewInt(1)
	if !signed {
		return "0", json.Number(new(big.Int).Sub(new(big.Int).Lsh(one, uint(bits)), one).String())
	}
	half := new(big.Int).Lsh(one, uint(bits-1))
	return json.Number("-" + half.String()), json.Number(new(big.Int).Sub(half, one).String())
}
