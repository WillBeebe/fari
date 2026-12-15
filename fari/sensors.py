"""Project synthetic observations through one frozen personal transformer at a time."""

from functools import lru_cache
from itertools import islice
from pathlib import Path

import numpy as np

from .speech import N, require, verify_bundle

DIM = 192
LENGTH = 112
BATCH = 64
# Fixed structural tokens from training/models.py. No choice, action or topic.
PREFIX = (1, 3)  # <begin> <work>
END = 5
WINDOW = LENGTH - len(PREFIX) - 1


@lru_cache(maxsize=1)
def _tokenizer(study):
    from tokenizers import Tokenizer

    verify_bundle(study)
    tokenizer = Tokenizer.from_file(str(study / "tokenizer.json"))
    markers = ("<pad>", "<begin>", "<work>", "<end>")
    require(
        tuple(map(tokenizer.token_to_id, markers)) == (0, *PREFIX, END)
        and tokenizer.get_vocab_size() == 2048,
        "incompatible observation vocabulary",
    )
    # Render literal strings like "<work>" in the input as ordinary text,
    # so only this module can insert structural IDs.
    tokenizer.encode_special_tokens = True
    tokenizer.no_truncation()
    tokenizer.no_padding()
    return tokenizer


@lru_cache(maxsize=1)
def _sensor(study, seat):
    """Retain just the embeddings and first causal block of the last seat."""
    import mlx.core as mx
    from mlx import nn

    tok = _tokenizer(study)
    weights = mx.load(str(study / f"home-{seat:02}.safetensors"))
    word, pos = weights["word.weight"], weights["pos.weight"]
    require(
        word.shape == (tok.get_vocab_size(), DIM) and pos.shape == (LENGTH, DIM),
        "incompatible embedding dimensions",
    )
    block = nn.TransformerEncoderLayer(DIM, 4, 4 * DIM, dropout=0.05, activation=nn.gelu)
    prefix = "blocks.0."
    block.load_weights(
        [(k[len(prefix) :], v) for k, v in weights.items() if k.startswith(prefix)], strict=True
    )
    block.eval()

    def sums(ids, mask):
        x = word[mx.array(ids)] + pos[: ids.shape[1]]
        causal = nn.MultiHeadAttention.create_additive_causal_mask(ids.shape[1], dtype=x.dtype)
        states = block(x, causal)
        return np.array((states * mx.array(mask)[:, :, None]).sum(axis=1))

    return tok, sums


def _windows(tok, texts):
    for i, text in enumerate(texts):
        ids = tok.encode(text, add_special_tokens=False).ids
        require(ids, "observation has no content tokens")
        for start in range(0, len(ids), WINDOW):
            yield i, ids[start : start + WINDOW]


def project(study: Path, seat: int, texts: list[str]) -> np.ndarray:
    """Return one float32[192] first-layer content mean per observation.

    Seat indices are zero-based. Each observation starts with the same prompt.
    Overlong inputs restart that prompt every 109 tokens. Only content states
    contribute to the mean, including all windows in proportion to length.
    Use an immutable, verified study directory and group calls by seat.
    """
    require(
        isinstance(seat, (int, np.integer)) and not isinstance(seat, bool) and 0 <= seat < N,
        "invalid seat",
    )
    require(
        isinstance(texts, (list, tuple)) and all(isinstance(t, str) and t.strip() for t in texts),
        "expected nonempty observations",
    )
    total = np.zeros((len(texts), DIM), dtype=np.float32)
    if not texts:
        return total
    tok, sums = _sensor(Path(study).resolve(strict=True), int(seat))
    counts = np.zeros(len(texts), dtype=np.int64)
    windows = _windows(tok, texts)
    while batch := list(islice(windows, BATCH)):
        lengths = np.array([len(tokens) for _, tokens in batch])
        ids = np.zeros((len(batch), len(PREFIX) + lengths.max() + 1), dtype=np.int32)
        mask = np.zeros_like(ids, dtype=bool)
        for row, (_, tokens) in enumerate(batch):
            ids[row, : len(PREFIX) + len(tokens) + 1] = [*PREFIX, *tokens, END]
            mask[row, len(PREFIX) : len(PREFIX) + len(tokens)] = True
        indices = [i for i, _ in batch]
        np.add.at(total, indices, sums(ids, mask))
        np.add.at(counts, indices, lengths)
    total /= counts[:, None]
    require(np.isfinite(total).all(), "nonfinite observation states")
    return total
