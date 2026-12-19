"""Pure-Python stdlib tests for wire_v1, packaging split, and v1/0..63 notation."""

from __future__ import annotations

import ast
import hashlib
import io
import os
import shutil
import struct
import subprocess
import sys
import tempfile
import tomllib
import unittest
import wave
from pathlib import Path

from fari import wire_v1
from fari.wire_v1 import (
    BoolType,
    BytesType,
    Checker,
    ChoiceDef,
    ChoiceValue,
    CodecDescriptor,
    CodecError,
    Dim,
    DimEntry,
    FieldDef,
    GlyphType,
    GrammarError,
    JoinEntryAction,
    NominalID,
    NominalType,
    OpaqueCodecHandler,
    OptionType,
    Packed1Registry,
    QuantityType,
    RecordDef,
    RecordType,
    ResultType,
    SeqType,
    TokenType,
    TupleType,
    UnitType,
    V0,
    V1,
    VariantDef,
    bytes_to_nibbles,
    decode_uvarint,
    encode_uvarint,
    frequency,
    nibbles_to_bytes,
    read_source,
    sound_of,
    symbol_of,
    write_source,
)
from tokenizer import build as tok_build
from tokenizer import notation as tok_notation

REPO_ROOT = Path(__file__).resolve().parents[1]
WIRE_DIR = REPO_ROOT / "wire"


def _hex_id(n: int) -> str:
    return f"{n:064x}"


class PackagingAndStdlibTest(unittest.TestCase):
    def test_pyproject_splits_research_dependencies(self):
        data = tomllib.loads((REPO_ROOT / "pyproject.toml").read_text())
        project = data["project"]
        self.assertEqual(project["dependencies"], [])
        research = project["optional-dependencies"]["research"]
        self.assertIn("numpy>=2,<3", research)
        self.assertTrue(any(dep.startswith("tokenizers") for dep in research))
        self.assertTrue(any(dep.startswith("mlx") for dep in research))

    def test_fari_init_and_wire_v1_are_stdlib_only(self):
        proc = subprocess.run(
            [
                sys.executable,
                "-B",
                "-c",
                "import sys, fari, fari.wire_v1; "
                "assert not ({'numpy', 'tokenizers', 'mlx'} & set(sys.modules))",
            ],
            cwd=REPO_ROOT,
            capture_output=True,
            text=True,
            check=False,
        )
        self.assertEqual(proc.returncode, 0, proc.stderr)

        stdlib_names = sys.stdlib_module_names | {"__future__", "fari"}
        for rel in ("fari/__init__.py", "fari/wire_v1.py"):
            tree = ast.parse((REPO_ROOT / rel).read_text())
            for node in ast.walk(tree):
                if isinstance(node, ast.Import):
                    for alias in node.names:
                        self.assertIn(alias.name.split(".")[0], stdlib_names, rel)
                elif isinstance(node, ast.ImportFrom) and node.level == 0 and node.module:
                    self.assertIn(node.module.split(".")[0], stdlib_names, rel)


