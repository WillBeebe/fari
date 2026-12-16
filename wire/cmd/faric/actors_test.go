package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/comlink/experiments/fari/wire/actor"
	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/link"
	"github.com/WillBeebe/comlink/experiments/fari/wire/score"
)

func TestCompareActorPrograms(t *testing.T) {
	dir := t.TempDir()
	stub := func(name, body string) string {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\n"+body+"\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	fixture := func(seed string) actor.Result {
		id := func(n int) string { return strings.Repeat(seed[n:n+1], 64) }
		return actor.Result{
			From: "ada", To: "luna", Ticket: "knock", ReplyLine: 8,
			Request:  link.Receipt{ID: id(0), Root: id(1), From: "a", Seq: 1, Kind: "say", Tokens: []uint16{4, 1}},
			Response: link.Receipt{ID: id(2), Root: id(3), From: "b", Seq: 2, Kind: "echo", Tokens: []uint16{4, 2}, ReplyTo: id(0)},
		}
	}
	lines := func(rows ...actor.Result) string {
		var b bytes.Buffer
		for _, r := range rows {
			if err := json.NewEncoder(&b).Encode(r); err != nil {
				t.Fatal(err)
			}
		}
		return b.String()
	}
	program := func(name string, rows ...actor.Result) string {
		return stub(name, "[ \"$#\" = 5 ]\n[ \"$1\" = -json ]\n[ \"$2\" = -timeout ]\n[ \"$3\" = 2s ]\n[ \"$4\" = -memory ]\n[ \"$5\" = 'test store' ]\nprintf '%s' '"+lines(rows...)+"'")
	}
	a, b := fixture("1234"), fixture("abcd")
	goPath := program("go", a)
	var out bytes.Buffer
	wav := filepath.Join(dir, "output.wav")
	compare := func(peer string, format string) error {
		out.Reset()
		return compareActors(goPath, peer, []string{"-timeout", "2s", "-memory", "test store", format, "-wav", wav}, &out, io.Discard)
	}
	for _, change := range []func(*actor.Result){
		func(r *actor.Result) { r.From = "other" },
		func(r *actor.Result) { r.To = "other" },
		func(r *actor.Result) { r.Ticket = "other" },
		func(r *actor.Result) { r.ReplyLine++ },
		func(r *actor.Result) { r.Request.Kind = "teach" },
		func(r *actor.Result) { r.Response.Kind = "refer" },
		func(r *actor.Result) { r.Request.Tokens = []uint16{4, 2} },
		func(r *actor.Result) { r.Response.Tokens = []uint16{4, 1} },
		func(r *actor.Result) { r.Response.ReplyTo = a.Request.ID },
	} {
		bad := b
		change(&bad)
		if err := compare(program("rust", bad), "-text"); err == nil || out.Len() != 0 {
			t.Fatal("accepted mismatch", bad)
		}
	}
	extra := fixture("5678")
	extra.Ticket = "more"
	for _, peer := range []string{program("extra", b, extra), program("empty"), stub("failed", "echo 'actor failed' >&2; exit 1")} {
		if err := compare(peer, "-json"); err == nil || out.Len() != 0 {
			t.Fatal("accepted invalid peer")
		}
	}
	if _, err := os.Stat(wav); !os.IsNotExist(err) {
		t.Fatal("published a rejected score")
	}
	if err := compare(program("rust", b), "-json"); err != nil || out.String() != lines(a) {
		t.Fatal("expected primary trace", out.String(), err)
	}
	if data, err := os.ReadFile(wav); err != nil || len(data) <= 44 || string(data[:4]) != "RIFF" {
		t.Fatal(err)
	}
	if err := compareActors("", "", []string{"-help"}, io.Discard, io.Discard); err != nil {
		t.Fatal(err)
	}
	sleepy := stub("slow", "exec sleep 3")
	if err := compareActors(sleepy, sleepy, []string{"-timeout", "10ms"}, io.Discard, io.Discard); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatal("timeout", err)
	}
}

