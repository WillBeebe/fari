package ir_test

import (
	"encoding/json"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/million8cat"
)

func requireDiagCode(t *testing.T, diags ir.DiagList, want ir.DiagCode, substr string) {
	t.Helper()
	if !diags.HasErrors() {
		t.Fatalf("expected error diagnostic %s containing %q, got no errors", want, substr)
	}
	for _, d := range diags {
		if d.Code == want && (substr == "" || strings.Contains(d.Message, substr)) {
			return
		}
	}
	t.Fatalf("expected diagnostic %s containing %q, got:\n%v", want, substr, diags)
}

func TestMillion8TypesEqualityAndSchemaInvariance(t *testing.T) {
	if ir.ABI != "fari.application/1" {
		t.Fatalf("ABI = %q, want fari.application/1", ir.ABI)
	}
	if ir.ABI2 != "fari.application/2" {
		t.Fatalf("ABI2 = %q, want fari.application/2", ir.ABI2)
	}
	if ir.TypeMillionID != "MillionID" || ir.TypeMillion8 != "Million8" || ir.TypeBandBin != "BandBin" || ir.TypeLevelCode != "LevelCode" {
		t.Fatalf("unexpected Million8 TypeKind constants")
	}

	tID := ir.TMillionID()
	tRaw := ir.TMillion8(million8cat.SchemaRaw)
	tAudio := ir.TMillion8(million8cat.SchemaAudioCausal1)
	tNoise := ir.TMillion8(million8cat.SchemaNoiseCausal1)
	tVideo := ir.TMillion8(million8cat.SchemaVideoTiles1)
	tMotion := ir.TMillion8(million8cat.SchemaMotion1)
	tStill := ir.TMillion8(million8cat.SchemaStillTiles1)
	tSpectral := ir.TMillion8(million8cat.SchemaSpectralCenteredV1)
	tPicture := ir.TMillion8(million8cat.SchemaPictureTilesV1)
	tBin := ir.TBandBin()
	tLevel := ir.TLevelCode()

	if tID.String() != "MillionID" || tAudio.String() != "Million8<AudioCausal1>" || tBin.String() != "BandBin" || tLevel.String() != "LevelCode" {
		t.Fatalf("unexpected String(): id=%q audio=%q bin=%q level=%q", tID, tAudio, tBin, tLevel)
	}
	if !ir.EqualType(tAudio, ir.TMillion8("AudioCausal1")) {
		t.Fatalf("expected identical Million8<AudioCausal1> types to be equal")
	}
	distinct := []*ir.Type{tID, tRaw, tAudio, tNoise, tVideo, tMotion, tStill, tSpectral, tPicture, tBin, tLevel, ir.TUInt32()}
	for i := range distinct {
		for j := range distinct {
			got := ir.EqualType(distinct[i], distinct[j])
			if got != (i == j) {
				t.Fatalf("EqualType(%s, %s) = %v, want %v", distinct[i], distinct[j], got, i == j)
			}
		}
	}

	prog := ir.NewProgram("m8_eq_ord")
	for _, typ := range []*ir.Type{tID, tRaw, tAudio, tNoise, tBin, tLevel} {
		if !ir.IsEq(prog, typ) {
			t.Fatalf("expected IsEq(%s) = true", typ)
		}
		if !ir.IsOrderedKey(prog, typ) {
			t.Fatalf("expected IsOrderedKey(%s) = true", typ)
		}
		if ok, reason := ir.IsSerializable(prog, typ); !ok {
			t.Fatalf("expected IsSerializable(%s) = true for checkpoints, got %s", typ, reason)
		}
		if has, _ := ir.ContainsMillion8Type(prog, typ); !has {
			t.Fatalf("expected ContainsMillion8Type(%s) = true", typ)
		}
	}

	// Schema invariance in function return, equality, cast, and as_schema.
	sp := spanAt("inv.fari", 1, 1)
	t.Run("return schema mismatch", func(t *testing.T) {
		p := ir.NewProgram("inv_ret")
		p.Functions = []ir.FuncDecl{{
			Name:   "bad",
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TMillion8(million8cat.SchemaNoiseCausal1), Span: sp}},
			Return: ir.TMillion8(million8cat.SchemaAudioCausal1),
			Body:   ir.EVar("n", ir.TMillion8(million8cat.SchemaNoiseCausal1), sp),
			Span:   sp,
		}}
		_, diags := ir.Verify(p)
		requireDiagCode(t, diags, ir.ErrType, "body type mismatch")
	})

	t.Run("equality schema mismatch", func(t *testing.T) {
		p := ir.NewProgram("inv_eq")
		p.Functions = []ir.FuncDecl{{
			Name: "bad_eq",
			Params: []ir.ParamDecl{
				{Name: "a", Type: ir.TMillion8(million8cat.SchemaAudioCausal1), Span: sp},
				{Name: "n", Type: ir.TMillion8(million8cat.SchemaNoiseCausal1), Span: sp},
			},
			Return: ir.TBool(),
			Body:   ir.EBinary(ir.OpEq, ir.EVar("a", ir.TMillion8(million8cat.SchemaAudioCausal1), sp), ir.EVar("n", ir.TMillion8(million8cat.SchemaNoiseCausal1), sp), ir.TBool(), sp),
			Span:   sp,
		}}
		_, diags := ir.Verify(p)
		requireDiagCode(t, diags, ir.ErrType, "operand mismatch")
	})

	t.Run("cast schema mismatch rejected", func(t *testing.T) {
		p := ir.NewProgram("inv_cast")
		p.Functions = []ir.FuncDecl{{
			Name:   "bad_cast",
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TMillion8(million8cat.SchemaNoiseCausal1), Span: sp}},
			Return: ir.TMillion8(million8cat.SchemaAudioCausal1),
			Body:   &ir.Expr{Kind: ir.ExprCast, Value: ir.EVar("n", ir.TMillion8(million8cat.SchemaNoiseCausal1), sp), Type: ir.TMillion8(million8cat.SchemaAudioCausal1), Span: sp},
			Span:   sp,
		}}
		_, diags := ir.Verify(p)
		requireDiagCode(t, diags, ir.ErrType, "invalid cast")
	})

	t.Run("unknown and empty schema rejected", func(t *testing.T) {
		for _, schema := range []string{"", "UnknownSchema1"} {
			p := ir.NewProgram("inv_unknown")
			p.Types = []ir.TypeDecl{{Name: "Bad", Body: ir.TMillion8(schema), Span: sp}}
			_, diags := ir.Verify(p)
			requireDiagCode(t, diags, ir.ErrType, "Million8")
		}
	})
}

