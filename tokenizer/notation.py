"""Fari Notation. Translate local symbol atoms across v0 (0..15), v1 (4096/65536), and Fari 3 (0..63)."""

VERSION = "fari-notation/1"
KINDS = ("say", "part", "end", "cancel", "which", "clarify", "echo", "teach", "refer")
MAX_SYMBOL_V0 = 15
MAX_SYMBOL_64 = 63
FRAME_V0 = 256
FRAME_V1 = 4096
STREAM_V0 = 4096
STREAM_V1 = 65536
DIGITS = tuple(f"<{i:02}>" for i in range(16))
DIGITS_64 = tuple(f"<{i:02}>" for i in range(64))
ATOMS = DIGITS + tuple(f"<{kind}>" for kind in KINDS)
ATOMS_64 = DIGITS_64 + tuple(f"<{kind}>" for kind in KINDS)


def _resolve_profile(max_symbols=None, alphabet=16, stream=False, version="v0"):
    if version not in ("v0", "v1", "fari/stream/v0", "fari/stream/v1"):
        raise ValueError(f"unknown stream version {version!r}")
    if alphabet not in (16, 64):
        raise ValueError(f"expected alphabet 16 or 64, got {alphabet!r}")
    is_v1 = version in ("v1", "fari/stream/v1")
    if max_symbols is None:
        if stream:
            max_symbols = STREAM_V1 if is_v1 else STREAM_V0
        else:
            max_symbols = FRAME_V1 if is_v1 else FRAME_V0
    elif type(max_symbols) is not int or max_symbols <= 0:
        raise ValueError("max_symbols must be a positive int")
    return max_symbols, alphabet


def _check(kind, payload, *, max_symbols=FRAME_V0, alphabet=16):
    if kind not in KINDS:
        raise ValueError("unknown frame kind")
    if len(payload) > max_symbols or any(
        type(x) is not int or not 0 <= x < alphabet for x in payload
    ):
        bits = "four-bit" if alphabet == 16 else "six-bit"
        raise ValueError(f"expected at most {max_symbols} {bits} symbols")
    if kind in ("say", "part", "teach", "clarify") and not payload:
        raise ValueError("missing payload")
    if kind == "cancel" and payload:
        raise ValueError("cancel has no payload")


def spell(kind, payload, *, max_symbols=None, alphabet=16, stream=False, version="v0"):
    """Render a frame kind and symbol sequence (0..15 by default, or 0..63 with alphabet=64) as local text."""
    limit, alpha = _resolve_profile(max_symbols, alphabet, stream=stream, version=version)
    values = tuple(payload)
    _check(kind, values, max_symbols=limit, alphabet=alpha)
    digits = DIGITS if alpha == 16 else DIGITS_64
    return f"<{kind}>" + "".join(digits[x] for x in values)


def unspell(ids, *, max_symbols=None, alphabet=16, stream=False, version="v0"):
    """Split one canonical notation ID sequence into a kind and wire symbols."""
    limit, alpha = _resolve_profile(max_symbols, alphabet, stream=stream, version=version)
    atoms = ATOMS if alpha == 16 else ATOMS_64
    values = tuple(ids)
    if not values or type(values[0]) is not int or not alpha <= values[0] < len(atoms):
        raise ValueError("expected one initial frame kind")
    kind = KINDS[values[0] - alpha]
    payload = values[1:]
    _check(kind, payload, max_symbols=limit, alphabet=alpha)
    return kind, payload


def spell_tokens(tokens, *, alphabet=64):
    """Render raw wire symbols (0..15 or 0..63) as `<00>`..`<63>` notation text."""
    if alphabet not in (16, 64):
        raise ValueError(f"expected alphabet 16 or 64, got {alphabet!r}")
    digits = DIGITS if alphabet == 16 else DIGITS_64
    values = tuple(tokens)
    if any(type(x) is not int or not 0 <= x < alphabet for x in values):
        raise ValueError(f"expected symbols in 0..{alphabet - 1}")
    return "".join(digits[x] for x in values)


def parse_glyphs(text, *, max_symbols=None, alphabet=16, stream=False, version="v0"):
    """Parse `<00>`..`<15>` (or `<63>` when alphabet=64) glyph text into a tuple of ints."""
    if not isinstance(text, str):
        raise TypeError("expected glyph string")
    limit, alpha = _resolve_profile(max_symbols, alphabet, stream=stream, version=version)
    if (len(text) + 3) // 4 > limit:
        raise ValueError(f"payload exceeds {limit} symbols")
    if len(text) % 4 != 0:
        raise ValueError(f"expected <00> through <{alpha - 1:02}>")
    out = []
    for pos in range(0, len(text), 4):
        chunk = text[pos : pos + 4]
        if chunk[0] != "<" or chunk[3] != ">" or not chunk[1:3].isascii() or not chunk[1:3].isdigit():
            raise ValueError(f"expected <00> through <{alpha - 1:02}> at symbol {len(out) + 1}")
        val = int(chunk[1:3])
        if val >= alpha:
            raise ValueError(f"expected <00> through <{alpha - 1:02}> at symbol {len(out) + 1}")
        out.append(val)
    return tuple(out)


class LiteralNotes:
    """Separate local byte-pair codec. Notes never represent frames."""

    def __init__(self, tokenizer_path=None, *, atom_count=len(ATOMS)):
        import json
        from pathlib import Path

        from tokenizers import Tokenizer

        path = Path(__file__).with_name("tokenizer.json") if tokenizer_path is None else Path(tokenizer_path)
        spec = json.loads(path.read_bytes())
        # Keep the exact byte alphabet and merges. Disable reserved spellings
        # in this instance alone, without renumbering any vocabulary entries.
        spec["added_tokens"] = []
        self._atom_count = atom_count
        self._tok = Tokenizer.from_str(json.dumps(spec))

    def _check_ids(self, ids):
        size = self._tok.get_vocab_size()
        if any(type(i) is not int or not self._atom_count <= i < size for i in ids):
            raise ValueError("expected only local text IDs")

    def encode(self, text):
        if not isinstance(text, str):
            raise TypeError("expected a literal string")
        ids = self._tok.encode(text).ids
        self._check_ids(ids)
        return ids

    def decode(self, ids):
        values = list(ids)
        self._check_ids(values)
        return self._tok.decode(values)
