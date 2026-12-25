package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"syscall"

	"github.com/WillBeebe/fari/wire/compiler"
	artifacts "github.com/WillBeebe/fari/wire/internal/output"
)

func childEnv(overrides ...string) []string {
	base := os.Environ()
	out := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		k, _, _ := strings.Cut(entry, "=")
		overridden := false
		for _, ov := range overrides {
			ok, _, _ := strings.Cut(ov, "=")
			if k == ok {
				overridden = true
				break
			}
		}
		if !overridden {
			out = append(out, entry)
		}
	}
	return append(out, overrides...)
}

func runBuildTool(module string, stderr io.Writer, extraEnv []string, tool string, args ...string) error {
	cmd := exec.Command(tool, args...)
	cmd.Dir = module
	envArgs := append([]string{"GOWORK=off"}, extraEnv...)
	if runtime.GOOS == "darwin" && os.Getenv("MACOSX_DEPLOYMENT_TARGET") == "" {
		envArgs = append(envArgs, "MACOSX_DEPLOYMENT_TARGET=13.0")
	}
	cmd.Env = childEnv(envArgs...)
	cmd.Stderr = stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("%s: %w", tool, err)
	}
	return nil
}

func buildTool(module, tool string, args ...string) error {
	return runBuildTool(module, os.Stderr, nil, tool, args...)
}

var libfarirtSourceRoots = []string{
	"actor",
	"cmd/farirt",
	"grammar",
	"internal/output",
	"internal/schedule",
	"internal/transcript",
	"limits",
	"link",
	"mailbox",
	"notation",
	"score",
	"stage",
	"supervise",
	"timeline",
}

var compareRunnerSourceRoots = []string{
	"actor",
	"grammar",
	"internal/compare",
	"internal/output",
	"internal/schedule",
	"internal/transcript",
	"limits",
	"link",
	"mailbox",
	"notation",
	"score",
	"stage",
	"supervise",
	"timeline",
}

func scopedModuleCacheKey(module, tag string, roots []string, includeCGO bool) (string, error) {
	h := sha256.New()
	writeField := func(k, val string) {
		var lenBuf [8]byte
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(k)))
		h.Write(lenBuf[:])
		h.Write([]byte(k))
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(val)))
		h.Write(lenBuf[:])
		h.Write([]byte(val))
	}
	goos := os.Getenv("GOOS")
	if goos == "" {
		goos = runtime.GOOS
	}
	goarch := os.Getenv("GOARCH")
	if goarch == "" {
		goarch = runtime.GOARCH
	}
	writeField("target", tag)
	writeField("goos", goos)
	writeField("goarch", goarch)
	writeField("goversion", runtime.Version())

	if includeCGO {
		envKeys := []string{"CC", "AR"}
		for _, entry := range os.Environ() {
			k, _, _ := strings.Cut(entry, "=")
			if strings.HasPrefix(k, "CGO_") {
				envKeys = append(envKeys, k)
			}
		}
		sort.Strings(envKeys)
		for _, k := range envKeys {
			writeField("env:"+k, os.Getenv(k))
		}
		if runtime.GOOS == "darwin" {
			mdt := os.Getenv("MACOSX_DEPLOYMENT_TARGET")
			if mdt == "" {
				mdt = "13.0"
			}
			writeField("env:MACOSX_DEPLOYMENT_TARGET", mdt)
		}
	} else {
		writeField("env:CGO_ENABLED", os.Getenv("CGO_ENABLED"))
	}

	hashFile := func(rel, abs string) error {
		f, err := os.Open(abs)
		if err != nil {
			if os.IsNotExist(err) {
				return nil
			}
			return err
		}
		defer f.Close()
		var lenBuf [8]byte
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(len(rel)))
		h.Write(lenBuf[:])
		h.Write([]byte(rel))
		st, err := f.Stat()
		if err != nil {
			return err
		}
		binary.LittleEndian.PutUint64(lenBuf[:], uint64(st.Size()))
		h.Write(lenBuf[:])
		_, err = io.Copy(h, f)
		return err
	}

	for _, meta := range []string{"go.mod", "go.sum"} {
		if err := hashFile(meta, filepath.Join(module, meta)); err != nil {
			return "", err
		}
	}
	for _, root := range roots {
		absRoot := filepath.Join(module, filepath.FromSlash(root))
		err := filepath.WalkDir(absRoot, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				if os.IsNotExist(walkErr) {
					return nil
				}
				return walkErr
			}
			name := d.Name()
			if d.IsDir() {
				if path != absRoot && (name == ".git" || strings.HasPrefix(name, ".")) {
					return filepath.SkipDir
				}
				return nil
			}
			if strings.HasSuffix(name, "_test.go") {
				return nil
			}
			if !strings.HasSuffix(name, ".go") && !strings.HasSuffix(name, ".c") && !strings.HasSuffix(name, ".h") {
				return nil
			}
			rel, err := filepath.Rel(module, path)
			if err != nil {
				return err
			}
			return hashFile(filepath.ToSlash(rel), path)
		})
		if err != nil {
			return "", err
		}
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func libfarirtCacheKey(module string) (string, error) {
	return scopedModuleCacheKey(module, "libfarirt", libfarirtSourceRoots, true)
}

