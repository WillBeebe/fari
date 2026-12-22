package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/modules"
	"github.com/WillBeebe/fari/wire/fari5app/assess"
	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitjs"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/emitpy"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/harness"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	"github.com/WillBeebe/fari/wire/fari5app/profiles"
	"github.com/WillBeebe/fari/wire/fari5app/ui"
	artifacts "github.com/WillBeebe/fari/wire/internal/output"
	"github.com/WillBeebe/fari/wire/score"
)

const appUsage = `usage: faric app -experimental-app -caps-json [-o matrix.json]
       faric app -experimental-app -profile go|js|python|otp|service|workflow|store|protocol|cli|client|ui|swift [-o file | -outdir dir] [-package pkg] [-module name] [-elixir client.ex] [-dts] [-stubs] [-interactive] [-namespace Name] [-target go_app|go_lib] file.fari
(Also enabled with FARI_EXPERIMENTAL_APP=1)`

const testUsage = `usage: faric test [-seed N] [-targets eval,go,python,js,otp] [-spec spec.fari] [-shrink-max N] [-runners-dir dir] [-json] [-o report.json] file.fari`

const assessUsage = `usage: faric assess [-root dir] [-workspace] [-target all|fari50|app] [-lang go,python,...] [-include-untracked] [-exclude-duplicate-worktrees=true|false] [-private-repo name,...] [-evidence pins.json] [-json] [-o report.json|report.md] [dir]`

