"""Build or verify Fari Notation entirely from synthetic local examples."""

import argparse
import hashlib
import itertools
import json
from pathlib import Path

import tokenizers
from tokenizers import AddedToken, Tokenizer, decoders, models, pre_tokenizers, trainers

if __package__:
    from .notation import ATOMS, KINDS, VERSION
else:
    from notation import ATOMS, KINDS, VERSION

RELEASE = "1.0.0-rc.1"
LIBRARY = "0.23.3"
SIZE = 512
ROOT = Path(__file__).resolve().parent


def examples():
    """Generate an invented relay log. No input files or external sources."""
    objects = (
        "amber",
        "bronze",
        "copper",
        "drift",
        "ember",
        "frost",
        "glass",
        "halo",
        "ice",
        "jade",
        "kite",
        "linen",
        "mist",
        "north",
        "opal",
        "pearl",
    )
    events = (
        ("say", "record a complete utterance"),
        ("part", "open a provisional stream"),
        ("part", "append the next segment"),
        ("end", "complete the current stream"),
        ("cancel", "cancel an unfinished turn"),
        ("which", "ask which example was intended"),
        ("clarify", "clarify the prior reading"),
        ("echo", "echo the proposed interpretation"),
        ("teach", "teach a new pair of symbols"),
        ("refer", "refer to an earlier message"),
        ("echo", "compare the predicted word"),
        ("refer", "mark a conflicting reading"),
        ("part", "wait for the remaining symbols"),
        ("which", "check the order of the turns"),
        ("clarify", "record the revised interpretation"),
        ("end", "complete the synthetic stream"),
    )
    for turn, (a, b, c) in enumerate(itertools.product(range(16), repeat=3)):
        kind, note = events[(a * 5 + b * 3 + c) % len(events)]
        symbols = "" if kind == "cancel" else f"{a:02},{b:02},{c:02}"
        yield (
            f"turn={turn:04} relay={objects[a]} target={objects[b]} "
            f"kind={kind} symbols=[{symbols}] note={note}"
        )


def _json(value):
    return (
        json.dumps(value, indent=2, ensure_ascii=False, sort_keys=True) + "\n"
    ).encode()


def _digest(data):
    return {"bytes": len(data), "sha256": hashlib.sha256(data).hexdigest()}


def build():
    if tokenizers.__version__ != LIBRARY:
        raise RuntimeError(f"the release build requires tokenizers=={LIBRARY}")
    corpus = list(examples())
    tok = Tokenizer(models.BPE())
    tok.pre_tokenizer = pre_tokenizers.ByteLevel(add_prefix_space=False)
    tok.decoder = decoders.ByteLevel()
    trainer = trainers.BpeTrainer(
        vocab_size=SIZE,
        min_frequency=3,
        special_tokens=list(ATOMS),
        initial_alphabet=pre_tokenizers.ByteLevel.alphabet(),
        show_progress=False,
    )
    tok.train_from_iterator(corpus, trainer=trainer, length=len(corpus))
    # Reserve IDs before BPE training, then keep them visible on default decode.
    tok.add_tokens([AddedToken(s, normalized=False, special=False) for s in ATOMS])
    tok = Tokenizer.from_str(tok.to_str())
    phrase = "".join(ATOMS)
    ids = tok.encode(phrase).ids
    if ids != list(range(len(ATOMS))) or tok.decode(ids) != phrase:
        raise ValueError("atomic notation changed")
    if tok.get_vocab_size() != SIZE:
        raise ValueError("unexpected vocabulary size")

    config = {
        "tokenizer_class": "PreTrainedTokenizerFast",
        "clean_up_tokenization_spaces": False,
        "add_prefix_space": False,
    }
    files = {
        "tokenizer.json": (tok.to_str(pretty=True) + "\n").encode(),
        "tokenizer_config.json": _json(config),
    }
    manifest = {
        "release": RELEASE,
        "contract": VERSION,
        "library": {"tokenizers": LIBRARY},
        "training": {
            "source": "synthetic only, build.py examples()",
            "rows": len(corpus),
            "unique_rows": len(set(corpus)),
            "utf8_lf": _digest(("\n".join(corpus) + "\n").encode()),
            "min_frequency": 3,
        },
        "vocab_size": SIZE,
        "bytes_alphabet": 256,
        "merges": len(json.loads(files["tokenizer.json"])["model"]["merges"]),
        "atomic_ids": {s: i for i, s in enumerate(ATOMS)},
        "wire": {
            "version": "fari/stream/v0",
            "payload_min": 0,
            "payload_max": 15,
            "kind_separate": True,
            "kinds": KINDS,
        },
        "private_checkpoint_compatible": False,
        "files": {k: _digest(data) for k, data in files.items()},
    }
    files["manifest.json"] = _json(manifest)
    return files


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    mode = parser.add_mutually_exclusive_group()
    mode.add_argument("--out", type=Path, help="write into a new directory")
    mode.add_argument(
        "--check", action="store_true", help="rebuild and compare in memory"
    )
    args = parser.parse_args()
    files = build()
    if args.out:
        args.out.mkdir(parents=True, exist_ok=False)
    for name, content in files.items():
        if args.out:
            (args.out / name).write_bytes(content)
        elif (ROOT / name).read_bytes() != content:
            raise SystemExit(f"release mismatch in {name}")
        print(f"{name}  {len(content)} bytes  {hashlib.sha256(content).hexdigest()}")


if __name__ == "__main__":
    main()
