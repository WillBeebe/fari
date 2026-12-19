package fari4

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

func TestCompilePythonDispatch(t *testing.T) {
	libSrc := []byte(`fari 4

export decision add_one(n: Range<0, 10>) -> Range<1, 11> ! {}
    return n + 1
end
`)
	libOut, err := CompilePython(libSrc, codegen.PythonOptions{
		Package:       "demo.calc",
		Stubs:         true,
		Async:         true,
		OptimizeTable: true,
	})
	if err != nil {
		t.Fatalf("CompilePython(lib): %v", err)
	}
	if len(libOut.Code) == 0 || len(libOut.Stubs) == 0 {
		t.Fatalf("expected non-empty Code and Stubs for pure library")
	}
	if !strings.Contains(string(libOut.Code), "FARI_CONTRACT_SHA256") {
		t.Fatalf("missing FARI_CONTRACT_SHA256 in pure library output")
	}

	cssSrc := []byte("fari 4\nexport stylesheet palette\nrule \":root\"\n  token gap = \"8px\"\n  token ink = \"#112233\"\nend\nend\n")
	cssOut, err := CompilePython(cssSrc, codegen.PythonOptions{Package: "demo.style", Stubs: true})
	if err != nil {
		t.Fatalf("CompilePython(stylesheet): %v", err)
	}
	if !strings.Contains(string(cssOut.Code), "class Metrics:") || !strings.Contains(string(cssOut.Code), "class Colors:") {
		t.Fatalf("expected stylesheet Metrics/Colors in output")
	}
	if len(cssOut.Stubs) == 0 {
		t.Fatalf("expected non-empty stubs for stylesheet")
	}

	surfPath := filepath.Join("surface", "testdata", "selection.fari")
	surfSrc, err := os.ReadFile(surfPath)
	if err != nil {
		t.Fatalf("read %s: %v", surfPath, err)
	}
	surfOut, err := CompilePython(surfSrc, codegen.PythonOptions{Stubs: true, Async: true})
	if err != nil {
		t.Fatalf("CompilePython(surface): %v", err)
	}
	if !strings.Contains(string(surfOut.Code), "def render(") || !strings.Contains(string(surfOut.Code), "FARI_CONTRACT_SHA256") {
		t.Fatalf("expected surface render() and FARI_CONTRACT_SHA256")
	}
	if len(surfOut.Stubs) == 0 {
		t.Fatalf("expected non-empty stubs for surface")
	}

	if _, err := CompilePython([]byte("fari 2\ninput x 1\n"), codegen.PythonOptions{}); err == nil {
		t.Fatalf("expected F4-TARGET for Fari 2 source")
	} else if d, ok := err.(*spec.Diag); !ok || d.Code != spec.ErrTarget {
		t.Fatalf("expected F4-TARGET diagnostic, got %v", err)
	}

	webSrc := []byte("fari 4\nexport web app\nend\n")
	if _, err := CompilePython(webSrc, codegen.PythonOptions{}); err == nil {
		t.Fatalf("expected F4-TARGET for web source")
	}
}
