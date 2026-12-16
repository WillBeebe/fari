"""Private Phase XI replay. The material workshop supplies comparisons only.

Each wave has one personal slot per seat. A forced rest takes precedence over
a repair, and either still permits helping a peer. A commission automatically
accepts the scheduled helper. All effects are confined to this return value.
"""

import hashlib
import json
from collections import deque
from copy import deepcopy
from functools import lru_cache
from itertools import product
from pathlib import Path

BRIEFS = ("hush", "echo", "climb")
NOTES = "CEG-"

_CHECKPOINT = "1b91d1e2bb36b0651a4720c210b921e099c3a699927f7a8c3bb4194f81099397"
_SHA256 = "2955c36978af31c684cfa32e768151f665dd66275f587d98f6f739e196d9832a"
_COUNTS = (
    "commissions",
    "turns_lost",
    "repair_attempts",
    "verified_repairs",
    "repairs_due",
    "cost_due",
    "confirmed_in_error",
    "accepted",
    "broken",
    "valid_deliveries",
)


def _eight(score):
    return isinstance(score, str) and len(score) == 8 and set(score) <= set(NOTES)


def valid(brief: str, score: str) -> bool:
    if not _eight(score) or not set("CEG") <= set(score):
        return False
    rests = score.count("-")
    if brief == "hush":
        return rests == 3 and score.endswith("C")
    if brief == "echo":
        return rests == 2 and score[:4] == score[4:]
    return brief == "climb" and rests == 1 and score.endswith("G") and "CEG" in score


def _check_counts(s, rounds):
    if not all(type(s.get(k)) is int and s[k] >= 0 for k in _COUNTS):
        raise ValueError("invalid count")
    if not (
        s["commissions"] + s["turns_lost"] + s["repair_attempts"] <= rounds
        and s["turns_lost"] + s["cost_due"]
        == s["confirmed_in_error"]
        <= s["commissions"]
        and s["cost_due"] <= 1
        and s["broken"] + s["valid_deliveries"] == s["accepted"] <= rounds
        and s["repairs_due"] + s["verified_repairs"] == s["broken"]
        and s["verified_repairs"] <= s["repair_attempts"]
    ):
        raise ValueError("inconsistent workshop balances")


def load_snapshot(handoff: Path, names: list[str]) -> dict:
    """Read the pinned, aggregate-only four-round comparison. No home access."""
    meta = json.loads(handoff.read_bytes())
    if not (
        meta.get("schema") == "material-scores/v1"
        and meta.get("rounds") == 4
        and meta.get("checkpoint") == _CHECKPOINT
        and meta.get("aggregate_sha256") == _SHA256
    ):
        raise ValueError("unexpected material workshop checkpoint")
    local = handoff.with_name("Score-balances-4.json")
    raw = (local if local.exists() else Path(meta["aggregate_path"])).read_bytes()
    if hashlib.sha256(raw).hexdigest() != _SHA256:
        raise ValueError("material workshop digest mismatch")
    data = json.loads(raw)
    if any(meta.get(k) != v for k, v in data.items() if k != "seats"):
        raise ValueError("material workshop handoff mismatch")
    seats = {s["seat"]: s for s in data["seats"]}
    if not (
        len(names) == len(seats) == len(data["seats"]) == 23
        and set(names) == seats.keys()
    ):
        raise ValueError("material workshop roster mismatch")
    for s in seats.values():
        _check_counts(s, 4)
        if not (
            len(s["personal_models"]) == 4
            and set(s["personal_models"]) <= s["routes"].keys()
            and sum(s["routes"].values()) == s["decisions"]
        ):
            raise ValueError("inconsistent workshop routes")
    if sum(s["decisions"] for s in seats.values()) != data["decisions"]:
        raise ValueError("inconsistent workshop decisions")
    return seats


@lru_cache(maxsize=3)
def _options(brief):
    return tuple(
        score
        for cells in product(NOTES, repeat=8)
        if valid(brief, score := "".join(cells))
    )


@lru_cache(maxsize=1024)
def _edit(brief, score):
    """Minimize changed beats. Ties use the fixed C, E, G, rest enumeration."""
    return min(_options(brief), key=lambda s: sum(a != b for a, b in zip(s, score)))


def _check_wave(rows, wave, names, used):
    if {r["seat"] for r in rows} != names or {r["peer"] for r in rows} != names:
        raise ValueError("each seat must own and help exactly once per wave")
    for row in rows:
        if not (
            not ({"slot", "settled", "repair"} & row.keys())
            and type(row["wave"]) is int
            and row["wave"] == wave
            and row["seat"] != row["peer"]
            and isinstance(row["event"], str)
            and row["event"]
            and row["event"] not in used
            and row["brief"] in BRIEFS
            and row["seen"] in BRIEFS
            and _eight(row["score"])
            and _eight(row["heard"])
            and row["confirm"] is valid(row["seen"], row["heard"])
        ):
            raise ValueError("invalid or reused workshop event")
        used.add(row["event"])


def settle(rows: list[dict], names: list[str], snapshot: dict) -> dict:
    """Settle complete waves in order, starting with zero obligations.

    The wire action follows the decoded perception. Only actual ground truth
    determines the costs. Rows without a commission remain perceptual trials.
    """
    roster = set(names)
    size = len(names)
    if not size or len(roster) != size or roster != snapshot.keys():
        raise ValueError("invalid replay roster")
    if not rows or len(rows) % size:
        raise ValueError("incomplete workshop wave")
    seats = {
        n: dict.fromkeys(_COUNTS, 0) | {"name": n, "peer": deepcopy(snapshot[n])}
        for n in names
    }
    debts = {n: deque() for n in names}
    events, used = [], set()
    for wave, start in enumerate(range(0, len(rows), size)):
        batch = rows[start : start + size]
        _check_wave(batch, wave, roster, used)
        # Assign every personal slot before incurring any costs this wave.
        for row in batch:
            name = row["seat"]
            owner = seats[name]
            event = dict(row)
            if owner["cost_due"]:
                slot = "rest"
                owner["cost_due"] = 0
                owner["turns_lost"] += 1
            elif debts[name]:
                slot = "repair"
                due = debts[name][0]
                brief = due["brief"]
                fixed = _edit(brief, due["score"])
                event["repair"] = {
                    "method": "mechanical editor",
                    "event": due["event"],
                    "brief": brief,
                    "score": fixed,
                }
                owner["repair_attempts"] += 1
                if valid(brief, fixed):
                    debts[name].popleft()
                    owner["verified_repairs"] += 1
            else:
                slot = "commission"
                owner["commissions"] += 1
            events.append(event | {"slot": slot, "settled": slot == "commission"})

        for event in events[start:]:
            if not event["settled"]:
                continue
            owner, helper = seats[event["seat"]], seats[event["peer"]]
            helper["accepted"] += 1
            if valid(event["brief"], event["score"]):
                helper["valid_deliveries"] += 1
            else:
                helper["broken"] += 1
                debts[event["peer"]].append(event)
                if event["confirm"]:
                    owner["confirmed_in_error"] += 1
                    owner["cost_due"] = 1

    for name, s in seats.items():
        s["repairs_due"] = len(debts[name])
        _check_counts(s, len(rows) // size)
    return {"seats": list(seats.values()), "events": events}
