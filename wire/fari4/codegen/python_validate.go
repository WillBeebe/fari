package codegen

import (
	"bytes"
	"fmt"
	"math"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

// emitPythonErrorAndJSONRuntime writes the stdlib-only Fari error hierarchy,
// strict validation primitives (respecting TargetCaps.BoolIsInt), strict JSON
// parser (object_pairs_hook=_unique_keys, rejecting NaN/Infinity/bool-as-int/
// unpaired surrogates/byte budgets/depth limits), canonical_json, and sha256_hex.
func emitPythonErrorAndJSONRuntime(buf *bytes.Buffer, lineSpec *LineSpec) {
	minLine := uint64(0)
	maxLine := uint64(1024)
	forbid := []uint8{0x00, 0x0a, 0x0d}
	if lineSpec != nil {
		minLine = lineSpec.MinBytes
		maxLine = lineSpec.MaxBytes
		if len(lineSpec.ForbidBytes) > 0 {
			forbid = lineSpec.ForbidBytes
		}
	}
	forbidParts := make([]string, len(forbid))
	for i, b := range forbid {
		forbidParts[i] = fmt.Sprintf("0x%02x", b)
	}

	buf.WriteString(`class FariError(Exception):
    """Base error for generated Fari 4 Python modules."""


class FariValidationError(FariError):
    """Raised when a value violates a Fari 4 domain, range, length, or type invariant."""


class FariBoundaryError(FariError):
    """Raised when boundary JSON/wire decoding encounters invalid or unexpected input."""


class FariBudgetError(FariError):
    """Raised when an input, output, or render budget is exceeded."""


class FariRuntimeError(FariError):
    """Raised on explicit Fari fail or checked arithmetic/runtime errors."""


_F4_U64_MAX: Final[int] = 18446744073709551615
_F4_LINE_MIN_BYTES: Final[int] = `)
	fmt.Fprintf(buf, "%d\n", minLine)
	fmt.Fprintf(buf, "_F4_LINE_MAX_BYTES: Final[int] = %d\n", maxLine)
	fmt.Fprintf(buf, "_F4_LINE_FORBID_BYTES: Final[frozenset[int]] = frozenset((%s,))\n\n", strings.Join(forbidParts, ", "))

	buf.WriteString(`class _FariQuantity:
    """Base marker for nominal Fari 4 Range/Quantity wrappers."""

    __slots__ = ()
    value: int

    def validate(self) -> None:
        raise NotImplementedError


def _f4_unwrap_int(value: Any) -> int:
    if isinstance(value, _FariQuantity):
        return value.value
    return value


def _f4_check_bool(value: object, field: str) -> bool:
    if not isinstance(value, bool):
        raise FariValidationError(f"{field}: expected bool, got {type(value).__name__}")
    return value


def _f4_check_int(value: object, lo: int, hi: int, field: str) -> int:
    if isinstance(value, _FariQuantity):
        value.validate()
        value = value.value
    if isinstance(value, bool) or not isinstance(value, int):
        raise FariValidationError(f"{field}: expected int (bool forbidden), got {type(value).__name__}")
    if value < lo or value > hi:
        raise FariValidationError(f"{field}: value {value} outside [{lo}, {hi}]")
    return value


def _f4_check_fin(value: object, n: int, field: str) -> int:
    if n <= 0:
        raise FariValidationError(f"{field}: uninhabited Fin<0>")
    return _f4_check_int(value, 0, n - 1, field)


def _f4_check_glyph(value: object, alphabet: int, field: str) -> int:
    if alphabet <= 0:
        raise FariValidationError(f"{field}: invalid glyph alphabet {alphabet}")
    return _f4_check_int(value, 0, alphabet - 1, field)


def _f4_encode_strict_utf8(value: str, field: str) -> bytes:
    try:
        return value.encode("utf-8", errors="strict")
    except UnicodeEncodeError as exc:
        raise FariValidationError(f"{field}: invalid UTF-8 string ({exc})") from exc


def _f4_check_ascii(value: object, lo: int, hi: int, field: str, *, forbid_ctrl: bool = False) -> str:
    if not isinstance(value, str):
        raise FariValidationError(f"{field}: expected str, got {type(value).__name__}")
    raw = _f4_encode_strict_utf8(value, field)
    if len(raw) < lo or len(raw) > hi:
        raise FariValidationError(f"{field}: byte length {len(raw)} outside [{lo}, {hi}]")
    for b in raw:
        if b > 0x7F:
            raise FariValidationError(f"{field}: non-ASCII byte 0x{b:02x}")
        if forbid_ctrl and (b == 0x00 or b == 0x0D):
            raise FariValidationError(f"{field}: forbidden control byte 0x{b:02x}")
    return value


def _f4_check_utf8(value: object, lo: int, hi: int, field: str, *, forbid_ctrl: bool = False) -> str:
    if not isinstance(value, str):
        raise FariValidationError(f"{field}: expected str, got {type(value).__name__}")
    raw = _f4_encode_strict_utf8(value, field)
    if len(raw) < lo or len(raw) > hi:
        raise FariValidationError(f"{field}: byte length {len(raw)} outside [{lo}, {hi}]")
    if forbid_ctrl:
        for b in raw:
            if b == 0x00 or b == 0x0D:
                raise FariValidationError(f"{field}: forbidden control byte 0x{b:02x}")
    return value


def _f4_check_bytes(value: object, lo: int, hi: int, field: str) -> bytes:
    if not isinstance(value, bytes):
        raise FariValidationError(f"{field}: expected bytes, got {type(value).__name__}")
    if len(value) < lo or len(value) > hi:
        raise FariValidationError(f"{field}: byte length {len(value)} outside [{lo}, {hi}]")
    return value


def _f4_check_seq(value: object, lo: int, hi: int, field: str) -> tuple[Any, ...]:
    if not isinstance(value, tuple):
        raise FariValidationError(f"{field}: expected tuple, got {type(value).__name__}")
    if len(value) < lo or len(value) > hi:
        raise FariValidationError(f"{field}: sequence length {len(value)} outside [{lo}, {hi}]")
    return value


def _f4_check_line_str(value: object, field: str = "Line") -> str:
    if not isinstance(value, str):
        raise FariValidationError(f"{field}: expected str, got {type(value).__name__}")
    raw = _f4_encode_strict_utf8(value, field)
    if len(raw) < _F4_LINE_MIN_BYTES or len(raw) > _F4_LINE_MAX_BYTES:
        raise FariValidationError(
            f"{field}: line byte length {len(raw)} outside [{_F4_LINE_MIN_BYTES}, {_F4_LINE_MAX_BYTES}]"
        )
    for b in raw:
        if b in _F4_LINE_FORBID_BYTES:
            raise FariValidationError(f"{field}: forbidden line byte 0x{b:02x}")
    return value


def _unique_keys(pairs: list[tuple[str, Any]]) -> dict[str, Any]:
    out: dict[str, Any] = {}
    for k, v in pairs:
        if k in out:
            raise FariBoundaryError(f"duplicate JSON key {k!r}")
        out[k] = v
    return out


def _reject_constant(token: str) -> NoReturn:
    raise FariBoundaryError(f"non-finite JSON constant {token!r} is forbidden")


def _f4_scan_json_strings(text: str, *, forbid_cr_nul: bool = False) -> None:
    i = 0
    n = len(text)
    in_str = False
    while i < n:
        ch = text[i]
        if not in_str:
            if ch == '"':
                in_str = True
            i += 1
            continue
        if ch == '"':
            in_str = False
            i += 1
            continue
        if ch == "\\":
            if i + 1 >= n:
                raise FariBoundaryError("unterminated JSON escape")
            nxt = text[i + 1]
            if nxt == "u":
                if i + 6 > n:
                    raise FariBoundaryError("truncated JSON unicode escape")
                hex_part = text[i + 2 : i + 6]
                try:
                    cp = int(hex_part, 16)
                except ValueError as exc:
                    raise FariBoundaryError("invalid JSON unicode escape") from exc
                if forbid_cr_nul and (cp == 0x0000 or cp == 0x000D):
                    raise FariBoundaryError(f"forbidden JSON control escape \\u{hex_part}")
                if 0xD800 <= cp <= 0xDBFF:
                    if i + 12 > n or text[i + 6 : i + 8] != "\\u":
                        raise FariBoundaryError("unpaired high UTF-16 surrogate in JSON")
                    low_hex = text[i + 8 : i + 12]
                    try:
                        low_cp = int(low_hex, 16)
                    except ValueError as exc:
                        raise FariBoundaryError("invalid low UTF-16 surrogate in JSON") from exc
                    if not (0xDC00 <= low_cp <= 0xDFFF):
                        raise FariBoundaryError("unpaired high UTF-16 surrogate in JSON")
                    i += 12
                    continue
                if 0xDC00 <= cp <= 0xDFFF:
                    raise FariBoundaryError("unpaired low UTF-16 surrogate in JSON")
                i += 6
                continue
            if forbid_cr_nul and nxt == "r":
                raise FariBoundaryError("forbidden carriage return escape in JSON")
            i += 2
            continue
        code = ord(ch)
        if code < 0x20:
            raise FariBoundaryError(f"unescaped control character 0x{code:02x} in JSON string")
        if 0xD800 <= code <= 0xDFFF:
            raise FariBoundaryError("unpaired surrogate character in JSON")
        i += 1


def _f4_check_json_tree(value: Any, depth: int, max_depth: int, *, forbid_cr_nul: bool = False) -> None:
    if depth > max_depth:
        raise FariBudgetError(f"JSON nesting depth exceeds {max_depth}")
    if isinstance(value, str):
        try:
            raw = value.encode("utf-8", errors="strict")
        except UnicodeEncodeError as exc:
            raise FariBoundaryError(f"invalid UTF-8 string in JSON ({exc})") from exc
        if forbid_cr_nul and (b"\x00" in raw or b"\r" in raw):
            raise FariBoundaryError("forbidden NUL or CR byte in JSON string")
    elif isinstance(value, list):
        for el in value:
            _f4_check_json_tree(el, depth + 1, max_depth, forbid_cr_nul=forbid_cr_nul)
    elif isinstance(value, dict):
        for k, v in value.items():
            _f4_check_json_tree(k, depth + 1, max_depth, forbid_cr_nul=forbid_cr_nul)
            _f4_check_json_tree(v, depth + 1, max_depth, forbid_cr_nul=forbid_cr_nul)


def parse_strict_json(
    data: bytes | str,
    *,
    max_bytes: int = 262144,
    max_depth: int = 64,
    forbid_cr_nul: bool = False,
) -> Any:
    if isinstance(data, str):
        try:
            raw = data.encode("utf-8", errors="strict")
        except UnicodeEncodeError as exc:
            raise FariBoundaryError(f"invalid UTF-8 input ({exc})") from exc
        text = data
    elif isinstance(data, bytes):
        raw = data
        if len(raw) > max_bytes:
            raise FariBudgetError(f"JSON payload {len(raw)} bytes exceeds {max_bytes}")
        try:
            text = raw.decode("utf-8", errors="strict")
        except UnicodeDecodeError as exc:
            raise FariBoundaryError(f"invalid UTF-8 bytes ({exc})") from exc
    else:
        raise FariBoundaryError(f"expected bytes or str JSON input, got {type(data).__name__}")
    if len(raw) > max_bytes:
        raise FariBudgetError(f"JSON payload {len(raw)} bytes exceeds {max_bytes}")
    _f4_scan_json_strings(text, forbid_cr_nul=forbid_cr_nul)
    try:
        parsed = json.loads(
            text,
            object_pairs_hook=_unique_keys,
            parse_constant=_reject_constant,
        )
    except FariError:
        raise
    except Exception as exc:
        raise FariBoundaryError(f"invalid JSON: {exc}") from exc
    _f4_check_json_tree(parsed, 0, max_depth, forbid_cr_nul=forbid_cr_nul)
    return parsed


def _f4_expect_bool(raw: Any, field: str) -> bool:
    if not isinstance(raw, bool):
        raise FariBoundaryError(f"{field}: expected JSON bool, got {type(raw).__name__}")
    return raw


def _f4_expect_int(raw: Any, field: str, lo: int = 0, hi: int = _F4_U64_MAX) -> int:
    if isinstance(raw, bool) or not isinstance(raw, int):
        raise FariBoundaryError(f"{field}: expected JSON integer, got {type(raw).__name__}")
    if raw < lo or raw > hi:
        raise FariValidationError(f"{field}: integer {raw} outside [{lo}, {hi}]")
    return raw


def _f4_expect_str(raw: Any, field: str) -> str:
    if not isinstance(raw, str):
        raise FariBoundaryError(f"{field}: expected JSON string, got {type(raw).__name__}")
    return raw


def _f4_expect_bytes(raw: Any, field: str) -> bytes:
    if isinstance(raw, bytes):
        return raw
    if isinstance(raw, str):
        try:
            return bytes.fromhex(raw)
        except ValueError as exc:
            raise FariBoundaryError(f"{field}: expected hex bytes string ({exc})") from exc
    if isinstance(raw, list):
        out = bytearray()
        for el in raw:
            if isinstance(el, bool) or not isinstance(el, int) or el < 0 or el > 255:
                raise FariBoundaryError(f"{field}: invalid byte value {el!r}")
            out.append(el)
        return bytes(out)
    raise FariBoundaryError(f"{field}: expected hex string or byte array, got {type(raw).__name__}")


def _f4_expect_list(raw: Any, field: str) -> list[Any]:
    if not isinstance(raw, list):
        raise FariBoundaryError(f"{field}: expected JSON array, got {type(raw).__name__}")
    return raw


def _f4_expect_object(raw: Any, field: str, allowed: frozenset[str] | None = None) -> dict[str, Any]:
    if not isinstance(raw, dict):
        raise FariBoundaryError(f"{field}: expected JSON object, got {type(raw).__name__}")
    if allowed is not None:
        unknown = [k for k in raw if k not in allowed]
        if unknown:
            raise FariBoundaryError(f"{field}: unknown JSON keys {sorted(unknown)!r}")
    return raw


def _f4_to_canonical_obj(value: Any) -> Any:
    if value is None or isinstance(value, (bool, int, str)):
        return value
    if isinstance(value, float):
        if math.isnan(value) or math.isinf(value):
            raise FariBoundaryError("cannot serialize non-finite float in canonical JSON")
        return value
    if isinstance(value, bytes):
        return value.hex()
    if isinstance(value, StrEnum):
        return str(value)
    if isinstance(value, IntEnum):
        return int(value)
    if hasattr(value, "to_json_obj") and callable(value.to_json_obj):
        return _f4_to_canonical_obj(value.to_json_obj())
    if isinstance(value, (tuple, list)):
        return [_f4_to_canonical_obj(v) for v in value]
    if isinstance(value, dict):
        out: dict[str, Any] = {}
        for k in sorted(value.keys()):
            if not isinstance(k, str):
                raise FariBoundaryError(f"canonical JSON requires str keys, got {type(k).__name__}")
            out[k] = _f4_to_canonical_obj(value[k])
        return out
    raise FariBoundaryError(f"unsupported value in canonical JSON: {type(value).__name__}")


def canonical_json(value: Any) -> str:
    return json.dumps(
        _f4_to_canonical_obj(value),
        sort_keys=True,
        separators=(",", ":"),
        ensure_ascii=False,
        allow_nan=False,
    )


def sha256_hex(data: bytes | str) -> str:
    if isinstance(data, str):
        raw = data.encode("utf-8", errors="strict")
    elif isinstance(data, bytes):
        raw = data
    else:
        raise FariValidationError(f"sha256_hex expects bytes or str, got {type(data).__name__}")
    return hashlib.sha256(raw).hexdigest()


`)
}

// emitValidateStmt emits Python validation statements for expr of type t into e.body.
func (e *pyLibEmitter) emitValidateStmt(expr string, t spec.Type, label, indent string, depth int) {
	if t == nil || depth > maxAliasDepth {
		return
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))

	// Check nominal quantity wrapper before unwrapping.
	if qName, _, isNomQ := e.nominalQuantityName(t); isNomQ {
		cls := pyTypeIdent(qName)
		fmt.Fprintf(&e.body, "%sif not isinstance(%s, %s):\n%s    raise FariValidationError(%s)\n",
			indent, expr, cls, indent, pyQuote(label+": expected "+cls))
		fmt.Fprintf(&e.body, "%s%s.validate()\n", indent, expr)
		return
	}

	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TVar:
		// Generic type variable; runtime caller owns concrete validation if applicable.
		return
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			fmt.Fprintf(&e.body, "%sif not isinstance(%s, FariUnit):\n%s    raise FariValidationError(%s)\n",
				indent, expr, indent, pyQuote(label+": expected FariUnit"))
		case spec.PrimNever:
			fmt.Fprintf(&e.body, "%sraise FariValidationError(%s)\n", indent, pyQuote(label+": uninhabited Never"))
		case spec.PrimBool:
			fmt.Fprintf(&e.body, "%s_f4_check_bool(%s, %s)\n", indent, expr, pyQuote(label))
		case spec.PrimToken:
			fmt.Fprintf(&e.body, "%s_f4_check_int(%s, 0, _F4_U64_MAX, %s)\n", indent, expr, pyQuote(label))
		case spec.PrimGlyph:
			alpha := x.Alphabet
			if alpha <= 0 {
				alpha = 64
			}
			fmt.Fprintf(&e.body, "%s_f4_check_glyph(%s, %d, %s)\n", indent, expr, alpha, pyQuote(label))
		}
	case *spec.TQuantity:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, math.MaxUint64
		}
		fmt.Fprintf(&e.body, "%s_f4_check_int(%s, %d, %d, %s)\n", indent, expr, lo, hi, pyQuote(label))
	case *spec.TFin:
		if c, ok := x.N.IsConst(); ok && c.IsUint64() {
			fmt.Fprintf(&e.body, "%s_f4_check_fin(%s, %d, %s)\n", indent, expr, c.Uint64(), pyQuote(label))
		} else {
			fmt.Fprintf(&e.body, "%s_f4_check_int(%s, 0, _F4_U64_MAX, %s)\n", indent, expr, pyQuote(label))
		}
	case *spec.TBytes:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, math.MaxUint64
		}
		switch x.Kind {
		case spec.BytesRaw:
			fmt.Fprintf(&e.body, "%s_f4_check_bytes(%s, %d, %d, %s)\n", indent, expr, lo, hi, pyQuote(label))
		case spec.BytesAscii:
			fmt.Fprintf(&e.body, "%s_f4_check_ascii(%s, %d, %d, %s)\n", indent, expr, lo, hi, pyQuote(label))
		default:
			fmt.Fprintf(&e.body, "%s_f4_check_utf8(%s, %d, %d, %s)\n", indent, expr, lo, hi, pyQuote(label))
		}
	case *spec.TSeq:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, math.MaxUint64
		}
		sv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = _f4_check_seq(%s, %d, %d, %s)\n", indent, sv, expr, lo, hi, pyQuote(label))
		if e.needsPyValidation(x.Elem, depth+1) {
			ev := e.freshTmp()
			fmt.Fprintf(&e.body, "%sfor %s in %s:\n", indent, ev, sv)
			e.emitValidateStmt(ev, x.Elem, label+"[]", indent+"    ", depth+1)
		}
	case *spec.TTuple:
		tv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = %s\n", indent, tv, expr)
		fmt.Fprintf(&e.body, "%sif not isinstance(%s, tuple) or len(%s) != %d:\n%s    raise FariValidationError(%s)\n",
			indent, tv, tv, len(x.Elems), indent, pyQuote(fmt.Sprintf("%s: expected %d-tuple", label, len(x.Elems))))
		for i, el := range x.Elems {
			e.emitValidateStmt(fmt.Sprintf("%s[%d]", tv, i), el, fmt.Sprintf("%s[%d]", label, i), indent, depth+1)
		}
	case *spec.TRecord:
		mv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = %s\n", indent, mv, expr)
		fmt.Fprintf(&e.body, "%sif not isinstance(%s, dict):\n%s    raise FariValidationError(%s)\n",
			indent, mv, indent, pyQuote(label+": expected dict"))
		for _, f := range x.Fields {
			fmt.Fprintf(&e.body, "%sif %s not in %s:\n%s    raise FariValidationError(%s)\n",
				indent, pyQuote(f.Name), mv, indent, pyQuote(label+": missing field "+f.Name))
			e.emitValidateStmt(fmt.Sprintf("%s[%s]", mv, pyQuote(f.Name)), f.Type, label+"."+f.Name, indent, depth+1)
		}
	case *spec.TOption:
		ov := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = %s\n", indent, ov, expr)
		fmt.Fprintf(&e.body, "%sif isinstance(%s, Some):\n", indent, ov)
		e.emitValidateStmt(ov+".value", x.Elem, label+".Some", indent+"    ", depth+1)
		fmt.Fprintf(&e.body, "%selif not isinstance(%s, OptionNone):\n%s    raise FariValidationError(%s)\n",
			indent, ov, indent, pyQuote(label+": expected Option"))
	case *spec.TResult:
		rv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = %s\n", indent, rv, expr)
		fmt.Fprintf(&e.body, "%sif isinstance(%s, Ok):\n", indent, rv)
		e.emitValidateStmt(rv+".value", x.Ok, label+".Ok", indent+"    ", depth+1)
		fmt.Fprintf(&e.body, "%selif isinstance(%s, Err):\n", indent, rv)
		e.emitValidateStmt(rv+".error", x.Err, label+".Err", indent+"    ", depth+1)
		fmt.Fprintf(&e.body, "%selse:\n%s    raise FariValidationError(%s)\n",
			indent, indent, pyQuote(label+": expected Result"))
	case *spec.TNominal:
		e.emitNominalValidateStmt(expr, x, label, indent, depth)
	}
}

