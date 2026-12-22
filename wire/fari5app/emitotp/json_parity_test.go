package emitotp_test

import (
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func buildOTPJsonParityProgram(t *testing.T) *ir.Program {
	t.Helper()
	s := sp("otp_json_parity.fari", 10, 1)
	p := ir.NewProgram("otp_json_parity")
	p.Profile.AllowFloat64 = false

	eventT := ir.TChoice("",
		ir.VariantDecl{Name: "Ping", Tag: 1, Span: s},
		ir.VariantDecl{Name: "Metric", Tag: 2, Fields: []ir.FieldDecl{
			{Name: "zeta", Type: ir.TInt64(), Span: s},
			{Name: "alpha", Type: ir.TUtf8(0, 64), Span: s},
		}, Span: s},
		ir.VariantDecl{Name: "Labeled", Tag: 3, Fields: []ir.FieldDecl{
			{Name: "tag", Type: ir.TUtf8(1, 32), Span: s},
			{Name: "code", Type: ir.TUInt64(), Span: s},
		}, Span: s},
	)
	pairT := ir.TRecord("",
		ir.FieldDecl{Name: "left", Type: ir.TNamed("Event"), Span: s},
		ir.FieldDecl{Name: "right", Type: ir.TNamed("Event"), Span: s},
	)
	envelopeT := ir.TRecord("",
		ir.FieldDecl{Name: "z_id", Type: ir.TUtf8(1, 32), JsonName: "doc_id", Span: s},
		ir.FieldDecl{Name: "i8_min", Type: ir.TInt8(), Span: s},
		ir.FieldDecl{Name: "u8_max", Type: ir.TUInt8(), Span: s},
		ir.FieldDecl{Name: "signed_min", Type: ir.TInt64(), Span: s},
		ir.FieldDecl{Name: "signed_max", Type: ir.TInt64(), Span: s},
		ir.FieldDecl{Name: "big_u64", Type: ir.TUInt64(), Span: s},
		ir.FieldDecl{Name: "over_f53", Type: ir.TInt64(), Span: s},
		ir.FieldDecl{Name: "payload", Type: ir.TBytes(1, 32), Span: s},
		ir.FieldDecl{Name: "amount", Type: ir.TFixed(2, 18, ir.RoundHalfEven), Span: s},
		ir.FieldDecl{Name: "zero_fixed", Type: ir.TFixed(2, 12, ir.RoundHalfEven), Span: s},
		ir.FieldDecl{Name: "ts", Type: ir.TTimestamp(ir.TimeMS), Span: s},
		ir.FieldDecl{Name: "dur", Type: ir.TDuration(ir.TimeMS), Span: s},
		ir.FieldDecl{Name: "opt_omit", Type: ir.TOption(ir.TUtf8(0, 32)), OmitIfMissing: true, Span: s},
		ir.FieldDecl{Name: "opt_keep", Type: ir.TOption(ir.TInt64()), Span: s},
		ir.FieldDecl{Name: "outcome", Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 32)), Span: s},
		ir.FieldDecl{Name: "note", Type: ir.TJsonPresence(ir.TUtf8(0, 32)), OmitIfMissing: true, Span: s},
		ir.FieldDecl{Name: "pair", Type: ir.TNamed("EventPair"), Span: s},
		ir.FieldDecl{Name: "tup", Type: ir.TTuple(ir.TUnit(), ir.TBool()), Span: s},
		ir.FieldDecl{Name: "tags", Type: ir.TSeq(ir.TUtf8(0, 16), 1, 8), Span: s},
		ir.FieldDecl{Name: "meta", Type: ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 4), Span: s},
	)
	p.Types = []ir.TypeDecl{
		{Name: "Event", Export: true, Body: eventT, Span: s},
		{Name: "EventPair", Export: true, Body: pairT, Span: s},
		{Name: "Envelope", Export: true, Body: envelopeT, Span: s},
	}

	resIntStr := ir.TResult(ir.TInt64(), ir.TUtf8(0, 32))
	errStr := ir.TUtf8(0, 128)
	jvBounded := ir.TJsonValue(3, 8)
	setT := ir.TSet(ir.TInt64(), 8)
	p.Functions = []ir.FuncDecl{
		{
			Name: "encode_envelope", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TNamed("Envelope"), Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 2048), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", ir.TNamed("Envelope"), s),
				Type:   ir.TResult(ir.TUtf8(0, 2048), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "encode_envelope_tiny", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TNamed("Envelope"), Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 16), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", ir.TNamed("Envelope"), s),
				Type:   ir.TResult(ir.TUtf8(0, 16), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "decode_envelope", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 2048), Span: s}},
			Return: ir.TResult(ir.TNamed("Envelope"), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 2048), s),
				Type:   ir.TResult(ir.TNamed("Envelope"), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "decode_envelope_bytes", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TBytes(0, 2048), Span: s}},
			Return: ir.TResult(ir.TNamed("Envelope"), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TBytes(0, 2048), s),
				Type:   ir.TResult(ir.TNamed("Envelope"), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "encode_event", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: ir.TNamed("Event"), Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", ir.TNamed("Event"), s),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "decode_event", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: s}},
			Return: ir.TResult(ir.TNamed("Event"), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 256), s),
				Type:   ir.TResult(ir.TNamed("Event"), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "encode_result", Export: true,
			Params: []ir.ParamDecl{{Name: "v", Type: resIntStr, Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("v", resIntStr, s),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "decode_result", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: s}},
			Return: ir.TResult(resIntStr, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 256), s),
				Type:   ir.TResult(resIntStr, errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "decode_fixed", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 128), Span: s}},
			Return: ir.TResult(ir.TFixed(2, 18, ir.RoundHalfEven), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 128), s),
				Type:   ir.TResult(ir.TFixed(2, 18, ir.RoundHalfEven), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "decode_jv_bounded", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 512), Span: s}},
			Return: ir.TResult(jvBounded, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 512), s),
				Type:   ir.TResult(jvBounded, errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "decode_utf8_from_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 64), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "jv", Type: jvBounded,
						Value: &ir.Expr{
							Kind: ir.ExprPropagate, Type: jvBounded, Span: s,
							Value: &ir.Expr{
								Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
								Target: ir.EVar("raw", ir.TUtf8(0, 256), s),
								Type:   ir.TResult(jvBounded, errStr), Span: s,
							},
						},
						Span: s,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
					Target: ir.EVar("jv", jvBounded, s),
					Type:   ir.TResult(ir.TUtf8(0, 64), errStr), Span: s,
				},
				Type: ir.TResult(ir.TUtf8(0, 64), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "decode_i64_from_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: s}},
			Return: ir.TResult(ir.TInt64(), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "jv", Type: jvBounded,
						Value: &ir.Expr{
							Kind: ir.ExprPropagate, Type: jvBounded, Span: s,
							Value: &ir.Expr{
								Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
								Target: ir.EVar("raw", ir.TUtf8(0, 256), s),
								Type:   ir.TResult(jvBounded, errStr), Span: s,
							},
						},
						Span: s,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
					Target: ir.EVar("jv", jvBounded, s),
					Type:   ir.TResult(ir.TInt64(), errStr), Span: s,
				},
				Type: ir.TResult(ir.TInt64(), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "encode_set", Export: true,
			Params: []ir.ParamDecl{{Name: "s", Type: setT, Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("s", setT, s),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: s,
			},
			Span: s,
		},
	}
	return p
}

