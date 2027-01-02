// Command faric checks, emits, builds or runs a Fari source file.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/modules"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	"github.com/WillBeebe/fari/wire/fari5"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/ir"
	artifacts "github.com/WillBeebe/fari/wire/internal/output"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/score"
)

// Release builds set version from the selected tag with -X main.version.
var version = "devel"

const usage = `usage: faric version
       faric media profile | pack WORD | unpack HEX | pin SCHEMA_SHA256
       faric check [-wav source.wav | -o source.fari] file.fari
       faric check|explain|interface [-experimental-app] -module path [-modules dir] [-interfaces-only] file.fari
       faric fmt [-experimental-app] [-o formatted.fari] file.fari
       faric go -module path [-modules dir] -package name [-o file.go] file.fari
       faric erlang [-async [-elixir client.ex]] [-o module.erl] file.fari
       faric c [-prefix fari_] [-h file.h] [-o file.c] [-force] file.fari
       faric wasm [-wit [file.wit]] [-o file.wasm] [-force] file.fari
       faric cabi [-o library.go] file.fari
       faric score [-decision name] [-o score.svg] file.fari
       faric midi [-voices] [-decision name] [-o score.mid] file.fari
       faric check -o source.fari score.mid
       faric explain [-json] file.fari
       faric css [-o file.css] [-force] file.fari
       faric swift [-namespace Name] [-o file.swift] file.fari
       faric js [-format esm|cjs|iife] [-global Name] [-dts [file.d.ts]] [-jsdoc] [-table] [-sourcemap] [-o file.mjs] file.fari
       faric python|py [-package name] [-stubs] [-async] [-route-adapter wsgi|asgi|http] [-optimize-table] [-o file.py] file.fari
       faric web [-mode ssr|hydrate|spa|embed] [-runtime js|wasm|hybrid] [-css file.fari] [-single-file] [-sourcemap] [-outdir dir] [-package name] [-o server.go|app.html] file.fari
       faric table [-o file.json] file.fari
       faric game [-package name | -python | -format cjs|esm [-dts[=file.d.ts]]] [-o file.js|file.mjs|file.go|file.py] file.fari
       faric audio-worklet [-processor name] [-o fari-audio-worklet.mjs]
       faric canvas [-o file.js] file.fari
       faric animation [-o file.js] file.fari
       faric go [-trace] [-o file.go] [-force] file.fari
       faric go -package name [-func Run] [-route /path] [-wav source.wav] [-o file.go] file.fari
       faric go -async -package name [-o file.go] file.fari
       faric go -html -package name [-o file.go] file.fari
       faric go -custody -package name [-o file.go] file.fari
       faric rust [-o file.rs] file.fari
       faric blood [-o directory] file.fari
       faric build [-target both|go|rust] [-o executable] file.fari
       faric run [-target both|go|rust] file.fari [program flags]
       faric app -experimental-app [-caps-json | -profile go|js|python|otp|c|wasm|service|workflow|store|protocol|cli|client|bundle|ui|swift] [-wit] [-prefix name] [-force] [-o file | -outdir dir] [-modules dir] [-importer path] file.fari
       faric test -experimental-app [-seed N] [-targets eval,go,python,js,otp] [-spec spec.fari] [-shrink-max N] [-modules dir] [-importer path] [-runners-dir dir] [-json] [-o report.json] file.fari
       faric hunt -experimental-app [-seed N] [-programs N] [-time 1m] [-targets go,python,js,otp,wasm] [-workers N] [-json] [-outdir dir]
       faric schema -experimental-app [-type Name,...] [-shape] [-decoders go,otp] [-package pkg] [-module name] [-force] [-o file.json | -outdir dir] file.fari
       faric assess [-root dir] [-workspace] [-target all|fari50|app] [-json] [-o report] [dir]

Application profiles and commands (faric app, faric test, faric hunt, faric schema, and fari 5 export application in check|fmt|explain|interface) require -experimental-app or FARI_EXPERIMENTAL_APP=1.
faric assess and all non-application commands work without opt-in.

Commands that read Fari source also accept a Fari WAV. Treat it as code.
-wav contains recoverable source, including comments. Run audio also records inputs and results.
Default build writes executable and executable-rust. Default run compares both.
Fari 5 defaults to Go and reads an offline conversation replay from stdin.
Use -trace with go, build -target go or run -target go for JSON steps on stderr.`

