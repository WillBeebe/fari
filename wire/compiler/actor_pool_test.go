package compiler

import (
	"fmt"
	"strings"
	"testing"
)

const pooledProgram = `fari 1
pool stage threads 2
supervisor house restarts 1
spawn caller in stage
spawn worker_a as singer in stage under house
spawn echoes as mirror threads 4
spawn chorus as mirror threads 2 in stage
when singer receives <say> as note
    if note == previous
        reply <refer> "again"
    else
        reply <echo> $note
    end
end
when mirror receives <say> as note
    reply <echo> $note
end
one = send caller to worker_a <say> "low"
two = send caller to echoes <say> "one"
three = send caller to chorus <say> "two"
await one
await two
await three
`

func TestActorPoolLoweringOrder(t *testing.T) {
	out, err := Generate([]byte(pooledProgram))
	if err != nil || !out.Actors {
		t.Fatal(err)
	}
	for _, target := range []struct {
		name string
		code []byte
	}{
		{"Go", out.Go}, {"Rust", out.Rust},
	} {
		src := strings.ToLower(strings.Join(strings.Fields(string(target.code)), ""))
		for _, step := range []string{
			`s.control("pool","stage","",2)`,
			`s.control("supervisor","house","",1)`,
			`s.control("assign","caller","stage",0)`,
			`s.spawn("caller","caller")`,
			`s.control("assign","worker_a","stage",0)`,
			`s.control("watch","worker_a","house",0)`,
			`s.spawn("worker_a","singer")`,
			`s.control("threads","echoes","",4)`,
			`s.spawn("echoes","mirror")`,
			`s.control("assign","chorus","stage",0)`,
			`s.control("threads","chorus","",2)`,
			`s.spawn("chorus","mirror")`,
		} {
			_, remaining, found := strings.Cut(src, step)
			if !found {
				t.Fatalf("%s missing or reordered %s", target.name, step)
			}
			src = remaining
		}
	}
	// Plain actor program without pool or threads emits no pool/assign/threads controls.
	plain := "fari 1\nspawn a\nspawn b\nwhen b receives <say> as n\nreply <echo> $n\nend\nt = send a to b <say><01>\nawait t\n"
	plainOut, err := Generate([]byte(plain))
	if err != nil {
		t.Fatal(err)
	}
	for _, op := range []string{`"pool"`, `"assign"`, `"threads"`} {
		if strings.Contains(string(plainOut.Go), op) || strings.Contains(string(plainOut.Rust), op) {
			t.Fatalf("plain actor program unexpectedly emitted %s", op)
		}
	}
}

func TestActorPoolCompatibilityAndCapacity(t *testing.T) {
	// Legacy stream variable named "pool" stays a stream program.
	stream, err := Generate([]byte("fari 1\npool = a <say><01>\n"))
	if err != nil || stream.Actors {
		t.Fatalf("legacy stream name: %v", err)
	}
	// Ticket names may still use pool, threads, and in in fari 1.
	for _, name := range []string{"pool", "threads", "in"} {
		src := strings.ReplaceAll(pooledProgram, "one", name)
		if _, err := Generate([]byte(src)); err != nil {
			t.Fatalf("ticket %q: %v", name, err)
		}
	}
	// 64 actors sharing a single 2-thread pool stays within both 64-actor and 64-thread bounds.
	var b strings.Builder
	b.WriteString("fari 1\npool tiny threads 2\n")
	for i := range 64 {
		fmt.Fprintf(&b, "spawn w%d as mirror in tiny\n", i)
	}
	b.WriteString("when mirror receives <say> as note\nreply <echo> $note\nend\nt = send w0 to w1 <say><01>\nawait t\n")
	if _, err := Generate([]byte(b.String())); err != nil {
		t.Fatalf("64 actors in 2-thread pool rejected: %v", err)
	}
	// Immutable sensory snapshots and confidence checks are allowed in multithreaded handlers.
	sensory := `fari 1
memory ears
    codec gorilla
    retain 4
    persist
end
spawn caller
spawn echoes as mirror threads 4
when mirror receives <say> as note
    if confident 0.75
        reply <refer> $decision
    else
        reply <which> $observation
    end
end
t = send caller to echoes <say> $decision
await t
`
	if _, err := Generate([]byte(sensory)); err != nil {
		t.Fatalf("multithreaded sensory handler rejected: %v", err)
	}
	// Go library mode continues to reject pooled actor programs.
	if _, err := CompileGoLibrary([]byte(pooledProgram), GoLibraryOptions{Package: "demo"}); err == nil {
		t.Fatal("CompileGoLibrary accepted pooled actor program")
	}
}