func erlBinLiteral(s string) string {
	var b strings.Builder
	b.WriteString("<<")
	for i := 0; i < len(s); i++ {
		if i > 0 {
			b.WriteByte(',')
		}
		fmt.Fprintf(&b, "%d", s[i])
	}
	b.WriteString(">>")
	return b.String()
}

func runLiveOTPModule(t *testing.T, out *emitotp.Output, driverMod, driverSrc string) string {
	t.Helper()
	erlcBin, err := beamTool("erlc")
	if err != nil {
		if os.Getenv("FARI_REQUIRE_OTP") == "1" {
			t.Fatalf("FARI_REQUIRE_OTP=1 but erlc missing: %v", err)
		}
		t.Skipf("erlc not installed: %v", err)
	}
	erlBin, err := beamTool("erl")
	if err != nil {
		if os.Getenv("FARI_REQUIRE_OTP") == "1" {
			t.Fatalf("FARI_REQUIRE_OTP=1 but erl missing: %v", err)
		}
		t.Skipf("erl not installed: %v", err)
	}
	tmpDir := t.TempDir()
	erlFile := filepath.Join(tmpDir, out.Module+".erl")
	supFile := filepath.Join(tmpDir, out.SupervisorModule+".erl")
	drvFile := filepath.Join(tmpDir, driverMod+".erl")
	if err := os.WriteFile(erlFile, out.Erlang, 0o600); err != nil {
		t.Fatalf("write erl: %v", err)
	}
	if err := os.WriteFile(supFile, out.SupervisorErlang, 0o600); err != nil {
		t.Fatalf("write sup: %v", err)
	}
	if err := os.WriteFile(drvFile, []byte(driverSrc), 0o600); err != nil {
		t.Fatalf("write driver: %v", err)
	}
	erlcCmd := exec.Command(erlcBin, "-Werror", "-o", tmpDir, erlFile, supFile, drvFile)
	erlcCmd.Dir = tmpDir
	if erlcOut, err := erlcCmd.CombinedOutput(); err != nil {
		t.Fatalf("erlc -Werror failed: %v\noutput:\n%s", err, erlcOut)
	}
	erlCmd := exec.Command(erlBin, "-noshell", "+S", "1:1", "+P", "32768", "+sbwt", "none", "-pa", tmpDir, "-s", driverMod, "run")
	erlCmd.Dir = tmpDir
	erlOut, err := erlCmd.CombinedOutput()
	if err != nil {
		t.Fatalf("erl failed: %v\noutput:\n%s", err, erlOut)
	}
	return string(erlOut)
}

