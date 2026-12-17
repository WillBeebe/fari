"""Build and verify the dependency-free public Fari site (https://fari.fyi)."""

from __future__ import annotations

import argparse
import gzip
import html
import json
import os
import re
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

PLAYER = (
    "player/index.html",
    "player/player.css",
    "player/player.js",
    "player/sound.js",
    "player/examples.js",
    "player/execution.js",
    "player/worker.js",
    "player/syntax.js",
)

ASSETS = (
    *PLAYER,
    "player/wasm_exec.js",
    "player/LICENSE",
    "player/fari.wasm.gz",
    "index.html",
    "style.css",
    "site.js",
    "agents.md",
    "logo.svg",
    "favicon.svg",
    "favicon.png",
    "favicon.ico",
    "vercel.json",
    "robots.txt",
    "sitemap.xml",
)

TEXT_ASSETS = (
    *PLAYER,
    "index.html",
    "style.css",
    "site.js",
    "agents.md",
    "robots.txt",
    "sitemap.xml",
    "vercel.json",
)

# Guardrail against accidentally pulling private study lore into the public site.
DISALLOWED = (
    "mother",
    "hestia",
    "luna",
    "somerville",
    "elora",
    "savitribai",
    "nausicaa",
    "ripley",
    "staircase",
    "google3",
    "shadow identit",
    "github.com/WillBeebe/nectere/fari",
    "github.com/WillBeebe/comlink/internal/handset",
    "github.com/WillBeebe/comlink/experiments/fari",
)

BRIEF_RE = re.compile(
    r'(<textarea id="agent-instructions"[^>]*>)(.*?)(</textarea>)',
    re.DOTALL,
)


def build_player(root: Path) -> None:
    """Refresh the portable bundle. Hosting a site-only checkout needs no Go."""
    env = dict(os.environ, GOOS="js", GOARCH="wasm", GOPROXY="off", GOWORK="off")
    wire = root.parent / "wire"
    player = root / "player"
    goroot = Path(subprocess.check_output(["go", "env", "GOROOT"], cwd=wire, env=env, text=True).strip())
    with tempfile.TemporaryDirectory() as tmp:
        wasm = Path(tmp) / "fari.wasm"
        subprocess.run(
            ["go", "build", "-trimpath", "-buildvcs=false", "-ldflags=-s -w",
             "-o", str(wasm), "./cmd/fariplay"], check=True, cwd=wire, env=env,
        )
        (player / "fari.wasm.gz").write_bytes(gzip.compress(wasm.read_bytes(), compresslevel=9, mtime=0))
    shutil.copyfile(goroot / "lib/wasm/wasm_exec.js", player / "wasm_exec.js")
    license_path = goroot / "LICENSE"
    if not license_path.exists():  # Homebrew stores the license outside libexec.
        license_path = goroot.parent / "LICENSE"
    shutil.copyfile(license_path, player / "LICENSE")


def main() -> int:
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument(
        "--wasm", action="store_true",
        help="Rebuild the checked-in player and Go bridge from wire/ before building.",
    )
    parser.add_argument(
        "--sync",
        action="store_true",
        help="Rewrite the inline setup brief in index.html from agents.md.",
    )
    parser.add_argument(
        "--check",
        action="store_true",
        help="Verify assets, vercel.json, brief parity, and hygiene without writing dist/.",
    )
    args = parser.parse_args()

    root = Path(__file__).resolve().parent
    if args.wasm:
        build_player(root)
    missing = [name for name in ASSETS if not (root / name).is_file() or (root / name).stat().st_size == 0]
    if missing:
        print(f"error: missing or empty site assets: {', '.join(missing)}", file=sys.stderr)
        return 1

    # Validate vercel.json parses cleanly.
    json.loads((root / "vercel.json").read_text(encoding="utf-8"))

    brief = (root / "agents.md").read_text(encoding="utf-8")
    escaped_brief = html.escape(brief, quote=False)
    index_path = root / "index.html"
    index_src = index_path.read_text(encoding="utf-8")
    matches = list(BRIEF_RE.finditer(index_src))
    if len(matches) != 1:
        print("error: expected exactly one #agent-instructions textarea in index.html", file=sys.stderr)
        return 1

    embedded = matches[0].group(2)
    if embedded != escaped_brief:
        if args.sync:
            updated = index_src[: matches[0].start(2)] + escaped_brief + index_src[matches[0].end(2) :]
            index_path.write_text(updated, encoding="utf-8")
            index_src = updated
            print("Synced #agent-instructions in index.html from agents.md")
        else:
            print(
                "error: #agent-instructions in index.html differs from agents.md (run with --sync)",
                file=sys.stderr,
            )
            return 1

    for name in TEXT_ASSETS:
        text = (root / name).read_text(encoding="utf-8")
        for term in DISALLOWED:
            if re.search(rf"\b{re.escape(term)}", text, re.IGNORECASE):
                print(f"error: disallowed term {term!r} found in {name}", file=sys.stderr)
                return 1

    wasm = gzip.decompress((root / "player/fari.wasm.gz").read_bytes())
    if not wasm.startswith(b"\0asm"):
        raise ValueError("Invalid player module. Rebuild with --wasm.")

    if args.check:
        print(f"OK ({len(ASSETS)} assets verified)")
        return 0

    out = root / "dist"
    if out.exists():
        shutil.rmtree(out)
    out.mkdir()
    (out / "player").mkdir()
    for name in ASSETS:
        if name == "player/fari.wasm.gz":
            (out / "player/fari.wasm").write_bytes(wasm)
        else:
            shutil.copyfile(root / name, out / name)
    print(f"Built {out} ({len(ASSETS)} assets)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
