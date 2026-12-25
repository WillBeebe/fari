package emitc

import (
	"bytes"
	"fmt"
	"math"
	"math/bits"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

type cVariantInfo struct {
	irName      string
	cTag        string
	cUnionField string
	tagVal      uint32
	fields      []ir.FieldDecl
	fieldNames  map[string]string
}

type cTypeInfo struct {
	key           string
	cName         string
	decl          string
	kind          ir.TypeKind
	nullaryChoice bool
	fieldNames    map[string]string
	variants      map[string]*cVariantInfo
	variantOrder  []*cVariantInfo
	seqCap        uint64
	sizeBytes     uint64
	alignBytes    uint64
}

func alignUp64(n, align uint64) (uint64, bool) {
	if align <= 1 {
		return n, true
	}
	rem := n % align
	if rem == 0 {
		return n, true
	}
	sum, carry := bits.Add64(n, align-rem, 0)
	return sum, carry == 0
}

func (e *emitter) layoutOf(t *ir.Type) (uint64, uint64, bool) {
	rt := e.resolveAlias(t)
	if rt == nil {
		return 1, 1, true
	}
	switch rt.Kind {
	case ir.TypeUnit, ir.TypeNever, ir.TypeBool, ir.TypeInt8, ir.TypeUInt8:
		return 1, 1, true
	case ir.TypeInt16, ir.TypeUInt16:
		return 2, 2, true
	case ir.TypeInt32, ir.TypeUInt32:
		return 4, 4, true
	case ir.TypeInt64, ir.TypeUInt64, ir.TypeFixed, ir.TypeFloat64, ir.TypeTimestamp, ir.TypeDuration:
		return 8, 8, true
	case ir.TypeUtf8, ir.TypeBytes:
		// Zero-copy {const ptr; size_t len} view on 64-bit LP64.
		return 16, 8, true
	case ir.TypeTuple:
		if len(rt.Elems) == 0 {
			return 1, 1, true
		}
	}
	if ti, ok := e.typeByKey[e.canonicalTypeKey(rt)]; ok {
		return ti.sizeBytes, ti.alignBytes, true
	}
	return 0, 0, false
}

func (e *emitter) checkStaticSize(size uint64, ok bool, sp ir.Span, what string) {
	if !ok || size > maxStaticStructBytes {
		e.reject(sp, "target c99 static buffer %s exceeds maximum %d bytes (1 MiB)", what, maxStaticStructBytes)
	}
}

func (e *emitter) structLayout(types []*ir.Type) (uint64, uint64, bool) {
	if len(types) == 0 {
		return 1, 1, true
	}
	var off uint64
	var maxAlign uint64 = 1
	for _, t := range types {
		sz, al, ok := e.layoutOf(t)
		if !ok {
			return 0, 0, false
		}
		if al > maxAlign {
			maxAlign = al
		}
		off, ok = alignUp64(off, al)
		if !ok {
			return 0, 0, false
		}
		var carry uint64
		off, carry = bits.Add64(off, sz, 0)
		if carry != 0 || off > maxStaticStructBytes {
			return 0, 0, false
		}
	}
	total, ok := alignUp64(off, maxAlign)
	return total, maxAlign, ok && total <= maxStaticStructBytes
}

func (e *emitter) resolveAlias(t *ir.Type) *ir.Type {
	if t == nil {
		return nil
	}
	seen := make(map[string]bool)
	cur := t
	for cur != nil && cur.Kind == ir.TypeNamed {
		if seen[cur.Name] {
			return cur
		}
		seen[cur.Name] = true
		td := e.prog.LookupType(cur.Name)
		if td == nil || td.Body == nil || td.Opaque || len(td.Params) > 0 {
			return cur
		}
		if td.Body.Kind == ir.TypeRecord || td.Body.Kind == ir.TypeChoice {
			return td.Body
		}
		cur = td.Body
	}
	return cur
}

func (e *emitter) nominalNameFor(rt *ir.Type) string {
	if rt == nil {
		return ""
	}
	if nm := e.namedBodies[rt]; nm != "" {
		return nm
	}
	if rt.Name != "" && e.namedTypes[rt.Name] != "" {
		return rt.Name
	}
	return ""
}

func (e *emitter) canonicalTypeKey(t *ir.Type) string {
	rt := e.resolveAlias(t)
	if rt == nil {
		return "Unit"
	}
	switch rt.Kind {
	case ir.TypeUnit, ir.TypeNever, ir.TypeBool,
		ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64:
		return string(rt.Kind)
	case ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration:
		return "Int64"
	case ir.TypeFloat64:
		return "Float64"
	case ir.TypeUtf8:
		return "Utf8"
	case ir.TypeBytes:
		return "Bytes"
	case ir.TypeSeq:
		return fmt.Sprintf("Seq[%s,%d]", e.canonicalTypeKey(rt.Elem), rt.Max)
	case ir.TypeOption:
		return "Option[" + e.canonicalTypeKey(rt.Elem) + "]"
	case ir.TypeResult:
		return "Result[" + e.canonicalTypeKey(rt.Elem) + "," + e.canonicalTypeKey(rt.Err) + "]"
	case ir.TypeTuple:
		if len(rt.Elems) == 0 {
			return "Unit"
		}
		parts := make([]string, len(rt.Elems))
		for i, el := range rt.Elems {
			parts[i] = e.canonicalTypeKey(el)
		}
		return "Tuple[" + strings.Join(parts, ",") + "]"
	case ir.TypeRecord:
		if nm := e.nominalNameFor(rt); nm != "" {
			return "NamedRecord:" + nm
		}
		parts := make([]string, len(rt.Fields))
		for i, f := range rt.Fields {
			parts[i] = f.Name + ":" + e.canonicalTypeKey(f.Type)
		}
		return "Record{" + strings.Join(parts, ",") + "}"
	case ir.TypeChoice:
		if nm := e.nominalNameFor(rt); nm != "" {
			return "NamedChoice:" + nm
		}
		parts := make([]string, len(rt.Variants))
		for i, v := range rt.Variants {
			fparts := make([]string, len(v.Fields))
			for j, f := range v.Fields {
				fparts[j] = f.Name + ":" + e.canonicalTypeKey(f.Type)
			}
			parts[i] = fmt.Sprintf("%s#%d(%s)", v.Name, variantTag(v, i), strings.Join(fparts, ","))
		}
		return "Choice{" + strings.Join(parts, "|") + "}"
	default:
		return string(rt.Kind)
	}
}

func variantTag(v ir.VariantDecl, idx int) uint32 {
	if v.Tag != 0 {
		return v.Tag
	}
	return uint32(idx + 1)
}

func isNullaryChoice(rt *ir.Type) bool {
	if rt == nil || rt.Kind != ir.TypeChoice || len(rt.Variants) == 0 {
		return false
	}
	for _, v := range rt.Variants {
		if len(v.Fields) > 0 {
			return false
		}
	}
	return true
}

func (e *emitter) isUnitType(t *ir.Type) bool {
	rt := e.resolveAlias(t)
	return rt == nil || rt.Kind == ir.TypeUnit || rt.Kind == ir.TypeNever || (rt.Kind == ir.TypeTuple && len(rt.Elems) == 0)
}

func (e *emitter) isScalarC(t *ir.Type) bool {
	rt := e.resolveAlias(t)
	if rt == nil {
		return true
	}
	switch rt.Kind {
	case ir.TypeUnit, ir.TypeNever, ir.TypeBool,
		ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeFixed, ir.TypeFloat64, ir.TypeTimestamp, ir.TypeDuration:
		return true
	case ir.TypeChoice:
		return isNullaryChoice(rt)
	default:
		return false
	}
}

func (e *emitter) registerType(t *ir.Type, sp ir.Span) *cTypeInfo {
	return e.registerTypeDepth(t, sp, 0)
}

func (e *emitter) registerTypeDepth(t *ir.Type, sp ir.Span, depth int) *cTypeInfo {
	if t == nil {
		return nil
	}
	if !t.Span.IsZero() {
		sp = t.Span
	}
	if depth > 64 {
		e.reject(sp, "target c99 exceeded maximum type nesting depth")
		return nil
	}
	rt := e.resolveAlias(t)
	if rt == nil {
		return nil
	}
	switch rt.Kind {
	case ir.TypeUnit, ir.TypeNever, ir.TypeBool,
		ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeFixed, ir.TypeFloat64, ir.TypeTimestamp, ir.TypeDuration:
		return nil
	case ir.TypeUtf8:
		e.needStr = true
		e.needUTF8 = true
		return nil
	case ir.TypeBytes:
		e.needBytes = true
		return nil
	case ir.TypeNamed:
		e.reject(sp, "target c99 cannot resolve named/opaque type %q", rt.Name)
		return nil
	case ir.TypeSeq:
		if rt.Max > maxStaticStructBytes {
			e.reject(sp, "target c99 static buffer Seq<%s, %d, %d> exceeds maximum %d bytes (1 MiB)", e.canonicalTypeKey(rt.Elem), rt.Min, rt.Max, maxStaticStructBytes)
			return nil
		}
		if rt.Elem == nil {
			e.reject(sp, "Seq type missing element type")
			return nil
		}
		key := e.canonicalTypeKey(rt)
		if existing, ok := e.typeByKey[key]; ok {
			return existing
		}
		e.registerTypeDepth(rt.Elem, sp, depth+1)
		arrCap := rt.Max
		if arrCap == 0 {
			arrCap = 1
		}
		elemSz, elemAl, ok := e.layoutOf(rt.Elem)
		if !ok {
			return nil
		}
		stride, aok := alignUp64(elemSz, elemAl)
		if stride == 0 {
			stride = 1
		}
		hi, arrBytes := bits.Mul64(stride, arrCap)
		al := elemAl
		if al < 8 {
			al = 8
		}
		off, ook := alignUp64(8, elemAl)
		tot, carry := bits.Add64(off, arrBytes, 0)
		tot, tok := alignUp64(tot, al)
		sizeOK := aok && ook && tok && hi == 0 && carry == 0
		if !sizeOK || tot > maxStaticStructBytes {
			e.checkStaticSize(tot, sizeOK, sp, key)
			return nil
		}
		cName := e.reserveGlobal(fmt.Sprintf("%s_seq_%d", e.prefix, len(e.typeOrder)+1), key)
		elemC := e.cType(rt.Elem)
		decl := fmt.Sprintf("typedef struct %s {\n    size_t len;\n    %s data[%d];\n} %s;\n", cName, elemC, arrCap, cName)
		ti := &cTypeInfo{key: key, cName: cName, decl: decl, kind: ir.TypeSeq, seqCap: rt.Max, sizeBytes: tot, alignBytes: al}
		e.typeByKey[key] = ti
		e.typeOrder = append(e.typeOrder, ti)
		return ti
	case ir.TypeOption:
		if rt.Elem == nil {
			e.reject(sp, "Option type missing element type")
			return nil
		}
		key := e.canonicalTypeKey(rt)
		if existing, ok := e.typeByKey[key]; ok {
			return existing
		}
		e.registerTypeDepth(rt.Elem, sp, depth+1)
		sz, al, ok := e.structLayout([]*ir.Type{ir.TBool(), rt.Elem})
		if !ok {
			if !e.diags.HasErrors() {
				e.checkStaticSize(sz, false, sp, key)
			}
			return nil
		}
		cName := e.reserveGlobal(fmt.Sprintf("%s_opt_%d", e.prefix, len(e.typeOrder)+1), key)
		elemC := e.cType(rt.Elem)
		decl := fmt.Sprintf("typedef struct %s {\n    bool is_some;\n    %s value;\n} %s;\n", cName, elemC, cName)
		ti := &cTypeInfo{key: key, cName: cName, decl: decl, kind: ir.TypeOption, sizeBytes: sz, alignBytes: al}
		e.typeByKey[key] = ti
		e.typeOrder = append(e.typeOrder, ti)
		return ti
	case ir.TypeResult:
		if rt.Elem == nil || rt.Err == nil {
			e.reject(sp, "Result type missing Ok or Err type")
			return nil
		}
		key := e.canonicalTypeKey(rt)
		if existing, ok := e.typeByKey[key]; ok {
			return existing
		}
		e.registerTypeDepth(rt.Elem, sp, depth+1)
		e.registerTypeDepth(rt.Err, sp, depth+1)
		okSz, okAl, ok1 := e.layoutOf(rt.Elem)
		errSz, errAl, ok2 := e.layoutOf(rt.Err)
		if !ok1 || !ok2 {
			return nil
		}
		uSz, uAl := okSz, okAl
		if errSz > uSz {
			uSz = errSz
		}
		if errAl > uAl {
			uAl = errAl
		}
		off, ook := alignUp64(1, uAl)
		tot, carry := bits.Add64(off, uSz, 0)
		tot, tok := alignUp64(tot, uAl)
		if !ook || !tok || carry != 0 || tot > maxStaticStructBytes {
			e.checkStaticSize(tot, false, sp, key)
			return nil
		}
		cName := e.reserveGlobal(fmt.Sprintf("%s_res_%d", e.prefix, len(e.typeOrder)+1), key)
		okC := e.cType(rt.Elem)
		errC := e.cType(rt.Err)
		decl := fmt.Sprintf("typedef struct %s {\n    bool is_ok;\n    union {\n        %s ok;\n        %s err;\n    } data;\n} %s;\n", cName, okC, errC, cName)
		ti := &cTypeInfo{key: key, cName: cName, decl: decl, kind: ir.TypeResult, sizeBytes: tot, alignBytes: uAl}
		e.typeByKey[key] = ti
		e.typeOrder = append(e.typeOrder, ti)
		return ti
	case ir.TypeTuple:
		if len(rt.Elems) == 0 {
			return nil
		}
		key := e.canonicalTypeKey(rt)
		if existing, ok := e.typeByKey[key]; ok {
			return existing
		}
		for _, el := range rt.Elems {
			e.registerTypeDepth(el, sp, depth+1)
		}
		sz, al, ok := e.structLayout(rt.Elems)
		if !ok {
			if !e.diags.HasErrors() {
				e.checkStaticSize(sz, false, sp, key)
			}
			return nil
		}
		cName := e.reserveGlobal(fmt.Sprintf("%s_tup_%d", e.prefix, len(e.typeOrder)+1), key)
		var b strings.Builder
		fmt.Fprintf(&b, "typedef struct %s {\n", cName)
		for i, el := range rt.Elems {
			fmt.Fprintf(&b, "    %s f%d;\n", e.cType(el), i)
		}
		fmt.Fprintf(&b, "} %s;\n", cName)
		ti := &cTypeInfo{key: key, cName: cName, decl: b.String(), kind: ir.TypeTuple, sizeBytes: sz, alignBytes: al}
		e.typeByKey[key] = ti
		e.typeOrder = append(e.typeOrder, ti)
		return ti
	case ir.TypeRecord:
		key := e.canonicalTypeKey(rt)
		if existing, ok := e.typeByKey[key]; ok {
			return existing
		}
		fieldTypes := make([]*ir.Type, len(rt.Fields))
		for i, f := range rt.Fields {
			e.registerTypeDepth(f.Type, f.Span, depth+1)
			fieldTypes[i] = f.Type
		}
		sz, al, ok := e.structLayout(fieldTypes)
		if !ok {
			if !e.diags.HasErrors() {
				e.checkStaticSize(sz, false, sp, key)
			}
			return nil
		}
		var cName string
		if nm := e.nominalNameFor(rt); nm != "" {
			cName = e.namedTypes[nm]
		} else {
			cName = e.reserveGlobal(fmt.Sprintf("%s_rec_%d", e.prefix, len(e.typeOrder)+1), key)
		}
		fNames := make(map[string]string, len(rt.Fields))
		used := make(map[string]bool, len(rt.Fields))
		var b strings.Builder
		fmt.Fprintf(&b, "typedef struct %s {\n", cName)
		if len(rt.Fields) == 0 {
			b.WriteString("    uint8_t unit_val;\n")
		} else {
			for _, f := range rt.Fields {
				cf := cFieldIdent(f.Name, used)
				fNames[f.Name] = cf
				fmt.Fprintf(&b, "    %s %s;\n", e.cType(f.Type), cf)
			}
		}
		fmt.Fprintf(&b, "} %s;\n", cName)
		ti := &cTypeInfo{key: key, cName: cName, decl: b.String(), kind: ir.TypeRecord, fieldNames: fNames, sizeBytes: sz, alignBytes: al}
		e.typeByKey[key] = ti
		e.typeOrder = append(e.typeOrder, ti)
		return ti
	case ir.TypeChoice:
		if len(rt.Variants) == 0 {
			e.reject(sp, "target c99 does not support uninhabited choice %q", rt.Name)
			return nil
		}
		key := e.canonicalTypeKey(rt)
		if existing, ok := e.typeByKey[key]; ok {
			return existing
		}
		for _, v := range rt.Variants {
			for _, f := range v.Fields {
				e.registerTypeDepth(f.Type, f.Span, depth+1)
			}
		}
		var cName string
		if nm := e.nominalNameFor(rt); nm != "" {
			cName = e.namedTypes[nm]
		} else {
			cName = e.reserveGlobal(fmt.Sprintf("%s_choice_%d", e.prefix, len(e.typeOrder)+1), key)
		}
		nullary := isNullaryChoice(rt)
		var chSz, chAl uint64 = 4, 4
		if !nullary {
			var maxVSz, maxVAl uint64 = 1, 1
			for _, v := range rt.Variants {
				if len(v.Fields) == 0 {
					continue
				}
				vts := make([]*ir.Type, len(v.Fields))
				for i, f := range v.Fields {
					vts[i] = f.Type
				}
				vsz, val, ok := e.structLayout(vts)
				if !ok {
					if !e.diags.HasErrors() {
						e.checkStaticSize(vsz, false, sp, key+"."+v.Name)
					}
					return nil
				}
				if vsz > maxVSz {
					maxVSz = vsz
				}
				if val > maxVAl {
					maxVAl = val
				}
			}
			al := maxVAl
			if al < 4 {
				al = 4
			}
			off, ook := alignUp64(4, maxVAl)
			tot, carry := bits.Add64(off, maxVSz, 0)
			tot, tok := alignUp64(tot, al)
			if !ook || !tok || carry != 0 || tot > maxStaticStructBytes {
				e.checkStaticSize(tot, false, sp, key)
				return nil
			}
			chSz, chAl = tot, al
		}
		variants := make(map[string]*cVariantInfo, len(rt.Variants))
		vOrder := make([]*cVariantInfo, 0, len(rt.Variants))
		usedUnion := make(map[string]bool)
		tagEnum := cName
		if !nullary {
			tagEnum = e.reserveGlobal(cName+"_tag", key+":tag")
		}
		invalidTag := e.reserveGlobal(cName+"_INVALID", key+":invalid")
		var b strings.Builder
		fmt.Fprintf(&b, "typedef enum %s {\n    %s = 0", tagEnum, invalidTag)
		for i, v := range rt.Variants {
			tv := variantTag(v, i)
			cTag := e.reserveGlobal(cName+"_"+sanitizeFrag(v.Name), key+":var:"+v.Name)
			fmt.Fprintf(&b, ",\n    %s = %d", cTag, tv)
			vi := &cVariantInfo{
				irName: v.Name,
				cTag:   cTag,
				tagVal: tv,
				fields: v.Fields,
			}
			if len(v.Fields) > 0 {
				vi.cUnionField = cFieldIdent(v.Name, usedUnion)
				vi.fieldNames = make(map[string]string, len(v.Fields))
				usedF := make(map[string]bool)
				for _, f := range v.Fields {
					vi.fieldNames[f.Name] = cFieldIdent(f.Name, usedF)
				}
			}
			variants[v.Name] = vi
			vOrder = append(vOrder, vi)
		}
		fmt.Fprintf(&b, "\n} %s;\n", tagEnum)
		if !nullary {
			fmt.Fprintf(&b, "typedef struct %s {\n    %s tag;\n    union {\n", cName, tagEnum)
			for _, vi := range vOrder {
				if len(vi.fields) == 0 {
					continue
				}
				b.WriteString("        struct {\n")
				for _, f := range vi.fields {
					fmt.Fprintf(&b, "            %s %s;\n", e.cType(f.Type), vi.fieldNames[f.Name])
				}
				fmt.Fprintf(&b, "        } %s;\n", vi.cUnionField)
			}
			fmt.Fprintf(&b, "    } data;\n} %s;\n", cName)
		}
		ti := &cTypeInfo{
			key:           key,
			cName:         cName,
			decl:          b.String(),
			kind:          ir.TypeChoice,
			nullaryChoice: nullary,
			variants:      variants,
			variantOrder:  vOrder,
			sizeBytes:     chSz,
			alignBytes:    chAl,
		}
		e.typeByKey[key] = ti
		e.typeOrder = append(e.typeOrder, ti)
		return ti
	default:
		e.reject(sp, "target c99 does not support type %s", rt.Kind)
		return nil
	}
}

func (e *emitter) cType(t *ir.Type) string {
	rt := e.resolveAlias(t)
	if rt == nil {
		return "uint8_t"
	}
	switch rt.Kind {
	case ir.TypeUnit, ir.TypeNever:
		return "uint8_t"
	case ir.TypeBool:
		return "bool"
	case ir.TypeInt8:
		return "int8_t"
	case ir.TypeInt16:
		return "int16_t"
	case ir.TypeInt32:
		return "int32_t"
	case ir.TypeInt64, ir.TypeFixed, ir.TypeTimestamp, ir.TypeDuration:
		return "int64_t"
	case ir.TypeUInt8:
		return "uint8_t"
	case ir.TypeUInt16:
		return "uint16_t"
	case ir.TypeUInt32:
		return "uint32_t"
	case ir.TypeUInt64:
		return "uint64_t"
	case ir.TypeFloat64:
		return "double"
	case ir.TypeUtf8:
		e.needStr = true
		return e.strTypeName()
	case ir.TypeBytes:
		e.needBytes = true
		return e.bytesTypeName()
	default:
		if ti := e.registerType(rt, rt.Span); ti != nil {
			return ti.cName
		}
		return "uint8_t"
	}
}

func (e *emitter) cZeroInit(varName string, t *ir.Type, indent string, out *bytes.Buffer) {
	rt := e.resolveAlias(t)
	if rt == nil {
		fmt.Fprintf(out, "%s%s = 0;\n", indent, varName)
		return
	}
	if rt.Kind == ir.TypeBool {
		fmt.Fprintf(out, "%s%s = false;\n", indent, varName)
		return
	}
	if rt.Kind == ir.TypeFloat64 {
		fmt.Fprintf(out, "%s%s = 0.0;\n", indent, varName)
		return
	}
	if e.isScalarC(rt) {
		fmt.Fprintf(out, "%s%s = (%s)0;\n", indent, varName, e.cType(rt))
		return
	}
	fmt.Fprintf(out, "%smemset(&%s, 0, sizeof(%s));\n", indent, varName, varName)
}

func (e *emitter) floatPolicyOf(t *ir.Type) (int, int) {
	fp := e.prog.Profile.Float64
	if fp.NaN == "" {
		fp.NaN = ir.NaNReject
	}
	if fp.Inf == "" {
		fp.Inf = ir.InfReject
	}
	if rt := e.resolveAlias(t); rt != nil && rt.Kind == ir.TypeFloat64 && rt.Float != nil {
		if rt.Float.NaN != "" {
			fp.NaN = rt.Float.NaN
		}
		if rt.Float.Inf != "" {
			fp.Inf = rt.Float.Inf
		}
	}
	nanPol := 0
	switch fp.NaN {
	case ir.NaNCanonical:
		nanPol = 1
	case ir.NaNAllow:
		nanPol = 2
	}
	infPol := 0
	if fp.Inf == ir.InfAllow {
		infPol = 1
	}
	return nanPol, infPol
}

func signedBounds(k ir.TypeKind) (int64, int64, int) {
	switch k {
	case ir.TypeInt8:
		return math.MinInt8, math.MaxInt8, 8
	case ir.TypeInt16:
		return math.MinInt16, math.MaxInt16, 16
	case ir.TypeInt32:
		return math.MinInt32, math.MaxInt32, 32
	default:
		return math.MinInt64, math.MaxInt64, 64
	}
}

func unsignedBounds(k ir.TypeKind) (uint64, int) {
	switch k {
	case ir.TypeUInt8:
		return math.MaxUint8, 8
	case ir.TypeUInt16:
		return math.MaxUint16, 16
	case ir.TypeUInt32:
		return math.MaxUint32, 32
	default:
		return math.MaxUint64, 64
	}
}

func fixedBounds(precision uint8) (int64, int64) {
	if precision > 0 && precision < 19 {
		var p int64 = 1
		for i := uint8(0); i < precision; i++ {
			p *= 10
		}
		lim := p - 1
		return -lim, lim
	}
	return math.MinInt64, math.MaxInt64
}

func overflowCode(p ir.OverflowPolicy) int {
	switch p {
	case ir.OverflowSaturating:
		return 1
	case ir.OverflowExact:
		return 2
	default:
		return 0
	}
}

func roundingCode(r ir.RoundingMode) int {
	switch r {
	case ir.RoundHalfUp:
		return 1
	case ir.RoundTrunc:
		return 2
	case ir.RoundFloor:
		return 3
	case ir.RoundCeil:
		return 4
	default:
		return 0
	}
}

func (e *emitter) validationKey(t *ir.Type) string {
	rt := e.resolveAlias(t)
	if rt == nil {
		return "none"
	}
	switch rt.Kind {
	case ir.TypeUnit, ir.TypeNever, ir.TypeBool,
		ir.TypeInt8, ir.TypeInt16, ir.TypeInt32, ir.TypeInt64,
		ir.TypeUInt8, ir.TypeUInt16, ir.TypeUInt32, ir.TypeUInt64,
		ir.TypeTimestamp, ir.TypeDuration:
		return "none"
	case ir.TypeFixed:
		if rt.Precision > 0 && rt.Precision < 19 {
			return fmt.Sprintf("Fixed:%d", rt.Precision)
		}
		return "none"
	case ir.TypeFloat64:
		np, ip := e.floatPolicyOf(rt)
		return fmt.Sprintf("Float64:%d:%d", np, ip)
	case ir.TypeUtf8:
		return fmt.Sprintf("Utf8:%d:%d", rt.Min, rt.Max)
	case ir.TypeBytes:
		return fmt.Sprintf("Bytes:%d:%d", rt.Min, rt.Max)
	case ir.TypeSeq:
		return fmt.Sprintf("Seq:%s:%d:%d:%s", e.canonicalTypeKey(rt), rt.Min, rt.Max, e.validationKey(rt.Elem))
	case ir.TypeOption:
		ek := e.validationKey(rt.Elem)
		if ek == "none" {
			return "none"
		}
		return fmt.Sprintf("Opt:%s:%s", e.canonicalTypeKey(rt), ek)
	case ir.TypeResult:
		okK, errK := e.validationKey(rt.Elem), e.validationKey(rt.Err)
		if okK == "none" && errK == "none" {
			return "none"
		}
		return fmt.Sprintf("Res:%s:%s:%s", e.canonicalTypeKey(rt), okK, errK)
	case ir.TypeTuple:
		any := false
		parts := make([]string, len(rt.Elems))
		for i, el := range rt.Elems {
			k := e.validationKey(el)
			if k != "none" {
				any = true
			}
			parts[i] = k
		}
		if !any {
			return "none"
		}
		return fmt.Sprintf("Tup:%s:%s", e.canonicalTypeKey(rt), strings.Join(parts, ","))
	case ir.TypeRecord:
		any := false
		parts := make([]string, len(rt.Fields))
		for i, f := range rt.Fields {
			k := e.validationKey(f.Type)
			if k != "none" {
				any = true
			}
			parts[i] = k
		}
		if !any {
			return "none"
		}
		return fmt.Sprintf("Rec:%s:%s", e.canonicalTypeKey(rt), strings.Join(parts, ","))
	case ir.TypeChoice:
		parts := make([]string, len(rt.Variants))
		for i, v := range rt.Variants {
			fp := make([]string, len(v.Fields))
			for j, f := range v.Fields {
				fp[j] = e.validationKey(f.Type)
			}
			parts[i] = strings.Join(fp, ",")
		}
		return fmt.Sprintf("Ch:%s:%s", e.canonicalTypeKey(rt), strings.Join(parts, "|"))
	default:
		return "none"
	}
}

// ensureValidate returns the name of a static helper `status fn(T *v)` or "" if no check needed.
func (e *emitter) ensureValidate(t *ir.Type) string {
	vk := e.validationKey(t)
	if vk == "none" {
		return ""
	}
	if fn, ok := e.valHelpers[vk]; ok {
		return fn
	}
	rt := e.resolveAlias(t)
	fn := fmt.Sprintf("f5_val_%d", e.allocID())
	e.valHelpers[vk] = fn
	ct := e.cType(rt)
	st := e.statusEnumName()
	okC := e.statusConst("OK")
	var b bytes.Buffer
	fmt.Fprintf(&b, "static inline %s %s(%s *v) {\n", st, fn, ct)
	switch rt.Kind {
	case ir.TypeFixed:
		lo, hi := fixedBounds(rt.Precision)
		fmt.Fprintf(&b, "    if (*v < %s || *v > %s) { return %s; }\n", cInt64Lit(lo), cInt64Lit(hi), e.statusConst("ERR_BOUNDS"))
	case ir.TypeFloat64:
		e.needFloat = true
		np, ip := e.floatPolicyOf(rt)
		fmt.Fprintf(&b, "    return f5_f64_check(*v, %d, %d, v);\n", np, ip)
		b.WriteString("}\n\n")
		e.valDefs.Write(b.Bytes())
		return fn
	case ir.TypeUtf8:
		e.needUTF8 = true
		fmt.Fprintf(&b, "    if (v->len > 0 && v->data == NULL) { return %s; }\n", e.statusConst("ERR_INVALID_INPUT"))
		if rt.Min > 0 {
			fmt.Fprintf(&b, "    if (v->len < (size_t)%s) { return %s; }\n", cUint64Lit(rt.Min), e.statusConst("ERR_BOUNDS"))
		}
		if rt.Max > 0 {
			fmt.Fprintf(&b, "    if (v->len > (size_t)%s) { return %s; }\n", cUint64Lit(rt.Max), e.statusConst("ERR_BOUNDS"))
		}
		fmt.Fprintf(&b, "    if (!f5_utf8_valid((const unsigned char *)v->data, v->len)) { return %s; }\n", e.statusConst("ERR_INVALID_UTF8"))
	case ir.TypeBytes:
		fmt.Fprintf(&b, "    if (v->len > 0 && v->data == NULL) { return %s; }\n", e.statusConst("ERR_INVALID_INPUT"))
		if rt.Min > 0 {
			fmt.Fprintf(&b, "    if (v->len < (size_t)%s) { return %s; }\n", cUint64Lit(rt.Min), e.statusConst("ERR_BOUNDS"))
		}
		if rt.Max > 0 {
			fmt.Fprintf(&b, "    if (v->len > (size_t)%s) { return %s; }\n", cUint64Lit(rt.Max), e.statusConst("ERR_BOUNDS"))
		}
	case ir.TypeSeq:
		if rt.Min > 0 {
			fmt.Fprintf(&b, "    if (v->len < (size_t)%s) { return %s; }\n", cUint64Lit(rt.Min), e.statusConst("ERR_BOUNDS"))
		}
		fmt.Fprintf(&b, "    if (v->len > (size_t)%s) { return %s; }\n", cUint64Lit(rt.Max), e.statusConst("ERR_BOUNDS"))
		if ef := e.ensureValidate(rt.Elem); ef != "" {
			fmt.Fprintf(&b, "    { size_t i; for (i = 0; i < v->len; i++) { %s s = %s(&v->data[i]); if (s != %s) { return s; } } }\n", st, ef, okC)
		}
	case ir.TypeOption:
		if ef := e.ensureValidate(rt.Elem); ef != "" {
			fmt.Fprintf(&b, "    if (v->is_some) { return %s(&v->value); }\n", ef)
		}
	case ir.TypeResult:
		okF := e.ensureValidate(rt.Elem)
		errF := e.ensureValidate(rt.Err)
		if okF != "" {
			fmt.Fprintf(&b, "    if (v->is_ok) { return %s(&v->data.ok); }\n", okF)
		}
		if errF != "" {
			fmt.Fprintf(&b, "    if (!v->is_ok) { return %s(&v->data.err); }\n", errF)
		}
	case ir.TypeTuple:
		for i, el := range rt.Elems {
			if ef := e.ensureValidate(el); ef != "" {
				fmt.Fprintf(&b, "    { %s s = %s(&v->f%d); if (s != %s) { return s; } }\n", st, ef, i, okC)
			}
		}
	case ir.TypeRecord:
		ti := e.registerType(rt, rt.Span)
		for _, f := range rt.Fields {
			if ef := e.ensureValidate(f.Type); ef != "" {
				fmt.Fprintf(&b, "    { %s s = %s(&v->%s); if (s != %s) { return s; } }\n", st, ef, ti.fieldNames[f.Name], okC)
			}
		}
	case ir.TypeChoice:
		ti := e.registerType(rt, rt.Span)
		if ti.nullaryChoice {
			b.WriteString("    switch (*v) {\n")
			for _, vi := range ti.variantOrder {
				fmt.Fprintf(&b, "    case %s: return %s;\n", vi.cTag, okC)
			}
			fmt.Fprintf(&b, "    default: return %s;\n    }\n", e.statusConst("ERR_INVALID_INPUT"))
			b.WriteString("}\n\n")
			e.valDefs.Write(b.Bytes())
			return fn
		}
		b.WriteString("    switch (v->tag) {\n")
		for _, vi := range ti.variantOrder {
			fmt.Fprintf(&b, "    case %s:\n", vi.cTag)
			for _, f := range vi.fields {
				if ef := e.ensureValidate(f.Type); ef != "" {
					fmt.Fprintf(&b, "        { %s s = %s(&v->data.%s.%s); if (s != %s) { return s; } }\n",
						st, ef, vi.cUnionField, vi.fieldNames[f.Name], okC)
				}
			}
			fmt.Fprintf(&b, "        return %s;\n", okC)
		}
		fmt.Fprintf(&b, "    default: return %s;\n    }\n", e.statusConst("ERR_INVALID_INPUT"))
		b.WriteString("}\n\n")
		e.valDefs.Write(b.Bytes())
		return fn
	}
	fmt.Fprintf(&b, "    return %s;\n}\n\n", okC)
	e.valDefs.Write(b.Bytes())
	return fn
}

func (e *emitter) ensureCompare(t *ir.Type) string {
	rt := e.resolveAlias(t)
	key := e.canonicalTypeKey(rt)
	if rt != nil && rt.Kind == ir.TypeFloat64 {
		np, _ := e.floatPolicyOf(rt)
		key = fmt.Sprintf("Float64:%d", np)
	}
	if fn, ok := e.cmpHelpers[key]; ok {
		return fn
	}
	fn := fmt.Sprintf("f5_cmp_%d", e.allocID())
	e.cmpHelpers[key] = fn
	ct := e.cType(rt)
	st := e.statusEnumName()
	okC := e.statusConst("OK")
	var b bytes.Buffer
	fmt.Fprintf(&b, "static inline %s %s(%s a, %s b, int *out) {\n", st, fn, ct, ct)
	switch {
	case rt == nil || e.isUnitType(rt):
		fmt.Fprintf(&b, "    (void)a; (void)b; *out = 0; return %s;\n", okC)
	case rt.Kind == ir.TypeBool:
		fmt.Fprintf(&b, "    int ia = a ? 1 : 0; int ib = b ? 1 : 0;\n    *out = (ia < ib) ? -1 : ((ia > ib) ? 1 : 0);\n    return %s;\n", okC)
	case rt.Kind == ir.TypeFloat64:
		e.needFloat = true
		np, _ := e.floatPolicyOf(rt)
		fmt.Fprintf(&b, "    return f5_f64_cmp(a, b, %d, %d, out);\n", np, np)
	case e.isScalarC(rt):
		fmt.Fprintf(&b, "    *out = (a < b) ? -1 : ((a > b) ? 1 : 0);\n    return %s;\n", okC)
	case rt.Kind == ir.TypeUtf8, rt.Kind == ir.TypeBytes:
		fmt.Fprintf(&b, "    *out = f5_mem_cmp(a.data, a.len, b.data, b.len);\n    return %s;\n", okC)
	case rt.Kind == ir.TypeSeq:
		ef := e.ensureCompare(rt.Elem)
		fmt.Fprintf(&b, "    size_t n = (a.len < b.len) ? a.len : b.len;\n    size_t i;\n")
		fmt.Fprintf(&b, "    for (i = 0; i < n; i++) { int c = 0; %s s = %s(a.data[i], b.data[i], &c); if (s != %s) { return s; } if (c != 0) { *out = c; return %s; } }\n", st, ef, okC, okC)
		fmt.Fprintf(&b, "    *out = (a.len < b.len) ? -1 : ((a.len > b.len) ? 1 : 0);\n    return %s;\n", okC)
	case rt.Kind == ir.TypeOption:
		ef := e.ensureCompare(rt.Elem)
		fmt.Fprintf(&b, "    if (!a.is_some && !b.is_some) { *out = 0; return %s; }\n", okC)
		fmt.Fprintf(&b, "    if (!a.is_some) { *out = -1; return %s; }\n", okC)
		fmt.Fprintf(&b, "    if (!b.is_some) { *out = 1; return %s; }\n", okC)
		fmt.Fprintf(&b, "    return %s(a.value, b.value, out);\n", ef)
	case rt.Kind == ir.TypeResult:
		okF := e.ensureCompare(rt.Elem)
		errF := e.ensureCompare(rt.Err)
		fmt.Fprintf(&b, "    if (a.is_ok != b.is_ok) { *out = a.is_ok ? -1 : 1; return %s; }\n", okC)
		fmt.Fprintf(&b, "    if (a.is_ok) { return %s(a.data.ok, b.data.ok, out); }\n", okF)
		fmt.Fprintf(&b, "    return %s(a.data.err, b.data.err, out);\n", errF)
	case rt.Kind == ir.TypeTuple:
		for i, el := range rt.Elems {
			ef := e.ensureCompare(el)
			fmt.Fprintf(&b, "    { int c = 0; %s s = %s(a.f%d, b.f%d, &c); if (s != %s) { return s; } if (c != 0) { *out = c; return %s; } }\n", st, ef, i, i, okC, okC)
		}
		fmt.Fprintf(&b, "    *out = 0; return %s;\n", okC)
	case rt.Kind == ir.TypeRecord:
		ti := e.registerType(rt, rt.Span)
		if len(rt.Fields) == 0 {
			fmt.Fprintf(&b, "    (void)a; (void)b;\n")
		}
		for _, f := range rt.Fields {
			ef := e.ensureCompare(f.Type)
			cf := ti.fieldNames[f.Name]
			fmt.Fprintf(&b, "    { int c = 0; %s s = %s(a.%s, b.%s, &c); if (s != %s) { return s; } if (c != 0) { *out = c; return %s; } }\n", st, ef, cf, cf, okC, okC)
		}
		fmt.Fprintf(&b, "    *out = 0; return %s;\n", okC)
	case rt.Kind == ir.TypeChoice:
		ti := e.registerType(rt, rt.Span)
		fmt.Fprintf(&b, "    if (a.tag != b.tag) { *out = (a.tag < b.tag) ? -1 : 1; return %s; }\n", okC)
		b.WriteString("    switch (a.tag) {\n")
		for _, vi := range ti.variantOrder {
			fmt.Fprintf(&b, "    case %s:\n", vi.cTag)
			for _, f := range vi.fields {
				ef := e.ensureCompare(f.Type)
				cf := vi.fieldNames[f.Name]
				fmt.Fprintf(&b, "        { int c = 0; %s s = %s(a.data.%s.%s, b.data.%s.%s, &c); if (s != %s) { return s; } if (c != 0) { *out = c; return %s; } }\n",
					st, ef, vi.cUnionField, cf, vi.cUnionField, cf, okC, okC)
			}
			fmt.Fprintf(&b, "        break;\n")
		}
		b.WriteString("    default: break;\n    }\n")
		fmt.Fprintf(&b, "    *out = 0; return %s;\n", okC)
	default:
		fmt.Fprintf(&b, "    (void)a; (void)b; *out = 0; return %s;\n", okC)
	}
	b.WriteString("}\n\n")
	e.cmpDefs.Write(b.Bytes())
	return fn
}

func (e *emitter) publicSignature(fn *ir.FuncDecl) string {
	var params []string
	for i, p := range fn.Params {
		params = append(params, fmt.Sprintf("%s p_%d_%s", e.cType(p.Type), i, sanitizeFrag(p.Name)))
	}
	if !e.isUnitType(fn.Return) {
		params = append(params, fmt.Sprintf("%s *out", e.cType(fn.Return)))
	}
	if len(params) == 0 {
		params = []string{"void"}
	}
	return fmt.Sprintf("%s %s(%s)", e.statusEnumName(), e.fnExport[fn.Name], strings.Join(params, ", "))
}

func (e *emitter) implSignature(fn *ir.FuncDecl) string {
	params := []string{"f5_ctx *ctx"}
	for i, p := range fn.Params {
		params = append(params, fmt.Sprintf("%s p_%d_%s", e.cType(p.Type), i, sanitizeFrag(p.Name)))
	}
	if !e.isUnitType(fn.Return) {
		params = append(params, fmt.Sprintf("%s *f5_out", e.cType(fn.Return)))
	}
	return fmt.Sprintf("%s %s(%s)", e.statusEnumName(), e.fnImpl[fn.Name], strings.Join(params, ", "))
}

func (e *emitter) emitPublicWrapper(out *bytes.Buffer, fn *ir.FuncDecl) {
	fmt.Fprintf(out, "%s {\n", e.publicSignature(fn))
	st := e.statusEnumName()
	okC := e.statusConst("OK")
	hasRet := !e.isUnitType(fn.Return)
	if hasRet {
		fmt.Fprintf(out, "    if (out == NULL) { return %s; }\n", e.statusConst("ERR_INVALID_INPUT"))
	}
	// Pre-evaluation boundary validation of all arguments before stepping.
	callArgs := []string{"&ctx"}
	for i, p := range fn.Params {
		pn := fmt.Sprintf("p_%d_%s", i, sanitizeFrag(p.Name))
		callArgs = append(callArgs, pn)
		if vf := e.ensureValidate(p.Type); vf != "" {
			fmt.Fprintf(out, "    { %s s = %s(&%s); if (s != %s) { return s; } }\n", st, vf, pn, okC)
		}
	}
	out.WriteString("    {\n")
	out.WriteString("        f5_ctx ctx;\n")
	out.WriteString("        ctx.steps = 0;\n")
	out.WriteString("        ctx.max_steps = F5_DEFAULT_MAX_STEPS;\n")
	out.WriteString("        ctx.depth = 0;\n")
	out.WriteString("        ctx.max_depth = F5_DEFAULT_MAX_DEPTH;\n")
	if hasRet {
		fmt.Fprintf(out, "        %s res;\n", e.cType(fn.Return))
		e.cZeroInit("res", fn.Return, "        ", out)
		callArgs = append(callArgs, "&res")
		fmt.Fprintf(out, "        %s s = %s(%s);\n", st, e.fnImpl[fn.Name], strings.Join(callArgs, ", "))
		fmt.Fprintf(out, "        if (s != %s) { return s; }\n", okC)
		if vf := e.ensureValidate(fn.Return); vf != "" {
			fmt.Fprintf(out, "        if (%s(&res) != %s) { return %s; }\n", vf, okC, e.statusConst("ERR_INVALID_OUTPUT"))
		}
		// Only make result visible in caller-owned *out after full validation succeeds.
		out.WriteString("        *out = res;\n")
		fmt.Fprintf(out, "        return %s;\n", okC)
	} else {
		fmt.Fprintf(out, "        return %s(%s);\n", e.fnImpl[fn.Name], strings.Join(callArgs, ", "))
	}
	out.WriteString("    }\n}\n\n")
}
