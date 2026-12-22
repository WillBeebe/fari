package eval_test

import (
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func buildJsonCodecEvalProgram() *ir.Program {
	sp := testSpan("json_roundtrip.fari", 1, 1)
	p := ir.NewProgram("json_roundtrip_eval")
	p.Profile.AllowFloat64 = false

	itemChoice := ir.TChoice("",
		ir.VariantDecl{Name: "Ping", Tag: 1, Span: sp},
		ir.VariantDecl{Name: "Metric", Tag: 2, Fields: []ir.FieldDecl{
			{Name: "zeta", Type: ir.TInt64(), Span: sp},
			{Name: "alpha", Type: ir.TUtf8(0, 64), Span: sp},
		}, Span: sp},
		ir.VariantDecl{Name: "Labeled", Tag: 3, Fields: []ir.FieldDecl{
			{Name: "tag", Type: ir.TUtf8(1, 32), Span: sp},
			{Name: "code", Type: ir.TUInt64(), Span: sp},
		}, Span: sp},
	)
	envelopeRec := ir.TRecord("",
		ir.FieldDecl{Name: "z_id", Type: ir.TUtf8(1, 32), JsonName: "doc_id", Span: sp},
		ir.FieldDecl{Name: "signed_min", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "signed_max", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "big_u64", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "over_f53", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "payload", Type: ir.TBytes(0, 32), Span: sp},
		ir.FieldDecl{Name: "amount", Type: ir.TFixed(2, 12, ir.RoundHalfEven), Span: sp},
		ir.FieldDecl{Name: "opt_msg", Type: ir.TOption(ir.TUtf8(0, 32)), OmitIfMissing: true, Span: sp},
		ir.FieldDecl{Name: "opt_num", Type: ir.TOption(ir.TInt64()), Span: sp},
		ir.FieldDecl{Name: "outcome", Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 32)), Span: sp},
		ir.FieldDecl{Name: "note", Type: ir.TJsonPresence(ir.TUtf8(0, 32)), Span: sp},
		ir.FieldDecl{Name: "event", Type: ir.TNamed("Event"), Span: sp},
		ir.FieldDecl{Name: "pair", Type: ir.TTuple(ir.TUnit(), ir.TBool()), Span: sp},
		ir.FieldDecl{Name: "tags", Type: ir.TSeq(ir.TUtf8(0, 16), 0, 8), Span: sp},
		ir.FieldDecl{Name: "meta", Type: ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 8), Span: sp},
	)
	p.Types = []ir.TypeDecl{
		{Name: "Event", Export: true, Body: itemChoice, Span: sp},
		{Name: "Envelope", Export: true, Body: envelopeRec, Span: sp},
	}

	resIntStr := ir.TResult(ir.TInt64(), ir.TUtf8(0, 32))
	p.Functions = []ir.FuncDecl{
		{
			Name: "encode_envelope", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TNamed("Envelope"), Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 2048), ir.TUtf8(0, 128)),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", ir.TNamed("Envelope"), sp),
				Type:   ir.TResult(ir.TUtf8(0, 2048), ir.TUtf8(0, 128)),
				Span:   sp,
			},
			Span: sp,
		},
		{
			Name: "decode_envelope", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 2048), Span: sp}},
			Return: ir.TResult(ir.TNamed("Envelope"), ir.TUtf8(0, 128)),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 2048), sp),
				Type:   ir.TResult(ir.TNamed("Envelope"), ir.TUtf8(0, 128)),
				Span:   sp,
			},
			Span: sp,
		},
		{
			Name: "encode_result", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: resIntStr, Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 256), ir.TUtf8(0, 128)),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", resIntStr, sp),
				Type:   ir.TResult(ir.TUtf8(0, 256), ir.TUtf8(0, 128)),
				Span:   sp,
			},
			Span: sp,
		},
		{
			Name: "decode_result", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: sp}},
			Return: ir.TResult(resIntStr, ir.TUtf8(0, 128)),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 256), sp),
				Type:   ir.TResult(resIntStr, ir.TUtf8(0, 128)),
				Span:   sp,
			},
			Span: sp,
		},
		{
			Name: "encode_event", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TNamed("Event"), Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 256), ir.TUtf8(0, 128)),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", ir.TNamed("Event"), sp),
				Type:   ir.TResult(ir.TUtf8(0, 256), ir.TUtf8(0, 128)),
				Span:   sp,
			},
			Span: sp,
		},
		{
			Name: "decode_event", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: sp}},
			Return: ir.TResult(ir.TNamed("Event"), ir.TUtf8(0, 128)),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 256), sp),
				Type:   ir.TResult(ir.TNamed("Event"), ir.TUtf8(0, 128)),
				Span:   sp,
			},
			Span: sp,
		},
	}
	return p
}