func TestMillion8ConstLiteralValidation(t *testing.T) {
	sp := spanAt("lit.fari", 1, 1)

	t.Run("valid literal", func(t *testing.T) {
		p := ir.NewProgram("lit_ok")
		p.Functions = []ir.FuncDecl{{
			Name:   "zero_word",
			Export: true,
			Return: ir.TMillion8(million8cat.SchemaRaw),
			Body:   ir.EMillion8([8]uint32{0, 1, 2, 3, 4, 5, 6, 999999}, sp),
			Span:   sp,
		}}
		res, diags := ir.Verify(p)
		if diags.HasErrors() || !res.Valid {
			t.Fatalf("expected valid program, got: %v", diags)
		}
		if p.EffectiveABI() != ir.ABI2 {
			t.Fatalf("EffectiveABI = %q, want %q", p.EffectiveABI(), ir.ABI2)
		}
	})

	t.Run("wrong lane count", func(t *testing.T) {
		p := ir.NewProgram("lit_short")
		p.Functions = []ir.FuncDecl{{
			Name:   "bad",
			Return: ir.TMillion8(million8cat.SchemaRaw),
			Body:   &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstMillion8, Million8IDs: []uint32{1, 2, 3}, Span: sp},
			Span:   sp,
		}}
		_, diags := ir.Verify(p)
		requireDiagCode(t, diags, ir.ErrBound, "requires exactly 8 lane IDs")
	})

	t.Run("id out of range", func(t *testing.T) {
		p := ir.NewProgram("lit_oob")
		p.Functions = []ir.FuncDecl{{
			Name:   "bad",
			Return: ir.TMillion8(million8cat.SchemaRaw),
			Body:   ir.EMillion8([8]uint32{0, 1, 2, 1000000, 4, 5, 6, 7}, sp),
			Span:   sp,
		}}
		_, diags := ir.Verify(p)
		requireDiagCode(t, diags, ir.ErrBound, "out of range [0, 999999]")
	})

	t.Run("annotated with non-raw schema rejected", func(t *testing.T) {
		p := ir.NewProgram("lit_schema")
		e := ir.EMillion8([8]uint32{0, 1, 2, 3, 4, 5, 6, 7}, sp)
		e.Type = ir.TMillion8(million8cat.SchemaAudioCausal1)
		p.Functions = []ir.FuncDecl{{
			Name:   "bad",
			Return: ir.TMillion8(million8cat.SchemaAudioCausal1),
			Body:   e,
			Span:   sp,
		}}
		_, diags := ir.Verify(p)
		requireDiagCode(t, diags, ir.ErrType, "type annotation mismatch")
	})
}