func TestEmitOTPNativeJsonParityLiveBEAM(t *testing.T) {
	p := buildOTPJsonParityProgram(t)
	if vr, diags := ir.Verify(p); !vr.Valid || diags.HasErrors() {
		t.Fatalf("IR verify failed: %v", diags)
	}

	// Compute normative eval canonical JSON strings directly!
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

	out, err := emitotp.Emit(p, emitotp.Options{Module: "otp_json_parity"})
	if err != nil {
		t.Fatalf("emitotp.Emit failed: %v", err)
	}

	driverSrc := fmt.Sprintf(`-module(otp_json_driver).
-export([run/0]).

run() ->
    M = otp_json_parity,
    WantEnv = %s,
    WantErr = %s,
    WantPing = %s,

    Env = #{
        z_id => <<"env-1">>,
        i8_min => -128,
        u8_max => 255,
        signed_min => -9223372036854775808,
        signed_max => 9223372036854775807,
        big_u64 => 18446744073709551615,
        over_f53 => 9007199254740993,
        payload => <<16#de, 16#ad, 16#00, 16#fe>>,
        amount => {fixed, -5, 2},
        zero_fixed => {fixed, 0, 2},
        ts => 1700000000123,
        dur => -4500,
        opt_omit => none,
        opt_keep => none,
        outcome => {ok, 9007199254740993},
        note => missing,
        pair => #{
            left => {'Metric', 7, <<"<ok>&", 15>>},
            right => {'Labeled', <<"urgent">>, 18446744073709551615}
        },
        tup => {ok, true},
        tags => [<<"x">>, <<"y">>],
        meta => #{<<"z">> => -9223372036854775808, <<"a">> => 1}
    },

    %% 1. Canonical byte-for-byte parity with eval.EvalFunc + capacity overflow check.
    {ok, EncEnv} = M:f_encode_envelope(Env),
    case EncEnv =:= WantEnv of
        true -> ok;
        false -> erlang:error({env_encode_mismatch, EncEnv, WantEnv})
    end,
    {err, _} = M:f_encode_envelope_tiny(Env),

    %% 2. Typed roundtrip decode from Utf8 and Bytes + invalid UTF-8 rejection.
    {ok, DecEnv} = M:f_decode_envelope(EncEnv),
    case DecEnv =:= Env of
        true -> ok;
        false -> erlang:error({env_decode_mismatch, DecEnv, Env})
    end,
    {ok, WantEnv} = M:f_encode_envelope(DecEnv),
    {ok, Env} = M:f_decode_envelope_bytes(EncEnv),
    {err, _} = M:f_decode_envelope_bytes(<<16#ff, 16#fe>>),

    %% 3. Choice unit variant, declared "tag" payload field, and negative tag-alias rejection.
    {ok, WantPing} = M:f_encode_event('Ping'),
    {ok, 'Ping'} = M:f_decode_event(WantPing),
    BadEvents = [
        <<"{\"tag\":\"Ping\"}">>,
        <<"{\"tag\":\"Metric\",\"alpha\":\"a\",\"zeta\":1}">>,
        <<"{\"variant\":\"Ping\",\"tag\":\"Ping\"}">>,
        <<"{\"variant\":\"Metric\",\"alpha\":\"a\",\"zeta\":1,\"tag\":\"Metric\"}">>,
        <<"{\"variant\":\"Unknown\"}">>,
        <<"{\"variant\":\"Metric\",\"alpha\":\"a\"}">>,
        <<"{\"variant\":\"Ping\",\"variant\":\"Ping\"}">>,
        <<"{\"variant\":\"Ping\"} trailing">>
    ],
    lists:foreach(fun(B) ->
        case M:f_decode_event(B) of
            {err, _} -> ok;
            Other -> erlang:error({expected_event_err, B, Other})
        end
    end, BadEvents),

    %% 4. Result parity + ambiguous/multi-key/empty/type rejection.
    {ok, WantErr} = M:f_encode_result({err, <<"boom<&>">>}),
    {ok, {err, <<"boom<&>">>}} = M:f_decode_result(WantErr),
    BadResults = [
        <<"{}">>,
        <<"{\"ok\":1,\"err\":\"x\"}">>,
        <<"{\"ok\":1,\"extra\":2}">>,
        <<"{\"err\":\"x\",\"extra\":2}">>,
        <<"{\"other\":1}">>,
        <<"null">>,
        <<"{\"ok\":\"42\"}">>,
        <<"{\"ok\":1.0}">>,
        <<"{\"ok\":1e2}">>,
        <<"{\"ok\":9223372036854775808}">>,
        <<"{\"ok\":-9223372036854775809}">>,
        <<"{\"ok\":1,\"ok\":2}">>,
        <<"{\"ok\":1} 2">>
    ],
    lists:foreach(fun(B) ->
        case M:f_decode_result(B) of
            {err, _} -> ok;
            Other -> erlang:error({expected_result_err, B, Other})
        end
    end, BadResults),

    %% 5. High-precision Fixed decimal decoding (no float64 loss + half_even + overflow).
    {ok, {fixed, 123456789012345678, 2}} = M:f_decode_fixed(<<"1234567890123456.78">>),
    {ok, {fixed, 126, 2}} = M:f_decode_fixed(<<"1.255">>),
    {ok, {fixed, 1, 2}} = M:f_decode_fixed(<<"1e-2">>),
    {err, _} = M:f_decode_fixed(<<"99999999999999999.99">>),
    {err, _} = M:f_decode_fixed(<<"\"12.50\"">>),

    %% 6. JsonValue bounds + decoding from JsonValue (JsonString MUST NOT be re-parsed!).
    {ok, _} = M:f_decode_jv_bounded(<<"[[1]]">>),
    {err, _} = M:f_decode_jv_bounded(<<"[[[1]]]">>),
    {err, _} = M:f_decode_jv_bounded(<<"[1,2,3,4,5,6,7,8]">>),
    {ok, _} = M:f_decode_jv_bounded(<<"1e5">>),
    {ok, _} = M:f_decode_jv_bounded(<<"2E-3\n">>),
    {ok, _} = M:f_decode_jv_bounded(<<"42\t\r\n">>),
    {err, _} = M:f_decode_jv_bounded(<<"1e309">>),
    {err, _} = M:f_decode_jv_bounded(<<"1e500">>),
    {err, _} = M:f_decode_jv_bounded(binary:copy(<<"9">>, 400)),
    {ok, <<"hello">>} = M:f_decode_utf8_from_jv(<<"\"hello\" \t\r\n">>),
    {err, _} = M:f_decode_i64_from_jv(<<"\"42\"">>),
    %% Trailing RFC 8259 whitespace on Envelope MUST succeed.
    {ok, Env} = M:f_decode_envelope(<<WantEnv/binary, " \t\r\n">>),

    %% 7. Duplicate keys, invalid hex, out-of-range ints/bounds, missing required field, trailing token.
    BadEnvs = [
        binary:replace(WantEnv, <<"\"payload\":\"dead00fe\"">>, <<"\"payload\":\"zzzz\"">>),
        binary:replace(WantEnv, <<"\"payload\":\"dead00fe\"">>, <<"\"payload\":\"abc\"">>),
        binary:replace(WantEnv, <<"\"payload\":\"dead00fe\"">>, <<"\"payload\":\"\"">>),
        binary:replace(WantEnv, <<"\"i8_min\":-128">>, <<"\"i8_min\":128">>),
        binary:replace(WantEnv, <<"\"u8_max\":255">>, <<"\"u8_max\":256">>),
        binary:replace(WantEnv, <<"\"big_u64\":18446744073709551615">>, <<"\"big_u64\":18446744073709551616">>),
        binary:replace(WantEnv, <<"\"big_u64\":18446744073709551615">>, <<"\"big_u64\":-1">>),
        binary:replace(WantEnv, <<"\"tags\":[\"x\",\"y\"]">>, <<"\"tags\":[]">>),
        binary:replace(WantEnv, <<"\"meta\":{\"a\":1,\"z\":-9223372036854775808}">>, <<"\"meta\":{\"a\":1,\"a\":2}">>),
        binary:replace(WantEnv, <<"\"doc_id\":\"env-1\",">>, <<>>),
        <<WantEnv/binary, " {}">>
    ],
    lists:foreach(fun(B) ->
        case M:f_decode_envelope(B) of
            {err, _} -> ok;
            Other -> erlang:error({expected_env_err, B, Other})
        end
    end, BadEnvs),

    %% 8. Set encode matches eval JSON array.
    {ok, <<"[1,2,3]">>} = M:f_encode_set([1, 2, 3]),

    io:format("OTP_JSON_PARITY_OK~n"),
    halt(0).
`, erlBinLiteral(wantEnvJSON), erlBinLiteral(wantErrJSON), erlBinLiteral(wantPingJSON))

	erlOut := runLiveOTPModule(t, out, "otp_json_driver", driverSrc)
	if !strings.Contains(erlOut, "OTP_JSON_PARITY_OK") {
		t.Fatalf("missing OTP_JSON_PARITY_OK in:\n%s", erlOut)
	}
}

