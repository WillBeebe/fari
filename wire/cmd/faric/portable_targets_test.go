package main

import (
	"bytes"
	"encoding/base64"
	"encoding/xml"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/score"
)

func requireTool(t *testing.T, name string) string {
	t.Helper()
	path, err := exec.LookPath(name)
	if err != nil {
		t.Skipf("requires %s", name)
	}
	return path
}

func checkedProcess(t *testing.T, dir, name string, args ...string) []byte {
	t.Helper()
	cmd := exec.Command(name, args...)
	cmd.Dir = dir
	out, err := cmd.Output()
	if err != nil {
		if e, ok := err.(*exec.ExitError); ok {
			t.Log(string(e.Stderr))
		}
		t.Fatal(err)
	}
	return out
}

func TestErlangGoParity(t *testing.T) {
	if testing.Short() {
		t.Skip("requires native compilation")
	}
	erl, erlc := requireTool(t, "erl"), requireTool(t, "erlc")
	dir := t.TempDir()
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	src := filepath.Join(module, "..", "examples", "actors.fari")
	if err := command([]string{"erlang", "-o", filepath.Join(dir, "ensemble.erl"), src}); err != nil {
		t.Fatal(err)
	}
	checkedProcess(t, dir, erlc, "-Werror", "ensemble.erl")
	goBin := filepath.Join(dir, "actors")
	if err := command([]string{"build", "-target", "go", "-o", goBin, src}); err != nil {
		t.Fatal(err)
	}
	receipts, err := actor.DecodeResults(checkedProcess(t, dir, goBin, "-json"))
	if err != nil {
		t.Fatal(err)
	}
	var expected []string
	for _, r := range receipts {
		var tokens []string
		for _, n := range r.Response.Tokens {
			tokens = append(tokens, strconv.Itoa(int(n)))
		}
		expected = append(expected, fmt.Sprintf("{'%s',{'%s',[%s]}}", r.Ticket, r.Response.Kind, strings.Join(tokens, ",")))
	}
	expr := "[" + strings.Join(expected, ",") + "] = ensemble:run(), halt()."
	checkedProcess(t, dir, erl, "-noshell", "-pa", dir, "-eval", expr)
}
func TestIntegerABIs(t *testing.T) {
	for _, target := range []string{"wasm", "cabi"} {
		t.Run(target, func(t *testing.T) {
			dir := t.TempDir()
			ext := ".wasm"
			if target == "cabi" {
				ext = ".go"
			}
			src := "../../../examples/fari4/signal.fari"
			if err := command([]string{target, "-o", filepath.Join(dir, "signal"+ext), src}); err != nil {
				t.Fatal(err)
			}
			// Six valid inputs in declaration order, followed by both bounds failures.
			want := "0,1,1,2,2,2,-1,-1"
			if target == "wasm" {
				var got string
				if node, err := exec.LookPath("node"); err == nil {
					js := `const moduleBytes = require('fs').readFileSync('signal.wasm');
const m = new WebAssembly.Module(moduleBytes);
if (WebAssembly.Module.imports(m).length) process.exit(1);
const f = new WebAssembly.Instance(m).exports.fari_advance;
console.log([f(0,0), f(0,1), f(1,0), f(1,1), f(2,0), f(2,1), f(-1,0), f(0,2)].join(','));`
					got = strings.TrimSpace(string(checkedProcess(t, dir, node, "-e", js)))
				} else if gjs, err := exec.LookPath("gjs"); err == nil {
					drvPath := filepath.Join(dir, "driver.mjs")
					js := `const GLib = imports.gi.GLib;
const [ok, moduleBytes] = GLib.file_get_contents('signal.wasm');
if (!ok) throw new Error('failed to read signal.wasm');
const m = new WebAssembly.Module(moduleBytes);
if (WebAssembly.Module.imports(m).length) throw new Error('unexpected imports');
const f = new WebAssembly.Instance(m).exports.fari_advance;
print([f(0,0), f(0,1), f(1,0), f(1,1), f(2,0), f(2,1), f(-1,0), f(0,2)].join(','));`
					if err := os.WriteFile(drvPath, []byte(js), 0600); err != nil {
						t.Fatal(err)
					}
					got = strings.TrimSpace(string(checkedProcess(t, dir, gjs, "-m", drvPath)))
				} else {
					t.Skip("requires node or gjs")
				}
				if got != want {
					t.Fatal(got)
				}
				return
			}
			if testing.Short() {
				t.Skip("requires native compilation")
			}
			cc := requireTool(t, "cc")
			if strings.TrimSpace(string(checkedProcess(t, dir, "go", "env", "CGO_ENABLED"))) != "1" {
				t.Skip("requires cgo")
			}
			checkedProcess(t, dir, "go", "build", "-buildmode=c-archive", "-o", "signal.a", "signal.go")
			main := `#include "signal.h"
#include <stdio.h>
int main(void) {
  for (int s=0;s<3;s++) for (int r=0;r<2;r++) printf("%d,", (int)fari_advance(s,r));
  printf("%d,%d", (int)fari_advance(-1,0), (int)fari_advance(0,2));
  return 0;
}`
			if err := os.WriteFile(filepath.Join(dir, "host.c"), []byte(main), 0600); err != nil {
				t.Fatal(err)
			}
			checkedProcess(t, dir, cc, "host.c", "signal.a", "-pthread", "-lm", "-o", "host")
			if got := string(checkedProcess(t, dir, filepath.Join(dir, "host"))); got != want {
				t.Fatal(got)
			}
		})
	}
}
func TestConversationScoreAndMIDI(t *testing.T) {
	dir := t.TempDir()
	src := "../../../examples/fari4/clarify_trace.fari"
	mid := filepath.Join(dir, "score.mid")
	back := filepath.Join(dir, "back.fari")
	svg := filepath.Join(dir, "score.svg")
	for _, args := range [][]string{{"score", "-o", svg, src}, {"midi", "-voices", "-o", mid, src}, {"check", "-o", back, mid}} {
		if err := command(args); err != nil {
			t.Fatal(err)
		}
	}
	original, err := os.ReadFile(src)
	if err != nil {
		t.Fatal(err)
	}
	restored, err := os.ReadFile(back)
	if err != nil || !bytes.Equal(restored, original) {
		t.Fatal("MIDI round trip", err)
	}
	f, err := os.Open(svg)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	d := xml.NewDecoder(f)
	var words [][]uint16
	var edges []string
	for {
		token, err := d.Token()
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatal(err)
		}
		el, ok := token.(xml.StartElement)
		if !ok {
			continue
		}
		var from, to string
		for _, a := range el.Attr {
			switch a.Name.Local {
			case "data-from":
				from = a.Value
			case "data-to":
				to = a.Value
			case "data-wav":
				w, err := score.ReadTokens(base64.NewDecoder(base64.StdEncoding, strings.NewReader(a.Value)))
				if err != nil {
					t.Fatal(err)
				}
				words = append(words, w)
			}
		}
		if from != "" {
			edges = append(edges, from+"-"+to)
		}
	}
	if len(words) != 5 || !slices.Equal(words[0], []uint16{0, 16}) || !slices.Equal(words[1], []uint16{63}) || len(words[2]) != 0 {
		t.Fatalf("frame audio %v", words)
	}
	if !slices.Equal(edges, []string{"1-2", "2-3", "3-4", "4-5"}) {
		t.Fatal(edges)
	}
}