class CheckerStreamV0V1Test(unittest.TestCase):
    def test_v0_and_v1_frame_and_stream_limits(self):
        c0 = Checker()
        c1 = Checker.v1()
        self.assertEqual(c0.limits, V0)
        self.assertEqual(c1.limits, V1)

        with self.assertRaises(GrammarError):
            c0.check("a", "say", 257)
        c1.accept("a", "say", 4096, "", _hex_id(1))
        with self.assertRaises(GrammarError):
            c1.check("a", "say", 4097)

        # V1 stream holds 65536 across multiple parts, rejecting 65537.
        tail = ""
        for idx in range(16):
            fid = _hex_id(100 + idx)
            c1.accept("b", "part", 4096, tail, fid)
            tail = fid
        with self.assertRaisesRegex(GrammarError, "exceeds 65536"):
            c1.check("b", "end", 1, tail)
        with self.assertRaisesRegex(GrammarError, "unfinished stream"):
            c1.finish()
        c1.accept("b", "cancel", 0, tail, _hex_id(200))
        c1.finish()

    def test_grammar_precedence_and_accept_verified_atomicity(self):
        c = Checker.v1()
        id_say_a, id_say_b = _hex_id(1), _hex_id(2)
        id_q, id_clarify = _hex_id(3), _hex_id(4)
        id_part_b, id_cancel_b = _hex_id(5), _hex_id(6)

        c.accept("a", "say", 2, "", id_say_a)
        c.accept("b", "say", 2, "", id_say_b)
        c.accept("b", "which", 0, id_say_a, id_q)

        # Bool is not accepted as an integer token count.
        with self.assertRaisesRegex(GrammarError, "invalid frame"):
            c.check("a", "say", True)  # type: ignore[arg-type]
        with self.assertRaisesRegex(GrammarError, "invalid frame"):
            c.check("c", "say", 1)
        with self.assertRaisesRegex(GrammarError, "invalid frame"):
            c.check("a", "echo", 0, "bad-hex")
        with self.assertRaisesRegex(GrammarError, "unknown reference"):
            c.check("a", "echo", 0, _hex_id(9999))
        with self.assertRaisesRegex(GrammarError, "which must cite a peer"):
            c.check("b", "which", 0, id_say_b)
        with self.assertRaisesRegex(GrammarError, "which must cite a peer"):
            c.check("a", "which", 0, id_q)

        # Failed verify callback must leave prefix unchanged.
        def boom():
            raise RuntimeError("sig invalid")

        with self.assertRaisesRegex(RuntimeError, "sig invalid"):
            c.accept_verified("a", "clarify", 1, id_q, id_clarify, boom)
        c.accept("a", "clarify", 1, id_q, id_clarify)
        with self.assertRaisesRegex(GrammarError, "clarify must answer"):
            c.check("a", "clarify", 1, id_q)

        c.accept("b", "part", 3, "", id_part_b)
        with self.assertRaisesRegex(GrammarError, "unfinished or cancelled"):
            c.check("a", "echo", 0, id_part_b)
        c.accept("b", "cancel", 0, id_part_b, id_cancel_b)
        with self.assertRaisesRegex(GrammarError, "unfinished or cancelled"):
            c.check("a", "echo", 0, id_cancel_b)

    def test_clone_retain_and_join_rollback_on_conflict_and_error(self):
        base = Checker.v1()
        id_a, id_b = _hex_id(1), _hex_id(2)
        id_q1, id_q2 = _hex_id(3), _hex_id(4)
        base.accept("a", "say", 1, "", id_a)
        base.accept("b", "say", 1, "", id_b)
        base.accept("b", "which", 0, id_a, id_q1)
        base.accept("a", "which", 0, id_b, id_q2)

        right = base.clone()
        right.accept("a", "clarify", 1, id_q1, _hex_id(5))
        right.accept("b", "clarify", 1, id_q2, _hex_id(6))
        right.accept("a", "say", 1, "", _hex_id(7))
        right.accept("b", "say", 1, "", _hex_id(8))

        # 1. Policy error rollback after both MARK_ANSWERED and ADD_ENTRY mutations.
        left = base.clone()
        saw = {"mark": False, "add": False}

        def faulty_policy(in_self: bool, same_sk: bool, self_ans: bool, other_ans: bool) -> JoinEntryAction:
            if saw["mark"] and saw["add"]:
                raise RuntimeError("policy eval fault")
            if not in_self:
                saw["add"] = True
                return JoinEntryAction.ADD_ENTRY
            if not same_sk:
                return JoinEntryAction.CONFLICT
            if not self_ans and other_ans:
                saw["mark"] = True
                return JoinEntryAction.MARK_ANSWERED
            return JoinEntryAction.KEEP_EXISTING

        with self.assertRaisesRegex(RuntimeError, "policy eval fault"):
            left.join(right, entry_policy=faulty_policy)
        self.assertTrue(saw["mark"] and saw["add"])
        left.accept("a", "clarify", 1, id_q1, _hex_id(101))
        left.accept("b", "clarify", 1, id_q2, _hex_id(102))
        with self.assertRaisesRegex(GrammarError, "unknown reference"):
            left.check("a", "echo", 0, _hex_id(7))

        # 2. Conflict rollback.
        c_left = base.clone()
        c_left.accept("a", "say", 1, "", _hex_id(20))
        c_right = right.clone()
        c_right.accept("b", "say", 1, "", _hex_id(20))
        with self.assertRaisesRegex(GrammarError, "conflicting frame history"):
            c_left.join(c_right)
        c_left.accept("a", "clarify", 1, id_q1, _hex_id(103))

        # 3. Clean join + retain + mismatched limits.
        clean = base.clone()
        clean.join(right)
        with self.assertRaisesRegex(GrammarError, "clarify must answer"):
            clean.check("a", "clarify", 1, id_q1)
        clean.check("b", "echo", 0, _hex_id(7))
        clean.retain({id_a: True, _hex_id(7): False})
        clean.check("b", "echo", 0, id_a)
        with self.assertRaisesRegex(GrammarError, "unknown reference"):
            clean.check("b", "echo", 0, _hex_id(7))
        with self.assertRaisesRegex(GrammarError, "mismatched limits"):
            clean.join(Checker())


