package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func TestGen5StandaloneGoPQueueSeqAndNestedNilSlices(t *testing.T) {
	sp := testSpan("gen5_pq_nil.fari", 1, 1)
	pqT0 := &ir.Type{Kind: ir.TypePQueue, Elem: ir.TUtf8(0, 16), Priority: ir.TInt64(), Order: ir.OrderAsc, Max: 1}
	pqT1 := &ir.Type{Kind: ir.TypePQueue, Elem: ir.TUtf8(0, 16), Priority: ir.TInt64(), Order: ir.OrderAsc, Max: 2}
	pqT2 := &ir.Type{Kind: ir.TypePQueue, Elem: ir.TUtf8(0, 16), Priority: ir.TInt64(), Order: ir.OrderAsc, Max: 3}
	seqIntT := ir.TSeq(ir.TInt64(), 0, 8)
	bytesT := ir.TBytes(0, 8)
	optSeqT := ir.TOption(seqIntT)
	boxRecT := ir.TNamed("NestedBox")
	boxChoiceT := ir.TNamed("BoxEvent")
	popRetT := ir.TTuple(ir.TOption(ir.TUtf8(0, 16)), pqT2)

	prog := ir.NewProgram("gen5_pq_nil")
	prog.Source = ir.NewSourceFile("gen5_pq_nil.fari", []byte("fari 5\nexport application gen5_pq_nil\n"))
	prog.Types = []ir.TypeDecl{
		{
			Name:   "NestedBox",
			Export: true,
			Body: ir.TRecord("NestedBox",
				ir.FieldDecl{Name: "nums", Type: seqIntT, Span: sp},
				ir.FieldDecl{Name: "raw", Type: bytesT, Span: sp},
				ir.FieldDecl{Name: "pq", Type: pqT2, Span: sp},
				ir.FieldDecl{Name: "opt", Type: optSeqT, Span: sp},
			),
			Span: sp,
		},
		{
			Name:   "BoxEvent",
			Export: true,
			Body: ir.TChoice("BoxEvent",
				ir.VariantDecl{
					Name:   "Box",
					Tag:    1,
					Fields: []ir.FieldDecl{{Name: "payload", Type: boxRecT, Span: sp}},
					Span:   sp,
				},
				ir.VariantDecl{
					Name:   "Empty",
					Tag:    2,
					Fields: []ir.FieldDecl{{Name: "code", Type: ir.TInt64(), Span: sp}},
					Span:   sp,
				},
			),
			Span: sp,
		},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name:    "push_two_tie",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "prio", Type: ir.TInt64(), Span: sp}},
			Return:  pqT2,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "pq0", Type: pqT0, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 1, Type: pqT0, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq1", Type: pqT1, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq0", pqT0, sp), Args: []*ir.Expr{ir.EStr("first", 16, sp), ir.EVar("prio", ir.TInt64(), sp)}, Capacity: 2, Type: pqT1, Span: sp}, Span: sp},
				},
				Body: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq1", pqT1, sp), Args: []*ir.Expr{ir.EStr("second", 16, sp), ir.EVar("prio", ir.TInt64(), sp)}, Capacity: 3, Type: pqT2, Span: sp},
				Type: pqT2,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "push_then_pop",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "prio", Type: ir.TInt64(), Span: sp}},
			Return:  pqT2,
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "pq0", Type: pqT0, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 1, Type: pqT0, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq1", Type: pqT1, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq0", pqT0, sp), Args: []*ir.Expr{ir.EStr("first", 16, sp), ir.EVar("prio", ir.TInt64(), sp)}, Capacity: 2, Type: pqT1, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "pq2", Type: pqT2, Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("pq1", pqT1, sp), Args: []*ir.Expr{ir.EStr("second", 16, sp), ir.EVar("prio", ir.TInt64(), sp)}, Capacity: 3, Type: pqT2, Span: sp}, Span: sp},
				},
				Body: &ir.Expr{
					Kind:   ir.ExprTupleIndex,
					Index:  1,
					Target: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: ir.EVar("pq2", pqT2, sp), Capacity: 3, Type: popRetT, Span: sp},
					Type:   pqT2,
					Span:   sp,
				},
				Type: pqT2,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "pop_head",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "q", Type: pqT2, Span: sp}},
			Return:  ir.TUtf8(0, 16),
			Body: &ir.Expr{
				Kind: ir.ExprOptionUnwrapOr,
				Target: &ir.Expr{
					Kind:   ir.ExprCollectionOp,
					CollOp: ir.CollPQueuePeek,
					Target: ir.EVar("q", pqT2, sp),
					Type:   ir.TOption(ir.TUtf8(0, 16)),
					Span:   sp,
				},
				Value: ir.EStr("none", 16, sp),
				Type:  ir.TUtf8(0, 16),
				Span:  sp,
			},
			Span: sp,
		},
		{
			Name:    "empty_box_choice",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "use_null", Type: ir.TBool(), Span: sp}},
			Return:  boxChoiceT,
			Body: &ir.Expr{
				Kind:     ir.ExprChoice,
				TypeName: "BoxEvent",
				Variant:  "Box",
				Fields: []ir.FieldInit{
					{
						Name: "payload",
						Value: &ir.Expr{
							Kind:     ir.ExprRecord,
							TypeName: "NestedBox",
							Fields: []ir.FieldInit{
								{Name: "nums", Value: &ir.Expr{Kind: ir.ExprSeqLit, Type: seqIntT, Span: sp}, Span: sp},
								{Name: "raw", Value: &ir.Expr{Kind: ir.ExprConst, ConstKind: ir.ConstBytes, BytesVal: []byte{}, Type: bytesT, Span: sp}, Span: sp},
								{Name: "pq", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 3, Type: pqT2, Span: sp}, Span: sp},
								{
									Name: "opt",
									Value: &ir.Expr{
										Kind: ir.ExprIf,
										Cond: ir.EVar("use_null", ir.TBool(), sp),
										Then: &ir.Expr{Kind: ir.ExprOptionNone, Type: optSeqT, Span: sp},
										Else: &ir.Expr{Kind: ir.ExprOptionSome, Value: &ir.Expr{Kind: ir.ExprSeqLit, Type: seqIntT, Span: sp}, Type: optSeqT, Span: sp},
										Type: optSeqT,
										Span: sp,
									},
									Span: sp,
								},
							},
							Type: boxRecT,
							Span: sp,
						},
						Span: sp,
					},
				},
				Type: boxChoiceT,
				Span: sp,
			},
			Span: sp,
		},
		{
			// Ensures F5Option is emitted for PQueue/Peek helpers in emitgo.
			Name:    "opt_noop",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Return:  ir.TOption(ir.TInt64()),
			Body:    &ir.Expr{Kind: ir.ExprOptionNone, Type: ir.TOption(ir.TInt64()), Span: sp},
			Span:    sp,
		},
	}

	opts := &RunOptions{Targets: AllSupportedTargets()}
	for _, tc := range []struct {
		fn   string
		args []eval.Value
	}{
		{"push_two_tie", []eval.Value{eval.Int64Val(10)}},
		{"push_then_pop", []eval.Value{eval.Int64Val(10)}},
		{"empty_box_choice", []eval.Value{eval.BoolVal(true)}},
		{"empty_box_choice", []eval.Value{eval.BoolVal(false)}},
	} {
		dr, err := RunDifferentialCall(prog, tc.fn, tc.args, opts)
		if err != nil {
			t.Fatalf("RunDifferentialCall(%s) error: %v", tc.fn, err)
		}
		if !dr.Matched || len(dr.Outcomes) != 5 {
			t.Fatalf("RunDifferentialCall(%s) failed across 5 targets: matched=%v reason=%s outcomes=%+v",
				tc.fn, dr.Matched, dr.Reason, dr.Outcomes)
		}
	}

	// Eval-created PQueue value with 0-based Seq (0, 1) and PQNextID=2 passed as input arg.
	evalPQVal := eval.Value{
		Kind:     eval.ValPQueue,
		Cap:      3,
		PQOrder:  ir.OrderAsc,
		PQNextID: 2,
		PQItems: []eval.PQueueItem{
			{Elem: eval.StringVal("first"), Priority: eval.Int64Val(10), HasPriority: true, Seq: 0},
			{Elem: eval.StringVal("second"), Priority: eval.Int64Val(10), HasPriority: true, Seq: 1},
		},
	}
	popDr, err := RunDifferentialCall(prog, "pop_head", []eval.Value{evalPQVal}, opts)
	if err != nil || !popDr.Matched || len(popDr.Outcomes) != 5 {
		t.Fatalf("RunDifferentialCall(pop_head) with eval PQueue arg failed: err=%v res=%+v", err, popDr)
	}
	if !strings.Contains(popDr.Outcomes[0].ValueJSON, `"first"`) {
		t.Fatalf("expected pop_head to return FIFO head \"first\", got %s", popDr.Outcomes[0].ValueJSON)
	}

	// Emit standalone runners for all 4 runtime targets and verify execution + Go Seq encoding.
	bundle, err := EmitRunners(prog, RunnerOptions{
		GoPackage: "gen5pqnil",
		OTPModule: "gen5_pq_nil",
		Cases: []DiffTestCase{
			{Name: "tie_two", FnName: "push_two_tie", Args: []eval.Value{eval.Int64Val(10)}, Span: sp},
			{Name: "push_pop", FnName: "push_then_pop", Args: []eval.Value{eval.Int64Val(10)}, Span: sp},
			{Name: "pop_arg", FnName: "pop_head", Args: []eval.Value{evalPQVal}, Span: sp},
			{Name: "box_null", FnName: "empty_box_choice", Args: []eval.Value{eval.BoolVal(true)}, Span: sp},
			{Name: "box_arr", FnName: "empty_box_choice", Args: []eval.Value{eval.BoolVal(false)}, Span: sp},
		},
	})
	if err != nil || len(bundle.SkippedTargets) != 0 {
		t.Fatalf("EmitRunners(gen5_pq_nil) failed: err=%v skipped=%v", err, bundle.SkippedTargets)
	}

	const goTestFile = "gen5pqnil/gen5pqnil_harness_test.go"
	goTestSrc := string(bundle.GoFiles[goTestFile])
	if !strings.Contains(goTestSrc, `{Elem: "first", Prio: int64(10), Seq: 1}`) ||
		!strings.Contains(goTestSrc, `{Elem: "second", Prio: int64(10), Seq: 2}`) {
		t.Fatalf("expected 1-based distinct PQueue Seq encoding (1, 2), got:\n%s", goTestSrc)
	}

	runStandaloneGo(t, bundle.GoFiles)
	runStandalonePy(t, bundle.PythonMod, bundle.PythonScript)
	runStandaloneJS(t, bundle.JSMod, bundle.JSScript)
	runStandaloneOTP(t, "gen5_pq_nil", bundle.OTPErlangMod, bundle.OTPRunnerErl)

	// Negative check A: swapping equal-priority tie-break order in expected want MUST fail standalone Go test.
	swapWant := strings.Replace(goTestSrc,
		`{Elem: "first", Prio: int64(10), Seq: 1}, {Elem: "second", Prio: int64(10), Seq: 2}`,
		`{Elem: "second", Prio: int64(10), Seq: 1}, {Elem: "first", Prio: int64(10), Seq: 2}`,
		1)
	if swapWant == goTestSrc {
		t.Fatalf("failed to mutate PQueue tie-break expectation in %s", goTestFile)
	}
	assertStandaloneGoFails(t, bundle.GoFiles, goTestFile, swapWant, "swapped PQueue tie-break order")

	// Negative check B: nil-slice normalization MUST preserve Option None vs Some([]) distinction.
	badOptWant := strings.Replace(goTestSrc, `Opt: F5Option[[]int64]{Some: false}`, `Opt: F5Option[[]int64]{Some: true, Val: []int64{}}`, 1)
	if badOptWant == goTestSrc {
		t.Fatalf("failed to mutate Option[[]int64] in %s", goTestFile)
	}
	assertStandaloneGoFails(t, bundle.GoFiles, goTestFile, badOptWant, "Option None vs Some([]) mismatch")
}

