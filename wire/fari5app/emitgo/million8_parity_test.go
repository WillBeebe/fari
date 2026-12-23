package emitgo_test

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

func TestEmitGoPreservesV1CleanlyWithoutMillion8Runtime(t *testing.T) {
	const v1Src = `fari 5
export application plain_v1
export pure fn add1(x: UInt32) -> UInt32
    x + 1u32
end
`
	res, diags := frontend.Compile("plain_v1.fari", []byte(v1Src))
	if diags.HasErrors() {
		t.Fatalf("Compile failed: %v", diags)
	}
	out, err := emitgo.Emit(res.Program, emitgo.Options{Package: "plainv1", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)
	src := string(out.Code)
	if !strings.Contains(src, `"`+ir.ABI+`"`) || strings.Contains(src, `"`+ir.ABI2+`"`) {
		t.Fatalf("expected FariABI %s for non-Million8 program", ir.ABI)
	}
	for _, forbidden := range []string{"F5MillionID", "F5Million8", "F5BandBin", "F5LevelCode", "f5Million8"} {
		if strings.Contains(src, forbidden) {
			t.Fatalf("v1 output unexpectedly includes %q", forbidden)
		}
	}
}

func TestWordToolsExampleParityEvalAndCompiledGo(t *testing.T) {
	path := filepath.Join("..", "examples", "word_tools.fari")
	rawSrc, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	res, diags := frontend.Compile("word_tools.fari", rawSrc)
	if diags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("frontend.Compile(word_tools.fari) failed:\n%s", diags.Error())
	}
	prog := res.Program
	if prog.EffectiveABI() != ir.ABI2 {
		t.Fatalf("EffectiveABI = %q, want %q", prog.EffectiveABI(), ir.ABI2)
	}

	// Verify caps admits eval/go_lib/go_app and rejects js/python/otp.
	for _, okTarget := range []caps.TargetKind{caps.TargetTestRunner, caps.TargetGoLib, caps.TargetGoApp} {
		if rep, cdiags := caps.Admit(prog, okTarget); !rep.Admitted || cdiags.HasErrors() {
			t.Fatalf("caps.Admit(%s) rejected word_tools.fari: %v", okTarget, cdiags)
		}
	}
	for _, badTarget := range []caps.TargetKind{caps.TargetJSESM, caps.TargetPython, caps.TargetErlangOTP} {
		if rep, cdiags := caps.Admit(prog, badTarget); rep.Admitted || !cdiags.HasCode(ir.ErrTarget) {
			t.Fatalf("caps.Admit(%s) should fail with F5-TARGET, got admitted=%v diags=%v", badTarget, rep.Admitted, cdiags)
		}
	}

	// Emit Go library and validate stdlib-only hygiene & ABI2.
	outLib, err := emitgo.Emit(prog, emitgo.Options{Package: "wordtools", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo.Emit(go_lib) failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, outLib)
	outApp, err := emitgo.Emit(prog, emitgo.Options{Package: "wordtools", Target: caps.TargetGoApp})
	if err != nil {
		t.Fatalf("emitgo.Emit(go_app) failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, outApp)
	if strings.Contains(string(outLib.Code), "million8cat") {
		t.Fatal("emitted Go must not reference million8cat")
	}
	if !strings.Contains(string(outLib.Code), `"`+ir.ABI2+`"`) {
		t.Fatalf("expected FariABI %s in emitted word_tools", ir.ABI2)
	}

	// Eval reference results on word_tools.fari.
	exEval, err := eval.EvalFunc(prog, "example", nil, nil)
	if err != nil {
		t.Fatalf("eval example(): %v", err)
	}
	wantGolden := []uint32{0, 1, 65536, 999999, 42, 1234, 0, 0}
	if exEval.Value.Kind != eval.ValMillion8 || len(exEval.Value.Million8IDs) != 8 {
		t.Fatalf("eval example() unexpected value: %+v", exEval.Value)
	}
	for i, want := range wantGolden {
		if exEval.Value.Million8IDs[i] != want {
			t.Fatalf("eval example()[%d] = %d, want %d", i, exEval.Value.Million8IDs[i], want)
		}
	}

	hiEval, err := eval.EvalFunc(prog, "first_high_id", nil, nil)
	if err != nil || hiEval.Value.UintVal != 65536 {
		t.Fatalf("eval first_high_id() = %v err=%v, want 65536", hiEval.Value, err)
	}

	var goldenCat million8cat.Word
	for i, id := range wantGolden {
		goldenCat[i] = million8cat.ID(id)
	}
	goldenPack, err := goldenCat.Pack()
	if err != nil {
		t.Fatalf("golden Pack: %v", err)
	}
	goldenSpell, err := goldenCat.Spell()
	if err != nil {
		t.Fatalf("golden Spell: %v", err)
	}

	packEval, err := eval.EvalFunc(prog, "pack_word", []eval.Value{exEval.Value}, nil)
	if err != nil || !bytes.Equal(packEval.Value.BytesVal, goldenPack[:]) {
		t.Fatalf("eval pack_word mismatch: got=%x want=%x err=%v", packEval.Value.BytesVal, goldenPack[:], err)
	}
	spellEval, err := eval.EvalFunc(prog, "spell_word", []eval.Value{exEval.Value}, nil)
	if err != nil || spellEval.Value.StrVal != goldenSpell {
		t.Fatalf("eval spell_word = %q, want %q (err=%v)", spellEval.Value.StrVal, goldenSpell, err)
	}
	rtEval, err := eval.EvalFunc(prog, "roundtrip_word", []eval.Value{exEval.Value}, nil)
	if err != nil || !rtEval.Value.IsOk || rtEval.Value.Inner == nil {
		t.Fatalf("eval roundtrip_word failed: val=%+v err=%v", rtEval.Value, err)
	}
	for i, want := range wantGolden {
		if rtEval.Value.Inner.Million8IDs[i] != want {
			t.Fatalf("eval roundtrip_word[%d] = %d, want %d", i, rtEval.Value.Inner.Million8IDs[i], want)
		}
	}

	airVec := [8]uint32{102030, 405060, 708090, 112233, 445566, 778899, 123456, 654391}
	airEval, err := eval.EvalFunc(prog, "read_air", []eval.Value{eval.Million8Val("AudioCausal1", airVec)}, nil)
	if err != nil || airEval.Value.UintVal != 91 {
		t.Fatalf("eval read_air = %v err=%v, want 91", airEval.Value, err)
	}
	airTrailingZero, err := eval.EvalFunc(prog, "read_air", []eval.Value{eval.Million8Val("AudioCausal1", [8]uint32{0, 0, 0, 0, 0, 0, 0, 65500})}, nil)
	if err != nil || airTrailingZero.Value.UintVal != 0 {
		t.Fatalf("eval read_air(trailing zero) = %v err=%v, want 0", airTrailingZero.Value, err)
	}

	// Compiled-Go parity harness verifying exact parity with eval.
	driver := `package wordtools

import (
	"bytes"
	"encoding/binary"
	"testing"
)

func TestWordToolsCompiledParity(t *testing.T) {
	if FariABI != "fari.application/2" {
		t.Fatalf("FariABI = %q, want fari.application/2", FariABI)
	}
	wantGolden := F5Million8{0, 1, 65536, 999999, 42, 1234, 0, 0}
	ex := Example()
	if ex != wantGolden {
		t.Fatalf("Example() = %v, want %v", ex, wantGolden)
	}
	if got := FirstHighId(); got != 65536 {
		t.Fatalf("FirstHighId() = %d, want 65536", got)
	}

	packed := PackWord(ex)
	if len(packed) != 20 || packed[19] != 0 {
		t.Fatalf("expected 20-byte packed word with trailing zero, got len=%d tail=%d", len(packed), packed[len(packed)-1])
	}
	unpacked := UnpackWord(packed)
	if !unpacked.Ok || unpacked.Val != wantGolden {
		t.Fatalf("UnpackWord(PackWord(ex)) = %+v, want %v", unpacked, wantGolden)
	}

	spelled := SpellWord(ex)
	wantSpell := "<000000><000001><065536><999999><000042><001234><000000><000000>"
	if spelled != wantSpell {
		t.Fatalf("SpellWord() = %q, want %q", spelled, wantSpell)
	}
	parsed := ParseWord(spelled)
	if !parsed.Ok || parsed.Val != wantGolden {
		t.Fatalf("ParseWord(SpellWord(ex)) = %+v, want %v", parsed, wantGolden)
	}

	rt := RoundtripWord(ex)
	if !rt.Ok || rt.Val != wantGolden {
		t.Fatalf("RoundtripWord(ex) = %+v, want %v", rt, wantGolden)
	}

	airVec := F5Million8{102030, 405060, 708090, 112233, 445566, 778899, 123456, 654391}
	if got := ReadAir(airVec); got != 91 {
		t.Fatalf("ReadAir(airVec) = %d, want 91", got)
	}
	if got := ReadAir(F5Million8{0, 0, 0, 0, 0, 0, 0, 65500}); got != 0 {
		t.Fatalf("ReadAir(trailing zero) = %d, want 0", got)
	}

	// Boundary checks & fail-closed rejections.
	if _, err := TryReadAir(F5Million8{0, 0, 0, 0, 0, 0, 0, 1000000}); err == nil {
		t.Fatal("expected TryReadAir to reject reserved ID >= 1000000")
	}
	if _, err := TryPackWord(F5Million8{1000000, 0, 0, 0, 0, 0, 0, 0}); err == nil {
		t.Fatal("expected TryPackWord to reject reserved ID >= 1000000")
	}
	if _, err := TryUnpackWord(make([]byte, 19)); err == nil {
		t.Fatal("expected TryUnpackWord to reject 19 bytes")
	}
	if _, err := TryParseWord("<000000>"); err == nil {
		t.Fatal("expected TryParseWord to reject short text")
	}
	badPacked := make([]byte, 20)
	binary.BigEndian.PutUint32(badPacked[:4], uint32(1000000)<<12)
	if u := UnpackWord(badPacked); u.Ok {
		t.Fatalf("expected UnpackWord to return Err on ID >= 1000000, got %+v", u)
	}
	if !bytes.Equal(PackWord(rt.Val), packed) {
		t.Fatal("re-packed roundtrip bytes differ")
	}
}
`
	runGeneratedModuleOffline(t, "wordtools", outLib.Code, driver)
}

func TestEmitGoMillion8AllOpsTile144AndRepeatSwapParity(t *testing.T) {
	const src = `fari 5
export application m8_all_ops

profile name "m8_all_ops" max_loop_steps 256 max_alloc_bytes 65536 max_call_depth 8

export pure fn swap_ids(x: UInt32, y: UInt32) -> Result<UInt32, Unit>
    let initA = million_id(x)?
    let initB = million_id(y)?
    let res: UInt32 = repeat max_iters 4 with n: UInt32 = 0u32, a: MillionID = initA, b: MillionID = initB
        if n >= 1u32 then
            break id_value(a)
        end
        continue(n + 1u32, b, a)
    end
    Ok(res)
end

export pure fn all_ops(
    audio: Million8<AudioCausal1>,
    noise: Million8<NoiseCausal1>,
    motion: Million8<Motion1>,
    video: Seq<Million8<VideoTiles1>, 144, 144>,
    still: Seq<Million8<StillTiles1>, 144, 144>,
    pic: Seq<Million8<PictureTilesV1>, 144, 144>
) -> (UInt32, UInt32, UInt32, UInt32, UInt32, UInt32, UInt32)
    let raw = audio.as_raw()
    let l2 = raw.lane(2).id_value()
    let laHit = id_value(unwrap_or(raw.lane_at(7u32), raw.lane(0)))
    let laMiss = id_value(unwrap_or(raw.lane_at(99u32), raw.lane(1)))
    let swapped = match swap_ids(65536u32, 999999u32)
        Ok(v) -> v
        Err(_) -> 0u32
    end
    let nf = level_value(feature(noise, "quiet_floor"))
    let mf = level_value(motion.feature("moved_fraction"))
    let tSum = level_value(tile(video, 15, 8, "motion")) + level_value(tile(still, 0, 0, "shadow")) + level_value(tile(pic, 7, 4, "chroma"))
    let bin0 = bin_value(band_bin(audio, 0))
    let backAudio = as_schema<AudioCausal1>(word8(lane(raw, 0), lane(raw, 1), lane(raw, 2), lane(raw, 3), lane(raw, 4), lane(raw, 5), lane(raw, 6), lane(raw, 7)))
    let matched = match backAudio.as_raw()
        million8("<000000><000000><065536><000000><000000><000000><000000><000000>") -> 10u32
        _ -> 1u32
    end
    let z0 = unwrap_or(lane_at(million8("<000000><000000><065536><000000><000000><000000><000000><000000>"), 0u32), raw.lane(0))
    let z2 = raw.lane(2)
    let hitW = word8(z0, z0, z2, z0, z0, z0, z0, z0)
    let hitScore = match hitW
        million8("<000000><000000><065536><000000><000000><000000><000000><000000>") -> 10u32
        _ -> 1u32
    end
    (l2, laHit, laMiss, swapped, nf + mf + bin0, tSum, matched + hitScore)
end

export pure fn match_or_order(a: Million8<Raw>, b: Million8<Raw>) -> (Bool, Bool)
    (a == b, a < b)
end
`
	res, diags := frontend.Compile("m8_all_ops.fari", []byte(src))
	if diags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("Compile failed:\n%s", diags.Error())
	}
	prog := res.Program
	out, err := emitgo.Emit(prog, emitgo.Options{Package: "m8allops", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	audioIDs := [8]uint32{420000, 111111, 65536, 333333, 444444, 555555, 666666, 999999}
	noiseIDs := [8]uint32{10, 20, 30, 40, 50, 60, 70, 88888}
	motionIDs := [8]uint32{1, 2, 3, 4, 5, 77777, 7, 8}

	makeTileSeq := func(schema string, idx int, lane int, val uint32) eval.Value {
		elems := make([]eval.Value, 144)
		for i := range elems {
			var arr [8]uint32
			if i == idx {
				arr[lane] = val
			}
			elems[i] = eval.Million8Val(schema, arr)
		}
		return eval.SeqVal(144, elems...)
	}

	videoSeq := makeTileSeq("VideoTiles1", 143, 7, 12345)   // (15,8) -> word 143, motion -> lane 7
	stillSeq := makeTileSeq("StillTiles1", 0, 0, 23456)     // (0,0) -> word 0, shadow -> lane 0
	picSeq := makeTileSeq("PictureTilesV1", 71, 6, 34567)   // (7,4) -> 4*16+7=71, chroma -> lane 6

	evOut, err := eval.EvalFunc(prog, "all_ops", []eval.Value{
		eval.Million8Val("AudioCausal1", audioIDs),
		eval.Million8Val("NoiseCausal1", noiseIDs),
		eval.Million8Val("Motion1", motionIDs),
		videoSeq,
		stillSeq,
		picSeq,
	}, nil)
	if err != nil {
		t.Fatalf("eval all_ops failed: %v", err)
	}
	elems := evOut.Value.Elems
	// l2=65536, laHit=999999, laMiss=111111, swapped=999999 (continue swapped a and b!),
	// nf+mf+bin0 = 88888 + 77777 + 42 = 166707, tSum = 12345 + 23456 + 34567 = 70368, matched+hitScore = 1 + 10 = 11
	if elems[0].UintVal != 65536 || elems[1].UintVal != 999999 || elems[2].UintVal != 111111 ||
		elems[3].UintVal != 999999 || elems[4].UintVal != 166707 || elems[5].UintVal != 70368 || elems[6].UintVal != 11 {
		t.Fatalf("unexpected eval all_ops output: %+v", elems)
	}

	driver := `package m8allops

import "testing"

func TestAllOpsAndTile144Parity(t *testing.T) {
	audio := F5Million8{420000, 111111, 65536, 333333, 444444, 555555, 666666, 999999}
	noise := F5Million8{10, 20, 30, 40, 50, 60, 70, 88888}
	motion := F5Million8{1, 2, 3, 4, 5, 77777, 7, 8}

	makeTile := func(idx, lane int, val uint32) []F5Million8 {
		s := make([]F5Million8, 144)
		s[idx][lane] = val
		return s
	}
	video := makeTile(143, 7, 12345)
	still := makeTile(0, 0, 23456)
	pic := makeTile(71, 6, 34567)

	got := AllOps(audio, noise, motion, video, still, pic)
	if got.F0 != 65536 || got.F1 != 999999 || got.F2 != 111111 || got.F3 != 999999 ||
		got.F4 != 166707 || got.F5 != 70368 || got.F6 != 11 {
		t.Fatalf("AllOps parity mismatch: got %+v", got)
	}

	// Corrupt unused tile word #5 with reserved ID >= 1000000 -> TryAllOps must reject!
	badStill := makeTile(0, 0, 23456)
	badStill[5][2] = 1000000
	if _, err := TryAllOps(audio, noise, motion, video, badStill, pic); err == nil {
		t.Fatal("expected TryAllOps to reject reserved ID in tile word #5")
	}
	if _, err := TryAllOps(audio, noise, motion, video, still[:143], pic); err == nil {
		t.Fatal("expected TryAllOps to reject 143-word tile sequence")
	}

	// Equality & lexicographic ordering parity.
	eqOrd := MatchOrOrder(F5Million8{0, 65536}, F5Million8{0, 65537})
	if eqOrd.F0 || !eqOrd.F1 {
		t.Fatalf("MatchOrOrder mismatch: %+v", eqOrd)
	}
}
`
	runGeneratedModuleOffline(t, "m8allops", out.Code, driver)
}