func compareRunnerCacheKey(module string) (string, error) {
	return scopedModuleCacheKey(module, "compare-runner", compareRunnerSourceRoots, false)
}

func buildLibfarirtArchive(outPath, module string, stderr *bytes.Buffer) error {
	return runBuildTool(module, stderr, nil, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-buildmode=c-archive", "-o", outPath, "./cmd/farirt")
}

func ensureLibfarirt(tmp, module string, stderr *bytes.Buffer) (string, error) {
	if key, err := libfarirtCacheKey(module); err == nil {
		if cacheBase, err := os.UserCacheDir(); err == nil {
			cacheDir := filepath.Join(cacheBase, "faric", key)
			archivePath := filepath.Join(cacheDir, "libfarirt.a")
			if st, err := os.Stat(archivePath); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
				return cacheDir, nil
			}
			if err := os.MkdirAll(cacheDir, 0755); err == nil {
				if tf, err := os.CreateTemp(cacheDir, ".libfarirt-*.a"); err == nil {
					tmpArchive := tf.Name()
					tmpHeader := strings.TrimSuffix(tmpArchive, ".a") + ".h"
					_ = tf.Close()
					if err := buildLibfarirtArchive(tmpArchive, module, stderr); err != nil {
						_ = os.Remove(tmpArchive)
						_ = os.Remove(tmpHeader)
						return "", err
					}
					_ = os.Chmod(tmpArchive, 0644)
					_ = os.Remove(tmpHeader)
					if err := os.Rename(tmpArchive, archivePath); err == nil {
						return cacheDir, nil
					}
					_ = os.Remove(tmpArchive)
				}
			}
		}
	}
	if err := buildLibfarirtArchive(filepath.Join(tmp, "libfarirt.a"), module, stderr); err != nil {
		return "", err
	}
	return tmp, nil
}

func native(files *compiler.Sources, target, tmp, module string) (string, string, error) {
	goExe, rustExe := filepath.Join(tmp, "program"), filepath.Join(tmp, "program-rust")
	if target != "go" {
		if _, err := exec.LookPath("rustc"); err != nil {
			return "", "", errors.New("install rustc or choose -target go")
		}
	}

	var goFile, rsFile string
	if target != "rust" {
		goFile = filepath.Join(tmp, "main.go")
		if err := os.WriteFile(goFile, files.Go, 0600); err != nil {
			return "", "", err
		}
	}
	if target != "go" {
		rsFile = filepath.Join(tmp, "main.rs")
		if err := os.WriteFile(rsFile, files.Rust, 0600); err != nil {
			return "", "", err
		}
	}

	var goStderr, rustStderr bytes.Buffer
	buildGo := func() error {
		if err := runBuildTool(module, &goStderr, []string{"CGO_ENABLED=0"}, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-ldflags=-w", "-o", goExe, goFile); err != nil {
			return err
		}
		// Each executable contains recoverable source; lock down mode before publish links it.
		return os.Chmod(goExe, 0700)
	}
	buildRust := func() error {
		libDir, err := ensureLibfarirt(tmp, module, &rustStderr)
		if err != nil {
			return err
		}
		if err := runBuildTool(module, &rustStderr, nil, "rustc", "--edition=2021", "-O", "-L", "native="+libDir, "-l", "static=farirt", "-o", rustExe, rsFile); err != nil {
			return err
		}
		return os.Chmod(rustExe, 0700)
	}

	var goErr, rustErr error
	switch target {
	case "both":
		var wg sync.WaitGroup
		wg.Add(2)
		go func() {
			defer wg.Done()
			goErr = buildGo()
		}()
		go func() {
			defer wg.Done()
			rustErr = buildRust()
		}()
		wg.Wait()
	case "go":
		goErr = buildGo()
	case "rust":
		rustErr = buildRust()
	}
	if goStderr.Len() > 0 {
		_, _ = os.Stderr.Write(goStderr.Bytes())
	}
	if rustStderr.Len() > 0 {
		_, _ = os.Stderr.Write(rustStderr.Bytes())
	}
	if goErr != nil {
		return "", "", goErr
	}
	if rustErr != nil {
		return "", "", rustErr
	}
	if target == "rust" {
		return rustExe, "", nil
	}
	if target == "go" {
		return goExe, "", nil
	}
	return goExe, rustExe, nil
}

