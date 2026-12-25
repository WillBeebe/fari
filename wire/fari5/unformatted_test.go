package fari5

import (
	"bytes"
	"go/format"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/core"
	"github.com/WillBeebe/fari/wire/fari4/spec"
)

const unformattedSampleF4 = `fari 4

export refrain above_half(x: Range<0,100>) -> Bool ! {}
    return x >= 50
end
`

func assertFormatParity(t *testing.T, name string, formatted, unformatted []byte) {
	t.Helper()
	gotFormatted, err := format.Source(unformatted)
	if err != nil {
		t.Fatalf("%s: format.Source(unformatted) failed: %v\n%s", name, err, unformatted)
	}
	if !bytes.Equal(gotFormatted, formatted) {
		t.Fatalf("%s: format.Source(unformatted) != formatted output", name)
	}
}

func TestUnformattedHooksAndFormatParity(t *testing.T) {
	libProf := spec.DefaultProfile()
	libFmt, err := fari4.CompileGoLibrary([]byte(unformattedSampleF4), codegen.LibraryOptions{Package: "sample"}, libProf)
	if err != nil {
		t.Fatalf("CompileGoLibrary formatted failed: %v", err)
	}
	libUnfmt, err := fari4.CompileGoLibrary([]byte(unformattedSampleF4), codegen.LibraryOptions{Package: "sample", SkipFormat: true}, libProf)
	if err != nil {
		t.Fatalf("CompileGoLibrary SkipFormat failed: %v", err)
	}
	assertFormatParity(t, "CompileGoLibrary", libFmt, libUnfmt)

	execProf := spec.DefaultProfile()
	execProf.Target = spec.TargetGoExec
	execMod, err := fari4.CheckWithProfile([]byte(unformattedSampleF4), "", execProf)
	if err != nil {
		t.Fatalf("CheckWithProfile(TargetGoExec) failed: %v", err)
	}
	emitExecFmt, diag := codegen.EmitGoExec(execMod, []byte(unformattedSampleF4), "")
	if diag != nil {
		t.Fatalf("EmitGoExec failed: %v", diag)
	}
	emitExecUnfmt, diag := codegen.EmitGoExecUnformatted(execMod, []byte(unformattedSampleF4), "")
	if diag != nil {
		t.Fatalf("EmitGoExecUnformatted failed: %v", diag)
	}
	assertFormatParity(t, "EmitGoExec", emitExecFmt, emitExecUnfmt)

	compExecFmt, err := fari4.CompileGoExec([]byte(unformattedSampleF4), spec.DefaultProfile())
	if err != nil {
		t.Fatalf("CompileGoExec failed: %v", err)
	}
	compExecUnfmt, err := fari4.CompileGoExecUnformatted([]byte(unformattedSampleF4), spec.DefaultProfile())
	if err != nil {
		t.Fatalf("CompileGoExecUnformatted failed: %v", err)
	}
	assertFormatParity(t, "CompileGoExec", compExecFmt, compExecUnfmt)

	prog, err := Compile(example(t, "caption"), "caption.fari")
	if err != nil {
		t.Fatalf("fari5.Compile(caption) failed: %v", err)
	}
	modCopy := *prog.module
	modCopy.Interface.SourceDigest = prog.raw
	asyncFmt, diag := codegen.EmitAsyncGo(&modCopy, "sample")
	if diag != nil {
		t.Fatalf("EmitAsyncGo failed: %v", diag)
	}
	asyncUnfmt, diag := codegen.EmitAsyncGoUnformatted(&modCopy, "sample")
	if diag != nil {
		t.Fatalf("EmitAsyncGoUnformatted failed: %v", diag)
	}
	assertFormatParity(t, "EmitAsyncGo", asyncFmt, asyncUnfmt)

	exeFmt, err := prog.GoExecutable()
	if err != nil {
		t.Fatalf("GoExecutable failed: %v", err)
	}
	exeUnfmt, err := prog.GoExecutableUnformatted()
	if err != nil {
		t.Fatalf("GoExecutableUnformatted failed: %v", err)
	}
	assertFormatParity(t, "GoExecutable", exeFmt, exeUnfmt)

	lib5, err := prog.GoLibrary("convlib")
	if err != nil {
		t.Fatalf("GoLibrary failed: %v", err)
	}
	if reFmt, err := format.Source(lib5); err != nil || !bytes.Equal(reFmt, lib5) {
		t.Fatalf("GoLibrary output is not gofmt-canonical: %v", err)
	}
}

func TestLowerSingleParseCacheAndEmptyFilename(t *testing.T) {
	cache := core.NewDeclInterfaceCache()
	src := example(t, "caption")
	p1, err := CompileCached(src, "", cache)
	if err != nil {
		t.Fatalf("CompileCached first pass failed: %v", err)
	}
	p2, err := CompileCached(src, "", cache)
	if err != nil {
		t.Fatalf("CompileCached second pass failed: %v", err)
	}
	if p1.Explain().InterfaceDigest != p2.Explain().InterfaceDigest {
		t.Fatalf("cache hit changed interface digest: %s != %s", p1.Explain().InterfaceDigest, p2.Explain().InterfaceDigest)
	}
	edited := bytes.Replace(src, []byte("128"), []byte("129"), 1)
	p3, err := CompileCached(edited, "", cache)
	if err != nil {
		t.Fatalf("CompileCached edited pass failed: %v", err)
	}
	if !bytes.Contains(mustGoExecutable(t, p3), []byte("129")) {
		t.Fatal("edited threshold 129 missing from compiled output after CompileCached")
	}

	// Ensure errors in decision still localize to decision line when filename is empty.
	bad := bytes.Replace(src, []byte("level >= 128"), []byte("e.epoch == 7"), 1)
	_, err = Compile(bad, "")
	list, ok := err.(spec.DiagList)
	if !ok || len(list) == 0 || list[0].Span.Start.Line != 17 || !strings.Contains(list[0].Error(), "e") {
		t.Fatalf("unexpected diagnostic with empty filename: %v", err)
	}
}

func mustGoExecutable(t *testing.T, p *Program) []byte {
	t.Helper()
	out, err := p.GoExecutableUnformatted()
	if err != nil {
		t.Fatalf("GoExecutableUnformatted failed: %v", err)
	}
	return out
}
