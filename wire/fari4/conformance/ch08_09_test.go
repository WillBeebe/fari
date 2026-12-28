package conformance

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/bounds"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/internal/guidefixture"
	"github.com/WillBeebe/fari/wire/fari4/interp"
	"github.com/WillBeebe/fari/wire/fari4/sessions"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/spelling"
)

func init() {
	registerCase("T08-01", c08_t08_01)
	registerCase("T08-02", c08_t08_02)
	registerCase("T08-03", c08_t08_03)
	registerCase("T08-04", c08_t08_04)
	registerCase("T08-05", c08_t08_05)
	registerCase("T08-06", c08_t08_06)
	registerCase("T08-07", c08_t08_07)
	registerCase("T08-08", c08_t08_08)
	registerCase("T08-09", c08_t08_09)
	registerCase("T08-10", c08_t08_10)
	registerCase("T08-11", c08_t08_11)

	registerCase("T09-01", c08_t09_01)
	registerCase("T09-02", c08_t09_02)
	registerCase("T09-03", c08_t09_03)
	registerCase("T09-04", c08_t09_04)
}

// TestConformance_Ch08_09 executes all 15 Chapter 08 and Chapter 09 conformance
// cases (T08-01..T09-04) from docs/fari4/conformance/cases.json.
func TestConformance_Ch08_09(t *testing.T) {
	runChapters(t, "08", "09")
}

const c08_guideTypesSrc = `choice Role
    Implement
    Design
    Plan
    Research
    Review
end

choice Tier
    Unspecified
    Trivial
    Standard
    Complex
    Critical
end

record Work
    role      : Role
    tier      : Tier
    read_only : Bool
end

type Score = Range<0,100>
opaque Line = Utf8<1,1024> derives Data

choice Advice
    Recommend(score: Score, brief: Line)
    Decline(reason: Line)
end
`

const c08_ch08GuideSrc = "fari 4\n\n" + c08_guideTypesSrc + `
decision assignment(w: Work) -> Advice ! {}
    return match w.role | w.tier | w.read_only
        Design    | _       | _     -> Recommend(90, line("Define the constraint and its test."))
        Implement | _       | true  -> Recommend(50, line("Inspect and report."))
        Implement | Trivial | false -> Recommend(25, line("Keep the edit local."))
        Implement | _       | false -> Recommend(50, line("Protect the invariant."))
        Plan      | _       | _     -> Recommend(50, line("Test the riskiest assumption."))
        Research  | _       | _     -> Recommend(50, line("Compare the evidence."))
        Review    | _       | _     -> Recommend(50, line("Find a counterexample."))
    end
end
`

const c08_attentionSrc = `fari 4

export choice AttentionKind
    QuestionAnswered
    PendingPermission
    Other
end

export record Summary
    kind : AttentionKind
    body : Ascii<0,2048>
end

export refrain actionable(s: Summary) -> Bool ! {}
    return match s.kind
        QuestionAnswered  -> false
        PendingPermission -> true
        Other             -> contains_question(s.body)
    end
end
`

type c08_roleSpec struct {
	legacy  string
	variant string
	tag     uint32
}

type c08_tierSpec struct {
	legacy  string
	variant string
	tag     uint32
}

var c08_roles = []c08_roleSpec{
	{"implement", "Implement", 0},
	{"design", "Design", 1},
	{"plan", "Plan", 2},
	{"research", "Research", 3},
	{"review", "Review", 4},
}

var c08_tiers = []c08_tierSpec{
	{"", "Unspecified", 0},
	{"trivial", "Trivial", 1},
	{"standard", "Standard", 2},
	{"complex", "Complex", 3},
	{"critical", "Critical", 4},
}

var c08_accesses = []struct {
	name     string
	readOnly bool
}{
	{"write", false},
	{"read", true},
}

func c08_findDiag(err error, want spec.DiagCode) *spec.Diag {
	if err == nil {
		return nil
	}
	var dl spec.DiagList
	if errors.As(err, &dl) {
		for _, d := range dl {
			if d != nil && d.Code == want {
				return d
			}
		}
	}
	var d *spec.Diag
	if errors.As(err, &d) && d != nil && d.Code == want {
		return d
	}
	return nil
}

func c08_sampleGuideEntry() codegen.GuideEntry {
	return codegen.GuideEntry{
		Source: "fari 2\n",
		SHA256: "0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef",
		Rules: map[string]codegen.GuideRule{
			"implement/write/":        {Brief: "Exact empty tier wins.", Score: 12},
			"implement/write/trivial": {Brief: "Keep the edit local.", Score: 25},
			"implement/write/*":       {Brief: "Wildcard fallback.", Score: 50},
			"implement/read/*":        {Brief: "Inspect and report.", Score: 50},
			"design/write/*":          {Brief: "Define the constraint and its test.", Score: 90},
			"design/read/*":           {Brief: "Zero score grant.", Score: 0},
			"plan/write/*":            {Deny: "Do not edit during planning.", Score: 0},
			"plan/read/*":             {Brief: "Test the riskiest assumption.", Score: 50},
			"research/write/*":        {Brief: "Compare the evidence.", Score: 50},
			"research/read/*":         {Brief: "Compare the evidence.", Score: 50},
			"review/write/*":          {Brief: "Find a counterexample.", Score: 50},
			"review/read/*":           {Brief: "Find a counterexample.", Score: 50},
		},
	}
}

func c08_workVal(modName string, role c08_roleSpec, tier c08_tierSpec, readOnly bool) interp.Value {
	return interp.RecordVal(map[string]interp.Value{
		"role":      interp.CtorVal(spec.NominalID{Module: modName, Name: "Role"}, role.variant, role.tag),
		"tier":      interp.CtorVal(spec.NominalID{Module: modName, Name: "Tier"}, tier.variant, tier.tag),
		"read_only": interp.BoolVal(readOnly),
	})
}

func c08_summaryVal(modName, kindVariant string, tag uint32, body string) interp.Value {
	return interp.RecordVal(map[string]interp.Value{
		"kind": interp.CtorVal(spec.NominalID{Module: modName, Name: "AttentionKind"}, kindVariant, tag),
		"body": interp.StringVal(body),
	})
}

// c08_renderGuideFari4Source translates a legacy Nectere GuideEntry into a
// standalone Fari 4 source module matching docs/fari4/08-programs.md, placing
// exact tier arms (including Unspecified for "") before wildcard arms.
func c08_renderGuideFari4Source(entry codegen.GuideEntry) (string, error) {
	var b strings.Builder
	b.WriteString("fari 4\n\n")
	b.WriteString("export choice Role\n    Implement\n    Design\n    Plan\n    Research\n    Review\nend\n\n")
	b.WriteString("export choice Tier\n    Unspecified\n    Trivial\n    Standard\n    Complex\n    Critical\nend\n\n")
	b.WriteString("export record Work\n    role      : Role\n    tier      : Tier\n    read_only : Bool\nend\n\n")
	b.WriteString("export type Score = Range<0,100>\n")
	b.WriteString("export opaque Line = Utf8<1,1024> derives Data\n\n")
	b.WriteString("export choice Advice\n    Recommend(score: Score, brief: Line)\n    Decline(reason: Line)\nend\n\n")
	b.WriteString("export decision assignment(w: Work) -> Advice ! {}\n")
	b.WriteString("    return match w.role | w.tier | w.read_only\n")

	formatRHS := func(r codegen.GuideRule) (string, error) {
		hasDeny := r.Deny != ""
		hasBrief := r.Brief != ""
		if hasDeny == hasBrief {
			return "", fmt.Errorf("malformed guide rule: %+v", r)
		}
		if hasDeny {
			return fmt.Sprintf("Decline(line(%s))", strconv.Quote(r.Deny)), nil
		}
		return fmt.Sprintf("Recommend(%d, line(%s))", r.Score, strconv.Quote(r.Brief)), nil
	}

	for _, role := range c08_roles {
		for _, acc := range c08_accesses {
			prefix := role.legacy + "/" + acc.name + "/"
			boolLit := "false"
			if acc.readOnly {
				boolLit = "true"
			}
			exactCount := 0
			for _, tier := range c08_tiers {
				rule, ok := entry.Rules[prefix+tier.legacy]
				if !ok {
					continue
				}
				rhs, err := formatRHS(rule)
				if err != nil {
					return "", fmt.Errorf("%s%s: %w", prefix, tier.legacy, err)
				}
				fmt.Fprintf(&b, "        %s | %s | %s -> %s\n", role.variant, tier.variant, boolLit, rhs)
				exactCount++
			}
			if exactCount < len(c08_tiers) {
				rule, ok := entry.Rules[prefix+"*"]
				if !ok {
					return "", fmt.Errorf("missing wildcard rule %s*", prefix)
				}
				rhs, err := formatRHS(rule)
				if err != nil {
					return "", fmt.Errorf("%s*: %w", prefix, err)
				}
				fmt.Fprintf(&b, "        %s | _ | %s -> %s\n", role.variant, boolLit, rhs)
			}
		}
	}
	b.WriteString("    end\nend\n")
	return b.String(), nil
}

