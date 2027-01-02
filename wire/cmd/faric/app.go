package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strconv"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/modules"
	"github.com/WillBeebe/fari/wire/fari5app/assess"
	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitc"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/emitwasm"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/harness"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/profiles"
	"github.com/WillBeebe/fari/wire/fari5app/ui"
	artifacts "github.com/WillBeebe/fari/wire/internal/output"
	"github.com/WillBeebe/fari/wire/score"
)

const appUsage = `usage: faric app -experimental-app -caps-json [-o matrix.json] [-force]
       faric app -experimental-app -profile go|js|python|otp|c|wasm|service|workflow|store|protocol|cli|client|bundle|ui|swift [-o file | -outdir dir] [-modules dir] [-importer path] [-package pkg] [-module name] [-elixir client.ex] [-dts] [-stubs] [-wit] [-prefix name] [-interactive] [-namespace Name] [-target go_app|go_lib] [-force] file.fari
(Also enabled with FARI_EXPERIMENTAL_APP=1)`

const testUsage = `usage: faric test -experimental-app [-seed N] [-targets eval,go,python,js,otp] [-spec spec.fari] [-shrink-max N] [-modules dir] [-importer path] [-runners-dir dir] [-json] [-o report.json] file.fari
(Also enabled with FARI_EXPERIMENTAL_APP=1)`

const assessUsage = `usage: faric assess [-root dir] [-workspace] [-target all|fari50|app] [-lang go,python,...] [-include-untracked] [-exclude-duplicate-worktrees=true|false] [-private-repo name,...] [-evidence pins.json] [-json] [-o report.json|report.md] [dir]`

func parseExperimentalPrefix(arg string) (matched bool, val bool, err error) {
	if arg == "-experimental-app" || arg == "--experimental-app" {
		return true, true, nil
	}
	var raw string
	switch {
	case strings.HasPrefix(arg, "-experimental-app="):
		raw = strings.TrimPrefix(arg, "-experimental-app=")
	case strings.HasPrefix(arg, "--experimental-app="):
		raw = strings.TrimPrefix(arg, "--experimental-app=")
	default:
		return false, false, nil
	}
	b, parseErr := strconv.ParseBool(raw)
	if parseErr != nil {
		return true, false, fmt.Errorf("invalid boolean value %q for -experimental-app", raw)
	}
	return true, b, nil
}

func isExperimentalAppEnabled(flagSet, flagVal bool) bool {
	if flagSet {
		return flagVal
	}
	v := strings.TrimSpace(strings.ToLower(os.Getenv("FARI_EXPERIMENTAL_APP")))
	return v == "1" || v == "true"
}

func readAppSource(file string) ([]byte, error) {
	ext := filepath.Ext(file)
	if ext != ".fari" && ext != ".wav" {
		return nil, fmt.Errorf("expected a .fari or .wav source file, got %q", file)
	}
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if ext == ".wav" {
		return score.ReadSource(f)
	}
	src, err := io.ReadAll(io.LimitReader(f, int64(frontend.MaxSource)+1))
	if err != nil {
		return nil, err
	}
	if len(src) > frontend.MaxSource {
		return nil, fmt.Errorf("%s exceeds max application source size (%d bytes)", file, frontend.MaxSource)
	}
	return src, nil
}

type siblingFile struct {
	path string
	data []byte
}

type siblingTarget struct {
	root   *os.Root
	base   string
	path   string
	data   []byte
	info   os.FileInfo
	opened bool
}

func writeSiblingFiles(files []siblingFile, mode os.FileMode) error {
	if len(files) == 0 {
		return nil
	}
	targets := make([]siblingTarget, 0, len(files))
	seen := make(map[string]bool, len(files))
	defer func() {
		for i := range targets {
			if targets[i].root != nil {
				_ = targets[i].root.Close()
			}
		}
	}()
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
		t := siblingTarget{root: root, base: base, path: f.path, data: f.data}
		targets = append(targets, t)
		if _, err := root.Lstat(base); err == nil {
			return &os.PathError{Op: "open", Path: f.path, Err: os.ErrExist}
		} else if !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	rollback := func() {
		for i := len(targets) - 1; i >= 0; i-- {
			t := &targets[i]
			if !t.opened {
				continue
			}
			cur, err := t.root.Lstat(t.base)
			if err == nil && os.SameFile(t.info, cur) {
				_ = t.root.Remove(t.base)
			}
		}
	}
	for i := range targets {
		t := &targets[i]
		f, err := t.root.OpenFile(t.base, os.O_CREATE|os.O_WRONLY|os.O_EXCL, mode)
		if err != nil {
			rollback()
			return err
		}
		info, sErr := f.Stat()
		if sErr != nil {
			_ = f.Close()
			_ = t.root.Remove(t.base)
			rollback()
			return sErr
		}
		if _, wErr := f.Write(t.data); wErr != nil {
			_ = f.Close()
			_ = t.root.Remove(t.base)
			rollback()
			return wErr
		}
		if cErr := f.Close(); cErr != nil {
			_ = t.root.Remove(t.base)
			rollback()
			return cErr
		}
		t.info = info
		t.opened = true
	}
	return nil
}

func writeBundleDir(dir string, files map[string][]byte) error {
	if strings.TrimSpace(dir) == "" || dir == "-" || strings.ContainsRune(dir, 0) {
		return fmt.Errorf("invalid output directory %q", dir)
	}
	return profiles.WriteFilesExclusive(dir, files, 0o600)
}