func isExperimentalAppEnabled(flagVal bool) bool {
	if flagVal {
		return true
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

func writeBundleDir(dir string, files map[string][]byte) error {
	absDir, err := filepath.Abs(dir)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(absDir, 0o755); err != nil {
		return err
	}
	names := make([]string, 0, len(files))
	for k := range files {
		names = append(names, k)
	}
	sort.Strings(names)
	for _, rel := range names {
		clean := filepath.Clean(rel)
		if clean == "." || clean == ".." || filepath.IsAbs(clean) || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("unsafe output path %q", rel)
		}
		dst := filepath.Join(absDir, clean)
		if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
			return err
		}
		if err := writeNew(dst, files[rel], 0o600); err != nil {
			return err
		}
	}
	return nil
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

func runAppCommand(args []string, presetExperimental bool, stderr io.Writer) error {
	fs := flag.NewFlagSet("faric app", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		experimental bool
		capsJSON     bool
		profile      string
		output       string
		outdir       string
		pkgName      string
		modName      string
		elixirOut    string
		emitDTS      bool
		emitStubs    bool
		interactive  bool
		namespace    string
		goTargetStr  string
		uiName       string
	)
	fs.BoolVar(&experimental, "experimental-app", presetExperimental, "opt in to Fari 5 application profile (or set FARI_EXPERIMENTAL_APP=1)")
	fs.BoolVar(&capsJSON, "caps-json", false, "emit machine-readable Target Capability Registry JSON matrix and exit")
	fs.StringVar(&profile, "profile", "go", "target or P4 profile: go|js|python|otp|service|workflow|store|protocol|cli|client|ui|swift")
	fs.StringVar(&output, "o", "", "primary output file path (or '-' for stdout)")
	fs.StringVar(&outdir, "outdir", "", "output directory for multi-file bundles")
	fs.StringVar(&pkgName, "package", "", "package name for emitted Go code")
	fs.StringVar(&modName, "module", "", "module name override for OTP or P4 bundles")
	fs.StringVar(&elixirOut, "elixir", "", "also write Elixir client wrapper (.ex) for -profile otp")
	fs.BoolVar(&emitDTS, "dts", false, "also write sibling .d.ts declarations for -profile js")
	fs.BoolVar(&emitStubs, "stubs", false, "also write sibling .pyi stubs for -profile python")
	fs.BoolVar(&interactive, "interactive", false, "enable interactive mode for -profile ui")
	fs.StringVar(&namespace, "namespace", "", "optional Swift enum namespace for -profile swift")
	fs.StringVar(&goTargetStr, "target", "", "Go target override: go_app or go_lib")
	fs.StringVar(&uiName, "ui", "", "UI declaration name when multiple UIs are present")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if !isExperimentalAppEnabled(experimental) {
		return errors.New("F5-TARGET: faric app requires -experimental-app or FARI_EXPERIMENTAL_APP=1")
	}

	if capsJSON {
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
		return writeCodeOutput(output, ".json", raw, 0o600)
	}

	if fs.NArg() != 1 {
		return errors.New(appUsage)
	}
	if output != "" && outdir != "" {
		return errors.New("choose either -o or -outdir, not both")
	}
	if elixirOut != "" && (profile != "otp" || filepath.Ext(elixirOut) != ".ex") {
		return errors.New("faric app -elixir requires -profile otp and a .ex output path")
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
		out, emitErr := emitgo.Emit(prog, emitgo.Options{Package: pkg, Target: target})
		if emitErr != nil {
			return fmt.Errorf("%s: %w", file, emitErr)
		}
		if outdir != "" {
			return writeBundleDir(outdir, map[string][]byte{pkg + ".go": out.Code})
		}
		return writeCodeOutput(output, ".go", out.Code, 0o600)

	case "js":
		out, emitErr := emitjs.Emit(prog, emitjs.Options{})
		if emitErr != nil {
			return fmt.Errorf("%s: %w", file, emitErr)
		}
		base := sanitizePkgOrMod(prog.Module, "app")
		if outdir != "" {
			files := map[string][]byte{base + ".mjs": out.JS}
			if len(out.DTS) > 0 {
				files[base+".d.ts"] = out.DTS
			}
			return writeBundleDir(outdir, files)
		}
		if emitDTS {
			if output == "" || output == "-" {
				return errors.New("faric app -profile js -dts requires -o file.mjs or -outdir dir")
			}
			if filepath.Ext(output) != ".mjs" {
				return errors.New("expected a .mjs output file with -dts")
			}
			if err := writeCodeOutput(output, ".mjs", out.JS, 0o600); err != nil {
				return err
			}
			dtsPath := strings.TrimSuffix(output, ".mjs") + ".d.ts"
			return writeNew(dtsPath, out.DTS, 0o600)
		}
		return writeCodeOutput(output, ".mjs", out.JS, 0o600)

	case "python":
		out, emitErr := emitpy.Emit(prog, emitpy.Options{})
		if emitErr != nil {
			return fmt.Errorf("%s: %w", file, emitErr)
		}
		base := sanitizePkgOrMod(prog.Module, "app")
		if outdir != "" {
			files := map[string][]byte{base + ".py": out.Py}
			if len(out.Pyi) > 0 {
				files[base+".pyi"] = out.Pyi
			}
			return writeBundleDir(outdir, files)
		}
		if emitStubs {
			if output == "" || output == "-" {
				return errors.New("faric app -profile python -stubs requires -o file.py or -outdir dir")
			}
			if filepath.Ext(output) != ".py" {
				return errors.New("expected a .py output file with -stubs")
			}
			if err := writeCodeOutput(output, ".py", out.Py, 0o600); err != nil {
				return err
			}
			pyiPath := strings.TrimSuffix(output, ".py") + ".pyi"
			return writeNew(pyiPath, out.Pyi, 0o600)
		}
		return writeCodeOutput(output, ".py", out.Py, 0o600)

	case "otp":
		erlMod := modName
		if erlMod == "" && output != "" && output != "-" {
			erlMod = strings.TrimSuffix(filepath.Base(output), filepath.Ext(output))
		}
		if erlMod == "" {
			erlMod = sanitizePkgOrMod(prog.Module, "fari_app")
		}
		out, emitErr := emitotp.Emit(prog, emitotp.Options{Module: erlMod})
		if emitErr != nil {
			return fmt.Errorf("%s: %w", file, emitErr)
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
			return writeBundleDir(outdir, files)
		}
		if elixirOut != "" {
			info, wErr := artifacts.Create(elixirOut, 0o600, func(w io.Writer) error {
				_, e := w.Write(out.Elixir)
				return e
			})
			if wErr != nil {
				return wErr
			}
			var erlErr error
			defer artifacts.RemoveOnError(elixirOut, info, &erlErr)
			erlErr = writeCodeOutput(output, ".erl", out.Erlang, 0o600)
			return erlErr
		}
		return writeCodeOutput(output, ".erl", out.Erlang, 0o600)

	case "service", "workflow", "store", "protocol", "cli", "client":
		profKind, pErr := profiles.ParseProfile(profile)
		if pErr != nil {
			return fmt.Errorf("%s: %w", file, pErr)
		}
		target := caps.TargetGoApp
		if goTargetStr != "" {
			target = caps.TargetKind(goTargetStr)
		}
		pkg := pkgName
		if pkg == "" {
			pkg = sanitizePkgOrMod(prog.Module, "app")
		}
		bundle, pDiags := profiles.GenerateProfile(prog, profKind, profiles.Options{
			PackageName: pkg,
			Target:      target,
		})
		if pDiags.HasErrors() {
			return fmt.Errorf("%s: %s", file, pDiags.Error())
		}
		if outdir != "" {
			return bundle.WriteToDir(outdir)
		}
		if filepath.Ext(output) == ".json" {
			manifestBytes, mErr := json.MarshalIndent(bundle.Manifest, "", "  ")
			if mErr != nil {
				return mErr
			}
			return writeCodeOutput(output, ".json", append(manifestBytes, '\n'), 0o600)
		}
		for _, gf := range bundle.Files {
			if filepath.Ext(gf.Path) == ".go" {
				return writeCodeOutput(output, ".go", gf.Content, 0o600)
			}
		}
		manifestBytes, mErr := json.MarshalIndent(bundle.Manifest, "", "  ")
		if mErr != nil {
			return mErr
		}
		return writeCodeOutput(output, ".json", append(manifestBytes, '\n'), 0o600)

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
			return writeBundleDir(outdir, files)
		}
		return writeCodeOutput(output, ".html", out.HTML, 0o600)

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
			return writeBundleDir(outdir, map[string][]byte{base + ".swift": out.Swift})
		}
		return writeCodeOutput(output, ".swift", out.Swift, 0o644)

	default:
		return fmt.Errorf("unknown faric app -profile %q\n%s", profile, appUsage)
	}
}

