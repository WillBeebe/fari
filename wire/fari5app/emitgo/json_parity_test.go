package emitgo_test

import (
	"fmt"
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func buildNativeJsonParityProgram(t *testing.T) *ir.Program {
	t.Helper()
	sp := testSpan("json_parity.fari", 10, 1)
	p := ir.NewProgram("json_parity")
	p.Profile.AllowFloat64 = false

	eventT := ir.TChoice("",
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
	pairT := ir.TRecord("",
		ir.FieldDecl{Name: "left", Type: ir.TNamed("Event"), Span: sp},
		ir.FieldDecl{Name: "right", Type: ir.TNamed("Event"), Span: sp},
	)
	envelopeT := ir.TRecord("",
		ir.FieldDecl{Name: "z_id", Type: ir.TUtf8(1, 32), JsonName: "doc_id", Span: sp},
		ir.FieldDecl{Name: "i8_min", Type: ir.TInt8(), Span: sp},
		ir.FieldDecl{Name: "u8_max", Type: ir.TUInt8(), Span: sp},
		ir.FieldDecl{Name: "signed_min", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "signed_max", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "big_u64", Type: ir.TUInt64(), Span: sp},
		ir.FieldDecl{Name: "over_f53", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "payload", Type: ir.TBytes(1, 32), Span: sp},
		ir.FieldDecl{Name: "amount", Type: ir.TFixed(2, 18, ir.RoundHalfEven), Span: sp},
		ir.FieldDecl{Name: "zero_fixed", Type: ir.TFixed(2, 12, ir.RoundHalfEven), Span: sp},
		ir.FieldDecl{Name: "ts", Type: ir.TTimestamp(ir.TimeMS), Span: sp},
		ir.FieldDecl{Name: "dur", Type: ir.TDuration(ir.TimeMS), Span: sp},
		ir.FieldDecl{Name: "opt_omit", Type: ir.TOption(ir.TUtf8(0, 32)), OmitIfMissing: true, Span: sp},
		ir.FieldDecl{Name: "opt_keep", Type: ir.TOption(ir.TInt64()), Span: sp},
		ir.FieldDecl{Name: "outcome", Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 32)), Span: sp},
		ir.FieldDecl{Name: "note", Type: ir.TJsonPresence(ir.TUtf8(0, 32)), OmitIfMissing: true, Span: sp},
		ir.FieldDecl{Name: "pair", Type: ir.TNamed("EventPair"), Span: sp},
		ir.FieldDecl{Name: "tup", Type: ir.TTuple(ir.TUnit(), ir.TBool()), Span: sp},
		ir.FieldDecl{Name: "tags", Type: ir.TSeq(ir.TUtf8(0, 16), 1, 8), Span: sp},
		ir.FieldDecl{Name: "meta", Type: ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 4), Span: sp},
	)
	p.Types = []ir.TypeDecl{
		{Name: "Event", Export: true, Body: eventT, Span: sp},
		{Name: "EventPair", Export: true, Body: pairT, Span: sp},
		{Name: "Envelope", Export: true, Body: envelopeT, Span: sp},
	}

	resIntStr := ir.TResult(ir.TInt64(), ir.TUtf8(0, 32))
	errStr := ir.TUtf8(0, 128)
	jvBounded := ir.TJsonValue(3, 8)
	setT := ir.TSet(ir.TInt64(), 8)
	p.Functions = []ir.FuncDecl{
		{
			Name: "encode_envelope", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TNamed("Envelope"), Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 2048), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", ir.TNamed("Envelope"), sp),
				Type:   ir.TResult(ir.TUtf8(0, 2048), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "encode_envelope_bytes", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TNamed("Envelope"), Span: sp}},
			Return: ir.TResult(ir.TBytes(0, 2048), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", ir.TNamed("Envelope"), sp),
				Type:   ir.TResult(ir.TBytes(0, 2048), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "encode_envelope_tiny", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TNamed("Envelope"), Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 16), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", ir.TNamed("Envelope"), sp),
				Type:   ir.TResult(ir.TUtf8(0, 16), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "decode_envelope", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 2048), Span: sp}},
			Return: ir.TResult(ir.TNamed("Envelope"), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 2048), sp),
				Type:   ir.TResult(ir.TNamed("Envelope"), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "decode_envelope_bytes", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TBytes(0, 2048), Span: sp}},
			Return: ir.TResult(ir.TNamed("Envelope"), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TBytes(0, 2048), sp),
				Type:   ir.TResult(ir.TNamed("Envelope"), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "encode_event", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TNamed("Event"), Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", ir.TNamed("Event"), sp),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "decode_event", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: sp}},
			Return: ir.TResult(ir.TNamed("Event"), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 256), sp),
				Type:   ir.TResult(ir.TNamed("Event"), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "encode_result", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: resIntStr, Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", resIntStr, sp),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "decode_result", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: sp}},
			Return: ir.TResult(resIntStr, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 256), sp),
				Type:   ir.TResult(resIntStr, errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "decode_fixed", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 128), Span: sp}},
			Return: ir.TResult(ir.TFixed(2, 18, ir.RoundHalfEven), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 128), sp),
				Type:   ir.TResult(ir.TFixed(2, 18, ir.RoundHalfEven), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "decode_jv_bounded", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 512), Span: sp}},
			Return: ir.TResult(jvBounded, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 512), sp),
				Type:   ir.TResult(jvBounded, errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "decode_utf8_from_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 64), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "jv", Type: jvBounded,
						Value: &ir.Expr{
							Kind: ir.ExprPropagate, Type: jvBounded, Span: sp,
							Value: &ir.Expr{
								Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
								Target: ir.EVar("raw", ir.TUtf8(0, 256), sp),
								Type:   ir.TResult(jvBounded, errStr), Span: sp,
							},
						},
						Span: sp,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
					Target: ir.EVar("jv", jvBounded, sp),
					Type:   ir.TResult(ir.TUtf8(0, 64), errStr), Span: sp,
				},
				Type: ir.TResult(ir.TUtf8(0, 64), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "decode_i64_from_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: sp}},
			Return: ir.TResult(ir.TInt64(), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "jv", Type: jvBounded,
						Value: &ir.Expr{
							Kind: ir.ExprPropagate, Type: jvBounded, Span: sp,
							Value: &ir.Expr{
								Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
								Target: ir.EVar("raw", ir.TUtf8(0, 256), sp),
								Type:   ir.TResult(jvBounded, errStr), Span: sp,
							},
						},
						Span: sp,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
					Target: ir.EVar("jv", jvBounded, sp),
					Type:   ir.TResult(ir.TInt64(), errStr), Span: sp,
				},
				Type: ir.TResult(ir.TInt64(), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "encode_set", Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: setT, Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("s", setT, sp),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: sp,
			},
			Span: sp,
		},
	}
	return p
}

