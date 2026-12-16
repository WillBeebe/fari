"""Compile and render the first Fari collection into an offline directory."""

import argparse
import csv
from hashlib import sha256
import json
from pathlib import Path
import shutil
import subprocess

HERE = Path(__file__).resolve().parent


def normalized(trace):
    ids = {"": 0}
    for line in trace.splitlines():
        row = json.loads(line)
        row["ReplyTo"] = ids[row["ReplyTo"]]
        ids[row.pop("ID")] = row["Seq"]
        del row["Root"]
        yield row


def compare(binary, wav, *args):
    alternate = wav.with_suffix(".rust.wav")
    a = subprocess.check_output([binary, "-json", *args, "-wav", wav])
    b = subprocess.check_output([str(binary) + "-rust", "-json", *args, "-wav", alternate])
    if list(normalized(a)) != list(normalized(b)) or wav.read_bytes() != alternate.read_bytes():
        raise ValueError(f"Go and Rust differ for {binary.name}")
    alternate.unlink()
    return a


def perform(row, compiler, out):
    src = (HERE / row["source"]).resolve()
    src.relative_to(HERE)
    data = src.read_bytes()
    if sha256(data).hexdigest() != row["sha256"]:
        raise ValueError(f"Source changed since the session: {src.name}")
    copy = out / src.relative_to(HERE)
    copy.parent.mkdir(exist_ok=True, parents=True)
    shutil.copyfile(src, copy)
    binary = out / "bin" / src.stem
    go = copy.with_suffix(".go")
    rust = copy.with_suffix(".rs")
    wav = out / "twist.wav" if src.name == "encore.fari" else copy.with_suffix(".wav")
    subprocess.run([compiler, "go", "-o", go, copy], check=True)
    subprocess.run([compiler, "rust", "-o", rust, copy], check=True)
    subprocess.run([compiler, "build", "-o", binary, copy], check=True)
    trace = compare(binary, wav)
    rows = [json.loads(line) for line in trace.splitlines()]
    if len(rows) != int(row["frames"]):
        raise ValueError(f"Unexpected frame count for {src.name}")
    if src.name == "encore.fari":
        alt = compare(binary, out / "echo.wav", "-input", "<07><11>")
        if rows[-1]["Name"] != "twist" or json.loads(alt.splitlines()[-1])["Name"] != "echo":
            raise ValueError("Expected both encore endings")
    return {
        **row,
        "text": data.decode(),
        "source": "./" + str(copy.relative_to(out)),
        "go": "./" + str(go.relative_to(out)),
        "rust": "./" + str(rust.relative_to(out)),
        "audio": "./" + str(wav.relative_to(out)),
    }


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("directory", type=Path, help="a new directory")
    parser.add_argument("--compiler", type=Path, default=HERE.parent / "bin/faric")
    args = parser.parse_args()
    out = args.directory.resolve()
    out.mkdir(mode=0o700)
    (out / "bin").mkdir()
    with (HERE / "programs.csv").open(encoding="utf-8", newline="") as f:
        programs = [perform(row, args.compiler.resolve(), out) for row in csv.DictReader(f)]
    html = (HERE / "listen.html").read_text(encoding="utf-8")
    payload = json.dumps(programs).replace("<", r"\u003c")
    (out / "index.html").write_text(html.replace("__DATA__", payload), encoding="utf-8")
    print((out / "index.html").as_uri())


if __name__ == "__main__":
    main()
