"""Regression tests for Fari's static site build and production HTML contracts."""

from __future__ import annotations

import os
from pathlib import Path
import re
import shutil
import subprocess
import sys
import tempfile
import unittest

SITE_DIR = Path(__file__).resolve().parent
REPO_DIR = SITE_DIR.parent
SOUND_GO = REPO_DIR / "wire" / "notation" / "sound.go"
CHECK_PUBLIC_SCRIPT = REPO_DIR / "scripts" / "check_public_site.py"

sys.path.insert(0, str(SITE_DIR))
import build  # noqa: E402


class FariSiteTest(unittest.TestCase):
    def test_asset_inventory_includes_engineering_and_shared_assets(self) -> None:
        self.assertEqual(len(build.ASSETS), 86)
        for name in (
            "engineering.html",
            "fonts.css",
            "verify.js",
            "tokens.css",
            "shell.css",
            "blueprint.css",
            "ecosystem.js",
            "identity.css",
            "identity.js",
            "device-dark.svg",
            "device-light.svg",
            "memoria/engineering.html",
            "memoria/fonts.css",
            "memoria/tokens.css",
            "memoria/shell.css",
            "memoria/blueprint.css",
            "memoria/style.css",
            "memoria/ecosystem.js",
            "memoria/site.js",
            "memoria/identity.css",
            "memoria/identity.js",
            "memoria/device-dark.svg",
            "memoria/device-light.svg",
            "memoria/favicon.svg",
            "memoria/fonts/newsreader-OFL.txt",
            "memoria/fonts/instrument-sans-OFL.txt",
            "memoria/fonts/ibm-plex-mono-OFL.txt",
        ):
            self.assertIn(name, build.ASSETS)
            self.assertIn(name, build.TEXT_ASSETS)
            self.assertTrue((SITE_DIR / name).is_file(), f"missing {name}")
        for binary in (
            "memoria/favicon.png",
            "memoria/favicon.ico",
            "memoria/fonts/newsreader-italic.woff2",
            "memoria/fonts/instrument-sans.woff2",
            "memoria/fonts/ibm-plex-mono-400.woff2",
            "memoria/fonts/ibm-plex-mono-500.woff2",
            "memoria/fonts/ibm-plex-mono-600.woff2",
            *build.FONTS,
        ):
            self.assertIn(binary, build.ASSETS)
            self.assertNotIn(binary, build.TEXT_ASSETS)
            self.assertTrue((SITE_DIR / binary).is_file(), f"missing {binary}")

    def rail(self, src: str) -> list[tuple[str, str]]:
        nav = re.search(r'<nav[^>]*aria-label="Catena ecosystem"[^>]*>(.*?)</nav>', src, re.DOTALL)
        self.assertIsNotNone(nav, "missing Catena ecosystem rail")
        return [(label, href) for href, label in re.findall(r'<a\b[^>]*\bhref="([^"]+)"[^>]*>([^<]+)</a>', nav.group(1))]

    def test_homepage_preserves_views_and_catena_rail(self) -> None:
        src = (SITE_DIR / "index.html").read_text(encoding="utf-8")
        for token in (
            'id="dialogue"',
            'id="inspector"',
            'id="faric"',
            'id="guide"',
            'id="agent-instructions"',
            'id="fari-5"',
            'id="loop"',
            'href="/player/"',
            'href="/listen/"',
            'href="/memoria/"',
            'href="./engineering.html"',
            'href="/agents.md"',
        ):
            self.assertIn(token, src)

        self.assertEqual(self.rail(src), [
            ("Fari", "./index.html"),
            ("Catena", "https://catena.fyi/"),
            ("Nectere", "https://nectere.fyi/"),
            ("Cogitamus", "https://cogitamus.fyi/"),
            ("Comlink", "https://comlink.fyi/"),
            ("Nexum", "https://nexum.fyi/"),
            ("Memoria", "https://fari.fyi/memoria/"),
            ("Eventum", "https://eventum.fyi/"),
            ("Overview", "./index.html"),
            ("Engineering", "./engineering.html"),
            ("README", "https://github.com/WillBeebe/fari#readme"),
        ])

    def test_engineering_page_contracts_and_sound_frequencies(self) -> None:
        eng = (SITE_DIR / "engineering.html").read_text(encoding="utf-8")
        self.assertIn('<body data-root="." data-project="fari" data-page="engineering">', eng)
        for asset in ('href="./tokens.css"', 'href="./shell.css"', 'href="./blueprint.css"', 'src="./ecosystem.js"'):
            self.assertIn(asset, eng)
        self.assertEqual(self.rail(eng)[1:8], [
            ("Catena", "https://catena.fyi/engineering.html"),
            ("Nectere", "https://nectere.fyi/engineering.html"),
            ("Cogitamus", "https://cogitamus.fyi/engineering.html"),
            ("Comlink", "https://comlink.fyi/engineering.html"),
            ("Nexum", "https://nexum.fyi/engineering.html"),
            ("Memoria", "https://fari.fyi/memoria/engineering.html"),
            ("Eventum", "https://eventum.fyi/engineering.html"),
        ])
        for section in ('id="loop"', 'id="fari-5"', 'id="notes"'):
            self.assertIn(section, eng)
        for plate in ("cat-far-001", "cat-far-002", "cat-far-003", "cat-far-004"):
            self.assertIn(f'data-bp-id="{plate}"', eng)
        for forbidden in ("../shared/", "../catena/", "fari-perf", "~/repos/", "fairi.fyi", 'id="agent-brief"'):
            self.assertNotIn(forbidden, eng)

        # Verify embedded 64-note table matches wire/notation/sound.go exactly.
        sound_src = SOUND_GO.read_text(encoding="utf-8")
        go_block = re.search(r"var milliHz = \[\.\.\.\]uint32\{(.*?)\}", sound_src, re.DOTALL)
        self.assertIsNotNone(go_block)
        go_freqs = [int(n) for n in re.findall(r"\b\d+\b", go_block.group(1))]
        self.assertEqual(len(go_freqs), 64)

        js_block = re.search(r"const MILLI_HZ = \[(.*?)\];", eng, re.DOTALL)
        self.assertIsNotNone(js_block)
        js_freqs = [int(n) for n in re.findall(r"\b\d+\b", js_block.group(1))]
        self.assertEqual(js_freqs, go_freqs)

    def test_memoria_preserves_replay_and_adds_catena_rail(self) -> None:
        mem = (SITE_DIR / "memoria" / "index.html").read_text(encoding="utf-8")
        self.assertIn('<base href="/memoria/">', mem)
        self.assertEqual(self.rail(mem), [
            ("Memoria", "/memoria/"),
            ("Catena", "https://catena.fyi/"),
            ("Nectere", "https://nectere.fyi/"),
            ("Cogitamus", "https://cogitamus.fyi/"),
            ("Fari", "https://fari.fyi/"),
            ("Comlink", "https://comlink.fyi/"),
            ("Nexum", "https://nexum.fyi/"),
            ("Eventum", "https://eventum.fyi/"),
            ("Overview", "/memoria/"),
            ("Engineering", "/memoria/engineering.html"),
            ("README", "https://github.com/WillBeebe/memoria#readme"),
        ])
        self.assertIn('data-project="memoria" data-page="index"', mem)
        self.assertIn('data-cid-mount="memoria"', mem)
        self.assertIn('id="loop"', mem)
        self.assertNotRegex(mem, r'@[a-z]+@')
        self.assertNotIn("memoria.fyi", mem)
        for token in ("https://eventum.fyi/", "./engineering.html", "./fonts.css", "./style.css", "./site.js", "./ecosystem.js"):
            self.assertIn(token, mem)
        for target in ("./replay.html", "./pulse.html", "./speculate.html", "./neighborhood.html", "./partners.html", "./balance.html", "./invite.html"):
            self.assertIn(target, mem)
        for radio in ("p0", "p1", "p2", "p3", "p4", "p5"):
            self.assertIn(f'id="{radio}"', mem)
        mem_eng = (SITE_DIR / "memoria" / "engineering.html").read_text(encoding="utf-8")
        # A <base> here would send every in-page #link to Memoria's homepage.
        self.assertNotIn("<base", mem_eng)
        self.assertIn('data-project="memoria" data-page="engineering"', mem_eng)
        self.assertIn('id="loop"', mem_eng)
        for plate in ("CAT-MEM-001", "CAT-MEM-002", "CAT-MEM-003", "CAT-MEM-004"):
            self.assertIn(plate, mem_eng)
        for bpid in ("cat-mem-001", "cat-mem-002", "cat-mem-003", "cat-mem-004"):
            self.assertIn(f'data-bp-id="{bpid}"', mem_eng)
        self.assertNotIn("memoria.fyi", mem_eng)

    def test_build_sync_check_and_public_page_audit(self) -> None:
        # Run --check and build into an isolated copy or temp check via check_public_site.check_page.
        env = dict(os.environ, PYTHONDONTWRITEBYTECODE="1")
        res = subprocess.run(
            [sys.executable, "-B", str(SITE_DIR / "build.py"), "--check"],
            cwd=SITE_DIR,
            env=env,
            capture_output=True,
            text=True,
        )
        self.assertEqual(res.returncode, 0, res.stderr)
        self.assertIn("OK (86 assets verified)", res.stdout)

        # Build once in-repo cleanly? No, run build in a temporary clone so repo workspace stays clean.
        with tempfile.TemporaryDirectory() as tmp:
            # The audit compares resolved paths, and macOS temporary folders are links.
            clone = Path(tmp).resolve() / "site"
            shutil.copytree(SITE_DIR, clone, ignore=shutil.ignore_patterns("dist", "__pycache__"))
            out = subprocess.run(
                [sys.executable, "-B", str(clone / "build.py")],
                cwd=clone,
                env=env,
                capture_output=True,
                text=True,
            )
            self.assertEqual(out.returncode, 0, out.stderr)
            dist = clone / "dist"
            self.assertTrue((dist / "engineering.html").is_file())
            self.assertTrue((dist / "memoria" / "engineering.html").is_file())
            self.assertTrue((dist / "player" / "fari.wasm").is_file())

            built_home = (dist / "index.html").read_text(encoding="utf-8")
            built_hrefs = set(re.findall(r'<a\b[^>]*\bhref="([^"]+)"', built_home))
            for href in ("./engineering.html", "https://nectere.fyi/#loop", "https://eventum.fyi/"):
                self.assertIn(href, built_hrefs)

            sys.path.insert(0, str(CHECK_PUBLIC_SCRIPT.parent))
            import check_public_site  # noqa: E402

            for html_file in sorted(dist.rglob("*.html")):
                issues = list(check_public_site.check_page(dist, html_file))
                self.assertEqual(issues, [], f"{html_file.relative_to(dist)}: {issues}")

            # Verify check_surfaces rejects broken contract in clone.
            eng = clone / "engineering.html"
            eng.write_text(eng.read_text(encoding="utf-8") + '<div id="dwg-01"></div>', encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "duplicate id"):
                build.check_surfaces(clone)


if __name__ == "__main__":
    unittest.main()
