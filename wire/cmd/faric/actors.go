package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/actor"
	"github.com/WillBeebe/comlink/experiments/fari/wire/link"
)

// Receipts belong to independent, freshly signed pairs. DecodeResults checks
// each exchange's references locally before comparing the two conversations.
func compareActors(goPath, rustPath string, args []string, stdout, stderr io.Writer) error {
	opts, err := actor.ParseOptions(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	common := []string{"-json", "-timeout", opts.Timeout.String()}
	if opts.Worker {
		return errors.New("run the deployed native binary in worker mode")
	}
	if opts.Peer != "" {
		common = append(common, "-peer", opts.Peer)
	}
	if opts.Interrupt != "" {
		common = append(common, "-interrupt-after", opts.Interrupt)
	}
	if opts.Memory != "" {
		common = append(common, "-memory", opts.Memory)
	}
	var traces [2][]actor.Result
	for i, path := range [...]string{goPath, rustPath} {
		// The child enforces -timeout. Allow its deferred handset shutdown
		// and socket cleanup to finish before the outer process watchdog.
		deadline := time.Now().Add(opts.Timeout).Add(250 * time.Millisecond)
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		flags := slices.Clone(common)
		name := []string{"go", "rust"}[i]
		if opts.Mailbox != "" {
			flags = append(flags, "-mailbox", filepath.Join(opts.Mailbox, name))
		}
		if opts.Events != "" {
			flags = append(flags, "-events", opts.Events+"."+name)
		}
		cmd := exec.CommandContext(ctx, path, flags...)
		cmd.WaitDelay = time.Second
		data, err := cmd.Output()
		expired := ctx.Err()
		cancel()
		backend := [...]string{"Go", "Rust"}[i]
		if err != nil {
			if expired != nil {
				return fmt.Errorf("%s actors: %w", backend, expired)
			}
			var status *exec.ExitError
			if errors.As(err, &status) && len(status.Stderr) > 0 {
				return fmt.Errorf("%s actors: %w: %s", backend, err, strings.TrimSpace(string(status.Stderr)))
			}
			return fmt.Errorf("%s actors: %w", backend, err)
		}
		traces[i], err = actor.DecodeResults(data)
		if err != nil {
			return fmt.Errorf("%s actors: %w", backend, err)
		}
	}
	if len(traces[0]) != len(traces[1]) {
		return fmt.Errorf("different exchange counts (Go %d, Rust %d)", len(traces[0]), len(traces[1]))
	}
	same := func(a, b link.Receipt) bool { return a.Kind == b.Kind && slices.Equal(a.Tokens, b.Tokens) }
	for i, x := range traces[0] {
		y := traces[1][i]
		if x.From != y.From || x.To != y.To || x.Ticket != y.Ticket || x.ReplyLine != y.ReplyLine ||
			!same(x.Request, y.Request) || !same(x.Response, y.Response) {
			return fmt.Errorf("Go and Rust disagree at exchange %d (Go ticket %q, Rust ticket %q)", i+1, x.Ticket, y.Ticket)
		}
	}
	return actor.Render(traces[0], opts, stdout)
}