func sanitizePkgOrMod(name, def string) string {
	var b strings.Builder
	for i := 0; i < len(name); i++ {
		c := name[i]
		switch {
		case c >= 'a' && c <= 'z':
			b.WriteByte(c)
		case c >= 'A' && c <= 'Z':
			b.WriteByte(c + ('a' - 'A'))
		case c >= '0' && c <= '9' && b.Len() > 0:
			b.WriteByte(c)
		case c == '_' || c == '-':
			if b.Len() > 0 {
				b.WriteByte('_')
			}
		}
	}
	if b.Len() == 0 {
		return def
	}
	return b.String()
}

func runAppCommand(args []string, presetSet, presetVal bool, stderr io.Writer) error {
	fs := flag.NewFlagSet("faric app", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		experimental bool
		capsJSON     bool
		profile      string
		output       string
		outdir       string
		modulesDir   string
		importerID   string
		pkgName      string
		modName      string
		elixirOut    string
		emitDTS      bool
		emitStubs    bool
		emitWIT      bool
		cPrefix      string
		force        bool
		interactive  bool
		namespace    string
		goTargetStr  string
		uiName       string
	)
	fs.BoolVar(&experimental, "experimental-app", presetVal, "opt in to Fari 5 application profile (or set FARI_EXPERIMENTAL_APP=1)")
	fs.BoolVar(&capsJSON, "caps-json", false, "emit machine-readable Target Capability Registry JSON matrix and exit")
	fs.StringVar(&profile, "profile", "go", "target or P4 profile: go|js|python|otp|c|wasm|service|workflow|store|protocol|cli|client|bundle|ui|swift")
	fs.StringVar(&output, "o", "", "primary output file path (or '-' for stdout)")
	fs.StringVar(&outdir, "outdir", "", "output directory for multi-file bundles")
	fs.StringVar(&modulesDir, "modules", "", "directory containing pinned dependency interfaces and sources")
	fs.StringVar(&importerID, "importer", "", "logical Go import path of this application (required when importing internal/ packages)")
	fs.StringVar(&pkgName, "package", "", "package name for emitted Go code")
	fs.StringVar(&modName, "module", "", "module name override for OTP")
	fs.StringVar(&elixirOut, "elixir", "", "also write Elixir client wrapper (.ex) for -profile otp")
	fs.BoolVar(&emitDTS, "dts", false, "also write sibling .d.ts declarations for -profile js")
	fs.BoolVar(&emitStubs, "stubs", false, "also write sibling .pyi stubs for -profile python")
	fs.BoolVar(&emitWIT, "wit", false, "also write sibling .wit interface for -profile wasm")
	fs.StringVar(&cPrefix, "prefix", "", "optional identifier prefix for -profile c (defaults to fari)")
	fs.BoolVar(&force, "force", false, "overwrite existing output files atomically only when contents change")
	fs.BoolVar(&interactive, "interactive", false, "enable interactive mode for -profile ui")
	fs.StringVar(&namespace, "namespace", "", "optional Swift enum namespace for -profile swift")
	fs.StringVar(&goTargetStr, "target", "", "Go target override: go_app or go_lib")
	fs.StringVar(&uiName, "ui", "", "UI declaration name when multiple UIs are present")

	if err := fs.Parse(args); err != nil {
		return err
	}
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})
	if !isExperimentalAppEnabled(presetSet || setFlags["experimental-app"], experimental) {
		return errors.New("F5-TARGET: faric app requires -experimental-app or FARI_EXPERIMENTAL_APP=1")
	}

	for _, name := range []string{"profile", "o", "outdir", "modules", "importer", "package", "module", "elixir", "prefix", "namespace", "target", "ui"} {
		if !setFlags[name] {
			continue
		}
		var val string
		switch name {
		case "profile":
			val = profile
		case "o":
			val = output
		case "outdir":
			val = outdir
		case "modules":
			val = modulesDir
		case "importer":
			val = importerID
		case "package":
			val = pkgName
		case "module":
			val = modName
		case "elixir":
			val = elixirOut
		case "prefix":
			val = cPrefix
		case "namespace":
			val = namespace
		case "target":
			val = goTargetStr
		case "ui":
			val = uiName
		}
		if strings.TrimSpace(val) == "" {
			return fmt.Errorf("faric app -%s requires a nonempty value", name)
		}
	}

	if capsJSON {
		var extras []string
		for k := range setFlags {
			if k != "experimental-app" && k != "caps-json" && k != "o" && k != "force" {
				extras = append(extras, "-"+k)
			}
		}
		if len(extras) > 0 {
			sort.Strings(extras)
			return fmt.Errorf("faric app -caps-json does not support %s", strings.Join(extras, ", "))
		}
		if fs.NArg() != 0 {
			return errors.New(appUsage)
		}
		raw, err := caps.ExportMatrixJSON()
		if err != nil {
			return err
		}
		if len(raw) == 0 || raw[len(raw)-1] != '\n' {
			raw = append(raw, '\n')
		}
		return writeCodeOutputMode(output, ".json", raw, 0o600, force)
	}

	if fs.NArg() != 1 {
		return errors.New(appUsage)
	}
	if setFlags["o"] && setFlags["outdir"] {
		return errors.New("choose either -o or -outdir, not both")
	}
	if outdir == "-" {
		return errors.New("faric app -outdir requires a directory path, not '-'")
	}

	allowedByProfile := map[string]map[string]bool{
		"go":       {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "package": true, "target": true, "force": true},
		"js":       {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "dts": true, "force": true},
		"python":   {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "stubs": true, "force": true},
		"otp":      {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "module": true, "elixir": true, "force": true},
		"c":        {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "prefix": true, "force": true},
		"wasm":     {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "wit": true, "force": true},
		"service":  {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "package": true, "target": true, "force": true},
		"workflow": {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "package": true, "target": true, "force": true},
		"store":    {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "package": true, "target": true, "force": true},
		"protocol": {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "package": true, "target": true, "force": true},
		"cli":      {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "package": true, "target": true, "force": true},
		"client":   {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "package": true, "target": true, "force": true},
		"bundle":   {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "package": true, "target": true, "force": true},
		"ui":       {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "interactive": true, "ui": true, "force": true},
		"swift":    {"experimental-app": true, "profile": true, "modules": true, "importer": true, "o": true, "outdir": true, "namespace": true, "ui": true, "force": true},
	}
	allowed, okProfile := allowedByProfile[profile]
	if !okProfile {
		return fmt.Errorf("unknown faric app -profile %q\n%s", profile, appUsage)
	}
	var badFlags []string
	for k := range setFlags {
		if !allowed[k] {
			badFlags = append(badFlags, "-"+k)
		}
	}
	if len(badFlags) > 0 {
		sort.Strings(badFlags)
		return fmt.Errorf("faric app -profile %s does not support %s", profile, strings.Join(badFlags, ", "))
	}
	if profile == "otp" {
		if output != "" && output != "-" && filepath.Ext(output) != ".erl" {
			return errors.New("expected a .erl output file")
		}
		if elixirOut != "" && filepath.Ext(elixirOut) != ".ex" {
			return errors.New("faric app -elixir requires a .ex output path")
		}
		if elixirOut != "" && outdir != "" {
			return errors.New("choose either -elixir or -outdir, not both for -profile otp")
		}
	}
	switch profile {
	case "service", "workflow", "store", "protocol", "cli", "client", "bundle":
		if goTargetStr != "" && goTargetStr != string(caps.TargetGoApp) && goTargetStr != string(caps.TargetGoLib) {
			return fmt.Errorf("faric app -target for -profile %s must be go_app or go_lib (got %q)", profile, goTargetStr)
		}
		if outdir == "" && filepath.Ext(output) != ".json" {
			return fmt.Errorf("faric app -profile %s emits multiple files and requires -outdir dir or -o manifest.json", profile)
		}
	}

	file := fs.Arg(0)
	src, err := readAppSource(file)
	if err != nil {
		return err
	}
	if !frontend.IsApplication(src) {
		return fmt.Errorf("%s: F5-TARGET: faric app requires a fari 5 export application source file", file)
	}
	compRes, diags := frontend.Compile(file, src)
	if diags.HasErrors() || compRes == nil || compRes.Program == nil {
		return fmt.Errorf("%s: %s", file, diags.Error())
	}
	prog := compRes.Program
	if importerID != "" {
		if _, err := modules.DescribeApplication(importerID, prog); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	if depErr := checkApplicationDependencies(prog, importerID, "-importer", modulesDir, false); depErr != nil {
		return fmt.Errorf("%s: %w", file, depErr)
	}

	switch profile {
	case "go":
		target := caps.TargetGoApp
		if goTargetStr != "" {
			switch caps.TargetKind(goTargetStr) {
			case caps.TargetGoApp, caps.TargetGoLib:
				target = caps.TargetKind(goTargetStr)
			default:
				return fmt.Errorf("faric app -target for -profile go must be go_app or go_lib (got %q)", goTargetStr)
			}
		}
		pkg := pkgName
		if pkg == "" {
			pkg = sanitizePkgOrMod(prog.Module, "app")
		}
		out, emitErr := emitgo.Emit(prog, emitgo.Options{Package: pkg, Target: target, Verified: compRes.Verify})
		if emitErr != nil {
			return fmt.Errorf("%s: %w", file, emitErr)
		}
		if outdir != "" {
			return writeBundleDirMode(outdir, map[string][]byte{pkg + ".go": out.Code}, force)
		}
		return writeCodeOutputMode(output, ".go", out.Code, 0o600, force)

	case "js":
		out, emitErr := emitjs.Emit(prog, emitjs.Options{Verified: compRes.Verify})
		if emitErr != nil {
			return fmt.Errorf("%s: %w", file, emitErr)
		}
		base := sanitizePkgOrMod(prog.Module, "app")
		if outdir != "" {
			files := map[string][]byte{base + ".mjs": out.JS}
			if len(out.DTS) > 0 {
				files[base+".d.ts"] = out.DTS
			}
			return writeBundleDirMode(outdir, files, force)
		}
		if emitDTS {
			if output == "" || output == "-" {
				return errors.New("faric app -profile js -dts requires -o file.mjs or -outdir dir")
			}
			if filepath.Ext(output) != ".mjs" {
				return errors.New("expected a .mjs output file with -dts")
			}
			dtsPath := strings.TrimSuffix(output, ".mjs") + ".d.ts"
			return writeSiblingFilesMode([]siblingFile{
				{path: output, data: out.JS},
				{path: dtsPath, data: out.DTS},
			}, 0o600, force)
		}
		return writeCodeOutputMode(output, ".mjs", out.JS, 0o600, force)

	case "python":
		out, emitErr := emitpy.Emit(prog, emitpy.Options{Verified: compRes.Verify})
		if emitErr != nil {
			return fmt.Errorf("%s: %w", file, emitErr)
		}
		base := sanitizePkgOrMod(prog.Module, "app")
		if outdir != "" {
			files := map[string][]byte{base + ".py": out.Py}
			if len(out.Pyi) > 0 {
				files[base+".pyi"] = out.Pyi
			}
			return writeBundleDirMode(outdir, files, force)
		}
		if emitStubs {
			if output == "" || output == "-" {
				return errors.New("faric app -profile python -stubs requires -o file.py or -outdir dir")
			}
			if filepath.Ext(output) != ".py" {
				return errors.New("expected a .py output file with -stubs")
			}
			pyiPath := strings.TrimSuffix(output, ".py") + ".pyi"
			return writeSiblingFilesMode([]siblingFile{
				{path: output, data: out.Py},
				{path: pyiPath, data: out.Pyi},
			}, 0o600, force)
		}
		return writeCodeOutputMode(output, ".py", out.Py, 0o600, force)

	case "c":
		out, emitErr := emitc.Emit(prog, emitc.Options{Prefix: cPrefix, Verified: compRes.Verify})
		if emitErr != nil {
			return fmt.Errorf("%s: %w", file, emitErr)
		}
		base := sanitizePkgOrMod(prog.Module, "app")
		if outdir != "" {
			files := map[string][]byte{
				base + ".c": out.Source,
				base + ".h": out.Header,
			}
			return writeBundleDirMode(outdir, files, force)
		}
		if output == "" || output == "-" {
			_, err := os.Stdout.Write(out.Source)
			return err
		}
		if filepath.Ext(output) != ".c" {
			return errors.New("expected a .c output file")
		}
		hdrPath := strings.TrimSuffix(output, ".c") + ".h"
		return writeSiblingFilesMode([]siblingFile{
			{path: output, data: out.Source},
			{path: hdrPath, data: out.Header},
		}, 0o600, force)

	case "wasm":
		out, emitErr := emitwasm.Emit(prog, emitwasm.Options{Verified: compRes.Verify})
		if emitErr != nil {
			return fmt.Errorf("%s: %w", file, emitErr)
		}
		base := sanitizePkgOrMod(prog.Module, "app")
		if outdir != "" {
			files := map[string][]byte{base + ".wasm": out.Wasm}
			if len(out.WIT) > 0 {
				files[base+".wit"] = out.WIT
			}
			return writeBundleDirMode(outdir, files, force)
		}
		if emitWIT {
			if output == "" || output == "-" {
				return errors.New("faric app -profile wasm -wit requires -o file.wasm or -outdir dir")
			}
			if filepath.Ext(output) != ".wasm" {
				return errors.New("expected a .wasm output file with -wit")
			}
			witPath := strings.TrimSuffix(output, ".wasm") + ".wit"
			return writeSiblingFilesMode([]siblingFile{
				{path: output, data: out.Wasm},
				{path: witPath, data: out.WIT},
			}, 0o600, force)
		}
		return writeCodeOutputMode(output, ".wasm", out.Wasm, 0o600, force)

	case "otp":
		erlMod := modName
		if erlMod == "" && output != "" && output != "-" {
			erlMod = strings.TrimSuffix(filepath.Base(output), filepath.Ext(output))
		}
		if erlMod == "" {
			erlMod = sanitizePkgOrMod(prog.Module, "fari_app")
		}
		out, emitErr := emitotp.Emit(prog, emitotp.Options{Module: erlMod, Verified: compRes.Verify})
		if emitErr != nil {
			return fmt.Errorf("%s: %w", file, emitErr)
		}
		hasSupervisors := len(out.Supervisors) > 0
		if hasSupervisors && (out.SupervisorModule == "" || len(out.SupervisorErlang) == 0) {
			return fmt.Errorf("%s: OTP supervisor output is missing for declared supervisors", file)
		}
		if outdir != "" {
			files := map[string][]byte{
				out.Module + ".erl": out.Erlang,
			}
			if len(out.SupervisorErlang) > 0 && out.SupervisorModule != "" {
				files[out.SupervisorModule+".erl"] = out.SupervisorErlang
			}
			if len(out.Elixir) > 0 {
				files[out.Module+"_client.ex"] = out.Elixir
			}
			return writeBundleDirMode(outdir, files, force)
		}
		if hasSupervisors {
			if output == "" || output == "-" {
				return errors.New("faric app -profile otp with declared supervisors emits multiple Erlang modules and requires -outdir dir or -o file.erl")
			}
			if filepath.Ext(output) != ".erl" {
				return errors.New("expected a .erl output file")
			}
			supPath := filepath.Join(filepath.Dir(output), out.SupervisorModule+".erl")
			siblings := []siblingFile{
				{path: output, data: out.Erlang},
				{path: supPath, data: out.SupervisorErlang},
			}
			if elixirOut != "" {
				siblings = append(siblings, siblingFile{path: elixirOut, data: out.Elixir})
			}
			return writeSiblingFilesMode(siblings, 0o600, force)
		}
		if elixirOut != "" {
			if strings.TrimSpace(elixirOut) == "" || elixirOut == "-" || strings.ContainsRune(elixirOut, 0) {
				return fmt.Errorf("invalid -elixir output path %q", elixirOut)
			}
			return writePrimaryAndCompanion(output, ".erl", out.Erlang, elixirOut, out.Elixir, 0o600, force)
		}
		return writeCodeOutputMode(output, ".erl", out.Erlang, 0o600, force)

	case "service", "workflow", "store", "protocol", "cli", "client", "bundle":
		target := caps.TargetGoApp
		if goTargetStr != "" {
			target = caps.TargetKind(goTargetStr)
		}
		pkg := pkgName
		if pkg == "" {
			pkg = sanitizePkgOrMod(prog.Module, "app")
		}
		opts := profiles.Options{
			PackageName: pkg,
			Target:      target,
		}
		var bundle *profiles.Bundle
		var pDiags ir.DiagList
		if profile == "bundle" {
			bundle, pDiags = profiles.Generate(prog, opts)
		} else {
			profKind, pErr := profiles.ParseProfile(profile)
			if pErr != nil {
				return fmt.Errorf("%s: %w", file, pErr)
			}
			bundle, pDiags = profiles.GenerateProfile(prog, profKind, opts)
		}
		if pDiags.HasErrors() {
			return fmt.Errorf("%s: %s", file, pDiags.Error())
		}
		if outdir != "" {
			if !force {
				return bundle.WriteToDir(outdir)
			}
			files := make(map[string][]byte, len(bundle.Files))
			for _, gf := range bundle.Files {
				files[gf.Path] = gf.Content
			}
			return writeBundleDirMode(outdir, files, true)
		}
		if filepath.Ext(output) == ".json" {
			manifestBytes, mErr := json.MarshalIndent(bundle.Manifest, "", "  ")
			if mErr != nil {
				return mErr
			}
			return writeCodeOutputMode(output, ".json", append(manifestBytes, '\n'), 0o600, force)
		}
		return fmt.Errorf("faric app -profile %s emits multiple files and requires -outdir dir or -o manifest.json", profile)

	case "ui":
		out, uiErr := ui.CompileWebUI(prog, ui.CompileOptions{
			UIName:           uiName,
			AllowInteractive: interactive,
		})
		if uiErr != nil {
			return fmt.Errorf("%s: %w", file, uiErr)
		}
		if outdir != "" {
			files := map[string][]byte{}
			for k, v := range out.Files {
				files[k] = v
			}
			if len(files) == 0 {
				files["index.html"] = out.HTML
			}
			return writeBundleDirMode(outdir, files, force)
		}
		if len(out.Files) > 1 {
			return errors.New("faric app -profile ui with CSS/JS assets requires -outdir dir")
		}
		return writeCodeOutputMode(output, ".html", out.HTML, 0o600, force)

	case "swift":
		out, swErr := ui.CompileSwiftUI(prog, ui.SwiftUIOptions{
			UIName:    uiName,
			Namespace: namespace,
		})
		if swErr != nil {
			return fmt.Errorf("%s: %w", file, swErr)
		}
		if outdir != "" {
			base := sanitizePkgOrMod(out.UIName, "AppUI")
			return writeBundleDirMode(outdir, map[string][]byte{base + ".swift": out.Swift}, force)
		}
		return writeCodeOutputMode(output, ".swift", out.Swift, 0o644, force)

	default:
		return fmt.Errorf("unknown faric app -profile %q\n%s", profile, appUsage)
	}
}

