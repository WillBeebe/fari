package codegen

import (
	"fmt"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
)

const jsPacked1Runtime = `function bytesToNibbles(bytes) {
  if (!(bytes instanceof Uint8Array)) throw FariError.codec('bytesToNibbles requires Uint8Array');
  const out = new Uint16Array(bytes.byteLength * 2);
  for (let i = 0; i < bytes.byteLength; i++) {
    const b = bytes[i];
    out[2 * i] = (b >>> 4) & 0x0f;
    out[2 * i + 1] = b & 0x0f;
  }
  return out;
}

function nibblesToBytes(nibbles) {
  if (!(nibbles instanceof Uint16Array) && !Array.isArray(nibbles)) {
    throw FariError.codec('nibblesToBytes requires Uint16Array or number[]');
  }
  if ((nibbles.length & 1) !== 0) {
    throw FariError.codec('nibble carrier requires even symbol count');
  }
  const out = new Uint8Array(nibbles.length / 2);
  for (let i = 0; i < nibbles.length; i += 2) {
    const hi = nibbles[i];
    const lo = nibbles[i + 1];
    if (typeof hi !== 'number' || !Number.isSafeInteger(hi) || hi < 0 || hi > 15 ||
        typeof lo !== 'number' || !Number.isSafeInteger(lo) || lo < 0 || lo > 15) {
      throw FariError.codec('nibble symbol outside 0..15');
    }
    out[i / 2] = (hi << 4) | lo;
  }
  return out;
}

class _P1Writer {
  constructor() { this.buf = []; }
  u8(v) { this.buf.push(v & 0xff); }
  u16be(v) { this.buf.push((v >>> 8) & 0xff, v & 0xff); }
  u64be(v) {
    let x = typeof v === 'bigint' ? v : BigInt(v);
    if (x < 0n || x > _MAX_U64) throw FariError.range('u64 out of range');
    for (let shift = 56n; shift >= 0n; shift -= 8n) {
      this.buf.push(Number((x >> shift) & 0xffn));
    }
  }
  uvarint(v) {
    let x = typeof v === 'bigint' ? v : BigInt(v);
    if (x < 0n || x > _MAX_U64) throw FariError.codec('uvarint out of range');
    while (x >= 0x80n) {
      this.buf.push(Number((x & 0x7fn) | 0x80n));
      x >>= 7n;
    }
    this.buf.push(Number(x));
  }
  bytes(u8arr) {
    for (let i = 0; i < u8arr.byteLength; i++) this.buf.push(u8arr[i]);
  }
  finish() { return new Uint8Array(this.buf); }
}

class _P1Reader {
  constructor(bytes) {
    if (!(bytes instanceof Uint8Array)) throw FariError.codec('Packed1 decoder requires Uint8Array');
    this.bytes = bytes;
    this.pos = 0;
  }
  u8() {
    if (this.pos >= this.bytes.byteLength) throw FariError.codec('unexpected EOF');
    return this.bytes[this.pos++];
  }
  u16be() {
    if (this.pos + 2 > this.bytes.byteLength) throw FariError.codec('unexpected EOF');
    const v = (this.bytes[this.pos] << 8) | this.bytes[this.pos + 1];
    this.pos += 2;
    return v;
  }
  u64be() {
    if (this.pos + 8 > this.bytes.byteLength) throw FariError.codec('unexpected EOF');
    let x = 0n;
    for (let i = 0; i < 8; i++) {
      x = (x << 8n) | BigInt(this.bytes[this.pos++]);
    }
    return x;
  }
  uvarint() {
    let x = 0n;
    let shift = 0n;
    for (let i = 0; i < 10; i++) {
      const b = this.u8();
      if (i > 0 && b === 0) throw FariError.codec('non-canonical uvarint');
      if (i === 9 && b > 1) throw FariError.codec('uvarint overflows uint64');
      x |= BigInt(b & 0x7f) << shift;
      if ((b & 0x80) === 0) return x;
      shift += 7n;
    }
    throw FariError.codec('unterminated uvarint');
  }
  slice(n) {
    if (n < 0 || this.pos + n > this.bytes.byteLength) throw FariError.codec('unexpected EOF');
    const out = this.bytes.slice(this.pos, this.pos + n);
    this.pos += n;
    return out;
  }
  eof() {
    if (this.pos !== this.bytes.byteLength) throw FariError.codec('trailing bytes in Packed1 payload');
  }
}
`

