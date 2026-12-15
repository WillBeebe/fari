"""Build a deterministic offline Fari Notation research archive."""

import argparse
import hashlib
import io
import json
import zipfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[1]
FILES = (
    "tests/test_tokenizer_preview.py",
    "tokenizer/README.md",
    "tokenizer/__init__.py",
    "tokenizer/build.py",
    "tokenizer/manifest.json",
    "tokenizer/notation.py",
    "tokenizer/package.py",
    "tokenizer/tokenizer.json",
    "tokenizer/tokenizer_config.json",
)


def digest(data):
    return hashlib.sha256(data).hexdigest()


def archive():
    files = {}
    for name in FILES:
        path = ROOT / name
        if path.resolve() != path or not path.is_file():
            raise ValueError(f"expected regular package file {name}")
        files[name] = path.read_bytes()
    manifest = json.loads(files["tokenizer/manifest.json"])
    for key in ("tokenizer.json", "tokenizer_config.json"):
        data = files["tokenizer/" + key]
        if manifest["files"][key] != {"bytes": len(data), "sha256": digest(data)}:
            raise ValueError(f"release mismatch in {key}")
    files["SHA256SUMS"] = "".join(
        f"{digest(data)}  {name}\n" for name, data in sorted(files.items())
    ).encode()
    buffer = io.BytesIO()
    with zipfile.ZipFile(buffer, "w") as output:
        for name, data in sorted(files.items()):
            info = zipfile.ZipInfo(name, date_time=(1980, 1, 1, 0, 0, 0))
            info.create_system = 3
            info.external_attr = 0o100644 << 16
            output.writestr(info, data, compress_type=zipfile.ZIP_STORED)
    return buffer.getvalue()


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--out", required=True, type=Path)
    target = parser.parse_args().out.resolve()
    if target.is_relative_to(ROOT) or target.suffix != ".zip":
        parser.error("choose a new .zip file outside the source directory")
    data = archive()
    with target.open("xb") as output:
        output.write(data)
    print(f"{target.name}  {len(data)} bytes  {digest(data)}")


if __name__ == "__main__":
    main()
