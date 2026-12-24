package emitgo_test

import (
	"bytes"
	"go/format"
	"go/parser"
	"go/token"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func testSpan(file string, line, col int) ir.Span {
	return ir.Span{
		File:  file,
		Start: ir.Pos{Offset: line*100 + col, Line: line, Col: col},
		End:   ir.Pos{Offset: line*100 + col + 10, Line: line, Col: col + 10},
	}
}

func assertStdlibOnlyAndGofmt(t *testing.T, out *emitgo.Output) {
	t.Helper()
	formatted, err := format.Source(out.Code)
	if err != nil {
		t.Fatalf("output failed gofmt: %v\n%s", err, string(out.Code))
	}
	if !bytes.Equal(out.Code, formatted) {
		t.Fatalf("emitted code is not idempotently gofmt-formatted")
	}

	fset := token.NewFileSet()
	f, err := parser.ParseFile(fset, out.Package+".go", out.Code, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parser.ParseFile failed: %v\n%s", err, string(out.Code))
	}
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			t.Fatalf("bad import path %s: %v", imp.Path.Value, err)
		}
		if strings.Contains(p, ".") || strings.Contains(p, "nexum") || strings.Contains(p, "fari") {
			t.Fatalf("emitted package contains forbidden non-stdlib import %q", p)
		}
	}
}

func runGeneratedModuleOffline(t *testing.T, pkgName string, emittedCode []byte, driverTestCode string) string {
	t.Helper()
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.com/generatedtest\n\ngo 1.26.0\n"), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	pkgDir := filepath.Join(dir, pkgName)
	if err := os.MkdirAll(pkgDir, 0o755); err != nil {
		t.Fatalf("mkdir pkgDir: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, pkgName+".go"), emittedCode, 0o600); err != nil {
		t.Fatalf("write generated code: %v", err)
	}
	if err := os.WriteFile(filepath.Join(pkgDir, pkgName+"_driver_test.go"), []byte(driverTestCode), 0o600); err != nil {
		t.Fatalf("write driver test: %v", err)
	}

	cmd := exec.Command("go", "test", "-v", "-race", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	rawOut, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("offline generated package test failed: %v\n--- generated source ---\n%s\n--- command output ---\n%s",
			err, string(emittedCode), string(rawOut))
	}
	return string(rawOut)
}

func TestEmitGoAdmissionAndHygiene(t *testing.T) {
	sp := testSpan("admit.fari", 12, 4)

	t.Run("rejects_nil_program", func(t *testing.T) {
		_, err := emitgo.Emit(nil, emitgo.Options{})
		if err == nil {
			t.Fatal("expected error for nil program")
		}
		ee, ok := err.(*emitgo.EmitError)
		if !ok || !ee.Diagnostics.HasErrors() {
			t.Fatalf("expected *EmitError with diagnostics, got %T: %v", err, err)
		}
	})

	t.Run("rejects_non_go_or_unknown_target", func(t *testing.T) {
		p := ir.NewProgram("pure")
		p.Functions = []ir.FuncDecl{{
			Name: "ok", Return: ir.TUInt64(), Body: ir.EUInt(1, ir.TUInt64(), sp), Span: sp,
		}}
		if _, err := emitgo.Emit(p, emitgo.Options{Target: caps.TargetKind("wasm_bad")}); err == nil {
			t.Fatal("expected error for unknown target")
		}
		if _, err := emitgo.Emit(p, emitgo.Options{Target: caps.TargetPython}); err == nil {
			t.Fatal("expected F5-TARGET error for non-Go target python")
		} else if ee, ok := err.(*emitgo.EmitError); !ok || !ee.Diagnostics.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET diagnostic, got %v", err)
		}
	})

	t.Run("rejects_invalid_go_package_name", func(t *testing.T) {
		p := ir.NewProgram("pure")
		p.Functions = []ir.FuncDecl{{Name: "ok", Return: ir.TUInt64(), Body: ir.EUInt(1, ir.TUInt64(), sp), Span: sp}}
		if _, err := emitgo.Emit(p, emitgo.Options{Package: "select"}); err == nil {
			t.Fatal("expected error for Go keyword package name")
		}
	})

	t.Run("rejects_go_reserved_ident_at_exact_span", func(t *testing.T) {
		spBad := testSpan("bad_ident.fari", 77, 9)
		p := ir.NewProgram("bad_ident")
		p.Functions = []ir.FuncDecl{{
			Name: "select", Export: true, Return: ir.TUInt64(),
			Body: ir.EUInt(1, ir.TUInt64(), spBad), Span: spBad,
		}}
		_, err := emitgo.Emit(p, emitgo.Options{Target: caps.TargetGoApp})
		ee, ok := err.(*emitgo.EmitError)
		if !ok || !ee.Diagnostics.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET for Go keyword function name, got %v", err)
		}
		foundExact := false
		for _, d := range ee.Diagnostics {
			if d.Code == ir.ErrTarget && d.Span == spBad {
				foundExact = true
			}
		}
		if !foundExact {
			t.Fatalf("expected exact span %s in diagnostics, got %v", spBad, ee.Diagnostics)
		}
	})

	t.Run("rejects_host_handle_at_exact_span", func(t *testing.T) {
		spH := testSpan("handle.fari", 91, 3)
		p := ir.NewProgram("host_handle")
		p.Types = []ir.TypeDecl{{Name: "H", Body: ir.THostHandle("fd"), Span: spH}}
		_, err := emitgo.Emit(p, emitgo.Options{Target: caps.TargetGoApp})
		ee, ok := err.(*emitgo.EmitError)
		if !ok || !ee.Diagnostics.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET for HostHandle, got %v", err)
		}
		found := false
		for _, d := range ee.Diagnostics {
			if d.Code == ir.ErrTarget && d.Span == spH {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected F5-TARGET at exact span %s, got %v", spH, ee.Diagnostics)
		}
	})

	t.Run("go_lib_rejects_p2_effect_and_p3_actor_at_exact_span", func(t *testing.T) {
		spEff := testSpan("eff.fari", 22, 5)
		p := ir.NewProgram("lib_reject")
		p.Effects = []ir.EffectDecl{{
			Name: "ping", Kind: ir.EffAwait, RequestType: ir.TUnit(), ResultType: ir.TUnit(),
			RequiredCapability: "net.ping", MaxCalls: 1, MaxRequestBytes: 16, MaxResultBytes: 16,
			DeadlineMS: 100, Delivery: ir.DeliveryAtMostOnce, Span: spEff,
		}}
		_, err := emitgo.Emit(p, emitgo.Options{Target: caps.TargetGoLib})
		ee, ok := err.(*emitgo.EmitError)
		if !ok || !ee.Diagnostics.HasCode(ir.ErrTarget) {
			t.Fatalf("expected F5-TARGET on go_lib for EffectDecl, got %v", err)
		}
		found := false
		for _, d := range ee.Diagnostics {
			if d.Code == ir.ErrTarget && d.Span == spEff {
				found = true
			}
		}
		if !found {
			t.Fatalf("expected F5-TARGET at %s, got %v", spEff, ee.Diagnostics)
		}
	})

	t.Run("deterministic_byte_for_byte_output", func(t *testing.T) {
		p := makeHealthFoldProgram()
		out1, err := emitgo.Emit(p, emitgo.Options{Package: "healthpkg", Target: caps.TargetGoLib})
		if err != nil {
			t.Fatalf("first Emit failed: %v", err)
		}
		out2, err := emitgo.Emit(p, emitgo.Options{Package: "healthpkg", Target: caps.TargetGoLib})
		if err != nil {
			t.Fatalf("second Emit failed: %v", err)
		}
		assertStdlibOnlyAndGofmt(t, out1)
		if !bytes.Equal(out1.Code, out2.Code) {
			t.Fatalf("non-deterministic output across repeated Emit calls")
		}
	})
}

