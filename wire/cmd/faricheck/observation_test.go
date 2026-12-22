package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func TestObservationOverlay(t *testing.T) {
	dir := t.TempDir()
	policy := filepath.Join(dir, "policy_gen.go")
	actor := filepath.Join(dir, `"new actor".go`)
	if err := os.WriteFile(policy, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(actor, []byte("alternate"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := observationOverlay(policy, actor, false); err == nil {
		t.Fatal("accepted drift in the default actor")
	}
	data, err := observationOverlay(policy, actor, true)
	if err != nil {
		t.Fatal(err)
	}
	var config struct{ Replace map[string]string }
	if err := json.Unmarshal(data, &config); err != nil || len(config.Replace) != 1 || config.Replace[policy] != actor {
		t.Fatalf("unexpected overlay %s (%v)", data, err)
	}
}

func TestObservationRejectsOldBeamDirectory(t *testing.T) {
	out := t.TempDir()
	if err := os.Mkdir(filepath.Join(out, "beam"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := buildObservation([]string{out}); !os.IsExist(err) {
		t.Fatalf("expected existing beam directory error, got %v", err)
	}
}
