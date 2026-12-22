package eval_test

import (
	"encoding/json"
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/eval"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func testSpan(file string, line, col int) ir.Span {
	return ir.Span{
		File:  file,
		Start: ir.Pos{Offset: line*100 + col, Line: line, Col: col},
		End:   ir.Pos{Offset: line*100 + col + 8, Line: line, Col: col + 8},
	}
}

// buildHealthFoldProgram constructs the canonical P1.1 acceptance fixture:
// Given at most 64 ordered health samples, count consecutive healthy samples
// since the last fault and early-stop at 3.
func buildHealthFoldProgram() *ir.Program {
	prog := ir.NewProgram("health_probe")
	sp := testSpan("health.fari", 1, 1)
	prog.Source = ir.NewSourceFile("health.fari", []byte("fari 5\nexport application health_probe\n"))
	sampleChoice := ir.TChoice("Sample",
		ir.VariantDecl{Name: "Healthy", Tag: 1, Span: sp},
		ir.VariantDecl{Name: "Fault", Tag: 2, Span: sp},
	)
	prog.Types = []ir.TypeDecl{{Name: "Sample", Export: true, Body: sampleChoice, Span: sp}}

	nextAcc := ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TUInt8(), sp), ir.EUInt(1, ir.TUInt8(), sp), ir.TUInt8(), sp)
	foldBody := &ir.Expr{
		Kind:   ir.ExprMatch,
		Target: ir.EVar("s", ir.TNamed("Sample"), sp),
		Type:   ir.TUInt8(),
		Span:   sp,
		Arms: []ir.MatchArm{
			{
				Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Fault", Span: sp},
				Body:    &ir.Expr{Kind: ir.ExprFoldContinue, Value: ir.EUInt(0, ir.TUInt8(), sp), Type: ir.TUInt8(), Span: sp},
				Span:    sp,
			},
			{
				Pattern: &ir.Pattern{Kind: ir.PatChoice, Name: "Healthy", Span: sp},
				Body: &ir.Expr{
					Kind: ir.ExprIf,
					Cond: ir.EBinary(ir.OpGe, nextAcc, ir.EUInt(3, ir.TUInt8(), sp), ir.TBool(), sp),
					Then: &ir.Expr{Kind: ir.ExprFoldBreak, Value: ir.EUInt(3, ir.TUInt8(), sp), Type: ir.TUInt8(), Span: sp},
					Else: &ir.Expr{Kind: ir.ExprFoldContinue, Value: nextAcc, Type: ir.TUInt8(), Span: sp},
					Type: ir.TUInt8(),
					Span: sp,
				},
				Span: sp,
			},
		},
	}

	prog.Functions = []ir.FuncDecl{
		{
			Name:       "consecutive_healthy",
			Export:     true,
			IsDecision: true,
			Params:     []ir.ParamDecl{{Name: "samples", Type: ir.TSeq(ir.TNamed("Sample"), 0, 64), Span: sp}},
			Return:     ir.TUInt8(),
			Body: &ir.Expr{
				Kind:     ir.ExprFold,
				Target:   ir.EVar("samples", ir.TSeq(ir.TNamed("Sample"), 0, 64), sp),
				Init:     ir.EUInt(0, ir.TUInt8(), sp),
				ElemVar:  "s",
				AccVar:   "acc",
				Step:     foldBody,
				MaxSteps: 64,
				Type:     ir.TUInt8(),
				Span:     sp,
			},
			Span: sp,
		},
		// Separate near-limit numeric accumulator to test UInt8 overflow (254 + 1 + 1).
		{
			Name:   "near_limit_accum_checked",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "start", Type: ir.TUInt8(), Span: sp},
				{Name: "deltas", Type: ir.TSeq(ir.TUInt8(), 0, 8), Span: sp},
			},
			Return: ir.TUInt8(),
			Body: &ir.Expr{
				Kind:     ir.ExprFold,
				Target:   ir.EVar("deltas", ir.TSeq(ir.TUInt8(), 0, 8), sp),
				Init:     ir.EVar("start", ir.TUInt8(), sp),
				ElemVar:  "d",
				AccVar:   "acc",
				Step:     ir.EBinary(ir.OpAdd, ir.EVar("acc", ir.TUInt8(), sp), ir.EVar("d", ir.TUInt8(), sp), ir.TUInt8(), sp),
				MaxSteps: 8,
				Type:     ir.TUInt8(),
				Span:     sp,
			},
			Span: sp,
		},
		{
			Name:   "near_limit_accum_sat",
			Export: true,
			Params: []ir.ParamDecl{
				{Name: "start", Type: ir.TUInt8(), Span: sp},
				{Name: "deltas", Type: ir.TSeq(ir.TUInt8(), 0, 8), Span: sp},
			},
			Return: ir.TUInt8(),
			Body: &ir.Expr{
				Kind:    ir.ExprFold,
				Target:  ir.EVar("deltas", ir.TSeq(ir.TUInt8(), 0, 8), sp),
				Init:    ir.EVar("start", ir.TUInt8(), sp),
				ElemVar: "d",
				AccVar:  "acc",
				Step: &ir.Expr{
					Kind:     ir.ExprBinary,
					BinOp:    ir.OpAdd,
					Overflow: ir.OverflowSaturating,
					Left:     ir.EVar("acc", ir.TUInt8(), sp),
					Right:    ir.EVar("d", ir.TUInt8(), sp),
					Type:     ir.TUInt8(),
					Span:     sp,
				},
				MaxSteps: 8,
				Type:     ir.TUInt8(),
				Span:     sp,
			},
			Span: sp,
		},
	}
	return prog
}

func sampleHealthy() eval.Value { return eval.ChoiceVal("Sample", "Healthy", 1) }
func sampleFault() eval.Value   { return eval.ChoiceVal("Sample", "Fault", 2) }

