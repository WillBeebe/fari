package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

type options struct{ generator, seed, budget string }

func parseOptions(getenv func(string) string) (options, error) {
	value := func(k, d string) string {
		if s := getenv(k); s != "" {
			return s
		}
		return d
	}
	o := options{value("FARI_DIFF_GENERATOR", "v2"), value("FARI_DIFF_SEED", "1"), value("FARI_DIFF_BUDGET", "16")}
	if o.generator != "v1" && o.generator != "v2" {
		return o, errors.New("FARI_DIFF_GENERATOR must be v1 or v2")
	}
	seed, err := strconv.ParseUint(o.seed, 10, 64)
	if err != nil || strconv.FormatUint(seed, 10) != o.seed {
		return o, errors.New("FARI_DIFF_SEED must be an unsigned 64-bit decimal integer without leading zeros")
	}
	budget, err := strconv.ParseUint(o.budget, 10, 31)
	if err != nil || budget == 0 || strconv.FormatUint(budget, 10) != o.budget {
		return o, errors.New("FARI_DIFF_BUDGET must be a positive 32-bit decimal integer without leading zeros")
	}
	return o, nil
}

// Never mix a stale counterexample with a new run.
func freshDir(path string) (string, error) {
	if path == "" {
		root := filepath.Join("..", "runs")
		if err := os.MkdirAll(root, 0755); err != nil {
			return "", err
		}
		return os.MkdirTemp(root, "differential.")
	}
	path = filepath.Clean(path)
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return "", err
	}
	if err := os.Mkdir(path, 0755); err != nil {
		return "", fmt.Errorf("FARI_DIFF_OUT must be a fresh directory: %w", err)
	}
	return path, nil
}

func differential(stdout io.Writer) (err error) {
	o, err := parseOptions(os.Getenv)
	if err != nil {
		return usageError{err}
	}
	dir, err := freshDir(os.Getenv("FARI_DIFF_OUT"))
	if err != nil {
		return usageError{err}
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	log, err := os.Create(filepath.Join(dir, "run.log"))
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, log.Close()) }()
	out := io.MultiWriter(stdout, log)
	fmt.Fprintf(out, "Differential check with generator %s, seed %s and budget %s. Results in %s\n", o.generator, o.seed, o.budget, dir)
	defer func() {
		if err != nil {
			fmt.Fprintln(log, err)
		}
	}()
	if _, err := exec.LookPath("erlc"); err != nil {
		return err
	}
	probe := exec.Command("erl", "+S", "2:2", "-noshell", "-eval", "io:put_chars(erlang:system_info(otp_release)), halt().")
	probe.Stderr = out
	b, err := probe.Output()
	if err != nil {
		return fmt.Errorf("query Erlang release: %w", err)
	}
	release, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || release < 27 {
		return fmt.Errorf("Erlang/OTP 27+ required, found %q", b)
	}
	if err := runGo(out, "version"); err != nil {
		return err
	}
	fmt.Fprintf(out, "Erlang/OTP %d\n", release)
	if err := media(out); err != nil {
		return err
	}
	if err := runGo(out, "test", "-mod=readonly", "-count=1", "./cmd/observation-replay", "./internal/observation", "./cmd/faridiff",
		"./fari4/coordinator/...", "./fari4/media/...", "./fari5/...", "./cmd/media-eval", "./fari4/modules"); err != nil {
		return err
	}
	if err := runGo(out, "test", "-mod=readonly", "-count=1", "-run", "Async|TextLiteral|AwaitGroupAnyFirstVerified",
		"./cmd/faric", "./fari4", "./fari4/codegen", "./actor"); err != nil {
		return err
	}
	return runGo(out, "run", "-mod=readonly", "./cmd/faridiff", "-generator", o.generator, "-seed", o.seed, "-budget", o.budget, "-out", filepath.Join(dir, "witness"))
}
