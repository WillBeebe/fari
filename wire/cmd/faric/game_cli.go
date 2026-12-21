package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/motion"
	artifacts "github.com/WillBeebe/fari/wire/internal/output"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/score"
)

const (
	gameCLIUsage         = `usage: faric game [-package name | -python | -format cjs|esm [-dts[=file.d.ts]]] [-o file.js|file.mjs|file.go|file.py] file.fari`
	audioWorkletCLIUsage = `usage: faric audio-worklet [-processor name] [-o fari-audio-worklet.mjs]`
)

// GameCLIOptions captures parsed flags for extended `faric game` emission modes.
type GameCLIOptions struct {
	Package string
	Python  bool
	Format  string // "", "cjs", or "esm"
	EmitDTS bool
	DTSPath string
	Output  string
	Input   string
}

// ParseGameCLIArgs parses `faric game` flags covering -package, -python,
// -format (cjs|esm), -dts[=file.d.ts], and -o.
func ParseGameCLIArgs(args []string, stderr io.Writer) (GameCLIOptions, error) {
	if stderr == nil {
		stderr = os.Stderr
	}
	normArgs := normalizeJSDTSArgs(args)
	fs := flag.NewFlagSet("faric game", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var opt GameCLIOptions
	var dts jsDTSFlag
	fs.StringVar(&opt.Package, "package", "", "emit an importable Go package instead of JavaScript")
	fs.BoolVar(&opt.Python, "python", false, "emit a standalone Python 3.11+ headless Machine module")
	fs.StringVar(&opt.Format, "format", "", "JavaScript module format: cjs (default) or esm")
	fs.Var(&dts, "dts", "emit TypeScript declarations (.d.ts sibling of -o, or explicit -dts=file.d.ts; requires -format esm)")
	fs.StringVar(&opt.Output, "o", "", "output path (.js, .mjs, .go, or .py; empty or '-' writes stdout)")

	if err := fs.Parse(normArgs); err != nil {
		return GameCLIOptions{}, err
	}

	var pkgSet, formatSet bool
	fs.Visit(func(fl *flag.Flag) {
		switch fl.Name {
		case "package":
			pkgSet = true
		case "format":
			formatSet = true
		}
	})
	if pkgSet && strings.TrimSpace(opt.Package) == "" {
		return GameCLIOptions{}, errors.New("game -package requires a nonempty Go package name")
	}

	opt.Format = strings.ToLower(strings.TrimSpace(opt.Format))
	if formatSet && opt.Format == "" {
		return GameCLIOptions{}, errors.New("game -format must be cjs or esm")
	}
	switch opt.Format {
	case "", "cjs", "esm":
	default:
		return GameCLIOptions{}, fmt.Errorf("unsupported game -format %q (want cjs or esm)", opt.Format)
	}

	if opt.Python && (pkgSet || formatSet || dts.enabled) {
		return GameCLIOptions{}, errors.New("game -python cannot be combined with -package, -format, or -dts")
	}
	if pkgSet && (formatSet || dts.enabled) {
		return GameCLIOptions{}, errors.New("game -package cannot be combined with -format or -dts")
	}
	if dts.enabled && opt.Format != "esm" {
		return GameCLIOptions{}, errors.New("game -dts requires -format esm")
	}

	if fs.NArg() != 1 {
		return GameCLIOptions{}, errors.New(gameCLIUsage)
	}
	opt.Input = fs.Arg(0)
	if ext := filepath.Ext(opt.Input); ext != ".fari" && ext != ".wav" {
		return GameCLIOptions{}, errors.New(gameCLIUsage)
	}

	if dts.enabled {
		opt.EmitDTS = true
		writeToFile := opt.Output != "" && opt.Output != "-"
		if dts.path != "" {
			opt.DTSPath = dts.path
		} else if writeToFile {
			opt.DTSPath = strings.TrimSuffix(opt.Output, filepath.Ext(opt.Output)) + ".d.ts"
		} else {
			return GameCLIOptions{}, errors.New("game -dts requires -o <file> or -dts=<file.d.ts>")
		}
		if !strings.HasSuffix(opt.DTSPath, ".d.ts") {
			return GameCLIOptions{}, errors.New("expected a .d.ts output file")
		}
		if writeToFile && filepath.Clean(opt.DTSPath) == filepath.Clean(opt.Output) {
			return GameCLIOptions{}, errors.New("-dts path must differ from -o output path")
		}
	}
	return opt, nil
}

// EmitGamePythonSource compiles a Fari 4 game source into a standalone Python 3.11+ Machine module.
func EmitGamePythonSource(src []byte) ([]byte, error) {
	prog, err := motion.CompileGamePython(src)
	if err != nil {
		return nil, err
	}
	return prog.Python, nil
}

// EmitGameESMSource compiles a Fari 4 game source into an ES module with snapshot/restore rollback and .d.ts declarations.
func EmitGameESMSource(src []byte) (*motion.ESMOutput, error) {
	return motion.CompileGameESM(src)
}

// EmitAudioWorkletSource generates fari-audio-worklet.mjs directly from wire/notation/sound.go tables.
func EmitAudioWorkletSource(processorName string) (*codegen.AudioWorkletOutput, error) {
	out, diag := codegen.EmitAudioWorklet(codegen.AudioWorkletOptions{ProcessorName: processorName})
	if diag != nil {
		return nil, diag
	}
	return out, nil
}

// RunGameCommand executes `faric game` across default CJS, Go (-package), Python (-python),
// and ESM + optional .d.ts (-format esm [-dts]) modes.
func RunGameCommand(args []string, stdout, stderr io.Writer) (err error) {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	opt, err := ParseGameCLIArgs(args, stderr)
	if err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	src, err := readGameInputSource(opt.Input)
	if err != nil {
		return err
	}
	if mt := compiler.DetectMotionTarget(src); mt != "" && mt != "game" {
		return fmt.Errorf("Fari motion target is %s; use faric %s", mt, mt)
	}

	writeToFile := opt.Output != "" && opt.Output != "-"
	var (
		code     []byte
		dtsBytes []byte
		fileMode os.FileMode = 0600
	)
	switch {
	case opt.Python:
		if writeToFile && filepath.Ext(opt.Output) != ".py" {
			return errors.New("expected a .py output file")
		}
		code, err = EmitGamePythonSource(src)
		if err != nil {
			return fmt.Errorf("%s: %w", opt.Input, err)
		}
	case opt.Package != "":
		if writeToFile && filepath.Ext(opt.Output) != ".go" {
			return errors.New("expected a .go output file")
		}
		code, err = compiler.CompileGameGo(src, opt.Package)
		if err != nil {
			return fmt.Errorf("%s: %w", opt.Input, err)
		}
		fileMode = 0644
	case opt.Format == "esm":
		if writeToFile {
			if ext := filepath.Ext(opt.Output); ext != ".mjs" && ext != ".js" {
				return errors.New("expected a .mjs or .js output file")
			}
		}
		esm, compErr := EmitGameESMSource(src)
		if compErr != nil {
			return fmt.Errorf("%s: %w", opt.Input, compErr)
		}
		code = esm.Code
		dtsBytes = esm.DTS
		fileMode = 0644
	default:
		if writeToFile && filepath.Ext(opt.Output) != ".js" {
			return errors.New("expected a .js output file")
		}
		code, err = compiler.CompileGame(src)
		if err != nil {
			return fmt.Errorf("%s: %w", opt.Input, err)
		}
	}

	if opt.DTSPath != "" {
		info, wErr := artifacts.Create(opt.DTSPath, 0644, func(w io.Writer) error {
			_, cwErr := w.Write(dtsBytes)
			return cwErr
		})
		if wErr != nil {
			return wErr
		}
		defer artifacts.RemoveOnError(opt.DTSPath, info, &err)
	}
	if writeToFile {
		info, wErr := artifacts.Create(opt.Output, fileMode, func(w io.Writer) error {
			_, cwErr := w.Write(code)
			return cwErr
		})
		if wErr != nil {
			return wErr
		}
		defer artifacts.RemoveOnError(opt.Output, info, &err)
		return nil
	}
	_, err = stdout.Write(code)
	return err
}

// RunAudioWorkletCommand executes `faric audio-worklet [-processor name] [-o fari-audio-worklet.mjs]`.
func RunAudioWorkletCommand(args []string, stdout, stderr io.Writer) (err error) {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	fs := flag.NewFlagSet("faric audio-worklet", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var processorName, output string
	fs.StringVar(&processorName, "processor", codegen.DefaultAudioWorkletProcessorName, "AudioWorkletProcessor registration name")
	fs.StringVar(&output, "o", "", "output path (.mjs or .js; empty or '-' writes stdout)")

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if fs.NArg() != 0 {
		return errors.New(audioWorkletCLIUsage)
	}

	writeToFile := output != "" && output != "-"
	if writeToFile {
		if ext := filepath.Ext(output); ext != ".mjs" && ext != ".js" {
			return errors.New("expected a .mjs or .js output file")
		}
	}

	out, err := EmitAudioWorkletSource(processorName)
	if err != nil {
		return err
	}
	if writeToFile {
		info, wErr := artifacts.Create(output, 0644, func(w io.Writer) error {
			_, cwErr := w.Write(out.Code)
			return cwErr
		})
		if wErr != nil {
			return wErr
		}
		defer artifacts.RemoveOnError(output, info, &err)
		return nil
	}
	_, err = stdout.Write(out.Code)
	return err
}

func readGameInputSource(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	if filepath.Ext(path) == ".wav" {
		return score.ReadSource(f)
	}
	return io.ReadAll(io.LimitReader(f, int64(limits.V1.SourceBytes)+1))
}
