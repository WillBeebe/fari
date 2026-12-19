package fari4

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestCompileJSDispatchAndAdmission(t *testing.T) {
	// 1. Pure module (stream_policy.fari).
	policyRaw, err := os.ReadFile(filepath.Join("..", "grammar", "stream_policy.fari"))
	if err != nil {
		t.Fatalf("read stream_policy.fari: %v", err)
	}
	p1, err := CompileJS(policyRaw, codegen.JSOptions{Format: codegen.JSFormatESM, EmitDTS: true, OptimizeTable: true, SourceMap: true})
	if err != nil {
		t.Fatalf("CompileJS pure module failed: %v", err)
	}
	p2, err := CompileJS(policyRaw, codegen.JSOptions{Format: codegen.JSFormatESM, EmitDTS: true, OptimizeTable: true, SourceMap: true})
	if err != nil {
		t.Fatalf("CompileJS pure module #2 failed: %v", err)
	}
	if !bytes.Equal(p1.Code, p2.Code) || !bytes.Equal(p1.DTS, p2.DTS) {
		t.Fatalf("CompileJS pure module is not deterministic")
	}
	if len(p1.FARIContractSHA256) != 64 || len(p1.SourceSHA256) != 64 {
		t.Fatalf("unexpected digest lengths: contract=%q source=%q", p1.FARIContractSHA256, p1.SourceSHA256)
	}

	// 2. Surface (selection.fari) with MachineStore and Go HTML contract parity.
	surfRaw, err := os.ReadFile(filepath.Join("surface", "testdata", "selection.fari"))
	if err != nil {
		t.Fatalf("read selection.fari: %v", err)
	}
	surfOut, err := CompileJS(surfRaw, codegen.JSOptions{Format: codegen.JSFormatESM, EmitDTS: true})
	if err != nil {
		t.Fatalf("CompileJS surface failed: %v", err)
	}
	goHTML, err := CompileGoHTML(surfRaw, "sel")
	if err != nil {
		t.Fatalf("CompileGoHTML failed: %v", err)
	}
	if !strings.Contains(string(goHTML), surfOut.FARIContractSHA256) {
		t.Fatalf("CompileJS surface FARIContractSHA256 %s not found in CompileGoHTML output", surfOut.FARIContractSHA256)
	}
	if !strings.Contains(string(surfOut.Code), "class MachineStore") {
		t.Fatalf("CompileJS surface missing MachineStore")
	}

	// 3. Stylesheet (`export stylesheet`).
	styleSrc := []byte(`fari 4
export stylesheet theme
rule ":root"
  token accent = "#2563eb"
  token gap = "12px"
end
rule ".card"
  padding = "12px"
end
end
`)
	styleOut, err := CompileJS(styleSrc, codegen.JSOptions{Format: codegen.JSFormatESM, EmitDTS: true, SourceMap: true})
	if err != nil {
		t.Fatalf("CompileJS stylesheet failed: %v", err)
	}
	for _, want := range []string{"export const entry = \"theme\";", "export const sourceSHA256 =", "export const raw =", "export const cssVars =", "export const metrics =", "export const colors ="} {
		if !strings.Contains(string(styleOut.Code), want) {
			t.Errorf("stylesheet JS output missing %q", want)
		}
	}
	if len(styleOut.DTS) == 0 || len(styleOut.SourceMap) == 0 {
		t.Fatalf("expected non-empty stylesheet .d.ts and sourcemap")
	}

	// 4. Reject non-Fari-4, web, motion, and live-effect modules with F4-TARGET.
	rejects := []struct {
		name string
		src  string
	}{
		{"fari_1", "fari 1\nx = a <say><00>\n"},
		{"fari_2", "fari 2\nroute /ok\n    return \"ok\"\nend\n"},
		{"web", "fari 4\nexport web app\n    page /home\n        heading \"hi\"\n    end\nend\n"},
		{"motion_canvas", "fari 4\nexport canvas art\n    width 320\n    height 200\n    frame\n        clear #000000\n    end\nend\n"},
		{"eff_send", "fari 4\nrefrain emit() -> Unit ! {send}\n    return ()\nend\n"},
	}
	for _, tc := range rejects {
		t.Run("reject_"+tc.name, func(t *testing.T) {
			if _, err := CompileJS([]byte(tc.src), codegen.JSOptions{}); err == nil || !strings.Contains(err.Error(), string(spec.ErrTarget)) {
				t.Fatalf("expected F4-TARGET for %s, got %v", tc.name, err)
			}
		})
	}
}