func (e *pyLibEmitter) emitNominalValidateStmt(expr string, x *spec.TNominal, label, indent string, depth int) {
	name := x.ID.Name
	switch name {
	case "Line":
		fmt.Fprintf(&e.body, "%sif not isinstance(%s, Line):\n%s    raise FariValidationError(%s)\n",
			indent, expr, indent, pyQuote(label+": expected Line"))
		fmt.Fprintf(&e.body, "%s%s.validate()\n", indent, expr)
		return
	case "RangeError", "ArithError":
		fmt.Fprintf(&e.body, "%sif not isinstance(%s, %s):\n%s    raise FariValidationError(%s)\n",
			indent, expr, name, indent, pyQuote(label+": expected "+name))
		return
	case "Verdict":
		if _, defined := e.choices["Verdict"]; !defined {
			vv := e.freshTmp()
			targs := typeArgsOf(x)
			fmt.Fprintf(&e.body, "%s%s = %s\n", indent, vv, expr)
			fmt.Fprintf(&e.body, "%sif isinstance(%s, Grant):\n", indent, vv)
			if len(targs) >= 1 && e.needsPyValidation(targs[0], depth+1) {
				e.emitValidateStmt(vv+".value", targs[0], label+".Grant", indent+"    ", depth+1)
			} else {
				fmt.Fprintf(&e.body, "%s    pass\n", indent)
			}
			fmt.Fprintf(&e.body, "%selif isinstance(%s, Deny):\n%s    pass\n", indent, vv, indent)
			fmt.Fprintf(&e.body, "%selif isinstance(%s, Defer):\n", indent, vv)
			if len(targs) >= 2 && e.needsPyValidation(targs[1], depth+1) {
				e.emitValidateStmt(vv+".value", targs[1], label+".Defer", indent+"    ", depth+1)
			} else {
				fmt.Fprintf(&e.body, "%s    pass\n", indent)
			}
			fmt.Fprintf(&e.body, "%selif isinstance(%s, Escalate):\n", indent, vv)
			if len(targs) >= 3 && e.needsPyValidation(targs[2], depth+1) {
				e.emitValidateStmt(vv+".value", targs[2], label+".Escalate", indent+"    ", depth+1)
			} else {
				fmt.Fprintf(&e.body, "%s    pass\n", indent)
			}
			fmt.Fprintf(&e.body, "%selse:\n%s    raise FariValidationError(%s)\n",
				indent, indent, pyQuote(label+": expected Verdict"))
			return
		}
	case "Ruling":
		if _, defined := e.records["Ruling"]; !defined {
			rv := e.freshTmp()
			targs := typeArgsOf(x)
			fmt.Fprintf(&e.body, "%s%s = %s\n", indent, rv, expr)
			fmt.Fprintf(&e.body, "%sif not isinstance(%s, Ruling):\n%s    raise FariValidationError(%s)\n",
				indent, rv, indent, pyQuote(label+": expected Ruling"))
			fmt.Fprintf(&e.body, "%s%s.validate()\n", indent, rv)
			if len(targs) >= 3 {
				verdictNom := &spec.TNominal{
					ID: spec.NominalID{Name: "Verdict"},
					Args: []spec.StaticVal{
						{Kind: spec.Kind{Tag: spec.KindType}, Type: targs[0]},
						{Kind: spec.Kind{Tag: spec.KindType}, Type: targs[1]},
						{Kind: spec.Kind{Tag: spec.KindType}, Type: targs[2]},
					},
				}
				e.emitNominalValidateStmt(rv+".verdict", verdictNom, label+".verdict", indent, depth+1)
			}
			if maxN, ok := rulingMaxRecourse(x); ok {
				fmt.Fprintf(&e.body, "%sif len(%s.recourse) > %d:\n%s    raise FariValidationError(%s)\n",
					indent, rv, maxN, indent, pyQuote(fmt.Sprintf("%s: recourse length exceeds %d", label, maxN)))
			}
			if len(targs) >= 4 && e.needsPyValidation(targs[3], depth+1) {
				ev := e.freshTmp()
				fmt.Fprintf(&e.body, "%sfor %s in %s.recourse:\n", indent, ev, rv)
				e.emitValidateStmt(ev, targs[3], label+".recourse[]", indent+"    ", depth+1)
			}
			return
		}
	}

	if cd, ok := e.choices[name]; ok {
		cls := pyTypeIdent(name)
		if isNullaryChoice(cd) {
			fmt.Fprintf(&e.body, "%sif not isinstance(%s, %s):\n%s    raise FariValidationError(%s)\n",
				indent, expr, cls, indent, pyQuote(label+": expected "+cls))
			return
		}
		cv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = %s\n", indent, cv, expr)
		variants := make([]string, len(cd.Variants))
		for i, v := range cd.Variants {
			variants[i] = pyVariantClassName(name, v.Name)
		}
		fmt.Fprintf(&e.body, "%sif not isinstance(%s, (%s,)):\n%s    raise FariValidationError(%s)\n",
			indent, cv, strings.Join(variants, ", "), indent, pyQuote(label+": expected "+cls))
		fmt.Fprintf(&e.body, "%s%s.validate()\n", indent, cv)
		if len(cd.Params) > 0 && len(x.Args) == len(cd.Params) {
			sub := makeParamSubst(cd.Params, x.Args)
			for _, v := range cd.Variants {
				vCls := pyVariantClassName(name, v.Name)
				hasFieldChecks := false
				for _, f := range v.Fields {
					if e.needsPyValidation(substType(f.Type, sub), depth+1) {
						hasFieldChecks = true
						break
					}
				}
				if !hasFieldChecks {
					continue
				}
				fmt.Fprintf(&e.body, "%sif isinstance(%s, %s):\n", indent, cv, vCls)
				for i, f := range v.Fields {
					ft := substType(f.Type, sub)
					if e.needsPyValidation(ft, depth+1) {
						fname := pyFieldIdent(variantFieldName(f, i))
						e.emitValidateStmt(cv+"."+fname, ft, label+"."+v.Name+"."+f.Name, indent+"    ", depth+1)
					}
				}
			}
		}
		return
	}

	if rd, ok := e.records[name]; ok {
		cls := pyTypeIdent(name)
		rv := e.freshTmp()
		fmt.Fprintf(&e.body, "%s%s = %s\n", indent, rv, expr)
		fmt.Fprintf(&e.body, "%sif not isinstance(%s, %s):\n%s    raise FariValidationError(%s)\n",
			indent, rv, cls, indent, pyQuote(label+": expected "+cls))
		fmt.Fprintf(&e.body, "%s%s.validate()\n", indent, rv)
		if len(rd.Params) > 0 && len(x.Args) == len(rd.Params) {
			sub := makeParamSubst(rd.Params, x.Args)
			for _, f := range rd.Fields {
				ft := substType(f.Type, sub)
				if e.needsPyValidation(ft, depth+1) {
					e.emitValidateStmt(rv+"."+pyFieldIdent(f.Name), ft, label+"."+f.Name, indent, depth+1)
				}
			}
		}
		return
	}

	if td, ok := e.types[name]; ok && td.Opaque {
		cls := pyTypeIdent(name)
		fmt.Fprintf(&e.body, "%sif not isinstance(%s, %s):\n%s    raise FariValidationError(%s)\n",
			indent, expr, cls, indent, pyQuote(label+": expected "+cls))
		fmt.Fprintf(&e.body, "%s%s.validate()\n", indent, expr)
	}
}

