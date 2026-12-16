package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/WillBeebe/comlink/experiments/fari/wire/compiler"
)

func native(files *compiler.Sources, target, tmp, module string) (string, string, error) {
	goExe, rustExe := filepath.Join(tmp, "program"), filepath.Join(tmp, "program-rust")
	run := func(tool string, args ...string) error {
		cmd := exec.Command(tool, args...)
		cmd.Dir = module
		cmd.Env = append(os.Environ(), "GOWORK=off")
		if runtime.GOOS == "darwin" && os.Getenv("MACOSX_DEPLOYMENT_TARGET") == "" {
			cmd.Env = append(cmd.Env, "MACOSX_DEPLOYMENT_TARGET=13.0")
		}
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("%s: %w", tool, err)
		}
		return nil
	}
	if target != "go" {
		if _, err := exec.LookPath("rustc"); err != nil {
			return "", "", errors.New("install rustc or choose -target go")
		}
	}
	if target != "rust" {
		file := filepath.Join(tmp, "main.go")
		if err := os.WriteFile(file, files.Go, 0600); err != nil {
			return "", "", err
		}
		if err := run("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", goExe, file); err != nil {
			return "", "", err
		}
	}
	if target != "go" {
		file := filepath.Join(tmp, "main.rs")
		if err := os.WriteFile(file, files.Rust, 0600); err != nil {
			return "", "", err
		}
		if err := run("go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-buildmode=c-archive", "-o", filepath.Join(tmp, "libfarirt.a"), "./cmd/farirt"); err != nil {
			return "", "", err
		}
		if err := run("rustc", "--edition=2021", "-O", "-L", "native="+tmp, "-l", "static=farirt", "-o", rustExe, file); err != nil {
			return "", "", err
		}
	}
	if target == "rust" {
		return rustExe, "", nil
	}
	if target == "go" {
		return goExe, "", nil
	}
	return goExe, rustExe, nil
}

// Never leave a successful-looking single build if publishing its twin fails.
func publish(exe, twin, output string) error {
	copyNew := func(src, dst string) error {
		data, err := os.ReadFile(src)
		if err != nil {
			return err
		}
		return writeNew(dst, data, 0755)
	}
	if err := copyNew(exe, output); err != nil {
		return err
	}
	if twin != "" {
		if err := copyNew(twin, output+"-rust"); err != nil {
			return errors.Join(err, os.Remove(output))
		}
	}
	return nil
}
