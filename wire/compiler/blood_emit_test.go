package compiler

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// These tests check the translation. They do not run the Blood compiler.

func TestBloodProgram(t *testing.T) {
	out, err := CompileBlood([]byte("fari 1\ninput <09><02>\nheard = a <say> $input\nif heard == heard\n  ok = b <echo><01> @heard\nelse\n  ok = b <echo><02> @heard\nend\nexpect heard == heard\nserve / $heard\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(out.Program)
	for _, want := range []string{
		"let given = input.to_vec()",
		"c\"heard\", c\"a\", c\"say\", given,",
		"if v_heard_3.tokens == v_heard_3.tokens {",
		"} else {",
		"let sent_5 = FariRt.send(",
		"let sent_7 = FariRt.send(",
		"v_heard_3.id, mut id_5",
		"c\"expect heard == heard\"",
		"FariRt.serve(session, 10i32, c\"/\", v_heard_3.tokens,",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
	if strings.Count(got, "{") != strings.Count(got, "}") {
		t.Error("unbalanced braces")
	}
	if host := string(out.Host); !strings.Contains(host, "defaults[] = {9, 2};") || !strings.Contains(host, "defaults, 2, 0,") {
		t.Errorf("host lost the default input:\n%s", host)
	}
}

func TestBloodLoopsAndMemory(t *testing.T) {
	out, err := CompileBlood([]byte("fari 1\nmemory sensory\ncodec gorilla\nretain 8\npersist\nend\ncue = a <say><09>\nfor seen chosen in sensory last 8\n  r = a <say> $seen\n  break\nend\nif recalled $cue $cue 1\n  remember $cue $cue 0.5\nend\n"))
	if err != nil {
		t.Fatal(err)
	}
	got := string(out.Program)
	for _, want := range []string{
		"FariRt.gorilla(session, c\"sensory\", 8i32,",
		"for step_8 in 0u64..8u64 {",
		"let v_seen_8 = code(pair_8, 0u64)",
		"let v_chosen_8 = code(pair_8, 16u64)",
		"v_seen_8, v_seen_8.len().to_i32()",
		"break",
		"1.0f64)",
		"0.5f64)",
		"if recalled_",
	} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in\n%s", want, got)
		}
	}
}

func TestBloodRejects(t *testing.T) {
	for _, src := range []string{
		"fari 2\nx = a <say><01>\n",
		"fari 1\nwhen a <say> x\n  reply x\nend\n",
		"fari 4\n",
		"fari 1\n",
	} {
		if out, err := CompileBlood([]byte(src)); err == nil {
			t.Errorf("accepted %q:\n%s", src, out.Program)
		}
	}
}

// Every Fari 1 stream example translates, its C host parses, and every symbol
// the Blood code imports is one the native runtime exports.
func TestBloodExamples(t *testing.T) {
	var runtime strings.Builder
	files, err := filepath.Glob("../cmd/farirt/*.go")
	if err != nil || len(files) == 0 {
		t.Fatal("native runtime sources not found", err)
	}
	for _, name := range files {
		data, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		runtime.Write(data)
	}
	imported := regexp.MustCompile(`= "(Fari\w+)";`)
	cc, ccErr := exec.LookPath("cc")

	examples, err := filepath.Glob("../../examples/*.fari")
	if err != nil {
		t.Fatal(err)
	}
	translated := 0
	for _, name := range examples {
		src, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		c, err := parseSource(src)
		if err != nil || c.version != 1 || c.actorProgram {
			continue
		}
		out, err := CompileBlood(src)
		if err != nil {
			t.Errorf("%s: %v", name, err)
			continue
		}
		translated++
		for _, m := range imported.FindAllStringSubmatch(string(out.Program), -1) {
			if !strings.Contains(runtime.String(), "//export "+m[1]+"\n") {
				t.Errorf("%s is not exported by cmd/farirt", m[1])
			}
		}
		if ccErr != nil {
			continue
		}
		host := filepath.Join(t.TempDir(), "host.c")
		if err := os.WriteFile(host, out.Host, 0600); err != nil {
			t.Fatal(err)
		}
		if msg, err := exec.Command(cc, "-fsyntax-only", "-Wall", "-Werror", host).CombinedOutput(); err != nil {
			t.Errorf("%s: host.c: %v\n%s", name, err, msg)
		}
	}
	if translated == 0 {
		t.Fatal("no Fari 1 stream examples found")
	}
}