func TestEmitOTPNativeJsonFariSurfaceParityLiveBEAM(t *testing.T) {
	src := `fari 5
export application surface_json_otp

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
	res, diags := frontend.Compile("surface_json_otp.fari", []byte(src))
	if diags.HasErrors() || res == nil || res.Program == nil {
		t.Fatalf("frontend.Compile failed: diags=%v", diags)
	}
	inJSON := `{"raw":"cafebabe","opt":null,"res":{"ok":9007199254740993},"msg":{"tag":"prod","variant":"Tagged","count":18446744073709551615},"id":"p1"}`
	evalOut, err := eval.EvalFunc(res.Program, "roundtrip_packet", []eval.Value{eval.StringVal(inJSON)}, nil)
	if err != nil || !evalOut.Value.IsOk {
		t.Fatalf("eval roundtrip_packet failed: err=%v val=%+v", err, evalOut.Value)
	}
	wantJSON := evalOut.Value.Inner.StrVal

	out, err := emitotp.Emit(res.Program, emitotp.Options{Module: "surface_json_otp"})
	if err != nil {
		t.Fatalf("emitotp.Emit failed: %v", err)
	}

	driverSrc := fmt.Sprintf(`-module(surface_otp_json_driver).
-export([run/0]).

run() ->
    M = surface_json_otp,
    In = %s,
    Want = %s,
    {ok, Want} = M:f_roundtrip_packet(In),
    {err, _} = M:f_roundtrip_packet(<<"{\"id\":\"p1\",\"msg\":{\"tag\":\"Empty\"},\"opt\":null,\"raw\":\"\",\"res\":{\"ok\":1}}">>),
    {err, _} = M:f_roundtrip_packet(<<"{\"id\":\"p1\",\"msg\":{\"variant\":\"Empty\"},\"opt\":null,\"raw\":\"\",\"res\":{\"ok\":1,\"err\":\"x\"}}">>),
    io:format("OTP_SURFACE_JSON_OK~n"),
    halt(0).
`, erlBinLiteral(inJSON), erlBinLiteral(wantJSON))

	erlOut := runLiveOTPModule(t, out, "surface_otp_json_driver", driverSrc)
	if !strings.Contains(erlOut, "OTP_SURFACE_JSON_OK") {
		t.Fatalf("missing OTP_SURFACE_JSON_OK in:\n%s", erlOut)
	}
}

func TestEmitOTPRejectsUnsupportedJsonTypesAtCompileTime(t *testing.T) {
	s := sp("unsup_otp_json.fari", 55, 4)

	for _, tc := range []struct {
		name string
		fn   ir.FuncDecl
	}{
		{
			name: "decode_set",
			fn: ir.FuncDecl{
				Name: "bad_dec_set", Export: true,
				Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 64), Span: s}},
				Return: ir.TResult(ir.TSet(ir.TInt64(), 8), ir.TUnit()),
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
					Target: ir.EVar("raw", ir.TUtf8(0, 64), s),
					Type:   ir.TResult(ir.TSet(ir.TInt64(), 8), ir.TUnit()), Span: s,
				},
				Span: s,
			},
		},
		{
			name: "decode_queue",
			fn: ir.FuncDecl{
				Name: "bad_dec_queue", Export: true,
				Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 64), Span: s}},
				Return: ir.TResult(ir.TQueue(ir.TInt64(), 8), ir.TUnit()),
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
					Target: ir.EVar("raw", ir.TUtf8(0, 64), s),
					Type:   ir.TResult(ir.TQueue(ir.TInt64(), 8), ir.TUnit()), Span: s,
				},
				Span: s,
			},
		},
		{
			name: "encode_pqueue",
			fn: ir.FuncDecl{
				Name: "bad_enc_pqueue", Export: true,
				Params: []ir.ParamDecl{{Name: "pq", Type: ir.TPQueue(ir.TInt64(), nil, ir.OrderAsc, 8), Span: s}},
				Return: ir.TResult(ir.TUtf8(0, 64), ir.TUnit()),
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
					Target: ir.EVar("pq", ir.TPQueue(ir.TInt64(), nil, ir.OrderAsc, 8), s),
					Type:   ir.TResult(ir.TUtf8(0, 64), ir.TUnit()), Span: s,
				},
				Span: s,
			},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := ir.NewProgram("unsup_otp_json")
			p.Functions = []ir.FuncDecl{tc.fn}
			_, err := emitotp.Emit(p, emitotp.Options{Module: "unsup_otp_json"})
			if err == nil {
				t.Fatalf("expected compile-time rejection for %s, got nil", tc.name)
			}
			if !strings.Contains(err.Error(), "F5-TARGET") || !strings.Contains(err.Error(), "55") {
				t.Fatalf("expected F5-TARGET diagnostic with span line 55 for %s, got: %v", tc.name, err)
			}
		})
	}
}

func TestEmitOTPNativeJsonGen2DefectsLiveBEAM(t *testing.T) {
	s := sp("otp_json_gen2.fari", 8, 1)
	p := ir.NewProgram("otp_json_gen2")
	p.Profile.AllowFloat64 = false
	jvT := ir.TJsonValue(4, 16)
	errStr := ir.TUtf8(0, 128)
	mapPresT := ir.TMap(ir.TUtf8(1, 16), ir.TJsonPresence(ir.TInt64()), 8)
	mapBytesKeyT := ir.TMap(ir.TBytes(1, 8), ir.TInt64(), 8)
	p.Functions = []ir.FuncDecl{
		{
			Name: "dec_jv", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 1024), Span: s}},
			Return: ir.TResult(jvT, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 1024), s),
				Type:   ir.TResult(jvT, errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "dec_jv_val", Export: true,
			Params: []ir.ParamDecl{{Name: "j", Type: jvT, Span: s}},
			Return: ir.TResult(jvT, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("j", jvT, s),
				Type:   ir.TResult(jvT, errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "enc_map_pres", Export: true,
			Params: []ir.ParamDecl{{Name: "m", Type: mapPresT, Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("m", mapPresT, s),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "enc_json_obj_missing", Export: true,
			Params: []ir.ParamDecl{{Name: "p", Type: ir.TJsonPresence(ir.TInt64()), Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: &ir.Expr{
					Kind: ir.ExprJsonLit, JsonKind: ir.JsonObject,
					Fields: []ir.FieldInit{
						{Name: "a", Value: ir.EVar("p", ir.TJsonPresence(ir.TInt64()), s), Span: s},
						{Name: "b", Value: ir.EInt(7, ir.TInt64(), s), Span: s},
					},
					Type: jvT, Span: s,
				},
				Type: ir.TResult(ir.TUtf8(0, 256), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "enc_map_bytes_key", Export: true,
			Params: []ir.ParamDecl{{Name: "m", Type: mapBytesKeyT, Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 256), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
				Target: ir.EVar("m", mapBytesKeyT, s),
				Type:   ir.TResult(ir.TUtf8(0, 256), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "dec_map_bytes_key", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 256), Span: s}},
			Return: ir.TResult(mapBytesKeyT, errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 256), s),
				Type:   ir.TResult(mapBytesKeyT, errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "dec_u1", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 64), Span: s}},
			Return: ir.TResult(ir.TUtf8(0, 1), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 64), s),
				Type:   ir.TResult(ir.TUtf8(0, 1), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "dec_b1", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 64), Span: s}},
			Return: ir.TResult(ir.TBytes(0, 1), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 64), s),
				Type:   ir.TResult(ir.TBytes(0, 1), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "dec_fixed2", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 2048), Span: s}},
			Return: ir.TResult(ir.TFixed(2, 18, ir.RoundHalfEven), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 2048), s),
				Type:   ir.TResult(ir.TFixed(2, 18, ir.RoundHalfEven), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "dec_fixed2_ceil", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 2048), Span: s}},
			Return: ir.TResult(ir.TFixed(2, 18, ir.RoundCeil), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 2048), s),
				Type:   ir.TResult(ir.TFixed(2, 18, ir.RoundCeil), errStr), Span: s,
			},
			Span: s,
		},
		{
			Name: "dec_fixed2_floor", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 2048), Span: s}},
			Return: ir.TResult(ir.TFixed(2, 18, ir.RoundFloor), errStr),
			Body: &ir.Expr{
				Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
				Target: ir.EVar("raw", ir.TUtf8(0, 2048), s),
				Type:   ir.TResult(ir.TFixed(2, 18, ir.RoundFloor), errStr), Span: s,
			},
			Span: s,
		},
	}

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

	out, err := emitotp.Emit(p, emitotp.Options{Module: "otp_json_gen2"})
	if err != nil {
		t.Fatalf("emitotp.Emit failed: %v", err)
	}

	// Confirm generated OTP decoders enforce byte_size =< MaxL unconditionally (no MaxL =:= 0 bypass).
	erlText := string(out.Erlang)
	if strings.Contains(erlText, "MaxL =:= 0 orelse byte_size") {
		t.Fatalf("generated Erlang must enforce utf8/bytes MaxL unconditionally without MaxL =:= 0 bypass")
	}

	driverSrc := fmt.Sprintf(`-module(otp_json_gen2_driver).
-export([run/0]).

run() ->
    M = otp_json_gen2,
    WantMapPres = %s,
    WantObjMissing = %s,

    %% Defect 1: trailing RFC 8259 whitespace accepted; trailing token rejected.
    {ok, 42} = M:f_dec_jv(<<"42\n">>),
    {ok, 42} = M:f_dec_jv(<<"42 \t\r\n">>),
    {ok, true} = M:f_dec_jv(<<"true\t">>),
    {ok, #{<<"a">> := 1}} = M:f_dec_jv(<<"{\"a\":1} \r\n">>),
    {err, _} = M:f_dec_jv(<<"42 1">>),

    %% Defect 2: finite exponent numbers accepted (including direct fari_json_dec without '.'); 10^400 & 1e309 rejected.
    {ok, _} = M:f_dec_jv(<<"1e5">>),
    {ok, _} = M:f_dec_jv(<<"2E-3">>),
    {ok, _} = M:f_dec_jv_val({fari_json_dec, <<"1e5">>}),
    {ok, _} = M:f_dec_jv_val({fari_json_dec, <<"2E-3">>}),
    {err, _} = M:f_dec_jv(<<"1e309">>),
    {err, _} = M:f_dec_jv(binary:copy(<<"9">>, 400)),
    {err, _} = M:f_dec_jv_val({fari_json_dec, <<"1e309">>}),
    {err, _} = M:f_dec_jv_val({fari_json_dec, <<"NaN">>}),

    %% Defect 4: Missing in Map and JsonObject encodes as null matching eval.
    {ok, WantMapPres} = M:f_enc_map_pres(#{<<"a">> => missing, <<"b">> => null, <<"c">> => {value, 7}}),
    {ok, WantObjMissing} = M:f_enc_json_obj_missing(missing),

    %% Defect 4: Non-Utf8 Map key encode (hex for Bytes) and decode rejection when non-empty.
    {ok, <<"{\"0xdead\":1}">>} = M:f_enc_map_bytes_key(#{<<16#de, 16#ad>> => 1}),
    {ok, #{}} = M:f_dec_map_bytes_key(<<"{}">>),
    {err, _} = M:f_dec_map_bytes_key(<<"{\"dead\":1}">>),

    %% Defect 5: tight Utf8/Bytes max enforcement.
    {ok, <<"a">>} = M:f_dec_u1(<<"\"a\"">>),
    {err, _} = M:f_dec_u1(<<"\"ab\"">>),
    {ok, <<16#aa>>} = M:f_dec_b1(<<"\"aa\"">>),
    {err, _} = M:f_dec_b1(<<"\"aabb\"">>),

    %% Gen-3 regression: long-lexeme Fixed decimals with -Exp10 > 1000 & sub-0.1 rounding parity with eval.
    Long12 = <<"12.", (binary:copy(<<"0">>, 1003))/binary>>,
    LongOverflow = <<(binary:copy(<<"9">>, 100))/binary, ".", (binary:copy(<<"0">>, 1003))/binary>>,
    LongHalf = <<"5", (binary:copy(<<"0">>, 999))/binary, ".000e-1000">>,
    {ok, {fixed, 1200, 2}} = M:f_dec_fixed2(Long12),
    {err, _} = M:f_dec_fixed2(LongOverflow),
    {ok, {fixed, 50, 2}} = M:f_dec_fixed2(LongHalf),
    {ok, {fixed, 0, 2}} = M:f_dec_fixed2(<<"1e-1000">>),
    {ok, {fixed, 1, 2}} = M:f_dec_fixed2_ceil(<<"1e-1000">>),
    {ok, {fixed, -1, 2}} = M:f_dec_fixed2_floor(<<"-1e-1000">>),

    io:format("OTP_GEN2_PARITY_OK~n"),
    halt(0).
`, erlBinLiteral(evalMapPres.Value.Inner.StrVal), erlBinLiteral(evalObjMissing.Value.Inner.StrVal))

	erlOut := runLiveOTPModule(t, out, "otp_json_gen2_driver", driverSrc)
	if !strings.Contains(erlOut, "OTP_GEN2_PARITY_OK") {
		t.Fatalf("missing OTP_GEN2_PARITY_OK in:\n%s", erlOut)
	}
}
