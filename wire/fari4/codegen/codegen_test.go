package codegen

import (
	"bytes"
	"go/format"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/internal/guidefixture"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func sampleGuideEntry() GuideEntry {
	return GuideEntry{
		Source: "fari 2\n",
		SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Rules: map[string]GuideRule{
			"implement/write/":        {Brief: "Exact empty tier write.", Score: 10},
			"implement/write/trivial": {Brief: "Keep the edit local.", Score: 25},
			"implement/write/*":       {Brief: "Protect the invariant.", Score: 50},
			"implement/read/*":        {Brief: "Inspect and report.", Score: 50},
			"design/write/*":          {Brief: "Define the constraint and its test.", Score: 90},
			"design/read/*":           {Brief: "Zero score recommendation.", Score: 0},
			"plan/write/*":            {Deny: "Do not edit during planning.", Score: 0},
			"plan/read/*":             {Brief: "Test the riskiest assumption.", Score: 50},
			"research/write/*":        {Brief: "Compare the evidence.", Score: 50},
			"research/read/*":         {Brief: "Compare the evidence.", Score: 50},
			"review/write/*":          {Brief: "Find a counterexample.", Score: 50},
			"review/read/*":           {Brief: "Find a counterexample.", Score: 50},
		},
	}
}

func runGeneratedLibTest(t *testing.T, pkg string, genSrc []byte, driver string) {
	t.Helper()
	formatted, err := format.Source(genSrc)
	if err != nil {
		t.Fatalf("format.Source: %v\n%s", err, genSrc)
	}
	if !bytes.Equal(genSrc, formatted) {
		t.Fatalf("generated source is not gofmt-canonical")
	}
	dir := t.TempDir()
	goMod := "module example.com/" + pkg + "\n\ngo 1.22\n"
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gen.go"), genSrc, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "gen_test.go"), []byte(driver), 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-v", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("generated library go test failed: %v\n%s\n--- generated ---\n%s", err, out, genSrc)
	}
}

func runGeneratedExec(t *testing.T, modName string, genSrc []byte, withWireReplace bool) (string, error) {
	t.Helper()
	formatted, err := format.Source(genSrc)
	if err != nil {
		t.Fatalf("format.Source: %v\n%s", err, genSrc)
	}
	if !bytes.Equal(genSrc, formatted) {
		t.Fatalf("generated exec source is not gofmt-canonical")
	}
	dir := t.TempDir()
	goMod := "module example.com/" + modName + "\n\ngo 1.26.0\n"
	if withWireReplace {
		wireDir, err := filepath.Abs("../..")
		if err != nil {
			t.Fatal(err)
		}
		goMod += "\nrequire github.com/WillBeebe/fari/wire v0.0.0\nreplace github.com/WillBeebe/fari/wire => " + wireDir + "\n"
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "main.go"), genSrc, 0o644); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "run", ".")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	out, err := cmd.CombinedOutput()
	return string(out), err
}

func TestTargetAdmissionLibraryEffectsT09_03(t *testing.T) {
	forbidden := []string{
		"send", "await", "supervise", "clock", "present", "play",
		"record", "publish", "propose", "commit", "release", "read",
	}
	for _, eff := range forbidden {
		mod := &spec.ModuleIR{
			Module: "eff_test",
			Refrains: []spec.RefrainIR{
				{
					Name: "do_" + eff,
					Effects: spec.EffectRow{
						Items: []spec.Effect{{Kind: spec.EffectKind(eff)}},
					},
					Ret:  &spec.TPrim{Kind: spec.PrimUnit},
					Body: &spec.IRConst{Kind: spec.ConstUnit, Type: &spec.TPrim{Kind: spec.PrimUnit}},
				},
			},
		}
		_, diag := EmitGoLibrary(mod, LibraryOptions{Package: "efftest"})
		if diag == nil {
			t.Fatalf("expected F4-TARGET for effect %q, got nil", eff)
		}
		if diag.Code != spec.ErrTarget {
			t.Fatalf("effect %q: got diag code %s, want %s", eff, diag.Code, spec.ErrTarget)
		}
	}
}

func TestEmitRustRejectedHonest(t *testing.T) {
	mod := &spec.ModuleIR{Module: "rust_test"}
	_, diag := EmitRust(mod)
	if diag == nil || diag.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET from EmitRust, got %v", diag)
	}
}

