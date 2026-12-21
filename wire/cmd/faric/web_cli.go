package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/WillBeebe/fari/wire/compiler"
	"github.com/WillBeebe/fari/wire/fari4/web"
	artifacts "github.com/WillBeebe/fari/wire/internal/output"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/score"
)

const webUsage = `usage: faric web [-mode ssr|hydrate|spa|embed] [-runtime js|wasm|hybrid] [-css file.fari] [-single-file] [-sourcemap] [-outdir dir] [-package name] [-o server.go|app.html] file.fari`

// runWebCommand parses flags and executes `faric web` against the given stdout/stderr.
func runWebCommand(args []string, stdout, stderr io.Writer) (err error) {
	if stdout == nil {
		stdout = os.Stdout
	}
	if stderr == nil {
		stderr = os.Stderr
	}

	fs := flag.NewFlagSet("faric web", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		modeStr    string
		runtimeStr string
		output     string
		outDir     string
		pkgName    string
		singleFile bool
		sourceMap  bool
		cssFiles   []string
	)
	fs.StringVar(&modeStr, "mode", string(web.ModeSSR), "web compilation mode: ssr, hydrate, spa, or embed")
	fs.StringVar(&runtimeStr, "runtime", string(web.RuntimeJS), "client runtime: js, wasm, or hybrid")
	fs.BoolVar(&singleFile, "single-file", false, "emit self-contained offline HTML (with -mode spa)")
	fs.BoolVar(&sourceMap, "sourcemap", false, "emit Source Map v3 for client JS")
	fs.StringVar(&outDir, "outdir", "", "write multi-file output bundle to directory")
	fs.StringVar(&pkgName, "package", "", "Go package name (with -mode embed)")
	fs.StringVar(&output, "o", "", "output file path (.go or .html; empty or '-' writes stdout)")
	fs.Func("css", "compile and embed a Fari stylesheet .fari file (repeatable)", func(v string) error {
		if strings.TrimSpace(v) == "" {
			return errors.New("empty -css path")
		}
		cssFiles = append(cssFiles, v)
		return nil
	})

	if err := fs.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}

	mode := web.WebMode(strings.TrimSpace(modeStr))
	switch mode {
	case web.ModeSSR, web.ModeHydrate, web.ModeSPA, web.ModeEmbed:
	default:
		return fmt.Errorf("unsupported -mode %q (want ssr, hydrate, spa, or embed)", modeStr)
	}

	runtime := web.WebRuntime(strings.TrimSpace(runtimeStr))
	switch runtime {
	case web.RuntimeJS, web.RuntimeWasm, web.RuntimeHybrid:
	default:
		return fmt.Errorf("unsupported -runtime %q (want js, wasm, or hybrid)", runtimeStr)
	}

	if fs.NArg() != 1 {
		return errors.New(webUsage)
	}
	file := fs.Arg(0)
	inExt := filepath.Ext(file)
	if inExt != ".fari" && inExt != ".wav" {
		return errors.New(webUsage)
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
	if len(src) > limits.V1.SourceBytes {
		return fmt.Errorf("%s: source exceeds %d bytes", file, limits.V1.SourceBytes)
	}
	if !web.IsWeb(src) {
		return fmt.Errorf("%s: expected an export web Fari 4 file", file)
	}

	cssBytes, err := resolveWebCLIStyles(file, inExt == ".wav", src, cssFiles)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}

	prog, err := web.CompileWeb(src, web.CompileWebOptions{
		Mode:       mode,
		Runtime:    runtime,
		CSS:        cssBytes,
		SourceFile: filepath.Base(file),
		SingleFile: singleFile,
		SourceMap:  sourceMap,
		OutDir:     outDir,
		Package:    pkgName,
	})
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}

	if outDir != "" {
		if err := os.MkdirAll(outDir, 0755); err != nil {
			return err
		}
		names := make([]string, 0, len(prog.Files))
		for k := range prog.Files {
			names = append(names, k)
		}
		slices.Sort(names)
		for _, rel := range names {
			dst := filepath.Join(outDir, filepath.FromSlash(rel))
			fmode := os.FileMode(0644)
			if strings.HasSuffix(rel, ".go") && mode != web.ModeEmbed {
				fmode = 0600
			}
			data := prog.Files[rel]
			info, wErr := artifacts.Create(dst, fmode, func(w io.Writer) error {
				_, cwErr := w.Write(data)
				return cwErr
			})
			if wErr != nil {
				return wErr
			}
			defer artifacts.RemoveOnError(dst, info, &err)
		}
		if output == "" {
			return nil
		}
	}

	primary := prog.Go
	wantExt := ".go"
	fileMode := os.FileMode(0600)
	if mode == web.ModeEmbed {
		fileMode = 0644
	}
	if mode == web.ModeSPA && (singleFile || filepath.Ext(output) == ".html") {
		primary = prog.HTML
		wantExt = ".html"
	}

	if output == "" || output == "-" {
		_, err = stdout.Write(primary)
		return err
	}
	if filepath.Ext(output) != wantExt {
		return fmt.Errorf("expected a %s output file", wantExt)
	}
	info, errWrite := artifacts.Create(output, fileMode, func(w io.Writer) error {
		_, cwErr := w.Write(primary)
		return cwErr
	})
	if errWrite != nil {
		return errWrite
	}
	defer artifacts.RemoveOnError(output, info, &err)
	return nil
}

func resolveWebCLIStyles(appFile string, isWav bool, src []byte, extra []string) ([]byte, error) {
	var paths []string
	if !isWav {
		refs, err := web.StyleRefs(src)
		if err != nil {
			return nil, err
		}
		baseDir := filepath.Dir(appFile)
		for _, ref := range refs {
			paths = append(paths, filepath.Join(baseDir, filepath.FromSlash(ref)))
		}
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
