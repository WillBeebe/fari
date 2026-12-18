package codegen

import (
	"bytes"
	"go/token"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestIdentSanitization(t *testing.T) {
	vCases := []struct {
		name string
		idx  int
		want string
	}{
		{"", 0, "f0"},
		{"_", 1, "f1"},
		{"_0", 0, "f0"},
		{"_1", 1, "f1"},
		{"_12", 2, "f2"},
		{"reason", 0, "reason"},
		{"_foo", 0, "_foo"},
	}
	for _, tc := range vCases {
		if got := variantFieldName(spec.FieldIR{Name: tc.name}, tc.idx); got != tc.want {
			t.Errorf("variantFieldName(%q, %d) = %q, want %q", tc.name, tc.idx, got, tc.want)
		}
	}

	lowInputs := []string{
		"", "_", "__", "_0", "_1", "0", "0abc", "_0_a", "_foo",
		"read_only", "type", "defer", "$ret", "TaskId", "a-b",
	}
	for _, in := range lowInputs {
		got := lowerIdent(in)
		if !token.IsIdentifier(got) || token.Lookup(got) != token.IDENT {
			t.Errorf("lowerIdent(%q) = %q is not a valid Go identifier", in, got)
		}
	}
	if got := lowerIdent("_0"); got != "f0" {
		t.Errorf("lowerIdent(\"_0\") = %q, want \"f0\"", got)
	}
	if got := lowerIdent("_foo"); got != "foo" {
		t.Errorf("lowerIdent(\"_foo\") = %q, want \"foo\"", got)
	}

	expInputs := []string{
		"", "_", "__", "_0", "_1", "0", "0abc", "_0_a", "_foo",
		"read_only", "type", "defer", "$ret", "TaskId", "a-b",
	}
	for _, in := range expInputs {
		got := exportIdent(in)
		if !token.IsIdentifier(got) || token.Lookup(got) != token.IDENT || !token.IsExported(got) {
			t.Errorf("exportIdent(%q) = %q is not a valid exported Go identifier", in, got)
		}
	}
	if got := exportIdent("_0"); got != "F0" {
		t.Errorf("exportIdent(\"_0\") = %q, want \"F0\"", got)
	}
}

func TestEmitGoLibraryGenericsGADTAndOpaqueEq(t *testing.T) {
	// Module with non-Eq opaque Bytes must NOT import "bytes" or emit Equal.
	secretMod := &spec.ModuleIR{
		Module: "secret_only",
		Types: []spec.TypeDefIR{
			{
				Export:  true,
				Opaque:  true,
				ID:      spec.NominalID{Name: "Secret"},
				Body:    &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(8), High: spec.NatConst(8)},
				Derives: map[spec.PredicateKind]bool{spec.PredData: true},
			},
		},
	}
	secretSrc, diag := EmitGoLibrary(secretMod, LibraryOptions{Package: "secretonly"})
	if diag != nil {
		t.Fatalf("EmitGoLibrary(secret_only): %v", diag)
	}
	if strings.Contains(string(secretSrc), `"bytes"`) || strings.Contains(string(secretSrc), "Equal(") {
		t.Fatalf("non-Eq opaque Bytes unexpectedly emitted bytes import or Equal:\n%s", secretSrc)
	}
	runGeneratedLibTest(t, "secretonly", secretSrc, `package secretonly
import "testing"
func TestSecret(t *testing.T) {
	s, err := NewSecret([]byte("12345678"))
	if err != nil || !s.IsValid() {
		t.Fatalf("NewSecret: %v", err)
	}
}
`)

	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	uintTy := spec.NewUInt()
	asciiTy := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(1), High: spec.NatConst(192)}
	raw16Ty := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(16), High: spec.NatConst(16)}
	rawFlexTy := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(16)}
	taskIdTy := &spec.TNominal{ID: spec.NominalID{Name: "TaskId"}, Opaque: true, Derives: map[spec.PredicateKind]bool{spec.PredData: true, spec.PredEq: true}}
	flexIdTy := &spec.TNominal{ID: spec.NominalID{Name: "FlexId"}, Opaque: true, Derives: map[spec.PredicateKind]bool{spec.PredData: true, spec.PredEq: true}}
	statusTy := &spec.TNominal{ID: spec.NominalID{Name: "Status"}}
	taskTy := &spec.TNominal{ID: spec.NominalID{Name: "Task"}}
	tVar := &spec.TVar{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}
	reqTTy := &spec.TNominal{
		ID:   spec.NominalID{Name: "Request"},
		Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: tVar}},
	}
	openRowTy := &spec.TRecord{
		Fields: []spec.RowField{{Name: "id", Type: taskIdTy}},
		Tail:   "R",
	}
	countRowTy := &spec.TRecord{
		Fields: []spec.RowField{{Name: "count", Type: uintTy}},
		Tail:   "R",
	}
	closedAnonTy := &spec.TRecord{
		Fields: []spec.RowField{{Name: "count", Type: uintTy}, {Name: "id", Type: taskIdTy}},
	}

	mod := &spec.ModuleIR{
		Module: "requests_test",
		Types: []spec.TypeDefIR{
			{
				Export:  true,
				Opaque:  true,
				ID:      taskIdTy.ID,
				Body:    raw16Ty,
				Derives: map[spec.PredicateKind]bool{spec.PredData: true, spec.PredEq: true},
			},
			{
				Export:  true,
				Opaque:  true,
				ID:      flexIdTy.ID,
				Body:    rawFlexTy,
				Derives: map[spec.PredicateKind]bool{spec.PredData: true, spec.PredEq: true},
			},
		},
		Choices: []spec.ChoiceDefIR{
			{
				Export: true,
				ID:     statusTy.ID,
				Variants: []spec.VariantIR{
					{Name: "Ready", Tag: 0},
					{Name: "Blocked", Tag: 1, Fields: []spec.FieldIR{{Name: "reason", Type: asciiTy}}},
					{Name: "Done", Tag: 2},
				},
			},
			{
				Export: true,
				ID:     spec.NominalID{Name: "Request"},
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				IsGADT: true,
				Variants: []spec.VariantIR{
					{
						Name:    "StatusOf",
						Tag:     0,
						Fields:  []spec.FieldIR{{Name: "_0", Type: taskIdTy}},
						RetArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: statusTy}},
					},
					{
						Name:    "IsReady",
						Tag:     1,
						Fields:  []spec.FieldIR{{Name: "_0", Type: taskIdTy}},
						RetArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: boolTy}},
					},
				},
			},
		},
		Records: []spec.RecordDefIR{
			{
				Export: true,
				ID:     taskTy.ID,
				Fields: []spec.FieldIR{
					{Name: "id", Type: taskIdTy},
					{Name: "status", Type: statusTy},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			{
				Name: "is_ready",
				Args: []spec.ParamIR{{Name: "status", Type: statusTy}},
				Ret:  boolTy,
				Body: &spec.IRReturn{
					Type: boolTy,
					Value: &spec.IRCase{
						Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "status", Type: statusTy}},
						Type:       boolTy,
						Arms: []spec.IRCaseArm{
							{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Ready"}}, Body: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy}},
							{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Blocked", Args: []spec.Pattern{&spec.WildPat{}}}}, Body: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy}},
							{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Done"}}, Body: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy}},
						},
					},
				},
			},
			{
				Export: true,
				Name:   "not_equal",
				Args:   []spec.ParamIR{{Name: "a", Type: taskIdTy}, {Name: "b", Type: taskIdTy}},
				Ret:    boolTy,
				Body: &spec.IRReturn{
					Type:  boolTy,
					Value: &spec.IRPrim{Op: "!=", Args: []spec.ExprIR{&spec.IRVar{Name: "a", Type: taskIdTy}, &spec.IRVar{Name: "b", Type: taskIdTy}}, Type: boolTy},
				},
			},
			{
				Export: true,
				Name:   "identity_of",
				Params: []spec.Binder{{Name: "R", Kind: spec.Kind{Tag: spec.KindRow}}},
				Args:   []spec.ParamIR{{Name: "row", Type: openRowTy}},
				Ret:    taskIdTy,
				Body: &spec.IRReturn{
					Type:  taskIdTy,
					Value: &spec.IRField{Target: &spec.IRVar{Name: "row", Type: openRowTy}, Field: "id", Type: taskIdTy},
				},
			},
			{
				Export: true,
				Name:   "project_id",
				Args:   []spec.ParamIR{{Name: "task", Type: taskTy}},
				Ret:    taskIdTy,
				Body: &spec.IRReturn{
					Type: taskIdTy,
					Value: &spec.IRApply{
						FnName: "identity_of",
						Args: []spec.ExprIR{
							&spec.IRPrim{Op: "fields", Args: []spec.ExprIR{&spec.IRVar{Name: "task", Type: taskTy}}, Type: &spec.TRecord{Fields: []spec.RowField{{Name: "id", Type: taskIdTy}, {Name: "status", Type: statusTy}}}},
						},
						Type: taskIdTy,
					},
				},
			},
			{
				Export: true,
				Name:   "make_row",
				Args:   []spec.ParamIR{{Name: "id", Type: taskIdTy}},
				Ret:    closedAnonTy,
				Body: &spec.IRReturn{
					Type: closedAnonTy,
					Value: &spec.IRRecord{
						Fields: []spec.IRFieldVal{
							{Name: "id", Value: &spec.IRVar{Name: "id", Type: taskIdTy}},
							{Name: "count", Value: &spec.IRConst{Kind: spec.ConstInt, Uint: 7, Type: uintTy}},
						},
						Type: closedAnonTy,
					},
				},
			},
			{
				Export: true,
				Name:   "read_count",
				Params: []spec.Binder{{Name: "R", Kind: spec.Kind{Tag: spec.KindRow}}},
				Args:   []spec.ParamIR{{Name: "row", Type: countRowTy}},
				Ret:    uintTy,
				Body: &spec.IRReturn{
					Type:  uintTy,
					Value: &spec.IRField{Target: &spec.IRVar{Name: "row", Type: countRowTy}, Field: "count", Type: uintTy},
				},
			},
			{
				Export: true,
				Name:   "id_fn",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				Args:   []spec.ParamIR{{Name: "x", Type: tVar}},
				Ret:    tVar,
				Body:   &spec.IRReturn{Type: tVar, Value: &spec.IRVar{Name: "x", Type: tVar}},
			},
			{
				Export: true,
				Name:   "answer",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				Args:   []spec.ParamIR{{Name: "r", Type: reqTTy}, {Name: "task", Type: taskTy}},
				Ret:    &spec.TOption{Elem: tVar},
				Body: &spec.IRReturn{
					Type: &spec.TOption{Elem: tVar},
					Value: &spec.IRCase{
						Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "r", Type: reqTTy}},
						Type:       &spec.TOption{Elem: tVar},
						Arms: []spec.IRCaseArm{
							{
								Patterns: []spec.Pattern{&spec.CtorPat{Name: "StatusOf", Args: []spec.Pattern{&spec.VarPat{Name: "id"}}}},
								Body: &spec.IRIf{
									Cond: &spec.IRPrim{Op: "==", Args: []spec.ExprIR{&spec.IRVar{Name: "id", Type: taskIdTy}, &spec.IRField{Target: &spec.IRVar{Name: "task", Type: taskTy}, Field: "id", Type: taskIdTy}}, Type: boolTy},
									Then: &spec.IRCtor{Choice: spec.NominalID{Name: "Option"}, Variant: "Some", Args: []spec.ExprIR{&spec.IRField{Target: &spec.IRVar{Name: "task", Type: taskTy}, Field: "status", Type: statusTy}}, Type: &spec.TOption{Elem: statusTy}},
									Else: &spec.IRCtor{Choice: spec.NominalID{Name: "Option"}, Variant: "None", Type: &spec.TOption{Elem: statusTy}},
									Type: &spec.TOption{Elem: statusTy},
								},
							},
							{
								Patterns: []spec.Pattern{&spec.CtorPat{Name: "IsReady", Args: []spec.Pattern{&spec.VarPat{Name: "id"}}}},
								Body: &spec.IRIf{
									Cond: &spec.IRPrim{Op: "==", Args: []spec.ExprIR{&spec.IRVar{Name: "id", Type: taskIdTy}, &spec.IRField{Target: &spec.IRVar{Name: "task", Type: taskTy}, Field: "id", Type: taskIdTy}}, Type: boolTy},
									Then: &spec.IRCtor{Choice: spec.NominalID{Name: "Option"}, Variant: "Some", Args: []spec.ExprIR{&spec.IRApply{FnName: "is_ready", Args: []spec.ExprIR{&spec.IRField{Target: &spec.IRVar{Name: "task", Type: taskTy}, Field: "status", Type: statusTy}}, Type: boolTy}}, Type: &spec.TOption{Elem: boolTy}},
									Else: &spec.IRCtor{Choice: spec.NominalID{Name: "Option"}, Variant: "None", Type: &spec.TOption{Elem: boolTy}},
									Type: &spec.TOption{Elem: boolTy},
								},
							},
						},
					},
				},
			},
		},
	}

	src1, diag := EmitGoLibrary(mod, LibraryOptions{Package: "reqtest"})
	if diag != nil {
		t.Fatalf("EmitGoLibrary: %v", diag)
	}
	src2, diag := EmitGoLibrary(mod, LibraryOptions{Package: "reqtest"})
	if diag != nil || !bytes.Equal(src1, src2) {
		t.Fatalf("non-deterministic output")
	}

	driver := `package reqtest

import "testing"

func TestRequestsGenerated(t *testing.T) {
	idA, err := NewTaskId([]byte("0123456789abcdef"))
	if err != nil {
		t.Fatal(err)
	}
	idB, err := NewTaskId([]byte("fedcba9876543210"))
	if err != nil {
		t.Fatal(err)
	}
	if !idA.Equal(idA) || idA.Equal(idB) {
		t.Fatalf("unexpected TaskId.Equal result")
	}
	if ne, err := NotEqual(idA, idB); err != nil || !ne {
		t.Fatalf("NotEqual(idA, idB) = (%v, %v), want (true, nil)", ne, err)
	}
	emptyFlex, err := NewFlexId(nil)
	if err != nil {
		t.Fatal(err)
	}
	emptyFlex2, err := NewFlexId([]byte{})
	if err != nil {
		t.Fatal(err)
	}
	if (FlexId{}).Equal(emptyFlex) || !emptyFlex.Equal(emptyFlex2) {
		t.Fatalf("FlexId zero-value vs empty equality failed")
	}

	ready, err := NewStatusReady()
	if err != nil {
		t.Fatal(err)
	}
	task, err := NewTask(idA, ready)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := NewRequestStatusOf(TaskId{}); err == nil {
		t.Fatalf("expected error on zero TaskId in NewRequestStatusOf")
	}
	reqStatus, err := NewRequestStatusOf(idA)
	if err != nil {
		t.Fatal(err)
	}
	gotStatus, err := Answer(reqStatus, task)
	if err != nil {
		t.Fatalf("Answer(StatusOf): %v", err)
	}
	if st, ok := gotStatus.Unwrap(); !ok || st.Tag() != StatusTagReady {
		t.Fatalf("Answer(StatusOf) = (%+v, %v), want Ready", st, ok)
	}

	reqReady, err := NewRequestIsReady(idA)
	if err != nil {
		t.Fatal(err)
	}
	gotReady, err := Answer(reqReady, task)
	if err != nil {
		t.Fatalf("Answer(IsReady): %v", err)
	}
	if b, ok := gotReady.Unwrap(); !ok || !b {
		t.Fatalf("Answer(IsReady) = (%v, %v), want (true, true)", b, ok)
	}

	reqMiss, err := NewRequestIsReady(idB)
	if err != nil {
		t.Fatal(err)
	}
	gotMiss, err := Answer(reqMiss, task)
	if err != nil || gotMiss.Tag() != OptionTagNone {
		t.Fatalf("Answer(miss) = (%+v, %v), want None", gotMiss, err)
	}
	if _, err := Answer(Request[bool]{}, task); err == nil {
		t.Fatalf("expected error on zero Request")
	}
	if _, err := Answer(reqReady, Task{}); err == nil {
		t.Fatalf("expected error on zero Task")
	}

	if got, err := IdentityOf(map[string]any{"id": idA, "extra": 42}); err != nil || !got.Equal(idA) {
		t.Fatalf("IdentityOf(valid) = (%+v, %v)", got, err)
	}
	for _, bad := range []map[string]any{nil, {}, {"id": "wrong"}, {"id": TaskId{}}} {
		if _, err := IdentityOf(bad); err == nil {
			t.Fatalf("expected IdentityOf(%#v) to fail", bad)
		}
	}
	if got, err := ProjectId(task); err != nil || !got.Equal(idA) {
		t.Fatalf("ProjectId(task) = (%+v, %v)", got, err)
	}
	row, err := MakeRow(idA)
	if err != nil {
		t.Fatal(err)
	}
	if c, err := ReadCount(row); err != nil || c != 7 {
		t.Fatalf("ReadCount(MakeRow) = (%d, %v), want (7, nil)", c, err)
	}
	if got, err := IdFn(idA); err != nil || !got.Equal(idA) {
		t.Fatalf("IdFn(idA) = (%+v, %v)", got, err)
	}
	if _, err := IdFn(TaskId{}); err == nil {
		t.Fatalf("expected IdFn(TaskId{}) to fail validation")
	}
}
`
	runGeneratedLibTest(t, "reqtest", src1, driver)
}

