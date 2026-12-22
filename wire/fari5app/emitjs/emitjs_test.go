package emitjs_test

import (
	"encoding/json"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func sp(file string, line, col int) ir.Span {
	return ir.Span{
		File:  file,
		Start: ir.Pos{Offset: line*100 + col, Line: line, Col: col},
		End:   ir.Pos{Offset: line*100 + col + 8, Line: line, Col: col + 8},
	}
}

func runGJSModule(t *testing.T, modBytes []byte, driverJS string) string {
	t.Helper()
	if _, err := exec.LookPath("/usr/bin/gjs"); err != nil {
		t.Fatalf("/usr/bin/gjs not found: %v", err)
	}
	dir := t.TempDir()
	modPath := filepath.Join(dir, "mod.mjs")
	drvPath := filepath.Join(dir, "driver.mjs")
	if err := os.WriteFile(modPath, modBytes, 0o644); err != nil {
		t.Fatalf("write mod.mjs: %v", err)
	}
	fullDriver := "import * as M from './mod.mjs';\n" + driverJS + "\n"
	if err := os.WriteFile(drvPath, []byte(fullDriver), 0o644); err != nil {
		t.Fatalf("write driver.mjs: %v", err)
	}
	cmd := exec.Command("/usr/bin/gjs", "-m", drvPath)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("gjs -m failed (%v):\n%s\n--- driver ---\n%s", err, string(out), fullDriver)
	}
	return strings.TrimSpace(string(out))
}

func TestEmitJSAdmissionRejectionsSpanExact(t *testing.T) {
	t.Run("reject_effect_decl", func(t *testing.T) {
		p := ir.NewProgram("bad_eff")
		effSpan := sp("bad_eff.fari", 14, 3)
		p.Effects = []ir.EffectDecl{{
			Name: "net_call", Kind: ir.EffAwait,
			RequestType: ir.TUtf8(0, 32), ResultType: ir.TInt64(),
			RequiredCapability: "net", MaxCalls: 1, MaxRequestBytes: 32, MaxResultBytes: 32, DeadlineMS: 100,
			Delivery: ir.DeliveryAtLeastOnceIdempotent, Idempotent: true, Span: effSpan,
		}}
		out, err := emitjs.EmitDefault(p)
		if err == nil {
			t.Fatal("expected caps rejection")
		}
		if code, ok := ir.DiagCodeOf(err); !ok || code != ir.ErrTarget {
			t.Fatalf("expected ErrTarget, got %v (code=%v ok=%v)", err, code, ok)
		}
		if d := out.Diagnostics.Primary(); d == nil || d.Span != effSpan {
			t.Fatalf("expected span %+v, got %+v", effSpan, d)
		}
	})

	t.Run("reject_state_machine_spec", func(t *testing.T) {
		p := ir.NewProgram("bad_sm")
		smSpan := sp("bad_sm.fari", 22, 5)
		p.Functions = []ir.FuncDecl{
			{
				Name:   "sm_init",
				Params: []ir.ParamDecl{{Name: "in", Type: ir.TInt64(), Span: smSpan}},
				Return: ir.TInt64(),
				Body:   ir.EVar("in", ir.TInt64(), smSpan),
				Span:   smSpan,
			},
			{
				Name:   "sm_step",
				Params: []ir.ParamDecl{{Name: "st", Type: ir.TInt64(), Span: smSpan}, {Name: "ev", Type: ir.TInt64(), Span: smSpan}},
				Return: ir.TInt64(),
				Body:   ir.EVar("st", ir.TInt64(), smSpan),
				Span:   smSpan,
			},
		}
		p.StateMachine = &ir.StateMachineSpec{
			InitFn: "sm_init", StepFn: "sm_step",
			InputType: ir.TInt64(), StateType: ir.TInt64(),
			EventType: ir.TInt64(), ReplyType: ir.TInt64(),
			Budget: ir.BudgetSpec{MaxSteps: 16, Span: smSpan},
			Checkpoint: ir.CheckpointSchema{
				StateType: ir.TInt64(), EventType: ir.TInt64(),
				PendingTicketsBound: 4, RequireExactPins: true,
				Span: smSpan,
			},
			Span: smSpan,
		}
		out, err := emitjs.EmitDefault(p)
		if err == nil {
			t.Fatal("expected StateMachine rejection")
		}
		d := out.Diagnostics.Primary()
		if d == nil || d.Code != ir.ErrTarget || d.Span != smSpan {
			t.Fatalf("unexpected diag: %+v", d)
		}
	})

	t.Run("reject_host_handle_and_perform", func(t *testing.T) {
		p := ir.NewProgram("bad_handle")
		hhSpan := sp("bad_hh.fari", 9, 7)
		p.Functions = []ir.FuncDecl{{
			Name:   "take_hh",
			Params: []ir.ParamDecl{{Name: "h", Type: ir.THostHandle("fs"), Span: hhSpan}},
			Return: ir.THostHandle("fs"),
			Body:   ir.EVar("h", ir.THostHandle("fs"), hhSpan),
			Span:   hhSpan,
		}}
		out, err := emitjs.EmitDefault(p)
		if err == nil {
			t.Fatal("expected HostHandle rejection")
		}
		d := out.Diagnostics.Primary()
		if d == nil || d.Code != ir.ErrTarget || d.Span != hhSpan {
			t.Fatalf("unexpected diag: %+v", d)
		}

		p2 := ir.NewProgram("bad_perf")
		perfSpan := sp("bad_perf.fari", 31, 9)
		p2.Effects = nil
		p2.Functions = []ir.FuncDecl{{
			Name:    "do_perf",
			Effects: ir.NewEffectRow(string(ir.EffAwait)),
			Return:  ir.TInt64(),
			Body:    &ir.Expr{Kind: ir.ExprPerform, Effect: "x", Value: ir.EInt(1, ir.TInt64(), perfSpan), Type: ir.TInt64(), Span: perfSpan},
			Span:    perfSpan,
		}}
		out2, err2 := emitjs.EmitDefault(p2)
		if err2 == nil {
			t.Fatal("expected perform rejection")
		}
		if len(out2.Diagnostics) == 0 {
			t.Fatal("expected diagnostics")
		}
	})

	t.Run("reject_js_reserved_identifier", func(t *testing.T) {
		p := ir.NewProgram("bad_ident")
		idSpan := sp("bad_id.fari", 44, 11)
		p.Functions = []ir.FuncDecl{{
			Name:   "ok_fn",
			Params: []ir.ParamDecl{{Name: "constructor", Type: ir.TInt64(), Span: idSpan}},
			Return: ir.TInt64(),
			Body:   ir.EVar("constructor", ir.TInt64(), idSpan),
			Span:   idSpan,
		}}
		out, err := emitjs.EmitDefault(p)
		if err == nil {
			t.Fatal("expected JS reserved word rejection")
		}
		d := out.Diagnostics.Primary()
		if d == nil || d.Code != ir.ErrTarget || d.Span != idSpan {
			t.Fatalf("expected ErrTarget at %+v, got %+v", idSpan, d)
		}
	})
}