func TestEmitGoNativeJsonParityAgainstEval(t *testing.T) {
	p := buildNativeJsonParityProgram(t)
	if vr, diags := ir.Verify(p); !vr.Valid || diags.HasErrors() {
		t.Fatalf("IR verify failed: %v", diags)
	}

	// Compute normative eval JSON strings first!
	metaMap := eval.Value{
		Kind: eval.ValMap,
		Cap:  4,
		Entries: []eval.MapEntry{
			{Key: eval.StringVal("a"), Value: eval.Int64Val(1)},
			{Key: eval.StringVal("z"), Value: eval.Int64Val(math.MinInt64)},
		},
	}
	envEval := eval.RecordVal("Envelope",
		eval.NamedValue{Name: "z_id", Value: eval.StringVal("env-1")},
		eval.NamedValue{Name: "i8_min", Value: eval.IntValWithKind(-128, ir.TypeInt8)},
		eval.NamedValue{Name: "u8_max", Value: eval.UIntValWithKind(255, ir.TypeUInt8)},
		eval.NamedValue{Name: "signed_min", Value: eval.Int64Val(math.MinInt64)},
		eval.NamedValue{Name: "signed_max", Value: eval.Int64Val(math.MaxInt64)},
		eval.NamedValue{Name: "big_u64", Value: eval.UInt64Val(math.MaxUint64)},
		eval.NamedValue{Name: "over_f53", Value: eval.Int64Val(9007199254740993)},
		eval.NamedValue{Name: "payload", Value: eval.BytesVal([]byte{0xde, 0xad, 0x00, 0xfe})},
		eval.NamedValue{Name: "amount", Value: eval.FixedVal(-5, 2, 18, ir.RoundHalfEven)},
		eval.NamedValue{Name: "zero_fixed", Value: eval.FixedVal(0, 2, 12, ir.RoundHalfEven)},
		eval.NamedValue{Name: "ts", Value: eval.TimestampVal(1700000000123, ir.TimeMS)},
		eval.NamedValue{Name: "dur", Value: eval.DurationVal(-4500, ir.TimeMS)},
		eval.NamedValue{Name: "opt_omit", Value: eval.OptionNone()},
		eval.NamedValue{Name: "opt_keep", Value: eval.OptionNone()},
		eval.NamedValue{Name: "outcome", Value: eval.ResultOk(eval.Int64Val(9007199254740993))},
		eval.NamedValue{Name: "note", Value: eval.JsonPresenceMissing()},
		eval.NamedValue{Name: "pair", Value: eval.RecordVal("EventPair",
			eval.NamedValue{Name: "left", Value: eval.ChoiceVal("Event", "Metric", 2,
				eval.NamedValue{Name: "zeta", Value: eval.Int64Val(7)},
				eval.NamedValue{Name: "alpha", Value: eval.StringVal("<ok>&\x0f")},
			)},
			eval.NamedValue{Name: "right", Value: eval.ChoiceVal("Event", "Labeled", 3,
				eval.NamedValue{Name: "tag", Value: eval.StringVal("urgent")},
				eval.NamedValue{Name: "code", Value: eval.UInt64Val(math.MaxUint64)},
			)},
		)},
		eval.NamedValue{Name: "tup", Value: eval.TupleVal(eval.UnitVal(), eval.BoolVal(true))},
		eval.NamedValue{Name: "tags", Value: eval.SeqVal(8, eval.StringVal("x"), eval.StringVal("y"))},
		eval.NamedValue{Name: "meta", Value: metaMap},
	)
	evalEnvEnc, err := eval.EvalFunc(p, "encode_envelope", []eval.Value{envEval}, nil)
	if err != nil || !evalEnvEnc.Value.IsOk {
		t.Fatalf("eval encode_envelope failed: err=%v val=%+v", err, evalEnvEnc.Value)
	}
	wantEnvJSON := evalEnvEnc.Value.Inner.StrVal

	evalErrEnc, err := eval.EvalFunc(p, "encode_result", []eval.Value{eval.ResultErr(eval.StringVal("boom<&>"))}, nil)
	if err != nil || !evalErrEnc.Value.IsOk {
		t.Fatalf("eval encode_result(Err) failed: err=%v val=%+v", err, evalErrEnc.Value)
	}
	wantErrJSON := evalErrEnc.Value.Inner.StrVal

	evalPingEnc, err := eval.EvalFunc(p, "encode_event", []eval.Value{eval.ChoiceVal("Event", "Ping", 1)}, nil)
	if err != nil || !evalPingEnc.Value.IsOk {
		t.Fatalf("eval encode_event(Ping) failed: err=%v val=%+v", err, evalPingEnc.Value)
	}
	wantPingJSON := evalPingEnc.Value.Inner.StrVal

	out, err := emitgo.Emit(p, emitgo.Options{Package: "jsonparity", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo.Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := fmt.Sprintf(`package jsonparity

import (
	"bytes"
	"encoding/json"
	"math"
	"strings"
	"testing"
)

func TestNativeJsonParityAndHostPreservation(t *testing.T) {
	wantEnv := %q
	wantErr := %q
	wantPing := %q

	evMetric := Event_Metric(7, "<ok>&\x0f")
	evLabeled := Event_Labeled("urgent", math.MaxUint64)
	env := Envelope{
		ZId:       "env-1",
		I8Min:     -128,
		U8Max:     255,
		SignedMin: math.MinInt64,
		SignedMax: math.MaxInt64,
		BigU64:    math.MaxUint64,
		OverF53:   9007199254740993,
		Payload:   []byte{0xde, 0xad, 0x00, 0xfe},
		Amount:    F5Fixed(-5),
		ZeroFixed: F5Fixed(0),
		Ts:        F5Timestamp(1700000000123),
		Dur:       F5Duration(-4500),
		OptOmit:   F5Option[string]{Some: false},
		OptKeep:   F5Option[int64]{Some: false},
		Outcome:   F5Result[int64, string]{Ok: true, Val: 9007199254740993},
		Note:      F5JsonPresence[string]{State: F5JsonPresentMissing},
		Pair:      EventPair{Left: evMetric, Right: evLabeled},
		Tup:       F5Tuple2[F5Unit, bool]{F0: F5Unit{}, F1: true},
		Tags:      []string{"x", "y"},
		Meta: F5Map[string, int64]{Entries: []F5MapEntry[string, int64]{
			{Key: "z", Val: math.MinInt64},
			{Key: "a", Val: 1},
		}},
	}

	// 1. Canonical byte-for-byte parity with eval.EvalFunc (Utf8 and Bytes outputs).
	enc := EncodeEnvelope(env)
	if !enc.Ok {
		t.Fatalf("EncodeEnvelope failed: %%q", enc.Err)
	}
	if enc.Val != wantEnv {
		t.Fatalf("EncodeEnvelope mismatch:\n got: %%s\nwant: %%s", enc.Val, wantEnv)
	}
	encB := EncodeEnvelopeBytes(env)
	if !encB.Ok || string(encB.Val) != wantEnv {
		t.Fatalf("EncodeEnvelopeBytes mismatch: ok=%%v got=%%q", encB.Ok, string(encB.Val))
	}
	if tiny := EncodeEnvelopeTiny(env); tiny.Ok {
		t.Fatalf("expected capacity overflow error on tiny buffer, got %%q", tiny.Val)
	}

	// 2. Typed roundtrip decode from Utf8 and Bytes.
	dec := DecodeEnvelope(enc.Val)
	if !dec.Ok {
		t.Fatalf("DecodeEnvelope failed: %%q", dec.Err)
	}
	reEnc := EncodeEnvelope(dec.Val)
	if !reEnc.Ok || reEnc.Val != wantEnv {
		t.Fatalf("re-encode after decode mismatch:\n got: %%s\nwant: %%s", reEnc.Val, wantEnv)
	}
	if dec.Val.SignedMin != math.MinInt64 || dec.Val.SignedMax != math.MaxInt64 ||
		dec.Val.BigU64 != math.MaxUint64 || dec.Val.OverF53 != 9007199254740993 ||
		dec.Val.Note.State != F5JsonPresentMissing || dec.Val.OptOmit.Some ||
		dec.Val.Amount != F5Fixed(-5) || !bytes.Equal(dec.Val.Payload, []byte{0xde, 0xad, 0x00, 0xfe}) ||
		dec.Val.Pair.Right.Tag != "Labeled" || dec.Val.Pair.Right.Labeled.Tag != "urgent" ||
		dec.Val.Pair.Right.Labeled.Code != math.MaxUint64 {
		t.Fatalf("decoded Envelope field mismatch: %%+v", dec.Val)
	}
	decB := DecodeEnvelopeBytes(encB.Val)
	if !decB.Ok || decB.Val.OverF53 != 9007199254740993 {
		t.Fatalf("DecodeEnvelopeBytes failed: %%+v", decB)
	}
	// Invalid UTF-8 bytes MUST fail decode.
	if badUtf8 := DecodeEnvelopeBytes([]byte{0xff, 0xfe}); badUtf8.Ok {
		t.Fatalf("expected invalid UTF-8 bytes rejection")
	}

	// 3. Choice unit variant, declared "tag" payload field, and negative tag-alias rejection.
	if pEnc := EncodeEvent(Event{Tag: "Ping"}); !pEnc.Ok || pEnc.Val != wantPing {
		t.Fatalf("EncodeEvent(Ping) got %%+v, want %%q", pEnc, wantPing)
	}
	if pDec := DecodeEvent(wantPing); !pDec.Ok || pDec.Val.Tag != "Ping" {
		t.Fatalf("DecodeEvent(Ping) got %%+v", pDec)
	}
	for _, badEv := range []string{
		`+"`{\"tag\":\"Ping\"}`"+`,
		`+"`{\"tag\":\"Metric\",\"alpha\":\"a\",\"zeta\":1}`"+`,
		`+"`{\"variant\":\"Ping\",\"tag\":\"Ping\"}`"+`,
		`+"`{\"variant\":\"Metric\",\"alpha\":\"a\",\"zeta\":1,\"tag\":\"Metric\"}`"+`,
		`+"`{\"variant\":\"Unknown\"}`"+`,
		`+"`{\"variant\":\"Metric\",\"alpha\":\"a\"}`"+`,
		`+"`{\"variant\":\"Ping\",\"variant\":\"Ping\"}`"+`,
		`+"`{\"variant\":\"Ping\"} trailing`"+`,
	} {
		if r := DecodeEvent(badEv); r.Ok {
			t.Fatalf("DecodeEvent(%%q) unexpectedly succeeded: %%+v", badEv, r.Val)
		}
	}

	// 4. Result parity + ambiguous/multi-key/empty rejection.
	if rErr := EncodeResult(F5Result[int64, string]{Ok: false, Err: "boom<&>"}); !rErr.Ok || rErr.Val != wantErr {
		t.Fatalf("EncodeResult(Err) got %%+v, want %%q", rErr, wantErr)
	}
	if dErr := DecodeResult(wantErr); !dErr.Ok || dErr.Val.Ok || dErr.Val.Err != "boom<&>" {
		t.Fatalf("DecodeResult(Err) got %%+v", dErr)
	}
	for _, badRes := range []string{
		`+"`{}`"+`,
		`+"`{\"ok\":1,\"err\":\"x\"}`"+`,
		`+"`{\"ok\":1,\"extra\":2}`"+`,
		`+"`{\"err\":\"x\",\"extra\":2}`"+`,
		`+"`{\"other\":1}`"+`,
		`+"`null`"+`,
		`+"`{\"ok\":\"42\"}`"+`,
		`+"`{\"ok\":1.0}`"+`,
		`+"`{\"ok\":1e2}`"+`,
		`+"`{\"ok\":9223372036854775808}`"+`,
		`+"`{\"ok\":-9223372036854775809}`"+`,
		`+"`{\"ok\":1,\"ok\":2}`"+`,
		`+"`{\"ok\":1} 2`"+`,
	} {
		if r := DecodeResult(badRes); r.Ok {
			t.Fatalf("DecodeResult(%%q) unexpectedly succeeded: %%+v", badRes, r.Val)
		}
	}

	// 5. High-precision Fixed decimal decoding (no float64 loss + half_even rounding + overflow rejection).
	if fx := DecodeFixed("1234567890123456.78"); !fx.Ok || fx.Val != F5Fixed(123456789012345678) {
		t.Fatalf("DecodeFixed high-precision got %%+v", fx)
	}
	if fx := DecodeFixed("1.255"); !fx.Ok || fx.Val != F5Fixed(126) {
		t.Fatalf("DecodeFixed half_even got %%+v, want 126", fx)
	}
	if fx := DecodeFixed("1e-2"); !fx.Ok || fx.Val != F5Fixed(1) {
		t.Fatalf("DecodeFixed scientific got %%+v, want 1", fx)
	}
	if fx := DecodeFixed("99999999999999999.99"); fx.Ok {
		t.Fatalf("DecodeFixed overflow unexpectedly succeeded: %%+v", fx)
	}
	if fx := DecodeFixed("\"12.50\""); fx.Ok {
		t.Fatalf("DecodeFixed string unexpectedly succeeded: %%+v", fx)
	}

	// 6. JsonValue bounds + decoding from JsonValue (including JsonString non-reparsing!).
	if jv := DecodeJvBounded("[[1]]"); !jv.Ok {
		t.Fatalf("DecodeJvBounded depth 3 should pass: %%+v", jv)
	}
	if jv := DecodeJvBounded("[[[1]]]"); jv.Ok {
		t.Fatalf("DecodeJvBounded depth 4 should fail")
	}
	if jv := DecodeJvBounded("[1,2,3,4,5,6,7,8]"); jv.Ok {
		t.Fatalf("DecodeJvBounded nodes=9 > 8 should fail")
	}
	if jv := DecodeJvBounded("1e5"); !jv.Ok {
		t.Fatalf("DecodeJvBounded finite 1e5 should pass: %%+v", jv)
	}
	if jv := DecodeJvBounded("2E-3\n"); !jv.Ok {
		t.Fatalf("DecodeJvBounded finite 2E-3 with trailing newline should pass: %%+v", jv)
	}
	if jv := DecodeJvBounded("1e500"); jv.Ok {
		t.Fatalf("DecodeJvBounded overflow number 1e500 should fail")
	}
	if jv := DecodeJvBounded(strings.Repeat("9", 400)); jv.Ok {
		t.Fatalf("DecodeJvBounded 10^400 integer overflow should fail")
	}
	if s := DecodeUtf8FromJv("\"hello\" \t\r\n"); !s.Ok || s.Val != "hello" {
		t.Fatalf("DecodeUtf8FromJv got %%+v, want Ok(hello)", s)
	}
	if n := DecodeI64FromJv("\"42\""); n.Ok {
		t.Fatalf("DecodeI64FromJv(\"\\\"42\\\"\") must NOT re-parse JSON string as int: %%+v", n)
	}
	// Trailing RFC 8259 whitespace on Envelope MUST succeed.
	if decWS := DecodeEnvelope(wantEnv + " \t\r\n"); !decWS.Ok || decWS.Val.OverF53 != 9007199254740993 {
		t.Fatalf("DecodeEnvelope with trailing whitespace failed: %%+v", decWS)
	}

	// 7. Duplicate keys, invalid hex, out-of-range ints/bounds on Envelope.
	badEnvMut := func(old, repl string) string {
		if !strings.Contains(wantEnv, old) {
			t.Fatalf("test fixture missing %%q", old)
		}
		return strings.Replace(wantEnv, old, repl, 1)
	}
	for _, bad := range []string{
		badEnvMut("\"payload\":\"dead00fe\"", "\"payload\":\"zzzz\""),
		badEnvMut("\"payload\":\"dead00fe\"", "\"payload\":\"abc\""),
		badEnvMut("\"payload\":\"dead00fe\"", "\"payload\":\"\""),
		badEnvMut("\"i8_min\":-128", "\"i8_min\":128"),
		badEnvMut("\"u8_max\":255", "\"u8_max\":256"),
		badEnvMut("\"big_u64\":18446744073709551615", "\"big_u64\":18446744073709551616"),
		badEnvMut("\"big_u64\":18446744073709551615", "\"big_u64\":-1"),
		badEnvMut("\"tags\":[\"x\",\"y\"]", "\"tags\":[]"),
		badEnvMut("\"meta\":{\"a\":1,\"z\":-9223372036854775808}", "\"meta\":{\"a\":1,\"a\":2}"),
		badEnvMut("\"doc_id\":\"env-1\",", ""),
		wantEnv + " {}",
	} {
		if r := DecodeEnvelope(bad); r.Ok {
			t.Fatalf("DecodeEnvelope unexpectedly accepted invalid input: %%s", bad)
		}
	}

	// 8. Set encode matches eval JSON array format.
	if sEnc := EncodeSet(F5Set[int64]{Items: []int64{1, 2, 3}}); !sEnc.Ok || sEnc.Val != "[1,2,3]" {
		t.Fatalf("EncodeSet got %%+v, want [1,2,3]", sEnc)
	}

	// 9. Go host encoding/json APIs remain untouched (Choice tag+fields, F5Option some, F5Result ok+val).
	hostChoiceRaw, err := json.Marshal(evMetric)
	if err != nil || !strings.Contains(string(hostChoiceRaw), "\"tag\":\"Metric\"") || !strings.Contains(string(hostChoiceRaw), "\"fields\"") {
		t.Fatalf("Go host Choice MarshalJSON changed unexpectedly: %%s err=%%v", string(hostChoiceRaw), err)
	}
	hostOptRaw, err := json.Marshal(F5Option[int64]{Some: false})
	if err != nil || string(hostOptRaw) != `+"`{\"some\":false}`"+` {
		t.Fatalf("Go host F5Option MarshalJSON changed unexpectedly: %%s err=%%v", string(hostOptRaw), err)
	}
	hostResRaw, err := json.Marshal(F5Result[int64, string]{Ok: true, Val: 7})
	if err != nil || string(hostResRaw) != `+"`{\"ok\":true,\"val\":7}`"+` {
		t.Fatalf("Go host F5Result MarshalJSON changed unexpectedly: %%s err=%%v", string(hostResRaw), err)
	}
}
`, wantEnvJSON, wantErrJSON, wantPingJSON)

	runGeneratedModuleOffline(t, "jsonparity", out.Code, driver)
}

func TestEmitGoNativeJsonFariSurfaceParity(t *testing.T) {
	src := `fari 5
export application surface_json_go

export choice Msg
  Empty
  Tagged(tag: Utf8<1, 32>, count: UInt64)
end

export record Packet
  id: Utf8<1, 32>
  msg: Msg
  res: Result<Int64, Utf8<0, 32>>
  opt: Option<Int64>
  raw: Bytes<0, 16>
end

export fn roundtrip_packet(raw: Utf8<1, 1024>) -> Result<Utf8<0, 1024>, Utf8<0, 64>>
  let pkt: Packet = json_decode<Packet, Utf8<0, 64>>(raw)?
  json_encode(pkt)
end
`
	res, diags := frontend.Compile("surface_json_go.fari", []byte(src))
	if diags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("frontend.Compile failed: diags=%v", diags)
	}
	inJSON := `{"raw":"cafebabe","opt":null,"res":{"ok":9007199254740993},"msg":{"code_ignored":0,"tag":"prod","variant":"Tagged","count":18446744073709551615},"id":"p1"}`
	evalOut, err := eval.EvalFunc(res.Program, "roundtrip_packet", []eval.Value{eval.StringVal(inJSON)}, nil)
	if err != nil || !evalOut.Value.IsOk {
		t.Fatalf("eval roundtrip_packet failed: err=%v val=%+v", err, evalOut.Value)
	}
	wantJSON := evalOut.Value.Inner.StrVal

	out, err := emitgo.Emit(res.Program, emitgo.Options{Package: "surfacejsongo", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo.Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := fmt.Sprintf(`package surfacejsongo

import "testing"

func TestSurfaceFariJsonRoundtrip(t *testing.T) {
	got := RoundtripPacket(%q)
	if !got.Ok || got.Val != %q {
		t.Fatalf("RoundtripPacket got %%+v, want Ok(%%q)", got, %q)
	}
	if bad := RoundtripPacket(`+"`{\"id\":\"p1\",\"msg\":{\"tag\":\"Empty\"},\"opt\":null,\"raw\":\"\",\"res\":{\"ok\":1}}`"+`); bad.Ok {
		t.Fatalf("expected tag alias rejection, got %%+v", bad)
	}
	if bad := RoundtripPacket(`+"`{\"id\":\"p1\",\"msg\":{\"variant\":\"Empty\"},\"opt\":null,\"raw\":\"\",\"res\":{\"ok\":1,\"err\":\"x\"}}`"+`); bad.Ok {
		t.Fatalf("expected ambiguous Result rejection, got %%+v", bad)
	}
}
`, inJSON, wantJSON, wantJSON)
	runGeneratedModuleOffline(t, "surfacejsongo", out.Code, driver)
}

func TestEmitGoRejectsUnsupportedJsonTypesAtCompileTime(t *testing.T) {
	sp := testSpan("unsup_json.fari", 42, 7)

	for _, tc := range []struct {
		name string
		fn   ir.FuncDecl
	}{
		{
			name: "decode_set",
			fn: ir.FuncDecl{
				Name: "bad_dec_set", Export: true,
				Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 64), Span: sp}},
				Return: ir.TResult(ir.TSet(ir.TInt64(), 8), ir.TUnit()),
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
					Target: ir.EVar("raw", ir.TUtf8(0, 64), sp),
					Type:   ir.TResult(ir.TSet(ir.TInt64(), 8), ir.TUnit()), Span: sp,
				},
				Span: sp,
			},
		},
		{
			name: "decode_queue",
			fn: ir.FuncDecl{
				Name: "bad_dec_queue", Export: true,
				Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 64), Span: sp}},
				Return: ir.TResult(ir.TQueue(ir.TInt64(), 8), ir.TUnit()),
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
					Target: ir.EVar("raw", ir.TUtf8(0, 64), sp),
					Type:   ir.TResult(ir.TQueue(ir.TInt64(), 8), ir.TUnit()), Span: sp,
				},
				Span: sp,
			},
		},
		{
			name: "encode_pqueue",
			fn: ir.FuncDecl{
				Name: "bad_enc_pqueue", Export: true,
				Params: []ir.ParamDecl{{Name: "pq", Type: ir.TPQueue(ir.TInt64(), nil, ir.OrderAsc, 8), Span: sp}},
				Return: ir.TResult(ir.TUtf8(0, 64), ir.TUnit()),
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
					Target: ir.EVar("pq", ir.TPQueue(ir.TInt64(), nil, ir.OrderAsc, 8), sp),
					Type:   ir.TResult(ir.TUtf8(0, 64), ir.TUnit()), Span: sp,
				},
				Span: sp,
			},
		},
		{
			name: "decode_choice_variant_field_collision",
			fn: ir.FuncDecl{
				Name: "bad_dec_variant_field", Export: true,
				Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 64), Span: sp}},
				Return: ir.TResult(ir.TChoice("", ir.VariantDecl{Name: "Bad", Tag: 1, Fields: []ir.FieldDecl{{Name: "variant", Type: ir.TInt64(), Span: sp}}, Span: sp}), ir.TUnit()),
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
					Target: ir.EVar("raw", ir.TUtf8(0, 64), sp),
					Type:   ir.TResult(ir.TChoice("", ir.VariantDecl{Name: "Bad", Tag: 1, Fields: []ir.FieldDecl{{Name: "variant", Type: ir.TInt64(), Span: sp}}, Span: sp}), ir.TUnit()),
					Span:   sp,
				},
				Span: sp,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("unsup_json")
			p.Functions = []ir.FuncDecl{tc.fn}
			_, err := emitgo.Emit(p, emitgo.Options{Package: "unsupjson", Target: caps.TargetGoLib})
			if err == nil {
				t.Fatalf("expected compile-time rejection for %s, got nil", tc.name)
			}
			ee, ok := err.(*emitgo.EmitError)
			if !ok || !ee.Diagnostics.HasCode(ir.ErrTarget) {
				t.Fatalf("expected F5-TARGET diagnostic for %s, got %v", tc.name, err)
			}
			if ee.Diagnostics[0].Span.Start.Line != 42 {
				t.Fatalf("expected source span line 42, got %+v", ee.Diagnostics[0].Span)
			}
		})
	}
}

