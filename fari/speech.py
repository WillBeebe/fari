"""Phase I. Replay frozen 3 × 16 speech locally and export only aggregate checks."""

import argparse
import hashlib
import json
from dataclasses import dataclass
from pathlib import Path

import numpy as np

N, WIDTH = 23, 16
SEED, DRAWS = 31543, 10_000
ACTIONS = (
    "accept",
    "close",
    "confirm",
    "counter",
    "decline",
    "deliver",
    "dispute",
    "invite",
    "offer",
    "rest",
    "solo",
)


@dataclass(frozen=True)
class Sources:
    owners: np.ndarray
    labels: np.ndarray
    codes: np.ndarray


@dataclass(frozen=True)
class Study:
    table: np.ndarray  # [256*a + 16*b + c, listener, (action, topic)]
    actions: tuple
    fields: tuple
    train: Sources  # raw forms used for teaching
    held: Sources  # spoken forms after echo conventions
    late: Sources


def require(condition, reason):
    if not condition:
        raise ValueError(reason)


def numbers(x, shape, maximum):
    x = np.asarray(x)
    require(
        x.shape == shape and x.dtype.kind in "iu" and np.all((0 <= x) & (x < maximum)),
        "invalid shape or integer range",
    )
    return x.astype(np.int64)


def phrase(codes):
    return np.asarray(codes, dtype=np.int64) @ np.array([256, 16, 1])


def verify_bundle(root):
    # Recreate the original manifest digest, never following paths supplied in it.
    bundle = json.loads((root / "bundle.json").read_text())
    files = ["tokenizer.json", "channel.npz", "models.json", "audit.json", "conventions.json"]
    files += [f"home-{i:02}.safetensors" for i in range(N)]
    files += [f"ear-{i:02}.npz" for i in range(N)]
    require(sorted(bundle["files"]) == sorted(files), "unexpected bundle contents")
    digest = hashlib.sha256(b"decision-language/1")
    for name in sorted(files):
        digest.update(name.encode())
        with (root / name).open("rb") as src:
            digest.update(hashlib.file_digest(src, "sha256").digest())
    require(digest.hexdigest() == bundle["pin"], "frozen bundle changed")


def array_file(path, *names):
    with np.load(path, allow_pickle=False) as archive:
        return {k: archive[k] for k in (names or archive.files)}


def encode(states, w):
    # Original speaker projection on cached activations. Never read journals.
    x = np.concatenate([states[:, 0, 0], states[:, 1, 1], states[:, -1, 3]], axis=1)
    x = np.clip((x - w["mu"]) / w["scale"], -5, 5)
    z = np.tanh(x @ w["first.weight"].T + w["first.bias"])
    logits = z @ w["last.weight"].T + w["last.bias"]
    require(np.isfinite(logits).all(), "nonfinite speaker outputs")
    return logits.reshape(-1, 3, WIDTH).argmax(2)


def listen(root, n_actions, n_topics):
    forms = np.indices((WIDTH,) * 3).reshape(3, -1).T
    x = np.eye(WIDTH, dtype=np.float32)[forms].reshape(len(forms), -1)
    table = np.empty((len(forms), N, 2), dtype=np.int64)
    hidden = np.empty((len(forms), N, 96), dtype=np.float32)
    for i in range(N):
        w = array_file(root / f"ear-{i:02}.npz")
        h = np.tanh(x @ w["inbox.weight"].T + w["inbox.bias"])
        logits = h @ w["read.weight"].T + w["read.bias"]
        require(
            logits.shape == (len(forms), n_actions + n_topics) and np.isfinite(logits).all(),
            "invalid listener",
        )
        table[:, i, 0] = logits[:, :n_actions].argmax(1)
        table[:, i, 1] = logits[:, n_actions:].argmax(1)
        hidden[:, i] = h
    return table, hidden


def panels(sources):
    """One row per authored choice. Omit that choice's author from listeners."""
    peers = np.arange(N - 1)[None, :]
    return peers + (peers >= sources.owners[:, None])


