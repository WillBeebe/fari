package compiler

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestFari2AhoCorasickAndMemo(t *testing.T) {
	// 1. uniqueSetMembers memoization and non-collision across sharedG, dg (dedup & shadow), and rg.
	sharedSets := map[string]wordSet{
		"p": {isPhrases: true, members: []string{"alpha", "beta", "alpha", "gamma", "delta"}},
	}
	sharedG := newTier1Go("fari_", "", sharedSets, []string{"p"})
	sm1 := sharedG.uniqueSetMembers("p")
	sm2 := sharedG.uniqueSetMembers("p")
	if len(sm1) != 4 || &sm1[0] != &sm2[0] {
		t.Fatalf("expected shared uniqueSetMembers to return cached 4-elem slice, got len=%d samePtr=%v", len(sm1), len(sm1) > 0 && &sm1[0] == &sm2[0])
	}
	rg := newTier1Go(sharedG.prefix, "", sharedG.sets, nil)
	rg.shareHoist(sharedG)
	if rm := rg.uniqueSetMembers("p"); &rm[0] != &sm1[0] {
		t.Fatalf("expected refrain emitter to share uniqueSetMembers cache with sharedG")
	}
	dedup := map[string]*localSetSlot{}
	var slots []*localSetSlot
	d0 := &decisionDecl{name: "d0", localSetOrder: []string{"p"}, localSets: map[string]wordSet{"p": {isPhrases: true, members: []string{"one", "two", "one", "three", "four"}}}}
	d1 := &decisionDecl{name: "d1", localSetOrder: []string{"p"}, localSets: map[string]wordSet{"p": {isPhrases: true, members: []string{"five", "six", "seven", "eight"}}}}
	d2 := &decisionDecl{name: "d2", localSetOrder: []string{"q"}, localSets: map[string]wordSet{"q": {isPhrases: true, members: []string{"one", "two", "three", "four", "two"}}}}
	dg0 := newDecisionEmitter("fari_", 0, sharedSets, d0, dedup, &slots, sharedG.ensureSetMemo())
	dg1 := newDecisionEmitter("fari_", 1, sharedSets, d1, dedup, &slots, sharedG.ensureSetMemo())
	dg2 := newDecisionEmitter("fari_", 2, sharedSets, d2, dedup, &slots, sharedG.ensureSetMemo())
	lm0 := dg0.uniqueSetMembers("p")
	lm1 := dg1.uniqueSetMembers("p")
	lm2 := dg2.uniqueSetMembers("q")
	if lm0[0] != "one" || lm1[0] != "five" || sm1[0] != "alpha" {
		t.Fatalf("local/shared set collision: shared=%v d0=%v d1=%v", sm1, lm0, lm1)
	}
	if &lm2[0] != &lm0[0] {
		t.Fatalf("expected deduped local set d2.q to share memoized slice with d0.p")
	}
	if dg0.setVar("u_", "p") == sharedG.setVar("u_", "p") || dg0.setVar("u_", "p") == dg1.setVar("u_", "p") || dg2.setVar("u_", "q") != dg0.setVar("u_", "p") {
		t.Fatalf("unexpected canonical keys: shared=%s d0=%s d1=%s d2=%s", sharedG.setVar("u_", "p"), dg0.setVar("u_", "p"), dg1.setVar("u_", "p"), dg2.setVar("u_", "q"))
	}

	// 2. buildACDFA eligibility, 254/255 state boundary, and 65536 table budget boundary.
	for _, tc := range []struct {
		name string
		in   []string
	}{
		{"lt4", []string{"a", "b", "c"}},
		{"empty_member", []string{"a", "b", "c", ""}},
		{"control_byte", []string{"aa", "bb", "cc", "d\ne"}},
		{"del_byte", []string{"aa", "bb", "cc", "d\x7fe"}},
		{"non_ascii", []string{"aa", "bb", "cc", "café"}},
	} {
		if dfa := buildACDFA(tc.in); dfa != nil {
			t.Fatalf("buildACDFA(%s) = %+v, want nil", tc.name, dfa)
		}
	}
	makeStatesSet := func(targetStates int) []string {
		// 1 root + (len-1) non-accepting states per branch with disjoint first chars and shared 'x' body + 'z' end.
		need := targetStates - 1
		base, rem := need/4, need%4
		heads := []byte{'a', 'b', 'c', 'd'}
		out := make([]string, 4)
		for i, h := range heads {
			n := base
			if i < rem {
				n++
			}
			out[i] = string(h) + strings.Repeat("x", n-1) + "z"
		}
		return out
	}
	s254 := makeStatesSet(254)
	s255 := makeStatesSet(255)
	d254 := buildACDFA(s254)
	d255 := buildACDFA(s255)
	if d254 == nil || d254.NumStates != 254 {
		t.Fatalf("d254 = %+v, want numStates=254", d254)
	}
	if d255 == nil || d255.NumStates != 255 {
		t.Fatalf("d255 = %+v, want numStates=255", d255)
	}
	// 63 distinct chars -> width 64; 1024*64 = 65536 (ok), 1025*64 = 65600 (nil fallback).
	makeWidth64 := func(targetStates int) []string {
		out := makeStatesSet(targetStates)                                    // uses a,b,c,d,x,z (6 chars)
		extras := "efghijklmnopqrstuvwyABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_" // 57 chars -> 63 total
		for i := 0; i < len(extras); i++ {
			out = append(out, string(extras[i]))
		}
		return out
	}
	dExact := buildACDFA(makeWidth64(1024))
	if dExact == nil || dExact.NumStates != 1024 || dExact.AlphaSize != 63 {
		t.Fatalf("dExact = %+v, want numStates=1024 alphaSize=63", dExact)
	}
	if dOver := buildACDFA(makeWidth64(1025)); dOver != nil {
		t.Fatalf("dOver = %+v, want nil (>65536 entries)", dOver)
	}
	// Printable ASCII endpoints 32 (' ') and 126 ('~') are accepted and mapped to index 0 and 94.
	dBounds := buildACDFA([]string{" a", "b~", " ~", "~ "})
	if dBounds == nil || dBounds.Alpha[0] == 0 || dBounds.Alpha[94] == 0 {
		t.Fatalf("expected space(32) and tilde(126) in compressed alphabet: %+v", dBounds)
	}
	// Accept propagation via failure links drops unreachable descendant of "abcd" when "bc" is present:
	// root + "a" + "ab" + "b" + "x" + "z" = 6 states ("abc" becomes accepting via "bc").
	dProp := buildACDFA([]string{"abcd", "bc", "xy", "zw"})
	if dProp == nil || dProp.NumStates != 6 {
		t.Fatalf("dProp = %+v, want numStates=6", dProp)
	}

	// 3. Compile, verify gofmt canonicality & structure, and differentially test generated Go packages.
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "go.mod"), []byte("module actest\n\ngo 1.24\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	emitPkg := func(pkg, fn, file, src string) string {
		t.Helper()
		opts := GoLibraryOptions{Package: pkg, Function: fn}
		out, err := CompileGoLibrary([]byte(src), opts)
		if err != nil {
			t.Fatalf("CompileGoLibrary %s/%s: %v", pkg, fn, err)
		}
		out2, err := CompileGoLibrary([]byte(src), opts)
		if err != nil || !bytes.Equal(out, out2) {
			t.Fatalf("%s/%s: non-deterministic output (err=%v)", pkg, fn, err)
		}
		assertGofmtCanonical(t, pkg+"/"+file, out)
		sub := filepath.Join(dir, pkg)
		if err := os.MkdirAll(sub, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(sub, file), out, 0o600); err != nil {
			t.Fatal(err)
		}
		return string(out)
	}

	basicSrc := `fari 2
input text ""
phrases p1 "he, she, his, hers"
phrases p2 "hers, she, his, is, abcd, bc, cde, xyz"
phrases p3 "a b, c~d, ~e, f~, abcd"
if text contains p1 or text contains p2 or text contains p3
    grant "hit"
else
    deny
end
`
	basicGo := emitPkg("acbasic", "Match", "match.go", basicSrc)
	if strings.Contains(basicGo, `"strings"`) {
		t.Fatalf("acbasic unexpectedly imported strings:\n%s", basicGo)
	}
	if strings.Contains(basicGo, "hasContains") {
		t.Fatalf("acbasic unexpectedly emitted hasContains fallback")
	}

	go254 := emitPkg("ac254", "Run", "run.go", fmt.Sprintf("fari 2\ninput text \"\"\nset s %q\nif text contains s\ngrant \"y\"\nelse\ndeny\nend\n", strings.Join(s254, " ")))
	if !strings.Contains(go254, "[254][7]uint8{") || !strings.Contains(go254, "0xFF") || strings.Contains(go254, `"strings"`) {
		t.Fatalf("ac254 expected [254][7]uint8 with 0xFF and no strings import")
	}
	go255 := emitPkg("ac255", "Run", "run.go", fmt.Sprintf("fari 2\ninput text \"\"\nset s %q\nif text contains s\ngrant \"y\"\nelse\ndeny\nend\n", strings.Join(s255, " ")))
	if !strings.Contains(go255, "[255][7]uint16{") || !strings.Contains(go255, "0xFFFF") || strings.Contains(go255, `"strings"`) {
		t.Fatalf("ac255 expected [255][7]uint16 with 0xFFFF and no strings import")
	}
	goOver := emitPkg("acover", "Run", "run.go", fmt.Sprintf("fari 2\ninput text \"\"\nset s %q\nif text contains s\ngrant \"y\"\nelse\ndeny\nend\n", strings.Join(makeWidth64(1025), " ")))
	if !strings.Contains(goOver, "hasContains") || !strings.Contains(goOver, `"strings"`) || strings.Contains(goOver, "hasc_") {
		t.Fatalf("acover expected fallback to hasContains with strings import")
	}

	multiSrc := `fari 2
phrases sh "shared_a, shared_b, shared_c, shared_d"
phrases unref "unused_1, unused_2, unused_3, unused_4"
refrain check_shared(s)
    if s contains sh
        return true
    end
    return false
end
decision d1
    input text ""
    phrases p "d1_a, d1_b, d1_c, d1_d"
    if text contains p
        grant "d1"
    else
        ok = check_shared(text)
        if ok == true
            grant "shared"
        else
            deny
        end
    end
end
decision d2
    input text ""
    phrases p "d2_a, d2_b, d2_c, d2_d"
    if text contains p
        grant "d2"
    else
        deny
    end
end
decision d3
    input text ""
    phrases q "d1_a, d1_b, d1_c, d1_d"
    if text contains q
        grant "d3"
    else
        deny
    end
end
`
	multiGo := emitPkg("acmulti", "Run", "multi.go", multiSrc)
	if strings.Contains(multiGo, `"strings"`) {
		t.Fatalf("acmulti unexpectedly imported strings")
	}
	if strings.Contains(multiGo, "unref") {
		t.Fatalf("acmulti unexpectedly emitted unused set unref")
	}
	if got := strings.Count(multiGo, "\nfunc fari_D1_"); got != 5 { // validateText + check_shared + 3 hasc_ (d1/d3 deduped, d2, shared)
		t.Fatalf("acmulti expected 5 helper funcs (validateText + 1 refrain + 3 deduped hasc_), got %d\n%s", got, multiGo)
	}
	if strings.Count(multiGo, "\nfunc fari_D1_d0_hasc_p(s string) bool") != 1 ||
		strings.Count(multiGo, "\nfunc fari_D1_d1_hasc_p(s string) bool") != 1 ||
		strings.Count(multiGo, "\nfunc fari_D1_hasc_sh(s string) bool") != 1 ||
		strings.Count(multiGo, "hasc_") != 7 || // 3 declarations + 4 call sites (d1 & d3 -> d0_hasc_p, d2 -> d1_hasc_p, refrain -> hasc_sh)
		strings.Contains(multiGo, "hasc_q") {
		t.Fatalf("acmulti unexpected hasc_ dedup layout:\n%s", multiGo)
	}

	lgSrc, err := os.ReadFile(filepath.Join("..", "..", "examples", "fari2", "launch_gate.fari"))
	if err != nil {
		t.Fatal(err)
	}
	emitPkg("launchgate", "Run", "lg.go", string(lgSrc))

	emitPkg("lastalias", "Fresh", "fresh.go", "fari 2\nx = a <say> \"hello\"\ny = b <echo> $x @x\nserve /o $y\n")
	if b, _ := os.ReadFile(filepath.Join(dir, "lastalias", "fresh.go")); strings.Contains(string(b), "slices.Clone") {
		t.Fatalf("Fresh unexpectedly emitted slices.Clone:\n%s", b)
	}
	emitPkg("lastalias", "Concat", "concat.go", "fari 2\ninput <04><01>\np1 = a <part> $input\np2 = a <end><04><02> @p1\nserve /o $p2\n")
	if b, _ := os.ReadFile(filepath.Join(dir, "lastalias", "concat.go")); strings.Contains(string(b), "slices.Clone") {
		t.Fatalf("Concat unexpectedly emitted slices.Clone:\n%s", b)
	}
	emitPkg("lastalias", "FromInput", "from_input.go", "fari 2\ninput <04><01>\nx = a <say> $input\n")
	if b, _ := os.ReadFile(filepath.Join(dir, "lastalias", "from_input.go")); !strings.Contains(string(b), "slices.Clone") {
		t.Fatalf("FromInput missing slices.Clone")
	}
	emitPkg("lastalias", "FromNamed", "from_named.go", "fari 2\ninput raw <04><01>\nx = a <say> $raw\n")
	if b, _ := os.ReadFile(filepath.Join(dir, "lastalias", "from_named.go")); !strings.Contains(string(b), "slices.Clone") {
		t.Fatalf("FromNamed missing slices.Clone")
	}
	emitPkg("condrec", "Run", "cr.go", "fari 2\ninput flag 0\nrecourse \"a\" unless flag == 0\nrecourse \"b\" unless flag == 0\nrecourse \"c\" unless flag == 0\ngrant \"ok\"\n")

	// Direct internal test inside package acbasic to exercise non-ASCII/control-byte resets bypassing validateText.
	acbasicDriver := `package acbasic

import (
	"math/rand"
	"strings"
	"testing"
)

func refContainsAny(s string, ps []string) bool {
	for _, p := range ps {
		if strings.Contains(s, p) {
			return true
		}
	}
	return false
}

func TestACDifferentialAndReset(t *testing.T) {
	sets := []struct {
		name string
		fn   func(string) bool
		ps   []string
	}{
		{"p1", fari_Match_hasc_p1, []string{"he", "she", "his", "hers"}},
		{"p2", fari_Match_hasc_p2, []string{"hers", "she", "his", "is", "abcd", "bc", "cde", "xyz"}},
		{"p3", fari_Match_hasc_p3, []string{"a b", "c~d", "~e", "f~", "abcd"}},
	}
	corpus := []string{
		"", "a", "h", "i", "s", "x", "he", "she", "his", "hers", "ushers", "ahishers",
		"is", "bc", "abc", "abcd", "xabcy", "xcdey", "xy", "xyz", "a b", "c~d", "~e", "f~",
		"ab", "a  b", "c~~d", "ab\x00cd", "ab\ncd", "ab\tcd", "ab\x1fcd", "ab\x7fcd", "ab\x80cd",
		"ab\xffcd", "abécd", "\x00abcd\xff", "sh\x00e", "h\ne", "h\x1fe", "h\x7fis",
		"a\x00bc", "b\x00c", "a\x00 b", "c\x7f~d", "~\x80e", "f\x01~",
	}
	for _, st := range sets {
		for _, s := range corpus {
			if got, want := st.fn(s), refContainsAny(s, st.ps); got != want {
				t.Errorf("%s(%q) = %v, want %v", st.name, s, got, want)
			}
		}
	}
	rng := rand.New(rand.NewSource(12345))
	alphabet := []byte("abcdehisxyzr ~ \x00\n\x1f\x7f\x80\xc3\xa9")
	for trial := 0; trial < 2000; trial++ {
		n := rng.Intn(24)
		buf := make([]byte, n)
		for i := range buf {
			buf[i] = alphabet[rng.Intn(len(alphabet))]
		}
		s := string(buf)
		for _, st := range sets {
			if got, want := st.fn(s), refContainsAny(s, st.ps); got != want {
				t.Fatalf("%s(%q) = %v, want %v", st.name, s, got, want)
			}
		}
	}
}
`
	if err := os.WriteFile(filepath.Join(dir, "acbasic", "ac_diff_test.go"), []byte(acbasicDriver), 0o600); err != nil {
		t.Fatal(err)
	}

	driver := fmt.Sprintf(`package actest

import (
	"actest/ac254"
	"actest/ac255"
	"actest/acmulti"
	"actest/acover"
	"actest/condrec"
	"actest/lastalias"
	"actest/launchgate"
	"reflect"
	"testing"
)

func TestBoundariesMultiAndAllocs(t *testing.T) {
	p254 := %q
	p255 := %q
	if r, err := ac254.Run(ac254.RunInput{Text: "zz" + p254 + "qq"}); err != nil || r.Ruling != "grant" {
		t.Fatalf("ac254 hit = (%%+v, %%v)", r, err)
	}
	if r, err := ac254.Run(ac254.RunInput{Text: p254[:len(p254)-1] + "y"}); err != nil || r.Ruling != "deny" {
		t.Fatalf("ac254 miss = (%%+v, %%v)", r, err)
	}
	if r, err := ac255.Run(ac255.RunInput{Text: "zz" + p255 + "qq"}); err != nil || r.Ruling != "grant" {
		t.Fatalf("ac255 hit = (%%+v, %%v)", r, err)
	}
	if r, err := ac255.Run(ac255.RunInput{Text: p255[:len(p255)-1] + "y"}); err != nil || r.Ruling != "deny" {
		t.Fatalf("ac255 miss = (%%+v, %%v)", r, err)
	}
	if r, err := acover.Run(acover.RunInput{Text: "qqq" + %q + "rrr"}); err != nil || r.Ruling != "grant" {
		t.Fatalf("acover hit = (%%+v, %%v)", r, err)
	}
	if r, err := acover.Run(acover.RunInput{Text: "axxx"}); err != nil || r.Ruling != "deny" {
		t.Fatalf("acover miss = (%%+v, %%v)", r, err)
	}

	if r, err := acmulti.D1(acmulti.D1Input{Text: "xx d1_c yy"}); err != nil || r.Value != "d1" {
		t.Fatalf("d1 local = (%%+v, %%v)", r, err)
	}
	if r, err := acmulti.D1(acmulti.D1Input{Text: "xx shared_b yy"}); err != nil || r.Value != "shared" {
		t.Fatalf("d1 shared refrain = (%%+v, %%v)", r, err)
	}
	if r, err := acmulti.D2(acmulti.D2Input{Text: "xx d1_c yy"}); err != nil || r.Ruling != "deny" {
		t.Fatalf("d2 should not match d1 set: (%%+v, %%v)", r, err)
	}
	if r, err := acmulti.D2(acmulti.D2Input{Text: "xx d2_d yy"}); err != nil || r.Value != "d2" {
		t.Fatalf("d2 local = (%%+v, %%v)", r, err)
	}
	if r, err := acmulti.D3(acmulti.D3Input{Text: "xx d1_a yy"}); err != nil || r.Value != "d3" {
		t.Fatalf("d3 deduped = (%%+v, %%v)", r, err)
	}

	// LaunchGate_Default: 1 alloc / 48 B for the 3-element recourse slice; blocked path: 0 allocs and nil Recourse.
	def := launchgate.DefaultReleaseGateInput()
	res, err := launchgate.ReleaseGate(def)
	if err != nil || res.Ruling != "grant" || len(res.Recourse) != 3 {
		t.Fatalf("launchgate default = (%%+v, %%v)", res, err)
	}
	br := testing.Benchmark(func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, err := launchgate.ReleaseGate(def); err != nil {
				b.Fatal(err)
			}
		}
	})
	if br.AllocsPerOp() != 1 || br.AllocedBytesPerOp() != 48 {
		t.Fatalf("LaunchGate_Default allocs = %%d, bytes = %%d; want 1 alloc, 48 B", br.AllocsPerOp(), br.AllocedBytesPerOp())
	}
	blk := launchgate.DefaultReleaseGateInput()
	blk.Actor = "guest"
	if r, err := launchgate.ReleaseGate(blk); err != nil || r.Recourse != nil {
		t.Fatalf("launchgate blocked = (%%+v, %%v)", r, err)
	}

	// Conditional consecutive recourse preserves nil when all skipped.
	if r, err := condrec.Run(condrec.RunInput{Flag: 0}); err != nil || r.Recourse != nil {
		t.Fatalf("condrec(0) = (%%+v, %%v), want nil Recourse", r, err)
	}
	if r, err := condrec.Run(condrec.RunInput{Flag: 1}); err != nil || !reflect.DeepEqual(r.Recourse, []string{"a", "b", "c"}) {
		t.Fatalf("condrec(1) = (%%+v, %%v)", r, err)
	}

	// Last slice isolation across fresh vs aliased paths.
	f1, err := lastalias.Fresh(nil)
	if err != nil {
		t.Fatal(err)
	}
	f1.Last[0] ^= 1
	f2, _ := lastalias.Fresh(nil)
	if f2.Last[0] == f1.Last[0] {
		t.Fatalf("Fresh.Last aliased across calls")
	}
	in := []uint16{4, 1}
	c1, err := lastalias.Concat(in)
	if err != nil {
		t.Fatal(err)
	}
	c1.Last[0] = 9
	if in[0] != 4 {
		t.Fatalf("Concat mutated caller slice")
	}
	fi, err := lastalias.FromInput(in)
	if err != nil {
		t.Fatal(err)
	}
	fi.Last[0] = 9
	if in[0] != 4 {
		t.Fatalf("FromInput mutated caller slice")
	}
	fn, err := lastalias.FromNamed(lastalias.DefaultFromNamedInput())
	if err != nil {
		t.Fatal(err)
	}
	fn.Last[0] = 9
	fn2, _ := lastalias.FromNamed(lastalias.FromNamedInput{})
	if fn2.Last[0] == 9 {
		t.Fatalf("FromNamed mutated default slice")
	}
}
`, s254[3], s255[3], makeWidth64(1025)[3])
	if err := os.WriteFile(filepath.Join(dir, "driver_test.go"), []byte(driver), 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("go", "test", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("generated AC test suite failed: %v\n%s", err, out)
	}
}
