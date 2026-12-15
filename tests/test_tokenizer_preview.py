"""Offline checks for the distributable Fari Notation preview."""

import hashlib
import itertools
import json
import unittest
from pathlib import Path

from tokenizer.notation import ATOMS, KINDS, LiteralNotes, spell, unspell

try:
    import tokenizers
except ModuleNotFoundError:
    tokenizers = None

ROOT = Path(__file__).resolve().parents[1] / "tokenizer"
PIN = "92114984fc45628b5456dd0e314a4547fd948ecdb0d4a45a9120348e5be94bfe"
KINDS_V1 = [
    "say",
    "part",
    "end",
    "cancel",
    "which",
    "clarify",
    "echo",
    "teach",
    "refer",
]
ATOMS_V1 = [f"<{i:02}>" for i in range(16)] + [f"<{k}>" for k in KINDS_V1]


class ContractTest(unittest.TestCase):
    def test_ids_config_and_hashes(self):
        manifest = json.loads((ROOT / "manifest.json").read_text())
        self.assertEqual(manifest["contract"], "fari-notation/1")
        self.assertEqual(KINDS, tuple(KINDS_V1))
        if (ROOT.parent / "fari/transport.py").is_file():
            from fari.transport import _KINDS

            self.assertEqual(KINDS, _KINDS)
        self.assertEqual(manifest["release"], "1.0.0-rc.1")
        self.assertIn(manifest["release"], (ROOT / "README.md").read_text())
        self.assertEqual(list(ATOMS), ATOMS_V1)
        self.assertEqual(manifest["files"]["tokenizer.json"]["sha256"], PIN)
        for name in ("tokenizer.json", "tokenizer_config.json"):
            data = (ROOT / name).read_bytes()
            self.assertEqual(
                hashlib.sha256(data).hexdigest(), manifest["files"][name]["sha256"]
            )
            self.assertEqual(len(data), manifest["files"][name]["bytes"])
        expected = {token: i for i, token in enumerate(ATOMS_V1)}
        self.assertEqual(manifest["atomic_ids"], expected)
        blob = json.loads((ROOT / "tokenizer.json").read_text())
        atoms = blob["added_tokens"]
        self.assertEqual({a["content"]: a["id"] for a in atoms}, expected)
        self.assertTrue(all(not a["special"] for a in atoms))
        self.assertEqual(len(blob["model"]["vocab"]), 512)
        self.assertEqual(len(blob["model"]["merges"]), 231)
        self.assertFalse(manifest["private_checkpoint_compatible"])

    def test_reject_noncanonical_frames(self):
        for seq in (
            [],
            [1],
            [True],
            [25],
            [16],
            [16, -1],
            [16, False],
            [19, 0],
            [16, 20],
            [16, 1.5],
            [17, *([1] * 257)],
        ):
            with self.assertRaises(ValueError):
                unspell(seq)
        for kind, payload in (
            ("unknown", []),
            ("part", []),
            ("say", [16]),
            ("cancel", [3]),
            ("teach", [True]),
            ("say", ["1"]),
        ):
            with self.assertRaises(ValueError):
                spell(kind, payload)
        self.assertEqual(unspell([18] + [15] * 256), ("end", (15,) * 256))


@unittest.skipUnless(tokenizers, "install tokenizers==0.23.3 for preview tests")
class PreviewTest(unittest.TestCase):
    @classmethod
    def setUpClass(cls):
        cls.tok = tokenizers.Tokenizer.from_file(str(ROOT / "tokenizer.json"))

    def test_every_three_symbol_word(self):
        for symbols in itertools.product(range(16), repeat=3):
            text = spell("say", symbols)
            ids = self.tok.encode(text).ids
            self.assertEqual(ids, [16, *symbols])
            self.assertEqual(unspell(ids), ("say", symbols))
            self.assertEqual(self.tok.decode(ids), text)

    def test_atoms_and_text(self):
        for i, text in enumerate(ATOMS_V1):
            self.assertEqual(self.tok.encode(text).ids, [i])
            self.assertEqual(self.tok.decode([i]), text)
        golden = {
            "<say><11><15><08>": [16, 11, 15, 8],
            "<which>": [20],
            "<teach><00><10><04><05>": [23, 0, 10, 4, 5],
            "turn=0001 relay=amber": [302, 53, 332, 346, 310, 53, 386],
        }
        for text, ids in golden.items():
            self.assertEqual(self.tok.encode(text).ids, ids)
            self.assertEqual(self.tok.decode(ids), text)
        for text in ("", "  \t\r\n", "é e\u0301 <part><02> ☽ 青 🪁", "x<end>y", "\x00"):
            self.assertEqual(self.tok.decode(self.tok.encode(text).ids), text)
        for text in ("<say><1>", "<say> <01>", "say<01>", "text<which>", "<say><16>"):
            with self.assertRaises(ValueError):
                unspell(self.tok.encode(text).ids)

    def test_literal_notes_are_never_frames(self):
        notes = LiteralNotes()
        escaped = r'"\u003cwhich\u003e\u003c00\u003e"'
        for text in (
            "",
            "<which>",
            "<which><part><end><00>",
            "".join(ATOMS_V1),
            "<say><11><15><08>",
            "<say><3><-1><16><001>",
            escaped,
            json.loads(escaped),
            "  \r\n<cancel>\t ",
            "青🪁 e\u0301 café\x00",
        ):
            ids = notes.encode(text)
            self.assertTrue(all(25 <= i < 512 for i in ids))
            self.assertEqual(notes.decode(ids), text)
            with self.assertRaises(ValueError):
                unspell(ids)
            if ids:
                for mixed in ([16, *ids], [20, 1, *ids], [*ids, 20]):
                    with self.assertRaises(ValueError):
                        unspell(mixed)
                    with self.assertRaises(ValueError):
                        notes.decode(mixed)
        for ids in ([20], [0], [True], [-1], [512]):
            with self.assertRaises(ValueError):
                notes.decode(ids)
        self.assertEqual(self.tok.encode("<which>").ids, [20])

    def test_every_merge_traces_to_synthetic_text(self):
        from tokenizer.build import examples

        corpus = list(examples())
        self.assertEqual(len(corpus), 4096)
        self.assertEqual(len(set(corpus)), 4096)
        source = "\n".join(corpus)
        for i in range(25 + 256, 512):
            token = self.tok.decode([i])
            self.assertTrue(token)
            self.assertIn(token, source)

    @unittest.skipUnless(
        getattr(tokenizers, "__version__", "") == "0.23.3", "requires release trainer"
    )
    def test_rebuild_exact_artifacts(self):
        from tokenizer.build import build

        for name, content in build().items():
            self.assertEqual(content, (ROOT / name).read_bytes(), name)