def verify_readings(s, rows, table, hidden, recorded, start=0, raw=None):
    """Validate every ordered delivery, the spoken tokens and both readouts."""
    n = len(s.owners)
    late = raw is None
    require(
        rows.shape == (n * (N - 1), 9 if late else 11) and rows.dtype.kind in "iu",
        "unexpected reading matrix",
    )
    q, sender, peer = rows[:, :3].astype(np.int64).T
    q = q - start
    require(
        np.all((0 <= q) & (q < n)) and np.all((0 <= peer) & (peer < N)), "invalid reading index"
    )
    expected = np.arange(n)[:, None] * N + panels(s)
    require(
        np.array_equal(sender, s.owners[q])
        and np.array_equal(np.sort(q * N + peer), expected.ravel()),
        "duplicate, missing or misattributed reading",
    )
    pos = 3 if late else 4
    require(np.array_equal(s.codes[q], rows[:, pos : pos + 3]), "spoken symbols changed")
    code = phrase(s.codes)[q]
    reading = table[code, peer]
    require(
        np.array_equal(reading, rows[:, pos + 3 : pos + 5])
        and recorded.shape == (len(rows), 96)
        and np.allclose(hidden[code, peer], recorded, atol=2e-6, rtol=0),
        "listener replay mismatch",
    )
    if late:
        require(
            np.array_equal((reading == s.labels[q]).all(1), rows[:, 8]), "late match flags changed"
        )
    else:
        rank = np.random.default_rng(31526).permutation(N)
        distance = np.abs(rank[sender] - rank[peer])
        require(
            np.array_equal(np.minimum(distance, N - distance) <= 3, rows[:, 3])
            and np.array_equal(table[phrase(raw)[q], peer], rows[:, 9:11]),
            "teaching split or pre-echo predictions changed",
        )


def load(study):
    root = Path(study)
    verify_bundle(root)
    w = array_file(root / "channel.npz")
    actions, fields = tuple(w["actions"].tolist()), tuple(w["fields"].tolist())
    require(
        actions == ACTIONS and len(set(fields)) == len(fields) == 32 and fields[-1] == "other",
        "unexpected target axes",
    )
    table, hidden = listen(root, len(actions), len(fields))
    mapping = json.loads((root / "conventions.json").read_text())
    require(len(mapping) == N, "missing conventions")
    mappings = []
    for entries in mapping:
        pairs = numbers(entries, (len(entries), 2, 3), WIDTH)
        substitutions = {tuple(k): v for k, v in pairs}
        require(len(substitutions) == len(entries), "repeated convention")
        mappings.append(substitutions)

    def sources(owners, labels, raw, n, teaching=False):
        owners = numbers(owners, (n,), N)
        labels = numbers(labels, (n, 2), len(fields))
        require(np.all(labels[:, 0] < len(actions)), "unknown act")
        raw = numbers(raw, (n, 3), WIDTH)
        spoken = (
            raw
            if teaching
            else np.array([mappings[i].get(tuple(row), row) for i, row in zip(owners, raw)])
        )
        return Sources(owners, labels, spoken)

    data = array_file(root / "decisions.npz")
    states = array_file(root / "states.npz", "hidden", "train", "owner")
    cut = 1468
    require(
        data["train"].dtype == np.bool_
        and np.array_equal(data["train"], np.arange(cut + 525) < cut)
        and np.array_equal(states["train"], data["train"])
        and np.array_equal(states["owner"], data["owner"])
        and np.array_equal(encode(states["hidden"], w), data["codes"]),
        "speaker, membership or split changed",
    )
    train = sources(data["owner"][:cut], data["labels"][:cut], data["codes"][:cut], cut, True)
    raw = data["codes"][cut:]
    held = sources(data["owner"][cut:], data["labels"][cut:], raw, 525)
    record = array_file(root / "listening.npz", "results", "heldout")
    verify_readings(held, record["results"], table, hidden, record["heldout"], cut, raw)
    later = array_file(root / "follow/states.npz")
    record = array_file(root / "follow/original.npz")
    late = sources(later["owners"], record["truth"], encode(later["hidden"], w), 262)
    verify_readings(late, record["readings"], table, hidden, record["activations"])
    return Study(table, actions, fields, train, held, late)


