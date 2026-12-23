package million_test

import (
	"bytes"
	"encoding/hex"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spelling"
	"github.com/WillBeebe/fari/wire/million"
	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/stream"
	"github.com/WillBeebe/nexum/v3/nex"
)

var edge = million.Word{0, 1, 63, 64, 65535, 65536, 999998, 999999}

// In each independent vector, every unsigned twenty-bit ID occupies five hex digits.
func TestVectors(t *testing.T) {
	for _, tc := range []struct {
		word million.Word
		hex  string
	}{
		{million.Word{}, strings.Repeat("00", 20)},
		{million.Word{999999, 999999, 999999, 999999, 999999, 999999, 999999, 999999}, strings.Repeat("f423f", 8)},
		{edge, "00000000010003f000400ffff10000f423ef423f"},
		{million.Word{939231, 109334, 532187, 926666, 675122, 100000, 826679, 667901}, "e54df1ab1681edbe23caa4d32186a0c9d37a30fd"},
	} {
		b, err := tc.word.Pack()
		if err != nil || hex.EncodeToString(b[:]) != tc.hex {
			t.Fatalf("pack %v: %x %v", tc.word, b, err)
		}
		w, err := million.Unpack(b[:])
		if err != nil || w != tc.word {
			t.Fatalf("unpack: %v %v", w, err)
		}
		tok, err := w.ToTokens()
		if err != nil || len(tok) != 40 {
			t.Fatalf("tokens: %v %v", tok, err)
		}
		for i, v := range tok {
			if v > 15 || "0123456789abcdef"[v] != tc.hex[i] {
				t.Fatalf("token %d: %v", i, v)
			}
		}
		payload, err := spelling.RenderPayloadScore(tok)
		if err != nil {
			t.Fatal(err)
		}
		back, err := payload.ReadTokens()
		if err != nil {
			t.Fatal(err)
		}
		if got, e := million.FromTokens(back); e != nil || got != w {
			t.Fatalf("PCM round trip %v %v", got, e)
		}
	}
	const literal = "<000000><000001><000063><000064><065535><065536><999998><999999>"
	if got, e := edge.Spell(); e != nil || got != literal {
		t.Fatalf("spelling %q %v", got, e)
	}
	if _, err := notation.Parse64(literal, 4096); err == nil {
		t.Fatal("legacy reader accepted a million literal")
	}
	for _, bad := range []string{"", literal[:63], literal + " ", literal[8:], literal + "<000000>", "<00000+>" + literal[8:], "[000000]" + literal[8:], "<００００００>" + literal[8:]} {
		if _, err := million.Parse(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestAllIDsInEachLane(t *testing.T) {
	for n := 0; n < million.Count; n++ {
		var w million.Word
		for j := range w {
			w[j] = million.ID((n + j*8191) % million.Count)
		}
		b, err := w.Pack()
		if err != nil {
			t.Fatal(err)
		}
		if v, err := million.Unpack(b[:]); err != nil || w != v {
			t.Fatalf("binary %d %v %v", n, v, err)
		}
		s, err := w.Spell()
		if err != nil {
			t.Fatal(err)
		}
		if v, err := million.Parse(s); err != nil || w != v {
			t.Fatalf("text %d %v %v", n, v, err)
		}
	}
}

func TestReject(t *testing.T) {
	for j := range edge {
		for _, bad := range []million.ID{1000000, 1048575, 1048576, ^million.ID(0)} {
			w := edge
			w[j] = bad
			if b, err := w.Pack(); err == nil || b != [million.Size]byte{} {
				t.Fatalf("packed %v", w)
			}
			if s, err := w.Spell(); err == nil || s != "" {
				t.Fatalf("spelled %v", w)
			}
			if tok, err := w.ToTokens(); err == nil || tok != nil {
				t.Fatalf("sent %v", w)
			}
			if bad > 1048575 {
				continue
			}
			var raw [million.Size]byte
			for k := 0; k < 20; k++ {
				i := j*20 + k
				raw[i/8] |= byte((bad>>(19-k))&1) << (7 - i%8)
			}
			if v, err := million.Unpack(raw[:]); err == nil || v != (million.Word{}) {
				t.Fatalf("accepted %d in lane %d", bad, j)
			}
			if _, err := million.FromTokens(spelling.BytesToNibbles(raw[:])); err == nil {
				t.Fatal("accepted reserved token sequence")
			}
		}
	}
	for _, n := range []int{0, 1, 17, 19, 21, 40} {
		if _, err := million.Unpack(make([]byte, n)); err == nil {
			t.Errorf("accepted %d bytes", n)
		}
		if _, err := million.FromTokens(make([]uint16, 2*n)); err == nil {
			t.Errorf("accepted %d tokens", 2*n)
		}
	}
	for i := range million.Tokens {
		tok := make([]uint16, million.Tokens)
		tok[i] = 16
		if _, err := million.FromTokens(tok); err == nil {
			t.Errorf("accepted non-nibble %d", i)
		}
	}
}

func TestSignedV1(t *testing.T) {
	schema := strings.Repeat("00", 32)
	pin, err := million.BundleDigest(schema)
	if err != nil || pin != "0a87674679ac8855d83a06f80d6af205759dbbf00305edc04a8c049aa26bb984" {
		t.Fatalf("digest %s %v", pin, err)
	}
	for _, bad := range []string{schema[1:], schema + "1", "A" + schema[1:], "g" + schema[1:]} {
		if _, err := million.BundleDigest(bad); err == nil {
			t.Fatalf("bad schema %s", bad)
		}
	}
	var keys [2]nex.Identity
	var pubs [2]nex.Public
	for i := range keys {
		keys[i], err = nex.NewIdentity()
		if err != nil {
			t.Fatal(err)
		}
		pubs[i], err = keys[i].Public()
		if err != nil {
			t.Fatal(err)
		}
	}
	peer := func(bundle string) *stream.Stream {
		s, err := stream.NewV1("million-test", bundle, pubs[0], pubs[1])
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	a, b := peer(pin), peer(pin)
	tok, err := edge.ToTokens()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := a.Sign(keys[0], "say", tok, "")
	if err != nil {
		t.Fatal(err)
	}
	wrong, err := million.BundleDigest(strings.Repeat("01", 32))
	if err != nil {
		t.Fatal(err)
	}
	// Same schema digest, old 100k profile. This fixed value keeps tests independent of that package.
	const prior = "839cad9bfb1f3ca1750f34e2931ed3c5bcb107be2c1294ef41ed7f47540b3551"
	for _, foreign := range []string{wrong, schema, prior} {
		receiver := peer(foreign)
		if _, err := receiver.Open(pubs[0].ID(), bytes.Clone(raw)); err == nil || receiver.Count() != 0 {
			t.Fatal("accepted wrong vocabulary pin")
		}
	}
	frame, err := b.Open(pubs[0].ID(), raw)
	if err != nil {
		t.Fatal(err)
	}
	if frame.Kind != "say" || a.Root() != b.Root() {
		t.Fatal("different verified turn")
	}
	if got, e := million.FromTokens(frame.Tokens); e != nil || got != edge {
		t.Fatalf("decoded %v %v", got, e)
	}
}

func BenchmarkRoundTrip(b *testing.B) {
	w := edge
	b.ReportAllocs()
	for b.Loop() {
		data, e := w.Pack()
		if e != nil {
			b.Fatal(e)
		}
		w, e = million.Unpack(data[:])
		if e != nil {
			b.Fatal(e)
		}
	}
	if w != edge {
		b.Fatal(w)
	}
}
