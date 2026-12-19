package fari4

import (
	"encoding/json"
	"math"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const tableSource = `fari 4
choice Status
    Active
    Blocked
    Accepted
    Other
end

choice Bucket
    Running
    Stuck
    Ok
    Pending
end

refrain base(s: Status) -> Bucket ! {}
    return match s
        Active   -> Running
        Blocked  -> Stuck
        Accepted -> Ok
        Other    -> Pending
    end
end

export decision bucket(s: Status, attention: Bool) -> Bucket ! {}
    return match s | attention
        Accepted | _     -> Ok
        _        | true  -> Stuck
        _        | false -> base(s)
    end
end

export refrain tone(b: Bucket) -> Ascii<1,16> ! {}
    return match b
        Running -> "tone-info"
        Stuck   -> "tone-warn"
        Ok      -> "tone-ok"
        Pending -> "tone-muted"
    end
end

export refrain hot(b: Bucket) -> Bool ! {}
    return match b
        Running -> true
        Stuck   -> true
        Ok      -> false
        Pending -> false
    end
end
`

func TestCompileTables(t *testing.T) {
	out, err := CompileTables([]byte(tableSource))
	if err != nil {
		t.Fatal(err)
	}
	var got tableFile
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	if got.ABI != TableABI || len(got.SourceSHA256) != 64 || len(got.Tables) != 3 {
		t.Fatalf("unexpected header: %+v", got)
	}
	bucket := got.Tables[0]
	if bucket.Name != "bucket" || bucket.Result != "Bucket" || len(bucket.Inputs) != 2 {
		t.Fatalf("unexpected table: %+v", bucket)
	}
	if strings.Join(bucket.Inputs[0].Values, ",") != "Active,Blocked,Accepted,Other" || bucket.Inputs[0].Type != "Status" {
		t.Fatalf("unexpected first input: %+v", bucket.Inputs[0])
	}
	if strings.Join(bucket.Inputs[1].Values, ",") != "false,true" || bucket.Inputs[1].Type != "Bool" {
		t.Fatalf("unexpected second input: %+v", bucket.Inputs[1])
	}
	// Row-major: status varies slowest, attention fastest, false before true.
	if rows := strings.Join(bucket.Rows, ","); rows != "Running,Stuck,Stuck,Stuck,Ok,Ok,Pending,Stuck" {
		t.Fatalf("bucket rows = %s", rows)
	}
	if rows := strings.Join(got.Tables[1].Rows, ","); got.Tables[1].Name != "tone" || rows != "tone-info,tone-warn,tone-ok,tone-muted" {
		t.Fatalf("tone rows = %s", rows)
	}
	if rows := strings.Join(got.Tables[2].Rows, ","); got.Tables[2].Name != "hot" || got.Tables[2].Result != "Bool" || rows != "true,true,false,false" {
		t.Fatalf("hot rows = %s", rows)
	}
	again, err := CompileTables([]byte(tableSource))
	if err != nil || string(again) != string(out) {
		t.Fatal("nondeterministic table output", err)
	}
	if !strings.HasSuffix(string(out), "}\n") || strings.Contains(string(out), "\\u003c") {
		t.Fatalf("unexpected JSON spelling:\n%s", out)
	}
}

func TestCompileTablesRejects(t *testing.T) {
	head := "fari 4\nchoice Bit\n    Zero\n    One\nend\n"
	for name, src := range map[string]string{
		"no export": head + "refrain flip(b: Bit) -> Bit ! {}\n    return match b\n        Zero -> One\n        One -> Zero\n    end\nend\n",
		"payload input": "fari 4\nchoice Status\n    Ready\n    Blocked(reason: Ascii<1,8>)\nend\n" +
			"export refrain ok(s: Status) -> Bool ! {}\n    return match s\n        Ready -> true\n        Blocked(_) -> false\n    end\nend\n",
		"number input":  "fari 4\nexport refrain same(n: Range<0,9>) -> Range<0,9> ! {}\n    return n\nend\n",
		"generic":       head + "export refrain keep<T: Data>(x: T, b: Bit) -> T ! {}\n    return x\nend\n",
		"option result": head + "export refrain maybe(b: Bit) -> Option<Bit> ! {}\n    return match b\n        Zero -> None\n        One -> Some(One)\n    end\nend\n",
		"not fari 4":    "fari 2\n",
		"stylesheet":    "fari 4\nexport stylesheet x\nrule \".x\"\n color = \"red\"\nend\nend\n",
	} {
		if out, err := CompileTables([]byte(src)); err == nil {
			t.Errorf("%s: accepted\n%s", name, out)
		}
	}
	// Thirteen Boolean inputs would need 8192 rows; nine exceed the input limit.
	var args []string
	for i := 0; i < 9; i++ {
		args = append(args, string(rune('a'+i))+": Bool")
	}
	wide := "fari 4\nexport refrain wide(" + strings.Join(args, ", ") + ") -> Bool ! {}\n    return a\nend\n"
	if _, err := CompileTables([]byte(wide)); err == nil || !strings.Contains(err.Error(), "inputs") {
		t.Errorf("accepted nine inputs: %v", err)
	}
	// Seven 4-variant inputs = 16,384 rows (> maxTableRows 4096).
	fourVal := "fari 4\nchoice Quad\n    A\n    B\n    C\n    D\nend\n" +
		"export refrain too_many_rows(q0: Quad, q1: Quad, q2: Quad, q3: Quad, q4: Quad, q5: Quad, q6: Quad) -> Bool ! {}\n" +
		"    return match q0\n        A -> true\n        _ -> false\n    end\nend\n"
	if _, err := CompileTables([]byte(fourVal)); err == nil || !strings.Contains(err.Error(), "more than 4096 rows") {
		t.Errorf("expected ErrLimit > 4096 rows, got: %v", err)
	}
}

func TestMulTableRowsOverflowSafety(t *testing.T) {
	if got, ok := mulTableRows(64, 64, maxTableRows); !ok || got != 4096 {
		t.Fatalf("64*64 = (%d, %v), want (4096, true)", got, ok)
	}
	if _, ok := mulTableRows(64, 65, maxTableRows); ok {
		t.Fatal("64*65 exceeded maxTableRows yet succeeded")
	}
	// Values whose modular uint/int product would wrap small/zero must fail safely.
	if got, ok := mulTableRows(1<<32, 1<<32, math.MaxInt); ok {
		t.Fatalf("2^32 * 2^32 wrapped to (%d, %v)", got, ok)
	}
	if got, ok := mulTableRows(math.MaxInt/2+1, 2, math.MaxInt); ok {
		t.Fatalf("MaxInt/2+1 * 2 overflowed to (%d, %v)", got, ok)
	}
	if _, ok := mulTableRows(-1, 2, maxTableRows); ok {
		t.Fatal("negative factor should be rejected")
	}
}

func TestCompileRefrainSwitchDAGAndEvalParity(t *testing.T) {
	mod, err := CheckWithProfile([]byte(tableSource), "table.fari", spec.DefaultProfile())
	if err != nil {
		t.Fatal(err)
	}
	dag, res, err := CompileRefrainSwitchDAG(mod, "bucket")
	if err != nil {
		t.Fatalf("CompileRefrainSwitchDAG(bucket): %v", err)
	}
	if !res.Exhaustive || dag == nil {
		t.Fatalf("expected exhaustive SwitchDAG for bucket, got res=%+v dag=%v", res, dag)
	}
	if dag.Nodes[dag.Root].Kind != bounds.SwitchNodeCtor && dag.Nodes[dag.Root].Kind != bounds.SwitchNodeBool {
		t.Fatalf("unexpected SwitchDAG root kind: %s", dag.Nodes[dag.Root].Kind)
	}

	// Verify open UInt match lowers cleanly via CompileRefrainSwitchDAG and evaluates accurately.
	uintSrc := `fari 4
export decision tier(n: UInt) -> Bool ! {}
    return match n
        0     -> true
        1..5  -> false
        _     -> true
    end
end
`
	uMod, err := CheckWithProfile([]byte(uintSrc), "uint.fari", spec.DefaultProfile())
	if err != nil {
		t.Fatal(err)
	}
	uDAG, uRes, err := CompileRefrainSwitchDAG(uMod, "tier")
	if err != nil || !uRes.Exhaustive {
		t.Fatalf("CompileRefrainSwitchDAG(tier): err=%v res=%+v", err, uRes)
	}
	for _, tc := range []struct {
		v   uint64
		arm int
	}{
		{0, 0},
		{1, 1},
		{5, 1},
		{6, 2},
		{math.MaxUint64, 2},
	} {
		arm, ok := EvalSwitchDAG(uDAG, interp.UintVal(tc.v))
		if !ok || arm != tc.arm {
			t.Fatalf("EvalSwitchDAG(tier, %d) = (%d, %v), want (%d, true)", tc.v, arm, ok, tc.arm)
		}
	}

	// Verify swapped scrutinee column order in CompileTables matches SwitchDAG & interp parity.
	swappedSrc := `fari 4
choice Bit
    Zero
    One
end
export decision swapped(a: Bit, b: Bool) -> Bool ! {}
    return match b | a
        true  | _    -> true
        false | Zero -> false
        false | One  -> true
    end
end
`
	out, err := CompileTables([]byte(swappedSrc))
	if err != nil {
		t.Fatalf("CompileTables(swapped): %v", err)
	}
	var got tableFile
	if err := json.Unmarshal(out, &got); err != nil {
		t.Fatal(err)
	}
	// Row-major: a varies slowest (Zero, One), b varies fastest (false, true):
	// (Zero,false)->false, (Zero,true)->true, (One,false)->true, (One,true)->true.
	if rows := strings.Join(got.Tables[0].Rows, ","); rows != "false,true,true,true" {
		t.Fatalf("swapped rows = %s, want false,true,true,true", rows)
	}
}

func TestCompileRefrainSwitchDAGAndEvalTuples(t *testing.T) {
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	pairTy := &spec.TTuple{Elems: []spec.Type{boolTy, boolTy}}
	optPairTy := &spec.TOption{Elem: pairTy}

	bLit := func(v bool) spec.Pattern { return &spec.LitPat{Expr: &spec.BoolLitExpr{Value: v}} }
	tup := func(ps ...spec.Pattern) spec.Pattern { return &spec.TuplePat{Elems: ps} }
	ctor := func(name string, args ...spec.Pattern) spec.Pattern { return &spec.CtorPat{Name: name, Args: args} }
	wild := &spec.WildPat{}
	retB := func(v bool) spec.ExprIR { return &spec.IRConst{Kind: spec.ConstBool, Bool: v, Type: boolTy} }

	mod := &spec.ModuleIR{
		Module:  "tup_eval",
		Profile: spec.DefaultProfile(),
		Refrains: []spec.RefrainIR{
			{
				Name:       "pair_or",
				Export:     true,
				IsDecision: true,
				Args:       []spec.ParamIR{{Name: "p", Type: pairTy}},
				Ret:        boolTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "p", Type: pairTy}},
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{tup(bLit(true), wild)}, Body: retB(true)},
						{Patterns: []spec.Pattern{tup(bLit(false), bLit(true))}, Body: retB(true)},
						{Patterns: []spec.Pattern{tup(bLit(false), bLit(false))}, Body: retB(false)},
					},
					Type: boolTy,
				},
			},
			{
				Name:       "opt_pair_or",
				Export:     true,
				IsDecision: true,
				Args:       []spec.ParamIR{{Name: "op", Type: optPairTy}},
				Ret:        boolTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "op", Type: optPairTy}},
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{ctor("None")}, Body: retB(false)},
						{Patterns: []spec.Pattern{ctor("Some", tup(bLit(true), wild))}, Body: retB(true)},
						{Patterns: []spec.Pattern{ctor("Some", tup(bLit(false), bLit(true)))}, Body: retB(true)},
						{Patterns: []spec.Pattern{ctor("Some", tup(bLit(false), bLit(false)))}, Body: retB(false)},
					},
					Type: boolTy,
				},
			},
		},
	}

	pairDAG, pairCov, err := CompileRefrainSwitchDAG(mod, "pair_or")
	if err != nil || !pairCov.Exhaustive {
		t.Fatalf("CompileRefrainSwitchDAG(pair_or) failed: err=%v cov=%+v", err, pairCov)
	}
	for _, tc := range []struct {
		a, b bool
		arm  int
	}{
		{true, false, 0},
		{true, true, 0},
		{false, true, 1},
		{false, false, 2},
	} {
		arm, ok := EvalSwitchDAG(pairDAG, interp.TupleVal(interp.BoolVal(tc.a), interp.BoolVal(tc.b)))
		if !ok || arm != tc.arm {
			t.Fatalf("EvalSwitchDAG(pair_or, (%v,%v)) = (%d,%v), want (%d,true)", tc.a, tc.b, arm, ok, tc.arm)
		}
	}

	optDAG, optCov, err := CompileRefrainSwitchDAG(mod, "opt_pair_or")
	if err != nil || !optCov.Exhaustive {
		t.Fatalf("CompileRefrainSwitchDAG(opt_pair_or) failed: err=%v cov=%+v", err, optCov)
	}
	optID := spec.NominalID{Name: "Option"}
	optCases := []struct {
		val interp.Value
		arm int
	}{
		{interp.CtorVal(optID, "None", 0), 0},
		{interp.CtorVal(optID, "Some", 1, interp.TupleVal(interp.BoolVal(true), interp.BoolVal(false))), 1},
		{interp.CtorVal(optID, "Some", 1, interp.TupleVal(interp.BoolVal(true), interp.BoolVal(true))), 1},
		{interp.CtorVal(optID, "Some", 1, interp.TupleVal(interp.BoolVal(false), interp.BoolVal(true))), 2},
		{interp.CtorVal(optID, "Some", 1, interp.TupleVal(interp.BoolVal(false), interp.BoolVal(false))), 3},
	}
	for i, tc := range optCases {
		arm, ok := EvalSwitchDAG(optDAG, tc.val)
		if !ok || arm != tc.arm {
			t.Fatalf("EvalSwitchDAG(opt_pair_or, case %d) = (%d,%v), want (%d,true)", i, arm, ok, tc.arm)
		}
	}
}
