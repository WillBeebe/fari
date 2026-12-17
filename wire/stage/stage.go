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

	"github.com/WillBeebe/fari/wire/internal/output"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/fari/wire/link"
	"github.com/WillBeebe/fari/wire/notation"
	"github.com/WillBeebe/fari/wire/score"
	"github.com/WillBeebe/fari/wire/timeline"
)

// StreamVersion selects the wire grammar, source binding and runtime bounds.
// Zero preserves the original Fari 1 session and serialized plans.
type StreamVersion uint8

const (
	StreamV0 StreamVersion = iota
	StreamV1
)

func (v StreamVersion) bounds() limits.Limits {
	if v == StreamV1 {
		return limits.V1
	}
	return limits.V0
}

type Session struct {
	version     StreamVersion
	wide        bool
	history     *history
	store       timeline.Store
	count       int
	record      bool
	performance *score.Performance
	sequences   map[string]int
	routes      Routes
	Input       []uint16
	pair        *link.Pair
	out         io.Writer
	json, text  bool
	tape        score.Tape
	root        string
}

// Release drops the generated program's reference. It leaves receipts already
// admitted to the verified graph and explicit output snapshots untouched.
func Release(r *link.Receipt) { *r = link.Receipt{} }

func Equal(a, b []uint16) bool             { return slices.Equal(a, b) }
func Failed(line int, expect string) error { return fmt.Errorf("line %d: %s failed", line, expect) }

func (s *Session) Send(line int, name, from, kind string, payload []uint16, reply string) (link.Receipt, error) {
	maxSymbol := uint16(notation.MaxSymbol)
	if s.wide {
		maxSymbol = notation.MaxSymbol64
	}
	for _, v := range payload {
		if v > maxSymbol {
			return link.Receipt{}, fmt.Errorf("line %d: %s: expected <00> through <%02d>", line, name, maxSymbol)
		}
	}
	r, err := s.pair.Send(from, kind, payload, reply)
	if err != nil {
		return r, fmt.Errorf("line %d: %s: %w", line, name, err)
	}
	s.count++
	if s.record {
		s.recordFrame(line, name, payload, r)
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
			StreamVersion StreamVersion `json:",omitempty"`
		}{line, name, r, s.version})
	} else {
		_, err = fmt.Fprintf(s.out, "%2d  %s  %-10s <%s>%s\n", r.Seq, r.From, name, r.Kind, notation.Spell(r.Tokens))
	}
	return r, err
}

type Program func(*Session) error

// DecisionDigest binds the selected decision and effective named input words
// in declaration order. These no longer appear in argv when ExecuteV1 runs.
func DecisionDigest(sourceDigest, decision string, inputs ...[]uint16) string {
	return decisionDigest("fari/decision/2", sourceDigest, decision, inputs)
}

// DecisionDigest64 binds the six-bit source profile separately from Fari 2.
func DecisionDigest64(sourceDigest, decision string, inputs ...[]uint16) string {
	return decisionDigest("fari/decision/3", sourceDigest, decision, inputs)
}

func decisionDigest(domain, sourceDigest, decision string, inputs [][]uint16) string {
	h := sha256.New()
	fmt.Fprintf(h, "%s\x00%s\x00%s\x00", domain, sourceDigest, decision)
	// JSON arrays preserve word boundaries. Encode one at a time to keep
	// temporary storage proportional to the largest individual input.
	enc := json.NewEncoder(h)
	for _, word := range inputs {
		_ = enc.Encode(word) // []uint16 and hash.Hash cannot fail.
	}
	return fmt.Sprintf("%x", h.Sum(nil))
}

func Main(sourceDigest string, defaults []uint16, program Program) {
	mainFor(StreamV0, false, sourceDigest, defaults, program)
}

// MainV1 runs a Fari 2 stream with fari/stream/v1 and its larger bounds.
func MainV1(sourceDigest string, defaults []uint16, program Program) {
	mainFor(StreamV1, false, sourceDigest, defaults, program)
}