func c08_assertGofmtCanonical(t *testing.T, label string, src []byte) {
	t.Helper()
	formatted, err := format.Source(src)
	if err != nil {
		t.Fatalf("%s: format.Source failed: %v\n%s", label, err, src)
	}
	if !bytes.Equal(src, formatted) {
		t.Fatalf("%s: emitted Go is not gofmt-canonical", label)
	}
}

type c08_goPkgFiles struct {
	subdir string // "." for root package, or subdirectory name
	files  map[string][]byte
}

func c08_runGoModuleTests(t *testing.T, modPath string, pkgs []c08_goPkgFiles) {
	t.Helper()
	dir := t.TempDir()
	goMod := fmt.Sprintf("module %s\n\ngo 1.22\n", modPath)
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte(goMod), 0o600); err != nil {
		t.Fatalf("write go.mod: %v", err)
	}
	for _, pkg := range pkgs {
		pkgDir := dir
		if pkg.subdir != "" && pkg.subdir != "." {
			pkgDir = filepath.Join(dir, pkg.subdir)
			if err := os.MkdirAll(pkgDir, 0o700); err != nil {
				t.Fatalf("mkdir %s: %v", pkgDir, err)
			}
		}
		for name, content := range pkg.files {
			if err := os.WriteFile(filepath.Join(pkgDir, name), content, 0o600); err != nil {
				t.Fatalf("write %s: %v", name, err)
			}
		}
	}
	cmd := exec.Command("go", "test", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOPROXY=off", "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated Go module tests failed (%s): %v\n%s", modPath, err, out)
	}
}

func c08_sha256Hex(b []byte) string {
	sum := sha256.Sum256(b)
	return hex.EncodeToString(sum[:])
}

func c08_binderList(n int) string {
	parts := make([]string, n)
	for i := 0; i < n; i++ {
		parts[i] = fmt.Sprintf("T%d: Type", i)
	}
	return strings.Join(parts, ", ")
}

func c08_stripProofIDs(expr spec.ExprIR) {
	if expr == nil {
		return
	}
	switch e := expr.(type) {
	case *spec.IRPrim:
		e.ProofIDs = nil
		for _, a := range e.Args {
			c08_stripProofIDs(a)
		}
	case *spec.IRLet:
		c08_stripProofIDs(e.Value)
		c08_stripProofIDs(e.Body)
	case *spec.IRSeq:
		for _, s := range e.Steps {
			c08_stripProofIDs(s)
		}
	case *spec.IRIf:
		c08_stripProofIDs(e.Cond)
		c08_stripProofIDs(e.Then)
		c08_stripProofIDs(e.Else)
	case *spec.IRReturn:
		c08_stripProofIDs(e.Value)
	case *spec.IRCtor:
		for _, a := range e.Args {
			c08_stripProofIDs(a)
		}
	case *spec.IRApply:
		c08_stripProofIDs(e.Callee)
		for _, a := range e.Args {
			c08_stripProofIDs(a)
		}
	case *spec.IRCoerce:
		c08_stripProofIDs(e.Value)
	}
}

// --- Chapter 08 conformance cases (T08-01..T08-11) ---

func c08_t08_01(t *testing.T, tc CatalogCase) {
	src := "fari 4\n\n" + c08_guideTypesSrc + `
decision zero_grant() -> Advice ! {}
    return Recommend(0, line("valid line"))
end

decision max_grant() -> Advice ! {}
    return Recommend(100, line("valid line"))
end

decision declined() -> Advice ! {}
    return Decline(line("valid line"))
end
`
	mod := assertAdmitSource(t, tc, src, defaultProf())
	if !mod.Admission.Admitted || !mod.Admission.Rechecked || !mod.Admission.ProofsOK {
		t.Fatalf("%s: expected admitted+rechecked+proofs_ok, got %+v", tc.ID, mod.Admission)
	}

	resZero, err := fari4.PlayWithArgs([]byte(src), "zero_grant", nil, defaultProf())
	if err != nil {
		t.Fatalf("%s: PlayWithArgs(zero_grant): %v", tc.ID, err)
	}
	if resZero.Value.Kind != interp.ValCtor || resZero.Value.Variant != "Recommend" || len(resZero.Value.Elems) != 2 {
		t.Fatalf("%s: expected Recommend(0, line), got %+v", tc.ID, resZero.Value)
	}
	if resZero.Value.Elems[0].Uint != 0 || resZero.Value.Elems[1].Str != "valid line" {
		t.Fatalf("%s: unexpected Recommend fields: %+v", tc.ID, resZero.Value.Elems)
	}

	resDecl, err := fari4.PlayWithArgs([]byte(src), "declined", nil, defaultProf())
	if err != nil {
		t.Fatalf("%s: PlayWithArgs(declined): %v", tc.ID, err)
	}
	if resDecl.Value.Variant != "Decline" || resDecl.Value.Variant == resZero.Value.Variant {
		t.Fatalf("%s: zero-score Recommend must remain distinct from Decline: zero=%+v decl=%+v", tc.ID, resZero.Value, resDecl.Value)
	}

	// Legacy adapter keeps Recommend(0) -> ("grant", 0) distinct from Decline -> ("deny", 0).
	entry := c08_sampleGuideEntry()
	adv0, err := codegen.EvalGuideAdapter(entry, "design", true, "standard")
	if err != nil {
		t.Fatalf("%s: EvalGuideAdapter(design/read/standard): %v", tc.ID, err)
	}
	advD, err := codegen.EvalGuideAdapter(entry, "plan", false, "standard")
	if err != nil {
		t.Fatalf("%s: EvalGuideAdapter(plan/write/standard): %v", tc.ID, err)
	}
	if adv0.Tag != codegen.GuideAdviceRecommend || adv0.Score != 0 || advD.Tag != codegen.GuideAdviceDecline {
		t.Fatalf("%s: expected distinct Recommend(0) vs Decline, got %+v vs %+v", tc.ID, adv0, advD)
	}
	tag0, score0, _, err := adv0.LegacyBoundary()
	if err != nil || tag0 != "grant" || score0 != 0 {
		t.Fatalf("%s: LegacyBoundary(Recommend(0)) = (%q, %d, %v), want (grant, 0, nil)", tc.ID, tag0, score0, err)
	}
	tagD, scoreD, _, err := advD.LegacyBoundary()
	if err != nil || tagD != "deny" || scoreD != 0 {
		t.Fatalf("%s: LegacyBoundary(Decline) = (%q, %d, %v), want (deny, 0, nil)", tc.ID, tagD, scoreD, err)
	}
}

func c08_t08_02(t *testing.T, tc CatalogCase) {
	// Nearest valid: score 100.
	validSrc := "fari 4\n\n" + c08_guideTypesSrc + `
decision ok100() -> Advice ! {}
    return Recommend(100, line("valid line"))
end
`
	assertAdmitSource(t, tc, validSrc, defaultProf())

	// Rejected: score 101 -> F4-BOUND.
	badSrc := "fari 4\n\n" + c08_guideTypesSrc + `
decision bad101() -> Advice ! {}
    return Recommend(101, line("valid line"))
end
`
	assertRejectSource(t, tc, badSrc, defaultProf())

	badAdvice := codegen.GuideAdvice{Tag: codegen.GuideAdviceRecommend, Score: 101, Reason: "valid line"}
	if badAdvice.IsValid() {
		t.Fatalf("%s: GuideAdvice with score 101 must be invalid", tc.ID)
	}
}

