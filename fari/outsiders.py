"""Blinded in-context language transfer using only generated data. No study input."""

import argparse
import hashlib
import http.client
import json
import os
import random
import re
from concurrent.futures import ThreadPoolExecutor
from pathlib import Path

# USD per million tokens. These are ceilings, checked against a live quote.
RATES = {
    "grok-4.7": (2.2, 6.6),
    "grok-4.6": (2.2, 6.6),
    "gemini-4-carbon": (4.4, 22),
    "ada-x": (1.54, 4.84),
}
LIMIT = 2400
BASE = "ada.containerlabs.io"


def trial(seat, control):
    """Relabel all factors, permute symbol order, and hold back 12 of 24 combinations."""
    rng = random.Random(31523 + seat)
    symbols = list("abcdefghijklmnop")
    a = rng.sample(symbols, 6)
    t = rng.sample([x + y for x in symbols for y in symbols], 4)
    order = rng.sample(range(3), 3)
    matrix = {}
    for i in range(6):
        for j in range(4):
            plain = a[i] + t[j]
            matrix[str(i + 1) + "WXYZ"[j]] = "".join(plain[k] for k in order)
    names = list(matrix)
    rng.shuffle(names)
    known = [s for s in names if (int(s[0]) + "WXYZ".index(s[1])) % 4 < 2]
    test = [s for s in names if s not in known]
    shown = known[:]
    if control:
        rng.shuffle(shown)
    examples = " ".join(matrix[k] + "=" + v for k, v in zip(known, shown))
    q = (
        "Decode a synthetic machine language. Every three-character string maps to "
        "a digit 1-6 and a letter W,X,Y,Z. The machines share a grammar. There "
        "are no other hints. Infer each requested pair even when uncertain. "
        "No tools. Output exactly 12 pairs in order, space separated, with no "
        "explanations. Examples: "
        + examples
        + ". Decode: "
        + " ".join(matrix[s] for s in test)
    )
    return q, test


def request(method, endpoint, body=None):
    c = http.client.HTTPSConnection(BASE, timeout=150)
    try:
        c.request(
            method,
            endpoint,
            json.dumps(body) if body else None,
            {
                "Content-Type": "application/json",
                "Authorization": "Bearer " + os.environ["ADA_API_KEY"],
            },
        )
        r = c.getresponse()
        if r.status != 200:
            raise RuntimeError("HTTP " + str(r.status))
        return json.load(r)
    finally:
        c.close()


def evaluate(model, seat, control, directory):
    file = directory / f"{model}-{seat:02d}-{int(control)}.json"
    prompt, target = trial(seat, control)
    pin = hashlib.sha256(prompt.encode()).hexdigest()
    if file.exists():
        row = json.loads(file.read_text())
        if row["prompt"] != pin:
            raise ValueError("run directory belongs to another design")
        return row
    row = {
        "model": model,
        "seat": seat,
        "control": control,
        "prompt": pin,
        "ok": False,
        "correct": 0,
        "total": len(target),
    }
    with file.open("x") as f:
        try:
            response = request(
                "POST",
                "/v1/chat/completions",
                {
                    "model": model,
                    "messages": [{"role": "user", "content": prompt}],
                    "max_tokens": LIMIT,
                    "stream": False,
                },
            )
            row["route"] = response["model"]
            usage = response["usage"]
            row["tokens"] = [usage["prompt_tokens"], usage["completion_tokens"]]
            row["estimated_usd"] = (
                sum(x * y for x, y in zip(row["tokens"], RATES[model])) / 1e6
            )
            choice = response["choices"][0]
            reply = (choice["message"]["content"] or "").strip()
            row["finish"] = choice["finish_reason"]
            row["reply_digest"] = hashlib.sha256(reply.encode()).hexdigest()
            if (
                row["route"] == model
                and row["finish"] == "stop"
                and re.fullmatch(r"[1-6][WXYZ](?:\s+[1-6][WXYZ]){11}", reply)
            ):
                row.update(
                    ok=True,
                    response=reply,
                    correct=sum(x == y for x, y in zip(reply.split(), target)),
                )
        except (
            KeyError,
            ValueError,
            RuntimeError,
            OSError,
            http.client.HTTPException,
            TypeError,
        ) as e:
            row["error"] = (
                str(e)[:20] if isinstance(e, RuntimeError) else type(e).__name__
            )
        json.dump(row, f)
    return row


def report(rows):
    stats = {}
    for model in sorted({r["model"] for r in rows}):
        panel = [r for r in rows if r["model"] == model]
        stats[model] = {
            "n": len(panel),
            "ok": sum(r["ok"] for r in panel),
            "usage_rows": sum("tokens" in r for r in panel),
            "estimated_usd": round(sum(r.get("estimated_usd", 0) for r in panel), 5),
        }
        for b in [False, True]:
            group = [r for r in panel if r["ok"] and r["control"] == b]
            stats[model]["shuffled" if b else "taught"] = [
                sum(r["correct"] for r in group),
                sum(r["total"] for r in group),
            ]
    return stats


def main():
    ap = argparse.ArgumentParser(description=__doc__)
    ap.add_argument("--out", type=Path, required=True)
    ap.add_argument(
        "--models", choices=RATES, nargs="+", default=["grok-4.7", "gemini-4-carbon"]
    )
    ap.add_argument("--seats", type=int, choices=range(1, 24), default=1)
    ap.add_argument("--live", action="store_true", help="allow metered Ada calls")
    a = ap.parse_args()
    if not a.live:
        print(
            json.dumps(
                report([json.loads(f.read_text()) for f in a.out.glob("*.json")]),
                indent=2,
            )
        )
        return
    os.umask(0o077)
    a.out.mkdir(parents=True, exist_ok=True)
    quote = {
        d["id"]: d["pricing"]
        for d in request("GET", "/v1/models")["data"]
        if d["id"] in a.models
    }
    jobs, maximum = [], 0.0
    for m in sorted(set(a.models)):
        rates = RATES[m]
        p = quote[m]
        if (
            p["status"] != "priced"
            or p["input_per_musd"] > rates[0] * 1e6
            or p["output_per_musd"] > rates[1] * 1e6
        ):
            raise ValueError("unpriced or over ceiling")
        for i in range(a.seats):
            for b in (False, True):
                if len(trial(i, b)[0].encode()) > 750:
                    raise ValueError("prompt too large")
                maximum += (2000 * rates[0] + LIMIT * rates[1]) / 1e6
                jobs.append((m, i, b))
    if maximum > 6.0:
        raise ValueError("run exceeds reserved budget")
    print("Conservative USD reservation", round(maximum, 4), flush=True)
    random.Random(3346).shuffle(jobs)
    with ThreadPoolExecutor(5) as pool:
        rows = []
        for start in range(0, len(jobs), 5):
            rows.extend(
                pool.map(lambda job: evaluate(*job, a.out), jobs[start : start + 5])
            )
            if any(
                r.get("error") in {"HTTP 401", "HTTP 403", "HTTP 429"} for r in rows
            ):
                print("Stopped for provider access or quota. Failed calls excluded.")
                break
    print(json.dumps(report(rows), indent=2))


if __name__ == "__main__":
    main()
