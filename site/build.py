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

LISTEN = (
    "listen/index.html",
    "listen/listen.css",
    "listen/listen.js",
    "listen/graph.js",
    "listen/timeline.js",
)

MEMORIA = (
    "memoria/index.html",
    "memoria/engineering.html",
    "memoria/fonts.css",
    "memoria/tokens.css",
    "memoria/shell.css",
    "memoria/blueprint.css",
    "memoria/style.css",
    "memoria/ecosystem.js",
    "memoria/site.js",
    "memoria/memoria.svg",
    "memoria/identity.css",
    "memoria/identity.js",
    "memoria/device-dark.svg",
    "memoria/device-light.svg",
    "memoria/favicon.svg",
    "memoria/favicon.png",
    "memoria/favicon.ico",
    "memoria/fonts/newsreader-italic.woff2",
    "memoria/fonts/instrument-sans.woff2",
    "memoria/fonts/ibm-plex-mono-400.woff2",
    "memoria/fonts/ibm-plex-mono-500.woff2",
    "memoria/fonts/ibm-plex-mono-600.woff2",
    "memoria/fonts/newsreader-OFL.txt",
    "memoria/fonts/instrument-sans-OFL.txt",
    "memoria/fonts/ibm-plex-mono-OFL.txt",
    "memoria/replay.html",
    "memoria/pulse.html",
    "memoria/speculate.html",
    "memoria/neighborhood.html",
    "memoria/partners.html",
    "memoria/balance.html",
    "memoria/invite.html",
)

FONTS = (
    "fonts/instrument-serif.woff2",
    "fonts/instrument-serif-italic.woff2",
    "fonts/instrument-sans.woff2",
    "fonts/ibm-plex-mono-400.woff2",
    "fonts/ibm-plex-mono-500.woff2",
    "fonts/ibm-plex-mono-600.woff2",
    "fonts/instrument-serif-OFL.txt",
    "fonts/instrument-sans-OFL.txt",
    "fonts/ibm-plex-mono-OFL.txt",
)

ASSETS = (
    *PLAYER,
    *LISTEN,
    *MEMORIA,
    *FONTS,
    "listen/classic.m4a",
    "listen/symphony.m4a",
    "listen/voices.m4a",
    "listen/cathedral.mp4",
    "listen/one-throat.mp4",
    "listen/cathedral.jpg",
    "listen/one-throat.jpg",
    "player/wasm_exec.js",
    "player/LICENSE",
    "player/fari.wasm.gz",
    "index.html",
    "engineering.html",
    "fonts.css",
    "style.css",
    "identity.css",
    "verify.js",
    "site.js",
    "identity.js",
    "tokens.css",
    "shell.css",
    "blueprint.css",
    "ecosystem.js",
    "agents.md",
    "logo.svg",
    "device-dark.svg",
    "device-light.svg",
    "favicon.svg",
    "favicon.png",
    "favicon.ico",
    "vercel.json",
    "robots.txt",
    "sitemap.xml",
)

