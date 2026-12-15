"""One two-teacher Comlink lesson with invented sensor codes and no private data."""

from hashlib import sha256

import numpy as np

from .speech import require
from .teaching import NOTATION, frame, predict, prepare


def synthetic():
    # Use clean local sensors for this illustration, bypassing personal models.
    rng = np.random.default_rng(33123)
    anchors = np.stack([rng.choice(16, 2, replace=False) for _ in range(18)])
    anchors = anchors.reshape(2, 9, 2)
    return {"anchors": anchors, "emissions": np.repeat(anchors[..., None], 8, axis=3)}


def demonstrate():
    from tokenizers import Tokenizer

    from tokenizer.notation import spell

    from .lightbox_score import exact
    from .transport import circuit

    tok = Tokenizer.from_file(str(NOTATION))
    pin = sha256(b"fari/illustration/v1" + NOTATION.read_bytes()).hexdigest()
    blocks, _ = prepare(synthetic(), (0, 1, 2), 50223)
    views = []
    with circuit(pin, "A", "C") as left, circuit(pin, "B", "C") as right:
        for name, ch, (panel, lamps, query) in zip(
            "AB", (left, right), blocks, strict=True
        ):
            x, ref = frame(ch, tok, "a", "teach", panel)
            y, ref = frame(ch, tok, "a", "teach", lamps, ref)
            t, _ = frame(ch, tok, "a", "say", query, ref)
            views.append((x, y, t))
            print(
                name,
                "→ C   first lesson",
                spell("teach", x[0].tolist()),
                "then",
                spell("teach", y[0].tolist()),
            )
        answer = predict(np.eye(16), views)
        for name, ch, view in zip("AB", (left, right), views, strict=True):
            received, _ = frame(ch, tok, "b", "say", answer)
            require(np.array_equal(received, answer), "different return")
            print(name, "→ C   first query ", spell("say", view[2][0].tolist()))
        print("C → A,B first reply ", spell("say", answer[0].tolist()))
        require(left.count == right.count == 4, "incomplete lesson")
    _, (truth, *_) = prepare(synthetic(), (0, 1, 2), 50223)
    hits = int(exact(answer, truth).sum())
    print(
        f"{hits}/32 exact replies on one clean synthetic example. Eight verified frames."
    )
    return hits


if __name__ == "__main__":
    demonstrate()
