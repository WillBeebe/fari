package profiles

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// fariHandlerParitySource exercises real surface-syntax .fari handlers compiled through
// frontend.Compile -> ir.Verify -> caps.Admit -> profiles.Generate -> go vet + go test -race,
// and compares every single result and error directly against fari5app/eval:
//   - Option.unwrap_or(x) with Some, None, eager fallback error propagation, and LHS snapshot
//   - Positional Choice constructors (unit, single-field, multi-field) returning HTTP 200
//   - Positional Choice match patterns (constant discrimination, variable binding, multi-field)
//   - seq_append and str_concat typed as Result<..., E> (both Ok and capacity-exceeded Err)
//   - Result `?` propagation inside a route handler
//   - Left-to-right operand snapshotting (`x + do x = 2i64; x end`, record fields)
//   - Required vs optional GET/DELETE query parameter enforcement
const fariHandlerParitySource = `fari 5

export application handler_parity

profile
    name "handler_parity_p4"
    max_loop_steps 1024
    max_alloc_bytes 1048576
    max_call_depth 32
    max_type_nodes 16384
    max_actors 16
    max_pending_tickets 32
    allow_float64 false
    require_serializable_checkpoints true
end

export choice OrderDecision
    Pending
    Accepted(total: UInt64)
    Rejected(reason: Utf8<1, 64>)
    Deferred(reason: Utf8<1, 64>, retry_sec: UInt32)
end

export record UnwrapRequest
    opt_val: Option<UInt64> omit_if_missing
    a: UInt64
    b: UInt64
end

export record UnwrapResponse
    value: UInt64
end

export record UnwrapMutRequest
    opt_val: Option<UInt64> omit_if_missing
    fallback: UInt64
end

export record UnwrapMutResponse
    value: UInt64
    still_some: Bool
end

export record DecideRequest
    kind: Utf8<1, 32>
    amount: UInt64
end

export record ClassifyRequest
    decision: OrderDecision
end

export record ClassifyResponse
    bucket: Utf8<1, 32>
    code: UInt32
    detail: Utf8<0, 64>
end

export record AppendRequest
    items: Seq<UInt64, 0, 2>
    next_item: UInt64
end

export record AppendResponse
    ok: Bool
    items: Seq<UInt64, 0, 2>
    err_msg: Utf8<0, 128>
end

export record AppendPropResponse
    items: Seq<UInt64, 0, 2>
end

export record ConcatRequest
    left: Utf8<0, 8>
    right: Utf8<0, 8>
end

export record ConcatResponse
    ok: Bool
    value: Utf8<0, 8>
    err_msg: Utf8<0, 128>
end

export record EvalPair
    first: Int64
    second: Int64
end

export record OrderEvalRequest
    start: Int64
end

export record OrderEvalResponse
    sum: Int64
    first: Int64
    second: Int64
end

export record LookupQueryRequest
    min_score: UInt64
    tag: Option<Utf8<1, 32>> omit_if_missing
end

export record LookupQueryResponse
    min_score: UInt64
    has_tag: Bool
end

export record ParityErr
    code: Utf8<1, 64>
    message: Utf8<1, 256>
    retryable: Bool
end

export fn handle_unwrap(req: UnwrapRequest) -> UnwrapResponse
    let v: UInt64 = req.opt_val.unwrap_or(req.a + req.b)
    UnwrapResponse { value: v }
end

export fn handle_unwrap_mut(req: UnwrapMutRequest) -> UnwrapMutResponse
    let mut o: Option<UInt64> = req.opt_val
    let v: UInt64 = o.unwrap_or(do
        o = None
        req.fallback
    end)
    UnwrapMutResponse { value: v, still_some: o.is_some() }
end

export fn handle_decide(req: DecideRequest) -> OrderDecision
    match req.kind
        "reject" -> Rejected("out_of_stock")
        "accept" -> Accepted(req.amount)
        "defer" -> Deferred("rate_limited", 30u32)
        _ -> Pending
    end
end

export fn handle_classify(req: ClassifyRequest) -> ClassifyResponse
    match req.decision
        Rejected("out_of_stock") -> ClassifyResponse { bucket: "inventory", code: 10u32, detail: "oos" }
        Rejected(reason) -> ClassifyResponse { bucket: "rejected_other", code: 20u32, detail: reason }
        Accepted(total) -> ClassifyResponse { bucket: "ok", code: 1u32, detail: "accepted" }
        Deferred("rate_limited", secs) -> ClassifyResponse { bucket: "retry_rl", code: secs, detail: "rl" }
        Deferred(why, secs) -> ClassifyResponse { bucket: "retry_other", code: secs, detail: why }
        Pending -> ClassifyResponse { bucket: "pending", code: 0u32, detail: "wait" }
    end
end

export fn handle_append(req: AppendRequest) -> AppendResponse
    let res: Result<Seq<UInt64, 0, 2>, Utf8<1, 128>> = req.items.append(req.next_item)
    match res
        Ok(xs) -> AppendResponse { ok: true, items: xs, err_msg: "" }
        Err(msg) -> AppendResponse { ok: false, items: [], err_msg: msg }
    end
end

export fn handle_append_prop(req: AppendRequest) -> Result<AppendPropResponse, Utf8<1, 128>>
    let res: Result<Seq<UInt64, 0, 2>, Utf8<1, 128>> = req.items.append(req.next_item)
    let xs: Seq<UInt64, 0, 2> = res?
    Ok(AppendPropResponse { items: xs })
end

export fn handle_concat(req: ConcatRequest) -> ConcatResponse
    let res: Result<Utf8<0, 8>, Utf8<1, 128>> = req.left.concat(req.right)
    match res
        Ok(s) -> ConcatResponse { ok: true, value: s, err_msg: "" }
        Err(msg) -> ConcatResponse { ok: false, value: "", err_msg: msg }
    end
end

export fn handle_eval_order(req: OrderEvalRequest) -> OrderEvalResponse
    let mut x: Int64 = req.start
    let sum: Int64 = x + do
        x = 2i64
        x
    end
    let mut y: Int64 = req.start
    let pair: EvalPair = EvalPair {
        first: y,
        second: do
            y = 5i64
            y
        end
    }
    OrderEvalResponse { sum: sum, first: pair.first, second: pair.second }
end

export fn handle_lookup_query(req: LookupQueryRequest) -> LookupQueryResponse
    LookupQueryResponse { min_score: req.min_score, has_tag: req.tag.is_some() }
end

export record CheckVRequest
    v: Int64
end

export record CheckVResponse
    positive: Bool
end

export fn check_v(v: Int64) -> Bool
    v > 0i64
end

export fn handle_v_route(v: CheckVRequest) -> CheckVResponse
    CheckVResponse { positive: check_v(v.v) }
end

export fn check_shadow_params(err: Int64, p_err: Int64, fmt: Int64, strings: Bool, _zero: Int64, _fariRes: Int64, _fariErr: Int64) -> Bool
    if strings then
        (err + p_err + fmt + _zero + _fariRes + _fariErr) > 0i64
    else
        false
    end
end

export fn slice_check(xs: Seq<Int64, 0, 4>, len: Int64) -> Int64
    let n: UInt64 = xs.len()
    if n > 0u64 then
        len + 1i64
    else
        len
    end
end

export fn slice_append_check(xs: Seq<Int64, 0, 4>, append: Int64, copy: Int64, make: Int64, cap: Int64) -> Result<Seq<Int64, 0, 4>, Utf8<1, 128>>
    xs.append(append + copy + make + cap)
end

export fn guard(panic: Int64) -> Int64
    panic + 1i64
end

export fn tag_ok(string: Int64, s: Utf8<1, 8>, bool: Bool, int64: Int64, uint64: UInt64) -> Bool
    if bool then
        string > 0i64 && int64 >= 0i64 && uint64 == 1u64 && s == "ok"
    else
        false
    end
end

export record PathOrderRequest
    order_id: Utf8<1, 32>
    qty: UInt64
end

export record PathOrderResponse
    order_id: Utf8<1, 32>
    qty: UInt64
end

export fn handle_path_order(req: PathOrderRequest) -> PathOrderResponse
    PathOrderResponse { order_id: req.order_id, qty: req.qty }
end

service parity_api
    version "1.0.0"
    limits max_steps 512 max_alloc_bytes 262144 max_output_bytes 262144
    route unwrap POST "/v1/unwrap" input UnwrapRequest output UnwrapResponse error ParityErr handler handle_unwrap
    route unwrap_mut POST "/v1/unwrap_mut" input UnwrapMutRequest output UnwrapMutResponse error ParityErr handler handle_unwrap_mut
    route decide POST "/v1/decide" input DecideRequest output OrderDecision error ParityErr handler handle_decide
    route classify POST "/v1/classify" input ClassifyRequest output ClassifyResponse error ParityErr handler handle_classify
    route append_items POST "/v1/append" input AppendRequest output AppendResponse error ParityErr handler handle_append
    route append_prop POST "/v1/append_prop" input AppendRequest output AppendPropResponse error ParityErr handler handle_append_prop
    route concat_str POST "/v1/concat" input ConcatRequest output ConcatResponse error ParityErr handler handle_concat
    route eval_order POST "/v1/eval_order" input OrderEvalRequest output OrderEvalResponse error ParityErr handler handle_eval_order
    route lookup_query GET "/v1/lookup" input LookupQueryRequest output LookupQueryResponse error ParityErr handler handle_lookup_query
    route check_v POST "/v1/check_v" input CheckVRequest output CheckVResponse error ParityErr handler handle_v_route
    route path_order POST "/v1/orders/{order_id}" input PathOrderRequest output PathOrderResponse error ParityErr handler handle_path_order
end

client parity_sdk
    service parity_api
    endpoint lookup_query route lookup_query input LookupQueryRequest output LookupQueryResponse error ParityErr retry max_attempts 1 initial_backoff 0 ms max_backoff 0 ms backoff fixed idempotent_only true timeout 1000 ms
end
`

