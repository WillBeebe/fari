package emitpy

const pyRuntimeData = `# --- Immutable bounded collections (Seq, Map, Set, Queue, PQueue, Arena/Ref) ---
@dataclass(frozen=True)
class FariMap(Generic[K, V]):
    max: int
    entries: tuple[tuple[Any, Any], ...]


@dataclass(frozen=True)
class FariSet(Generic[T]):
    max: int
    items: tuple[Any, ...]


@dataclass(frozen=True)
class FariQueue(Generic[T]):
    max: int
    items: tuple[Any, ...]


@dataclass(frozen=True)
class FariPQueue(Generic[T, P]):
    max: int
    order: str
    next_seq: int
    items: tuple[tuple[Any, Any, int], ...]


@dataclass(frozen=True)
class FariArena(Generic[T]):
    name: str
    max: int
    items: tuple[Any, ...]


@dataclass(frozen=True)
class FariRef(Generic[T]):
    arena: str
    index: int


def _fari_idx(idx: Any, kind: str) -> int:
    if isinstance(idx, bool) or not isinstance(idx, int):
        _fari_fail("F5-TYPE", f"invalid index for {kind}")
    return idx


def _fari_seq_get(seq: list[Any], idx: Any, mode: str, err_val: Any) -> Any:
    i = _fari_idx(idx, "seq_get")
    ok = 0 <= i < len(seq)
    if mode == "option":
        return _fari_some(seq[i]) if ok else _fari_none()
    if mode == "result":
        return _fari_ok(seq[i]) if ok else _fari_err(err_val)
    if not ok:
        _fari_fail("F5-BOUND", f"seq_get index out of bounds: {i}")
    return seq[i]


def _fari_seq_slice(seq: list[Any], s_idx: Any, e_idx: Any, out_max: int, mode: str, err_val: Any) -> Any:
    s = _fari_idx(s_idx, "seq_slice")
    e = _fari_idx(e_idx, "seq_slice")
    valid = 0 <= s <= e <= len(seq) and (out_max <= 0 or (e - s) <= out_max)
    if not valid:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"seq_slice out of bounds [{s}:{e}] on len {len(seq)}")
    out = list(seq[s:e])
    return _fari_ok(out) if mode == "result" else out


def _fari_seq_append(seq: list[Any], elem: Any, out_max: int, mode: str, err_val: Any) -> Any:
    if out_max > 0 and len(seq) + 1 > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"seq_append exceeds max capacity {out_max}")
    out = [*seq, elem]
    return _fari_ok(out) if mode == "result" else out


def _fari_seq_concat(a: list[Any], b: list[Any], out_max: int, mode: str, err_val: Any) -> Any:
    if out_max > 0 and len(a) + len(b) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"seq_concat exceeds max capacity {out_max}")
    out = [*a, *b]
    return _fari_ok(out) if mode == "result" else out


def _fari_seq_reverse(seq: list[Any]) -> list[Any]:
    return list(reversed(seq))


def _fari_seq_distinct(seq: list[Any]) -> list[Any]:
    out: list[Any] = []
    for item in seq:
        if not any(_fari_eq(prev, item) for prev in out):
            out.append(item)
    return out


class _FariKeyBox:
    __slots__ = ("val",)

    def __init__(self, val: Any) -> None:
        self.val = val

    def __lt__(self, other: _FariKeyBox) -> bool:
        return _fari_cmp(self.val, other.val) < 0

    def __eq__(self, other: object) -> bool:
        if not isinstance(other, _FariKeyBox):
            return False
        return _fari_cmp(self.val, other.val) == 0


def _fari_seq_sort(seq: list[Any], order: str, cmp_or_key: Callable[..., Any] | None, kind: str) -> list[Any]:
    from functools import cmp_to_key
    if kind == "cmp" and cmp_or_key is not None:
        def _cmp(a: Any, b: Any) -> int:
            r = cmp_or_key(a, b)
            if isinstance(r, bool):
                return -1 if r else (0 if _fari_eq(a, b) else 1)
            return -1 if r < 0 else (1 if r > 0 else 0)
        return sorted(seq, key=cmp_to_key(_cmp))
    rev = order == "desc"
    if kind == "key" and cmp_or_key is not None:
        dec = [(_FariKeyBox(cmp_or_key(v)), i, v) for i, v in enumerate(seq)]
        if rev:
            # Sort key descending while keeping equal-key FIFO stability.
            dec.sort(key=cmp_to_key(lambda x, y: (-_fari_cmp(x[0].val, y[0].val)) or (-1 if x[1] < y[1] else (1 if x[1] > y[1] else 0))))
        else:
            dec.sort(key=lambda x: (x[0], x[1]))
        return [d[2] for d in dec]
    dec = [(_FariKeyBox(v), i, v) for i, v in enumerate(seq)]
    if rev:
        dec.sort(key=cmp_to_key(lambda x, y: (-_fari_cmp(x[0].val, y[0].val)) or (-1 if x[1] < y[1] else (1 if x[1] > y[1] else 0))))
    else:
        dec.sort(key=lambda x: (x[0], x[1]))
    return [d[2] for d in dec]


def _fari_seq_map(seq: list[Any], fn: Callable[[Any], Any]) -> list[Any]:
    return [fn(v) for v in seq]


def _fari_seq_filter(seq: list[Any], fn: Callable[[Any], bool]) -> list[Any]:
    return [v for v in seq if fn(v)]


def _fari_seq_partition(seq: list[Any], fn: Callable[[Any], bool]) -> tuple[list[Any], list[Any]]:
    t: list[Any] = []
    f: list[Any] = []
    for v in seq:
        if fn(v):
            t.append(v)
        else:
            f.append(v)
    return (t, f)


def _fari_seq_zip(a: list[Any], b: list[Any], out_max: int, mode: str, err_val: Any) -> Any:
    n = min(len(a), len(b))
    if out_max > 0 and n > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"seq_zip exceeds max capacity {out_max}")
    out = [(a[i], b[i]) for i in range(n)]
    return _fari_ok(out) if mode == "result" else out


# Deterministic Map
def _fari_map_new(max_cap: int) -> FariMap[Any, Any]:
    return FariMap(max=max_cap, entries=())


def _fari_map_search(entries: tuple[tuple[Any, Any], ...], k: Any) -> tuple[bool, int]:
    lo, hi = 0, len(entries) - 1
    while lo <= hi:
        mid = (lo + hi) >> 1
        c = _fari_cmp(entries[mid][0], k)
        if c == 0:
            return (True, mid)
        if c < 0:
            lo = mid + 1
        else:
            hi = mid - 1
    return (False, lo)


def _fari_map_get(m: FariMap[Any, Any], k: Any) -> Option[Any]:
    found, idx = _fari_map_search(m.entries, k)
    return _fari_some(m.entries[idx][1]) if found else _fari_none()


def _fari_map_has(m: FariMap[Any, Any], k: Any) -> bool:
    return _fari_map_search(m.entries, k)[0]


def _fari_map_put(m: FariMap[Any, Any], k: Any, v: Any, out_max: int, mode: str, err_val: Any) -> Any:
    cap = out_max if out_max > 0 else m.max
    found, idx = _fari_map_search(m.entries, k)
    if not found and cap > 0 and len(m.entries) + 1 > cap:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"map_put exceeds max capacity {cap}")
    nxt = list(m.entries)
    if found:
        nxt[idx] = (k, v)
    else:
        nxt.insert(idx, (k, v))
    res = FariMap(max=cap, entries=tuple(nxt))
    return _fari_ok(res) if mode == "result" else res


def _fari_map_delete(m: FariMap[Any, Any], k: Any) -> FariMap[Any, Any]:
    found, idx = _fari_map_search(m.entries, k)
    if not found:
        return m
    nxt = list(m.entries)
    nxt.pop(idx)
    return FariMap(max=m.max, entries=tuple(nxt))


def _fari_map_keys(m: FariMap[Any, Any]) -> list[Any]:
    return [k for k, _ in m.entries]


def _fari_map_entries(m: FariMap[Any, Any]) -> list[tuple[Any, Any]]:
    return list(m.entries)


def _fari_map_len(m: FariMap[Any, Any]) -> int:
    return len(m.entries)


# Deterministic Set
def _fari_set_new(max_cap: int) -> FariSet[Any]:
    return FariSet(max=max_cap, items=())


def _fari_set_search(items: tuple[Any, ...], v: Any) -> tuple[bool, int]:
    lo, hi = 0, len(items) - 1
    while lo <= hi:
        mid = (lo + hi) >> 1
        c = _fari_cmp(items[mid], v)
        if c == 0:
            return (True, mid)
        if c < 0:
            lo = mid + 1
        else:
            hi = mid - 1
    return (False, lo)


def _fari_set_has(s: FariSet[Any], v: Any) -> bool:
    return _fari_set_search(s.items, v)[0]


def _fari_set_add(s: FariSet[Any], v: Any, out_max: int, mode: str, err_val: Any) -> Any:
    cap = out_max if out_max > 0 else s.max
    found, idx = _fari_set_search(s.items, v)
    if not found and cap > 0 and len(s.items) + 1 > cap:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"set_add exceeds max capacity {cap}")
    nxt = list(s.items)
    if not found:
        nxt.insert(idx, v)
    res = FariSet(max=cap, items=tuple(nxt))
    return _fari_ok(res) if mode == "result" else res


def _fari_set_remove(s: FariSet[Any], v: Any) -> FariSet[Any]:
    found, idx = _fari_set_search(s.items, v)
    if not found:
        return s
    nxt = list(s.items)
    nxt.pop(idx)
    return FariSet(max=s.max, items=tuple(nxt))


def _fari_set_union(a: FariSet[Any], b: FariSet[Any], out_max: int, mode: str, err_val: Any) -> Any:
    cap = out_max if out_max > 0 else max(a.max, b.max)
    nxt: list[Any] = []
    i, j = 0, 0
    while i < len(a.items) or j < len(b.items):
        if j >= len(b.items):
            nxt.append(a.items[i]); i += 1
        elif i >= len(a.items):
            nxt.append(b.items[j]); j += 1
        else:
            c = _fari_cmp(a.items[i], b.items[j])
            if c < 0:
                nxt.append(a.items[i]); i += 1
            elif c > 0:
                nxt.append(b.items[j]); j += 1
            else:
                nxt.append(a.items[i]); i += 1; j += 1
        if cap > 0 and len(nxt) > cap:
            if mode == "result":
                return _fari_err(err_val)
            _fari_fail("F5-BOUND", f"set_union exceeds max capacity {cap}")
    res = FariSet(max=cap, items=tuple(nxt))
    return _fari_ok(res) if mode == "result" else res


def _fari_set_intersect(a: FariSet[Any], b: FariSet[Any], out_max: int) -> FariSet[Any]:
    cap = out_max if out_max > 0 else min(a.max, b.max)
    nxt: list[Any] = []
    i, j = 0, 0
    while i < len(a.items) and j < len(b.items):
        c = _fari_cmp(a.items[i], b.items[j])
        if c < 0:
            i += 1
        elif c > 0:
            j += 1
        else:
            nxt.append(a.items[i]); i += 1; j += 1
    return FariSet(max=cap, items=tuple(nxt))


def _fari_set_diff(a: FariSet[Any], b: FariSet[Any], out_max: int) -> FariSet[Any]:
    cap = out_max if out_max > 0 else a.max
    nxt: list[Any] = []
    i, j = 0, 0
    while i < len(a.items):
        if j >= len(b.items):
            nxt.append(a.items[i]); i += 1
            continue
        c = _fari_cmp(a.items[i], b.items[j])
        if c < 0:
            nxt.append(a.items[i]); i += 1
        elif c > 0:
            j += 1
        else:
            i += 1; j += 1
    return FariSet(max=cap, items=tuple(nxt))


def _fari_set_items(s: FariSet[Any]) -> list[Any]:
    return list(s.items)


def _fari_set_len(s: FariSet[Any]) -> int:
    return len(s.items)


# Deterministic Queue & PQueue
def _fari_queue_new(max_cap: int) -> FariQueue[Any]:
    return FariQueue(max=max_cap, items=())


def _fari_queue_push(q: FariQueue[Any], v: Any, out_max: int, mode: str, err_val: Any) -> Any:
    cap = out_max if out_max > 0 else q.max
    if cap > 0 and len(q.items) + 1 > cap:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"queue_push exceeds max capacity {cap}")
    res = FariQueue(max=cap, items=q.items + (v,))
    return _fari_ok(res) if mode == "result" else res


def _fari_queue_pop(q: FariQueue[Any], shape: str) -> Any:
    if not q.items:
        if shape in ("option_pair", "option"):
            return _fari_none()
        return (_fari_none(), q)
    elem = q.items[0]
    rest = FariQueue(max=q.max, items=q.items[1:])
    if shape == "option_pair":
        return _fari_some((elem, rest))
    if shape == "option":
        return _fari_some(elem)
    return (_fari_some(elem), rest)


def _fari_queue_peek(q: FariQueue[Any]) -> Option[Any]:
    return _fari_some(q.items[0]) if q.items else _fari_none()


def _fari_queue_len(q: FariQueue[Any]) -> int:
    return len(q.items)


def _fari_pqueue_new(max_cap: int, order: str) -> FariPQueue[Any, Any]:
    return FariPQueue(max=max_cap, order=order or "asc", next_seq=0, items=())


def _fari_pqueue_push(pq: FariPQueue[Any, Any], elem: Any, prio: Any, has_prio: bool, out_max: int, mode: str, err_val: Any) -> Any:
    cap = out_max if out_max > 0 else pq.max
    if cap > 0 and len(pq.items) + 1 > cap:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"pqueue_push exceeds max capacity {cap}")
    entry = (elem, prio, pq.next_seq)
    nxt = list(pq.items)
    insert_at = len(nxt)
    for i, cur in enumerate(nxt):
        c = _fari_cmp(prio, cur[1]) if has_prio else _fari_cmp(elem, cur[0])
        if pq.order == "desc":
            c = -c
        if c < 0 or (c == 0 and entry[2] < cur[2]):
            insert_at = i
            break
    nxt.insert(insert_at, entry)
    res = FariPQueue(max=cap, order=pq.order, next_seq=pq.next_seq + 1, items=tuple(nxt))
    return _fari_ok(res) if mode == "result" else res


def _fari_pqueue_pop(pq: FariPQueue[Any, Any], with_prio: bool, shape: str) -> Any:
    if not pq.items:
        if shape in ("option_pair", "option"):
            return _fari_none()
        return (_fari_none(), pq)
    head = pq.items[0]
    payload = (head[0], head[1]) if with_prio else head[0]
    rest = FariPQueue(max=pq.max, order=pq.order, next_seq=pq.next_seq, items=pq.items[1:])
    if shape == "option_pair":
        return _fari_some((payload, rest))
    if shape == "option":
        return _fari_some(payload)
    return (_fari_some(payload), rest)


def _fari_pqueue_peek(pq: FariPQueue[Any, Any], with_prio: bool) -> Option[Any]:
    if not pq.items:
        return _fari_none()
    head = pq.items[0]
    return _fari_some((head[0], head[1]) if with_prio else head[0])


def _fari_pqueue_len(pq: FariPQueue[Any, Any]) -> int:
    return len(pq.items)


# Bounded Arena & Ref
def _fari_arena_new(name: str, max_cap: int) -> FariArena[Any]:
    return FariArena(name=name, max=max_cap, items=())


def _fari_arena_alloc(ar: FariArena[Any], elem: Any, shape: str, err_val: Any) -> Any:
    if ar.max > 0 and len(ar.items) >= ar.max:
        if shape == "pair_result":
            return (ar, _fari_err(err_val))
        return _fari_err(err_val)
    ref = FariRef(arena=ar.name, index=len(ar.items))
    nxt = FariArena(name=ar.name, max=ar.max, items=ar.items + (elem,))
    if shape == "pair_result":
        return (nxt, _fari_ok(ref))
    if shape == "result_pair":
        return _fari_ok((nxt, ref))
    return _fari_ok(ref)


def _fari_arena_get(ar: FariArena[Any], ref: Any) -> Option[Any]:
    if not isinstance(ref, FariRef) or ref.arena != ar.name or ref.index < 0 or ref.index >= len(ar.items):
        return _fari_none()
    return _fari_some(ar.items[ref.index])


def _fari_arena_set(ar: FariArena[Any], ref: Any, elem: Any, is_result: bool, err_val: Any) -> Any:
    valid = isinstance(ref, FariRef) and ref.arena == ar.name and 0 <= ref.index < len(ar.items)
    if not valid:
        if is_result:
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", "arena_set invalid ref")
    items = list(ar.items)
    items[ref.index] = elem
    nxt = FariArena(name=ar.name, max=ar.max, items=tuple(items))
    return _fari_ok(nxt) if is_result else nxt


def _fari_arena_len(ar: FariArena[Any]) -> int:
    return len(ar.items)


# --- String & Bytes operations (UTF-8 byte vs Unicode scalar) ---
def _fari_str_byte_len(s: str) -> int:
    return len(_fari_utf8_encode(s))


def _fari_str_scalar_len(s: str) -> int:
    _fari_utf8_encode(s)
    return len(s)


def _fari_str_byte_at(s: str, idx: Any, mode: str, err_val: Any) -> Any:
    b = _fari_utf8_encode(s)
    i = _fari_idx(idx, "byte_at")
    ok = 0 <= i < len(b)
    if mode == "option":
        return _fari_some(b[i]) if ok else _fari_none()
    if mode == "result":
        return _fari_ok(b[i]) if ok else _fari_err(err_val)
    if not ok:
        _fari_fail("F5-BOUND", f"byte_at out of bounds: {i}")
    return b[i]


def _fari_str_scalar_at(s: str, idx: Any, mode: str, err_val: Any) -> Any:
    _fari_utf8_encode(s)
    i = _fari_idx(idx, "scalar_at")
    ok = 0 <= i < len(s)
    if mode == "option":
        return _fari_some(ord(s[i])) if ok else _fari_none()
    if mode == "result":
        return _fari_ok(ord(s[i])) if ok else _fari_err(err_val)
    if not ok:
        _fari_fail("F5-BOUND", f"scalar_at out of bounds: {i}")
    return ord(s[i])


def _fari_str_byte_slice(s: str, s_idx: Any, e_idx: Any, out_max: int, mode: str, err_val: Any) -> Any:
    b = _fari_utf8_encode(s)
    lo, hi = _fari_idx(s_idx, "byte_slice"), _fari_idx(e_idx, "byte_slice")
    if lo < 0 or hi < lo:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"byte_slice inverted range [{lo}:{hi}]")
    if lo > len(b):
        lo = len(b)
    if hi > len(b):
        hi = len(b)
    if out_max > 0 and hi - lo > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"byte_slice exceeds max bytes {out_max}")
    try:
        dec = b[lo:hi].decode("utf-8", errors="strict")
    except UnicodeDecodeError:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-UTF8", "byte_slice does not fall on valid UTF-8 boundary")
    return _fari_ok(dec) if mode == "result" else dec


def _fari_str_scalar_slice(s: str, s_idx: Any, e_idx: Any, out_max: int, mode: str, err_val: Any) -> Any:
    _fari_utf8_encode(s)
    lo, hi = _fari_idx(s_idx, "scalar_slice"), _fari_idx(e_idx, "scalar_slice")
    if lo < 0 or hi < lo:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"scalar_slice inverted range [{lo}:{hi}]")
    if lo > len(s):
        lo = len(s)
    if hi > len(s):
        hi = len(s)
    sub = s[lo:hi]
    if out_max > 0 and len(_fari_utf8_encode(sub)) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"scalar_slice exceeds max UTF-8 bytes {out_max}")
    return _fari_ok(sub) if mode == "result" else sub


_FARI_TRIM_WS = "\t\n\x0b\x0c\r \x85\xa0\u1680\u2000\u2001\u2002\u2003\u2004\u2005\u2006\u2007\u2008\u2009\u200a\u2028\u2029\u202f\u205f\u3000"


def _fari_str_trim(s: str, out_max: int, mode: str, err_val: Any) -> Any:
    _fari_utf8_encode(s)
    res = s.strip(_FARI_TRIM_WS)
    if out_max > 0 and len(_fari_utf8_encode(res)) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"str_trim exceeds max bytes {out_max}")
    return _fari_ok(res) if mode == "result" else res


def _fari_str_split(s: str, sep: str, max_seq: int, max_elem_bytes: int, mode: str = "plain", err_val: Any = None) -> Any:
    parts = list(s) if sep == "" else s.split(sep)
    if max_seq > 0 and len(parts) > max_seq:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", "str_split exceeds max elements")
    if max_elem_bytes > 0:
        for p in parts:
            if len(_fari_utf8_encode(p)) > max_elem_bytes:
                if mode == "result":
                    return _fari_err(err_val)
                _fari_fail("F5-BOUND", "str_split element exceeds max bytes")
    return _fari_ok(parts) if mode == "result" else parts


def _fari_str_join(seq: list[str], sep: str, out_max: int, mode: str, err_val: Any) -> Any:
    joined = sep.join(seq)
    if out_max > 0 and len(joined.encode("utf-8")) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"str_join exceeds max bytes {out_max}")
    return _fari_ok(joined) if mode == "result" else joined


def _fari_str_concat(a: str, b: str, out_max: int, mode: str, err_val: Any) -> Any:
    cat = a + b
    if out_max > 0 and len(cat.encode("utf-8")) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"str_concat exceeds max bytes {out_max}")
    return _fari_ok(cat) if mode == "result" else cat


def _fari_str_from_bytes(b: bytes, out_max: int, err_val: Any) -> Result[str, Any]:
    if not isinstance(b, (bytes, bytearray)):
        return _fari_err(err_val)
    if out_max > 0 and len(b) > out_max:
        return _fari_err(err_val)
    try:
        return _fari_ok(bytes(b).decode("utf-8", errors="strict"))
    except UnicodeDecodeError:
        return _fari_err(err_val)


def _fari_bytes_at(b: bytes, idx: Any, mode: str, err_val: Any) -> Any:
    i = _fari_idx(idx, "bytes_at")
    ok = 0 <= i < len(b)
    if mode == "option":
        return _fari_some(b[i]) if ok else _fari_none()
    if mode == "result":
        return _fari_ok(b[i]) if ok else _fari_err(err_val)
    if not ok:
        _fari_fail("F5-BOUND", f"bytes_at out of bounds: {i}")
    return b[i]


def _fari_bytes_slice(b: bytes, s_idx: Any, e_idx: Any, out_max: int, mode: str, err_val: Any) -> Any:
    lo, hi = _fari_idx(s_idx, "bytes_slice"), _fari_idx(e_idx, "bytes_slice")
    if lo < 0 or hi < lo:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", "bytes_slice inverted range")
    if lo > len(b):
        lo = len(b)
    if hi > len(b):
        hi = len(b)
    if out_max > 0 and hi - lo > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"bytes_slice exceeds max bytes {out_max}")
    out = b[lo:hi]
    return _fari_ok(out) if mode == "result" else out


def _fari_bytes_concat(a: bytes, b: bytes, out_max: int, mode: str, err_val: Any) -> Any:
    if out_max > 0 and len(a) + len(b) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", "bytes_concat exceeds max bytes")
    out = a + b
    return _fari_ok(out) if mode == "result" else out


def _fari_bytes_hex_encode(b: bytes, out_max: int, mode: str, err_val: Any) -> Any:
    h = b.hex()
    if out_max > 0 and len(h) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", "bytes_hex_encode exceeds max bytes")
    return _fari_ok(h) if mode == "result" else h


def _fari_bytes_hex_decode(s: str, out_max: int, err_val: Any) -> Result[bytes, Any]:
    if not isinstance(s, str) or len(s) % 2 != 0 or not re.fullmatch(r"[0-9a-fA-F]*", s):
        return _fari_err(err_val)
    try:
        out = bytes.fromhex(s)
    except ValueError:
        return _fari_err(err_val)
    if out_max > 0 and len(out) > out_max:
        return _fari_err(err_val)
    return _fari_ok(out)


# --- Bounded Regex helpers ---
def _fari_check_regex_input(s: str, max_input: int, max_steps: int, mode: str, err_val: Any) -> bool:
    bl = len(_fari_utf8_encode(s))
    if max_input > 0 and bl > max_input:
        if mode == "result":
            return False
        _fari_fail("F5-BOUND", f"regex input exceeds max_input_bytes {max_input}")
    if max_steps > 0 and (bl + 1) > max_steps:
        if mode == "result":
            return False
        _fari_fail("F5-BOUND", f"regex steps exceed max_steps {max_steps}")
    return True


def _fari_regex_match(pat: str, s: str, max_input: int, max_steps: int) -> bool:
    _fari_check_regex_input(s, max_input, max_steps, "plain", None)
    return re.search(pat, s) is not None


def _fari_regex_find(pat: str, s: str, max_input: int, max_steps: int, out_max: int, mode: str, err_val: Any) -> Any:
    if not _fari_check_regex_input(s, max_input, max_steps, mode, err_val):
        return _fari_err(err_val)
    m = re.search(pat, s)
    if not m:
        return _fari_ok(_fari_none()) if mode == "result" else _fari_none()
    matched = m.group(0)
    if out_max > 0 and len(_fari_utf8_encode(matched)) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"regex_find match exceeds max bytes {out_max}")
    opt = _fari_some(matched)
    return _fari_ok(opt) if mode == "result" else opt


def _fari_regex_capture(
    pat: str, s: str, max_input: int, max_steps: int,
    seq_max: int, elem_max: int, want_option: bool, elem_is_opt: bool,
    mode: str, err_val: Any,
) -> Any:
    if not _fari_check_regex_input(s, max_input, max_steps, mode, err_val):
        return _fari_err(err_val)
    m = re.search(pat, s)
    if not m:
        empty: Any = _fari_none() if want_option else []
        return _fari_ok(empty) if mode == "result" else empty
    raw_groups = (m.group(0), *m.groups())
    if seq_max > 0 and len(raw_groups) > seq_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"regex_capture groups exceed Seq max {seq_max}")
    groups: list[Any] = []
    for g in raw_groups:
        if g is None:
            groups.append(_fari_none() if elem_is_opt else "")
            continue
        if elem_max > 0 and len(_fari_utf8_encode(g)) > elem_max:
            if mode == "result":
                return _fari_err(err_val)
            _fari_fail("F5-BOUND", f"regex_capture group exceeds Utf8 max {elem_max}")
        groups.append(_fari_some(g) if elem_is_opt else g)
    out: Any = _fari_some(groups) if want_option else groups
    return _fari_ok(out) if mode == "result" else out


def _fari_regex_replace(pat: str, s: str, repl: str, max_input: int, max_steps: int, out_max: int, mode: str, err_val: Any) -> Any:
    if not _fari_check_regex_input(s, max_input, max_steps, mode, err_val):
        return _fari_err(err_val)
    _fari_utf8_encode(repl)
    def _expand(m: re.Match[str]) -> str:
        out: list[str] = []
        i = 0
        n = len(repl)
        gd = m.groupdict()
        def _resolve_group(name: str) -> str:
            if name in gd:
                g = gd[name]
                return "" if g is None else g
            if re.fullmatch(r"[0-9]+", name):
                idx = int(name, 10)
                g = m.group(0) if idx == 0 else (m.group(idx) if idx <= len(m.groups()) else "")
                return "" if g is None else g
            return ""
        while i < n:
            if repl[i] != "$" or i + 1 >= n:
                out.append(repl[i])
                i += 1
                continue
            nx = repl[i + 1]
            if nx == "$":
                out.append("$")
                i += 2
                continue
            if nx == "{":
                end = repl.find("}", i + 2)
                if end > i + 2:
                    out.append(_resolve_group(repl[i + 2:end]))
                    i = end + 1
                    continue
                out.append("$")
                i += 1
                continue
            j = i + 1
            while j < n and (repl[j] == "_" or repl[j].isalnum()):
                j += 1
            if j > i + 1:
                out.append(_resolve_group(repl[i + 1:j]))
                i = j
                continue
            out.append("$")
            i += 1
        return "".join(out)
    res = re.sub(pat, _expand, s)
    if out_max > 0 and len(_fari_utf8_encode(res)) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"regex_replace exceeds max bytes {out_max}")
    return _fari_ok(res) if mode == "result" else res
`
