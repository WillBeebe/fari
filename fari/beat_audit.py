"""Offline semantic checks for Phase XI. The bridge verifies signatures live.

Frame receipts omit the signed envelopes. The audit checks internal consistency.
Authenticity and model timing require separate evidence.
"""

import re

from .beat_workshop import BRIEFS, NOTES, valid

_DIGEST = re.compile("[0-9a-f]{64}")
_FIELDS = {"id", "root", "seq", "sender", "kind", "reply_to", "tokens"}
# An end receipt contains the reassembled parts, including any terminal payload.
_GRAMMAR = (
    ("a", "teach", 16),
    *(("a", "part", 13),) * 8,
    ("a", "end", 104),
    ("b", "echo", 10),
    ("b", "refer", 1),
    ("a", "refer", 4),
)


def _frames(row, used):
    frames = row.get("frames")
    if not isinstance(frames, list) or len(frames) != len(_GRAMMAR):
        raise ValueError("incomplete or extra frames")
    words = []
    for seq, (frame, (side, kind, size)) in enumerate(zip(frames, _GRAMMAR), 1):
        if not (
            isinstance(frame, dict)
            and frame.keys() == _FIELDS
            and type(frame["seq"]) is int
            and frame["seq"] == seq
            and frame["sender"] == side
            and frame["kind"] == kind
            and frame["reply_to"] == (None if seq <= 2 else frames[seq - 2]["id"])
        ):
            raise ValueError(f"invalid frame or citation at {seq}")
        for key in ("id", "root"):
            value = frame[key]
            if not (
                isinstance(value, str)
                and _DIGEST.fullmatch(value)
                and value not in used
            ):
                raise ValueError(f"invalid or repeated {key} at {seq}")
            used.add(value)
        tokens = frame["tokens"]
        if not (
            isinstance(tokens, (tuple, list))
            and len(tokens) == size
            and all(type(t) is int and 0 <= t < 16 for t in tokens)
        ):
            raise ValueError(f"invalid symbols at {seq}")
        words.append(list(tokens))
    if row.get("event") != frames[9]["id"] or row.get("root") != frames[-1]["root"]:
        raise ValueError("wrong observation or final root")
    if sorted(words[0]) != list(range(16)):
        raise ValueError("invalid teaching permutation")
    if words[9] != [digit for word in words[1:9] for digit in word]:
        raise ValueError("observation differs from its eight parts")
    return words


def _check(row, used):
    if not isinstance(row, dict) or not row:
        raise ValueError("expected an event record")
    words = _frames(row, used)
    model, seen, heard = row.get("model"), row.get("seen"), row.get("heard")
    brief, score = row.get("brief"), row.get("score")
    if not (
        type(model) is int
        and model in range(3)
        and seen in BRIEFS
        and brief in BRIEFS
        and all(
            isinstance(s, str) and len(s) == 8 and set(s) <= set(NOTES)
            for s in (heard, score)
        )
    ):
        raise ValueError("unknown model, brief or note sequence")
    prefix = row.get("prefix")
    if not isinstance(prefix, list) or len(prefix) != 8:
        raise ValueError("expected eight prefixes")
    for i, item in enumerate(prefix, 1):
        if not (
            isinstance(item, dict)
            and item.get("word") == "".join(format(x, "x") for x in words[i])
            and item.get("seen") in BRIEFS
            and item.get("heard") == heard[:i]
        ):
            raise ValueError(f"inconsistent prefix at beat {i}")
    if prefix[-1]["seen"] != seen:
        raise ValueError("visual prediction changed after the last beat")
    if words[10] != [model, BRIEFS.index(seen), *map(NOTES.index, heard)]:
        raise ValueError("prediction does not match the echo")
    confirm, truth = valid(seen, heard), valid(brief, score)
    if row.get("confirm") is not confirm or words[11] != [int(confirm)]:
        raise ValueError("action does not follow the prediction")
    feedback = [
        int(truth),
        int(seen == brief),
        sum(a == b for a, b in zip(heard, score)),
        int(confirm == truth),
    ]
    if row.get("valid") is not truth or words[12] != feedback:
        raise ValueError("feedback differs from the scored prediction")


def audit_event(row: dict) -> None:
    """Check one transfer independently of the rotation schedule."""
    _check(row, set())


def audit(rows: list[dict], names: list[str]) -> None:
    """Check both ordered round robins, including uniqueness across circuits."""
    if not (
        isinstance(names, (list, tuple))
        and len(names) == 23
        and all(isinstance(name, str) and name.strip() for name in names)
        and len(set(names)) == 23
    ):
        raise ValueError("expected 23 distinct seats")
    if not isinstance(rows, list) or len(rows) != 2 * 22 * 23:
        raise ValueError("expected 22 complete waves each of learning and testing")
    used = set()
    for index, row in enumerate(rows):
        turn, seat = divmod(index, 23)
        phase, wave = divmod(turn, 22)
        if not (
            isinstance(row, dict)
            and row.get("phase") == ("learn", "test")[phase]
            and type(row.get("wave")) is int
            and row["wave"] == wave
            and row.get("seat") == names[seat]
            and row.get("peer") == names[(seat + wave + 1) % 23]
        ):
            raise ValueError(f"wrong phase, wave or pairing at row {index}")
        try:
            _check(row, used)
        except ValueError as exc:
            raise ValueError(f"row {index}: {exc}") from exc