class Packed1CodecTest(unittest.TestCase):
    def test_uvarint_and_nibble_carrier(self):
        for val in (0, 1, 127, 128, 255, 16384, (1 << 64) - 1):
            enc = encode_uvarint(val)
            dec, end = decode_uvarint(enc)
            self.assertEqual((dec, end), (val, len(enc)))
        for bad in (b"", b"\x80", b"\x81\x00", b"\xff" * 9 + b"\x02", b"\xff" * 10 + b"\x01"):
            with self.assertRaises(CodecError):
                decode_uvarint(bad)

        raw = bytes.fromhex("010141")
        nibs = bytes_to_nibbles(raw)
        self.assertEqual(nibs, (0, 1, 0, 1, 4, 1))
        self.assertEqual(nibbles_to_bytes(nibs), raw)
        with self.assertRaises(CodecError):
            nibbles_to_bytes((0, 1, 2))
        with self.assertRaises(CodecError):
            nibbles_to_bytes((0, 16))

    def test_packed1_door_packet_and_codec_digest_parity(self):
        reg = Packed1Registry()
        door_id = NominalID("main", "Door")
        reg.register_choice(
            ChoiceDef(
                id=door_id,
                variants=(
                    VariantDef(name="Closed", tag=0),
                    VariantDef(
                        name="Open",
                        tag=1,
                        fields=(FieldDef("label", BytesType("ascii", 1, 8)),),
                    ),
                ),
            )
        )
        door_t = NominalType(door_id)
        door_desc = reg.derive(door_t, "bytes")
        self.assertEqual((door_desc.min_units, door_desc.max_units), (1, 10))
        self.assertEqual(door_desc.tags, {0: "Closed", 1: "Open"})
        self.assertEqual(
            door_desc.digest,
            "d53013cca536bd9bcfbc08369b6bb37c9273fe65004629939842eb4c21fed4ce",
        )
        self.assertEqual(
            reg.derive(door_t, "nibbles").digest,
            "0f84fa3e758604ba89ff7069d89c903b378b57b9a1332dfb8ec487f19e60ec6b",
        )

        val = ChoiceValue(tag=1, fields=("A",))
        raw = reg.encode(door_t, val)
        self.assertEqual(raw, bytes.fromhex("010141"))
        self.assertEqual(reg.encode(door_t, val, carrier="nibbles"), (0, 1, 0, 1, 4, 1))
        self.assertEqual(reg.decode(door_t, raw), val)
        self.assertEqual(reg.decode(door_t, (0, 1, 0, 1, 4, 1), carrier="nibbles"), val)

        win_t = SeqType(door_t, 0, 32)
        self.assertEqual(reg.derive(win_t, "nibbles").max_units, 642)

        # Out-of-order FieldID nominal record must sort by field_id (1, 2, 3), not name.
        pkt_id = NominalID("main", "Packet")
        reg.register_record(
            RecordDef(
                id=pkt_id,
                fields=(
                    FieldDef("second", OptionType(QuantityType(10, 20)), field_id=2),
                    FieldDef(
                        "first",
                        TupleType((UnitType(), BoolType(), SeqType(GlyphType(16), 2, 2))),
                        field_id=1,
                    ),
                    FieldDef(
                        "third",
                        ResultType(BytesType("utf8", 0, 16), BoolType()),
                        field_id=3,
                    ),
                ),
            )
        )
        pkt_t = NominalType(pkt_id)
        pkt_desc = reg.derive(pkt_t)
        self.assertEqual(pkt_desc.field_order, ("first", "second", "third"))
        self.assertEqual(
            pkt_desc.digest,
            "b27e9131d9a109bc600481c81da05c75ec6e6e61f5861b142257830a4a993fb9",
        )
        self.assertNotEqual(pkt_desc.digest, reg.derive(pkt_t, "nibbles").digest)

        pkt_val = {
            "first": (None, True, [3, 15]),
            "second": ChoiceValue(tag=1, fields=(15,)),
            "third": ChoiceValue(tag=0, fields=("héllo",)),
        }
        enc = reg.encode(pkt_t, pkt_val)
        # first: True (01) + fixed Vec[2] (03 0f); second: Some(15) (01 + big-endian u64 15); third: Ok("héllo")
        self.assertTrue(enc.startswith(b"\x01\x03\x0f\x01" + struct.pack(">Q", 15)))
        dec = reg.decode(pkt_t, enc)
        self.assertEqual(dec, pkt_val)

        # Check closed structural RecordType sorting by field name + token big-endian u16.
        rec_t = RecordType((("x", BoolType()), ("a", GlyphType(64)), ("b", TokenType())))
        rec_val = {"x": True, "a": 63, "b": 0x1234}
        rec_raw = reg.encode(rec_t, rec_val)
        self.assertEqual(rec_raw, bytes.fromhex("3f123401"))
        self.assertEqual(reg.decode(rec_t, rec_raw), rec_val)

        # Quantity with Dim changes digest.
        q_one = QuantityType(0, 100)
        q_ms = QuantityType(0, 100, Dim((DimEntry("ms", 1),)))
        self.assertNotEqual(reg.derive(q_one).digest, reg.derive(q_ms).digest)

    def test_packed1_rejects_and_zero_size_decode_budget(self):
        reg = Packed1Registry()
        seq_bool = SeqType(BoolType(), 0, 0xFFFFFFFF)
        with self.assertRaisesRegex(CodecError, "truncated"):
            reg.decode(seq_bool, b"\xff\xff\xff\xff\x0f")

        seq_unit = SeqType(UnitType(), 0, 0xFFFFFFFF)
        with self.assertRaisesRegex(CodecError, "work cap"):
            reg.decode(seq_unit, b"\xff\xff\xff\xff\x0f")
        nested_unit = SeqType(SeqType(UnitType(), 10000, 10000), 10000, 10000)
        with self.assertRaisesRegex(CodecError, "work cap"):
            reg.decode(nested_unit, b"")
        self.assertEqual(reg.decode(seq_unit, b"\x03"), [None, None, None])

        # Reject non-minimal varint, bad bool, open row, cycle, extra/missing fields, trailing bytes.
        with self.assertRaises(CodecError):
            reg.decode(BytesType("ascii", 1, 8), b"\x81\x00A")
        with self.assertRaises(CodecError):
            reg.decode(BoolType(), b"\x02")
        with self.assertRaises(CodecError):
            reg.decode(BoolType(), b"\x01\x00")
        with self.assertRaises(CodecError):
            reg.derive(RecordType((("x", BoolType()),), open_tail=True))
        with self.assertRaises(CodecError):
            reg.encode(RecordType((("a", BoolType()),)), {"a": True, "extra": False})

        node_id = NominalID("m", "Node")
        reg.register_record(RecordDef(node_id, (FieldDef("next", OptionType(NominalType(node_id)), 1),)))
        with self.assertRaisesRegex(CodecError, "recursive"):
            reg.derive(NominalType(node_id))

        # Opaque codec round-trip.
        tag4 = NominalID("m", "Tag4")
        reg.register_opaque_codec(
            tag4,
            CodecDescriptor("Packed1", "1", "Tag4", "nibbles", True, 8, 8, "sha256:tag4"),
            OpaqueCodecHandler(encode=lambda v: bytes(v), decode=lambda s: (s[:4], s[4:])),
        )
        op_t = NominalType(tag4, opaque=True)
        self.assertEqual(reg.derive(op_t, "nibbles").max_units, 8)
        self.assertEqual(reg.decode(op_t, reg.encode(op_t, b"\xde\xad\xbe\xef")), b"\xde\xad\xbe\xef")