type testReport struct {
	Schema     string                    `json:"schema"`
	Module     string                    `json:"module"`
	Seed       uint64                    `json:"seed"`
	Passed     bool                      `json:"passed"`
	Scenarios  []*harness.ScenarioResult `json:"scenarios,omitempty"`
	Properties []*harness.PropertyResult `json:"properties,omitempty"`
}

func runTestCommand(args []string, stderr io.Writer) error {
	fs := flag.NewFlagSet("faric test", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		seed       uint64
		targetsStr string
		specFile   string
		shrinkMax  int
		runnersDir string
		jsonOut    bool
		output     string
	)
	fs.Uint64Var(&seed, "seed", 1, "deterministic seed for generators and properties")
	fs.StringVar(&targetsStr, "targets", "eval", "comma-separated test targets: eval,go,python,js,otp")
	fs.StringVar(&specFile, "spec", "", "optional standalone P7 spec DSL file to merge into the program")
	fs.IntVar(&shrinkMax, "shrink-max", 32, "maximum delta-debugging shrink iterations on failure")
	fs.StringVar(&runnersDir, "runners-dir", "", "optional directory to emit standalone P7 Go/Python/JS/OTP runners")
	fs.BoolVar(&jsonOut, "json", false, "emit machine-readable JSON test report")
	fs.StringVar(&output, "o", "", "write JSON report to file (.json) or '-' for stdout")

	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 1 {
		return errors.New(testUsage)
	}

	var parsedTargets []harness.TargetKind
	for _, tok := range strings.Split(targetsStr, ",") {
		tok = strings.TrimSpace(tok)
		if tok == "" {
			continue
		}
		switch harness.TargetKind(tok) {
		case harness.TargetEval, harness.TargetGo, harness.TargetPython, harness.TargetJS, harness.TargetOTP:
			parsedTargets = append(parsedTargets, harness.TargetKind(tok))
		default:
			return fmt.Errorf("unknown faric test target %q (want eval, go, python, js, otp)", tok)
		}
	}
	if len(parsedTargets) == 0 {
		parsedTargets = []harness.TargetKind{harness.TargetEval}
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
		files := map[string][]byte{}
		for name, content := range rb.GoFiles {
			files[name] = content
		}
		if len(rb.PythonMod) > 0 {
			files[otpMod+".py"] = rb.PythonMod
		}
		if len(rb.PythonScript) > 0 {
			files["harness_test.py"] = rb.PythonScript
		}
		if len(rb.JSMod) > 0 {
			files[otpMod+".mjs"] = rb.JSMod
		}
		if len(rb.JSScript) > 0 {
			files["harness_test.mjs"] = rb.JSScript
		}
		if len(rb.OTPErlangMod) > 0 {
			files[otpMod+".erl"] = rb.OTPErlangMod
		}
		if len(rb.OTPSupMod) > 0 {
			files[otpMod+"_sup.erl"] = rb.OTPSupMod
		}
		if len(rb.OTPRunnerErl) > 0 {
			files["harness_otp_test.erl"] = rb.OTPRunnerErl
		}
		if len(rb.OTPVectorsJSON) > 0 {
			files["otp_vectors.json"] = rb.OTPVectorsJSON
		}
		if err := writeBundleDir(runnersDir, files); err != nil {
			return err
		}
	}

	runOpts := &harness.RunOptions{Targets: parsedTargets}
	rep := testReport{
		Schema: "fari.test/1",
		Module: prog.Module,
		Seed:   seed,
		Passed: true,
	}

	var failures []string
	for _, sc := range prog.Scenarios {
		res, sErr := harness.RunScenario(prog, sc, givensByScenario[sc.Name], runOpts)
		if sErr != nil {
			return fmt.Errorf("scenario %s: %w", sc.Name, sErr)
		}
		if !res.Passed && shrinkMax > 0 && len(sc.Events) > 1 {
			shrunk, _, shrunkRes, shErr := harness.ShrinkScenarioSpec(sc, shrinkMax, func(cand ir.ScenarioSpec) (*harness.ScenarioResult, error) {
				return harness.RunScenario(prog, cand, givensByScenario[sc.Name], runOpts)
			})
			if shErr == nil && shrunkRes != nil && !shrunkRes.Passed {
				res = shrunkRes
				if shrunkRes.Repro == nil {
					res.Error = fmt.Sprintf("%s (shrunk to %d events)", shrunkRes.Error, len(shrunk.Events))
				}
			}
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
		if len(rep.Scenarios) == 0 && len(rep.Properties) == 0 {
			fmt.Fprintf(os.Stdout, "PASS %s (validated; 0 scenarios, 0 properties)\n", prog.Module)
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
		RootPath:                rootPath,
		WorkspaceMode:           workspace,
		Target:                  targetProf,
		Languages:               langs,
		ExcludeDuplicateWorktrees: &excl,
		PrivateRepos:            privRepos,
		IncludeUntracked:        untracked,
		EvidencePins:            pins,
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
	return b.String()
}

func checkApplicationDependencies(prog *ir.Program, importerID, moduleRoot string, interfacesOnly bool) error {
	if moduleRoot == "" {
		return nil
	}
	root, openErr := os.OpenRoot(moduleRoot)
	if openErr != nil {
		return openErr
	}
	defer root.Close()
	if importerID == "" {
		importerID = "example.org/app/" + sanitizePkgOrMod(prog.Module, "app")
	}
	for _, imp := range prog.Imports {
		digest := strings.TrimPrefix(imp.InterfaceDigest, "sha256:")
		pin := modules.Pin{Module: imp.Module, Digest: digest}
		if interfacesOnly {
			if _, err := modules.VerifyApplicationInterface(root.FS(), importerID, pin); err != nil {
				return fmt.Errorf("import %q interface verification failed: %w", imp.Module, err)
			}
			continue
		}
		if _, err := modules.LoadApplication(root.FS(), importerID, pin); err != nil {
			return fmt.Errorf("import %q verification failed: %w", imp.Module, err)
		}
	}
	return nil
}
