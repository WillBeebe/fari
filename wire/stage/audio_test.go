package stage

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/score"
)

func TestPerformanceTrace(t *testing.T) {
	const source = "fari 2\ninput <04><01>\n"
	dir := t.TempDir()
	file := filepath.Join(dir, "result.wav")
	args := []string{"-memory", dir, "-seat", "test", "-plan"}
	var saved *Session
	program := WithSource(source, func(s *Session) error {
		saved = s
		if (s.performance != nil) != s.record {
			t.Fatal("audio allocation should require -wav")
		}
		if err := s.Gorilla("study", 16, 16); err != nil {
			return err
		}
		r, err := s.Send(4, "said", "a", "say", s.Input, "")
		if err != nil {
			return err
		}
		if err := s.Remember(5, r.Tokens, s.Input, .5); err != nil {
			return err
		}
		if _, err := s.Recalls(6, r.Tokens, s.Input, .5); err != nil {
			return err
		}
		return s.Serve(7, "/answer", r.Tokens)
	})
	run := func(args []string) {
		t.Helper()
		if err := ExecuteV1(args, io.Discard, io.Discard, strings.Repeat("a", 64), []uint16{4, 1}, program); err != nil {
			t.Fatal(err)
		}
		if saved.performance != nil || saved.sequences != nil || saved.tape.PayloadBytes() != 0 {
			t.Fatal("retained audio after return")
		}
	}
	run(args)
	run(append(args, "-wav", file))
	f, err := os.Open(file)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	got, events, err := score.ReadPerformance(f)
	want := []score.Event{
		{Kind: "input", Fields: []string{"", "<04><01>"}},
		{Kind: "memory", Fields: []string{"study", "16", "16"}},
		{Kind: "say", Fields: []string{"1", "a", "4", "said", "<04><01>", "0"}},
		{Kind: "remember", Fields: []string{"5", "<04><01>", "<04><01>", "0.5"}},
		{Kind: "recalls", Fields: []string{"6", "<04><01>", "<04><01>", "0.5", "false"}},
		{Kind: "serve", Fields: []string{"7", "/answer", "A\n"}},
	}
	if err != nil || string(got) != source || !reflect.DeepEqual(events, want) {
		t.Fatalf("source=%q events=%+v error=%v", got, events, err)
	}
}

type failPlanWriter struct{}

func (failPlanWriter) Write([]byte) (int, error) { return 0, io.ErrClosedPipe }

func TestPerformanceFailedPublication(t *testing.T) {
	file := filepath.Join(t.TempDir(), "failed.wav")
	program := WithSource("fari 1\n", func(s *Session) error {
		return s.Serve(3, "/", []uint16{4, 1})
	})
	err := Execute([]string{"-plan", "-wav", file}, io.Discard, failPlanWriter{}, strings.Repeat("b", 64), nil, program)
	if !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	if _, err := os.Stat(file); !os.IsNotExist(err) {
		t.Fatal("failed plan left audio", err)
	}
}
