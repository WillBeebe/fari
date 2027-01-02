package main

import (
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const schemaSource = `fari 5
export application replies

choice Strategy json "string"
  nil_only
  keep
end

export record BoolParams
  param: Utf8<0, 64>
  value: Bool
  strategy: Strategy
end
`

func TestSchemaCommand(t *testing.T) {
	t.Setenv("FARI_EXPERIMENTAL_APP", "")
	dir := t.TempDir()
	file := filepath.Join(dir, "replies.fari")
	if err := os.WriteFile(file, []byte(schemaSource), 0o600); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		args []string
		want string
	}{
		{[]string{"schema", file}, "FARI_EXPERIMENTAL_APP=1"},
		{[]string{"-experimental-app", "schema"}, "usage: faric schema"},
		{[]string{"-experimental-app", "schema", "-type", "Other", file}, `no type named "Other"`},
		{[]string{"-experimental-app", "schema", "-module", "m", file}, "needs -outdir"},
		{[]string{"-experimental-app", "schema", "-o", "a.json", "-outdir", "b", file}, "not both"},
		{[]string{"-experimental-app", "schema", "-decoders", "c", "-outdir", filepath.Join(dir, "no"), file}, "unknown decoder"},
	} {
		if err := command(c.args); err == nil || !strings.Contains(err.Error(), c.want) {
			t.Errorf("%v: got %v, want %q", c.args, err, c.want)
		}
	}

	out := filepath.Join(dir, "out")
	if err := command([]string{"schema", "-experimental-app", "-shape", "-outdir", out, file}); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(out, "replies.json"))
	if err != nil {
		t.Fatal(err)
	}
	var got map[string]struct{ Required []string }
	if err := json.Unmarshal(raw, &got); err != nil || len(got["bool_params"].Required) != 3 || strings.Contains(string(raw), "maxLength") {
		t.Errorf("%v: %s", err, raw)
	}

	// The Go decoder is a package that builds and reads a reply.
	if err := os.WriteFile(filepath.Join(out, "go.mod"), []byte("module example.org/replies\n\ngo 1.26\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(out, "replies_test.go"), []byte(`package replies

import "testing"

func TestDecode(t *testing.T) {
	for raw, want := range map[string]bool{
		`+"`"+`{"param":"p","value":false,"strategy":"nil_only"}`+"`"+`: true,
		`+"`"+`{"param":"p","value":false,"strategy":"maybe"}`+"`"+`:    false,
		`+"`"+`{"param":"p","strategy":"keep"}`+"`"+`:                   false,
	} {
		got := DecodeBoolParams(raw)
		if got.Ok != want || want && (got.Val.Value || got.Val.Strategy.Tag != "nil_only") {
			t.Errorf("%s: %+v", raw, got)
		}
	}
}
`), 0o600); err != nil {
		t.Fatal(err)
	}
	test := exec.Command("go", "test", "./...")
	test.Dir = out
	test.Env = append(os.Environ(), "GOWORK=off", "GOFLAGS=-mod=mod")
	if output, err := test.CombinedOutput(); err != nil {
		t.Errorf("%v\n%s", err, output)
	}

	// Writing the same files again changes nothing.
	if err := command([]string{"schema", "-experimental-app", "-shape", "-outdir", out, file}); err == nil {
		t.Error("overwrote existing files without -force")
	}
	if err := command([]string{"schema", "-experimental-app", "-shape", "-force", "-outdir", out, file}); err != nil {
		t.Error(err)
	}
}
