package actor

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/link"
	"github.com/WillBeebe/comlink/experiments/fari/wire/notation"
	"github.com/WillBeebe/comlink/experiments/fari/wire/score"
	"github.com/WillBeebe/comlink/experiments/fari/wire/stage"
)

// Options are shared by generated executables and the dual-backend runner.
type Options struct {
	Memory                           string
	Timeout                          time.Duration
	JSON, Text                       bool
	WAV                              string
	Mailbox, Peer, Events, Interrupt string
	Worker                           bool
}

// ParseOptions accepts arguments without the executable name.
func ParseOptions(args []string, stderr io.Writer) (Options, error) {
	var o Options
	fs := flag.NewFlagSet("fari", flag.ContinueOnError)
	fs.SetOutput(stderr)
	fs.StringVar(&o.Memory, "memory", "", "read actor timelines from this directory")
	fs.DurationVar(&o.Timeout, "timeout", 30*time.Second, "deadline for each actor execution")
	fs.BoolVar(&o.JSON, "json", false, "emit one verified exchange per line in await order")
	fs.BoolVar(&o.Text, "text", false, "read printable ASCII from symbol pairs")
	fs.StringVar(&o.WAV, "wav", "", "render requests and replies to a new stereo WAV")
	fs.StringVar(&o.Mailbox, "mailbox", "", "private durable actor directory")
	fs.StringVar(&o.Peer, "peer", "", "destination SSH alias=/absolute/worker or local=loopback")
	fs.StringVar(&o.Events, "events", "", "write a new metadata-only migration log")
	fs.StringVar(&o.Interrupt, "interrupt-after", "", "exercise recovery by ending the isolated worker after this ticket commits, before reply")
	fs.BoolVar(&o.Worker, "worker", false, "serve the actor on a private Comlink stdio stream")
	if err := fs.Parse(args); err != nil {
		return o, err
	}
	switch {
	case (o.Worker || o.Peer != "" || o.Events != "" || o.Interrupt != "") && o.Mailbox == "":
		return o, errors.New("durable options require -mailbox DIR")
	case o.Interrupt != "" && (!actorName.MatchString(o.Interrupt) || o.Peer == ""):
		return o, errors.New("interruption requires a remote ticket and -peer")
	case o.Worker && (o.Peer != "" || o.Memory != "" || o.Events != "" || o.JSON || o.Text || o.WAV != ""):
		return o, errors.New("worker accepts only a mailbox and timeout")
	case fs.NArg() != 0:
		return o, errors.New("unexpected argument")
	case o.Timeout <= 0:
		return o, errors.New("timeout must be positive")
	case o.JSON && o.Text:
		return o, errors.New("choose either -text or -json")
	}
	return o, nil
}

var traceDigest = regexp.MustCompile(`^[0-9a-f]{64}$`)

// checkResults checks the receipt relationships within a run. The handsets
// verify the cryptography before producing these receipts.
func checkResults(results []Result) (int, error) {
	if len(results) == 0 || len(results) > maxTickets {
		return 0, fmt.Errorf("expected 1 to %d actor exchanges", maxTickets)
	}
	actors, tickets := map[string]bool{}, map[string]bool{}
	ids, roots := map[string]bool{}, map[string]bool{}
	for i, r := range results {
		if !actorName.MatchString(r.From) || !actorName.MatchString(r.To) || r.From == r.To ||
			!actorName.MatchString(r.Ticket) || r.ReplyLine < 1 {
			return 0, fmt.Errorf("invalid actor exchange %d", i+1)
		}
		actors[r.From], actors[r.To] = true, true
		if len(actors) > maxActors {
			return 0, fmt.Errorf("more than %d actors", maxActors)
		}
		if tickets[r.Ticket] {
			return 0, fmt.Errorf("duplicate ticket %q", r.Ticket)
		}
		tickets[r.Ticket] = true
		q, a := r.Request, r.Response
		if q.From != "a" || q.Seq != 1 || q.ReplyTo != "" || (q.Kind != "say" && q.Kind != "teach") || len(q.Tokens) == 0 ||
			a.From != "b" || a.Seq != 2 || a.ReplyTo != q.ID || (a.Kind != "echo" && a.Kind != "refer" && a.Kind != "which") {
			return 0, fmt.Errorf("uncorrelated request or reply for ticket %q", r.Ticket)
		}
		for _, f := range [...]link.Receipt{q, a} {
			if !traceDigest.MatchString(f.ID) || !traceDigest.MatchString(f.Root) || ids[f.ID] || roots[f.Root] {
				return 0, fmt.Errorf("invalid or repeated receipt for ticket %q", r.Ticket)
			}
			ids[f.ID], roots[f.Root] = true, true
			if f.Tokens == nil || !actorSymbols(f.Tokens) {
				return 0, fmt.Errorf("invalid payload for ticket %q", r.Ticket)
			}
		}
	}
	return len(actors), nil
}

