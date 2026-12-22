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
        self.assertEqual(len(build.ASSETS), 66)
        for name in (
            "engineering.html",
            "tokens.css",
            "shell.css",
            "blueprint.css",
            "ecosystem.js",
            "identity.css",
            "identity.js",
            "device-dark.svg",
            "device-light.svg",
            "memoria/engineering.html",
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
        ):
            self.assertIn(name, build.ASSETS)
            self.assertIn(name, build.TEXT_ASSETS)
            self.assertTrue((SITE_DIR / name).is_file(), f"missing {name}")
        for binary in ("memoria/favicon.png", "memoria/favicon.ico"):
            self.assertIn(binary, build.ASSETS)
            self.assertNotIn(binary, build.TEXT_ASSETS)
            self.assertTrue((SITE_DIR / binary).is_file(), f"missing {binary}")

    def test_homepage_preserves_views_and_catena_rail(self) -> None:
        src = (SITE_DIR / "index.html").read_text(encoding="utf-8")
        for token in (
            'id="dialogue"',
            'id="inspector"',
            'id="faric"',
            'id="guide"',
            'id="agent-instructions"',
            'id="theme-toggle"',
            'href="/player/"',
            'href="/listen/"',
            'href="/memoria/"',
            'href="/engineering.html"',
            'href="https://cogitamus.fyi/engineering.html"',
            'href="https://fari.fyi/memoria/engineering.html"',
            'href="https://eventum.fyi/engineering.html"',
            'href="/agents.md"',
        ):
            self.assertIn(token, src)

        rail = re.search(r'<nav[^>]*aria-label="Catena ecosystem"[^>]*>(.*?)</nav>', src, re.DOTALL)
        self.assertIsNotNone(rail, "missing Catena ecosystem rail")
        labels = re.findall(r'<a\b[^>]*>(?:<span[^>]*></span>)?([^<]+)</a>', rail.group(1))
        self.assertEqual(labels, ["Catena", "Nectere", "Cogitamus", "Fari", "Comlink", "Nexum", "Memoria", "Eventum"])

    def test_engineering_page_contracts_and_sound_frequencies(self) -> None:
        eng = (SITE_DIR / "engineering.html").read_text(encoding="utf-8")
        self.assertIn('<body data-root="." data-project="fari" data-page="engineering">', eng)
        for asset in ('href="./tokens.css"', 'href="./shell.css"', 'href="./blueprint.css"', 'src="./ecosystem.js"'):
            self.assertIn(asset, eng)
        eng_rail = re.search(r'<nav class="eco-rail"[^>]*>(.*?)</nav>', eng, re.DOTALL)
        self.assertIsNotNone(eng_rail, "missing engineering static rail")
        eng_labels = re.findall(r'<span>([^<]+)</span></a>', eng_rail.group(1))
        self.assertEqual(eng_labels, ["Catena", "Nectere", "Cogitamus", "Fari", "Comlink", "Nexum", "Memoria", "Eventum"])
        eco_js = (SITE_DIR / "ecosystem.js").read_text(encoding="utf-8")
        for url in (
            "https://cogitamus.fyi/engineering.html",
            "https://fari.fyi/memoria/engineering.html",
            "https://eventum.fyi/engineering.html",
        ):
            self.assertIn(url, eco_js)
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

        js_block = re.search(r"var MILLI_HZ = \[(.*?)\];", eng, re.DOTALL)
        self.assertIsNotNone(js_block)
        js_freqs = [int(n) for n in re.findall(r"\b\d+\b", js_block.group(1))]
        self.assertEqual(js_freqs, go_freqs)

    def test_memoria_preserves_replay_and_adds_catena_rail(self) -> None:
        mem = (SITE_DIR / "memoria" / "index.html").read_text(encoding="utf-8")
        self.assertIn('<base href="/memoria/">', mem)
        rail = re.search(r'<nav class="eco-rail"[^>]*>(.*?)</nav>', mem, re.DOTALL)
        self.assertIsNotNone(rail, "missing Memoria Catena ecosystem rail")
        mem_labels = re.findall(r'<span>([^<]+)</span></a>', rail.group(1))
        self.assertEqual(mem_labels, ["Catena", "Nectere", "Cogitamus", "Fari", "Comlink", "Nexum", "Memoria", "Eventum"])
        self.assertIn('data-world="memoria"', mem)
        self.assertIn('data-cid-mount="memoria"', mem)
        self.assertNotRegex(mem, r'@[a-z]+@')
        self.assertNotIn("memoria.fyi", mem)
        for token in ("Lineup (19)", "https://conspectus.fyi/", "https://eventum.fyi/", "./engineering.html", "./style.css", "./site.js", "./ecosystem.js", "./memoria.svg"):
            self.assertIn(token, mem)
        for target in ("./replay.html", "./pulse.html", "./speculate.html", "./neighborhood.html", "./partners.html", "./balance.html", "./invite.html"):
            self.assertIn(target, mem)
        for radio in ("p0", "p1", "p2", "p3", "p4", "p5"):
            self.assertIn(f'id="{radio}"', mem)
        mem_eng = (SITE_DIR / "memoria" / "engineering.html").read_text(encoding="utf-8")
        for plate in ("CAT-MEM-001", "CAT-MEM-002", "CAT-MEM-003", "CAT-MEM-004"):
            self.assertIn(plate, mem_eng)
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
        self.assertIn("OK (66 assets verified)", res.stdout)

        # Build once in-repo cleanly? No, run build in a temporary clone so repo workspace stays clean.
        with tempfile.TemporaryDirectory() as tmp:
            clone = Path(tmp) / "site"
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
            for blueprint_href in (
                "/engineering.html",
                "https://cogitamus.fyi/engineering.html",
                "https://fari.fyi/memoria/engineering.html",
                "https://eventum.fyi/engineering.html",
            ):
                self.assertIn(blueprint_href, built_hrefs)

            sys.path.insert(0, str(CHECK_PUBLIC_SCRIPT.parent))
            import check_public_site  # noqa: E402

            for html_file in sorted(dist.rglob("*.html")):
                issues = list(check_public_site.check_page(dist, html_file))
                self.assertEqual(issues, [], f"{html_file.relative_to(dist)}: {issues}")

            # Verify check_surfaces rejects broken contract in clone.
            eng = clone / "engineering.html"
            eng.write_text(eng.read_text(encoding="utf-8") + '<div id="plate-01"></div>', encoding="utf-8")
            with self.assertRaisesRegex(ValueError, "duplicate id"):
                build.check_surfaces(clone)


if __name__ == "__main__":
    unittest.main()