TEXT_ASSETS = (
    *PLAYER,
    *LISTEN,
    *(name for name in MEMORIA if not name.endswith((".png", ".ico", ".woff2"))),
    "index.html",
    "engineering.html",
    "fonts.css",
    "style.css",
    "identity.css",
    "verify.js",
    "site.js",
    "identity.js",
    "device-dark.svg",
    "device-light.svg",
    "tokens.css",
    "shell.css",
    "blueprint.css",
    "ecosystem.js",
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

PROTOTYPE_RE = re.compile(
    r"~/repos/|/tmp/|ecosystem-mocks|DESIGN_SYSTEM\.md|fairi\.fyi|fari-perf|\.\./shared/|\.\./catena/",
    re.IGNORECASE,
)

ECO_RAIL_RE = re.compile(
    r'Fari.*?Catena.*?Nectere.*?Cogitamus.*?Comlink.*?Nexum.*?Memoria.*?Eventum',
    re.DOTALL,
)


def check_surfaces(root: Path) -> None:
    """Verify Catena production contracts on index.html and engineering.html."""
    eng = (root / "engineering.html").read_text(encoding="utf-8")
    for required in (
        'data-root="." data-project="fari" data-page="engineering"',
        'href="./tokens.css"',
        'href="./shell.css"',
        'href="./blueprint.css"',
        'src="./ecosystem.js"',
        'data-bp-id="cat-far-001"',
        'data-bp-id="cat-far-002"',
        'data-bp-id="cat-far-003"',
        'data-bp-id="cat-far-004"',
        'MILLI_HZ',
    ):
        if required not in eng:
            raise ValueError(f"engineering.html missing required contract: {required}")
    if 'id="agent-brief"' in eng:
        raise ValueError("engineering.html must not contain mock #agent-brief")

    index = (root / "index.html").read_text(encoding="utf-8")
    for required in (
        'href="#dialogue"',
        'href="#inspector"',
        'href="#faric"',
        'href="#guide"',
        'href="./engineering.html"',
        'href="/player/"',
        'href="/listen/"',
        'href="/memoria/"',
        'href="/agents.md"',
    ):
        if required not in index:
            raise ValueError(f"index.html missing required navigation target: {required}")
    rail_match = re.search(r'<nav[^>]*aria-label="Catena ecosystem"[^>]*>(.*?)</nav>', index, re.DOTALL)
    if not rail_match or not ECO_RAIL_RE.search(rail_match.group(1)):
        raise ValueError("index.html ecosystem rail must list Fari, then Catena, Nectere, Cogitamus, Comlink, Nexum, Memoria, Eventum in order")

    for name in TEXT_ASSETS:
        text = (root / name).read_text(encoding="utf-8")
        if PROTOTYPE_RE.search(text):
            raise ValueError(f"prototype or WIP reference found in {name}")
        if name.endswith(".html"):
            ids = re.findall(r'\bid="([^"]+)"', text)
            if len(ids) != len(set(ids)):
                seen = set()
                dups = sorted({x for x in ids if x in seen or seen.add(x)})
                raise ValueError(f"duplicate id(s) in {name}: {', '.join(dups)}")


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
    if license_path.exists():
        shutil.copyfile(license_path, player / "LICENSE")
    elif not (player / "LICENSE").is_file() or (player / "LICENSE").stat().st_size == 0:
        raise FileNotFoundError(f"Could not find Go LICENSE under {goroot} and {player / 'LICENSE'} is missing")


def check_listen(root: Path) -> None:
    # Only these projections belong in the public replay. Reject accidental
    # exports of original receipts, request objects, transcripts or wire data.
    src = (root / "listen/timeline.js").read_text(encoding="utf-8")
    match = re.fullmatch(r"\s*window\.FARI_WORKLOAD\s*=\s*(.+?)\s*;?\s*", src, re.DOTALL)
    if not match:
        raise ValueError("Missing listen timeline")
    data = json.loads(match.group(1))
    if set(data) != {"topics", "events", "captions"} or len(data["topics"]) != 15:
        raise ValueError("Expected 15 research branches")
    if len(data["events"]) != 169 or not data["captions"]:
        raise ValueError("Incomplete listen timeline")
    for name, keys in (
        ("events", {"at", "end", "lane", "op", "outcome", "dissent", "run"}),
        ("captions", {"at", "lane", "text"}),
    ):
        previous = 0
        for row in data[name]:
            if set(row) != keys or row["lane"] not in range(-1, 16):
                raise ValueError(f"Unexpected fields or lane in listen {name}")
            if not previous <= row["at"] <= row.get("end", 180) <= 180:
                raise ValueError(f"Invalid timing in listen {name}")
            previous = row["at"]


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

    check_listen(root)
    check_surfaces(root)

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
    for folder in ("fonts", "player", "listen", "memoria", "memoria/fonts"):
        (out / folder).mkdir()
    for name in ASSETS:
        if name == "player/fari.wasm.gz":
            (out / "player/fari.wasm").write_bytes(wasm)
        else:
            shutil.copyfile(root / name, out / name)
    print(f"Built {out} ({len(ASSETS)} assets)")
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