func (e *pyLibEmitter) needsPyValidation(t spec.Type, depth int) bool {
	if t == nil || depth > maxAliasDepth {
		return false
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	if _, ok := t.(*spec.TVar); ok {
		return false
	}
	return true
}

// emitDecodeFromJSONExpr returns a Python expression that strictly decodes rawExpr into type t.
func (e *pyLibEmitter) emitDecodeFromJSONExpr(rawExpr string, t spec.Type, label string, depth int) string {
	if t == nil || depth > maxAliasDepth {
		return rawExpr
	}
	t, _ = spec.UnwrapLabel(spec.Deref(t))
	if qName, _, isNomQ := e.nominalQuantityName(t); isNomQ {
		return fmt.Sprintf("%s.from_json_obj(%s)", pyTypeIdent(qName), rawExpr)
	}
	u := e.unwrapAlias(t)
	switch x := u.(type) {
	case *spec.TVar:
		return rawExpr
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			return fmt.Sprintf("FariUnit.from_json_obj(%s)", rawExpr)
		case spec.PrimBool:
			return fmt.Sprintf("_f4_expect_bool(%s, %s)", rawExpr, pyQuote(label))
		case spec.PrimToken:
			return fmt.Sprintf("_f4_expect_int(%s, %s, 0, _F4_U64_MAX)", rawExpr, pyQuote(label))
		case spec.PrimGlyph:
			alpha := x.Alphabet
			if alpha <= 0 {
				alpha = 64
			}
			return fmt.Sprintf("_f4_expect_int(%s, %s, 0, %d)", rawExpr, pyQuote(label), alpha-1)
		}
	case *spec.TQuantity:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, math.MaxUint64
		}
		return fmt.Sprintf("_f4_expect_int(%s, %s, %d, %d)", rawExpr, pyQuote(label), lo, hi)
	case *spec.TFin:
		if c, ok := x.N.IsConst(); ok && c.IsUint64() {
			if c.Uint64() == 0 {
				return fmt.Sprintf("_f4_check_fin(_f4_expect_int(%s, %s, 0, _F4_U64_MAX), 0, %s)", rawExpr, pyQuote(label), pyQuote(label))
			}
			return fmt.Sprintf("_f4_expect_int(%s, %s, 0, %d)", rawExpr, pyQuote(label), c.Uint64()-1)
		}
		return fmt.Sprintf("_f4_expect_int(%s, %s, 0, _F4_U64_MAX)", rawExpr, pyQuote(label))
	case *spec.TBytes:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, math.MaxUint64
		}
		switch x.Kind {
		case spec.BytesRaw:
			return fmt.Sprintf("_f4_check_bytes(_f4_expect_bytes(%s, %s), %d, %d, %s)", rawExpr, pyQuote(label), lo, hi, pyQuote(label))
		case spec.BytesAscii:
			return fmt.Sprintf("_f4_check_ascii(_f4_expect_str(%s, %s), %d, %d, %s)", rawExpr, pyQuote(label), lo, hi, pyQuote(label))
		default:
			return fmt.Sprintf("_f4_check_utf8(_f4_expect_str(%s, %s), %d, %d, %s)", rawExpr, pyQuote(label), lo, hi, pyQuote(label))
		}
	case *spec.TSeq:
		lo, hi, ok := constUint64Bounds(x.Low, x.High)
		if !ok {
			lo, hi = 0, math.MaxUint64
		}
		elDec := e.emitDecodeFromJSONExpr("_el", x.Elem, label+"[]", depth+1)
		return fmt.Sprintf("_f4_check_seq(tuple(%s for _el in _f4_expect_list(%s, %s)), %d, %d, %s)", elDec, rawExpr, pyQuote(label), lo, hi, pyQuote(label))
	case *spec.TTuple:
		parts := make([]string, len(x.Elems))
		for i, el := range x.Elems {
			parts[i] = e.emitDecodeFromJSONExpr(fmt.Sprintf("_t[%d]", i), el, fmt.Sprintf("%s[%d]", label, i), depth+1)
		}
		return fmt.Sprintf("(lambda _t: (%s,) if len(_t) == %d else (_ for _ in ()).throw(FariBoundaryError(%s)))(_f4_expect_list(%s, %s))",
			strings.Join(parts, ", "), len(x.Elems), pyQuote(fmt.Sprintf("%s: expected %d-element JSON array", label, len(x.Elems))), rawExpr, pyQuote(label))
	case *spec.TOption:
		elDec := e.emitDecodeFromJSONExpr("_o[\"value\"]", x.Elem, label+".Some", depth+1)
		return fmt.Sprintf("_f4_decode_option(%s, lambda _o: %s, %s)", rawExpr, elDec, pyQuote(label))
	case *spec.TResult:
		okDec := e.emitDecodeFromJSONExpr("_o[\"value\"]", x.Ok, label+".Ok", depth+1)
		errDec := e.emitDecodeFromJSONExpr("_o[\"error\"]", x.Err, label+".Err", depth+1)
		return fmt.Sprintf("_f4_decode_result(%s, lambda _o: %s, lambda _o: %s, %s)", rawExpr, okDec, errDec, pyQuote(label))
	case *spec.TNominal:
		name := x.ID.Name
		if name == "Line" {
			return fmt.Sprintf("Line.from_json_obj(%s)", rawExpr)
		}
		if name == "RangeError" || name == "ArithError" {
			return fmt.Sprintf("%s.from_json_obj(%s)", name, rawExpr)
		}
		if name == "Verdict" {
			if _, defined := e.choices["Verdict"]; !defined {
				targs := typeArgsOf(x)
				var gTy, wTy, eTy spec.Type
				if len(targs) >= 1 {
					gTy = targs[0]
				}
				if len(targs) >= 2 {
					wTy = targs[1]
				}
				if len(targs) >= 3 {
					eTy = targs[2]
				}
				gDec := e.emitDecodeFromJSONExpr("_o[\"value\"]", gTy, label+".Grant", depth+1)
				wDec := e.emitDecodeFromJSONExpr("_o[\"value\"]", wTy, label+".Defer", depth+1)
				eDec := e.emitDecodeFromJSONExpr("_o[\"value\"]", eTy, label+".Escalate", depth+1)
				return fmt.Sprintf("_f4_decode_verdict(%s, lambda _o: %s, lambda _o: %s, lambda _o: %s, %s)",
					rawExpr, gDec, wDec, eDec, pyQuote(label))
			}
		}
		if name == "Ruling" {
			if _, defined := e.records["Ruling"]; !defined {
				targs := typeArgsOf(x)
				var gTy, wTy, eTy, nTy spec.Type
				if len(targs) >= 1 {
					gTy = targs[0]
				}
				if len(targs) >= 2 {
					wTy = targs[1]
				}
				if len(targs) >= 3 {
					eTy = targs[2]
				}
				if len(targs) >= 4 {
					nTy = targs[3]
				}
				gDec := e.emitDecodeFromJSONExpr("_o[\"value\"]", gTy, label+".verdict.Grant", depth+1)
				wDec := e.emitDecodeFromJSONExpr("_o[\"value\"]", wTy, label+".verdict.Defer", depth+1)
				eDec := e.emitDecodeFromJSONExpr("_o[\"value\"]", eTy, label+".verdict.Escalate", depth+1)
				nDec := e.emitDecodeFromJSONExpr("_el", nTy, label+".recourse[]", depth+1)
				maxRec := "None"
				if maxN, ok := rulingMaxRecourse(x); ok {
					maxRec = fmt.Sprintf("%d", maxN)
				}
				return fmt.Sprintf("_f4_decode_ruling(%s, lambda _o: %s, lambda _o: %s, lambda _o: %s, lambda _el: %s, %s, %s)",
					rawExpr, gDec, wDec, eDec, nDec, maxRec, pyQuote(label))
			}
		}
		if cd, ok := e.choices[name]; ok {
			if isNullaryChoice(cd) {
				return fmt.Sprintf("%s.from_json_obj(%s)", pyTypeIdent(name), rawExpr)
			}
			return fmt.Sprintf("decode_%s_obj(%s)", pySnakeIdent(name), rawExpr)
		}
		if _, ok := e.records[name]; ok {
			return fmt.Sprintf("%s.from_json_obj(%s)", pyTypeIdent(name), rawExpr)
		}
		if td, ok := e.types[name]; ok && td.Opaque {
			return fmt.Sprintf("%s.from_json_obj(%s)", pyTypeIdent(name), rawExpr)
		}
	}
	return rawExpr
}
