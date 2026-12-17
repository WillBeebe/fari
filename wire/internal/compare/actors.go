package compare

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
	"sync"
	"time"

	"github.com/WillBeebe/fari/wire/actor"
	"github.com/WillBeebe/fari/wire/link"
)

// Actors compares Fari 1 actor programs. Receipts belong to independent,
// freshly signed pairs. DecodeResults checks each exchange's references
// locally before comparing the two conversations.
func Actors(goPath, rustPath string, args []string, stdout, stderr io.Writer) error {
	return ActorsWithSource(goPath, rustPath, "", false, args, stdout, stderr)
}

// ActorsV1 compares Fari 2 actors, including group replies.
func ActorsV1(goPath, rustPath string, args []string, stdout, stderr io.Writer) error {
	return ActorsWithSource(goPath, rustPath, "", true, args, stdout, stderr)
}

func actorPoolPrefix(name string) string {
	base, _, ok := strings.Cut(name, "[")
	if !ok || base == "" || !strings.HasSuffix(name, "]") {
		return ""
	}
	return base
}

// ActorsWithSource renders the validated primary trace using the same source
// bytes embedded in each binary. Without source, render just the melody.
func ActorsWithSource(goPath, rustPath, source string, v1 bool, args []string, stdout, stderr io.Writer) error {
	opts, err := actor.ParseOptions(args, stderr)
	if errors.Is(err, flag.ErrHelp) {
		return nil
	}
	if err != nil {
		return err
	}
	opts.Source = source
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
	var errs [2]error
	runBackend := func(i int) {
		path := [2]string{goPath, rustPath}[i]
		// The child enforces -timeout. Allow its deferred handset shutdown
		// and socket cleanup to finish before the outer process watchdog.
		deadline := time.Now().Add(opts.Timeout).Add(250 * time.Millisecond)
		ctx, cancel := context.WithDeadline(context.Background(), deadline)
		flags := slices.Clone(common)
		name := [2]string{"go", "rust"}[i]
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
		backend := [2]string{"Go", "Rust"}[i]
		if err != nil {
			if expired != nil {
				errs[i] = fmt.Errorf("%s actors: %w", backend, expired)
				return
			}
			var status *exec.ExitError
			if errors.As(err, &status) && len(status.Stderr) > 0 {
				errs[i] = fmt.Errorf("%s actors: %w: %s", backend, err, strings.TrimSpace(string(status.Stderr)))
				return
			}
			errs[i] = fmt.Errorf("%s actors: %w", backend, err)
			return
		}
		if v1 {
			traces[i], err = actor.DecodeResultsV1(data)
		} else {
			traces[i], err = actor.DecodeResults(data)
		}
		if err != nil {
			errs[i] = fmt.Errorf("%s actors: %w", backend, err)
		}
	}
	if opts.Peer == "" || opts.Peer == "local=loopback" {
		var wg sync.WaitGroup
		for i := range 2 {
			wg.Add(1)
			go func(i int) {
				defer wg.Done()
				runBackend(i)
			}(i)
		}
		wg.Wait()
	} else {
		runBackend(0)
		if errs[0] == nil {
			runBackend(1)
		}
	}
	if errs[0] != nil {
		return errs[0]
	}
	if errs[1] != nil {
		return errs[1]
	}
	if len(traces[0]) != len(traces[1]) {
		return fmt.Errorf("different exchange counts (Go %d, Rust %d)", len(traces[0]), len(traces[1]))
	}
	same := func(a, b link.Receipt) bool { return a.Kind == b.Kind && slices.Equal(a.Tokens, b.Tokens) }
	for i, x := range traces[0] {
		y := traces[1][i]
		if v1 && x.Await == "any" && y.Await == "any" {
			// docs/fari2.md §11 item 12: compare `await ... any` rounds by membership.
			px, py := actorPoolPrefix(x.To), actorPoolPrefix(y.To)
			if x.Group == "" || x.Group != y.Group || x.From != y.From || !same(x.Request, y.Request) ||
				px == "" || px != py ||
				actorPoolPrefix(x.Ticket) != x.Group || actorPoolPrefix(y.Ticket) != y.Group ||
				x.Ticket[len(x.Group):] != x.To[len(px):] || y.Ticket[len(y.Group):] != y.To[len(py):] {
				return fmt.Errorf("Go and Rust disagree at exchange %d (Go ticket %q, Rust ticket %q)", i+1, x.Ticket, y.Ticket)
			}
			continue
		}
		if (v1 && (x.Group != y.Group || x.Await != y.Await)) ||
			x.From != y.From || x.To != y.To || x.Ticket != y.Ticket || x.ReplyLine != y.ReplyLine ||
			!same(x.Request, y.Request) || !same(x.Response, y.Response) {
			return fmt.Errorf("Go and Rust disagree at exchange %d (Go ticket %q, Rust ticket %q)", i+1, x.Ticket, y.Ticket)
		}
	}
	if v1 {
		return actor.RenderV1(traces[0], opts, stdout)
	}
	return actor.Render(traces[0], opts, stdout)
}
