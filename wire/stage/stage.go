// Package stage is the shared runtime for programs emitted by faric.
package stage

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/link"
	"github.com/WillBeebe/comlink/experiments/fari/wire/notation"
	"github.com/WillBeebe/comlink/experiments/fari/wire/score"
	"github.com/WillBeebe/comlink/experiments/fari/wire/timeline"
)

type Session struct {
	history    *history
	store      timeline.Store
	count      int
	record     bool
	routes     Routes
	Input      []uint16
	pair       *link.Pair
	out        io.Writer
	json, text bool
	tape       score.Tape
	root       string
}

// Release drops the generated program's reference. It leaves receipts already
// admitted to the verified graph and explicit output snapshots untouched.
func Release(r *link.Receipt) { *r = link.Receipt{} }

func Equal(a, b []uint16) bool             { return slices.Equal(a, b) }
func Failed(line int, expect string) error { return fmt.Errorf("line %d: %s failed", line, expect) }

func (s *Session) Send(line int, name, from, kind string, payload []uint16, reply string) (link.Receipt, error) {
	r, err := s.pair.Send(from, kind, payload, reply)
	if err != nil {
		return r, fmt.Errorf("line %d: %s: %w", line, name, err)
	}
	s.count++
	if s.record {
		if err := s.tape.Append(score.Phrase{From: r.From, Kind: r.Kind, Tokens: r.Tokens}); err != nil {
			return r, fmt.Errorf("line %d: %w", line, err)
		}
	}
	s.root = r.Root
	if s.text {
		err = WriteText(s.out, r.Kind, r.Tokens)
	} else if s.json {
		err = json.NewEncoder(s.out).Encode(struct {
			Line int
			Name string
			link.Receipt
		}{line, name, r})
	} else {
		_, err = fmt.Fprintf(s.out, "%2d  %s  %-10s <%s>%s\n", r.Seq, r.From, name, r.Kind, notation.Spell(r.Tokens))
	}
	return r, err
}

type Program func(*Session) error

func Main(sourceDigest string, defaults []uint16, program Program) {
	err := Execute(os.Args[1:], os.Stdout, os.Stderr, sourceDigest, defaults, program)
	if code := ExitCode(os.Stderr, err); code != 0 {
		os.Exit(code)
	}
}

// ExitCode prints an execution error once and treats a help request as success.
func ExitCode(stderr io.Writer, err error) int {
	if err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(stderr, "fari:", err)
		return 1
	}
	return 0
}

// Execute handles arguments excluding the program name. It runs the callback
// synchronously on a fresh pair and renders audio only on success.
func Execute(args []string, out, stderr io.Writer, digest string, defaults []uint16, program Program) error {
	fs := flag.NewFlagSet("fari", flag.ContinueOnError)
	fs.SetOutput(stderr)
	store := MemoryFlags(fs)
	var input string
	if defaults != nil {
		fs.StringVar(&input, "input", notation.Spell(defaults), fmt.Sprintf("supply 1 to %d glyphs from <00> through <15>", limits.V0.InputSymbols))
	}
	port := fs.Int("port", 8080, "HTTP port on 127.0.0.1 (0 chooses an available port)")
	plan := fs.Bool("plan", false, "preview routes and memory writes on stderr without listening or committing")
	wav := fs.String("wav", "", "render verified speech to a new stereo WAV file")
	text := fs.Bool("text", false, "read complete nonempty messages as pairs of printable ASCII nibbles")
	stream := fs.Bool("json", false, "emit one verified receipt per line")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if *text && *stream {
		return errors.New("choose either -text or -json")
	}
	if *port < 0 || *port > 65535 {
		return errors.New("port must be in 0..65535")
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected argument")
	}
	tokens, err := notation.Parse(input)
	if err != nil {
		return err
	}
	if defaults != nil && len(tokens) == 0 {
		return errors.New("expected at least one input symbol")
	}
	s := &Session{record: *wav != "", Input: tokens, out: out, json: *stream, text: *text}
	s.store = *store
	defer s.tape.Reset()
	// Bind the exact source and invocation to this disposable pair.
	binding := sha256.Sum256([]byte(strings.Join([]string{"fari/source/1", digest, input, "a", "b"}, "\x00")))
	err = link.WithPair(fmt.Sprintf("%x", binding), func(p *link.Pair) error {
		s.pair = p
		defer func() { s.pair = nil; s.Input = nil }()
		return program(s)
	})
	if err != nil {
		return err
	}
	proposal := Plan{Routes: s.routes}
	if s.history != nil {
		proposal.Head, proposal.Writes = s.history.head, s.history.writes
		proposal.Memory = s.history.plan
		if w := s.history.window; w != nil {
			proposal.Memory.Decoded = w.Decoded
			proposal.Memory.Events = w.Head.Events
		}
		s.history = nil
	}
	if *wav != "" {
		if err := renderNew(*wav, s.tape.Render); err != nil {
			return err
		}
	}
	s.tape.Reset()
	if !s.json && !s.text {
		_, err = fmt.Fprintf(out, "%d verified frames  root %s\n", s.count, s.root)
	}
	if err != nil {
		return err
	}
	if err = proposal.Publish(*store, *plan, stderr); err != nil {
		return err
	}
	if *plan || len(s.routes) == 0 {
		return nil
	}
	return Listen(s.routes, *port, stderr)
}

func renderNew(path string, render func(io.Writer) error) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	err = render(f)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		os.Remove(path)
		return errors.Join(err, closeErr)
	}
	return nil
}

// WriteText is an explicit local interpretation, independent of wire semantics.
// Each pair of four-bit symbols yields one printable ASCII character.
func WriteText(w io.Writer, kind string, tokens []uint16) error {
	if kind == "part" || kind == "cancel" || len(tokens) == 0 {
		return nil
	}
	if len(tokens)%2 != 0 {
		return errors.New("text requires pairs of symbols")
	}
	var b strings.Builder
	for i := 0; i < len(tokens); i += 2 {
		ch := tokens[i]<<4 | tokens[i+1]
		if tokens[i] > 15 || tokens[i+1] > 15 || ch < 32 || ch > 126 {
			return fmt.Errorf("expected printable ASCII at pair %d", i/2+1)
		}
		b.WriteByte(byte(ch))
	}
	_, err := fmt.Fprintln(w, b.String())
	return err
}
