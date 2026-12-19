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

	"github.com/WillBeebe/fari/wire/limits"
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

func TestRunAndSendV2Bounds(t *testing.T) {
	v0, err := versionLimits(0)
	if err != nil || v0 != limits.V0 {
		t.Fatalf("versionLimits(0) = (%+v, %v), want V0", v0, err)
	}
	v1, err := versionLimits(1)
	if err != nil || v1 != limits.V1 {
		t.Fatalf("versionLimits(1) = (%+v, %v), want V1", v1, err)
	}
	if _, err := versionLimits(2); err == nil {
		t.Fatal("versionLimits(2) succeeded, want error")
	}
	if got := fariRunV2Raw(2, nil); got == 0 {
		t.Fatalf("FariRunV2 with bad version returned 0")
	}
	big := make([]uint16, 300)
	if got := fariRunV2Raw(0, big); got == 0 {
		t.Fatalf("FariRunV2(version=0) with 300 defaults returned 0, want failure")
	}
	if err := checkSendV2Output(4, true, 4, limits.V1.StreamSymbols); err != nil {
		t.Fatalf("checkSendV2Output exact fit failed: %v", err)
	}
	if err := checkSendV2Output(5, true, 4, limits.V1.StreamSymbols); err == nil {
		t.Fatal("checkSendV2Output allowed outCap overflow")
	}
	if err := checkSendV2Output(limits.V1.StreamSymbols+1, true, limits.V1.StreamSymbols+1, limits.V1.StreamSymbols); err == nil {
		t.Fatal("checkSendV2Output allowed streamLimit overflow")
	}

	// FariServe honors e.wide (0..63 when wide=true, 0..15 when wide=false).
	if err := fariServeCheck(false, []uint16{63}); err == nil || !strings.Contains(err.Error(), "expected <00> through <15>") {
		t.Fatalf("fariServeCheck(wide=false, <63>) = %v, want <00>..<15> rejection", err)
	}
	if err := fariServeCheck(true, []uint16{63}); err == nil || !strings.Contains(err.Error(), "missing native session") {
		t.Fatalf("fariServeCheck(wide=true, <63>) = %v, want symbol acceptance up to <63>", err)
	}
	if err := fariServeCheck(true, []uint16{64}); err == nil || !strings.Contains(err.Error(), "expected <00> through <63>") {
		t.Fatalf("fariServeCheck(wide=true, <64>) = %v, want <00>..<63> rejection", err)
	}
}

func TestCArchiveV2(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and links a C archive")
	}
	tmp := t.TempDir()
	bin := filepath.Join(tmp, "host_v2")
	archive := filepath.Join(tmp, "libfarirt.a")
	build := func(name string, args ...string) {
		t.Helper()
		if out, err := exec.Command(name, args...).CombinedOutput(); err != nil {
			t.Fatalf("%s: %v\n%s", name, err, out)
		}
	}
	build("go", "build", "-mod=readonly", "-trimpath", "-buildmode=c-archive", "-o", archive, ".")
	args := []string{"-I", tmp, "testdata/host_v2.c", archive, "-o", bin}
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

	runMode := func(mode string, extra ...string) ([]byte, error) {
		cmd := exec.Command(bin, extra...)
		cmd.Env = append(os.Environ(), "FARI_HOST_V2_MODE="+mode)
		return cmd.CombinedOutput()
	}

	if out, err := runMode("run_v2_bad_version"); err == nil || !strings.Contains(string(out), "unsupported native ABI version") {
		t.Fatalf("run_v2_bad_version: err=%v out=%s", err, out)
	}
	if out, err := runMode("run_v2_v0_overflow"); err == nil || !strings.Contains(string(out), "invalid native payload") {
		t.Fatalf("run_v2_v0_overflow: err=%v out=%s", err, out)
	}
	planCmd := exec.Command(bin, "-json", "-plan")
	planCmd.Env = append(os.Environ(), "FARI_HOST_V2_MODE=run_v2_v1_defaults")
	var plan bytes.Buffer
	planCmd.Stderr = &plan
	if err := planCmd.Run(); err != nil {
		t.Fatalf("run_v2_v1_defaults: %v\n%s", err, &plan)
	}
	var routes map[string]string
	if err := json.Unmarshal(plan.Bytes(), &routes); err != nil || routes["/v2ok"] != "AB\n" {
		t.Fatalf("run_v2_v1_defaults routes=%v err=%v raw=%s", routes, err, &plan)
	}
	if out, err := runMode("send_v2_overflow"); err == nil || !strings.Contains(string(out), "receipt exceeds native output bounds") {
		t.Fatalf("send_v2_overflow: err=%v out=%s", err, out)
	}
	for _, tc := range []struct{ mode, want string }{
		{"actors_v2_bad_in_size", "invalid native actor invocation or ABI layout"},
		{"actors_v2_bad_out_size", "invalid native actor invocation or ABI layout"},
		{"actors_v2_bad_version", "unsupported native ABI version"},
		{"actors_v2_wait_overflow", "exceeds output capacity 10"},
		{"actors_v2_await_overflow", "exceeds output capacity 10"},
	} {
		if out, err := runMode(tc.mode); err == nil || !strings.Contains(string(out), tc.want) {
			t.Fatalf("%s: err=%v out=%s", tc.mode, err, out)
		}
	}
	out, err := runMode("actors_v2_pool", "-json")
	if err != nil {
		t.Fatalf("actors_v2_pool: %v\n%s", err, out)
	}
	if !strings.Contains(string(out), `"t_solo"`) || !strings.Contains(string(out), `"t_tally"`) {
		t.Fatalf("actors_v2_pool unexpected output: %s", out)
	}
}
