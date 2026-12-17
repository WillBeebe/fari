package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"

	"github.com/WillBeebe/fari/wire/compiler"
	artifacts "github.com/WillBeebe/fari/wire/internal/output"
)

func buildTool(module, tool string, args ...string) error {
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

func native(files *compiler.Sources, target, tmp, module string) (string, string, error) {
	goExe, rustExe := filepath.Join(tmp, "program"), filepath.Join(tmp, "program-rust")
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
		if err := buildTool(module, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", goExe, file); err != nil {
			return "", "", err
		}
	}
	if target != "go" {
		file := filepath.Join(tmp, "main.rs")
		if err := os.WriteFile(file, files.Rust, 0600); err != nil {
			return "", "", err
		}
		if err := buildTool(module, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-buildmode=c-archive", "-o", filepath.Join(tmp, "libfarirt.a"), "./cmd/farirt"); err != nil {
			return "", "", err
		}
		if err := buildTool(module, "rustc", "--edition=2021", "-O", "-L", "native="+tmp, "-l", "static=farirt", "-o", rustExe, file); err != nil {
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

// Only a dual-target run needs the transport, timeline and audio machinery
// used to compare two native programs. Keep these out of the compiler CLI.
func compareNative(files *compiler.Sources, module, tmp, goExe, rustExe string, args []string) error {
	runner := filepath.Join(tmp, "compare")
	if err := buildTool(module, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", runner, "./internal/compare/runner"); err != nil {
		return err
	}
	mode := "stream"
	if files.Actors {
		mode = "actors"
		if files.SourceVersion == 2 {
			mode = "actors-v1"
		}
		// The adapter renders one verified actor trace. Preserve the compiled
		// bytes without rereading a mutable input file or passing code in argv.
		sourcePath := filepath.Join(tmp, "actors.fari")
		if err := os.WriteFile(sourcePath, []byte(files.Source), 0600); err != nil {
			return err
		}
		args = append([]string{sourcePath}, args...)
	}
	cmd := exec.Command(runner, append([]string{mode, goExe, rustExe}, args...)...)
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	return cmd.Run()
}

// Never leave a successful-looking single build if publishing its twin fails.
func publish(exe, twin, output string) (err error) {
	copyNew := func(src, dst string) (os.FileInfo, error) {
		f, err := os.Open(src)
		if err != nil {
			return nil, err
		}
		defer f.Close()
		// Each executable contains recoverable source.
		return artifacts.Create(dst, 0700, func(w io.Writer) error {
			_, err := io.Copy(w, f)
			return err
		})
	}
	info, err := copyNew(exe, output)
	if err != nil || twin == "" {
		return err
	}
	defer artifacts.RemoveOnError(output, info, &err)
	_, err = copyNew(twin, output+"-rust")
	return err
}