func main() {
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "faric:", err)
		os.Exit(1)
	}
}

func command(args []string) (err error) {
	if len(args) == 0 {
		return errors.New(usage)
	}
	op := args[0]
	if matched, presetVal, parseErr := parseExperimentalPrefix(op); matched {
		if parseErr != nil {
			return parseErr
		}
		if len(args) < 2 {
			return errors.New(usage)
		}
		switch args[1] {
		case "app":
			if err := runAppCommand(args[2:], true, presetVal, os.Stderr); errors.Is(err, flag.ErrHelp) {
				return nil
			} else {
				return err
			}
		case "test":
			if err := runTestCommand(args[2:], true, presetVal, os.Stderr); errors.Is(err, flag.ErrHelp) {
				return nil
			} else {
				return err
			}
		case "hunt":
			if err := runHuntCommand(args[2:], true, presetVal, os.Stderr); errors.Is(err, flag.ErrHelp) {
				return nil
			} else {
				return err
			}
		case "schema":
			if err := runSchemaCommand(args[2:], true, presetVal, os.Stderr); errors.Is(err, flag.ErrHelp) {
				return nil
			} else {
				return err
			}
		case "check", "fmt", "explain", "interface":
			flagArg := "-experimental-app=false"
			if presetVal {
				flagArg = "-experimental-app=true"
			}
			return command(append([]string{args[1], flagArg}, args[2:]...))
		default:
			return fmt.Errorf("-experimental-app applies only to app, test, hunt, schema, check, fmt, explain, or interface (got %q)", args[1])
		}
	}
	switch op {
	case "media":
		return mediaCommand(args[1:], os.Stdout)
	case "version", "--version":
		if len(args) != 1 {
			return errors.New("usage: faric version")
		}
		fmt.Println("faric", version)
		return nil
	case "js":
		return commandJS(args[1:], os.Stdout, os.Stderr)
	case "python", "py":
		if err := pythonCommand(args[1:], os.Stdout, os.Stderr); errors.Is(err, flag.ErrHelp) {
			return nil
		} else {
			return err
		}
	case "web":
		if err := runWebCommand(args[1:], os.Stdout, os.Stderr); errors.Is(err, flag.ErrHelp) {
			return nil
		} else {
			return err
		}
	case "game":
		return RunGameCommand(args[1:], os.Stdout, os.Stderr)
	case "audio-worklet":
		return RunAudioWorkletCommand(args[1:], os.Stdout, os.Stderr)
	case "app":
		if err := runAppCommand(args[1:], false, false, os.Stderr); errors.Is(err, flag.ErrHelp) {
			return nil
		} else {
			return err
		}
	case "test":
		if err := runTestCommand(args[1:], false, false, os.Stderr); errors.Is(err, flag.ErrHelp) {
			return nil
		} else {
			return err
		}
	case "hunt":
		if err := runHuntCommand(args[1:], false, false, os.Stderr); errors.Is(err, flag.ErrHelp) {
			return nil
		} else {
			return err
		}
	case "schema":
		if err := runSchemaCommand(args[1:], false, false, os.Stderr); errors.Is(err, flag.ErrHelp) {
			return nil
		} else {
			return err
		}
	case "assess":
		if err := runAssessCommand(args[1:], os.Stderr); errors.Is(err, flag.ErrHelp) {
			return nil
		} else {
			return err
		}
	}
	fs := flag.NewFlagSet("faric "+op, flag.ContinueOnError)
	var decision string
	var voices bool
	if op == "score" || op == "midi" {
		fs.StringVar(&decision, "decision", "", "decision to play")
	}
	if op == "midi" {
		fs.BoolVar(&voices, "voices", false, "include a track per executed speaker")
	}
	var output, wav, namespace, elixir, cPrefix, headerOut string
	var witFlag optionalPathFlag
	var moduleID, moduleRoot string
	var interfacesOnly, experimentalApp, force bool
	if op == "c" || op == "wasm" || op == "go" || op == "css" {
		fs.BoolVar(&force, "force", false, "overwrite existing output files atomically only when contents change")
	}
	if op == "c" {
		fs.StringVar(&cPrefix, "prefix", "fari_", "identifier prefix for emitted C99 declarations")
		fs.StringVar(&headerOut, "h", "", "also emit C99 header declarations to a .h file")
	}
	if op == "wasm" {
		fs.Var(&witFlag, "wit", "also emit WebAssembly Interface Types (.wit sibling of -o, or explicit -wit=file.wit)")
	}
	if op == "interface" || op == "check" || op == "explain" || op == "go" {
		fs.StringVar(&moduleID, "module", "", "logical Go import path for the Fari module")
		fs.StringVar(&moduleRoot, "modules", "", "directory containing pinned dependency interfaces and sources")
	}
	if op == "check" || op == "explain" {
		fs.BoolVar(&interfacesOnly, "interfaces-only", false, "check against pinned interfaces without loading dependency bodies")
	}
	if op == "check" || op == "fmt" || op == "explain" || op == "interface" {
		fs.BoolVar(&experimentalApp, "experimental-app", false, "opt in to Fari 5 application profile (or set FARI_EXPERIMENTAL_APP=1)")
	}
	var cssFiles []string
	var trace, jsonOut, html, custody, explicitTarget, async bool
	if op == "go" || op == "erlang" {
		fs.BoolVar(&async, "async", false, "emit a Fari 4 typed asynchronous actor")
	}
	if op == "erlang" {
		fs.StringVar(&elixir, "elixir", "", "also emit an Elixir client for the -async server")
	}
	if op == "swift" {
		fs.StringVar(&namespace, "namespace", "", "wrap emitted Swift declarations inside a Swift enum namespace")
	}
	if op == "explain" {
		fs.BoolVar(&jsonOut, "json", false, "emit machine-readable JSON explanation")
	}
	if op == "go" || op == "run" || op == "build" {
		fs.BoolVar(&trace, "trace", false, "emit source steps in the Go executable")
	}
	if op == "check" || op == "go" {
		fs.StringVar(&wav, "wav", "", "write recoverable source audio without executing the program")
	}
	var library compiler.GoLibraryOptions
	if op == "go" {
		fs.BoolVar(&html, "html", false, "emit a Fari 4 HTML surface package")
		fs.BoolVar(&custody, "custody", false, "emit a Fari 4 Go custody driver package")
		fs.StringVar(&library.Package, "package", "", "emit an importable Go package")
		fs.StringVar(&library.Function, "func", "Run", "Go library function name")
		fs.StringVar(&library.Route, "route", "", "Fari route to return from the Go function")
	}
	target := "both"
	if op == "build" || op == "run" {
		fs.StringVar(&target, "target", "both", "both, go or rust")
	}
	switch op {
	case "-h", "--help", "help":
		fmt.Println(usage)
		return nil
	case "interface", "c", "wasm", "cabi", "erlang", "score", "midi", "build", "go", "rust", "blood", "css", "swift", "table", "canvas", "animation":
		fs.StringVar(&output, "o", "", "output path")
		if op == "build" {
			fs.Func("css", "compile and embed a Fari stylesheet .fari file (repeatable)", func(v string) error {
				if strings.TrimSpace(v) == "" {
					return errors.New("empty -css path")
				}
				cssFiles = append(cssFiles, v)
				return nil
			})
		}
	case "fmt":
		fs.StringVar(&output, "o", "", "write formatted Fari 5 source to a new .fari file")
	case "check":
		fs.StringVar(&output, "o", "", "write the checked source bytes to a new .fari file")
	case "explain":
	case "run":
		fs.Func("css", "compile and embed a Fari stylesheet .fari file (repeatable)", func(v string) error {
			if strings.TrimSpace(v) == "" {
				return errors.New("empty -css path")
			}
			cssFiles = append(cssFiles, v)
			return nil
		})
	default:
		return errors.New(usage)
	}
	parseArgs := args[1:]
	if op == "wasm" {
		parseArgs = normalizeOptionalPathArgs(parseArgs, "wit")
	}
	if err := fs.Parse(parseArgs); err != nil {
		return err
	}
	var libraryMode, override, namespaceSet, elixirSet, prefixSet, headerSet, moduleSet, modulesSet, experimentalAppSet bool
	moduleMode := op == "interface"
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "experimental-app":
			experimentalAppSet = true
		case "target":
			explicitTarget = true
		case "namespace":
			namespaceSet = true
		case "elixir":
			elixirSet = true
		case "prefix":
			prefixSet = true
		case "h":
			headerSet = true
		case "module":
			moduleSet = true
			moduleMode = true
		case "modules":
			modulesSet = true
			moduleMode = true
		case "interfaces-only":
			moduleMode = true
		case "func", "route":
			override = true
			fallthrough
		case "package":
			libraryMode = true
		}
	})
	if moduleSet && strings.TrimSpace(moduleID) == "" {
		return errors.New("-module requires a nonempty Go import path")
	}
	if modulesSet && strings.TrimSpace(moduleRoot) == "" {
		return errors.New("-modules requires a nonempty directory path")
	}
	if namespaceSet && strings.TrimSpace(namespace) == "" {
		return errors.New("swift -namespace requires a nonempty Swift identifier")
	}
	if prefixSet && strings.TrimSpace(cPrefix) == "" {
		return errors.New("c -prefix requires a nonempty C99 identifier prefix")
	}
	if headerSet && strings.TrimSpace(headerOut) == "" {
		return errors.New("c -h requires a .h output file")
	}
	if elixirSet && (!async || filepath.Ext(elixir) != ".ex") {
		return errors.New("erlang -elixir requires -async and a .ex output file")
	}
	if (op == "interface" || op == "go") && moduleMode && moduleID == "" {
		return errors.New("module compilation requires -module followed by a Go import path")
	}
	if moduleMode && op == "go" && (async || html || custody || override || trace || library.Package == "") {
		return errors.New("go -module requires -package and does not accept -async, -html, -custody, -func, -route or -trace")
	}
	if async && op == "go" && (html || custody || override || trace || library.Package == "") {
		return errors.New("go -async requires -package and does not accept -html, -custody, -func, -route or -trace")
	}
	if html && (override || library.Package == "" || trace) {
		return errors.New("go -html requires -package and does not accept -func, -route or -trace")
	}
	if custody && (html || override || library.Package == "" || trace || wav != "") {
		return errors.New("go -custody requires -package and does not accept -html, -func, -route, -trace or -wav")
	}
	if libraryMode && library.Package == "" {
		return errors.New("Go library output requires a nonempty -package")
	}
	if trace && (libraryMode || op != "go" && target != "go") {
		return errors.New("-trace requires a standalone Go target (use -target go for build or run)")
	}
	if fs.NArg() == 0 || op != "run" && fs.NArg() != 1 || (filepath.Ext(fs.Arg(0)) != ".fari" && filepath.Ext(fs.Arg(0)) != ".wav" && !(op == "check" && filepath.Ext(fs.Arg(0)) == ".mid")) {
		return errors.New(usage)
	}
	if custody && filepath.Ext(fs.Arg(0)) == ".wav" {
		return errors.New("go -custody does not accept .wav audio input")
	}
	if target != "both" && target != "go" && target != "rust" {
		return errors.New(usage)
	}
	if wav != "" && filepath.Ext(wav) != ".wav" {
		return errors.New("expected a .wav output file")
	}
	if op == "check" && output != "" && (wav != "" || filepath.Ext(output) != ".fari") {
		return errors.New("choose -o source.fari or -wav source.wav")
	}
	if op == "swift" && output != "" && output != "-" && filepath.Ext(output) != ".swift" {
		return errors.New("expected a .swift output file")
	}
	file := fs.Arg(0)
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	var src []byte
	if filepath.Ext(file) == ".mid" {
		src, err = score.ReadMIDI(f)
	} else if filepath.Ext(file) == ".wav" {
		src, err = score.ReadSource(f)
	} else {
		src, err = io.ReadAll(io.LimitReader(f, int64(limits.V1.SourceBytes)+1))
	}
	if err != nil {
		return err
	}
	if frontend.IsApplication(src) {
		if !isExperimentalAppEnabled(experimentalAppSet, experimentalApp) {
			return fmt.Errorf("F5-TARGET: %s uses Fari 5 application profile, which requires -experimental-app or FARI_EXPERIMENTAL_APP=1", file)
		}
		if op == "fmt" {
			formatted, diags := frontend.Format(src)
			if diags.HasErrors() {
				return fmt.Errorf("%s: %s", file, diags.Error())
			}
			return writeCodeOutput(output, ".fari", formatted, 0600)
		}
		if html || custody || override || trace || elixirSet || len(cssFiles) > 0 || libraryMode || async || namespaceSet || explicitTarget {
			return errors.New("F5-TARGET: unsupported option for an application")
		}
		if interfacesOnly && moduleRoot == "" {
			return errors.New("-interfaces-only requires -modules directory")
		}
		switch op {
		case "check", "explain", "interface":
			res, diags := frontend.Compile(file, src)
			if diags.HasErrors() || res == nil || res.Program == nil {
				return fmt.Errorf("%s: %s", file, diags.Error())
			}
			if op == "interface" {
				if err := checkApplicationDependencies(res.Program, moduleID, "-module", moduleRoot, interfacesOnly); err != nil {
					return fmt.Errorf("%s: %w", file, err)
				}
				iface, err := modules.DescribeApplication(moduleID, res.Program)
				if err != nil {
					return fmt.Errorf("%s: %w", file, err)
				}
				data, err := json.MarshalIndent(iface, "", "  ")
				if err != nil {
					return err
				}
				return writeCodeOutput(output, ".json", append(data, '\n'), 0600)
			}
			if moduleID != "" {
				if _, err := modules.DescribeApplication(moduleID, res.Program); err != nil {
					return fmt.Errorf("%s: %w", file, err)
				}
			}
			if err := checkApplicationDependencies(res.Program, moduleID, "-module", moduleRoot, interfacesOnly); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			if op == "check" {
				if wav != "" {
					info, errWrite := writeSourceAudio(wav, src)
					if errWrite != nil {
						return errWrite
					}
					defer artifacts.RemoveOnError(wav, info, &err)
				}
				if output != "" {
					if err := writeNew(output, src, 0600); err != nil {
						return err
					}
				}
				fmt.Println(file, "OK")
				return nil
			}
			rep, err := ir.Explain(res.Program)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			if moduleID != "" {
				cp := *rep
				cp.Module = moduleID
				rep = &cp
			}
			if jsonOut {
				var data []byte
				if rep.Work.UsesMillion8 {
					data, err = formatMillion8AppExplainJSON(rep)
				} else {
					data, err = json.MarshalIndent(rep, "", "  ")
					if err == nil {
						data = append(data, '\n')
					}
				}
				if err != nil {
					return err
				}
				_, err = os.Stdout.Write(data)
				return err
			}
			_, err = io.WriteString(os.Stdout, formatAppExplain(rep))
			return err
		default:
			return fmt.Errorf("F5-TARGET: unsupported application target %s (use faric app -experimental-app)", op)
		}
	}
	if moduleMode && moduleID == "" {
		return errors.New("module compilation requires -module followed by a Go import path")
	}
	if op == "fmt" {
		f, err := fari5.Parse(src, file)
		if err != nil {
			return err
		}
		return writeCodeOutput(output, ".fari", f.Format(), 0600)
	}
	if fari5.IsFari5(src) {
		if op == "interface" && moduleRoot == "" {
			p, err := fari5.Compile(src, file)
			if err != nil {
				return err
			}
			iface, err := modules.DescribeConversation(moduleID, p)
			if err != nil {
				return err
			}
			data, err := json.MarshalIndent(iface, "", "  ")
			if err != nil {
				return err
			}
			return writeCodeOutput(output, ".json", append(data, '\n'), 0600)
		}
		if moduleMode || html || custody || override || trace || elixirSet || len(cssFiles) > 0 {
			return errors.New("F5-TARGET: unsupported option for a conversation")
		}
		switch op {
		case "build", "run":
			if !explicitTarget {
				target = "go"
			}
		case "check", "explain", "go", "erlang", "midi":
			// The Fari 5 library and Erlang module already export an actor.
			async = false
		default:
			return fmt.Errorf("F5-TARGET: unsupported conversation target %s", op)
		}
	}
	var linked *modules.Result
	if moduleMode {
		opts := modules.Options{Module: moduleID, Package: library.Package, InterfacesOnly: interfacesOnly}
		if moduleRoot != "" {
			root, openErr := os.OpenRoot(moduleRoot)
			if openErr != nil {
				return openErr
			}
			defer root.Close()
			opts.Root = root.FS()
		}
		linked, err = modules.Compile(src, file, opts)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	motionTarget := compiler.DetectMotionTarget(src)
	if motionTarget != "" && op != "check" && op != "explain" && op != "midi" && op != motionTarget {
		return fmt.Errorf("Fari motion target is %s; use faric %s", motionTarget, motionTarget)
	}
	isWeb := compiler.IsWeb(src)
	if isWeb && op != "midi" && op != "check" && op != "explain" && op != "web" && op != "build" && op != "run" {
		return fmt.Errorf("Fari 4 web app requires faric web, faric build, or faric run")
	}
	if op == "web" && !isWeb {
		return fmt.Errorf("%s: expected an export web Fari 4 file", file)
	}
	switch op {
	case "interface":
		data, err := json.MarshalIndent(linked.Interface, "", "  ")
		if err != nil {
			return err
		}
		return writeCodeOutput(output, ".json", append(data, '\n'), 0600)
	case "c":
		return emitCCommand(file, src, cPrefix, headerOut, output, force)
	case "wasm":
		return emitWasmCommand(file, src, witFlag, output, force)
	case "erlang", "cabi", "score":
		var generated []byte
		var ext string
		switch op {
		case "erlang":
			module := "fari_actors"
			if output != "" && output != "-" {
				module = strings.TrimSuffix(filepath.Base(output), ".erl")
			}
			if async {
				generated, err = fari4.CompileAsyncErlang(src, module)
				if err == nil && elixirSet {
					client, clientErr := fari4.CompileAsyncElixir(src, module)
					if clientErr != nil {
						return fmt.Errorf("%s: %w", file, clientErr)
					}
					info, writeErr := artifacts.Create(elixir, 0600, func(w io.Writer) error {
						_, e := w.Write(client)
						return e
					})
					if writeErr != nil {
						return writeErr
					}
					defer artifacts.RemoveOnError(elixir, info, &err)
				}
			} else {
				generated, err = compiler.CompileErlang(src, module)
			}
			ext = ".erl"
		case "cabi":
			generated, err = fari4.CompileCABI(src)
			ext = ".go"
		case "score":
			generated, err = compiler.ConversationScore(src, decision)
			ext = ".svg"
		}
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		return writeCodeOutput(output, ext, generated, 0600)
	case "check", "midi":
		var checkErr error
		if linked != nil {
			// Module resolution already checked the file and target.
		} else if isWeb {
			_, checkErr = compiler.CompileWeb(src, nil)
			if checkErr == nil && filepath.Ext(file) == ".fari" && op == "check" {
				_, checkErr = resolveWebCSS(file, src, cssFiles)
			}
		} else if motionTarget == "game" {
			_, checkErr = compiler.CompileGame(src)
		} else if motionTarget == "canvas" {
			_, checkErr = compiler.CompileCanvas(src)
		} else if motionTarget == "animation" {
			_, checkErr = compiler.CompileAnimation(src)
		} else {
			checkErr = compiler.Check(src)
		}
		if checkErr != nil {
			return fmt.Errorf("%s: %w", file, checkErr)
		}
		if op == "midi" {
			if decision != "" && !voices {
				return errors.New("-decision requires -voices")
			}
			var mid []byte
			if voices {
				mid, err = compiler.ConversationMIDI(src, decision)
			} else {
				mid, err = score.WriteMIDI(src, nil)
			}
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			return writeCodeOutput(output, ".mid", mid, 0600)
		}
		if wav != "" {
			info, errWrite := writeSourceAudio(wav, src)
			if errWrite != nil {
				return errWrite
			}
			defer artifacts.RemoveOnError(wav, info, &err)
		}
		if output != "" {
			if err := writeNew(output, src, 0600); err != nil {
				return err
			}
		}
		fmt.Println(file, "OK")
		return nil
	case "canvas", "animation":
		var generated []byte
		if op == "canvas" {
			generated, err = compiler.CompileCanvas(src)
		} else {
			generated, err = compiler.CompileAnimation(src)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		return writeCodeOutput(output, ".js", generated, 0600)
	case "explain":
		var rep spec.ExplainReport
		var m8Prog *fari5.Program
		if linked != nil {
			rep = linked.Explain
			if fari5.IsFari5(src) {
				if p, err := fari5.Compile(src, file); err == nil && p.Contract().IsMillion8() {
					m8Prog = p
				}
			}
		} else if fari5.IsFari5(src) {
			p, err := fari5.Compile(src, file)
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			rep = p.Explain()
			if p.Contract().IsMillion8() {
				m8Prog = p
			}
		} else if syntax.IsFari4(src) {
			rep, err = fari4.Explain(src, file, spec.DefaultProfile())
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
		} else {
			if err := compiler.Check(src); err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			rep = fari4.ExplainLegacy(src, file)
		}
		if m8Prog != nil {
			enrichMillion8ConversationExplain(m8Prog, &rep)
			if jsonOut {
				data, err := formatMillion8ConversationExplainJSON(m8Prog, rep)
				if err != nil {
					return err
				}
				_, err = os.Stdout.Write(data)
				return err
			}
		}
		if jsonOut {
			data, err := fari4.FormatExplainJSON(rep)
			if err != nil {
				return err
			}
			_, err = os.Stdout.Write(data)
			return err
		}
		_, err = io.WriteString(os.Stdout, fari4.FormatExplain(rep))
		return err
	case "css":
		generated, err := compiler.CompileCSS(src)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		return writeCodeOutputMode(output, ".css", generated, 0600, force)
	case "swift":
		generated, err := compiler.CompileSwift(src, namespace)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		return writeCodeOutput(output, ".swift", generated, 0644)
	case "table":
		generated, err := compiler.CompileTables(src)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		return writeCodeOutput(output, ".json", generated, 0600)
	case "go":
		var generated []byte
		if linked != nil {
			generated = linked.Go
		} else if async {
			generated, err = fari4.CompileAsyncGo(src, library.Package)
		} else if custody {
			if !syntax.IsFari4(src) {
				return fmt.Errorf("%s: go -custody requires a fari 4 source file", file)
			}
			generated, err = fari4.CompileGoCustody(src, codegen.CustodyOptions{Package: library.Package}, spec.GoCustodyProfile())
		} else if html {
			generated, err = compiler.CompileGoHTML(src, library.Package)
		} else if libraryMode {
			generated, err = compiler.CompileGoLibrary(src, library)
		} else {
			var files *compiler.Sources
			files, err = compiler.GenerateWithOptions(src, compiler.EmitOptions{Go: true, Format: true, Trace: trace})
			if err == nil {
				generated = files.Go
			}
		}
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if wav != "" {
			if output != "" && output != "-" && filepath.Ext(output) != ".go" {
				return errors.New("expected a .go output file")
			}
			info, errWrite := writeSourceAudio(wav, src)
			if errWrite != nil {
				return errWrite
			}
			defer artifacts.RemoveOnError(wav, info, &err)
		}
		// Standalone targets carry the exact source, including comments.
		mode := os.FileMode(0600)
		if libraryMode {
			mode = 0644
		}
		return writeCodeOutputMode(output, ".go", generated, mode, force)
	case "blood":
		return writeBlood(file, src, output)
	case "rust":
		files, err := compiler.GenerateWithOptions(src, compiler.EmitOptions{Rust: true})
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		if files.RustUnsupported != "" {
			return fmt.Errorf("Rust output is unavailable for %s. Use faric go, faric build -target go or faric run -target go", files.RustUnsupported)
		}
		return writeCodeOutput(output, ".rs", files.Rust, 0600)
	}
	var files *compiler.Sources
	if isWeb {
		if target == "rust" || (explicitTarget && target == "both") {
			return errors.New("Fari 4 web apps only support Go; use faric web, faric build -target go, or faric run -target go")
		}
		target = "go"
		cssBytes, err := resolveWebCSS(file, src, cssFiles)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		generated, err := compiler.CompileWeb(src, cssBytes)
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
		files = &compiler.Sources{Go: generated, SourceVersion: 4}
	} else {
		files, err = compiler.GenerateWithOptions(src, compiler.EmitOptions{
			Go:     target != "rust",
			Rust:   target != "go",
			Format: false,
			Trace:  trace,
		})
		if err != nil {
			return fmt.Errorf("%s: %w", file, err)
		}
	}
	if files.RustUnsupported != "" && target != "go" {
		return fmt.Errorf("Rust output is unavailable for %s. Use faric go, faric build -target go or faric run -target go", files.RustUnsupported)
	}
	var module string
	if !isWeb {
		module, err = findModule()
		if err != nil {
			return err
		}
	}
	if op == "build" {
		if output == "" {
			output = strings.TrimSuffix(filepath.Base(file), filepath.Ext(file))
		}
		if output == "" || filepath.Ext(output) == ".fari" || filepath.Ext(output) == ".wav" {
			return fmt.Errorf("choose an executable path with -o")
		}
	}
	var tmp string
	if op == "build" {
		// Create build staging beside output so publish uses O(1) os.Link when on the same filesystem.
		tmp, err = os.MkdirTemp(filepath.Dir(output), ".faric-")
		if err != nil {
			tmp, err = os.MkdirTemp("", "faric-")
		}
	} else {
		tmp, err = os.MkdirTemp("", "faric-")
	}
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	// Build tools run in the wire checkout. The executables run from the
	// caller's directory, even when TMPDIR is relative.
	tmp, err = filepath.Abs(tmp)
	if err != nil {
		return err
	}
	if isWeb {
		if err := os.WriteFile(filepath.Join(tmp, "go.mod"), []byte("module fariweb\n\ngo 1.26.0\n"), 0600); err != nil {
			return err
		}
		module = tmp
	}
	exe, twin, err := native(files, target, tmp, module)
	if err != nil {
		return err
	}
	if op == "run" && twin != "" {
		return compareNative(files, module, tmp, exe, twin, fs.Args()[1:])
	}
	if op == "run" {
		run := exec.Command(exe, fs.Args()[1:]...)
		run.Stdin, run.Stdout, run.Stderr = os.Stdin, os.Stdout, os.Stderr
		// Keep the executable until exit. macOS may still be loading it after
		// Start, and a supervised actor can relaunch its own binary.
		return run.Run()
	}
	return publish(exe, twin, output)
}

func resolveWebCSS(appFile string, src []byte, extra []string) ([]byte, error) {
	refs, err := compiler.WebStyleRefs(src)
	if err != nil {
		return nil, err
	}
	baseDir := filepath.Dir(appFile)
	paths := make([]string, 0, len(refs)+len(extra))
	for _, ref := range refs {
		paths = append(paths, filepath.Join(baseDir, filepath.FromSlash(ref)))
	}
	paths = append(paths, extra...)
	var combined bytes.Buffer
	for _, p := range paths {
		raw, err := os.ReadFile(p)
		if err != nil {
			return nil, fmt.Errorf("read stylesheet %s: %w", p, err)
		}
		css, err := compiler.CompileCSS(raw)
		if err != nil {
			return nil, fmt.Errorf("compile stylesheet %s: %w", p, err)
		}
		combined.Write(css)
	}
	return combined.Bytes(), nil
}

func writeCodeOutput(output, ext string, generated []byte, mode os.FileMode) error {
	return writeCodeOutputMode(output, ext, generated, mode, false)
}

func writeSourceAudio(path string, src []byte) (os.FileInfo, error) {
	return artifacts.Create(path, 0600, func(w io.Writer) error {
		return score.NewPerformance(string(src)).Render(w, nil)
	})
}

func writeNew(path string, data []byte, mode os.FileMode) error {
	_, err := artifacts.Create(path, mode, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
	return err
}

// Use the compiler's own checkout, even when invoked with an unrelated cwd.
// The generated binary is self-contained.
func findModule() (string, error) {
	exe, _ := os.Executable()
	exe, _ = filepath.EvalSymlinks(exe)
	roots := []string{filepath.Dir(exe)}
	if path := os.Getenv("FARI_WIRE"); path != "" {
		roots = []string{path}
	} else if exe == "" {
		return "", errors.New("cannot locate faric, set FARI_WIRE")
	}
	for _, root := range roots {
		for _, d := range []string{root, filepath.Join(root, "wire"), filepath.Join(root, "..", "wire")} {
			mod, err := os.ReadFile(filepath.Join(d, "go.mod"))
			if err == nil && strings.HasPrefix(string(mod), "module github.com/WillBeebe/fari/wire\n") {
				return filepath.Abs(d)
			}
		}
	}
	return "", errors.New("build needs the Fari wire module. Set FARI_WIRE to the trusted checkout's wire directory")
}
