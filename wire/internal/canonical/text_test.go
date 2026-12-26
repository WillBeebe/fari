package canonical_test

import (
	"bytes"
	"go/ast"
	"go/parser"
	"go/printer"
	"go/token"
	"os"
	"path/filepath"
	"testing"

	"github.com/WillBeebe/fari/wire/internal/canonical"
)

func TestCanonicalTextVectors(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want []byte
	}{
		{"empty_nil", nil, []byte{}},
		{"empty_slice", []byte{}, []byte{}},
		{"bom_crlf", []byte("\xef\xbb\xbffari 1\r\na <say> \"hello\"\r\n"), []byte("fari 1\na <say> \"hello\"\n")},
		{"bare_cr_no_trailing_lf", []byte("fari 1\ra <say> \"hello\""), []byte("fari 1\na <say> \"hello\"\n")},
		{"mixed_crlf_cr_lf", []byte("a\r\nb\rc\n\nd"), []byte("a\nb\nc\n\nd\n")},
		{"already_canonical", []byte("fari 5\nexport application x\n"), []byte("fari 5\nexport application x\n")},
		{"only_bom", []byte("\xef\xbb\xbf"), []byte{}},
		{"utf8_multibyte", []byte("\xef\xbb\xbfcaf\xc3\xa9\r\n"), []byte("caf\xc3\xa9\n")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := canonical.Text(tc.in)
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("Text(%q) = %q, want %q", tc.in, got, tc.want)
			}
			if again := canonical.Text(got); !bytes.Equal(again, got) {
				t.Fatalf("Text not idempotent: %q vs %q", again, got)
			}
		})
	}
}

func normalizedTextFuncBody(t *testing.T, path string) []byte {
	t.Helper()
	fset := token.NewFileSet()
	af, err := parser.ParseFile(fset, path, nil, 0)
	if err != nil {
		t.Fatalf("parse %s: %v", path, err)
	}
	for _, decl := range af.Decls {
		fn, ok := decl.(*ast.FuncDecl)
		if ok && fn.Recv == nil && fn.Name.Name == "Text" {
			var buf bytes.Buffer
			if err := printer.Fprint(&buf, fset, fn.Type); err != nil {
				t.Fatal(err)
			}
			buf.WriteByte(' ')
			if err := printer.Fprint(&buf, fset, fn.Body); err != nil {
				t.Fatal(err)
			}
			return buf.Bytes()
		}
	}
	t.Fatalf("func Text not found in %s", path)
	return nil
}

func TestCanonicalTextSourceParity(t *testing.T) {
	wirePath := "text.go"
	authPath := filepath.Join("..", "..", "..", "file", "canonical", "text.go")
	if _, err := os.Stat(authPath); err != nil {
		if os.IsNotExist(err) {
			t.Skipf("authoritative sibling file absent in standalone module view: %s", authPath)
		}
		t.Fatal(err)
	}
	wireBody := normalizedTextFuncBody(t, wirePath)
	authBody := normalizedTextFuncBody(t, authPath)
	if !bytes.Equal(wireBody, authBody) {
		t.Fatalf("wire/internal/canonical.Text body drifted from authoritative %s:\n--- wire ---\n%s\n--- file/canonical ---\n%s", authPath, wireBody, authBody)
	}
}