func TestEmitGoNativeJsonFloat64Parity(t *testing.T) {
	sp := testSpan("float_json.fari", 5, 1)
	p := ir.NewProgram("float_json")
	p.Profile.AllowFloat64 = true
	fpAllow := ir.DefaultFloat64Policy()
	fpAllow.NaN = ir.NaNAllow
	fpAllow.Inf = ir.InfAllow
	fpReject := ir.DefaultFloat64Policy()
	fpReject.NaN = ir.NaNReject
	fpReject.Inf = ir.InfReject
	fAllow := ir.TFloat64(fpAllow)
	fReject := ir.TFloat64(fpReject)
	errStr := ir.TUtf8(0, 64)
	p.Functions = []ir.FuncDecl{
		{
			Name: "enc_f64", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: fAllow, Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 64), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", fAllow, sp),
				Type:   ir.TResult(ir.TUtf8(0, 64), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "dec_f64", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 64), Span: sp}},
			Return: ir.TResult(fReject, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 64), sp),
				Type:   ir.TResult(fReject, errStr), Span: sp,
			},
			Span: sp,
		},
	}

	evalEnc, err := eval.EvalFunc(p, "enc_f64", []eval.Value{eval.Float64Val(3.25, fpAllow)}, nil)
	if err != nil || !evalEnc.Value.IsOk {
		t.Fatalf("eval enc_f64 failed: %v %+v", err, evalEnc.Value)
	}
	evalNan, err := eval.EvalFunc(p, "enc_f64", []eval.Value{eval.Float64Val(math.NaN(), fpAllow)}, nil)
	if err != nil || evalNan.Value.IsOk {
		t.Fatalf("eval enc_f64(NaN) should return ResultErr: %v %+v", err, evalNan.Value)
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "floatjson", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo.Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := fmt.Sprintf(`package floatjson

import (
	"math"
	"testing"
)

func TestFloat64JsonCodec(t *testing.T) {
	if r := EncF64(3.25); !r.Ok || r.Val != %q {
		t.Fatalf("EncF64(3.25) got %%+v, want %%q", r, %q)
	}
	if r := EncF64(math.NaN()); r.Ok {
		t.Fatalf("EncF64(NaN) must fail: %%+v", r)
	}
	if r := EncF64(math.Inf(1)); r.Ok {
		t.Fatalf("EncF64(+Inf) must fail: %%+v", r)
	}
	if d := DecF64("3.25"); !d.Ok || d.Val != 3.25 {
		t.Fatalf("DecF64(3.25) got %%+v", d)
	}
	if d := DecF64("1e500"); d.Ok {
		t.Fatalf("DecF64(1e500) must reject overflow: %%+v", d)
	}
	if d := DecF64("\"3.25\""); d.Ok {
		t.Fatalf("DecF64 string must fail: %%+v", d)
	}
}
`, evalEnc.Value.Inner.StrVal, evalEnc.Value.Inner.StrVal)
	runGeneratedModuleOffline(t, "floatjson", out.Code, driver)
}