class AcousticWavAndFaricParityTest(unittest.TestCase):
    _faric_bin: Path | None = None
    _tmp_dir: tempfile.TemporaryDirectory[str] | None = None

    @classmethod
    def setUpClass(cls):
        if shutil.which("go") and WIRE_DIR.is_dir():
            cls._tmp_dir = tempfile.TemporaryDirectory(prefix="faric_p2c_")
            out_bin = Path(cls._tmp_dir.name) / "faric_p2c"
            env = dict(os.environ, GOPROXY="off", CGO_ENABLED="0")
            res = subprocess.run(
                ["go", "build", "-mod=readonly", "-o", str(out_bin), "./cmd/faric"],
                cwd=WIRE_DIR,
                env=env,
                capture_output=True,
                text=True,
                check=False,
            )
            if res.returncode == 0 and out_bin.is_file():
                cls._faric_bin = out_bin

    @classmethod
    def tearDownClass(cls):
        if cls._tmp_dir is not None:
            cls._tmp_dir.cleanup()

    def test_sound_table_and_golden_wav_sha256(self):
        self.assertAlmostEqual(frequency(12), 440.0)
        for sym in range(64):
            self.assertEqual(symbol_of(sound_of(sym)), sym)
        with self.assertRaises(ValueError):
            sound_of(64)

        # Exact match to wire/score/acoustic_test.go TestAcousticVersionOne.
        source = "# Ω\r\nfari 3\r\nx = a <say>" + "".join(f"<{i:02d}>" for i in range(64)) + "\n"
        wav_bytes = write_source(source)
        self.assertEqual(
            hashlib.sha256(wav_bytes).hexdigest(),
            "c6170e2abdd9b952019b21aae79a2e722ad2f164886700aabe464039b3d54d79",
        )
        self.assertEqual(read_source(wav_bytes), source.encode("utf-8"))

    def test_acoustic_error_rejections(self):
        wav_bytes = write_source("fari 1\nhello = a <say><00>\n")
        for trunc in (0, 40, 44, 80, len(wav_bytes) - 1):
            with self.assertRaises(ValueError):
                read_source(wav_bytes[:trunc])
        for idx in (0, 12, 24, 36, 44, 44 + 41 * 512):
            corrupted = bytearray(wav_bytes)
            corrupted[idx] ^= 1
            with self.assertRaises((ValueError, EOFError)):
                read_source(bytes(corrupted))

        bad_wave = io.BytesIO()
        with wave.open(bad_wave, "wb") as wf:
            wf.setnchannels(1)
            wf.setsampwidth(2)
            wf.setframerate(32000)
            wf.writeframes(b"\x00\x00" * 128)
        with self.assertRaises(ValueError):
            read_source(bad_wave.getvalue())
        with self.assertRaises(ValueError):
            write_source(b"")

    def test_round_trip_with_go_faric_wav(self):
        if self._faric_bin is None:
            self.skipTest("go toolchain unavailable to build faric")
        src_text = (
            "fari 4\n"
            "# Ω motif round-trip\n"
            "input motif : Word<64,1,5> = <00><16><31><47><63>\n"
            "call = a <say> $motif\n"
            "answer = b <echo> $call @call\n"
            "expect answer == call\n"
        )
        with tempfile.TemporaryDirectory() as tmp:
            tdir = Path(tmp)
            src_fari = tdir / "ok.fari"
            py_wav = tdir / "py.wav"
            go_wav = tdir / "go.wav"
            go_out_fari = tdir / "from_py.fari"
            src_fari.write_text(src_text, encoding="utf-8")

            # Python -> Go faric check -o
            write_source(src_text, py_wav)
            chk = subprocess.run(
                [str(self._faric_bin), "check", "-o", str(go_out_fari), str(py_wav)],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(chk.returncode, 0, chk.stderr)
            self.assertEqual(go_out_fari.read_text(encoding="utf-8"), src_text)

            # Go faric check -wav -> Python read_source
            gen = subprocess.run(
                [str(self._faric_bin), "check", "-wav", str(go_wav), str(src_fari)],
                capture_output=True,
                text=True,
                check=False,
            )
            self.assertEqual(gen.returncode, 0, gen.stderr)
            self.assertEqual(read_source(go_wav).decode("utf-8"), src_text)
            self.assertEqual(py_wav.read_bytes(), go_wav.read_bytes())


class TokenizerV1And64Test(unittest.TestCase):
    def test_v0_backwards_compat_and_v1_64_extensions(self):
        # Default v0 behavior remains strict 0..15 and max 256.
        self.assertEqual(tok_notation.spell("say", [0, 15]), "<say><00><15>")
        self.assertEqual(tok_notation.unspell([16, 0, 15]), ("say", (0, 15)))
        with self.assertRaises(ValueError):
            tok_notation.spell("say", [16])
        with self.assertRaises(ValueError):
            tok_notation.spell("say", [1] * 257)

        # v1 (4096 / 65536) and Fari 3 (0..63).
        v1_frame = tok_notation.spell("say", [63] * 4096, alphabet=64, version="v1")
        self.assertTrue(v1_frame.startswith("<say><63>"))
        self.assertEqual(
            tok_notation.unspell([64] + [63] * 4096, alphabet=64, version="v1"),
            ("say", (63,) * 4096),
        )
        stream_text = tok_notation.spell("part", [63] * 65536, alphabet=64, version="v1", stream=True)
        self.assertEqual(len(stream_text), len("<part>") + 4 * 65536)
        with self.assertRaises(ValueError):
            tok_notation.spell("say", [64], alphabet=64, version="v1")

        self.assertEqual(tok_notation.spell_tokens([0, 16, 63], alphabet=64), "<00><16><63>")
        self.assertEqual(tok_notation.parse_glyphs("<00><16><63>", alphabet=64), (0, 16, 63))
        with self.assertRaises(ValueError):
            tok_notation.parse_glyphs("<64>", alphabet=64)

    def test_build_examples_v0_and_64(self):
        rows16 = list(tok_build.examples())
        self.assertEqual(len(rows16), 4096)
        self.assertEqual(len(set(rows16)), 4096)

        rows64 = list(tok_build.examples(alphabet=64))
        self.assertEqual(len(rows64), 4096)
        self.assertEqual(len(set(rows64)), 4096)
        joined = "\n".join(rows64)
        for sym in range(64):
            self.assertIn(f"{sym:02}", joined)

    def test_literal_notes_decode_has_no_redundant_reencode(self):
        class StubTok:
            def get_vocab_size(self):
                return 512

            def encode(self, _text):
                raise AssertionError("decode() must not call encode()")

            def decode(self, ids):
                return "ok:" + ",".join(str(i) for i in ids)

        notes = tok_notation.LiteralNotes.__new__(tok_notation.LiteralNotes)
        notes._atom_count = len(tok_notation.ATOMS)
        notes._tok = StubTok()
        self.assertEqual(notes.decode([25, 300]), "ok:25,300")
        with self.assertRaises(ValueError):
            notes.decode([20])


if __name__ == "__main__":
    unittest.main()
