package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"time"

	"github.com/WillBeebe/fari/wire/fari5app/harness"
	"github.com/WillBeebe/fari/wire/fari5app/hunt"
)

const huntUsage = `usage: faric hunt -experimental-app [-seed N] [-programs N] [-time 1m] [-targets go,python,js,otp,wasm] [-workers N] [-json] [-outdir dir]
(Also enabled with FARI_EXPERIMENTAL_APP=1)`

func runHuntCommand(args []string, presetSet, presetVal bool, stderr io.Writer) error {
	fs := flag.NewFlagSet("faric hunt", flag.ContinueOnError)
	fs.SetOutput(stderr)
	var (
		experimental, jsonOut bool
		opts                  hunt.Options
		budget                time.Duration
		targets, outdir       string
	)
	fs.BoolVar(&experimental, "experimental-app", presetVal, "opt in to Fari 5 application profile (or set FARI_EXPERIMENTAL_APP=1)")
	fs.Uint64Var(&opts.Seed, "seed", 1, "seed of the first program; later programs use the following seeds")
	fs.IntVar(&opts.Programs, "programs", 10, "random programs to generate")
	fs.DurationVar(&budget, "time", 0, "start no new program after this long (0 means no limit)")
	fs.StringVar(&targets, "targets", "go,python,js,otp,wasm", "comma-separated backends to compare with the evaluator: go,python,js,otp,wasm")
	fs.IntVar(&opts.Workers, "workers", 2, "programs to run at the same time")
	fs.BoolVar(&jsonOut, "json", false, "write the JSON report to standard output")
	fs.StringVar(&outdir, "outdir", "", "new directory for report.json and one source file per finding")
	if err := fs.Parse(args); err != nil {
		return err
	}
	flagSet := false
	fs.Visit(func(f *flag.Flag) { flagSet = flagSet || f.Name == "experimental-app" })
	if !isExperimentalAppEnabled(presetSet || flagSet, experimental) {
		return errors.New("F5-TARGET: faric hunt requires -experimental-app or FARI_EXPERIMENTAL_APP=1")
	}
	if fs.NArg() != 0 {
		return errors.New(huntUsage)
	}
	if opts.Programs < 1 || opts.Workers < 1 || budget < 0 {
		return errors.New("faric hunt needs -programs and -workers of at least 1 and a -time that is not negative")
	}
	parsed, err := parseTestTargets("faric hunt", targets, append(harness.AllSupportedTargets(), harness.TargetWasm))
	if err != nil {
		return err
	}
	parsed = slices.DeleteFunc(parsed, func(t harness.TargetKind) bool { return t == harness.TargetEval })
	if len(parsed) == 0 {
		return errors.New("faric hunt needs a backend to compare with the evaluator")
	}
	opts.Run.Targets = parsed
	if outdir != "" {
		if _, err := os.Lstat(outdir); err == nil {
			return fmt.Errorf("%s already exists", outdir)
		}
	}
	if err := hunt.Check(opts); err != nil {
		return err
	}

	ctx := context.Background()
	if budget > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, budget)
		defer cancel()
	}
	rep := hunt.Run(ctx, opts, func(format string, a ...any) { fmt.Fprintf(stderr, format+"\n", a...) })
	raw, err := json.MarshalIndent(rep, "", "  ")
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	if outdir != "" {
		files := map[string][]byte{"report.json": raw}
		for i, f := range rep.Findings {
			files[f.Name(i+1)] = []byte(f.File())
		}
		if err := writeBundleDir(outdir, files); err != nil {
			return err
		}
	}
	if jsonOut {
		_, err = os.Stdout.Write(raw)
	} else {
		_, err = io.WriteString(os.Stdout, rep.Text())
	}
	if err != nil {
		return err
	}
	if len(rep.Findings) > 0 {
		return fmt.Errorf("faric hunt: %d disagreements", len(rep.Findings))
	}
	return nil
}