func buildCompareRunner(outPath, module string) error {
	return buildTool(module, "go", "build", "-mod=readonly", "-trimpath", "-buildvcs=false", "-o", outPath, "./internal/compare/runner")
}

func ensureCompareRunner(tmp, module string) (string, error) {
	name := "compare"
	if runtime.GOOS == "windows" {
		name += ".exe"
	}
	if key, err := compareRunnerCacheKey(module); err == nil {
		if cacheBase, err := os.UserCacheDir(); err == nil {
			cacheDir := filepath.Join(cacheBase, "faric", "compare-"+key)
			runnerPath := filepath.Join(cacheDir, name)
			if st, err := os.Stat(runnerPath); err == nil && st.Mode().IsRegular() && st.Size() > 0 {
				return runnerPath, nil
			}
			if err := os.MkdirAll(cacheDir, 0755); err == nil {
				if tf, err := os.CreateTemp(cacheDir, ".compare-*"); err == nil {
					tmpRunner := tf.Name()
					_ = tf.Close()
					if err := buildCompareRunner(tmpRunner, module); err != nil {
						_ = os.Remove(tmpRunner)
						return "", err
					}
					_ = os.Chmod(tmpRunner, 0755)
					if err := os.Rename(tmpRunner, runnerPath); err == nil {
						return runnerPath, nil
					}
					_ = os.Remove(tmpRunner)
				}
			}
		}
	}
	runner := filepath.Join(tmp, name)
	if err := buildCompareRunner(runner, module); err != nil {
		return "", err
	}
	return runner, nil
}

// Only a dual-target run needs the transport, timeline and audio machinery
// used to compare two native programs. Keep these out of the compiler CLI.
func compareNative(files *compiler.Sources, module, tmp, goExe, rustExe string, args []string) error {
	runner, err := ensureCompareRunner(tmp, module)
	if err != nil {
		return err
	}
	mode := "stream"
	if files.Actors {
		mode = "actors"
		if files.SourceVersion >= 2 {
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
	// Each executable contains recoverable source.
	info, err := publishFile(exe, output, 0700)
	if err != nil || twin == "" {
		return err
	}
	defer artifacts.RemoveOnError(output, info, &err)
	_, err = publishFile(twin, output+"-rust", 0700)
	return err
}

func publishFile(src, dst string, mode os.FileMode) (os.FileInfo, error) {
	st, err := os.Lstat(src)
	if err != nil {
		return nil, err
	}
	if st.Mode().IsRegular() && st.Mode().Perm()&0077 == 0 {
		if err := os.Link(src, dst); err == nil {
			if st.Mode().Perm() != mode {
				if chErr := os.Chmod(dst, mode); chErr != nil {
					artifacts.RemoveOnError(dst, st, &chErr)
					return nil, chErr
				}
			}
			return st, nil
		} else if !errors.Is(err, syscall.EXDEV) {
			return nil, err
		}
	}
	return copyNew(src, dst, mode)
}

func copyNew(src, dst string, mode os.FileMode) (os.FileInfo, error) {
	in, err := os.Open(src)
	if err != nil {
		return nil, err
	}
	defer in.Close()
	return artifacts.Create(dst, mode, func(w io.Writer) error {
		_, err := io.Copy(w, in)
		return err
	})
}
