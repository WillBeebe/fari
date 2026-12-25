package main

import (
	"bytes"
	"fmt"
	"os"
	"slices"
	"strings"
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

func TestMain(m *testing.M) {
	if os.Getenv("FARI_SELFHOST_TEST_HELPER") == "1" {
		args := os.Args[1:]
		if slices.ContainsFunc(args, func(a string) bool { return strings.Contains(a, "fail") }) {
			os.Exit(1)
		}
		fmt.Print("ok:" + strings.Join(args, "|"))
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestEmitPoliciesParallelOrderAndError(t *testing.T) {
	t.Setenv("FARI_SELFHOST_TEST_HELPER", "1")
	list := make([]policy, 12)
	for i := range list {
		list[i] = policy{
			source: fmt.Sprintf("missing_%d.fari", i),
			output: fmt.Sprintf("out_%d.go", i),
			pkg:    fmt.Sprintf("pkg%d", i),
		}
	}
	got, err := emitPolicies(list, os.Args[0])
	if err != nil {
		t.Fatalf("emitPolicies failed: %v", err)
	}
	if len(got) != len(list) {
		t.Fatalf("len(got) = %d, want %d", len(got), len(list))
	}
	for i, p := range list {
		want := fmt.Sprintf("ok:go|-package|%s|%s", p.pkg, p.source)
		if string(got[i]) != want {
			t.Fatalf("got[%d] = %q, want %q", i, got[i], want)
		}
	}

	failList := []policy{
		{source: "ok0.fari", output: "out0.go", pkg: "ok0"},
		{source: "fail_first.fari", output: "out1.go", pkg: "fail1"},
		{source: "fail_second.fari", output: "out2.go", pkg: "fail2"},
	}
	_, err = emitPolicies(failList, os.Args[0])
	if err == nil || !strings.Contains(err.Error(), "fail_first.fari") {
		t.Fatalf("expected deterministic first failing policy error for fail_first.fari, got %v", err)
	}
}