func TestEmitGoLibraryUserDeclaredGenericRulingAndPhantomChoice(t *testing.T) {
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	lineTy := &spec.TNominal{ID: spec.NominalID{Name: "Line"}, Opaque: true}
	nextStepTy := &spec.TNominal{ID: spec.NominalID{Name: "NextStep"}}
	actionTy := &spec.TNominal{ID: spec.NominalID{Name: "Action"}}
	gVar := &spec.TVar{Name: "G", Kind: spec.Kind{Tag: spec.KindData}}
	wVar := &spec.TVar{Name: "W", Kind: spec.Kind{Tag: spec.KindData}}
	eVar := &spec.TVar{Name: "E", Kind: spec.Kind{Tag: spec.KindData}}
	nextVar := &spec.TVar{Name: "Next", Kind: spec.Kind{Tag: spec.KindData}}
	verdictPoly := &spec.TNominal{
		ID: spec.NominalID{Name: "Verdict"},
		Args: []spec.StaticVal{
			{Kind: spec.Kind{Tag: spec.KindData}, Type: gVar},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: wVar},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: eVar},
		},
	}
	verdictInst := &spec.TNominal{
		ID: spec.NominalID{Name: "Verdict"},
		Args: []spec.StaticVal{
			{Kind: spec.Kind{Tag: spec.KindData}, Type: boolTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
		},
	}
	rulingInst := &spec.TNominal{
		ID: spec.NominalID{Name: "Ruling"},
		Args: []spec.StaticVal{
			{Kind: spec.Kind{Tag: spec.KindData}, Type: boolTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: nextStepTy},
			{Kind: spec.Kind{Tag: spec.KindNat}, Nat: spec.NatConst(2)},
		},
	}
	lineExpr := func(s string) spec.ExprIR {
		return &spec.IRPrim{Op: "line", Args: []spec.ExprIR{&spec.IRConst{Kind: spec.ConstString, Str: s}}, Type: lineTy}
	}
	rulingLit := func(v spec.ExprIR, reason string, rec ...string) spec.ExprIR {
		elems := make([]spec.ExprIR, len(rec))
		for i, r := range rec {
			elems[i] = &spec.IRCtor{Choice: nextStepTy.ID, Variant: r, Type: nextStepTy}
		}
		return &spec.IRRecord{
			Nominal: &rulingInst.ID,
			Fields: []spec.IRFieldVal{
				{Name: "verdict", Value: v},
				{Name: "reason", Value: lineExpr(reason)},
				{Name: "recourse", Value: &spec.IRList{Elems: elems, Type: &spec.TSeq{Elem: nextStepTy, Low: spec.NatConst(uint64(len(elems))), High: spec.NatConst(uint64(len(elems)))}}},
			},
			Type: rulingInst,
		}
	}

	mod := &spec.ModuleIR{
		Module: "ruling_test",
		Types: []spec.TypeDefIR{
			{Export: true, Opaque: true, ID: lineTy.ID, Body: &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(1), High: spec.NatConst(1024)}},
		},
		Choices: []spec.ChoiceDefIR{
			{
				Export: true,
				ID:     spec.NominalID{Name: "Verdict"},
				Params: []spec.Binder{
					{Name: "G", Kind: spec.Kind{Tag: spec.KindData}},
					{Name: "W", Kind: spec.Kind{Tag: spec.KindData}},
					{Name: "E", Kind: spec.Kind{Tag: spec.KindData}},
				},
				Variants: []spec.VariantIR{
					{Name: "Grant", Tag: 0, Fields: []spec.FieldIR{{Name: "_0", Type: gVar}}},
					{Name: "Deny", Tag: 1},
					{Name: "Defer", Tag: 2, Fields: []spec.FieldIR{{Name: "_0", Type: wVar}}},
					{Name: "Escalate", Tag: 3, Fields: []spec.FieldIR{{Name: "_0", Type: eVar}}},
				},
			},
			{Export: true, ID: nextStepTy.ID, Variants: []spec.VariantIR{{Name: "Retry", Tag: 0}, {Name: "RequestReview", Tag: 1}}},
			{Export: true, ID: actionTy.ID, Variants: []spec.VariantIR{{Name: "Read", Tag: 0}, {Name: "Delete", Tag: 1}}},
			{
				Export:   true,
				ID:       spec.NominalID{Name: "Phantom"},
				Params:   []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				Variants: []spec.VariantIR{{Name: "Alpha", Tag: 0}, {Name: "Beta", Tag: 1}},
			},
			{
				Export:   true,
				ID:       spec.NominalID{Name: "ErasedTag"},
				Params:   []spec.Binder{{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}}},
				Variants: []spec.VariantIR{{Name: "On", Tag: 0}, {Name: "Off", Tag: 1}},
			},
		},
		Records: []spec.RecordDefIR{
			{
				Export: true,
				ID:     rulingInst.ID,
				Params: []spec.Binder{
					{Name: "G", Kind: spec.Kind{Tag: spec.KindData}},
					{Name: "W", Kind: spec.Kind{Tag: spec.KindData}},
					{Name: "E", Kind: spec.Kind{Tag: spec.KindData}},
					{Name: "Next", Kind: spec.Kind{Tag: spec.KindData}},
					{Name: "N", Kind: spec.Kind{Tag: spec.KindNat}},
				},
				Fields: []spec.FieldIR{
					{Name: "verdict", Type: verdictPoly},
					{Name: "reason", Type: lineTy},
					{Name: "recourse", Type: &spec.TSeq{Elem: nextVar, Low: spec.NatConst(0), High: spec.NatVar("N")}},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			{
				Export:     true,
				IsDecision: true,
				Name:       "evaluate",
				Args:       []spec.ParamIR{{Name: "action", Type: actionTy}},
				Ret:        rulingInst,
				Body: &spec.IRReturn{
					Type: rulingInst,
					Value: &spec.IRCase{
						Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "action", Type: actionTy}},
						Type:       rulingInst,
						Arms: []spec.IRCaseArm{
							{
								Patterns: []spec.Pattern{&spec.CtorPat{Name: "Read"}},
								Body:     rulingLit(&spec.IRCtor{Choice: verdictInst.ID, Variant: "Grant", Args: []spec.ExprIR{&spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy}}, Type: verdictInst}, "ok"),
							},
							{
								Patterns: []spec.Pattern{&spec.CtorPat{Name: "Delete"}},
								Body:     rulingLit(&spec.IRCtor{Choice: verdictInst.ID, Variant: "Deny", Type: verdictInst}, "no", "RequestReview", "Retry"),
							},
						},
					},
				},
			},
			{
				Export: true,
				Name:   "is_granted",
				Args:   []spec.ParamIR{{Name: "v", Type: verdictInst}},
				Ret:    boolTy,
				Body: &spec.IRReturn{
					Type: boolTy,
					Value: &spec.IRCase{
						Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "v", Type: verdictInst}},
						Type:       boolTy,
						Arms: []spec.IRCaseArm{
							{Patterns: []spec.Pattern{&spec.CtorPat{Name: "Grant", Args: []spec.Pattern{&spec.VarPat{Name: "b"}}}}, Body: &spec.IRVar{Name: "b", Type: boolTy}},
							{Patterns: []spec.Pattern{&spec.WildPat{}}, Body: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy}},
						},
					},
				},
			},
		},
	}

	for _, optTbl := range []bool{false, true} {
		src, diag := EmitGoLibrary(mod, LibraryOptions{Package: "rultest", OptimizeTable: optTbl})
		if diag != nil {
			t.Fatalf("EmitGoLibrary(opt=%v): %v", optTbl, diag)
		}
		driver := `package rultest

import "testing"

func TestRuling(t *testing.T) {
	rRead, err := Evaluate(ActionRead)
	if err != nil || rRead.Verdict().Tag() != VerdictTagGrant || len(rRead.Recourse()) != 0 {
		t.Fatalf("Evaluate(Read) = (%+v, %v)", rRead, err)
	}
	if ok, err := IsGranted(rRead.Verdict()); err != nil || !ok {
		t.Fatalf("IsGranted(Grant(true)) = (%v, %v)", ok, err)
	}
	rDel, err := Evaluate(ActionDelete)
	if err != nil || rDel.Verdict().Tag() != VerdictTagDeny || len(rDel.Recourse()) != 2 {
		t.Fatalf("Evaluate(Delete) = (%+v, %v)", rDel, err)
	}
	rec := rDel.Recourse()
	rec[0] = NextStepRetry
	if rDel.Recourse()[0] != NextStepRequestReview {
		t.Fatalf("Recourse() did not return a defensive copy")
	}
	if _, err := NewVerdictDefer[bool, Line, Line](Line{}); err == nil {
		t.Fatalf("expected invalid Line inside user-declared generic Verdict to fail")
	}
	ln, _ := ParseLine("valid")
	if _, err := NewRuling(Verdict[bool, Line, Line]{}, ln, []NextStep(nil)); err == nil {
		t.Fatalf("expected zero Verdict in NewRuling to fail")
	}
	vd, _ := NewVerdictDeny[bool, Line, Line]()
	if _, err := NewRuling(vd, ln, []NextStep{NextStep(0)}); err == nil {
		t.Fatalf("expected zero NextStep inside generic Ruling recourse to fail")
	}
	pa, err := NewPhantomAlpha[uint64]()
	if err != nil || !pa.IsValid() || (Phantom[uint64]{}).IsValid() {
		t.Fatalf("unexpected Phantom validity: %+v %v", pa, err)
	}
	if !ErasedTagOn.IsValid() || ErasedTag(0).IsValid() {
		t.Fatalf("unexpected ErasedTag validity")
	}
}
`
		runGeneratedLibTest(t, "rultest", src, driver)
	}
}

