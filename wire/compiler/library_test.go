package compiler

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestGoLibraryChecks(t *testing.T) {
	const src = "fari 1\nx = a <say> \"ok\"\n"
	for _, opt := range []GoLibraryOptions{
		{}, {Package: "_"}, {Package: "main"}, {Package: "for"}, {Package: "p\nvar x int"},
		{Package: "p", Function: "run"}, {Package: "p", Function: "Run()"},
		{Package: "p", Route: "/missing"},
	} {
		if _, err := CompileGoLibrary([]byte(src), opt); err == nil {
			t.Errorf("accepted invalid options %+v", opt)
		}
	}
	for _, tc := range []struct{ src, want string }{
		{"fari 1\nspawn ada\n", "actor"},
		{src + "remember $x $x 0.9", "remember"},
		{src + "if recalled $x $x 0.9\nserve /ok $x\nend", "memory"},
		{src + "if x != x\ny = b <echo> $x @unknown\nend", "unknown receipt"},
	} {
		_, err := CompileGoLibrary([]byte(tc.src), GoLibraryOptions{Package: "p"})
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("expected %q for %q, got %v", tc.want, tc.src, err)
		}
	}
}

// Build several translations into one package. Its consumer has only the
// standard library available, with no Fari modules or workspace.
func TestGoLibraryImport(t *testing.T) {
	dir := t.TempDir()
	if err := os.Mkdir(filepath.Join(dir, "policy"), 0700); err != nil {
		t.Fatal(err)
	}
	write := func(file string, data []byte) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, file), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod", []byte("module example.org/librarytest\n\ngo 1.26.0\n"))
	generate := func(fn, route, source string) {
		t.Helper()
		opt := GoLibraryOptions{Package: "policy", Function: fn, Route: route}
		out, err := CompileGoLibrary([]byte(source), opt)
		if err != nil {
			t.Fatal(err)
		}
		again, err := CompileGoLibrary([]byte(source), opt)
		if err != nil || !bytes.Equal(out, again) {
			t.Fatalf("unstable translation of %s: %v", fn, err)
		}
		write("policy/generated"+fn+".go", out)
	}
	const echo = `fari 1
input <04><01>
x = a <say> $input
heard = b <echo> $x @x
expect heard == input
`
	generate("", "", echo+"serve /first $x\nserve /second $heard")
	generate("Choose", "/result", echo+`
a = a <say> "A"
repeat 2
    if a == input
        break
    end
    expect heard != a
end
if heard != a
    start = a <part> "!"
    other = b <part> "abandoned"
    choice = a <end> $input @start
    abandoned = b <cancel> @other
    serve /result $choice
else
    choice = a <say> "default"
    serve /result $choice
end`)
	generate("Optional", "/x", echo+"if heard == x\nserve /other $heard\nelse\nserve /x $x\nend")
	generate("Duplicate", "/x", echo+"serve /x $x\nserve /x $heard")
	generate("LateFailure", "/x", echo+"serve /x $x\nexpect x != heard")
	generate("Fixed", "/x", "fari 1\nx = a <say> \"yes\"\nserve /x $x")
	generate("NoRoutes", "", "fari 1\nx = a <say><01>\ny = b <part><02>\nz = b <cancel> @y")

	write("use_test.go", []byte(`package use_test

import (
    "slices"
    "testing"
    "example.org/librarytest/policy"
)

func TestCalls(t *testing.T) {
    in := []uint16{4, 2}
    got, err := policy.Run(in)
    if err != nil || got.Routes["/first"] != "B" || got.Routes["/second"] != "B" ||
        !slices.Equal(got.Last, in) { t.Fatal(got, err) }
    got.Last[0] = 0
    if in[0] != 4 { t.Fatal("result aliases argument") }
    if s, err := policy.Choose(nil); err != nil || s != "default" { t.Fatal(s, err) }
    if s, err := policy.Choose(in); err != nil || s != "!B" { t.Fatal(s, err) }
    if s, err := policy.Fixed(nil); err != nil || s != "yes" { t.Fatal(s, err) }
    if _, err := policy.Fixed(in); err == nil { t.Fatal("undeclared input") }
    if v, err := policy.NoRoutes(nil); err != nil || len(v.Routes) != 0 ||
        !slices.Equal(v.Last, []uint16{1}) { t.Fatal(v, err) }
    for _, bad := range [][]uint16{{}, {16, 1}, make([]uint16, 257), {4}, {0, 1}} {
        if _, err := policy.Choose(bad); err == nil { t.Fatalf("accepted %v", bad) }
    }
    for _, call := range []func([]uint16) (string, error){
        policy.Optional, policy.Duplicate, policy.LateFailure,
    } {
        if s, err := call(nil); err == nil || s != "" { t.Fatalf("expected failure, got %q, %v", s, err) }
    }
}
`))
	cmd := exec.Command("go", "test", "-count=1", "./...")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off", "GOFLAGS=-mod=readonly")
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("import generated package: %v\n%s", err, out)
	}
}
