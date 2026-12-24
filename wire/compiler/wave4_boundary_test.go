package compiler

import (
	"bytes"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/compiler/internal/actorpolicy"
	"github.com/WillBeebe/fari/wire/compiler/internal/foldpolicy"
	"github.com/WillBeebe/fari/wire/compiler/internal/goemitpolicy"
	"github.com/WillBeebe/fari/wire/compiler/internal/lexpolicy"
	"github.com/WillBeebe/fari/wire/compiler/internal/refrainpolicy"
)

func TestWave4LexPolicyBoundariesAndCaps(t *testing.T) {
	// Cap (131072) and cap+1 (131073) for lexLine.
	atCap := strings.Repeat("a", 131072)
	toks, err := lexLine(line{num: 1}, atCap)
	if err != nil || len(toks) != 1 || len(toks[0].text) != 131072 {
		t.Fatalf("lexLine at cap failed: len=%d err=%v", len(toks), err)
	}
	if _, err := lexLine(line{num: 1}, atCap+"a"); err == nil {
		t.Fatal("lexLine at cap+1 must fail explicitly")
	}
	if _, err := lexLine(line{num: 1}, "bad\xffutf8"); err == nil {
		t.Fatal("lexLine on invalid UTF-8 must fail explicitly")
	}
	// Token count > 8192 (cap+1) must fail cleanly instead of panicking.
	overToks := strings.Repeat("a ", 8193)
	if _, err := lexLine(line{num: 1}, overToks); err == nil {
		t.Fatal("lexLine > 8192 tokens must fail explicitly")
	}

	// Non-ASCII UTF-8 arrow splitting preserves exact UTF-8 bytes without rune deletion.
	lhs, rhs, err := splitMatchArrow(line{num: 2, text: "café αβγ -> 🚀done"})
	if err != nil || lhs != "café αβγ " || rhs != "🚀done" {
		t.Fatalf("splitMatchArrow non-ASCII got (%q, %q, %v)", lhs, rhs, err)
	}

	// splitSetMembers cap (4096) and cap+1 (4097) + empty entry detection.
	spAtCap, err := lexpolicy.TrySplitSetMembers(strings.Repeat("a", 4096), false)
	if err != nil || !spAtCap.Ok || len(spAtCap.Parts) != 1 {
		t.Fatalf("TrySplitSetMembers at cap got (%+v, %v)", spAtCap, err)
	}
	if _, err := lexpolicy.TrySplitSetMembers(strings.Repeat("a", 4097), false); err == nil {
		t.Fatal("TrySplitSetMembers at cap+1 must fail without panic")
	}
	spBad, err := lexpolicy.TrySplitSetMembers("one, ,two", true)
	if err != nil || spBad.Ok {
		t.Fatalf("TrySplitSetMembers empty entry got (%+v, %v), want Ok=false", spBad, err)
	}
}

