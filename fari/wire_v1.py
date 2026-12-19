"""Pure-Python 3.11+ stdlib runtime for Fari stream/v0+v1, Packed1, and 32 kHz WAV."""

from __future__ import annotations

import hashlib
import io
import os
import struct
import wave
from collections.abc import Callable, Iterable, Mapping, Sequence
from dataclasses import dataclass, replace
from enum import StrEnum
from functools import lru_cache
from pathlib import Path
from typing import Any, BinaryIO, Final

__all__ = [
    "ACOUSTIC_MAGIC", "CELL_BYTES", "CHANNELS", "ChoiceDef", "ChoiceValue",
    "CodecDescriptor", "CodecError", "DEFAULT_MAX_ZERO_SIZE_ELEMENTS",
    "DOMAIN_CODEC", "Dim", "DimEntry", "ENVELOPE_BYTES_V0", "ENVELOPE_BYTES_V1",
    "FRAME_V0", "FRAME_V1", "FieldDef", "GlyphType", "GrammarError",
    "JoinEntryAction", "Limits", "MILLIHZ", "NominalID", "NominalType",
    "OpaqueCodecHandler", "OptionType", "PROTOCOL_V0", "PROTOCOL_V1",
    "Packed1Registry", "QuantityType", "RecordDef", "RecordType", "ResultType",
    "SAMPLE_RATE", "SAMPLES_PER_SYMBOL", "SOURCE_BYTES_V0", "SOURCE_BYTES_V1",
    "SOURCE_HEADER_BYTES", "STREAM_V0", "STREAM_V1", "STRIDE", "BytesType",
    "BoolType", "Checker", "SeqType", "TokenType", "TupleType", "UnitType",
    "V0", "V1", "VariantDef", "bytes_to_nibbles", "decode_uvarint",
    "domain_hash", "domain_preimage", "encode_uvarint", "frequency",
    "nibbles_to_bytes", "parse_glyph_prefix", "read_source", "sound_of",
    "symbol_of", "write_source",
]

# --- Protocol Limits (wire/limits/limits.go) ---

PROTOCOL_V0: Final[str] = "fari/stream/v0"
PROTOCOL_V1: Final[str] = "fari/stream/v1"
FRAME_V0: Final[int] = 256
FRAME_V1: Final[int] = 4096
STREAM_V0: Final[int] = 4096
STREAM_V1: Final[int] = 65536
SOURCE_BYTES_V0: Final[int] = 1 << 20
SOURCE_BYTES_V1: Final[int] = 16 << 20
ENVELOPE_BYTES_V0: Final[int] = 2 << 10
ENVELOPE_BYTES_V1: Final[int] = 32 << 10


@dataclass(frozen=True, slots=True)
class Limits:
    """Versioned static and runtime bounds for one Fari stream profile."""

    frame_symbols: int
    stream_symbols: int
    source_bytes: int = SOURCE_BYTES_V0
    envelope_bytes: int = ENVELOPE_BYTES_V0


V0: Final[Limits] = Limits(FRAME_V0, STREAM_V0, SOURCE_BYTES_V0, ENVELOPE_BYTES_V0)
V1: Final[Limits] = Limits(FRAME_V1, STREAM_V1, SOURCE_BYTES_V1, ENVELOPE_BYTES_V1)


# --- Stream Grammar Checker (wire/grammar/checker.go + stream_policy.fari) ---

_SENDERS: Final[frozenset[str]] = frozenset(("a", "b"))
_FRAME_KINDS: Final[frozenset[str]] = frozenset(
    ("say", "teach", "refer", "echo", "which", "clarify", "part", "end", "cancel")
)
_MULTIPART_KINDS: Final[frozenset[str]] = frozenset(("part", "end", "cancel"))
_UNCITABLE_REF_KINDS: Final[frozenset[str]] = frozenset(("part", "cancel"))


class GrammarError(ValueError):
    """Raised when a frame sequence or checker join violates Fari grammar."""


class JoinEntryAction(StrEnum):
    """Merge decision for one frame record during Checker.join()."""

    ADD_ENTRY = "add_entry"
    KEEP_EXISTING = "keep_existing"
    MARK_ANSWERED = "mark_answered"
    CONFLICT = "conflict"


@dataclass(frozen=True, slots=True)
class _Reference:
    sender: str
    kind: str
    answered: bool = False


@dataclass(frozen=True, slots=True)
class _Fragment:
    tail: str
    size: int


def _is_hex64(value: Any) -> bool:
    if type(value) is not str or len(value) != 64:
        return False
    return all(48 <= ord(ch) <= 57 or 65 <= ord(ch) <= 70 or 97 <= ord(ch) <= 102 for ch in value)


def _default_join_entry_policy(
    in_self: bool, same_sender_and_kind: bool, self_answered: bool, other_answered: bool
) -> JoinEntryAction:
    if not in_self:
        return JoinEntryAction.ADD_ENTRY
    if not same_sender_and_kind:
        return JoinEntryAction.CONFLICT
    if not self_answered and other_answered:
        return JoinEntryAction.MARK_ANSWERED
    return JoinEntryAction.KEEP_EXISTING


