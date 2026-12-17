package actor

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/link"
	"github.com/WillBeebe/fari/wire/score"
)

func TestActorTraceOptions(t *testing.T) {
	o, err := ParseOptions(nil, io.Discard)
	if err != nil || o != (Options{Timeout: 30 * time.Second}) {
		t.Fatal(o, err)
	}
	o, err = ParseOptions([]string{"-memory", "my store", "-json", "-wav", "take.wav", "-timeout=3s"}, io.Discard)
	if err != nil || o != (Options{Memory: "my store", JSON: true, WAV: "take.wav", Timeout: 3 * time.Second}) {
		t.Fatal(o, err)
	}
	if _, err = ParseOptions([]string{"-help"}, io.Discard); !errors.Is(err, flag.ErrHelp) {
		t.Fatal(err)
	}
	for _, args := range [][]string{{"-timeout", "0"}, {"-timeout=-1s"}, {"-text", "-json"}, {"other"}, {"-seat", "test"}} {
		if _, err := ParseOptions(args, io.Discard); err == nil {
			t.Fatal("accepted", args)
		}
	}
}

func TestActorTraceAwaitOrder(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	m, err := NewMesh(ctx, strings.Repeat("a", 64))
	if err != nil {
		t.Fatal(err)
	}
	defer m.Close()
	for _, name := range []string{"ada", "luna", "lyra"} {
		if err := m.Spawn(name, func(_ context.Context, msg Message) (Reply, error) {
			if msg.Receipt.Kind == "teach" {
				return Reply{Kind: "which", Line: 7}, nil
			}
			return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 8}, nil
		}); err != nil {
			t.Fatal(err)
		}
	}
	a, err := m.Send("ada", "luna", "one", "teach", []uint16{4, 1})
	if err != nil {
		t.Fatal(err)
	}
	b, err := m.Send("luna", "lyra", "two", "say", []uint16{4, 2})
	if err != nil {
		t.Fatal(err)
	}
	var results []Result
	for _, future := range []*Future{b, a} {
		r, err := future.Await(ctx)
		if err != nil {
			t.Fatal(err)
		}
		results = append(results, r)
	}
	var out bytes.Buffer
	if err := Render(results, Options{}, &out); err != nil {
		t.Fatal(err)
	}
	for _, part := range []string{"1  two  luna → lyra  <say><04><02>", "2  one  ada → luna  <teach><04><01>", "luna → ada  <which>  (line 7)", "3 actors  2 exchanges  4 verified frames"} {
		if !strings.Contains(out.String(), part) {
			t.Fatal(out.String())
		}
	}
	out.Reset()
	if err := Render(results, Options{JSON: true}, &out); err != nil {
		t.Fatal(err)
	}
	got, err := DecodeResults(out.Bytes())
	if err != nil || !reflect.DeepEqual(got, results) {
		t.Fatal(got, err)
	}
	out.Reset()
	wav := filepath.Join(t.TempDir(), "take.wav")
	if err := Render(results, Options{Text: true, WAV: wav}, &out); err != nil || out.String() != "B\nB\nA\n" {
		t.Fatal(out.String(), err)
	}
	data, err := os.ReadFile(wav)
	if err != nil || len(data) <= 44 || string(data[:4]) != "RIFF" {
		t.Fatal("invalid WAV", err)
	}
	out.Reset()
	if err := Render(results[:1], Options{WAV: wav}, &out); !os.IsExist(err) || out.Len() != 0 {
		t.Fatal("overwrote recording or leaked output", err)
	}
	if after, err := os.ReadFile(wav); err != nil || !bytes.Equal(data, after) {
		t.Fatal("WAV changed")
	}
	if entries, err := os.ReadDir(filepath.Dir(wav)); err != nil || len(entries) != 1 {
		t.Fatal("left temporary files")
	}
}