func (e *jsLibEmitter) packed1ExportOrder() []string {
	plans := e.plan.Schema().Packed1Plans
	if len(plans) == 0 {
		return nil
	}
	keys := make([]string, 0, len(plans))
	for k := range plans {
		if _, isRec := e.records[k]; isRec {
			keys = append(keys, k)
		} else if _, isCh := e.choices[k]; isCh {
			keys = append(keys, k)
		}
	}
	sort.Strings(keys)
	return keys
}

func (e *jsLibEmitter) emitPacked1Codecs() {
	exp := e.exportPrefix()
	e.body.WriteString(jsPacked1Runtime)
	if e.opt.Format == JSFormatESM {
		e.body.WriteString("export { bytesToNibbles, nibblesToBytes };\n")
	}
	e.addExport("bytesToNibbles")
	e.addExport("nibblesToBytes")

	plans := e.plan.Schema().Packed1Plans
	keys := e.packed1ExportOrder()

	fmt.Fprintf(&e.body, "%sconst PACKED1_DIGESTS = Object.freeze(Object.assign(Object.create(null), {\n", exp)
	for _, k := range keys {
		pp := plans[k]
		if pp == nil {
			continue
		}
		fmt.Fprintf(&e.body, "  %s: Object.freeze({ bytes: %s, nibbles: %s }),\n",
			jsQuote(k), jsQuote(pp.Digests["bytes"]), jsQuote(pp.Digests["nibbles"]))
	}
	e.body.WriteString("}));\n\n")
	e.addExport("PACKED1_DIGESTS")

	for _, k := range keys {
		pp := plans[k]
		if pp == nil {
			continue
		}
		pn := jsPascalIdent(k)
		fmt.Fprintf(&e.body, "%sfunction encodePacked1%s(v) {\n", exp, pn)
		fmt.Fprintf(&e.body, "  v = validate%s(v, %s);\n", pn, jsQuote(k))
		e.body.WriteString("  const _w = new _P1Writer();\n")
		e.emitPacked1EncodeStmt("_w", pp, "v", "  ")
		e.body.WriteString("  return _w.finish();\n}\n")

		fmt.Fprintf(&e.body, "%sfunction decodePacked1%s(bytes) {\n", exp, pn)
		e.body.WriteString("  const _r = new _P1Reader(bytes);\n")
		valVar := e.emitPacked1DecodeStmt("_r", pp, "  ")
		e.body.WriteString("  _r.eof();\n")
		fmt.Fprintf(&e.body, "  return validate%s(%s, %s);\n}\n", pn, valVar, jsQuote(k))

		fmt.Fprintf(&e.body, "%sfunction encodePacked1Nibbles%s(v) { return bytesToNibbles(encodePacked1%s(v)); }\n", exp, pn, pn)
		fmt.Fprintf(&e.body, "%sfunction decodePacked1Nibbles%s(nibbles) { return decodePacked1%s(nibblesToBytes(nibbles)); }\n\n", exp, pn, pn)

		e.addExport("encodePacked1" + pn)
		e.addExport("decodePacked1" + pn)
		e.addExport("encodePacked1Nibbles" + pn)
		e.addExport("decodePacked1Nibbles" + pn)
	}
}