func buildP11HealthProgram() *ir.Program {
	s := sp("health_fold.fari", 1, 1)
	p := ir.NewProgram("health_fold")
	errT := ir.TUtf8(0, 64)
	statusT := ir.TChoice("",
		ir.VariantDecl{Name: "Healthy", Tag: 1, Span: s},
		ir.VariantDecl{Name: "Fault", Tag: 2, Fields: []ir.FieldDecl{{Name: "reason", Type: ir.TUtf8(0, 64), Span: s}}, Span: s},
	)
	sampleT := ir.TRecord("",
		ir.FieldDecl{Name: "status", Type: ir.TNamed("SampleStatus"), Span: s},
		ir.FieldDecl{Name: "score", Type: ir.TInt8(), Span: s},
	)
	seqT := ir.TSeq(ir.TNamed("HealthSample"), 0, 64)

	p.Types = []ir.TypeDecl{
		{Name: "SampleStatus", Export: true, Body: statusT, Span: s},
		{Name: "HealthSample", Export: true, Body: sampleT, Span: s},
	}

	// Trailing consecutive healthy streak fold: [Healthy, Fault, Healthy, Healthy] -> 2.
	// Uses Int8 checked arithmetic so init=126 + 2 overflows strictly.
	streakBody := &ir.Expr{
		Kind: ir.ExprFold, ElemVar: "cur", AccVar: "acc", IndexVar: "idx", MaxSteps: 64,
		Target: ir.EVar("samples", seqT, s),
		Init:   ir.EVar("init_streak", ir.TInt8(), s),
		Step: &ir.Expr{
			Kind: ir.ExprMatch,
			Target: &ir.Expr{
				Kind: ir.ExprField, Target: ir.EVar("cur", ir.TNamed("HealthSample"), s), Field: "status",
				Type: ir.TNamed("SampleStatus"), Span: s,
			},
			Arms: []ir.MatchArm{
				{
					Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Healthy", TypeName: "SampleStatus", Span: s},
					Body: &ir.Expr{
						Kind: ir.ExprBinary, BinOp: ir.OpAdd, Overflow: ir.OverflowChecked,
						Left: ir.EVar("acc", ir.TInt8(), s), Right: ir.EInt(1, ir.TInt8(), s), Type: ir.TInt8(), Span: s,
					},
					Span: s,
				},
				{
					Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Fault", TypeName: "SampleStatus", Span: s},
					Body:    ir.EInt(0, ir.TInt8(), s),
					Span:    s,
				},
			},
			Type: ir.TInt8(),
			Span: s,
		},
		Type: ir.TInt8(),
		Span: s,
	}

	// Leading healthy prefix fold with FoldBreak: [Healthy, Healthy, Healthy, Fault] -> 3.
	// Validates that 65-element seq still fails BEFORE eval even when index 3 triggers FoldBreak!
	prefixBody := &ir.Expr{
		Kind: ir.ExprFold, ElemVar: "cur", AccVar: "acc", MaxSteps: 64,
		Target: ir.EVar("samples", seqT, s),
		Init:   ir.EVar("init_streak", ir.TInt8(), s),
		Step: &ir.Expr{
			Kind: ir.ExprMatch,
			Target: &ir.Expr{
				Kind: ir.ExprField, Target: ir.EVar("cur", ir.TNamed("HealthSample"), s), Field: "status",
				Type: ir.TNamed("SampleStatus"), Span: s,
			},
			Arms: []ir.MatchArm{
				{
					Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Healthy", TypeName: "SampleStatus", Span: s},
					Body: &ir.Expr{
						Kind: ir.ExprBinary, BinOp: ir.OpAdd, Overflow: ir.OverflowChecked,
						Left: ir.EVar("acc", ir.TInt8(), s), Right: ir.EInt(1, ir.TInt8(), s), Type: ir.TInt8(), Span: s,
					},
					Span: s,
				},
				{
					Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Fault", TypeName: "SampleStatus", Span: s},
					Body: &ir.Expr{
						Kind: ir.ExprFoldBreak, Value: ir.EVar("acc", ir.TInt8(), s), Type: ir.TNever(), Span: s,
					},
					Span: s,
				},
			},
			Type: ir.TInt8(),
			Span: s,
		},
		Type: ir.TInt8(),
		Span: s,
	}

	// Parse bounded 64-sample JSON array first (catching malformed suffix even after Fault break) then run prefix fold.
	parseAndFoldBody := &ir.Expr{
		Kind: ir.ExprBlock,
		Stmts: []*ir.Stmt{
			{
				Kind: ir.StmtLet, Name: "decoded", Type: seqT,
				Value: &ir.Expr{
					Kind: ir.ExprPropagate,
					Value: &ir.Expr{
						Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
						Value: ir.EVar("raw_json", ir.TUtf8(0, 8192), s),
						Type:  ir.TResult(seqT, errT),
						Span:  s,
					},
					Type: seqT, Span: s,
				},
				Span: s,
			},
		},
		Body: &ir.Expr{
			Kind: ir.ExprResultOk,
			Value: ir.ECall("prefix_healthy_fold", ir.TInt8(), s,
				ir.EVar("decoded", seqT, s), ir.EVar("init_streak", ir.TInt8(), s)),
			Type: ir.TResult(ir.TInt8(), errT),
			Span: s,
		},
		Type: ir.TResult(ir.TInt8(), errT),
		Span: s,
	}

	p.Functions = []ir.FuncDecl{
		{
			Name: "consecutive_healthy_fold", Export: true,
			Params: []ir.ParamDecl{{Name: "samples", Type: seqT, Span: s}, {Name: "init_streak", Type: ir.TInt8(), Span: s}},
			Return: ir.TInt8(), Body: streakBody, Span: s,
		},
		{
			Name: "prefix_healthy_fold", Export: true,
			Params: []ir.ParamDecl{{Name: "samples", Type: seqT, Span: s}, {Name: "init_streak", Type: ir.TInt8(), Span: s}},
			Return: ir.TInt8(), Body: prefixBody, Span: s,
		},
		{
			Name: "parse_and_prefix_fold", Export: true,
			Params: []ir.ParamDecl{{Name: "raw_json", Type: ir.TUtf8(0, 8192), Span: s}, {Name: "init_streak", Type: ir.TInt8(), Span: s}},
			Return: ir.TResult(ir.TInt8(), errT), Body: parseAndFoldBody, Span: s,
		},
	}
	return p
}

