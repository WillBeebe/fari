package fari5

import (
	"bytes"
	"os"
	"strings"
	"testing"
)

func example(t *testing.T, name string) []byte {
	t.Helper()
	src, err := os.ReadFile("../../examples/fari5/" + name + ".fari")
	if err != nil {
		t.Fatal(err)
	}
	return src
}

func TestHeaderAndFormat(t *testing.T) {
	for _, bad := range []string{"fari  5", "fari 5 extra", "fari 50", "fari 4\nfari 5", "x\nfari 5"} {
		if IsFari5([]byte(bad)) {
			t.Fatal(bad)
		}
	}
	for _, name := range []string{"caption", "timing"} {
		for _, src := range [][]byte{example(t, name), []byte("\uFEFF# notes\r\n" + strings.ReplaceAll(string(example(t, name)), "\n", "\r\n"))} {
			if !IsFari5(src) {
				t.Fatal(name)
			}
			f, err := Parse(src, name)
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(f.Lossless(), src) || !bytes.Equal(f.Format(), src) {
				t.Fatal("changed source", name)
			}
		}
	}
	src := bytes.Replace(example(t, "caption"), []byte("    preview answer"), []byte("\tpreview   answer # ok"), 1)
	f, err := Parse(src, "")
	if err != nil || !bytes.Contains(f.Format(), []byte("    preview answer # ok")) {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{bytes.Repeat([]byte{'x'}, MaxSource+1), {0}, {0xff}, []byte("fari 5\nexport conversation x\nend")} {
		if _, err := Parse(bad, ""); err == nil {
			t.Fatal("accepted bad source")
		}
	}
}