func assertStandaloneGoFails(t *testing.T, orig map[string][]byte, testFileKey, mutatedTestSrc, label string) {
	t.Helper()
	dir := t.TempDir()
	for rel, raw := range orig {
		content := raw
		if rel == testFileKey {
			content = []byte(mutatedTestSrc)
		}
		full := filepath.Join(dir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, content, 0o600); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	cmd := exec.Command("go", "test", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err == nil {
		t.Fatalf("expected mutated standalone Go runner (%s) to FAIL, got PASS:\n%s", label, out)
	}
}

func TestGen5JSChoiceWithTagFieldFailsClosed(t *testing.T) {
	sp := testSpan("gen5_choice_tag.fari", 1, 1)
	frameT := ir.TNamed("Frame")

	prog := ir.NewProgram("gen5_choice_tag")
	prog.Source = ir.NewSourceFile("gen5_choice_tag.fari", []byte("fari 5\nexport application gen5_choice_tag\n"))
	prog.Types = []ir.TypeDecl{
		{
			Name:   "Frame",
			Export: true,
			Body: ir.TChoice("Frame",
				ir.VariantDecl{
					Name: "Tagged",
					Tag:  1,
					Fields: []ir.FieldDecl{
						{Name: "tag", Type: ir.TUtf8(0, 32), Span: sp},
						{Name: "code", Type: ir.TInt64(), Span: sp},
					},
					Span: sp,
				},
				ir.VariantDecl{
					Name:   "Plain",
					Tag:    2,
					Fields: []ir.FieldDecl{{Name: "code", Type: ir.TInt64(), Span: sp}},
					Span:   sp,
				},
			),
			Span: sp,
		},
	}
	prog.Functions = []ir.FuncDecl{
		{
			Name:    "read_frame",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "f", Type: frameT, Span: sp}},
			Return:  ir.TUtf8(0, 32),
			Body: &ir.Expr{
				Kind:   ir.ExprMatch,
				Target: ir.EVar("f", frameT, sp),
				Arms: []ir.MatchArm{
					{
						Pattern: &ir.Pattern{
							Kind:     ir.PatChoice,
							Name:     "Tagged",
							TypeName: "Frame",
							Fields: []ir.FieldPattern{
								{Name: "tag", Pattern: &ir.Pattern{Kind: ir.PatVar, Name: "tval", Span: sp}, Span: sp},
								{Name: "code", Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp}, Span: sp},
							},
							Span: sp,
						},
						Body: ir.EVar("tval", ir.TUtf8(0, 32), sp),
						Span: sp,
					},
					{
						Pattern: &ir.Pattern{
							Kind:     ir.PatChoice,
							Name:     "Plain",
							TypeName: "Frame",
							Fields: []ir.FieldPattern{
								{Name: "code", Pattern: &ir.Pattern{Kind: ir.PatWildcard, Span: sp}, Span: sp},
							},
							Span: sp,
						},
						Body: ir.EStr("PLAIN", 32, sp),
						Span: sp,
					},
				},
				Type: ir.TUtf8(0, 32),
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "make_tagged",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params: []ir.ParamDecl{
				{Name: "label", Type: ir.TUtf8(0, 32), Span: sp},
				{Name: "code", Type: ir.TInt64(), Span: sp},
			},
			Return: frameT,
			Body: &ir.Expr{
				Kind:     ir.ExprChoice,
				TypeName: "Frame",
				Variant:  "Tagged",
				Fields: []ir.FieldInit{
					{Name: "tag", Value: ir.EVar("label", ir.TUtf8(0, 32), sp), Span: sp},
					{Name: "code", Value: ir.EVar("code", ir.TInt64(), sp), Span: sp},
				},
				Type: frameT,
				Span: sp,
			},
			Span: sp,
		},
	}

	taggedArg := eval.ChoiceVal("Frame", "Tagged", 1,
		eval.NamedValue{Name: "tag", Value: eval.StringVal("Plain")},
		eval.NamedValue{Name: "code", Value: eval.Int64Val(77)},
	)
	plainArg := eval.ChoiceVal("Frame", "Plain", 2,
		eval.NamedValue{Name: "code", Value: eval.Int64Val(5)},
	)

	// 1. Passing Tagged{tag:"Plain", code:77} to JS MUST fail closed as OutcomeUnsupported (neither trap nor silent wrong-variant dispatch).
	dr, err := RunDifferentialCall(prog, "read_frame", []eval.Value{taggedArg}, &RunOptions{
		Targets: AllSupportedTargets(),
	})
	if err != nil {
		t.Fatalf("RunDifferentialCall(read_frame, Tagged) error: %v", err)
	}
	if dr.Matched {
		t.Fatalf("expected TargetJS unsupported Choice{tag} input to mark Matched=false, got Matched=true: %+v", dr.Outcomes)
	}
	var jsOut *TargetOutcome
	for i := range dr.Outcomes {
		o := &dr.Outcomes[i]
		if o.Target == TargetJS {
			jsOut = o
			continue
		}
		if o.Status != OutcomeOK || !strings.Contains(o.ValueJSON, `"Plain"`) {
			t.Fatalf("expected target %s to PASS with \"Plain\", got %+v", o.Target, *o)
		}
	}
	if jsOut == nil || jsOut.Status != OutcomeUnsupported || !strings.Contains(jsOut.Error, "tag") {
		t.Fatalf("expected TargetJS OutcomeUnsupported mentioning field 'tag', got %+v", jsOut)
	}

	// 2. EmitRunners with Tagged input records TargetJS in SkippedTargets and omits JS scripts, while Go/Py/OTP still pass.
	bSkip, err := EmitRunners(prog, RunnerOptions{
		GoPackage: "gen5choicetagskip",
		OTPModule: "gen5_choice_tag_skip",
		Cases: []DiffTestCase{
			{Name: "tagged_in", FnName: "read_frame", Args: []eval.Value{taggedArg}, Span: sp},
		},
	})
	if err != nil {
		t.Fatalf("EmitRunners(tagged_in): %v", err)
	}
	if msg := bSkip.SkippedTargets[TargetJS]; !strings.Contains(msg, "tag") {
		t.Fatalf("expected TargetJS in SkippedTargets mentioning field 'tag', got %v", bSkip.SkippedTargets)
	}
	if len(bSkip.JSMod) != 0 || len(bSkip.JSScript) != 0 {
		t.Fatalf("expected JS runner files omitted when TargetJS input encoding unsupported")
	}
	runStandaloneGo(t, bSkip.GoFiles)
	runStandalonePy(t, bSkip.PythonMod, bSkip.PythonScript)
	runStandaloneOTP(t, "gen5_choice_tag_skip", bSkip.OTPErlangMod, bSkip.OTPRunnerErl)

	// 3. Variant without 'tag' payload field (Plain) AND Choice output containing 'tag' payload field succeed on ALL 5 targets + JS runner.
	drPlain, err := RunDifferentialCall(prog, "read_frame", []eval.Value{plainArg}, &RunOptions{Targets: AllSupportedTargets()})
	if err != nil || !drPlain.Matched || len(drPlain.Outcomes) != 5 {
		t.Fatalf("RunDifferentialCall(read_frame, Plain) failed: err=%v res=%+v", err, drPlain)
	}
	drMake, err := RunDifferentialCall(prog, "make_tagged", []eval.Value{eval.StringVal("Plain"), eval.Int64Val(77)}, &RunOptions{Targets: AllSupportedTargets()})
	if err != nil || !drMake.Matched || len(drMake.Outcomes) != 5 {
		t.Fatalf("RunDifferentialCall(make_tagged) failed: err=%v res=%+v", err, drMake)
	}
	bOK, err := EmitRunners(prog, RunnerOptions{
		GoPackage: "gen5choicetagok",
		OTPModule: "gen5_choice_tag_ok",
		Cases: []DiffTestCase{
			{Name: "plain_in", FnName: "read_frame", Args: []eval.Value{plainArg}, Span: sp},
			{Name: "make_out", FnName: "make_tagged", Args: []eval.Value{eval.StringVal("Plain"), eval.Int64Val(77)}, Span: sp},
		},
	})
	if err != nil || len(bOK.SkippedTargets) != 0 {
		t.Fatalf("EmitRunners(gen5_choice_tag_ok): err=%v skipped=%v", err, bOK.SkippedTargets)
	}
	runStandaloneGo(t, bOK.GoFiles)
	runStandalonePy(t, bOK.PythonMod, bOK.PythonScript)
	runStandaloneJS(t, bOK.JSMod, bOK.JSScript)
	runStandaloneOTP(t, "gen5_choice_tag_ok", bOK.OTPErlangMod, bOK.OTPRunnerErl)
}

