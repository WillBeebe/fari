package score

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/notation"
)

func render(t *testing.T, phrases ...Phrase) []byte {
	t.Helper()
	var b bytes.Buffer
	if err := Render(&b, phrases); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestDuet(t *testing.T) {
	call := Phrase{"a", "end", []uint16{1, 8, 15}}
	reply := Phrase{"b", "echo", call.Tokens}
	got := render(t, call, reply)
	again := render(t,
		Phrase{"b", "part", []uint16{7}}, Phrase{"b", "cancel", nil},
		Phrase{"a", "part", []uint16{1, 8}},
		call, reply)
	if !bytes.Equal(got, again) {
		t.Fatal("provisional fragments or cancelled speech changed the performance")
	}

	// Two three-note utterances with a breath each, then two beats of release.
	const dataBytes = 10 * 9600 * 4
	if len(got) != 44+dataBytes || string(got[0:4]) != "RIFF" ||
		string(got[8:16]) != "WAVEfmt " || string(got[36:40]) != "data" {
		t.Fatal("invalid WAVE layout")
	}
	le := binary.LittleEndian
	for pos, want := range map[int]uint32{4: dataBytes + 36, 16: 16, 24: 32000, 28: 128000, 40: dataBytes} {
		if le.Uint32(got[pos:]) != want {
			t.Errorf("wrong header field at %d", pos)
		}
	}
	for pos, want := range map[int]uint16{20: 1, 22: 2, 32: 4, 34: 16} {
		if le.Uint16(got[pos:]) != want {
			t.Errorf("wrong header field at %d", pos)
		}
	}

	// The leading handsets should be audible and occupy opposite stereo sides.
	for side, start := range []int{0, 4 * pulse} {
		var energy [2]int64
		for i := range pulse {
			for ch := range energy {
				x := int64(int16(le.Uint16(got[44+(start+i)*4+2*ch:])))
				energy[ch] += x * x
			}
		}
		if energy[side] <= energy[1-side] || energy[1-side] == 0 {
			t.Fatalf("unexpected stereo energy for side %d: %v", side, energy)
		}
	}
}

func TestSilence(t *testing.T) {
	question := render(t, Phrase{"b", "which", nil})
	if len(question) != riffHeaderBytes+ring*pulse*stride ||
		bytes.Count(question[riffHeaderBytes:], []byte{0}) != len(question)-riffHeaderBytes {
		t.Fatal("empty questions must yield silence")
	}
	if len(render(t)) != 44 {
		t.Fatal("an empty performance should contain just the header")
	}
}

func TestEverySymbolSoundsAtItsPitch(t *testing.T) {
	for channel, voice := range []string{"a", "b"} {
		var previousHz float64
		for symbol := uint16(0); symbol <= notation.MaxSymbol64; symbol++ {
			tape := NewTape64()
			if err := tape.Append(Phrase{voice, "say", []uint16{symbol}}); err != nil {
				t.Fatal(err)
			}
			var out bytes.Buffer
			if err := tape.Render(&out); err != nil {
				t.Fatal(err)
			}
			pcm := out.Bytes()[riffHeaderBytes:]
			hz, err := notation.Frequency(symbol)
			if err != nil || hz <= previousHz {
				t.Fatalf("expected distinct ascending pitch for <%02d>, got %v: %v", symbol, hz, err)
			}
			previousHz = hz
			// Project the attack pulse onto its expected fundamental.
			var sine, cosine float64
			for i := range pulse {
				v := float64(int16(binary.LittleEndian.Uint16(pcm[i*stride+channel*2:])))
				s, c := math.Sincos(2 * math.Pi * hz * float64(i) / rate)
				sine += v * s
				cosine += v * c
			}
			if math.Hypot(sine, cosine)/pulse < 300 {
				t.Fatalf("%s <%02d>: missing fundamental at %.3f Hz", voice, symbol, hz)
			}
			if symbol == 0 && len(bytes.Trim(pcm[pulse*stride:], "\x00")) != 0 {
				t.Fatalf("%s <00>: note continued into the breath", voice)
			}
		}
	}
}

func TestZeroDoesNotMaskPriorRelease(t *testing.T) {
	const beat = pulse * stride
	for _, voice := range []string{"a", "b"} {
		got := render(t, Phrase{voice, "say", []uint16{0, 0, 7, 0, 0, 0, 0}})[riffHeaderBytes:]
		solo := got[:beat]
		for _, step := range []int{1, 6} {
			if !bytes.Equal(solo, got[step*beat:(step+1)*beat]) {
				t.Fatalf("%s: isolated zero changed on beat %d", voice, step)
			}
		}
		for step := 3; step < 6; step++ {
			if bytes.Equal(solo, got[step*beat:(step+1)*beat]) {
				t.Fatalf("%s: lost preceding release on beat %d", voice, step)
			}
		}
	}
}

func TestInvalidScoreNeverWrites(t *testing.T) {
	for _, bad := range []Phrase{
		{"c", "say", []uint16{1}},
		{"b", "say", []uint16{16}},
		{"b", "say", make([]uint16, maxPulses)},
	} {
		var b bytes.Buffer
		err := Render(&b, []Phrase{{"a", "say", []uint16{1}}, bad})
		if err == nil || b.Len() != 0 {
			t.Fatalf("invalid score: err=%v bytes=%d", err, b.Len())
		}
	}
}

type brokenWriter struct{ bytes.Buffer }

func (w *brokenWriter) Write(b []byte) (int, error) {
	if w.Len() == 0 {
		return w.Buffer.Write(b)
	}
	return 0, io.ErrClosedPipe
}

func TestWriteFailure(t *testing.T) {
	err := Render(&brokenWriter{}, []Phrase{{"b", "echo", []uint16{4}}})
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatalf("lost audio write failure: %v", err)
	}
}

type shortWriter struct{}

func (shortWriter) Write(b []byte) (int, error) { return len(b) - 1, nil }

func TestShortHeader(t *testing.T) {
	if err := Render(shortWriter{}, nil); !errors.Is(err, io.ErrShortWrite) {
		t.Fatalf("short header write reported %v", err)
	}
}