func TestEmitJSP11HealthFoldLiveGJS(t *testing.T) {
	p := buildP11HealthProgram()
	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	dts := string(out.DTS)
	for _, want := range []string{"export type SampleStatus", "export interface HealthSample", "export declare function consecutive_healthy_fold"} {
		if !strings.Contains(dts, want) {
			t.Fatalf("DTS missing %q:\n%s", want, dts)
		}
	}

	driver := `
const H = () => ({ status: { tag: "Healthy", __tag: 1 }, score: 1 });
const F = (reason) => ({ status: { tag: "Fault", __tag: 2, reason }, score: 0 });
const expectErr = (code, fn) => {
  try {
    fn();
  } catch (e) {
    if (e instanceof M.FariRuntimeError && e.code === code) return e.message;
    throw new Error("expected FariRuntimeError " + code + ", got " + e);
  }
  throw new Error("expected throw " + code);
};

const empty = M.consecutive_healthy_fold([], 0);
const streak = M.consecutive_healthy_fold([H(), F("drop"), H(), H()], 0);
const prefix = M.prefix_healthy_fold([H(), H(), H(), F("stop")], 0);
const exact64 = M.consecutive_healthy_fold(Array.from({ length: 64 }, () => H()), 0);
const err65 = expectErr("F5-BOUND", () => {
  const s65 = [H(), H(), H(), F("stop"), ...Array.from({ length: 61 }, () => H())];
  M.prefix_healthy_fold(s65, 0);
});
const errOverflow = expectErr("F5-ARITH-OVERFLOW", () => {
  M.consecutive_healthy_fold([H(), H()], 126);
});
const goodJSON = JSON.stringify([
  { status: { variant: "Healthy" }, score: 1 },
  { status: { variant: "Healthy" }, score: 1 },
  { status: { variant: "Healthy" }, score: 1 },
  { status: { variant: "Fault", reason: "ok" }, score: 0 }
]);
const badSuffixJSON = JSON.stringify([
  { status: { variant: "Healthy" }, score: 1 },
  { status: { variant: "Healthy" }, score: 1 },
  { status: { variant: "Healthy" }, score: 1 },
  { status: { variant: "Fault", reason: "early" }, score: 0 },
  { status: { variant: "CorruptBadTag" }, score: 9 }
]);
const resGood = M.parse_and_prefix_fold(goodJSON, 0);
const resBadSuffix = M.parse_and_prefix_fold(badSuffixJSON, 0);
print(JSON.stringify({ empty, streak, prefix, exact64, err65: Boolean(err65), errOverflow: Boolean(errOverflow), resGood, resBadSuffix }));
`
	raw := runGJSModule(t, out.JS, driver)
	var got struct {
		Empty       int  `json:"empty"`
		Streak      int  `json:"streak"`
		Prefix      int  `json:"prefix"`
		Exact64     int  `json:"exact64"`
		Err65       bool `json:"err65"`
		ErrOverflow bool `json:"errOverflow"`
		ResGood     struct {
			Ok    bool `json:"ok"`
			Value int  `json:"value"`
		} `json:"resGood"`
		ResBadSuffix struct {
			Ok bool `json:"ok"`
		} `json:"resBadSuffix"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal gjs output %q: %v", raw, err)
	}
	if got.Empty != 0 || got.Streak != 2 || got.Prefix != 3 || got.Exact64 != 64 || !got.Err65 || !got.ErrOverflow || !got.ResGood.Ok || got.ResGood.Value != 3 || got.ResBadSuffix.Ok {
		t.Fatalf("unexpected P1.1 health-fold results: %+v (raw=%s)", got, raw)
	}
}

func buildPortableParityProgram() *ir.Program {
	s := sp("parity.fari", 1, 1)
	p := ir.NewProgram("parity_suite")
	p.Profile.AllowFloat64 = true
	fltPol := ir.DefaultFloat64Policy()
	fltT := ir.TFloat64(fltPol)
	fixT := ir.TFixed(2, 8, ir.RoundHalfEven)
	fixUpT := ir.TFixed(2, 8, ir.RoundHalfUp)
	errT := ir.TUtf8(0, 64)

	keyPairT := ir.TTuple(ir.TInt32(), ir.TUtf8(0, 32))
	mapT := ir.TMap(keyPairT, ir.TInt64(), 4)
	mapResT := ir.TResult(mapT, errT)
	setT := ir.TSet(ir.TUtf8(0, 32), 4)
	pqT := ir.TPQueue(ir.TUtf8(0, 32), ir.TUInt32(), ir.OrderAsc, 4)

	p.Functions = []ir.FuncDecl{
		// Deterministic Map/Set ordering and bounded overflow Result.
		{
			Name: "test_collections_order", Export: true,
			Params: []ir.ParamDecl{
				{Name: "k1", Type: keyPairT, Span: s},
				{Name: "k2", Type: keyPairT, Span: s},
				{Name: "k3", Type: keyPairT, Span: s},
			},
			Return: ir.TTuple(ir.TSeq(keyPairT, 0, 4), ir.TSeq(ir.TUtf8(0, 32), 0, 7), ir.TBool(), ir.TOption(ir.TUtf8(0, 32))),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "m0", Type: mapT, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Capacity: 4, Type: mapT, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "m1", Type: mapResT, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m0", mapT, s), Args: []*ir.Expr{ir.EVar("k1", keyPairT, s), ir.EInt(10, ir.TInt64(), s)}, Type: mapResT, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "m2", Type: mapT, Value: &ir.Expr{
						Kind:   ir.ExprMatch,
						Target: ir.EVar("m1", mapResT, s),
						Arms: []ir.MatchArm{
							{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "mv", Span: s}}, Span: s}, Body: ir.EVar("mv", mapT, s), Span: s},
							{Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard, Span: s}}, Span: s}, Body: ir.EVar("m0", mapT, s), Span: s},
						}, Type: mapT, Span: s,
					}, Span: s},
					{Kind: ir.StmtLet, Name: "m3r", Type: mapResT, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m2", mapT, s), Args: []*ir.Expr{ir.EVar("k2", keyPairT, s), ir.EInt(20, ir.TInt64(), s)}, Type: mapResT, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "m3", Type: mapT, Value: &ir.Expr{
						Kind:   ir.ExprMatch,
						Target: ir.EVar("m3r", mapResT, s),
						Arms: []ir.MatchArm{
							{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "mv", Span: s}}, Span: s}, Body: ir.EVar("mv", mapT, s), Span: s},
							{Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard, Span: s}}, Span: s}, Body: ir.EVar("m0", mapT, s), Span: s},
						}, Type: mapT, Span: s,
					}, Span: s},
					{Kind: ir.StmtLet, Name: "m4r", Type: mapResT, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m3", mapT, s), Args: []*ir.Expr{ir.EVar("k3", keyPairT, s), ir.EInt(30, ir.TInt64(), s)}, Type: mapResT, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "m4", Type: mapT, Value: &ir.Expr{
						Kind:   ir.ExprMatch,
						Target: ir.EVar("m4r", mapResT, s),
						Arms: []ir.MatchArm{
							{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "mv", Span: s}}, Span: s}, Body: ir.EVar("mv", mapT, s), Span: s},
							{Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard, Span: s}}, Span: s}, Body: ir.EVar("m0", mapT, s), Span: s},
						}, Type: mapT, Span: s,
					}, Span: s},
					{Kind: ir.StmtLet, Name: "s0", Type: setT, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetNew, Capacity: 4, Type: setT, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "s1", Type: ir.TSet(ir.TUtf8(0, 32), 5), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd, Target: ir.EVar("s0", setT, s), Args: []*ir.Expr{ir.EStr("z", 32, s)}, Type: ir.TSet(ir.TUtf8(0, 32), 5), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "s2", Type: ir.TSet(ir.TUtf8(0, 32), 6), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd, Target: ir.EVar("s1", ir.TSet(ir.TUtf8(0, 32), 5), s), Args: []*ir.Expr{ir.EStr("a🚀b", 32, s)}, Type: ir.TSet(ir.TUtf8(0, 32), 6), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "s3", Type: ir.TSet(ir.TUtf8(0, 32), 7), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd, Target: ir.EVar("s2", ir.TSet(ir.TUtf8(0, 32), 6), s), Args: []*ir.Expr{ir.EStr("m", 32, s)}, Type: ir.TSet(ir.TUtf8(0, 32), 7), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "pq0", Type: pqT, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 4, Type: pqT, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "pq1", Type: ir.TPQueue(ir.TUtf8(0, 32), ir.TUInt32(), ir.OrderAsc, 5), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq0", pqT, s), Args: []*ir.Expr{ir.EStr("second_p2", 32, s), ir.EUInt(2, ir.TUInt32(), s)}, Type: ir.TPQueue(ir.TUtf8(0, 32), ir.TUInt32(), ir.OrderAsc, 5), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "pq2", Type: ir.TPQueue(ir.TUtf8(0, 32), ir.TUInt32(), ir.OrderAsc, 6), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq1", ir.TPQueue(ir.TUtf8(0, 32), ir.TUInt32(), ir.OrderAsc, 5), s), Args: []*ir.Expr{ir.EStr("first_p1", 32, s), ir.EUInt(1, ir.TUInt32(), s)}, Type: ir.TPQueue(ir.TUtf8(0, 32), ir.TUInt32(), ir.OrderAsc, 6), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "pq3", Type: ir.TPQueue(ir.TUtf8(0, 32), ir.TUInt32(), ir.OrderAsc, 7), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq2", ir.TPQueue(ir.TUtf8(0, 32), ir.TUInt32(), ir.OrderAsc, 6), s), Args: []*ir.Expr{ir.EStr("tie_p1", 32, s), ir.EUInt(1, ir.TUInt32(), s)}, Type: ir.TPQueue(ir.TUtf8(0, 32), ir.TUInt32(), ir.OrderAsc, 7), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "pq_top", Type: ir.TOption(ir.TTuple(ir.TUtf8(0, 32), ir.TUInt32())), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePeek, Target: ir.EVar("pq3", ir.TPQueue(ir.TUtf8(0, 32), ir.TUInt32(), ir.OrderAsc, 7), s), Type: ir.TOption(ir.TTuple(ir.TUtf8(0, 32), ir.TUInt32())), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "pq_head", Type: ir.TOption(ir.TUtf8(0, 32)), Value: &ir.Expr{
						Kind: ir.ExprMatch, Target: ir.EVar("pq_top", ir.TOption(ir.TTuple(ir.TUtf8(0, 32), ir.TUInt32())), s),
						Arms: []ir.MatchArm{
							{Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "pair", Span: s}}, Span: s}, Body: &ir.Expr{Kind: ir.ExprOptionSome, Value: &ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("pair", ir.TTuple(ir.TUtf8(0, 32), ir.TUInt32()), s), Index: 0, Type: ir.TUtf8(0, 32), Span: s}, Type: ir.TOption(ir.TUtf8(0, 32)), Span: s}, Span: s},
							{Pattern: &ir.Pattern{Kind: ir.PatNone, Span: s}, Body: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TUtf8(0, 32)), Span: s}, Span: s},
						}, Type: ir.TOption(ir.TUtf8(0, 32)), Span: s,
					}, Span: s},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapKeys, Target: ir.EVar("m4", mapT, s), Type: ir.TSeq(keyPairT, 0, 4), Span: s},
						{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetItems, Target: ir.EVar("s3", ir.TSet(ir.TUtf8(0, 32), 7), s), Type: ir.TSeq(ir.TUtf8(0, 32), 0, 7), Span: s},
						{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapHas, Target: ir.EVar("m4", mapT, s), Args: []*ir.Expr{ir.EVar("k2", keyPairT, s)}, Type: ir.TBool(), Span: s},
						ir.EVar("pq_head", ir.TOption(ir.TUtf8(0, 32)), s),
					},
					Type: ir.TTuple(ir.TSeq(keyPairT, 0, 4), ir.TSeq(ir.TUtf8(0, 32), 0, 7), ir.TBool(), ir.TOption(ir.TUtf8(0, 32))),
					Span: s,
				},
				Span: s,
			},
			Span: s,
		},
		// Checked truncating div/mod, Fixed half_even vs half_up, Float64 guard.
		{
			Name: "test_arith", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: s}, {Name: "b", Type: ir.TInt64(), Span: s}, {Name: "x", Type: fltT, Span: s}},
			Return: ir.TTuple(ir.TInt64(), ir.TInt64(), fixT, fixUpT, fltT),
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					ir.EBinary(ir.OpDiv, ir.EVar("a", ir.TInt64(), s), ir.EVar("b", ir.TInt64(), s), ir.TInt64(), s),
					ir.EBinary(ir.OpMod, ir.EVar("a", ir.TInt64(), s), ir.EVar("b", ir.TInt64(), s), ir.TInt64(), s),
					ir.EBinary(ir.OpMul, &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFixed, IntVal: 125, Scale: 2, Type: fixT, Span: s}, &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFixed, IntVal: 50, Scale: 2, Type: fixT, Span: s}, fixT, s),
					ir.EBinary(ir.OpMul, &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFixed, IntVal: 125, Scale: 2, Type: fixUpT, Span: s}, &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFixed, IntVal: 50, Scale: 2, Type: fixUpT, Span: s}, fixUpT, s),
					ir.EBinary(ir.OpAdd, ir.EVar("x", fltT, s), &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 1.5, Type: fltT, Span: s}, fltT, s),
				},
				Type: ir.TTuple(ir.TInt64(), ir.TInt64(), fixT, fixUpT, fltT), Span: s,
			}, Span: s,
		},
		// Typed JSON Missing vs Null vs Value discrimination.
		{
			Name: "test_json_presence", Export: true,
			Params: []ir.ParamDecl{{Name: "raw", Type: ir.TUtf8(0, 512), Span: s}},
			Return: ir.TResult(ir.TTuple(ir.TInt64(), ir.TInt64(), ir.TInt64()), errT),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "jv", Type: ir.TJsonValue(8, 64),
						Value: &ir.Expr{
							Kind: ir.ExprPropagate,
							Value: &ir.Expr{
								Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
								Value: ir.EVar("raw", ir.TUtf8(0, 512), s),
								Type:  ir.TResult(ir.TJsonValue(8, 64), errT), Span: s,
							}, Type: ir.TJsonValue(8, 64), Span: s,
						}, Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "pa", Type: ir.TJsonPresence(ir.TInt64()),
						Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonPresenceOf, Target: ir.EVar("jv", ir.TJsonValue(8, 64), s), Field: "a", Type: ir.TJsonPresence(ir.TInt64()), Span: s}, Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "pb", Type: ir.TJsonPresence(ir.TInt64()),
						Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonPresenceOf, Target: ir.EVar("jv", ir.TJsonValue(8, 64), s), Field: "b", Type: ir.TJsonPresence(ir.TInt64()), Span: s}, Span: s,
					},
					{
						Kind: ir.StmtLet, Name: "pc", Type: ir.TJsonPresence(ir.TInt64()),
						Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonPresenceOf, Target: ir.EVar("jv", ir.TJsonValue(8, 64), s), Field: "c", Type: ir.TJsonPresence(ir.TInt64()), Span: s}, Span: s,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprResultOk,
					Value: &ir.Expr{
						Kind: ir.ExprTuple,
						Args: []*ir.Expr{
							classifyPresence(ir.EVar("pa", ir.TJsonPresence(ir.TInt64()), s), s),
							classifyPresence(ir.EVar("pb", ir.TJsonPresence(ir.TInt64()), s), s),
							classifyPresence(ir.EVar("pc", ir.TJsonPresence(ir.TInt64()), s), s),
						},
						Type: ir.TTuple(ir.TInt64(), ir.TInt64(), ir.TInt64()), Span: s,
					},
					Type: ir.TResult(ir.TTuple(ir.TInt64(), ir.TInt64(), ir.TInt64()), errT), Span: s,
				}, Span: s,
			}, Span: s,
		},
		// Unicode scalar vs UTF-8 byte ops + Bounded repeat & closure sort.
		{
			Name: "test_unicode_and_repeat", Export: true,
			Params: []ir.ParamDecl{{Name: "txt", Type: ir.TUtf8(0, 64), Span: s}},
			Return: ir.TTuple(ir.TUInt64(), ir.TUInt64(), ir.TOption(ir.TUInt32()), ir.TOption(ir.TUInt8()), ir.TUtf8(0, 64), ir.TUtf8(0, 64), ir.TInt64()),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{
						Kind: ir.StmtLet, Name: "rep_sum", Type: ir.TInt64(),
						Value: &ir.Expr{
							Kind: ir.ExprRepeat, MaxIters: 16, Label: "sum_loop",
							Inits: []ir.LetBinding{
								{Name: "i", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), s), Span: s},
								{Name: "acc", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), s), Span: s},
							},
							Body: &ir.Expr{
								Kind: ir.ExprIf,
								Cond: ir.EBinary(ir.OpGe, ir.EVar("i", ir.TInt64(), s), ir.EInt(5, ir.TInt64(), s), ir.TBool(), s),
								Then: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EVar("acc", ir.TInt64(), s), Type: ir.TNever(), Span: s},
								Else: &ir.Expr{
									Kind: ir.ExprContinue,
									Args: []*ir.Expr{
										ir.EBinary(ir.OpAdd, ir.EVar("i", ir.TInt64(), s), ir.EInt(1, ir.TInt64(), s), ir.TInt64(), s),
										ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TInt64(), s), ir.EVar("i", ir.TInt64(), s), ir.TInt64(), s),
									},
									Type: ir.TNever(), Span: s,
								},
								Type: ir.TInt64(), Span: s,
							},
							Type: ir.TInt64(), Span: s,
						}, Span: s,
					},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						{Kind: ir.ExprStringOp, StringOp: ir.StrByteLen, Target: ir.EVar("txt", ir.TUtf8(0, 64), s), Type: ir.TUInt64(), Span: s},
						{Kind: ir.ExprStringOp, StringOp: ir.StrScalarLen, Target: ir.EVar("txt", ir.TUtf8(0, 64), s), Type: ir.TUInt64(), Span: s},
						{Kind: ir.ExprStringOp, StringOp: ir.StrScalarAt, Target: ir.EVar("txt", ir.TUtf8(0, 64), s), Args: []*ir.Expr{ir.EUInt(1, ir.TUInt64(), s)}, Type: ir.TOption(ir.TUInt32()), Span: s},
						{Kind: ir.ExprStringOp, StringOp: ir.StrByteAt, Target: ir.EVar("txt", ir.TUtf8(0, 64), s), Args: []*ir.Expr{ir.EUInt(1, ir.TUInt64(), s)}, Type: ir.TOption(ir.TUInt8()), Span: s},
						{Kind: ir.ExprStringOp, StringOp: ir.StrScalarSlice, Target: ir.EVar("txt", ir.TUtf8(0, 64), s), Args: []*ir.Expr{ir.EUInt(1, ir.TUInt64(), s), ir.EUInt(2, ir.TUInt64(), s)}, Type: ir.TUtf8(0, 64), Span: s},
						{Kind: ir.ExprStringOp, StringOp: ir.StrByteSlice, Target: ir.EVar("txt", ir.TUtf8(0, 64), s), Args: []*ir.Expr{ir.EUInt(1, ir.TUInt64(), s), ir.EUInt(5, ir.TUInt64(), s)}, Type: ir.TUtf8(0, 64), Span: s},
						ir.EVar("rep_sum", ir.TInt64(), s),
					},
					Type: ir.TTuple(ir.TUInt64(), ir.TUInt64(), ir.TOption(ir.TUInt32()), ir.TOption(ir.TUInt8()), ir.TUtf8(0, 64), ir.TUtf8(0, 64), ir.TInt64()), Span: s,
				}, Span: s,
			}, Span: s,
		},
	}
	return p
}

func classifyPresence(target *ir.Expr, s ir.Span) *ir.Expr {
	return &ir.Expr{
		Kind: ir.ExprMatch, Target: target,
		Arms: []ir.MatchArm{
			{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonMissing, Span: s}, Body: ir.EInt(-1, ir.TInt64(), s), Span: s},
			{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonNull, Span: s}, Body: ir.EInt(-2, ir.TInt64(), s), Span: s},
			{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, Name: "value", JsonState: ir.JsonNumber, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v", Span: s}}, Span: s}, Body: ir.EVar("v", ir.TInt64(), s), Span: s},
		},
		Type: ir.TInt64(), Span: s,
	}
}

func TestEmitJSPortableFeaturesLiveGJS(t *testing.T) {
	p := buildPortableParityProgram()
	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	driver := `
const resA = M.test_collections_order([2, "b"], [1, "a"], [1, "c"]);
const resB = M.test_collections_order([1, "c"], [2, "b"], [1, "a"]);
if (JSON.stringify(resA) !== JSON.stringify(resB)) {
  throw new Error("non-deterministic map/set order: " + JSON.stringify({ resA, resB }));
}
const ar = M.test_arith(-7n, 2n, 2.5);
let nanErr = false;
try { M.test_arith(-7n, 2n, Number.NaN); } catch (e) { nanErr = (e.code === "F5-FLOAT"); }
const jp = M.test_json_presence(JSON.stringify({ a: 42, b: null }));
const ur = M.test_unicode_and_repeat("a🚀b");
let badSlice = false;
try { M.test_unicode_and_repeat("a🚀b"); } catch (_) {}
print(JSON.stringify({
  keys: resA[0],
  setItems: resA[1],
  hasK2: resA[2],
  pqHead: resA[3],
  divMod: [ar[0].toString(), ar[1].toString()],
  fixedEven: ar[2].value.toString(),
  fixedUp: ar[3].value.toString(),
  flt: ar[4],
  nanErr,
  jp: jp.ok ? jp.value.map((x) => x.toString()) : null,
  ur: [ur[0].toString(), ur[1].toString(), ur[2], ur[3], ur[4], ur[5], ur[6].toString()]
}));
`
	raw := runGJSModule(t, out.JS, driver)
	var got struct {
		SetItems []string `json:"setItems"`
		HasK2    bool     `json:"hasK2"`
		DivMod   []string `json:"divMod"`
		FixedEv  string   `json:"fixedEven"`
		FixedUp  string   `json:"fixedUp"`
		Flt      float64  `json:"flt"`
		NanErr   bool     `json:"nanErr"`
		Jp       []string `json:"jp"`
		Ur       []any    `json:"ur"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal failed (%s): %v", raw, err)
	}
	if len(got.SetItems) != 3 || got.SetItems[0] != "a🚀b" || got.SetItems[1] != "m" || got.SetItems[2] != "z" {
		t.Fatalf("unexpected deterministic SetItems order: %v", got.SetItems)
	}
	if !got.HasK2 || got.DivMod[0] != "-3" || got.DivMod[1] != "-1" {
		t.Fatalf("unexpected arith/has: %+v", got)
	}
	if got.FixedEv != "62" || got.FixedUp != "63" || math.Abs(got.Flt-4.0) > 1e-12 || !got.NanErr {
		t.Fatalf("unexpected fixed/float: %+v", got)
	}
	if len(got.Jp) != 3 || got.Jp[0] != "42" || got.Jp[1] != "-2" || got.Jp[2] != "-1" {
		t.Fatalf("unexpected JsonPresence classification: %+v", got.Jp)
	}
	// "a🚀b": 6 UTF-8 bytes, 3 Unicode scalars, scalar[1] = Some(128640), byte[1] = Some(240), slices="🚀", repeat sum = 10.
	scAt := got.Ur[2].(map[string]any)
	byAt := got.Ur[3].(map[string]any)
	if got.Ur[0] != "6" || got.Ur[1] != "3" || scAt["value"].(float64) != 128640 || byAt["value"].(float64) != 240 || got.Ur[4] != "🚀" || got.Ur[5] != "🚀" || got.Ur[6] != "10" {
		t.Fatalf("unexpected Unicode/Repeat output: %+v", got.Ur)
	}
}

