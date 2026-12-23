package frontend

import (
	goparser "go/parser"
	"go/token"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func compileMustFailWith(t *testing.T, name, src string, wantCode ir.DiagCode, wantSubstr string) {
	t.Helper()
	_, diags := Compile(name, []byte(src))
	if !diags.HasErrors() {
		t.Fatalf("Compile(%s) succeeded unexpectedly; want %s (%q)", name, wantCode, wantSubstr)
	}
	for _, d := range diags {
		if (wantCode == "" || d.Code == wantCode) && (wantSubstr == "" || strings.Contains(d.Message, wantSubstr)) {
			return
		}
	}
	t.Fatalf("Compile(%s) diagnostics did not match %s (%q):\n%s", name, wantCode, wantSubstr, formatDiags(diags))
}

func TestMillion8FrontendEndToEndAndFormatterIdempotent(t *testing.T) {
	const src = `fari 5
export application m8_showcase

export record AudioSummary
    band0: BandBin
    band23: BandBin
    rms: LevelCode
    motion_luma: LevelCode
    video_edge: LevelCode
    still_shadow: LevelCode
    pic_motion: LevelCode
end

export fn roundtrip_word(v: UInt32, idx: UInt32) -> Result<Million8<AudioCausal1>, Unit>
    let id = million_id(v)?
    let lit = million8("<000000><000001><000002><000003><000004><000005><000006><999999>")
    let l0 = lane(lit, 0)
    let l7 = lane(lit, 7)
    let opt = lane_at(lit, idx)
    let picked = unwrap_or(opt, l0)
    let w = word8(id, l0, picked, l7, id, l0, picked, l7)
    let packed: Bytes<20, 20> = pack8(w)
    let unpacked = unpack8(packed)?
    let spelled: Utf8<64, 64> = spell8(unpacked)
    let parsed = parse8(spelled)?
    let _u: UInt32 = id_value(picked)
    let audio = as_schema<AudioCausal1>(parsed)
    let back_raw = as_raw(audio)
    Ok(as_schema<AudioCausal1>(back_raw))
end

export fn project_all(
    audio: Million8<AudioCausal1>,
    spectral: Million8<SpectralCenteredV1>,
    noise: Million8<NoiseCausal1>,
    motion: Million8<Motion1>,
    video: Seq<Million8<VideoTiles1>, 144, 144>,
    still: Seq<Million8<StillTiles1>, 144, 144>,
    pic: Seq<Million8<PictureTilesV1>, 144, 144>
) -> (AudioSummary, UInt32)
    let b0 = band_bin(audio, 0)
    let b23 = band_bin(spectral, 23)
    let rms = feature(noise, "rms")
    let luma = feature(motion, "mean_luma")
    let ve = tile(video, 15, 8, "edge")
    let ss = tile(still, 0, 0, "shadow")
    let pm = tile(pic, 7, 4, "motion")
    let total = bin_value(b0) + bin_value(b23) + level_value(rms) + level_value(luma) + level_value(ve) + level_value(ss) + level_value(pm)
    let summary = AudioSummary { band0: b0, band23: b23, rms: rms, motion_luma: luma, video_edge: ve, still_shadow: ss, pic_motion: pm }
    (summary, total)
end

export fn match_raw_literal(w: Million8<Raw>) -> UInt32
    match w
        million8("<000000><000001><000002><000003><000004><000005><000006><000007>") -> 1u32
        _ -> 0u32
    end
end

export fn method_forms(a: Million8<AudioCausal1>, frames: Seq<Million8<VideoTiles1>, 144, 144>) -> UInt32
    let raw = a.as_raw()
    let n = raw.as_schema<NoiseCausal1>()
    let b = a.band_bin(12).bin_value()
    let f = n.feature("peak").level_value()
    let tv = frames.tile(3, 2, "texture").level_value()
    let lv = a.lane(2).id_value()
    b + f + tv + lv
end

export fn checkpoint_audio(a: Million8<AudioCausal1>) -> Unit ! {checkpoint}
    checkpoint(a)
end

export fn collections_and_inline_parse(id: MillionID, a: Million8<AudioCausal1>) -> (Map<MillionID, BandBin, 9>, Set<Million8<AudioCausal1>, 9>, Result<Million8<Raw>, Unit>)
    let m = map_new<MillionID, BandBin, 8>()
    let m2 = m.put(id, band_bin(a, 5))
    let s = set_new<Million8<AudioCausal1>, 8>()
    let s2 = s.add(a)
    let p = parse8("<000000><000001><000002><000003><000004><000005><000006><000007>")
    (m2, s2, p)
end
`

	res := compileMustPass(t, "m8_showcase.fari", src)
	if res.Program.ABI != ir.ABI2 {
		t.Fatalf("Program.ABI = %q, want %q", res.Program.ABI, ir.ABI2)
	}
	if res.Program.EffectiveABI() != ir.ABI2 {
		t.Fatalf("Program.EffectiveABI() = %q, want %q", res.Program.EffectiveABI(), ir.ABI2)
	}
	if res.Verify.Explain.ABI != ir.ABI2 || !res.Verify.Explain.Work.UsesMillion8 {
		t.Fatalf("unexpected ExplainReport: ABI=%q UsesMillion8=%v", res.Verify.Explain.ABI, res.Verify.Explain.Work.UsesMillion8)
	}
	assertFormatIdempotentAndDigestInvariant(t, "m8_showcase.fari", src, res)
}

func TestMillion8FrontendLiteralValidation(t *testing.T) {
	t.Run("valid literal lowers to ConstMillion8", func(t *testing.T) {
		const src = `fari 5
export application m8_lit_ok

export fn make() -> Million8<Raw>
    million8("<000000><000001><000002><000003><000004><000005><000006><999999>")
end
`
		res := compileMustPass(t, "m8_lit_ok.fari", src)
		fn := res.Program.LookupFunc("make")
		if fn == nil || fn.Body == nil || fn.Body.Kind != ir.ExprConst || fn.Body.ConstKind != ir.ConstMillion8 {
			t.Fatalf("expected ConstMillion8 body, got %+v", fn)
		}
		want := []uint32{0, 1, 2, 3, 4, 5, 6, 999999}
		if len(fn.Body.Million8IDs) != len(want) {
			t.Fatalf("Million8IDs = %v, want %v", fn.Body.Million8IDs, want)
		}
		for i := range want {
			if fn.Body.Million8IDs[i] != want[i] {
				t.Fatalf("Million8IDs[%d] = %d, want %d", i, fn.Body.Million8IDs[i], want[i])
			}
		}
	})

	badCases := []struct {
		name     string
		expr     string
		wantCode ir.DiagCode
		wantSub  string
	}{
		{
			name:     "too short",
			expr:     `million8("<000000>")`,
			wantCode: ir.ErrBound,
			wantSub:  "invalid million8 literal",
		},
		{
			name:     "non-digit",
			expr:     `million8("<00000a><000001><000002><000003><000004><000005><000006><000007>")`,
			wantCode: ir.ErrBound,
			wantSub:  "invalid million8 literal",
		},
		{
			name:     "bad delimiter",
			expr:     `million8("[000000]<000001><000002><000003><000004><000005><000006><000007>")`,
			wantCode: ir.ErrBound,
			wantSub:  "invalid million8 literal",
		},
		{
			name:     "non-literal variable",
			expr:     `million8(s)`,
			wantCode: ir.ErrType,
			wantSub:  "compile-time string literal",
		},
	}

	for _, tc := range badCases {
		t.Run(tc.name, func(t *testing.T) {
			src := "fari 5\nexport application m8_bad_lit\n\nexport fn bad(s: Utf8<64, 64>) -> Million8<Raw>\n    " + tc.expr + "\nend\n"
			compileMustFailWith(t, tc.name, src, tc.wantCode, tc.wantSub)
		})
	}
}

func TestMillion8FrontendSchemaInvariance(t *testing.T) {
	cases := []struct {
		name    string
		src     string
		wantSub string
	}{
		{
			name: "NoiseCausal1 != AudioCausal1 return",
			src: `fari 5
export application inv_1

export fn wrong(n: Million8<NoiseCausal1>) -> Million8<AudioCausal1>
    n
end
`,
			wantSub: "body type mismatch",
		},
		{
			name: "NoiseCausal1 != AudioCausal1 equality",
			src: `fari 5
export application inv_2

export fn wrong(n: Million8<NoiseCausal1>, a: Million8<AudioCausal1>) -> Bool
    n == a
end
`,
			wantSub: "operand mismatch",
		},
		{
			name: "direct as_schema without as_raw rejected",
			src: `fari 5
export application inv_3

export fn wrong(a: Million8<AudioCausal1>) -> Million8<NoiseCausal1>
    as_schema<NoiseCausal1>(a)
end
`,
			wantSub: "requires Million8<Raw>",
		},
		{
			name: "band_bin rejects NoiseCausal1",
			src: `fari 5
export application inv_4

export fn wrong(n: Million8<NoiseCausal1>) -> BandBin
    band_bin(n, 0)
end
`,
			wantSub: "24-band spectral schema",
		},
		{
			name: "unknown Million8 schema rejected",
			src: `fari 5
export application inv_5

export fn wrong(x: Million8<NotARealSchema>) -> Million8<Raw>
    as_raw(x)
end
`,
			wantSub: "unknown Million8 schema",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			compileMustFailWith(t, tc.name, tc.src, ir.ErrType, tc.wantSub)
		})
	}
}

