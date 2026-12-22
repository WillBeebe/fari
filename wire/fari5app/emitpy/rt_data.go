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
    return len(s.encode("utf-8"))


def _fari_str_scalar_len(s: str) -> int:
    return len(s)


def _fari_str_byte_at(s: str, idx: Any, mode: str, err_val: Any) -> Any:
    b = s.encode("utf-8")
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
    b = s.encode("utf-8")
    lo, hi = _fari_idx(s_idx, "byte_slice"), _fari_idx(e_idx, "byte_slice")
    if lo < 0 or hi < lo or hi > len(b) or (out_max > 0 and hi - lo > out_max):
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"byte_slice out of bounds [{lo}:{hi}]")
    try:
        dec = b[lo:hi].decode("utf-8", errors="strict")
    except UnicodeDecodeError:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-UTF8", "byte_slice does not fall on valid UTF-8 boundary")
    return _fari_ok(dec) if mode == "result" else dec


def _fari_str_scalar_slice(s: str, s_idx: Any, e_idx: Any, out_max: int, mode: str, err_val: Any) -> Any:
    lo, hi = _fari_idx(s_idx, "scalar_slice"), _fari_idx(e_idx, "scalar_slice")
    if lo < 0 or hi < lo or hi > len(s):
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"scalar_slice out of bounds [{lo}:{hi}]")
    sub = s[lo:hi]
    if out_max > 0 and len(sub.encode("utf-8")) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"scalar_slice exceeds max UTF-8 bytes {out_max}")
    return _fari_ok(sub) if mode == "result" else sub


def _fari_str_split(s: str, sep: str, max_seq: int, max_elem_bytes: int) -> list[str]:
    parts = list(s) if sep == "" else s.split(sep)
    if max_seq > 0 and len(parts) > max_seq:
        _fari_fail("F5-BOUND", "str_split exceeds max elements")
    if max_elem_bytes > 0:
        for p in parts:
            if len(p.encode("utf-8")) > max_elem_bytes:
                _fari_fail("F5-BOUND", "str_split element exceeds max bytes")
    return parts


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
    if lo < 0 or hi < lo or hi > len(b) or (out_max > 0 and hi - lo > out_max):
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", "bytes_slice out of bounds")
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
    if not isinstance(s, str) or len(s) % 2 != 0:
        return _fari_err(err_val)
    try:
        out = bytes.fromhex(s)
    except ValueError:
        return _fari_err(err_val)
    if out_max > 0 and len(out) > out_max:
        return _fari_err(err_val)
    return _fari_ok(out)


# --- Bounded Regex helpers ---
def _fari_check_regex_input(s: str, max_input: int) -> None:
    if max_input > 0 and len(s.encode("utf-8")) > max_input:
        _fari_fail("F5-BOUND", f"regex input exceeds max_input_bytes {max_input}")


def _fari_regex_match(pat: str, s: str, max_input: int) -> bool:
    _fari_check_regex_input(s, max_input)
    return re.search(pat, s) is not None


def _fari_regex_find(pat: str, s: str, max_input: int) -> Option[str]:
    _fari_check_regex_input(s, max_input)
    m = re.search(pat, s)
    return _fari_some(m.group(0)) if m else _fari_none()


def _fari_regex_capture(pat: str, s: str, max_input: int) -> Option[list[str]]:
    _fari_check_regex_input(s, max_input)
    m = re.search(pat, s)
    if not m:
        return _fari_none()
    return _fari_some([g if g is not None else "" for g in m.groups()])


def _fari_regex_replace(pat: str, s: str, repl: str, max_input: int, out_max: int, mode: str, err_val: Any) -> Any:
    _fari_check_regex_input(s, max_input)
    res = re.sub(pat, repl, s)
    if out_max > 0 and len(res.encode("utf-8")) > out_max:
        if mode == "result":
            return _fari_err(err_val)
        _fari_fail("F5-BOUND", f"regex_replace exceeds max bytes {out_max}")
    return _fari_ok(res) if mode == "result" else res


# --- Typed JSONValue, JsonPresence, Encode & Decode ---
_FARI_JSON_MISSING = FariJsonValue(kind="missing")
_FARI_JSON_NULL = FariJsonValue(kind="null")