func TestEmitGoLibraryDeterministicAndCompileExec(t *testing.T) {
	entry := sampleGuideEntry()
	mod, err := TranslateLegacyGuide("sample_guide", entry)
	if err != nil {
		t.Fatalf("TranslateLegacyGuide: %v", err)
	}

	mod.Records = append(mod.Records, spec.RecordDefIR{
		Export: true,
		ID:     spec.NominalID{Module: "sample_guide", Name: "Packet"},
		Fields: []spec.FieldIR{
			{Name: "payload", Type: &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(64)}},
			{Name: "opt", Type: &spec.TOption{Elem: &spec.TPrim{Kind: spec.PrimBool}}},
			{Name: "res", Type: &spec.TResult{Ok: &spec.TPrim{Kind: spec.PrimBool}, Err: &spec.TNominal{ID: spec.NominalID{Name: "Line"}}}},
		},
	})

	opt := LibraryOptions{
		Package:       "sampleguide",
		OptimizeTable: true,
	}
	src1, diag := EmitGoLibrary(mod, opt)
	if diag != nil {
		t.Fatalf("EmitGoLibrary #1: %v", diag)
	}
	src2, diag := EmitGoLibrary(mod, opt)
	if diag != nil {
		t.Fatalf("EmitGoLibrary #2: %v", diag)
	}
	if !bytes.Equal(src1, src2) {
		t.Fatalf("EmitGoLibrary output is not deterministic")
	}
	if !strings.Contains(string(src1), "[50]Advice") {
		t.Fatalf("expected 50-entry lookup table in emitted Go")
	}

	driver := `package sampleguide

import "testing"

func TestGeneratedLibrary(t *testing.T) {
	var zeroRole Role
	if zeroRole.IsValid() {
		t.Fatalf("zero Role must be invalid")
	}
	var zeroAdvice Advice
	if zeroAdvice.IsValid() {
		t.Fatalf("zero Advice must be invalid")
	}
	if _, err := Assignment(Work{}); err == nil {
		t.Fatalf("expected error on zero-value Work")
	}

	for _, bad := range []string{"", "a\x00b", "a\rb", "a\nb", string([]byte{0xff, 0xfe})} {
		if _, err := ParseLine(bad); err == nil {
			t.Fatalf("expected ParseLine(%q) to fail", bad)
		}
	}
	if _, err := ParseLine("valid line"); err != nil {
		t.Fatalf("unexpected ParseLine error: %v", err)
	}

	wRec0, err := NewWork(RoleDesign, TierStandard, true)
	if err != nil {
		t.Fatalf("NewWork: %v", err)
	}
	adv0, err := Assignment(wRec0)
	if err != nil {
		t.Fatalf("Assignment(design/read/standard): %v", err)
	}
	if adv0.Tag() != AdviceTagRecommend {
		t.Fatalf("expected Recommend tag, got %d", adv0.Tag())
	}
	if sc, ok := adv0.RecommendScore(); !ok || sc != 0 {
		t.Fatalf("expected score 0, got %d (ok=%v)", sc, ok)
	}

	wDecl, err := NewWork(RolePlan, TierStandard, false)
	if err != nil {
		t.Fatalf("NewWork: %v", err)
	}
	advDecl, err := Assignment(wDecl)
	if err != nil {
		t.Fatalf("Assignment(plan/write/standard): %v", err)
	}
	if advDecl.Tag() != AdviceTagDecline {
		t.Fatalf("expected Decline tag, got %d", advDecl.Tag())
	}

	buf := []byte{1, 2, 3}
	pkt, err := NewPacket(buf, Some(true), Ok[bool, Line](true))
	if err != nil {
		t.Fatalf("NewPacket: %v", err)
	}
	buf[0] = 99
	if got := pkt.Payload(); got[0] != 1 {
		t.Fatalf("inbound slice mutation leaked into Packet: got %v", got)
	}
	out := pkt.Payload()
	out[0] = 88
	if got := pkt.Payload(); got[0] != 1 {
		t.Fatalf("outbound slice mutation leaked into Packet: got %v", got)
	}

	var zOpt Option[bool]
	if zOpt.IsValid() {
		t.Fatalf("zero Option must be invalid")
	}
	var zRes Result[bool, Line]
	if zRes.IsValid() {
		t.Fatalf("zero Result must be invalid")
	}
}
`
	runGeneratedLibTest(t, "sampleguide", src1, driver)
}

