package stage

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"errors"
)

func TestFailedExpectation(t *testing.T) {
	path := filepath.Join(t.TempDir(), "failed.wav")
	err := Execute([]string{"-wav", path}, io.Discard, io.Discard, strings.Repeat("a", 64), nil, func(s *Session) error {
		r, err := s.Send(2, "call", "a", "say", []uint16{1}, "")
		if err != nil {
			return err
		}
		if Equal(r.Tokens, []uint16{0}) {
			t.Fatal("expected mismatch")
		}
		return Failed(3, "expect call == other")
	})
	if err == nil || !strings.Contains(err.Error(), "line 3: expect call == other failed") {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("unexpected wav", err)
	}
}

func TestRenderRefusesOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "already.wav")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := renderNew(path, nil); !os.IsExist(err) {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "keep" {
		t.Fatal("overwrote file")
	}
	bad := path + ".bad"
	if err := renderNew(bad, func(io.Writer) error { return errors.New("render failed") }); err == nil {
		t.Fatal("expected failure")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("partial output", err)
	}
}

func TestRetainedState(t *testing.T) {
	for _, record := range []bool{false, true} {
		var args []string
		if record {
			args = []string{"-wav", filepath.Join(t.TempDir(), "notes.wav")}
		}
		var saved *Session
		err := Execute(append(args, "-plan"), io.Discard, io.Discard, strings.Repeat("1", 64), []uint16{4, 8}, func(s *Session) error {
			saved = s
			r, err := s.Send(2, "hi", "a", "say", s.Input, "")
			if err != nil {
				return err
			}
			if record != (s.tape.PayloadBytes() == 1) {
				t.Fatal("unexpected retained audio")
			}
			if err := s.Serve(3, "/", r.Tokens); err != nil {
				return err
			}
			Release(&r)
			if r.ID != "" || r.Tokens != nil {
				t.Error("retained receipt")
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		if saved.Input != nil || saved.pair != nil || saved.tape.PayloadBytes() != 0 || saved.routes["/"] != "H\n" {
			t.Fatal("incorrect session lifetime")
		}
	}
}