def _fari_json_lit(kind: str, val: Any = None) -> FariJsonValue:
    if kind == "missing":
        return _FARI_JSON_MISSING
    if kind == "null":
        return _FARI_JSON_NULL
    if kind == "object":
        sorted_entries = tuple(sorted(val, key=lambda kv: kv[0]))
        return FariJsonValue(kind="object", entries=sorted_entries)
    if kind == "array":
        return FariJsonValue(kind="array", value=tuple(val))
    return FariJsonValue(kind=kind, value=val)


def _fari_from_raw_json(raw: Any, depth: int, max_depth: int, nodes_ref: list[int], max_nodes: int) -> FariJsonValue:
    nodes_ref[0] += 1
    if max_depth > 0 and depth > max_depth:
        raise ValueError("json max depth exceeded")
    if max_nodes > 0 and nodes_ref[0] > max_nodes:
        raise ValueError("json max nodes exceeded")
    if raw is None:
        return _FARI_JSON_NULL
    if isinstance(raw, bool):
        return FariJsonValue(kind="bool", value=raw)
    if isinstance(raw, (int, float)):
        if isinstance(raw, float) and not math.isfinite(raw):
            raise ValueError("non-finite JSON number")
        return FariJsonValue(kind="number", value=raw)
    if isinstance(raw, str):
        return FariJsonValue(kind="string", value=raw)
    if isinstance(raw, list):
        return FariJsonValue(kind="array", value=tuple(_fari_from_raw_json(el, depth + 1, max_depth, nodes_ref, max_nodes) for el in raw))
    if isinstance(raw, dict):
        entries = tuple(sorted((k, _fari_from_raw_json(v, depth + 1, max_depth, nodes_ref, max_nodes)) for k, v in raw.items()))
        return FariJsonValue(kind="object", entries=entries)
    raise ValueError("unsupported JSON value")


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


def _fari_to_json_plain(val: Any, schema: dict[str, Any] | None) -> Any:
    s = _fari_resolve_schema(schema) if schema is not None else None
    if isinstance(val, FariJsonValue):
        if val.kind == "missing":
            return _FARI_MISSING_SENTINEL
        if val.kind == "null":
            return None
        if val.kind in ("bool", "number", "string"):
            return val.value
        if val.kind == "array":
            return [_fari_to_json_plain(el, None) for el in val.value]
        if val.kind == "object":
            obj: dict[str, Any] = {}
            for k, v in val.entries:
                pv = _fari_to_json_plain(v, None)
                if pv is not _FARI_MISSING_SENTINEL:
                    obj[k] = pv
            return obj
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
        return str(val)
    if kind == "Fixed":
        return {"value": str(val.value), "scale": val.scale, "precision": val.precision}
    if kind in ("Timestamp", "Duration"):
        return {"value": str(val.value), "unit": val.unit}
    if kind == "Bytes":
        return val.hex()
    if kind == "Seq":
        return [_fari_to_json_plain(x, s["elem"]) for x in val]
    if kind in ("Set", "Queue"):
        return [_fari_to_json_plain(x, s["elem"]) for x in val.items]
    if kind == "PQueue":
        return [[_fari_to_json_plain(x[0], s["elem"]), _fari_to_json_plain(x[1], s["priority"])] for x in val.items]
    if kind == "Map":
        return [[_fari_to_json_plain(k, s["key"]), _fari_to_json_plain(v, s["elem"])] for k, v in val.entries]
    if kind == "Option":
        return _fari_to_json_plain(val.value, s["elem"]) if isinstance(val, FariSome) else None
    if kind == "Result":
        if isinstance(val, FariOk):
            return {"ok": True, "value": _fari_to_json_plain(val.value, s["elem"])}
        return {"ok": False, "error": _fari_to_json_plain(val.error, s["err"])}
    if kind == "JsonPresence":
        if val.state == "missing":
            return _FARI_MISSING_SENTINEL
        if val.state == "null":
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
        obj = {"tag": vtag}
        for vd in s["variants"]:
            if vd["name"] == vtag:
                for f in sorted(vd["fields"], key=lambda x: x["jsonName"]):
                    fv = _fari_field(val, f["name"])
                    enc = _fari_to_json_plain(fv, f["type"])
                    if enc is not _FARI_MISSING_SENTINEL:
                        obj[f["jsonName"]] = enc
                break
        return obj
    return _fari_to_json_plain(val, None)