func TestMillion8AllOpsValidAndJSONRoundTrip(t *testing.T) {
	sp := spanAt("ops.fari", 1, 1)
	p := ir.NewProgram("m8_all_ops")
	p.ABI = ir.ABI2
	p.Source = ir.NewSourceFile("ops.fari", []byte("fari 5\nexport application m8_all_ops\n"))

	p.Functions = []ir.FuncDecl{
		{
			Name:   "mk_id",
			Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TUInt32(), Span: sp}},
			Return: ir.TResult(ir.TMillionID(), ir.TUnit()),
			Body:   &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8MillionID, Args: []*ir.Expr{ir.EVar("v", ir.TUInt32(), sp)}, Type: ir.TResult(ir.TMillionID(), ir.TUnit()), Span: sp},
			Span:   sp,
		},
		{
			Name:   "unwrap_id",
			Export: true,
			Params: []ir.ParamDecl{{Name: "id", Type: ir.TMillionID(), Span: sp}},
			Return: ir.TUInt32(),
			Body:   &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8IDValue, Target: ir.EVar("id", ir.TMillionID(), sp), Type: ir.TUInt32(), Span: sp},
			Span:   sp,
		},
		{
			Name:   "build_word",
			Export: true,
			Params: []ir.ParamDecl{{Name: "id", Type: ir.TMillionID(), Span: sp}},
			Return: ir.TMillion8(million8cat.SchemaRaw),
			Body: &ir.Expr{
				Kind:       ir.ExprMillion8Op,
				Million8Op: ir.M8Word8,
				Args: []*ir.Expr{
					ir.EVar("id", ir.TMillionID(), sp), ir.EVar("id", ir.TMillionID(), sp),
					ir.EVar("id", ir.TMillionID(), sp), ir.EVar("id", ir.TMillionID(), sp),
					ir.EVar("id", ir.TMillionID(), sp), ir.EVar("id", ir.TMillionID(), sp),
					ir.EVar("id", ir.TMillionID(), sp), ir.EVar("id", ir.TMillionID(), sp),
				},
				Type: ir.TMillion8(million8cat.SchemaRaw),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "lane_ops",
			Export: true,
			Params: []ir.ParamDecl{{Name: "w", Type: ir.TMillion8(million8cat.SchemaAudioCausal1), Span: sp}, {Name: "k", Type: ir.TUInt32(), Span: sp}},
			Return: ir.TTuple(ir.TMillionID(), ir.TOption(ir.TMillionID())),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Lane, Target: ir.EVar("w", ir.TMillion8(million8cat.SchemaAudioCausal1), sp), Index: 7, Type: ir.TMillionID(), Span: sp},
					{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LaneAt, Target: ir.EVar("w", ir.TMillion8(million8cat.SchemaAudioCausal1), sp), Args: []*ir.Expr{ir.EVar("k", ir.TUInt32(), sp)}, Type: ir.TOption(ir.TMillionID()), Span: sp},
				},
				Type: ir.TTuple(ir.TMillionID(), ir.TOption(ir.TMillionID())),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "codec_ops",
			Export: true,
			Params: []ir.ParamDecl{{Name: "w", Type: ir.TMillion8(million8cat.SchemaNoiseCausal1), Span: sp}},
			Return: ir.TTuple(ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit()), ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit())),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{
						Kind:       ir.ExprMillion8Op,
						Million8Op: ir.M8Unpack8,
						Args: []*ir.Expr{
							{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Pack8, Target: ir.EVar("w", ir.TMillion8(million8cat.SchemaNoiseCausal1), sp), Type: ir.TBytes(20, 20), Span: sp},
						},
						Type: ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit()),
						Span: sp,
					},
					{
						Kind:       ir.ExprMillion8Op,
						Million8Op: ir.M8Parse8,
						Args: []*ir.Expr{
							{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Spell8, Target: ir.EVar("w", ir.TMillion8(million8cat.SchemaNoiseCausal1), sp), Type: ir.TUtf8(64, 64), Span: sp},
						},
						Type: ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit()),
						Span: sp,
					},
				},
				Type: ir.TTuple(ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit()), ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit())),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "spectral_proj",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "a", Type: ir.TMillion8(million8cat.SchemaAudioCausal1), Span: sp},
				{Name: "s", Type: ir.TMillion8(million8cat.SchemaSpectralCenteredV1), Span: sp},
			},
			Return: ir.TTuple(ir.TUInt32(), ir.TUInt32()),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{
						Kind:       ir.ExprMillion8Op,
						Million8Op: ir.M8BinValue,
						Target:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8BandBin, Target: ir.EVar("a", ir.TMillion8(million8cat.SchemaAudioCausal1), sp), Index: 0, Type: ir.TBandBin(), Span: sp},
						Type:       ir.TUInt32(),
						Span:       sp,
					},
					{
						Kind:       ir.ExprMillion8Op,
						Million8Op: ir.M8BinValue,
						Target:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8BandBin, Target: ir.EVar("s", ir.TMillion8(million8cat.SchemaSpectralCenteredV1), sp), Index: 23, Type: ir.TBandBin(), Span: sp},
						Type:       ir.TUInt32(),
						Span:       sp,
					},
				},
				Type: ir.TTuple(ir.TUInt32(), ir.TUInt32()),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "feature_and_tile_proj",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "n", Type: ir.TMillion8(million8cat.SchemaNoiseCausal1), Span: sp},
				{Name: "m", Type: ir.TMillion8(million8cat.SchemaMotion1), Span: sp},
				{Name: "v", Type: ir.TSeq(ir.TMillion8(million8cat.SchemaVideoTiles1), 144, 144), Span: sp},
				{Name: "st", Type: ir.TSeq(ir.TMillion8(million8cat.SchemaStillTiles1), 144, 144), Span: sp},
				{Name: "pic", Type: ir.TSeq(ir.TMillion8(million8cat.SchemaPictureTilesV1), 144, 144), Span: sp},
			},
			Return: ir.TTuple(ir.TUInt32(), ir.TUInt32(), ir.TUInt32(), ir.TUInt32(), ir.TUInt32()),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LevelValue, Target: &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Feature, Target: ir.EVar("n", ir.TMillion8(million8cat.SchemaNoiseCausal1), sp), Field: "rms", Type: ir.TLevelCode(), Span: sp}, Type: ir.TUInt32(), Span: sp},
					{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LevelValue, Target: &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Feature, Target: ir.EVar("m", ir.TMillion8(million8cat.SchemaMotion1), sp), Field: "mean_luma", Type: ir.TLevelCode(), Span: sp}, Type: ir.TUInt32(), Span: sp},
					{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LevelValue, Target: &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Tile, Target: ir.EVar("v", ir.TSeq(ir.TMillion8(million8cat.SchemaVideoTiles1), 144, 144), sp), TileX: 15, TileY: 8, Field: "edge", Type: ir.TLevelCode(), Span: sp}, Type: ir.TUInt32(), Span: sp},
					{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LevelValue, Target: &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Tile, Target: ir.EVar("st", ir.TSeq(ir.TMillion8(million8cat.SchemaStillTiles1), 144, 144), sp), TileX: 0, TileY: 0, Field: "shadow", Type: ir.TLevelCode(), Span: sp}, Type: ir.TUInt32(), Span: sp},
					{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LevelValue, Target: &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Tile, Target: ir.EVar("pic", ir.TSeq(ir.TMillion8(million8cat.SchemaPictureTilesV1), 144, 144), sp), TileX: 7, TileY: 4, Field: "motion", Type: ir.TLevelCode(), Span: sp}, Type: ir.TUInt32(), Span: sp},
				},
				Type: ir.TTuple(ir.TUInt32(), ir.TUInt32(), ir.TUInt32(), ir.TUInt32(), ir.TUInt32()),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "retag_via_raw",
			Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TMillion8(million8cat.SchemaAudioCausal1), Span: sp}},
			Return: ir.TMillion8(million8cat.SchemaNoiseCausal1),
			Body: &ir.Expr{
				Kind:           ir.ExprMillion8Op,
				Million8Op:     ir.M8AsSchema,
				Million8Schema: million8cat.SchemaNoiseCausal1,
				Target: &ir.Expr{
					Kind:       ir.ExprMillion8Op,
					Million8Op: ir.M8AsRaw,
					Target:     ir.EVar("a", ir.TMillion8(million8cat.SchemaAudioCausal1), sp),
					Type:       ir.TMillion8(million8cat.SchemaRaw),
					Span:       sp,
				},
				Type: ir.TMillion8(million8cat.SchemaNoiseCausal1),
				Span: sp,
			},
			Span: sp,
		},
	}

	res, diags := ir.Verify(p)
	if diags.HasErrors() || !res.Valid {
		t.Fatalf("expected valid Million8 program, got:\n%v", diags)
	}
	if p.EffectiveABI() != ir.ABI2 {
		t.Fatalf("EffectiveABI = %q, want %q", p.EffectiveABI(), ir.ABI2)
	}
	if res.Explain.ABI != ir.ABI2 || !res.Explain.Work.UsesMillion8 {
		t.Fatalf("unexpected ExplainReport Million8 metadata: ABI=%q UsesMillion8=%v", res.Explain.ABI, res.Explain.Work.UsesMillion8)
	}
	for _, wantSchema := range []string{million8cat.SchemaRaw, million8cat.SchemaAudioCausal1, million8cat.SchemaNoiseCausal1, million8cat.SchemaVideoTiles1, million8cat.SchemaMotion1, million8cat.SchemaStillTiles1, million8cat.SchemaSpectralCenteredV1, million8cat.SchemaPictureTilesV1} {
		if !slices.Contains(res.Explain.Million8Schemas, wantSchema) {
			t.Fatalf("Explain.Million8Schemas = %v, missing %q", res.Explain.Million8Schemas, wantSchema)
		}
	}

	rawJSON, err := json.Marshal(p)
	if err != nil {
		t.Fatalf("json.Marshal failed: %v", err)
	}
	var rt ir.Program
	if err := json.Unmarshal(rawJSON, &rt); err != nil {
		t.Fatalf("json.Unmarshal failed: %v", err)
	}
	res2, diags2 := ir.Verify(&rt)
	if diags2.HasErrors() || !res2.Valid {
		t.Fatalf("round-tripped program failed verify: %v", diags2)
	}
	if res.InterfaceDigest != res2.InterfaceDigest || res.PlanDigest != res2.PlanDigest {
		t.Fatalf("digest mismatch after JSON round-trip")
	}
}