func assertEvalEqual(t *testing.T, got, want eval.Value) {
	t.Helper()
	eq, err := eval.EqualValue(got, want)
	if err != nil {
		t.Fatalf("EqualValue error: %v (got=%+v want=%+v)", err, got, want)
	}
	if !eq {
		t.Fatalf("value mismatch:\n got: %+v\nwant: %+v", got, want)
	}
}

func TestEvalJsonResultRoundtripAndRejection(t *testing.T) {
	p := buildJsonCodecEvalProgram()
	if vr, diags := ir.Verify(p); !vr.Valid || diags.HasErrors() {
		t.Fatalf("IR verify failed: %v", diags)
	}

	// Positive: Ok and Err roundtrip symmetrically.
	for _, tc := range []struct {
		name string
		in   eval.Value
		want string
	}{
		{name: "ok_over_f53", in: eval.ResultOk(eval.Int64Val(9007199254740993)), want: `{"ok":9007199254740993}`},
		{name: "ok_int64_min", in: eval.ResultOk(eval.Int64Val(math.MinInt64)), want: `{"ok":-9223372036854775808}`},
		{name: "err_string", in: eval.ResultErr(eval.StringVal("boom<&>")), want: `{"err":"boom<&>"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			enc, err := eval.EvalFunc(p, "encode_result", []eval.Value{tc.in}, nil)
			if err != nil {
				t.Fatalf("encode_result eval error: %v", err)
			}
			if !enc.Value.IsOk || enc.Value.Inner.StrVal != tc.want {
				t.Fatalf("encode_result got %+v, want Ok(%q)", enc.Value, tc.want)
			}
			dec, err := eval.EvalFunc(p, "decode_result", []eval.Value{eval.StringVal(tc.want)}, nil)
			if err != nil {
				t.Fatalf("decode_result eval error: %v", err)
			}
			if !dec.Value.IsOk {
				t.Fatalf("decode_result returned Err: %+v", dec.Value.Inner)
			}
			assertEvalEqual(t, *dec.Value.Inner, tc.in)
		})
	}

	// Negative: reject empty, ambiguous, multi-key, wrong-key, non-object, and wrong-typed Result objects.
	badInputs := []string{
		`{}`,
		`{"ok":1,"err":"x"}`,
		`{"ok":1,"extra":2}`,
		`{"err":"x","extra":2}`,
		`{"other":1}`,
		`null`,
		`123`,
		`{"ok":"not_an_int"}`,
		`{"ok":1.5}`,
		`{"ok":1,"ok":2}`,
		`{"ok":1} trailing`,
	}
	for _, raw := range badInputs {
		dec, err := eval.EvalFunc(p, "decode_result", []eval.Value{eval.StringVal(raw)}, nil)
		if err != nil {
			t.Fatalf("decode_result(%q) unexpected eval error: %v", raw, err)
		}
		if dec.Value.IsOk {
			t.Fatalf("decode_result(%q) unexpectedly succeeded: %+v", raw, *dec.Value.Inner)
		}
	}
}

func TestEvalJsonChoiceTagSemanticsAndFullEnvelopeRoundtrip(t *testing.T) {
	p := buildJsonCodecEvalProgram()
	if vr, diags := ir.Verify(p); !vr.Valid || diags.HasErrors() {
		t.Fatalf("IR verify failed: %v", diags)
	}

	// Choice with legitimate declared payload field named "tag" roundtrips without ambiguity.
	labeled := eval.ChoiceVal("Event", "Labeled", 3,
		eval.NamedValue{Name: "tag", Value: eval.StringVal("urgent")},
		eval.NamedValue{Name: "code", Value: eval.UInt64Val(math.MaxUint64)},
	)
	encLab, err := eval.EvalFunc(p, "encode_event", []eval.Value{labeled}, nil)
	if err != nil || !encLab.Value.IsOk {
		t.Fatalf("encode_event(Labeled) failed: %v %+v", err, encLab.Value)
	}
	wantLab := `{"code":18446744073709551615,"tag":"urgent","variant":"Labeled"}`
	if encLab.Value.Inner.StrVal != wantLab {
		t.Fatalf("encode_event(Labeled) = %q, want %q", encLab.Value.Inner.StrVal, wantLab)
	}
	decLab, err := eval.EvalFunc(p, "decode_event", []eval.Value{eval.StringVal(wantLab)}, nil)
	if err != nil || !decLab.Value.IsOk {
		t.Fatalf("decode_event(Labeled) failed: err=%v dec=%+v", err, decLab.Value)
	}
	assertEvalEqual(t, *decLab.Value.Inner, labeled)

	// Negative Choice cases: tag alias without variant, undeclared tag alongside variant, unknown variant.
	for _, bad := range []string{
		`{"tag":"Ping"}`,
		`{"tag":"Metric","alpha":"a","zeta":1}`,
		`{"variant":"Ping","tag":"Ping"}`,
		`{"variant":"Metric","alpha":"a","zeta":1,"tag":"Metric"}`,
		`{"variant":"Unknown"}`,
		`{"variant":"Metric","alpha":"a"}`,
	} {
		dec, err := eval.EvalFunc(p, "decode_event", []eval.Value{eval.StringVal(bad)}, nil)
		if err != nil {
			t.Fatalf("decode_event(%q) unexpected eval error: %v", bad, err)
		}
		if dec.Value.IsOk {
			t.Fatalf("decode_event(%q) unexpectedly succeeded: %+v", bad, *dec.Value.Inner)
		}
	}

	// Full nested Envelope canonical encode + roundtrip decode.
	metaMap := eval.Value{
		Kind: eval.ValMap,
		Cap:  8,
		Entries: []eval.MapEntry{
			{Key: eval.StringVal("a"), Value: eval.Int64Val(1)},
			{Key: eval.StringVal("z"), Value: eval.Int64Val(-9223372036854775808)},
		},
	}
	envVal := eval.RecordVal("Envelope",
		eval.NamedValue{Name: "z_id", Value: eval.StringVal("env-1")},
		eval.NamedValue{Name: "signed_min", Value: eval.Int64Val(math.MinInt64)},
		eval.NamedValue{Name: "signed_max", Value: eval.Int64Val(math.MaxInt64)},
		eval.NamedValue{Name: "big_u64", Value: eval.UInt64Val(math.MaxUint64)},
		eval.NamedValue{Name: "over_f53", Value: eval.Int64Val(9007199254740993)},
		eval.NamedValue{Name: "payload", Value: eval.BytesVal([]byte{0xde, 0xad, 0x00, 0xfe})},
		eval.NamedValue{Name: "amount", Value: eval.FixedVal(-5, 2, 12, ir.RoundHalfEven)},
		eval.NamedValue{Name: "opt_msg", Value: eval.OptionNone()},
		eval.NamedValue{Name: "opt_num", Value: eval.OptionNone()},
		eval.NamedValue{Name: "outcome", Value: eval.ResultOk(eval.Int64Val(42))},
		eval.NamedValue{Name: "note", Value: eval.JsonPresenceMissing()},
		eval.NamedValue{Name: "event", Value: eval.ChoiceVal("Event", "Metric", 2,
			eval.NamedValue{Name: "zeta", Value: eval.Int64Val(7)},
			eval.NamedValue{Name: "alpha", Value: eval.StringVal("<ok>&")},
		)},
		eval.NamedValue{Name: "pair", Value: eval.TupleVal(eval.UnitVal(), eval.BoolVal(true))},
		eval.NamedValue{Name: "tags", Value: eval.SeqVal(8, eval.StringVal("x"), eval.StringVal("y"))},
		eval.NamedValue{Name: "meta", Value: metaMap},
	)
	encEnv, err := eval.EvalFunc(p, "encode_envelope", []eval.Value{envVal}, nil)
	if err != nil || !encEnv.Value.IsOk {
		t.Fatalf("encode_envelope failed: err=%v res=%+v", err, encEnv.Value)
	}
	wantEnv := `{"amount":-0.05,"big_u64":18446744073709551615,"doc_id":"env-1","event":{"alpha":"<ok>&","variant":"Metric","zeta":7},"meta":{"a":1,"z":-9223372036854775808},"opt_num":null,"outcome":{"ok":42},"over_f53":9007199254740993,"pair":[null,true],"payload":"dead00fe","signed_max":9223372036854775807,"signed_min":-9223372036854775808,"tags":["x","y"]}`
	if encEnv.Value.Inner.StrVal != wantEnv {
		t.Fatalf("encode_envelope:\n got: %s\nwant: %s", encEnv.Value.Inner.StrVal, wantEnv)
	}
	decEnv, err := eval.EvalFunc(p, "decode_envelope", []eval.Value{eval.StringVal(wantEnv)}, nil)
	if err != nil || !decEnv.Value.IsOk {
		t.Fatalf("decode_envelope failed: err=%v res=%+v", err, decEnv.Value)
	}
	assertEvalEqual(t, *decEnv.Value.Inner, envVal)

	// Gen-2 parity checks: trailing RFC 8259 whitespace accepted; trailing token rejected.
	decWS, err := eval.EvalFunc(p, "decode_envelope", []eval.Value{eval.StringVal(wantEnv + " \t\r\n")}, nil)
	if err != nil || !decWS.Value.IsOk {
		t.Fatalf("decode_envelope with trailing whitespace failed: err=%v res=%+v", err, decWS.Value)
	}
	assertEvalEqual(t, *decWS.Value.Inner, envVal)

	// Direct ValidateValue check for Utf8<0,0> and Bytes<0,0> bounds parity.
	if _, err := eval.ValidateValue(p, ir.TUtf8(0, 0), eval.StringVal("a"), "u0", testSpan("u0.fari", 1, 1)); err == nil {
		t.Fatal("expected Utf8<0,0> to reject non-empty string")
	}
	if _, err := eval.ValidateValue(p, ir.TBytes(0, 0), eval.BytesVal([]byte{0xaa}), "b0", testSpan("b0.fari", 1, 1)); err == nil {
		t.Fatal("expected Bytes<0,0> to reject non-empty bytes")
	}
}

func TestEvalJsonGen2ParityEdgeCases(t *testing.T) {
	sp := testSpan("json_gen2_eval.fari", 1, 1)
	p := ir.NewProgram("json_gen2_eval")
	p.Profile.AllowFloat64 = true
	fpAllow := ir.DefaultFloat64Policy()
	fpAllow.NaN = ir.NaNAllow
	fpAllow.Inf = ir.InfAllow
	fAllow := ir.TFloat64(fpAllow)
	jvT := ir.TJsonValue(4, 16)
	errStr := ir.TUtf8(0, 128)
	mapPresT := ir.TMap(ir.TUtf8(1, 16), ir.TJsonPresence(ir.TInt64()), 8)
	mapBytesKeyT := ir.TMap(ir.TBytes(1, 8), ir.TInt64(), 8)
	p.Functions = []ir.FuncDecl{
		{
			Name: "dec_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 1024), Span: sp}},
			Return: ir.TResult(jvT, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 1024), sp),
				Type:   ir.TResult(jvT, errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "make_json_num", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: fAllow, Span: sp}},
			Return: jvT,
			Body: &ir.Expr{
				Kind: ir.ExprJsonLit, JsonKind: ir.JsonNumber,
				Value: ir.EVar("v", fAllow, sp),
				Type:  jvT, Span: sp,
			},
			Span: sp,
		},
		{
			Name: "enc_map_pres", Export: true,
			Params: []ir.ParamDecl{{Name: "m", Type: mapPresT, Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("m", mapPresT, sp),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "enc_json_obj_missing", Export: true,
			Params: []ir.ParamDecl{{Name: "p", Type: ir.TJsonPresence(ir.TInt64()), Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: &ir.Expr{
					Kind: ir.ExprJsonLit, JsonKind: ir.JsonObject,
					Fields: []ir.FieldInit{
						{Name: "a", Value: ir.EVar("p", ir.TJsonPresence(ir.TInt64()), sp), Span: sp},
						{Name: "b", Value: ir.EInt(7, ir.TInt64(), sp), Span: sp},
					},
					Type: jvT, Span: sp,
				},
				Type: ir.TResult(ir.TUtf8(0, 256), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "enc_map_bytes_key", Export: true,
			Params: []ir.ParamDecl{{Name: "m", Type: mapBytesKeyT, Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("m", mapBytesKeyT, sp),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "dec_map_bytes_key", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: sp}},
			Return: ir.TResult(mapBytesKeyT, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 256), sp),
				Type:   ir.TResult(mapBytesKeyT, errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "dec_fixed2", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 2048), Span: sp}},
			Return: ir.TResult(ir.TFixed(2, 18, ir.RoundHalfEven), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 2048), sp),
				Type:   ir.TResult(ir.TFixed(2, 18, ir.RoundHalfEven), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "dec_fixed2_ceil", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 2048), Span: sp}},
			Return: ir.TResult(ir.TFixed(2, 18, ir.RoundCeil), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 2048), sp),
				Type:   ir.TResult(ir.TFixed(2, 18, ir.RoundCeil), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "dec_fixed2_floor", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 2048), Span: sp}},
			Return: ir.TResult(ir.TFixed(2, 18, ir.RoundFloor), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 2048), sp),
				Type:   ir.TResult(ir.TFixed(2, 18, ir.RoundFloor), errStr), Span: sp,
			},
			Span: sp,
		},
	}

	// Finite exponent numbers accepted, 10^400 & 1e309 rejected.
	for _, okNum := range []string{"1e5", "2E-3", "42\n", "true\t\r\n"} {
		r, err := eval.EvalFunc(p, "dec_jv", []eval.Value{eval.StringVal(okNum)}, nil)
		if err != nil || !r.Value.IsOk {
			t.Fatalf("dec_jv(%q) failed: err=%v val=%+v", okNum, err, r.Value)
		}
	}
	hugeInt := make([]byte, 400)
	for i := range hugeInt {
		hugeInt[i] = '9'
	}
	for _, badNum := range []string{string(hugeInt), "1e309"} {
		r, err := eval.EvalFunc(p, "dec_jv", []eval.Value{eval.StringVal(badNum)}, nil)
		if err != nil || r.Value.IsOk {
			t.Fatalf("dec_jv(%q) expected Err, got err=%v val=%+v", badNum, err, r.Value)
		}
	}

	// Non-finite Float64 in JsonNumber literal fails.
	if _, err := eval.EvalFunc(p, "make_json_num", []eval.Value{eval.Float64Val(math.NaN(), fpAllow)}, nil); err == nil {
		t.Fatal("expected make_json_num(NaN) error")
	}
	if _, err := eval.EvalFunc(p, "make_json_num", []eval.Value{eval.Float64Val(math.Inf(1), fpAllow)}, nil); err == nil {
		t.Fatal("expected make_json_num(+Inf) error")
	}

	// Missing in Map and JsonObject encodes as null.
	mp := eval.Value{
		Kind: eval.ValMap, Cap: 8,
		Entries: []eval.MapEntry{
			{Key: eval.StringVal("a"), Value: eval.JsonPresenceMissing()},
			{Key: eval.StringVal("b"), Value: eval.JsonPresenceNull()},
			{Key: eval.StringVal("c"), Value: eval.JsonPresenceValue(ir.JsonNumber, eval.Int64Val(7))},
		},
	}
	if r, err := eval.EvalFunc(p, "enc_map_pres", []eval.Value{mp}, nil); err != nil || !r.Value.IsOk || r.Value.Inner.StrVal != `{"a":null,"b":null,"c":7}` {
		t.Fatalf("enc_map_pres got err=%v val=%+v", err, r.Value)
	}
	if r, err := eval.EvalFunc(p, "enc_json_obj_missing", []eval.Value{eval.JsonPresenceMissing()}, nil); err != nil || !r.Value.IsOk || r.Value.Inner.StrVal != `{"a":null,"b":7}` {
		t.Fatalf("enc_json_obj_missing got err=%v val=%+v", err, r.Value)
	}

	// Non-Utf8 Map key encode/decode behavior.
	mb := eval.Value{
		Kind: eval.ValMap, Cap: 8,
		Entries: []eval.MapEntry{{Key: eval.BytesVal([]byte{0xde, 0xad}), Value: eval.Int64Val(1)}},
	}
	if r, err := eval.EvalFunc(p, "enc_map_bytes_key", []eval.Value{mb}, nil); err != nil || !r.Value.IsOk || r.Value.Inner.StrVal != `{"0xdead":1}` {
		t.Fatalf("enc_map_bytes_key got err=%v val=%+v", err, r.Value)
	}
	if r, err := eval.EvalFunc(p, "dec_map_bytes_key", []eval.Value{eval.StringVal(`{}`)}, nil); err != nil || !r.Value.IsOk {
		t.Fatalf("dec_map_bytes_key({}) should succeed: err=%v val=%+v", err, r.Value)
	}
	if r, err := eval.EvalFunc(p, "dec_map_bytes_key", []eval.Value{eval.StringVal(`{"dead":1}`)}, nil); err != nil || r.Value.IsOk {
		t.Fatalf("dec_map_bytes_key(non-empty) should fail: err=%v val=%+v", err, r.Value)
	}

	// Long-lexeme Fixed decimals with -Exp10 > 1000 and sub-0.1 rounding edges.
	long12 := "12." + strings.Repeat("0", 1003)
	longOverflow := strings.Repeat("9", 100) + "." + strings.Repeat("0", 1003)
	longHalf := "5" + strings.Repeat("0", 999) + ".000e-1000"
	if r, err := eval.EvalFunc(p, "dec_fixed2", []eval.Value{eval.StringVal(long12)}, nil); err != nil || !r.Value.IsOk || r.Value.Inner.IntVal != 1200 {
		t.Fatalf("dec_fixed2(long12) got err=%v val=%+v, want Ok(1200)", err, r.Value)
	}
	if r, err := eval.EvalFunc(p, "dec_fixed2", []eval.Value{eval.StringVal(longOverflow)}, nil); err != nil || r.Value.IsOk {
		t.Fatalf("dec_fixed2(longOverflow) expected Err, got err=%v val=%+v", err, r.Value)
	}
	if r, err := eval.EvalFunc(p, "dec_fixed2", []eval.Value{eval.StringVal(longHalf)}, nil); err != nil || !r.Value.IsOk || r.Value.Inner.IntVal != 50 {
		t.Fatalf("dec_fixed2(longHalf) got err=%v val=%+v, want Ok(50)", err, r.Value)
	}
	if r, err := eval.EvalFunc(p, "dec_fixed2", []eval.Value{eval.StringVal("1e-1000")}, nil); err != nil || !r.Value.IsOk || r.Value.Inner.IntVal != 0 {
		t.Fatalf("dec_fixed2(1e-1000) got err=%v val=%+v, want Ok(0)", err, r.Value)
	}
	if r, err := eval.EvalFunc(p, "dec_fixed2_ceil", []eval.Value{eval.StringVal("1e-1000")}, nil); err != nil || !r.Value.IsOk || r.Value.Inner.IntVal != 1 {
		t.Fatalf("dec_fixed2_ceil(1e-1000) got err=%v val=%+v, want Ok(1)", err, r.Value)
	}
	if r, err := eval.EvalFunc(p, "dec_fixed2_floor", []eval.Value{eval.StringVal("-1e-1000")}, nil); err != nil || !r.Value.IsOk || r.Value.Inner.IntVal != -1 {
		t.Fatalf("dec_fixed2_floor(-1e-1000) got err=%v val=%+v, want Ok(-1)", err, r.Value)
	}
}
