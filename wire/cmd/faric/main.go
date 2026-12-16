// Command faric checks, emits, builds or runs a Fari source file.
package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/WillBeebe/comlink/experiments/fari/wire/compiler"
	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/stage"
)

const usage = `usage: faric check file.fari
       faric go [-o file.go] file.fari
       faric go -package name [-func Run] [-route /path] [-o file.go] file.fari
       faric rust [-o file.rs] file.fari
       faric build [-target both|go|rust] [-o executable] file.fari
       faric run [-target both|go|rust] file.fari [program flags]

Default build writes executable and executable-rust. Default run compares both.`

func main() {
	if err := command(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, "faric:", err)
		os.Exit(1)
	}
}

func command(args []string) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	op := args[0]
	fs := flag.NewFlagSet("faric "+op, flag.ContinueOnError)
	var output string
	var library compiler.GoLibraryOptions
	if op == "go" {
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
	case "build", "go", "rust":
		fs.StringVar(&output, "o", "", "output path")
	case "check", "run":
	default:
		return errors.New(usage)
	}
	if err := fs.Parse(args[1:]); err != nil {
		return err
	}
	var libraryMode bool
	fs.Visit(func(f *flag.Flag) {
		switch f.Name {
		case "package", "func", "route":
			libraryMode = true
		}
	})
	if libraryMode && library.Package == "" {
		return errors.New("Go library output requires a nonempty -package")
	}
	if fs.NArg() == 0 || op != "run" && fs.NArg() != 1 || filepath.Ext(fs.Arg(0)) != ".fari" {
		return errors.New(usage)
	}
	if target != "both" && target != "go" && target != "rust" {
		return errors.New(usage)
	}
	file := fs.Arg(0)
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	src, err := io.ReadAll(io.LimitReader(f, int64(limits.V1.SourceBytes)+1))
	if err != nil {
		return err
	}
	var files *compiler.Sources
	if libraryMode {
		files = &compiler.Sources{}
		files.Go, err = compiler.CompileGoLibrary(src, library)
	} else {
		files, err = compiler.Generate(src)
	}
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	switch op {
	case "check":
		fmt.Println(file, "OK")
		return nil
	case "go", "rust":
		generated, ext := files.Go, ".go"
		if op == "rust" {
			generated, ext = files.Rust, ".rs"
		}
		if output == "" || output == "-" {
			_, err = os.Stdout.Write(generated)
			return err
		}
		if filepath.Ext(output) != ext {
			return fmt.Errorf("expected a %s output file", ext)
		}
		return writeNew(output, generated, 0644)
	}
	module, err := findModule()
	if err != nil {
		return err
	}
	tmp, err := os.MkdirTemp("", "faric-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(tmp)
	exe, twin, err := native(files, target, tmp, module)
	if err != nil {
		return err
	}
	if op == "run" && twin != "" {
		if files.Actors {
			return compareActors(exe, twin, fs.Args()[1:], os.Stdout, os.Stderr)
		}
		return compareBinaries(exe, twin, fs.Args()[1:], os.Stdout, os.Stderr, func(routes stage.Routes, port int, stderr io.Writer) error {
			// No compiled artifact needs to outlive the two completed executions.
			if err := os.RemoveAll(tmp); err != nil {
				return err
			}
			return stage.Listen(routes, port, stderr)
		})
	}
	if op == "run" {
		run := exec.Command(exe, fs.Args()[1:]...)
		run.Stdin, run.Stdout, run.Stderr = os.Stdin, os.Stdout, os.Stderr
		if err := run.Start(); err != nil {
			return err
		}
		// A local supervised actor can launch another instance of its own binary.
		if files.Actors {
			return run.Wait()
		}
		// Unix keeps the running executable alive even after unlinking its path.
		cleanupErr := os.RemoveAll(tmp)
		return errors.Join(cleanupErr, run.Wait())
	}
	if output == "" {
		output = strings.TrimSuffix(filepath.Base(file), ".fari")
	}
	if output == "" || filepath.Ext(output) == ".fari" {
		return fmt.Errorf("choose an executable path with -o")
	}
	return publish(exe, twin, output)
}

func writeNew(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		os.Remove(path)
		return errors.Join(err, closeErr)
	}
	return nil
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
			if err == nil && strings.HasPrefix(string(mod), "module github.com/WillBeebe/comlink/experiments/fari/wire\n") {
				return filepath.Abs(d)
			}
		}
	}
	return "", errors.New("build needs the Fari wire module. Set FARI_WIRE to the trusted checkout's wire directory")
}