class Checker:
    """Checks Fari stream/v0 or stream/v1 frame sequences independently of transport."""

    __slots__ = ("_seen", "_pending", "_limits")

    def __init__(self, limits: Limits = V0) -> None:
        self._seen: dict[str, _Reference] = {}
        self._pending: dict[str, _Fragment] = {}
        self._limits: Limits = limits

    @classmethod
    def v1(cls) -> Checker:
        """Return a Checker configured with Fari 2 / fari/stream/v1 limits."""
        return cls(limits=V1)

    @property
    def limits(self) -> Limits:
        return self._limits

    def clone(self) -> Checker:
        """Return an independent snapshot preserving protocol limits."""
        copy = Checker(limits=self._limits)
        copy._seen = dict(self._seen)
        copy._pending = dict(self._pending)
        return copy

    def retain(self, keep: Iterable[str] | Mapping[str, bool]) -> None:
        """Delete any recorded frame ID not present (or falsy if Mapping) in keep."""
        if isinstance(keep, Mapping):
            allowed = {k for k, v in keep.items() if v}
        else:
            allowed = set(keep)
        for fid in list(self._seen):
            if fid not in allowed:
                del self._seen[fid]

    def join(
        self,
        other: Checker,
        *,
        entry_policy: Callable[[bool, bool, bool, bool], JoinEntryAction] | None = None,
    ) -> None:
        """OR-join other's answered state into self and merge disjoint frames.

        Both checkers must have no unfinished streams and identical limits.
        On conflict or entry_policy error, self is left unchanged via undo rollback.
        """
        if self._pending or other._pending:
            raise GrammarError("cannot join checkers with unfinished streams")
        if self._limits != other._limits:
            raise GrammarError("cannot join checkers with mismatched limits")
        if not other._seen:
            return
        if not self._seen and entry_policy is None:
            self._seen = dict(other._seen)
            return

        policy = _default_join_entry_policy if entry_policy is None else entry_policy
        undo: list[tuple[str, _Reference | None]] = []

        def rollback() -> None:
            for fid, prev in reversed(undo):
                if prev is None:
                    self._seen.pop(fid, None)
                else:
                    self._seen[fid] = prev

        for fid, ref in other._seen.items():
            cur = self._seen.get(fid)
            in_self = cur is not None
            same_sender_kind = (
                in_self and cur.sender == ref.sender and cur.kind == ref.kind
            )
            cur_answered = cur.answered if in_self else False
            try:
                action = policy(in_self, same_sender_kind, cur_answered, ref.answered)
            except Exception:
                rollback()
                raise
            if action == JoinEntryAction.CONFLICT:
                rollback()
                raise GrammarError("cannot join checkers with conflicting frame history")
            if action == JoinEntryAction.MARK_ANSWERED:
                assert cur is not None
                undo.append((fid, cur))
                self._seen[fid] = _Reference(cur.sender, cur.kind, answered=True)
            elif action == JoinEntryAction.ADD_ENTRY:
                undo.append((fid, None))
                self._seen[fid] = ref
            elif action != JoinEntryAction.KEEP_EXISTING:
                rollback()
                raise GrammarError(f"unexpected join entry action: {action!r}")

    def check(self, from_sender: str, kind: str, count: int, reply_to: str = "") -> None:
        """Validate a pending frame without advancing checker state."""
        lim = self._limits
        if (
            from_sender not in _SENDERS or type(count) is not int
            or count < 0 or count > lim.frame_symbols
        ):
            raise GrammarError("invalid frame")

        ref: _Reference | None = None
        if reply_to != "":
            if not _is_hex64(reply_to):
                raise GrammarError("invalid frame")
            ref = self._seen.get(reply_to)
            if ref is None:
                raise GrammarError("unknown reference in this circuit")

        frag = self._pending.get(from_sender)
        open_stream = frag is not None
        p_size = frag.size if frag is not None else 0
        within_stream = 0 <= p_size <= lim.stream_symbols and count <= lim.stream_symbols - p_size

        if kind in _MULTIPART_KINDS:
            if kind in ("end", "cancel") and not open_stream:
                raise GrammarError("no pending stream for this sender")
            if open_stream and reply_to != frag.tail:  # type: ignore[union-attr]
                raise GrammarError("expected the latest part from this sender")
            if not within_stream:
                raise GrammarError(f"stream exceeds {lim.stream_symbols} tokens")
            if kind == "cancel" and count > 0:
                raise GrammarError("cancel carries no tokens")
            if kind == "part" and count == 0:
                raise GrammarError("empty part")
            if open_stream:
                return

        if ref is not None and ref.kind in _UNCITABLE_REF_KINDS:
            raise GrammarError("cannot cite unfinished or cancelled speech")

        if kind in ("say", "teach", "part"):
            if count == 0:
                raise GrammarError("empty utterance")
        elif kind in ("refer", "echo"):
            if ref is None:
                raise GrammarError("missing reference")
        elif kind == "which":
            if ref is None or ref.sender == from_sender or ref.kind == "which":
                raise GrammarError("which must cite a peer utterance")
        elif kind == "clarify":
            if ref is None or ref.kind != "which" or ref.sender == from_sender or ref.answered or count == 0:
                raise GrammarError("clarify must answer a pending peer question with tokens")
        elif kind in ("end", "cancel"):
            raise GrammarError("no pending stream for this sender")
        else:
            raise GrammarError("unknown Fari frame kind")

    def accept(self, from_sender: str, kind: str, count: int, reply_to: str, frame_id: str) -> None:
        """Check and record one frame. Rejected frames leave state unchanged."""
        self.accept_verified(from_sender, kind, count, reply_to, frame_id, None)

    def accept_verified(
        self, from_sender: str, kind: str, count: int, reply_to: str, frame_id: str,
        verify: Callable[[], Any] | None = None,
    ) -> None:
        """Check preconditions, run verify(), and advance only on success."""
        if not _is_hex64(frame_id):
            raise GrammarError("invalid frame ID")
        if frame_id in self._seen:
            raise GrammarError("duplicate frame ID")
        self.check(from_sender, kind, count, reply_to)
        if verify is not None:
            verify()
        self._advance(frame_id, from_sender, kind, count, reply_to)

    def _advance(self, frame_id: str, from_sender: str, kind: str, count: int, reply_to: str) -> None:
        self._seen[frame_id] = _Reference(sender=from_sender, kind=kind)
        if kind == "part":
            prev = self._pending.get(from_sender)
            prev_size = prev.size if prev is not None else 0
            self._pending[from_sender] = _Fragment(tail=frame_id, size=prev_size + count)
        elif kind in ("end", "cancel"):
            self._pending.pop(from_sender, None)
        elif kind == "clarify":
            q = self._seen[reply_to]
            self._seen[reply_to] = replace(q, answered=True)

    def finish(self) -> None:
        """Raise GrammarError if any sender has an unfinished multipart stream."""
        if self._pending:
            raise GrammarError("unfinished stream requires end or cancel")


# --- Canonical Tree & Packed1 Codec (spec/canon.go + spelling/packed1.go) ---

DOMAIN_CODEC: Final[str] = "fari/codec/1"
DEFAULT_MAX_ZERO_SIZE_ELEMENTS: Final[int] = 1 << 20
_MAX_UINT32: Final[int] = 0xFFFFFFFF
_MAX_UINT64: Final[int] = 0xFFFFFFFFFFFFFFFF

_CANON_TEXT: Final[int] = 0
_CANON_UINT: Final[int] = 1
_CANON_LIST: Final[int] = 2

_BYTES_KIND_CODE: Final[dict[str, int]] = {"raw": 0, "ascii": 1, "utf8": 2}
class CodecError(ValueError):
    """Raised when Packed1 schema derivation, encoding, or decoding fails."""


def encode_uvarint(value: int) -> bytes:
    """Encode a nonnegative integer as minimal unsigned LEB128."""
    if type(value) is not int or value < 0:
        raise CodecError(f"uvarint requires nonnegative int, got {value!r}")
    out = bytearray()
    while value >= 0x80:
        out.append((value & 0x7F) | 0x80)
        value >>= 7
    out.append(value)
    return bytes(out)


def decode_uvarint(src: bytes | bytearray | memoryview, offset: int = 0) -> tuple[int, int]:
    """Decode minimal uint64 unsigned LEB128, rejecting non-minimal and >64-bit encodings."""
    view = memoryview(src)
    val = 0
    shift = 0
    n = len(view)
    for i in range(n - offset):
        if i == 10:
            raise CodecError("uvarint overflow")
        b = view[offset + i]
        if i == 9 and b > 1:
            raise CodecError("uvarint overflow")
        if b < 0x80:
            if i > 0 and b == 0:
                raise CodecError("non-minimal uvarint encoding")
            val |= b << shift
            return val, offset + i + 1
        val |= (b & 0x7F) << shift
        shift += 7
    raise CodecError("truncated uvarint")


def bytes_to_nibbles(data: bytes | bytearray | memoryview) -> tuple[int, ...]:
    """Encode bytes into high-then-low 4-bit nibble carrier symbols (0..15)."""
    out: list[int] = []
    for b in data:
        out.append(b >> 4)
        out.append(b & 0x0F)
    return tuple(out)


