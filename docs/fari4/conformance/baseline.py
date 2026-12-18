"""Capture legacy type-migration oracles with only Python 3.9+ and an existing faric.
Usage: python3 baseline.py FARI_ROOT NECTERE_ROOT [path/to/faric]
Output contains counts and digests. No program execution, network or model calls.
"""
from collections import Counter
from hashlib import sha256
import json
from pathlib import Path
import re
import subprocess
import sys
import tempfile
import wave


def git(repo, *args):
    return subprocess.check_output(["git", "-C", str(repo), *args], text=True).strip()


def digest(value):
    return sha256(value).hexdigest()


def inspect_sources(root, pattern, faric):
    files = git(root, "ls-files", "--", pattern).splitlines()
    if not files:
        raise ValueError("no sources found")
    editions, bad = Counter(), []
    for f in files:
        header = re.search(rb"(?m)^\s*fari\s+([123])\b", (root/f).read_bytes())
        editions[header[1].decode() if header else "other"] += 1
        result = subprocess.run([faric, "check", f], cwd=root, capture_output=True)
        if result.returncode:
            bad.append(f)
    return dict(revision=git(root, "rev-parse", "HEAD"), editions=editions,
                checked=len(files), rejected=bad)


def guide_oracle(root):
    base = root/"internal/modelguide"
    guides = json.loads((base/"bundle.json").read_bytes())["guides"]
    rows, counts = [], Counter()
    for ident, guide in sorted(guides.items()):
        src = (base/"guides"/(ident+".fari")).read_bytes()
        if src != guide["source"].encode() or digest(src) != guide["sha256"]:
            raise ValueError("inconsistent guide: " + ident)
        rules = guide["rules"]
        for role in ["implement", "design", "plan", "research", "review"]:
            for access in ["write", "read"]:
                for tier in ["", "trivial", "standard", "complex", "critical"]:
                    prefix = f"{role}/{access}/"
                    key = prefix + tier
                    r = rules[key] if key in rules else rules[prefix + "*"]
                    deny, brief, score = r.get("deny", ""), r.get("brief", ""), r["score"]
                    reason = deny or brief
                    if (bool(deny) == bool(brief) or type(score) is not int or
                            not 0 <= score <= 100 or (deny and score != 0) or
                            len(reason.encode()) > 1024 or any(c in reason for c in "\x00\r\n")):
                        raise ValueError("malformed guide result")
                    tag = "deny" if deny else "grant"
                    counts[tag] += 1
                    rows.append([ident, key, tag, score, reason])
    encoded = json.dumps(rows, separators=(",", ":"), ensure_ascii=True).encode("ascii")
    return dict(guides=len(guides), cases=len(rows), outcomes=counts, sha256=digest(encoded))


def source_oracle(fari, faric):
    path = fari/"examples/fari3/answer.fari"
    raw = path.read_bytes()
    matches = len(re.findall(rb"<(?:[0-5][0-9]|6[0-3])>", raw))
    with tempfile.TemporaryDirectory() as tmp:
        wav, out = Path(tmp)/"source.wav", Path(tmp)/"back.fari"
        subprocess.run([faric, "check", "-wav", wav, path], check=True, capture_output=True)
        with wave.open(str(wav)) as reader:
            info = reader.getnchannels(), reader.getsampwidth(), reader.getframerate()
            size = reader.getnframes() * info[0] * info[1]
        subprocess.run([faric, "check", "-o", out, wav], check=True, capture_output=True)
        if (info != (2, 2, 32000) or raw != out.read_bytes() or
                size != 512 * (42 + len(raw) - 3 * matches)):
            raise ValueError("source spelling mismatch")
    return dict(utf8_bytes=len(raw), glyph_matches=matches, pcm_bytes=size,
                source_sha256=digest(raw), exact_roundtrip=True)


if __name__ == "__main__":
    fari, nectere = [Path(x).resolve() for x in sys.argv[1:3]]
    faric = Path(sys.argv[3]).resolve() if len(sys.argv) > 3 else fari/"bin/faric"
    report = dict(faric_sha256=digest(faric.read_bytes()),
                  fari=inspect_sources(fari, "examples/*.fari", faric),
                  nectere=inspect_sources(nectere, "*.fari", faric),
                  model_guides=guide_oracle(nectere), source_audio=source_oracle(fari, faric))
    print(json.dumps(report, indent=2, sort_keys=True))