func c08_t08_03(t *testing.T, tc CatalogCase) {
	// Nearest valid: Decline(line).
	validSrc := "fari 4\n\n" + c08_guideTypesSrc + `
decision ok_decline() -> Advice ! {}
    return Decline(line("valid line"))
end
`
	assertAdmitSource(t, tc, validSrc, defaultProf())

	// Rejected: Decline(0, line) -> F4-TYPE (constructor accepts no score).
	badSrc := "fari 4\n\n" + c08_guideTypesSrc + `
decision bad_decline() -> Advice ! {}
    return Decline(0, line("valid line"))
end
`
	assertRejectSource(t, tc, badSrc, defaultProf())
}

func c08_t08_04(t *testing.T, tc CatalogCase) {
	// Nearest valid: complete 5x5x2 Chapter 08 guide (50/50 covered).
	mod := assertAdmitSource(t, tc, c08_ch08GuideSrc, defaultProf())
	found50 := false
	for _, cs := range mod.Explain.CoverageSummaries {
		if cs.TotalTuples == 50 && cs.Covered == 50 && cs.Exhaustive {
			found50 = true
		}
	}
	if !found50 {
		t.Fatalf("%s: expected exhaustive 50/50 coverage summary for full guide, got %+v", tc.ID, mod.Explain.CoverageSummaries)
	}

	// Remove the Implement wildcard write arm -> 4 missing, including Standard write.
	const targetArm = "        Implement | _       | false -> Recommend(50, line(\"Protect the invariant.\"))\n"
	badSrc := strings.Replace(c08_ch08GuideSrc, targetArm, "", 1)
	if badSrc == c08_ch08GuideSrc {
		t.Fatalf("%s: failed to remove target Implement wildcard write arm from fixture", tc.ID)
	}

	_, err := fari4.CheckWithProfile([]byte(badSrc), tc.ID+".fari", defaultProf())
	assertRejectErr(t, tc, err)

	d := c08_findDiag(err, spec.ErrCover)
	if d == nil {
		t.Fatalf("%s: missing F4-COVER diagnostic in %v", tc.ID, err)
	}
	if !strings.Contains(d.Message, "4 of 50") {
		t.Fatalf("%s: expected F4-COVER message to report 4 of 50 uncovered, got %q", tc.ID, d.Message)
	}
	if !strings.Contains(d.Witness, "Implement") || !strings.Contains(d.Witness, "Standard") || !strings.Contains(d.Witness, "false") {
		t.Fatalf("%s: expected F4-COVER witness to include Implement Standard write, got %q", tc.ID, d.Witness)
	}

	// Independently confirm via bounds.CheckCoverage that all 4 uncovered tiers match.
	cols := []spec.CoverageColumn{
		{Name: "Role", Variants: []spec.CoverageVariant{
			{Name: "Implement"}, {Name: "Design"}, {Name: "Plan"}, {Name: "Research"}, {Name: "Review"},
		}},
		{Name: "Tier", Variants: []spec.CoverageVariant{
			{Name: "Unspecified"}, {Name: "Trivial"}, {Name: "Standard"}, {Name: "Complex"}, {Name: "Critical"},
		}},
		{Name: "Bool", IsBool: true},
	}
	ctor := func(n string) spec.Pattern { return &spec.CtorPat{Name: n} }
	wild := &spec.WildPat{}
	bLit := func(v bool) spec.Pattern { return &spec.LitPat{Expr: &spec.BoolLitExpr{Value: v}} }
	rows := []spec.CoverageRow{
		{Index: 0, Patterns: []spec.Pattern{ctor("Design"), wild, wild}},
		{Index: 1, Patterns: []spec.Pattern{ctor("Implement"), wild, bLit(true)}},
		{Index: 2, Patterns: []spec.Pattern{ctor("Implement"), ctor("Trivial"), bLit(false)}},
		{Index: 3, Patterns: []spec.Pattern{ctor("Plan"), wild, wild}},
		{Index: 4, Patterns: []spec.Pattern{ctor("Research"), wild, wild}},
		{Index: 5, Patterns: []spec.Pattern{ctor("Review"), wild, wild}},
	}
	covRes, covDiags := bounds.CheckCoverage(cols, rows, defaultProf(), spec.Span{File: tc.ID + ".fari"})
	if covRes.Exhaustive || covRes.TotalTuples != 50 || covRes.Covered != 46 || covRes.MissingCount != 4 || len(covRes.Witnesses) != 4 {
		t.Fatalf("%s: unexpected coverage result: %+v", tc.ID, covRes)
	}
	if len(covDiags) != 1 || covDiags[0].Code != spec.ErrCover {
		t.Fatalf("%s: expected single F4-COVER from CheckCoverage, got %v", tc.ID, covDiags)
	}
	joined := strings.Join(covRes.Witnesses, "\n")
	for _, wantTier := range []string{"Unspecified", "Standard", "Complex", "Critical"} {
		if !strings.Contains(joined, wantTier) {
			t.Fatalf("%s: expected missing witness for tier %s in %v", tc.ID, wantTier, covRes.Witnesses)
		}
	}
	if strings.Contains(joined, "Trivial") {
		t.Fatalf("%s: Trivial write must remain covered, got witnesses %v", tc.ID, covRes.Witnesses)
	}
}

func c08_t08_05(t *testing.T, tc CatalogCase) {
	entry := c08_sampleGuideEntry()
	// Verify empty tier maps to Unspecified and exact empty entry beats wildcard.
	tier, err := codegen.ParseGuideTier("")
	if err != nil || tier != codegen.GuideTierUnspecified {
		t.Fatalf("%s: ParseGuideTier(\"\") = (%v, %v), want (Unspecified, nil)", tc.ID, tier, err)
	}

	exactAdv, err := codegen.EvalGuideAdapter(entry, "implement", false, "")
	if err != nil {
		t.Fatalf("%s: EvalGuideAdapter(empty tier): %v", tc.ID, err)
	}
	if exactAdv.Tag != codegen.GuideAdviceRecommend || exactAdv.Score != 12 || exactAdv.Reason != "Exact empty tier wins." {
		t.Fatalf("%s: expected exact empty tier rule (12), got %+v", tc.ID, exactAdv)
	}

	// Nearest contrast: standard tier falls through to wildcard (50).
	wildAdv, err := codegen.EvalGuideAdapter(entry, "implement", false, "standard")
	if err != nil {
		t.Fatalf("%s: EvalGuideAdapter(standard tier): %v", tc.ID, err)
	}
	if wildAdv.Tag != codegen.GuideAdviceRecommend || wildAdv.Score != 50 || wildAdv.Reason != "Wildcard fallback." {
		t.Fatalf("%s: expected wildcard fallback (50), got %+v", tc.ID, wildAdv)
	}

	// Also verify translated Fari 4 source through full CheckWithProfile + PlayWithArgs.
	src, err := c08_renderGuideFari4Source(entry)
	if err != nil {
		t.Fatalf("%s: render guide: %v", tc.ID, err)
	}
	assertAdmitSource(t, tc, src, defaultProf())

	resExact, err := fari4.PlayWithArgs([]byte(src), "assignment", []interp.Value{
		c08_workVal("main", c08_roles[0], c08_tiers[0], false),
	}, defaultProf())
	if err != nil {
		t.Fatalf("%s: PlayWithArgs(Unspecified): %v", tc.ID, err)
	}
	if resExact.Value.Variant != "Recommend" || resExact.Value.Elems[0].Uint != 12 || resExact.Value.Elems[1].Str != "Exact empty tier wins." {
		t.Fatalf("%s: PlayWithArgs(Unspecified) = %+v, want Recommend(12, Exact empty tier wins.)", tc.ID, resExact.Value)
	}

	resWild, err := fari4.PlayWithArgs([]byte(src), "assignment", []interp.Value{
		c08_workVal("main", c08_roles[0], c08_tiers[2], false),
	}, defaultProf())
	if err != nil {
		t.Fatalf("%s: PlayWithArgs(Standard): %v", tc.ID, err)
	}
	if resWild.Value.Variant != "Recommend" || resWild.Value.Elems[0].Uint != 50 || resWild.Value.Elems[1].Str != "Wildcard fallback." {
		t.Fatalf("%s: PlayWithArgs(Standard) = %+v, want Recommend(50, Wildcard fallback.)", tc.ID, resWild.Value)
	}
}