func TestWave4FoldPolicyBoundariesAndCaps(t *testing.T) {
	// Exact outputs on text operators including non-ASCII UTF-8.
	if got, err := runtimeTrimStr("  café αβγ  "); err != nil || got != "café αβγ" {
		t.Fatalf("runtimeTrimStr non-ASCII got (%q, %v)", got, err)
	}
	if got, err := runtimeLowerStr("CAFÉ"); err != nil || got != "cafÉ" {
		t.Fatalf("runtimeLowerStr non-ASCII got (%q, %v)", got, err)
	}
	if got, err := runtimeFirstOfStr("  alpha  beta "); err != nil || got != "alpha" {
		t.Fatalf("runtimeFirstOfStr got (%q, %v)", got, err)
	}
	if got, err := runtimeAfterStr("  alpha  beta  gamma "); err != nil || got != "beta gamma" {
		t.Fatalf("runtimeAfterStr got (%q, %v)", got, err)
	}
	if got, err := runtimeCountOfStr("  one   two three "); err != nil || got != 3 {
		t.Fatalf("runtimeCountOfStr got (%d, %v)", got, err)
	}

	// Cap (65536) and cap+1 (65537) on runtime string helpers fail cleanly (no panic).
	atCap := strings.Repeat("A", 65536)
	if got, err := runtimeLowerStr(atCap); err != nil || len(got) != 65536 || got[0] != 'a' {
		t.Fatalf("runtimeLowerStr at cap failed: len=%d err=%v", len(got), err)
	}
	if _, err := runtimeLowerStr(atCap + "A"); err == nil {
		t.Fatal("runtimeLowerStr at cap+1 must return error without panicking")
	}

	// evalSetStr at cap (512) and cap+1 (513) members.
	m512 := make([]string, 512)
	for i := range m512 {
		m512[i] = "w" + string(rune('a'+i%26))
	}
	m512[511] = "target_word"
	if got, err := evalSetStr("in", "target_word", m512); err != nil || !got {
		t.Fatalf("evalSetStr at 512 members missed last element: got=%v err=%v", got, err)
	}
	m513 := append(append([]string(nil), m512...), "extra_513")
	if got, err := evalSetStr("in", "extra_513", m513); err != nil || !got {
		t.Fatalf("evalSetStr at 513 (cap+1) members failed: got=%v err=%v", got, err)
	}
	if got, err := evalSetStr("none_in", "absent", m513); err != nil || !got {
		t.Fatalf("evalSetStr none_in at 513 members failed: got=%v err=%v", got, err)
	}

	// flatFoldBuilder at > 512 nodes fails safely without panicking.
	bigExpr := litNumExpr(kindPlain, 1)
	for range 520 {
		bigExpr = &expr{kind: exprBin, op: "plus", vkind: kindPlain, left: bigExpr, right: litNumExpr(kindPlain, 1)}
	}
	g := (&compiler{}).newGoEmitter("f_")
	if g.isPureExpr(bigExpr, nil, nil) {
		t.Fatal("isPureExpr > 512 nodes must fail closed (false) without panic")
	}
	if fe := g.foldExpr(bigExpr, nil); fe != bigExpr {
		t.Fatal("foldExpr > 512 nodes must preserve input without panic")
	}
	if _, err := foldpolicy.TryFoldAll(make([]foldpolicy.FlatFoldItem, 513)); err == nil {
		t.Fatal("TryFoldAll at cap+1 (513) must fail explicitly")
	}
}

func TestWave4ActorAndRefrainPolicies(t *testing.T) {
	// Duration parsing fixed values + cap+1.
	for _, tc := range []struct {
		raw  string
		want time.Duration
	}{
		{"1ms", time.Millisecond},
		{"250ms", 250 * time.Millisecond},
		{"3s", 3 * time.Second},
		{"2d", 48 * time.Hour},
	} {
		got, err := parseDuration(line{num: 1}, tc.raw)
		if err != nil || got != tc.want {
			t.Fatalf("parseDuration(%q) = (%v, %v), want %v", tc.raw, got, err, tc.want)
		}
	}
	if _, err := parseDuration(line{num: 1}, "0s"); err == nil {
		t.Fatal("parseDuration(\"0s\") must reject zero")
	}
	if _, err := parseDuration(line{num: 1}, strings.Repeat("9", 65)+"s"); err == nil {
		t.Fatal("parseDuration at cap+1 must return error without panicking")
	}
	if _, err := actorpolicy.TryParseDurationNs(strings.Repeat("1", 65)); err == nil {
		t.Fatal("TryParseDurationNs at cap+1 must return error")
	}

	// Non-ASCII head clipping never splits a UTF-8 rune.
	nonASCII := strings.Repeat("a", 127) + "αβγ"
	clipped := clipActorHead(nonASCII, 128)
	if !utf8.ValidString(clipped) || len(clipped) != 127 {
		t.Fatalf("clipActorHead split rune: %q (valid=%v len=%d)", clipped, utf8.ValidString(clipped), len(clipped))
	}

	// Refrain IR boundary: unbounded streaming analysis handles 4096+ instructions cleanly.
	var ir []*instruction
	for range 4096 {
		ir = append(ir, &instruction{op: "rest"})
	}
	ir = append(ir, &instruction{op: "return", expr: litNumExpr(kindPlain, 1)})
	if sum, err := analyzeRefrainIR(ir, 1, 0); err != nil || !sum.Terminates {
		t.Fatalf("analyzeRefrainIR on 4097 instructions failed: (%+v, %v)", sum, err)
	}
	if !goTerminatesConst(ir, false, nil, nil) {
		t.Fatal("goTerminatesConst on 4097 terminating instructions expected true")
	}

	// Check EmitGoVoteCond indentation and EmitGoRefFn stage 0.
	var buf bytes.Buffer
	writeGoPartsBuf(&buf, 1, goemitpolicy.EmitGoVoteCond("quorum", false), "vt_0", "t_votes", "uint64(3)", "", "")
	if got, want := buf.String(), "\tvt_0 := t_votes.Quorum(uint64(3))\n"; got != want {
		t.Fatalf("EmitGoVoteCond got %q, want %q", got, want)
	}
	buf.Reset()
	writeGoPartsBuf(&buf, 0, goemitpolicy.EmitGoRefFn(0, 0), "f_step", "p_x uint64", "uint64")
	if got, want := buf.String(), "func f_step(p_x uint64) (uint64, error) {\n"; got != want {
		t.Fatalf("EmitGoRefFn stage 0 got %q, want %q", got, want)
	}
	// Verify refrainpolicy work calculation overflow check.
	if res, err := refrainpolicy.TryComputeRefrainTotalWork(10, 2, 100); err != nil || res.F1 {
		t.Fatalf("TryComputeRefrainTotalWork overflow expected ok=false, got (%+v, %v)", res, err)
	}
}

