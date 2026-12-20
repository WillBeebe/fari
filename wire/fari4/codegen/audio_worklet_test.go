package codegen

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/notation"
)

func TestEmitAudioWorkletDeterminismAndSafety(t *testing.T) {
	out1, diag := EmitAudioWorklet(AudioWorkletOptions{})
	if diag != nil {
		t.Fatalf("EmitAudioWorklet failed: %v", diag)
	}
	out2, diag := EmitAudioWorklet(AudioWorkletOptions{})
	if diag != nil {
		t.Fatalf("second EmitAudioWorklet failed: %v", diag)
	}
	if !bytes.Equal(out1.Code, out2.Code) {
		t.Fatal("audio worklet output is not deterministic")
	}
	if out1.SHA256 != out2.SHA256 {
		t.Fatalf("SHA256 mismatch: %s vs %s", out1.SHA256, out2.SHA256)
	}
	sum := sha256.Sum256(out1.Code)
	if got := hex.EncodeToString(sum[:]); got != out1.SHA256 {
		t.Fatalf("reported SHA256 %s != actual %s", out1.SHA256, got)
	}
	if out1.SampleRate != notation.SampleRate || out1.SamplesPerSymbol != notation.SamplesPerSymbol || out1.SymbolCount != notation.MaxSymbol64+1 {
		t.Fatalf("unexpected audio metadata: %+v", out1)
	}
	if out1.ProcessorName != DefaultAudioWorkletProcessorName {
		t.Fatalf("unexpected processor name: %q", out1.ProcessorName)
	}

	code := string(out1.Code)
	for _, forbidden := range []string{
		"SharedArrayBuffer",
		"Atomics",
		"Object.freeze(new ",
		"eval(",
		"new Function(",
		"innerHTML",
		"outerHTML",
		"document.write",
		"fetch(",
	} {
		if strings.Contains(code, forbidden) {
			t.Fatalf("emitted audio worklet contains forbidden token %q", forbidden)
		}
	}
	for _, required := range []string{
		"export const FARI_SAMPLE_RATE = 32000;",
		"export const FARI_SAMPLES_PER_SYMBOL = 128;",
		"export const FARI_SYMBOL_COUNT = 64;",
		"export const FARI_MAX_SYMBOL = 63;",
		"export const FARI_MILLIHZ =",
		"export function frequencyOf(",
		"export function synthesizeSymbol(",
		"export function soundOf(",
		"export function decodeSound(",
		"export function renderSymbols(",
		"export class FariAudioQueue",
		"export function createAudioWorkletMessageHandler(",
		"registerProcessor(FARI_PROCESSOR_NAME, FariSymbolProcessor);",
		"this.port.onmessage",
	} {
		if !strings.Contains(code, required) {
			t.Errorf("emitted audio worklet missing %q", required)
		}
	}

	// Custom valid processor name works; unsafe names are rejected.
	custom, d := EmitAudioWorklet(AudioWorkletOptions{ProcessorName: "custom-fari-synth"})
	if d != nil || !strings.Contains(string(custom.Code), `FARI_PROCESSOR_NAME = "custom-fari-synth"`) {
		t.Fatalf("custom processor failed: diag=%v", d)
	}
	for _, bad := range []string{"BadName", "1abc", "a_b", "a\"b", "a;b", "-lead"} {
		if _, d := EmitAudioWorklet(AudioWorkletOptions{ProcessorName: bad}); d == nil || d.Code != spec.ErrTarget {
			t.Errorf("expected F4-TARGET for processor name %q, got %v", bad, d)
		}
	}
}

