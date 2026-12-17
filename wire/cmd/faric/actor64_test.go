package main

import (
	"bytes"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"testing"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/score"
)

func TestFari3ActorPerformance(t *testing.T) {
	const src = `fari 3
pool workers threads 2
spawn conductor
spawn choir[3] as singer in workers

when singer receives <say> as note
    if note == <63> and index < 2
        reply <refer> <16><47><63>
    else
        reply <echo> $note
    end
end

round = send conductor to choir <say> <63>
yes = await round count <16><47><63> within 10s
expect yes == 2
solo = send conductor to choir[2] <say> <00><15><16><32><63>
heard = await solo
expect heard == <00><15><16><32><63>
`
	bin := buildScoreProgram(t, src)
	dir := t.TempDir()
	wav := filepath.Join(dir, "wide.wav")
	out, err := exec.Command(bin, "-json", "-wav", wav).CombinedOutput()
	if err != nil {
		t.Fatalf("run: %v, %s", err, out)
	}
	results, err := actor.DecodeResults64(out)
	if err != nil || len(results) != 4 {
		t.Fatalf("expected three votes and a solo: %v, %s", err, out)
	}
	if _, err := actor.DecodeResultsV1(out); err == nil {
		t.Fatal("Fari 2 accepted a Fari 3 trace")
	}
	for i, want := range [][]uint16{{16, 47, 63}, {16, 47, 63}, {63}, {0, 15, 16, 32, 63}} {
		if !slices.Equal(results[i].Response.Tokens, want) {
			t.Fatalf("reply %d was %v, want %v", i, results[i].Response.Tokens, want)
		}
	}
	events := actor.ScoreEvents(results)
	if len(events) != 4 || events[1].Chord == nil || len(events[1].Chord.Voices) != 3 {
		t.Fatalf("expected a 3-voice chord and solo: %+v", events)
	}
	tape := score.NewTape64()
	for _, e := range events {
		if e.Chord != nil {
			err = tape.AppendChord(*e.Chord)
		} else {
			err = tape.Append(*e.Phrase)
		}
		if err != nil {
			t.Fatal(err)
		}
	}
	var melody bytes.Buffer
	if err := tape.Render(&melody); err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(wav)
	if err != nil {
		t.Fatal(err)
	}
	checkActorPerformance(t, data, []byte(src), melody.Bytes(), results)

	// Text continues to require pairs of four-bit symbols.
	bad := filepath.Join(dir, "text.wav")
	if out, err := exec.Command(bin, "-text", "-wav", bad).Output(); err == nil || len(out) != 0 {
		t.Fatalf("unexpected text output: %q, %v", out, err)
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("published failed text performance")
	}
}

func TestFari3ActorMigrationReplay(t *testing.T) {
	const src = `fari 3
supervisor root restarts 2
spawn caller under root
spawn relay as listener under root
when listener receives <say> as word
    reply <echo> $previous
end
initial = send caller to relay <say> <63>
await initial
pause relay
pending = send caller to relay <say> <17><32>
migrate relay to local
old = await pending
expect old == <63>
finale = send caller to relay <say> <33>
again = await finale
expect again == <17><32>
`
	bin := buildScoreProgram(t, src)
	mailbox := filepath.Join(t.TempDir(), "mailbox")
	for _, flags := range [][]string{{"-interrupt-after", "pending"}, nil} {
		args := append([]string{"-json", "-mailbox", mailbox, "-peer", "local=loopback"}, flags...)
		out, err := exec.Command(bin, args...).CombinedOutput()
		if err != nil {
			t.Fatalf("run %v: %v, %s", flags, err, out)
		}
		results, err := actor.DecodeResults64(out)
		if err != nil || len(results) != 3 || !slices.Equal(results[1].Response.Tokens, []uint16{63}) ||
			!slices.Equal(results[2].Response.Tokens, []uint16{17, 32}) {
			t.Fatalf("migration lost the wide previous word: %v, %s", err, out)
		}
	}
}
