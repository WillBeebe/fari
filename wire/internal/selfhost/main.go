// Command selfhost rebuilds the compiler's Fari policies. Keep this driver
// independent of the compiler so -seed can recover a missing generated file.
//
//go:generate go -C ../.. run ./internal/selfhost -write
package main

import (
	"bytes"
	"encoding/json"
	"flag"
	"fmt"
	"io/fs"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
)

type policy struct {
	source, output, pkg string
}

func policies() ([]policy, error) {
	// These two libraries predate the internal/<name>policy convention.
	list := []policy{
		{"grammar/stream_policy.fari", "grammar/stream_policy_gen.go", "grammar"},
		{"../examples/fari2/hedge_policy.fari", "hedge/policy_gen.go", "hedge"},
	}
	err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
		if err != nil || !d.IsDir() {
			return err
		}
		if d.Name() == "testdata" || d.Name() == "vendor" {
			return filepath.SkipDir
		}
		if filepath.Base(filepath.Dir(path)) == "internal" && strings.HasSuffix(d.Name(), "policy") {
			source := filepath.Join(path, "policy.fari")
			if path == filepath.FromSlash("cmd/media-eval/internal/evalpolicy") {
				// The recorded evaluation builds the published example itself.
				source = "../examples/fari5/timing.fari"
			}
			actor := filepath.Join(path, "actor.fari")
			if _, err := os.Stat(actor); err == nil {
				if _, err := os.Stat(source); !os.IsNotExist(err) {
					return fmt.Errorf("%s: expected only one of policy.fari or actor.fari", path)
				}
				source = actor
			} else if !os.IsNotExist(err) {
				return err
			}
			list = append(list, policy{source, filepath.Join(path, "policy_gen.go"), d.Name()})
			return filepath.SkipDir
		}
		return nil
	})
	return list, err
}

func main() {
	seed := flag.String("seed", "", "existing faric executable for the first pass")
	write := flag.Bool("write", false, "replace stale files after verifying the second pass")
	flag.Parse()
	if err := run(*seed, *write); err != nil {
		log.Fatal(err)
	}
}

func build(dir, stage, overlay string) (string, error) {
	path := filepath.Join(dir, stage)
	args := []string{"build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", path}
	if overlay != "" {
		args = append(args, "-overlay", overlay)
	}
	cmd := exec.Command("go", append(args, "./cmd/faric")...)
	cmd.Stderr = os.Stderr
	return path, cmd.Run()
}

func (p policy) async() bool { return filepath.Base(p.source) == "actor.fari" }

func (p policy) app() bool {
	data, err := os.ReadFile(p.source)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		trimmed := strings.TrimSpace(line)
		if trimmed == "" || strings.HasPrefix(trimmed, "#") || strings.HasPrefix(trimmed, "fari ") {
			continue
		}
		return strings.HasPrefix(trimmed, "export application ")
	}
	return false
}

func (p policy) emit(faric string) ([]byte, error) {
	if p.app() {
		cmd := exec.Command(faric, "app", "-experimental-app", "-profile", "go", "-target", "go_lib", "-package", p.pkg, p.source)
		cmd.Stderr = os.Stderr
		return cmd.Output()
	}
	args := []string{"go", "-package", p.pkg}
	if p.async() {
		args = append(args, "-async")
	}
	cmd := exec.Command(faric, append(args, p.source)...)
	cmd.Stderr = os.Stderr
	return cmd.Output()
}

func emitPolicies(list []policy, compiler string) ([][]byte, error) {
	outputs := make([][]byte, len(list))
	if len(list) == 0 {
		return outputs, nil
	}
	errs := make([]error, len(list))
	workers := min(len(list), max(runtime.GOMAXPROCS(0), 1))
	var next atomic.Int64
	var wg sync.WaitGroup
	wg.Add(workers)
	for range workers {
		go func() {
			defer wg.Done()
			for {
				idx := int(next.Add(1) - 1)
				if idx >= len(list) {
					return
				}
				outputs[idx], errs[idx] = list[idx].emit(compiler)
			}
		}()
	}
	wg.Wait()
	for i, err := range errs {
		if err != nil {
			return nil, fmt.Errorf("%s: %w", list[i].source, err)
		}
	}
	return outputs, nil
}

func run(seed string, write bool) error {
	list, err := policies()
	if err != nil {
		return err
	}
	dir, err := os.MkdirTemp("", "fari-selfhost-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(dir)
	if seed == "" {
		seed, err = build(dir, "seed", "")
		if err != nil {
			return err
		}
	}

	// Stage all outputs outside the checkout. An overlay lets Go compile
	// the new compiler even when the working tree still has old policies.
	generated, err := emitPolicies(list, seed)
	if err != nil {
		return err
	}
	replace := map[string]string{}
	for i, p := range list {
		name := filepath.Join(dir, fmt.Sprintf("%d.go", i))
		if err := os.WriteFile(name, generated[i], 0600); err != nil {
			return err
		}
		replace[p.output] = name
	}
	overlay, err := json.Marshal(map[string]map[string]string{"Replace": replace})
	if err != nil {
		return err
	}
	path := filepath.Join(dir, "overlay.json")
	if err := os.WriteFile(path, overlay, 0600); err != nil {
		return err
	}
	rebuilt, err := build(dir, "rebuilt", path)
	if err != nil {
		return err
	}
	reproduced, err := emitPolicies(list, rebuilt)
	if err != nil {
		return fmt.Errorf("rebuilt compiler: %w", err)
	}
	var changed []policy
	var changedData [][]byte
	for i, p := range list {
		data := reproduced[i]
		if !bytes.Equal(data, generated[i]) {
			return fmt.Errorf("%s changed between compiler generations", p.output)
		}
		current, err := os.ReadFile(p.output)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		if !bytes.Equal(current, data) {
			changed = append(changed, p)
			changedData = append(changedData, data)
		}
	}
	if !write && len(changed) != 0 {
		return fmt.Errorf("%d stale policies including %s, run go generate ./internal/selfhost", len(changed), changed[0].output)
	}
	for i, p := range changed {
		if err := publish(p.output, changedData[i]); err != nil {
			return err
		}
	}
	fmt.Printf("%d Fari policies reproduced byte-for-byte, %d updated\n", len(list), len(changed))
	return nil
}

// Keep a usable bootstrap file in place until the replacement is complete.
func publish(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".selfhost-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Chmod(f.Name(), 0644); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