func TestCompareActorProgramsV1AnyMembership(t *testing.T) {
	dir := t.TempDir()
	stub := func(name string, rows ...actor.Result) string {
		t.Helper()
		var b bytes.Buffer
		for _, r := range rows {
			if err := json.NewEncoder(&b).Encode(r); err != nil {
				t.Fatal(err)
			}
		}
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte("#!/bin/sh\nset -eu\nprintf '%s' '"+b.String()+"'\n"), 0700); err != nil {
			t.Fatal(err)
		}
		return path
	}
	mk := func(seed, to, ticket, group, await string, resp []uint16) actor.Result {
		id := func(n int) string { return strings.Repeat(seed[n:n+1], 64) }
		return actor.Result{
			From: "conductor", To: to, Ticket: ticket, Group: group, Await: await, ReplyLine: 6,
			Request:  link.Receipt{ID: id(0), Root: id(1), From: "a", Seq: 1, Kind: "say", Tokens: []uint16{1, 2}},
			Response: link.Receipt{ID: id(2), Root: id(3), From: "b", Seq: 2, Kind: "echo", Tokens: resp, ReplyTo: id(0)},
		}
	}
	// Empty v1 trace allowed (e.g. `await ... any` timed out with 0 replies).
	emptyGo, emptyRust := stub("empty-go"), stub("empty-rust")
	if err := compareActorsV1(emptyGo, emptyRust, []string{"-json"}, io.Discard, io.Discard); err != nil {
		t.Fatalf("empty v1 trace rejected: %v", err)
	}
	// `any` winners from different members of the same pool match by membership.
	goAny := stub("go-any", mk("1234", "choir[1]", "round[1]", "round", "any", []uint16{1}))
	rustAny := stub("rust-any", mk("abcd", "choir[5]", "round[5]", "round", "any", []uint16{5}))
	if err := compareActorsV1(goAny, rustAny, []string{"-json"}, io.Discard, io.Discard); err != nil {
		t.Fatalf("any membership match rejected: %v", err)
	}
	// Different request or different pool or outcome presence (0 vs 1) rejected.
	badPool := stub("rust-badpool", mk("abcd", "other[5]", "round[5]", "round", "any", []uint16{5}))
	if err := compareActorsV1(goAny, badPool, []string{"-json"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted any winner from different pool")
	}
	if err := compareActorsV1(goAny, emptyRust, []string{"-json"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted mismatched any outcome presence")
	}
	badIdxRow := mk("abcd", "choir[5]", "round[6]", "round", "any", []uint16{5})
	if err := compareActorsV1(goAny, stub("rust-badidx", badIdxRow), []string{"-json"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted any winner with mismatched ticket/member index")
	}
	badReqRow := mk("abcd", "choir[5]", "round[5]", "round", "any", []uint16{5})
	badReqRow.Request.Tokens = []uint16{9}
	if err := compareActorsV1(goAny, stub("rust-badreq2", badReqRow), []string{"-json"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted any winner with mismatched request")
	}
	// `all` / `count` still require exact identity and response.
	goAll := stub("go-all", mk("1234", "choir[0]", "round[0]", "round", "all", []uint16{1}))
	rustAllDiff := stub("rust-all-diff", mk("abcd", "choir[0]", "round[0]", "round", "all", []uint16{2}))
	if err := compareActorsV1(goAll, rustAllDiff, []string{"-json"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted mismatched all response")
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

	runGo := func(example string, extraArgs ...string) ([]byte, error) {
		t.Helper()
		src := filepath.Join(module, "..", "examples", example)
		args := append([]string{"run", "-target", "go", src}, extraArgs...)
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

	// AC1: `faric run -target go examples/quorum.fari -wav FILE` renders the
	// 12-member group round as a single chord (verified against score events).
	wavDefault := filepath.Join(tmp, "quorum.wav")
	if _, err := runGo("quorum.fari", "-wav", wavDefault); err != nil {
		t.Fatalf("faric run quorum.fari -wav failed: %v", err)
	}
	wavJSON := filepath.Join(tmp, "quorum-json.wav")
	jsonTrace, err := runGo("quorum.fari", "-json", "-wav", wavJSON)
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
	gotDefault, err := os.ReadFile(wavDefault)
	if err != nil {
		t.Fatal(err)
	}
	gotJSON, err := os.ReadFile(wavJSON)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotDefault, wantWAV.Bytes()) || !bytes.Equal(gotJSON, wantWAV.Bytes()) {
		t.Fatal("quorum.fari WAV differed from reference ScoreEvents chord tape")
	}
	// Validate 26-pulse RIFF header (5 round req + 9 chord + 5 solo req + 5 solo resp + 2 release).
	const wantData = uint32(26 * 9600 * 4)
	if len(gotDefault) != 44+int(wantData) || string(gotDefault[:4]) != "RIFF" ||
		binary.LittleEndian.Uint32(gotDefault[40:44]) != wantData {
		t.Fatalf("unexpected quorum WAV header/size: len=%d want=%d", len(gotDefault), 44+int(wantData))
	}

	// AC3: Non-pool actor program (`examples/actors.fari`) emits only Phrase
	// score events and produces byte-identical WAV to score.Render.
	actorsWav := filepath.Join(tmp, "actors.wav")
	actorsTrace, err := runGo("actors.fari", "-json", "-wav", actorsWav)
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
	gotActorsWAV, err := os.ReadFile(actorsWav)
	if err != nil || !bytes.Equal(gotActorsWAV, wantActorsWAV.Bytes()) {
		t.Fatalf("non-pool actors.fari WAV mismatch: err=%v", err)
	}
}
