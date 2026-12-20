package main

import (
	"encoding/base64"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	artifacts "github.com/WillBeebe/fari/wire/internal/output"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/score"
)

const jsUsage = `usage: faric js [-format esm|cjs|iife] [-global Name] [-dts[=file.d.ts]] [-jsdoc] [-table] [-sourcemap] [-o file.mjs|file.js|file.cjs] file.fari`

type jsDTSFlag struct {
	enabled bool
	path    string
}

func (f *jsDTSFlag) String() string {
	if !f.enabled {
		return ""
	}
	if f.path != "" {
		return f.path
	}
	return "true"
}

func (f *jsDTSFlag) IsBoolFlag() bool { return true }

func (f *jsDTSFlag) Set(s string) error {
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

// runJS executes the `faric js` subcommand (with the leading "js" token removed),
// printing errors to os.Stderr and returning 0 on success or 1 on error.
func runJS(args []string) int {
	if err := commandJS(args, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "faric js:", err)
		return 1
	}
	return 0
}

// commandJS parses flags and executes `faric js` against the given stdout/stderr.
func commandJS(args []string, stdout, stderr io.Writer) (err error) {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}
	normArgs := normalizeJSDTSArgs(args)

	fs := flag.NewFlagSet("faric js", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var formatStr, globalName, output string
	var dts jsDTSFlag
	var jsdoc, tableOpt, sourceMap bool

	fs.StringVar(&formatStr, "format", string(codegen.JSFormatESM), "JavaScript module format: esm, cjs, or iife")
	fs.StringVar(&globalName, "global", "", "IIFE global property name (only with -format iife)")
	fs.Var(&dts, "dts", "emit TypeScript declarations (.d.ts sibling of -o, or explicit -dts=file.d.ts)")
	fs.BoolVar(&jsdoc, "jsdoc", false, "emit // @ts-check and JSDoc type annotations")
	fs.BoolVar(&tableOpt, "table", false, "emit packed TypedArray lookup tables for closed finite decisions")
	fs.BoolVar(&sourceMap, "sourcemap", false, "emit Source Map v3 (.map beside -o, or inline data URL on stdout)")
	fs.StringVar(&output, "o", "", "output path (.mjs, .js, or .cjs; empty or - writes stdout)")

	if err := fs.Parse(normArgs); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	var globalSet bool
	fs.Visit(func(fl *flag.Flag) {
		if fl.Name == "global" {
			globalSet = true
		}
	})
	if globalSet && strings.TrimSpace(globalName) == "" {
		return errors.New("js -global requires a nonempty JavaScript identifier")
	}

	format := codegen.JSFormat(strings.TrimSpace(formatStr))
	switch format {
	case codegen.JSFormatESM, codegen.JSFormatCJS, codegen.JSFormatIIFE:
	default:
		return fmt.Errorf("unsupported -format %q (want esm, cjs, or iife)", formatStr)
	}
	if globalSet && format != codegen.JSFormatIIFE {
		return errors.New("js -global is only valid with -format iife")
	}

	if fs.NArg() != 1 {
		return errors.New(jsUsage)
	}
	file := fs.Arg(0)
	inExt := filepath.Ext(file)
	if inExt != ".fari" && inExt != ".wav" {
		return errors.New(jsUsage)
	}

	writeToFile := output != "" && output != "-"
	if writeToFile {
		ext := filepath.Ext(output)
		if ext != ".mjs" && ext != ".js" && ext != ".cjs" {
			return errors.New("expected a .mjs, .js, or .cjs output file")
		}
	}

	dtsPath := ""
	if dts.enabled {
		if dts.path != "" {
			dtsPath = dts.path
		} else if writeToFile {
			dtsPath = strings.TrimSuffix(output, filepath.Ext(output)) + ".d.ts"
		} else {
			return errors.New("js -dts requires -o <file> or -dts=<file.d.ts>")
		}
		if !strings.HasSuffix(dtsPath, ".d.ts") {
			return errors.New("expected a .d.ts output file")
		}
	}

	mapPath := ""
	if sourceMap && writeToFile {
		mapPath = output + ".map"
	}
	if writeToFile && dtsPath != "" && filepath.Clean(dtsPath) == filepath.Clean(output) {
		return errors.New("-dts path must differ from -o output path")
	}

	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()

	var src []byte
	if inExt == ".wav" {
		src, err = score.ReadSource(f)
	} else {
		src, err = io.ReadAll(io.LimitReader(f, int64(limits.V1.SourceBytes)+1))
	}
	if err != nil {
		return err
	}

	outFile := ""
	if writeToFile {
		outFile = filepath.Base(output)
	}
	out, err := fari4.CompileJS(src, codegen.JSOptions{
		Format:        format,
		Global:        globalName,
		EmitDTS:       dts.enabled,
		JSDoc:         jsdoc,
		OptimizeTable: tableOpt,
		SourceMap:     sourceMap,
		SourceFile:    filepath.Base(file),
		OutputFile:    outFile,
	})
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}

	code := out.Code
	if sourceMap && len(out.SourceMap) > 0 {
		if mapPath != "" {
			code = append(append([]byte(nil), code...), fmt.Sprintf("//# sourceMappingURL=%s\n", filepath.Base(mapPath))...)
		} else {
			b64 := base64.StdEncoding.EncodeToString(out.SourceMap)
			code = append(append([]byte(nil), code...), fmt.Sprintf("//# sourceMappingURL=data:application/json;base64,%s\n", b64)...)
		}
	}

	// Atomically roll back any created companion files if a later file creation fails.
	if dtsPath != "" {
		info, errWrite := artifacts.Create(dtsPath, 0644, func(w io.Writer) error {
			_, werr := w.Write(out.DTS)
			return werr
		})
		if errWrite != nil {
			return errWrite
		}
		defer artifacts.RemoveOnError(dtsPath, info, &err)
	}
	if mapPath != "" {
		info, errWrite := artifacts.Create(mapPath, 0644, func(w io.Writer) error {
			_, werr := w.Write(out.SourceMap)
			return werr
		})
		if errWrite != nil {
			return errWrite
		}
		defer artifacts.RemoveOnError(mapPath, info, &err)
	}
	if writeToFile {
		info, errWrite := artifacts.Create(output, 0644, func(w io.Writer) error {
			_, werr := w.Write(code)
			return werr
		})
		if errWrite != nil {
			return errWrite
		}
		defer artifacts.RemoveOnError(output, info, &err)
		return nil
	}
	_, err = stdout.Write(code)
	return err
}

// normalizeJSDTSArgs rewrites `-dts foo.d.ts` (or `--dts foo.d.ts`) to
// `-dts=foo.d.ts` so the custom bool-capable flag supports both `-dts` and
// `-dts path.d.ts` forms without consuming a following flag or `.fari` input.
func normalizeJSDTSArgs(args []string) []string {
	out := make([]string, 0, len(args))
	for i := 0; i < len(args); i++ {
		a := args[i]
		if a == "--" {
			out = append(out, args[i:]...)
			break
		}
		if (a == "-dts" || a == "--dts") && i+1 < len(args) {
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