def _fari_json_encode(val: Any, val_schema: dict[str, Any] | None, target_kind: str, out_max: int, err_val: Any) -> Result[Any, Any]:
    try:
        plain = _fari_to_json_plain(val, val_schema)
        if plain is _FARI_MISSING_SENTINEL:
            return _fari_err(err_val)
        txt = json.dumps(plain, separators=(",", ":"), ensure_ascii=False)
        raw = txt.encode("utf-8")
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
        return ast if ast is not None else _FARI_JSON_MISSING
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
        if ast.kind == "number":
            if isinstance(ast.value, bool) or (isinstance(ast.value, float) and not ast.value.is_integer()):
                raise ValueError("expected integer number")
            iv = int(ast.value)
        elif ast.kind == "string" and re.fullmatch(r"-?[0-9]+", ast.value):
            iv = int(ast.value, 10)
        else:
            raise ValueError("expected integer JSON value")
        return _fari_fit_int(kind, iv, "checked")
    if kind == "Float64":
        if ast.kind != "number":
            raise ValueError("expected number")
        return _fari_float_guard(ast.value, s["nan"], s["inf"])
    if kind == "Utf8":
        if ast.kind != "string":
            raise ValueError("expected string")
        bl = len(ast.value.encode("utf-8"))
        if bl < s["min"] or (s["max"] > 0 and bl > s["max"]):
            raise ValueError("string byte length out of bounds")
        return ast.value
    if kind == "Bytes":
        if ast.kind == "string":
            res = _fari_bytes_hex_decode(ast.value, s["max"], "hex")
            if isinstance(res, FariErr) or len(res.value) < s["min"]:
                raise ValueError("invalid bytes")
            return res.value
        if ast.kind == "array":
            if len(ast.value) < s["min"] or (s["max"] > 0 and len(ast.value) > s["max"]):
                raise ValueError("bytes length out of bounds")
            bs = bytearray()
            for el in ast.value:
                if el.kind != "number" or isinstance(el.value, float) and not el.value.is_integer():
                    raise ValueError("invalid byte element")
                iv = int(el.value)
                if iv < 0 or iv > 255:
                    raise ValueError("byte out of range")
                bs.append(iv)
            return bytes(bs)
        raise ValueError("expected bytes")
    if kind == "Fixed":
        if ast.kind != "object":
            raise ValueError("expected Fixed object")
        m = dict(ast.entries)
        vn = m.get("value")
        if vn is None or vn.kind != "string" or not re.fullmatch(r"-?[0-9]+", vn.value):
            raise ValueError("expected Fixed.value")
        return _fari_fixed_make(int(vn.value, 10), s["scale"], s["precision"], "checked")
    if kind in ("Timestamp", "Duration"):
        if ast.kind != "object":
            raise ValueError("expected time object")
        m = dict(ast.entries)
        vn, un = m.get("value"), m.get("unit")
        if vn is None or vn.kind != "string" or not re.fullmatch(r"-?[0-9]+", vn.value):
            raise ValueError("expected time value")
        unit = un.value if (un is not None and un.kind == "string") else s["unit"]
        return _fari_time_make("timestamp" if kind == "Timestamp" else "duration", _fari_scale_unit(int(vn.value, 10), unit, s["unit"]), s["unit"])
    if kind == "Option":
        if ast.kind == "null":
            return _fari_none()
        return _fari_some(_fari_decode_json_ast(ast, s["elem"]))
    if kind == "Result":
        if ast.kind != "object":
            raise ValueError("expected Result object")
        m = dict(ast.entries)
        ok_n = m.get("ok")
        if ok_n is None or ok_n.kind != "bool":
            raise ValueError("expected Result.ok")
        if ok_n.value:
            return _fari_ok(_fari_decode_json_ast(m.get("value"), s["elem"]))
        return _fari_err(_fari_decode_json_ast(m.get("error"), s["err"]))
    if kind == "Seq":
        if ast.kind != "array":
            raise ValueError("expected array for Seq")
        if len(ast.value) < s["min"] or (s["max"] > 0 and len(ast.value) > s["max"]):
            raise ValueError("Seq length out of bounds")
        return [_fari_decode_json_ast(el, s["elem"]) for el in ast.value]
    if kind == "Map":
        if ast.kind != "array":
            raise ValueError("expected array of pairs for Map")
        mp = _fari_map_new(s["max"])
        for item in ast.value:
            if item.kind != "array" or len(item.value) != 2:
                raise ValueError("expected [k, v] pair")
            mp = _fari_map_put(mp, _fari_decode_json_ast(item.value[0], s["key"]), _fari_decode_json_ast(item.value[1], s["elem"]), s["max"], "plain", None)
        return mp
    if kind == "Set":
        if ast.kind != "array":
            raise ValueError("expected array for Set")
        st = _fari_set_new(s["max"])
        for item in ast.value:
            st = _fari_set_add(st, _fari_decode_json_ast(item, s["elem"]), s["max"], "plain", None)
        return st
    if kind == "Tuple":
        if ast.kind != "array" or len(ast.value) != len(s["elems"]):
            raise ValueError("expected Tuple array")
        return tuple(_fari_decode_json_ast(ast.value[i], es) for i, es in enumerate(s["elems"]))
    if kind == "Record":
        if ast.kind != "object":
            raise ValueError("expected object for Record")
        m = dict(ast.entries)
        ctor = globals().get(s["name"])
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
    if kind == "Choice":
        if ast.kind != "object":
            raise ValueError("expected object for Choice")
        m = dict(ast.entries)
        tag_n = m.get("tag")
        if tag_n is None or tag_n.kind != "string":
            raise ValueError("missing Choice.tag")
        for vd in s["variants"]:
            if vd["name"] == tag_n.value:
                cname = f"{s['name']}_{vd['name']}"
                ctor = globals().get(cname)
                kwargs = {}
                for f in vd["fields"]:
                    raw_f = m.get(f["jsonName"], _FARI_JSON_MISSING)
                    fs = _fari_resolve_schema(f["type"])
                    if fs and fs["kind"] == "JsonPresence":
                        kwargs[f["name"]] = _fari_decode_json_ast(raw_f, f["type"])
                    else:
                        if raw_f.kind == "missing":
                            raise ValueError(f"missing variant field {f['jsonName']}")
                        kwargs[f["name"]] = _fari_decode_json_ast(raw_f, f["type"])
                return ctor(**kwargs) if ctor is not None else {"tag": vd["name"], **kwargs}
        raise ValueError(f"unknown Choice variant {tag_n.value}")
    raise ValueError(f"unsupported decode schema {kind}")


