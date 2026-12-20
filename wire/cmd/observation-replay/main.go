// Command observation-replay evaluates the same ordered measurements on Go
// and OTP actors. Each NDJSON input line produces exactly one response. A
// transport failure terminates the run before publishing the affected trace.
package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"time"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/internal/observation"
)

const (
	maxEvents = 64
	timeout   = 10 * time.Second
)

type trace = observation.Trace

type report struct {
	State   string `json:"state"`
	Verdict string `json:"verdict"`
}

type result struct {
	Go  []report `json:"go"`
	OTP []report `json:"otp"`
}

func main() {
	pin := observation.SourceSHA256
	// Pin an alternate OTP fixture only for a deliberate differential control.
	if other, ok := os.LookupEnv("OBSERVATION_OTP_SHA256"); ok {
		pin = other
	}
	if err := run(os.Stdin, os.Stdout, os.Getenv("OBSERVATION_BEAM_DIR"), pin); err != nil {
		fmt.Fprintln(os.Stderr, "observation-replay:", err)
		os.Exit(1)
	}
}

func run(input io.Reader, output io.Writer, dir, pin string) (err error) {
	if dir == "" {
		return errors.New("OBSERVATION_BEAM_DIR must name the compiled OTP directory")
	}
	if len(pin) != 64 {
		return errors.New("expected a pinned OTP source SHA-256")
	}
	dir, err = filepath.Abs(dir)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	cmd := exec.CommandContext(ctx, "erl", "+S", "2:2", "-noshell", "-pa", dir, "-s", "observation_runner", "main")
	cmd.Dir = dir
	cmd.Stderr = os.Stderr
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	if err = cmd.Start(); err != nil {
		return err
	}
	defer func() {
		in.Close()
		if err != nil {
			cancel()
		}
		defer time.AfterFunc(timeout, cancel).Stop()
		if waitErr := cmd.Wait(); err == nil {
			err = waitErr
		}
	}()

	requests, responses := json.NewEncoder(in), bufio.NewScanner(out)
	// A hung VM must not masquerade as an alternate verdict. Include startup
	// and the write to the pipe in the bound, but allow idle time between lines.
	exchange := func(t *trace) error {
		defer time.AfterFunc(timeout, cancel).Stop()
		if t != nil {
			if err := requests.Encode(t); err != nil {
				return err
			}
		}
		if responses.Scan() {
			return nil
		}
		if ctx.Err() != nil {
			return errors.New("OTP timeout")
		}
		if err := responses.Err(); err != nil {
			return err
		}
		return errors.New("OTP closed before replying")
	}
	if err = exchange(nil); err != nil {
		return err
	}
	if responses.Text() != pin {
		return fmt.Errorf("OTP source digest %q does not match pin %q", responses.Text(), pin)
	}

	// Scanner caps a line at 64 KiB. Re-encode the validated Go values so
	// omitted fields, escaped UTF-8 and UInts have one meaning on both hosts.
	lines, results := bufio.NewScanner(input), json.NewEncoder(output)
	for line := 1; lines.Scan(); line++ {
		t, err := parse(lines.Bytes())
		if err != nil {
			return fmt.Errorf("trace %d: %w", line, err)
		}
		goReports, err := runGo(ctx, t)
		if err != nil {
			return fmt.Errorf("trace %d Go: %w", line, err)
		}
		if err := exchange(&t); err != nil {
			return fmt.Errorf("trace %d OTP: %w", line, err)
		}
		var otpReports []report
		if err := json.Unmarshal(responses.Bytes(), &otpReports); err != nil {
			return fmt.Errorf("trace %d OTP: %w", line, err)
		}
		if otpReports == nil || len(otpReports) != len(t.Events) {
			return fmt.Errorf("trace %d OTP: expected %d replies, got %d", line, len(t.Events), len(otpReports))
		}
		if err := results.Encode(result{Go: goReports, OTP: otpReports}); err != nil {
			return err
		}
	}
	return lines.Err()
}

func parse(line []byte) (trace, error) {
	var t trace
	if !utf8.Valid(line) {
		return t, errors.New("invalid UTF-8")
	}
	dec := json.NewDecoder(bytes.NewReader(line))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&t); err != nil {
		return t, err
	}
	if dec.Decode(new(any)) != io.EOF {
		return t, errors.New("trailing data")
	}
	if t.Events == nil || len(t.Events) > maxEvents {
		return t, fmt.Errorf("expected events array with at most %d measurements", maxEvents)
	}
	return t, nil
}

func runGo(parent context.Context, t trace) ([]report, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	in, out := observation.Open(ctx, t.Epoch)
	reports := make([]report, 0, len(t.Events))
	for batch := range slices.Chunk(t.Events, 2) {
		for _, measurement := range batch {
			event, err := observation.FromMeasurement(measurement)
			if err != nil {
				return nil, err
			}
			select {
			case in <- event:
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
		for range batch {
			select {
			case r, ok := <-out:
				if !ok {
					return nil, errors.New("actor closed before replying")
				}
				if r.Err != nil {
					return nil, r.Err
				}
				reports = append(reports, report{State: r.State, Verdict: r.Verdict})
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	close(in)
	select {
	case _, ok := <-out:
		if ok {
			return nil, errors.New("unexpected extra actor reply")
		}
		return reports, ctx.Err()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}
