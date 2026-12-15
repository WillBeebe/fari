//go:build ignore

// Run from the adjacent Mothers module. Verify public checkpoints without
// opening homes, acquiring locks, accessing author keys or touching the series.
package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"github.com/WillBeebe/mothers/home"
	"github.com/WillBeebe/mothers/work"
	"github.com/WillBeebe/nexum/v3/nex"
)

func read(path string, dst any) {
	raw, err := os.ReadFile(path)
	if err != nil || json.Unmarshal(raw, dst) != nil {
		panic("missing checkpoint input")
	}
}

func main() {
	var pin map[string]string
	if json.NewDecoder(os.Stdin).Decode(&pin) != nil || len(pin) != 23 {
		panic("missing pins")
	}
	type entry struct {
		Head string
		Mark *home.CooperationHeader
		ID   string
	}
	out := map[string][]entry{}
	for name, root := range pin {
		if filepath.Base(name) != name || name == ".." {
			panic("invalid seat")
		}
		dir := filepath.Join("records", name)
		var seat work.Seat
		var cp struct {
			History home.Continuity
			Head    string
		}
		read(filepath.Join(dir, "seat.json"), &seat)
		read(filepath.Join(dir, "checkpoint.json"), &cp)
		read(filepath.Join(dir, "canon.json"), &cp.History.Canon)
		head, err := cp.History.Verify(seat)
		if err != nil || head != cp.Head || name != seat.Name {
			panic("invalid continuity")
		}
		found := false
		for _, r := range cp.History.Journal {
			e := entry{Head: nex.Hash(r)}
			if m := r.Record.Cooperation; m != nil {
				e.ID = m.ID
				e.Mark = &m.CooperationHeader
			}
			out[name] = append(out[name], e)
			if e.Head == root {
				found = true
				break
			}
		}
		if !found {
			panic("cut is not an ancestor")
		}
	}
	if json.NewEncoder(os.Stdout).Encode(out) != nil {
		panic("cannot stream audit")
	}
}
