"""Supply a short file to read_text.fari using two Fari symbols per byte."""

import argparse
from pathlib import Path
import subprocess


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("file", type=Path, help="1 to 128 bytes, including any newlines")
    parser.add_argument("wav", type=Path, help="new stereo WAV path")
    args = parser.parse_args()
    with args.file.open("rb") as source:
        data = source.read(129)
    if not 1 <= len(data) <= 128:
        parser.error("expected 1 to 128 bytes for one Fari frame")

    symbols = "".join(f"<{b >> 4:02d}><{b & 15:02d}>" for b in data)
    here = Path(__file__).resolve().parent
    compiler = here.parents[1] / "bin" / "faric"
    subprocess.run(
        [compiler, "run", here / "read_text.fari", "-input", symbols, "-wav", args.wav],
        check=True,
    )


if __name__ == "__main__":
    main()