// DecodeResults accepts only the JSON lines emitted by Render. Requiring the
// canonical encoding also rejects duplicate fields and null numeric elements.
func DecodeResults(data []byte) ([]Result, error) {
	scan := bufio.NewScanner(bytes.NewReader(data))
	var results []Result
	for scan.Scan() {
		var r Result
		if len(results) >= maxTickets || json.Unmarshal(scan.Bytes(), &r) != nil {
			return nil, fmt.Errorf("invalid actor trace at exchange %d", len(results)+1)
		}
		encoded, err := json.Marshal(r)
		if err != nil || !bytes.Equal(encoded, scan.Bytes()) {
			return nil, fmt.Errorf("noncanonical actor trace at exchange %d", len(results)+1)
		}
		results = append(results, r)
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	if _, err := checkResults(results); err != nil {
		return nil, err
	}
	return results, nil
}

// Render presents completed exchanges in await order. The transcript is
// buffered so failed validation, text conversion or scoring emits no prefix.
func Render(results []Result, opts Options, out io.Writer) error {
	count, err := checkResults(results)
	if err != nil {
		return err
	}
	if opts.JSON && opts.Text {
		return errors.New("choose either -text or -json")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	var tape score.Tape
	for i, r := range results {
		if opts.JSON {
			if err := enc.Encode(r); err != nil {
				return err
			}
		} else if !opts.Text {
			fmt.Fprintf(&buf, "%2d  %s  %s → %s  <%s>%s\n", i+1, r.Ticket, r.From, r.To, r.Request.Kind, notation.Spell(r.Request.Tokens))
			fmt.Fprintf(&buf, "    %*s  %s → %s  <%s>%s  (line %d)\n", len(r.Ticket), "", r.To, r.From, r.Response.Kind, notation.Spell(r.Response.Tokens), r.ReplyLine)
		}
		for _, f := range [...]link.Receipt{r.Request, r.Response} {
			if opts.Text {
				if err := stage.WriteText(&buf, f.Kind, f.Tokens); err != nil {
					return fmt.Errorf("ticket %q: %w", r.Ticket, err)
				}
			}
			if opts.WAV != "" {
				if err := tape.Append(score.Phrase{From: f.From, Kind: f.Kind, Tokens: f.Tokens}); err != nil {
					return fmt.Errorf("ticket %q: %w", r.Ticket, err)
				}
			}
		}
	}
	if !opts.JSON && !opts.Text {
		word := "exchanges"
		if len(results) == 1 {
			word = "exchange"
		}
		fmt.Fprintf(&buf, "%d actors  %d %s  %d verified frames\n", count, len(results), word, 2*len(results))
	}
	if opts.WAV != "" {
		if err := publishScore(opts.WAV, &tape); err != nil {
			return err
		}
	}
	_, err = buf.WriteTo(out)
	return err
}

func publishScore(path string, tape *score.Tape) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".fari-actor-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if err := errors.Join(tape.Render(f), f.Close()); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}
