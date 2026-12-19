"""Build or verify Fari Notation entirely from synthetic local examples."""

import argparse
import hashlib
import itertools
import json
from pathlib import Path

if __package__:
    from .notation import ATOMS, ATOMS_64, FRAME_V0, FRAME_V1, KINDS, STREAM_V0, STREAM_V1, VERSION
else:
    from notation import ATOMS, ATOMS_64, FRAME_V0, FRAME_V1, KINDS, STREAM_V0, STREAM_V1, VERSION

RELEASE = "1.0.0-rc.1"
LIBRARY = "0.23.3"
SIZE = 512
SIZE_64 = SIZE + (len(ATOMS_64) - len(ATOMS))
ROOT = Path(__file__).resolve().parent


def examples(alphabet=16):
    """Generate an invented relay log. No input files or external sources."""
    if alphabet not in (16, 64):
        raise ValueError(f"expected alphabet 16 or 64, got {alphabet!r}")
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
    if alphabet == 16:
        triples = itertools.product(range(16), repeat=3)
    else:
        triples = (
            (a, b, (a * 7 + b * 11) % 64)
            for a, b in itertools.product(range(64), repeat=2)
        )
    for turn, (a, b, c) in enumerate(triples):
        kind, note = events[(a * 5 + b * 3 + c) % len(events)]
        symbols = "" if kind == "cancel" else f"{a:02},{b:02},{c:02}"
        yield (
            f"turn={turn:04} relay={objects[a % 16]} target={objects[b % 16]} "
            f"kind={kind} symbols=[{symbols}] note={note}"
        )


def _json(value):
    return (
        json.dumps(value, indent=2, ensure_ascii=False, sort_keys=True) + "\n"
    ).encode()


def _digest(data):
    return {"bytes": len(data), "sha256": hashlib.sha256(data).hexdigest()}


def build(version="v0", alphabet=16):
    if version not in ("v0", "v1"):
        raise ValueError(f"expected version 'v0' or 'v1', got {version!r}")
    if alphabet not in (16, 64):
        raise ValueError(f"expected alphabet 16 or 64, got {alphabet!r}")
    try:
        import tokenizers
        from tokenizers import AddedToken, Tokenizer, decoders, models, pre_tokenizers, trainers
    except ModuleNotFoundError as exc:
        raise RuntimeError(f"the release build requires tokenizers=={LIBRARY}") from exc

    if tokenizers.__version__ != LIBRARY:
        raise RuntimeError(f"the release build requires tokenizers=={LIBRARY}")
    atoms = ATOMS if alphabet == 16 else ATOMS_64
    vocab_size = SIZE if alphabet == 16 else SIZE_64
    corpus = list(examples(alphabet=alphabet))
    tok = Tokenizer(models.BPE())
    tok.pre_tokenizer = pre_tokenizers.ByteLevel(add_prefix_space=False)
    tok.decoder = decoders.ByteLevel()
    trainer = trainers.BpeTrainer(
        vocab_size=vocab_size,
        min_frequency=3,
        special_tokens=list(atoms),
        initial_alphabet=pre_tokenizers.ByteLevel.alphabet(),
        show_progress=False,
    )
    tok.train_from_iterator(corpus, trainer=trainer, length=len(corpus))
    # Reserve IDs before BPE training, then keep them visible on default decode.
    tok.add_tokens([AddedToken(s, normalized=False, special=False) for s in atoms])
    tok = Tokenizer.from_str(tok.to_str())
    phrase = "".join(atoms)
    ids = tok.encode(phrase).ids
    if ids != list(range(len(atoms))) or tok.decode(ids) != phrase:
        raise ValueError("atomic notation changed")
    if tok.get_vocab_size() != vocab_size:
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
    wire = {
        "version": "fari/stream/v1" if version == "v1" else "fari/stream/v0",
        "payload_min": 0,
        "payload_max": alphabet - 1,
        "kind_separate": True,
        "kinds": KINDS,
    }
    if version == "v1":
        wire["frame_symbols"] = FRAME_V1
        wire["stream_symbols"] = STREAM_V1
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
        "vocab_size": vocab_size,
        "bytes_alphabet": 256,
        "merges": len(json.loads(files["tokenizer.json"])["model"]["merges"]),
        "atomic_ids": {s: i for i, s in enumerate(atoms)},
        "wire": wire,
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
    parser.add_argument("--version", choices=("v0", "v1"), default="v0")
    parser.add_argument("--alphabet", type=int, choices=(16, 64), default=16)
    args = parser.parse_args()
    files = build(version=args.version, alphabet=args.alphabet)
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
