package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/score"
)

func TestFaricJSCLIAllModesAndFlags(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FARI_WIRE", dir) // Source emission must stay offline without a wire checkout.

	policyPath := filepath.Join("..", "..", "grammar", "stream_policy.fari")
	surfPath := filepath.Join("..", "..", "fari4", "surface", "testdata", "selection.fari")

	stylePath := filepath.Join(dir, "theme.fari")
	styleSrc := `fari 4
export stylesheet theme
rule ":root"
  token brand = "#0ea5e9"
  token pad = "8px"
end
rule ".btn"
  padding = "8px"
end
end
`
	if err := os.WriteFile(stylePath, []byte(styleSrc), 0600); err != nil {
		t.Fatal(err)
	}

	// 1. Flag validation and error handling.
	for _, tc := range []struct {
		args []string
		want string
	}{
		{[]string{}, "usage: faric js"},
		{[]string{"-format", "umd", stylePath}, "unsupported -format"},
		{[]string{"-global", "MyGlobal", stylePath}, "-global is only valid with -format iife"},
		{[]string{"-format", "iife", "-global=", stylePath}, "-global requires a nonempty"},
		{[]string{"-dts", stylePath}, "-dts requires -o"},
		{[]string{"-dts=bad.ts", stylePath}, ".d.ts"},
		{[]string{"-o", filepath.Join(dir, "bad.py"), stylePath}, ".mjs, .js, or .cjs"},
	} {
		var out, errBuf bytes.Buffer
		err := commandJS(tc.args, &out, &errBuf)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("commandJS(%v): want %q, got %v", tc.args, tc.want, err)
		}
	}

	// 2. Pure module (`stream_policy.fari`) to stdout with `-table -jsdoc -sourcemap`.
	var stdout1, stdout2, stderr bytes.Buffer
	if err := commandJS([]string{"-format", "esm", "-table", "-jsdoc", "-sourcemap", policyPath}, &stdout1, &stderr); err != nil {
		t.Fatalf("commandJS stdout #1 failed: %v", err)
	}
	if err := commandJS([]string{"-format", "esm", "-table", "-jsdoc", "-sourcemap", "-o", "-", policyPath}, &stdout2, &stderr); err != nil {
		t.Fatalf("commandJS stdout #2 failed: %v", err)
	}
	if !bytes.Equal(stdout1.Bytes(), stdout2.Bytes()) {
		t.Fatalf("stdout and -o - output diverged")
	}
	jsText := stdout1.String()
	for _, want := range []string{
		"// @ts-check",
		"new Uint8Array([",
		"//# sourceMappingURL=data:application/json;base64,",
	} {
		if !strings.Contains(jsText, want) {
			t.Errorf("stdout JS missing %q", want)
		}
	}
	if strings.Contains(jsText, "innerHTML") || strings.Contains(jsText, "eval(") {
		t.Fatalf("stdout JS contains forbidden primitive")
	}

	// 3. File output with sibling `-dts` and `-sourcemap` (and verify JSON validity).
	outJS := filepath.Join(dir, "policy.mjs")
	if err := commandJS([]string{"-format", "esm", "-dts", "-table", "-sourcemap", "-o", outJS, policyPath}, &bytes.Buffer{}, &stderr); err != nil {
		t.Fatalf("commandJS -o -dts -sourcemap failed: %v", err)
	}
	outDTS := filepath.Join(dir, "policy.d.ts")
	outMap := outJS + ".map"
	codeBytes, err := os.ReadFile(outJS)
	if err != nil {
		t.Fatalf("read %s: %v", outJS, err)
	}
	if !strings.HasSuffix(string(codeBytes), "//# sourceMappingURL=policy.mjs.map\n") {
		t.Fatalf("expected sourceMappingURL footer in %s", outJS)
	}
	dtsBytes, err := os.ReadFile(outDTS)
	if err != nil || !strings.Contains(string(dtsBytes), "FARI_CONTRACT_SHA256") {
		t.Fatalf("invalid sibling .d.ts: err=%v", err)
	}
	mapBytes, err := os.ReadFile(outMap)
	if err != nil {
		t.Fatalf("read %s: %v", outMap, err)
	}
	var sm struct {
		Version  int      `json:"version"`
		Sources  []string `json:"sources"`
		Mappings string   `json:"mappings"`
	}
	if err := json.Unmarshal(mapBytes, &sm); err != nil || sm.Version != 3 || sm.Mappings == "" {
		t.Fatalf("invalid source map file: err=%v sm=%+v", err, sm)
	}

	// 4. Overwrite protection AND atomic rollback of companion files on collision.
	existingJS := filepath.Join(dir, "existing.mjs")
	if err := os.WriteFile(existingJS, []byte("// keep\n"), 0600); err != nil {
		t.Fatal(err)
	}
	orphanDTS := filepath.Join(dir, "existing.d.ts")
	orphanMap := existingJS + ".map"
	if err := commandJS([]string{"-dts", "-sourcemap", "-o", existingJS, stylePath}, &bytes.Buffer{}, &stderr); err == nil || !os.IsExist(err) {
		t.Fatalf("expected os.IsExist error on existing -o, got %v", err)
	}
	if _, err := os.Stat(orphanDTS); !os.IsNotExist(err) {
		t.Fatalf("expected atomic rollback to remove %s, stat err=%v", orphanDTS, err)
	}
	if _, err := os.Stat(orphanMap); !os.IsNotExist(err) {
		t.Fatalf("expected atomic rollback to remove %s, stat err=%v", orphanMap, err)
	}

	// 5. Explicit `-dts custom.d.ts` (space-separated) + surface (`selection.fari`) + CJS/IIFE.
	surfOutJS := filepath.Join(dir, "selection.cjs")
	surfCustomDTS := filepath.Join(dir, "custom_sel.d.ts")
	if err := commandJS([]string{"-format", "cjs", "-dts", surfCustomDTS, "-o", surfOutJS, surfPath}, &bytes.Buffer{}, &stderr); err != nil {
		t.Fatalf("commandJS surface cjs failed: %v", err)
	}
	surfBytes, err := os.ReadFile(surfOutJS)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(surfBytes), "class MachineStore") || !strings.Contains(string(surfBytes), "module.exports = Object.freeze({") {
		t.Fatalf("unexpected surface cjs output")
	}
	if _, err := os.Stat(surfCustomDTS); err != nil {
		t.Fatalf("expected custom .d.ts at %s: %v", surfCustomDTS, err)
	}

	// 6. Stylesheet in IIFE mode with explicit `-global`.
	var iifeOut bytes.Buffer
	if err := commandJS([]string{"-format", "iife", "-global", "ThemeTokens", stylePath}, &iifeOut, &stderr); err != nil {
		t.Fatalf("commandJS stylesheet iife failed: %v", err)
	}
	if !strings.Contains(iifeOut.String(), `globalScope["ThemeTokens"] = tokens;`) {
		t.Fatalf("expected ThemeTokens global in IIFE stylesheet output")
	}

	// 7. Recoverable Fari WAV input works through `faric js`.
	wavPath := filepath.Join(dir, "theme.wav")
	wf, err := os.Create(wavPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := score.NewPerformance(styleSrc).Render(wf, nil); err != nil {
		wf.Close()
		t.Fatal(err)
	}
	wf.Close()
	var wavOut bytes.Buffer
	if err := commandJS([]string{"-format", "esm", wavPath}, &wavOut, &stderr); err != nil {
		t.Fatalf("commandJS on .wav source failed: %v", err)
	}
	if !strings.Contains(wavOut.String(), `export const entry = "theme";`) {
		t.Fatalf("unexpected .wav compiled JS output")
	}

	// 8. runJS exit code sanity (0 on success, 1 on F4-TARGET failure).
	okFile := filepath.Join(dir, "run_ok.mjs")
	if code := runJS([]string{"-o", okFile, stylePath}); code != 0 {
		t.Fatalf("runJS valid input returned %d, want 0", code)
	}
	legacyPath := filepath.Join(dir, "legacy.fari")
	if err := os.WriteFile(legacyPath, []byte("fari 1\nx = a <say><00>\n"), 0600); err != nil {
		t.Fatal(err)
	}
	var legacyErr bytes.Buffer
	if err := commandJS([]string{legacyPath}, &bytes.Buffer{}, &legacyErr); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
		t.Fatalf("expected F4-TARGET for legacy fari 1, got %v", err)
	}
	if code := runJS([]string{legacyPath}); code != 1 {
		t.Fatalf("runJS invalid input returned %d, want 1", code)
	}
}