func c08_t08_06(t *testing.T, tc CatalogCase) {
	// Include a rule matching "unknown_role/write/*" to prove the closed adapter
	// rejects unknown inputs at the boundary before consulting any decision rule.
	entry := c08_sampleGuideEntry()
	entry.Rules["unknown_role/write/*"] = codegen.GuideRule{Brief: "must never be reached", Score: 99}
	entry.Rules["implement/write/bogus_tier"] = codegen.GuideRule{Brief: "must never be reached", Score: 99}

	if r, err := codegen.ParseGuideRole("unknown_role"); err == nil || r.IsValid() {
		t.Fatalf("%s: ParseGuideRole(unknown_role) = (%v, %v), want error", tc.ID, r, err)
	}
	if r, err := codegen.ParseGuideRole(""); err == nil || r.IsValid() {
		t.Fatalf("%s: ParseGuideRole(\"\") = (%v, %v), want error", tc.ID, r, err)
	}
	if adv, err := codegen.EvalGuideAdapter(entry, "unknown_role", false, "standard"); err == nil || adv.IsValid() {
		t.Fatalf("%s: expected unknown role rejection before decision, got (%+v, nil)", tc.ID, adv)
	}
	if adv, err := codegen.EvalGuideAdapter(entry, "implement", false, "bogus_tier"); err == nil || adv.IsValid() {
		t.Fatalf("%s: expected unknown tier rejection before decision, got (%+v, nil)", tc.ID, adv)
	}

	// Nearest valid: known role and tier succeed.
	if adv, err := codegen.EvalGuideAdapter(entry, "review", true, "critical"); err != nil || !adv.IsValid() {
		t.Fatalf("%s: valid role/tier failed: (%+v, %v)", tc.ID, adv, err)
	}

	// Also verify generated Go library rejects zero-value and out-of-range Role/Tier.
	libSrc, err := fari4.CompileGoLibrary([]byte(c08_ch08GuideSrc), codegen.LibraryOptions{
		Package:       "boundaryguide",
		OptimizeTable: true,
	}, defaultProf())
	if err != nil {
		t.Fatalf("%s: CompileGoLibrary: %v", tc.ID, err)
	}
	c08_assertGofmtCanonical(t, tc.ID, libSrc)
	driver := `package boundaryguide

import "testing"

func TestClosedBoundary(t *testing.T) {
	if _, err := Assignment(Work{}); err == nil {
		t.Fatal("expected zero-value Work{} rejection")
	}
	if _, err := NewWork(Role(0), TierStandard, false); err == nil {
		t.Fatal("expected Role(0) rejection")
	}
	if _, err := NewWork(Role(99), TierStandard, false); err == nil {
		t.Fatal("expected out-of-range Role(99) rejection")
	}
	if _, err := NewWork(RoleImplement, Tier(99), false); err == nil {
		t.Fatal("expected out-of-range Tier(99) rejection")
	}
	w, err := NewWork(RoleImplement, TierStandard, false)
	if err != nil {
		t.Fatalf("valid NewWork failed: %v", err)
	}
	if adv, err := Assignment(w); err != nil || adv.Tag() != AdviceTagRecommend {
		t.Fatalf("valid Assignment failed: (%+v, %v)", adv, err)
	}
}
`
	c08_runGoModuleTests(t, "example.com/boundaryguide", []c08_goPkgFiles{
		{subdir: ".", files: map[string][]byte{"guide.go": libSrc, "guide_test.go": []byte(driver)}},
	})
}

func c08_t08_07(t *testing.T, tc CatalogCase) {
	prof := defaultProf()
	if prof.Wire.Tickets != 65536 {
		t.Fatalf("%s: expected reference profile total ticket cap 65536, got %d", tc.ID, prof.Wire.Tickets)
	}

	src := `fari 4

refrain hedge_ok() -> Result<exists P: Scope . Reservation<P,65536>, Refusal> ! {}
    return plan_hedge(63, 3, 342)
end
`
	mod := assertAdmitSource(t, tc, src, prof)
	if !mod.Admission.Admitted || !mod.Admission.Rechecked || !mod.Admission.ProofsOK {
		t.Fatalf("%s: expected admitted module, got %+v", tc.ID, mod.Admission)
	}
	if got := mod.Explain.CostContributors["hedge_nodes"]; got != "1024" {
		t.Fatalf("%s: hedge_nodes = %q, want 1024", tc.ID, got)
	}
	if got := mod.Explain.CostContributors["hedge_tickets"]; got != "65536" {
		t.Fatalf("%s: hedge_tickets = %q, want 65536", tc.ID, got)
	}

	// Verify exact planner arithmetic and linear reservation conservation.
	nodes, tickets, fits := bounds.EvalHedgeBound(63, 3, 342, uint64(prof.Wire.Tickets))
	if nodes != 1024 || tickets != 65536 || !fits {
		t.Fatalf("%s: EvalHedgeBound(63,3,342,65536) = (%d, %d, %v), want (1024, 65536, true)", tc.ID, nodes, tickets, fits)
	}
	res, diag := bounds.PlanHedge(63, 3, 342, uint64(prof.Wire.Tickets), spec.Span{File: tc.ID + ".fari"})
	if diag != nil || res == nil || res.Nodes != 1024 || res.Tickets != 65536 || res.Remaining != 65536 {
		t.Fatalf("%s: PlanHedge failed: res=%+v diag=%v", tc.ID, res, diag)
	}
	slice, sdiag := res.Split(64, spec.Span{File: tc.ID + ".fari"})
	if sdiag != nil || slice.Remaining != 64 || res.Remaining != 65472 || res.Spent != 64 {
		t.Fatalf("%s: Split conservation failed: slice=%+v res=%+v diag=%v", tc.ID, slice, res, sdiag)
	}
	if slice.PlanID != res.PlanID {
		t.Fatalf("%s: split slice lost plan identity: %q != %q", tc.ID, slice.PlanID, res.PlanID)
	}
	released := res.Finish()
	if released != 65472 || res.Remaining != 0 || res.Spent != 64 || !res.Finished {
		t.Fatalf("%s: Finish must release unused slots without refunding spent: released=%d res=%+v", tc.ID, released, res)
	}
}

func c08_t08_08(t *testing.T, tc CatalogCase) {
	prof := defaultProf()
	// Nearest valid: D=342 -> 65536 tickets.
	validSrc := `fari 4

refrain hedge_ok() -> Result<exists P: Scope . Reservation<P,65536>, Refusal> ! {}
    return plan_hedge(63, 3, 342)
end
`
	assertAdmitSource(t, tc, validSrc, prof)

	// Rejected: D=343 -> 1027 nodes, 65728 tickets -> F4-BUDGET.
	badSrc := `fari 4

refrain hedge_over() -> Result<exists P: Scope . Reservation<P,65728>, Refusal> ! {}
    return plan_hedge(63, 3, 343)
end
`
	_, err := fari4.CheckWithProfile([]byte(badSrc), tc.ID+".fari", prof)
	assertRejectErr(t, tc, err)
	d := c08_findDiag(err, spec.ErrBudget)
	if d == nil || !strings.Contains(d.Message, "65728") || !strings.Contains(d.Message, "1027") {
		t.Fatalf("%s: expected F4-BUDGET citing 65728 tickets and 1027 nodes, got %v", tc.ID, err)
	}

	nodes, tickets, fits := bounds.EvalHedgeBound(63, 3, 343, uint64(prof.Wire.Tickets))
	if nodes != 1027 || tickets != 65728 || fits {
		t.Fatalf("%s: EvalHedgeBound(63,3,343,65536) = (%d, %d, %v), want (1027, 65728, false)", tc.ID, nodes, tickets, fits)
	}
	res, diag := bounds.PlanHedge(63, 3, 343, uint64(prof.Wire.Tickets), spec.Span{File: tc.ID + ".fari"})
	if res != nil {
		t.Fatalf("%s: expected nil reservation on over-budget hedge, got %+v", tc.ID, res)
	}
	assertRejectDiag(t, tc, diag)
	if !strings.Contains(diag.Message, "65728") {
		t.Fatalf("%s: PlanHedge diag missing 65728: %v", tc.ID, diag)
	}
}

