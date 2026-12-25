package main

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4"
	artifacts "github.com/WillBeebe/fari/wire/internal/output"
)

type optionalPathFlag struct {
	enabled bool
	path    string
}

func (f *optionalPathFlag) String() string {
	if !f.enabled {
		return ""
	}
	if f.path != "" {
		return f.path
	}
	return "true"
}

func (f *optionalPathFlag) IsBoolFlag() bool { return true }

func (f *optionalPathFlag) Set(s string) error {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "", "false", "0":
		f.enabled = false
		f.path = ""
		return nil
	case "true", "1":
		f.enabled = true
		f.path = ""
		return nil
	default:
		f.enabled = true
		f.path = s
		return nil
	}
}

// normalizeOptionalPathArgs rewrites `-<name> path` / `--<name> path` to
// `-<name>=path` when the following argument is not a flag or Fari source file.
func normalizeOptionalPathArgs(args []string, name string) []string {
	shortFlag := "-" + name
	longFlag := "--" + name
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		if (a == shortFlag || a == longFlag) && i+1 < len(args) {
			next := args[i+1]
			if !strings.HasPrefix(next, "-") && !strings.HasSuffix(next, ".fari") && !strings.HasSuffix(next, ".wav") {
				out = append(out, a+"="+next)
				i++
				continue
			}
		}
		out = append(out, a)
	}
	return out
}

func writeCodeOutputMode(output, ext string, generated []byte, mode os.FileMode, force bool) error {
	if output == "" || output == "-" {
		_, err := os.Stdout.Write(generated)
		return err
	}
	if filepath.Ext(output) != ext {
		return fmt.Errorf("expected a %s output file", ext)
	}
	return writeFileMode(output, generated, mode, force)
}

func writeFileMode(path string, data []byte, mode os.FileMode, force bool) error {
	if !force {
		return writeNew(path, data, mode)
	}
	return writeSiblingFilesMode([]siblingFile{{path: path, data: data}}, mode, true)
}

type stagedWrite struct {
	root    *os.Root
	parent  string
	base    string
	abs     string
	tmpPath string
	tmpBase string
}

func cleanupStaged(staged []stagedWrite) {
	for i := range staged {
		if staged[i].tmpPath != "" {
			_ = os.Remove(staged[i].tmpPath)
		}
	}
}

func fileContentMatches(root *os.Root, rel string, st os.FileInfo, data []byte) bool {
	if st.Size() != int64(len(data)) {
		return false
	}
	f, err := root.Open(rel)
	if err != nil {
		return false
	}
	defer f.Close()
	existing, err := io.ReadAll(io.LimitReader(f, int64(len(data))+1))
	return err == nil && bytes.Equal(existing, data)
}

func stageTempFile(parent string, data []byte, mode os.FileMode) (string, error) {
	tf, err := os.CreateTemp(parent, ".faric-tmp-*")
	if err != nil {
		return "", err
	}
	tmpPath := tf.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpPath)
		}
	}()
	if _, err := tf.Write(data); err != nil {
		_ = tf.Close()
		return "", err
	}
	if err := tf.Chmod(mode); err != nil {
		_ = tf.Close()
		return "", err
	}
	if err := tf.Close(); err != nil {
		return "", err
	}
	cleanup = false
	return tmpPath, nil
}