func TestFariSurfaceHandlersCompileVetAndMatchEval(t *testing.T) {
	cr, fDiags := frontend.Compile("handler_parity.fari", []byte(fariHandlerParitySource))
	if fDiags.HasErrors() || cr == nil || cr.Program == nil {
		t.Fatalf("frontend.Compile(handler_parity.fari) failed:\n%s", fDiags.Error())
	}
	prog := cr.Program
	if vr, diags := ir.Verify(prog); diags.HasErrors() || !vr.Valid {
		t.Fatalf("ir.Verify(handler_parity.fari) failed:\n%s", diags.Error())
	}
	if rep, diags := caps.Admit(prog, caps.TargetGoApp); diags.HasErrors() || !rep.Admitted {
		t.Fatalf("caps.Admit(handler_parity.fari) failed:\n%s", diags.Error())
	}

	// Step 1: Verify exact ground-truth outputs and errors directly in fari5app/eval.
	mustEval := func(fn string, arg eval.Value) eval.Value {
		t.Helper()
		res, err := eval.EvalFunc(prog, fn, []eval.Value{arg}, nil)
		if err != nil {
			t.Fatalf("eval.EvalFunc(%s) failed: %v", fn, err)
		}
		return res.Value
	}
	mustEvalErr := func(fn string, arg eval.Value) {
		t.Helper()
		if res, err := eval.EvalFunc(prog, fn, []eval.Value{arg}, nil); err == nil {
			t.Fatalf("expected eval error for %s, got %+v", fn, res.Value)
		}
	}
	fieldOf := func(v eval.Value, name string) eval.Value {
		t.Helper()
		fv, ok := v.Field(name)
		if !ok {
			t.Fatalf("missing field %q on %v", name, v)
		}
		return fv
	}

	// 1a. Option.unwrap_or: Some, None, eager fallback overflow error, and LHS snapshot + fallback mutation.
	vUnwrapSome := mustEval("handle_unwrap", eval.RecordVal("UnwrapRequest",
		eval.NamedValue{Name: "opt_val", Value: eval.OptionSome(eval.UInt64Val(10))},
		eval.NamedValue{Name: "a", Value: eval.UInt64Val(20)},
		eval.NamedValue{Name: "b", Value: eval.UInt64Val(30)},
	))
	if got := fieldOf(vUnwrapSome, "value").UintVal; got != 10 {
		t.Fatalf("eval handle_unwrap(Some(10)) = %d, want 10", got)
	}
	vUnwrapNone := mustEval("handle_unwrap", eval.RecordVal("UnwrapRequest",
		eval.NamedValue{Name: "opt_val", Value: eval.OptionNone()},
		eval.NamedValue{Name: "a", Value: eval.UInt64Val(20)},
		eval.NamedValue{Name: "b", Value: eval.UInt64Val(30)},
	))
	if got := fieldOf(vUnwrapNone, "value").UintVal; got != 50 {
		t.Fatalf("eval handle_unwrap(None) = %d, want 50", got)
	}
	// Overflow in fallback MUST fail even when opt_val is Some(10)!
	mustEvalErr("handle_unwrap", eval.RecordVal("UnwrapRequest",
		eval.NamedValue{Name: "opt_val", Value: eval.OptionSome(eval.UInt64Val(10))},
		eval.NamedValue{Name: "a", Value: eval.UInt64Val(9223372036854775808)},
		eval.NamedValue{Name: "b", Value: eval.UInt64Val(9223372036854775808)},
	))
	vUnwrapMut := mustEval("handle_unwrap_mut", eval.RecordVal("UnwrapMutRequest",
		eval.NamedValue{Name: "opt_val", Value: eval.OptionSome(eval.UInt64Val(7))},
		eval.NamedValue{Name: "fallback", Value: eval.UInt64Val(55)},
	))
	if fieldOf(vUnwrapMut, "value").UintVal != 7 || fieldOf(vUnwrapMut, "still_some").BoolVal {
		t.Fatalf("eval handle_unwrap_mut(Some(7), 55) = %v, want value=7 still_some=false", vUnwrapMut)
	}

	// 1b. Positional Choice constructors.
	vRej := mustEval("handle_decide", eval.RecordVal("DecideRequest",
		eval.NamedValue{Name: "kind", Value: eval.StringVal("reject")},
		eval.NamedValue{Name: "amount", Value: eval.UInt64Val(0)},
	))
	if vRej.Variant != "Rejected" || fieldOf(vRej, "reason").StrVal != "out_of_stock" {
		t.Fatalf("eval handle_decide(reject) = %v", vRej)
	}
	vDef := mustEval("handle_decide", eval.RecordVal("DecideRequest",
		eval.NamedValue{Name: "kind", Value: eval.StringVal("defer")},
		eval.NamedValue{Name: "amount", Value: eval.UInt64Val(0)},
	))
	if vDef.Variant != "Deferred" || fieldOf(vDef, "reason").StrVal != "rate_limited" || fieldOf(vDef, "retry_sec").UintVal != 30 {
		t.Fatalf("eval handle_decide(defer) = %v", vDef)
	}

	// 1c. Positional Choice match patterns (constant vs variable arm discrimination).
	vClsOOS := mustEval("handle_classify", eval.RecordVal("ClassifyRequest",
		eval.NamedValue{Name: "decision", Value: vRej},
	))
	if fieldOf(vClsOOS, "bucket").StrVal != "inventory" || fieldOf(vClsOOS, "code").UintVal != 10 {
		t.Fatalf("eval handle_classify(Rejected(out_of_stock)) = %v", vClsOOS)
	}
	vClsFraud := mustEval("handle_classify", eval.RecordVal("ClassifyRequest",
		eval.NamedValue{Name: "decision", Value: eval.ChoiceVal("OrderDecision", "Rejected", 3, eval.NamedValue{Name: "reason", Value: eval.StringVal("fraud")})},
	))
	if fieldOf(vClsFraud, "bucket").StrVal != "rejected_other" || fieldOf(vClsFraud, "detail").StrVal != "fraud" {
		t.Fatalf("eval handle_classify(Rejected(fraud)) = %v", vClsFraud)
	}
	vClsDefRL := mustEval("handle_classify", eval.RecordVal("ClassifyRequest",
		eval.NamedValue{Name: "decision", Value: vDef},
	))
	if fieldOf(vClsDefRL, "bucket").StrVal != "retry_rl" || fieldOf(vClsDefRL, "code").UintVal != 30 {
		t.Fatalf("eval handle_classify(Deferred(rate_limited,30)) = %v", vClsDefRL)
	}
	vClsDefOther := mustEval("handle_classify", eval.RecordVal("ClassifyRequest",
		eval.NamedValue{Name: "decision", Value: eval.ChoiceVal("OrderDecision", "Deferred", 4,
			eval.NamedValue{Name: "reason", Value: eval.StringVal("maint")},
			eval.NamedValue{Name: "retry_sec", Value: eval.UInt32Val(90)},
		)},
	))
	if fieldOf(vClsDefOther, "bucket").StrVal != "retry_other" || fieldOf(vClsDefOther, "detail").StrVal != "maint" || fieldOf(vClsDefOther, "code").UintVal != 90 {
		t.Fatalf("eval handle_classify(Deferred(maint,90)) = %v", vClsDefOther)
	}

	// 1d. seq_append and str_concat typed as Result<..., E> (Ok and capacity-exceeded Err).
	vAppOk := mustEval("handle_append", eval.RecordVal("AppendRequest",
		eval.NamedValue{Name: "items", Value: eval.SeqVal(2, eval.UInt64Val(10))},
		eval.NamedValue{Name: "next_item", Value: eval.UInt64Val(20)},
	))
	if !fieldOf(vAppOk, "ok").BoolVal || len(fieldOf(vAppOk, "items").Elems) != 2 {
		t.Fatalf("eval handle_append(ok) = %v", vAppOk)
	}
	vAppErr := mustEval("handle_append", eval.RecordVal("AppendRequest",
		eval.NamedValue{Name: "items", Value: eval.SeqVal(2, eval.UInt64Val(10), eval.UInt64Val(20))},
		eval.NamedValue{Name: "next_item", Value: eval.UInt64Val(30)},
	))
	if fieldOf(vAppErr, "ok").BoolVal || fieldOf(vAppErr, "err_msg").StrVal != "E-BOUNDS: seq_append capacity exceeded" {
		t.Fatalf("eval handle_append(err) = %v", vAppErr)
	}

	vCatOk := mustEval("handle_concat", eval.RecordVal("ConcatRequest",
		eval.NamedValue{Name: "left", Value: eval.StringVal("hi")},
		eval.NamedValue{Name: "right", Value: eval.StringVal("!")},
	))
	if !fieldOf(vCatOk, "ok").BoolVal || fieldOf(vCatOk, "value").StrVal != "hi!" {
		t.Fatalf("eval handle_concat(ok) = %v", vCatOk)
	}
	vCatErr := mustEval("handle_concat", eval.RecordVal("ConcatRequest",
		eval.NamedValue{Name: "left", Value: eval.StringVal("12345")},
		eval.NamedValue{Name: "right", Value: eval.StringVal("6789")},
	))
	if fieldOf(vCatErr, "ok").BoolVal || fieldOf(vCatErr, "err_msg").StrVal != "E-BOUNDS: concat byte length out of bounds" {
		t.Fatalf("eval handle_concat(err) = %v", vCatErr)
	}

	// 1e. Left-operand evaluation order with mutation (`x + do x = 2i64; x end`).
	vOrd := mustEval("handle_eval_order", eval.RecordVal("OrderEvalRequest",
		eval.NamedValue{Name: "start", Value: eval.Int64Val(10)},
	))
	if fieldOf(vOrd, "sum").IntVal != 12 || fieldOf(vOrd, "first").IntVal != 10 || fieldOf(vOrd, "second").IntVal != 5 {
		t.Fatalf("eval handle_eval_order(10) = %v, want sum=12 first=10 second=5", vOrd)
	}

	// Step 2: Generate standalone P4 module, go vet it, and execute go test -race verifying
	// exact behavioral parity across both direct Fn*Checked calls and HTTP service dispatch!
	bundle, gDiags := Generate(prog, Options{
		PackageName: "handlerparity",
		Profiles:    []ProfileKind{ProfileService, ProfileClient},
	})
	if gDiags.HasErrors() {
		t.Fatalf("Generate(handler_parity) failed:\n%s", gDiags.Error())
	}
	modDir := t.TempDir()
	writeStandaloneGoMod(t, modDir, "example.com/handlerparity")
	if err := bundle.WriteToDir(modDir); err != nil {
		t.Fatalf("WriteToDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(modDir, "handler_parity_driver_test.go"), []byte(generatedFariHandlerParityDriver), 0o644); err != nil {
		t.Fatalf("write driver: %v", err)
	}
	if vetOut, err := runOfflineGo(modDir, "vet", "./..."); err != nil {
		t.Fatalf("handler_parity go vet failed: %v\n%s", err, vetOut)
	}
	testOut, err := runOfflineGo(modDir, "test", "-v", "-race", "-count=1", "./...")
	if err != nil {
		t.Fatalf("handler_parity go test -race failed: %v\n%s", err, testOut)
	}
	t.Logf("handler_parity standalone output:\n%s", testOut)
}

const generatedFariHandlerParityDriver = `package handlerparity

import (
	"context"
	"encoding/json"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestGeneratedFariHandlersMatchEval(t *testing.T) {
	ctx := context.Background()
	svc, err := NewParityAPI(DefaultParityAPIHandlers{}, nil, NewTraceRecorder())
	if err != nil {
		t.Fatalf("NewParityAPI: %v", err)
	}

	// 1. Option.unwrap_or: Some, None, eager fallback overflow (HTTP 400), and LHS snapshot + fallback mutation.
	rSome := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/unwrap",
		Body: []byte("{\"opt_val\":10,\"a\":20,\"b\":30}"),
	})
	if rSome.Status != 200 {
		t.Fatalf("POST /v1/unwrap(Some) status=%d body=%s", rSome.Status, string(rSome.Body))
	}
	var uSome UnwrapResponse
	if err := DecodeStrictJSON(rSome.Body, &uSome); err != nil || uSome.Value != 10 {
		t.Fatalf("unwrap(Some(10)) = (%+v, %v), want 10", uSome, err)
	}
	rNone := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/unwrap",
		Body: []byte("{\"a\":20,\"b\":30}"),
	})
	if rNone.Status != 200 {
		t.Fatalf("POST /v1/unwrap(None) status=%d body=%s", rNone.Status, string(rNone.Body))
	}
	var uNone UnwrapResponse
	if err := DecodeStrictJSON(rNone.Body, &uNone); err != nil || uNone.Value != 50 {
		t.Fatalf("unwrap(None) = (%+v, %v), want 50", uNone, err)
	}
	rOv := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/unwrap",
		Body: []byte("{\"opt_val\":10,\"a\":9223372036854775808,\"b\":9223372036854775808}"),
	})
	if rOv.Status != 400 || rOv.Error == nil || rOv.Error.Code != ErrCodeValidation {
		t.Fatalf("expected 400 VALIDATION_ERROR for eager unwrap_or fallback overflow, got status=%d body=%s", rOv.Status, string(rOv.Body))
	}
	rMut := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/unwrap_mut",
		Body: []byte("{\"opt_val\":7,\"fallback\":55}"),
	})
	if rMut.Status != 200 {
		t.Fatalf("POST /v1/unwrap_mut status=%d body=%s", rMut.Status, string(rMut.Body))
	}
	var uMut UnwrapMutResponse
	if err := DecodeStrictJSON(rMut.Body, &uMut); err != nil || uMut.Value != 7 || uMut.StillSome {
		t.Fatalf("unwrap_mut(Some(7), 55) = (%+v, %v), want value=7 still_some=false", uMut, err)
	}

	// 2. Positional Choice constructors MUST preserve payload and return HTTP 200 (never 500 missing payload).
	for _, tc := range []struct {
		kind    string
		amount  uint64
		wantTag string
		wantSub string
	}{
		{"reject", 0, "Rejected", "\"reason\":\"out_of_stock\""},
		{"accept", 450, "Accepted", "\"total\":450"},
		{"defer", 0, "Deferred", "\"retry_sec\":30"},
		{"other", 0, "Pending", "\"tag\":\"Pending\""},
	} {
		body, _ := CanonicalJSON(DecideRequest{Kind: tc.kind, Amount: tc.amount})
		resp := svc.Dispatch(ctx, DispatchRequest{Method: "POST", Path: "/v1/decide", Body: body})
		if resp.Status != 200 {
			t.Fatalf("POST /v1/decide(%s) status=%d body=%s", tc.kind, resp.Status, string(resp.Body))
		}
		if !strings.Contains(string(resp.Body), tc.wantSub) {
			t.Fatalf("POST /v1/decide(%s) body=%s missing %s", tc.kind, string(resp.Body), tc.wantSub)
		}
		var dec OrderDecision
		if err := DecodeStrictJSON(resp.Body, &dec); err != nil || dec.Tag != tc.wantTag || dec.Validate() != nil {
			t.Fatalf("POST /v1/decide(%s) decode/validate failed: dec=%+v err=%v", tc.kind, dec, err)
		}
	}

	// 3. Positional Choice patterns: constant discrimination & variable binding across all variants.
	for _, tc := range []struct {
		dec        OrderDecision
		wantBucket string
		wantCode   uint32
		wantDetail string
	}{
		{OrderDecision{Tag: OrderDecisionTagRejected, Rejected: &OrderDecisionRejectedPayload{Reason: "out_of_stock"}}, "inventory", 10, "oos"},
		{OrderDecision{Tag: OrderDecisionTagRejected, Rejected: &OrderDecisionRejectedPayload{Reason: "fraud"}}, "rejected_other", 20, "fraud"},
		{OrderDecision{Tag: OrderDecisionTagAccepted, Accepted: &OrderDecisionAcceptedPayload{Total: 500}}, "ok", 1, "accepted"},
		{OrderDecision{Tag: OrderDecisionTagDeferred, Deferred: &OrderDecisionDeferredPayload{Reason: "rate_limited", RetrySec: 45}}, "retry_rl", 45, "rl"},
		{OrderDecision{Tag: OrderDecisionTagDeferred, Deferred: &OrderDecisionDeferredPayload{Reason: "maint", RetrySec: 90}}, "retry_other", 90, "maint"},
		{OrderDecision{Tag: OrderDecisionTagPending}, "pending", 0, "wait"},
	} {
		body, _ := CanonicalJSON(ClassifyRequest{Decision: tc.dec})
		resp := svc.Dispatch(ctx, DispatchRequest{Method: "POST", Path: "/v1/classify", Body: body})
		if resp.Status != 200 {
			t.Fatalf("POST /v1/classify(%+v) status=%d body=%s", tc.dec, resp.Status, string(resp.Body))
		}
		var out ClassifyResponse
		if err := DecodeStrictJSON(resp.Body, &out); err != nil {
			t.Fatalf("decode classify response: %v", err)
		}
		if out.Bucket != tc.wantBucket || out.Code != tc.wantCode || out.Detail != tc.wantDetail {
			t.Fatalf("classify(%+v) = %+v, want bucket=%q code=%d detail=%q", tc.dec, out, tc.wantBucket, tc.wantCode, tc.wantDetail)
		}
	}

	// 4. seq_append and str_concat typed as Result<..., E> (both Ok and capacity-exceeded Err) + propagate operator.
	rAppOk := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/append",
		Body: []byte("{\"items\":[10],\"next_item\":20}"),
	})
	if rAppOk.Status != 200 {
		t.Fatalf("POST /v1/append(ok) status=%d body=%s", rAppOk.Status, string(rAppOk.Body))
	}
	var aOk AppendResponse
	if err := DecodeStrictJSON(rAppOk.Body, &aOk); err != nil || !aOk.Ok || len(aOk.Items) != 2 || aOk.Items[1] != 20 {
		t.Fatalf("append(ok) = (%+v, %v)", aOk, err)
	}
	rAppErr := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/append",
		Body: []byte("{\"items\":[10,20],\"next_item\":30}"),
	})
	if rAppErr.Status != 200 {
		t.Fatalf("POST /v1/append(err) status=%d body=%s", rAppErr.Status, string(rAppErr.Body))
	}
	var aErr AppendResponse
	if err := DecodeStrictJSON(rAppErr.Body, &aErr); err != nil || aErr.Ok || aErr.ErrMsg != "E-BOUNDS: seq_append capacity exceeded" {
		t.Fatalf("append(err) = (%+v, %v), want exact eval ErrMsg", aErr, err)
	}

	// Route returning Result via propagate: Ok -> 200, Err -> 400.
	rPropOk := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/append_prop",
		Body: []byte("{\"items\":[1],\"next_item\":2}"),
	})
	if rPropOk.Status != 200 {
		t.Fatalf("POST /v1/append_prop(ok) status=%d body=%s", rPropOk.Status, string(rPropOk.Body))
	}
	rPropErr := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/append_prop",
		Body: []byte("{\"items\":[1,2],\"next_item\":3}"),
	})
	if rPropErr.Status != 400 || !strings.Contains(string(rPropErr.Body), "seq_append capacity exceeded") {
		t.Fatalf("POST /v1/append_prop(err) status=%d body=%s, want 400", rPropErr.Status, string(rPropErr.Body))
	}

	rCatOk := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/concat",
		Body: []byte("{\"left\":\"hi\",\"right\":\"!\"}"),
	})
	if rCatOk.Status != 200 {
		t.Fatalf("POST /v1/concat(ok) status=%d body=%s", rCatOk.Status, string(rCatOk.Body))
	}
	var cOk ConcatResponse
	if err := DecodeStrictJSON(rCatOk.Body, &cOk); err != nil || !cOk.Ok || cOk.Value != "hi!" {
		t.Fatalf("concat(ok) = (%+v, %v)", cOk, err)
	}
	rCatErr := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/concat",
		Body: []byte("{\"left\":\"12345\",\"right\":\"6789\"}"),
	})
	if rCatErr.Status != 200 {
		t.Fatalf("POST /v1/concat(err) status=%d body=%s", rCatErr.Status, string(rCatErr.Body))
	}
	var cErr ConcatResponse
	if err := DecodeStrictJSON(rCatErr.Body, &cErr); err != nil || cErr.Ok || cErr.ErrMsg != "E-BOUNDS: concat byte length out of bounds" {
		t.Fatalf("concat(err) = (%+v, %v), want exact eval ErrMsg", cErr, err)
	}

	// 5. Left-operand evaluation order with mutation (x + do x = 2i64; x end).
	rOrd := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST", Path: "/v1/eval_order",
		Body: []byte("{\"start\":10}"),
	})
	if rOrd.Status != 200 {
		t.Fatalf("POST /v1/eval_order status=%d body=%s", rOrd.Status, string(rOrd.Body))
	}
	var oResp OrderEvalResponse
	if err := json.Unmarshal(rOrd.Body, &oResp); err != nil || oResp.Sum != 12 || oResp.First != 10 || oResp.Second != 5 {
		t.Fatalf("eval_order(10) = (%+v, %v), want sum=12 first=10 second=5", oResp, err)
	}

	// 6. Required GET query param rejected when missing (400), accepted when 0 (200) via real HTTP client.
	if rMiss := svc.Dispatch(ctx, DispatchRequest{Method: "GET", Path: "/v1/lookup"}); rMiss.Status != 400 {
		t.Fatalf("GET /v1/lookup without min_score status=%d body=%s, want 400", rMiss.Status, string(rMiss.Body))
	}
	srv := httptest.NewServer(svc.HTTPHandler())
	defer srv.Close()
	cl, err := NewParitySdk(NewHTTPClientTransport(srv.URL, srv.Client()), nil, NewTraceRecorder(), nil)
	if err != nil {
		t.Fatalf("NewParitySdk: %v", err)
	}
	lZero, err := cl.LookupQuery(ctx, LookupQueryRequest{MinScore: 0})
	if err != nil || lZero.MinScore != 0 || lZero.HasTag {
		t.Fatalf("LookupQuery(MinScore: 0, Tag: nil) = (%+v, %v), want 0, false", lZero, err)
	}
	tag := "fast"
	lTag, err := cl.LookupQuery(ctx, LookupQueryRequest{MinScore: 42, Tag: &tag})
	if err != nil || lTag.MinScore != 42 || !lTag.HasTag {
		t.Fatalf("LookupQuery(MinScore: 42, Tag: fast) = (%+v, %v), want 42, true", lTag, err)
	}

	// 7. Regression: param "v" typed differently from return type and shadowed Go/imported names.
	if !FnCheckV(5) || FnCheckV(-1) {
		t.Fatalf("FnCheckV(5)=%v, FnCheckV(-1)=%v, want true/false", FnCheckV(5), FnCheckV(-1))
	}
	if ok, err := FnCheckVChecked(0); err != nil || ok {
		t.Fatalf("FnCheckVChecked(0) = (%v, %v), want false/nil", ok, err)
	}
	if !FnCheckShadowParams(1, 2, 3, true, 4, 5, 6) || FnCheckShadowParams(1, 2, 3, false, 4, 5, 6) {
		t.Fatalf("FnCheckShadowParams mismatch")
	}
	rV := svc.Dispatch(ctx, DispatchRequest{Method: "POST", Path: "/v1/check_v", Body: []byte("{\"v\":7}")})
	if rV.Status != 200 || !strings.Contains(string(rV.Body), "true") {
		t.Fatalf("POST /v1/check_v status=%d body=%s", rV.Status, string(rV.Body))
	}

	// 8. Regression: case-insensitive JSON key path conflict must return HTTP 400.
	rCaseConflict := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST",
		Path:   "/v1/orders/ord-1",
		Body:   []byte("{\"ORDER_ID\":\"ord-2\",\"qty\":3}"),
	})
	if rCaseConflict.Status != 400 || !strings.Contains(string(rCaseConflict.Body), "conflicts with authorized path parameter") {
		t.Fatalf("POST /v1/orders/ord-1 with ORDER_ID=ord-2 status=%d body=%s, want 400 conflict", rCaseConflict.Status, string(rCaseConflict.Body))
	}
	rDualConflict := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST",
		Path:   "/v1/orders/ord-1",
		Body:   []byte("{\"order_id\":\"ord-1\",\"ORDER_ID\":\"ord-2\",\"qty\":3}"),
	})
	if rDualConflict.Status != 400 || !strings.Contains(string(rDualConflict.Body), "conflicts with authorized path parameter") {
		t.Fatalf("POST /v1/orders/ord-1 dual key conflict status=%d body=%s, want 400 conflict", rDualConflict.Status, string(rDualConflict.Body))
	}
	rPathFill := svc.Dispatch(ctx, DispatchRequest{
		Method: "POST",
		Path:   "/v1/orders/ord-1",
		Body:   []byte("{\"qty\":3}"),
	})
	if rPathFill.Status != 200 {
		t.Fatalf("POST /v1/orders/ord-1 without body order_id status=%d body=%s, want 200", rPathFill.Status, string(rPathFill.Body))
	}
	var poResp PathOrderResponse
	if err := DecodeStrictJSON(rPathFill.Body, &poResp); err != nil || poResp.OrderID != "ord-1" || poResp.Qty != 3 {
		t.Fatalf("path_order decoded = (%+v, %v), want ord-1/3", poResp, err)
	}

	// 9. Regression: fariDeepEqual treats typed-nil pointers and untyped nil as equal.
	var typedNil *uint64
	if !fariDeepEqual(typedNil, nil) || !fariDeepEqual(nil, typedNil) {
		t.Fatalf("fariDeepEqual(typedNil, nil) should be true")
	}
	nonZero := uint64(9)
	if fariDeepEqual(&nonZero, nil) || fariDeepEqual(nil, &nonZero) {
		t.Fatalf("fariDeepEqual(&9, nil) should be false")
	}

	// 10. Regression: Go predeclared built-ins and types (len, append, copy, make, cap, panic, string, bool, int64, uint64) as Fari params.
	if got := FnSliceCheck([]int64{10, 20}, 7); got != 8 {
		t.Fatalf("FnSliceCheck([10,20], 7) = %d, want 8", got)
	}
	if got := FnSliceCheck([]int64{}, 7); got != 7 {
		t.Fatalf("FnSliceCheck([], 7) = %d, want 7", got)
	}
	appRes := FnSliceAppendCheck([]int64{1}, 2, 3, 4, 5)
	if !appRes.IsOk || len(appRes.Ok) != 2 || appRes.Ok[1] != 14 {
		t.Fatalf("FnSliceAppendCheck = %+v, want [1, 14]", appRes)
	}
	if got := FnGuard(41); got != 42 {
		t.Fatalf("FnGuard(41) = %d, want 42", got)
	}
	if !FnTagOk(3, "ok", true, 0, 1) || FnTagOk(3, "ok", false, 0, 1) {
		t.Fatalf("FnTagOk mismatch")
	}
}
`

func TestFariGen5HardeningAndEvalParity(t *testing.T) {
	cr, fDiags := frontend.Compile("handler_parity.fari", []byte(fariHandlerParitySource))
	if fDiags.HasErrors() || cr == nil || cr.Program == nil {
		t.Fatalf("frontend.Compile(handler_parity.fari) failed:\n%s", fDiags.Error())
	}
	prog := cr.Program

	// 1. Direct eval parity on v-param and shadowed-param functions.
	for _, tc := range []struct {
		v    int64
		want bool
	}{
		{5, true},
		{0, false},
		{-1, false},
	} {
		res, err := eval.EvalFunc(prog, "check_v", []eval.Value{eval.Int64Val(tc.v)}, nil)
		if err != nil {
			t.Fatalf("eval check_v(%d) error: %v", tc.v, err)
		}
		if res.Value.BoolVal != tc.want {
			t.Fatalf("eval check_v(%d) = %v, want %v", tc.v, res.Value.BoolVal, tc.want)
		}
	}
	shRes, err := eval.EvalFunc(prog, "check_shadow_params", []eval.Value{
		eval.Int64Val(1), eval.Int64Val(2), eval.Int64Val(3), eval.BoolVal(true),
		eval.Int64Val(4), eval.Int64Val(5), eval.Int64Val(6),
	}, nil)
	if err != nil || !shRes.Value.BoolVal {
		t.Fatalf("eval check_shadow_params(true) = (%+v, %v), want true", shRes, err)
	}
	scRes, err := eval.EvalFunc(prog, "slice_check", []eval.Value{
		eval.SeqVal(4, eval.Int64Val(10), eval.Int64Val(20)),
		eval.Int64Val(7),
	}, nil)
	if err != nil || scRes.Value.IntVal != 8 {
		t.Fatalf("eval slice_check([10,20], 7) = (%+v, %v), want 8", scRes, err)
	}
	gRes, err := eval.EvalFunc(prog, "guard", []eval.Value{eval.Int64Val(41)}, nil)
	if err != nil || gRes.Value.IntVal != 42 {
		t.Fatalf("eval guard(41) = (%+v, %v), want 42", gRes, err)
	}
	tagRes, err := eval.EvalFunc(prog, "tag_ok", []eval.Value{
		eval.Int64Val(3), eval.StringVal("ok"), eval.BoolVal(true), eval.Int64Val(0), eval.UInt64Val(1),
	}, nil)
	if err != nil || !tagRes.Value.BoolVal {
		t.Fatalf("eval tag_ok(true) = (%+v, %v), want true", tagRes, err)
	}

	// 2. Type-alias parity & strict JSON forwarding:
	//    OrderDecision <-> DecisionAlias, AliasReq <-> AliasReqAlias, Tuple/Map/Set/Queue/PQueue aliases,
	//    plus strict UnmarshalJSON forwarding on Record and Choice aliases.
	aliasProg := ir.NewProgram("choice_alias_mod")
	aliasProg.Profile = prog.Profile
	aliasProg.Types = []ir.TypeDecl{
		{
			Name:   "OrderDecision",
			Export: true,
			Body: ir.TChoice("",
				ir.VariantDecl{Name: "Pending", Tag: 1},
				ir.VariantDecl{Name: "Rejected", Tag: 2, Fields: []ir.FieldDecl{{Name: "reason", Type: ir.TUtf8(1, 64)}}},
			),
		},
		{
			Name:   "DecisionAlias",
			Export: true,
			Body:   ir.TNamed("OrderDecision"),
		},
		{
			Name:   "AliasReq",
			Export: true,
			Body: ir.TRecord("",
				ir.FieldDecl{Name: "id", Type: ir.TUInt64()},
				ir.FieldDecl{Name: "v", Type: ir.TUtf8(1, 64)},
			),
		},
		{
			Name:   "AliasReqAlias",
			Export: true,
			Body:   ir.TNamed("AliasReq"),
		},
		{
			Name:   "TupleAlias",
			Export: true,
			Body:   ir.TTuple(ir.TInt64(), ir.TBool()),
		},
		{
			Name:   "MapAlias",
			Export: true,
			Body:   ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 4),
		},
		{
			Name:   "SetAlias",
			Export: true,
			Body:   ir.TSet(ir.TInt64(), 4),
		},
		{
			Name:   "QueueAlias",
			Export: true,
			Body:   ir.TQueue(ir.TInt64(), 4),
		},
		{
			Name:   "PQueueAlias",
			Export: true,
			Body:   ir.TPQueue(ir.TUtf8(1, 16), ir.TInt64(), ir.OrderAsc, 4),
		},
		{
			Name:   "AliasErr",
			Export: true,
			Body: ir.TRecord("",
				ir.FieldDecl{Name: "code", Type: ir.TUtf8(1, 64)},
				ir.FieldDecl{Name: "message", Type: ir.TUtf8(1, 256)},
				ir.FieldDecl{Name: "retryable", Type: ir.TBool()},
			),
		},
	}
	aliasProg.Functions = []ir.FuncDecl{
		{
			Name:   "make_rejected_alias",
			Export: true,
			Params: []ir.ParamDecl{{Name: "req", Type: ir.TNamed("AliasReqAlias")}},
			Return: ir.TNamed("DecisionAlias"),
			Body: &ir.Expr{
				Kind:     ir.ExprChoice,
				TypeName: "DecisionAlias",
				Variant:  "Rejected",
				Type:     ir.TNamed("DecisionAlias"),
				Args: []*ir.Expr{
					{
						Kind:   ir.ExprField,
						Target: &ir.Expr{Kind: ir.ExprVar, Name: "req", Type: ir.TNamed("AliasReqAlias")},
						Field:  "v",
						Type:   ir.TUtf8(1, 64),
					},
				},
			},
		},
		{
			Name:   "wrap_decision",
			Export: true,
			Params: []ir.ParamDecl{{Name: "d", Type: ir.TNamed("OrderDecision")}},
			Return: ir.TNamed("DecisionAlias"),
			Body:   ir.EVar("d", ir.TNamed("OrderDecision"), ir.Span{}),
		},
		{
			Name:   "unwrap_decision",
			Export: true,
			Params: []ir.ParamDecl{{Name: "d", Type: ir.TNamed("DecisionAlias")}},
			Return: ir.TNamed("OrderDecision"),
			Body:   ir.EVar("d", ir.TNamed("DecisionAlias"), ir.Span{}),
		},
		{
			Name:   "match_alias",
			Export: true,
			Params: []ir.ParamDecl{{Name: "d", Type: ir.TNamed("DecisionAlias")}},
			Return: ir.TUtf8(1, 64),
			Body: &ir.Expr{
				Kind:   ir.ExprMatch,
				Target: ir.EVar("d", ir.TNamed("DecisionAlias"), ir.Span{}),
				Type:   ir.TUtf8(1, 64),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatChoice, TypeName: "DecisionAlias", Name: "Pending"},
						Body:    &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstString, StrVal: "pending", Type: ir.TUtf8(1, 64)},
					},
					{
						Pattern: &ir.Pattern{
							Kind:     ir.PatChoice,
							TypeName: "DecisionAlias",
							Name:     "Rejected",
							Sub:      []*ir.Pattern{{Kind: ir.PatVar, Name: "reason"}},
						},
						Body: ir.EVar("reason", ir.TUtf8(1, 64), ir.Span{}),
					},
				},
			},
		},
		{
			Name:   "wrap_req",
			Export: true,
			Params: []ir.ParamDecl{{Name: "r", Type: ir.TNamed("AliasReq")}},
			Return: ir.TNamed("AliasReqAlias"),
			Body:   ir.EVar("r", ir.TNamed("AliasReq"), ir.Span{}),
		},
		{
			Name:   "unwrap_req",
			Export: true,
			Params: []ir.ParamDecl{{Name: "r", Type: ir.TNamed("AliasReqAlias")}},
			Return: ir.TNamed("AliasReq"),
			Body:   ir.EVar("r", ir.TNamed("AliasReqAlias"), ir.Span{}),
		},
		{
			Name:   "wrap_tuple",
			Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TTuple(ir.TInt64(), ir.TBool())}},
			Return: ir.TNamed("TupleAlias"),
			Body:   ir.EVar("x", ir.TTuple(ir.TInt64(), ir.TBool()), ir.Span{}),
		},
		{
			Name:   "wrap_map",
			Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 4)}},
			Return: ir.TNamed("MapAlias"),
			Body:   ir.EVar("x", ir.TMap(ir.TUtf8(1, 16), ir.TInt64(), 4), ir.Span{}),
		},
		{
			Name:   "wrap_set",
			Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TSet(ir.TInt64(), 4)}},
			Return: ir.TNamed("SetAlias"),
			Body:   ir.EVar("x", ir.TSet(ir.TInt64(), 4), ir.Span{}),
		},
		{
			Name:   "wrap_queue",
			Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TQueue(ir.TInt64(), 4)}},
			Return: ir.TNamed("QueueAlias"),
			Body:   ir.EVar("x", ir.TQueue(ir.TInt64(), 4), ir.Span{}),
		},
		{
			Name:   "wrap_pqueue",
			Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ir.TPQueue(ir.TUtf8(1, 16), ir.TInt64(), ir.OrderAsc, 4)}},
			Return: ir.TNamed("PQueueAlias"),
			Body:   ir.EVar("x", ir.TPQueue(ir.TUtf8(1, 16), ir.TInt64(), ir.OrderAsc, 4), ir.Span{}),
		},
	}
	aliasProg.Services = []ir.ServiceSpec{
		{
			Name:    "alias_api",
			Version: "1.0.0",
			Limits:  ir.BudgetSpec{MaxSteps: 128, MaxAllocBytes: 65536, MaxOutputBytes: 65536},
			Routes: []ir.RouteSpec{
				{
					Name:       "reject",
					Method:     "POST",
					Path:       "/v1/reject",
					InputType:  ir.TNamed("AliasReqAlias"),
					OutputType: ir.TNamed("DecisionAlias"),
					ErrorType:  ir.TNamed("AliasErr"),
					HandlerFn:  "make_rejected_alias",
				},
			},
		},
	}
	bundle, diags := Generate(aliasProg, Options{PackageName: "choicealias"})
	if diags.HasErrors() || bundle == nil {
		t.Fatalf("Generate(aliasProg) error: %s", diags.Error())
	}
	dir := t.TempDir()
	if err := bundle.WriteToDir(dir); err != nil {
		t.Fatalf("WriteToDir(aliasProg) error: %v", err)
	}
	writeStandaloneGoMod(t, dir, "example.com/choicealias")
	aliasTest := `package choicealias

import (
	"context"
	"strings"
	"testing"
)

func TestChoiceAndTypeAliasesCompileStrictJSON(t *testing.T) {
	got := FnMakeRejectedAlias(AliasReqAlias{ID: 1, V: "out_of_stock"})
	if got.Tag != "Rejected" || got.Rejected == nil || got.Rejected.Reason != "out_of_stock" {
		t.Fatalf("FnMakeRejectedAlias = %+v, want Rejected(out_of_stock)", got)
	}
	baseDec := OrderDecision{Tag: OrderDecisionTagRejected, Rejected: &OrderDecisionRejectedPayload{Reason: "oos"}}
	wrappedDec := FnWrapDecision(baseDec)
	if wrappedDec.Tag != "Rejected" || wrappedDec.Rejected == nil || wrappedDec.Rejected.Reason != "oos" {
		t.Fatalf("FnWrapDecision = %+v", wrappedDec)
	}
	unwrappedDec := FnUnwrapDecision(wrappedDec)
	if unwrappedDec.Tag != "Rejected" || unwrappedDec.Rejected == nil || unwrappedDec.Rejected.Reason != "oos" {
		t.Fatalf("FnUnwrapDecision = %+v", unwrappedDec)
	}
	if m := FnMatchAlias(wrappedDec); m != "oos" {
		t.Fatalf("FnMatchAlias = %q, want oos", m)
	}
	if m := FnMatchAlias(DecisionAlias{Tag: OrderDecisionTagPending}); m != "pending" {
		t.Fatalf("FnMatchAlias(Pending) = %q, want pending", m)
	}
	ra := FnWrapReq(AliasReq{ID: 9, V: "x"})
	if rb := FnUnwrapReq(ra); rb.ID != 9 || rb.V != "x" {
		t.Fatalf("FnWrapReq/UnwrapReq = %+v", rb)
	}
	if ta := FnWrapTuple(struct {
		F0 int64 ` + "`json:\"f0\"`" + `
		F1 bool ` + "`json:\"f1\"`" + `
	}{F0: 3, F1: true}); ta.F0 != 3 || !ta.F1 {
		t.Fatalf("FnWrapTuple = %+v", ta)
	}
	if ma := FnWrapMap(map[string]int64{"k": 5}); ma["k"] != 5 {
		t.Fatalf("FnWrapMap = %+v", ma)
	}
	if sa := FnWrapSet([]int64{7}); len(sa) != 1 || sa[0] != 7 {
		t.Fatalf("FnWrapSet = %+v", sa)
	}
	if qa := FnWrapQueue([]int64{1, 2}); len(qa) != 2 {
		t.Fatalf("FnWrapQueue = %+v", qa)
	}
	if pqa := FnWrapPqueue(nil); len(pqa) != 0 {
		t.Fatalf("FnWrapPqueue(nil) = %+v", pqa)
	}

	// Strict UnmarshalJSON forwarding on Record & Choice aliases:
	var decReq AliasReqAlias
	if err := DecodeStrictJSON([]byte("{}"), &decReq); err == nil || !strings.Contains(err.Error(), "missing required JSON field") {
		t.Fatalf("DecodeStrictJSON({}, AliasReqAlias) = (%+v, %v), want missing required field error", decReq, err)
	}
	if err := DecodeStrictJSON([]byte("{\"id\":null,\"v\":\"ok\"}"), &decReq); err == nil || !strings.Contains(err.Error(), "must not be null") {
		t.Fatalf("DecodeStrictJSON(null id, AliasReqAlias) = (%+v, %v), want null rejection", decReq, err)
	}
	if err := DecodeStrictJSON([]byte("{\"id\":1,\"v\":\"ok\",\"extra\":2}"), &decReq); err == nil {
		t.Fatalf("DecodeStrictJSON(unknown field, AliasReqAlias) succeeded unexpectedly")
	}
	if err := DecodeStrictJSON([]byte("{\"id\":1,\"v\":\"ok\"}"), &decReq); err != nil || decReq.ID != 1 || decReq.V != "ok" {
		t.Fatalf("DecodeStrictJSON(valid, AliasReqAlias) = (%+v, %v)", decReq, err)
	}

	var decChoice DecisionAlias
	if err := DecodeStrictJSON([]byte("{}"), &decChoice); err == nil || !strings.Contains(err.Error(), "missing required JSON field") {
		t.Fatalf("DecodeStrictJSON({}, DecisionAlias) = (%+v, %v), want missing tag error", decChoice, err)
	}
	if err := DecodeStrictJSON([]byte("{\"tag\":\"Pending\"}"), &decChoice); err != nil || decChoice.Tag != "Pending" {
		t.Fatalf("DecodeStrictJSON(Pending, DecisionAlias) = (%+v, %v)", decChoice, err)
	}

	// Service route using AliasReqAlias enforces missing required UInt64 id (400, NOT 0).
	svc, err := NewAliasAPI(DefaultAliasAPIHandlers{}, nil, NewTraceRecorder())
	if err != nil {
		t.Fatalf("NewAliasAPI: %v", err)
	}
	rMissing := svc.Dispatch(context.Background(), DispatchRequest{
		Method: "POST", Path: "/v1/reject",
		Body: []byte("{\"v\":\"oos\"}"),
	})
	if rMissing.Status != 400 || !strings.Contains(string(rMissing.Body), "missing required JSON field") {
		t.Fatalf("POST /v1/reject missing id status=%d body=%s, want 400", rMissing.Status, string(rMissing.Body))
	}
	rOK := svc.Dispatch(context.Background(), DispatchRequest{
		Method: "POST", Path: "/v1/reject",
		Body: []byte("{\"id\":4,\"v\":\"oos\"}"),
	})
	if rOK.Status != 200 || !strings.Contains(string(rOK.Body), "oos") {
		t.Fatalf("POST /v1/reject valid status=%d body=%s, want 200", rOK.Status, string(rOK.Body))
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "alias_test.go"), []byte(aliasTest), 0o600); err != nil {
		t.Fatalf("write alias_test.go: %v", err)
	}
	if out, err := runOfflineGo(dir, "vet", "./..."); err != nil {
		t.Fatalf("go vet choicealias failed: %v\n%s", err, out)
	}
	if out, err := runOfflineGo(dir, "test", "-race", "-count=1", "./..."); err != nil {
		t.Fatalf("go test choicealias failed: %v\n%s", err, out)
	}

	// 3. Verify generated JS client parses unsafe integers (>2^53) as exact BigInt when runtime supports ctx.source.
	gjsPath, err := exec.LookPath("gjs")
	if err != nil {
		t.Skip("gjs not installed; skipping JS BigInt response verification")
	}
	jsBundle, jsDiags := Generate(prog, Options{PackageName: "parityjs"})
	if jsDiags.HasErrors() || jsBundle == nil {
		t.Fatalf("Generate(parityjs): %s", jsDiags.Error())
	}
	jsDir := t.TempDir()
	if err := jsBundle.WriteToDir(jsDir); err != nil {
		t.Fatalf("WriteToDir(parityjs): %v", err)
	}
	clientMJS, ok := jsBundle.ByPath["client.mjs"]
	if !ok || !strings.Contains(string(clientMJS.Content), "BigInt(ctx.source)") {
		t.Fatalf("client.mjs missing BigInt response reviver")
	}
	jsScript := `import { ParitySdk } from "./client.mjs";
