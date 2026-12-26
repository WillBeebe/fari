package canonical_test

import (
	"bytes"
	"testing"

	"github.com/WillBeebe/fari/file/canonical"
)

func TestCanonicalText(t *testing.T) {
	cases := []struct {
		name string
		in   []byte
		want []byte
	}{
		{"empty_nil", nil, []byte{}},
		{"empty_slice", []byte{}, []byte{}},
		{"bom_crlf", []byte("\xef\xbb\xbffari 1\r\na <say> \"hello\"\r\n"), []byte("fari 1\na <say> \"hello\"\n")},
		{"bare_cr_no_trailing_lf", []byte("fari 1\ra <say> \"hello\""), []byte("fari 1\na <say> \"hello\"\n")},
		{"already_canonical", []byte("fari 5\nexport application x\n"), []byte("fari 5\nexport application x\n")},
		{"only_bom", []byte("\xef\xbb\xbf"), []byte{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := canonical.Text(tc.in)
			if !bytes.Equal(got, tc.want) {
				t.Fatalf("Text(%q) = %q, want %q", tc.in, got, tc.want)
			}
			// Idempotence
			if again := canonical.Text(got); !bytes.Equal(again, got) {
				t.Fatalf("Text not idempotent: %q vs %q", again, got)
			}
		})
	}
}
