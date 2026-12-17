package score

import (
	"bytes"
	"encoding/binary"
	"math"
	"testing"

	"github.com/WillBeebe/fari/wire/limits"
)

func pulseRMS(wav []byte, headerBytes, pulseIdx int) (left, right float64) {
	le := binary.LittleEndian
	start := headerBytes + pulseIdx*pulse*stride
	var sumL, sumR float64
	for i := range pulse {
		l := float64(int16(le.Uint16(wav[start+i*4:]))) / 32767
		r := float64(int16(le.Uint16(wav[start+i*4+2:]))) / 32767
		sumL += l * l
		sumR += r * r
	}
	return math.Sqrt(sumL / pulse), math.Sqrt(sumR / pulse)
}

func renderChordWAV(t *testing.T, lim limits.Limits, c Chord) []byte {
	t.Helper()
	tape := NewTape(lim)
	if err := tape.AppendChord(c); err != nil {
		t.Fatalf("AppendChord: %v", err)
	}
	var buf bytes.Buffer
	if err := tape.Render(&buf); err != nil {
		t.Fatalf("Render: %v", err)
	}
	return buf.Bytes()
}

func TestChoirSingleBeatAndMultiSymbolLength(t *testing.T) {
	// 16 distinct 1-symbol/2-symbol words step simultaneously for max(len)=2 pulses + 1 breath + 2 release = 5 pulses.
	voices := make([]Voice, limits.V1.ScoreVoices)
	for i := range voices {
		sym := uint16(i%15 + 1)
		toks := []uint16{sym}
		if i == 15 {
			toks = []uint16{0, 1}
		}
		voices[i] = Voice{Tokens: toks, Count: 16 - i}
	}
	wav := renderChordWAV(t, limits.V1, Chord{Voices: voices})
	wantData := uint32(5 * pulse * stride)
	if len(wav) != riffHeaderBytes+int(wantData) {
		t.Fatalf("got %d bytes, want %d", len(wav), riffHeaderBytes+int(wantData))
	}
	if binary.LittleEndian.Uint32(wav[40:44]) != wantData {
		t.Fatalf("bad data size header: %d", binary.LittleEndian.Uint32(wav[40:44]))
	}
	// Pulse 0 must carry audible signal in both stereo channels (16 voices panned L..R).
	l0, r0 := pulseRMS(wav, riffHeaderBytes, 0)
	if l0 == 0 || r0 == 0 {
		t.Fatalf("expected stereo chord energy on pulse 0, got L=%v R=%v", l0, r0)
	}

	// Shorter voice rests after finishing without truncating longer voice (4 pulses + 1 breath + 2 release = 7).
	multi := renderChordWAV(t, limits.V1, Chord{Voices: []Voice{
		{Tokens: []uint16{1, 2, 3, 4}, Count: 10},
		{Tokens: []uint16{8}, Count: 5},
	}})
	if len(multi) != riffHeaderBytes+7*pulse*stride {
		t.Fatalf("multi-symbol chord len=%d, want %d", len(multi), riffHeaderBytes+7*pulse*stride)
	}
}