func TestMillion8StaticBoundsAndTypeDiagnostics(t *testing.T) {
	sp := spanAt("bounds.fari", 1, 1)

	cases := []struct {
		name     string
		params   []ir.ParamDecl
		ret      *ir.Type
		body     *ir.Expr
		wantCode ir.DiagCode
		wantSub  string
	}{
		{
			name:     "lane negative index",
			params:   []ir.ParamDecl{{Name: "w", Type: ir.TMillion8(million8cat.SchemaRaw), Span: sp}},
			ret:      ir.TMillionID(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Lane, Target: ir.EVar("w", ir.TMillion8(million8cat.SchemaRaw), sp), Index: -1, Span: sp},
			wantCode: ir.ErrBound,
			wantSub:  "lane index -1 out of range [0, 7]",
		},
		{
			name:     "lane index 8",
			params:   []ir.ParamDecl{{Name: "w", Type: ir.TMillion8(million8cat.SchemaRaw), Span: sp}},
			ret:      ir.TMillionID(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Lane, Target: ir.EVar("w", ir.TMillion8(million8cat.SchemaRaw), sp), Index: 8, Span: sp},
			wantCode: ir.ErrBound,
			wantSub:  "lane index 8 out of range [0, 7]",
		},
		{
			name:     "lane_at non-u32 index",
			params:   []ir.ParamDecl{{Name: "w", Type: ir.TMillion8(million8cat.SchemaRaw), Span: sp}, {Name: "k", Type: ir.TUInt64(), Span: sp}},
			ret:      ir.TOption(ir.TMillionID()),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LaneAt, Target: ir.EVar("w", ir.TMillion8(million8cat.SchemaRaw), sp), Args: []*ir.Expr{ir.EVar("k", ir.TUInt64(), sp)}, Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "lane_at index must be UInt32",
		},
		{
			name:     "band_bin negative",
			params:   []ir.ParamDecl{{Name: "a", Type: ir.TMillion8(million8cat.SchemaAudioCausal1), Span: sp}},
			ret:      ir.TBandBin(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8BandBin, Target: ir.EVar("a", ir.TMillion8(million8cat.SchemaAudioCausal1), sp), Index: -1, Span: sp},
			wantCode: ir.ErrBound,
			wantSub:  "band index -1 out of range [0, 23]",
		},
		{
			name:     "band_bin 24",
			params:   []ir.ParamDecl{{Name: "a", Type: ir.TMillion8(million8cat.SchemaAudioCausal1), Span: sp}},
			ret:      ir.TBandBin(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8BandBin, Target: ir.EVar("a", ir.TMillion8(million8cat.SchemaAudioCausal1), sp), Index: 24, Span: sp},
			wantCode: ir.ErrBound,
			wantSub:  "band index 24 out of range [0, 23]",
		},
		{
			name:     "band_bin wrong schema NoiseCausal1",
			params:   []ir.ParamDecl{{Name: "n", Type: ir.TMillion8(million8cat.SchemaNoiseCausal1), Span: sp}},
			ret:      ir.TBandBin(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8BandBin, Target: ir.EVar("n", ir.TMillion8(million8cat.SchemaNoiseCausal1), sp), Index: 0, Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "24-band spectral schema",
		},
		{
			name:     "feature unknown field on NoiseCausal1",
			params:   []ir.ParamDecl{{Name: "n", Type: ir.TMillion8(million8cat.SchemaNoiseCausal1), Span: sp}},
			ret:      ir.TLevelCode(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Feature, Target: ir.EVar("n", ir.TMillion8(million8cat.SchemaNoiseCausal1), sp), Field: "mean_luma", Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "unknown feature",
		},
		{
			name:     "feature wrong schema AudioCausal1",
			params:   []ir.ParamDecl{{Name: "a", Type: ir.TMillion8(million8cat.SchemaAudioCausal1), Span: sp}},
			ret:      ir.TLevelCode(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Feature, Target: ir.EVar("a", ir.TMillion8(million8cat.SchemaAudioCausal1), sp), Field: "rms", Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "1-word feature schema",
		},
		{
			name:     "tile x out of range 16",
			params:   []ir.ParamDecl{{Name: "v", Type: ir.TSeq(ir.TMillion8(million8cat.SchemaVideoTiles1), 144, 144), Span: sp}},
			ret:      ir.TLevelCode(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Tile, Target: ir.EVar("v", ir.TSeq(ir.TMillion8(million8cat.SchemaVideoTiles1), 144, 144), sp), TileX: 16, TileY: 0, Field: "edge", Span: sp},
			wantCode: ir.ErrBound,
			wantSub:  "outside 16x9 grid",
		},
		{
			name:     "tile y out of range 9",
			params:   []ir.ParamDecl{{Name: "v", Type: ir.TSeq(ir.TMillion8(million8cat.SchemaVideoTiles1), 144, 144), Span: sp}},
			ret:      ir.TLevelCode(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Tile, Target: ir.EVar("v", ir.TSeq(ir.TMillion8(million8cat.SchemaVideoTiles1), 144, 144), sp), TileX: 0, TileY: 9, Field: "edge", Span: sp},
			wantCode: ir.ErrBound,
			wantSub:  "outside 16x9 grid",
		},
		{
			name:     "tile negative x",
			params:   []ir.ParamDecl{{Name: "v", Type: ir.TSeq(ir.TMillion8(million8cat.SchemaVideoTiles1), 144, 144), Span: sp}},
			ret:      ir.TLevelCode(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Tile, Target: ir.EVar("v", ir.TSeq(ir.TMillion8(million8cat.SchemaVideoTiles1), 144, 144), sp), TileX: -1, TileY: 0, Field: "edge", Span: sp},
			wantCode: ir.ErrBound,
			wantSub:  "outside 16x9 grid",
		},
		{
			name:     "tile seq bounds not exact 144..144",
			params:   []ir.ParamDecl{{Name: "v", Type: ir.TSeq(ir.TMillion8(million8cat.SchemaVideoTiles1), 0, 144), Span: sp}},
			ret:      ir.TLevelCode(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Tile, Target: ir.EVar("v", ir.TSeq(ir.TMillion8(million8cat.SchemaVideoTiles1), 0, 144), sp), TileX: 0, TileY: 0, Field: "edge", Span: sp},
			wantCode: ir.ErrBound,
			wantSub:  "requires exact Seq<Million8<VideoTiles1>,144,144>",
		},
		{
			name:     "tile unknown field",
			params:   []ir.ParamDecl{{Name: "v", Type: ir.TSeq(ir.TMillion8(million8cat.SchemaStillTiles1), 144, 144), Span: sp}},
			ret:      ir.TLevelCode(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Tile, Target: ir.EVar("v", ir.TSeq(ir.TMillion8(million8cat.SchemaStillTiles1), 144, 144), sp), TileX: 0, TileY: 0, Field: "rms", Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "unknown tile feature",
		},
		{
			name:     "tile wrong schema",
			params:   []ir.ParamDecl{{Name: "v", Type: ir.TSeq(ir.TMillion8(million8cat.SchemaAudioCausal1), 144, 144), Span: sp}},
			ret:      ir.TLevelCode(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Tile, Target: ir.EVar("v", ir.TSeq(ir.TMillion8(million8cat.SchemaAudioCausal1), 144, 144), sp), TileX: 0, TileY: 0, Field: "edge", Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "16x9 tile schema",
		},
		{
			name:     "unpack8 non-exact bytes",
			params:   []ir.ParamDecl{{Name: "b", Type: ir.TBytes(0, 20), Span: sp}},
			ret:      ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit()),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Unpack8, Args: []*ir.Expr{ir.EVar("b", ir.TBytes(0, 20), sp)}, Span: sp},
			wantCode: ir.ErrBound,
			wantSub:  "requires exact Bytes<20,20>",
		},
		{
			name:     "parse8 non-exact utf8",
			params:   []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 64), Span: sp}},
			ret:      ir.TResult(ir.TMillion8(million8cat.SchemaRaw), ir.TUnit()),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Parse8, Args: []*ir.Expr{ir.EVar("s", ir.TUtf8(0, 64), sp)}, Span: sp},
			wantCode: ir.ErrBound,
			wantSub:  "requires exact Utf8<64,64>",
		},
		{
			name:     "as_schema rejects non-raw source",
			params:   []ir.ParamDecl{{Name: "a", Type: ir.TMillion8(million8cat.SchemaAudioCausal1), Span: sp}},
			ret:      ir.TMillion8(million8cat.SchemaNoiseCausal1),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8AsSchema, Million8Schema: million8cat.SchemaNoiseCausal1, Target: ir.EVar("a", ir.TMillion8(million8cat.SchemaAudioCausal1), sp), Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "requires Million8<Raw>",
		},
		{
			name:     "as_schema rejects unknown target schema",
			params:   []ir.ParamDecl{{Name: "r", Type: ir.TMillion8(million8cat.SchemaRaw), Span: sp}},
			ret:      ir.TMillion8(million8cat.SchemaRaw),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8AsSchema, Million8Schema: "DoesNotExist", Target: ir.EVar("r", ir.TMillion8(million8cat.SchemaRaw), sp), Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "unknown Million8 schema",
		},
		{
			name:     "bin_value rejects LevelCode",
			params:   []ir.ParamDecl{{Name: "lv", Type: ir.TLevelCode(), Span: sp}},
			ret:      ir.TUInt32(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8BinValue, Target: ir.EVar("lv", ir.TLevelCode(), sp), Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "requires BandBin",
		},
		{
			name:     "level_value rejects BandBin",
			params:   []ir.ParamDecl{{Name: "bb", Type: ir.TBandBin(), Span: sp}},
			ret:      ir.TUInt32(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8LevelValue, Target: ir.EVar("bb", ir.TBandBin(), sp), Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "requires LevelCode",
		},
		{
			name:     "word8 wrong arity",
			params:   []ir.ParamDecl{{Name: "id", Type: ir.TMillionID(), Span: sp}},
			ret:      ir.TMillion8(million8cat.SchemaRaw),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Word8, Args: []*ir.Expr{ir.EVar("id", ir.TMillionID(), sp)}, Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "expects 8 operand(s)",
		},
		{
			name:     "stray tile coord on lane",
			params:   []ir.ParamDecl{{Name: "w", Type: ir.TMillion8(million8cat.SchemaRaw), Span: sp}},
			ret:      ir.TMillionID(),
			body:     &ir.Expr{Kind: ir.ExprMillion8Op, Million8Op: ir.M8Lane, Target: ir.EVar("w", ir.TMillion8(million8cat.SchemaRaw), sp), Index: 0, TileX: 1, Span: sp},
			wantCode: ir.ErrType,
			wantSub:  "does not accept tile coordinates",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("bounds_neg")
			p.Functions = []ir.FuncDecl{{
				Name:   "f",
				Params: tc.params,
				Return: tc.ret,
				Body:   tc.body,
				Span:   sp,
			}}
			_, diags := ir.Verify(p)
			requireDiagCode(t, diags, tc.wantCode, tc.wantSub)
		})
	}
}