let nextBody = '{"min_score":9007199254740993,"has_tag":false}';
const client = new ParitySdk({
  baseUrl: "http://example.invalid",
  fetchImpl: async () => ({
    ok: true,
    status: 200,
    text: async () => nextBody,
  }),
});
const got = await client.lookupQuery({ min_score: 0 });
if (got.min_score !== 9007199254740993n || got.has_tag !== false) {
  throw new Error("expected exact BigInt 9007199254740993n, got " + String(got.min_score) + " (" + typeof got.min_score + ")");
}
nextBody = '{"min_score":42,"has_tag":true}';
const gotSafe = await client.lookupQuery({ min_score: 42 });
if (gotSafe.min_score !== 42 || typeof gotSafe.min_score !== "number" || gotSafe.has_tag !== true) {
  throw new Error("expected number 42, got " + String(gotSafe.min_score) + " (" + typeof gotSafe.min_score + ")");
}
print("JS_BIGINT_OK");
`
	if err := os.WriteFile(filepath.Join(jsDir, "check_bigint.mjs"), []byte(jsScript), 0o600); err != nil {
		t.Fatalf("write check_bigint.mjs: %v", err)
	}
	cmd := exec.Command(gjsPath, "-m", filepath.Join(jsDir, "check_bigint.mjs"))
	cmd.Dir = jsDir
	out, err := cmd.CombinedOutput()
	if err != nil || !strings.Contains(string(out), "JS_BIGINT_OK") {
		t.Fatalf("gjs client.mjs BigInt response test failed: %v\n%s", err, string(out))
	}
}