func TestP1_1HealthFoldAcceptanceFixture(t *testing.T) {
	prog := buildHealthFoldProgram()

	t.Run("empty_returns_zero", func(t *testing.T) {
		res, err := eval.EvalFunc(prog, "consecutive_healthy", []eval.Value{eval.SeqVal(64)}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Value.Kind != eval.ValUInt || res.Value.UintVal != 0 {
			t.Fatalf("want 0, got %v", res.Value)
		}
		if res.Usage.LoopIterations != 0 {
			t.Fatalf("want 0 loop iterations, got %d", res.Usage.LoopIterations)
		}
	})

	t.Run("partial_healthy_after_fault", func(t *testing.T) {
		seq := eval.SeqVal(64, sampleHealthy(), sampleFault(), sampleHealthy(), sampleHealthy())
		res, err := eval.EvalFunc(prog, "consecutive_healthy", []eval.Value{seq}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Value.UintVal != 2 {
			t.Fatalf("want 2, got %d", res.Value.UintVal)
		}
		if res.Usage.LoopIterations != 4 {
			t.Fatalf("want 4 loop iterations, got %d", res.Usage.LoopIterations)
		}
	})

	t.Run("early_stop_at_three", func(t *testing.T) {
		seq := eval.SeqVal(64, sampleHealthy(), sampleHealthy(), sampleHealthy(), sampleFault())
		res, err := eval.EvalFunc(prog, "consecutive_healthy", []eval.Value{seq}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Value.UintVal != 3 {
			t.Fatalf("want 3, got %d", res.Value.UintVal)
		}
		if res.Usage.LoopIterations != 3 {
			t.Fatalf("early exit must stop after 3 iterations, got %d", res.Usage.LoopIterations)
		}
	})

	t.Run("exact_limit_64_samples", func(t *testing.T) {
		elems := make([]eval.Value, 64)
		for i := 0; i < 62; i++ {
			elems[i] = sampleFault()
		}
		elems[62] = sampleHealthy()
		elems[63] = sampleHealthy()
		res, err := eval.EvalFunc(prog, "consecutive_healthy", []eval.Value{eval.SeqVal(64, elems...)}, nil)
		if err != nil {
			t.Fatalf("unexpected error: %v", err)
		}
		if res.Value.UintVal != 2 || res.Usage.LoopIterations != 64 {
			t.Fatalf("want val=2 iters=64, got val=%d iters=%d", res.Value.UintVal, res.Usage.LoopIterations)
		}
	})

	t.Run("reject_65_before_eval", func(t *testing.T) {
		// Even though first 3 samples would stop the fold, 65 samples MUST be rejected before eval!
		elems := make([]eval.Value, 65)
		for i := range elems {
			elems[i] = sampleHealthy()
		}
		res, err := eval.EvalFunc(prog, "consecutive_healthy", []eval.Value{eval.SeqVal(65, elems...)}, nil)
		if err == nil {
			t.Fatalf("expected bounds rejection for 65 samples, got %v", res.Value)
		}
		if code, ok := eval.ErrCodeOf(err); !ok || code != eval.ErrBoundsViolation {
			t.Fatalf("want ErrBoundsViolation, got %v (%v)", code, err)
		}
		if res.Usage.Steps != 0 || res.Usage.LoopIterations != 0 {
			t.Fatalf("must reject BEFORE evaluation (0 steps), got %+v", res.Usage)
		}
	})

	t.Run("reject_malformed_suffix_before_eval", func(t *testing.T) {
		// Index 4 is malformed even though fold stops at index 2.
		badVariant := eval.ChoiceVal("Sample", "BogusVariant", 99)
		seq := eval.SeqVal(64, sampleHealthy(), sampleHealthy(), sampleHealthy(), sampleHealthy(), badVariant)
		res, err := eval.EvalFunc(prog, "consecutive_healthy", []eval.Value{seq}, nil)
		if err == nil {
			t.Fatalf("expected invalid input error for malformed suffix")
		}
		if code, ok := eval.ErrCodeOf(err); !ok || code != eval.ErrInvalidInput {
			t.Fatalf("want ErrInvalidInput, got %v (%v)", code, err)
		}
		if res.Usage.Steps != 0 {
			t.Fatalf("malformed suffix must be rejected BEFORE evaluation (0 steps), got %d", res.Usage.Steps)
		}

		// Also reject valid variant name with wrong tag in skipped suffix!
		badTag := eval.ChoiceVal("Sample", "Healthy", 77)
		seq2 := eval.SeqVal(64, sampleHealthy(), sampleHealthy(), sampleHealthy(), badTag)
		res2, err2 := eval.EvalFunc(prog, "consecutive_healthy", []eval.Value{seq2}, nil)
		if err2 == nil || res2.Usage.Steps != 0 {
			t.Fatalf("wrong variant tag in suffix must be rejected before eval, err=%v steps=%d", err2, res2.Usage.Steps)
		}
	})

	t.Run("near_limit_overflow_checked_vs_saturating", func(t *testing.T) {
		// 254 + 1 = 255 (ok), + 1 = 256 (overflow on UInt8!)
		deltas := eval.SeqVal(8, eval.UInt8Val(1), eval.UInt8Val(1))
		_, err := eval.EvalFunc(prog, "near_limit_accum_checked", []eval.Value{eval.UInt8Val(254), deltas}, nil)
		if code, ok := eval.ErrCodeOf(err); !ok || code != eval.ErrOverflow {
			t.Fatalf("want ErrOverflow, got %v (%v)", code, err)
		}
		// 254 + 1 = 255 succeeds.
		okRes, err := eval.EvalFunc(prog, "near_limit_accum_checked", []eval.Value{eval.UInt8Val(254), eval.SeqVal(8, eval.UInt8Val(1))}, nil)
		if err != nil || okRes.Value.UintVal != 255 {
			t.Fatalf("want 255, got %v err=%v", okRes.Value, err)
		}
		// Saturating caps cleanly at 255.
		satRes, err := eval.EvalFunc(prog, "near_limit_accum_sat", []eval.Value{eval.UInt8Val(254), deltas}, nil)
		if err != nil || satRes.Value.UintVal != 255 {
			t.Fatalf("want saturating 255, got %v err=%v", satRes.Value, err)
		}
	})
}

func TestP1CheckedArithFixedAndFloat64Profiles(t *testing.T) {
	sp := testSpan("arith.fari", 1, 1)

	t.Run("int8_minint_neg_abs_div_overflow_and_divzero", func(t *testing.T) {
		prog := ir.NewProgram("int8_arith")
		prog.Functions = []ir.FuncDecl{
			{
				Name: "neg8", Export: true,
				Params: []ir.ParamDecl{{Name: "x", Type: ir.TInt8(), Span: sp}},
				Return: ir.TInt8(),
				Body:   &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpNeg, Overflow: ir.OverflowChecked, Value: ir.EVar("x", ir.TInt8(), sp), Type: ir.TInt8(), Span: sp},
				Span:   sp,
			},
			{
				Name: "div8", Export: true,
				Params: []ir.ParamDecl{{Name: "a", Type: ir.TInt8(), Span: sp}, {Name: "b", Type: ir.TInt8(), Span: sp}},
				Return: ir.TInt8(),
				Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", ir.TInt8(), sp), ir.EVar("b", ir.TInt8(), sp), ir.TInt8(), sp),
				Span:   sp,
			},
			{
				Name: "shl8", Export: true,
				Params: []ir.ParamDecl{{Name: "a", Type: ir.TUInt8(), Span: sp}, {Name: "k", Type: ir.TUInt8(), Span: sp}},
				Return: ir.TUInt8(),
				Body:   ir.EBinary(ir.OpShl, ir.EVar("a", ir.TUInt8(), sp), ir.EVar("k", ir.TUInt8(), sp), ir.TUInt8(), sp),
				Span:   sp,
			},
		}
		if _, err := eval.EvalFunc(prog, "neg8", []eval.Value{eval.Int8Val(-128)}, nil); err == nil {
			t.Fatal("expected overflow negating MinInt8")
		}
		if _, err := eval.EvalFunc(prog, "div8", []eval.Value{eval.Int8Val(-128), eval.Int8Val(-1)}, nil); err == nil {
			t.Fatal("expected overflow dividing MinInt8 / -1")
		}
		if _, err := eval.EvalFunc(prog, "div8", []eval.Value{eval.Int8Val(10), eval.Int8Val(0)}, nil); err == nil {
			t.Fatal("expected ErrDivByZero")
		} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrDivByZero {
			t.Fatalf("want ErrDivByZero, got %s", code)
		}
		if _, err := eval.EvalFunc(prog, "shl8", []eval.Value{eval.UInt8Val(1), eval.UInt8Val(8)}, nil); err == nil {
			t.Fatal("expected shift out of range")
		} else if code, _ := eval.ErrCodeOf(err); code != eval.ErrShiftOutOfRange {
			t.Fatalf("want ErrShiftOutOfRange, got %s", code)
		}
		okShl, err := eval.EvalFunc(prog, "shl8", []eval.Value{eval.UInt8Val(3), eval.UInt8Val(2)}, nil)
		if err != nil || okShl.Value.UintVal != 12 {
			t.Fatalf("want 12, got %v err=%v", okShl.Value, err)
		}
	})

	t.Run("fixed_point_all_5_rounding_modes", func(t *testing.T) {
		// 2.50 / 2.00 = 1.25; test 0.05 * 0.50 = 0.025 (unscaled 2.5 at scale=2):
		// half_even -> 0.02 (even), half_up -> 0.03, trunc -> 0.02, floor -> 0.02, ceil -> 0.03
		// Negative -0.05 * 0.50 = -0.025:
		// half_even -> -0.02, half_up -> -0.03, trunc -> -0.02, floor -> -0.03, ceil -> -0.02
		cases := []struct {
			mode   ir.RoundingMode
			posExp int64
			negExp int64
		}{
			{ir.RoundHalfEven, 2, -2},
			{ir.RoundHalfUp, 3, -3},
			{ir.RoundTrunc, 2, -2},
			{ir.RoundFloor, 2, -3},
			{ir.RoundCeil, 3, -2},
		}
		for _, tc := range cases {
			ft := ir.TFixed(2, 8, tc.mode)
			prog := ir.NewProgram("fixed_test")
			prog.Functions = []ir.FuncDecl{{
				Name: "mul_fixed", Export: true,
				Params: []ir.ParamDecl{{Name: "a", Type: ft, Span: sp}, {Name: "b", Type: ft, Span: sp}},
				Return: ft,
				Body:   &ir.Expr{Kind: ir.ExprBinary, BinOp: ir.OpMul, Overflow: ir.OverflowChecked, Rounding: tc.mode, Left: ir.EVar("a", ft, sp), Right: ir.EVar("b", ft, sp), Type: ft, Span: sp},
				Span:   sp,
			}}
			pos, err := eval.EvalFunc(prog, "mul_fixed", []eval.Value{eval.FixedVal(5, 2, 8, tc.mode), eval.FixedVal(50, 2, 8, tc.mode)}, nil)
			if err != nil || pos.Value.IntVal != tc.posExp {
				t.Fatalf("mode %s pos: want %d, got %d (err=%v)", tc.mode, tc.posExp, pos.Value.IntVal, err)
			}
			neg, err := eval.EvalFunc(prog, "mul_fixed", []eval.Value{eval.FixedVal(-5, 2, 8, tc.mode), eval.FixedVal(50, 2, 8, tc.mode)}, nil)
			if err != nil || neg.Value.IntVal != tc.negExp {
				t.Fatalf("mode %s neg: want %d, got %d (err=%v)", tc.mode, tc.negExp, neg.Value.IntVal, err)
			}
		}
	})

	t.Run("float64_opt_in_policies_and_canonical_nan_json", func(t *testing.T) {
		// Reject Float64 when AllowFloat64 == false.
		disProg := ir.NewProgram("no_float")
		ftRej := ir.TFloat64(ir.DefaultFloat64Policy())
		disProg.Functions = []ir.FuncDecl{{
			Name: "f", Export: true,
			Params: []ir.ParamDecl{{Name: "x", Type: ftRej, Span: sp}},
			Return: ftRej,
			Body:   ir.EVar("x", ftRej, sp),
			Span:   sp,
		}}
		if _, err := eval.EvalFunc(disProg, "f", []eval.Value{eval.Float64Val(1.5, ir.DefaultFloat64Policy())}, nil); err == nil {
			t.Fatal("expected invalid program when AllowFloat64=false")
		}

		// Opt-in NaNCanonical + InfAllow + JSON roundtrip!
		canonPol := ir.Float64Policy{NaN: ir.NaNCanonical, Inf: ir.InfAllow, Rounding: ir.RoundHalfEven}
		ftCan := ir.TFloat64(canonPol)
		prog := ir.NewProgram("ok_float")
		prog.Profile.AllowFloat64 = true
		prog.Profile.Float64 = canonPol
		prog.Functions = []ir.FuncDecl{
			{
				Name: "divf", Export: true,
				Params: []ir.ParamDecl{{Name: "a", Type: ftCan, Span: sp}, {Name: "b", Type: ftCan, Span: sp}},
				Return: ftCan,
				Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", ftCan, sp), ir.EVar("b", ftCan, sp), ftCan, sp),
				Span:   sp,
			},
			{
				Name: "is_nan", Export: true,
				Params: []ir.ParamDecl{{Name: "a", Type: ftCan, Span: sp}},
				Return: ir.TBool(),
				Body:   &ir.Expr{Kind: ir.ExprUnary, UnaryOp: ir.OpFloatIsNaN, Value: ir.EVar("a", ftCan, sp), Type: ir.TBool(), Span: sp},
				Span:   sp,
			},
		}
		nanRes, err := eval.EvalFunc(prog, "divf", []eval.Value{eval.Float64Val(0, canonPol), eval.Float64Val(0, canonPol)}, nil)
		if err != nil {
			t.Fatalf("unexpected error under NaNCanonical: %v", err)
		}
		if !math.IsNaN(nanRes.Value.FloatVal) || nanRes.Value.FloatBits != eval.CanonicalNaNBits {
			t.Fatalf("expected canonical NaN bits 0x%x, got 0x%x", eval.CanonicalNaNBits, nanRes.Value.FloatBits)
		}
		raw, err := json.Marshal(nanRes.Value)
		if err != nil {
			t.Fatalf("canonical NaN Value JSON marshal failed: %v", err)
		}
		var rtVal eval.Value
		if err := json.Unmarshal(raw, &rtVal); err != nil || !math.IsNaN(rtVal.FloatVal) || rtVal.FloatBits != eval.CanonicalNaNBits {
			t.Fatalf("canonical NaN JSON roundtrip failed: err=%v val=%+v", err, rtVal)
		}
		chk, err := eval.EvalFunc(prog, "is_nan", []eval.Value{nanRes.Value}, nil)
		if err != nil || !chk.Value.BoolVal {
			t.Fatalf("want is_nan=true, got %v err=%v", chk.Value, err)
		}

		// Under NaNReject, 0/0 fails with ErrDivByZero or ErrFloatPolicy.
		rejProg := ir.NewProgram("rej_float")
		rejProg.Profile.AllowFloat64 = true
		rejProg.Functions = []ir.FuncDecl{{
			Name: "divf", Export: true,
			Params: []ir.ParamDecl{{Name: "a", Type: ftRej, Span: sp}, {Name: "b", Type: ftRej, Span: sp}},
			Return: ftRej,
			Body:   ir.EBinary(ir.OpDiv, ir.EVar("a", ftRej, sp), ir.EVar("b", ftRej, sp), ftRej, sp),
			Span:   sp,
		}}
		if _, err := eval.EvalFunc(rejProg, "divf", []eval.Value{eval.Float64Val(0, ir.DefaultFloat64Policy()), eval.Float64Val(0, ir.DefaultFloat64Policy())}, nil); err == nil {
			t.Fatal("expected NaN/div0 rejection under default Float64 policy")
		}
	})
}

func TestP1DeterministicCollectionsAndArenas(t *testing.T) {
	sp := testSpan("coll.fari", 1, 1)

	t.Run("seq_map_filter_partition_zip_stable_sort", func(t *testing.T) {
		itemRec := ir.TRecord("Item",
			ir.FieldDecl{Name: "key", Type: ir.TInt64()},
			ir.FieldDecl{Name: "tag", Type: ir.TUtf8(0, 16)},
		)
		prog := ir.NewProgram("seq_ops")
		prog.Types = []ir.TypeDecl{{Name: "Item", Export: true, Body: itemRec, Span: sp}}
		seqItems := ir.TSeq(ir.TNamed("Item"), 0, 16)
		keyClType := ir.TClosure("item_key", []*ir.Type{ir.TNamed("Item")}, ir.TInt64(), nil, 0, false)
		keyCl := &ir.Expr{
			Kind:       ir.ExprMakeClosure,
			ClosureTag: "item_key",
			Params:     []ir.ParamDecl{{Name: "it", Type: ir.TNamed("Item"), Span: sp}},
			Body:       &ir.Expr{Kind: ir.ExprField, Target: ir.EVar("it", ir.TNamed("Item"), sp), Field: "key", Type: ir.TInt64(), Span: sp},
			Type:       keyClType,
			Span:       sp,
		}
		prog.Functions = []ir.FuncDecl{
			{
				Name: "sort_items", Export: true,
				Params: []ir.ParamDecl{{Name: "xs", Type: seqItems, Span: sp}},
				Return: seqItems,
				Body: &ir.Expr{
					Kind:      ir.ExprCollectionOp,
					CollOp:    ir.CollSeqSort,
					Target:    ir.EVar("xs", seqItems, sp),
					KeyFn:     keyCl,
					SortOrder: ir.OrderAsc,
					Type:      seqItems,
					Span:      sp,
				},
				Span: sp,
			},
			{
				Name: "part_even", Export: true,
				Params: []ir.ParamDecl{{Name: "xs", Type: ir.TSeq(ir.TInt64(), 0, 16), Span: sp}},
				Return: ir.TTuple(ir.TSeq(ir.TInt64(), 0, 16), ir.TSeq(ir.TInt64(), 0, 16)),
				Body: &ir.Expr{
					Kind:   ir.ExprCollectionOp,
					CollOp: ir.CollSeqPartition,
					Target: ir.EVar("xs", ir.TSeq(ir.TInt64(), 0, 16), sp),
					Closure: &ir.Expr{
						Kind:       ir.ExprMakeClosure,
						ClosureTag: "is_even",
						Params:     []ir.ParamDecl{{Name: "x", Type: ir.TInt64(), Span: sp}},
						Body: ir.EBinary(ir.OpEq,
							ir.EBinary(ir.OpMod, ir.EVar("x", ir.TInt64(), sp), ir.EInt(2, ir.TInt64(), sp), ir.TInt64(), sp),
							ir.EInt(0, ir.TInt64(), sp),
							ir.TBool(), sp),
						Type: ir.TClosure("is_even", []*ir.Type{ir.TInt64()}, ir.TBool(), nil, 0, false),
						Span: sp,
					},
					Span: sp,
				},
				Span: sp,
			},
		}

		// Stability test: (2,"a"), (1,"b"), (2,"c"), (1,"d") -> (1,"b"), (1,"d"), (2,"a"), (2,"c").
		mkItem := func(k int64, tag string) eval.Value {
			return eval.RecordVal("Item", eval.NamedValue{Name: "key", Value: eval.Int64Val(k)}, eval.NamedValue{Name: "tag", Value: eval.StringVal(tag)})
		}
		in := eval.SeqVal(16, mkItem(2, "a"), mkItem(1, "b"), mkItem(2, "c"), mkItem(1, "d"))
		res, err := eval.EvalFunc(prog, "sort_items", []eval.Value{in}, nil)
		if err != nil {
			t.Fatalf("sort_items failed: %v", err)
		}
		wantTags := []string{"b", "d", "a", "c"}
		for i, wt := range wantTags {
			gotTag, _ := res.Value.Elems[i].Field("tag")
			if gotTag.StrVal != wt {
				t.Fatalf("stable sort idx %d: want %q, got %q", i, wt, gotTag.StrVal)
			}
		}

		// Partition test.
		pRes, err := eval.EvalFunc(prog, "part_even", []eval.Value{eval.SeqVal(16, eval.Int64Val(1), eval.Int64Val(2), eval.Int64Val(3), eval.Int64Val(4))}, nil)
		if err != nil {
			t.Fatalf("part_even failed: %v", err)
		}
		evens, odds := pRes.Value.Elems[0], pRes.Value.Elems[1]
		if len(evens.Elems) != 2 || evens.Elems[0].IntVal != 2 || evens.Elems[1].IntVal != 4 || len(odds.Elems) != 2 || odds.Elems[0].IntVal != 1 {
			t.Fatalf("unexpected partition: evens=%v odds=%v", evens, odds)
		}
	})

	t.Run("deterministic_map_set_queue_pqueue_and_capacity_result", func(t *testing.T) {
		prog := ir.NewProgram("colls")
		mapT2 := ir.TMap(ir.TUtf8(0, 16), ir.TInt64(), 2)
		resMapT2 := ir.TResult(mapT2, ir.TUtf8(0, 64))
		pqT := ir.TPQueue(ir.TUtf8(0, 16), ir.TUInt32(), ir.OrderAsc, 4)

		prog.Functions = []ir.FuncDecl{
			{
				// Build map cap=2 inserting "z", then "a", verify sorted keys ["a","z"], and 3rd insert returns Result::Err.
				Name: "map_flow", Export: true,
				Return: ir.TTuple(ir.TSeq(ir.TUtf8(0, 16), 0, 2), ir.TBool()),
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "m0", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapNew, Capacity: 2, Type: mapT2, Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "m1r", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m0", mapT2, sp), Args: []*ir.Expr{ir.EStr("z", 16, sp), ir.EInt(10, ir.TInt64(), sp)}, Type: resMapT2, Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "m1", Value: &ir.Expr{Kind: ir.ExprMatch, Target: ir.EVar("m1r", resMapT2, sp), Arms: []ir.MatchArm{
							{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v"}}}, Body: ir.EVar("v", mapT2, sp)},
							{Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}}, Body: ir.EVar("m0", mapT2, sp)},
						}, Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "m2r", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m1", mapT2, sp), Args: []*ir.Expr{ir.EStr("a", 16, sp), ir.EInt(20, ir.TInt64(), sp)}, Type: resMapT2, Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "m2", Value: &ir.Expr{Kind: ir.ExprMatch, Target: ir.EVar("m2r", resMapT2, sp), Arms: []ir.MatchArm{
							{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v"}}}, Body: ir.EVar("v", mapT2, sp)},
							{Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}}, Body: ir.EVar("m1", mapT2, sp)},
						}, Span: sp}, Span: sp},
						// 3rd distinct key overflows cap=2 -> Err!
						{Kind: ir.StmtLet, Name: "m3r", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapPut, Target: ir.EVar("m2", mapT2, sp), Args: []*ir.Expr{ir.EStr("m", 16, sp), ir.EInt(30, ir.TInt64(), sp)}, Type: resMapT2, Span: sp}, Span: sp},
					},
					Body: &ir.Expr{
						Kind: ir.ExprTuple,
						Args: []*ir.Expr{
							{Kind: ir.ExprCollectionOp, CollOp: ir.CollMapKeys, Target: ir.EVar("m2", mapT2, sp), Span: sp},
							{Kind: ir.ExprMatch, Target: ir.EVar("m3r", resMapT2, sp), Arms: []ir.MatchArm{
								{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}}, Body: ir.EBool(false, sp)},
								{Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}}, Body: ir.EBool(true, sp)},
							}, Span: sp},
						},
						Span: sp,
					},
					Span: sp,
				},
				Span: sp,
			},
			{
				// PQueue FIFO tie-break on equal priority: push ("first",5), ("urgent",1), ("second",5) -> pop yields "urgent", then "first", then "second".
				Name: "pqueue_fifo_tiebreak", Export: true,
				Return: ir.TTuple(ir.TOption(ir.TUtf8(0, 16)), ir.TOption(ir.TUtf8(0, 16)), ir.TOption(ir.TUtf8(0, 16))),
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "q0", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueueNew, Capacity: 4, Type: pqT, Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "q1", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("q0", pqT, sp), Args: []*ir.Expr{ir.EStr("first", 16, sp), ir.EUInt(5, ir.TUInt32(), sp)}, Type: ir.TResult(pqT, ir.TUnit()), Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "q1u", Value: &ir.Expr{Kind: ir.ExprMatch, Target: ir.EVar("q1", ir.TResult(pqT, ir.TUnit()), sp), Arms: []ir.MatchArm{{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v"}}}, Body: ir.EVar("v", pqT, sp)}, {Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}}, Body: ir.EVar("q0", pqT, sp)}}, Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "q2", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("q1u", pqT, sp), Args: []*ir.Expr{ir.EStr("urgent", 16, sp), ir.EUInt(1, ir.TUInt32(), sp)}, Type: ir.TResult(pqT, ir.TUnit()), Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "q2u", Value: &ir.Expr{Kind: ir.ExprMatch, Target: ir.EVar("q2", ir.TResult(pqT, ir.TUnit()), sp), Arms: []ir.MatchArm{{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v"}}}, Body: ir.EVar("v", pqT, sp)}, {Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}}, Body: ir.EVar("q1u", pqT, sp)}}, Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "q3", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePush, Target: ir.EVar("q2u", pqT, sp), Args: []*ir.Expr{ir.EStr("second", 16, sp), ir.EUInt(5, ir.TUInt32(), sp)}, Type: ir.TResult(pqT, ir.TUnit()), Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "q3u", Value: &ir.Expr{Kind: ir.ExprMatch, Target: ir.EVar("q3", ir.TResult(pqT, ir.TUnit()), sp), Arms: []ir.MatchArm{{Pattern: &ir.Pattern{Kind: ir.PatOk, Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v"}}}, Body: ir.EVar("v", pqT, sp)}, {Pattern: &ir.Pattern{Kind: ir.PatErr, Sub: []*ir.Pattern{{Kind: ir.PatWildcard}}}, Body: ir.EVar("q2u", pqT, sp)}}, Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "p1", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: ir.EVar("q3u", pqT, sp), Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "p2", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: &ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("p1", ir.TTuple(ir.TOption(ir.TUtf8(0, 16)), pqT), sp), Index: 1, Span: sp}, Span: sp}, Span: sp},
						{Kind: ir.StmtLet, Name: "p3", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollPQueuePop, Target: &ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("p2", ir.TTuple(ir.TOption(ir.TUtf8(0, 16)), pqT), sp), Index: 1, Span: sp}, Span: sp}, Span: sp},
					},
					Body: &ir.Expr{
						Kind: ir.ExprTuple,
						Args: []*ir.Expr{
							{Kind: ir.ExprTupleIndex, Target: ir.EVar("p1", ir.TTuple(ir.TOption(ir.TUtf8(0, 16)), pqT), sp), Index: 0, Span: sp},
							{Kind: ir.ExprTupleIndex, Target: ir.EVar("p2", ir.TTuple(ir.TOption(ir.TUtf8(0, 16)), pqT), sp), Index: 0, Span: sp},
							{Kind: ir.ExprTupleIndex, Target: ir.EVar("p3", ir.TTuple(ir.TOption(ir.TUtf8(0, 16)), pqT), sp), Index: 0, Span: sp},
						},
						Span: sp,
					},
					Span: sp,
				},
				Span: sp,
			},
		}

		mRes, err := eval.EvalFunc(prog, "map_flow", nil, nil)
		if err != nil {
			t.Fatalf("map_flow failed: %v", err)
		}
		keys := mRes.Value.Elems[0]
		overflowErr := mRes.Value.Elems[1].BoolVal
		if len(keys.Elems) != 2 || keys.Elems[0].StrVal != "a" || keys.Elems[1].StrVal != "z" || !overflowErr {
			t.Fatalf("want keys=[a,z] overflowErr=true, got keys=%v err=%v", keys, overflowErr)
		}

		pqRes, err := eval.EvalFunc(prog, "pqueue_fifo_tiebreak", nil, nil)
		if err != nil {
			t.Fatalf("pqueue_fifo_tiebreak failed: %v", err)
		}
		got := []string{pqRes.Value.Elems[0].Inner.StrVal, pqRes.Value.Elems[1].Inner.StrVal, pqRes.Value.Elems[2].Inner.StrVal}
		if got[0] != "urgent" || got[1] != "first" || got[2] != "second" {
			t.Fatalf("want [urgent, first, second], got %v", got)
		}
	})

	t.Run("arena_recursive_adt_and_result_propagate", func(t *testing.T) {
		prog := ir.NewProgram("arena_ast")
		astT := ir.TChoice("Ast",
			ir.VariantDecl{Name: "Lit", Tag: 1, Fields: []ir.FieldDecl{{Name: "v", Type: ir.TInt64()}}, Span: sp},
			ir.VariantDecl{Name: "Add", Tag: 2, Fields: []ir.FieldDecl{
				{Name: "l", Type: ir.TRef("ast", ir.TNamed("Ast"))},
				{Name: "r", Type: ir.TRef("ast", ir.TNamed("Ast"))},
			}, Span: sp},
		)
		arenaT := ir.TArena("ast", ir.TNamed("Ast"), 4)
		refT := ir.TRef("ast", ir.TNamed("Ast"))
		allocRet := ir.TResult(ir.TTuple(arenaT, refT), ir.TUtf8(0, 32))
		prog.Types = []ir.TypeDecl{{Name: "Ast", Export: true, Body: astT, Span: sp}}
		prog.Functions = []ir.FuncDecl{{
			Name: "build_and_read", Export: true,
			Return: ir.TResult(ir.TInt64(), ir.TUtf8(0, 32)),
			Body: &ir.Expr{
				Kind: ir.ExprBlock,
				Stmts: []*ir.Stmt{
					{Kind: ir.StmtLet, Name: "a0", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaNew, Capacity: 4, Type: arenaT, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "t1", Value: &ir.Expr{
						Kind: ir.ExprPropagate,
						Value: &ir.Expr{
							Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaAlloc,
							Target: ir.EVar("a0", arenaT, sp),
							Args:   []*ir.Expr{{Kind: ir.ExprChoice, TypeName: "Ast", Variant: "Lit", Args: []*ir.Expr{ir.EInt(42, ir.TInt64(), sp)}, Type: ir.TNamed("Ast"), Span: sp}},
							Type:   allocRet, Span: sp,
						},
						Span: sp,
					}, Span: sp},
					{Kind: ir.StmtLet, Name: "a1", Value: &ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("t1", ir.TTuple(arenaT, refT), sp), Index: 0, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "r1", Value: &ir.Expr{Kind: ir.ExprTupleIndex, Target: ir.EVar("t1", ir.TTuple(arenaT, refT), sp), Index: 1, Span: sp}, Span: sp},
					{Kind: ir.StmtLet, Name: "got", Value: &ir.Expr{Kind: ir.ExprCollectionOp, CollOp: ir.CollArenaGet, Target: ir.EVar("a1", arenaT, sp), Args: []*ir.Expr{ir.EVar("r1", refT, sp)}, Span: sp}, Span: sp},
				},
				Body: &ir.Expr{
					Kind:   ir.ExprMatch,
					Target: ir.EVar("got", ir.TOption(ir.TNamed("Ast")), sp),
					Arms: []ir.MatchArm{
						{
							Pattern: &ir.Pattern{Kind: ir.PatSome, Sub: []*ir.Pattern{{Kind: ir.PatChoice, Name: "Lit", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "n"}}}}},
							Body:    &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EVar("n", ir.TInt64(), sp), Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 32)), Span: sp},
						},
						{
							Pattern: &ir.Pattern{Kind: ir.PatWildcard},
							Body:    &ir.Expr{Kind: ir.ExprResultErr, Value: ir.EStr("miss", 32, sp), Type: ir.TResult(ir.TInt64(), ir.TUtf8(0, 32)), Span: sp},
						},
					},
					Span: sp,
				},
				Span: sp,
			},
			Span: sp,
		}}

		res, err := eval.EvalFunc(prog, "build_and_read", nil, nil)
		if err != nil {
			t.Fatalf("build_and_read failed: %v", err)
		}
		if !res.Value.IsOk || res.Value.Inner.IntVal != 42 {
			t.Fatalf("want Ok(42), got %v", res.Value)
		}
	})
}