func c08_attentionCfg() codegen.AttentionWindowConfig {
	return codegen.AttentionWindowConfig{
		WindowBytes:    16,
		OverlapBytes:   7,
		StrideBytes:    9,
		MaxPhraseBytes: 8,
		Phrases:        []string{"question", "approve?", "proceed?"},
	}
}

func c08_t08_09(t *testing.T, tc CatalogCase) {
	libProf := defaultProf()
	libProf.Target = spec.TargetGoLibrary
	mod := assertAdmitSource(t, tc, c08_attentionSrc, libProf)

	// Answered question stays suppressed (false) even when body matches a question.
	resAns, err := fari4.PlayWithArgs([]byte(c08_attentionSrc), "actionable", []interp.Value{
		c08_summaryVal(mod.Module, "QuestionAnswered", 0, "Should we proceed?"),
	}, defaultProf())
	if err != nil {
		t.Fatalf("%s: PlayWithArgs(QuestionAnswered): %v", tc.ID, err)
	}
	if resAns.Value.Kind != interp.ValBool || resAns.Value.Bool {
		t.Fatalf("%s: QuestionAnswered with matching text = %+v, want false", tc.ID, resAns.Value)
	}

	// Nearest contrast: Other with the same text is actionable (true).
	resOther, err := fari4.PlayWithArgs([]byte(c08_attentionSrc), "actionable", []interp.Value{
		c08_summaryVal(mod.Module, "Other", 2, "Should we proceed?"),
	}, defaultProf())
	if err != nil {
		t.Fatalf("%s: PlayWithArgs(Other): %v", tc.ID, err)
	}
	if resOther.Value.Kind != interp.ValBool || !resOther.Value.Bool {
		t.Fatalf("%s: Other with matching text = %+v, want true", tc.ID, resOther.Value)
	}

	// Windowed attention adapter agrees.
	cfg := c08_attentionCfg()
	if got, err := codegen.EvalAttentionWindowed("question_answered", "Should we proceed? approve?", cfg); err != nil || got {
		t.Fatalf("%s: EvalAttentionWindowed(question_answered) = (%v, %v), want (false, nil)", tc.ID, got, err)
	}
	if got, err := codegen.EvalAttentionWindowed("other", "Should we proceed? approve?", cfg); err != nil || !got {
		t.Fatalf("%s: EvalAttentionWindowed(other) = (%v, %v), want (true, nil)", tc.ID, got, err)
	}

	// Generated Go library agrees on both T08-09 and nearest contrast.
	goSrc, diag := codegen.EmitGoLibrary(mod, codegen.LibraryOptions{Package: "attn"})
	if diag != nil {
		t.Fatalf("%s: EmitGoLibrary: %v", tc.ID, diag)
	}
	c08_assertGofmtCanonical(t, tc.ID, goSrc)
	driver := `package attn

import "testing"

func TestActionable(t *testing.T) {
	sAns, err := NewSummary(AttentionKindQuestionAnswered, "Should we proceed?")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Actionable(sAns); err != nil || got {
		t.Fatalf("QuestionAnswered = (%v, %v), want (false, nil)", got, err)
	}
	sOther, err := NewSummary(AttentionKindOther, "Should we proceed?")
	if err != nil {
		t.Fatal(err)
	}
	if got, err := Actionable(sOther); err != nil || !got {
		t.Fatalf("Other = (%v, %v), want (true, nil)", got, err)
	}
}
`
	c08_runGoModuleTests(t, "example.com/attn", []c08_goPkgFiles{
		{subdir: ".", files: map[string][]byte{"attn.go": goSrc, "attn_test.go": []byte(driver)}},
	})
}

func c08_t08_10(t *testing.T, tc CatalogCase) {
	mod := assertAdmitSource(t, tc, c08_attentionSrc, defaultProf())

	// PendingPermission with empty text -> true.
	resPend, err := fari4.PlayWithArgs([]byte(c08_attentionSrc), "actionable", []interp.Value{
		c08_summaryVal(mod.Module, "PendingPermission", 1, ""),
	}, defaultProf())
	if err != nil {
		t.Fatalf("%s: PlayWithArgs(PendingPermission): %v", tc.ID, err)
	}
	if resPend.Value.Kind != interp.ValBool || !resPend.Value.Bool {
		t.Fatalf("%s: PendingPermission with empty body = %+v, want true", tc.ID, resPend.Value)
	}

	// Nearest contrast: Other with empty text -> false.
	resOther, err := fari4.PlayWithArgs([]byte(c08_attentionSrc), "actionable", []interp.Value{
		c08_summaryVal(mod.Module, "Other", 2, ""),
	}, defaultProf())
	if err != nil {
		t.Fatalf("%s: PlayWithArgs(Other, empty): %v", tc.ID, err)
	}
	if resOther.Value.Kind != interp.ValBool || resOther.Value.Bool {
		t.Fatalf("%s: Other with empty body = %+v, want false", tc.ID, resOther.Value)
	}

	// Windowed adapter agrees and enforces whole-field kind assignment.
	cfg := c08_attentionCfg()
	if got, err := codegen.EvalAttentionWindowed("pending_permission", "", cfg); err != nil || !got {
		t.Fatalf("%s: EvalAttentionWindowed(pending_permission, empty) = (%v, %v), want (true, nil)", tc.ID, got, err)
	}
	if got, err := codegen.EvalAttentionWindowed("other", "", cfg); err != nil || got {
		t.Fatalf("%s: EvalAttentionWindowed(other, empty) = (%v, %v), want (false, nil)", tc.ID, got, err)
	}
	if got, err := codegen.EvalAttentionWindowed("other", "pending_permission", cfg); err != nil || got {
		t.Fatalf("%s: body fragment must not masquerade as PendingPermission: (%v, %v)", tc.ID, got, err)
	}
}

func c08_t08_11(t *testing.T, tc CatalogCase) {
	// Nearest valid: Owner<S>, explicit Start<S>, and CaptureDecision with record<S> effect.
	validSrc := `fari 4

refrain open_ok<S: Scope>(ow: Owner<S>, st: Start<S>, dec: CaptureDecision) -> Result<Writer<S>, Refusal> ! {record<S>}
    return open_writer(ow, st, dec)
end
`
	assertAdmitSource(t, tc, validSrc, defaultProf())

	// Rejected: policy decision present, explicit Start<S> missing -> F4-AUTH.
	missingStartSrc := `fari 4

refrain open_no_start<S: Scope>(ow: Owner<S>, dec: CaptureDecision) -> Result<Writer<S>, Refusal> ! {record<S>}
    return open_writer(ow, dec)
end
`
	assertRejectSource(t, tc, missingStartSrc, defaultProf())

	// Rejected: substituting a CaptureDecision for Start<S> -> F4-AUTH.
	wrongSecondArgSrc := `fari 4

refrain open_fake_start<S: Scope>(ow: Owner<S>, dec: CaptureDecision) -> Result<Writer<S>, Refusal> ! {record<S>}
    return open_writer(ow, dec, dec)
end
`
	assertRejectSource(t, tc, wrongSecondArgSrc, defaultProf())

	// Runtime recording standing lifecycle: granted policy without Start -> F4-AUTH.
	sp := spec.Span{File: tc.ID + ".fari"}
	scope := spec.ScopeID("rec-session")
	dec := sessions.DecideRecording(
		sessions.RecordingPrefs{Enabled: true, Instructions: true, PrivateExchanges: false},
		sessions.RecordingFacts{OwnerBound: true, PrivateTurn: false},
	)
	if !dec.Allowed {
		t.Fatalf("%s: expected recording policy grant, got %+v", tc.ID, dec)
	}
	owner := &sessions.OwnerHandle{Scope: scope, Active: true}
	writer, diag := sessions.OpenRecording(owner, nil, dec, sp)
	if writer != nil {
		t.Fatalf("%s: expected nil writer when Start is missing, got %+v", tc.ID, writer)
	}
	assertRejectDiag(t, tc, diag)

	// With explicit Start, opening succeeds and consumes Start once.
	start := &sessions.StartToken{Scope: scope}
	writer, diag = sessions.OpenRecording(owner, start, dec, sp)
	if diag != nil || writer == nil || !start.Consumed {
		t.Fatalf("%s: OpenRecording with valid Start failed: writer=%+v start=%+v diag=%v", tc.ID, writer, start, diag)
	}
	if _, diag = sessions.OpenRecording(owner, start, dec, sp); diag == nil || diag.Code != spec.ErrUse {
		t.Fatalf("%s: reusing consumed Start must fail with F4-USE, got %v", tc.ID, diag)
	}
	if sealed, _, fdiag := writer.Finish(sp); fdiag != nil || !sealed {
		t.Fatalf("%s: writer.Finish failed: sealed=%v diag=%v", tc.ID, sealed, fdiag)
	}
}

