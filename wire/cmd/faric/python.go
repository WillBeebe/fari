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
	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/syntax"
	artifacts "github.com/WillBeebe/fari/wire/internal/output"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/score"
)

const pythonUsage = `usage: faric python [-package name] [-stubs] [-async] [-route-adapter wsgi|asgi|http] [-optimize-table] [-o file.py|file.pyi] file.fari`

// runPython executes the `faric python` subcommand and returns a process exit code.
func runPython(args []string) int {
	if err := pythonCommand(args, os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "faric:", err)
		return 1
	}
	return 0
}

func pythonCommand(args []string, stdout, stderr io.Writer) (err error) {
	fs := flag.NewFlagSet("faric python", flag.ContinueOnError)
	fs.SetOutput(stderr)

	var (
		pkg           string
		stubs         bool
		asyncMode     bool
		routeAdapter  string
		optimizeTable bool
		output        string
	)
	fs.StringVar(&pkg, "package", "", "optional Python package/module label")
	fs.BoolVar(&stubs, "stubs", false, "emit PEP 484 .pyi type stubs (alongside -o file.py or directly to stdout/-o file.pyi)")
	fs.BoolVar(&asyncMode, "async", false, "emit Async* Protocol interfaces and async wrappers")
	fs.StringVar(&routeAdapter, "route-adapter", "", "emit serve-route adapter for Fari 1/2/3 programs: wsgi, asgi, or http")
	fs.BoolVar(&optimizeTable, "optimize-table", false, "emit flat tuple LUTs for small closed finite pure Fari 4 decisions")
	fs.StringVar(&output, "o", "", "output path (.py or .pyi; omit or '-' for stdout)")

	if err := fs.Parse(args); err != nil {
		return err
	}
	var pkgSet bool
	fs.Visit(func(f *flag.Flag) {
		if f.Name == "package" {
			pkgSet = true
		}
	})
	if pkgSet && strings.TrimSpace(pkg) == "" {
		return errors.New("python -package requires a nonempty Python identifier")
	}
	switch routeAdapter {
	case "", "wsgi", "asgi", "http":
	default:
		return fmt.Errorf("python -route-adapter must be wsgi, asgi, or http (got %q)", routeAdapter)
	}
	if fs.NArg() != 1 {
		return errors.New(pythonUsage)
	}
	file := fs.Arg(0)
	ext := filepath.Ext(file)
	if ext != ".fari" && ext != ".wav" {
		return errors.New(pythonUsage)
	}
	if output != "" && output != "-" {
		outExt := filepath.Ext(output)
		if outExt != ".py" && outExt != ".pyi" {
			return errors.New("expected a .py or .pyi output file")
		}
		if outExt == ".pyi" {
			stubs = true
		}
	}

	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()

	var src []byte
	if ext == ".wav" {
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

	if motionTarget := compiler.DetectMotionTarget(src); motionTarget != "" {
		return fmt.Errorf("Fari motion target is %s; use faric %s", motionTarget, motionTarget)
	}
	if compiler.IsWeb(src) {
		return errors.New("Fari 4 web app requires faric web, faric build, or faric run")
	}

	var codeBytes, stubBytes []byte
	if syntax.IsFari4(src) {
		if routeAdapter != "" {
			return errors.New("python -route-adapter is only supported for Fari 1/2/3 serve-route programs")
		}
		res, compErr := fari4.CompilePython(src, codegen.PythonOptions{
			Package:       pkg,
			Stubs:         stubs,
			Async:         asyncMode,
			OptimizeTable: optimizeTable,
		})
		if compErr != nil {
			return fmt.Errorf("%s: %w", file, compErr)
		}
		codeBytes = res.Code
		stubBytes = res.Stubs
	} else {
		if optimizeTable {
			return errors.New("python -optimize-table is only supported for Fari 4 modules")
		}
		res, compErr := compiler.CompilePythonLibrary(src, compiler.PythonLibraryOptions{
			Package:      pkg,
			RouteAdapter: routeAdapter,
			Async:        asyncMode,
			Stubs:        stubs,
		})
		if compErr != nil {
			return fmt.Errorf("%s: %w", file, compErr)
		}
		codeBytes = res.Code
		stubBytes = res.Stubs
	}

	if output == "" || output == "-" {
		if stubs {
			_, err = stdout.Write(stubBytes)
			return err
		}
		_, err = stdout.Write(codeBytes)
		return err
	}

	if filepath.Ext(output) == ".pyi" {
		return writeNew(output, stubBytes, 0600)
	}

	info, err := artifacts.Create(output, 0600, func(w io.Writer) error {
		_, wErr := w.Write(codeBytes)
		return wErr
	})
	if err != nil {
		return err
	}
	defer artifacts.RemoveOnError(output, info, &err)

	if stubs {
		stubPath := strings.TrimSuffix(output, ".py") + ".pyi"
		if err = writeNew(stubPath, stubBytes, 0600); err != nil {
			return err
		}
	}
	return nil
}