func assertValidGo(t *testing.T, label string, src []byte) {
	t.Helper()
	fset := token.NewFileSet()
	if _, err := parser.ParseFile(fset, label+".go", src, parser.AllErrors|parser.SkipObjectResolution); err != nil {
		tail := string(src)
		if len(tail) > 400 {
			tail = tail[len(tail)-400:]
		}
		t.Fatalf("%s: generated Go failed parse: %v\ntail:\n%s", label, err, tail)
	}
}

func TestWave4Gen2RegressionsParityAndExecution(t *testing.T) {
	// Item 1a: min(a, 11, ..., 74) with 65 arguments — Go lib execution vs Play parity + Python lib compile.
	var minArgs []string
	minArgs = append(minArgs, "a")
	for i := 1; i <= 64; i++ {
		minArgs = append(minArgs, fmt.Sprintf("%d", i+10))
	}
	srcMin65 := "fari 2\ninput a 5\nx = min(" + strings.Join(minArgs, ", ") + ")\nr = match x\n5 -> \"five\"\n11 -> \"eleven\"\n_ -> \"other\"\nend\ngrant r\n"

	// Item 1b: Sum of 257 terms (513 AST nodes > 512 fold cap), both constant and dynamic — Go lib execution vs Play parity + Python lib compile.
	terms := make([]string, 257)
	for i := range terms {
		terms[i] = "1"
	}
	dynTerms := make([]string, 257)
	dynTerms[0] = "a"
	for i := 1; i < len(dynTerms); i++ {
		dynTerms[i] = "1"
	}
	srcSum257 := "fari 2\ninput a 1\nc = " + strings.Join(terms, " plus ") + "\nd = " + strings.Join(dynTerms, " plus ") + "\nexpect c == 257\nr = match d\n257 -> \"257\"\n266 -> \"266\"\n_ -> \"other\"\nend\ngrant r\n"

	// Item 2: Set containing a 1,100-byte phrase/word AND a matching short phrase/word.
	longPhrase := strings.Repeat("p", 1100)
	srcSetContains := fmt.Sprintf("fari 2\ninput s \"prefix needle suffix\"\nphrases pset \"%s, needle\"\nif \"x needle y\" contains pset and s contains pset\n    grant \"hit\"\nelse\n    grant \"miss\"\nend\n", longPhrase)

	longWord := strings.Repeat("w", 1100)
	srcSetNoneIn := fmt.Sprintf("fari 2\ninput s \"alpha needle beta\"\nset wset \"%s needle\"\nif none \"alpha needle\" in wset\n    grant \"bad1\"\nelse\n    if none s in wset\n        grant \"bad2\"\n    else\n        grant \"found\"\n    end\nend\n", longWord)

	// Verify evalSetStr propagates errors instead of returning false on invalid/oversized input.
	if _, err := evalSetStr("contains", "x", []string{strings.Repeat("z", 2049)}); err == nil {
		t.Fatal("evalSetStr with >2048-byte member must return error, not false")
	}
	if _, err := evalSetStr("in", "bad\xffutf8", []string{"ok"}); err == nil {
		t.Fatal("evalSetStr with invalid UTF-8 must return error, not false")
	}
	if ok, err := evalSetStr("contains", "x needle y", []string{longPhrase, "needle"}); err != nil || !ok {
		t.Fatalf("evalSetStr with 1100-byte member failed: ok=%v err=%v", ok, err)
	}

	// Build and execute all 4 compiled Go libraries and compare exact output against Play.
	dir := t.TempDir()
	pkgDir := filepath.Join(dir, "genpkg")
	if err := os.Mkdir(pkgDir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module example.org/w4reg\n\ngo 1.26.0\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		fn   string
		src  string
		want string
	}{
		{"Min65", srcMin65, "five"},
		{"Sum257", srcSum257, "257"},
		{"SetContains", srcSetContains, "hit"},
		{"SetNoneIn", srcSetNoneIn, "found"},
	}
	for _, tc := range cases {
		events, err := Play([]byte(tc.src), "")
		if err != nil {
			t.Fatalf("%s Play failed: %v", tc.fn, err)
		}
		wantOut := fmt.Sprintf("ruling: grant value=%q reason=\"\"", tc.want)
		var foundPlay bool
		for _, ev := range events {
			if ev.Output == wantOut {
				foundPlay = true
			}
		}
		if !foundPlay {
			t.Fatalf("%s Play missing %q in events: %+v", tc.fn, wantOut, events)
		}
		goCode, err := CompileGoLibrary([]byte(tc.src), GoLibraryOptions{Package: "genpkg", Function: tc.fn})
		if err != nil {
			t.Fatalf("%s CompileGoLibrary failed: %v", tc.fn, err)
		}
		assertValidGo(t, tc.fn, goCode)
		if err := os.WriteFile(filepath.Join(pkgDir, tc.fn+".go"), goCode, 0o600); err != nil {
			t.Fatal(err)
		}
		pyOut, err := CompilePythonLibrary([]byte(tc.src), PythonLibraryOptions{Function: strings.ToLower(tc.fn), Stubs: true})
		if err != nil {
			t.Fatalf("%s CompilePythonLibrary failed: %v", tc.fn, err)
		}
		if len(pyOut.Code) == 0 || len(pyOut.Stubs) == 0 {
			t.Fatalf("%s CompilePythonLibrary returned empty output", tc.fn)
		}
	}
	driver := `package genpkg
import "testing"
func TestParity(t *testing.T) {
	if r, err := Min65(DefaultMin65Input()); err != nil || r.Value != "five" { t.Fatalf("Min65(5): (%+v, %v)", r, err) }
	if r, err := Min65(Min65Input{A: 20}); err != nil || r.Value != "eleven" { t.Fatalf("Min65(20): (%+v, %v)", r, err) }
	if r, err := Sum257(DefaultSum257Input()); err != nil || r.Value != "257" { t.Fatalf("Sum257(1): (%+v, %v)", r, err) }
	if r, err := Sum257(Sum257Input{A: 10}); err != nil || r.Value != "266" { t.Fatalf("Sum257(10): (%+v, %v)", r, err) }
	if r, err := SetContains(DefaultSetContainsInput()); err != nil || r.Value != "hit" { t.Fatalf("SetContains: (%+v, %v)", r, err) }
	if r, err := SetContains(SetContainsInput{S: "nomatch"}); err != nil || r.Value != "miss" { t.Fatalf("SetContains(miss): (%+v, %v)", r, err) }
	if r, err := SetNoneIn(DefaultSetNoneInInput()); err != nil || r.Value != "found" { t.Fatalf("SetNoneIn: (%+v, %v)", r, err) }
	if r, err := SetNoneIn(SetNoneInInput{S: "other"}); err != nil || r.Value != "bad2" { t.Fatalf("SetNoneIn(none): (%+v, %v)", r, err) }
}
`
	if err := os.WriteFile(filepath.Join(pkgDir, "parity_test.go"), []byte(driver), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-v", "./genpkg")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("compiled Go parity test failed: %v\n%s", err, out)
	}
}

