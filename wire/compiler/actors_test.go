package compiler

import (
	"crypto/sha256"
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
	if files.Source != actorExample || files.SourceSHA256 != fmt.Sprintf("%x", sha256.Sum256([]byte(actorExample))) {
		t.Fatal("missing or incorrect source metadata")
	}
	for _, pair := range [][2]string{
		{"s.SetSource(", "s.set_source("},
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

const pooledPlanExample = `fari 2
spawn conductor
spawn choir[10000] as singer

when singer receives <say> as note
    if index < 6667
        reply <echo> $note
    else
        reply <refer> "rest"
    end
end

round = send conductor to choir <say> "la"
yes   = await round count "la" within 10s
seen  = replied round
total = members round
expect seen >= yes and total == 10000
expect yes >= 6667

solo  = send conductor to choir[7] <say> "la"
heard = await solo
`

func TestActorPoolLoweringAnd10000Compile(t *testing.T) {
	files, err := Generate([]byte(pooledPlanExample))
	if err != nil {
		t.Fatalf("pooled plan example failed to compile: %v", err)
	}
	if !files.Actors {
		t.Fatal("expected Actors=true")
	}
	goSrc := string(files.Go)
	for _, want := range []string{
		"// Code generated by faric from Fari source 2. DO NOT EDIT.",
		"actor.ExecuteV1(",
		`s.SpawnPool("choir", 10000, "singer")`,
		`s.SendGroup("conductor", "choir", "round", "say"`,
		`s.AwaitGroupCount("round",`,
		`time.Duration(10000000000)`,
		`s.Replied("round")`,
		`s.Members("round")`,
		`s.Send("conductor", "choir[7]", "solo", "say"`,
		`m.Index`,
	} {
		if !strings.Contains(goSrc, want) {
			t.Errorf("generated Go missing %q", want)
		}
	}
	if !strings.Contains(string(files.Rust), "compile_error!") {
		t.Errorf("expected Rust placeholder compile_error! for fari 2 actor program")
	}

	// Default role (omit "as ROLE"), $index reply, inline replied/members, all/any, if/else, rest, fail.
	extra := `fari 2
spawn conductor
spawn choir[4]
when choir receives <say> as note
    if index == 0
        reply <refer> $index
    else
        reply <echo> $note
    end
end
r1 = send conductor to choir <say> "hi"
w1 = await r1 any within 500ms
if not empty w1 and replied r1 == 1 and members r1 == 4
    r2 = send conductor to choir[1] <say> "ok"
    await r2
else
    rest
end
peer = send choir[0] to choir[2] <say> "ping"
await peer
`
	if _, err := Generate([]byte(extra)); err != nil {
		t.Fatalf("extra pool forms failed: %v", err)
	}

	// Exact V1 actor and ticket bounds: 16,384 actors ok, 16,385 rejected; 65,536 tickets ok, 65,537 rejected.
	maxActors := `fari 2
spawn conductor
spawn choir[16383] as singer
when singer receives <say> as n
    reply <echo> $n
end
r = send conductor to choir <say><01>
await r all
`
	if _, err := Generate([]byte(maxActors)); err != nil {
		t.Fatalf("16384 actors rejected: %v", err)
	}
	overActors := strings.Replace(maxActors, "16383", "16384", 1)
	if _, err := Generate([]byte(overActors)); err == nil || !strings.Contains(err.Error(), "16384") {
		t.Fatalf("16385 actors: got %v", err)
	}

	// 4 rounds x 16,383 = 65,532 tickets + 4 singletons = 65,536 ok; 5th singleton = 65,537 rejected.
	var b strings.Builder
	b.WriteString("fari 2\nspawn conductor\nspawn choir[16383] as singer\nwhen singer receives <say> as n\nreply <echo> $n\nend\n")
	for i := range 4 {
		fmt.Fprintf(&b, "g%d = send conductor to choir <say><01>\nawait g%d all\n", i, i)
	}
	for i := range 4 {
		fmt.Fprintf(&b, "s%d = send conductor to choir[%d] <say><01>\nawait s%d\n", i, i, i)
	}
	if _, err := Generate([]byte(b.String())); err != nil {
		t.Fatalf("65536 tickets rejected: %v", err)
	}
	b.WriteString("s4 = send conductor to choir[4] <say><01>\nawait s4\n")
	if _, err := Generate([]byte(b.String())); err == nil || !strings.Contains(err.Error(), "65536") {
		t.Fatalf("65537 tickets: got %v", err)
	}

	// Fari 2 handler depth > 6 (e.g. 8 nested ifs) and V1 literal bytes > 128 succeed.
	var deep strings.Builder
	deep.WriteString("fari 2\nspawn a\nspawn b\nwhen b receives <say> as n\n")
	for i := range 8 {
		fmt.Fprintf(&deep, "if index == %d\nreply <echo> %d\nelse\n", i, i)
	}
	deep.WriteString("reply <echo> $n\n")
	for range 8 {
		deep.WriteString("end\n")
	}
	fmt.Fprintf(&deep, "end\nx = send a to b <say> %q\nawait x\n", strings.Repeat("k", 200))
	if _, err := Generate([]byte(deep.String())); err != nil {
		t.Fatalf("fari 2 deep handler / 200-byte literal failed: %v", err)
	}
}

func TestActorPoolErrors(t *testing.T) {
	base := `fari 2
spawn conductor
spawn choir[10] as singer
when singer receives <say> as note
    if index < 5
        reply <echo> $note
    else
        reply <refer> "rest"
    end
end
when conductor receives <say> as note
    reply <echo> $note
end
round = send conductor to choir <say> "la"
yes = await round count "la" within 10s
seen = replied round
total = members round
solo = send conductor to choir[7] <say> "la"
heard = await solo
`
	for _, tc := range []struct{ find, replace, want string }{
		// fari 1 rejects pool forms.
		{"fari 2", "fari 1", "fari 2"},
		// Pool spawn bounds & naming.
		{"choir[10]", "choir[0]", "between 1 and"},
		{"choir[10]", "choir[16385]", "between 1 and"},
		{"choir[10]", "choir[01]", "expected spawn"},
		{"choir[10]", "choir[-1]", "expected spawn"},
		{"choir[10]", strings.Repeat("p", 62) + "[10]", "64 bytes"},
		{"spawn choir[10] as singer", "spawn index[2] as singer", "reserved"},
		{"spawn choir[10] as singer", "spawn choir[10] as index", "reserved"},
		{"spawn choir[10] as singer", "spawn choir[10] as singer\nspawn choir[2] as singer", "duplicate actor"},
		{"spawn conductor", "supervisor choir restarts 1\nspawn conductor", "conflicts with supervisor"},
		{"spawn choir[10] as singer", "spawn choir[10] as singer under ghost", "unknown supervisor"},
		{"yes = await round", "spawn late[2] as singer\nyes = await round", "before sending"},
		// Indexed member refs.
		{"choir[7]", "choir[10]", "out of range"},
		{"choir[7]", "choir[-1]", "invalid actor reference"},
		{"choir[7]", "choir[01]", "invalid actor reference"},
		{"choir[7]", "conductor[0]", "singleton"},
		{"choir[7]", "ghost[0]", "unknown pool"},
		// index keyword scoping.
		{"as note", "as index", "expected when"},
		{"seen = replied round", "seen = index", "only valid inside a when handler"},
		{"\"la\"", "$index", "only valid inside a when handler"},
		{"round = send conductor", "index = send conductor", "reserved ticket"},
		// Group send errors.
		{"send conductor to choir <say>", "send choir to conductor <say>", "cannot send from pool"},
		{"send conductor to choir <say>", "send choir[0] to choir <say>", "distinct spawned"},
		{"send conductor to choir[7]", "send choir[7] to choir[7]", "distinct spawned"},
		{"send conductor to choir <say>", "send conductor to choir <teach>", "no teach handler"},
		{"send conductor to choir <say> \"la\"", "send conductor to choir <say> \"\"", "empty request"},
		{"round = send conductor", strings.Repeat("t", 62) + " = send conductor", "64 bytes"},
		{"send conductor to choir[7] <say> \"la\"", "send conductor to choir[7] <teach> \"la\"", "no teach handler"},
		{"solo = send conductor to choir[7] <say> \"la\"", "round = send conductor to choir <say> \"la\"", "duplicate or reserved ticket"},
		// Group await & within errors.
		{"await round count \"la\" within 10s", "await round", "requires await mode"},
		{"await round count \"la\" within 10s", "await round median", "all, any or count"},
		{"await round count \"la\" within 10s", "await round all within 0s", "positive"},
		{"await round count \"la\" within 10s", "await round all within 5x", "duration"},
		{"await round count \"la\" within 10s", "await round all within 05s", "duration"},
		{"await round count \"la\" within 10s", "await round all within -1s", "duration"},
		{"await round count \"la\" within 10s", "await round all within 999999999999d", "overflows"},
		{"await round count \"la\" within 10s", "await round all extra", "within"},
		{"yes = await round count \"la\" within 10s", "index = await round count \"la\" within 10s", "reserved reply name"},
		{"yes = await round count \"la\" within 10s", "round = await round count \"la\" within 10s", "duplicate or reserved reply name"},
		{"yes = await round count \"la\" within 10s", "yes = await round count \"la\" within 10s\nawait round all", "unknown or consumed"},
		{"yes = await round count \"la\" within 10s\nseen = replied round\ntotal = members round", "", "missing await for round"},
		{"await solo", "await solo all", "singleton"},
		{"await solo", "await solo within 1s", "singleton"},
		{"heard = await solo", "heard = await solo\nawait solo", "unknown or consumed"},
		{"heard = await solo", "heard = await missing", "unknown or consumed"},
		{"heard = await solo", "", "missing await"},
		// replied / members errors.
		{"seen = replied round", "seen = replied missing", "unknown ticket"},
		{"total = members round", "total = members missing", "unknown ticket"},
		{"heard = await solo", "heard = await solo\nbad = replied solo", "group ticket"},
		{"heard = await solo", "heard = await solo\nbad = members solo", "group ticket"},
		{"yes = await round count \"la\" within 10s", "early = replied round\nyes = await round count \"la\" within 10s", "awaited before"},
		{"yes = await round count \"la\" within 10s", "early = members round\nyes = await round count \"la\" within 10s", "awaited before"},
		// Branch ticket invariant & kind check.
		{"heard = await solo", "if yes >= 1\n  inb = send conductor to choir[1] <say> \"x\"\nend\nheard = await solo", "before leaving branch"},
		{"heard = await solo", "if yes >= 1\n  await solo\nend", "only one branch"},
		{"heard = await solo", "if yes >= 1\n  await solo\nelse\n  rest\nend", "same outer tickets"},
		{"if index < 5", "if index == \"la\"", "cannot compare"},
		// Bind reuse ownership (including through pure local alias).
		{"solo = send conductor to choir[7] <say> \"la\"", "solo = send choir[1] to choir[7] <say> $yes", "awaited by"},
		{"solo = send conductor to choir[7] <say> \"la\"", "alias = yes\nsolo = send choir[1] to choir[7] <say> $alias", "awaited by"},
	} {
		src := strings.Replace(base, tc.find, tc.replace, 1)
		if src == base {
			t.Fatalf("no-op replacement for %q", tc.find)
		}
		if _, err := Generate([]byte(src)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q -> %q: got %v, want substring %q", tc.find, tc.replace, err, tc.want)
		}
	}

	// fari 1 also rejects indexed member refs and group await explicitly.
	for _, snippet := range []string{
		"fari 1\nspawn a\nspawn b\nwhen b receives <say> as n\nif index == n\nreply <echo> $n\nelse\nreply <echo> $n\nend\nend\nx = send a to b <say><01>\nawait x\n",
		"fari 1\nspawn a\nspawn b\nwhen b receives <say> as n\nreply <echo> $n\nend\nx = send a to b[0] <say><01>\nawait x\n",
		"fari 1\nspawn a\nspawn b\nwhen b receives <say> as n\nreply <echo> $n\nend\nx = send a to b <say><01>\nawait x all\n",
	} {
		if _, err := Generate([]byte(snippet)); err == nil {
			t.Errorf("fari 1 accepted pool feature:\n%s", snippet)
		}
	}

	// Mailbox depth (512) combining group send + singleton send to choir[0].
	var mb strings.Builder
	mb.WriteString("fari 2\nspawn conductor\nspawn choir[2] as singer\nwhen singer receives <say> as n\nreply <echo> $n\nend\n")
	for i := range 512 {
		fmt.Fprintf(&mb, "s%d = send conductor to choir[0] <say><01>\n", i)
	}
	mb.WriteString("g = send conductor to choir <say><01>\nawait g all\n")
	for i := range 512 {
		fmt.Fprintf(&mb, "await s%d\n", i)
	}
	if _, err := Generate([]byte(mb.String())); err == nil || !strings.Contains(err.Error(), "512 outstanding") {
		t.Fatalf("expected 512 mailbox depth rejection, got %v", err)
	}
}

func TestActor64GlyphAdmission(t *testing.T) {
	const source = `fari 3
spawn caller
spawn relay
when relay receives <say> as note
    if note == <62>
        reply <echo> <63>
    else
        reply <which>
    end
end
ping = send caller to relay <say> <61>
answer = await ping
expect answer == <60>
`
	files, err := Generate([]byte(source))
	if err != nil || files.SourceVersion != 3 || !strings.Contains(string(files.Go), "actor.Execute64(") || files.RustUnsupported != "Fari 3 actor programs" {
		t.Fatalf("Fari 3 actor lowering failed: %v", err)
	}
	for _, glyph := range []string{"<60>", "<61>", "<62>", "<63>"} {
		if _, err := Generate([]byte(strings.Replace(source, glyph, "<64>", 1))); err == nil {
			t.Errorf("accepted <64> instead of %s", glyph)
		}
	}
	if _, err := Generate([]byte(strings.Replace(source, "fari 3", "fari 2", 1))); err == nil {
		t.Fatal("accepted extended symbols in Fari 2")
	}
}
