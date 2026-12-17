package main

import (
	"bytes"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/score"
)

func TestNativeStreamAudio(t *testing.T) {
	if testing.Short() {
		t.Skip("builds Go and Rust executables")
	}
	if _, err := exec.LookPath("rustc"); err != nil {
		t.Skip("needs rustc")
	}
	if b, _ := exec.Command("go", "env", "CGO_ENABLED").Output(); strings.TrimSpace(string(b)) != "1" {
		t.Skip("needs cgo")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	for _, version := range []string{"1", "2"} {
		t.Run("fari"+version, func(t *testing.T) {
			// No source file exists at execution time. Include a bare CR,
			// CRLF, quotes, a backslash, UTF-8, and no final newline.
			src := []byte(fmt.Sprintf("# café 🎵 \r \\ \"\r\nfari %s\r\ninput <04><01>\r\n"+
				"msg = a <say> $input\r\nechoed = b <echo> $msg @msg # fin", version))
			files, err := compiler.Generate(src)
			if err != nil {
				t.Fatal(err)
			}
			dir := t.TempDir()
			goExe, rustExe, err := native(files, "both", dir, module)
			if err != nil {
				t.Fatal(err)
			}
			const input = "<04><02>"
			var first []byte
			for _, exe := range []string{goExe, rustExe} {
				path := exe + ".wav"
				if out, err := exec.Command(exe, "-plan", "-input", input, "-wav", path).CombinedOutput(); err != nil {
					t.Fatalf("%s: %v\n%s", exe, err, out)
				}
				wav, err := os.ReadFile(path)
				if err != nil {
					t.Fatal(err)
				}
				if first != nil && !bytes.Equal(first, wav) {
					t.Fatal("Go and Rust recordings differ")
				}
				first = wav
			}
			got, events, err := score.ReadPerformance(bytes.NewReader(first))
			if err != nil || !bytes.Equal(got, src) {
				t.Fatalf("recovered source %q, want %q: %v", got, src, err)
			}
			want := []score.Event{
				{Kind: "input", Fields: []string{"", input}},
				{Kind: "say", Fields: []string{"1", "a", "4", "msg", input, "0"}},
				{Kind: "echo", Fields: []string{"2", "b", "5", "echoed", input, "1"}},
			}
			if !reflect.DeepEqual(events, want) {
				t.Fatalf("recovered events %+v, want %+v", events, want)
			}
		})
	}
}