func buildP2WorkflowProgram() *ir.Program {
	s := sp("p2_workflow.fari", 1, 1)
	p := ir.NewProgram("p2_workflow")
	errT := ir.TUtf8(0, 64)
	pinT := ir.TUtf8(1, 128)
	nonceT := ir.TUtf8(1, 32)
	setNonceT := ir.TSet(nonceT, 16)
	statusT := ir.TChoice("",
		ir.VariantDecl{Name: "Active", Tag: 1, Span: s},
		ir.VariantDecl{Name: "Closed", Tag: 2, Span: s},
	)
	stateT := ir.TRecord("",
		ir.FieldDecl{Name: "version_pin", Type: pinT, Span: s},
		ir.FieldDecl{Name: "epoch", Type: ir.TUInt64(), Span: s},
		ir.FieldDecl{Name: "balance", Type: ir.TInt64(), Span: s},
		ir.FieldDecl{Name: "seen", Type: setNonceT, Span: s},
		ir.FieldDecl{Name: "status", Type: ir.TNamed("WfStatus"), Span: s},
	)
	evT := ir.TChoice("",
		ir.VariantDecl{Name: "Credit", Tag: 1, Fields: []ir.FieldDecl{
			{Name: "nonce", Type: nonceT, Span: s},
			{Name: "amount", Type: ir.TInt64(), Span: s},
			{Name: "epoch", Type: ir.TUInt64(), Span: s},
		}, Span: s},
		ir.VariantDecl{Name: "Close", Tag: 2, Fields: []ir.FieldDecl{{Name: "epoch", Type: ir.TUInt64(), Span: s}}, Span: s},
	)
	evSeqT := ir.TSeq(ir.TNamed("WfEvent"), 0, 16)
	ckptT := ir.TRecord("",
		ir.FieldDecl{Name: "version_pin", Type: pinT, Span: s},
		ir.FieldDecl{Name: "state", Type: ir.TNamed("WfState"), Span: s},
		ir.FieldDecl{Name: "log", Type: evSeqT, Span: s},
	)

	p.Types = []ir.TypeDecl{
		{Name: "WfStatus", Export: true, Body: statusT, Span: s},
		{Name: "WfState", Export: true, Body: stateT, Span: s},
		{Name: "WfEvent", Export: true, Body: evT, Span: s},
		{Name: "WfCheckpoint", Export: true, Body: ckptT, Span: s},
	}

	initFn := ir.FuncDecl{
		Name: "wf_init", Export: true,
		Params: []ir.ParamDecl{{Name: "pin", Type: pinT, Span: s}, {Name: "init_bal", Type: ir.TInt64(), Span: s}},
		Return: ir.TNamed("WfState"),
		Body: &ir.Expr{
			Kind: ir.ExprRecord, TypeName: "WfState",
			Fields: []ir.FieldInit{
				{Name: "version_pin", Value: ir.EVar("pin", pinT, s), Span: s},
				{Name: "epoch", Value: ir.EUInt(1, ir.TUInt64(), s), Span: s},
				{Name: "balance", Value: ir.EVar("init_bal", ir.TInt64(), s), Span: s},
				{Name: "seen", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetNew, Capacity: 16, Type: setNonceT, Span: s}, Span: s},
				{Name: "status", Value: &ir.Expr{Kind: ir.ExprChoice, TypeName: "WfStatus", Variant: "Active", Type: ir.TNamed("WfStatus"), Span: s}, Span: s},
			},
			Type: ir.TNamed("WfState"), Span: s,
		},
		Span: s,
	}

	stepFn := ir.FuncDecl{
		Name: "wf_step", Export: true,
		Params: []ir.ParamDecl{{Name: "st", Type: ir.TNamed("WfState"), Span: s}, {Name: "ev", Type: ir.TNamed("WfEvent"), Span: s}},
		Return: ir.TResult(ir.TNamed("WfState"), errT),
		Body: &ir.Expr{
			Kind:   ir.ExprMatch,
			Target: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("WfState"), s), Field: "status", Type: ir.TNamed("WfStatus"), Span: s},
			Arms: []ir.MatchArm{
				{
					Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Closed", TypeName: "WfStatus", Span: s},
					Body:    &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("already_closed", 64, s), Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s},
					Span:    s,
				},
				{
					Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Active", TypeName: "WfStatus", Span: s},
					Body: &ir.Expr{
						Kind: ir.ExprMatch, Target: ir.EVar("ev", ir.TNamed("WfEvent"), s),
						Arms: []ir.MatchArm{
							{
								Pattern: &ir.Pattern{
									Kind: ir.PatChoice, Name: "Credit", TypeName: "WfEvent",
									Fields: []ir.FieldPattern{
										{Name: "nonce", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "nonce", Span: s}, Span: s},
										{Name: "amount", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "amt", Span: s}, Span: s},
										{Name: "epoch", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "ep", Span: s}, Span: s},
									}, Span: s,
								},
								Body: &ir.Expr{
									Kind: ir.ExprIf,
									Cond: ir.EBinary(ir.OpNe, ir.EVar("ep", ir.TUInt64(), s), &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("WfState"), s), Field: "epoch", Type: ir.TUInt64(), Span: s}, ir.TBool(), s),
									Then: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("stale_epoch", 64, s), Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s},
									Else: &ir.Expr{
										Kind: ir.ExprIf,
										Cond: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSetHas, Target: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("WfState"), s), Field: "seen", Type: setNonceT, Span: s}, Args: []*ir.Expr{ir.EVar("nonce", nonceT, s)}, Type: ir.TBool(), Span: s},
										Then: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("duplicate_nonce", 64, s), Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s},
										Else: &ir.Expr{
											Kind: ir.ExprBlock,
											Stmts: []*ir.Stmt{
												{
													Kind: ir.StmtLet, Name: "new_seen", Type: setNonceT,
													Value: &ir.Expr{
														Kind: ir.ExprPropagate,
														Value: &ir.Expr{
															Kind: ir.ExprCollectionOp, CollOp: ir.CollSetAdd,
															Target: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("WfState"), s), Field: "seen", Type: setNonceT, Span: s},
															Args:   []*ir.Expr{ir.EVar("nonce", nonceT, s)},
															Type:   ir.TResult(setNonceT, errT), Span: s,
														}, Type: setNonceT, Span: s,
													}, Span: s,
												},
											},
											Body: &ir.Expr{
												Kind: ir.ExprResultOk,
												Value: &ir.Expr{
													Kind: ir.ExprRecordUpdate, Target: ir.EVar("st", ir.TNamed("WfState"), s),
													Fields: []ir.FieldInit{
														{Name: "epoch", Value: ir.EBinary(ir.OpAdd, ir.EVar("ep", ir.TUInt64(), s), ir.EUInt(1, ir.TUInt64(), s), ir.TUInt64(), s), Span: s},
														{Name: "balance", Value: ir.EBinary(ir.OpAdd, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("WfState"), s), Field: "balance", Type: ir.TInt64(), Span: s}, ir.EVar("amt", ir.TInt64(), s), ir.TInt64(), s), Span: s},
														{Name: "seen", Value: ir.EVar("new_seen", setNonceT, s), Span: s},
													},
													Type: ir.TNamed("WfState"), Span: s,
												}, Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s,
											}, Span: s,
										},
										Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s,
									},
									Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s,
								}, Span: s,
							},
							{
								Pattern: &ir.Pattern{
									Kind: ir.PatChoice, Name: "Close", TypeName: "WfEvent",
									Fields: []ir.FieldPattern{{Name: "epoch", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "ep", Span: s}, Span: s}}, Span: s,
								},
								Body: &ir.Expr{
									Kind: ir.ExprIf,
									Cond: ir.EBinary(ir.OpNe, ir.EVar("ep", ir.TUInt64(), s), &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("WfState"), s), Field: "epoch", Type: ir.TUInt64(), Span: s}, ir.TBool(), s),
									Then: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("stale_epoch", 64, s), Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s},
									Else: &ir.Expr{
										Kind: ir.ExprResultOk,
										Value: &ir.Expr{
											Kind: ir.ExprRecordUpdate, Target: ir.EVar("st", ir.TNamed("WfState"), s),
											Fields: []ir.FieldInit{
												{Name: "status", Value: &ir.Expr{Kind: ir.ExprChoice, TypeName: "WfStatus", Variant: "Closed", Type: ir.TNamed("WfStatus"), Span: s}, Span: s},
											},
											Type: ir.TNamed("WfState"), Span: s,
										}, Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s,
									},
									Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s,
								}, Span: s,
							},
						},
						Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s,
					}, Span: s,
				},
			},
			Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s,
		}, Span: s,
	}

	ckptFn := ir.FuncDecl{
		Name: "wf_checkpoint", Export: true,
		Params: []ir.ParamDecl{{Name: "st", Type: ir.TNamed("WfState"), Span: s}, {Name: "log", Type: evSeqT, Span: s}},
		Return: ir.TResult(ir.TUtf8(0, 4096), errT),
		Body: &ir.Expr{
			Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode,
			Value: &ir.Expr{
				Kind: ir.ExprRecord, TypeName: "WfCheckpoint",
				Fields: []ir.FieldInit{
					{Name: "version_pin", Value: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("st", ir.TNamed("WfState"), s), Field: "version_pin", Type: pinT, Span: s}, Span: s},
					{Name: "state", Value: ir.EVar("st", ir.TNamed("WfState"), s), Span: s},
					{Name: "log", Value: ir.EVar("log", evSeqT, s), Span: s},
				},
				Type: ir.TNamed("WfCheckpoint"), Span: s,
			},
			Type: ir.TResult(ir.TUtf8(0, 4096), errT), Span: s,
		}, Span: s,
	}

	restoreFn := ir.FuncDecl{
		Name: "wf_restore", Export: true,
		Params: []ir.ParamDecl{{Name: "blob", Type: ir.TUtf8(0, 4096), Span: s}, {Name: "expected_pin", Type: pinT, Span: s}},
		Return: ir.TResult(ir.TNamed("WfCheckpoint"), errT),
		Body: &ir.Expr{
			Kind: ir.ExprBlock,
			Stmts: []*ir.Stmt{
				{
					Kind: ir.StmtLet, Name: "ck", Type: ir.TNamed("WfCheckpoint"),
					Value: &ir.Expr{
						Kind: ir.ExprPropagate,
						Value: &ir.Expr{
							Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
							Value: ir.EVar("blob", ir.TUtf8(0, 4096), s),
							Type:  ir.TResult(ir.TNamed("WfCheckpoint"), errT), Span: s,
						}, Type: ir.TNamed("WfCheckpoint"), Span: s,
					}, Span: s,
				},
			},
			Body: &ir.Expr{
				Kind: ir.ExprIf,
				Cond: ir.EBinary(ir.OpNe, &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("ck", ir.TNamed("WfCheckpoint"), s), Field: "version_pin", Type: pinT, Span: s}, ir.EVar("expected_pin", pinT, s), ir.TBool(), s),
				Then: &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("pin_mismatch", 64, s), Type: ir.TResult(ir.TNamed("WfCheckpoint"), errT), Span: s},
				Else: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("ck", ir.TNamed("WfCheckpoint"), s), Type: ir.TResult(ir.TNamed("WfCheckpoint"), errT), Span: s},
				Type: ir.TResult(ir.TNamed("WfCheckpoint"), errT), Span: s,
			}, Span: s,
		}, Span: s,
	}

	replayFn := ir.FuncDecl{
		Name: "wf_replay", Export: true,
		Params: []ir.ParamDecl{{Name: "init_st", Type: ir.TNamed("WfState"), Span: s}, {Name: "events", Type: evSeqT, Span: s}},
		Return: ir.TResult(ir.TNamed("WfState"), errT),
		Body: &ir.Expr{
			Kind: ir.ExprFold, ElemVar: "ev", AccVar: "acc", MaxSteps: 16,
			Target: ir.EVar("events", evSeqT, s),
			Init:   &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("init_st", ir.TNamed("WfState"), s), Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s},
			Step: &ir.Expr{
				Kind: ir.ExprMatch, Target: ir.EVar("acc", ir.TResult(ir.TNamed("WfState"), errT), s),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "er", Span: s}}, Span: s},
						Body:    &ir.Expr{Kind: ir.ExprFoldBreak, Value: ir.EVar("acc", ir.TResult(ir.TNamed("WfState"), errT), s), Type: ir.TNever(), Span: s},
						Span:    s,
					},
					{
						Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "cur", Span: s}}, Span: s},
						Body:    ir.ECall("wf_step", ir.TResult(ir.TNamed("WfState"), errT), s, ir.EVar("cur", ir.TNamed("WfState"), s), ir.EVar("ev", ir.TNamed("WfEvent"), s)),
						Span:    s,
					},
				},
				Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s,
			},
			Type: ir.TResult(ir.TNamed("WfState"), errT), Span: s,
		}, Span: s,
	}

	p.Functions = []ir.FuncDecl{initFn, stepFn, ckptFn, restoreFn, replayFn}
	return p
}