// Main64 runs a Fari 3 program over the same v1 wire as Fari 2.
func Main64(sourceDigest string, defaults []uint16, program Program) {
	mainFor(StreamV1, true, sourceDigest, defaults, program)
}

func mainFor(version StreamVersion, wide bool, sourceDigest string, defaults []uint16, program Program) {
	err := execute(version, wide, os.Args[1:], os.Stdout, os.Stderr, sourceDigest, defaults, program)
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
	return execute(StreamV0, false, args, out, stderr, digest, defaults, program)
}

// ExecuteV1 runs a Fari 2 stream. Execute remains pinned to Fari 1.
func ExecuteV1(args []string, out, stderr io.Writer, digest string, defaults []uint16, program Program) error {
	return execute(StreamV1, false, args, out, stderr, digest, defaults, program)
}

// Execute64 selects Fari 3's six-bit alphabet and source domain. Wire limits,
// text, number and timeline encodings are unchanged.
func Execute64(args []string, out, stderr io.Writer, digest string, defaults []uint16, program Program) error {
	return execute(StreamV1, true, args, out, stderr, digest, defaults, program)
}

func execute(version StreamVersion, wide bool, args []string, out, stderr io.Writer, digest string, defaults []uint16, program Program) (result error) {
	lim := version.bounds()
	sourceTag, withPair := "fari/source/1", link.WithPair
	if version == StreamV1 {
		sourceTag, withPair = "fari/source/2", link.WithPairV1
	}
	parse, upper := notation.ParseBounded, notation.MaxSymbol
	if wide {
		sourceTag, parse, upper = "fari/source/3", notation.Parse64, notation.MaxSymbol64
	}
	fs := flag.NewFlagSet("fari", flag.ContinueOnError)
	fs.SetOutput(stderr)
	store := MemoryFlags(fs)
	var input string
	if defaults != nil {
		fs.StringVar(&input, "input", notation.Spell(defaults), fmt.Sprintf("supply 1 to %d glyphs from <00> through <%02d>", lim.InputSymbols, upper))
	}
	port := fs.Int("port", 8080, "HTTP port on 127.0.0.1 (0 chooses an available port)")
	plan := fs.Bool("plan", false, "preview routes and memory writes on stderr without listening or committing")
	wav := fs.String("wav", "", "record source, inputs and results in a new stereo WAV file")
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
	tokens, err := parse(input, lim.InputSymbols)
	if err != nil {
		return err
	}
	if defaults != nil && len(tokens) == 0 {
		return errors.New("expected at least one input symbol")
	}
	s := &Session{version: version, wide: wide, record: *wav != "", Input: tokens, out: out, json: *stream, text: *text}
	if s.record {
		if wide {
			s.tape = *score.NewTape64()
		} else {
			s.tape = *score.NewTape(lim)
		}
	}
	s.store = *store
	defer s.releaseScore()
	// Bind the exact source and invocation to this disposable pair.
	binding := sha256.Sum256([]byte(strings.Join([]string{sourceTag, digest, input, "a", "b"}, "\x00")))
	err = withPair(fmt.Sprintf("%x", binding), func(p *link.Pair) error {
		s.pair = p
		defer func() { s.pair = nil; s.Input = nil }()
		return program(s)
	})
	if err != nil {
		return err
	}
	proposal := Plan{Routes: s.routes, StreamVersion: version}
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
		info, err := output.Create(*wav, 0600, s.renderScore)
		if err != nil {
			return err
		}
		defer output.RemoveOnError(*wav, info, &result)
	}
	s.releaseScore()
	if !s.json && !s.text {
		err = WriteSummary(out, s.count, s.root)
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

// WriteSummary reports a graph root only when the program verified frames.
// A pure decision can complete successfully before sending any frames.
func WriteSummary(out io.Writer, count int, root string) error {
	if count == 0 {
		_, err := fmt.Fprintln(out, "0 verified frames")
		return err
	}
	_, err := fmt.Fprintf(out, "%d verified frames  root %s\n", count, root)
	return err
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