def permutation(owners, labels, votes):
    """Exact expectation over whole-label permutations within each speaker.

    The 22 votes for a source move together. For each vote the assigned label
    is marginally uniform over that speaker's sources, including the original.
    """
    groups = [np.flatnonzero(owners == k) for k in np.unique(owners)]
    totals = []
    # Also reconstruct the original study's single shuffle with the same seed.
    order = np.arange(len(owners))
    rng = np.random.default_rng(SEED)
    for ix in groups:
        order[ix] = rng.permutation(ix)
        same = votes[ix, :, None, :] == labels[ix][None, None, :, :]
        expected = [same[..., 0].sum(), same[..., 1].sum(), same.all(-1).sum()]
        correct = (votes[ix] == labels[ix, None, :]).all(-1).sum()
        totals.append([len(ix) * votes.shape[1], correct, *(np.array(expected) / len(ix))])
    totals = np.asarray(totals)
    count, right, action, topic, joint = totals.sum(0)
    # Paired resampling, taking every decision and listener of each speaker.
    indices = np.random.default_rng(SEED).integers(len(groups), size=(DRAWS, len(groups)))
    boot = totals[indices].sum(axis=1)
    changes = (boot[:, 1] - boot[:, 4]) / boot[:, 0]
    shuffled = votes == labels[order, None, :]
    single = {
        "action": int(shuffled[..., 0].sum()),
        "topic": int(shuffled[..., 1].sum()),
        "joint": int(shuffled.all(-1).sum()),
    }
    return {
        "action": action / count,
        "topic": topic / count,
        "joint": joint / count,
        "one_shuffle_correct_votes": single,
        "lift": (right - joint) / count,
        "interval95": np.quantile(changes, [0.025, 0.975]).tolist(),
        "clusters": len(groups),
        "draws": DRAWS,
        "seed": SEED,
    }


def vote_summary(votes, truth):
    counts = (votes == truth[:, None]).sum(axis=1)
    unanimous = (votes == votes[:, :1]).all(1)
    return {
        "correct_votes": int(counts.sum()),
        "rate": float(counts.mean() / votes.shape[1]),
        "majority_correct": int((2 * counts > votes.shape[1]).sum()),
        "all_correct": int((counts == votes.shape[1]).sum()),
        "none_correct": int((counts == 0).sum()),
        "unanimous_wrong": int((unanimous & (counts == 0)).sum()),
    }


def score(study, s):
    votes = study.table[phrase(s.codes)[:, None], panels(s)]
    matrix = {}
    for i, act in enumerate(study.actions):
        readings = votes[s.labels[:, 0] == i, :, 0]
        counts = np.bincount(readings.ravel(), minlength=len(study.actions))
        matrix[act] = {
            "sources": len(readings),
            "votes": {a: int(v) for a, v in zip(study.actions, counts) if v},
        }
    # Majority or unanimity must be for the same ordered pair, never two
    # independently pooled majorities. The catch-all topic is still a label.
    joint = votes @ [len(study.fields), 1]
    target = s.labels @ [len(study.fields), 1]
    # A code that had only one observed meaning during teaching can still
    # be reused for a different intention. Count this separately from votes.
    meanings = {}
    for code, label in zip(phrase(study.train.codes), study.train.labels):
        meanings.setdefault(code, set()).add(tuple(label))
    matched = [
        (meanings[k], tuple(label))
        for k, label in zip(phrase(s.codes), s.labels)
        if k in meanings and len(meanings[k]) == 1
    ]
    risk = {
        "sources": len(matched),
        "changed_meaning": sum(label not in seen for seen, label in matched),
    }
    return {
        "sources": len(s.owners),
        "votes": int(joint.size),
        "unambiguous_in_teaching": risk,
        "distinct_phrases": len(np.unique(phrase(s.codes))),
        "other_topic_sources": int((s.labels[:, 1] == len(study.fields) - 1).sum()),
        "action": vote_summary(votes[:, :, 0], s.labels[:, 0]),
        "topic": vote_summary(votes[:, :, 1], s.labels[:, 1]),
        "joint": vote_summary(joint, target),
        "confusion": matrix,
        "permutation": permutation(s.owners, s.labels, votes),
    }


