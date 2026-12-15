"""Fari Notation v1. Translate the nibble subset of Fari v0 frames locally."""

VERSION = "fari-notation/1"
KINDS = ("say", "part", "end", "cancel", "which", "clarify", "echo", "teach", "refer")
DIGITS = tuple(f"<{i:02}>" for i in range(16))
ATOMS = DIGITS + tuple(f"<{kind}>" for kind in KINDS)


def _check(kind, payload):
    if kind not in KINDS:
        raise ValueError("unknown frame kind")
    if len(payload) > 256 or any(
        type(x) is not int or not 0 <= x < 16 for x in payload
    ):
        raise ValueError("expected at most 256 four-bit symbols")
    if kind in ("say", "part", "teach", "clarify") and not payload:
        raise ValueError("missing payload")
    if kind == "cancel" and payload:
        raise ValueError("cancel has no payload")


def spell(kind, payload):
    """Render a frame kind and a sequence of 0–15 payload values as local text."""
    values = tuple(payload)
    _check(kind, values)
    return f"<{kind}>" + "".join(DIGITS[x] for x in values)


def unspell(ids):
    """Split one canonical notation ID sequence into a kind and wire symbols."""
    values = tuple(ids)
    if not values or type(values[0]) is not int or not 16 <= values[0] < len(ATOMS):
        raise ValueError("expected one initial frame kind")
    kind = KINDS[values[0] - 16]
    payload = values[1:]
    _check(kind, payload)
    return kind, payload


class LiteralNotes:
    """Separate local byte-pair codec. Notes never represent frames."""

    def __init__(self):
        import json
        from pathlib import Path

        from tokenizers import Tokenizer

        spec = json.loads(Path(__file__).with_name("tokenizer.json").read_bytes())
        # Keep the exact byte alphabet and merges. Disable reserved spellings
        # in this instance alone, without renumbering any vocabulary entries.
        spec["added_tokens"] = []
        self._tok = Tokenizer.from_str(json.dumps(spec))

    def _check_ids(self, ids):
        size = self._tok.get_vocab_size()
        if any(type(i) is not int or not len(ATOMS) <= i < size for i in ids):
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
        text = self._tok.decode(values)
        if self.encode(text) != values:
            raise ValueError("noncanonical literal note")
        return text