def nibbles_to_bytes(tokens: Sequence[int]) -> bytes:
    """Decode high-then-low 4-bit nibble symbols into bytes."""
    if len(tokens) % 2 != 0:
        raise CodecError(f"nibble carrier requires even symbol count, got {len(tokens)}")
    out = bytearray(len(tokens) // 2)
    for idx in range(0, len(tokens), 2):
        hi, lo = tokens[idx], tokens[idx + 1]
        if type(hi) is not int or not (0 <= hi <= 15):
            raise CodecError(f"nibble carrier non-nibble symbol {hi!r} at index {idx}")
        if type(lo) is not int or not (0 <= lo <= 15):
            raise CodecError(f"nibble carrier non-nibble symbol {lo!r} at index {idx + 1}")
        out[idx // 2] = (hi << 4) | lo
    return bytes(out)


@dataclass(frozen=True, slots=True)
class _CanonNode:
    form: int
    text: str = ""
    uint: int = 0
    children: tuple[_CanonNode, ...] = ()

    def encode(self) -> bytes:
        if self.form == _CANON_TEXT:
            raw = self.text.encode("utf-8", errors="strict")
            payload = bytes((_CANON_TEXT,)) + raw
        elif self.form == _CANON_UINT:
            payload = bytes((_CANON_UINT,)) + encode_uvarint(self.uint)
        elif self.form == _CANON_LIST:
            buf = bytearray((_CANON_LIST,))
            for ch in self.children:
                buf.extend(ch.encode())
            payload = bytes(buf)
        else:
            raise CodecError(f"unknown canonical node form {self.form}")
        return encode_uvarint(len(payload)) + payload


def _ctext(s: str) -> _CanonNode: return _CanonNode(_CANON_TEXT, text=s)
def _cuint(v: int) -> _CanonNode: return _CanonNode(_CANON_UINT, uint=v)
def _clist(*children: _CanonNode) -> _CanonNode: return _CanonNode(_CANON_LIST, children=children)
def _cint(v: int) -> _CanonNode: return _clist(_cuint(1), _cuint(-v)) if v < 0 else _clist(_cuint(0), _cuint(v))

def domain_preimage(domain: str, root: _CanonNode) -> bytes:
    """Build ASCII domain || 0x00 || encoded canonical tree."""
    if any(ord(ch) == 0 or ord(ch) >= 0x80 for ch in domain):
        raise CodecError(f"domain must be non-NUL ASCII: {domain!r}")
    return domain.encode("ascii") + b"\x00" + root.encode()

def domain_hash(domain: str, root: _CanonNode) -> str:
    """Return lowercase hex SHA-256 of domain_preimage(domain, root)."""
    return hashlib.sha256(domain_preimage(domain, root)).hexdigest()


@dataclass(frozen=True, slots=True)
class DimEntry:
    base: str
    exp: int


@dataclass(frozen=True, slots=True)
class Dim:
    entries: tuple[DimEntry, ...] = ()
    var: str = ""


def _canon_dim(dim: Dim) -> _CanonNode:
    counts: dict[str, int] = {}
    for entry in dim.entries:
        counts[entry.base] = counts.get(entry.base, 0) + entry.exp
    if dim.var:
        key = "$" + dim.var
        counts[key] = counts.get(key, 0) + 1
    items: list[tuple[str, _CanonNode]] = []
    for base, exp in sorted(counts.items()):
        if exp == 0:
            continue
        if base.startswith("$"):
            name = base[1:]
            items.append(("v:f:" + name, _clist(_ctext("dim_var"), _clist(_ctext("fv"), _ctext(name)), _cint(exp))))
        else:
            items.append(("c:" + base, _clist(_ctext("dim_base"), _ctext(base), _cint(exp))))
    items.sort(key=lambda item: item[0])
    return _clist(_ctext("dim"), *(node for _, node in items))


@dataclass(frozen=True, slots=True)
class NominalID:
    module: str
    name: str
    lineage: int = 0
    def __str__(self) -> str:
        return self.name if (not self.module or self.module == "main") else f"{self.module}.{self.name}"


@dataclass(frozen=True, slots=True)
class ChoiceValue:
    tag: int
    fields: tuple[Any, ...] = ()


@dataclass(frozen=True, slots=True)
class UnitType: pass
@dataclass(frozen=True, slots=True)
class BoolType: pass
@dataclass(frozen=True, slots=True)
class GlyphType:
    alphabet: int = 16
@dataclass(frozen=True, slots=True)
class TokenType: pass
@dataclass(frozen=True, slots=True)
class QuantityType:
    low: int
    high: int
    dim: Dim = Dim()
@dataclass(frozen=True, slots=True)
class BytesType:
    kind: str = "raw"  # "raw" | "ascii" | "utf8"
    low: int = 0
    high: int = _MAX_UINT32
@dataclass(frozen=True, slots=True)
class SeqType:
    elem: Packed1Type
    low: int = 0
    high: int = _MAX_UINT32
@dataclass(frozen=True, slots=True)
class TupleType:
    elems: tuple[Packed1Type, ...]
@dataclass(frozen=True, slots=True)
class RecordType:
    fields: tuple[tuple[str, Packed1Type], ...]
    open_tail: bool = False
@dataclass(frozen=True, slots=True)
class OptionType:
    elem: Packed1Type
@dataclass(frozen=True, slots=True)
class ResultType:
    ok: Packed1Type
    err: Packed1Type
@dataclass(frozen=True, slots=True)
class NominalType:
    id: NominalID
    opaque: bool = False

Packed1Type = (
    UnitType | BoolType | GlyphType | TokenType | QuantityType
    | BytesType | SeqType | TupleType | RecordType | OptionType
    | ResultType | NominalType
)

@dataclass(frozen=True, slots=True)
class FieldDef:
    name: str
    type: Packed1Type
    field_id: int = 0
@dataclass(frozen=True, slots=True)
class VariantDef:
    name: str
    tag: int
    fields: tuple[FieldDef, ...] = ()
@dataclass(frozen=True, slots=True)
class RecordDef:
    id: NominalID
    fields: tuple[FieldDef, ...]
@dataclass(frozen=True, slots=True)
class ChoiceDef:
    id: NominalID
    variants: tuple[VariantDef, ...]
@dataclass(frozen=True, slots=True)
class CodecDescriptor:
    family: str
    version: str
    type_name: str
    carrier: str
    canonical: bool
    min_units: int
    max_units: int
    digest: str
    field_order: tuple[str, ...] = ()
    tags: Mapping[int, str] | None = None
@dataclass(frozen=True, slots=True)
class OpaqueCodecHandler:
    encode: Callable[[Any], bytes] | None = None
    decode: Callable[[bytes], tuple[Any, bytes]] | None = None


def _safe_add_u64(a: int, b: int) -> int:
    total = a + b
    if total > _MAX_UINT64:
        raise CodecError("Packed1 size sum overflows uint64")
    return total

def _safe_mul_u64(a: int, b: int) -> int:
    total = a * b
    if total > _MAX_UINT64:
        raise CodecError("Packed1 size overflows uint64")
    return total

def _uvarint_len(v: int) -> int:
    n = 1
    while v >= 0x80:
        v >>= 7
        n += 1
    return n

def _opaque_byte_bounds(nid: NominalID, approved: CodecDescriptor) -> tuple[int, int]:
    if approved.family not in ("", "Packed1"):
        raise CodecError(f"opaque type {nid} approved codec family {approved.family!r} is not Packed1")
    if not approved.digest:
        raise CodecError(f"opaque type {nid} approved codec requires a stable digest identity")
    if approved.min_units > approved.max_units:
        raise CodecError(f"opaque type {nid} approved codec has inverted bounds {approved.min_units} > {approved.max_units}")
    if approved.carrier in ("", "bytes", "tokens"):
        return approved.min_units, approved.max_units
    if approved.carrier == "nibbles":
        if approved.min_units % 2 != 0 or approved.max_units % 2 != 0:
            raise CodecError(f"opaque type {nid} nibble carrier bounds [{approved.min_units},{approved.max_units}] must be even")
        return approved.min_units // 2, approved.max_units // 2
    raise CodecError(f"opaque type {nid} approved codec has unsupported carrier {approved.carrier!r}")


def _check_bounds(low: int, high: int, upper: int, label: str) -> None:
    if (
        type(low) is not int or type(high) is not int
        or low < 0 or high < 0 or low > upper or high > upper
    ):
        raise CodecError(f"Packed1 {label} requires concrete bounds in [0,{upper}], got [{low},{high}]")
    if low > high:
        raise CodecError(f"Packed1 {label} has inverted bounds {low} > {high}")


def _check_no_extra_fields(mapping: Mapping[str, Any], expected: set[str], rec_name: str) -> None:
    extras = sorted(k for k in mapping if k not in expected)
    if extras:
        raise CodecError(f"unexpected extra field {extras[0]!r} in record {rec_name}")


_PRIM_TYPE_NAMES: Final[dict[type[Packed1Type], str]] = {
    UnitType: "Unit",
    BoolType: "Bool",
    TokenType: "Token",
}


def _type_name(t: Packed1Type) -> str:
    if type(t) in _PRIM_TYPE_NAMES:
        return _PRIM_TYPE_NAMES[type(t)]
    if isinstance(t, GlyphType):
        return f"Glyph<{t.alphabet}>"
    if isinstance(t, QuantityType):
        return f"Quantity<{t.low},{t.high}>"
    if isinstance(t, BytesType):
        label = {"raw": "Bytes", "ascii": "Ascii", "utf8": "Utf8"}.get(t.kind, "Bytes")
        return f"{label}<{t.low},{t.high}>"
    if isinstance(t, SeqType):
        return f"Seq<{_type_name(t.elem)},{t.low},{t.high}>"
    if isinstance(t, TupleType):
        return "(" + ", ".join(_type_name(e) for e in t.elems) + ")"
    if isinstance(t, RecordType):
        return "{" + ", ".join(f"{n}: {_type_name(ft)}" for n, ft in t.fields) + "}"
    if isinstance(t, OptionType):
        return f"Option<{_type_name(t.elem)}>"
    if isinstance(t, ResultType):
        return f"Result<{_type_name(t.ok)},{_type_name(t.err)}>"
    if isinstance(t, NominalType):
        return str(t.id)
    return repr(t)


def _validate_bytes_payload(kind: str, raw: bytes) -> str | bytes:
    if kind == "ascii":
        for i, b in enumerate(raw):
            if b < 32 or b > 126:
                raise CodecError(f"Packed1 non-printable ASCII byte 0x{b:02x} at offset {i}")
        return raw.decode("ascii")
    if kind == "utf8":
        try:
            return raw.decode("utf-8", errors="strict")
        except UnicodeDecodeError as exc:
            raise CodecError("Packed1 invalid UTF-8 bytes") from exc
    return raw


class Packed1Registry:
    """Derives fari/codec/1 descriptors and encodes/decodes canonical Packed1 values."""

    def __init__(
        self, max_zero_size_elements: int = DEFAULT_MAX_ZERO_SIZE_ELEMENTS
    ) -> None:
        self.records: dict[NominalID, RecordDef] = {}
        self.choices: dict[NominalID, ChoiceDef] = {}
        self.opaque_codecs: dict[NominalID, CodecDescriptor] = {}
        self.opaque_handlers: dict[NominalID, OpaqueCodecHandler] = {}
        self.max_zero_size_elements = max_zero_size_elements

    def register_record(self, rec: RecordDef) -> None:
        self.records[rec.id] = rec

    def register_choice(self, ch: ChoiceDef) -> None:
        self.choices[ch.id] = ch

    def register_opaque_codec(
        self,
        nid: NominalID,
        desc: CodecDescriptor,
        handler: OpaqueCodecHandler | None = None,
    ) -> None:
        self.opaque_codecs[nid] = desc
        if handler is not None:
            self.opaque_handlers[nid] = handler

    def derive(self, t: Packed1Type, carrier: str = "bytes") -> CodecDescriptor:
        if not carrier:
            carrier = "bytes"
        if carrier in ("bytes", "tokens"):
            mult = 1
        elif carrier == "nibbles":
            mult = 2
        else:
            raise CodecError(f"unsupported Packed1 carrier {carrier!r}")

        top_fields: list[str] = []
        top_tags: dict[int, str] = {}
        visiting: set[NominalID] = set()
        min_b, max_b, schema = self._derive_bytes(
            t, visiting, top_fields=top_fields, top_tags=top_tags, is_top=True
        )
        min_units = _safe_mul_u64(min_b, mult)
        max_units = _safe_mul_u64(max_b, mult)
        root = _clist(
            _ctext("Packed1"),
            _ctext("1"),
            _ctext(carrier),
            schema,
        )
        digest = domain_hash(DOMAIN_CODEC, root)
        return CodecDescriptor(
            family="Packed1",
            version="1",
            type_name=_type_name(t),
            carrier=carrier,
            canonical=True,
            min_units=min_units,
            max_units=max_units,
            digest=digest,
            field_order=tuple(top_fields),
            tags=dict(top_tags) if top_tags else None,
        )

    def _ordered_struct_fields(self, t: RecordType) -> list[tuple[str, Packed1Type]]:
        if t.open_tail:
            raise CodecError("Packed1 requires closed representation; open row rejected")
        fields = sorted(t.fields, key=lambda item: item[0].encode("utf-8"))
        for i in range(1, len(fields)):
            if fields[i][0] == fields[i - 1][0]:
                raise CodecError(f"Packed1 duplicate record field {fields[i][0]!r}")
        return fields

    def _ordered_nominal_fields(self, rec: RecordDef) -> list[FieldDef]:
        fields = sorted(rec.fields, key=lambda f: f.field_id)
        for i in range(1, len(fields)):
            if fields[i].field_id == fields[i - 1].field_id:
                raise CodecError(f"Packed1 record {rec.id} has duplicate field ID {fields[i].field_id}")
        return fields

    def _derive_bytes(
        self,
        t: Packed1Type,
        visiting: set[NominalID],
        *,
        top_fields: list[str] | None = None,
        top_tags: dict[int, str] | None = None,
        is_top: bool = False,
    ) -> tuple[int, int, _CanonNode]:
        if isinstance(t, UnitType):
            return 0, 0, _clist(_ctext("unit"))
        if isinstance(t, BoolType):
            return 1, 1, _clist(_ctext("bool"))
        if isinstance(t, GlyphType):
            if t.alphabet not in (16, 64):
                raise CodecError(f"unsupported Glyph alphabet {t.alphabet}")
            return 1, 1, _clist(_ctext("glyph"), _cuint(t.alphabet))
        if isinstance(t, TokenType):
            return 2, 2, _clist(_ctext("token"))
        if isinstance(t, QuantityType):
            _check_bounds(t.low, t.high, _MAX_UINT64, "Quantity")
            return 8, 8, _clist(_ctext("quantity"), _canon_dim(t.dim), _cuint(t.low), _cuint(t.high))
        if isinstance(t, BytesType):
            if t.kind not in _BYTES_KIND_CODE:
                raise CodecError(f"unsupported Bytes kind {t.kind!r}")
            _check_bounds(t.low, t.high, _MAX_UINT32, f"Bytes({t.kind})")
            return (
                _safe_add_u64(_uvarint_len(t.low), t.low),
                _safe_add_u64(_uvarint_len(t.high), t.high),
                _clist(_ctext("bytes"), _cuint(_BYTES_KIND_CODE[t.kind]), _cuint(t.low), _cuint(t.high)),
            )
        if isinstance(t, SeqType):
            _check_bounds(t.low, t.high, _MAX_UINT32, "Seq")
            e_min, e_max, e_schema = self._derive_bytes(t.elem, visiting)
            min_elem = _safe_mul_u64(t.low, e_min)
            max_elem = _safe_mul_u64(t.high, e_max)
            if t.low == t.high:
                return min_elem, max_elem, _clist(_ctext("vec"), _cuint(t.low), e_schema)
            return (
                _safe_add_u64(_uvarint_len(t.low), min_elem),
                _safe_add_u64(_uvarint_len(t.high), max_elem),
                _clist(_ctext("seq"), _cuint(t.low), _cuint(t.high), e_schema),
            )
        if isinstance(t, TupleType):
            min_sum, max_sum, elems = 0, 0, []
            for elem in t.elems:
                e_min, e_max, e_schema = self._derive_bytes(elem, visiting)
                min_sum = _safe_add_u64(min_sum, e_min)
                max_sum = _safe_add_u64(max_sum, e_max)
                elems.append(e_schema)
            return min_sum, max_sum, _clist(_ctext("tuple"), _clist(*elems))
        if isinstance(t, RecordType):
            fields = self._ordered_struct_fields(t)
            min_sum, max_sum, f_nodes, order = 0, 0, [], []
            for fname, ftype in fields:
                f_min, f_max, f_schema = self._derive_bytes(ftype, visiting)
                min_sum = _safe_add_u64(min_sum, f_min)
                max_sum = _safe_add_u64(max_sum, f_max)
                f_nodes.append(_clist(_ctext(fname), f_schema))
                order.append(fname)
            if is_top and top_fields is not None:
                top_fields.extend(order)
            return min_sum, max_sum, _clist(_ctext("struct_record"), _clist(*f_nodes))
        if isinstance(t, OptionType):
            _, e_max, e_schema = self._derive_bytes(t.elem, visiting)
            if is_top and top_tags is not None:
                top_tags[0], top_tags[1] = "None", "Some"
            return 1, _safe_add_u64(1, e_max), _clist(_ctext("option"), e_schema)
        if isinstance(t, ResultType):
            ok_min, ok_max, ok_schema = self._derive_bytes(t.ok, visiting)
            err_min, err_max, err_schema = self._derive_bytes(t.err, visiting)
            if is_top and top_tags is not None:
                top_tags[0], top_tags[1] = "Ok", "Err"
            return (
                min(_safe_add_u64(1, ok_min), _safe_add_u64(1, err_min)),
                max(_safe_add_u64(1, ok_max), _safe_add_u64(1, err_max)),
                _clist(_ctext("result"), ok_schema, err_schema),
            )
        if isinstance(t, NominalType):
            return self._derive_nominal(t, visiting, top_fields, top_tags, is_top)
        raise CodecError(f"cannot derive Packed1 for {t!r}")

    def _derive_nominal(
        self,
        t: NominalType,
        visiting: set[NominalID],
        top_fields: list[str] | None,
        top_tags: dict[int, str] | None,
        is_top: bool,
    ) -> tuple[int, int, _CanonNode]:
        if t.opaque:
            approved = self.opaque_codecs.get(t.id)
            if approved is None:
                raise CodecError(f"opaque type {t.id} has no approved defining-module Packed1 codec")
            min_b, max_b = _opaque_byte_bounds(t.id, approved)
            return min_b, max_b, _clist(
                _ctext("opaque"), _ctext(t.id.module), _ctext(t.id.name),
                _cuint(t.id.lineage), _cuint(min_b), _cuint(max_b), _ctext(approved.digest),
            )
        if t.id in visiting:
            raise CodecError(f"Packed1 forbids recursive nominal type {t.id}")
        if t.id in self.records:
            visiting.add(t.id)
            try:
                return self._derive_nominal_record(self.records[t.id], visiting, top_fields, is_top)
            finally:
                visiting.remove(t.id)
        if t.id in self.choices:
            visiting.add(t.id)
            try:
                return self._derive_nominal_choice(self.choices[t.id], visiting, top_tags, is_top)
            finally:
                visiting.remove(t.id)
        raise CodecError(f"unknown nominal type {t.id} for Packed1 derivation")

    def _derive_nominal_record(
        self, rec: RecordDef, visiting: set[NominalID], top_fields: list[str] | None, is_top: bool
    ) -> tuple[int, int, _CanonNode]:
        fields = self._ordered_nominal_fields(rec)
        min_sum, max_sum, f_nodes, order = 0, 0, [], []
        for f in fields:
            f_min, f_max, f_schema = self._derive_bytes(f.type, visiting)
            min_sum = _safe_add_u64(min_sum, f_min)
            max_sum = _safe_add_u64(max_sum, f_max)
            f_nodes.append(_clist(_cuint(f.field_id), _ctext(f.name), f_schema))
            order.append(f.name)
        if is_top and top_fields is not None:
            top_fields.extend(order)
        return min_sum, max_sum, _clist(
            _ctext("nominal_record"), _ctext(str(rec.id)), _cuint(rec.id.lineage), _clist(*f_nodes)
        )

    def _derive_nominal_choice(
        self, ch: ChoiceDef, visiting: set[NominalID], top_tags: dict[int, str] | None, is_top: bool
    ) -> tuple[int, int, _CanonNode]:
        if not ch.variants:
            raise CodecError(f"Packed1 choice {ch.id} has no variants")
        variants = sorted(ch.variants, key=lambda v: v.tag)
        min_all, max_all, v_nodes, tag_map = _MAX_UINT64, 0, [], {}
        for i, v in enumerate(variants):
            if i > 0 and v.tag == variants[i - 1].tag:
                raise CodecError(f"Packed1 choice {ch.id} has duplicate tag {v.tag}")
            tag_map[v.tag] = v.name
            v_min = v_max = _uvarint_len(v.tag)
            f_nodes = []
            for f in v.fields:
                f_min, f_max, f_schema = self._derive_bytes(f.type, visiting)
                v_min = _safe_add_u64(v_min, f_min)
                v_max = _safe_add_u64(v_max, f_max)
                f_nodes.append(_clist(_ctext(f.name), f_schema))
            min_all, max_all = min(min_all, v_min), max(max_all, v_max)
            v_nodes.append(_clist(_cuint(v.tag), _ctext(v.name), _clist(*f_nodes)))
        if is_top and top_tags is not None:
            top_tags.update(tag_map)
        return min_all, max_all, _clist(
            _ctext("nominal_choice"), _ctext(str(ch.id)), _cuint(ch.id.lineage), _clist(*v_nodes)
        )

    def encode(self, t: Packed1Type, val: Any, *, carrier: str = "bytes") -> bytes | tuple[int, ...]:
        """Encode val into canonical Packed1 bytes (or nibble symbols if carrier='nibbles')."""
        self.derive(t, carrier)
        dst = bytearray()
        self._encode_into(dst, t, val)
        raw = bytes(dst)
        return bytes_to_nibbles(raw) if carrier == "nibbles" else raw

    def _encode_record_fields(
        self, dst: bytearray, fields: Sequence[tuple[str, Packed1Type]], val: Any, rec_name: str
    ) -> None:
        if not isinstance(val, Mapping):
            raise CodecError(f"expected mapping for record {rec_name}, got {type(val).__name__}")
        _check_no_extra_fields(val, {name for name, _ in fields}, rec_name)
        for fname, ftype in fields:
            if fname not in val:
                raise CodecError(f"missing required field {fname!r} in record {rec_name}")
            self._encode_into(dst, ftype, val[fname])

    def _encode_into(self, dst: bytearray, t: Packed1Type, val: Any) -> None:
        if isinstance(t, UnitType):
            if val is not None and val != ():
                raise CodecError(f"expected None or () for Unit, got {val!r}")
            return
        if isinstance(t, BoolType):
            if type(val) is not bool:
                raise CodecError(f"expected bool, got {type(val).__name__}")
            dst.append(1 if val else 0)
            return
        if isinstance(t, GlyphType):
            if type(val) is not int or not (0 <= val < t.alphabet):
                raise CodecError(f"expected glyph int in 0..{t.alphabet - 1}, got {val!r}")
            dst.append(val)
            return
        if isinstance(t, TokenType):
            if type(val) is not int or not (0 <= val <= 0xFFFF):
                raise CodecError(f"expected uint16 token int, got {val!r}")
            dst.extend(struct.pack(">H", val))
            return
        if isinstance(t, QuantityType):
            if type(val) is not int or not (t.low <= val <= t.high):
                raise CodecError(f"quantity {val!r} outside interval [{t.low},{t.high}]")
            dst.extend(struct.pack(">Q", val))
            return
        if isinstance(t, BytesType):
            if isinstance(val, (bytes, bytearray)):
                raw = bytes(val)
            elif isinstance(val, str):
                raw = val.encode("utf-8")
            else:
                raise CodecError(f"expected bytes or str for Bytes({t.kind}), got {type(val).__name__}")
            if not (t.low <= len(raw) <= t.high):
                raise CodecError(f"Bytes({t.kind}) length {len(raw)} outside [{t.low},{t.high}]")
            _validate_bytes_payload(t.kind, raw)
            dst.extend(encode_uvarint(len(raw)))
            dst.extend(raw)
            return
        if isinstance(t, SeqType):
            if not isinstance(val, (list, tuple)):
                raise CodecError(f"expected list or tuple for Seq, got {type(val).__name__}")
            if not (t.low <= len(val) <= t.high):
                raise CodecError(f"Seq length {len(val)} outside [{t.low},{t.high}]")
            if t.low != t.high:
                dst.extend(encode_uvarint(len(val)))
            for item in val:
                self._encode_into(dst, t.elem, item)
            return
        if isinstance(t, TupleType):
            if not isinstance(val, (list, tuple)) or len(val) != len(t.elems):
                raise CodecError(f"expected tuple of {len(t.elems)} elements")
            for elem_t, item in zip(t.elems, val):
                self._encode_into(dst, elem_t, item)
            return
        if isinstance(t, RecordType):
            self._encode_record_fields(dst, self._ordered_struct_fields(t), val, _type_name(t))
            return
        if isinstance(t, (OptionType, ResultType)):
            if not isinstance(val, ChoiceValue):
                raise CodecError(f"expected ChoiceValue, got {type(val).__name__}")
            variants = (
                {0: (), 1: (t.elem,)}
                if isinstance(t, OptionType)
                else {0: (t.ok,), 1: (t.err,)}
            )
            ftypes = variants.get(val.tag)
            if ftypes is None:
                raise CodecError(f"unknown tag {val.tag}")
            if len(val.fields) != len(ftypes):
                raise CodecError(f"tag {val.tag} expects {len(ftypes)} field(s)")
            dst.append(val.tag)
            for ftype, fval in zip(ftypes, val.fields):
                self._encode_into(dst, ftype, fval)
            return
        if isinstance(t, NominalType):
            self._encode_nominal(dst, t, val)
            return
        raise CodecError(f"unsupported Packed1 encode type {t!r}")

    def _encode_nominal(self, dst: bytearray, t: NominalType, val: Any) -> None:
        if t.opaque:
            min_b, max_b = _opaque_byte_bounds(t.id, self.opaque_codecs[t.id])
            handler = self.opaque_handlers.get(t.id)
            if handler is None or handler.encode is None:
                raise CodecError(f"opaque type {t.id} has no runtime Packed1 encode handler registered")
            encoded = handler.encode(val)
            if not (min_b <= len(encoded) <= max_b):
                raise CodecError(f"opaque {t.id} encoded length {len(encoded)} outside [{min_b},{max_b}]")
            dst.extend(encoded)
            return
        if t.id in self.records:
            fields = [(f.name, f.type) for f in self._ordered_nominal_fields(self.records[t.id])]
            self._encode_record_fields(dst, fields, val, str(t.id))
            return
        if t.id in self.choices:
            if not isinstance(val, ChoiceValue):
                raise CodecError(f"expected ChoiceValue for choice {t.id}, got {type(val).__name__}")
            for v in self.choices[t.id].variants:
                if v.tag == val.tag:
                    if len(val.fields) != len(v.fields):
                        raise CodecError(
                            f"choice {t.id} variant {v.name} expects {len(v.fields)} fields, got {len(val.fields)}"
                        )
                    dst.extend(encode_uvarint(v.tag))
                    for f, fv in zip(v.fields, val.fields):
                        self._encode_into(dst, f.type, fv)
                    return
            raise CodecError(f"unknown tag {val.tag} for choice {t.id}")
        raise CodecError(f"unsupported Packed1 encode type {t!r}")

    def decode(
        self,
        t: Packed1Type,
        src: bytes | bytearray | memoryview | Sequence[int],
        *,
        carrier: str = "bytes",
    ) -> Any:
        """Decode canonical Packed1 payload, requiring full consumption."""
        self.derive(t, carrier)
        if carrier == "nibbles":
            if isinstance(src, (bytes, bytearray, memoryview)):
                raise CodecError("nibble carrier decode expects symbol sequence, got bytes")
            raw = nibbles_to_bytes(src)
        else:
            if not isinstance(src, (bytes, bytearray, memoryview)):
                raise CodecError(f"expected bytes-like input, got {type(src).__name__}")
            raw = bytes(src)

        budget = [self.max_zero_size_elements]
        val, offset = self._decode_at(t, memoryview(raw), 0, budget)
        if offset != len(raw):
            raise CodecError(f"Packed1 trailing bytes: {len(raw) - offset} unconsumed")
        return val

    def _min_bytes(self, t: Packed1Type) -> int:
        min_b, _, _ = self._derive_bytes(t, set())
        return min_b

    def _decode_record_fields(
        self,
        fields: Sequence[tuple[str, Packed1Type]],
        view: memoryview,
        offset: int,
        zero_budget: list[int],
    ) -> tuple[dict[str, Any], int]:
        out: dict[str, Any] = {}
        for fname, ftype in fields:
            out[fname], offset = self._decode_at(ftype, view, offset, zero_budget)
        return out, offset

    def _decode_at(
        self, t: Packed1Type, view: memoryview, offset: int, zero_budget: list[int]
    ) -> tuple[Any, int]:
        rem = len(view) - offset
        if isinstance(t, UnitType):
            return None, offset
        if isinstance(t, BoolType):
            if rem < 1:
                raise CodecError("Packed1 truncated Bool")
            b = view[offset]
            if b not in (0, 1):
                raise CodecError(f"Packed1 non-canonical Bool byte 0x{b:02x}")
            return b == 1, offset + 1
        if isinstance(t, GlyphType):
            if rem < 1:
                raise CodecError("Packed1 truncated Glyph")
            g = view[offset]
            if g >= t.alphabet:
                raise CodecError(f"Packed1 glyph {g} out of range 0..{t.alphabet - 1}")
            return g, offset + 1
        if isinstance(t, TokenType):
            if rem < 2:
                raise CodecError("Packed1 truncated Token")
            return struct.unpack_from(">H", view, offset)[0], offset + 2
        if isinstance(t, QuantityType):
            if rem < 8:
                raise CodecError("Packed1 truncated Quantity")
            (val,) = struct.unpack_from(">Q", view, offset)
            if val < t.low or val > t.high:
                raise CodecError(f"Packed1 quantity {val} outside [{t.low},{t.high}]")
            return val, offset + 8
        if isinstance(t, BytesType):
            length, offset = decode_uvarint(view, offset)
            if length > _MAX_UINT32 or length < t.low or length > t.high:
                raise CodecError(f"Packed1 Bytes({t.kind}) length {length} outside [{t.low},{t.high}]")
            if len(view) - offset < length:
                raise CodecError(
                    f"Packed1 truncated Bytes({t.kind}): need {length} bytes, have {len(view) - offset}"
                )
            raw = bytes(view[offset : offset + length])
            return _validate_bytes_payload(t.kind, raw), offset + length
        if isinstance(t, SeqType):
            if t.low == t.high:
                count = t.low
            else:
                count, offset = decode_uvarint(view, offset)
                if count > _MAX_UINT32 or count < t.low or count > t.high:
                    raise CodecError(f"Packed1 Seq length {count} outside [{t.low},{t.high}]")
            e_min = self._min_bytes(t.elem)
            avail = len(view) - offset
            if e_min > 0:
                if count > avail // e_min:
                    raise CodecError(
                        f"Packed1 truncated Seq: need {count} elements (>= {e_min} bytes each), have {avail} bytes"
                    )
            elif count > zero_budget[0]:
                raise CodecError(
                    f"Packed1 Seq zero-size element count {count} exceeds remaining decode work cap {zero_budget[0]}"
                )
            else:
                zero_budget[0] -= count
            items: list[Any] = []
            for _ in range(count):
                elem_val, offset = self._decode_at(t.elem, view, offset, zero_budget)
                items.append(elem_val)
            return items, offset
        if isinstance(t, TupleType):
            elems: list[Any] = []
            for elem_t in t.elems:
                elem_val, offset = self._decode_at(elem_t, view, offset, zero_budget)
                elems.append(elem_val)
            return tuple(elems), offset
        if isinstance(t, RecordType):
            return self._decode_record_fields(self._ordered_struct_fields(t), view, offset, zero_budget)
        if isinstance(t, (OptionType, ResultType)):
            tag, offset = decode_uvarint(view, offset)
            variants = (
                {0: (), 1: (t.elem,)}
                if isinstance(t, OptionType)
                else {0: (t.ok,), 1: (t.err,)}
            )
            ftypes = variants.get(tag)
            if ftypes is None:
                raise CodecError(f"Packed1 unknown tag {tag}")
            parsed: list[Any] = []
            for ftype in ftypes:
                fv, offset = self._decode_at(ftype, view, offset, zero_budget)
                parsed.append(fv)
            return ChoiceValue(tag=tag, fields=tuple(parsed)), offset
        if isinstance(t, NominalType):
            return self._decode_nominal(t, view, offset, zero_budget)
        raise CodecError(f"unsupported Packed1 decode type {t!r}")

    def _decode_nominal(
        self, t: NominalType, view: memoryview, offset: int, zero_budget: list[int]
    ) -> tuple[Any, int]:
        if t.opaque:
            min_b, max_b = _opaque_byte_bounds(t.id, self.opaque_codecs[t.id])
            handler = self.opaque_handlers.get(t.id)
            if handler is None or handler.decode is None:
                raise CodecError(f"opaque type {t.id} has no runtime Packed1 decode handler registered")
            src_tail = bytes(view[offset:])
            val, rest = handler.decode(src_tail)
            if len(rest) > len(src_tail):
                raise CodecError(f"opaque {t.id} decode handler returned tail longer than input")
            consumed = len(src_tail) - len(rest)
            if not (min_b <= consumed <= max_b):
                raise CodecError(f"opaque {t.id} decoded length {consumed} outside [{min_b},{max_b}]")
            return val, offset + consumed
        if t.id in self.records:
            fields = [(f.name, f.type) for f in self._ordered_nominal_fields(self.records[t.id])]
            return self._decode_record_fields(fields, view, offset, zero_budget)
        if t.id in self.choices:
            tag, offset = decode_uvarint(view, offset)
            if tag > _MAX_UINT32:
                raise CodecError(f"Packed1 choice {t.id} tag {tag} overflows u32")
            for v in self.choices[t.id].variants:
                if v.tag == tag:
                    parsed: list[Any] = []
                    for f in v.fields:
                        fv, offset = self._decode_at(f.type, view, offset, zero_budget)
                        parsed.append(fv)
                    return ChoiceValue(tag=v.tag, fields=tuple(parsed)), offset
            raise CodecError(f"Packed1 unknown tag {tag} for choice {t.id}")
        raise CodecError(f"unsupported Packed1 decode type {t!r}")


# --- 32 kHz Acoustic WAV Codec (wire/notation/sound.go + wire/score/acoustic.go) ---

SAMPLE_RATE: Final[int] = 32000
SAMPLES_PER_SYMBOL: Final[int] = SAMPLE_RATE // 250  # 128
CHANNELS: Final[int] = 2
STRIDE: Final[int] = CHANNELS * 2  # 4 bytes per stereo 16-bit frame
CELL_BYTES: Final[int] = SAMPLES_PER_SYMBOL * STRIDE  # 512 bytes
ACOUSTIC_MAGIC: Final[bytes] = b"fari\x01"
SOURCE_HEADER_BYTES: Final[int] = len(ACOUSTIC_MAGIC) + 4 + 32  # 41 bytes
_GLYPH_BASE: Final[int] = 256
_MAX_RIFF_DATA_BYTES: Final[int] = 0xFFFFFFFF - 36

MILLIHZ: Final[tuple[int, ...]] = (
    130813, 146832, 164814, 174614, 195998, 220000, 246942, 261626, 293665, 329628, 349228, 391995, 440000, 493883, 523251, 587330,
    604540, 622254, 640487, 659255, 678573, 698456, 718923, 739989, 761672, 783991, 806964, 830609, 854948, 880000, 905786, 932328,
    959647, 987767, 1016710, 1046502, 1077167, 1108731, 1141219, 1174659, 1209079, 1244508, 1280975, 1318510, 1357146, 1396913, 1437846, 1479978,
    1523344, 1567982, 1613927, 1661219, 1709896, 1760000, 1811572, 1864655, 1919294, 1975533, 2033421, 2093005, 2154334, 2217461, 2282438, 2349318,
)


def frequency(symbol: int) -> float:
    """Return the concert pitch in Hz for symbol 00..63."""
    if type(symbol) is not int or not (0 <= symbol < len(MILLIHZ)):
        raise ValueError(f"symbol {symbol!r} outside 00-63")
    return MILLIHZ[symbol] / 1000.0


@lru_cache(maxsize=1)
def _sound_table() -> tuple[tuple[int, ...], ...]:
    half = (SAMPLE_RATE * 1000) // 2  # 16_000_000
    denom1 = (half * half) // 8192
    last = SAMPLES_PER_SYMBOL - 1  # 127
    denom2 = last * last
    table: list[tuple[int, ...]] = []
    for hz in MILLIHZ:
        samples: list[int] = []
        for i in range(SAMPLES_PER_SYMBOL):
            phase = (i * hz * 4) % (2 * half)
            x = phase % half
            sample = (4 * x * (half - x)) // denom1
            # Match Go signed integer truncation toward zero before wrapping as int16.
            val = (sample * 4 * i * (last - i)) // denom2
            if phase >= half:
                val = -val
            samples.append(val)
        table.append(tuple(samples))
    return tuple(table)


def sound_of(symbol: int) -> tuple[int, ...]:
    """Return the 128-sample signed 16-bit PCM waveform for symbol 00..63."""
    if type(symbol) is not int or not (0 <= symbol < len(MILLIHZ)):
        raise ValueError(f"symbol {symbol!r} outside 00-63")
    return _sound_table()[symbol]


@lru_cache(maxsize=1)
def _inverse_sounds() -> dict[tuple[int, ...], int]:
    return {wave_samples: idx for idx, wave_samples in enumerate(_sound_table())}


def symbol_of(samples: Sequence[int]) -> int:
    """Decode one canonical 128-sample symbol waveform back into 0..63."""
    key = tuple(samples)
    sym = _inverse_sounds().get(key)
    if sym is None:
        raise ValueError("unrecognized Fari sound")
    return sym


@lru_cache(maxsize=1)
def _acoustic_alphabet() -> tuple[tuple[bytes, ...], dict[bytes, int]]:
    sounds = _sound_table()
    silent = (0,) * SAMPLES_PER_SYMBOL
    pack_cell = struct.Struct(f"<{SAMPLES_PER_SYMBOL * CHANNELS}h").pack
    cells: list[bytes] = []
    inverse: dict[bytes, int] = {}
    for k in range(_GLYPH_BASE + len(MILLIHZ)):
        if k >= _GLYPH_BASE:
            left = sounds[k - _GLYPH_BASE]
            right = silent
        else:
            left = sounds[k >> 4]
            right = sounds[k & 0x0F]
        interleaved: list[int] = [0] * (SAMPLES_PER_SYMBOL * CHANNELS)
        interleaved[0::2] = left
        interleaved[1::2] = right
        cell = pack_cell(*interleaved)
        cells.append(cell)
        inverse[cell] = k
    return tuple(cells), inverse


def parse_glyph_prefix(src: bytes | bytearray | memoryview, offset: int) -> int | None:
    """Read one `<00>`..`<63>` literal glyph at src[offset:offset+4], or return None."""
    if offset + 4 > len(src):
        return None
    if src[offset] != 60 or src[offset + 3] != 62:  # '<' and '>'
        return None
    d1 = src[offset + 1] - 48
    d2 = src[offset + 2] - 48
    if not (0 <= d1 <= 6 and 0 <= d2 <= 9) or (d1 == 6 and d2 > 3):
        return None
    return 10 * d1 + d2


def _source_prefix(raw: bytes) -> bytes:
    digest = hashlib.sha256(raw).digest()
    return ACOUSTIC_MAGIC + struct.pack("<I", len(raw)) + digest


def write_source(
    source: bytes | str,
    dest: str | os.PathLike[str] | BinaryIO | None = None,
    *,
    max_source_bytes: int = SOURCE_BYTES_V1,
) -> bytes:
    """Encode Fari source bytes into a 32 kHz stereo PCM WAV matching wire/score."""
    raw = source.encode("utf-8") if isinstance(source, str) else bytes(source)
    if len(raw) == 0 or len(raw) > max_source_bytes:
        raise ValueError(f"invalid Fari source length {len(raw)}")

    cells, _ = _acoustic_alphabet()
    pcm = bytearray()
    for b in _source_prefix(raw):
        pcm.extend(cells[b])

    idx = 0
    n = len(raw)
    while idx < n:
        g = parse_glyph_prefix(raw, idx)
        if g is not None:
            pcm.extend(cells[_GLYPH_BASE + g])
            idx += 4
        else:
            pcm.extend(cells[raw[idx]])
            idx += 1

    # Match score.Performance.Render with zero run events (uvarint(0) = 1 cell).
    pcm.extend(cells[0])

    buf = io.BytesIO()
    with wave.open(buf, "wb") as wf:
        wf.setnchannels(CHANNELS)
        wf.setsampwidth(2)
        wf.setframerate(SAMPLE_RATE)
        wf.writeframes(pcm)
    wav_bytes = buf.getvalue()

    if isinstance(dest, (str, os.PathLike)):
        Path(dest).write_bytes(wav_bytes)
    elif dest is not None:
        dest.write(wav_bytes)
    return wav_bytes


def _expected_pcm_span(stream: BinaryIO) -> tuple[int, int] | None:
    """Validate RIFF/RF64 header alignment and return (data_offset, data_bytes) for RF64."""
    try:
        pos = stream.tell()
    except (OSError, io.UnsupportedOperation):
        return None
    stream.seek(0, io.SEEK_END)
    end = stream.tell()
    stream.seek(pos, io.SEEK_SET)
    total = end - pos
    if total < 44:
        raise ValueError("expected a Fari stereo PCM WAV")
    hdr = stream.read(80)
    stream.seek(pos, io.SEEK_SET)
    magic = hdr[:4]
    if magic == b"RIFF":
        if len(hdr) < 44:
            raise ValueError("expected a Fari stereo PCM WAV")
        riff_size, wave_id = struct.unpack_from("<I4s", hdr, 4)
        if wave_id != b"WAVE" or riff_size + 8 != total:
            raise ValueError("Fari WAV length mismatch")
        if hdr[12:16] == b"fmt " and hdr[36:40] == b"data":
            data_size = struct.unpack_from("<I", hdr, 40)[0]
            if data_size > _MAX_RIFF_DATA_BYTES or data_size + 44 != total:
                raise ValueError("Fari WAV length mismatch")
        return None
    if magic == b"RF64":
        if len(hdr) < 80 or hdr[8:16] != b"WAVEds64" or hdr[48:52] != b"fmt " or hdr[72:76] != b"data":
            raise ValueError("expected a Fari stereo PCM WAV")
        riff_size, = struct.unpack_from("<I", hdr, 4)
        ds64_size, riff64, data_size, sample_count, table_len = struct.unpack_from("<IQQQI", hdr, 16)
        fmt_size, audio_fmt, nch, rate, byte_rate, block_align, bits = struct.unpack_from("<IHHIIHH", hdr, 52)
        data_marker_size, = struct.unpack_from("<I", hdr, 76)
        valid_rf64 = (
            riff_size == 0xFFFFFFFF and ds64_size == 28 and table_len == 0
            and riff64 == data_size + 72 and data_size > _MAX_RIFF_DATA_BYTES
            and data_size % CELL_BYTES == 0 and sample_count == data_size // STRIDE
            and data_marker_size == 0xFFFFFFFF and fmt_size == 16 and audio_fmt == 1
            and nch == CHANNELS and rate == SAMPLE_RATE and byte_rate == SAMPLE_RATE * STRIDE
            and block_align == STRIDE and bits == 16 and 80 + data_size == total
        )
        if not valid_rf64:
            raise ValueError("expected a Fari stereo PCM WAV")
        return 80, data_size
    raise ValueError("expected a Fari stereo PCM WAV")


def read_source(
    source: bytes | bytearray | memoryview | str | os.PathLike[str] | BinaryIO,
    *,
    max_source_bytes: int = SOURCE_BYTES_V1,
) -> bytes:
    """Recover exact Fari source bytes from a 32 kHz stereo PCM WAV."""
    close_stream = False
    if isinstance(source, (bytes, bytearray, memoryview)):
        stream: BinaryIO = io.BytesIO(source)
        close_stream = True
    elif isinstance(source, (str, os.PathLike)):
        stream = Path(source).open("rb")
        close_stream = True
    else:
        stream = source

    try:
        rf64_info = _expected_pcm_span(stream)
        _, inverse = _acoustic_alphabet()

        if rf64_info is not None:
            data_offset, data_bytes = rf64_info
            stream.seek(data_offset, io.SEEK_CUR)
            return _decode_acoustic_stream(
                lambda: stream.read(CELL_BYTES),
                data_bytes // CELL_BYTES,
                inverse,
                max_source_bytes,
            )

        try:
            with wave.open(stream, "rb") as wf:
                if (
                    wf.getnchannels() != CHANNELS
                    or wf.getsampwidth() != 2
                    or wf.getframerate() != SAMPLE_RATE
                    or wf.getcomptype() != "NONE"
                ):
                    raise ValueError("expected a Fari 32 kHz stereo 16-bit PCM WAV")
                nframes = wf.getnframes()
                if nframes % SAMPLES_PER_SYMBOL != 0:
                    raise ValueError("Fari WAV frame count is not cell-aligned")
                return _decode_acoustic_stream(
                    lambda: wf.readframes(SAMPLES_PER_SYMBOL),
                    nframes // SAMPLES_PER_SYMBOL,
                    inverse,
                    max_source_bytes,
                )
        except wave.Error as exc:
            raise ValueError("expected a Fari stereo PCM WAV") from exc
    finally:
        if close_stream:
            stream.close()


def _decode_acoustic_stream(
    read_cell: Callable[[], bytes],
    remaining_cells: int,
    inverse: Mapping[bytes, int],
    max_source_bytes: int,
) -> bytes:
    def next_cell() -> int:
        nonlocal remaining_cells
        if remaining_cells <= 0:
            raise EOFError("unexpected EOF in Fari WAV")
        cell = read_cell()
        if len(cell) != CELL_BYTES:
            raise EOFError("truncated Fari PCM cell")
        remaining_cells -= 1
        sym = inverse.get(cell)
        if sym is None:
            raise ValueError("unrecognized Fari PCM cell")
        return sym

    return _decode_acoustic_source(next_cell, remaining_cells, max_source_bytes)


def _decode_acoustic_source(
    next_cell: Callable[[], int], remaining_cells: int, max_source_bytes: int
) -> bytes:
    if remaining_cells < SOURCE_HEADER_BYTES:
        raise ValueError("truncated acoustic source header")
    hdr = bytearray(SOURCE_HEADER_BYTES)
    for i in range(SOURCE_HEADER_BYTES):
        sym = next_cell()
        if sym >= _GLYPH_BASE:
            raise ValueError("unexpected glyph in acoustic framing")
        hdr[i] = sym
    remaining_cells -= SOURCE_HEADER_BYTES

    if hdr[: len(ACOUSTIC_MAGIC)] != ACOUSTIC_MAGIC:
        raise ValueError("invalid acoustic source header")
    (src_len,) = struct.unpack_from("<I", hdr, len(ACOUSTIC_MAGIC))
    want_sha = bytes(hdr[len(ACOUSTIC_MAGIC) + 4 :])
    if src_len == 0 or src_len > max_source_bytes:
        raise ValueError("invalid acoustic source header")
    # Each cell expands to at most 4 bytes (<00>..<63>), preventing unbounded work.
    if remaining_cells < (src_len + 3) // 4:
        raise ValueError("truncated acoustic source payload")

    out = bytearray()
    while len(out) < src_len:
        sym = next_cell()
        if sym < _GLYPH_BASE:
            out.append(sym)
        else:
            k = sym - _GLYPH_BASE
            out.extend((60, 48 + k // 10, 48 + k % 10, 62))
    if len(out) != src_len:
        raise ValueError("glyph crosses acoustic field boundary")
    raw = bytes(out)
    if hashlib.sha256(raw).digest() != want_sha:
        raise ValueError("Fari source checksum mismatch")
    return raw
