package score

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"reflect"
	"testing"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
)

// The writer and reader share the oscillator. Pin the actual samples so
// coordinated changes cannot quietly make existing recordings unreadable.
func TestAcousticVersionOne(t *testing.T) {
	source := "# Ω\r\nfari 3\r\nx = a <say>"
	for i := 0; i < 64; i++ {
		source += fmt.Sprintf("<%02d>", i)
	}
	var buf bytes.Buffer
	if err := NewPerformance(source+"\n").Render(&buf, nil); err != nil {
		t.Fatal(err)
	}
	const want = "c6170e2abdd9b952019b21aae79a2e722ad2f164886700aabe464039b3d54d79"
	if got := fmt.Sprintf("%x", sha256.Sum256(buf.Bytes())); got != want {
		t.Fatalf("acoustic v1 recording changed: %s, want %s", got, want)
	}
}

func TestPerformanceSpellsTheSourceInPCM(t *testing.T) {
	const source = "# Ω\r\nfari 1\r\na = a <say><00><07><15>"
	p := NewPerformance(source)
	p.Event("say", "a", "<00><07><15>")
	p.Ruling("grant", true, "can proceed", []string{"a", "b"})
	tape := NewTape(limits.V1)
	if err := tape.Append(Phrase{From: "a", Kind: "say", Tokens: []uint16{0, 7, 15}}); err != nil {
		t.Fatal(err)
	}
	var a, b bytes.Buffer
	for _, buf := range []*bytes.Buffer{&a, &b} {
		if err := p.Render(buf, tape); err != nil {
			t.Fatal(err)
		}
	}
	data := a.Bytes()
	if !bytes.Equal(data, b.Bytes()) {
		t.Fatal("render consumed the performance")
	}
	if string(data[36:40]) != "data" || int(binary.LittleEndian.Uint32(data[40:])) != len(data)-44 || bytes.Contains(data, []byte(source)) {
		t.Fatal("expected only PCM after a standard WAV header")
	}
	// Inspect the literal notes in the samples, independently of ReadSource.
	pos := riffHeaderBytes + (sourceHeaderBytes+len(source)-12)*cellBytes
	for _, v := range []uint16{0, 7, 15} {
		wave, _ := notation.SoundOf(v)
		for i, want := range wave {
			got := int16(binary.LittleEndian.Uint16(data[pos:]))
			right := binary.LittleEndian.Uint16(data[pos+2:])
			if got != want || right != 0 {
				t.Fatalf("glyph %d sample %d: %d/%d", v, i, got, right)
			}
			pos += stride
		}
	}
	src, events, err := ReadPerformance(bytes.NewReader(data))
	want := []Event{{"say", []string{"a", "<00><07><15>"}}, {"grant", []string{"true", "can proceed"}}, {"recourse", []string{"a"}}, {"recourse", []string{"b"}}}
	if err != nil || string(src) != source || !reflect.DeepEqual(events, want) {
		t.Fatalf("decoded %q %+v %v", src, events, err)
	}
}

func TestPerformanceRoundTripEveryOctet(t *testing.T) {
	var all []byte
	for i := range 256 {
		all = append(all, byte(i))
	}
	p := NewPerformance("fari 1\nhello = a <say><00>")
	p.Event("bytes", string(all), "", "<00> <16> <01>", "\x00")
	var buf bytes.Buffer
	if err := p.Render(&buf, nil); err != nil {
		t.Fatal(err)
	}
	_, events, err := ReadPerformance(&buf)
	if err != nil || !reflect.DeepEqual(events, p.events) {
		t.Fatalf("events: %+v, %v", events, err)
	}
}

func TestAcousticErrors(t *testing.T) {
	var buf bytes.Buffer
	p := NewPerformance("fari 1\nhello = a <say><00>")
	if err := p.Render(&buf, nil); err != nil {
		t.Fatal(err)
	}
	data := buf.Bytes()
	for _, n := range []int{0, 40, 44, 80, len(data) - 1} {
		if _, err := ReadSource(bytes.NewReader(data[:n])); err == nil {
			t.Fatalf("accepted truncated file %d", n)
		}
	}
	for _, index := range []int{0, 12, 24, 36, 44, 44 + sourceHeaderBytes*cellBytes} {
		edited := bytes.Clone(data)
		edited[index] ^= 1
		if _, err := ReadSource(bytes.NewReader(edited)); err == nil {
			t.Fatalf("accepted changed byte %d", index)
		}
	}
	// Substitute a whole valid note. The checksum must still detect the edit.
	pos := 44 + sourceHeaderBytes*cellBytes
	copy(data[pos:], alphabet()['z'][:])
	if _, err := ReadSource(bytes.NewReader(data)); err == nil {
		t.Fatal("accepted changed cell")
	}
	if err := NewPerformance("").Render(io.Discard, nil); err == nil {
		t.Fatal("accepted empty source")
	}
	if err := p.Render(shortPCM{}, nil); !errors.Is(err, io.ErrShortWrite) {
		t.Fatal(err)
	}
}

type shortPCM struct{}

func (shortPCM) Write(b []byte) (int, error) { return len(b) - 1, nil }

func BenchmarkAcousticReadSource(b *testing.B) {
	var buf bytes.Buffer
	p := NewPerformance("fari 2\ninput n 5\nexpect n > 0\ngrant \"ok\"\n")
	if err := p.Render(&buf, nil); err != nil {
		b.Fatal(err)
	}
	wav := buf.Bytes()
	b.ReportAllocs()
	b.ResetTimer()
	for b.Loop() {
		if _, err := ReadSource(bytes.NewReader(wav)); err != nil {
			b.Fatal(err)
		}
	}
}