func TestEmitGoLibraryTableOptEdgeCases(t *testing.T) {
	if _, ok := mulBounded(math.MaxInt/2, 3, math.MaxInt); ok {
		t.Fatalf("expected mulBounded to reject overflow")
	}
	if got, ok := mulBounded(5, 10, 50); !ok || got != 50 {
		t.Fatalf("mulBounded(5, 10, 50) = (%d, %v), want (50, true)", got, ok)
	}
	if _, ok := mulBounded(5, 11, 50); ok {
		t.Fatalf("expected mulBounded(5, 11, 50) to fail")
	}

	roleTy := &spec.TNominal{ID: spec.NominalID{Name: "Role"}}
	boolTy := &spec.TPrim{Kind: spec.PrimBool}
	bytesTy := &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(8)}

	mod := &spec.ModuleIR{
		Module: "table_edge",
		Choices: []spec.ChoiceDefIR{
			{
				Export: true,
				ID:     roleTy.ID,
				Variants: []spec.VariantIR{
					{Name: "A", Tag: 1},
					{Name: "B", Tag: 2},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			// Two Bool-taking decisions in the same module (must emit boolIdx only once).
			{
				Export:     true,
				IsDecision: true,
				Name:       "flip_one",
				Args:       []spec.ParamIR{{Name: "flag", Type: boolTy}},
				Ret:        roleTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "flag", Type: boolTy}},
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}}, Body: &spec.IRCtor{Choice: roleTy.ID, Variant: "B", Type: roleTy}},
						{Patterns: []spec.Pattern{&spec.WildPat{}}, Body: &spec.IRCtor{Choice: roleTy.ID, Variant: "A", Type: roleTy}},
					},
					Type: roleTy,
				},
			},
			{
				Export:     true,
				IsDecision: true,
				Name:       "flip_bytes",
				Args:       []spec.ParamIR{{Name: "flag", Type: boolTy}},
				Ret:        bytesTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "flag", Type: boolTy}},
					Arms: []spec.IRCaseArm{
						{Patterns: []spec.Pattern{&spec.LitPat{Expr: &spec.BoolLitExpr{Value: true}}}, Body: &spec.IRConst{Kind: spec.ConstBytes, Bytes: []byte("hi"), Type: bytesTy}},
						{Patterns: []spec.Pattern{&spec.WildPat{}}, Body: &spec.IRConst{Kind: spec.ConstBytes, Bytes: []byte("lo"), Type: bytesTy}},
					},
					Type: bytesTy,
				},
			},
			// Reordered scrutinees: (a, b) matched as `match b | a` must NOT transpose.
			{
				Export:     true,
				IsDecision: true,
				Name:       "pick_reordered",
				Args: []spec.ParamIR{
					{Name: "a", Type: roleTy},
					{Name: "b", Type: roleTy},
				},
				Ret: roleTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{
						&spec.IRVar{Name: "b", Type: roleTy},
						&spec.IRVar{Name: "a", Type: roleTy},
					},
					Arms: []spec.IRCaseArm{
						{
							Patterns: []spec.Pattern{
								&spec.CtorPat{Qualifier: "Role", Name: "B"},
								&spec.CtorPat{Qualifier: "Role", Name: "A"},
							},
							Body: &spec.IRCtor{Choice: roleTy.ID, Variant: "B", Type: roleTy},
						},
						{
							Patterns: []spec.Pattern{&spec.WildPat{}, &spec.WildPat{}},
							Body:     &spec.IRCtor{Choice: roleTy.ID, Variant: "A", Type: roleTy},
						},
					},
					Type: roleTy,
				},
			},
		},
	}

	src, diag := EmitGoLibrary(mod, LibraryOptions{Package: "tableedge", OptimizeTable: true})
	if diag != nil {
		t.Fatalf("EmitGoLibrary: %v", diag)
	}
	if strings.Count(string(src), "func boolIdx(") != 1 {
		t.Fatalf("expected exactly 1 boolIdx declaration, got %d", strings.Count(string(src), "func boolIdx("))
	}
	if !strings.Contains(string(src), "fariTable_FlipOne") || !strings.Contains(string(src), "fariTable_FlipBytes") {
		t.Fatalf("expected table optimization for aligned Bool decisions")
	}
	if strings.Contains(string(src), "fariTable_PickReordered") {
		t.Fatalf("expected reordered scrutinee decision to fall back to non-table lowering")
	}

	// MaxFiniteEnum cutoff must prevent table generation while still compiling cleanly.
	srcSmall, diag := EmitGoLibrary(mod, LibraryOptions{Package: "tableedge", OptimizeTable: true, MaxFiniteEnum: 1})
	if diag != nil {
		t.Fatalf("EmitGoLibrary(MaxFiniteEnum=1): %v", diag)
	}
	if strings.Contains(string(srcSmall), "fariTable_") {
		t.Fatalf("expected no table when MaxFiniteEnum=1")
	}

	driver := `package tableedge

import "testing"

func TestTableEdge(t *testing.T) {
	if r, err := FlipOne(true); err != nil || r != RoleB {
		t.Fatalf("FlipOne(true) = (%v, %v), want RoleB", r, err)
	}
	// Mutating returned slice from table must not corrupt table.
	b1, err := FlipBytes(true)
	if err != nil || string(b1) != "hi" {
		t.Fatalf("FlipBytes(true) = (%q, %v), want hi", b1, err)
	}
	b1[0] = 'X'
	b2, err := FlipBytes(true)
	if err != nil || string(b2) != "hi" {
		t.Fatalf("FlipBytes(true) after mutation = (%q, %v), want hi", b2, err)
	}
	// Reordered scrutinees: a=A, b=B -> match b|a sees B|A -> RoleB.
	if r, err := PickReordered(RoleA, RoleB); err != nil || r != RoleB {
		t.Fatalf("PickReordered(A, B) = (%v, %v), want RoleB", r, err)
	}
	// a=B, b=A -> match b|a sees A|B -> RoleA.
	if r, err := PickReordered(RoleB, RoleA); err != nil || r != RoleA {
		t.Fatalf("PickReordered(B, A) = (%v, %v), want RoleA", r, err)
	}
}
`
	runGeneratedLibTest(t, "tableedge", src, driver)
}