func TestEmitGoLibraryTuplesEarlyReturnAndSeqPrims(t *testing.T) {
	unitTy := &spec.TPrim{Kind: spec.PrimUnit}
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	uintTy := spec.NewUInt()
	tVar := &spec.TVar{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}
	seqTTy := &spec.TSeq{Elem: tVar, Low: spec.NatConst(0), High: spec.NatVar("N")}
	pairTy := &spec.TTuple{Elems: []spec.Type{tVar, tVar}}
	optPairTy := &spec.TOption{Elem: pairTy}
	optTTy := &spec.TOption{Elem: tVar}
	rawBytesTy := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(16)}
	nestedBytesTy := &spec.TSeq{Elem: rawBytesTy, Low: spec.NatConst(0), High: spec.NatConst(16)}
	swapInTy := &spec.TTuple{Elems: []spec.Type{uintTy, boolTy}}
	swapOutTy := &spec.TTuple{Elems: []spec.Type{boolTy, uintTy}}
	roleTy := &spec.TNominal{ID: spec.NominalID{Name: "Role"}}

	mod := &spec.ModuleIR{
		Module: "seq_test",
		Choices: []spec.ChoiceDefIR{
			{Export: true, ID: roleTy.ID, Variants: []spec.VariantIR{{Name: "A", Tag: 0}}},
		},
		Refrains: []spec.RefrainIR{
			{
				Export: true,
				Name:   "pair",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}, {Name: "N", Kind: spec.Kind{Tag: spec.KindNat}}},
				Args:   []spec.ParamIR{{Name: "xs", Type: seqTTy}},
				Ret:    optPairTy,
				Body: &spec.IRSeq{
					Type: &spec.TPrim{Kind: spec.PrimNever},
					Steps: []spec.ExprIR{
						&spec.IRIf{
							Cond: &spec.IRPrim{
								Op: ">=",
								Args: []spec.ExprIR{
									&spec.IRPrim{Op: "len", Args: []spec.ExprIR{&spec.IRVar{Name: "xs", Type: seqTTy}}, Type: uintTy},
									&spec.IRConst{Kind: spec.ConstInt, Uint: 2, Type: uintTy},
								},
								Type: boolTy,
							},
							Then: &spec.IRReturn{
								Type: optPairTy,
								Value: &spec.IRCtor{
									Choice:  spec.NominalID{Name: "Option"},
									Variant: "Some",
									Type:    optPairTy,
									Args: []spec.ExprIR{
										&spec.IRTuple{
											Type: pairTy,
											Elems: []spec.ExprIR{
												&spec.IRPrim{Op: "at", Args: []spec.ExprIR{&spec.IRVar{Name: "xs", Type: seqTTy}, &spec.IRConst{Kind: spec.ConstInt, Uint: 0, Type: uintTy}}, Type: tVar},
												&spec.IRPrim{Op: "at", Args: []spec.ExprIR{&spec.IRVar{Name: "xs", Type: seqTTy}, &spec.IRConst{Kind: spec.ConstInt, Uint: 1, Type: uintTy}}, Type: tVar},
											},
										},
									},
								},
							},
							Else: &spec.IRConst{Kind: spec.ConstUnit, Type: unitTy},
							Type: unitTy,
						},
						&spec.IRReturn{
							Type:  optPairTy,
							Value: &spec.IRCtor{Choice: spec.NominalID{Name: "Option"}, Variant: "None", Type: optPairTy},
						},
					},
				},
			},
			{
				Export: true,
				Name:   "mirror",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}, {Name: "N", Kind: spec.Kind{Tag: spec.KindNat}}},
				Args:   []spec.ParamIR{{Name: "xs", Type: seqTTy}},
				Ret:    seqTTy,
				Body: &spec.IRReturn{
					Type:  seqTTy,
					Value: &spec.IRPrim{Op: "append", Args: []spec.ExprIR{&spec.IRVar{Name: "xs", Type: seqTTy}, &spec.IRVar{Name: "xs", Type: seqTTy}}, Type: seqTTy},
				},
			},
			{
				Export: true,
				Name:   "append_nested",
				Args:   []spec.ParamIR{{Name: "a", Type: nestedBytesTy}, {Name: "b", Type: nestedBytesTy}},
				Ret:    nestedBytesTy,
				Body: &spec.IRReturn{
					Type:  nestedBytesTy,
					Value: &spec.IRPrim{Op: "append", Args: []spec.ExprIR{&spec.IRVar{Name: "a", Type: nestedBytesTy}, &spec.IRVar{Name: "b", Type: nestedBytesTy}}, Type: nestedBytesTy},
				},
			},
			{
				Export: true,
				Name:   "head_opt",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				Args:   []spec.ParamIR{{Name: "xs", Type: seqTTy}},
				Ret:    optTTy,
				Body:   &spec.IRReturn{Type: optTTy, Value: &spec.IRPrim{Op: "head", Args: []spec.ExprIR{&spec.IRVar{Name: "xs", Type: seqTTy}}, Type: optTTy}},
			},
			{
				Export: true,
				Name:   "first_elem",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				Args:   []spec.ParamIR{{Name: "xs", Type: seqTTy}},
				Ret:    tVar,
				Body:   &spec.IRReturn{Type: tVar, Value: &spec.IRPrim{Op: "first_of", Args: []spec.ExprIR{&spec.IRVar{Name: "xs", Type: seqTTy}}, Type: tVar}},
			},
			{
				Export: true,
				Name:   "at_elem",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				Args:   []spec.ParamIR{{Name: "xs", Type: seqTTy}, {Name: "i", Type: uintTy}},
				Ret:    tVar,
				Body:   &spec.IRReturn{Type: tVar, Value: &spec.IRPrim{Op: "at", Args: []spec.ExprIR{&spec.IRVar{Name: "xs", Type: seqTTy}, &spec.IRVar{Name: "i", Type: uintTy}}, Type: tVar}},
			},
			{
				Export: true,
				Name:   "get_opt",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				Args:   []spec.ParamIR{{Name: "xs", Type: seqTTy}, {Name: "i", Type: uintTy}},
				Ret:    optTTy,
				Body:   &spec.IRReturn{Type: optTTy, Value: &spec.IRPrim{Op: "get", Args: []spec.ExprIR{&spec.IRVar{Name: "xs", Type: seqTTy}, &spec.IRVar{Name: "i", Type: uintTy}}, Type: optTTy}},
			},
			{
				Export: true,
				Name:   "swap_tuple",
				Args:   []spec.ParamIR{{Name: "p", Type: swapInTy}},
				Ret:    swapOutTy,
				Body: &spec.IRReturn{
					Type: swapOutTy,
					Value: &spec.IRCase{
						Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "p", Type: swapInTy}},
						Type:       swapOutTy,
						Arms: []spec.IRCaseArm{
							{
								Patterns: []spec.Pattern{&spec.TuplePat{Elems: []spec.Pattern{&spec.VarPat{Name: "n"}, &spec.VarPat{Name: "b"}}}},
								Body:     &spec.IRTuple{Elems: []spec.ExprIR{&spec.IRVar{Name: "b", Type: boolTy}, &spec.IRVar{Name: "n", Type: uintTy}}, Type: swapOutTy},
							},
						},
					},
				},
			},
		},
	}

	src1, diag := EmitGoLibrary(mod, LibraryOptions{Package: "seqtest"})
	if diag != nil {
		t.Fatalf("EmitGoLibrary: %v", diag)
	}
	src2, diag := EmitGoLibrary(mod, LibraryOptions{Package: "seqtest"})
	if diag != nil || !bytes.Equal(src1, src2) {
		t.Fatalf("non-deterministic output")
	}

	driver := `package seqtest

import "testing"

func TestSeqPrims(t *testing.T) {
	if r, err := Pair([]uint64{}); err != nil || r.Tag() != OptionTagNone {
		t.Fatalf("Pair([]) = (%+v, %v)", r, err)
	}
	if r, err := Pair([]uint64{7}); err != nil || r.Tag() != OptionTagNone {
		t.Fatalf("Pair([7]) = (%+v, %v)", r, err)
	}
	r3, err := Pair([]uint64{10, 20, 30})
	if err != nil {
		t.Fatal(err)
	}
	if tup, ok := r3.Unwrap(); !ok || tup.F0 != 10 || tup.F1 != 20 {
		t.Fatalf("Pair([10,20,30]) = (%+v, %v)", tup, ok)
	}
	if _, err := Pair([]Role{RoleA, Role(0)}); err == nil {
		t.Fatalf("expected invalid Role(0) in Pair to fail")
	}

	// Ensure append allocates a fresh slice and does not clobber spare capacity.
	backing := []uint64{1, 2, 99, 88}
	xs := backing[:2]
	mir, err := Mirror(xs)
	if err != nil || len(mir) != 4 || mir[0] != 1 || mir[1] != 2 || mir[2] != 1 || mir[3] != 2 {
		t.Fatalf("Mirror = (%v, %v)", mir, err)
	}
	if backing[2] != 99 || backing[3] != 88 {
		t.Fatalf("Mirror clobbered spare capacity of backing slice: %v", backing)
	}
	mir[0] = 77
	if xs[0] != 1 {
		t.Fatalf("mutating Mirror output mutated input")
	}
	if m0, err := Mirror([]uint64{}); err != nil || len(m0) != 0 {
		t.Fatalf("Mirror([]) = (%v, %v)", m0, err)
	}

	// Nested slice non-aliasing on append.
	inA := [][]byte{{1, 2}}
	inB := [][]byte{{3}}
	joined, err := AppendNested(inA, inB)
	if err != nil || len(joined) != 2 {
		t.Fatalf("AppendNested = (%v, %v)", joined, err)
	}
	joined[0][0] = 42
	if inA[0][0] != 1 {
		t.Fatalf("AppendNested aliased inner byte slice")
	}

	if h, err := HeadOpt([]uint64{}); err != nil || h.Tag() != OptionTagNone {
		t.Fatalf("HeadOpt([]) = (%+v, %v)", h, err)
	}
	if h, err := HeadOpt([]uint64{5, 6}); err != nil {
		t.Fatal(err)
	} else if v, ok := h.Unwrap(); !ok || v != 5 {
		t.Fatalf("HeadOpt([5,6]) = (%d, %v)", v, ok)
	}
	if _, err := FirstElem([]uint64{}); err == nil {
		t.Fatalf("expected FirstElem([]) to error")
	}
	if v, err := FirstElem([]uint64{5, 6}); err != nil || v != 5 {
		t.Fatalf("FirstElem([5,6]) = (%d, %v)", v, err)
	}
	if v, err := AtElem([]uint64{5, 6}, 1); err != nil || v != 6 {
		t.Fatalf("AtElem([5,6], 1) = (%d, %v)", v, err)
	}
	if _, err := AtElem([]uint64{5, 6}, 2); err == nil {
		t.Fatalf("expected AtElem([5,6], 2) to error")
	}
	if g, err := GetOpt([]uint64{5, 6}, 1); err != nil {
		t.Fatal(err)
	} else if v, ok := g.Unwrap(); !ok || v != 6 {
		t.Fatalf("GetOpt([5,6], 1) = (%d, %v)", v, ok)
	}
	if g, err := GetOpt([]uint64{5, 6}, 2); err != nil || g.Tag() != OptionTagNone {
		t.Fatalf("GetOpt([5,6], 2) = (%+v, %v)", g, err)
	}

	sw, err := SwapTuple(struct {
		F0 uint64
		F1 bool
	}{F0: 9, F1: true})
	if err != nil || !sw.F0 || sw.F1 != 9 {
		t.Fatalf("SwapTuple = (%+v, %v)", sw, err)
	}
}
`
	runGeneratedLibTest(t, "seqtest", src1, driver)
}