func TestChoirRankingTop16TieBreakAndAbstentions(t *testing.T) {
	// Build 16 distinct 1-symbol words [1]..[15] plus [1, 1] all with count 1.
	top16 := make([]Voice, 0, 16)
	for s := uint16(1); s <= 15; s++ {
		top16 = append(top16, Voice{Tokens: []uint16{s}, Count: 1})
	}
	// [1, 1] is lexicographically smaller than [2], so put [15, 1] as 16th and [15, 2], [15, 3] as 17th/18th.
	top16 = append(top16, Voice{Tokens: []uint16{15, 1}, Count: 1})

	baseWAV := renderChordWAV(t, limits.V1, Chord{Voices: top16})

	// Add lower-ranked ties [15, 2], [15, 3] plus empty abstentions and zero-count entries; reverse order.
	withExtras := append([]Voice(nil), top16...)
	withExtras = append(withExtras,
		Voice{Tokens: []uint16{15, 2}, Count: 1},
		Voice{Tokens: []uint16{15, 3}, Count: 1},
		Voice{Tokens: nil, Count: 5000},
		Voice{Tokens: []uint16{}, Count: 5000},
		Voice{Tokens: []uint16{15, 15}, Count: 0},
	)
	for i, j := 0, len(withExtras)-1; i < j; i, j = i+1, j-1 {
		withExtras[i], withExtras[j] = withExtras[j], withExtras[i]
	}
	extraWAV := renderChordWAV(t, limits.V1, Chord{Voices: withExtras})
	if !bytes.Equal(baseWAV, extraWAV) {
		t.Fatal("omitted voices beyond top 16, abstentions, or input ordering changed output")
	}

	// Higher singer count beats lexicographically smaller word: promote [15, 2] to count 2, displacing [15, 1].
	promoted := append([]Voice(nil), top16...)
	promoted = append(promoted, Voice{Tokens: []uint16{15, 2}, Count: 2})
	wantPromoted := append([]Voice(nil), top16[:15]...)
	wantPromoted = append(wantPromoted, Voice{Tokens: []uint16{15, 2}, Count: 2})
	if !bytes.Equal(renderChordWAV(t, limits.V1, Chord{Voices: promoted}), renderChordWAV(t, limits.V1, Chord{Voices: wantPromoted})) {
		t.Fatal("higher count failed to displace lexicographically smaller 16th voice")
	}

	// All-empty / abstention chord produces 1 silent beat + 1 breath, byte-identical to Phrase{"b", "which", nil}.
	emptyWAV := renderChordWAV(t, limits.V1, Chord{Voices: []Voice{
		{Tokens: nil, Count: 1000},
		{Tokens: []uint16{}, Count: 500},
	}})
	zeroWAV := renderChordWAV(t, limits.V1, Chord{})
	wantSilent := render(t, Phrase{From: "b", Kind: "which", Tokens: nil})
	if !bytes.Equal(emptyWAV, wantSilent) || !bytes.Equal(zeroWAV, wantSilent) {
		t.Fatal("all-empty chord must match single silent beat plus breath")
	}
}