def _fari_json_decode(inp: Any, target_schema: dict[str, Any] | None, err_val: Any) -> Result[Any, Any]:
    try:
        txt = inp
        if isinstance(inp, (bytes, bytearray)):
            txt = bytes(inp).decode("utf-8", errors="strict")
        raw = json.loads(txt)
        s = _fari_resolve_schema(target_schema)
        max_d = s.get("maxDepth", 0) if s and s.get("kind") == "JsonValue" else 0
        max_n = s.get("max", 0) if s and s.get("kind") == "JsonValue" else 0
        ast = _fari_from_raw_json(raw, 0, max_d, [0], max_n)
        return _fari_ok(_fari_decode_json_ast(ast, target_schema))
    except Exception:
        return _fari_err(err_val)


def _fari_json_lookup_field(val: FariJsonValue, field_name: str) -> FariJsonValue:
    if not isinstance(val, FariJsonValue):
        _fari_fail("F5-JSON", "expected FariJsonValue")
    if val.kind in ("missing", "null"):
        return _FARI_JSON_MISSING
    if val.kind != "object":
        _fari_fail("F5-JSON", f"json field lookup requires object, got {val.kind}")
    for k, v in val.entries:
        if k == field_name:
            return v
    return _FARI_JSON_MISSING


def _fari_json_presence_of(val: FariJsonValue, field_name: str, elem_schema: dict[str, Any] | None) -> FariJsonPresence[Any]:
    target = _fari_json_lookup_field(val, field_name) if field_name else val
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
        return _fari_json_presence_of(f, "", elem_schema)
    if out_kind == "Option":
        if f.kind in ("missing", "null"):
            return _fari_none()
        try:
            return _fari_some(_fari_decode_json_ast(f, elem_schema) if elem_schema else f)
        except Exception as ex:
            _fari_fail("F5-JSON", str(ex))
    return f
`
