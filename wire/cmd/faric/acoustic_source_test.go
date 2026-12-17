package main

import (
	"bytes"
	"crypto/sha256"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/WillBeebe/fari/wire/score"
)

func TestAcousticSourceExamples(t *testing.T) {
	// Walk the actual collection. Includes programs requiring a memory store
	// and multi-decision programs that have no unique entry point.
	dir := t.TempDir()
	n := 0
	seen := map[[32]byte]string{}
	err := filepath.WalkDir("../../../examples", func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if filepath.Ext(path) != ".fari" || d.IsDir() {
			return nil
		}
		original, err := os.ReadFile(path)
		if err != nil {
			return err
		}
		wav := filepath.Join(dir, "source.wav")
		if err := command([]string{"check", "-wav", wav, path}); err != nil {
			return err
		}
		data, err := os.ReadFile(wav)
		if err != nil {
			return err
		}
		if len(data) <= 44 {
			t.Fatalf("empty score for %s", path)
		}
		src, events, err := score.ReadPerformance(bytes.NewReader(data))
		if err != nil || !bytes.Equal(src, original) || len(events) != 0 {
			t.Fatalf("failed to recover %s: %v", path, err)
		}
		sum := sha256.Sum256(data[44:])
		if prev, ok := seen[sum]; ok && prev != string(src) {
			t.Fatalf("distinct programs share PCM for %s", path)
		}
		seen[sum] = string(src)
		if err := os.Remove(wav); err != nil {
			return err
		}
		n++
		return nil
	})
	if err != nil || n == 0 {
		t.Fatalf("example %d: %v", n, err)
	}
	t.Logf("%d Fari sources round-tripped, %d distinct PCM scores", n, len(seen))
}

func TestGoPackageFromAcousticSource(t *testing.T) {
	dir := t.TempDir()
	source := "../../../examples/fari2/decisions.fari"
	original, err := os.ReadFile(source)
	if err != nil {
		t.Fatal(err)
	}
	wav := filepath.Join(dir, "checked.wav")
	a, b := filepath.Join(dir, "direct.go"), filepath.Join(dir, "from_audio.go")
	decoded := filepath.Join(dir, "decoded.fari")
	for _, args := range [][]string{
		{"go", "-package", "policy", "-wav", wav, "-o", a, source},
		{"go", "-package", "policy", "-o", b, wav},
		{"check", "-o", decoded, wav},
	} {
		if err := command(args); err != nil {
			t.Fatal(args, err)
		}
	}
	read := func(p string) []byte {
		t.Helper()
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	if !bytes.Equal(read(a), read(b)) || !bytes.Equal(read(decoded), original) {
		t.Fatal("source or generated output changed")
	}
	if !bytes.Contains(read(b), []byte("SourceSHA256() string")) {
		t.Fatal("missing compiled source identity")
	}
	if err := command([]string{"check", "-wav", wav, source}); !errors.Is(err, os.ErrExist) {
		t.Fatalf("overwrite: %v", err)
	}
	for _, name := range []string{a, "bad.txt"} {
		sidecar := filepath.Join(dir, "orphan.wav")
		if err := command([]string{"go", "-package", "policy", "-wav", sidecar, "-o", name, source}); err == nil {
			t.Fatal("unexpected success")
		}
		if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
			t.Fatal("left an orphaned WAV")
		}
	}
}

func TestAcousticSourceStillRequiresTypeChecking(t *testing.T) {
	wav := filepath.Join(t.TempDir(), "invalid.wav")
	if _, err := writeSourceAudio(wav, []byte("fari 2\nx = a <say><99>")); err != nil {
		t.Fatal(err)
	}
	if err := command([]string{"check", wav}); err == nil || !strings.Contains(err.Error(), "line 2") {
		t.Fatal(err)
	}
}

func TestArtifactsWithSourcePrivate(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX permissions")
	}
	dir := t.TempDir()
	src := "../../../examples/fari3/answer.fari"
	goFile, rustFile := filepath.Join(dir, "main.go"), filepath.Join(dir, "main.rs")
	wav, exe := filepath.Join(dir, "source.wav"), filepath.Join(dir, "demo")
	for _, args := range [][]string{
		{"go", "-o", goFile, src}, {"rust", "-o", rustFile, src}, {"check", "-wav", wav, src},
	} {
		if err := command(args); err != nil {
			t.Fatal(err)
		}
	}
	if err := publish(goFile, rustFile, exe); err != nil {
		t.Fatal(err)
	}
	for _, path := range []string{goFile, rustFile, wav, exe, exe + "-rust"} {
		info, err := os.Stat(path)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm()&0077 != 0 {
			t.Errorf("%s: %v", path, info.Mode())
		}
	}
	if err := os.Remove(exe); err != nil {
		t.Fatal(err)
	}
	if err := publish(goFile, rustFile, exe); !errors.Is(err, os.ErrExist) {
		t.Fatalf("twin conflict: %v", err)
	}
	if _, err := os.Stat(exe); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("partial build after twin conflict")
	}
	if _, err := os.Stat(exe + "-rust"); err != nil {
		t.Fatal("existing twin removed")
	}
}
