package emitpy

const pyRuntimeJsonAndValidate = `# --- Strict RFC-8259 JSONValue parser, codec & recursive boundary validator ---
_FARI_JSON_MISSING = FariJsonValue(kind="missing")
_FARI_JSON_NULL = FariJsonValue(kind="null")
_FARI_JSON_NUM_RE = re.compile(r"-?(?:0|[1-9][0-9]*)(?:\.[0-9]+)?(?:[eE][+-]?[0-9]+)?")


def _fari_json_float(x: float) -> str:
    """The shortest digits that read back as x, laid out as Go's strconv writes them."""
    if not math.isfinite(x):
        raise ValueError("non-finite JSON float")
    text = repr(x)
    if x == 0.0 or 1e-4 <= abs(x) < 1e6:
        return text.removesuffix(".0")
    digits = text.lstrip("-").split("e")[0].replace(".", "").strip("0")
    return f"{x:.{len(digits) - 1}e}"


def _fari_json_lit_num(val: Any) -> FariJsonValue:
    if isinstance(val, bool):
        _fari_fail("F5-TYPE", "bool cannot be JSON number")
    if isinstance(val, int):
        return FariJsonValue(kind="number", value=val, raw=str(val))
    if isinstance(val, str):
        if not _FARI_JSON_NUM_RE.fullmatch(val):
            _fari_fail("F5-JSON", f"invalid JSON number literal: {val}")
        return FariJsonValue(kind="number", value=int(val) if re.fullmatch(r"-?[0-9]+", val) else float(val), raw=val)
    if isinstance(val, FariFixed):
        dec = _fari_fixed_to_decimal(val)
        return FariJsonValue(kind="number", value=float(dec), raw=dec)
    if isinstance(val, float):
        if not math.isfinite(val):
            _fari_fail("F5-JSON", "non-finite Float64 cannot be represented in JSON")
        return FariJsonValue(kind="number", value=val, raw=_fari_json_float(val))
    _fari_fail("F5-TYPE", f"invalid JSON number value {type(val).__name__}")


def _fari_json_lit(kind: str, val: Any = None) -> FariJsonValue:
    if kind == "missing":
        return _FARI_JSON_MISSING
    if kind == "null":
        return _FARI_JSON_NULL
    if kind == "number":
        return _fari_json_lit_num(val)
    if kind == "object":
        sorted_entries = tuple(sorted(val, key=lambda kv: kv[0]))
        return FariJsonValue(kind="object", entries=sorted_entries)
    if kind == "array":
        return FariJsonValue(kind="array", value=tuple(val))
    if kind == "string":
        _fari_utf8_encode(val)
    return FariJsonValue(kind=kind, value=val)


def _fari_json_presence_val(val: Any) -> FariJsonPresence[Any]:
    return FariJsonPresence(state="value", value=val)


def _fari_json_presence_num(val: Any) -> FariJsonPresence[Any]:
    if isinstance(val, float) and not math.isfinite(val):
        _fari_fail("F5-JSON", "non-finite Float64 cannot be represented in JSON")
    return FariJsonPresence(state="value", value=val)


def _fari_json_presence_str(val: str) -> FariJsonPresence[str]:
    _fari_utf8_encode(val)
    return FariJsonPresence(state="value", value=val)


def _fari_plain_to_json_ast(node: Any) -> FariJsonValue:
    if node is None or node is _FARI_MISSING_SENTINEL:
        return _FARI_JSON_NULL
    if isinstance(node, _FariJsonRawNum):
        return _fari_json_lit_num(node.raw)
    if isinstance(node, bool):
        return FariJsonValue(kind="bool", value=node)
    if isinstance(node, (int, float)):
        return _fari_json_lit_num(node)
    if isinstance(node, str):
        _fari_utf8_encode(node)
        return FariJsonValue(kind="string", value=node)
    if isinstance(node, (list, tuple)):
        return FariJsonValue(kind="array", value=tuple(_fari_plain_to_json_ast(el) for el in node))
    if isinstance(node, dict):
        entries = []
        for k in sorted(node.keys()):
            v = node[k]
            if v is _FARI_MISSING_SENTINEL:
                continue
            _fari_utf8_encode(k)
            entries.append((k, _fari_plain_to_json_ast(v)))
        return FariJsonValue(kind="object", entries=tuple(entries))
    _fari_fail("F5-JSON", f"unsupported JSON value {type(node).__name__}")


def _fari_to_json_val(val: Any, schema: dict[str, Any] | None) -> FariJsonValue:
    if isinstance(val, FariJsonValue):
        if val.kind == "missing":
            return _FARI_JSON_NULL
        return val
    return _fari_plain_to_json_ast(_fari_to_json_plain(val, schema))


def _fari_parse_json_ast(txt: str, max_depth: int, max_nodes: int) -> FariJsonValue:
    if not isinstance(txt, str):
        raise ValueError("expected JSON string")
    _fari_utf8_encode(txt)
    n = len(txt)
    pos = 0
    nodes = 0

    def bump(depth: int) -> None:
        nonlocal nodes
        nodes += 1
        if max_depth > 0 and depth > max_depth:
            raise ValueError("json max depth exceeded")
        if max_nodes > 0 and nodes > max_nodes:
            raise ValueError("json max nodes exceeded")

    def skip_ws() -> None:
        nonlocal pos
        while pos < n and txt[pos] in (" ", "\t", "\n", "\r"):
            pos += 1

    def parse_str() -> str:
        nonlocal pos
        if pos >= n or txt[pos] != '"':
            raise ValueError("expected string")
        pos += 1
        chars: list[str] = []
        while pos < n:
            ch = txt[pos]
            if ch == '"':
                pos += 1
                res = "".join(chars)
                _fari_utf8_encode(res)
                return res
            if ord(ch) < 0x20:
                raise ValueError("unescaped control character in JSON string")
            if ch == "\\":
                pos += 1
                if pos >= n:
                    raise ValueError("unterminated escape")
                esc = txt[pos]
                pos += 1
                if esc == '"':
                    chars.append('"')
                elif esc == "\\":
                    chars.append("\\")
                elif esc == "/":
                    chars.append("/")
                elif esc == "b":
                    chars.append("\b")
                elif esc == "f":
                    chars.append("\f")
                elif esc == "n":
                    chars.append("\n")
                elif esc == "r":
                    chars.append("\r")
                elif esc == "t":
                    chars.append("\t")
                elif esc == "u":
                    if pos + 4 > n:
                        raise ValueError("incomplete unicode escape")
                    h1 = txt[pos:pos + 4]
                    pos += 4
                    try:
                        cp = int(h1, 16)
                    except ValueError:
                        raise ValueError("invalid unicode escape")
                    if 0xD800 <= cp <= 0xDBFF:
                        if pos + 6 > n or txt[pos:pos + 2] != "\\u":
                            raise ValueError("unpaired high surrogate in JSON")
                        pos += 2
                        h2 = txt[pos:pos + 4]
                        pos += 4
                        try:
                            lo = int(h2, 16)
                        except ValueError:
                            raise ValueError("invalid low surrogate escape")
                        if not (0xDC00 <= lo <= 0xDFFF):
                            raise ValueError("invalid low surrogate in JSON")
                        cp = 0x10000 + ((cp - 0xD800) << 10) + (lo - 0xDC00)
                    elif 0xDC00 <= cp <= 0xDFFF:
                        raise ValueError("unpaired low surrogate in JSON")
                    chars.append(chr(cp))
                else:
                    raise ValueError("invalid JSON escape")
            else:
                chars.append(ch)
                pos += 1
        raise ValueError("unterminated JSON string")

    def parse_num() -> FariJsonValue:
        nonlocal pos
        m = _FARI_JSON_NUM_RE.match(txt, pos)
        if m is None:
            raise ValueError("invalid JSON number")
        raw = m.group(0)
        pos = m.end()
        if "." in raw or "e" in raw or "E" in raw:
            val: int | float = float(raw)
        else:
            val = int(raw, 10)
        return FariJsonValue(kind="number", value=val, raw=raw)

    def parse_val(depth: int) -> FariJsonValue:
        nonlocal pos
        skip_ws()
        if pos >= n:
            raise ValueError("unexpected end of JSON")
        ch = txt[pos]
        if ch == "n" and txt.startswith("null", pos):
            bump(depth)
            pos += 4
            return _FARI_JSON_NULL
        if ch == "t" and txt.startswith("true", pos):
            bump(depth)
            pos += 4
            return FariJsonValue(kind="bool", value=True)
        if ch == "f" and txt.startswith("false", pos):
            bump(depth)
            pos += 5
            return FariJsonValue(kind="bool", value=False)
        if ch == '"':
            bump(depth)
            return FariJsonValue(kind="string", value=parse_str())
        if ch == "-" or ("0" <= ch <= "9"):
            bump(depth)
            return parse_num()
        if ch == "[":
            bump(depth)
            pos += 1
            skip_ws()
            arr: list[FariJsonValue] = []
            if pos < n and txt[pos] == "]":
                pos += 1
                return FariJsonValue(kind="array", value=tuple(arr))
            while True:
                arr.append(parse_val(depth + 1))
                skip_ws()
                if pos >= n:
                    raise ValueError("unclosed JSON array")
                if txt[pos] == ",":
                    pos += 1
                    continue
                if txt[pos] == "]":
                    pos += 1
                    return FariJsonValue(kind="array", value=tuple(arr))
                raise ValueError("expected ',' or ']' in JSON array")
        if ch == "{":
            bump(depth)
            pos += 1
            skip_ws()
            entries: list[tuple[str, FariJsonValue]] = []
            seen: set[str] = set()
            if pos < n and txt[pos] == "}":
                pos += 1
                return FariJsonValue(kind="object", entries=())
            while True:
                skip_ws()
                key = parse_str()
                if key in seen:
                    raise ValueError(f"duplicate JSON key: {key}")
                seen.add(key)
                skip_ws()
                if pos >= n or txt[pos] != ":":
                    raise ValueError("expected ':' after JSON key")
                pos += 1
                entries.append((key, parse_val(depth + 1)))
                skip_ws()
                if pos >= n:
                    raise ValueError("unclosed JSON object")
                if txt[pos] == ",":
                    pos += 1
                    continue
                if txt[pos] == "}":
                    pos += 1
                    entries.sort(key=lambda kv: kv[0])
                    return FariJsonValue(kind="object", entries=tuple(entries))
                raise ValueError("expected ',' or '}' in JSON object")
        raise ValueError("unexpected JSON token")

    root = parse_val(1)
    skip_ws()
    if pos != n:
        raise ValueError("trailing characters after JSON value")
    return root


def _fari_resolve_schema(sch: dict[str, Any] | None) -> dict[str, Any] | None:
    cur = sch
    seen: set[str] = set()
    while cur is not None and cur.get("kind") == "Named":
        name = cur["name"]
        if name in seen:
            _fari_fail("F5-TYPE", f"cyclic type schema {name}")
        seen.add(name)
        cur = _FARI_TYPES.get(name)
    return cur


_FARI_MISSING_SENTINEL = object()


class _FariJsonRawNum:
    def __init__(self, raw: str) -> None:
        self.raw = raw


def _fari_json_serialize(node: Any) -> str:
    if isinstance(node, _FariJsonRawNum):
        return node.raw
    if node is None or node is _FARI_MISSING_SENTINEL:
        return "null"
    if isinstance(node, bool):
        return "true" if node else "false"
    if isinstance(node, int):
        return str(node)
    if isinstance(node, float):
        return _fari_json_float(node)
    if isinstance(node, str):
        _fari_utf8_encode(node)
        return json.dumps(node, ensure_ascii=False)
    if isinstance(node, list):
        return "[" + ",".join(_fari_json_serialize(el) for el in node) + "]"
    if isinstance(node, dict):
        parts: list[str] = []
        for k in sorted(node.keys()):
            v = node[k]
            if v is _FARI_MISSING_SENTINEL:
                continue
            _fari_utf8_encode(k)
            parts.append(json.dumps(k, ensure_ascii=False) + ":" + _fari_json_serialize(v))
        return "{" + ",".join(parts) + "}"
    raise ValueError("unsupported JSON value")


def _fari_to_json_plain(val: Any, schema: dict[str, Any] | None) -> Any:
    s = _fari_resolve_schema(schema) if schema is not None else None
    if isinstance(val, FariJsonValue):
        if val.kind in ("missing", "null"):
            return None
        if val.kind == "number":
            if val.raw:
                return _FariJsonRawNum(val.raw)
            return val.value
        if val.kind in ("bool", "string"):
            return val.value
        if val.kind == "array":
            return [_fari_to_json_plain(el, None) for el in val.value]
        if val.kind == "object":
            obj: dict[str, Any] = {}
            for k, v in val.entries:
                obj[k] = _fari_to_json_plain(v, None)
            return obj
    if isinstance(val, FariJsonPresence):
        if val.state in ("missing", "null"):
            return None
        return _fari_to_json_plain(val.value, s["elem"] if s is not None and s["kind"] == "JsonPresence" else None)
    if s is None:
        if val is None or isinstance(val, (bool, int, float, str)):
            return val
        if isinstance(val, bytes):
            return list(val)
        if isinstance(val, (list, tuple)):
            return [_fari_to_json_plain(x, None) for x in val]
        if is_dataclass(val):
            return {k: _fari_to_json_plain(v, None) for k, v in sorted(val.__dict__.items()) if not k.startswith("__fari_")}
        return val
    kind = s["kind"]
    if kind == "Unit":
        return None
    if kind in ("Bool", "Int8", "Int16", "Int32", "UInt8", "UInt16", "UInt32", "Float64", "Utf8"):
        return val
    if kind in ("Int64", "UInt64"):
        return val
    if kind == "Fixed":
        return _FariJsonRawNum(_fari_fixed_to_decimal(val))
    if kind in ("Timestamp", "Duration"):
        return val.value
    if kind == "Bytes":
        return val.hex()
    if kind == "Seq":
        return [_fari_to_json_plain(x, s["elem"]) for x in val]
    if kind in ("Set", "Queue"):
        return [_fari_to_json_plain(x, s["elem"]) for x in val.items]
    if kind == "PQueue":
        return [[_fari_to_json_plain(x[0], s["elem"]), _fari_to_json_plain(x[1], s["priority"])] for x in val.items]
    if kind == "Map":
        obj = {}
        for k, v in val.entries:
            ks = k if isinstance(k, str) else str(k)
            obj[ks] = _fari_to_json_plain(v, s["elem"])
        return obj
    if kind == "Option":
        return _fari_to_json_plain(val.value, s["elem"]) if isinstance(val, FariSome) else None
    if kind == "Result":
        if isinstance(val, FariOk):
            return {"ok": _fari_to_json_plain(val.value, s["elem"])}
        return {"err": _fari_to_json_plain(val.error, s["err"])}
    if kind == "JsonPresence":
        if val.state in ("missing", "null"):
            return None
        return _fari_to_json_plain(val.value, s["elem"])
    if kind == "Tuple":
        return [_fari_to_json_plain(val[i], el_s) for i, el_s in enumerate(s["elems"])]
    if kind == "Record":
        obj = {}
        for f in sorted(s["fields"], key=lambda x: x["jsonName"]):
            fv = _fari_field(val, f["name"])
            fs = _fari_resolve_schema(f["type"])
            if fs and fs["kind"] == "JsonPresence" and isinstance(fv, FariJsonPresence) and fv.state == "missing":
                continue
            if f.get("omitIfMissing") and fs and fs["kind"] == "Option" and not isinstance(fv, FariSome):
                continue
            enc = _fari_to_json_plain(fv, f["type"])
            if enc is not _FARI_MISSING_SENTINEL:
                obj[f["jsonName"]] = enc
        return obj
    if kind == "Choice":
        vtag = getattr(val, "__fari_variant__", getattr(val, "tag", None))
        if s.get("jsonString"):
            return vtag
        obj = {"variant": vtag}
        for vd in s["variants"]:
            if vd["name"] == vtag:
                for f in vd["fields"]:
                    fv = _fari_field(val, f["name"])
                    fs = _fari_resolve_schema(f["type"])
                    if fs and fs["kind"] == "JsonPresence" and isinstance(fv, FariJsonPresence) and fv.state == "missing":
                        continue
                    if f.get("omitIfMissing") and fs and fs["kind"] == "Option" and not isinstance(fv, FariSome):
                        continue
                    enc = _fari_to_json_plain(fv, f["type"])
                    if enc is not _FARI_MISSING_SENTINEL:
                        obj[f["jsonName"]] = enc
                break
        return obj
    return _fari_to_json_plain(val, None)


def _fari_json_encode(val: Any, val_schema: dict[str, Any] | None, target_kind: str, out_max: int, err_val: Any) -> Result[Any, Any]:
    try:
        plain = _fari_to_json_plain(val, val_schema)
        txt = _fari_json_serialize(plain)
        raw = txt.encode("utf-8", errors="strict")
        if out_max > 0 and len(raw) > out_max:
            return _fari_err(err_val)
        return _fari_ok(raw if target_kind == "Bytes" else txt)
    except Exception:
        return _fari_err(err_val)


def _fari_decode_json_ast(ast: FariJsonValue | None, schema: dict[str, Any] | None) -> Any:
    s = _fari_resolve_schema(schema)
    if s is None:
        raise ValueError("unresolved target schema")
    kind = s["kind"]
    if kind == "JsonValue":
        if ast is None or ast.kind == "missing":
            raise ValueError("JsonValue cannot hold Missing")
        _fari_validate_json_val(ast, 1, s.get("maxDepth", 0), [0], s.get("max", 0), "json_decode")
        return ast
    if kind == "JsonPresence":
        if ast is None or ast.kind == "missing":
            return FariJsonPresence(state="missing")
        if ast.kind == "null":
            return FariJsonPresence(state="null")
        return FariJsonPresence(state="value", value=_fari_decode_json_ast(ast, s["elem"]))
    if ast is None or ast.kind == "missing":
        raise ValueError("missing required value")
    if kind == "Unit":
        if ast.kind != "null":
            raise ValueError("expected null for Unit")
        return None
    if kind == "Bool":
        if ast.kind != "bool":
            raise ValueError("expected bool")
        return ast.value
    if kind in _FARI_INT_LIMITS:
        if ast.kind != "number":
            raise ValueError(f"expected JSON number for {kind}")
        lex = ast.raw if ast.raw else str(ast.value)
        if not re.fullmatch(r"-?[0-9]+", lex):
            raise ValueError("expected integer number")
        iv = int(lex, 10)
        return _fari_fit_int(kind, iv, "checked")
    if kind == "Float64":
        if ast.kind != "number":
            raise ValueError("expected number")
        fv = float(ast.raw) if ast.raw else float(ast.value)
        return _fari_float_guard(fv, s["nan"], s["inf"])
    if kind == "Utf8":
        if ast.kind != "string":
            raise ValueError("expected string")
        bl = len(_fari_utf8_encode(ast.value))
        if bl < s["min"] or (s["max"] > 0 and bl > s["max"]):
            raise ValueError("string byte length out of bounds")
        return ast.value
    if kind == "Bytes":
        if ast.kind != "string":
            raise ValueError("expected JSON hex string for Bytes")
        res = _fari_bytes_hex_decode(ast.value, s["min"], s["max"], "hex")
        if isinstance(res, FariErr):
            raise ValueError("invalid bytes")
        return res.value
    if kind == "Fixed":
        if ast.kind != "number":
            raise ValueError("expected JSON number for Fixed")
        lex = ast.raw if ast.raw else str(ast.value)
        return _fari_fixed_from_decimal_str(lex, s["scale"], s["precision"], s.get("rounding", "half_even"), "checked")
    if kind in ("Timestamp", "Duration"):
        if ast.kind != "number":
            raise ValueError(f"expected JSON integer for {kind}")
        lex = ast.raw if ast.raw else str(ast.value)
        if not re.fullmatch(r"-?[0-9]+", lex):
            raise ValueError("expected integer time value")
        return _fari_time_make("timestamp" if kind == "Timestamp" else "duration", int(lex, 10), s["unit"])
    if kind == "Option":
        if ast.kind == "null":
            return _fari_none()
        return _fari_some(_fari_decode_json_ast(ast, s["elem"]))
    if kind == "Result":
        if ast.kind != "object" or len(ast.entries) != 1:
            raise ValueError("expected single-key Result object")
        rk, rv = ast.entries[0]
        if rk == "ok":
            return _fari_ok(_fari_decode_json_ast(rv, s["elem"]))
        if rk == "err":
            return _fari_err(_fari_decode_json_ast(rv, s["err"]))
        raise ValueError("expected Result key ok or err")
    if kind == "Seq":
        if ast.kind != "array":
            raise ValueError("expected array for Seq")
        if len(ast.value) < s["min"] or (s["max"] > 0 and len(ast.value) > s["max"]):
            raise ValueError("Seq length out of bounds")
        return [_fari_decode_json_ast(el, s["elem"]) for el in ast.value]
    if kind == "Map":
        if ast.kind != "object":
            raise ValueError("expected JSON object for Map")
        if s["max"] > 0 and len(ast.entries) > s["max"]:
            raise ValueError("Map length exceeds max")
        mp = _fari_map_new(s["max"])
        for k, v in ast.entries:
            kv = _fari_decode_json_ast(FariJsonValue(kind="string", value=k), s["key"])
            mp = _fari_map_put(mp, kv, _fari_decode_json_ast(v, s["elem"]), s["max"], "plain", None)
        return mp
    if kind == "Set":
        if ast.kind != "array":
            raise ValueError("expected array for Set")
        st = _fari_set_new(s["max"])
        for item in ast.value:
            st = _fari_set_add(st, _fari_decode_json_ast(item, s["elem"]), s["max"], "plain", None)
        return st
    if kind == "Queue":
        if ast.kind != "array":
            raise ValueError("expected array for Queue")
        q = _fari_queue_new(s["max"])
        for item in ast.value:
            q = _fari_queue_push(q, _fari_decode_json_ast(item, s["elem"]), s["max"], "plain", None)
        return q
    if kind == "PQueue":
        if ast.kind != "array":
            raise ValueError("expected array for PQueue")
        pq = _fari_pqueue_new(s["max"], s.get("order", "asc"))
        has_prio = s.get("priority") is not None
        for item in ast.value:
            if has_prio:
                if item.kind != "array" or len(item.value) != 2:
                    raise ValueError("expected [elem, prio] pair")
                pq = _fari_pqueue_push(pq, _fari_decode_json_ast(item.value[0], s["elem"]), _fari_decode_json_ast(item.value[1], s["priority"]), True, s["max"], "plain", None)
            else:
                pq = _fari_pqueue_push(pq, _fari_decode_json_ast(item, s["elem"]), None, False, s["max"], "plain", None)
        return pq
    if kind == "Tuple":
        if ast.kind != "array" or len(ast.value) != len(s["elems"]):
            raise ValueError("expected Tuple array")
        return tuple(_fari_decode_json_ast(ast.value[i], es) for i, es in enumerate(s["elems"]))
    if kind == "Record":
        if ast.kind != "object":
            raise ValueError("expected object for Record")
        m = dict(ast.entries)
        if s.get("jsonClosed") and set(m) - {f["jsonName"] for f in s["fields"]}:
            raise ValueError("undeclared JSON key for Record")
        ctor = globals().get(s["name"]) if s.get("name") else None
        kwargs: dict[str, Any] = {}
        for f in s["fields"]:
            raw_f = m.get(f["jsonName"], _FARI_JSON_MISSING)
            fs = _fari_resolve_schema(f["type"])
            if fs and fs["kind"] == "JsonPresence":
                kwargs[f["name"]] = _fari_decode_json_ast(raw_f, f["type"])
            elif f.get("omitIfMissing") and fs and fs["kind"] == "Option" and raw_f.kind == "missing":
                kwargs[f["name"]] = _fari_none()
            else:
                if raw_f.kind == "missing":
                    raise ValueError(f"missing field {f['jsonName']}")
                kwargs[f["name"]] = _fari_decode_json_ast(raw_f, f["type"])
        return ctor(**kwargs) if ctor is not None else kwargs
    if kind == "Choice" and s.get("jsonString"):
        if ast.kind != "string":
            raise ValueError("expected string for Choice")
        for vd in s["variants"]:
            if vd["name"] == ast.value:
                ctor = globals().get(f"{s['name']}_{vd['name']}") if s.get("name") else None
                return ctor() if ctor is not None else {"tag": vd["name"]}
        raise ValueError(f"unknown Choice variant {ast.value}")
    if kind == "Choice":
        if ast.kind != "object":
            raise ValueError("expected object for Choice")
        m = dict(ast.entries)
        var_n = m.get("variant")
        if var_n is None or var_n.kind != "string":
            raise ValueError("missing Choice.variant")
        for vd in s["variants"]:
            if vd["name"] == var_n.value:
                has_tag_json = any(f["jsonName"] == "tag" for f in vd["fields"])
                if "tag" in m and not has_tag_json:
                    raise ValueError("undeclared Choice alias tag")
                cname = f"{s['name']}_{vd['name']}" if s.get("name") else ""
                ctor = globals().get(cname) if cname else None
                kwargs = {}
                for f in vd["fields"]:
                    raw_f = m.get(f["jsonName"], _FARI_JSON_MISSING)
                    fs = _fari_resolve_schema(f["type"])
                    if fs and fs["kind"] == "JsonPresence":
                        kwargs[f["name"]] = _fari_decode_json_ast(raw_f, f["type"])
                    elif f.get("omitIfMissing") and fs and fs["kind"] == "Option" and raw_f.kind == "missing":
                        kwargs[f["name"]] = _fari_none()
                    else:
                        if raw_f.kind == "missing":
                            raise ValueError(f"missing variant field {f['jsonName']}")
                        kwargs[f["name"]] = _fari_decode_json_ast(raw_f, f["type"])
                return ctor(**kwargs) if ctor is not None else {"tag": vd["name"], **kwargs}
        raise ValueError(f"unknown Choice variant {var_n.value}")
    raise ValueError(f"unsupported decode schema {kind}")


def _fari_json_decode(inp: Any, target_schema: dict[str, Any] | None, err_val: Any) -> Result[Any, Any]:
    try:
        if isinstance(inp, FariJsonValue):
            ast = inp
        else:
            txt = inp
            if isinstance(inp, (bytes, bytearray)):
                txt = bytes(inp).decode("utf-8", errors="strict")
            s = _fari_resolve_schema(target_schema)
            max_d = s.get("maxDepth", 0) if s and s.get("kind") == "JsonValue" else 0
            max_n = s.get("max", 0) if s and s.get("kind") == "JsonValue" else 0
            ast = _fari_parse_json_ast(txt, max_d, max_n)
        return _fari_ok(_fari_decode_json_ast(ast, target_schema))
    except Exception:
        return _fari_err(err_val)


def _fari_json_lookup_field(val: FariJsonValue, field_name: str) -> FariJsonValue:
    if not isinstance(val, FariJsonValue):
        _fari_fail("F5-JSON", "expected FariJsonValue")
    if val.kind != "object":
        return _FARI_JSON_MISSING
    for k, v in val.entries:
        if k == field_name:
            return v
    return _FARI_JSON_MISSING


def _fari_json_presence_of(val: FariJsonValue, field_name: str, has_field: bool, elem_schema: dict[str, Any] | None) -> FariJsonPresence[Any]:
    target = _fari_json_lookup_field(val, field_name) if has_field else val
    if not isinstance(target, FariJsonValue):
        _fari_fail("F5-JSON", "expected FariJsonValue")
    if target.kind == "missing":
        return FariJsonPresence(state="missing")
    if target.kind == "null":
        return FariJsonPresence(state="null")
    try:
        decoded = _fari_decode_json_ast(target, elem_schema) if elem_schema else target
        return FariJsonPresence(state="value", value=decoded)
    except Exception as ex:
        _fari_fail("F5-JSON", str(ex))


def _fari_json_get_field(val: FariJsonValue, field_name: str, out_kind: str, elem_schema: dict[str, Any] | None) -> Any:
    f = _fari_json_lookup_field(val, field_name)
    if out_kind == "JsonPresence":
        return _fari_json_presence_of(f, "", False, elem_schema)
    if out_kind == "Option":
        if f.kind in ("missing", "null"):
            return _fari_none()
        try:
            return _fari_some(_fari_decode_json_ast(f, elem_schema) if elem_schema else f)
        except Exception:
            return _fari_none()
    if f.kind in ("missing", "null"):
        return _FARI_JSON_NULL
    return f


def _fari_validate_json_val(val: Any, depth: int, max_depth: int, nodes_ref: list[int], max_nodes: int, path: str) -> None:
    if not isinstance(val, FariJsonValue):
        _fari_fail("F5-TYPE", f"{path}: expected FariJsonValue")
    if val.kind == "missing":
        _fari_fail("F5-TYPE", f"{path}: JsonValue cannot hold Missing (use JsonPresence)")
    nodes_ref[0] += 1
    if max_depth > 0 and depth > max_depth:
        _fari_fail("F5-BOUND", f"{path}: json maxDepth exceeded")
    if max_nodes > 0 and nodes_ref[0] > max_nodes:
        _fari_fail("F5-BOUND", f"{path}: json maxNodes exceeded")
    if val.kind == "null":
        return
    if val.kind == "bool":
        if not isinstance(val.value, bool):
            _fari_fail("F5-TYPE", f"{path}: invalid JsonBool")
        return
    if val.kind == "number":
        if val.raw:
            if not _FARI_JSON_NUM_RE.fullmatch(val.raw):
                _fari_fail("F5-JSON", f"{path}: invalid JsonNumber")
        elif isinstance(val.value, bool) or not isinstance(val.value, (int, float)) or (isinstance(val.value, float) and not math.isfinite(val.value)):
            _fari_fail("F5-JSON", f"{path}: non-finite JsonNumber")
        return
    if val.kind == "string":
        _fari_utf8_encode(val.value)
        return
    if val.kind == "array":
        for i, el in enumerate(val.value):
            _fari_validate_json_val(el, depth + 1, max_depth, nodes_ref, max_nodes, f"{path}[{i}]")
        return
    if val.kind == "object":
        for k, v in val.entries:
            _fari_utf8_encode(k)
            _fari_validate_json_val(v, depth + 1, max_depth, nodes_ref, max_nodes, f"{path}.{k}")
        return
    _fari_fail("F5-TYPE", f"{path}: invalid JsonKind {val.kind}")


def _fari_validate(schema: dict[str, Any] | None, val: Any, path: str) -> Any:
    s = _fari_resolve_schema(schema) if schema is not None else None
    if s is None:
        return val
    kind = s["kind"]
    if kind == "Unit":
        if val is not None:
            _fari_fail("F5-TYPE", f"{path}: expected None for Unit")
        return None
    if kind == "Never":
        _fari_fail("F5-TYPE", f"{path}: cannot inhabit Never")
    if kind == "Bool":
        if not isinstance(val, bool):
            _fari_fail("F5-TYPE", f"{path}: expected bool")
        return val
    if kind in _FARI_INT_LIMITS:
        if isinstance(val, bool) or not isinstance(val, int):
            _fari_fail("F5-TYPE", f"{path}: expected {kind} int, got {type(val).__name__}")
        return _fari_fit_int(kind, val, "checked")
    if kind == "Fixed":
        if not isinstance(val, FariFixed):
            _fari_fail("F5-TYPE", f"{path}: expected FariFixed")
        if val.scale != s["scale"]:
            _fari_fail("F5-TYPE", f"{path}: Fixed scale mismatch")
        _fari_fixed_make(val.value, s["scale"], s["precision"], "checked")
        return val
    if kind == "Float64":
        return _fari_float_guard(val, s["nan"], s["inf"])
    if kind == "Timestamp":
        if not isinstance(val, FariTimestamp) or val.unit not in _FARI_TIME_NS:
            _fari_fail("F5-TYPE", f"{path}: expected FariTimestamp")
        if s.get("unit") and val.unit != s["unit"]:
            _fari_fail("F5-UNIT", f"{path}: unit mismatch {val.unit} vs {s['unit']}")
        _fari_fit_int("Int64", val.value, "checked")
        return val
    if kind == "Duration":
        if not isinstance(val, FariDuration) or val.unit not in _FARI_TIME_NS:
            _fari_fail("F5-TYPE", f"{path}: expected FariDuration")
        if s.get("unit") and val.unit != s["unit"]:
            _fari_fail("F5-UNIT", f"{path}: unit mismatch {val.unit} vs {s['unit']}")
        _fari_fit_int("Int64", val.value, "checked")
        return val
    if kind == "Utf8":
        bl = len(_fari_utf8_encode(val))
        if bl < s["min"] or (s["max"] > 0 and bl > s["max"]):
            _fari_fail("F5-BOUND", f"{path}: utf8 byte length {bl} outside [{s['min']}, {s['max']}]")
        return val
    if kind == "Bytes":
        if isinstance(val, bool) or not isinstance(val, bytes):
            _fari_fail("F5-TYPE", f"{path}: expected bytes")
        if len(val) < s["min"] or (s["max"] > 0 and len(val) > s["max"]):
            _fari_fail("F5-BOUND", f"{path}: bytes length {len(val)} outside [{s['min']}, {s['max']}]")
        return val
    if kind == "Seq":
        if not isinstance(val, list):
            _fari_fail("F5-TYPE", f"{path}: expected list for Seq")
        if len(val) < s["min"] or (s["max"] > 0 and len(val) > s["max"]):
            _fari_fail("F5-BOUND", f"{path}: seq length {len(val)} outside [{s['min']}, {s['max']}]")
        for i, el in enumerate(val):
            _fari_validate(s["elem"], el, f"{path}[{i}]")
        return val
    if kind == "Map":
        if not isinstance(val, FariMap):
            _fari_fail("F5-TYPE", f"{path}: expected FariMap")
        if s["max"] > 0 and len(val.entries) > s["max"]:
            _fari_fail("F5-BOUND", f"{path}: map length exceeds max {s['max']}")
        for i, (k, v) in enumerate(val.entries):
            _fari_validate(s["key"], k, f"{path}.key[{i}]")
            _fari_validate(s["elem"], v, f"{path}.val[{i}]")
        return val
    if kind == "Set":
        if not isinstance(val, FariSet):
            _fari_fail("F5-TYPE", f"{path}: expected FariSet")
        if s["max"] > 0 and len(val.items) > s["max"]:
            _fari_fail("F5-BOUND", f"{path}: set length exceeds max {s['max']}")
        for i, el in enumerate(val.items):
            _fari_validate(s["elem"], el, f"{path}[{i}]")
        return val
    if kind == "Queue":
        if not isinstance(val, FariQueue):
            _fari_fail("F5-TYPE", f"{path}: expected FariQueue")
        if s["max"] > 0 and len(val.items) > s["max"]:
            _fari_fail("F5-BOUND", f"{path}: queue length exceeds max {s['max']}")
        for i, el in enumerate(val.items):
            _fari_validate(s["elem"], el, f"{path}[{i}]")
        return val
    if kind == "PQueue":
        if not isinstance(val, FariPQueue):
            _fari_fail("F5-TYPE", f"{path}: expected FariPQueue")
        if s["max"] > 0 and len(val.items) > s["max"]:
            _fari_fail("F5-BOUND", f"{path}: pqueue length exceeds max {s['max']}")
        for i, item in enumerate(val.items):
            _fari_validate(s["elem"], item[0], f"{path}[{i}].elem")
            if s.get("priority") is not None:
                _fari_validate(s["priority"], item[1], f"{path}[{i}].prio")
        return val
    if kind == "Arena":
        if not isinstance(val, FariArena):
            _fari_fail("F5-TYPE", f"{path}: expected FariArena")
        if s["max"] > 0 and len(val.items) > s["max"]:
            _fari_fail("F5-BOUND", f"{path}: arena length exceeds max {s['max']}")
        for i, el in enumerate(val.items):
            _fari_validate(s["elem"], el, f"{path}[{i}]")
        return val
    if kind == "Ref":
        if not isinstance(val, FariRef) or isinstance(val.index, bool) or val.index < 0:
            _fari_fail("F5-TYPE", f"{path}: expected FariRef")
        return val
    if kind == "Option":
        if isinstance(val, FariNone):
            return val
        if isinstance(val, FariSome):
            _fari_validate(s["elem"], val.value, f"{path}.some")
            return val
        _fari_fail("F5-TYPE", f"{path}: expected Option")
    if kind == "Result":
        if isinstance(val, FariOk):
            _fari_validate(s["elem"], val.value, f"{path}.ok")
            return val
        if isinstance(val, FariErr):
            _fari_validate(s["err"], val.error, f"{path}.err")
            return val
        _fari_fail("F5-TYPE", f"{path}: expected Result")
    if kind == "JsonPresence":
        if not isinstance(val, FariJsonPresence) or val.state not in ("missing", "null", "value"):
            _fari_fail("F5-TYPE", f"{path}: expected FariJsonPresence")
        if val.state == "value":
            _fari_validate(s["elem"], val.value, f"{path}.value")
        return val
    if kind == "JsonValue":
        _fari_validate_json_val(val, 1, s.get("maxDepth", 0), [0], s.get("max", 0), path)
        return val
    if kind == "Tuple":
        if not isinstance(val, tuple) or len(val) != len(s["elems"]):
            _fari_fail("F5-TYPE", f"{path}: expected Tuple of len {len(s['elems'])}")
        for i, es in enumerate(s["elems"]):
            _fari_validate(es, val[i], f"{path}[{i}]")
        return val
    if kind == "Record":
        if is_dataclass(val):
            for f in s["fields"]:
                if not hasattr(val, f["name"]):
                    _fari_fail("F5-TYPE", f"{path}: missing field {f['name']}")
                _fari_validate(f["type"], getattr(val, f["name"]), f"{path}.{f['name']}")
            return val
        if isinstance(val, dict):
            for f in s["fields"]:
                if f["name"] not in val:
                    _fari_fail("F5-TYPE", f"{path}: missing field {f['name']}")
                _fari_validate(f["type"], val[f["name"]], f"{path}.{f['name']}")
            return val
        _fari_fail("F5-TYPE", f"{path}: expected Record")
    if kind == "Choice":
        vtag = None
        if is_dataclass(val) and hasattr(val, "__fari_variant__"):
            ch_name = getattr(val, "__fari_choice__", "")
            if s.get("name") and ch_name and ch_name != s["name"]:
                _fari_fail("F5-TYPE", f"{path}: wrong Choice {ch_name}")
            vtag = getattr(val, "__fari_variant__")
        elif isinstance(val, dict) and isinstance(val.get("tag"), str):
            vtag = val["tag"]
        else:
            _fari_fail("F5-TYPE", f"{path}: expected Choice")
        for vd in s["variants"]:
            if vd["name"] == vtag:
                for f in vd["fields"]:
                    if is_dataclass(val):
                        if not hasattr(val, f["name"]):
                            _fari_fail("F5-TYPE", f"{path}: missing variant field {f['name']}")
                        fv = getattr(val, f["name"])
                    else:
                        if f["name"] not in val:
                            _fari_fail("F5-TYPE", f"{path}: missing variant field {f['name']}")
                        fv = val[f["name"]]
                    _fari_validate(f["type"], fv, f"{path}.{vtag}.{f['name']}")
                return val
        _fari_fail("F5-TYPE", f"{path}: unknown Choice variant {vtag}")
    if kind == "Closure":
        if not isinstance(val, FariClosure):
            _fari_fail("F5-TYPE", f"{path}: expected FariClosure")
        return val
    return val
`