func TestEmitGoLibraryGADTConstAndRawBytesEqAndEarlyReturns(t *testing.T) {
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	uintTy := spec.NewUInt()
	range42 := spec.NewRange(spec.NatConst(42), spec.NatConst(42))
	rawTy := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(8)}
	tVar := &spec.TVar{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}
	exprTTy := &spec.TNominal{
		ID:   spec.NominalID{Name: "Expr"},
		Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: tVar}},
	}
	exprUintTy := &spec.TNominal{
		ID:   spec.NominalID{Name: "Expr"},
		Args: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: uintTy}},
	}

	mod := &spec.ModuleIR{
		Module: "edge_gen",
		Choices: []spec.ChoiceDefIR{
			{
				Export: true,
				ID:     spec.NominalID{Name: "Expr"},
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				IsGADT: true,
				Variants: []spec.VariantIR{
					{
						Name:    "Num42",
						Tag:     0,
						RetArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: uintTy}},
					},
					{
						Name:    "Flag",
						Tag:     1,
						Fields:  []spec.FieldIR{{Name: "_0", Type: boolTy}},
						RetArgs: []spec.StaticVal{{Kind: spec.Kind{Tag: spec.KindData}, Type: boolTy}},
					},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			// GADT match where every arm uses an explicit IRReturn, and Num42 returns untyped int literal 42.
			{
				Export: true,
				Name:   "eval_expr",
				Params: []spec.Binder{{Name: "T", Kind: spec.Kind{Tag: spec.KindData}}},
				Args:   []spec.ParamIR{{Name: "e", Type: exprTTy}},
				Ret:    tVar,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "e", Type: exprTTy}},
					Type:       tVar,
					Arms: []spec.IRCaseArm{
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Name: "Num42"}},
							Body:     &spec.IRReturn{Type: range42, Value: &spec.IRConst{Kind: spec.ConstInt, Uint: 42, Type: range42}},
						},
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Name: "Flag", Args: []spec.Pattern{&spec.VarPat{Name: "b"}}}},
							Body:     &spec.IRReturn{Type: boolTy, Value: &spec.IRVar{Name: "b", Type: boolTy}},
						},
					},
				},
			},
			// Calling GADT constructor from Fari 4 (0 type args on NewExprNum42).
			{
				Export: true,
				Name:   "make_42",
				Ret:    exprUintTy,
				Body:   &spec.IRReturn{Type: exprUintTy, Value: &spec.IRCtor{Choice: exprUintTy.ID, Variant: "Num42", Type: exprUintTy}},
			},
			// Raw []byte equality and inequality with both-branch-returning IRIf.
			{
				Export: true,
				Name:   "same_raw",
				Args:   []spec.ParamIR{{Name: "a", Type: rawTy}, {Name: "b", Type: rawTy}},
				Ret:    boolTy,
				Body: &spec.IRIf{
					Cond: &spec.IRPrim{Op: "==", Args: []spec.ExprIR{&spec.IRVar{Name: "a", Type: rawTy}, &spec.IRVar{Name: "b", Type: rawTy}}, Type: boolTy},
					Then: &spec.IRReturn{Type: boolTy, Value: &spec.IRConst{Kind: spec.ConstBool, Bool: true, Type: boolTy}},
					Else: &spec.IRReturn{Type: boolTy, Value: &spec.IRConst{Kind: spec.ConstBool, Bool: false, Type: boolTy}},
					Type: boolTy,
				},
			},
		},
	}

	src, diag := EmitGoLibrary(mod, LibraryOptions{Package: "edgegen"})
	if diag != nil {
		t.Fatalf("EmitGoLibrary: %v", diag)
	}
	driver := `package edgegen

import "testing"

func TestEdgeGen(t *testing.T) {
	e42, err := Make42()
	if err != nil {
		t.Fatal(err)
	}
	if got, err := EvalExpr(e42); err != nil || got != 42 {
		t.Fatalf("EvalExpr(Num42) = (%d, %v), want (42, nil)", got, err)
	}
	ef, err := NewExprFlag(true)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := EvalExpr(ef); err != nil || !got {
		t.Fatalf("EvalExpr(Flag(true)) = (%v, %v), want (true, nil)", got, err)
	}
	if _, err := EvalExpr(Expr[uint64]{}); err == nil {
		t.Fatalf("expected zero Expr to fail")
	}
	if ok, err := SameRaw([]byte("ab"), []byte("ab")); err != nil || !ok {
		t.Fatalf("SameRaw(ab, ab) = (%v, %v)", ok, err)
	}
	if ok, err := SameRaw([]byte("ab"), []byte("cd")); err != nil || ok {
		t.Fatalf("SameRaw(ab, cd) = (%v, %v)", ok, err)
	}
}
`
	runGeneratedLibTest(t, "edgegen", src, driver)
}