func TestActorTraceInvalid(t *testing.T) {
	q := link.Receipt{ID: strings.Repeat("a", 64), Root: strings.Repeat("b", 64), From: "a", Kind: "say", Seq: 1, Tokens: []uint16{4, 0}}
	a := link.Receipt{ID: strings.Repeat("c", 64), Root: strings.Repeat("d", 64), From: "b", Kind: "refer", Seq: 2, ReplyTo: q.ID, Tokens: []uint16{}}
	r := Result{From: "left", To: "right", Ticket: "invite", Request: q, Response: a, ReplyLine: 4}
	line, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = DecodeResults(line); err != nil {
		t.Fatal(err)
	}
	for _, data := range [][]byte{nil, {}, line[:10], append(bytes.Clone(line), '!'),
		bytes.Replace(line, []byte("[4,0]"), []byte("[4,null]"), 1),
		bytes.Replace(line, []byte("{"), []byte("{\"From\":\"fake\","), 1),
		bytes.Join([][]byte{line, line}, []byte("\n")),
	} {
		if _, err := DecodeResults(data); err == nil {
			t.Fatal("accepted malformed trace")
		}
	}
	for _, mutate := range []func(*Result){
		func(r *Result) { r.To = r.From },
		func(r *Result) { r.Ticket = "invalid name" },
		func(r *Result) { r.ReplyLine = 0 },
		func(r *Result) { r.Request.ReplyTo = r.Response.ID },
		func(r *Result) { r.Request.From = "b" },
		func(r *Result) { r.Request.Kind = "echo" },
		func(r *Result) { r.Request.Tokens = []uint16{} },
		func(r *Result) { r.Response.From = "a" },
		func(r *Result) { r.Response.Seq = 1 },
		func(r *Result) { r.Response.ReplyTo = r.Response.ID },
		func(r *Result) { r.Response.Kind = "say" },
		func(r *Result) { r.Response.Tokens = []uint16{16} },
		func(r *Result) { r.Response.Tokens = make([]uint16, 257) },
		func(r *Result) { r.Response.ID = r.Request.ID },
		func(r *Result) { r.Response.Root = r.Request.Root },
		func(r *Result) { r.Response.Root = strings.Repeat("x", 64) },
	} {
		bad := r
		mutate(&bad)
		if err := Render([]Result{bad}, Options{}, io.Discard); err == nil {
			t.Fatal("accepted", bad)
		}
	}
	r.Response.Tokens = []uint16{3}
	path := filepath.Join(t.TempDir(), "bad.wav")
	var out bytes.Buffer
	if err := Render([]Result{r}, Options{Text: true, WAV: path}, &out); err == nil || out.Len() != 0 {
		t.Fatal("partial text", err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("published invalid score")
	}
}

func assertValidRIFFHeader(t *testing.T, wav []byte, wantPulses uint32) {
	t.Helper()
	const (
		riffHeader = 44
		pulseBytes = (32000 * 3 / 10) * 4 // 9600 samples * 4 bytes/sample
	)
	wantData := wantPulses * pulseBytes
	le := binary.LittleEndian
	if len(wav) != riffHeader+int(wantData) ||
		string(wav[0:4]) != "RIFF" || le.Uint32(wav[4:8]) != wantData+36 ||
		string(wav[8:16]) != "WAVEfmt " || le.Uint32(wav[16:20]) != 16 ||
		le.Uint16(wav[20:22]) != 1 || le.Uint16(wav[22:24]) != 2 ||
		le.Uint32(wav[24:28]) != 32000 || le.Uint32(wav[28:32]) != 32000*4 ||
		le.Uint16(wav[32:34]) != 4 || le.Uint16(wav[34:36]) != 16 ||
		string(wav[36:40]) != "data" || le.Uint32(wav[40:44]) != wantData {
		t.Fatalf("invalid WAV header: len=%d want=%d", len(wav), riffHeader+int(wantData))
	}
}

func TestGroupChoirScoreEventsAndRenderV1(t *testing.T) {
	la := []uint16{6, 12, 6, 1}
	rest := []uint16{7, 2, 6, 5, 7, 3, 7, 4}
	wav := filepath.Join(t.TempDir(), "quorum.wav")
	var jsonOut bytes.Buffer

	err := ExecuteV1([]string{"-json", "-wav", wav}, &jsonOut, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		if err := s.Spawn("conductor", "conductor"); err != nil {
			return err
		}
		if err := s.SpawnPool("choir", 12, "singer"); err != nil {
			return err
		}
		if err := s.SendGroup("conductor", "choir", "round", "say", "", la); err != nil {
			return err
		}
		yes, err := s.AwaitGroupCount("round", la, 10*time.Second)
		if err != nil || yes != 8 {
			return fmt.Errorf("count=%d err=%v", yes, err)
		}
		if err := s.Send("conductor", "choir[7]", "solo", "say", "", la); err != nil {
			return err
		}
		heard, err := s.Await("solo")
		if err != nil || !slices.Equal(heard, la) {
			return fmt.Errorf("solo=%v err=%v", heard, err)
		}
		return nil
	}, func(in Incoming) (Reply, error) {
		if in.Index < 8 {
			return Reply{Kind: "echo", Tokens: in.Tokens, Line: 9}, nil
		}
		return Reply{Kind: "refer", Tokens: rest, Line: 11}, nil
	})
	if err != nil {
		t.Fatal(err)
	}

	results, err := DecodeResultsV1(jsonOut.Bytes())
	if err != nil || len(results) != 13 {
		t.Fatalf("expected 13 results, got %d err=%v", len(results), err)
	}
	events := ScoreEvents(results)
	if len(events) != 4 ||
		events[0].Group != "round" || events[0].Phrase == nil || events[0].Chord != nil ||
		events[1].Group != "round" || events[1].Chord == nil || len(events[1].Chord.Voices) != 12 ||
		events[2].Group != "" || events[2].Phrase == nil ||
		events[3].Group != "" || events[3].Phrase == nil {
		t.Fatalf("unexpected score events: %+v", events)
	}

	// Render expected tape directly via score.Append + score.AppendChord and compare byte-for-byte.
	ref := score.NewTape(limits.V1)
	if err := ref.Append(score.Phrase{From: "a", Kind: "say", Tokens: la}); err != nil {
		t.Fatal(err)
	}
	voices := make([]score.Voice, 0, 12)
	for _, r := range results[:12] {
		voices = append(voices, score.Voice{Tokens: r.Response.Tokens, Count: 1})
	}
	if err := ref.AppendChord(score.Chord{Voices: voices}); err != nil {
		t.Fatal(err)
	}
	if err := ref.Append(score.Phrase{From: "a", Kind: "say", Tokens: la}); err != nil {
		t.Fatal(err)
	}
	if err := ref.Append(score.Phrase{From: "b", Kind: "echo", Tokens: la}); err != nil {
		t.Fatal(err)
	}
	var wantWAV bytes.Buffer
	if err := ref.Render(&wantWAV); err != nil {
		t.Fatal(err)
	}
	gotWAV, err := os.ReadFile(wav)
	if err != nil {
		t.Fatal(err)
	}
	// Pulses: 5 (round req) + 9 (chord max len 8 + breath) + 5 (solo req) + 5 (solo resp) + 2 (release) = 26.
	assertValidRIFFHeader(t, gotWAV, 26)
	if !bytes.Equal(gotWAV, wantWAV.Bytes()) {
		t.Fatalf("rendered choir WAV differed from direct score.AppendChord output")
	}

	// Check -text -wav preserves every text line while rendering the chord WAV.
	textWav := filepath.Join(t.TempDir(), "text.wav")
	var textOut bytes.Buffer
	if err := RenderV1(results, Options{Text: true, WAV: textWav}, &textOut); err != nil {
		t.Fatal(err)
	}
	if gotLines := strings.Count(textOut.String(), "\n"); gotLines != 26 {
		t.Fatalf("expected 26 text lines (13 exchanges x 2), got %d", gotLines)
	}
	gotTextWAV, err := os.ReadFile(textWav)
	if err != nil || !bytes.Equal(gotTextWAV, gotWAV) {
		t.Fatalf("-text -wav produced different WAV: err=%v eq=%v", err, bytes.Equal(gotTextWAV, gotWAV))
	}

	// Empty abstention chord emits silent beat + breath without consuming voice slots.
	abstainOnly := []Result{{
		From: "conductor", To: "choir[0]", Ticket: "abs[0]", Group: "abs", Await: "count", ReplyLine: 4,
		Request:  link.Receipt{ID: strings.Repeat("1", 64), Root: strings.Repeat("2", 64), From: "a", Seq: 1, Kind: "say", Tokens: []uint16{1}},
		Response: link.Receipt{ID: strings.Repeat("3", 64), Root: strings.Repeat("4", 64), From: "b", Seq: 2, Kind: "which", ReplyTo: strings.Repeat("1", 64), Tokens: []uint16{}},
	}}
	absWAV := filepath.Join(t.TempDir(), "abstain.wav")
	if err := RenderV1(abstainOnly, Options{WAV: absWAV}, io.Discard); err != nil {
		t.Fatal(err)
	}
	absBytes, err := os.ReadFile(absWAV)
	if err != nil {
		t.Fatal(err)
	}
	// 2 (req 1+1) + 2 (empty chord 1+1) + 2 (release) = 6 pulses.
	assertValidRIFFHeader(t, absBytes, 6)
}

