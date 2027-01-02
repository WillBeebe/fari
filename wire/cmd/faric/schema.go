package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"strings"

	"github.com/WillBeebe/fari/wire/fari5app/caps"
	"github.com/WillBeebe/fari/wire/fari5app/emitgo"
	"github.com/WillBeebe/fari/wire/fari5app/emitotp"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	"github.com/WillBeebe/fari/wire/fari5app/schema"
)

const schemaUsage = `usage: faric schema -experimental-app [-type Name,...] [-shape] [-decoders go,otp] [-package pkg] [-module name] [-force] [-o file.json | -outdir dir] file.fari
(Also enabled with FARI_EXPERIMENTAL_APP=1)`

func runSchemaCommand(args []string, presetSet, presetVal bool, stderr io.Writer) error {
	fs := flag.NewFlagSet("faric schema", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		experimental, force                                  bool
		types, output, outdir, decoders, pkgName, moduleName string
		opts                                                 schema.Options
	)
	fs.BoolVar(&experimental, "experimental-app", presetVal, "opt in to Fari 5 application profile (or set FARI_EXPERIMENTAL_APP=1)")
	fs.StringVar(&types, "type", "", "comma-separated types to describe (default: every exported record and choice)")
	fs.BoolVar(&opts.ShapeOnly, "shape", false, "leave out size and range limits, for a host that accepts only shape keywords")
	fs.StringVar(&output, "o", "", "write the schemas to this .json file (default: standard output)")
	fs.StringVar(&outdir, "outdir", "", "write the schemas and decoders to this directory")
	fs.StringVar(&decoders, "decoders", "go,otp", "with -outdir, comma-separated decoders to write: go,otp")
	fs.StringVar(&pkgName, "package", "", "Go package name")
	fs.StringVar(&moduleName, "module", "", "Erlang module name")
	fs.BoolVar(&force, "force", false, "overwrite existing output files atomically only when contents change")
	if err := fs.Parse(args); err != nil {
		return err
	}
	set := map[string]bool{}
	fs.Visit(func(f *flag.Flag) { set[f.Name] = true })
	if !isExperimentalAppEnabled(presetSet || set["experimental-app"], experimental) {
		return errors.New("F5-TARGET: faric schema requires -experimental-app or FARI_EXPERIMENTAL_APP=1")
	}
	if fs.NArg() != 1 {
		return errors.New(schemaUsage)
	}
	if output != "" && outdir != "" {
		return errors.New("choose either -o or -outdir, not both")
	}
	for _, name := range []string{"decoders", "package", "module"} {
		if set[name] && outdir == "" {
			return fmt.Errorf("faric schema -%s needs -outdir", name)
		}
	}
	list := func(text string) []string {
		return strings.FieldsFunc(text, func(r rune) bool { return r == ',' || r == ' ' })
	}
	opts.Types = list(types)

	file := fs.Arg(0)
	src, err := readAppSource(file)
	if err != nil {
		return err
	}
	if !frontend.IsApplication(src) {
		return fmt.Errorf("%s: F5-TARGET: faric schema requires a fari 5 export application source file", file)
	}
	res, diags := frontend.Compile(file, src)
	if diags.HasErrors() || res == nil || res.Program == nil {
		return fmt.Errorf("%s: %s", file, diags.Error())
	}
	entries, err := schema.Emit(res.Program, opts)
	if err != nil {
		return fmt.Errorf("%s: %w", file, err)
	}
	document := schema.Document(entries)
	if outdir == "" {
		return writeCodeOutputMode(output, ".json", document, 0o600, force)
	}

	base := sanitizePkgOrMod(res.Program.Module, "app")
	files := map[string][]byte{base + ".json": document}
	prog, err := schema.WithDecoders(file, src, entries)
	if err != nil {
		return err
	}
	for _, kind := range list(decoders) {
		switch kind {
		case "go":
			if pkgName == "" {
				pkgName = base
			}
			out, err := emitgo.Emit(prog, emitgo.Options{Package: pkgName, Target: caps.TargetGoLib})
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			files[base+".go"] = out.Code
		case "otp":
			if moduleName == "" {
				moduleName = base
			}
			out, err := emitotp.Emit(prog, emitotp.Options{Module: moduleName})
			if err != nil {
				return fmt.Errorf("%s: %w", file, err)
			}
			files[out.Module+".erl"] = out.Erlang
		default:
			return fmt.Errorf("unknown decoder %q: choose go or otp", kind)
		}
	}
	return writeBundleDirMode(outdir, files, force)
}