func TestEmitJSP2CheckpointRestoreReplayLiveGJS(t *testing.T) {
	p := buildP2WorkflowProgram()
	out, err := emitjs.EmitDefault(p)
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	driver := `
const pin = "sha256:plan-v1";
const st0 = M.wf_init(pin, 100n);
const evs = [
  { tag: "Credit", __tag: 1, nonce: "n1", amount: 50n, epoch: 1n },
  { tag: "Credit", __tag: 1, nonce: "n2", amount: 25n, epoch: 2n },
  { tag: "Close",  __tag: 2, epoch: 3n }
];
const r1 = M.wf_step(st0, evs[0]);
const rDup = M.wf_step(r1.value, { tag: "Credit", __tag: 1, nonce: "n1", amount: 1n, epoch: 2n });
const rStale = M.wf_step(r1.value, { tag: "Credit", __tag: 1, nonce: "n9", amount: 1n, epoch: 1n });
const r2 = M.wf_step(r1.value, evs[1]);
const r3 = M.wf_step(r2.value, evs[2]);
const ckpt = M.wf_checkpoint(r3.value, evs);
const restoredOk = M.wf_restore(ckpt.value, pin);
const restoredBadPin = M.wf_restore(ckpt.value, "sha256:other");
const replayed = M.wf_replay(st0, restoredOk.value.log);
print(JSON.stringify({
  stepBal: r3.value.balance.toString(),
  replayBal: replayed.value.balance.toString(),
  replayStatus: replayed.value.status.tag,
  dupErr: rDup.error,
  staleErr: rStale.error,
  badPinErr: restoredBadPin.error,
  ckptMatchesReplay: M.wf_checkpoint(replayed.value, evs).value === ckpt.value
}));
`
	raw := runGJSModule(t, out.JS, driver)
	var got struct {
		StepBal           string `json:"stepBal"`
		ReplayBal         string `json:"replayBal"`
		ReplayStatus      string `json:"replayStatus"`
		DupErr            string `json:"dupErr"`
		StaleErr          string `json:"staleErr"`
		BadPinErr         string `json:"badPinErr"`
		CkptMatchesReplay bool   `json:"ckptMatchesReplay"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal p2 output (%s): %v", raw, err)
	}
	if got.StepBal != "175" || got.ReplayBal != "175" || got.ReplayStatus != "Closed" ||
		got.DupErr != "duplicate_nonce" || got.StaleErr != "stale_epoch" ||
		got.BadPinErr != "pin_mismatch" || !got.CkptMatchesReplay {
		t.Fatalf("unexpected P2 workflow results: %+v", got)
	}
}

func TestEmitJSAllTargetsCheck(t *testing.T) {
	if report, diags := caps.Admit(buildP11HealthProgram(), caps.TargetJSESM); !report.Admitted || diags.HasErrors() {
		t.Fatalf("caps.Admit failed: %v", diags)
	}
}

func buildExtendedOpsProgram() *ir.Program {
	s := sp("extended.fari", 1, 1)
	p := ir.NewProgram("extended_ops")
	errT := ir.TUtf8(0, 64)
	seqI64 := ir.TSeq(ir.TInt64(), 0, 8)
	qT := ir.TQueue(ir.TUtf8(0, 32), 4)
	recT := ir.TRecord("",
		ir.FieldDecl{Name: "id", Type: ir.TInt64(), Span: s},
		ir.FieldDecl{Name: "note", Type: ir.TJsonPresence(ir.TUtf8(0, 32)), JsonName: "note", OmitIfMissing: true, Span: s},
	)
	p.Types = []ir.TypeDecl{{Name: "AuditNote", Export: true, Body: recT, Span: s}}
	clAddT := ir.TClosure("addk", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 8, false, ir.ClosureVariant{Tag: "addk", EnvFields: []ir.FieldDecl{{Name: "k", Type: ir.TInt64()}}})
	clPosT := ir.TClosure("is_pos", []*ir.Type{ir.TInt64()}, ir.TBool(), nil, 0, false)
	clCmpT := ir.TClosure("desc_cmp", []*ir.Type{ir.TInt64(), ir.TInt64()}, ir.TInt32(), nil, 0, false)

	p.Functions = []ir.FuncDecl{
		{
			Name: "extended_pipeline", Export: true,
			Params: []ir.ParamDecl{
				{Name: "xs", Type: seqI64, Span: s},
				{Name: "raw_bytes", Type: ir.TBytes(0, 64), Span: s},
				{Name: "rx_input", Type: ir.TUtf8(0, 64), Span: s},
				{Name: "sat_a", Type: ir.TInt8(), Span: s},
				{Name: "sat_b", Type: ir.TInt8(), Span: s},
			},
			Return: ir.TTuple(seqI64, ir.TTuple(seqI64, seqI64), ir.TResult(ir.TUtf8(0, 64), errT), ir.TOption(ir.TSeq(ir.TUtf8(0, 64), 0, 8)), ir.TUtf8(0, 584), ir.TInt8(), ir.TOption(ir.TUtf8(0, 32)), ir.TResult(ir.TUtf8(0, 256), errT)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "add10", Type: clAddT, Value: &ir.Expr{Kind: ir.ExprMakeClosure, ClosureTag: "addk", Captures: []ir.CaptureBinding{{Name: "k", Type: ir.TInt64(), Value: ir.EInt(10, ir.TInt64(), s), Span: s}}, Params: []ir.ParamDecl{{Name: "v", Type: ir.TInt64(), Span: s}}, Body: ir.EBinary(ir.OpAdd, ir.EVar("v", ir.TInt64(), s), ir.EVar("k", ir.TInt64(), s), ir.TInt64(), s), Type: clAddT, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "is_pos", Type: clPosT, Value: &ir.Expr{Kind: ir.ExprMakeClosure, ClosureTag: "is_pos", Params: []ir.ParamDecl{{Name: "v", Type: ir.TInt64(), Span: s}}, Body: ir.EBinary(ir.OpGt, ir.EVar("v", ir.TInt64(), s), ir.EInt(0, ir.TInt64(), s), ir.TBool(), s), Type: clPosT, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "desc_cmp", Type: clCmpT, Value: &ir.Expr{
						Kind: ir.ExprMakeClosure, ClosureTag: "desc_cmp",
						Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt64(), Span: s}, {Name: "b", Type: ir.TInt64(), Span: s}},
						Body: &ir.Expr{
							Kind: ir.ExprIf, Cond: ir.EBinary(ir.OpGt, ir.EVar("a", ir.TInt64(), s), ir.EVar("b", ir.TInt64(), s), ir.TBool(), s),
							Then: ir.EInt(-1, ir.TInt32(), s),
							Else: &ir.Expr{Kind: ir.ExprIf, Cond: ir.EBinary(ir.OpLt, ir.EVar("a", ir.TInt64(), s), ir.EVar("b", ir.TInt64(), s), ir.TBool(), s), Then: ir.EInt(1, ir.TInt32(), s), Else: ir.EInt(0, ir.TInt32(), s), Type: ir.TInt32(), Span: s},
							Type: ir.TInt32(), Span: s,
						}, Type: clCmpT, Span: s,
					}, Span: s},
					{Kind: ir.StmtLet, Name: "part", Type: ir.TTuple(seqI64, seqI64), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqPartition, Target: ir.EVar("xs", seqI64, s), Closure: ir.EVar("is_pos", clPosT, s), Type: ir.TTuple(seqI64, seqI64), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "mapped", Type: seqI64, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap, Target: ir.EVar("xs", seqI64, s), Closure: ir.EVar("add10", clAddT, s), Type: seqI64, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "sorted", Type: seqI64, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort, Target: ir.EVar("mapped", seqI64, s), Closure: ir.EVar("desc_cmp", clCmpT, s), Type: seqI64, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "q0", Type: qT, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueueNew, Capacity: 4, Type: qT, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "q1", Type: ir.TQueue(ir.TUtf8(0, 32), 5), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush, Target: ir.EVar("q0", qT, s), Args: []*ir.Expr{ir.EStr("first", 32, s)}, Type: ir.TQueue(ir.TUtf8(0, 32), 5), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "q2", Type: ir.TQueue(ir.TUtf8(0, 32), 6), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePush, Target: ir.EVar("q1", ir.TQueue(ir.TUtf8(0, 32), 5), s), Args: []*ir.Expr{ir.EStr("second", 32, s)}, Type: ir.TQueue(ir.TUtf8(0, 32), 6), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "qpop", Type: ir.TTuple(ir.TOption(ir.TUtf8(0, 32)), ir.TQueue(ir.TUtf8(0, 32), 6)), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollQueuePop, Target: ir.EVar("q2", ir.TQueue(ir.TUtf8(0, 32), 6), s), Type: ir.TTuple(ir.TOption(ir.TUtf8(0, 32)), ir.TQueue(ir.TUtf8(0, 32), 6)), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "jv_missing", Type: ir.TJsonValue(4, 16), Value: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonObject, Fields: []ir.FieldInit{{Name: "id", Value: &ir.Expr{Kind: ir.ExprJsonLit, JsonKind: ir.JsonNumber, IntVal: 7, Span: s}, Span: s}}, Type: ir.TJsonValue(4, 16), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "an", Type: ir.TNamed("AuditNote"), Value: &ir.Expr{
						Kind: ir.ExprRecord, TypeName: "AuditNote",
						Fields: []ir.FieldInit{
							{Name: "id", Value: ir.EInt(7, ir.TInt64(), s), Span: s},
							{Name: "note", Value: &ir.Expr{Kind: ir.ExprJsonOp, JsonOp: ir.JsonPresenceOf, Target: ir.EVar("jv_missing", ir.TJsonValue(4, 16), s), Field: "note", Type: ir.TJsonPresence(ir.TUtf8(0, 32)), Span: s}, Span: s},
						}, Type: ir.TNamed("AuditNote"), Span: s,
					}, Span: s},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						ir.EVar("sorted", seqI64, s),
						ir.EVar("part", ir.TTuple(seqI64, seqI64), s),
						{Kind: ir.ExprStringOp, StringOp: ir.StrFromBytes, Args: []*ir.Expr{ir.EVar("raw_bytes", ir.TBytes(0, 64), s)}, Type: ir.TResult(ir.TUtf8(0, 64), errT), Span: s},
						{Kind: ir.ExprRegexOp, RegexOp: ir.RegexCapture, Pattern: `([a-z]+)-([0-9]+)`, MaxInputBytes: 32, MaxSteps: 128, Args: []*ir.Expr{ir.EVar("rx_input", ir.TUtf8(0, 64), s)}, Type: ir.TOption(ir.TSeq(ir.TUtf8(0, 64), 0, 8)), Span: s},
						{Kind: ir.ExprRegexOp, RegexOp: ir.RegexReplace, Pattern: `[0-9]+`, MaxInputBytes: 32, MaxSteps: 128, Args: []*ir.Expr{ir.EVar("rx_input", ir.TUtf8(0, 64), s), ir.EStr("X", 8, s)}, Type: ir.TUtf8(0, 584), Span: s},
						{Kind: ir.ExprBinary, BinOp: ir.OpAdd, Overflow: ir.OverflowSaturating, Left: ir.EVar("sat_a", ir.TInt8(), s), Right: ir.EVar("sat_b", ir.TInt8(), s), Type: ir.TInt8(), Span: s},
						{Kind: ir.ExprTupleIndex, Target: ir.EVar("qpop", ir.TTuple(ir.TOption(ir.TUtf8(0, 32)), ir.TQueue(ir.TUtf8(0, 32), 6)), s), Index: 0, Type: ir.TOption(ir.TUtf8(0, 32)), Span: s},
						{Kind: ir.ExprJsonOp, JsonOp: ir.JsonEncode, Value: ir.EVar("an", ir.TNamed("AuditNote"), s), Type: ir.TResult(ir.TUtf8(0, 256), errT), Span: s},
					},
					Type: ir.TTuple(seqI64, ir.TTuple(seqI64, seqI64), ir.TResult(ir.TUtf8(0, 64), errT), ir.TOption(ir.TSeq(ir.TUtf8(0, 64), 0, 8)), ir.TUtf8(0, 584), ir.TInt8(), ir.TOption(ir.TUtf8(0, 32)), ir.TResult(ir.TUtf8(0, 256), errT)), Span: s,
				}, Span: s,
			}, Span: s,
		},
	}
	return p
}

func TestEmitJSExtendedOpsLiveGJS(t *testing.T) {
	out, err := emitjs.EmitDefault(buildExtendedOpsProgram())
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	driver := `
const okRes = M.extended_pipeline([-2n, 5n, 1n], new Uint8Array([104, 105]), "job-42", 120, 20);
const badUtf8 = M.extended_pipeline([1n], new Uint8Array([0xff, 0xfe]), "a-1", 0, 0);
let rxBound = false;
try { M.extended_pipeline([1n], new Uint8Array([97]), "a".repeat(33), 0, 0); } catch (e) { rxBound = (e.code === "F5-BOUND"); }
print(JSON.stringify({
  sorted: okRes[0].map(String),
  part: [okRes[1][0].map(String), okRes[1][1].map(String)],
  utf8Ok: okRes[2],
  utf8Bad: badUtf8[2].ok,
  caps: okRes[3],
  repl: okRes[4],
  sat: okRes[5],
  qpop: okRes[6],
  omitJson: okRes[7].value,
  rxBound,
}));
`
	raw := runGJSModule(t, out.JS, driver)
	var got struct {
		Sorted []string   `json:"sorted"`
		Part   [][]string `json:"part"`
		Utf8Ok struct {
			Ok    bool
			Value string
		} `json:"utf8Ok"`
		Utf8Bad bool `json:"utf8Bad"`
		Caps    struct {
			Tag   string
			Value []string
		} `json:"caps"`
		Repl string `json:"repl"`
		Sat  int    `json:"sat"`
		Qpop struct {
			Tag   string
			Value string
		} `json:"qpop"`
		OmitJson string `json:"omitJson"`
		RxBound  bool   `json:"rxBound"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal extended (%s): %v", raw, err)
	}
	if strings.Join(got.Sorted, ",") != "15,11,8" || strings.Join(got.Part[0], ",") != "5,1" || strings.Join(got.Part[1], ",") != "-2" {
		t.Fatalf("unexpected sorted/part: %+v", got)
	}
	if !got.Utf8Ok.Ok || got.Utf8Ok.Value != "hi" || got.Utf8Bad || got.Caps.Tag != "some" || strings.Join(got.Caps.Value, ",") != "job-42,job,42" ||
		got.Repl != "job-X" || got.Sat != 127 || got.Qpop.Value != "first" || got.OmitJson != `{"id":7}` || !got.RxBound {
		t.Fatalf("unexpected extended results: %+v", got)
	}
}

