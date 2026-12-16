package compiler

import (
	"fmt"
	"strings"
	"testing"
)

const actorExample = `fari 1
spawn ada
spawn luna as singer
spawn grace as singer
when singer receives <say> as note
    if note != previous
        reply <echo> $note
    else
        reply <which>
    end
end
call = send ada to luna <say> "note #1"
heard = await call
again = send ada to luna <say> $heard
await again
`

func TestActorLowering(t *testing.T) {
	files, err := Generate([]byte(actorExample))
	if err != nil {
		t.Fatal(err)
	}
	for _, pair := range [][2]string{
		{"s.Spawn(", "s.spawn("}, {"s.Send(", "s.send("}, {"s.Await(", "s.wait("},
		{"!slices.Equal(m.Tokens, m.Previous)", "m.tokens != m.previous"},
		{"v_heard", "v_heard"}, {"2, 0, 2, 3, 3, 1", "2, 0, 2, 3, 3, 1"},
	} {
		if !files.Actors || !strings.Contains(string(files.Go), pair[0]) || !strings.Contains(string(files.Rust), pair[1]) {
			t.Errorf("missing native lowering %v", pair)
		}
	}
	for _, name := range []string{"when", "spawn"} {
		old, err := Generate([]byte("fari 1\n" + name + " = a <say><01>\n"))
		if err != nil || old.Actors {
			t.Fatalf("legacy name %s: %v", name, err)
		}
	}
}

func TestActorAdmission(t *testing.T) {
	for _, tc := range []struct{ find, replace, want string }{
		{"spawn ada", "spawn ada\nspawn ada", "duplicate actor"},
		{"spawn ada", "spawn ada-b", "expected spawn"},
		{"spawn ada", "input <00>\nspawn ada", "instead of input"},
		{"as note", "as previous", "expected when"},
		{"when singer", "when singer receives <say> as x\nreply <echo> $x\nend\nwhen singer", "duplicate handler"},
		{"when singer", "when choir", "no say handler"},
		{"<say> as note", "<echo> as note", "expected when"},
		{"if note != previous", "if note == unknown", "unknown handler"},
		{"if note != previous", "if confident 0.75", "requires actor memory"},
		{"if note != previous", "if confident 1.01", "conditional reply"},
		{"reply <echo> $note", "reply <refer> $decision", "unknown handler word"},
		{"reply <echo> $note", "await call", "conditional reply"},
		{"else", "end", "every handler branch"},
		{"end\nend", "end", "missing end for when"},
		{"send ada to luna", "send ada to moon", "distinct spawned"},
		{"send ada to luna", "send ada to ada", "distinct spawned"},
		{"\"note #1\"", "<16>", "expected <00>"},
		{"\"note #1\"", "\"\"", "empty request"},
		{"\"note #1\"", "$observation", "declare actor memory"},
		{"\"note #1\"", "$heard", "must have been awaited"},
		{"\"note #1\"", "\"" + strings.Repeat("a", 129) + "\"", "128 ASCII bytes"},
		{"again = send", "spawn extra\nagain = send", "spawn actors before sending"},
		{"again = send", "call = send", "duplicate or reserved ticket"},
		{"again = send", "heard = send", "duplicate or reserved ticket"},
		{"heard = await", "decision = await", "duplicate or reserved reply name"},
		{"again = send ada", "again = send grace", "must have been awaited by grace"},
		{"await again", "await again\nawait again", "unknown or consumed ticket"},
		{"await again", "await missing", "unknown or consumed ticket"},
		{"await again", "", "missing await"},
		{"await again", "serve / $heard", "expected spawn"},
	} {
		src := strings.Replace(actorExample, tc.find, tc.replace, 1)
		if _, err := Generate([]byte(src)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q -> %q: got %v, want %q", tc.find, tc.replace, err, tc.want)
		}
	}
}

func TestActorStaticBounds(t *testing.T) {
	base := strings.Split(actorExample, "call = send")[0]
	var sends, awaits, spawns string
	for i := 0; i < 63; i++ {
		spawns += fmt.Sprintf("spawn guest%d\n", i)
	}
	if _, err := Generate([]byte(base + spawns)); err == nil || !strings.Contains(err.Error(), "64 actors") {
		t.Fatal(err)
	}
	for i := 0; i < 33; i++ {
		sends += fmt.Sprintf("s%d = send ada to luna <say><01>\n", i)
		awaits += fmt.Sprintf("await s%d\n", i)
		_, err := Generate([]byte(base + sends + awaits))
		if i == 31 && err != nil {
			t.Fatal(err)
		}
		if i == 32 && (err == nil || !strings.Contains(err.Error(), "32 outstanding")) {
			t.Fatal(err)
		}
	}
}