func TestWave4Gen2LimitsNoPanicAndNoTruncation(t *testing.T) {
	// Item 3a: 4,000-statement Fari 2 program compiles cleanly.
	var b4k strings.Builder
	b4k.WriteString("fari 2\ninput x 1\n")
	for range 4000 {
		b4k.WriteString("rest\n")
	}
	b4k.WriteString("q = a <say> \"done\"\nserve /ok $q\n")
	go4k, err := CompileGoLibrary([]byte(b4k.String()), GoLibraryOptions{Package: "p"})
	if err != nil {
		t.Fatalf("4000-statement program failed: %v", err)
	}
	assertValidGo(t, "stmt4000", go4k)

	// Item 3b: 1,000-row match program compiles cleanly.
	var bm1k strings.Builder
	bm1k.WriteString("fari 2\ninput x 0\ny = match x\n")
	for i := range 999 {
		fmt.Fprintf(&bm1k, "    %d -> %d\n", i, i+1)
	}
	bm1k.WriteString("    _ -> 9999\nend\ngrant \"ok\"\n")
	goM1k, err := CompileGoLibrary([]byte(bm1k.String()), GoLibraryOptions{Package: "p"})
	if err != nil {
		t.Fatalf("1000-row match failed: %v", err)
	}
	assertValidGo(t, "match1000", goM1k)

	// Item 4: Actor line starting with 67+ char name returns clean error (no panic).
	longActor := "fari 2\nspawn a\nspawn b\nwhen b receives <say> as m\nreply <echo> $m\nend\n" + strings.Repeat("a", 67) + " = send a to b <say> \"hi\"\n"
	if _, err := GenerateWithOptions([]byte(longActor), EmitOptions{Go: true}); err == nil {
		t.Fatal("67-char actor line must return parse error")
	}

	// Item 4: await TICKET WORD with >16-byte unknown mode returns clean error naming full mode (no panic).
	longMode := "very_long_unknown_await_mode_word"
	srcAwaitTypo := "fari 2\nspawn main\nspawn w[2] as worker\nwhen worker receives <say> as m\n    reply <echo> $m\nend\nt = send main to w <say> \"hi\"\nres = await t " + longMode + "\n"
	if _, err := GenerateWithOptions([]byte(srcAwaitTypo), EmitOptions{Go: true}); err == nil || !strings.Contains(err.Error(), longMode) {
		t.Fatalf("await unknown >16B mode expected error containing %q, got %v", longMode, err)
	}

	// Item 4: Hedge table of 67+ rows with 4 conditions each AND 257+ rows AND ladder of 65+ pools.
	makeHedgeProg := func(nPools, nRows int, fourConds bool) string {
		var sb strings.Builder
		sb.WriteString("fari 2\nspawn conductor\nspawn judge\n")
		for i := range nPools {
			fmt.Fprintf(&sb, "spawn p%d[2] as voice\n", i)
		}
		sb.WriteString("when voice receives <say> host\nwhen judge receives <say> host\nladder choir ")
		for i := range nPools {
			if i > 0 {
				sb.WriteString(", ")
			}
			fmt.Fprintf(&sb, "p%d", i)
		}
		sb.WriteString("\nhedge pick(q) keep 2 depth 3\n    round = send conductor to choir <say> $q\n    takes = tally round within 5s\n    marks = judge takes floor 40%\n")
		if fourConds {
			sb.WriteString("    match survivors marks | nobody marks | done marks | lead marks\n")
			for r := range nRows {
				fmt.Fprintf(&sb, "        >= %d | <= %d%% | >= %d%% | >= %d%% -> grant top marks\n", r+1, 90-(r%50), 10+(r%80), 5+(r%40))
			}
			sb.WriteString("        _ | _ | _ | _ -> defer leaders marks\n    end\n")
		} else {
			sb.WriteString("    match survivors marks | nobody marks | done marks | lead marks\n")
			for r := range nRows {
				fmt.Fprintf(&sb, "        == %d | _ | _ | _ -> grant top marks\n", r+1)
			}
			sb.WriteString("        _ | _ | _ | _ -> defer leaders marks\n    end\n")
		}
		sb.WriteString("recourse as why\n    escalate \"caller\" because why\nend\nanswer = pick(\"go\")\n")
		return sb.String()
	}
	for _, tc := range []struct {
		name      string
		pools     int
		rows      int
		fourConds bool
	}{
		{"hedge67x4", 2, 68, true},
		{"hedge257rows", 2, 260, false},
		{"hedge65pools", 66, 2, false},
	} {
		src := makeHedgeProg(tc.pools, tc.rows, tc.fourConds)
		out, err := GenerateWithOptions([]byte(src), EmitOptions{Go: true})
		if err != nil {
			t.Fatalf("%s failed: %v", tc.name, err)
		}
		assertValidGo(t, tc.name, out.Go)
	}

	// Item 4: Hedge call with 513+ pool members having unanswered messages compiles cleanly without panic,
	// and >512 unanswered messages to a single member returns clean mailbox error without panic.
	var sb513 strings.Builder
	sb513.WriteString("fari 2\nspawn conductor\nspawn judge\nspawn big[514] as voice\nwhen voice receives <say> host\nwhen judge receives <say> host\nladder choir big\n")
	sb513.WriteString("hedge h(q) keep 2 depth 2\n    round = send conductor to choir <say> $q\n    takes = tally round within 5s\n    marks = judge takes floor 40%\n    match survivors marks | nobody marks | done marks | lead marks\n        _ | _ | _ | _ -> grant top marks\n    end\nend\n")
	for i := range 513 {
		fmt.Fprintf(&sb513, "t%d = send conductor to big[%d] <say> \"a\"\n", i, i)
	}
	sb513.WriteString("x = h(\"go\")\n")
	for i := range 513 {
		fmt.Fprintf(&sb513, "await t%d\n", i)
	}
	out513, err := GenerateWithOptions([]byte(sb513.String()), EmitOptions{Go: true})
	if err != nil {
		t.Fatalf("hedge call with 513 unanswered distinct pool members failed: %v", err)
	}
	assertValidGo(t, "hedge513distinct", out513.Go)

	var sbMailbox strings.Builder
	sbMailbox.WriteString("fari 2\nspawn conductor\nspawn judge\nspawn p0[2] as voice\nwhen voice receives <say> host\nwhen judge receives <say> host\nladder choir p0\n")
	sbMailbox.WriteString("hedge h(q) keep 2 depth 2\n    round = send conductor to choir <say> $q\n    takes = tally round within 5s\n    marks = judge takes floor 40%\n    match survivors marks | nobody marks | done marks | lead marks\n        _ | _ | _ | _ -> grant top marks\n    end\nend\n")
	for i := range 511 {
		fmt.Fprintf(&sbMailbox, "t%d = send conductor to p0[0] <say> \"a\"\n", i)
	}
	sbMailbox.WriteString("x = h(\"go\")\n")
	for i := range 511 {
		fmt.Fprintf(&sbMailbox, "await t%d\n", i)
	}
	if _, err := GenerateWithOptions([]byte(sbMailbox.String()), EmitOptions{Go: true}); err == nil {
		t.Fatal("511 + keep(2) = 513 > 512 mailbox depth must fail cleanly without panic")
	}

	// Item 4: Frame kind of 1,024+ lowercase letters returns clean error (no panic).
	srcLongKind := "fari 1\nx = a <" + strings.Repeat("a", 1025) + "> \"hi\"\n"
	if _, err := GenerateWithOptions([]byte(srcLongKind), EmitOptions{Go: true}); err == nil {
		t.Fatal("1025-char frame kind must fail cleanly")
	}

	// Item 4: Serve path > 128 bytes in stream program compiles cleanly (Go & Rust).
	longPath := "/" + strings.Repeat("r", 200)
	srcLongServe := "fari 1\nx = a <say> \"ok\"\nserve " + longPath + " $x\n"
	outServe, err := GenerateWithOptions([]byte(srcLongServe), EmitOptions{Go: true, Rust: true})
	if err != nil {
		t.Fatalf("200-byte serve path failed: %v", err)
	}
	assertValidGo(t, "longServe", outServe.Go)
	if !strings.Contains(string(outServe.Rust), longPath) {
		t.Fatal("200-byte serve path missing from Rust output")
	}

	// Item 4: 65+ named inputs (Go lib, Go exec, Python lib) + Python >1024-byte string default + Go >1000-symbol glyph default.
	var sbIn strings.Builder
	sbIn.WriteString("fari 2\n")
	for i := range 66 {
		fmt.Fprintf(&sbIn, "input n%d %d\n", i, i)
	}
	longStrDef := strings.Repeat("s", 1100)
	fmt.Fprintf(&sbIn, "input longstr %q\n", longStrDef)
	fmt.Fprintf(&sbIn, "input longglyph %s\n", strings.Repeat("<01>", 1100))
	sbIn.WriteString("q = a <say> \"ok\"\nserve /ok $q\n")
	srcIn68 := []byte(sbIn.String())
	goLibIn, err := CompileGoLibrary(srcIn68, GoLibraryOptions{Package: "p"})
	if err != nil {
		t.Fatalf("68 named inputs Go lib failed: %v", err)
	}
	assertValidGo(t, "inputs68_lib", goLibIn)
	goExecIn, err := GenerateWithOptions(srcIn68, EmitOptions{Go: true})
	if err != nil {
		t.Fatalf("68 named inputs Go exec failed: %v", err)
	}
	assertValidGo(t, "inputs68_exec", goExecIn.Go)
	pyIn, err := CompilePythonLibrary(srcIn68, PythonLibraryOptions{Stubs: true, RouteAdapter: "wsgi"})
	if err != nil {
		t.Fatalf("68 named inputs Python lib failed: %v", err)
	}
	if !strings.Contains(string(pyIn.Code), longStrDef) || !strings.Contains(string(pyIn.Code), "n65") {
		t.Fatal("Python lib missing >1024-byte default or 66th input")
	}

	// Item 4: 129+ decisions (Go exec, Go lib, Python lib).
	var sbDec strings.Builder
	sbDec.WriteString("fari 2\n")
	for i := range 130 {
		fmt.Fprintf(&sbDec, "decision d%d\n    input x %d\n    q = a <say> \"ok\"\n    serve /ok $q\nend\n", i, i)
	}
	srcDec130 := []byte(sbDec.String())
	goDecExec, err := GenerateWithOptions(srcDec130, EmitOptions{Go: true})
	if err != nil {
		t.Fatalf("130 decisions Go exec failed: %v", err)
	}
	assertValidGo(t, "dec130_exec", goDecExec.Go)
	goDecLib, err := CompileGoLibrary(srcDec130, GoLibraryOptions{Package: "p"})
	if err != nil {
		t.Fatalf("130 decisions Go lib failed: %v", err)
	}
	assertValidGo(t, "dec130_lib", goDecLib)
	pyDec, err := CompilePythonLibrary(srcDec130, PythonLibraryOptions{Stubs: true})
	if err != nil {
		t.Fatalf("130 decisions Python lib failed: %v", err)
	}
	if !strings.Contains(string(pyDec.Code), "def d129(") || !strings.Contains(string(pyDec.Stubs), "def d129(") {
		t.Fatal("130 decisions Python lib/stubs truncated before d129")
	}

	// Item 4 & Item 5: 40 receipts AND 65+ receipts released at one point (inside one if) — zero truncation in Go & Rust.
	for _, nRel := range []int{40, 66} {
		var sbRel strings.Builder
		sbRel.WriteString("fari 1\n")
		for i := range nRel {
			fmt.Fprintf(&sbRel, "r%d = a <say> \"x\"\n", i)
		}
		sbRel.WriteString("if r0 == r0\n")
		for i := range nRel {
			fmt.Fprintf(&sbRel, "    u%d = b <echo> $r%d @r%d\n", i, i, i)
		}
		sbRel.WriteString("end\n")
		outRel, err := GenerateWithOptions([]byte(sbRel.String()), EmitOptions{Go: true, Rust: true})
		if err != nil {
			t.Fatalf("%d receipts release failed: %v", nRel, err)
		}
		assertValidGo(t, fmt.Sprintf("rel%d", nRel), outRel.Go)
		lastRelGo := fmt.Sprintf("stage.Release(&v_r%d)", nRel-1)
		if !strings.Contains(string(outRel.Go), lastRelGo) {
			t.Fatalf("%d receipts Go output truncated: missing %s", nRel, lastRelGo)
		}
		if !strings.Contains(string(outRel.Rust), "Ok(())") {
			t.Fatalf("%d receipts Rust output truncated: missing Ok(())", nRel)
		}
	}

	// Item 4 & Item 5: 130+ and 257+ routes in Go library (valid Go, no truncation, final return present).
	for _, nRoutes := range []int{135, 260} {
		var sbRt strings.Builder
		sbRt.WriteString("fari 2\nq = a <say> \"v\"\n")
		for i := range nRoutes {
			fmt.Fprintf(&sbRt, "serve /r%d $q\n", i)
		}
		goRt, err := CompileGoLibrary([]byte(sbRt.String()), GoLibraryOptions{Package: "p"})
		if err != nil {
			t.Fatalf("%d routes Go lib failed: %v", nRoutes, err)
		}
		assertValidGo(t, fmt.Sprintf("routes%d", nRoutes), goRt)
		if !strings.Contains(string(goRt), "return result, nil") {
			t.Fatalf("%d routes Go lib truncated: missing return result, nil", nRoutes)
		}
		pyRt, err := CompilePythonLibrary([]byte(sbRt.String()), PythonLibraryOptions{Stubs: true})
		if err != nil {
			t.Fatalf("%d routes Python lib failed: %v", nRoutes, err)
		}
		if !strings.Contains(string(pyRt.Code), fmt.Sprintf("\"/r%d\"", nRoutes-1)) {
			t.Fatalf("%d routes Python lib truncated", nRoutes)
		}
	}

	// Item 4: AC set with >128-byte generated function name + large hoisted lookup tables (>65k tokens total).
	longFn := "Func" + strings.Repeat("Abcd", 35) // 144 chars -> generated AC fn name > 150 bytes
	srcAC := "fari 2\ninput s \"alpha\"\nphrases kw \"alpha, beta, gamma, delta, epsilon\"\nif s contains kw\n    grant \"yes\"\nelse\n    grant \"no\"\nend\n"
	goAC, err := CompileGoLibrary([]byte(srcAC), GoLibraryOptions{Package: "p", Function: longFn})
	if err != nil {
		t.Fatalf("AC set with >128-byte fn name failed: %v", err)
	}
	assertValidGo(t, "ac_long_name", goAC)
	if !strings.Contains(string(goAC), "hasc_kw(") {
		t.Fatal("AC DFA helper missing when generated name > 128 bytes")
	}

	// Large hoisted tables (>65k tokens total across hoisted defaults).
	var sbHoist strings.Builder
	sbHoist.WriteString("fari 2\n")
	for i := range 36 {
		// 36 * 2000 = 72,000 glyph tokens > 65,536
		fmt.Fprintf(&sbHoist, "input h%d %s\n", i, strings.Repeat(fmt.Sprintf("<%02d>", i%16), 2000))
	}
	sbHoist.WriteString("q = a <say> \"ok\"\nserve /ok $q\n")
	goHoist, err := CompileGoLibrary([]byte(sbHoist.String()), GoLibraryOptions{Package: "p"})
	if err != nil {
		t.Fatalf("large hoisted tables (>65k tokens) failed: %v", err)
	}
	assertValidGo(t, "hoist72k", goHoist)
}

func FuzzWave4PolicySafeNoPanic(f *testing.F) {
	for _, s := range []string{
		"",
		"x = 1 + 2",
		"café αβγ -> 🚀",
		"\xff\xfe\xfd",
		"  hello   world  ",
		"250ms",
		strings.Repeat("a", 65537),
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		_, _ = lexLine(line{num: 1}, s)
		_, _, _ = splitMatchArrow(line{num: 1, text: s})
		_, _ = parseDuration(line{num: 1}, s)
		_, _ = runtimeLowerStr(s)
		_, _ = runtimeTrimStr(s)
		if utf8.ValidString(s) {
			if clipped := clipActorHead(s, 128); !utf8.ValidString(clipped) {
				t.Fatalf("clipActorHead broke UTF-8 on %q -> %q", s, clipped)
			}
		}
	})
}
