//go:build cgo && (darwin || linux)

package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestCArchive(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and links a C archive")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "host")
	archive := filepath.Join(tmp, "libfarirt.a")
	build := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	build("go", "build", "-mod=readonly", "-trimpath", "-buildmode=c-archive", "-o", archive, ".")
	args := []string{"-I", tmp, "testdata/host.c", archive, "-o", bin}
	if runtime.GOOS == "darwin" {
		args = append(args, "-framework", "CoreFoundation", "-framework", "Security")
	} else {
		args = append(args, "-pthread", "-ldl", "-lm", "-lresolv")
	}
	cc := os.Getenv("CC")
	if cc == "" {
		cc = "cc"
	}
	build(cc, args...)
	for _, tc := range []struct{ input, want string }{
		{"", "native program failed (status 9)"},
		{"<01>", "line 3: first assertion failed"},
		{"<02>", "line 6: invalid native payload"},
		{"<03>", "line 7: serve requires 2 to 4096 symbols"},
		{"<04>", "line 7: invalid native payload"},
		{"<05>", "line 7: expected <00> through <15>"},
	} {
		wav := filepath.Join(tmp, "failed.wav")
		var flags []string
		if tc.input != "" {
			flags = []string{"-input", tc.input, "-wav", wav}
		}
		out, err := exec.Command(bin, flags...).CombinedOutput()
		if err == nil || strings.TrimSpace(string(out)) != "fari: "+tc.want {
			t.Fatalf("input %s: %v\n%s", tc.input, err, out)
		}
		if _, err := os.Stat(wav); !os.IsNotExist(err) {
			t.Fatalf("wrote failed audio: %v", err)
		}
	}
	build(bin, "-help")
	cmd := exec.Command(bin, "-json", "-plan")
	var plan bytes.Buffer
	cmd.Stderr = &plan
	if err := cmd.Run(); err != nil {
		t.Fatalf("%v: %s", err, &plan)
	}
	var routes map[string]string
	var want strings.Builder
	for ch := '@'; ch <= 'O'; ch++ {
		want.WriteString(strings.Repeat(string(ch), 128))
	}
	want.WriteByte('\n')
	if json.Unmarshal(plan.Bytes(), &routes) != nil || routes["/echo"] != want.String() {
		t.Fatalf("wrong native stream response: %s", &plan)
	}
}