func makeHealthFoldProgram() *ir.Program {
	sp := testSpan("health.fari", 5, 1)
	sampleChoice := ir.TChoice("HealthSample",
		ir.VariantDecl{Name: "Healthy", Tag: 1, Span: sp},
		ir.VariantDecl{Name: "Fault", Tag: 2, Span: sp},
	)
	sampleSeq := ir.TSeq(ir.TNamed("HealthSample"), 0, 64)
	p := ir.NewProgram("health_fold")
	p.Types = []ir.TypeDecl{
		{Name: "HealthSample", Export: true, Body: sampleChoice, Span: sp},
	}
	p.Functions = []ir.FuncDecl{
		{
			Name:       "count_healthy",
			Export:     true,
			IsDecision: true,
			Params:     []ir.ParamDecl{{Name: "samples", Type: sampleSeq, Span: sp}},
			Return:     ir.TUInt64(),
			Body: &ir.Expr{
				Kind:     ir.ExprFold,
				Target:   ir.EVar("samples", sampleSeq, sp),
				Init:     ir.EUInt(0, ir.TUInt64(), sp),
				ElemVar:  "s",
				AccVar:   "acc",
				MaxSteps: 64,
				Step: &ir.Expr{
					Kind:   ir.ExprMatch,
					Target: ir.EVar("s", ir.TNamed("HealthSample"), sp),
					Arms: []ir.MatchArm{
						{
							Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Healthy", TypeName: "HealthSample", Span: sp},
							Body:    ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TUInt64(), sp), ir.EUInt(1, ir.TUInt64(), sp), ir.TUInt64(), sp),
							Span:    sp,
						},
						{
							Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Fault", TypeName: "HealthSample", Span: sp},
							Body: &ir.Expr{
								Kind:  ir.ExprFoldBreak,
								Value: ir.EVar("acc", ir.TUInt64(), sp),
								Type:  ir.TUInt64(),
								Span:  sp,
							},
							Span: sp,
						},
					},
					Type: ir.TUInt64(),
					Span: sp,
				},
				Type: ir.TUInt64(),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:   "checked_add",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "a", Type: ir.TInt64(), Span: sp},
				{Name: "b", Type: ir.TInt64(), Span: sp},
			},
			Return: ir.TInt64(),
			Body:   ir.EBinary(ir.OpAdd, ir.EVar("a", ir.TInt64(), sp), ir.EVar("b", ir.TInt64(), sp), ir.TInt64(), sp),
			Span:   sp,
		},
		{
			Name:   "sat_add",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "a", Type: ir.TInt64(), Span: sp},
				{Name: "b", Type: ir.TInt64(), Span: sp},
			},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBinary, BinOp: ir.OpAdd, Overflow: ir.OverflowSaturating,
				Left: ir.EVar("a", ir.TInt64(), sp), Right: ir.EVar("b", ir.TInt64(), sp),
				Type: ir.TInt64(), Span: sp,
			},
			Span: sp,
		},
	}
	return p
}

