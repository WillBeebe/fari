package main

import (
	"bytes"
	"encoding/binary"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/score"
)

func checkActorPerformance(t *testing.T, wav, source, melody []byte, results []actor.Result) {
	t.Helper()
	if len(wav) <= len(melody) || string(wav[:4]) != "RIFF" ||
		int(binary.LittleEndian.Uint32(wav[40:44])) != len(wav)-44 ||
		!bytes.Contains(wav[44:], melody[44:]) {
		t.Fatalf("missing or invalid actor melody: got %d bytes, bare tape %d", len(wav), len(melody))
	}
	gotSource, events, err := score.ReadPerformance(bytes.NewReader(wav))
	if err != nil || !bytes.Equal(gotSource, source) || len(events) != len(results) {
		t.Fatalf("recovered source match=%v events=%d want=%d err=%v", bytes.Equal(gotSource, source), len(events), len(results), err)
	}
	for i, r := range results {
		want := []string{r.From, r.To, r.Ticket, r.Group, r.Await, strconv.Itoa(r.ReplyLine),
			r.Request.Kind, notation.Spell(r.Request.Tokens), r.Response.Kind, notation.Spell(r.Response.Tokens)}
		if events[i].Kind != "actor" || !slices.Equal(events[i].Fields, want) {
			t.Fatalf("event %d: got %+v want %v", i, events[i], want)
		}
	}
}

