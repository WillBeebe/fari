package eval_test

import (
	"bytes"
	"encoding/binary"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

func TestMillion8EvalFullOpsAndRoundTrips(t *testing.T) {
	const src = `fari 5
export application m8_eval_ops

profile
    name "m8_eval_ops"
    max_loop_steps 512
    max_alloc_bytes 16384
    max_call_depth 8
end

export fn high_id_ok() -> Result<UInt32, Unit>
    let id = million_id(65536u32)?
    Ok(id_value(id))
end

export fn reserved_id_check(v: UInt32) -> Bool
    match million_id(v)
        Ok(_) -> true
        Err(_) -> false
    end
end

export fn build_and_roundtrip(a: UInt32, b: UInt32) -> Result<(UInt32, UInt32, Bytes<20, 20>, Utf8<64, 64>, UInt32), Unit>
    let ma = million_id(a)?
    let mb = million_id(b)?
    let z = million_id(0u32)?
    let w = word8(ma, mb, z, z, z, z, z, z)
    let packed: Bytes<20, 20> = pack8(w)
    let unpacked = unpack8(packed)?
    let spelled: Utf8<64, 64> = spell8(unpacked)
    let parsed = parse8(spelled)?
    let l1 = lane(parsed, 1)
    let l7 = lane(parsed, 7)
    let optHit = lane_at(parsed, 0u32)
    let optMiss = lane_at(parsed, 8u32)
    let p0 = unwrap_or(optHit, z)
    let pMiss = unwrap_or(optMiss, l7)
    let back_u32 = id_value(l1)
    let eq_raw = if parsed == w then 1u32 else 0u32 end
    let _cmp = id_value(p0) + id_value(pMiss)
    let audio = as_schema<AudioCausal1>(parsed)
    let _back = as_raw(audio)
    Ok((back_u32, id_value(pMiss), packed, spelled, eq_raw))
end

export fn check_unpack_bytes(raw: Bytes<20, 20>) -> Result<Million8<Raw>, Unit>
    unpack8(raw)
end

export fn check_parse_text(raw: Utf8<64, 64>) -> Result<Million8<Raw>, Unit>
    parse8(raw)
end

export fn extract_projections(
    audio: Million8<AudioCausal1>,
    noise: Million8<NoiseCausal1>,
    video: Seq<Million8<VideoTiles1>, 144, 144>
) -> (UInt32, UInt32, UInt32, UInt32)
    let b0 = bin_value(band_bin(audio, 0))
    let b23 = bin_value(band_bin(audio, 23))
    let rms = level_value(feature(noise, "rms"))
    let vt = level_value(tile(video, 15, 8, "motion"))
    (b0, b23, rms, vt)
end

export fn match_lit(w: Million8<Raw>) -> UInt32
    match w
        million8("<065536><999999><000000><000000><000000><000000><000000><000000>") -> 42u32
        _ -> 0u32
    end
end
`
	res, diags := frontend.Compile("m8_eval_ops.fari", []byte(src))
	if diags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("frontend.Compile failed:\n%v", diags)
	}
	prog := res.Program

	// 1. High ID (> 65535) survives without uint16 truncation.
	outHigh, err := eval.EvalFunc(prog, "high_id_ok", nil, nil)
	if err != nil {
		t.Fatalf("high_id_ok failed: %v", err)
	}
	if !outHigh.Value.IsOk || outHigh.Value.Inner == nil || outHigh.Value.Inner.UintVal != 65536 {
		t.Fatalf("high_id_ok = %v, want Ok(65536)", outHigh.Value)
	}

	// 2. Boundary checks on million_id: 999999 ok, 1000000 err, 4294967295 err.
	for _, tc := range []struct {
		v    uint32
		want bool
	}{
		{0, true},
		{65536, true},
		{999999, true},
		{1000000, false},
		{4294967295, false},
	} {
		r, err := eval.EvalFunc(prog, "reserved_id_check", []eval.Value{eval.UInt32Val(tc.v)}, nil)
		if err != nil {
			t.Fatalf("reserved_id_check(%d) failed: %v", tc.v, err)
		}
		if r.Value.BoolVal != tc.want {
			t.Fatalf("reserved_id_check(%d) = %v, want %v", tc.v, r.Value.BoolVal, tc.want)
		}
	}

	// 3. word8, lane, lane_at, pack8/unpack8, spell8/parse8 preserving high IDs and trailing zeros.
	rtOut, err := eval.EvalFunc(prog, "build_and_roundtrip", []eval.Value{eval.UInt32Val(65536), eval.UInt32Val(999999)}, nil)
	if err != nil {
		t.Fatalf("build_and_roundtrip failed: %v", err)
	}
	if !rtOut.Value.IsOk || rtOut.Value.Inner == nil {
		t.Fatalf("build_and_roundtrip returned Err: %v", rtOut.Value)
	}
	tup := rtOut.Value.Inner.Elems
	if len(tup) != 5 {
		t.Fatalf("unexpected tuple len %d", len(tup))
	}
	if tup[0].UintVal != 999999 || tup[1].UintVal != 0 || tup[4].UintVal != 1 {
		t.Fatalf("unexpected tuple values: %+v", tup)
	}
	wantWord := million8cat.Word{65536, 999999, 0, 0, 0, 0, 0, 0}
	wantPack, _ := wantWord.Pack()
	wantSpell, _ := wantWord.Spell()
	if !bytes.Equal(tup[2].BytesVal, wantPack[:]) {
		t.Fatalf("packed bytes mismatch:\n got=%x\nwant=%x", tup[2].BytesVal, wantPack[:])
	}
	if len(tup[2].BytesVal) != 20 || tup[2].BytesVal[19] != 0 {
		t.Fatalf("expected 20 bytes preserving trailing zero, got len=%d bytes=%x", len(tup[2].BytesVal), tup[2].BytesVal)
	}
	if tup[3].StrVal != wantSpell {
		t.Fatalf("spelled string = %q, want %q", tup[3].StrVal, wantSpell)
	}

	// 4. unpack8 rejects wrong length at boundary and reserved IDs >= 1000000 via Err(()).
	for _, tc := range []struct {
		name string
		raw  []byte
	}{
		{"too_short", make([]byte, 19)},
		{"too_long", make([]byte, 21)},
	} {
		if _, err := eval.EvalFunc(prog, "check_unpack_bytes", []eval.Value{eval.BytesVal(tc.raw)}, nil); err == nil {
			t.Fatalf("check_unpack_bytes(%s) expected boundary error", tc.name)
		}
	}
	badPacked := make([]byte, 20)
	// First 20-bit ID = 1000000 (0xF4240) placed in bits [159:140], i.e., top 20 bits of first 4 bytes.
	val := uint32(1000000) << 12
	binary.BigEndian.PutUint32(badPacked[:4], val)
	if out, err := eval.EvalFunc(prog, "check_unpack_bytes", []eval.Value{eval.BytesVal(badPacked)}, nil); err != nil {
		t.Fatalf("check_unpack_bytes(reserved_1000000) failed with eval err: %v", err)
	} else if out.Value.Kind != eval.ValResult || out.Value.IsOk {
		t.Fatalf("check_unpack_bytes(reserved_1000000) expected Result::Err, got %+v", out.Value)
	}

	// 5. parse8 rejects wrong lengths at boundary and malformed 64-byte text via Err(()).
	for _, tc := range []struct {
		name string
		text string
	}{
		{"short", "<000000>"},
		{"long", wantSpell + "x"},
	} {
		if _, err := eval.EvalFunc(prog, "check_parse_text", []eval.Value{eval.StringVal(tc.text)}, nil); err == nil {
			t.Fatalf("check_parse_text(%s) expected boundary error", tc.name)
		}
	}
	for _, tc := range []struct {
		name string
		text string
	}{
		{"bad_delim", "[000000]<000000><000000><000000><000000><000000><000000><000000>"},
		{"non_digit", "<00000a><000000><000000><000000><000000><000000><000000><000000>"},
		{"wrong_pos", "000000<><000000><000000><000000><000000><000000><000000><000000>"},
	} {
		out, err := eval.EvalFunc(prog, "check_parse_text", []eval.Value{eval.StringVal(tc.text)}, nil)
		if err != nil {
			t.Fatalf("check_parse_text(%s) returned eval error instead of Err(()): %v", tc.name, err)
		}
		if out.Value.Kind != eval.ValResult || out.Value.IsOk {
			t.Fatalf("check_parse_text(%s) expected Result::Err, got %+v", tc.name, out.Value)
		}
	}

	// 6. Projections: band_bin 0 and 23, feature, tile across all 144 words.
	// band 0 = lane 0 / 10000 % 100; band 23 = lane 7 % 100
	audioVal := eval.Million8Val("AudioCausal1", [8]uint32{420000, 0, 0, 0, 0, 0, 0, 998877})
	noiseVal := eval.Million8Val("NoiseCausal1", [8]uint32{123456, 1, 2, 3, 4, 5, 6, 7})
	videoElems := make([]eval.Value, 144)
	for i := range videoElems {
		videoElems[i] = eval.Million8Val("VideoTiles1", [8]uint32{0, 0, 0, 0, 0, 0, 0, uint32(i)})
	}
	videoElems[143] = eval.Million8Val("VideoTiles1", [8]uint32{1, 2, 3, 4, 5, 6, 7, 777777})
	projOut, err := eval.EvalFunc(prog, "extract_projections", []eval.Value{
		audioVal,
		noiseVal,
		eval.SeqVal(144, videoElems...),
	}, nil)
	if err != nil {
		t.Fatalf("extract_projections failed: %v", err)
	}
	pElems := projOut.Value.Elems
	if pElems[0].UintVal != 42 || pElems[1].UintVal != 77 || pElems[2].UintVal != 123456 || pElems[3].UintVal != 777777 {
		t.Fatalf("extract_projections mismatch: got (%d, %d, %d, %d)",
			pElems[0].UintVal, pElems[1].UintVal, pElems[2].UintVal, pElems[3].UintVal)
	}

	// 7. Match literal on Million8<Raw>
	matchHit, err := eval.EvalFunc(prog, "match_lit", []eval.Value{
		eval.Million8Val("Raw", [8]uint32{65536, 999999, 0, 0, 0, 0, 0, 0}),
	}, nil)
	if err != nil || matchHit.Value.UintVal != 42 {
		t.Fatalf("match_lit hit = %v err=%v, want 42", matchHit.Value, err)
	}
}