func TestActorSourceBinding(t *testing.T) {
	const source = "fari 1\n# source\n"
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(source)))
	s := &Script{mesh: &Mesh{digest: digest}, lim: limits.V0}
	if err := s.SetSource(source + " "); err == nil {
		t.Fatal("accepted source from another program")
	}
	if err := s.SetSource(source); err != nil {
		t.Fatal(err)
	}
	if err := s.SetSource(source); err == nil {
		t.Fatal("accepted a second source")
	}
}

func TestActorPerformancePreservesVotesBeyondChord(t *testing.T) {
	const source = "fari 2\n# choir\n"
	hexID := func(n int) string { return fmt.Sprintf("%064x", n) }
	results := make([]Result, 17)
	for i := range results {
		id := hexID(2*i + 1)
		results[i] = Result{
			From: "conductor", To: fmt.Sprintf("choir[%d]", i), Ticket: fmt.Sprintf("round[%d]", i),
			Group: "round", Await: "tally", ReplyLine: 8,
			Request: link.Receipt{ID: id, Root: hexID(100 + 2*i), From: "a", Seq: 1, Kind: "say", Tokens: []uint16{4, 1}},
			Response: link.Receipt{ID: hexID(2*i + 2), Root: hexID(101 + 2*i), From: "b", Seq: 2, Kind: "echo", ReplyTo: id,
				Tokens: []uint16{4 + uint16(i/16), uint16(i % 16)}},
		}
	}
	render := func(program string) []byte {
		t.Helper()
		path := filepath.Join(t.TempDir(), "choir.wav")
		if err := RenderV1(results, Options{Source: program, WAV: path}, io.Discard); err != nil {
			t.Fatal(err)
		}
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	bare, first := render(""), render(source)
	// New signatures give the very same conversation a different receipt chain.
	last := &results[16]
	last.Request.ID, last.Request.Root = hexID(200), hexID(201)
	last.Response.ReplyTo = last.Request.ID
	last.Response.ID, last.Response.Root = hexID(202), hexID(203)
	if !bytes.Equal(first, render(source)) {
		t.Fatal("receipt identities changed the actor performance")
	}
	// Only the 17th word changes. Both words rank below the 16 audible voices.
	last.Response.Tokens = []uint16{5, 1}
	second := render(source)
	if !bytes.Equal(bare, render("")) || !bytes.Contains(second[44:], bare[44:]) {
		t.Fatal("unexpected change to the collapsed chord")
	}
	if bytes.Equal(first, second) {
		t.Fatal("changed vote outside the chord was lost")
	}
	src, events, err := score.ReadPerformance(bytes.NewReader(second))
	if err != nil || string(src) != source || len(events) != len(results) ||
		len(events[16].Fields) != 10 || events[16].Fields[2] != "round[16]" || events[16].Fields[9] != "<05><01>" {
		t.Fatalf("could not recover final vote: events=%v err=%v", events, err)
	}
}

func TestRenderV1TenThousandMemberChoirWAV(t *testing.T) {
	const members = 10000
	yes := []uint16{7, 9, 6, 5, 7, 3}
	no := []uint16{6, 14, 6, 15}
	reqTok := []uint16{1, 3, 5}

	hexID := func(n int) string { return fmt.Sprintf("%064x", n) }
	results := make([]Result, 0, members)
	voices := make([]score.Voice, 0, members)
	for i := range members {
		kind := "echo"
		respTok := yes
		if i >= 6667 && i < 9997 {
			kind = "refer"
			respTok = no
		} else if i >= 9997 {
			kind = "which"
			respTok = []uint16{}
		}
		qID := hexID(2*i + 1)
		aID := hexID(2*i + 2)
		results = append(results, Result{
			From: "conductor", To: fmt.Sprintf("choir[%d]", i), Ticket: fmt.Sprintf("round[%d]", i),
			Group: "round", Await: "count", ReplyLine: 8,
			Request:  link.Receipt{ID: qID, Root: hexID(100000 + 2*i + 1), From: "a", Seq: 1, Kind: "say", Tokens: reqTok},
			Response: link.Receipt{ID: aID, Root: hexID(100000 + 2*i + 2), From: "b", Seq: 2, Kind: kind, ReplyTo: qID, Tokens: respTok},
		})
		voices = append(voices, score.Voice{Tokens: respTok, Count: 1})
	}

	events := ScoreEvents(results)
	if len(events) != 2 || events[0].Group != "round" || events[0].Phrase == nil ||
		events[1].Group != "round" || events[1].Chord == nil || len(events[1].Chord.Voices) != members {
		t.Fatalf("expected 2 score events (1 phrase + 10000-voice chord), got %d", len(events))
	}

	wav := filepath.Join(t.TempDir(), "choir10k.wav")
	if err := RenderV1(results, Options{WAV: wav}, io.Discard); err != nil {
		t.Fatalf("RenderV1 10k choir failed: %v", err)
	}
	gotWAV, err := os.ReadFile(wav)
	if err != nil {
		t.Fatal(err)
	}
	// Pulses: 4 (req 3+1) + 7 (chord max len 6 + breath) + 2 (release) = 13.
	assertValidRIFFHeader(t, gotWAV, 13)

	ref := score.NewTape(limits.V1)
	if err := ref.Append(score.Phrase{From: "a", Kind: "say", Tokens: reqTok}); err != nil {
		t.Fatal(err)
	}
	if err := ref.AppendChord(score.Chord{Voices: voices}); err != nil {
		t.Fatal(err)
	}
	var wantWAV bytes.Buffer
	if err := ref.Render(&wantWAV); err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(gotWAV, wantWAV.Bytes()) {
		t.Fatal("10,000-member RenderV1 WAV differed from reference score.AppendChord")
	}
}

func TestExecuteV1TenThousandMemberChoirWAV(t *testing.T) {
	if os.Getenv("FARI_SCALE_TEST") != "1" {
		t.Skip("set FARI_SCALE_TEST=1 to run end-to-end 10,000-member ExecuteV1 WAV test")
	}
	const members = 10000
	la := []uint16{6, 12, 6, 1}
	rest := []uint16{7, 2, 6, 5, 7, 3, 7, 4}
	wav := filepath.Join(t.TempDir(), "live10k.wav")
	var jsonOut bytes.Buffer

	err := ExecuteV1([]string{"-timeout", "60s", "-json", "-wav", wav}, &jsonOut, io.Discard, meshTestDigest, "", 0, func(s *Script) error {
		if err := s.Spawn("conductor", "conductor"); err != nil {
			return err
		}
		if err := s.SpawnPool("choir", members, "singer"); err != nil {
			return err
		}
		if err := s.SendGroup("conductor", "choir", "round", "say", "", la); err != nil {
			return err
		}
		yes, err := s.AwaitGroupCount("round", la, 50*time.Second)
		if err != nil || yes != 6667 {
			return fmt.Errorf("count=%d err=%v", yes, err)
		}
		return nil
	}, func(in Incoming) (Reply, error) {
		if in.Index < 6667 {
			return Reply{Kind: "echo", Tokens: in.Tokens, Line: 9}, nil
		}
		return Reply{Kind: "refer", Tokens: rest, Line: 11}, nil
	})
	if err != nil {
		t.Fatalf("ExecuteV1 10k choir WAV failed: %v", err)
	}
	results, err := DecodeResultsV1(jsonOut.Bytes())
	if err != nil || len(results) != members {
		t.Fatalf("got %d results, err=%v", len(results), err)
	}
	events := ScoreEvents(results)
	if len(events) != 2 || events[1].Chord == nil || len(events[1].Chord.Voices) != members {
		t.Fatalf("unexpected score events: %+v", events)
	}
	gotWAV, err := os.ReadFile(wav)
	if err != nil {
		t.Fatal(err)
	}
	// Pulses: 5 (req 4+1) + 9 (chord max len 8 + breath) + 2 (release) = 16.
	assertValidRIFFHeader(t, gotWAV, 16)
}