func TestQuorumChoirWAVAndNonPoolParity(t *testing.T) {
	if testing.Short() {
		t.Skip("builds and runs native Go examples")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	tmp := t.TempDir()

	runActor := func(t *testing.T, target, src string, extraArgs ...string) ([]byte, error) {
		t.Helper()
		args := append([]string{"run", "-target", target, src}, extraArgs...)
		origStdout := os.Stdout
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		os.Stdout = w
		var out bytes.Buffer
		done := make(chan error, 1)
		go func() {
			_, cpErr := io.Copy(&out, r)
			done <- cpErr
		}()
		cmdErr := command(args)
		_ = w.Close()
		os.Stdout = origStdout
		if cpErr := <-done; cpErr != nil && cmdErr == nil {
			cmdErr = cpErr
		}
		_ = r.Close()
		return out.Bytes(), cmdErr
	}

	read := func(t *testing.T, path string) []byte {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	// The 12-member group round collapses to one chord in the melody.
	quorum := filepath.Join(module, "..", "examples", "quorum.fari")
	wavDefault := filepath.Join(tmp, "quorum.wav")
	if _, err := runActor(t, "go", quorum, "-wav", wavDefault); err != nil {
		t.Fatalf("faric run quorum.fari -wav failed: %v", err)
	}
	wavJSON := filepath.Join(tmp, "quorum-json.wav")
	jsonTrace, err := runActor(t, "go", quorum, "-json", "-wav", wavJSON)
	if err != nil {
		t.Fatalf("faric run quorum.fari -json -wav failed: %v", err)
	}
	results, err := actor.DecodeResultsV1(jsonTrace)
	if err != nil || len(results) != 13 {
		t.Fatalf("expected 13 verified results for quorum.fari, got %d err=%v", len(results), err)
	}
	events := actor.ScoreEvents(results)
	if len(events) != 4 ||
		events[0].Group != "round" || events[0].Phrase == nil ||
		events[1].Group != "round" || events[1].Chord == nil || len(events[1].Chord.Voices) != 12 ||
		events[2].Group != "" || events[2].Phrase == nil ||
		events[3].Group != "" || events[3].Phrase == nil {
		t.Fatalf("quorum.fari group round did not collapse into one chord: %+v", events)
	}

	ref := score.NewTape(limits.V1)
	for _, ev := range events {
		if ev.Chord != nil {
			if err := ref.AppendChord(*ev.Chord); err != nil {
				t.Fatal(err)
			}
		} else if err := ref.Append(*ev.Phrase); err != nil {
			t.Fatal(err)
		}
	}
	var wantWAV bytes.Buffer
	if err := ref.Render(&wantWAV); err != nil {
		t.Fatal(err)
	}
	gotDefault := read(t, wavDefault)
	if !bytes.Equal(gotDefault, read(t, wavJSON)) {
		t.Fatal("quorum.fari WAV changed with -json or random receipt metadata")
	}
	// 5 round request + 9 chord + 5 solo request + 5 solo response + 2 release.
	if wantWAV.Len() != 44+26*9600*4 {
		t.Fatalf("unexpected bare quorum score size: %d", wantWAV.Len())
	}
	checkActorPerformance(t, gotDefault, read(t, quorum), wantWAV.Bytes(), results)

	// The same non-pool conversation has byte-identical audio on all backends.
	actors := filepath.Join(tmp, "actors.fari")
	src := read(t, filepath.Join(module, "..", "examples", "actors.fari"))
	src = bytes.ReplaceAll(append(src, []byte("# \"quote\" \\ Δ 🌙 <15>\n")...), []byte("\n"), []byte("\r\n"))
	if err := os.WriteFile(actors, src, 0600); err != nil {
		t.Fatal(err)
	}
	actorsWav := filepath.Join(tmp, "actors.wav")
	actorsTrace, err := runActor(t, "go", actors, "-json", "-wav", actorsWav)
	if err != nil {
		t.Fatalf("faric run actors.fari failed: %v", err)
	}
	actorsResults, err := actor.DecodeResults(actorsTrace)
	if err != nil {
		t.Fatal(err)
	}
	actorsEvents := actor.ScoreEvents(actorsResults)
	var phrases []score.Phrase
	for _, ev := range actorsEvents {
		if ev.Chord != nil || ev.Phrase == nil {
			t.Fatalf("non-pool actors.fari emitted unexpected chord event: %+v", ev)
		}
		phrases = append(phrases, *ev.Phrase)
	}
	var wantActorsWAV bytes.Buffer
	if err := score.Render(&wantActorsWAV, phrases); err != nil {
		t.Fatal(err)
	}
	gotActorsWAV := read(t, actorsWav)
	checkActorPerformance(t, gotActorsWAV, src, wantActorsWAV.Bytes(), actorsResults)
	const text = "high\nhigh\nlow\nlow\nlow\nagain\n"
	t.Run("rust_and_dual", func(t *testing.T) {
		if _, err := exec.LookPath("rustc"); err != nil {
			t.Skip("needs rustc")
		}
		if b, _ := exec.Command("go", "env", "CGO_ENABLED").Output(); strings.TrimSpace(string(b)) != "1" {
			t.Skip("needs cgo")
		}
		for _, target := range []string{"rust", "both"} {
			wav := filepath.Join(tmp, target+".wav")
			out, err := runActor(t, target, actors, "-text", "-wav", wav)
			if err != nil || string(out) != text || !bytes.Equal(gotActorsWAV, read(t, wav)) {
				t.Fatalf("%s actor performance differs: %v, output %q", target, err, out)
			}
		}
	})

	// Only a comment changes. Every exchange and melody note stays the same.
	changed := bytes.Replace(src, []byte("<15>"), []byte("<14>"), 1)
	if err := os.WriteFile(actors, changed, 0600); err != nil {
		t.Fatal(err)
	}
	alt := filepath.Join(tmp, "changed.wav")
	out, err := runActor(t, "go", actors, "-text", "-wav", alt)
	if err != nil || string(out) != text {
		t.Fatalf("comment changed the actor transcript: %v, output %q", err, out)
	}
	changedWAV := read(t, alt)
	if bytes.Equal(gotActorsWAV, changedWAV) {
		t.Fatal("comment change failed to distinguish actor performances")
	}
	checkActorPerformance(t, changedWAV, changed, wantActorsWAV.Bytes(), actorsResults)
}