// --- Chapter 09 conformance cases (T09-01..T09-04) ---

func c08_t09_01(t *testing.T, tc CatalogCase) {
	prof := defaultProf()
	if prof.MaxStaticBinders != 32 {
		t.Fatalf("%s: expected reference profile MaxStaticBinders=32, got %d", tc.ID, prof.MaxStaticBinders)
	}

	// Nearest valid: 32 static binders admitted.
	okSrc := fmt.Sprintf("fari 4\n\nrefrain ok32<%s>() -> Unit ! {}\n    return ()\nend\n", c08_binderList(32))
	assertAdmitSource(t, tc, okSrc, prof)

	// Rejected: 33 static binders on refrain -> F4-LIMIT.
	badRefrainSrc := fmt.Sprintf("fari 4\n\nrefrain bad33<%s>() -> Unit ! {}\n    return ()\nend\n", c08_binderList(33))
	assertRejectSource(t, tc, badRefrainSrc, prof)

	// Rejected: 33 static binders on type declaration -> F4-LIMIT.
	badTypeSrc := fmt.Sprintf("fari 4\n\ntype Bad33<%s> = Bool\n", c08_binderList(33))
	assertRejectSource(t, tc, badTypeSrc, prof)

	// Kernel recheck also enforces the 32 binder cap independently.
	binders := make([]spec.Binder, 33)
	for i := range binders {
		binders[i] = spec.Binder{Name: fmt.Sprintf("T%d", i), Kind: spec.Kind{Tag: spec.KindType}}
	}
	badMod := &spec.ModuleIR{
		Module:  "t0901_ir",
		Profile: prof,
		Refrains: []spec.RefrainIR{{
			Name:   "bad33_ir",
			Params: binders,
			Ret:    &spec.TPrim{Kind: spec.PrimUnit},
			Body: &spec.IRReturn{
				Value: &spec.IRConst{Kind: spec.ConstUnit, Type: &spec.TPrim{Kind: spec.PrimUnit}},
				Type:  &spec.TPrim{Kind: spec.PrimUnit},
			},
		}},
	}
	assertRejectErr(t, tc, fari4.VerifyModule(badMod))
}

func c08_t09_02(t *testing.T, tc CatalogCase) {
	prof := defaultProf()
	src := `fari 4

refrain second_of_first(xs: Window<Bool,32>, ys: Window<Bool,32>) -> Option<Bool> ! {}
    if len(xs) >= 2
        if len(ys) >= 2
            return Some(at(xs, 1))
        end
    end
    return None
end
`
	mod := assertAdmitSource(t, tc, src, prof)
	if len(mod.Proofs) == 0 {
		t.Fatalf("%s: expected at least one embedded ProofCert for at(xs, 1)", tc.ID)
	}
	if err := fari4.VerifyModule(mod); err != nil {
		t.Fatalf("%s: baseline VerifyModule failed: %v", tc.ID, err)
	}

	origCert := mod.Proofs[0]

	// Tamper 1: mutate the goal on the existing certificate to reference ys -> F4-PROOF.
	tampered1 := *mod
	tampered1.Proofs = append([]spec.ProofCert(nil), mod.Proofs...)
	tampered1.Proofs[0].Goal = spec.CLt(spec.NatConst(1), spec.NatVar("len#ys"))
	assertRejectErr(t, tc, fari4.VerifyModule(&tampered1))
	if tampered1.Admission.ProofsOK || tampered1.Admission.Rechecked {
		t.Fatalf("%s: tamper 1 must set ProofsOK=false and Rechecked=false, got %+v", tc.ID, tampered1.Admission)
	}

	// Tamper 2: substitute a self-consistent, locally valid ProofCert for the OTHER
	// input witness ys (even though len(ys) >= 2 holds in scope) -> F4-PROOF.
	prover := bounds.NewProver()
	otherPrem := []spec.Constraint{spec.CGeq(spec.NatVar("len#ys"), spec.NatConst(2))}
	otherGoal := spec.CLt(spec.NatConst(1), spec.NatVar("len#ys"))
	forged, ok, pdiag := prover.Prove(otherPrem, otherGoal, prof, spec.Span{File: tc.ID + ".fari"})
	if !ok || pdiag != nil {
		t.Fatalf("%s: failed to construct locally valid ys proof: ok=%v diag=%v", tc.ID, ok, pdiag)
	}
	if vdiag := prover.VerifyProof(forged, prof); vdiag != nil {
		t.Fatalf("%s: forged ys proof should be locally valid, got %v", tc.ID, vdiag)
	}
	forged.ID = origCert.ID

	tampered2 := *mod
	tampered2.Proofs = append([]spec.ProofCert(nil), mod.Proofs...)
	tampered2.Proofs[0] = forged
	assertRejectErr(t, tc, fari4.VerifyModule(&tampered2))
	if tampered2.Admission.ProofsOK || tampered2.Admission.Rechecked {
		t.Fatalf("%s: tamper 2 must reject swapped-witness proof, got %+v", tc.ID, tampered2.Admission)
	}

	// Tamper 3: strip ProofIDs from a freshly checked module -> F4-PROOF.
	mod3 := assertAdmitSource(t, tc, src, prof)
	c08_stripProofIDs(mod3.Refrains[0].Body)
	assertRejectErr(t, tc, fari4.VerifyModule(mod3))
}

func c08_t09_03(t *testing.T, tc CatalogCase) {
	prof := defaultProf()
	// Nearest valid: pure decision compiles to Go library.
	pureSrc := `fari 4

export decision allow() -> Bool ! {}
    return true
end
`
	if _, err := fari4.CompileGoLibrary([]byte(pureSrc), codegen.LibraryOptions{Package: "pureok"}, prof); err != nil {
		t.Fatalf("%s: pure CompileGoLibrary failed: %v", tc.ID, err)
	}

	libProf := prof
	libProf.Target = spec.TargetGoLibrary

	// Negative 1: top-level live stream frame send (admitted under check, rejected by library).
	t.Run("stream_send", func(t *testing.T) {
		streamSrc := `fari 4
m = a <say><01><02>
`
		streamMod := assertAdmitSource(t, tc, streamSrc, prof)
		assertRejectSource(t, tc, streamSrc, libProf)
		_, err := fari4.CompileGoLibrary([]byte(streamSrc), codegen.LibraryOptions{Package: "badstream"}, prof)
		assertRejectErr(t, tc, err)
		_, diag := codegen.EmitGoLibrary(streamMod, codegen.LibraryOptions{Package: "badstream"})
		assertRejectDiag(t, tc, diag)
	})

	// Negative 2: refrain declaring live send<S> effect via submit (discharged in using).
	t.Run("send_effect_using", func(t *testing.T) {
		sendUsingSrc := `fari 4

export refrain live_send_using<S: Scope>(pm: SendPermit<S>) -> Unit ! {send<S>}
    using t = submit(true, pm)
    end
    return ()
end
`
		sendMod := assertAdmitSource(t, tc, sendUsingSrc, prof)
		assertRejectSource(t, tc, sendUsingSrc, libProf)
		_, err := fari4.CompileGoLibrary([]byte(sendUsingSrc), codegen.LibraryOptions{Package: "badsendusing"}, prof)
		assertRejectErr(t, tc, err)
		_, diag := codegen.EmitGoLibrary(sendMod, codegen.LibraryOptions{Package: "badsendusing"})
		assertRejectDiag(t, tc, diag)
	})

	// Negative 3: refrain returning submit(true, pm) as Ticket<S, Bool> (matching
	// wire/fari4/core/recheck_test.go:199-208). Rejected under TargetGoLibrary with
	// F4-TARGET, and must also be admitted under TargetCheck so EmitGoLibrary can
	// reject it with F4-TARGET rather than failing Recheck with F4-TYPE on the
	// fresh ticket ID synthesized by core/builtins.go:1085.
	t.Run("send_effect_return_ticket", func(t *testing.T) {
		sendRefrainSrc := `fari 4

export refrain live_send<S: Scope>(pm: SendPermit<S>) -> Ticket<S, Bool> ! {send<S>}
    return submit(true, pm)
end
`
		assertRejectSource(t, tc, sendRefrainSrc, libProf)
		_, err := fari4.CompileGoLibrary([]byte(sendRefrainSrc), codegen.LibraryOptions{Package: "badsend"}, prof)
		assertRejectErr(t, tc, err)
		sendMod := assertAdmitSource(t, tc, sendRefrainSrc, prof)
		_, diag := codegen.EmitGoLibrary(sendMod, codegen.LibraryOptions{Package: "badsend"})
		assertRejectDiag(t, tc, diag)
	})
}

