package output

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
)

func TestCreateRefusesOverwrite(t *testing.T) {
	path := filepath.Join(t.TempDir(), "already.wav")
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Create(path, 0600, nil); !os.IsExist(err) {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "keep" {
		t.Fatal("overwrote file")
	}
	bad := path + ".bad"
	if _, err := Create(bad, 0600, func(io.Writer) error { return errors.New("render failed") }); err == nil {
		t.Fatal("expected failure")
	}
	if _, err := os.Stat(bad); !os.IsNotExist(err) {
		t.Fatal("partial output", err)
	}
}

func TestRemoveOnErrorLeavesReplacement(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "score.wav")
	info, err := Create(path, 0600, func(io.Writer) error { return nil })
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Rename(path, filepath.Join(dir, "old.wav")); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("keep"), 0600); err != nil {
		t.Fatal(err)
	}
	err = io.ErrClosedPipe
	RemoveOnError(path, info, &err)
	if data, readErr := os.ReadFile(path); readErr != nil || string(data) != "keep" || err != io.ErrClosedPipe {
		t.Fatalf("replacement=%q read=%v error=%v", data, readErr, err)
	}
}