func TestMillion8FrontendStaticBoundsDiagnostics(t *testing.T) {
	cases := []struct {
		name     string
		src      string
		wantCode ir.DiagCode
		wantSub  string
	}{
		{
			name: "lane out of bounds 8",
			src: `fari 5
export application b_lane_hi
export fn f(w: Million8<Raw>) -> MillionID
    lane(w, 8)
end
`,
			wantCode: ir.ErrBound,
			wantSub:  "lane index 8 out of range",
		},
		{
			name: "lane negative -1",
			src: `fari 5
export application b_lane_neg
export fn f(w: Million8<Raw>) -> MillionID
    lane(w, -1)
end
`,
			wantCode: ir.ErrBound,
			wantSub:  "lane index -1 out of range",
		},
		{
			name: "lane non-constant index",
			src: `fari 5
export application b_lane_dyn
export fn f(w: Million8<Raw>, k: UInt32) -> MillionID
    lane(w, k)
end
`,
			wantCode: ir.ErrType,
			wantSub:  "compile-time constant integer literal",
		},
		{
			name: "band_bin out of bounds 24",
			src: `fari 5
export application b_band_hi
export fn f(a: Million8<AudioCausal1>) -> BandBin
    band_bin(a, 24)
end
`,
			wantCode: ir.ErrBound,
			wantSub:  "band index 24 out of range",
		},
		{
			name: "band_bin negative -1",
			src: `fari 5
export application b_band_neg
export fn f(a: Million8<AudioCausal1>) -> BandBin
    band_bin(a, -1)
end
`,
			wantCode: ir.ErrBound,
			wantSub:  "band index -1 out of range",
		},
		{
			name: "feature unknown field",
			src: `fari 5
export application b_feat_bad
export fn f(n: Million8<NoiseCausal1>) -> LevelCode
    feature(n, "nonexistent")
end
`,
			wantCode: ir.ErrType,
			wantSub:  "unknown feature",
		},
		{
			name: "feature non-literal field",
			src: `fari 5
export application b_feat_dyn
export fn f(n: Million8<NoiseCausal1>, fld: Utf8<16>) -> LevelCode
    feature(n, fld)
end
`,
			wantCode: ir.ErrType,
			wantSub:  "compile-time string literal",
		},
		{
			name: "tile x out of bounds 16",
			src: `fari 5
export application b_tile_x
export fn f(v: Seq<Million8<VideoTiles1>, 144, 144>) -> LevelCode
    tile(v, 16, 0, "edge")
end
`,
			wantCode: ir.ErrBound,
			wantSub:  "outside 16x9 grid",
		},
		{
			name: "tile y out of bounds 9",
			src: `fari 5
export application b_tile_y
export fn f(v: Seq<Million8<StillTiles1>, 144, 144>) -> LevelCode
    tile(v, 0, 9, "edge")
end
`,
			wantCode: ir.ErrBound,
			wantSub:  "outside 16x9 grid",
		},
		{
			name: "tile seq bounds not exact 144..144",
			src: `fari 5
export application b_tile_seq
export fn f(v: Seq<Million8<VideoTiles1>, 0, 144>) -> LevelCode
    tile(v, 0, 0, "edge")
end
`,
			wantCode: ir.ErrBound,
			wantSub:  "requires exact Seq<Million8<VideoTiles1>,144,144>",
		},
		{
			name: "unpack8 non-exact bytes",
			src: `fari 5
export application b_unpack
export fn f(b: Bytes<0, 20>) -> Result<Million8<Raw>, Unit>
    unpack8(b)
end
`,
			wantCode: ir.ErrBound,
			wantSub:  "requires exact Bytes<20,20>",
		},
		{
			name: "parse8 non-exact utf8",
			src: `fari 5
export application b_parse
export fn f(s: Utf8<0, 64>) -> Result<Million8<Raw>, Unit>
    parse8(s)
end
`,
			wantCode: ir.ErrBound,
			wantSub:  "requires exact Utf8<64,64>",
		},
		{
			name: "parse8 short inline string literal",
			src: `fari 5
export application b_parse_lit
export fn f() -> Result<Million8<Raw>, Unit>
    parse8("short")
end
`,
			wantCode: ir.ErrBound,
			wantSub:  "below min bound 64",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			compileMustFailWith(t, tc.name, tc.src, tc.wantCode, tc.wantSub)
		})
	}
}