func TestMillion8RejectJSONEncodeDecode(t *testing.T) {
	sp := spanAt("json_rej.fari", 1, 1)

	typesToReject := []struct {
		name  string
		decls []ir.TypeDecl
		typ   *ir.Type
	}{
		{name: "MillionID", typ: ir.TMillionID()},
		{name: "Million8<Raw>", typ: ir.TMillion8(million8cat.SchemaRaw)},
		{name: "Million8<AudioCausal1>", typ: ir.TMillion8(million8cat.SchemaAudioCausal1)},
		{name: "BandBin", typ: ir.TBandBin()},
		{name: "LevelCode", typ: ir.TLevelCode()},
		{name: "Seq<MillionID>", typ: ir.TSeq(ir.TMillionID(), 0, 8)},
		{name: "Option<BandBin>", typ: ir.TOption(ir.TBandBin())},
		{
			name: "Record with Million8",
			decls: []ir.TypeDecl{{
				Name: "FrameWrap",
				Body: ir.TRecord("", ir.FieldDecl{Name: "w", Type: ir.TMillion8(million8cat.SchemaNoiseCausal1), Span: sp}),
				Span: sp,
			}},
			typ: ir.TNamed("FrameWrap"),
		},
		{
			name: "Opaque wrapper around Million8",
			decls: []ir.TypeDecl{{
				Name:   "OpaqueWord",
				Opaque: true,
				Body:   ir.TMillion8(million8cat.SchemaAudioCausal1),
				Span:   sp,
			}},
			typ: ir.TNamed("OpaqueWord"),
		},
	}

	for _, tc := range typesToReject {
		t.Run("json_encode_"+tc.name, func(t *testing.T) {
			p := ir.NewProgram("json_enc_rej")
			p.Types = tc.decls
			p.Functions = []ir.FuncDecl{{
				Name:   "enc",
				Params: []ir.ParamDecl{{Name: "x", Type: tc.typ, Span: sp}},
				Return: ir.TResult(ir.TUtf8(0, 256), ir.TUnit()),
				Body: &ir.Expr{
					Kind:   ir.ExprJsonOp,
					JsonOp: ir.JsonEncode,
					Value:  ir.EVar("x", tc.typ, sp),
					Type:   ir.TResult(ir.TUtf8(0, 256), ir.TUnit()),
					Span:   sp,
				},
				Span: sp,
			}}
			_, diags := ir.Verify(p)
			requireDiagCode(t, diags, ir.ErrSerializable, "json_encode rejected")
		})

		t.Run("json_decode_"+tc.name, func(t *testing.T) {
			p := ir.NewProgram("json_dec_rej")
			p.Types = tc.decls
			p.Functions = []ir.FuncDecl{{
				Name:   "dec",
				Params: []ir.ParamDecl{{Name: "s", Type: ir.TUtf8(0, 256), Span: sp}},
				Return: ir.TResult(tc.typ, ir.TUnit()),
				Body: &ir.Expr{
					Kind:   ir.ExprJsonOp,
					JsonOp: ir.JsonDecode,
					Value:  ir.EVar("s", ir.TUtf8(0, 256), sp),
					Type:   ir.TResult(tc.typ, ir.TUnit()),
					Span:   sp,
				},
				Span: sp,
			}}
			_, diags := ir.Verify(p)
			requireDiagCode(t, diags, ir.ErrSerializable, "json_decode rejected")
		})
	}

	t.Run("json_object with Million8 rejected", func(t *testing.T) {
		p := ir.NewProgram("json_lit_rej")
		p.Functions = []ir.FuncDecl{{
			Name:   "mk",
			Params: []ir.ParamDecl{{Name: "w", Type: ir.TMillion8(million8cat.SchemaRaw), Span: sp}},
			Return: ir.TJsonValue(8, 32),
			Body: &ir.Expr{
				Kind:     ir.ExprJsonLit,
				JsonKind: ir.JsonObject,
				Fields:   []ir.FieldInit{{Name: "w", Value: ir.EVar("w", ir.TMillion8(million8cat.SchemaRaw), sp), Span: sp}},
				Type:     ir.TJsonValue(8, 32),
				Span:     sp,
			},
			Span: sp,
		}}
		_, diags := ir.Verify(p)
		requireDiagCode(t, diags, ir.ErrSerializable, "not permitted in JSON")
	})
}

