package compiler

import (
	"bytes"
	"testing"
)

func TestStreamEntryPoints(t *testing.T) {
	for _, tc := range []struct {
		source  string
		version int
		entry   string
		rust    bool
	}{
		{`fari 1
hello = a <say> "ok"`, 1, "stage.Main(", true},
		{`fari 2
hello = a <say> "ok"`, 2, "stage.MainV1(", true},
		{`fari 2
input message "ok"
hello = a <say> $message`, 2, "stage.ExecuteV1(", false},
		{`fari 2
decision example
grant "yes"
end`, 2, "stage.ExecuteV1(", false},
		{`fari 2
grant "yes"`, 2, "stage.MainV1(", false},
	} {
		files, err := Generate([]byte(tc.source))
		if err != nil {
			t.Fatal(err)
		}
		if files.SourceVersion != tc.version || !bytes.Contains(files.Go, []byte(tc.entry)) || (files.RustUnsupported == "") != tc.rust {
			t.Errorf("wrong target metadata or entry point for %q: version %d, Rust restriction %q, entry point %q", tc.source, files.SourceVersion, files.RustUnsupported, tc.entry)
		}
	}
}

func TestGoLibraryLiteralZeroRecourse(t *testing.T) {
	const src = `fari 2
score = 1 divided by 0 recourse 7
expect score == 7
grant "ok"`
	lib, err := CompileGoLibrary([]byte(src), GoLibraryOptions{Package: "policy", Function: "Check"})
	if err != nil {
		t.Fatal(err)
	}
	runTempGoTest(t, map[string][]byte{"check.go": lib}, `package check_test
import (
	"testing"
	"example.org/t2nums/policy"
)

func TestCheck(t *testing.T) {
	got,err:=policy.Check(nil)
	if err!=nil || got.Ruling!="grant" || got.Value!="ok" {t.Fatalf("unexpected result %+v, %v",got,err)}
}
`)
}