func TestMillion8FrontendRejectsJSONEncodeDecode(t *testing.T) {
	cases := []struct {
		name string
		src  string
		sub  string
	}{
		{
			name: "json_encode MillionID",
			src: `fari 5
export application je_id
export fn f(x: MillionID) -> Result<Utf8<256>, Unit>
    json_encode(x)
end
`,
			sub: "json_encode rejected",
		},
		{
			name: "json_encode Million8<Raw>",
			src: `fari 5
export application je_w
export fn f(x: Million8<Raw>) -> Result<Utf8<256>, Unit>
    json_encode(x)
end
`,
			sub: "json_encode rejected",
		},
		{
			name: "json_encode BandBin",
			src: `fari 5
export application je_bb
export fn f(x: BandBin) -> Result<Utf8<256>, Unit>
    json_encode(x)
end
`,
			sub: "json_encode rejected",
		},
		{
			name: "json_encode LevelCode",
			src: `fari 5
export application je_lc
export fn f(x: LevelCode) -> Result<Utf8<256>, Unit>
    json_encode(x)
end
`,
			sub: "json_encode rejected",
		},
		{
			name: "json_encode Record wrapping Million8",
			src: `fari 5
export application je_rec
record Wrap
    w: Million8<AudioCausal1>
end
export fn f(x: Wrap) -> Result<Utf8<256>, Unit>
    json_encode(x)
end
`,
			sub: "json_encode rejected",
		},
		{
			name: "json_decode Million8<Raw>",
			src: `fari 5
export application jd_w
export fn f(s: Utf8<256>) -> Result<Million8<Raw>, Unit>
    json_decode<Million8<Raw>>(s)
end
`,
			sub: "json_decode rejected",
		},
		{
			name: "json_decode MillionID",
			src: `fari 5
export application jd_id
export fn f(s: Utf8<256>) -> Result<MillionID, Unit>
    json_decode<MillionID>(s)
end
`,
			sub: "json_decode rejected",
		},
		{
			name: "json_decode BandBin",
			src: `fari 5
export application jd_bb
export fn f(s: Utf8<256>) -> Result<BandBin, Unit>
    json_decode<BandBin>(s)
end
`,
			sub: "json_decode rejected",
		},
		{
			name: "json_decode LevelCode",
			src: `fari 5
export application jd_lc
export fn f(s: Utf8<256>) -> Result<LevelCode, Unit>
    json_decode<LevelCode>(s)
end
`,
			sub: "json_decode rejected",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			compileMustFailWith(t, tc.name, tc.src, ir.ErrSerializable, tc.sub)
		})
	}
}

