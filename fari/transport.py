"""Fari v0 signed streaming speech between two disposable local handsets."""

import json
import os
import re
import secrets
import select
import subprocess
from contextlib import contextmanager
from dataclasses import dataclass
from hashlib import sha256
from pathlib import Path
from time import monotonic

_WIRE = Path(__file__).resolve().parent.parent / "wire" / "wire"
_KINDS = ("say", "part", "end", "cancel", "which", "clarify", "echo", "teach", "refer")


def _binding(bundle, a, b):
    if not isinstance(bundle, str) or not re.fullmatch("[0-9a-fA-F]{64}", bundle):
        raise ValueError("expected a SHA-256 bundle digest")
    if a == b or not all(isinstance(name, str) and name.strip() for name in (a, b)):
        raise ValueError("expected two distinct seat names")
    names = json.dumps([a, b], separators=(",", ":")).encode()
    return sha256(b"fari/pair/v0\0" + bytes.fromhex(bundle) + names).hexdigest()


@dataclass(frozen=True)
class Frame:
    """Verified speech. Part tokens are provisional. End tokens cover the full stream."""

    id: str
    sender: str
    kind: str
    tokens: tuple[int, ...]
    reply_to: str | None
    seq: int
    root: str


def _receive(pipe):
    # The first receipt includes setup. Go bounds setup and transfer at 10 s each.
    limit = monotonic() + 25
    raw = bytearray()
    while len(raw) < 4096:
        remaining = limit - monotonic()
        if remaining <= 0 or not select.select([pipe], [], [], remaining)[0]:
            raise TimeoutError("Fari receipt timed out")
        chunk = os.read(pipe.fileno(), 4096 - len(raw))
        if not chunk:
            raise RuntimeError("Fari bridge closed before verification")
        raw.extend(chunk)
        if raw.endswith(b"\n"):
            return json.loads(raw)
    raise RuntimeError("oversized Fari receipt")


class _Channel:
    """Serial driver. The Go bridge checks frame grammar on both replicas."""

    def __init__(self, proc):
        self._proc = proc
        self._frames = {}
        self._roots = set()
        self._parts = {}
        self._closed = False
        self.root = None

    @property
    def count(self):
        return len(self._roots)

    def read(self, ident):
        """Look up the verified receiving side of a frame in this open session."""
        if self._closed:
            raise RuntimeError("closed circuit")
        if not isinstance(ident, str) or ident not in self._frames:
            raise ValueError("unknown reference in this circuit")
        return self._frames[ident]

    def send(self, sender, kind, tokens, reply_to=None):
        """Deliver one frame and return its signed Nexum node ID."""
        if self._closed:
            raise RuntimeError("closed circuit")
        if sender not in ("a", "b") or kind not in _KINDS:
            raise ValueError("unknown sender or frame kind")
        if (
            not isinstance(tokens, (list, tuple))
            or len(tokens) > 256
            or any(type(t) is not int or not 0 <= t <= 65535 for t in tokens)
        ):
            raise ValueError("expected at most 256 unsigned 16-bit tokens")
        packet = {
            "from": sender,
            "kind": kind,
            "tokens": list(tokens),
            "salt": secrets.token_hex(16),
        }
        if reply_to is not None:
            self.read(reply_to)
            packet["reply_to"] = reply_to

        # An uncertain send must end this circuit. The only recoverable bridge
        # rejection comes from local grammar checks before signing or delivery.
        self._closed = True
        line = json.dumps(packet, separators=(",", ":")).encode() + b"\n"
        self._proc.stdin.write(line)
        self._proc.stdin.flush()
        r = _receive(self._proc.stdout)
        if isinstance(r, dict) and set(r) == {"rejected"}:
            self._closed = False
            raise ValueError(r["rejected"])
        if (
            type(r["seq"]) is not int
            or r["seq"] != self.count + 1
            or any(r.get(k) != v for k, v in packet.items())
            or r.get("reply_to") != reply_to
            or any(type(t) is not int for t in r["tokens"])
            or not all(re.fullmatch("[0-9a-f]{64}", r[k]) for k in ("id", "root"))
            or r["id"] in self._frames
            or r["root"] in self._roots
        ):
            raise RuntimeError("unexpected Fari receipt")

        received = tuple(r["tokens"])
        if kind == "part":
            self._parts.setdefault(sender, []).extend(received)
        elif kind == "end":
            received = tuple(self._parts.pop(sender)) + received
        elif kind == "cancel":
            self._parts.pop(sender)
        frame = Frame(
            r["id"],
            r["from"],
            r["kind"],
            received,
            r.get("reply_to"),
            r["seq"],
            r["root"],
        )
        self._frames[frame.id] = frame
        self._roots.add(frame.root)
        self.root = frame.root
        self._closed = False
        return frame.id


@contextmanager
def circuit(bundle, a, b, *, bridge=None):
    """Bind an ordered pair of seat labels to a bundle for one local-only call.

    Use send() serially in the context. Read the receiver's verified frame with
    read(id). Closing discards the session's token buffers and pending streams.
    """
    pin = _binding(bundle, a, b)
    binary = _WIRE if bridge is None else Path(bridge).resolve()
    with subprocess.Popen(
        [binary, "-bundle", pin], stdin=subprocess.PIPE, stdout=subprocess.PIPE
    ) as proc:
        ch = _Channel(proc)
        try:
            yield ch
        finally:
            ch._closed = True
            ch._frames.clear()
            ch._parts.clear()
            try:
                proc.stdin.close()
                proc.wait(timeout=10)
            except (BrokenPipeError, subprocess.TimeoutExpired):
                proc.kill()
                proc.wait()
        if proc.returncode:
            raise RuntimeError("Fari bridge failed")
