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
	"strconv"
	"time"

	"github.com/WillBeebe/fari/wire/link"
	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/score"
	"github.com/WillBeebe/fari/wire/stage"
)

// Options are shared by generated executables and the dual-backend runner.
type Options struct {
	Memory                           string
	Timeout                          time.Duration
	JSON, Text                       bool
	WAV                              string
	Mailbox, Peer, Events, Interrupt string
	Worker                           bool
	// Source is the exact compiled program, never a command-line flag.
	// Leave empty to render a standalone trace as the original melody.
	Source string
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
	fs.StringVar(&o.WAV, "wav", "", "record source, requests and replies in a new stereo WAV")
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

// checkResults checks the v0 receipt relationships within a run. The handsets
// verify the cryptography before producing these receipts.
func checkResults(results []Result) (int, error) {
	return checkResultsWithLimits(results, actorV0, false)
}

func checkResultsWithLimits(results []Result, version actorVersion, allowEmpty bool) (int, error) {
	lim := version.limits()
	v1 := version != actorV0
	if (!allowEmpty && len(results) == 0) || len(results) > lim.Tickets {
		return 0, fmt.Errorf("expected 1 to %d actor exchanges", lim.Tickets)
	}
	validActor := actorName.MatchString
	if v1 {
		validActor = validV1ActorName
	}
	actors, tickets := map[string]bool{}, map[string]bool{}
	ids, roots := map[string]bool{}, map[string]bool{}
	for i, r := range results {
		if !validActor(r.From) || !validActor(r.To) || r.From == r.To ||
			!validActor(r.Ticket) || r.ReplyLine < 1 {
			return 0, fmt.Errorf("invalid actor exchange %d", i+1)
		}
		if r.Group != "" && (!v1 || !actorName.MatchString(r.Group)) {
			return 0, fmt.Errorf("invalid actor exchange group %d", i+1)
		}
		if r.Await != "" && (!v1 || r.Group == "" || (r.Await != "all" && r.Await != "any" && r.Await != "count" && r.Await != "tally")) {
			return 0, fmt.Errorf("invalid actor exchange await mode %d", i+1)
		}
		actors[r.From], actors[r.To] = true, true
		if len(actors) > lim.Actors {
			return 0, fmt.Errorf("more than %d actors", lim.Actors)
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
			if f.Tokens == nil || !version.validSymbols(f.Tokens, lim.FrameSymbols) {
				return 0, fmt.Errorf("invalid payload for ticket %q", r.Ticket)
			}
		}
	}
	return len(actors), nil
}

// DecodeResults accepts only the v0 JSON lines emitted by Render. Requiring the
// canonical encoding also rejects duplicate fields and null numeric elements.
func DecodeResults(data []byte) ([]Result, error) {
	return decodeResults(data, actorV0, false)
}

// DecodeResultsV1 accepts Fari 2 (v1) JSON lines emitted by RenderV1, including
// empty traces when a group await yielded zero verified replies.
func DecodeResultsV1(data []byte) ([]Result, error) {
	return decodeResults(data, actorV1, true)
}

// DecodeResults64 validates a Fari 3 trace, including symbols through <63>.
func DecodeResults64(data []byte) ([]Result, error) {
	return decodeResults(data, actor64, true)
}

func decodeResults(data []byte, version actorVersion, allowEmpty bool) ([]Result, error) {
	lim := version.limits()
	scan := bufio.NewScanner(bytes.NewReader(data))
	if version != actorV0 {
		scan.Buffer(make([]byte, 64*1024), 256*1024)
	}
	var results []Result
	for scan.Scan() {
		var r Result
		if len(results) >= lim.Tickets || json.Unmarshal(scan.Bytes(), &r) != nil {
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
	if _, err := checkResultsWithLimits(results, version, allowEmpty); err != nil {
		return nil, err
	}
	return results, nil
}

// Render presents completed v0 exchanges in await order. The transcript is
// buffered so failed validation, text conversion or scoring emits no prefix.
func Render(results []Result, opts Options, out io.Writer) error {
	return renderResults(results, opts, out, actorV0, false)
}

// RenderV1 presents completed v1 exchanges in await order.
func RenderV1(results []Result, opts Options, out io.Writer) error {
	return renderResults(results, opts, out, actorV1, true)
}

// Render64 presents completed Fari 3 exchanges in await order.
func Render64(results []Result, opts Options, out io.Writer) error {
	return renderResults(results, opts, out, actor64, true)
}

// ScoreEvent describes one phrase or group chord rendered into a WAV score.
type ScoreEvent struct {
	Group  string
	Ticket string
	Phrase *score.Phrase
	Chord  *score.Chord
}

// ScoreEvents maps verified exchanges to ordered score events. Exchanges
// sharing a non-empty Group collapse at the group's first appearance into the
// conductor's single request phrase followed by one chord of all verified
// replies. Non-group exchanges become a request phrase and reply phrase pair.
func ScoreEvents(results []Result) []ScoreEvent {
	events := make([]ScoreEvent, 0, min(len(results), 64))
	groupIdx := make(map[string]int)
	for _, r := range results {
		if r.Group != "" {
			if idx, ok := groupIdx[r.Group]; ok {
				if r.Response.Kind != "part" && r.Response.Kind != "cancel" {
					events[idx].Chord.Voices = append(events[idx].Chord.Voices, score.Voice{Tokens: r.Response.Tokens, Count: 1})
				}
				continue
			}
			req := score.Phrase{From: r.Request.From, Kind: r.Request.Kind, Tokens: r.Request.Tokens}
			var voices []score.Voice
			if r.Response.Kind != "part" && r.Response.Kind != "cancel" {
				voices = []score.Voice{{Tokens: r.Response.Tokens, Count: 1}}
			}
			chord := score.Chord{Voices: voices}
			events = append(events,
				ScoreEvent{Group: r.Group, Ticket: r.Ticket, Phrase: &req},
				ScoreEvent{Group: r.Group, Ticket: r.Ticket, Chord: &chord},
			)
			groupIdx[r.Group] = len(events) - 1
			continue
		}
		for _, f := range [...]link.Receipt{r.Request, r.Response} {
			p := score.Phrase{From: f.From, Kind: f.Kind, Tokens: f.Tokens}
			events = append(events, ScoreEvent{Ticket: r.Ticket, Phrase: &p})
		}
	}
	return events
}

func renderResults(results []Result, opts Options, out io.Writer, version actorVersion, allowEmpty bool) error {
	count, err := checkResultsWithLimits(results, version, allowEmpty)
	if err != nil {
		return err
	}
	if opts.JSON && opts.Text {
		return errors.New("choose either -text or -json")
	}
	var buf bytes.Buffer
	enc := json.NewEncoder(&buf)
	for i, r := range results {
		if opts.JSON {
			if err := enc.Encode(r); err != nil {
				return err
			}
		} else if !opts.Text {
			fmt.Fprintf(&buf, "%2d  %s  %s → %s  <%s>%s\n", i+1, r.Ticket, r.From, r.To, r.Request.Kind, notation.Spell(r.Request.Tokens))
			fmt.Fprintf(&buf, "    %*s  %s → %s  <%s>%s  (line %d)\n", len(r.Ticket), "", r.To, r.From, r.Response.Kind, notation.Spell(r.Response.Tokens), r.ReplyLine)
		}
		if opts.Text {
			for _, f := range [...]link.Receipt{r.Request, r.Response} {
				if err := stage.WriteText(&buf, f.Kind, f.Tokens); err != nil {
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
		var tape *score.Tape
		if version == actor64 {
			tape = score.NewTape64()
		} else {
			tape = score.NewTape(version.limits())
		}
		defer tape.Reset()
		for _, ev := range ScoreEvents(results) {
			if ev.Chord != nil {
				if err := tape.AppendChord(*ev.Chord); err != nil {
					return fmt.Errorf("group %q: %w", ev.Group, err)
				}
				continue
			}
			if err := tape.Append(*ev.Phrase); err != nil {
				return fmt.Errorf("ticket %q: %w", ev.Ticket, err)
			}
		}
		if err := publishScore(opts.WAV, opts.Source, results, tape); err != nil {
			return err
		}
	}
	_, err = buf.WriteTo(out)
	return err
}

func publishScore(path, source string, results []Result, tape *score.Tape) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".fari-actor-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if source == "" {
		err = tape.Render(f)
	} else {
		perf := score.NewPerformance(source)
		// Bind the entire verified trace in await order, even for votes beyond
		// the chord's 16 audible voices. IDs and roots vary with each run.
		for _, r := range results {
			perf.Event("actor", r.From, r.To, r.Ticket, r.Group, r.Await, strconv.Itoa(r.ReplyLine),
				r.Request.Kind, notation.Spell(r.Request.Tokens), r.Response.Kind, notation.Spell(r.Response.Tokens))
		}
		err = perf.Render(f, tape)
	}
	if err := errors.Join(err, f.Close()); err != nil {
		return err
	}
	return os.Link(f.Name(), path)
}