// writeSiblingFilesMode writes files exclusively when force is false (preserving
// O_EXCL and rollback). When force is true, it skips byte-identical regular files,
// refuses non-regular targets (such as symlinks or directories), stages all changed
// files first, and atomically renames each staged temp file into place.
func writeSiblingFilesMode(files []siblingFile, mode os.FileMode, force bool) error {
	if !force {
		return writeSiblingFiles(files, mode)
	}
	if len(files) == 0 {
		return nil
	}
	roots := make([]*os.Root, 0, len(files))
	defer func() {
		for _, r := range roots {
			_ = r.Close()
		}
	}()
	seen := make(map[string]bool, len(files))
	type planned struct {
		root   *os.Root
		parent string
		base   string
		abs    string
		data   []byte
	}
	var toStage []planned
	for _, f := range files {
		if strings.TrimSpace(f.path) == "" || f.path == "-" || strings.ContainsRune(f.path, 0) {
			return fmt.Errorf("invalid output path %q", f.path)
		}
		abs, err := filepath.Abs(f.path)
		if err != nil {
			return err
		}
		if seen[abs] {
			return fmt.Errorf("duplicate output path %q", f.path)
		}
		seen[abs] = true
		parent := filepath.Dir(abs)
		base := filepath.Base(abs)
		if base == "." || base == ".." || base == "" {
			return fmt.Errorf("invalid output file name %q", f.path)
		}
		root, err := os.OpenRoot(parent)
		if err != nil {
			return err
		}
		roots = append(roots, root)
		st, err := root.Lstat(base)
		if err == nil {
			if !st.Mode().IsRegular() {
				return fmt.Errorf("refusing to overwrite non-regular file %q", f.path)
			}
			if fileContentMatches(root, base, st, f.data) {
				continue
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		toStage = append(toStage, planned{root: root, parent: parent, base: base, abs: abs, data: f.data})
	}
	staged := make([]stagedWrite, 0, len(toStage))
	defer cleanupStaged(staged)
	for _, p := range toStage {
		tmpPath, err := stageTempFile(p.parent, p.data, mode)
		if err != nil {
			return err
		}
		staged = append(staged, stagedWrite{
			root:    p.root,
			parent:  p.parent,
			base:    p.base,
			abs:     p.abs,
			tmpPath: tmpPath,
			tmpBase: filepath.Base(tmpPath),
		})
	}
	for i := range staged {
		if err := staged[i].root.Rename(staged[i].tmpBase, staged[i].base); err != nil {
			return err
		}
		staged[i].tmpPath = ""
	}
	return nil
}

func writeBundleDirMode(dir string, files map[string][]byte, force bool) error {
	if !force {
		return writeBundleDir(dir, files)
	}
	if strings.TrimSpace(dir) == "" || dir == "-" || strings.ContainsRune(dir, 0) {
		return fmt.Errorf("invalid output directory %q", dir)
	}
	if len(files) == 0 {
		return errors.New("cannot write empty file bundle")
	}
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return err
	}
	root, err := os.OpenRoot(absDir)
	if err != nil {
		return err
	}
	defer root.Close()

	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)

	type planned struct {
		osRel     string
		relParent string
		absParent string
		data      []byte
	}
	seen := make(map[string]bool, len(names))
	var toStage []planned
	for _, rawName := range names {
		if rawName == "" || strings.ContainsRune(rawName, 0) {
			return fmt.Errorf("invalid bundle file path %q", rawName)
		}
		osRel := filepath.FromSlash(filepath.Clean(filepath.ToSlash(rawName)))
		if !filepath.IsLocal(osRel) || osRel == "." {
			return fmt.Errorf("invalid bundle file path %q", rawName)
		}
		if seen[osRel] {
			return fmt.Errorf("duplicate bundle file path %q", rawName)
		}
		seen[osRel] = true
		relParent := filepath.Dir(osRel)
		absParent := absDir
		if relParent != "." {
			absParent = filepath.Join(absDir, relParent)
		}
		st, err := root.Lstat(osRel)
		if err == nil {
			if !st.Mode().IsRegular() {
				return fmt.Errorf("refusing to overwrite non-regular file %q", filepath.Join(dir, osRel))
			}
			if fileContentMatches(root, osRel, st, files[rawName]) {
				continue
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
		toStage = append(toStage, planned{
			osRel:     osRel,
			relParent: relParent,
			absParent: absParent,
			data:      files[rawName],
		})
	}
	for _, p := range toStage {
		if p.relParent != "." {
			if err := root.MkdirAll(p.relParent, 0o755); err != nil {
				return err
			}
		}
	}
	staged := make([]stagedWrite, 0, len(toStage))
	defer cleanupStaged(staged)
	for _, p := range toStage {
		tmpPath, err := stageTempFile(p.absParent, p.data, 0o600)
		if err != nil {
			return err
		}
		tmpRel := filepath.Base(tmpPath)
		if p.relParent != "." {
			tmpRel = filepath.Join(p.relParent, tmpRel)
		}
		staged = append(staged, stagedWrite{
			root:    root,
			base:    p.osRel,
			tmpPath: tmpPath,
			tmpBase: tmpRel,
		})
	}
	for i := range staged {
		if err := staged[i].root.Rename(staged[i].tmpBase, staged[i].base); err != nil {
			return err
		}
		staged[i].tmpPath = ""
	}
	return nil
}

func writePrimaryAndCompanion(primaryOutput, primaryExt string, primaryData []byte, companionPath string, companionData []byte, mode os.FileMode, force bool) (err error) {
	if primaryOutput != "" && primaryOutput != "-" {
		if filepath.Ext(primaryOutput) != primaryExt {
			return fmt.Errorf("expected a %s output file", primaryExt)
		}
		return writeSiblingFilesMode([]siblingFile{
			{path: primaryOutput, data: primaryData},
			{path: companionPath, data: companionData},
		}, mode, force)
	}
	if force {
		if err := writeFileMode(companionPath, companionData, mode, true); err != nil {
			return err
		}
		_, err = os.Stdout.Write(primaryData)
		return err
	}
	info, wErr := artifacts.Create(companionPath, mode, func(w io.Writer) error {
		_, e := w.Write(companionData)
		return e
	})
	if wErr != nil {
		return wErr
	}
	defer artifacts.RemoveOnError(companionPath, info, &err)
	_, err = os.Stdout.Write(primaryData)
	return err
}

func emitCCommand(file string, src []byte, prefix, headerOut, output string, force bool) error {
	if headerOut != "" && (headerOut == "-" || filepath.Ext(headerOut) != ".h") {
		return errors.New("expected a .h output file")
	}
	if output != "" && output != "-" && filepath.Ext(output) != ".c" {
		return errors.New("expected a .c output file")
	}
	out, err := fari4.CompileC99(src, fari4.C99Options{Prefix: prefix})
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if headerOut != "" {
		return writePrimaryAndCompanion(output, ".c", out.Source, headerOut, out.Header, 0o600, force)
	}
	return writeCodeOutputMode(output, ".c", out.Source, 0o600, force)
}

func emitWasmCommand(file string, src []byte, wit optionalPathFlag, output string, force bool) error {
	if output != "" && output != "-" && filepath.Ext(output) != ".wasm" {
		return errors.New("expected a .wasm output file")
	}
	var witPath string
	if wit.enabled {
		if wit.path != "" {
			witPath = wit.path
		} else if output != "" && output != "-" {
			witPath = strings.TrimSuffix(output, ".wasm") + ".wit"
		} else {
			return errors.New("wasm -wit requires -o file.wasm or an explicit -wit file.wit path")
		}
		if witPath == "-" || filepath.Ext(witPath) != ".wit" {
			return errors.New("expected a .wit output file")
		}
	}
	wasmBytes, err := fari4.CompileWasm(src)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if witPath != "" {
		witBytes, witErr := fari4.CompileWIT(src)
		if witErr != nil {
			return fmt.Errorf("%s: %w", file, witErr)
		}
		return writePrimaryAndCompanion(output, ".wasm", wasmBytes, witPath, witBytes, 0o600, force)
	}
	return writeCodeOutputMode(output, ".wasm", wasmBytes, 0o600, force)
}