func TestEmitGoLibraryValidatorsAndAliases(t *testing.T) {
	roleTy := &spec.TNominal{ID: spec.NominalID{Name: "Role"}}
	lineTy := &spec.TNominal{ID: spec.NominalID{Name: "Line"}, Opaque: true}
	bufTy := &spec.TNominal{ID: spec.NominalID{Name: "Buf"}}
	rowsTy := &spec.TNominal{ID: spec.NominalID{Name: "Rows"}}
	asciiTy := &spec.TBytes{Kind: spec.BytesAscii, Low: spec.NatConst(0), High: spec.NatConst(16)}
	utf8Ty := &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(1), High: spec.NatConst(16)}
	verdictTy := &spec.TNominal{
		ID: spec.NominalID{Name: "Verdict"},
		Args: []spec.StaticVal{
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
		},
	}
	rulingTy := &spec.TNominal{
		ID: spec.NominalID{Name: "Ruling"},
		Args: []spec.StaticVal{
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: roleTy},
			{Kind: spec.Kind{Tag: spec.KindNat}, Nat: spec.NatConst(2)},
		},
	}

	mod := &spec.ModuleIR{
		Module: "val_mod",
		Types: []spec.TypeDefIR{
			{
				Export: true,
				ID:     bufTy.ID,
				Body:   &spec.TBytes{Kind: spec.BytesRaw, Low: spec.NatConst(0), High: spec.NatConst(4)},
			},
			{
				Export: true,
				ID:     rowsTy.ID,
				Body:   &spec.TSeq{Elem: roleTy, Low: spec.NatConst(0), High: spec.NatConst(2)},
			},
		},
		Choices: []spec.ChoiceDefIR{
			{
				Export:   true,
				ID:       roleTy.ID,
				Variants: []spec.VariantIR{{Name: "Implement", Tag: 1}, {Name: "Review", Tag: 2}},
			},
		},
		Records: []spec.RecordDefIR{
			{
				Export: true,
				ID:     spec.NominalID{Name: "Envelope"},
				Fields: []spec.FieldIR{
					{Name: "opt_role", Type: &spec.TOption{Elem: roleTy}},
					{Name: "opt_rows", Type: &spec.TOption{Elem: rowsTy}},
					{Name: "res_ascii", Type: &spec.TResult{Ok: asciiTy, Err: lineTy}},
					{Name: "body_ascii", Type: asciiTy},
					{Name: "body_utf8", Type: utf8Ty},
					{Name: "buf", Type: bufTy},
					{Name: "rows", Type: rowsTy},
					{Name: "verdict", Type: verdictTy},
					{Name: "ruling", Type: rulingTy},
				},
			},
		},
	}

	src, diag := EmitGoLibrary(mod, LibraryOptions{Package: "valmod"})
	if diag != nil {
		t.Fatalf("EmitGoLibrary: %v", diag)
	}

	driver := `package valmod

import "testing"

func TestValidators(t *testing.T) {
	okLine, err := ParseLine("ok")
	if err != nil {
		t.Fatal(err)
	}
	okVerdict := VerdictDeny[Line, Line, Line]()
	okRuling, err := NewRuling(okVerdict, okLine, []Role{RoleImplement})
	if err != nil {
		t.Fatalf("NewRuling(valid): %v", err)
	}

	// Inner payload validation on Option / Result / Verdict / Ruling.
	if err := Some(Role(0)).Validate(); err == nil {
		t.Fatalf("expected Some(Role(0)).Validate() to fail")
	}
	if err := Err[string, Line](Line{}).Validate(); err == nil {
		t.Fatalf("expected Err(Line{}).Validate() to fail")
	}
	if _, err := NewRuling(VerdictGrant[Line, Line, Line](Line{}), okLine, []Role(nil)); err == nil {
		t.Fatalf("expected NewRuling(VerdictGrant(Line{})) to fail")
	}
	if _, err := NewRuling(okVerdict, okLine, []Role{Role(0)}); err == nil {
		t.Fatalf("expected NewRuling with Role(0) in recourse to fail")
	}
	tooLongRuling, err := NewRuling(okVerdict, okLine, []Role{RoleImplement, RoleReview, RoleImplement})
	if err != nil {
		t.Fatalf("NewRuling(3): %v", err)
	}
	if _, err := NewEnvelope(None[Role](), None[Rows](), Ok[string, Line]("hi"), "a", "b", nil, nil, okVerdict, tooLongRuling); err == nil {
		t.Fatalf("expected Ruling with recourse len 3 > 2 to fail")
	}

	// Invalid Option/Result inner payloads rejected by record constructor.
	if _, err := NewEnvelope(Some(Role(0)), None[Rows](), Ok[string, Line]("hi"), "a", "b", nil, nil, okVerdict, okRuling); err == nil {
		t.Fatalf("expected invalid opt_role to fail")
	}
	if _, err := NewEnvelope(None[Role](), Some(Rows{Role(0)}), Ok[string, Line]("hi"), "a", "b", nil, nil, okVerdict, okRuling); err == nil {
		t.Fatalf("expected invalid opt_rows to fail")
	}
	if _, err := NewEnvelope(None[Role](), None[Rows](), Ok[string, Line]("\x80"), "a", "b", nil, nil, okVerdict, okRuling); err == nil {
		t.Fatalf("expected non-ASCII in Result Ok to fail")
	}
	// Non-opaque Ascii/Utf8 checks.
	if _, err := NewEnvelope(None[Role](), None[Rows](), Ok[string, Line]("hi"), "\x80", "b", nil, nil, okVerdict, okRuling); err == nil {
		t.Fatalf("expected non-ASCII body_ascii to fail")
	}
	if _, err := NewEnvelope(None[Role](), None[Rows](), Ok[string, Line]("hi"), "a", "\xff\xfe", nil, nil, okVerdict, okRuling); err == nil {
		t.Fatalf("expected invalid UTF-8 body_utf8 to fail")
	}
	// Transparent alias length & element checks.
	if _, err := NewEnvelope(None[Role](), None[Rows](), Ok[string, Line]("hi"), "a", "b", Buf{1, 2, 3, 4, 5}, nil, okVerdict, okRuling); err == nil {
		t.Fatalf("expected overlong Buf alias to fail")
	}
	if _, err := NewEnvelope(None[Role](), None[Rows](), Ok[string, Line]("hi"), "a", "b", nil, Rows{RoleImplement, Role(0)}, okVerdict, okRuling); err == nil {
		t.Fatalf("expected Role(0) inside Rows alias to fail")
	}
	if _, err := NewEnvelope(None[Role](), None[Rows](), Ok[string, Line]("hi"), "a", "b", nil, Rows{RoleImplement, RoleReview, RoleImplement}, okVerdict, okRuling); err == nil {
		t.Fatalf("expected overlong Rows alias to fail")
	}
	// Transparent alias defensive copy (inbound & outbound).
	inBuf := Buf{7, 8}
	inRows := Rows{RoleImplement}
	env, err := NewEnvelope(None[Role](), None[Rows](), Ok[string, Line]("hi"), "a", "héllo", inBuf, inRows, okVerdict, okRuling)
	if err != nil {
		t.Fatalf("NewEnvelope(valid): %v", err)
	}
	inBuf[0] = 99
	inRows[0] = RoleReview
	if env.Buf()[0] != 7 {
		t.Fatalf("inbound Buf alias mutation leaked")
	}
	if env.Rows()[0] != RoleImplement {
		t.Fatalf("inbound Rows alias mutation leaked")
	}
	outBuf := env.Buf()
	outRows := env.Rows()
	outBuf[0] = 42
	outRows[0] = RoleReview
	if env.Buf()[0] != 7 || env.Rows()[0] != RoleImplement {
		t.Fatalf("outbound alias mutation leaked")
	}
}
`
	runGeneratedLibTest(t, "valmod", src, driver)

	// Pinned modules keep all helpers private. Exercise the whole prelude
	// together with nested type references, validators and defensive copies.
	linked, diag := EmitGoLibrary(mod, LibraryOptions{
		Package: "linked", Link: &GoLink{InterfaceDigest: strings.Repeat("a", 64)},
	})
	if diag != nil {
		t.Fatal(diag)
	}
	runGeneratedLibTest(t, "linked", linked, `package linked
var (
	Option, OptionTag, Some, None, OptionTagNone, OptionTagSome bool
	Result, ResultTag, Ok, Err, ResultTagOk, ResultTagErr bool
	Line, NewLine, ParseLine, Ruling, NewRuling bool
	Verdict, VerdictTag, VerdictDeny, VerdictGrant, VerdictDefer, VerdictEscalate bool
)
`)

	// Nullary-only choice module must compile cleanly with no unused imports.
	nullMod := &spec.ModuleIR{
		Module: "null_only",
		Choices: []spec.ChoiceDefIR{
			{Export: true, ID: spec.NominalID{Name: "Color"}, Variants: []spec.VariantIR{{Name: "Red", Tag: 1}, {Name: "Blue", Tag: 2}}},
		},
	}
	nullSrc, diag := EmitGoLibrary(nullMod, LibraryOptions{Package: "nullonly"})
	if diag != nil {
		t.Fatalf("EmitGoLibrary(null_only): %v", diag)
	}
	runGeneratedLibTest(t, "nullonly", nullSrc, `package nullonly
import "testing"
func TestNullOnly(t *testing.T) {
	if Color(0).IsValid() || !ColorRed.IsValid() || Color(3).IsValid() {
		t.Fatalf("unexpected validity")
	}
}
`)
}

