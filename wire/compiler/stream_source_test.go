package compiler

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"strconv"
	"testing"
)

func TestStreamSourceLiteral(t *testing.T) {
	for _, version := range []int{1, 2} {
		src := fmt.Sprintf("fari %d\r\nmsg = a <say><00> # \"é\"\\\r", version)
		files, err := Generate([]byte(src))
		if err != nil {
			t.Fatal(err)
		}
		digest := fmt.Sprintf("%x", sha256.Sum256([]byte(src)))
		literal := sourceLiteral(src)
		value, err := strconv.Unquote(literal)
		if err != nil || value != src {
			t.Fatalf("source literal changed bytes: %q, %v", value, err)
		}
		for _, target := range []struct {
			code []byte
			want string
		}{
			{files.Go, literal},
			{files.Rust, "b" + literal},
		} {
			if bytes.Count(target.code, []byte(target.want)) != 1 || !bytes.Contains(target.code, []byte(digest)) {
				t.Fatalf("Fari %d: expected one embedded source and its exact digest", version)
			}
		}
	}
}