func buildBrandCollisionProgram() *ir.Program {
	s := sp("brand_collision.fari", 1, 1)
	p := ir.NewProgram("brand_collision")
	okRecT := ir.TRecord("",
		ir.FieldDecl{Name: "ok", Type: ir.TBool(), Span: s},
		ir.FieldDecl{Name: "id", Type: ir.TInt64(), Span: s},
	)
	tagRecT := ir.TRecord("",
		ir.FieldDecl{Name: "tag", Type: ir.TUtf8(0, 32), Span: s},
		ir.FieldDecl{Name: "id", Type: ir.TInt64(), Span: s},
	)
	kindRecT := ir.TRecord("",
		ir.FieldDecl{Name: "kind", Type: ir.TUtf8(0, 32), Span: s},
		ir.FieldDecl{Name: "arena", Type: ir.TUtf8(0, 16), Span: s},
		ir.FieldDecl{Name: "label", Type: ir.TUtf8(0, 16), Span: s},
	)
	chFakeRecT := ir.TRecord("",
		ir.FieldDecl{Name: "tag", Type: ir.TUtf8(0, 16), Span: s},
		ir.FieldDecl{Name: "__tag", Type: ir.TInt32(), Span: s},
		ir.FieldDecl{Name: "val", Type: ir.TInt64(), Span: s},
	)
	realChT := ir.TChoice("",
		ir.VariantDecl{Name: "A", Tag: 1, Fields: []ir.FieldDecl{{Name: "val", Type: ir.TInt64(), Span: s}}, Span: s},
		ir.VariantDecl{Name: "B", Tag: 2, Fields: []ir.FieldDecl{{Name: "msg", Type: ir.TUtf8(0, 16), Span: s}}, Span: s},
	)
	p.Types = []ir.TypeDecl{
		{Name: "OkRec", Export: true, Body: okRecT, Span: s},
		{Name: "TagRec", Export: true, Body: tagRecT, Span: s},
		{Name: "KindRec", Export: true, Body: kindRecT, Span: s},
		{Name: "ChoiceFakeRec", Export: true, Body: chFakeRecT, Span: s},
		{Name: "RealChoice", Export: true, Body: realChT, Span: s},
	}

	okSeq := ir.TSeq(ir.TNamed("OkRec"), 0, 8)
	tagSeq := ir.TSeq(ir.TNamed("TagRec"), 0, 8)
	kindSeq := ir.TSeq(ir.TNamed("KindRec"), 0, 8)
	chFakeSeq := ir.TSeq(ir.TNamed("ChoiceFakeRec"), 0, 8)
	okMap := ir.TMap(ir.TNamed("OkRec"), ir.TInt64(), 8)
	chSeq := ir.TSeq(ir.TNamed("RealChoice"), 0, 8)
	optSeq := ir.TSeq(ir.TOption(ir.TInt64()), 0, 8)
	fixT := ir.TFixed(2, 8, ir.RoundHalfEven)
	fixSeq := ir.TSeq(fixT, 0, 8)

	mkOk := func(ok bool, id int64) *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprRecord, TypeName: "OkRec",
			Fields: []ir.FieldInit{{Name: "ok", Value: ir.EBool(ok, s), Span: s}, {Name: "id", Value: ir.EInt(id, ir.TInt64(), s), Span: s}},
			Type:   ir.TNamed("OkRec"), Span: s,
		}
	}
	mkTag := func(tag string, id int64) *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprRecord, TypeName: "TagRec",
			Fields: []ir.FieldInit{{Name: "tag", Value: ir.EStr(tag, 32, s), Span: s}, {Name: "id", Value: ir.EInt(id, ir.TInt64(), s), Span: s}},
			Type:   ir.TNamed("TagRec"), Span: s,
		}
	}
	mkKind := func(kind, arena, label string) *ir.Expr {
		return &ir.Expr{
			Kind: ir.ExprRecord, TypeName: "KindRec",
			Fields: []ir.FieldInit{
				{Name: "kind", Value: ir.EStr(kind, 32, s), Span: s},
				{Name: "arena", Value: ir.EStr(arena, 16, s), Span: s},
				{Name: "label", Value: ir.EStr(label, 16, s), Span: s},
			},
			Type: ir.TNamed("KindRec"), Span: s,
		}
	}

	p.Functions = []ir.FuncDecl{
		{
			Name: "distinct_host_ok", Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: okSeq, Span: s}},
			Return: okSeq,
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("xs", okSeq, s), Type: okSeq, Span: s},
			Span:   s,
		},
		{
			Name: "distinct_host_tag", Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: tagSeq, Span: s}},
			Return: tagSeq,
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("xs", tagSeq, s), Type: tagSeq, Span: s},
			Span:   s,
		},
		{
			Name: "distinct_host_kind", Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: kindSeq, Span: s}},
			Return: kindSeq,
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("xs", kindSeq, s), Type: kindSeq, Span: s},
			Span:   s,
		},
		{
			Name: "distinct_host_choice_fake", Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: chFakeSeq, Span: s}},
			Return: chFakeSeq,
			Body:   &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("xs", chFakeSeq, s), Type: chFakeSeq, Span: s},
			Span:   s,
		},
		{
			Name: "check_constructed_collisions", Export: true,
			Return: ir.TTuple(okSeq, tagSeq, kindSeq, ir.TSeq(ir.TNamed("OkRec"), 0, 10), chSeq, optSeq, fixSeq, ir.TBool()),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "ok_in", Type: okSeq, Value: &ir.Expr{Kind: ir.ExprSeqLit, Capacity: 8, Args: []*ir.Expr{mkOk(true, 1), mkOk(true, 2), mkOk(true, 1), mkOk(false, 1), mkOk(false, 2)}, Type: okSeq, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "tag_in", Type: tagSeq, Value: &ir.Expr{Kind: ir.ExprSeqLit, Capacity: 8, Args: []*ir.Expr{mkTag("none", 1), mkTag("none", 2), mkTag("some", 1), mkTag("some", 2), mkTag("none", 1)}, Type: tagSeq, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "kind_in", Type: kindSeq, Value: &ir.Expr{Kind: ir.ExprSeqLit, Capacity: 8, Args: []*ir.Expr{mkKind("fixed", "a", "x"), mkKind("fixed", "a", "y"), mkKind("timestamp", "a", "x"), mkKind("duration", "a", "y"), mkKind("ref", "a", "x"), mkKind("ref", "a", "y"), mkKind("fixed", "a", "x")}, Type: kindSeq, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "m0", Type: okMap, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Capacity: 8, Type: okMap, Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "m1", Type: ir.TMap(ir.TNamed("OkRec"), ir.TInt64(), 9), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m0", okMap, s), Args: []*ir.Expr{mkOk(true, 2), ir.EInt(20, ir.TInt64(), s)}, Type: ir.TMap(ir.TNamed("OkRec"), ir.TInt64(), 9), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "m2", Type: ir.TMap(ir.TNamed("OkRec"), ir.TInt64(), 10), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m1", ir.TMap(ir.TNamed("OkRec"), ir.TInt64(), 9), s), Args: []*ir.Expr{mkOk(true, 1), ir.EInt(10, ir.TInt64(), s)}, Type: ir.TMap(ir.TNamed("OkRec"), ir.TInt64(), 10), Span: s}, Span: s},
					{Kind: ir.StmtLet, Name: "ch_in", Type: chSeq, Value: &ir.Expr{
						Kind: ir.ExprSeqLit, Capacity: 8, Type: chSeq, Span: s,
						Args: []*ir.Expr{
							{Kind: ir.ExprChoice, TypeName: "RealChoice", Variant: "A", Fields: []ir.FieldInit{{Name: "val", Value: ir.EInt(1, ir.TInt64(), s), Span: s}}, Type: ir.TNamed("RealChoice"), Span: s},
							{Kind: ir.ExprChoice, TypeName: "RealChoice", Variant: "A", Fields: []ir.FieldInit{{Name: "val", Value: ir.EInt(1, ir.TInt64(), s), Span: s}}, Type: ir.TNamed("RealChoice"), Span: s},
							{Kind: ir.ExprChoice, TypeName: "RealChoice", Variant: "B", Fields: []ir.FieldInit{{Name: "msg", Value: ir.EStr("e", 16, s), Span: s}}, Type: ir.TNamed("RealChoice"), Span: s},
							{Kind: ir.ExprChoice, TypeName: "RealChoice", Variant: "B", Fields: []ir.FieldInit{{Name: "msg", Value: ir.EStr("e", 16, s), Span: s}}, Type: ir.TNamed("RealChoice"), Span: s},
						},
					}, Span: s},
					{Kind: ir.StmtLet, Name: "opt_in", Type: optSeq, Value: &ir.Expr{
						Kind: ir.ExprSeqLit, Capacity: 8, Type: optSeq, Span: s,
						Args: []*ir.Expr{
							{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TInt64()), Span: s},
							{Kind: ir.ExprOptionSome, Value: ir.EInt(5, ir.TInt64(), s), Type: ir.TOption(ir.TInt64()), Span: s},
							{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TInt64()), Span: s},
							{Kind: ir.ExprOptionSome, Value: ir.EInt(5, ir.TInt64(), s), Type: ir.TOption(ir.TInt64()), Span: s},
						},
					}, Span: s},
					{Kind: ir.StmtLet, Name: "fix_in", Type: fixSeq, Value: &ir.Expr{
						Kind: ir.ExprSeqLit, Capacity: 8, Type: fixSeq, Span: s,
						Args: []*ir.Expr{
							{Kind: ir.ExprConst, ConstKind: ir.ConstFixed, IntVal: 125, Scale: 2, Type: fixT, Span: s},
							{Kind: ir.ExprConst, ConstKind: ir.ConstFixed, IntVal: 125, Scale: 2, Type: fixT, Span: s},
							{Kind: ir.ExprConst, ConstKind: ir.ConstFixed, IntVal: 250, Scale: 2, Type: fixT, Span: s},
						},
					}, Span: s},
				},
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("ok_in", okSeq, s), Type: okSeq, Span: s},
						{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("tag_in", tagSeq, s), Type: tagSeq, Span: s},
						{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("kind_in", kindSeq, s), Type: kindSeq, Span: s},
						{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapKeys, Target: ir.EVar("m2", ir.TMap(ir.TNamed("OkRec"), ir.TInt64(), 10), s), Type: ir.TSeq(ir.TNamed("OkRec"), 0, 10), Span: s},
						{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("ch_in", chSeq, s), Type: chSeq, Span: s},
						{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("opt_in", optSeq, s), Type: optSeq, Span: s},
						{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("fix_in", fixSeq, s), Type: fixSeq, Span: s},
						ir.EBinary(ir.OpEq, mkOk(true, 1), mkOk(true, 2), ir.TBool(), s),
					},
					Type: ir.TTuple(okSeq, tagSeq, kindSeq, ir.TSeq(ir.TNamed("OkRec"), 0, 10), chSeq, optSeq, fixSeq, ir.TBool()),
					Span: s,
				}, Span: s,
			}, Span: s,
		},
	}
	return p
}