func TestActorPoolRejections(t *testing.T) {
	for _, tc := range []struct{ find, replace, want string }{
		{"pool stage threads 2", "pool", "expected pool"},
		{"pool stage threads 2", "pool stage size 2", "expected pool"},
		{"pool stage threads 2", "pool stage threads 0", "1 to 64"},
		{"pool stage threads 2", "pool stage threads 65", "1 to 64"},
		{"pool stage threads 2", "pool stage threads 02", "1 to 64"},
		{"pool stage threads 2", "pool stage threads -1", "1 to 64"},
		{"pool stage threads 2", "pool Bad threads 2", "expected pool"},
		{"pool stage threads 2", "pool stage threads 2\npool stage threads 2", "duplicate thread pool"},
		{"pool stage threads 2", "pool stage threads 2\npool stage threads 4", "duplicate thread pool"},
		{"pool stage threads 2", "pool stage threads 2\npool extra threads 63", "64 worker threads"},
		{"spawn caller in stage", "spawn caller in stage\npool late threads 1", "before spawning"},
		{"supervisor house restarts 1", "supervisor stage restarts 1", "conflicts with thread pool"},
		{"pool stage threads 2", "supervisor stage restarts 1\npool stage threads 2", "conflicts with supervisor"},
		{"spawn echoes as mirror threads 4", "spawn stage as mirror", "conflicts with thread pool"},
		{"spawn caller in stage", "spawn caller in ghost", "unknown thread pool"},
		{"spawn echoes as mirror threads 4", "spawn echoes as mirror threads 0", "1 to 64"},
		{"spawn echoes as mirror threads 4", "spawn echoes as mirror threads 65", "1 to 64"},
		{"spawn echoes as mirror threads 4", "spawn echoes threads 4 as mirror", "expected spawn"},
		{"spawn chorus as mirror threads 2 in stage", "spawn chorus as mirror threads 3 in stage", "exceed pool"},
		{"spawn echoes as mirror threads 4", "spawn echoes as mirror threads 63", "64 worker threads"},
		{"spawn echoes as mirror threads 4", "spawn echoes as mirror threads 2 under house", "cannot be supervised"},
		{"reply <echo> $note\nend\none =", "reply <echo> $previous\nend\none =", "cannot read previous"},
		{"reply <echo> $note\nend\none =", "if note == previous\nreply <echo> $note\nelse\nreply <which>\nend\nend\none =", "cannot read previous"},
	} {
		src := strings.Replace(pooledProgram, tc.find, tc.replace, 1)
		if _, err := Generate([]byte(src)); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q -> %q: got %v, want %q", tc.find, tc.replace, err, tc.want)
		}
	}
	// Handler declared before spawn must still be rejected if used by a multithreaded actor.
	before := `fari 1
when mirror receives <say> as note
    reply <echo> $previous
end
spawn caller
spawn echoes as mirror threads 2
t = send caller to echoes <say><01>
await t
`
	if _, err := Generate([]byte(before)); err == nil || !strings.Contains(err.Error(), "cannot read previous") {
		t.Fatalf("handler-before-spawn: got %v", err)
	}
}