func TestMillion8FrontendShadowingUserFunctionsPreservesV1(t *testing.T) {
	const src = `fari 5
export application shadow_v1

fn million8(x: Int64) -> Int64
    x + 1
end

fn million_id(x: Int64) -> Int64
    x + 2
end

fn id_value(x: Int64) -> Int64
    x + 3
end

fn word8(x: Int64) -> Int64
    x + 4
end

fn lane(x: Int64) -> Int64
    x + 5
end

fn lane_at(x: Int64) -> Int64
    x + 6
end

fn pack8(x: Int64) -> Int64
    x + 7
end

fn unpack8(x: Int64) -> Int64
    x + 8
end

fn parse8(x: Int64) -> Int64
    x + 9
end

fn spell8(x: Int64) -> Int64
    x + 10
end

fn band_bin(x: Int64) -> Int64
    x + 11
end

fn bin_value(x: Int64) -> Int64
    x + 12
end

fn feature(x: Int64) -> Int64
    x + 13
end

fn level_value(x: Int64) -> Int64
    x + 14
end

fn tile(x: Int64) -> Int64
    x + 15
end

fn as_raw(x: Int64) -> Int64
    x + 16
end

fn as_schema(x: Int64) -> Int64
    x + 17
end

export fn run_all(x: Int64) -> Int64
    let a = million8(x) + million_id(x) + id_value(x) + word8(x)
    let b = lane(x) + lane_at(x) + pack8(x) + unpack8(x) + parse8(x) + spell8(x)
    let c = band_bin(x) + bin_value(x) + feature(x) + level_value(x) + tile(x)
    let d = as_raw(x) + as_schema(x)
    a + b + c + d
end

export fn local_shadow(x: Int64) -> Int64
    let lane = fn (v: Int64) -> Int64 => v + 100
    lane(x)
end
`
	res := compileMustPass(t, "shadow_v1.fari", src)
	if res.Program.ABI != ir.ABI {
		t.Fatalf("shadowed v1 Program.ABI = %q, want %q", res.Program.ABI, ir.ABI)
	}
	if res.Program.EffectiveABI() != ir.ABI {
		t.Fatalf("shadowed v1 EffectiveABI() = %q, want %q", res.Program.EffectiveABI(), ir.ABI)
	}
	runAll := res.Program.LookupFunc("run_all")
	ir.WalkExpr(runAll.Body, func(e *ir.Expr) bool {
		if e.Kind == ir.ExprMillion8Op || e.ConstKind == ir.ConstMillion8 {
			t.Fatalf("shadowed user function unexpectedly lowered to Million8 node: %+v", e)
		}
		return true
	})
	assertFormatIdempotentAndDigestInvariant(t, "shadow_v1.fari", src, res)
}

