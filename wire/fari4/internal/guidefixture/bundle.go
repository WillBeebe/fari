// Package guidefixture supplies the Nectere model guides pinned by
// docs/fari4/conformance/legacy.json to the codegen and conformance tests.
package guidefixture

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"fmt"
	"io"
	"testing"
)

// Reproduce from the Apache-2.0 github.com/WillBeebe/nectere checkout with
//
//	git show 25b320ff239b59e7559a0db843faf80bab19db45:internal/modelguide/bundle.json | gzip -9n > bundle.json.gz
//
//go:embed bundle.json.gz
var compressed []byte

// Read verifies the source fixture independently of the expanded decisions.
func Read(t testing.TB) []byte {
	t.Helper()
	r, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	data, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	const want = "4bb1afa634f4ecd490ceb72a009fdb8d620261c0e8342adb9b6ab4334563b8ee"
	if got := fmt.Sprintf("%x", sha256.Sum256(data)); got != want {
		t.Fatalf("Nectere bundle.json SHA-256 = %s, want %s", got, want)
	}
	return data
}
