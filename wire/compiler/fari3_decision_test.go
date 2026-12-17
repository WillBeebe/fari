package compiler

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const glyphDecisions = `fari 3
decision route_sound
    input tone <63>
    class = match tone
        <63> -> "highest"
        <16> -> "middle"
        _    -> "other"
    end
    note = a <say> $tone
    grant class
end
decision passthrough
    input <63><60>
    raw = a <say> $input
end
`

func TestFari3DecisionVersions(t *testing.T) {
	for _, line := range []string{"input tone <63>\nnote = a <say> $tone", "input <63>\nnote = a <say> $input", "expect <63> == <63>\ngrant true"} {
		for _, version := range []int{2, 3} {
			for _, symbol := range []string{"15", "16", "63", "64"} {
				src := fmt.Sprintf("fari %d\n%s\n", version, strings.ReplaceAll(line, "<63>", "<"+symbol+">"))
				want := symbol == "15" || version == 3 && symbol != "64"
				_, err := CompileGoLibrary([]byte(src), GoLibraryOptions{Package: "policy"})
				if (err == nil) != want {
					t.Errorf("source %q: expected valid=%t, got %v", src, want, err)
				}
			}
		}
	}
	pure, err := Generate([]byte("fari 3\nexpect <63> == <63>\ngrant true\n"))
	if err != nil || !bytes.Contains(pure.Go, []byte("stage.Main64(")) {
		t.Fatalf("expected six-bit main: %v", err)
	}
}

func TestFari3DecisionLibraries(t *testing.T) {
	files := make(map[string][]byte)
	for _, tc := range []struct{ name, src, route string }{
		{"Run", glyphDecisions, ""},
		{"Text", "fari 3\ninput x <04><01>\nanswer = a <say> $x\nserve /x $answer\n", "/x"},
		{"Number", "fari 3\ninput n <01>\nexpect n > 0\nanswer = a <say> \"ok\"\nserve /ok $answer\n", "/ok"},
		{"Raw", "fari 3\ninput <63>\nanswer = a <say> $input\n", ""},
	} {
		lib, err := CompileGoLibrary([]byte(tc.src), GoLibraryOptions{Package: "policy", Function: tc.name, Route: tc.route})
		if err != nil {
			t.Fatalf("%s: %v", tc.name, err)
		}
		if !bytes.Contains(lib, []byte("from Fari source 3.")) || bytes.Contains(lib, []byte("Fari 2 program")) || bytes.Contains(lib, []byte("github.com/")) {
			t.Fatalf("%s: expected standalone Fari 3 output\n%s", tc.name, lib)
		}
		files[tc.name+".go"] = lib
	}
	runTempGoTest(t, files, fmt.Sprintf(`package policy_test

import (
    "slices"
    "strings"
    "testing"
    "example.org/t2nums/policy"
)

func TestSixBits(t *testing.T) {
    in := policy.DefaultRouteSoundInput()
    if !slices.Equal(in.Tone, []uint16{63}) { t.Fatal(in) }
    all := make([]uint16, 64)
    for i := range all {
        all[i] = uint16(i)
        in.Tone = all[i:i+1]
        got, err := policy.RouteSound(in)
        want := "other"
        if i == 16 { want = "middle" }
        if i == 63 { want = "highest" }
        if err != nil || got.Value != want || !slices.Equal(got.Last, in.Tone) || got.SourceSHA256() != "%x" {
            t.Fatal(i,got,err)
        }
    }
    raw, err := policy.Raw(nil)
    if err != nil || !slices.Equal(raw.Last, []uint16{63}) { t.Fatal(raw,err) }
    pass, err := policy.Passthrough(all)
    if err != nil || !slices.Equal(pass.Last, all) { t.Fatal(pass,err) }
    for _, bad := range [][]uint16{{64}, {65535}, make([]uint16, 4097)} {
        if _, err := policy.RouteSound(policy.RouteSoundInput{Tone:bad}); err==nil { t.Fatal("accepted named",len(bad)) }
        if _, err := policy.Passthrough(bad); err==nil { t.Fatal("accepted unnamed",len(bad)) }
    }
    if text,err := policy.Text(policy.DefaultTextInput()); err!=nil || text!="A" { t.Fatal(text,err) }
    if _,err := policy.Text(policy.TextInput{X:[]uint16{4,33}}); err==nil || !strings.Contains(err.Error(), "printable ASCII") { t.Fatal("wide text",err) }
    if _,err := policy.Number(policy.NumberInput{N:[]uint16{16}}); err==nil || !strings.Contains(err.Error(), "canonical unsigned integer") { t.Fatal("wide number",err) }
}
`, sha256.Sum256([]byte(glyphDecisions))))
}

func TestFari3DecisionExecutable(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a native Go decision")
	}
	files, err := Generate([]byte(glyphDecisions))
	if err != nil {
		t.Fatal(err)
	}
	if files.SourceVersion != 3 || !strings.Contains(files.RustUnsupported, "Fari 3") || !bytes.Contains(files.Rust, []byte("from Fari source 3.")) ||
		!bytes.Contains(files.Go, []byte("stage.Execute64(")) || !bytes.Contains(files.Go, []byte("stage.DecisionDigest64(")) {
		t.Fatal("wrong source profile or target metadata")
	}
	dir := t.TempDir()
	src, exe := filepath.Join(dir, "main.go"), filepath.Join(dir, "decision")
	if err := os.WriteFile(src, files.Go, 0600); err != nil {
		t.Fatal(err)
	}
	build := exec.Command("go", "build", "-mod=readonly", "-o", exe, src)
	build.Dir = ".."
	build.Env = append(os.Environ(), "GOWORK=off", "GOPROXY=off")
	if out, err := build.CombinedOutput(); err != nil {
		t.Fatalf("build: %v\n%s", err, out)
	}
	for _, tc := range []struct {
		args    []string
		want    string
		invalid bool
	}{
		{[]string{"-decision", "route_sound"}, `value="highest"`, false},
		{[]string{"-decision", "route_sound", "-set", "tone=<16>"}, `value="middle"`, false},
		{[]string{"-decision", "passthrough", "-input", "<63><16><00>"}, "<say><63><16><00>", false},
		{[]string{"-decision", "route_sound", "-set=tone=<64>"}, "<63>", true},
		{[]string{"-decision", "route_sound", "-set=tone=" + strings.Repeat("<63>", 4097)}, "4096", true},
	} {
		out, err := exec.Command(exe, tc.args...).CombinedOutput()
		if (err != nil) != tc.invalid || !bytes.Contains(out, []byte(tc.want)) {
			t.Fatalf("expected %q invalid=%t, got %q: %v", tc.want, tc.invalid, out, err)
		}
	}
}