func TestEmitGoLibraryCaseGuardsBindingsPreludeAndPrivateApply(t *testing.T) {
	uintTy := spec.NewUInt()
	strTy := &spec.TBytes{Kind: spec.BytesUtf8, Low: spec.NatConst(0), High: spec.NatConst(64)}
	lineTy := &spec.TNominal{ID: spec.NominalID{Name: "Line"}, Opaque: true}
	adviceTy := &spec.TNominal{ID: spec.NominalID{Name: "Advice"}}
	optUint := &spec.TOption{Elem: uintTy}
	resUint := &spec.TResult{Ok: uintTy, Err: lineTy}
	verdictTy := &spec.TNominal{
		ID: spec.NominalID{Name: "Verdict"},
		Args: []spec.StaticVal{
			{Kind: spec.Kind{Tag: spec.KindData}, Type: uintTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
			{Kind: spec.Kind{Tag: spec.KindData}, Type: lineTy},
		},
	}

	mod := &spec.ModuleIR{
		Module: "case_mod",
		Choices: []spec.ChoiceDefIR{
			{
				Export: true,
				ID:     adviceTy.ID,
				Variants: []spec.VariantIR{
					{Name: "Recommend", Tag: 1, Fields: []spec.FieldIR{{Name: "score", Type: uintTy}, {Name: "brief", Type: lineTy}}},
					{Name: "Decline", Tag: 2, Fields: []spec.FieldIR{{Name: "reason", Type: lineTy}}},
				},
			},
		},
		Refrains: []spec.RefrainIR{
			// Unexported non-decision helper refrain called by IRApply.
			{
				Export:     false,
				IsDecision: false,
				Name:       "helper_double",
				Args:       []spec.ParamIR{{Name: "x", Type: uintTy}},
				Ret:        uintTy,
				Body: &spec.IRPrim{
					Op:   "checked_add",
					Args: []spec.ExprIR{&spec.IRVar{Name: "x", Type: uintTy}, &spec.IRVar{Name: "x", Type: uintTy}},
					Type: uintTy,
				},
			},
			// Guarded match with payload bindings and fallthrough.
			{
				Export:     true,
				IsDecision: true,
				Name:       "classify",
				Args:       []spec.ParamIR{{Name: "a", Type: adviceTy}},
				Ret:        strTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "a", Type: adviceTy}},
					Arms: []spec.IRCaseArm{
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Qualifier: "Advice", Name: "Recommend", Args: []spec.Pattern{&spec.VarPat{Name: "sc"}, &spec.VarPat{Name: "b"}}}},
							Guard:    &spec.IRPrim{Op: ">=", Args: []spec.ExprIR{&spec.IRVar{Name: "sc", Type: uintTy}, &spec.IRConst{Kind: spec.ConstInt, Uint: 50, Type: uintTy}}, Type: &spec.TPrim{Kind: spec.PrimBool}},
							Body:     &spec.IRConst{Kind: spec.ConstString, Str: "high", Type: strTy},
						},
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Qualifier: "Advice", Name: "Recommend", Args: []spec.Pattern{&spec.WildPat{}, &spec.WildPat{}}}},
							Body:     &spec.IRConst{Kind: spec.ConstString, Str: "low", Type: strTy},
						},
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Qualifier: "Advice", Name: "Decline", Args: []spec.Pattern{&spec.WildPat{}}}},
							Body:     &spec.IRConst{Kind: spec.ConstString, Str: "denied", Type: strTy},
						},
					},
					Type: strTy,
				},
			},
			// Prelude Option/Result/Verdict ctor & pattern matching + private IRApply.
			{
				Export:     true,
				IsDecision: true,
				Name:       "unwrap_opt",
				Args:       []spec.ParamIR{{Name: "o", Type: optUint}},
				Ret:        optUint,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "o", Type: optUint}},
					Arms: []spec.IRCaseArm{
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Name: "Some", Args: []spec.Pattern{&spec.VarPat{Name: "v"}}}},
							Body: &spec.IRCtor{
								Choice:  spec.NominalID{Name: "Option"},
								Variant: "Some",
								Args:    []spec.ExprIR{&spec.IRApply{FnName: "helper_double", Args: []spec.ExprIR{&spec.IRVar{Name: "v", Type: uintTy}}, Type: uintTy}},
								Type:    optUint,
							},
						},
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Name: "None"}},
							Body:     &spec.IRCtor{Choice: spec.NominalID{Name: "Option"}, Variant: "None", Type: optUint},
						},
					},
					Type: optUint,
				},
			},
			{
				Export:     true,
				IsDecision: true,
				Name:       "check_res",
				Args:       []spec.ParamIR{{Name: "r", Type: resUint}},
				Ret:        verdictTy,
				Body: &spec.IRCase{
					Scrutinees: []spec.ExprIR{&spec.IRVar{Name: "r", Type: resUint}},
					Arms: []spec.IRCaseArm{
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Name: "Ok", Args: []spec.Pattern{&spec.VarPat{Name: "v"}}}},
							Body:     &spec.IRCtor{Choice: spec.NominalID{Name: "Verdict"}, Variant: "Grant", Args: []spec.ExprIR{&spec.IRVar{Name: "v", Type: uintTy}}, Type: verdictTy},
						},
						{
							Patterns: []spec.Pattern{&spec.CtorPat{Name: "Err", Args: []spec.Pattern{&spec.WildPat{}}}},
							Body:     &spec.IRCtor{Choice: spec.NominalID{Name: "Verdict"}, Variant: "Deny", Type: verdictTy},
						},
					},
					Type: verdictTy,
				},
			},
		},
	}

	src, diag := EmitGoLibrary(mod, LibraryOptions{Package: "casemod"})
	if diag != nil {
		t.Fatalf("EmitGoLibrary: %v", diag)
	}

	driver := `package casemod

import "testing"

func TestCaseGuardsAndPrelude(t *testing.T) {
	ln, err := ParseLine("note")
	if err != nil {
		t.Fatal(err)
	}
	hi, _ := NewAdviceRecommend(80, ln)
	lo, _ := NewAdviceRecommend(20, ln)
	dn, _ := NewAdviceDecline(ln)

	if got, err := Classify(hi); err != nil || got != "high" {
		t.Fatalf("Classify(80) = (%q, %v), want high", got, err)
	}
	if got, err := Classify(lo); err != nil || got != "low" {
		t.Fatalf("Classify(20) = (%q, %v), want low", got, err)
	}
	if got, err := Classify(dn); err != nil || got != "denied" {
		t.Fatalf("Classify(Decline) = (%q, %v), want denied", got, err)
	}
	if got, err := UnwrapOpt(Some(uint64(21))); err != nil {
		t.Fatalf("UnwrapOpt(Some): %v", err)
	} else if v, ok := got.Unwrap(); !ok || v != 42 {
		t.Fatalf("UnwrapOpt(Some(21)) = (%d, %v), want (42, true)", v, ok)
	}
	if got, err := UnwrapOpt(None[uint64]()); err != nil || got.Tag() != OptionTagNone {
		t.Fatalf("UnwrapOpt(None) = (%v, %v), want None", got, err)
	}
	if vd, err := CheckRes(Ok[uint64, Line](7)); err != nil {
		t.Fatalf("CheckRes(Ok): %v", err)
	} else if g, ok := vd.GrantValue(); !ok || g != 7 {
		t.Fatalf("CheckRes(Ok(7)) = (%d, %v), want Grant(7)", g, ok)
	}
	if vd, err := CheckRes(Err[uint64, Line](ln)); err != nil || vd.Tag() != VerdictTagDeny {
		t.Fatalf("CheckRes(Err) = (%v, %v), want Deny", vd, err)
	}
}
`
	runGeneratedLibTest(t, "casemod", src, driver)
}