type testReport struct {
	Schema     string                    `json:"schema"`
	Module     string                    `json:"module"`
	Seed       uint64                    `json:"seed"`
	Passed     bool                      `json:"passed"`
	Status     string                    `json:"status,omitempty"`
	Error      string                    `json:"error,omitempty"`
	Scenarios  []*harness.ScenarioResult `json:"scenarios,omitempty"`
	Properties []*harness.PropertyResult `json:"properties,omitempty"`
}

func preflightOutputFile(path, wantExt string) error {
	if path == "" || path == "-" {
		return nil
	}
	if strings.ContainsRune(path, 0) {
		return fmt.Errorf("invalid output path %q", path)
	}
	if wantExt != "" && filepath.Ext(path) != wantExt {
		return fmt.Errorf("expected a %s output file", wantExt)
	}
	parent := filepath.Dir(path)
	st, err := os.Stat(parent)
	if err != nil {
		return err
	}
	if !st.IsDir() {
		return fmt.Errorf("output parent %q is not a directory", parent)
	}
	if _, err := os.Lstat(path); err == nil {
		return &os.PathError{Op: "open", Path: path, Err: os.ErrExist}
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

// parseTestTargets reads a -targets list, dropping repeats.
func parseTestTargets(cmd, list string, known []harness.TargetKind) ([]harness.TargetKind, error) {
	var parsed []harness.TargetKind
	seen := map[harness.TargetKind]bool{}
	for _, tok := range strings.Split(list, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			return nil, fmt.Errorf("invalid empty entry in %s -targets %q", cmd, list)
		}
		tk := harness.TargetKind(tok)
		if !slices.Contains(known, tk) {
			names := make([]string, len(known))
			for i, k := range known {
				names[i] = string(k)
			}
			return nil, fmt.Errorf("unknown %s target %q (want %s)", cmd, tok, strings.Join(names, ", "))
		}
		if !seen[tk] {
			seen[tk] = true
			parsed = append(parsed, tk)
		}
	}
	return parsed, nil
}

func runTestCommand(args []string, presetSet, presetVal bool, stderr io.Writer) error {
	fs := flag.NewFlagSet("faric test", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		experimental bool
		seed         uint64
		targetsStr   string
		specFile     string
		shrinkMax    int
		modulesDir   string
		importerID   string
		runnersDir   string
		jsonOut      bool
		output       string
	)
	fs.BoolVar(&experimental, "experimental-app", presetVal, "opt in to Fari 5 application profile (or set FARI_EXPERIMENTAL_APP=1)")
	fs.Uint64Var(&seed, "seed", 1, "deterministic seed for generators and properties")
	fs.StringVar(&targetsStr, "targets", "eval", "comma-separated test targets: eval,go,python,js,otp")
	fs.StringVar(&specFile, "spec", "", "optional standalone P7 spec DSL file to merge into the program")
	fs.IntVar(&shrinkMax, "shrink-max", 32, "maximum delta-debugging shrink iterations on failure")
	fs.StringVar(&modulesDir, "modules", "", "directory containing pinned dependency interfaces and sources")
	fs.StringVar(&importerID, "importer", "", "logical Go import path of this application (required when importing internal/ packages)")
	fs.StringVar(&runnersDir, "runners-dir", "", "optional directory to emit standalone P7 Go/Python/JS/OTP runners")
	fs.BoolVar(&jsonOut, "json", false, "emit machine-readable JSON test report")
	fs.StringVar(&output, "o", "", "write JSON report to file (.json) or '-' for stdout")

	if err := fs.Parse(args); err != nil {
		return err
	}
	setFlags := map[string]bool{}
	fs.Visit(func(f *flag.Flag) {
		setFlags[f.Name] = true
	})
	if !isExperimentalAppEnabled(presetSet || setFlags["experimental-app"], experimental) {
		return errors.New("F5-TARGET: faric test requires -experimental-app or FARI_EXPERIMENTAL_APP=1")
	}
	for _, pair := range []struct {
		name string
		val  string
	}{
		{"targets", targetsStr},
		{"spec", specFile},
		{"modules", modulesDir},
		{"importer", importerID},
		{"runners-dir", runnersDir},
		{"o", output},
	} {
		if setFlags[pair.name] && strings.TrimSpace(pair.val) == "" {
			return fmt.Errorf("faric test -%s requires a nonempty value", pair.name)
		}
	}
	if runnersDir == "-" {
		return errors.New("faric test -runners-dir requires a directory path, not '-'")
	}
	if shrinkMax < 0 {
		return fmt.Errorf("faric test -shrink-max must be >= 0 (got %d)", shrinkMax)
	}
	if err := preflightOutputFile(output, ".json"); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New(testUsage)
	}

	parsedTargets, err := parseTestTargets("faric test", targetsStr, harness.AllSupportedTargets())
	if err != nil {
		return err
	}

	file := fs.Arg(0)
	src, err := readAppSource(file)
	if err != nil {
		return err
	}
	if !frontend.IsApplication(src) {
		return fmt.Errorf("%s: F5-TARGET: faric test requires a fari 5 export application source file", file)
	}
	prog, _, _, err := harness.CompileFariSource(file, src)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	if importerID != "" {
		if _, err := modules.DescribeApplication(importerID, prog); err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	if depErr := checkApplicationDependencies(prog, importerID, "-importer", modulesDir, false); depErr != nil {
		return fmt.Errorf("%s: %w", file, depErr)
	}

	givensByScenario := map[string][]harness.GivenBinding{}
	if specFile != "" {
		specBytes, readErr := os.ReadFile(specFile)
		if readErr != nil {
			return readErr
		}
		dsl, dslErr := harness.CompileSpecDSL(specFile, string(specBytes), prog)
		if dslErr != nil {
			return fmt.Errorf("%s: %w", specFile, dslErr)
		}
		if dsl.Program != nil {
			prog = dsl.Program
		}
		for _, ps := range dsl.Scenarios {
			givensByScenario[ps.Spec.Name] = ps.Givens
		}
	}

	if len(prog.Scenarios) == 0 && len(prog.Properties) == 0 {
		const noTestMsg = "no scenarios or properties found to execute"
		rep := testReport{
			Schema: "fari.test/1",
			Module: prog.Module,
			Seed:   seed,
			Passed: false,
			Status: "no_tests",
			Error:  noTestMsg,
		}
		if jsonOut || output != "" {
			raw, mErr := json.MarshalIndent(rep, "", "  ")
			if mErr != nil {
				return mErr
			}
			raw = append(raw, '\n')
			if output != "" && output != "-" {
				if err := writeCodeOutput(output, ".json", raw, 0o600); err != nil {
					return err
				}
			} else if _, wErr := os.Stdout.Write(raw); wErr != nil {
				return wErr
			}
		} else {
			fmt.Fprintf(os.Stdout, "NO TESTS %s (0 scenarios, 0 properties)\n", prog.Module)
		}
		return fmt.Errorf("faric test %s: %s", prog.Module, noTestMsg)
	}

	var runnerFiles map[string][]byte
	if runnersDir != "" {
		otpMod := sanitizePkgOrMod(prog.Module, "fari_app")
		rb, rErr := harness.EmitRunners(prog, harness.RunnerOptions{
			GoPackage: sanitizePkgOrMod(prog.Module, "app"),
			OTPModule: otpMod,
			Seed:      seed,
		})
		if rErr != nil {
			return fmt.Errorf("%s: emit runners: %w", file, rErr)
		}
		runnerFiles = rb.Files()
	}

	runOpts := &harness.RunOptions{
		Targets:        parsedTargets,
		Seed:           seed,
		ShrinkMaxSteps: shrinkMax,
	}
	rep := testReport{
		Schema: "fari.test/1",
		Module: prog.Module,
		Seed:   seed,
		Passed: true,
		Status: "pass",
	}

	var failures []string
	for _, sc := range prog.Scenarios {
		res, sErr := harness.RunScenario(prog, sc, givensByScenario[sc.Name], runOpts)
		if sErr != nil {
			return fmt.Errorf("scenario %s: %w", sc.Name, sErr)
		}
		rep.Scenarios = append(rep.Scenarios, res)
		if !res.Passed {
			rep.Passed = false
			failures = append(failures, fmt.Sprintf("scenario %s failed: %s", sc.Name, res.Error))
		}
	}

	for _, prop := range prog.Properties {
		pres, pErr := harness.RunProperty(prog, prop, seed, runOpts)
		if pErr != nil {
			return fmt.Errorf("property %s: %w", prop.Name, pErr)
		}
		rep.Properties = append(rep.Properties, pres)
		if !pres.Passed {
			rep.Passed = false
			failures = append(failures, fmt.Sprintf("property %s failed (seed=%d): %s", prop.Name, pres.Seed, pres.Error))
		}
	}
	if !rep.Passed {
		rep.Status = "fail"
		rep.Error = strings.Join(failures, "; ")
	}

	var reportInfo os.FileInfo
	if jsonOut || output != "" {
		raw, mErr := json.MarshalIndent(rep, "", "  ")
		if mErr != nil {
			return mErr
		}
		raw = append(raw, '\n')
		if output != "" && output != "-" {
			if err := preflightOutputFile(output, ".json"); err != nil {
				return err
			}
			var wErr error
			reportInfo, wErr = artifacts.Create(output, 0o600, func(w io.Writer) error {
				_, e := w.Write(raw)
				return e
			})
			if wErr != nil {
				return wErr
			}
		} else {
			if _, wErr := os.Stdout.Write(raw); wErr != nil {
				return wErr
			}
		}
	} else {
		for _, sr := range rep.Scenarios {
			status := "PASS"
			if !sr.Passed {
				status = "FAIL"
			}
			fmt.Fprintf(os.Stdout, "%s scenario %s\n", status, sr.Scenario)
		}
		for _, pr := range rep.Properties {
			status := "PASS"
			if !pr.Passed {
				status = "FAIL"
			}
			fmt.Fprintf(os.Stdout, "%s property %s cases=%d seed=%d\n", status, pr.Property, pr.CasesRun, pr.Seed)
		}
	}

	if runnersDir != "" {
		var runnersErr error
		if reportInfo != nil {
			defer artifacts.RemoveOnError(output, reportInfo, &runnersErr)
		}
		runnersErr = writeBundleDir(runnersDir, runnerFiles)
		if runnersErr != nil {
			return runnersErr
		}
	}

	if !rep.Passed {
		return errors.New(strings.Join(failures, "; "))
	}
	return nil
}

func runAssessCommand(args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("faric assess", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		rootPath       string
		workspace      bool
		targetStr      string
		langStr        string
		untracked      bool
		exclWorktrees  bool
		privateRepoStr string
		evidenceFile   string
		jsonOut        bool
		output         string
	)
	fs.StringVar(&rootPath, "root", "", "repository or workspace root directory (defaults to positional dir or '.')")
	fs.BoolVar(&workspace, "workspace", false, "force scanning child git repositories under root")
	fs.StringVar(&targetStr, "target", string(assess.ProfileAll), "assessment target perspective: all|fari50|app")
	fs.StringVar(&langStr, "lang", "", "comma-separated languages to include (go,python,js,ts,css,html,fari)")
	fs.BoolVar(&untracked, "include-untracked", false, "include non-ignored untracked files via git ls-files")
	fs.BoolVar(&exclWorktrees, "exclude-duplicate-worktrees", true, "omit linked git worktrees sharing git-common-dir")
	fs.StringVar(&privateRepoStr, "private-repo", "", "comma-separated private repository names to exclude from public subset")
	fs.StringVar(&evidenceFile, "evidence", "", "optional JSON file containing []assess.EvidencePin")
	fs.BoolVar(&jsonOut, "json", false, "emit canonical JSON manifest (default Markdown)")
	fs.StringVar(&output, "o", "", "output path (.json for -json, .md for Markdown)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() > 1 {
		return errors.New(assessUsage)
	}
	if rootPath == "" {
		if fs.NArg() == 1 {
			rootPath = fs.Arg(0)
		} else {
			rootPath = "."
		}
	} else if fs.NArg() == 1 {
		return errors.New("specify either -root or a positional directory, not both")
	}

	var targetProf assess.TargetProfile
	switch strings.ToLower(strings.TrimSpace(targetStr)) {
	case "", string(assess.ProfileAll):
		targetProf = assess.ProfileAll
	case "fari50", string(assess.ProfileFari50):
		targetProf = assess.ProfileFari50
	case "app", string(assess.ProfileApp):
		targetProf = assess.ProfileApp
	default:
		return fmt.Errorf("faric assess -target must be all, fari50, or app (got %q)", targetStr)
	}

	var langs []string
	for _, tok := range strings.Split(langStr, ",") {
		if tok = strings.TrimSpace(tok); tok != "" {
			langs = append(langs, tok)
		}
	}
	var privRepos []string
	for _, tok := range strings.Split(privateRepoStr, ",") {
		if tok = strings.TrimSpace(tok); tok != "" {
			privRepos = append(privRepos, tok)
		}
	}

	var pins []assess.EvidencePin
	if evidenceFile != "" {
		rawPins, err := os.ReadFile(evidenceFile)
		if err != nil {
			return err
		}
		if err := json.Unmarshal(rawPins, &pins); err != nil {
			return fmt.Errorf("decode -evidence %s: %w", evidenceFile, err)
		}
	}

	excl := exclWorktrees
	manifest, err := assess.Assess(assess.Options{
		RootPath:                  rootPath,
		WorkspaceMode:             workspace,
		Target:                    targetProf,
		Languages:                 langs,
		ExcludeDuplicateWorktrees: &excl,
		PrivateRepos:              privRepos,
		IncludeUntracked:          untracked,
		EvidencePins:              pins,
	})
	if err != nil {
		return err
	}

	if jsonOut || filepath.Ext(output) == ".json" {
		raw, mErr := assess.MarshalCanonicalJSON(manifest)
		if mErr != nil {
			return mErr
		}
		if len(raw) == 0 || raw[len(raw)-1] != '\n' {
			raw = append(raw, '\n')
		}
		return writeCodeOutput(output, ".json", raw, 0o600)
	}
	md := assess.FormatMarkdown(manifest)
	return writeCodeOutput(output, ".md", []byte(md), 0o600)
}

func formatAppExplain(rep *ir.ExplainReport) string {
	var b strings.Builder
	fmt.Fprintf(&b, "abi: %s\n", rep.ABI)
	fmt.Fprintf(&b, "module: %s\n", rep.Module)
	fmt.Fprintf(&b, "source_digest: %s\n", rep.SourceDigest)
	fmt.Fprintf(&b, "canonical_source_digest: %s\n", rep.CanonicalSourceDigest)
	fmt.Fprintf(&b, "interface_digest: %s\n", rep.InterfaceDigest)
	fmt.Fprintf(&b, "plan_digest: %s\n", rep.PlanDigest)
	if len(rep.Imports) > 0 {
		fmt.Fprintf(&b, "imports:\n")
		for _, imp := range rep.Imports {
			fmt.Fprintf(&b, "  %s: %s\n", imp.Module, imp.InterfaceDigest)
		}
	}
	if len(rep.TypeBounds) > 0 {
		keys := make([]string, 0, len(rep.TypeBounds))
		for k := range rep.TypeBounds {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintf(&b, "type_bounds:\n")
		for _, k := range keys {
			fmt.Fprintf(&b, "  %s: %s\n", k, rep.TypeBounds[k])
		}
	}
	if len(rep.InferredEffects) > 0 {
		keys := make([]string, 0, len(rep.InferredEffects))
		for k := range rep.InferredEffects {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		fmt.Fprintf(&b, "inferred_effects:\n")
		for _, k := range keys {
			fmt.Fprintf(&b, "  %s: %s\n", k, rep.InferredEffects[k])
		}
	}
	if len(rep.BoundedLoops) > 0 {
		fmt.Fprintf(&b, "bounded_loops: %d\n", len(rep.BoundedLoops))
	}
	if len(rep.Checkpoints) > 0 {
		fmt.Fprintf(&b, "checkpoints: %d\n", len(rep.Checkpoints))
	}
	if m8 := buildAppMillion8Explain(rep); m8 != nil {
		fmt.Fprintf(&b, "uses_million8: %t\n", m8.UsesMillion8)
		fmt.Fprintf(&b, "million8_word_bytes: %d\n", m8.WordBytes)
		fmt.Fprintf(&b, "million8_max_id: %d\n", m8.MaxID)
		if len(m8.Schemas) > 0 {
			fmt.Fprintf(&b, "million8_schemas:\n")
			for _, s := range m8.Schemas {
				fmt.Fprintf(&b, "  %s: domain=%d family=%s schema_digest=%s bundle_digest=%s words=%d..%d timing=%s lookahead=%d rounding=%s\n",
					s.ID, s.Domain, s.Family, s.SchemaDigest, s.BundleDigest, s.MinWords, s.MaxWords, s.Timing, s.LookaheadFrames, s.Rounding)
			}
		}
		fmt.Fprintf(&b, "backend_support: supported=%s unsupported=%s\n",
			strings.Join(m8.BackendSupport.Supported, ","),
			strings.Join(m8.BackendSupport.Unsupported, ","))
	}
	return b.String()
}

func isInternalModulePath(modPath string) bool {
	return strings.LastIndex(modPath+"/", "/internal/") >= 0
}

func checkApplicationDependencies(prog *ir.Program, importerID, importerFlagName, moduleRoot string, interfacesOnly bool) error {
	if prog == nil || len(prog.Imports) == 0 {
		return nil
	}
	if moduleRoot == "" {
		return errors.New("application imports require -modules directory")
	}
	if importerFlagName == "" {
		importerFlagName = "-importer"
	}
	for _, imp := range prog.Imports {
		if importerID == "" && isInternalModulePath(imp.Module) {
			return fmt.Errorf("import %q uses an internal package and requires an explicit %s Go import path", imp.Module, importerFlagName)
		}
	}
	if importerID == "" {
		// Non-internal imports only: use a reserved RFC 2606 .invalid placeholder
		// that carries no internal/ authority over any real module tree.
		importerID = "anonymous.invalid/app/" + sanitizePkgOrMod(prog.Module, "app")
	}
	root, openErr := os.OpenRoot(moduleRoot)
	if openErr != nil {
		return openErr
	}
	defer root.Close()
	for _, imp := range prog.Imports {
		digest := strings.TrimPrefix(imp.InterfaceDigest, "sha256:")
		pin := modules.Pin{Module: imp.Module, Digest: digest}
		wantSrc := strings.TrimPrefix(imp.SourceDigest, "sha256:")
		if interfacesOnly {
			iface, err := modules.VerifyApplicationInterface(root.FS(), importerID, pin)
			if err != nil {
				return fmt.Errorf("import %q interface verification failed: %w", imp.Module, err)
			}
			if wantSrc != "" && iface.SourceDigest != wantSrc {
				return fmt.Errorf("import %q source digest mismatch: expected %s, got %s", imp.Module, wantSrc, iface.SourceDigest)
			}
			continue
		}
		depProg, err := modules.LoadApplication(root.FS(), importerID, pin)
		if err != nil {
			return fmt.Errorf("import %q verification failed: %w", imp.Module, err)
		}
		if wantSrc != "" && ir.ComputeSourceDigest(depProg) != wantSrc {
			return fmt.Errorf("import %q source digest mismatch: expected %s, got %s", imp.Module, wantSrc, ir.ComputeSourceDigest(depProg))
		}
	}
	return nil
}