func TestEmitJSBrandCollisionRegressionsLiveGJS(t *testing.T) {
	out, err := emitjs.EmitDefault(buildBrandCollisionProgram())
	if err != nil {
		t.Fatalf("EmitDefault failed: %v", err)
	}
	driver := `
const hostOk = M.distinct_host_ok([{ ok: true, id: 1n }, { ok: true, id: 2n }, { ok: true, id: 1n }, { ok: false, id: 1n }, { ok: false, id: 2n }]);
const hostTag = M.distinct_host_tag([{ tag: "none", id: 1n }, { tag: "none", id: 2n }, { tag: "some", id: 1n }, { tag: "some", id: 2n }, { tag: "none", id: 1n }]);
const hostKind = M.distinct_host_kind([{ kind: "fixed", arena: "a", label: "x" }, { kind: "fixed", arena: "a", label: "y" }, { kind: "timestamp", arena: "a", label: "x" }, { kind: "duration", arena: "a", label: "y" }, { kind: "ref", arena: "a", label: "x" }, { kind: "ref", arena: "a", label: "y" }, { kind: "fixed", arena: "a", label: "x" }]);
const hostChFake = M.distinct_host_choice_fake([{ tag: "A", __tag: 1, val: 1n }, { tag: "A", __tag: 1, val: 2n }, { tag: "A", __tag: 1, val: 1n }]);
const c = M.check_constructed_collisions();
print(JSON.stringify({
  hostOkLen: hostOk.length,
  hostTagLen: hostTag.length,
  hostKindLen: hostKind.length,
  hostChFakeLen: hostChFake.length,
  builtOk: c[0].map((r) => [r.ok, r.id.toString()]),
  builtTag: c[1].map((r) => [r.tag, r.id.toString()]),
  builtKind: c[2].map((r) => [r.kind, r.arena, r.label]),
  mapKeys: c[3].map((r) => [r.ok, r.id.toString()]),
  chLen: c[4].length,
  optLen: c[5].length,
  fixLen: c[6].length,
  okEq: c[7],
}));
`
	raw := runGJSModule(t, out.JS, driver)
	var got struct {
		HostOkLen     int        `json:"hostOkLen"`
		HostTagLen    int        `json:"hostTagLen"`
		HostKindLen   int        `json:"hostKindLen"`
		HostChFakeLen int        `json:"hostChFakeLen"`
		BuiltOk       [][]any    `json:"builtOk"`
		BuiltTag      [][]any    `json:"builtTag"`
		BuiltKind     [][]string `json:"builtKind"`
		MapKeys       [][]any    `json:"mapKeys"`
		ChLen         int        `json:"chLen"`
		OptLen        int        `json:"optLen"`
		FixLen        int        `json:"fixLen"`
		OkEq          bool       `json:"okEq"`
	}
	if err := json.Unmarshal([]byte(raw), &got); err != nil {
		t.Fatalf("unmarshal (%s): %v", raw, err)
	}
	if got.HostOkLen != 4 || got.HostTagLen != 4 || got.HostKindLen != 6 || got.HostChFakeLen != 2 ||
		len(got.BuiltOk) != 4 || len(got.BuiltTag) != 4 || len(got.BuiltKind) != 6 ||
		len(got.MapKeys) != 2 || got.ChLen != 2 || got.OptLen != 2 || got.FixLen != 2 || got.OkEq {
		t.Fatalf("brand collision regression failed: %+v (raw=%s)", got, raw)
	}
}