func TestEmitGoExecPureAndUnsupported(t *testing.T) {
	badMod := &spec.ModuleIR{
		Module: "actor_mod",
		Refrains: []spec.RefrainIR{
			{
				Name:    "sup",
				Effects: spec.EffectRow{Items: []spec.Effect{{Kind: spec.EffSupervise}}},
				Ret:     &spec.TPrim{Kind: spec.PrimUnit},
			},
		},
	}
	if _, diag := EmitGoExec(badMod, []byte("fari 4\n"), ""); diag == nil || diag.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET for supervise in EmitGoExec, got %v", diag)
	}

	// Include '%' in module name to ensure it is not interpolated into fmt.Printf format string.
	srcBytes := []byte("fari 4\n# pure exec test\n")
	mod := &spec.ModuleIR{Module: "pure_%s_exec"}
	code, diag := EmitGoExec(mod, srcBytes, "")
	if diag != nil {
		t.Fatalf("EmitGoExec: %v", diag)
	}
	out, err := runGeneratedExec(t, "pureexec", code, false)
	if err != nil {
		t.Fatalf("generated exec go run failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, `fari4 "pure_%s_exec" `) {
		t.Fatalf("unexpected exec output: %q", out)
	}
}

func TestEmitGoExecStreamCompileAndRun(t *testing.T) {
	// Valid stream: say -> which -> clarify, plus part -> end.
	validMod := &spec.ModuleIR{
		Module: "stream_ok",
		TopLevel: []spec.ExprIR{
			&spec.IRFrameSend{Sender: "a", Kind: "say", FrameID: "q1", Glyphs: []uint16{1, 2}},
			&spec.IRFrameSend{Sender: "b", Kind: "which", FrameID: "w1", Ref: "q1"},
			&spec.IRFrameSend{Sender: "a", Kind: "clarify", FrameID: "c1", Ref: "@w1", Glyphs: []uint16{3}},
			&spec.IRFrameSend{Sender: "b", Kind: "part", Target: "p1", Glyphs: []uint16{4}},
			&spec.IRFrameSend{Sender: "b", Kind: "end", FrameID: "e1", Ref: "p1", Glyphs: []uint16{5}},
		},
	}
	code, diag := EmitGoExec(validMod, []byte("fari 4\n"), "")
	if diag != nil {
		t.Fatalf("EmitGoExec(valid stream): %v", diag)
	}
	out, err := runGeneratedExec(t, "streamok", code, true)
	if err != nil {
		t.Fatalf("valid stream exec failed: %v\n%s", err, out)
	}
	if !strings.Contains(out, `fari4 "stream_ok" `) {
		t.Fatalf("unexpected valid stream output: %q", out)
	}

	// Protocol-only module (no sends) must compile and run cleanly.
	protoMod := &spec.ModuleIR{
		Module:    "proto_only",
		Protocols: []spec.ProtocolDefIR{{ID: spec.NominalID{Name: "P"}}},
	}
	protoCode, diag := EmitGoExec(protoMod, []byte("fari 4\n"), "")
	if diag != nil {
		t.Fatalf("EmitGoExec(proto_only): %v", diag)
	}
	if out, err := runGeneratedExec(t, "protoonly", protoCode, true); err != nil {
		t.Fatalf("proto_only stream exec failed: %v\n%s", err, out)
	}

	// Unfinished part stream must be rejected by chk.Finish().
	unfinishedMod := &spec.ModuleIR{
		Module: "stream_unfinished",
		TopLevel: []spec.ExprIR{
			&spec.IRFrameSend{Sender: "a", Kind: "part", FrameID: "p1", Glyphs: []uint16{1}},
		},
	}
	badCode, diag := EmitGoExec(unfinishedMod, []byte("fari 4\n"), "")
	if diag != nil {
		t.Fatalf("EmitGoExec(unfinished): %v", diag)
	}
	out, err = runGeneratedExec(t, "streamunfinished", badCode, true)
	if err == nil {
		t.Fatalf("expected unfinished stream exec to fail, got ok: %q", out)
	}
	if !strings.Contains(out, "unfinished stream") {
		t.Fatalf("expected unfinished stream error, got: %q", out)
	}

	// Invalid duplicate clarify must be rejected by chk.Accept().
	dupMod := &spec.ModuleIR{
		Module: "stream_dup_clarify",
		TopLevel: []spec.ExprIR{
			&spec.IRFrameSend{Sender: "a", Kind: "say", FrameID: "s1", Glyphs: []uint16{1}},
			&spec.IRFrameSend{Sender: "b", Kind: "which", FrameID: "q1", Ref: "s1"},
			&spec.IRFrameSend{Sender: "a", Kind: "clarify", FrameID: "c1", Ref: "q1", Glyphs: []uint16{2}},
			&spec.IRFrameSend{Sender: "a", Kind: "clarify", FrameID: "c2", Ref: "q1", Glyphs: []uint16{3}},
		},
	}
	dupCode, diag := EmitGoExec(dupMod, []byte("fari 4\n"), "")
	if diag != nil {
		t.Fatalf("EmitGoExec(dup_clarify): %v", diag)
	}
	if out, err := runGeneratedExec(t, "streamdup", dupCode, true); err == nil {
		t.Fatalf("expected duplicate clarify stream exec to fail, got ok: %q", out)
	}
}

