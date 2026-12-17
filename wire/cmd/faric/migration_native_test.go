package main

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/internal/compare"
)

// Run the actual native coordinators and worker subprocesses. Only the
// destination in the example changes. Neither backend opens an SSH session.
func TestNativeMigration(t *testing.T) {
	if testing.Short() {
		t.Skip("builds native migration programs")
	}
	if _, err := exec.LookPath("rustc"); err != nil {
		t.Skip("needs rustc")
	}
	if b, _ := exec.Command("go", "env", "CGO_ENABLED").Output(); strings.TrimSpace(string(b)) != "1" {
		t.Skip("needs cgo")
	}
	module, err := filepath.Abs("../..")
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("FARI_WIRE", module)
	src, err := os.ReadFile(filepath.Join(module, "..", "examples", "migrate.fari"))
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	file, bin := filepath.Join(dir, "migrate.fari"), filepath.Join(dir, "migrate")
	local := bytes.Replace(src, []byte("migrate relay to node_b"), []byte("migrate relay to local"), 1)
	if bytes.Equal(src, local) {
		t.Fatal("missing migration in migrate example")
	}
	if err := os.WriteFile(file, local, 0600); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"build", "-o", bin, file}); err != nil {
		t.Fatal(err)
	}

	boxes := filepath.Join(dir, "mailboxes")
	run := func(events string, extra ...string) ([]byte, error) {
		var out bytes.Buffer
		args := []string{"-json", "-timeout", "30s", "-peer", "local=loopback", "-mailbox", boxes, "-events", events}
		err := compare.Actors(bin, bin+"-rust", append(args, extra...), &out, io.Discard)
		return out.Bytes(), err
	}
	first, replay := filepath.Join(dir, "first"), filepath.Join(dir, "replay")
	data, err := run(first, "-interrupt-after", "east")
	if err != nil {
		t.Fatal(err)
	}
	checkMigrationSong(t, data)
	data, err = run(replay)
	if err != nil {
		t.Fatal(err)
	}
	checkMigrationSong(t, data)
	for _, lang := range []string{"go", "rust"} {
		checkMigrationRecovery(t, first+"."+lang, replay+"."+lang)
	}

	// compareActors runs Go first. Hide Rust's destination first to prove
	// even a successful Go transcript is withheld if Rust loses its owner.
	// Both paths are private fixtures and the original states stay intact.
	for _, lang := range []string{"rust", "go"} {
		remote := filepath.Join(boxes, lang, "remote")
		if err := os.Rename(remote, remote+".offline"); err != nil {
			t.Fatal(err)
		}
		data, err := run(filepath.Join(dir, "missing-"+lang))
		if err == nil || len(data) != 0 ||
			!strings.HasPrefix(strings.ToLower(err.Error()), lang+" actors:") ||
			!strings.Contains(err.Error(), "confirmed destination missing") {
			t.Fatalf("%s lost its confirmed owner: error=%v transcript bytes=%d", lang, err, len(data))
		}
	}
}

func checkMigrationSong(t *testing.T, data []byte) {
	t.Helper()
	// Transcript order follows await. Remote execution follows mailbox order.
	want := []struct{ ticket, from, to, request, kind, reply string }{
		{"second", "caller_b", "relay", "indigo", "refer", "kept"},
		{"first", "caller_a", "relay", "amber", "refer", "kept"},
		{"aside", "caller_a", "caller_b", "still here", "echo", "still here"},
		{"west", "caller_b", "relay", "dusk", "echo", "indigo"},
		{"east", "caller_a", "relay", "dawn", "echo", "amber"},
		{"morning", "caller_a", "relay", "again", "echo", "dawn"},
		{"evening", "caller_b", "relay", "again", "echo", "dusk"},
	}
	symbols := func(s string) []uint16 {
		var words []uint16
		for _, b := range []byte(s) {
			words = append(words, uint16(b>>4), uint16(b&15))
		}
		return words
	}
	got, err := actor.DecodeResults(data)
	if err != nil || len(got) != len(want) {
		t.Fatalf("expected seven verified exchanges, got %d: %v", len(got), err)
	}
	for i, w := range want {
		r := got[i]
		requestKind := "say"
		if i < 2 {
			requestKind = "teach"
		}
		if r.Ticket != w.ticket || r.From != w.from || r.To != w.to || r.Request.Kind != requestKind || r.Response.Kind != w.kind ||
			!slices.Equal(r.Request.Tokens, symbols(w.request)) || !slices.Equal(r.Response.Tokens, symbols(w.reply)) {
			t.Fatalf("wrong sender memory or delivery at exchange %d (%s)", i, w.ticket)
		}
	}
}