func TestEmitAudioWorkletExactNotationTables(t *testing.T) {
	out, diag := EmitAudioWorklet(AudioWorkletOptions{})
	if diag != nil {
		t.Fatalf("EmitAudioWorklet failed: %v", diag)
	}
	code := string(out.Code)

	// Extract and verify all 64 millihertz values against notation.Frequency.
	hzRe := regexp.MustCompile(`(?s)FARI_MILLIHZ = Object\.freeze\(\[(.*?)\]\);`)
	hm := hzRe.FindStringSubmatch(code)
	if hm == nil {
		t.Fatal("failed to locate FARI_MILLIHZ table")
	}
	numRe := regexp.MustCompile(`-?[0-9]+`)
	hzTokens := numRe.FindAllString(hm[1], -1)
	if len(hzTokens) != notation.MaxSymbol64+1 {
		t.Fatalf("FARI_MILLIHZ length = %d, want %d", len(hzTokens), notation.MaxSymbol64+1)
	}
	for sym := 0; sym <= notation.MaxSymbol64; sym++ {
		got, err := strconv.ParseUint(hzTokens[sym], 10, 32)
		if err != nil {
			t.Fatalf("bad millihz %q at %d: %v", hzTokens[sym], sym, err)
		}
		wantHz, err := notation.Frequency(uint16(sym))
		if err != nil {
			t.Fatal(err)
		}
		want := uint64(math.Round(wantHz * 1000))
		if got != want {
			t.Fatalf("milliHz[%d] = %d, want %d", sym, got, want)
		}
	}

	// Extract and verify all 64 x 128 = 8192 int16 PCM samples against notation.SoundOf.
	pcmRe := regexp.MustCompile(`(?s)_SOUNDS_FLAT = new Int16Array\(\[(.*?)\]\);`)
	pm := pcmRe.FindStringSubmatch(code)
	if pm == nil {
		t.Fatal("failed to locate _SOUNDS_FLAT table")
	}
	// Strip // comment lines before extracting integer samples.
	var stripped strings.Builder
	for _, line := range strings.Split(pm[1], "\n") {
		if idx := strings.Index(line, "//"); idx >= 0 {
			line = line[:idx]
		}
		stripped.WriteString(line)
		stripped.WriteByte('\n')
	}
	pcmTokens := numRe.FindAllString(stripped.String(), -1)
	wantCount := (notation.MaxSymbol64 + 1) * notation.SamplesPerSymbol
	if len(pcmTokens) != wantCount {
		t.Fatalf("_SOUNDS_FLAT sample count = %d, want %d", len(pcmTokens), wantCount)
	}
	for sym := 0; sym <= notation.MaxSymbol64; sym++ {
		wave, err := notation.SoundOf(uint16(sym))
		if err != nil {
			t.Fatal(err)
		}
		base := sym * notation.SamplesPerSymbol
		for i := 0; i < notation.SamplesPerSymbol; i++ {
			got, err := strconv.ParseInt(pcmTokens[base+i], 10, 16)
			if err != nil {
				t.Fatalf("bad sample %q at (%d,%d): %v", pcmTokens[base+i], sym, i, err)
			}
			if int16(got) != wave[i] {
				t.Fatalf("symbol %d sample %d: got %d, want %d", sym, i, got, wave[i])
			}
		}
	}

	// Verify the fixed-point oscillator formula matches Go's notation.SoundOf using python3 if present.
	if py, err := exec.LookPath("python3"); err == nil {
		var check strings.Builder
		check.WriteString("milli_hz = [")
		for sym := 0; sym <= notation.MaxSymbol64; sym++ {
			if sym > 0 {
				check.WriteByte(',')
			}
			check.WriteString(hzTokens[sym])
		}
		check.WriteString("]\n")
		check.WriteString("half = (32000 * 1000) // 2\nperiod = 2 * half\ndenom = (half * half) // 8192\nlast = 127\nlast_sq = last * last\n")
		check.WriteString("def tdiv(a, b):\n  return -((-a) // b) if a < 0 else a // b\n")
		check.WriteString("out = []\nfor hz in milli_hz:\n  for i in range(128):\n    phase = (i * hz * 4) % period\n    x = phase % half\n    s = tdiv(4 * x * (half - x), denom)\n    if phase >= half: s = -s\n    out.append(int(tdiv(s * 4 * i * (last - i), last_sq)))\n")
		check.WriteString("print(','.join(map(str, out)))\n")
		raw, err := exec.Command(py, "-c", check.String()).Output()
		if err != nil {
			t.Fatalf("python3 formula check failed: %v", err)
		}
		got := strings.Split(strings.TrimSpace(string(raw)), ",")
		if len(got) != wantCount {
			t.Fatalf("python3 formula produced %d samples, want %d", len(got), wantCount)
		}
		for i := 0; i < wantCount; i++ {
			if got[i] != pcmTokens[i] {
				t.Fatalf("oscillator mismatch at sample %d (sym %d idx %d): formula=%s table=%s", i, i/128, i%128, got[i], pcmTokens[i])
			}
		}
	}

	// Live Node ESM runtime smoke test when node is installed.
	if node, err := exec.LookPath("node"); err == nil {
		script := fmt.Sprintf(`
			import assert from 'node:assert/strict';
			import * as aw from %q;
			assert.equal(aw.FARI_SAMPLE_RATE, 32000);
			assert.equal(aw.FARI_SAMPLES_PER_SYMBOL, 128);
			assert.equal(aw.FARI_MILLIHZ.length, 64);
			assert.equal(Object.isFrozen(aw.FARI_MILLIHZ), true);
			for (let s = 0; s < 64; s++) {
				const a = aw.soundOf(s);
				const b = aw.synthesizeSymbol(s);
				assert.deepEqual(a, b);
				assert.equal(aw.decodeSound(a), s);
			}
			const q = new aw.FariAudioQueue(2);
			assert.equal(q.enqueue([0, 1, 2]), 2);
			assert.equal(q.dropped, 1);
			const buf = new Float32Array(256);
			q.pull(buf, 32000);
			assert.equal(q.rendered, 2);
			assert.equal(q.pending, 0);
		`, "data:text/javascript;base64,"+base64Std(out.Code))
		if b, err := exec.Command(node, "--input-type=module", "-e", script).CombinedOutput(); err != nil {
			t.Fatalf("node audio worklet test failed: %v\n%s", err, b)
		}
	}
}

func base64Std(b []byte) string {
	const enc = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789+/"
	var out strings.Builder
	for i := 0; i < len(b); i += 3 {
		v := uint32(b[i]) << 16
		if i+1 < len(b) {
			v |= uint32(b[i+1]) << 8
		}
		if i+2 < len(b) {
			v |= uint32(b[i+2])
		}
		out.WriteByte(enc[(v>>18)&63])
		out.WriteByte(enc[(v>>12)&63])
		if i+1 < len(b) {
			out.WriteByte(enc[(v>>6)&63])
		} else {
			out.WriteByte('=')
		}
		if i+2 < len(b) {
			out.WriteByte(enc[v&63])
		} else {
			out.WriteByte('=')
		}
	}
	return out.String()
}