func TestGuideAdapterSemanticsT08_01_05_06(t *testing.T) {
	entry := sampleGuideEntry()

	if _, err := EvalGuideAdapter(entry, "unknown_role", false, "standard"); err == nil {
		t.Fatalf("expected error for unknown role")
	}
	if _, err := EvalGuideAdapter(entry, "implement", false, "unknown_tier"); err == nil {
		t.Fatalf("expected error for unknown tier")
	}

	advEmpty, err := EvalGuideAdapter(entry, "implement", false, "")
	if err != nil {
		t.Fatalf("EvalGuideAdapter(empty tier): %v", err)
	}
	if advEmpty.Tag != GuideAdviceRecommend || advEmpty.Score != 10 || advEmpty.Reason != "Exact empty tier write." {
		t.Fatalf("expected exact empty tier rule, got %+v", advEmpty)
	}

	advRec0, err := EvalGuideAdapter(entry, "design", true, "standard")
	if err != nil {
		t.Fatalf("EvalGuideAdapter(design/read): %v", err)
	}
	advDecl, err := EvalGuideAdapter(entry, "plan", false, "standard")
	if err != nil {
		t.Fatalf("EvalGuideAdapter(plan/write): %v", err)
	}
	if advRec0.Tag != GuideAdviceRecommend || advRec0.Score != 0 {
		t.Fatalf("expected Recommend(0), got %+v", advRec0)
	}
	if advDecl.Tag != GuideAdviceDecline {
		t.Fatalf("expected Decline, got %+v", advDecl)
	}
	tag0, score0, _, err := advRec0.LegacyBoundary()
	if err != nil || tag0 != "grant" || score0 != 0 {
		t.Fatalf("LegacyBoundary(Recommend(0)) = (%q, %d, %v), want (grant, 0, nil)", tag0, score0, err)
	}
	tagD, scoreD, _, err := advDecl.LegacyBoundary()
	if err != nil || tagD != "deny" || scoreD != 0 {
		t.Fatalf("LegacyBoundary(Decline) = (%q, %d, %v), want (deny, 0, nil)", tagD, scoreD, err)
	}
}