func TestGen5OneElementTupleCrossTargetAndStandaloneGo(t *testing.T) {
	sp := testSpan("gen5_tuple1.fari", 1, 1)
	t1 := ir.TTuple(ir.TInt64())
	seqT := ir.TSeq(ir.TInt64(), 0, 8)
	tSeq1 := ir.TTuple(seqT)

	prog := ir.NewProgram("gen5_tuple1")
	prog.Source = ir.NewSourceFile("gen5_tuple1.fari", []byte("fari 5\nexport application gen5_tuple1\n"))
	prog.Functions = []ir.FuncDecl{
		{
			Name:    "bump_t1",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "t", Type: t1, Span: sp}},
			Return:  t1,
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{
					ir.EBinary(ir.OpAdd,
						&ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("t", t1, sp), Index: 0, Type: ir.TInt64(), Span: sp},
						ir.EInt(1, ir.TInt64(), sp),
						ir.TInt64(), sp,
					),
				},
				Type: t1,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "wrap_seq1",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "s", Type: seqT, Span: sp}},
			Return:  tSeq1,
			Body: &ir.Expr{
				Kind: ir.ExprTuple,
				Args: []*ir.Expr{ir.EVar("s", seqT, sp)},
				Type: tSeq1,
				Span: sp,
			},
			Span: sp,
		},
		{
			Name:    "unwrap_seq1",
			Export:  true,
			Effects: ir.NewEffectRow(),
			Params:  []ir.ParamDecl{{Name: "t", Type: tSeq1, Span: sp}},
			Return:  tSeq1,
			Body:    ir.EVar("t", tSeq1, sp),
			Span:    sp,
		},
	}

	opts := &RunOptions{Targets: AllSupportedTargets()}
	cases := []DiffTestCase{
		{Name: "bump_41", FnName: "bump_t1", Args: []eval.Value{eval.TupleVal(eval.Int64Val(41))}, Span: sp},
		{Name: "wrap_seq", FnName: "wrap_seq1", Args: []eval.Value{eval.SeqVal(8, eval.Int64Val(7))}, Span: sp},
		{Name: "unwrap_one", FnName: "unwrap_seq1", Args: []eval.Value{eval.TupleVal(eval.SeqVal(8, eval.Int64Val(7)))}, Span: sp},
		{Name: "unwrap_empty", FnName: "unwrap_seq1", Args: []eval.Value{eval.TupleVal(eval.SeqVal(8))}, Span: sp},
	}
	for _, tc := range cases {
		dr, err := RunDifferentialCall(prog, tc.FnName, tc.Args, opts)
		if err != nil {
			t.Fatalf("RunDifferentialCall(%s) error: %v", tc.Name, err)
		}
		if !dr.Matched || len(dr.Outcomes) != 5 {
			t.Fatalf("RunDifferentialCall(%s) failed across 5 targets: matched=%v reason=%s outcomes=%+v",
				tc.Name, dr.Matched, dr.Reason, dr.Outcomes)
		}
	}

	bundle, err := EmitRunners(prog, RunnerOptions{
		GoPackage: "gen5tuple1",
		OTPModule: "gen5_tuple1",
		Cases:     cases,
	})
	if err != nil || len(bundle.SkippedTargets) != 0 {
		t.Fatalf("EmitRunners(gen5_tuple1) failed: err=%v skipped=%v", err, bundle.SkippedTargets)
	}
	const goTestFile = "gen5tuple1/gen5tuple1_harness_test.go"
	goTestSrc := string(bundle.GoFiles[goTestFile])
	if strings.Contains(goTestSrc, "F5Tuple1") {
		t.Fatalf("1-element Tuple must unwrap instead of emitting non-existent F5Tuple1:\n%s", goTestSrc)
	}

	runStandaloneGo(t, bundle.GoFiles)
	runStandalonePy(t, bundle.PythonMod, bundle.PythonScript)
	runStandaloneJS(t, bundle.JSMod, bundle.JSScript)
	runStandaloneOTP(t, "gen5_tuple1", bundle.OTPErlangMod, bundle.OTPRunnerErl)

	// Negative check: mutated want (42 -> 99) MUST fail standalone Go test.
	mutTest := strings.Replace(goTestSrc, "want := int64(42)", "want := int64(99)", 1)
	if mutTest == goTestSrc {
		t.Fatalf("failed to mutate int64(42) want in %s", goTestFile)
	}
	assertStandaloneGoFails(t, bundle.GoFiles, goTestFile, mutTest, "1-tuple wrong want")
}