func (e *jsLibEmitter) emitPacked1EncodeStmt(w string, pp *spelling.Packed1Plan, valExpr, indent string) {
	if pp == nil {
		return
	}
	switch pp.Kind {
	case "unit":
		// 0 bytes
	case "bool":
		fmt.Fprintf(&e.body, "%s%s.u8(%s ? 1 : 0);\n", indent, w, valExpr)
	case "glyph":
		fmt.Fprintf(&e.body, "%s%s.u8(_checkSafeInt(%s, 0, %d));\n", indent, w, valExpr, pp.Alphabet-1)
	case "token":
		fmt.Fprintf(&e.body, "%s%s.u16be(_checkSafeInt(%s, 0, 65535));\n", indent, w, valExpr)
	case "quantity":
		fmt.Fprintf(&e.body, "%s%s.u64be(%s);\n", indent, w, valExpr)
	case "bytes":
		bv := e.freshTmp()
		if pp.BytesKind == spec.BytesRaw {
			fmt.Fprintf(&e.body, "%sconst %s = _copyBytes(%s, %d, %d);\n", indent, bv, valExpr, pp.MinBound, pp.MaxBound)
		} else {
			fmt.Fprintf(&e.body, "%sconst %s = _encodeUTF8(%s);\n", indent, bv, valExpr)
		}
		fmt.Fprintf(&e.body, "%s%s.uvarint(%s.byteLength);\n%s%s.bytes(%s);\n", indent, w, bv, indent, w, bv)
	case "vec", "seq":
		if !pp.FixedSeq {
			fmt.Fprintf(&e.body, "%s%s.uvarint(%s.length);\n", indent, w, valExpr)
		}
		iv := e.freshTmp()
		fmt.Fprintf(&e.body, "%sfor (let %s = 0; %s < %s.length; %s++) {\n", indent, iv, iv, valExpr, iv)
		e.emitPacked1EncodeStmt(w, pp.Elem, fmt.Sprintf("%s[%s]", valExpr, iv), indent+"  ")
		fmt.Fprintf(&e.body, "%s}\n", indent)
	case "tuple":
		for i, el := range pp.Elems {
			e.emitPacked1EncodeStmt(w, el, fmt.Sprintf("%s[%d]", valExpr, i), indent)
		}
	case "struct_record", "nominal_record":
		for _, f := range pp.Fields {
			e.emitPacked1EncodeStmt(w, f.Plan, fmt.Sprintf("%s[%s]", valExpr, jsQuote(f.Name)), indent)
		}
	case "option":
		fmt.Fprintf(&e.body, "%sif (%s.tag === 'None') { %s.u8(0); } else { %s.u8(1);\n", indent, valExpr, w, w)
		e.emitPacked1EncodeStmt(w, pp.Elem, valExpr+".value", indent+"  ")
		fmt.Fprintf(&e.body, "%s}\n", indent)
	case "result":
		fmt.Fprintf(&e.body, "%sif (%s.tag === 'Ok') { %s.u8(0);\n", indent, valExpr, w)
		e.emitPacked1EncodeStmt(w, pp.Ok, valExpr+".value", indent+"  ")
		fmt.Fprintf(&e.body, "%s} else { %s.u8(1);\n", indent, w)
		e.emitPacked1EncodeStmt(w, pp.Err, valExpr+".error", indent+"  ")
		fmt.Fprintf(&e.body, "%s}\n", indent)
	case "nominal_choice":
		fmt.Fprintf(&e.body, "%sswitch (%s.tag) {\n", indent, valExpr)
		for _, v := range pp.Variants {
			fmt.Fprintf(&e.body, "%s  case %s: {\n%s    %s.uvarint(%d);\n", indent, jsQuote(v.Name), indent, w, v.Tag)
			for _, f := range v.Fields {
				e.emitPacked1EncodeStmt(w, f.Plan, fmt.Sprintf("%s[%s]", valExpr, jsQuote(f.Name)), indent+"    ")
			}
			fmt.Fprintf(&e.body, "%s    break;\n%s  }\n", indent, indent)
		}
		fmt.Fprintf(&e.body, "%s  default: throw FariError.codec('unknown choice tag');\n%s}\n", indent, indent)
	}
}

