package main

import (
	"bytes"
	"os"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
)

// The compiler linked into this test must reproduce its checked-in inputs.
// Unlike the two-stage bootstrap command, this runs in the ordinary Go suite
// without needing subprocesses or an already installed faric binary.
func TestCompilerReproducesPolicies(t *testing.T) {
	t.Chdir("../..")
	list, err := policies()
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range list {
		t.Run(p.pkg, func(t *testing.T) {
			src, err := os.ReadFile(p.source)
			if err != nil {
				t.Fatal(err)
			}
			var want []byte
			if p.async() {
				want, err = fari4.CompileAsyncGo(src, p.pkg)
			} else if frontend.IsApplication(src) {
				res, diags := frontend.Compile(p.source, src)
				if diags.HasErrors() || res == nil || res.Program == nil {
					t.Fatal(diags.Error())
				}
				out, emitErr := emitgo.Emit(res.Program, emitgo.Options{Package: p.pkg, Target: caps.TargetGoLib})
				if emitErr != nil {
					t.Fatal(emitErr)
				}
				want = out.Code
			} else {
				want, err = compiler.CompileGoLibrary(src, compiler.GoLibraryOptions{Package: p.pkg})
			}
			if err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(p.output)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(got, want) {
				t.Errorf("%s differs from the output for %s, run go -C wire generate ./internal/selfhost", p.output, p.source)
			}
		})
	}
}