func c08_t09_04(t *testing.T, tc CatalogCase) {
	prof := defaultProf()
	src1 := `fari 4
# initial header comment

export type Score = Range<0,100>

export refrain identity<T: Data>(x: T) -> T ! {}
    return x
end
`
	src2 := `fari 4
# revised comment with completely different wording and extra text
# second comment line

export type Score = Range<0,100>

# comment before exported refrain
export refrain identity<T: Data>(x: T) -> T ! {}
    return x
end
`
	mod1 := assertAdmitSource(t, tc, src1, prof)
	mod2 := assertAdmitSource(t, tc, src2, prof)

	wantSrc1 := c08_sha256Hex([]byte(src1))
	wantSrc2 := c08_sha256Hex([]byte(src2))
	if wantSrc1 == wantSrc2 {
		t.Fatalf("%s: test sources unexpectedly have identical digests", tc.ID)
	}
	if mod1.Interface.SourceDigest != wantSrc1 || mod1.Interface.SourceDigest != spelling.ComputeSourceDigest([]byte(src1)) {
		t.Fatalf("%s: mod1 SourceDigest = %q, want %q", tc.ID, mod1.Interface.SourceDigest, wantSrc1)
	}
	if mod2.Interface.SourceDigest != wantSrc2 || mod2.Interface.SourceDigest != spelling.ComputeSourceDigest([]byte(src2)) {
		t.Fatalf("%s: mod2 SourceDigest = %q, want %q", tc.ID, mod2.Interface.SourceDigest, wantSrc2)
	}
	if mod1.Interface.SourceDigest == mod2.Interface.SourceDigest {
		t.Fatalf("%s: comment edit must change SourceDigest", tc.ID)
	}
	if mod1.Interface.InterfaceDigest == "" {
		t.Fatalf("%s: expected non-empty InterfaceDigest", tc.ID)
	}
	if mod1.Interface.InterfaceDigest != mod2.Interface.InterfaceDigest {
		t.Fatalf("%s: comment edit must keep InterfaceDigest stable: %s != %s", tc.ID, mod1.Interface.InterfaceDigest, mod2.Interface.InterfaceDigest)
	}
	if len(mod1.Interface.TypeDigests) != len(mod2.Interface.TypeDigests) {
		t.Fatalf("%s: TypeDigests count changed: %d != %d", tc.ID, len(mod1.Interface.TypeDigests), len(mod2.Interface.TypeDigests))
	}
	for k, v1 := range mod1.Interface.TypeDigests {
		if v2, ok := mod2.Interface.TypeDigests[k]; !ok || v1 != v2 {
			t.Fatalf("%s: TypeDigest[%q] changed across comment edit: %q vs %q", tc.ID, k, v1, v2)
		}
	}

	// Explain report reflects the same SourceDigest and InterfaceDigest.
	exp1, err := fari4.Explain([]byte(src1), tc.ID+".fari", prof)
	if err != nil {
		t.Fatalf("%s: Explain(src1): %v", tc.ID, err)
	}
	exp2, err := fari4.Explain([]byte(src2), tc.ID+".fari", prof)
	if err != nil {
		t.Fatalf("%s: Explain(src2): %v", tc.ID, err)
	}
	if exp1.SourceDigest == exp2.SourceDigest || exp1.InterfaceDigest != exp2.InterfaceDigest {
		t.Fatalf("%s: Explain mismatch: exp1=%+v exp2=%+v", tc.ID, exp1, exp2)
	}

	// Nearest contrast: alpha-renaming the bound static parameter preserves InterfaceDigest,
	// whereas narrowing a declared bound (Range<0,100> -> Range<0,99>) changes InterfaceDigest.
	srcAlpha := strings.ReplaceAll(src2, "<T: Data>(x: T) -> T", "<U: Data>(x: U) -> U")
	modAlpha := assertAdmitSource(t, tc, srcAlpha, prof)
	if modAlpha.Interface.SourceDigest == mod1.Interface.SourceDigest {
		t.Fatalf("%s: alpha-renamed source must have distinct SourceDigest", tc.ID)
	}
	if modAlpha.Interface.InterfaceDigest != mod1.Interface.InterfaceDigest {
		t.Fatalf("%s: alpha-renaming must preserve InterfaceDigest: %s != %s", tc.ID, modAlpha.Interface.InterfaceDigest, mod1.Interface.InterfaceDigest)
	}

	srcBound := strings.Replace(src1, "Range<0,100>", "Range<0,99>", 1)
	modBound := assertAdmitSource(t, tc, srcBound, prof)
	if modBound.Interface.InterfaceDigest == mod1.Interface.InterfaceDigest {
		t.Fatalf("%s: changing exported type bound must change InterfaceDigest", tc.ID)
	}
}

// --- Nectere 3,700-case model guide bundle parity ---