func TestChoirZeroHasOnePulseAndRespectsGain(t *testing.T) {
	const beat = pulse * stride
	var prev float64
	var stream seekBuffer
	s, err := NewStream(&stream)
	if err != nil {
		t.Fatal(err)
	}
	tape := NewTape(limits.V1)
	for _, count := range []int{1, 10000} {
		chord := Chord{Voices: []Voice{{Tokens: []uint16{0, 0, 0}, Count: count}}}
		wav := renderChordWAV(t, limits.V1, chord)
		left, right := pulseRMS(wav, riffHeaderBytes, 0)
		if left <= prev || math.Abs(left-right) > 1e-4 {
			t.Fatalf("%d singers: expected audible centered 00, L=%v R=%v", count, left, right)
		}
		prev = left
		pcm := wav[riffHeaderBytes:]
		if !bytes.Equal(pcm[:beat], pcm[beat:2*beat]) || !bytes.Equal(pcm[:beat], pcm[2*beat:3*beat]) ||
			len(bytes.Trim(pcm[3*beat:], "\x00")) != 0 {
			t.Fatal("expected three identical zero pulses followed by silence")
		}
		if err := tape.AppendChord(chord); err != nil {
			t.Fatal(err)
		}
		if err := s.AppendChord(chord); err != nil {
			t.Fatal(err)
		}
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	var rendered bytes.Buffer
	if err := tape.Render(&rendered); err != nil || !bytes.Equal(stream.buf, rendered.Bytes()) {
		t.Fatalf("stream/tape mismatch for repeated zeros: %v", err)
	}
}

func TestChoirLoudnessAndStereoPanning(t *testing.T) {
	// 1-voice unison: pan=0.5 (equal L and R), strictly louder with more singers, capped at 16,384 (master=0.95).
	w1 := renderChordWAV(t, limits.V1, Chord{Voices: []Voice{{Tokens: []uint16{5}, Count: 1}}})
	w10k := renderChordWAV(t, limits.V1, Chord{Voices: []Voice{{Tokens: []uint16{5}, Count: 10000}}})
	w16k := renderChordWAV(t, limits.V1, Chord{Voices: []Voice{{Tokens: []uint16{5}, Count: 16384}}})
	w32k := renderChordWAV(t, limits.V1, Chord{Voices: []Voice{{Tokens: []uint16{5}, Count: 32768}}})

	l1, r1 := pulseRMS(w1, riffHeaderBytes, 0)
	l10k, r10k := pulseRMS(w10k, riffHeaderBytes, 0)
	l16k, r16k := pulseRMS(w16k, riffHeaderBytes, 0)
	if math.Abs(l1-r1) > 1e-4 || math.Abs(l10k-r10k) > 1e-4 || math.Abs(l16k-r16k) > 1e-4 {
		t.Fatalf("single voice must be centered: 1=(%v,%v) 10k=(%v,%v) 16k=(%v,%v)", l1, r1, l10k, r10k, l16k, r16k)
	}
	if !(l1 < l10k && l10k < l16k) {
		t.Fatalf("expected strictly increasing loudness: 1=%v 10k=%v 16k=%v", l1, l10k, l16k)
	}
	wantRatio16k := 0.95 / 0.60
	if got := l16k / l1; math.Abs(got-wantRatio16k) > 0.01 {
		t.Fatalf("16384/1 RMS ratio = %.4f, want %.4f", got, wantRatio16k)
	}
	if !bytes.Equal(w16k, w32k) {
		t.Fatal("master gain should clamp at log2(16384)/14 = 1")
	}

	// 2-voice chord (6,667 vs 3,333) sharing note 5 on pulse 0: pan=0 (L) and pan=1 (R), ratio = sqrt(6667/3333).
	w2 := renderChordWAV(t, limits.V1, Chord{Voices: []Voice{
		{Tokens: []uint16{5, 1}, Count: 6667},
		{Tokens: []uint16{5, 2}, Count: 3333},
	}})
	l2, r2 := pulseRMS(w2, riffHeaderBytes, 0)
	wantRatio2 := math.Sqrt(6667.0 / 3333.0)
	if got := l2 / r2; math.Abs(got-wantRatio2) > 0.01 {
		t.Fatalf("6667/3333 L/R RMS ratio = %.4f, want %.4f", got, wantRatio2)
	}
	// Verify pan=0 and pan=1 isolate channels when only one of the two voices sings on pulse 1.
	wIso := renderChordWAV(t, limits.V1, Chord{Voices: []Voice{
		{Tokens: []uint16{0, 5}, Count: 100},
		{Tokens: []uint16{0}, Count: 50},
	}})
	lIso, rIso := pulseRMS(wIso, riffHeaderBytes, 1)
	if lIso == 0 || rIso != 0 {
		t.Fatalf("voice 0 pan=0 leaked into right channel: L=%v R=%v", lIso, rIso)
	}
	wIsoR := renderChordWAV(t, limits.V1, Chord{Voices: []Voice{
		{Tokens: []uint16{0}, Count: 100},
		{Tokens: []uint16{0, 5}, Count: 50},
	}})
	lIsoR, rIsoR := pulseRMS(wIsoR, riffHeaderBytes, 1)
	if lIsoR != 0 || rIsoR == 0 {
		t.Fatalf("voice 1 pan=1 leaked into left channel: L=%v R=%v", lIsoR, rIsoR)
	}
}

func TestChoir10000MemberRoundAndStreamParity(t *testing.T) {
	// Conductor phrase followed by 10,000 individual unaggregated replies (6,667 "yes", 3,330 "no", 3 abstentions).
	yes := []uint16{7, 9, 6, 5, 7, 3}
	no := []uint16{6, 14, 6, 15}
	rawReplies := make([]Voice, 0, 10000)
	for range 6667 {
		rawReplies = append(rawReplies, Voice{Tokens: yes, Count: 1})
	}
	for range 3330 {
		rawReplies = append(rawReplies, Voice{Tokens: no, Count: 1})
	}
	for range 3 {
		rawReplies = append(rawReplies, Voice{Tokens: nil, Count: 1})
	}

	req := Phrase{From: "a", Kind: "say", Tokens: []uint16{1, 3, 5}}

	tapeRaw := NewTape(limits.V1)
	if err := tapeRaw.Append(req); err != nil {
		t.Fatal(err)
	}
	if err := tapeRaw.AppendChord(Chord{Voices: rawReplies}); err != nil {
		t.Fatal(err)
	}
	var outRaw bytes.Buffer
	if err := tapeRaw.Render(&outRaw); err != nil {
		t.Fatal(err)
	}

	// Pre-aggregated counts must yield byte-identical output.
	tapeAgg := NewTape(limits.V1)
	if err := tapeAgg.Append(req); err != nil {
		t.Fatal(err)
	}
	if err := tapeAgg.AppendChord(Chord{Voices: []Voice{
		{Tokens: yes, Count: 6667},
		{Tokens: no, Count: 3330},
	}}); err != nil {
		t.Fatal(err)
	}
	var outAgg bytes.Buffer
	if err := tapeAgg.Render(&outAgg); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(outRaw.Bytes(), outAgg.Bytes()) {
		t.Fatal("10,000 unaggregated replies differed from pre-aggregated chord")
	}

	// Validate RIFF header: req (3+1=4) + chord (6+1=7) + release (2) = 13 pulses.
	wav := outRaw.Bytes()
	wantData := uint32(13 * pulse * stride)
	le := binary.LittleEndian
	if len(wav) != riffHeaderBytes+int(wantData) ||
		string(wav[0:4]) != "RIFF" || le.Uint32(wav[4:8]) != wantData+36 ||
		string(wav[8:16]) != "WAVEfmt " || string(wav[36:40]) != "data" ||
		le.Uint32(wav[40:44]) != wantData {
		t.Fatalf("invalid 10,000-member WAV header: len=%d", len(wav))
	}

	// Stream.AppendChord must match Tape.Render byte-for-byte.
	var sb seekBuffer
	s, err := NewStream(&sb)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Append(req); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendChord(Chord{Voices: rawReplies}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(sb.buf, wav) {
		t.Fatal("Stream.AppendChord differed from Tape.AppendChord")
	}
}

func TestChoirValidationAtomicityAndCallerIsolation(t *testing.T) {
	var tape Tape // v0 pulse cap (8,192)
	if err := tape.Append(Phrase{From: "a", Kind: "say", Tokens: []uint16{1}}); err != nil {
		t.Fatal(err)
	}
	toks := []uint16{3, 4}
	if err := tape.AppendChord(Chord{Voices: []Voice{{Tokens: toks, Count: 2}}}); err != nil {
		t.Fatal(err)
	}
	clear(toks)
	if tape.PayloadBytes() != 2 || len(tape.chords) != 1 || tape.pulses != 5 {
		t.Fatalf("unexpected tape state: payload=%d chords=%d pulses=%d", tape.PayloadBytes(), len(tape.chords), tape.pulses)
	}
	// Verify caller mutation didn't alter stored packed nibbles (3 | 4<<4 = 0x43).
	if !bytes.Equal(tape.chords[0].voices[0].packed, []byte{0x43}) {
		t.Fatalf("caller mutated chord tokens: %x", tape.chords[0].voices[0].packed)
	}

	for _, bad := range []Chord{
		{Voices: []Voice{{Tokens: []uint16{1}, Count: -1}}},
		{Voices: []Voice{{Tokens: []uint16{16}, Count: 1}}},
		{Voices: []Voice{{Tokens: []uint16{16}, Count: 0}}},
		{Voices: []Voice{{Tokens: make([]uint16, maxPulses), Count: 1}}},
		{Voices: []Voice{
			{Tokens: []uint16{1}, Count: math.MaxInt},
			{Tokens: []uint16{1}, Count: math.MaxInt},
			{Tokens: []uint16{1}, Count: math.MaxInt},
		}},
	} {
		if err := tape.AppendChord(bad); err == nil {
			t.Fatalf("accepted invalid chord: %+v", bad.Voices[0].Count)
		}
	}
	if tape.PayloadBytes() != 2 || len(tape.chords) != 1 || tape.pulses != 5 || tape.seen != 2 {
		t.Fatal("rejected AppendChord mutated tape")
	}

	tape.Reset()
	if tape.PayloadBytes() != 0 || tape.chords != nil || tape.pulses != 0 || tape.seen != 0 {
		t.Fatal("Reset did not clear chord state")
	}
}

func TestChoirRF64AndStreamErrors(t *testing.T) {
	// 5 chords of 22,369 zero symbols (+1 breath each = 111,850 pulses) cross 4 GiB RIFF limit.
	zeros := make([]uint16, 22369)
	chord := Chord{Voices: []Voice{{Tokens: zeros, Count: 10000}}}

	tape := NewTape(limits.V1)
	for range 5 {
		if err := tape.AppendChord(chord); err != nil {
			t.Fatal(err)
		}
	}
	wantData := (tape.pulses + ring - 2) * pulse * stride
	var out headCaptureWriteSeeker
	if err := tape.Render(&out); err != nil {
		t.Fatal(err)
	}
	if uint64(out.size) != rf64HeaderBytes+wantData {
		t.Fatalf("choir RF64 bytes=%d, want %d", out.size, rf64HeaderBytes+wantData)
	}
	verifyRF64Header(t, out.head[:], wantData)

	// Invalid chord on Stream writes no PCM bytes and leaves stream usable.
	var sb seekBuffer
	s, err := NewStream(&sb)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.AppendChord(Chord{Voices: []Voice{{Tokens: []uint16{16}, Count: 1}}}); err == nil {
		t.Fatal("expected error for symbol 16")
	}
	if len(sb.buf) != riffHeaderBytes {
		t.Fatalf("rejected Stream.AppendChord wrote %d bytes", len(sb.buf)-riffHeaderBytes)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if err := s.AppendChord(Chord{}); err == nil {
		t.Fatal("expected error appending chord to closed stream")
	}
}