func (e *jsLibEmitter) emitPacked1DecodeStmt(r string, pp *spelling.Packed1Plan, indent string) string {
	out := e.freshTmp()
	if pp == nil {
		fmt.Fprintf(&e.body, "%sconst %s = undefined;\n", indent, out)
		return out
	}
	switch pp.Kind {
	case "unit":
		fmt.Fprintf(&e.body, "%sconst %s = undefined;\n", indent, out)
	case "bool":
		bv := e.freshTmp()
		fmt.Fprintf(&e.body, "%sconst %s = %s.u8();\n%sif (%s !== 0 && %s !== 1) throw FariError.codec('invalid bool byte');\n%sconst %s = %s === 1;\n",
			indent, bv, r, indent, bv, bv, indent, out, bv)
	case "glyph":
		fmt.Fprintf(&e.body, "%sconst %s = _checkSafeInt(%s.u8(), 0, %d);\n", indent, out, r, pp.Alphabet-1)
	case "token":
		fmt.Fprintf(&e.body, "%sconst %s = %s.u16be();\n", indent, out, r)
	case "quantity":
		qv := e.freshTmp()
		fmt.Fprintf(&e.body, "%sconst %s = %s.u64be();\n", indent, qv, r)
		fmt.Fprintf(&e.body, "%sif (%s < %dn || %s > %dn) throw FariError.range('Packed1 quantity out of bounds');\n", indent, qv, pp.MinBound, qv, pp.MaxBound)
		if pp.MaxBound <= MaxSafeJSInt {
			fmt.Fprintf(&e.body, "%sconst %s = Number(%s);\n", indent, out, qv)
		} else {
			fmt.Fprintf(&e.body, "%sconst %s = %s;\n", indent, out, qv)
		}
	case "bytes":
		lb, lv, raw := e.freshTmp(), e.freshTmp(), e.freshTmp()
		fmt.Fprintf(&e.body, "%sconst %s = %s.uvarint();\n%sif (%s < %dn || %s > %dn || %s > BigInt(_MAX_SAFE_INT)) throw FariError.range('Packed1 bytes length out of bounds');\n%sconst %s = Number(%s);\n%sconst %s = %s.slice(%s);\n",
			indent, lb, r, indent, lb, pp.MinBound, lb, pp.MaxBound, lb, indent, lv, lb, indent, raw, r, lv)
		switch pp.BytesKind {
		case spec.BytesRaw:
			fmt.Fprintf(&e.body, "%sconst %s = %s;\n", indent, out, raw)
		case spec.BytesAscii:
			fmt.Fprintf(&e.body, "%sconst %s = _checkAscii(_decodeUTF8(%s), %d, %d);\n", indent, out, raw, pp.MinBound, pp.MaxBound)
		default:
			fmt.Fprintf(&e.body, "%sconst %s = _checkUtf8(_decodeUTF8(%s), %d, %d);\n", indent, out, raw, pp.MinBound, pp.MaxBound)
		}
	case "vec", "seq":
		lv, arr, iv := e.freshTmp(), e.freshTmp(), e.freshTmp()
		if pp.FixedSeq {
			fmt.Fprintf(&e.body, "%sconst %s = %d;\n", indent, lv, pp.MinBound)
		} else {
			lb := e.freshTmp()
			fmt.Fprintf(&e.body, "%sconst %s = %s.uvarint();\n%sif (%s < %dn || %s > %dn || %s > BigInt(_MAX_SAFE_INT)) throw FariError.range('Packed1 seq length out of bounds');\n%sconst %s = Number(%s);\n",
				indent, lb, r, indent, lb, pp.MinBound, lb, pp.MaxBound, lb, indent, lv, lb)
		}
		fmt.Fprintf(&e.body, "%sconst %s = [];\n%sfor (let %s = 0; %s < %s; %s++) {\n", indent, arr, indent, iv, iv, lv, iv)
		ev := e.emitPacked1DecodeStmt(r, pp.Elem, indent+"  ")
		fmt.Fprintf(&e.body, "%s  %s.push(%s);\n%s}\n%sconst %s = Object.freeze(%s);\n", indent, arr, ev, indent, indent, out, arr)
	case "tuple":
		els := make([]string, len(pp.Elems))
		for i, el := range pp.Elems {
			els[i] = e.emitPacked1DecodeStmt(r, el, indent)
		}
		fmt.Fprintf(&e.body, "%sconst %s = Object.freeze([%s]);\n", indent, out, strings.Join(els, ", "))
	case "struct_record", "nominal_record":
		assigns := make([]string, len(pp.Fields))
		for i, f := range pp.Fields {
			fv := e.emitPacked1DecodeStmt(r, f.Plan, indent)
			assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), fv)
		}
		fmt.Fprintf(&e.body, "%sconst %s = Object.freeze({ %s });\n", indent, out, strings.Join(assigns, ", "))
	case "option":
		tv := e.freshTmp()
		fmt.Fprintf(&e.body, "%sconst %s = %s.u8();\n%slet %s;\n%sif (%s === 0) { %s = None; } else if (%s === 1) {\n", indent, tv, r, indent, out, indent, tv, out, tv)
		ev := e.emitPacked1DecodeStmt(r, pp.Elem, indent+"  ")
		fmt.Fprintf(&e.body, "%s  %s = Some(%s);\n%s} else { throw FariError.codec('invalid Option tag'); }\n", indent, out, ev, indent)
	case "result":
		tv := e.freshTmp()
		fmt.Fprintf(&e.body, "%sconst %s = %s.u8();\n%slet %s;\n%sif (%s === 0) {\n", indent, tv, r, indent, out, indent, tv)
		ov := e.emitPacked1DecodeStmt(r, pp.Ok, indent+"  ")
		fmt.Fprintf(&e.body, "%s  %s = Ok(%s);\n%s} else if (%s === 1) {\n", indent, out, ov, indent, tv)
		ev := e.emitPacked1DecodeStmt(r, pp.Err, indent+"  ")
		fmt.Fprintf(&e.body, "%s  %s = Err(%s);\n%s} else { throw FariError.codec('invalid Result tag'); }\n", indent, out, ev, indent)
	case "nominal_choice":
		tv := e.freshTmp()
		fmt.Fprintf(&e.body, "%sconst %s = %s.uvarint();\n%slet %s;\n%sswitch (%s) {\n", indent, tv, r, indent, out, indent, tv)
		for _, v := range pp.Variants {
			fmt.Fprintf(&e.body, "%s  case %dn: {\n", indent, v.Tag)
			if len(v.Fields) == 0 {
				fmt.Fprintf(&e.body, "%s    %s = Object.freeze({ tag: %s });\n", indent, out, jsQuote(v.Name))
			} else {
				assigns := make([]string, len(v.Fields))
				for i, f := range v.Fields {
					fv := e.emitPacked1DecodeStmt(r, f.Plan, indent+"    ")
					assigns[i] = fmt.Sprintf("%s: %s", jsQuote(f.Name), fv)
				}
				fmt.Fprintf(&e.body, "%s    %s = Object.freeze({ tag: %s, %s });\n", indent, out, jsQuote(v.Name), strings.Join(assigns, ", "))
			}
			fmt.Fprintf(&e.body, "%s    break;\n%s  }\n", indent, indent)
		}
		fmt.Fprintf(&e.body, "%s  default: throw FariError.codec('unknown Packed1 choice tag');\n%s}\n", indent, indent)
	default:
		fmt.Fprintf(&e.body, "%sconst %s = undefined;\n", indent, out)
	}
	return out
}
