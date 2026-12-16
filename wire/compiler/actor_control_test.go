package compiler

import (
	"strings"
	"testing"
)

const migratingSong = `fari 1
supervisor roots restarts 1
supervisor trio under roots restarts 2
spawn ada
spawn somerville under roots
spawn luna as listener under trio
when listener receives <say> as note
    reply <echo> $note
end
when ada receives <say> as note
    reply <refer> $note
end
pause luna
one = send ada to luna <say><01>
two = send somerville to luna <say><02>
migrate luna to elora
await two
heard = await one
three = send ada to luna <say> $heard
await three
`

func TestActorControlsPreserveOrder(t *testing.T) {
	out, err := Generate([]byte(migratingSong))
	if err != nil || !out.Actors {
		t.Fatal(err)
	}
	// Compare the call order independently of formatting and error handling.
	for _, target := range []struct {
		name string
		code []byte
		wait string
	}{
		{"Go", out.Go, "await"}, {"Rust", out.Rust, "wait"},
	} {
		src := strings.ToLower(strings.Join(strings.Fields(string(target.code)), ""))
		for _, step := range []string{
			`s.control("supervisor","roots","",1)`,
			`s.control("supervisor","trio","roots",2)`,
			`s.spawn("ada","ada")`,
			`s.control("watch","somerville","roots",0)`,
			`s.spawn("somerville","somerville")`,
			`s.control("watch","luna","trio",0)`,
			`s.spawn("luna","listener")`,
			`s.control("pause","luna","",0)`,
			`s.send("ada","luna","one","say"`,
			`s.send("somerville","luna","two","say"`,
			`s.control("migrate","luna","elora",0)`,
			`s.` + target.wait + `("two")`,
			`s.` + target.wait + `("one")`,
			`s.send("ada","luna","three","say"`,
			`s.` + target.wait + `("three")`,
		} {
			_, remaining, found := strings.Cut(src, step)
			if !found {
				t.Fatalf("%s missing or reordered %s", target.name, step)
			}
			src = remaining
		}
	}
}

func TestActorControlBoundaries(t *testing.T) {
	src := strings.NewReplacer("roots restarts 1", "roots restarts 0", "under roots restarts 2", "under roots restarts 16",
		"migrate luna to elora", "resume luna",
		"pause luna", "other = send somerville to ada <say><03>\npause luna\nawait other").Replace(migratingSong)
	src += "pause luna\nresume luna\nlast = send luna to ada <say><00>\nawait last\n"
	files, err := Generate([]byte(src))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Count(string(files.Go), `s.Control("resume", "luna", "", 0)`) != 2 || strings.Count(string(files.Rust), `s.control("resume","luna","",0)`) != 2 {
		t.Fatal("missing resume")
	}
	for _, name := range []string{"supervisor", "pause", "resume", "migrate"} {
		files, err := Generate([]byte("fari 1\n" + name + " = a <say><01>\n"))
		if err != nil || files.Actors {
			t.Fatalf("legacy name %s: %v", name, err)
		}
		src := strings.ReplaceAll(migratingSong, "one", name)
		if _, err := Generate([]byte(src)); err != nil {
			t.Fatalf("ticket %s: %v", name, err)
		}
	}
}

func TestActorControlRejections(t *testing.T) {
	for _, tc := range []struct{ find, replace, want string }{
		{"supervisor roots restarts 1", "supervisor", "expected supervisor"},
		{"supervisor roots restarts 1", "supervisor roots under trio restarts 1", "unknown supervisor parent"},
		{"trio under roots", "roots under roots", "duplicate supervisor"},
		{"trio under roots", "trio under trio", "unknown supervisor parent"},
		{"restarts 2", "restarts 17", "restart limit"},
		{"restarts 2", "restarts -1", "restart limit"},
		{"restarts 2", "restarts +2", "restart limit"},
		{"restarts 2", "restarts 1.0", "restart limit"},
		{"spawn ada", "spawn roots", "conflicts with supervisor"},
		{"spawn ada", "spawn ada\nsupervisor late restarts 2", "before spawning"},
		{"under trio", "under nowhere", "unknown supervisor"},
		{"under trio", "under ada", "unknown supervisor"},
		{"under trio", "under net/name", "expected spawn"},
		{"pause luna", "pause ghost", "supervised actor"},
		{"pause luna", "pause ada", "supervised actor"},
		{"pause luna", "pause luna\npause luna", "already paused"},
		{"pause luna", "resume luna", "requires a paused"},
		{"pause luna", "migrate luna to elora", "requires a paused"},
		{"pause luna", "pending = send ada to luna <say><00>\npause luna", "outstanding"},
		{"pause luna", "pending = send luna to ada <say><00>\npause luna", "outstanding"},
		{"pause luna", "pause luna\npending = send luna to ada <say><00>", "cannot send"},
		{"migrate luna to elora", "await one", "paused actor"},
		{"migrate luna to elora", "migrate luna to bad/node", "expected pause"},
		{"migrate luna to elora", "migrate luna", "expected pause"},
		{"migrate luna to elora", "migrate luna to elora\npause luna", "already migrated"},
		{"migrate luna to elora", "migrate luna to elora\nmigrate luna to home", "already migrated"},
		{"migrate luna to elora", "migrate luna to elora\nresume luna", "already migrated"},
		{"three = send ada to luna", "three = send luna to ada", "cannot send"},
		{"await three", "await three\npause somerville", "still paused"},
		{"pause luna", "pause", "expected pause"},
		{"pause luna", "resume luna extra", "expected pause"},
	} {
		src := strings.Replace(migratingSong, tc.find, tc.replace, 1)
		if _, err := Generate([]byte(src)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q -> %q: got %v, want %s", tc.find, tc.replace, err, tc.want)
		}
	}
}

func TestActorPoolControls(t *testing.T) {
	base := `fari 2
supervisor hall restarts 256
spawn conductor
spawn choir[4] as singer under hall
when singer receives <say> as note
    reply <echo> $note
end
pause choir[2]
resume choir[2]
r = send conductor to choir <say> "la"
await r all
`
	if _, err := Generate([]byte(base)); err != nil {
		t.Fatalf("valid pool member control failed: %v", err)
	}
	for _, tc := range []struct{ find, replace, want string }{
		{"restarts 256", "restarts 257", "restart limit"},
		{"pause choir[2]\nresume choir[2]", "pause choir", "whole pool"},
		{"resume choir[2]", "resume choir", "whole pool"},
		{"resume choir[2]", "migrate choir to elora", "whole pool"},
		{"resume choir[2]", "migrate choir[2] to elora", "migrated"},
		{"resume choir[2]", "", "paused"},
		{"pause choir[2]\nresume choir[2]\nr = send conductor to choir <say> \"la\"", "r = send conductor to choir <say> \"la\"\npause choir[2]", "outstanding"},
		{"await r all", "await r all\npause choir[1]", "still paused"},
		{"under hall", "", "supervised"},
	} {
		src := strings.Replace(base, tc.find, tc.replace, 1)
		if _, err := Generate([]byte(src)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q -> %q: got %v, want %q", tc.find, tc.replace, err, tc.want)
		}
	}
}
