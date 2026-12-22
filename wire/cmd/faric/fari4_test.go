package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const faricFari4Guide = `fari 4

choice Role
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

const faricFari4Stream = `fari 4
opening = a <part><00><16>
whole = a <end><63> @opening
q = b <which> @whole
explanation = a <clarify> $whole @q
heard = b <echo> $explanation @explanation
expect heard == whole
`

func captureCommandStdout(t *testing.T, args []string) (string, error) {
	t.Helper()
	orig := os.Stdout
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	type readRes struct {
		data []byte
		err  error
	}
	done := make(chan readRes, 1)
	go func() {
		data, readErr := io.ReadAll(r)
		done <- readRes{data: data, err: readErr}
	}()
	os.Stdout = w
	var cmdErr error
	func() {
		defer func() {
			_ = w.Close()
			os.Stdout = orig
		}()
		cmdErr = command(args)
	}()
	res := <-done
	_ = r.Close()
	if res.err != nil {
		t.Fatal(res.err)
	}
	return string(res.data), cmdErr
}

func TestFaricFari4CheckWavCopyAndErrors(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "guide.fari")
	if err := os.WriteFile(srcPath, []byte(faricFari4Guide), 0600); err != nil {
		t.Fatal(err)
	}

	// faric check
	out, err := captureCommandStdout(t, []string{"check", srcPath})
	if err != nil {
		t.Fatalf("faric check failed: %v", err)
	}
	if !strings.Contains(out, "OK") {
		t.Fatalf("expected OK output, got %q", out)
	}

	// faric check -wav & round-trip check from .wav
	wavPath := filepath.Join(dir, "guide.wav")
	if _, err := captureCommandStdout(t, []string{"check", "-wav", wavPath, srcPath}); err != nil {
		t.Fatalf("faric check -wav failed: %v", err)
	}
	wavData, err := os.ReadFile(wavPath)
	if err != nil || len(wavData) <= 44 || string(wavData[:4]) != "RIFF" {
		t.Fatalf("invalid WAV output: err=%v len=%d", err, len(wavData))
	}
	if _, err := captureCommandStdout(t, []string{"check", wavPath}); err != nil {
		t.Fatalf("faric check on Fari 4 WAV failed: %v", err)
	}

	// faric check -o copy.fari
	copyPath := filepath.Join(dir, "copy.fari")
	if _, err := captureCommandStdout(t, []string{"check", "-o", copyPath, srcPath}); err != nil {
		t.Fatalf("faric check -o failed: %v", err)
	}
	copied, err := os.ReadFile(copyPath)
	if err != nil || string(copied) != faricFari4Guide {
		t.Fatalf("faric check -o mismatch: err=%v", err)
	}

	// Negative Fari 4 check returns structured F4-COVER error.
	badPath := filepath.Join(dir, "bad.fari")
	badSrc := "fari 4\nchoice C\n    A\n    B\nend\ndecision d(c: C) -> Bool\n    return match c\n        A -> true\n    end\nend\n"
	if err := os.WriteFile(badPath, []byte(badSrc), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := captureCommandStdout(t, []string{"check", badPath}); err == nil || !strings.Contains(err.Error(), string(spec.ErrCover)) {
		t.Fatalf("expected F4-COVER error, got %v", err)
	}
}

func TestFaricFari4Explain(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "guide.fari")
	if err := os.WriteFile(srcPath, []byte(faricFari4Guide), 0600); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256([]byte(faricFari4Guide))
	wantDigest := hex.EncodeToString(sum[:])

	textOut, err := captureCommandStdout(t, []string{"explain", srcPath})
	if err != nil {
		t.Fatalf("faric explain failed: %v", err)
	}
	for _, want := range []string{"source_digest: " + wantDigest, "interface_digest:", "inferred_effects:", "assignment:"} {
		if !strings.Contains(textOut, want) {
			t.Fatalf("faric explain output missing %q:\n%s", want, textOut)
		}
	}

	jsonOut, err := captureCommandStdout(t, []string{"explain", "-json", srcPath})
	if err != nil {
		t.Fatalf("faric explain -json failed: %v", err)
	}
	var rep spec.ExplainReport
	if err := json.Unmarshal([]byte(jsonOut), &rep); err != nil {
		t.Fatalf("invalid explain JSON: %v\n%s", err, jsonOut)
	}
	if rep.SourceDigest != wantDigest || rep.InterfaceDigest == "" {
		t.Fatalf("unexpected explain JSON report: %+v", rep)
	}

	// Legacy Fari 1 file works with faric explain (migration report) without breaking legacy check.
	legacyPath := filepath.Join(dir, "legacy.fari")
	legacySrc := "fari 1\nx = a <say><00>\n"
	if err := os.WriteFile(legacyPath, []byte(legacySrc), 0600); err != nil {
		t.Fatal(err)
	}
	legJSON, err := captureCommandStdout(t, []string{"explain", "-json", legacyPath})
	if err != nil {
		t.Fatalf("faric explain -json on legacy failed: %v", err)
	}
	var legRep spec.ExplainReport
	if err := json.Unmarshal([]byte(legJSON), &legRep); err != nil {
		t.Fatalf("invalid legacy explain JSON: %v\n%s", err, legJSON)
	}
	legSum := sha256.Sum256([]byte(legacySrc))
	if legRep.SourceDigest != hex.EncodeToString(legSum[:]) {
		t.Fatalf("legacy SourceDigest mismatch: %+v", legRep)
	}

	// Unknown flag on explain is rejected.
	if err := command([]string{"explain", "-package", "foo", srcPath}); err == nil || !strings.Contains(err.Error(), "flag provided but not defined") {
		t.Fatalf("explain accepted unknown flag: %v", err)
	}
}

func TestFaricFari4GoLibraryAndRustTargets(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FARI_WIRE", dir) // Source emission must not need a wire checkout.

	guidePath := filepath.Join(dir, "guide.fari")
	if err := os.WriteFile(guidePath, []byte(faricFari4Guide), 0600); err != nil {
		t.Fatal(err)
	}
	streamPath := filepath.Join(dir, "stream.fari")
	if err := os.WriteFile(streamPath, []byte(faricFari4Stream), 0600); err != nil {
		t.Fatal(err)
	}

	// faric go (executable Go output)
	execGo := filepath.Join(dir, "guide_exec.go")
	if err := command([]string{"go", "-o", execGo, guidePath}); err != nil {
		t.Fatalf("faric go failed: %v", err)
	}
	data, err := os.ReadFile(execGo)
	if err != nil || !bytes.Contains(data, []byte("package main")) || !bytes.Contains(data, []byte("Fari source 4")) {
		t.Fatalf("unexpected faric go output: err=%v", err)
	}

	// faric go -package (library Go output) + -wav recoverable source audio
	libGo := filepath.Join(dir, "guide_lib.go")
	libWav := filepath.Join(dir, "guide_lib.wav")
	if err := command([]string{"go", "-package", "guide", "-wav", libWav, "-o", libGo, guidePath}); err != nil {
		t.Fatalf("faric go -package -wav failed: %v", err)
	}
	libData, err := os.ReadFile(libGo)
	if err != nil || !bytes.Contains(libData, []byte("package guide")) || !bytes.Contains(libData, []byte("func Assignment(")) {
		t.Fatalf("unexpected faric go -package output: err=%v", err)
	}
	if st, err := os.Stat(libWav); err != nil || st.Size() <= 44 {
		t.Fatalf("faric go -package -wav did not write audio: %v", err)
	}

	// Stream sends rejected by Go library target with F4-TARGET.
	if err := command([]string{"go", "-package", "badstream", "-o", filepath.Join(dir, "s.go"), streamPath}); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
		t.Fatalf("expected F4-TARGET for stream library target, got %v", err)
	}

	// Unsupported -route on Fari 4 library target returns F4-TARGET.
	if err := command([]string{"go", "-package", "guide", "-route", "/x", "-o", filepath.Join(dir, "r.go"), guidePath}); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
		t.Fatalf("expected F4-TARGET for -route on Fari 4 library, got %v", err)
	}

	// Rust and dual targets fail honestly before toolchain lookup with F4-TARGET.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{"rust", guidePath}, string(spec.ErrTarget)},
		{[]string{"build", "-target", "rust", guidePath}, string(spec.ErrTarget)},
		{[]string{"run", "-target", "rust", guidePath}, string(spec.ErrTarget)},
		{[]string{"build", guidePath}, "-target go"},
		{[]string{"run", guidePath}, "-target go"},
	} {
		if err := command(tc.args); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%v: expected %q, got %v", tc.args, tc.want, err)
		}
	}
}

func TestFaricFari4BuildAndRunGo(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs native Fari 4 Go executables")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	dir := t.TempDir()

	for _, tc := range []struct {
		name string
		src  string
	}{
		{"guide", faricFari4Guide},
		{"stream", faricFari4Stream},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srcPath := filepath.Join(dir, tc.name+".fari")
			if err := os.WriteFile(srcPath, []byte(tc.src), 0600); err != nil {
				t.Fatal(err)
			}
			exePath := filepath.Join(dir, tc.name+"_bin")
			if err := command([]string{"build", "-target", "go", "-o", exePath, srcPath}); err != nil {
				t.Fatalf("faric build -target go (%s) failed: %v", tc.name, err)
			}
			out, err := exec.Command(exePath).CombinedOutput()
			if err != nil {
				t.Fatalf("running built Fari 4 binary (%s) failed: %v\n%s", tc.name, err, out)
			}
			sum := sha256.Sum256([]byte(tc.src))
			wantDigest := hex.EncodeToString(sum[:])
			if !strings.Contains(string(out), wantDigest) {
				t.Fatalf("binary output missing source digest %s: %q", wantDigest, string(out))
			}

			// faric run -target go
			if err := command([]string{"run", "-target", "go", srcPath}); err != nil {
				t.Fatalf("faric run -target go (%s) failed: %v", tc.name, err)
			}
		})
	}
}

func TestCompilerGateAndLegacyErrorPreservation(t *testing.T) {
	// Legacy error text for unknown/missing header must remain 100% untouched.
	const wantLegacyErr = "expected 'fari 1', 'fari 2' or 'fari 3' as the first instruction"
	for _, bad := range []string{
		"",
		"fari 6\nx = a <say><00>\n",
		"fari 4 extra\nx = a <say><00>\n",
	} {
		if err := compiler.Check([]byte(bad)); err == nil || err.Error() != wantLegacyErr {
			t.Errorf("Check(%q) = %v, want %q", bad, err, wantLegacyErr)
		}
		if _, err := compiler.Generate([]byte(bad)); err == nil || err.Error() != wantLegacyErr {
			t.Errorf("Generate(%q) = %v, want %q", bad, err, wantLegacyErr)
		}
		if _, err := compiler.Play([]byte(bad), ""); err == nil || err.Error() != wantLegacyErr {
			t.Errorf("Play(%q) = %v, want %q", bad, err, wantLegacyErr)
		}
	}

	// Fari 4 flows cleanly through compiler.Check, Generate, CompileGo, CompileRust, CompileGoLibrary, and Play.
	src := []byte(faricFari4Stream)
	if err := compiler.Check(src); err != nil {
		t.Fatalf("compiler.Check(fari4) failed: %v", err)
	}
	files, err := compiler.Generate(src)
	if err != nil {
		t.Fatalf("compiler.Generate(fari4) failed: %v", err)
	}
	if files.SourceVersion != 4 || len(files.Go) == 0 || !strings.Contains(files.RustUnsupported, string(spec.ErrTarget)) {
		t.Fatalf("unexpected compiler.Generate(fari4) result: version=%d go=%d rustUnsupported=%q", files.SourceVersion, len(files.Go), files.RustUnsupported)
	}
	if _, err := compiler.CompileRust(src); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
		t.Fatalf("expected F4-TARGET from compiler.CompileRust(fari4), got %v", err)
	}
	events, err := compiler.Play(src, "")
	if err != nil {
		t.Fatalf("compiler.Play(fari4) failed: %v", err)
	}
	if len(events) < 5 || events[0].Kind != "part" || events[1].Kind != "end" {
		t.Fatalf("unexpected compiler.Play(fari4) events: %+v", events)
	}
	if len(events[3].Tokens) != 3 {
		t.Fatalf("expected copied clarify payload to retain 3 glyph tokens, got %+v", events[3])
	}

	// compiler.CompileGoLibrary directly on Fari 4: valid package succeeds, invalid package/-func/-route return F4-TARGET.
	if lib, err := compiler.CompileGoLibrary([]byte(faricFari4Guide), compiler.GoLibraryOptions{Package: "guide"}); err != nil || !bytes.Contains(lib, []byte("func Assignment(")) {
		t.Fatalf("compiler.CompileGoLibrary(fari4) failed: err=%v", err)
	}
	for _, badOpt := range []compiler.GoLibraryOptions{
		{Package: "main"},
		{Package: "guide", Function: "Custom"},
		{Package: "guide", Route: "/r"},
	} {
		if _, err := compiler.CompileGoLibrary([]byte(faricFari4Guide), badOpt); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
			t.Errorf("CompileGoLibrary(%+v) expected F4-TARGET, got %v", badOpt, err)
		}
	}

	// compiler.Play on failing expect returns F4-FAIL while retaining preceding trace events.
	badExpect := []byte("fari 4\nm = a <say><01>\nr = b <echo><02> @m\nexpect r == m\n")
	if evs, err := compiler.Play(badExpect, ""); err == nil || !strings.Contains(err.Error(), "F4-FAIL") || len(evs) != 2 {
		t.Fatalf("expected F4-FAIL with 2 trace events, got evs=%+v err=%v", evs, err)
	}

	// Fari 1-3 legacy Play and Check continue working identically.
	for _, leg := range []string{
		"fari 1\nx = a <say><00>\n",
		"fari 2\nx = a <say> \"ok\"\n",
		"fari 3\nx = a <say><63>\n",
	} {
		if err := compiler.Check([]byte(leg)); err != nil {
			t.Fatalf("legacy Check failed on %q: %v", leg, err)
		}
		ev, err := compiler.Play([]byte(leg), "")
		if err != nil || len(ev) == 0 {
			t.Fatalf("legacy Play failed on %q: ev=%+v err=%v", leg, ev, err)
		}
	}
}