func TestEmitGoP1HealthFoldAcceptance(t *testing.T) {
	prog := makeHealthFoldProgram()
	out, err := emitgo.Emit(prog, emitgo.Options{Package: "healthfold", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package healthfold

import (
	"encoding/json"
	"math"
	"testing"
)

func TestHealthFoldParityAndBounds(t *testing.T) {
	// Empty -> 0
	if got := CountHealthy([]HealthSample{}); got != 0 {
		t.Fatalf("empty got %d, want 0", got)
	}
	// Stops on fault at index 1 -> 1 (not 3!)
	s1 := []HealthSample{HealthSample_Healthy(), HealthSample_Fault(), HealthSample_Healthy(), HealthSample_Healthy()}
	if got := CountHealthy(s1); got != 1 {
		t.Fatalf("[H,F,H,H] got %d, want 1", got)
	}
	// [H,H,H,F] -> 3
	s2 := []HealthSample{HealthSample_Healthy(), HealthSample_Healthy(), HealthSample_Healthy(), HealthSample_Fault()}
	if got := CountHealthy(s2); got != 3 {
		t.Fatalf("[H,H,H,F] got %d, want 3", got)
	}
	// 64 valid samples -> 64
	s64 := make([]HealthSample, 64)
	for i := range s64 { s64[i] = HealthSample_Healthy() }
	if got := CountHealthy(s64); got != 64 {
		t.Fatalf("64 healthy got %d, want 64", got)
	}
	// 65 samples rejected before eval via TryCountHealthy
	s65 := append(s64, HealthSample_Healthy())
	if _, err := TryCountHealthy(s65); err == nil {
		t.Fatal("expected error rejecting 65 samples > max 64")
	}
	// Malformed variant tag rejected before eval AND on JSON decode
	if _, err := TryCountHealthy([]HealthSample{{Tag: "Bogus"}}); err == nil {
		t.Fatal("expected error rejecting malformed Choice tag")
	}
	var bad HealthSample
	if err := json.Unmarshal([]byte(` + "`{\"tag\":\"Bogus\"}`" + `), &bad); err == nil {
		t.Fatal("expected JSON decode error for malformed Choice tag")
	}
	// Near-limit overflow: checked traps cleanly, saturating clamps
	if got, err := TryCheckedAdd(math.MaxInt64, 0); err != nil || got != math.MaxInt64 {
		t.Fatalf("MaxInt64+0 got (%d, %v)", got, err)
	}
	if _, err := TryCheckedAdd(math.MaxInt64, 1); err == nil {
		t.Fatal("expected checked overflow trap on MaxInt64 + 1")
	}
	if got := SatAdd(math.MaxInt64, 1); got != math.MaxInt64 {
		t.Fatalf("saturating add got %d, want MaxInt64", got)
	}
}
`
	runGeneratedModuleOffline(t, "healthfold", out.Code, driver)
}

func TestEmitGoP1CoreDataAndCollections(t *testing.T) {
	sp := testSpan("p1data.fari", 10, 2)
	p := ir.NewProgram("p1data")
	p.Profile.AllowFloat64 = true

	nodeT := ir.TRecord("",
		ir.FieldDecl{Name: "val", Type: ir.TInt64(), Span: sp},
		ir.FieldDecl{Name: "next", Type: ir.TOption(ir.TRef("nodes", ir.TNamed("TreeNode"))), Span: sp},
	)
	arenaT := ir.TArena("nodes", ir.TNamed("TreeNode"), 8)
	refT := ir.TRef("nodes", ir.TNamed("TreeNode"))

	docT := ir.TRecord("",
		ir.FieldDecl{Name: "id", Type: ir.TUtf8(1, 32), JsonName: "doc_id", Span: sp},
		ir.FieldDecl{Name: "note", Type: ir.TJsonPresence(ir.TUtf8(0, 64)), OmitIfMissing: true, Span: sp},
	)

	fixT := ir.TFixed(2, 10, ir.RoundHalfEven)
	f64Can := ir.TFloat64(ir.Float64Policy{NaN: ir.NaNCanonical, Inf: ir.InfReject, Rounding: ir.RoundHalfEven})
	f64Rej := ir.TFloat64(ir.DefaultFloat64Policy())
	seqI64 := ir.TSeq(ir.TInt64(), 0, 16)
	clT := ir.TClosure("add_k", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 8, false, ir.ClosureVariant{
		Tag: "add_k", EnvFields: []ir.FieldDecl{{Name: "k", Type: ir.TInt64(), Span: sp}}, Span: sp,
	})
	clOnceT := ir.TClosure("once_add", []*ir.Type{ir.TInt64()}, ir.TInt64(), nil, 8, true)

	p.Types = []ir.TypeDecl{
		{Name: "TreeNode", Export: true, Body: nodeT, Span: sp},
		{Name: "Doc", Export: true, Body: docT, Span: sp},
		{Name: "AdderFn", Export: true, Body: clT, Span: sp},
	}

	p.Functions = []ir.FuncDecl{
		{
			Name: "p1_fixed_and_time", Export: true,
			Params: []ir.ParamDecl{
				{Name: "price", Type: fixT, Span: sp},
				{Name: "qty", Type: ir.TInt64(), Span: sp},
				{Name: "t0", Type: ir.TTimestamp(ir.TimeMS), Span: sp},
				{Name: "d0", Type: ir.TDuration(ir.TimeS), Span: sp},
			},
			Return: ir.TTuple(fixT, ir.TTimestamp(ir.TimeMS)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "qty_fix", Type: fixT, Value: &ir.Expr{Kind: ir.ExprCast, Value: ir.EVar("qty", ir.TInt64(), sp), Type: fixT, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "total", Type: fixT, Value: ir.EBinary(ir.OpMul, ir.EVar("price", fixT, sp), ir.EVar("qty_fix", fixT, sp), fixT, sp), Span: sp},
					{Kind: ir.StmtLet, Name: "dms", Type: ir.TDuration(ir.TimeMS), Value: &ir.Expr{Kind: ir.ExprCast, Value: ir.EVar("d0", ir.TDuration(ir.TimeS), sp), Type: ir.TDuration(ir.TimeMS), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "t1", Type: ir.TTimestamp(ir.TimeMS), Value: &ir.Expr{Kind: ir.ExprTimeOp, TimeOp: ir.TimeAdd, Args: []*ir.Expr{ir.EVar("t0", ir.TTimestamp(ir.TimeMS), sp), ir.EVar("dms", ir.TDuration(ir.TimeMS), sp)}, Type: ir.TTimestamp(ir.TimeMS), Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprTuple, Args: []*ir.Expr{ir.EVar("total", fixT, sp), ir.EVar("t1", ir.TTimestamp(ir.TimeMS), sp)}, Span: sp},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "p1_float_canon_eq", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: f64Can, Span: sp}, {Name: "b", Type: f64Can, Span: sp}},
			Return: ir.TBool(),
			Body:   ir.EBinary(ir.OpEq, ir.EVar("a", f64Can, sp), ir.EVar("b", f64Can, sp), ir.TBool(), sp),
			Span:   sp,
		},
		{
			Name: "p1_float_reject_nan", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: f64Rej, Span: sp}},
			Return: f64Rej,
			Body:   ir.EBinary(ir.OpAdd, ir.EVar("a", f64Rej, sp), &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstFloat64, FloatVal: 1.0, Type: f64Rej, Span: sp}, f64Rej, sp),
			Span:   sp,
		},
		{
			Name: "p1_strings_bytes_regex", Export: true,
			Params: []ir.ParamDecl{{Name: "txt", Type: ir.TUtf8(0, 64), Span: sp}},
			Return: ir.TResult(ir.TUtf8(0, 64), ir.TUtf8(0, 64)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "sub", Type: ir.TUtf8(0, 64), Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrScalarSlice, Args: []*ir.Expr{ir.EVar("txt", ir.TUtf8(0, 64), sp), ir.EUInt(1, ir.TUInt64(), sp), ir.EUInt(3, ir.TUInt64(), sp)}, Type: ir.TUtf8(0, 64), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "raw", Type: ir.TBytes(0, 64), Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrToBytes, Target: ir.EVar("sub", ir.TUtf8(0, 64), sp), Type: ir.TBytes(0, 64), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "hx", Type: ir.TUtf8(0, 128), Value: &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexEncode, Target: ir.EVar("raw", ir.TBytes(0, 64), sp), Type: ir.TUtf8(0, 128), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "dec", Type: ir.TBytes(0, 64), Value: &ir.Expr{Kind: ir.ExprPropagate, Value: &ir.Expr{Kind: ir.ExprBytesOp, BytesOp: ir.BytesHexDecode, Target: ir.EVar("hx", ir.TUtf8(0, 128), sp), Type: ir.TResult(ir.TBytes(0, 64), ir.TUtf8(0, 64)), Span: sp}, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "rt", Type: ir.TUtf8(0, 64), Value: &ir.Expr{Kind: ir.ExprPropagate, Value: &ir.Expr{Kind: ir.ExprStringOp, StringOp: ir.StrFromBytes, Target: ir.EVar("dec", ir.TBytes(0, 64), sp), Type: ir.TResult(ir.TUtf8(0, 64), ir.TUtf8(0, 64)), Span: sp}, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "capRes", Type: ir.TOption(ir.TSeq(ir.TUtf8(0, 64), 0, 4)), Value: &ir.Expr{
						Kind: ir.ExprRegexOp, RegexOp: ir.RegexCapture, Pattern: `^([a-z]+)(-([0-9]+))?$`, MaxInputBytes: 64, MaxSteps: 128,
						Target: ir.EVar("txt", ir.TUtf8(0, 64), sp), Type: ir.TOption(ir.TSeq(ir.TUtf8(0, 64), 0, 4)), Span: sp,
					}, Span: sp},
					{Kind: ir.StmtLet, Name: "tag", Type: ir.TUtf8(0, 64), Value: &ir.Expr{
						Kind: ir.ExprMatch, Target: ir.EVar("capRes", ir.TOption(ir.TSeq(ir.TUtf8(0, 64), 0, 4)), sp),
						Arms: []ir.MatchArm{
							{Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "gs", Span: sp}}, Span: sp},
								Body: &ir.Expr{Kind: ir.ExprOptionUnwrapOr, Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqGet, Target: ir.EVar("gs", ir.TSeq(ir.TUtf8(0, 64), 0, 4), sp), Args: []*ir.Expr{ir.EUInt(1, ir.TUInt64(), sp)}, Span: sp}, Value: ir.EVar("rt", ir.TUtf8(0, 64), sp), Type: ir.TUtf8(0, 64), Span: sp}, Span: sp},
							{Pattern: &ir.Pattern{Kind: ir.PatNone, Span: sp}, Body: ir.EVar("rt", ir.TUtf8(0, 64), sp), Span: sp},
						},
						Span: sp,
					}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("tag", ir.TUtf8(0, 64), sp), Type: ir.TResult(ir.TUtf8(0, 64), ir.TUtf8(0, 64)), Span: sp},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "p1_collections_arena_closure", Export: true,
			Params: []ir.ParamDecl{{Name: "xs", Type: seqI64, Span: sp}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "cl", Type: clT, Value: &ir.Expr{
						Kind: ir.ExprMakeClosure, ClosureTag: "add_k",
						Captures: []ir.CaptureBinding{{Name: "k", Type: ir.TInt64(), Value: ir.EInt(10, ir.TInt64(), sp), Span: sp}},
						Params:   []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
						Body:     ir.EBinary(ir.OpAdd, ir.EVar("x", ir.TInt64(), sp), ir.EVar("k", ir.TInt64(), sp), ir.TInt64(), sp),
						Type:     clT, Span: sp,
					}, Span: sp},
					{Kind: ir.StmtLet, Name: "mapped", Type: seqI64, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqMap, Target: ir.EVar("xs", seqI64, sp), Closure: ir.EVar("cl", clT, sp), Type: seqI64, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "uniq", Type: seqI64, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqDistinct, Target: ir.EVar("mapped", seqI64, sp), Type: seqI64, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "sorted", Type: seqI64, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqSort, Target: ir.EVar("uniq", seqI64, sp), SortOrder: ir.OrderDesc, Type: seqI64, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "ar", Type: arenaT, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaNew, Capacity: 8, Type: arenaT, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "r0", Type: ir.TResult(refT, ir.TUnit()), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaAlloc, Target: ir.EVar("ar", arenaT, sp), Args: []*ir.Expr{{
						Kind: ir.ExprRecord, TypeName: "TreeNode", Type: ir.TNamed("TreeNode"),
						Fields: []ir.FieldInit{
							{Name: "val", Value: &ir.Expr{Kind: ir.ExprOptionUnwrapOr, Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollSeqGet, Target: ir.EVar("sorted", seqI64, sp), Args: []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp)}, Span: sp}, Value: ir.EInt(0, ir.TInt64(), sp), Span: sp}, Span: sp},
							{Name: "next", Value: &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(refT), Span: sp}, Span: sp},
						},
						Span: sp,
					}}, Type: ir.TResult(refT, ir.TUnit()), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq0", Type: ir.TPQueue(ir.TUtf8(0, 16), ir.TUInt32(), ir.OrderAsc, 8), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 8, Type: ir.TPQueue(ir.TUtf8(0, 16), ir.TUInt32(), ir.OrderAsc, 8), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq1", Type: ir.TPQueue(ir.TUtf8(0, 16), ir.TUInt32(), ir.OrderAsc, 9), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq0", ir.TPQueue(ir.TUtf8(0, 16), ir.TUInt32(), ir.OrderAsc, 8), sp), Args: []*ir.Expr{ir.EStr("a", 16, sp), ir.EUInt(5, ir.TUInt32(), sp)}, Type: ir.TPQueue(ir.TUtf8(0, 16), ir.TUInt32(), ir.OrderAsc, 9), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq2", Type: ir.TPQueue(ir.TUtf8(0, 16), ir.TUInt32(), ir.OrderAsc, 10), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq1", ir.TPQueue(ir.TUtf8(0, 16), ir.TUInt32(), ir.OrderAsc, 9), sp), Args: []*ir.Expr{ir.EStr("b", 16, sp), ir.EUInt(1, ir.TUInt32(), sp)}, Type: ir.TPQueue(ir.TUtf8(0, 16), ir.TUInt32(), ir.OrderAsc, 10), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "top", Type: ir.TOption(ir.TUtf8(0, 16)), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePeek, Target: ir.EVar("pq2", ir.TPQueue(ir.TUtf8(0, 16), ir.TUInt32(), ir.OrderAsc, 10), sp), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "m0", Type: ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 8), Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Capacity: 8, Type: ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 8), Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "m1", Type: ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 9), Value: &ir.Expr{
						Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut,
						Target: ir.EVar("m0", ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 8), sp),
						Args: []*ir.Expr{
							{Kind: ir.ExprOptionUnwrapOr, Target: ir.EVar("top", ir.TOption(ir.TUtf8(0, 16)), sp), Value: ir.EStr("z", 16, sp), Type: ir.TUtf8(0, 16), Span: sp},
							ir.EInt(7, ir.TInt64(), sp),
						},
						Span: sp,
					}, Span: sp},
				},
				Body: &ir.Expr{
					Kind:   ir.ExprMatch,
					Target: ir.EVar("r0", ir.TResult(refT, ir.TUnit()), sp),
					Arms: []ir.MatchArm{
						{
							Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "rf", Span: sp}}, Span: sp},
							Body: &ir.Expr{
								Kind: ir.ExprBinary, BinOp: ir.OpAdd, Overflow: ir.OverflowChecked,
								Left: &ir.Expr{
									Kind:   ir.ExprMatch,
									Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaGet, Target: ir.EVar("ar", arenaT, sp), Args: []*ir.Expr{ir.EVar("rf", refT, sp)}, Span: sp},
									Arms: []ir.MatchArm{
										{Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "nd", Span: sp}}, Span: sp}, Body: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("nd", ir.TNamed("TreeNode"), sp), Field: "val", Span: sp}, Span: sp},
										{Pattern: &ir.Pattern{Kind: ir.PatNone, Span: sp}, Body: ir.EInt(0, ir.TInt64(), sp), Span: sp},
									},
									Span: sp,
								},
								Right: &ir.Expr{Kind: ir.ExprOptionUnwrapOr, Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapGet, Target: ir.EVar("m1", ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 9), sp), Args: []*ir.Expr{ir.EStr("b", 16, sp)}, Span: sp}, Value: ir.EInt(0, ir.TInt64(), sp), Span: sp},
								Span:  sp,
							},
							Span: sp,
						},
						{Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard, Span: sp}}, Span: sp}, Body: ir.EInt(-1, ir.TInt64(), sp), Span: sp},
					},
					Span: sp,
				},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "p1_repeat_and_json_presence", Export: true,
			Params: []ir.ParamDecl{{Name: "rawJson", Type: ir.TUtf8(1, 256), Span: sp}, {Name: "limit", Type: ir.TUInt64(), Span: sp}},
			Return: ir.TUtf8(0, 256),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "sum", Type: ir.TUInt64(), Value: &ir.Expr{
						Kind: ir.ExprRepeat, Label: "sum_loop", MaxIters: 16,
						Inits: []ir.LetBinding{{Name: "i", Type: ir.TUInt64(), Value: ir.EUInt(0, ir.TUInt64(), sp), Span: sp}, {Name: "acc", Type: ir.TUInt64(), Value: ir.EUInt(0, ir.TUInt64(), sp), Span: sp}},
						Body: &ir.Expr{
							Kind: ir.ExprBlock,
							Stmts: []*ir.Stmt{{
								Kind: ir.StmtIf,
								Cond: ir.EBinary(ir.OpGe, ir.EVar("i", ir.TUInt64(), sp), ir.EVar("limit", ir.TUInt64(), sp), ir.TBool(), sp),
								Then: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprBreak, Label: "sum_loop", Value: ir.EVar("acc", ir.TUInt64(), sp), Span: sp}, Span: sp}},
								Span: sp,
							}},
							Body: &ir.Expr{Kind: ir.ExprContinue, Label: "sum_loop", Args: []*ir.Expr{
								ir.EBinary(ir.OpAdd, ir.EVar("i", ir.TUInt64(), sp), ir.EUInt(1, ir.TUInt64(), sp), ir.TUInt64(), sp),
								ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TUInt64(), sp), ir.EVar("i", ir.TUInt64(), sp), ir.TUInt64(), sp),
							}, Span: sp},
							Span: sp,
						},
						Type: ir.TUInt64(), Span: sp,
					}, Span: sp},
					{Kind: ir.StmtLet, Name: "decDoc", Type: ir.TResult(ir.TNamed("Doc"), ir.TUtf8(0, 64)), Value: &ir.Expr{
						Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode, Target: ir.EVar("rawJson", ir.TUtf8(1, 256), sp), Type: ir.TResult(ir.TNamed("Doc"), ir.TUtf8(0, 64)), Span: sp,
					}, Span: sp},
				},
				Body: &ir.Expr{
					Kind: ir.ExprMatch, Target: ir.EVar("decDoc", ir.TResult(ir.TNamed("Doc"), ir.TUtf8(0, 64)), sp),
					Arms: []ir.MatchArm{
						{
							Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "d", Span: sp}}, Span: sp},
							Body: &ir.Expr{
								Kind:   ir.ExprMatch,
								Target: &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("d", ir.TNamed("Doc"), sp), Field: "note", Span: sp},
								Arms: []ir.MatchArm{
									{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonMissing, Span: sp}, Body: ir.EStr("missing", 64, sp), Span: sp},
									{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonNull, Span: sp}, Body: ir.EStr("null", 64, sp), Span: sp},
									{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, Name: "value", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "s", Span: sp}}, Span: sp}, Body: ir.EVar("s", ir.TUtf8(0, 64), sp), Span: sp},
								},
								Span: sp,
							},
							Span: sp,
						},
						{Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard, Span: sp}}, Span: sp}, Body: ir.EStr("badjson", 64, sp), Span: sp},
					},
					Span: sp,
				},
				Span: sp,
			},
			Span: sp,
		},
		{
			Name: "p1_once_closure_call", Export: true,
			Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
			Return: ir.TInt64(),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "f", Type: clOnceT, Value: &ir.Expr{
						Kind: ir.ExprMakeClosure, ClosureTag: "once_add", Once: true,
						Captures: []ir.CaptureBinding{{Name: "c", Type: ir.TInt64(), Value: ir.EInt(5, ir.TInt64(), sp), Span: sp}},
						Params:   []ir.ParamDecl{{Name: "v", Type: ir.TInt64(), Span: sp}},
						Body:     ir.EBinary(ir.OpAdd, ir.EVar("v", ir.TInt64(), sp), ir.EVar("c", ir.TInt64(), sp), ir.TInt64(), sp),
						Type:     clOnceT, Span: sp,
					}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprCallClosure, Target: ir.EVar("f", clOnceT, sp), Args: []*ir.Expr{ir.EVar("n", ir.TInt64(), sp)}, Type: ir.TInt64(), Span: sp},
				Span: sp,
			},
			Span: sp,
		},
	}

	out, err := emitgo.Emit(p, emitgo.Options{Package: "p1data", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("Emit failed: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)

	driver := `package p1data

import (
	"encoding/json"
	"math"
	"testing"
)

func TestP1FullOpsParity(t *testing.T) {
	// Fixed + Time cast/add: 12.50 * 3.00 = 37.50 (3750); t0=1000ms + 5s = 6000ms
	ft := P1FixedAndTime(F5Fixed(1250), 3, F5Timestamp(1000), F5Duration(5))
	if ft.F0 != F5Fixed(3750) || ft.F1 != F5Timestamp(6000) {
		t.Fatalf("fixed/time mismatch: got %+v", ft)
	}

	// Float canonical NaN equality vs NaNReject trap
	if !P1FloatCanonEq(math.NaN(), math.NaN()) {
		t.Fatal("expected canonical NaNs to compare equal")
	}
	if _, err := TryP1FloatRejectNan(math.NaN()); err == nil {
		t.Fatal("expected NaNReject trap")
	}

	// Strings scalar emoji slice + hex + regex optional group
	res := P1StringsBytesRegex("abc-42")
	if !res.Ok || res.Val != "abc" {
		t.Fatalf("regex capture got %+v, want Ok(\"abc\")", res)
	}
	resEmoji := P1StringsBytesRegex("A😀B")
	if !resEmoji.Ok || resEmoji.Val != "😀B" {
		t.Fatalf("scalar slice emoji got %+v, want Ok(\"😀B\")", resEmoji)
	}

	// Collections + Arena + Closure + PQueue + Map: max([3,1,3]) + 10 = 13; + m["b"]=7 => 20
	if got := P1CollectionsArenaClosure([]int64{3, 1, 3}); got != 20 {
		t.Fatalf("collections_arena_closure got %d, want 20", got)
	}

	// JsonPresence missing vs null vs value + OmitIfMissing encode check
	if got := P1RepeatAndJsonPresence(` + "`{\"doc_id\":\"1\"}`" + `, 4); got != "missing" {
		t.Fatalf("missing got %q", got)
	}
	if got := P1RepeatAndJsonPresence(` + "`{\"doc_id\":\"1\",\"note\":null}`" + `, 4); got != "null" {
		t.Fatalf("null got %q", got)
	}
	if got := P1RepeatAndJsonPresence(` + "`{\"doc_id\":\"1\",\"note\":\"hello\"}`" + `, 4); got != "hello" {
		t.Fatalf("value got %q", got)
	}
	encMissing, err := json.Marshal(Doc{Id: "1", Note: F5JsonPresence[string]{State: F5JsonPresentMissing}})
	if err != nil || string(encMissing) != ` + "`{\"doc_id\":\"1\"}`" + ` {
		t.Fatalf("OmitIfMissing encode got %q err=%v", string(encMissing), err)
	}
	encNull, err := json.Marshal(Doc{Id: "1", Note: F5JsonPresence[string]{State: F5JsonPresentNull}})
	if err != nil || !stringsContainsNull(string(encNull)) {
		t.Fatalf("JsonNull encode got %q err=%v", string(encNull), err)
	}

	// Once closure
	if got := P1OnceClosureCall(7); got != 12 {
		t.Fatalf("once closure got %d, want 12", got)
	}
}

func stringsContainsNull(s string) bool {
	var m map[string]any
	_ = json.Unmarshal([]byte(s), &m)
	v, ok := m["note"]
	return ok && v == nil
}
`
	_ = math.NaN
	runGeneratedModuleOffline(t, "p1data", out.Code, driver)
}

func TestEmitGoContinueSkipsSelfAssignment(t *testing.T) {
	sp := testSpan("selfassign.fari", 1, 1)
	prog := ir.NewProgram("selfassign")
	prog.Functions = []ir.FuncDecl{{
		Name:   "bump_second",
		Export: true,
		Params: []ir.ParamDecl{{Name: "n", Type: ir.TInt64(), Span: sp}},
		Return: ir.TInt64(),
		Body: &ir.Expr{
			Kind:     ir.ExprRepeat,
			Label:    "lp",
			MaxIters: 4,
			Inits: []ir.LetBinding{
				{Name: "i", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), sp), Span: sp},
				{Name: "done", Type: ir.TBool(), Value: ir.EBool(false, sp), Span: sp},
			},
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{{
					Kind: ir.StmtIf,
					Cond: ir.EVar("done", ir.TBool(), sp),
					Then: []*ir.Stmt{{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprBreak, Label: "lp", Value: ir.EVar("i", ir.TInt64(), sp), Span: sp}, Span: sp}},
					Span: sp,
				}},
				Body: &ir.Expr{Kind: ir.ExprContinue, Label: "lp", Args: []*ir.Expr{
					ir.EVar("i", ir.TInt64(), sp),
					ir.EBool(true, sp),
				}, Span: sp},
				Span: sp,
			},
			Type: ir.TInt64(),
			Span: sp,
		},
		Span: sp,
	}}
	out, err := emitgo.Emit(prog, emitgo.Options{Package: "selfassign", Target: caps.TargetGoLib})
	if err != nil {
		t.Fatalf("emit: %v", err)
	}
	assertStdlibOnlyAndGofmt(t, out)
	for _, line := range strings.Split(string(out.Code), "\n") {
		lhs, rhs, ok := strings.Cut(strings.TrimSpace(line), " = ")
		if ok && strings.HasPrefix(lhs, "v_i_") && lhs == rhs {
			t.Fatalf("unexpected self-assignment emitted: %q", line)
		}
	}
	driver := `package selfassign

import "testing"

func TestBumpSecond(t *testing.T) {
	if got := BumpSecond(1); got != 0 {
		t.Fatalf("got %d, want 0", got)
	}
}
`
	runGeneratedModuleOffline(t, "selfassign", out.Code, driver)
}
