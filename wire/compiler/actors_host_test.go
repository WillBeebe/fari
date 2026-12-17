package compiler

import (
	"bytes"
	"go/format"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/actor"
)

const hostRoundProgram = `fari 2
spawn conductor
spawn voices[3] as voice
spawn judge
spawn echoer

when voice receives <say> host
when judge receives <teach> host
when echoer receives <say> as msg
    reply <echo> $msg
end

round = send conductor to voices <say> "question"
marks = tally round within 2s
seen  = replied round
total = members round
expect seen >= 1 and total == 3

verdict = send conductor to judge <teach> "score"
res = await verdict

chk = send conductor to echoer <say> $res
got = await chk
expect got == res
`

func assertGofmtCanonical(t *testing.T, label string, src []byte) {
	t.Helper()
	formatted, err := format.Source(src)
	if err != nil {
		t.Fatalf("%s: format.Source failed: %v\n%s", label, err, src)
	}
	if !bytes.Equal(src, formatted) {
		t.Fatalf("%s: generated Go is not gofmt-canonical", label)
	}
}

func TestActorHostRolesLoweringAndGofmtParity(t *testing.T) {
	files, err := Generate([]byte(hostRoundProgram))
	if err != nil {
		t.Fatalf("Generate(hostRoundProgram): %v", err)
	}
	if !files.Actors {
		t.Fatal("expected Actors=true")
	}
	assertGofmtCanonical(t, "hostRoundProgram", files.Go)

	goSrc := string(files.Go)
	for _, want := range []string{
		`var hostHandlers actor.HostHandlers`,
		`runWithHosts(hostHandlers)`,
		`func runWithHosts(hosts actor.HostHandlers) error`,
		`actor.ExecuteV1WithHosts(`,
		`s.Control("host", "voice", "say", 0)`,
		`s.Control("host", "judge", "teach", 0)`,
		`s.SpawnPool("voices", 3, "voice")`,
		`s.Spawn("judge", "judge")`,
	} {
		if !strings.Contains(goSrc, want) {
			t.Errorf("generated Go missing %q", want)
		}
	}
	if !strings.Contains(string(files.Rust), "compile_error!") {
		t.Fatalf("expected Rust placeholder compile_error!, got:\n%s", files.Rust)
	}

	// Non-host Fari 2 actor program keeps ExecuteV1 unchanged without hostHandlers/runWithHosts.
	plainV2 := `fari 2
spawn a
spawn b
when b receives <say> as msg
    reply <echo> $msg
end
t = send a to b <say> "hi"
await t
`
	plainOut, err := Generate([]byte(plainV2))
	if err != nil {
		t.Fatal(err)
	}
	assertGofmtCanonical(t, "plainV2", plainOut.Go)
	plainGo := string(plainOut.Go)
	if !strings.Contains(plainGo, "actor.ExecuteV1(") {
		t.Fatalf("plain v2 actor missing actor.ExecuteV1")
	}
	for _, forbidden := range []string{"hostHandlers", "runWithHosts", "ExecuteV1WithHosts", `Control("host"`} {
		if strings.Contains(plainGo, forbidden) {
			t.Fatalf("plain v2 actor unexpectedly emitted %q", forbidden)
		}
	}
}

func TestActorHostRolesContextualAndErrors(t *testing.T) {
	// Contextual "host": usable as actor name and ticket name.
	contextual := `fari 2
spawn host as voice
spawn caller
when voice receives <say> host
host = send caller to host <say> "hi"
await host
`
	if _, err := Generate([]byte(contextual)); err != nil {
		t.Fatalf("contextual host failed: %v", err)
	}

	// fari 1 and fari 3 reject host-answered roles.
	f1 := `fari 1
spawn a
spawn b as voice
when voice receives <say> host
t = send a to b <say> "hi"
await t
`
	if _, err := Generate([]byte(f1)); err == nil || !strings.Contains(err.Error(), "expected when") {
		t.Fatalf("fari 1 host role got %v", err)
	}
	f3 := strings.Replace(f1, "fari 1", "fari 3", 1)
	if _, err := Generate([]byte(f3)); err == nil || !strings.Contains(err.Error(), "require fari 2") {
		t.Fatalf("fari 3 host role got %v", err)
	}
	f3Ctx := "fari 3\nspawn a\nspawn host\nwhen host receives <say> as m\nreply <echo> <63>\nend\nhost = send a to host <say> <16>\nawait host\n"
	if _, err := Generate([]byte(f3Ctx)); err != nil {
		t.Fatalf("fari 3 contextual host failed: %v", err)
	}
	// Browser/native player fails closed on host-answered roles without panicking.
	if _, err := Play([]byte(hostRoundProgram), ""); err == nil || !strings.Contains(err.Error(), "native Fari run") {
		t.Fatalf("Play(hostRoundProgram) got %v, want native Fari run error", err)
	}

	for _, tc := range []struct {
		name string
		src  string
		want string
	}{
		{
			name: "invalid_kind_echo",
			src:  "fari 2\nspawn a\nspawn b as voice\nwhen voice receives <echo> host\nt = send a to b <say> \"hi\"\nawait t\n",
			want: "expected when ROLE receives <say> or <teach> as NAME",
		},
		{
			name: "host_plus_as_name",
			src:  "fari 2\nspawn a\nspawn b as voice\nwhen voice receives <say> host as x\nt = send a to b <say> \"hi\"\nawait t\n",
			want: "expected when ROLE receives <say> or <teach> as NAME",
		},
		{
			name: "reserved_role",
			src:  "fari 2\nspawn a\nspawn b\nwhen index receives <say> host\nt = send a to b <say> \"hi\"\nawait t\n",
			want: "reserved role name",
		},
		{
			name: "block_body_rejected",
			src:  "fari 2\nspawn a\nspawn b as voice\nwhen voice receives <say> host\nreply <echo> \"x\"\nend\nt = send a to b <say> \"hi\"\nawait t\n",
			want: "expected spawn",
		},
		{
			name: "duplicate_host_host",
			src:  "fari 2\nspawn a\nspawn b as voice\nwhen voice receives <say> host\nwhen voice receives <say> host\nt = send a to b <say> \"hi\"\nawait t\n",
			want: "duplicate handler for voice/say",
		},
		{
			name: "duplicate_scripted_then_host",
			src:  "fari 2\nspawn a\nspawn b as voice\nwhen voice receives <say> as m\nreply <echo> $m\nend\nwhen voice receives <say> host\nt = send a to b <say> \"hi\"\nawait t\n",
			want: "duplicate handler for voice/say",
		},
		{
			name: "duplicate_host_then_scripted",
			src:  "fari 2\nspawn a\nspawn b as voice\nwhen voice receives <say> host\nwhen voice receives <say> as m\nreply <echo> $m\nend\nt = send a to b <say> \"hi\"\nawait t\n",
			want: "duplicate handler for voice/say",
		},
		{
			name: "missing_handler_preserved",
			src:  "fari 2\nspawn a\nspawn b as voice\nwhen voice receives <say> host\nt = send a to b <teach> \"hi\"\nawait t\n",
			want: "no teach handler for b",
		},
		{
			name: "when_after_send",
			src:  "fari 2\nspawn a\nspawn b as voice\nwhen voice receives <say> host\nt = send a to b <say> \"hi\"\nwhen voice receives <teach> host\nawait t\n",
			want: "define handlers before sending",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := Generate([]byte(tc.src)); err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("%s: got %v, want %q", tc.name, err, tc.want)
			}
		})
	}
}