func TestEffectiveABIAndDigestSensitivity(t *testing.T) {
	sp := spanAt("abi.fari", 1, 1)

	// Pure v1 program: EffectiveABI must be ABI ("fari.application/1") even if ABI field is ABI2.
	v1 := ir.NewProgram("pure_v1")
	v1.Functions = []ir.FuncDecl{{
		Name:   "add",
		Export: true,
		Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: sp}, {Name: "b", Type: ir.TInt64(), Span: sp}},
		Return: ir.TInt64(),
		Body:   ir.EBinary(ir.OpAdd, ir.EVar("a", ir.TInt64(), sp), ir.EVar("b", ir.TInt64(), sp), ir.TInt64(), sp),
		Span:   sp,
	}}
	if v1.EffectiveABI() != ir.ABI {
		t.Fatalf("v1.EffectiveABI() = %q, want %q", v1.EffectiveABI(), ir.ABI)
	}
	resV1, diags := ir.Verify(v1)
	if diags.HasErrors() || !resV1.Valid {
		t.Fatalf("v1 verify failed: %v", diags)
	}
	if resV1.Explain.ABI != ir.ABI || resV1.Explain.Work.UsesMillion8 || len(resV1.Explain.Million8Schemas) != 0 {
		t.Fatalf("unexpected v1 ExplainReport: %+v", resV1.Explain)
	}
	explainJSON, err := json.Marshal(resV1.Explain)
	if err != nil {
		t.Fatalf("marshal explain failed: %v", err)
	}
	if strings.Contains(string(explainJSON), "uses_million8") || strings.Contains(string(explainJSON), "million8_schemas") {
		t.Fatalf("v1 ExplainReport JSON must omit Million8 fields, got: %s", string(explainJSON))
	}
	v1MarkedABI2 := *v1
	v1MarkedABI2.ABI = ir.ABI2
	if v1MarkedABI2.EffectiveABI() != ir.ABI {
		t.Fatalf("v1 program with ABI=ABI2 must still have EffectiveABI() == ABI, got %q", v1MarkedABI2.EffectiveABI())
	}

	// Private-only Million8 op still flips EffectiveABI to ABI2.
	privM8 := ir.NewProgram("priv_m8")
	privM8.Functions = []ir.FuncDecl{{
		Name:   "helper",
		Return: ir.TUInt32(),
		Body: &ir.Expr{
			Kind:       ir.ExprMillion8Op,
			Million8Op: ir.M8IDValue,
			Target: &ir.Expr{
				Kind:       ir.ExprMillion8Op,
				Million8Op: ir.M8Lane,
				Target:     ir.EMillion8([8]uint32{1, 2, 3, 4, 5, 6, 7, 8}, sp),
				Index:      0,
				Type:       ir.TMillionID(),
				Span:       sp,
			},
			Type: ir.TUInt32(),
			Span: sp,
		},
		Span: sp,
	}}
	if privM8.EffectiveABI() != ir.ABI2 {
		t.Fatalf("privM8.EffectiveABI() = %q, want %q", privM8.EffectiveABI(), ir.ABI2)
	}
	resPriv, diags := ir.Verify(privM8)
	if diags.HasErrors() || !resPriv.Valid {
		t.Fatalf("privM8 verify failed: %v", diags)
	}
	if resPriv.Explain.ABI != ir.ABI2 || !resPriv.Explain.Work.UsesMillion8 {
		t.Fatalf("expected ABI2 explain report for privM8, got %+v", resPriv.Explain)
	}

	// Digest sensitivity: changing Million8IDs or schema changes digests.
	privM8Mut := ir.NewProgram("priv_m8")
	privM8Mut.Functions = []ir.FuncDecl{{
		Name:   "helper",
		Return: ir.TUInt32(),
		Body: &ir.Expr{
			Kind:       ir.ExprMillion8Op,
			Million8Op: ir.M8IDValue,
			Target: &ir.Expr{
				Kind:       ir.ExprMillion8Op,
				Million8Op: ir.M8Lane,
				Target:     ir.EMillion8([8]uint32{1, 2, 3, 4, 5, 6, 7, 9}, sp),
				Index:      0,
				Type:       ir.TMillionID(),
				Span:       sp,
			},
			Type: ir.TUInt32(),
			Span: sp,
		},
		Span: sp,
	}}
	if ir.ComputePlanDigest(privM8) == ir.ComputePlanDigest(privM8Mut) {
		t.Fatalf("expected different PlanDigest when Million8 literal IDs differ")
	}

	makeSchemaProg := func(schema string) *ir.Program {
		p := ir.NewProgram("schema_dig")
		p.Functions = []ir.FuncDecl{{
			Name:   "id",
			Export: true,
			Params: []ir.ParamDecl{{Name: "w", Type: ir.TMillion8(schema), Span: sp}},
			Return: ir.TMillion8(schema),
			Body:   ir.EVar("w", ir.TMillion8(schema), sp),
			Span:   sp,
		}}
		return p
	}
	if ir.ComputeInterfaceDigest(makeSchemaProg(million8cat.SchemaAudioCausal1)) == ir.ComputeInterfaceDigest(makeSchemaProg(million8cat.SchemaSpectralCenteredV1)) {
		t.Fatalf("expected distinct InterfaceDigest for distinct Million8 schemas")
	}
}

func TestMillion8IRNoForbiddenImports(t *testing.T) {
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
		f, err := parser.ParseFile(fset, filepath.Clean(ent.Name()), nil, parser.ImportsOnly)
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