func TestActorPoolFari2Integration(t *testing.T) {
	v2 := `fari 2
pool stage threads 4
pool wide threads 128
supervisor house restarts 2
spawn caller in stage
spawn choir[12] as singer in stage under house
spawn echoes[2] as mirror threads 2 in stage
when singer receives <say> as note
    if index == 0 and note == previous
        reply <refer> "again"
    else
        reply <echo> $note
    end
end
when mirror receives <say> as note
    reply <echo> $note
end
round = send caller to choir <say> "yes"
votes = tally round within 5s
expect quorum votes "yes" 12
pool = send caller to echoes[0] <say> "ok"
threads = await pool
`
	out, err := Generate([]byte(v2))
	if err != nil || !out.Actors {
		t.Fatalf("fari 2 pooled program: %v", err)
	}
	src := strings.Join(strings.Fields(string(out.Go)), "")
	for _, step := range []string{
		`actor.ExecuteV1(`,
		`s.Control("pool","stage","",4)`,
		`s.Control("pool","wide","",128)`,
		`s.Control("supervisor","house","",2)`,
		`s.Control("assign","caller","stage",0)`,
		`s.Spawn("caller","caller")`,
		`s.Control("assign","choir","stage",0)`,
		`s.SpawnPool("choir",12,"singer")`,
		`s.Control("assign","echoes","stage",0)`,
		`s.Control("threads","echoes","",2)`,
		`s.SpawnPool("echoes",2,"mirror")`,
	} {
		_, remaining, found := strings.Cut(src, step)
		if !found {
			t.Fatalf("fari 2 Go missing or reordered %s\n%s", step, out.Go)
		}
		src = remaining
	}

	// Fari 2 rejections: v1 thread limit, actor-pool namespace conflict, previous in compound cond,
	// supervised multithreaded actor pool, unpooled pool*threads overflow, pool inside if, refrain+pool.
	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{
			name: "exceeds v1 pool size",
			src:  "fari 2\npool big threads 16385\nspawn a\nspawn b\nwhen b receives <say> as n\nreply <echo> $n\nend\nt = send a to b <say> \"x\"\nawait t\n",
			want: "1 to 16384",
		},
		{
			name: "actor pool collides with thread pool",
			src:  "fari 2\npool stage threads 2\nspawn caller\nspawn stage[4] as singer\nwhen singer receives <say> as n\nreply <echo> $n\nend\nt = send caller to stage[0] <say> \"x\"\nawait t\n",
			want: "conflicts with thread pool",
		},
		{
			name: "previous in fari 2 compound handler condition",
			src:  "fari 2\nspawn caller\nspawn echoes[2] as mirror threads 2\nwhen mirror receives <say> as note\nif index == 0 and note == previous\nreply <refer> \"again\"\nelse\nreply <echo> $note\nend\nend\nt = send caller to echoes[0] <say> \"x\"\nawait t\n",
			want: "cannot read previous",
		},
		{
			name: "supervised multithreaded actor pool",
			src:  "fari 2\nsupervisor house restarts 1\nspawn caller\nspawn echoes[2] as mirror threads 2 under house\nwhen mirror receives <say> as n\nreply <echo> $n\nend\nt = send caller to echoes[0] <say> \"x\"\nawait t\n",
			want: "cannot be supervised",
		},
		{
			name: "unpooled actor pool thread product overflow",
			src:  "fari 2\nspawn caller\nspawn echoes[8193] as mirror threads 2\nwhen mirror receives <say> as n\nreply <echo> $n\nend\nt = send caller to echoes[0] <say> \"x\"\nawait t\n",
			want: "16384 worker threads",
		},
		{
			name: "pool inside if branch",
			src:  "fari 2\nspawn caller\nspawn b\nwhen b receives <say> as n\nreply <echo> $n\nend\nt = send caller to b <say> \"x\"\nr = await t\nif r == \"x\"\npool late threads 1\nend\n",
			want: "before spawning",
		},
		{
			name: "refrain before pool",
			src:  "fari 2\nrefrain id(x)\nreturn x\nend\npool stage threads 2\nspawn a\nspawn b\nwhen b receives <say> as n\nreply <echo> $n\nend\nt = send a to b <say> \"x\"\nawait t\n",
			want: "refrain declarations are not yet supported in actor programs",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Generate([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("got %v, want %q", err, tc.want)
			}
		})
	}
}