func TestEmitGoNativeJsonGen2DefectsParity(t *testing.T) {
	sp := testSpan("json_gen2_go.fari", 8, 1)
	p := ir.NewProgram("json_gen2_go")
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
			Name: "enc_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "j", Type: jvT, Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("j", jvT, sp),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "dec_jv_from_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "j", Type: jvT, Span: sp}},
			Return: ir.TResult(jvT, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("j", jvT, sp),
				Type:   ir.TResult(jvT, errStr), Span: sp,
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
			Name: "dec_u1", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 64), Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 1), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 64), sp),
				Type:   ir.TResult(ir.TUtf8(0, 1), errStr), Span: sp,
			},
			Span: sp,
		},
		{
			Name: "dec_b1", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 64), Span: sp}},
			Return: ir.TResult(ir.TBytes(0, 1), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 64), sp),
				Type:   ir.TResult(ir.TBytes(0, 1), errStr), Span: sp,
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

	// Verify eval parity expectations.
	evalMapPres, err := eval.EvalFunc(p, "enc_map_pres", []eval.Value{{
		Kind: eval.ValMap, Cap: 8,
		Entries: []eval.MapEntry{
			{Key: eval.StringVal("a"), Value: eval.JsonPresenceMissing()},
			{Key: eval.StringVal("b"), Value: eval.JsonPresenceNull()},
			{Key: eval.StringVal("c"), Value: eval.JsonPresenceValue(ir.JsonNumber, eval.Int64Val(7))},
		},
	}}, nil)
	if err != nil || !evalMapPres.Value.IsOk {
		t.Fatalf("eval enc_map_pres failed: %v %+v", err, evalMapPres.Value)
	}
	evalObjMissing, err := eval.EvalFunc(p, "enc_json_obj_missing", []eval.Value{eval.JsonPresenceMissing()}, nil)
	if err != nil || !evalObjMissing.Value.IsOk {
		t.Fatalf("eval enc_json_obj_missing failed: %v %+v", err, evalObjMissing.Value)
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "jsongen2", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emitgo.Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	// Confirm generated Utf8/Bytes decoders enforce <= Max unconditionally (no `if Max > 0` skip).
	if !strings.Contains(string(out.Code), "utf8 length exceeds max 1") || !strings.Contains(string(out.Code), "bytes length exceeds max 1") {
		t.Fatalf("expected unconditional max length checks in generated Go")
	}

	driver := fmt.Sprintf(`package jsongen2

import (
	"math"
	"strings"
	"testing"
)

func TestGen2DefectsParity(t *testing.T) {
	// Defect 3: non-finite Float64 in JsonNumber literal MUST trap; finite succeeds.
	if jv, err := TryMakeJsonNum(3.25); err != nil || jv.NumRaw != "3.25" {
		t.Fatalf("TryMakeJsonNum(3.25) got (%%+v, %%v)", jv, err)
	}
	if _, err := TryMakeJsonNum(math.NaN()); err == nil {
		t.Fatal("TryMakeJsonNum(NaN) must trap")
	}
	if _, err := TryMakeJsonNum(math.Inf(1)); err == nil {
		t.Fatal("TryMakeJsonNum(+Inf) must trap")
	}
	if _, err := TryMakeJsonNum(math.Inf(-1)); err == nil {
		t.Fatal("TryMakeJsonNum(-Inf) must trap")
	}
	// Defect 3: non-finite F5JsonValue MUST be rejected by both encode and decode/validate.
	for _, badJV := range []F5JsonValue{
		{Kind: F5JsonKindNumber, NumRaw: "NaN"},
		{Kind: F5JsonKindNumber, NumRaw: "Inf"},
		{Kind: F5JsonKindNumber, NumRaw: "+Inf"},
		{Kind: F5JsonKindNumber, NumRaw: "-Inf"},
		{Kind: F5JsonKindNumber, NumRaw: "", Num: math.NaN()},
		{Kind: F5JsonKindNumber, NumRaw: "", Num: math.Inf(1)},
		{Kind: F5JsonKindNumber, NumRaw: "1e500"},
	} {
		if r := EncJv(badJV); r.Ok {
			t.Fatalf("EncJv(%%+v) must reject non-finite number, got %%q", badJV, r.Val)
		}
		if r := DecJvFromJv(badJV); r.Ok {
			t.Fatalf("DecJvFromJv(%%+v) must reject non-finite number", badJV)
		}
	}

	// Defect 4: Missing in Map and JsonObject literal encodes as null matching eval.
	mp := F5Map[string, F5JsonPresence[int64]]{Entries: []F5MapEntry[string, F5JsonPresence[int64]]{
		{Key: "a", Val: F5JsonPresence[int64]{State: F5JsonPresentMissing}},
		{Key: "b", Val: F5JsonPresence[int64]{State: F5JsonPresentNull}},
		{Key: "c", Val: F5JsonPresence[int64]{State: F5JsonPresentValue, Val: 7}},
	}}
	if r := EncMapPres(mp); !r.Ok || r.Val != %q {
		t.Fatalf("EncMapPres got %%+v, want %%q", r, %q)
	}
	if r := EncJsonObjMissing(F5JsonPresence[int64]{State: F5JsonPresentMissing}); !r.Ok || r.Val != %q {
		t.Fatalf("EncJsonObjMissing got %%+v, want %%q", r, %q)
	}

	// Defect 4: Non-Utf8 Map key encode (hex for Bytes) and decode rejection when non-empty.
	mb := F5Map[[]byte, int64]{Entries: []F5MapEntry[[]byte, int64]{{Key: []byte{0xde, 0xad}, Val: 1}}}
	if r := EncMapBytesKey(mb); !r.Ok || r.Val != "{\"0xdead\":1}" {
		t.Fatalf("EncMapBytesKey got %%+v, want {\"0xdead\":1}", r)
	}
	if r := DecMapBytesKey("{}"); !r.Ok || len(r.Val.Entries) != 0 {
		t.Fatalf("DecMapBytesKey({}) should succeed: %%+v", r)
	}
	if r := DecMapBytesKey("{\"dead\":1}"); r.Ok {
		t.Fatalf("DecMapBytesKey non-empty must fail: %%+v", r)
	}

	// Defect 5: tight Utf8/Bytes max enforcement.
	if r := DecU1("\"a\""); !r.Ok || r.Val != "a" {
		t.Fatalf("DecU1(a) failed: %%+v", r)
	}
	if r := DecU1("\"ab\""); r.Ok {
		t.Fatalf("DecU1(ab) must fail")
	}
	if r := DecB1("\"aa\""); !r.Ok || len(r.Val) != 1 {
		t.Fatalf("DecB1(aa) failed: %%+v", r)
	}
	if r := DecB1("\"aabb\""); r.Ok {
		t.Fatalf("DecB1(aabb) must fail")
	}

	// Gen-3 regression: long-lexeme Fixed decimals with -Exp10 > 1000 & sub-0.1 rounding parity with eval.
	long12 := "12." + strings.Repeat("0", 1003)
	longOverflow := strings.Repeat("9", 100) + "." + strings.Repeat("0", 1003)
	longHalf := "5" + strings.Repeat("0", 999) + ".000e-1000"
	if r := DecFixed2(long12); !r.Ok || int64(r.Val) != 1200 {
		t.Fatalf("DecFixed2(long12) got %%+v, want Ok(1200)", r)
	}
	if r := DecFixed2(longOverflow); r.Ok {
		t.Fatalf("DecFixed2(longOverflow) must fail with overflow, got %%+v", r)
	}
	if r := DecFixed2(longHalf); !r.Ok || int64(r.Val) != 50 {
		t.Fatalf("DecFixed2(longHalf) got %%+v, want Ok(50)", r)
	}
	if r := DecFixed2("1e-1000"); !r.Ok || int64(r.Val) != 0 {
		t.Fatalf("DecFixed2(1e-1000) got %%+v, want Ok(0)", r)
	}
	if r := DecFixed2Ceil("1e-1000"); !r.Ok || int64(r.Val) != 1 {
		t.Fatalf("DecFixed2Ceil(1e-1000) got %%+v, want Ok(1)", r)
	}
	if r := DecFixed2Floor("-1e-1000"); !r.Ok || int64(r.Val) != -1 {
		t.Fatalf("DecFixed2Floor(-1e-1000) got %%+v, want Ok(-1)", r)
	}
}
`, evalMapPres.Value.Inner.StrVal, evalMapPres.Value.Inner.StrVal, evalObjMissing.Value.Inner.StrVal, evalObjMissing.Value.Inner.StrVal)
	runGeneratedModuleOffline(t, "jsongen2", out.Code, driver)
}
