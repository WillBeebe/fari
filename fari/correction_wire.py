"""Use existing Fari v0 frames for speaker-local, explicitly referenced questions."""

from collections import Counter, defaultdict
from concurrent.futures import ThreadPoolExecutor
from hashlib import sha256

import numpy as np
from tokenizers import Tokenizer

from .revision import challenge
from .speech import require
from .teaching import NOTATION, frame
from .transport import circuit


def identity(i):
    require(0 <= int(i) < 23, "invalid witness")
    return np.array(divmod(int(i), 16), dtype=np.uint8)


def parse(pair):
    require(
        pair.shape == (2,) and pair.dtype == np.uint8 and np.all(pair < 16),
        "bad origin",
    )
    n = int(pair[0]) * 16 + int(pair[1])
    require(n < 23, "unknown origin")
    return n


def exchange(jobs, pin, workers, play):
    # Reuse one connection per unordered pair in a stage. Start each dialogue
    # without references and verify every intra-dialogue reference on receipt.
    groups = defaultdict(list)
    for key, u, v in jobs:
        a, b = sorted((int(u), int(v)))
        require(0 <= a < b <= 23, "invalid route")
        groups[a, b].append((key, "a" if u == a else "b"))

    def one(job):
        (a, b), batch = job
        tok = Tokenizer.from_file(str(NOTATION))
        kinds = Counter()
        rows = []
        with circuit(pin, f"seat-{a}", f"seat-{b}") as call:

            def send(side, kind, values, ref=None):
                got, node = frame(call, tok, side, kind, values, ref)
                require(np.array_equal(got, values), "message mismatch")
                kinds[kind] += 1
                return got.astype(np.uint8), node

            for key, src in batch:
                rows.append((key, play(key, send, src, "b" if src == "a" else "a")))
            require(call.count == sum(kinds.values()), "frame count")
            return rows, kinds, call.root

    records = {}
    seen = set()
    counts = Counter()
    with ThreadPoolExecutor(max_workers=workers) as pool:
        for pairs, kinds, root in pool.map(one, sorted(groups.items())):
            require(root and root not in seen, "bad root")
            seen.add(root)
            counts.update(kinds)
            for key, item in pairs:
                require(key not in records, "duplicate delivery")
                records[key] = item
    require(len(records) == len(jobs), "undelivered")
    return records, {
        "frames": sum(counts.values()),
        "kinds": dict(counts),
        "sessions": len(seen),
        "roots": sha256("".join(sorted(seen)).encode()).hexdigest(),
    }


def panels(send, src, x):
    a, ref = send(src, "say", x[:, :4])
    b, ref = send(src, "say", x[:, 4:], ref)
    return np.column_stack([a, b]), ref


def ask(send, witness, student, ref, mask, root, y):
    request, question = send(student, "which", mask, ref)
    require(
        request.shape == (48, 3) and request.any() and request.max() == 1,
        "invalid question",
    )
    # A question identifies the disputed cells. The response includes the
    # source declaration and full exercise block so E can evaluate a rule.
    answer, _ = send(witness, "clarify", np.r_[identity(root), y.ravel()], question)
    return parse(answer[:2]), answer[2:].reshape(48, 3)


def scouts(r, x, scout, states, pin, workers):
    def play(i, send, g, e):
        observed, ref = panels(send, g, x[i])
        claim, ref = send(g, "say", scout[i], ref)
        mask = challenge(states[i], observed, claim)
        answer = None
        if mask.any():
            answer = ask(send, g, e, ref, mask, r[i, 6], scout[i])
            require(np.array_equal(answer[1], claim), "inconsistent clarification")
        return observed, claim, mask, answer

    rows, receipt = exchange(
        [(i, g, e) for i, (_, _, _, _, e, _, g, _, _) in enumerate(r)],
        pin,
        workers,
        play,
    )
    return [rows[i] for i in range(len(r))], receipt


def relay(r, requests, pin, workers):
    def play(key, send, g, peer):
        n, _ = key
        x, y, _, _ = requests[n]
        got, ref = panels(send, g, x)
        data, _ = send(g, "teach", np.r_[identity(r[n, 6]), y.ravel()], ref)
        return got, parse(data[:2]), data[2:].reshape(48, 3)

    jobs = [
        ((n, j), r[n, 6], r[n, j])
        for n, row in enumerate(requests)
        if row[2].any()
        for j in (7, 8)
    ]
    return exchange(jobs, pin, workers, play)


def corroborate(r, requests, teacher, others, relayed, pin, workers):
    def play(key, send, peer, e):
        i, j = key
        x, _, mask, _ = requests[i]
        delivered, ref = panels(send, e, x)
        origin = r[i, j]
        if j == 3:
            y = teacher[i]
        elif relayed is not None:
            archived, origin, y = relayed[key]
            require(np.array_equal(delivered, archived), "wrong relayed example")
        else:
            y = others[i, j - 7]
        offer, ref = send(peer, "echo", identity(r[i, j]), ref)
        require(parse(offer) == r[i, j], "unexpected source")
        return ask(send, peer, e, ref, mask, origin, y)

    jobs = [
        ((n, j), r[n, j], r[n, 4])
        for n, row in enumerate(requests)
        if row[2].any()
        for j in (3, 7, 8)
    ]
    return exchange(jobs, pin, workers, play)


def exam(seats, values, valid, pin, workers, reply=False):
    # No masked padding is ever transmitted or scored.
    jobs = [(n, p, 23) if reply else (n, 23, p) for n, p in enumerate(seats)]

    def play(n, send, src, dst):
        return send(src, "say", values[n, valid[n]])[0]

    received, report = exchange(jobs, pin, workers, play)
    result = np.zeros_like(values)
    for n, row in received.items():
        result[n, valid[n]] = row
    return result, report