type migrationEvent struct {
	Action, Actor, Ticket, Transfer, Head, Supervisor string
	PID, Queued, Peers, Applied                       int
	Cached                                            bool
}

func readMigrationEvents(t *testing.T, path string) map[string][]migrationEvent {
	t.Helper()
	f, err := os.Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	byAction := make(map[string][]migrationEvent)
	decoder := json.NewDecoder(f)
	for {
		var e migrationEvent
		err := decoder.Decode(&e)
		if err == io.EOF {
			return byAction
		}
		if err != nil {
			t.Fatal(err)
		}
		if e.Actor == "relay" {
			byAction[e.Action] = append(byAction[e.Action], e)
		}
	}
}

func checkMigrationRecovery(t *testing.T, first, replay string) {
	t.Helper()
	events := readMigrationEvents(t, first)
	owners, stops, restarts, remote := events["owner"], events["interrupted"], events["restart"], events["remote"]
	if len(owners) != 2 || len(stops) != 1 || len(restarts) != 1 || restarts[0].Supervisor != "workers" || len(remote) != 4 {
		t.Fatalf("unexpected recovery sequence in %s: %+v", first, events)
	}
	before, stop, after := owners[0], stops[0], owners[1]
	if before.PID <= 0 || before.Cached || before.Queued != 2 || before.Peers != 2 ||
		before.Applied != 0 || before.Transfer == "" || before.Head == "" {
		t.Fatalf("initial owner in %s: %+v", first, before)
	}
	if stop.Ticket != "east" || stop.PID != before.PID || stop.Transfer != before.Transfer ||
		stop.Cached || stop.Applied != 1 || stop.Head == "" || stop.Head == before.Head {
		t.Fatalf("expected interruption after committing east in %s: %+v", first, stop)
	}
	if after.PID <= 0 || after.PID == before.PID || !after.Cached || after.Head != stop.Head ||
		after.Transfer != stop.Transfer || after.Applied != 1 || after.Queued != 1 {
		t.Fatalf("owner did not restart from the interrupted commit in %s: %+v", first, after)
	}
	tickets := []string{"east", "west", "morning", "evening"}
	for i, e := range remote {
		if e.Ticket != tickets[i] || e.Transfer != after.Transfer || e.PID != after.PID || e.Applied != i+1 ||
			e.Cached != (i == 0) || e.Head == "" || (i == 0 && e.Head != stop.Head) ||
			(i > 0 && e.Head == remote[i-1].Head) {
			t.Fatalf("wrong post-interruption delivery in %s: %+v", first, e)
		}
	}
	last := remote[len(remote)-1]
	events = readMigrationEvents(t, replay)
	owners, remote = events["owner"], events["remote"]
	if len(owners) != 1 || !owners[0].Cached || owners[0].Head != last.Head || owners[0].Transfer != last.Transfer || owners[0].Applied != 4 ||
		len(events["interrupted"]) != 0 || len(events["restart"]) != 0 || len(remote) != 4 {
		t.Fatalf("unexpected replay state in %s: %+v", replay, events)
	}
	for i, e := range remote {
		if e.Ticket != tickets[i] || !e.Cached || e.Transfer != last.Transfer || e.PID != owners[0].PID || e.Head != last.Head || e.Applied != 4 {
			t.Fatalf("replay re-applied a ticket in %s: %+v", replay, e)
		}
	}
}
