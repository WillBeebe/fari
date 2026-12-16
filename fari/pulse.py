"""Local bounded Fari events. No network service, timer or authority to write a home."""

from dataclasses import dataclass
from time import monotonic_ns

from tokenizers import Tokenizer

from tokenizer.notation import spell, unspell

from .teaching import NOTATION


def tokenizer():
    return Tokenizer.from_file(str(NOTATION))


def deliver(ch, tok, side, kind, values, cite=None):
    values = tuple(values)
    tag, digits = unspell(tok.encode(spell(kind, values)).ids)
    if (tag, digits) != (kind, values):
        raise ValueError("different notation")
    result = ch.read(ch.send(side, tag, digits, reply_to=cite))
    if (result.kind, result.sender, result.reply_to) != (kind, side, cite):
        raise ValueError("unexpected receipt")
    return result


@dataclass(frozen=True)
class Action:
    tick: int
    choice: int
    event: str
    reply: str
    root: str
    elapsed_ms: float


class Playback:
    """One link, one observation in flight. tick is a local source ordinal.

    The only effect is to select one entry in a fixed local gallery. No action
    on a provisional, canceled, unknown, ambiguous or repeated observation.
    A failed round invalidates this driver. Never retry an uncertain effect.
    """

    def __init__(self, channel, tok, size):
        if type(size) is not int or not 1 <= size <= 255:
            raise ValueError("invalid gallery size")
        self.ch = channel
        self.tok = tok
        self.size = size
        self.last = -1
        self.closed = False
        self.actions = []

    def push(self, tick, word, decide):
        if self.closed or type(tick) is not int or not self.last < tick <= 65535:
            raise ValueError("stale or invalid event")
        word = tuple(word)
        if len(word) > 256:
            raise ValueError("event too large")
        self.closed = True
        start = monotonic_ns()
        stamp = tuple((tick >> i) & 15 for i in (12, 8, 4, 0))
        header = deliver(self.ch, self.tok, "a", "part", stamp)
        self.last = tick
        if not word:
            deliver(self.ch, self.tok, "a", "cancel", (), header.id)
            self.closed = False
            return None
        event = deliver(self.ch, self.tok, "a", "end", word, header.id)
        if event.tokens[:4] != stamp or len(event.tokens) <= 4:
            raise ValueError("invalid completed event")
        # The policy only receives the verified payload. No expected index,
        # ordinal, original sample, filename, transcript or actor label.
        choice = decide(event.tokens[4:])
        if choice is None:
            payload = (15, 15)
        elif type(choice) is int and 0 <= choice < self.size:
            payload = divmod(choice, 16)
        else:
            raise ValueError("unknown gallery entry")
        answer = deliver(self.ch, self.tok, "b", "echo", payload, event.id)
        if len(answer.tokens) != 2:
            raise ValueError("invalid choice")
        a, b = answer.tokens
        slot = a * 16 + b
        if slot >= self.size and slot != 255:
            raise ValueError("outside gallery")
        ack = deliver(self.ch, self.tok, "a", "refer", (int(slot != 255),), answer.id)
        self.closed = False
        if slot == 255:
            return None
        item = Action(
            tick, slot, event.id, answer.id, ack.root, (monotonic_ns() - start) / 1e6
        )
        self.actions.append(item)
        return item