func TestNectereGuideBundleParity(t *testing.T) {
	const wantSHA256 = "cf0856a311076ec55869f803850f71c9dbec9fed75b9c190f6ae8b881ed3e035"
	if codegen.ExpectedGuideBundleSHA256 != wantSHA256 {
		t.Fatalf("codegen.ExpectedGuideBundleSHA256 = %q, want %q", codegen.ExpectedGuideBundleSHA256, wantSHA256)
	}

	bundlePath := filepath.Join(repoRoot(t), "..", "nectere", "internal", "modelguide", "bundle.json")
	data, err := os.ReadFile(bundlePath)
	if os.IsNotExist(err) {
		t.Log("Running against the pinned Nectere bundle in this standalone checkout")
		data = guidefixture.Read(t)
	} else if err != nil {
		t.Fatalf("read %s: %v", bundlePath, err)
	}

	bundle, err := codegen.ParseGuideBundleJSON(data)
	if err != nil {
		t.Fatalf("ParseGuideBundleJSON: %v", err)
	}

	// Verify sibling guides/<id>.fari source bytes & SHA-256 agree with bundle.json.
	guidesDir := filepath.Join(filepath.Dir(bundlePath), "guides")
	if info, statErr := os.Stat(guidesDir); statErr == nil && info.IsDir() {
		ids := make([]string, 0, len(bundle.Guides))
		for id := range bundle.Guides {
			ids = append(ids, id)
		}
		sort.Strings(ids)
		for _, id := range ids {
			entry := bundle.Guides[id]
			rawSrc, rerr := os.ReadFile(filepath.Join(guidesDir, id+".fari"))
			if rerr != nil {
				t.Fatalf("read guide source %s.fari: %v", id, rerr)
			}
			if string(rawSrc) != entry.Source {
				t.Fatalf("guide %s: guides/%s.fari bytes differ from bundle source", id, id)
			}
			if got := c08_sha256Hex(rawSrc); got != entry.SHA256 {
				t.Fatalf("guide %s: sha256 = %s, bundle has %s", id, got, entry.SHA256)
			}
		}
	}

	report, err := codegen.CheckGuideBundleParity(bundle)
	if err != nil {
		t.Fatalf("CheckGuideBundleParity: %v", err)
	}
	if report.Guides != 74 || report.Cases != 3700 || report.Grants != 3660 || report.Denies != 40 {
		t.Fatalf("unexpected bundle parity counts: guides=%d cases=%d grants=%d denies=%d (want 74, 3700, 3660, 40)",
			report.Guides, report.Cases, report.Grants, report.Denies)
	}
	if !report.MatchesSpec || report.SHA256 != wantSHA256 {
		t.Fatalf("bundle parity SHA-256 mismatch:\n got  %s\n want %s", report.SHA256, wantSHA256)
	}
	if len(report.Rows) != 3700 {
		t.Fatalf("expected 3700 expanded rows, got %d", len(report.Rows))
	}

	// Index expected rows by guide ID.
	rowsByID := make(map[string][]codegen.GuideRow, report.Guides)
	for _, row := range report.Rows {
		rowsByID[row.ID] = append(rowsByID[row.ID], row)
	}

	// Select >=3 diverse real guides: at least one with denies (review-specialist),
	// at least one with exact empty tier rules (astra, default), and one additional guide.
	preferred := []string{"review-specialist", "astra", "default", "claude-haiku-4-5"}
	var selected []string
	seen := map[string]bool{}
	for _, id := range preferred {
		if _, ok := bundle.Guides[id]; ok && !seen[id] {
			selected = append(selected, id)
			seen[id] = true
		}
	}
	if len(selected) < 3 {
		var allIDs []string
		for id := range bundle.Guides {
			allIDs = append(allIDs, id)
		}
		sort.Strings(allIDs)
		for _, id := range allIDs {
			if !seen[id] {
				selected = append(selected, id)
				seen[id] = true
				if len(selected) == 3 {
					break
				}
			}
		}
	}
	if len(selected) < 3 {
		t.Fatalf("expected >=3 guides to compile, got %d", len(selected))
	}

	libProf := defaultProf()
	libProf.Target = spec.TargetGoLibrary

	pkgs := make([]c08_goPkgFiles, 0, len(selected))
	for i, id := range selected {
		entry := bundle.Guides[id]
		expectedRows := rowsByID[id]
		if len(expectedRows) != 50 {
			t.Fatalf("guide %s: expected 50 rows, got %d", id, len(expectedRows))
		}

		fariSrc, err := c08_renderGuideFari4Source(entry)
		if err != nil {
			t.Fatalf("guide %s: render Fari 4 source: %v", id, err)
		}

		mod, err := fari4.CheckWithProfile([]byte(fariSrc), id+".fari", libProf)
		if err != nil {
			t.Fatalf("guide %s: fari4.CheckWithProfile failed: %v\n%s", id, err, fariSrc)
		}
		if !mod.Admission.Admitted || !mod.Admission.Rechecked || !mod.Admission.ProofsOK {
			t.Fatalf("guide %s: expected admitted+rechecked module, got %+v", id, mod.Admission)
		}

		// Evaluate all 50 inputs in the reference interpreter and verify exact parity.
		cfg := interp.DefaultConfig()
		idx := 0
		for _, role := range c08_roles {
			for _, acc := range c08_accesses {
				for _, tier := range c08_tiers {
					want := expectedRows[idx]
					idx++
					res, err := interp.Eval(mod, "assignment", []interp.Value{
						c08_workVal(mod.Module, role, tier, acc.readOnly),
					}, cfg)
					if err != nil {
						t.Fatalf("guide %s key %s: interp.Eval failed: %v", id, want.Key, err)
					}
					if res.Value.Kind != interp.ValCtor {
						t.Fatalf("guide %s key %s: expected ctor value, got %+v", id, want.Key, res.Value)
					}
					if want.Tag == "deny" {
						if res.Value.Variant != "Decline" || len(res.Value.Elems) != 1 || res.Value.Elems[0].Str != want.Reason {
							t.Fatalf("guide %s key %s: interp mismatch: got %+v, want Decline(%q)", id, want.Key, res.Value, want.Reason)
						}
					} else {
						if res.Value.Variant != "Recommend" || len(res.Value.Elems) != 2 ||
							int(res.Value.Elems[0].Uint) != want.Score || res.Value.Elems[1].Str != want.Reason {
							t.Fatalf("guide %s key %s: interp mismatch: got %+v, want Recommend(%d, %q)", id, want.Key, res.Value, want.Score, want.Reason)
						}
					}
				}
			}
		}

		pkgName := fmt.Sprintf("guide%d", i)
		go1, diag := codegen.EmitGoLibrary(mod, codegen.LibraryOptions{
			Package:       pkgName,
			OptimizeTable: true,
		})
		if diag != nil {
			t.Fatalf("guide %s: codegen.EmitGoLibrary: %v", id, diag)
		}
		go2, diag := codegen.EmitGoLibrary(mod, codegen.LibraryOptions{
			Package:       pkgName,
			OptimizeTable: true,
		})
		if diag != nil {
			t.Fatalf("guide %s: codegen.EmitGoLibrary #2: %v", id, diag)
		}
		if !bytes.Equal(go1, go2) {
			t.Fatalf("guide %s: EmitGoLibrary is non-deterministic", id)
		}
		c08_assertGofmtCanonical(t, "guide "+id, go1)
		if !bytes.Contains(go1, []byte("[50]Advice")) {
			t.Fatalf("guide %s: expected 50-entry table optimization in emitted Go", id)
		}

		// Build a driver test checking all 50 inputs + zero-value boundary rejection.
		var drv strings.Builder
		fmt.Fprintf(&drv, "package %s\n\nimport \"testing\"\n\nfunc TestGuideParity(t *testing.T) {\n", pkgName)
		drv.WriteString("\tif _, err := Assignment(Work{}); err == nil {\n\t\tt.Fatal(\"expected error on zero-value Work{}\")\n\t}\n")
		drv.WriteString("\tcases := []struct {\n\t\trole Role\n\t\ttier Tier\n\t\treadOnly bool\n\t\tkey string\n\t\ttag string\n\t\tscore int\n\t\treason string\n\t}{\n")
		idx = 0
		for _, role := range c08_roles {
			for _, acc := range c08_accesses {
				for _, tier := range c08_tiers {
					want := expectedRows[idx]
					idx++
					fmt.Fprintf(&drv, "\t\t{Role%s, Tier%s, %t, %q, %q, %d, %q},\n",
						role.variant, tier.variant, acc.readOnly, want.Key, want.Tag, want.Score, want.Reason)
				}
			}
		}
		drv.WriteString("\t}\n")
		drv.WriteString("\tfor _, tc := range cases {\n")
		drv.WriteString("\t\tw, err := NewWork(tc.role, tc.tier, tc.readOnly)\n")
		drv.WriteString("\t\tif err != nil {\n\t\t\tt.Fatalf(\"%s: NewWork: %v\", tc.key, err)\n\t\t}\n")
		drv.WriteString("\t\tadv, err := Assignment(w)\n")
		drv.WriteString("\t\tif err != nil {\n\t\t\tt.Fatalf(\"%s: Assignment: %v\", tc.key, err)\n\t\t}\n")
		drv.WriteString("\t\tif tc.tag == \"deny\" {\n")
		drv.WriteString("\t\t\treason, ok := adv.DeclineReason()\n")
		drv.WriteString("\t\t\tif adv.Tag() != AdviceTagDecline || !ok || reason.String() != tc.reason {\n")
		drv.WriteString("\t\t\t\tt.Fatalf(\"%s: got tag=%v reason=%q(%v), want Decline(%q)\", tc.key, adv.Tag(), reason.String(), ok, tc.reason)\n")
		drv.WriteString("\t\t\t}\n")
		drv.WriteString("\t\t} else {\n")
		drv.WriteString("\t\t\tscore, okS := adv.RecommendScore()\n")
		drv.WriteString("\t\t\tbrief, okB := adv.RecommendBrief()\n")
		drv.WriteString("\t\t\tif adv.Tag() != AdviceTagRecommend || !okS || int(score) != tc.score || !okB || brief.String() != tc.reason {\n")
		drv.WriteString("\t\t\t\tt.Fatalf(\"%s: got tag=%v score=%d(%v) brief=%q(%v), want Recommend(%d, %q)\", tc.key, adv.Tag(), score, okS, brief.String(), okB, tc.score, tc.reason)\n")
		drv.WriteString("\t\t\t}\n")
		drv.WriteString("\t\t}\n")
		drv.WriteString("\t}\n}\n")

		pkgs = append(pkgs, c08_goPkgFiles{
			subdir: pkgName,
			files: map[string][]byte{
				"guide.go":      go1,
				"guide_test.go": []byte(drv.String()),
			},
		})
	}

	c08_runGoModuleTests(t, "example.com/nectereguides", pkgs)
}