func TestGuideBundleParity3700(t *testing.T) {
	bundle, err := ParseGuideBundleJSON(guidefixture.Read(t))
	if err != nil {
		t.Fatalf("ParseGuideBundleJSON: %v", err)
	}
	report, err := CheckGuideBundleParity(bundle)
	if err != nil {
		t.Fatalf("CheckGuideBundleParity: %v", err)
	}
	if report.Guides != 74 || report.Cases != 3700 || report.Grants != 3660 || report.Denies != 40 {
		t.Fatalf("unexpected counts: guides=%d cases=%d grants=%d denies=%d",
			report.Guides, report.Cases, report.Grants, report.Denies)
	}
	if !report.MatchesSpec || report.SHA256 != ExpectedGuideBundleSHA256 {
		t.Fatalf("SHA256 mismatch:\n got  %s\n want %s", report.SHA256, ExpectedGuideBundleSHA256)
	}
}

func TestAttentionWindowedT08_09_10(t *testing.T) {
	cfg := AttentionWindowConfig{
		WindowBytes:    16,
		OverlapBytes:   7,
		StrideBytes:    9,
		MaxPhraseBytes: 8,
		Phrases:        []string{"question", "approve?"},
	}

	got, err := EvalAttentionWindowed("question_answered", "Do you approve? question", cfg)
	if err != nil || got {
		t.Fatalf("T08-09: got (%v, %v), want (false, nil)", got, err)
	}

	got, err = EvalAttentionWindowed("pending_permission", "", cfg)
	if err != nil || !got {
		t.Fatalf("T08-10: got (%v, %v), want (true, nil)", got, err)
	}

	body := strings.Repeat("x", 12) + "approve?" + strings.Repeat("y", 10)
	got, err = EvalAttentionWindowed("other", body, cfg)
	if err != nil || !got {
		t.Fatalf("cross-window match: got (%v, %v), want (true, nil)", got, err)
	}

	badOverlap := cfg
	badOverlap.OverlapBytes = 6 // < P-1 = 7
	if _, err := EvalAttentionWindowed("other", body, badOverlap); err == nil {
		t.Fatalf("expected error for overlap < P-1")
	}
	negOverlap := cfg
	negOverlap.OverlapBytes = -1
	if _, err := EvalAttentionWindowed("other", body, negOverlap); err == nil {
		t.Fatalf("expected error for negative overlap")
	}
	badStride := cfg
	badStride.StrideBytes = 0
	if _, err := EvalAttentionWindowed("other", body, badStride); err == nil {
		t.Fatalf("expected error for stride <= 0")
	}
	wideStride := cfg
	wideStride.StrideBytes = 12 // > window - overlap (16 - 7 = 9)
	if _, err := EvalAttentionWindowed("other", body, wideStride); err == nil {
		t.Fatalf("expected error for stride > window - overlap")
	}
	badWindow := cfg
	badWindow.WindowBytes = 7 // < P = 8
	if _, err := EvalAttentionWindowed("other", body, badWindow); err == nil {
		t.Fatalf("expected error for window < P")
	}
	longPhrase := cfg
	longPhrase.Phrases = []string{"very_long_phrase_18"}
	if _, err := EvalAttentionWindowed("other", body, longPhrase); err == nil {
		t.Fatalf("expected error for phrase exceeding MaxPhraseBytes")
	}
	// Unicode 'Ⱥ' (U+023A) is 2 UTF-8 bytes; Go strings.ToLower maps it to 'ⱥ' (U+2C65), 3 UTF-8 bytes.
	foldPhrase := AttentionWindowConfig{
		WindowBytes:    8,
		OverlapBytes:   1,
		StrideBytes:    4,
		MaxPhraseBytes: 2,
		Phrases:        []string{"\u023a"},
	}
	if _, err := EvalAttentionWindowed("other", "abc", foldPhrase); err == nil {
		t.Fatalf("expected error for lowercased phrase exceeding MaxPhraseBytes")
	}
}

func TestLegacyFari3Adapter(t *testing.T) {
	var zero LegacyRuling
	if zero.IsValid() || zero.Validate() == nil {
		t.Fatalf("zero LegacyRuling must be invalid")
	}
	rNone := LegacyNone()
	rDeny := LegacySomeDeny()
	rGrantFalse := LegacySomeGrant(false)
	rGrantTrue := LegacySomeGrant(true)
	rUnknown := LegacyUnknownPresence()

	if rNone == rDeny || rDeny == rGrantFalse || rNone == rGrantFalse || rGrantFalse == rUnknown {
		t.Fatalf("legacy ruling states must be distinct")
	}
	if !rNone.IsValid() || !rDeny.IsValid() || !rGrantFalse.IsValid() || !rGrantTrue.IsValid() || !rUnknown.IsValid() {
		t.Fatalf("all constructed LegacyRuling states must be valid")
	}
	if got := FromLegacyCollapsed(false, false); got != rUnknown {
		t.Fatalf("FromLegacyCollapsed(false, false) = %+v, want UnknownPresence", got)
	}
	if got := FromLegacyCollapsed(false, true); got != rGrantFalse {
		t.Fatalf("FromLegacyCollapsed(false, true) = %+v, want Some(Grant(false))", got)
	}
}
