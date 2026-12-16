package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestNativeConversation(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs a native executable")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	src := filepath.Join(module, "..", "examples", "repair.fari")
	tmp := t.TempDir()
	exe := filepath.Join(tmp, "duet")
	if err := command([]string{"build", "-target", "go", "-o", exe, src}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name  string
		args  []string
		names []string
	}{
		{"repair", nil, []string{"opening", "song", "reading", "dissent", "question", "answer", "heard"}},
		{"agree", []string{"-input", "<01><03><05><00><10><09><08><05>"}, []string{"opening", "song", "reading", "coda", "close"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wav := filepath.Join(tmp, tc.name+".wav")
			cmd := exec.Command(exe, append([]string{"-json", "-wav", wav}, tc.args...)...)
			cmd.Dir = tmp
			cmd.Env = []string{"PATH=" + tmp}
			got, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("%v: %s", err, got)
			}
			lines := bytes.Split(bytes.TrimSpace(got), []byte("\n"))
			if len(lines) != len(tc.names) {
				t.Fatalf("%s", got)
			}
			prev := ""
			for i, line := range lines {
				var r struct {
					Name, Root, ID, ReplyTo string
					Seq                     int
					Tokens                  []uint16
				}
				if err := json.Unmarshal(line, &r); err != nil {
					t.Fatal(err)
				}
				if r.Seq != i+1 || r.Name != tc.names[i] || r.ReplyTo != prev || len(r.Root) != 64 || len(r.ID) != 64 {
					t.Fatalf("unexpected receipt: %s", line)
				}
				if slices.Contains([]string{"song", "answer", "heard"}, r.Name) && !slices.Equal(r.Tokens, []uint16{1, 3, 5, 0, 10, 9, 8, 5}) {
					t.Fatalf("expected complete phrase: %s", line)
				}
				prev = r.ID
			}
			data, err := os.ReadFile(wav)
			if err != nil || len(data) <= 44 || string(data[:4]) != "RIFF" {
				t.Fatalf("invalid wav %v", err)
			}
		})
	}
	if out, err := exec.Command(exe, "-input", "").CombinedOutput(); err == nil || !strings.Contains(string(out), "at least one input symbol") {
		t.Fatalf("%v: %s", err, out)
	}
}

func TestGoOutput(t *testing.T) {
	source := "../../../examples/first.fari"
	dest := filepath.Join(t.TempDir(), "source.go")
	if err := command([]string{"check", source}); err != nil {
		t.Fatal(err)
	}
	args := []string{"go", "-o", dest, source}
	if err := command(args); err != nil {
		t.Fatal(err)
	}
	if err := command(args); !os.IsExist(err) {
		t.Fatal("refuse to overwrite output", err)
	}
	data, err := os.ReadFile(dest)
	if err != nil || !bytes.Contains(data, []byte("package main")) {
		t.Fatal("expected Go main", err)
	}
	for _, args := range [][]string{{}, {"check", "foo.go"}, {"go", "-o", source, source}, {"run"}, {"unknown", source}} {
		if err := command(args); err == nil {
			t.Fatal("accepted", args)
		}
	}
}

func TestHestiaEncore(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs native encore")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	src := filepath.Join(module, "..", "examples", "encore.fari")
	exe := filepath.Join(t.TempDir(), "encore")
	if err := command([]string{"build", "-target", "go", "-o", exe, src}); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		args []string
		name string
		from string
	}{
		{nil, "twist", "a"}, {[]string{"-input", "<07><11>"}, "echo", "b"},
	} {
		out, err := exec.Command(exe, append([]string{"-json"}, tc.args...)...).CombinedOutput()
		if err != nil {
			t.Fatalf("%v: %s", err, out)
		}
		lines := bytes.Split(bytes.TrimSpace(out), []byte("\n"))
		var r struct{ Name, From string }
		if len(lines) != 3 || json.Unmarshal(lines[2], &r) != nil || r.Name != tc.name || r.From != tc.from {
			t.Fatalf("wrong ending: %s", out)
		}
	}
}