func TestMillion8FrontendEffectiveABIIffUsed(t *testing.T) {
	v1Src := `fari 5
export application plain_v1

export fn inc(x: UInt32) -> UInt32
    x + 1u32
end
`
	res1 := compileMustPass(t, "plain_v1.fari", v1Src)
	if res1.Program.ABI != ir.ABI || res1.Program.EffectiveABI() != ir.ABI {
		t.Fatalf("plain_v1 ABI=%q EffectiveABI=%q, want %q", res1.Program.ABI, res1.Program.EffectiveABI(), ir.ABI)
	}

	v2Cases := []struct {
		name string
		src  string
	}{
		{
			name: "MillionID only",
			src:  "fari 5\nexport application m8_id\nexport fn f(x: MillionID) -> MillionID\n    x\nend\n",
		},
		{
			name: "BandBin only",
			src:  "fari 5\nexport application m8_bb\nexport fn f(x: BandBin) -> BandBin\n    x\nend\n",
		},
		{
			name: "LevelCode only",
			src:  "fari 5\nexport application m8_lc\nexport fn f(x: LevelCode) -> LevelCode\n    x\nend\n",
		},
		{
			name: "Million8<Raw> only",
			src:  "fari 5\nexport application m8_w\nexport fn f(x: Million8<Raw>) -> Million8<Raw>\n    x\nend\n",
		},
		{
			name: "million8 literal in private helper",
			src: `fari 5
export application m8_priv
fn h() -> UInt32
    let w = million8("<000000><000001><000002><000003><000004><000005><000006><000007>")
    id_value(lane(w, 0))
end
export fn f() -> UInt32
    h()
end
`,
		},
	}
	for _, tc := range v2Cases {
		t.Run(tc.name, func(t *testing.T) {
			res := compileMustPass(t, tc.name+".fari", tc.src)
			if res.Program.ABI != ir.ABI2 || res.Program.EffectiveABI() != ir.ABI2 {
				t.Fatalf("%s ABI=%q EffectiveABI=%q, want %q", tc.name, res.Program.ABI, res.Program.EffectiveABI(), ir.ABI2)
			}
			assertFormatIdempotentAndDigestInvariant(t, tc.name+".fari", tc.src, res)
		})
	}
}

func TestMillion8FrontendNoForbiddenImports(t *testing.T) {
	forbidden := []string{"cogitamus", "nectere", "nex", "spectral", "picture"}
	entries, err := os.ReadDir(".")
	if err != nil {
		t.Fatalf("ReadDir failed: %v", err)
	}
	fset := token.NewFileSet()
	for _, ent := range entries {
		if ent.IsDir() || !strings.HasSuffix(ent.Name(), ".go") {
			continue
		}
		f, err := goparser.ParseFile(fset, filepath.Clean(ent.Name()), nil, goparser.ImportsOnly)
		if err != nil {
			t.Fatalf("ParseFile(%s) failed: %v", ent.Name(), err)
		}
		for _, imp := range f.Imports {
			path := strings.Trim(imp.Path.Value, `"`)
			for _, bad := range forbidden {
				for _, seg := range strings.Split(path, "/") {
					if seg == bad {
						t.Fatalf("%s imports forbidden package %q", ent.Name(), path)
					}
				}
			}
		}
	}
}