func TestMillion8EvalRejectsInvalidInputsAndTile144WithoutPanic(t *testing.T) {
	// Direct IR test checking that tile validates ALL 144 words (even unused index 0 when reading (15,8))
	// and malformed Value inputs fail closed with EvalError without panicking.
	sp := ir.Span{File: "tile_check.fari", Start: ir.Pos{Line: 1, Col: 1}, End: ir.Pos{Line: 1, Col: 10}}
	prog := ir.NewProgram("tile_check")
	prog.ABI = ir.ABI2
	prog.Functions = []ir.FuncDecl{
		{
			Name:   "read_tile",
			Export: true,
			Params: []ir.ParamDecl{{Name: "frames", Type: ir.TSeq(ir.TMillion8("VideoTiles1"), 144, 144), Span: sp}},
			Return: ir.TLevelCode(),
			Body: &ir.Expr{
				Kind:       ir.ExprMillion8Op,
				Million8Op: ir.M8Tile,
				Target:     ir.EVar("frames", ir.TSeq(ir.TMillion8("VideoTiles1"), 144, 144), sp),
				TileX:      15,
				TileY:      8,
				Field:      "motion",
				Type:       ir.TLevelCode(),
				Span:       sp,
			},
			Span: sp,
		},
		{
			Name:   "id_round",
			Export: true,
			Params: []ir.ParamDecl{{Name: "w", Type: ir.TMillion8("Raw"), Span: sp}},
			Return: ir.TMillion8("Raw"),
			Body:   ir.EVar("w", ir.TMillion8("Raw"), sp),
			Span:   sp,
		},
	}

	// Corrupt word #5 (not read by (15,8) which is word #143) -> boundary validation rejects.
	badFrames := make([]eval.Value, 144)
	for i := range badFrames {
		badFrames[i] = eval.Million8Val("VideoTiles1", [8]uint32{0, 0, 0, 0, 0, 0, 0, 0})
	}
	badFrames[5] = eval.Million8Val("VideoTiles1", [8]uint32{0, 0, 0, 1000000, 0, 0, 0, 0})
	if _, err := eval.EvalFunc(prog, "read_tile", []eval.Value{eval.SeqVal(144, badFrames...)}, nil); err == nil {
		t.Fatal("expected EvalFunc to reject corrupted word #5 out of 144 tile words")
	}

	// Wrong length 143 -> rejected.
	if _, err := eval.EvalFunc(prog, "read_tile", []eval.Value{eval.SeqVal(144, badFrames[:143]...)}, nil); err == nil {
		t.Fatal("expected EvalFunc to reject 143-word tile sequence")
	}

	// Verify JSON encode on Million8 fails closed cleanly.
	jsonProg := ir.NewProgram("m8_json_reject")
	jsonProg.ABI = ir.ABI2
	jsonProg.Functions = []ir.FuncDecl{{
		Name:   "try_json",
		Export: true,
		Params: []ir.ParamDecl{{Name: "id", Type: ir.TMillionID(), Span: sp}},
		Return: ir.TResult(ir.TUtf8(0, 256), ir.TUnit()),
		Body: &ir.Expr{
			Kind:   ir.ExprJsonOp,
			JsonOp: ir.JsonEncode,
			Target: ir.EVar("id", ir.TMillionID(), sp),
			Type:   ir.TResult(ir.TUtf8(0, 256), ir.TUnit()),
			Span:   sp,
		},
		Span: sp,
	}}
	if _, err := eval.EvalFunc(jsonProg, "try_json", []eval.Value{eval.MillionIDVal(42)}, nil); err == nil {
		t.Fatal("expected EvalFunc to reject json_encode on MillionID")
	}

	// Also verify CompareValue / EqualValue / ValidateValue do not panic on malformed zero-value Million8 Value.
	for _, malformed := range []eval.Value{
		{Kind: eval.ValMillion8},
		{Kind: eval.ValMillion8, Million8IDs: []uint32{1, 2}},
		{Kind: eval.ValMillion8, Million8Schema: "Raw", Million8IDs: []uint32{0, 0, 0, 0, 0, 0, 0, 1000000}},
		{Kind: eval.ValMillion8, Million8Schema: "NoiseCausal1", Million8IDs: make([]uint32, 8)},
	} {
		if _, err := eval.EvalFunc(prog, "id_round", []eval.Value{malformed}, nil); err == nil {
			t.Fatalf("expected EvalFunc to reject malformed Million8 input %+v", malformed)
		}
		if _, err := eval.EqualValue(malformed, eval.Million8Val("Raw", [8]uint32{})); err != nil && malformed.Million8Schema == "Raw" {
			// Must return cleanly without panic.
			_ = err
		}
		_ = malformed.String()
		_ = malformed.Clone()
		_ = malformed.ApproxBytes()
	}
}