func TestActorHostGeneratedEndToEndExecution(t *testing.T) {
	files, err := Generate([]byte(hostRoundProgram))
	if err != nil {
		t.Fatalf("Generate: %v", err)
	}

	wireDir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	mainPath := filepath.Join(dir, "main.go")
	if err := os.WriteFile(mainPath, files.Go, 0600); err != nil {
		t.Fatal(err)
	}

	cmdEnv := append(os.Environ(), "GOWORK=off", "GOPROXY=off")

	// 1. Standalone binary without hostHandlers fails closed before sending.
	failBin := filepath.Join(dir, "failbin")
	buildFail := exec.Command("go", "build", "-mod=readonly", "-o", failBin, mainPath)
	buildFail.Dir = wireDir
	buildFail.Env = cmdEnv
	if out, err := buildFail.CombinedOutput(); err != nil {
		t.Fatalf("build standalone binary failed: %v\n%s", err, out)
	}
	out, err := exec.Command(failBin, "-json").CombinedOutput()
	if err == nil {
		t.Fatalf("expected fail-closed exit when hostHandlers is unset; output:\n%s", out)
	}
	if !strings.Contains(string(out), "missing host handler") {
		t.Fatalf("unexpected error output:\n%s", out)
	}

	// 2. Companion host wiring file executes the full Fari 2 actor program cleanly.
	hostWiring := `package main

import (
	"context"
	"github.com/WillBeebe/fari/wire/actor"
)

func init() {
	hostHandlers = actor.HostHandlers{
		"voice/say": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			if err := ctx.Err(); err != nil {
				return actor.Reply{}, err
			}
			return actor.Reply{Kind: "echo", Tokens: append([]uint16{}, in.Tokens...), Line: 1}, nil
		},
		"judge/teach": func(ctx context.Context, in actor.Incoming) (actor.Reply, error) {
			if err := ctx.Err(); err != nil {
				return actor.Reply{}, err
			}
			// "ok" in high/low nibbles: 'o'=0x6f, 'k'=0x6b.
			return actor.Reply{Kind: "refer", Tokens: []uint16{6, 15, 6, 11}, Line: 2}, nil
		},
	}
}
`
	hostsPath := filepath.Join(dir, "hosts.go")
	if err := os.WriteFile(hostsPath, []byte(hostWiring), 0600); err != nil {
		t.Fatal(err)
	}
	okBin := filepath.Join(dir, "okbin")
	buildOK := exec.Command("go", "build", "-mod=readonly", "-o", okBin, mainPath, hostsPath)
	buildOK.Dir = wireDir
	buildOK.Env = cmdEnv
	if out, err := buildOK.CombinedOutput(); err != nil {
		t.Fatalf("build host-wired binary failed: %v\n%s", err, out)
	}

	okCmd := exec.Command(okBin, "-json")
	var stdout, stderr bytes.Buffer
	okCmd.Stdout = &stdout
	okCmd.Stderr = &stderr
	if err := okCmd.Run(); err != nil {
		t.Fatalf("host-wired binary failed: %v\nstderr:\n%s", err, stderr.String())
	}

	results, err := actor.DecodeResultsV1(stdout.Bytes())
	if err != nil {
		t.Fatalf("DecodeResultsV1: %v\n%s", err, stdout.String())
	}
	if len(results) != 5 {
		t.Fatalf("got %d trace results, want 5 (3 voices + 1 judge + 1 echoer)", len(results))
	}
}