def probe(study):
    # A minimal pair requires the SAME listener to change action and keep topic.
    table = study.table.reshape(WIDTH, WIDTH**2, N, 2)
    invite, decline = map(study.actions.index, ("invite", "decline"))
    x, y = table[11], table[3]
    change = (x[:, :, 0] == invite) & (y[:, :, 0] == decline)
    joint = change & (x[:, :, 1] == y[:, :, 1])
    heard = np.bincount(phrase(study.train.codes), minlength=WIDTH**3)
    novel = ~heard.reshape(WIDTH, -1)[[11, 3]].any(0)

    def pairs(rows):
        hits = joint[rows].sum(1)
        return {
            "suffixes": len(hits),
            "comparisons": int(hits.size * N),
            "action_change": int(change[rows].sum()),
            "with_same_topic": int(hits.sum()),
            "majority": int((hits > N // 2).sum()),
            "at_least_20": int((hits >= 20).sum()),
            "unanimous": int((hits == N).sum()),
        }

    examples = {}
    for first in (11, 3):
        for last in (8, 9):
            k = int(phrase([first, 15, last]))
            votes = study.table[k]
            actions = np.bincount(votes[:, 0], minlength=len(study.actions))
            topic = np.bincount(votes[:, 1]).argmax()
            examples[f"{first:02}-15-{last:02}"] = {
                "teaching_sources": int(heard[k]),
                "held_sources": int((phrase(study.held.codes) == k).sum()),
                "late_sources": int((phrase(study.late.codes) == k).sum()),
                "actions": {a: int(v) for a, v in zip(study.actions, actions) if v},
                "leading_topic_id": int(topic),
                "topic_votes": int((votes[:, 1] == topic).sum()),
                "pair_success": int(joint[15 * WIDTH + last].sum()),
            }
    common = (study.table == study.table[:, :1, :]).all(1)
    unanimous = common.all(1)
    return {
        "phrases": len(study.table),
        "listeners": N,
        "readings": len(study.table) * N,
        "unanimous_action": int(common[:, 0].sum()),
        "unanimous_topic": int(common[:, 1].sum()),
        "unanimous_joint": int(unanimous.sum()),
        "untaught": int((heard == 0).sum()),
        "untaught_unanimous_joint": int((unanimous & (heard == 0)).sum()),
        "examples": examples,
        "all_suffixes": pairs(slice(None)),
        "neither_form_taught": pairs(novel),
    }


def audit(study):
    held = score(study, study.held)
    control = held["permutation"]
    passed = control["lift"] >= 0.10 and control["interval95"][0] > 0
    return {
        "passed": bool(passed),
        "training_sources": len(study.train.owners),
        "gate": "Held joint lift >= 0.10 and paired 95% lower bound > 0.",
        "scoring": "Rates count votes. Majority and unanimity count sources across 22 peers.",
        "control": "Exact within-speaker permutation expectation, paired speaker bootstrap.",
        "held": held,
        "late": score(study, study.late),
        "probe": probe(study),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--study", type=Path, required=True)
    parser.add_argument("--out", type=Path, required=True)
    args = parser.parse_args()
    if args.out.resolve().is_relative_to(args.study.resolve()):
        parser.error("select an output outside the source study")
    result = audit(load(args.study))
    args.out.write_text(json.dumps(result, indent=2, allow_nan=False) + "\n")
    print("Phase I", "PASS" if result["passed"] else "FAIL")


if __name__ == "__main__":
    main()