func TestP1PortableDataUnicodeRegexJSONTimeAndBudgets(t *testing.T) {
	sp := testSpan("data.fari", 1, 1)

	t.Run("unicode_byte_vs_scalar_and_utf8_boundary", func(t *testing.T) {
		prog := ir.NewProgram("unicode_ops")
		sT := ir.TUtf8(0, 64)
		prog.Functions = []ir.FuncDecl{
			{
				Name: "lengths", Export: true,
				Params: []ir.ParamDecl{{Name: "s", Type: sT, Span: sp}},
				Return: ir.TTuple(ir.TUInt64(), ir.TUInt64(), ir.TUtf8(0, 64)),
				Body: &ir.Expr{
					Kind: ir.ExprTuple,
					Args: []*ir.Expr{
						{Kind: ir.ExprStringOp, StringOp: ir.StrByteLen, Target: ir.EVar("s", sT, sp), Span: sp},
						{Kind: ir.ExprStringOp, StringOp: ir.StrScalarLen, Target: ir.EVar("s", sT, sp), Span: sp},
						{Kind: ir.ExprStringOp, StringOp: ir.StrScalarSlice, Target: ir.EVar("s", sT, sp), Args: []*ir.Expr{ir.EUInt(1, ir.TUInt64(), sp), ir.EUInt(3, ir.TUInt64(), sp)}, Type: sT, Span: sp},
					},
					Span: sp,
				},
				Span: sp,
			},
			{
				Name: "mid_rune_slice", Export: true,
				Params: []ir.ParamDecl{{Name: "s", Type: sT, Span: sp}},
				Return: ir.TResult(sT, ir.TUtf8(0, 64)),
				Body: &ir.Expr{
					Kind: ir.ExprStringOp, StringOp: ir.StrByteSlice,
					Target: ir.EVar("s", sT, sp),
					Args:   []*ir.Expr{ir.EUInt(0, ir.TUInt64(), sp), ir.EUInt(1, ir.TUInt64(), sp)},
					Type:   ir.TResult(sT, ir.TUtf8(0, 64)),
					Span:   sp,
				},
				Span: sp,
			},
		}
		// "é🚀a": 'é' (2 bytes), '🚀' (4 bytes), 'a' (1 byte) = 7 bytes, 3 scalars.
		res, err := eval.EvalFunc(prog, "lengths", []eval.Value{eval.StringVal("é🚀a")}, nil)
		if err != nil {
			t.Fatalf("lengths failed: %v", err)
		}
		if res.Value.Elems[0].UintVal != 7 || res.Value.Elems[1].UintVal != 3 || res.Value.Elems[2].StrVal != "🚀a" {
			t.Fatalf("want (7, 3, \"🚀a\"), got %v", res.Value)
		}
		// Byte slice [0:1] splits 'é' (2 bytes) -> invalid UTF-8 -> Result::Err!
		midRes, err := eval.EvalFunc(prog, "mid_rune_slice", []eval.Value{eval.StringVal("é🚀")}, nil)
		if err != nil || midRes.Value.IsOk {
			t.Fatalf("expected Result::Err on mid-rune byte_slice, got %v err=%v", midRes.Value, err)
		}
	})

	t.Run("bounded_regex_capture_replace_and_input_bound", func(t *testing.T) {
		prog := ir.NewProgram("regex_ops")
		sT := ir.TUtf8(0, 64)
		prog.Functions = []ir.FuncDecl{
			{
				Name: "cap_kv", Export: true,
				Params: []ir.ParamDecl{{Name: "s", Type: sT, Span: sp}},
				Return: ir.TResult(ir.TOption(ir.TSeq(sT, 0, 3)), ir.TUtf8(0, 64)),
				Body: &ir.Expr{
					Kind:          ir.ExprRegexOp,
					RegexOp:       ir.RegexCapture,
					Pattern:       `^([a-z]+)=([0-9]+)$`,
					MaxInputBytes: 16,
					MaxSteps:      32,
					Target:        ir.EVar("s", sT, sp),
					Type:          ir.TResult(ir.TOption(ir.TSeq(sT, 0, 3)), ir.TUtf8(0, 64)),
					Span:          sp,
				},
				Span: sp,
			},
		}
		okRes, err := eval.EvalFunc(prog, "cap_kv", []eval.Value{eval.StringVal("cpu=42")}, nil)
		if err != nil || !okRes.Value.IsOk || !okRes.Value.Inner.IsSome {
			t.Fatalf("want Ok(Some([cpu=42,cpu,42])), got %v err=%v", okRes.Value, err)
		}
		grps := okRes.Value.Inner.Inner.Elems
		if len(grps) != 3 || grps[1].StrVal != "cpu" || grps[2].StrVal != "42" {
			t.Fatalf("unexpected capture groups: %v", grps)
		}
		// Exceeding MaxInputBytes (16) -> Result::Err cleanly!
		tooBig, err := eval.EvalFunc(prog, "cap_kv", []eval.Value{eval.StringVal("verylongkeyname=123456")}, nil)
		if err != nil || tooBig.Value.IsOk {
			t.Fatalf("expected Result::Err on regex MaxInputBytes overflow, got %v err=%v", tooBig.Value, err)
		}
	})

	t.Run("typed_json_missing_vs_null_vs_value_and_decode", func(t *testing.T) {
		prog := ir.NewProgram("json_ops")
		sT := ir.TUtf8(0, 256)
		jvT := ir.TJsonValue(8, 64)
		presT := ir.TJsonPresence(ir.TInt64())
		recT := ir.TRecord("",
			ir.FieldDecl{Name: "id", Type: ir.TUtf8(1, 32)},
			ir.FieldDecl{Name: "limit", Type: presT, JsonName: "max_limit"},
		)
		prog.Types = []ir.TypeDecl{{Name: "Patch", Export: true, Body: recT, Span: sp}}
		prog.Functions = []ir.FuncDecl{
			{
				Name: "classify_limit", Export: true,
				Params: []ir.ParamDecl{{Name: "raw", Type: sT, Span: sp}},
				Return: ir.TResult(ir.TUtf8(0, 32), ir.TUtf8(0, 64)),
				Body: &ir.Expr{
					Kind: ir.ExprBlock,
					Stmts: []*ir.Stmt{
						{Kind: ir.StmtLet, Name: "p", Value: &ir.Expr{
							Kind: ir.ExprPropagate,
							Value: &ir.Expr{
								Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
								Target: ir.EVar("raw", sT, sp),
								Type:   ir.TResult(ir.TNamed("Patch"), ir.TUtf8(0, 64)),
								Span:   sp,
							},
							Span: sp,
						}, Span: sp},
					},
					Body: &ir.Expr{
						Kind: ir.ExprMatch,
						Target: &ir.Expr{
							Kind: ir.ExprField, Target: ir.EVar("p", ir.TNamed("Patch"), sp), Field: "limit", Type: presT, Span: sp,
						},
						Arms: []ir.MatchArm{
							{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonMissing}, Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EStr("missing", 32, sp), Type: ir.TResult(ir.TUtf8(0, 32), ir.TUtf8(0, 64)), Span: sp}},
							{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, JsonState: ir.JsonNull}, Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EStr("null", 32, sp), Type: ir.TResult(ir.TUtf8(0, 32), ir.TUtf8(0, 64)), Span: sp}},
							{Pattern: &ir.Pattern{Kind: ir.PatJsonPresence, Name: "value", Sub: []*ir.Pattern{{Kind: ir.PatVar, Name: "v"}}}, Body: &ir.Expr{Kind: ir.ExprResultOk, Value: ir.EStr("value", 32, sp), Type: ir.TResult(ir.TUtf8(0, 32), ir.TUtf8(0, 64)), Span: sp}},
						},
						Span: sp,
					},
					Span: sp,
				},
				Span: sp,
			},
			{
				Name: "decode_bounded_jv", Export: true,
				Params: []ir.ParamDecl{{Name: "raw", Type: sT, Span: sp}},
				Return: ir.TResult(jvT, ir.TUtf8(0, 64)),
				Body: &ir.Expr{
					Kind: ir.ExprJsonOp, JsonOp: ir.JsonDecode,
					Target: ir.EVar("raw", sT, sp),
					Type:   ir.TResult(jvT, ir.TUtf8(0, 64)),
					Span:   sp,
				},
				Span: sp,
			},
		}

		for _, tc := range []struct {
			raw  string
			want string
		}{
			{`{"id":"j1"}`, "missing"},
			{`{"id":"j1","max_limit":null}`, "null"},
			{`{"id":"j1","max_limit":10}`, "value"},
		} {
			r, err := eval.EvalFunc(prog, "classify_limit", []eval.Value{eval.StringVal(tc.raw)}, nil)
			if err != nil || !r.Value.IsOk || r.Value.Inner.StrVal != tc.want {
				t.Fatalf("input %s: want Ok(%s), got %v err=%v", tc.raw, tc.want, r.Value, err)
			}
		}
		// Trailing garbage JSON rejected cleanly with Result::Err!
		trRes, err := eval.EvalFunc(prog, "decode_bounded_jv", []eval.Value{eval.StringVal(`{"a":1} trailing`)}, nil)
		if err != nil || trRes.Value.IsOk {
			t.Fatalf("expected Result::Err on trailing JSON garbage, got %v err=%v", trRes.Value, err)
		}
		// Depth > 8 rejected cleanly!
		deepRes, err := eval.EvalFunc(prog, "decode_bounded_jv", []eval.Value{eval.StringVal(`[[[[[[[[[1]]]]]]]]]`)}, nil)
		if err != nil || deepRes.Value.IsOk {
			t.Fatalf("expected Result::Err on depth>8 JSON, got %v err=%v", deepRes.Value, err)
		}
	})

	t.Run("time_ops_and_budget_enforcement", func(t *testing.T) {
		prog := ir.NewProgram("time_budget")
		prog.Functions = []ir.FuncDecl{
			{
				Name: "deadline_diff", Export: true,
				Params: []ir.ParamDecl{
					{Name: "t0", Type: ir.TTimestamp(ir.TimeMS), Span: sp},
					{Name: "d", Type: ir.TDuration(ir.TimeS), Span: sp},
				},
				Return: ir.TTimestamp(ir.TimeMS),
				Body: &ir.Expr{
					Kind:   ir.ExprTimeOp,
					TimeOp: ir.TimeAdd,
					Args: []*ir.Expr{
						ir.EVar("t0", ir.TTimestamp(ir.TimeMS), sp),
						{Kind: ir.ExprTimeOp, TimeOp: ir.DurationToUnit, Target: ir.EVar("d", ir.TDuration(ir.TimeS), sp), TimeUnit: ir.TimeMS, Type: ir.TDuration(ir.TimeMS), Span: sp},
					},
					Span: sp,
				},
				Span: sp,
			},
			{
				Name:    "bounded_repeat",
				Export:  true,
				MaxWork: 25,
				Return:  ir.TInt64(),
				Body: &ir.Expr{
					Kind:     ir.ExprRepeat,
					MaxIters: 100,
					Inits:    []ir.LetBinding{{Name: "i", Type: ir.TInt64(), Value: ir.EInt(0, ir.TInt64(), sp), Span: sp}},
					Body: &ir.Expr{
						Kind: ir.ExprBlock,
						Stmts: []*ir.Stmt{
							{
								Kind: ir.StmtIf,
								Cond: ir.EBinary(ir.OpGe, ir.EVar("i", ir.TInt64(), sp), ir.EInt(50, ir.TInt64(), sp), ir.TBool(), sp),
								Then: []*ir.Stmt{
									{Kind: ir.StmtExpr, Expr: &ir.Expr{Kind: ir.ExprBreak, Value: ir.EVar("i", ir.TInt64(), sp), Span: sp}, Span: sp},
								},
								Span: sp,
							},
						},
						Body: &ir.Expr{Kind: ir.ExprContinue, Args: []*ir.Expr{ir.EBinary(ir.OpAdd, ir.EVar("i", ir.TInt64(), sp), ir.EInt(1, ir.TInt64(), sp), ir.TInt64(), sp)}, Span: sp},
						Span: sp,
					},
					Type: ir.TInt64(),
					Span: sp,
				},
				Span: sp,
			},
		}
		tr, err := eval.EvalFunc(prog, "deadline_diff", []eval.Value{eval.TimestampVal(1000, ir.TimeMS), eval.DurationVal(5, ir.TimeS)}, nil)
		if err != nil || tr.Value.IntVal != 6000 {
			t.Fatalf("want Timestamp(6000ms), got %v err=%v", tr.Value, err)
		}
		// MaxWork=25 stops the 50-iter loop cleanly with ErrWorkExceeded!
		_, err = eval.EvalFunc(prog, "bounded_repeat", nil, nil)
		if code, ok := eval.ErrCodeOf(err); !ok || code != eval.ErrWorkExceeded {
			t.Fatalf("want ErrWorkExceeded, got %v (%v)", code, err)
		}
		// Tight step budget also stops with ErrBudgetExceeded!
		tight := eval.DefaultLimits()
		tight.MaxSteps = 5
		_, err = eval.EvalFunc(prog, "deadline_diff", []eval.Value{eval.TimestampVal(1000, ir.TimeMS), eval.DurationVal(5, ir.TimeS)}, &eval.EvalOptions{Limits: &tight})
		if code, ok := eval.ErrCodeOf(err); !ok || code != eval.ErrBudgetExceeded {
			t.Fatalf("want ErrBudgetExceeded, got %v (%v)", code, err)
		}
	})
}
