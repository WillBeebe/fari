// Package compat freezes the Fari 1-5 baseline compatibility contracts,
// target capability matrix, self-hosting digests, and minimal P7 trace
// comparator for regression detection across Fari 5 application compiler phases.
package compat

import (
	"bufio"
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/codegen"
	"github.com/WillBeebe/fari/wire/fari4/media"
	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/fari5"
	"github.com/WillBeebe/fari/wire/fari5/plan"
	"github.com/WillBeebe/fari/wire/fari5app/frontend"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
)

// SHA256Hex returns the lowercase hexadecimal SHA-256 digest of data.
func SHA256Hex(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// TargetCapability freezes one entry exported from the compiler's admission registry.
type TargetCapability struct {
	Target              spec.TargetKind `json:"target"`
	Supported           bool            `json:"supported"`
	HasNativeU64        bool            `json:"has_native_u64"`
	BoolIsInt           bool            `json:"bool_is_int"`
	SupportsSwitchTable bool            `json:"supports_switch_table"`
	ReservedKeys        []string        `json:"reserved_keys,omitempty"`
	EffectMask          uint32          `json:"effect_mask"`
	Effects             []string        `json:"effects,omitempty"`
	Diagnostic          string          `json:"diagnostic,omitempty"`
}

// AllTargets returns the deterministic canonical order of Fari 4/5 compiler targets.
func AllTargets() []spec.TargetKind {
	return []spec.TargetKind{
		spec.TargetCheck,
		spec.TargetGoLibrary,
		spec.TargetGoCustody,
		spec.TargetGoExec,
		spec.TargetGoHTML,
		spec.TargetCSS,
		spec.TargetSwift,
		spec.TargetJS,
		spec.TargetPython,
		spec.TargetWeb,
		spec.TargetGame,
		spec.TargetCanvas,
		spec.TargetAnimation,
		spec.TargetPlay,
		spec.TargetRust,
	}
}

var knownEffectKinds = []spec.EffectKind{
	spec.EffAwait,
	spec.EffClock,
	spec.EffCommit,
	spec.EffFail,
	spec.EffPlay,
	spec.EffPresent,
	spec.EffPropose,
	spec.EffPublish,
	spec.EffRead,
	spec.EffRecord,
	spec.EffRelease,
	spec.EffSend,
	spec.EffSupervise,
}

// ExportTargetCapabilityMatrix exports the target capability matrix directly
// from the same registry used for compiler target admission (codegen.TargetCapsFor).
func ExportTargetCapabilityMatrix() []TargetCapability {
	targets := AllTargets()
	out := make([]TargetCapability, 0, len(targets))
	for _, target := range targets {
		caps, diag := codegen.TargetCapsFor(target)
		entry := TargetCapability{
			Target:              caps.Target,
			Supported:           caps.Supported,
			HasNativeU64:        caps.HasNativeU64,
			BoolIsInt:           caps.BoolIsInt,
			SupportsSwitchTable: caps.SupportsSwitchTable,
			ReservedKeys:        slices.Clone(caps.ReservedKeys),
			EffectMask:          caps.EffectMask,
		}
		if diag != nil {
			entry.Diagnostic = diag.Error()
		}
		for _, kind := range knownEffectKinds {
			if caps.AllowsEffect(kind) {
				entry.Effects = append(entry.Effects, string(kind))
			}
		}
		out = append(out, entry)
	}
	return out
}

// EnvironmentInfo captures the baseline toolchain and dependency pins.
type EnvironmentInfo struct {
	GoVersion   string          `json:"go_version"`
	GOOS        string          `json:"goos"`
	GOARCH      string          `json:"goarch"`
	NumCPU      int             `json:"num_cpu"`
	GoModSHA256 string          `json:"go_mod_sha256"`
	Tools       map[string]bool `json:"tools"`
}

// CaptureEnvironment inspects the host toolchain and module pins under wireRoot.
func CaptureEnvironment(wireRoot string) (EnvironmentInfo, error) {
	goMod, err := os.ReadFile(filepath.Join(wireRoot, "go.mod"))
	if err != nil {
		return EnvironmentInfo{}, err
	}
	tools := make(map[string]bool)
	for _, bin := range []string{"go", "erl", "erlc", "python3", "gjs", "node", "rustc"} {
		_, err := exec.LookPath(bin)
		tools[bin] = err == nil
	}
	return EnvironmentInfo{
		GoVersion:   runtime.Version(),
		GOOS:        runtime.GOOS,
		GOARCH:      runtime.GOARCH,
		NumCPU:      runtime.NumCPU(),
		GoModSHA256: SHA256Hex(goMod),
		Tools:       tools,
	}, nil
}

// TraceStep captures the observable state and outcome after one transition.
type TraceStep struct {
	Epoch    uint64       `json:"epoch"`
	Revision uint64       `json:"revision"`
	Closed   bool         `json:"closed"`
	Receipt  uint64       `json:"receipt"`
	Outcome  plan.Outcome `json:"outcome"`
}

// TraceMismatch identifies the first divergent step between two traces.
type TraceMismatch struct {
	Sequence int    `json:"sequence"`
	Step     int    `json:"step"`
	Field    string `json:"field"`
	Want     string `json:"want"`
	Got      string `json:"got"`
}

func (m *TraceMismatch) Error() string {
	if m == nil {
		return ""
	}
	return fmt.Sprintf("trace mismatch at seq %d step %d (%s): want %s, got %s",
		m.Sequence, m.Step, m.Field, m.Want, m.Got)
}

// CompareTrace returns the first field-level divergence between want and got, or nil if equal.
func CompareTrace(seq int, want, got []TraceStep) *TraceMismatch {
	limit := min(len(want), len(got))
	for i := range limit {
		w, g := want[i], got[i]
		switch {
		case w.Epoch != g.Epoch:
			return &TraceMismatch{seq, i, "epoch", fmt.Sprint(w.Epoch), fmt.Sprint(g.Epoch)}
		case w.Revision != g.Revision:
			return &TraceMismatch{seq, i, "revision", fmt.Sprint(w.Revision), fmt.Sprint(g.Revision)}
		case w.Closed != g.Closed:
			return &TraceMismatch{seq, i, "closed", fmt.Sprint(w.Closed), fmt.Sprint(g.Closed)}
		case w.Receipt != g.Receipt:
			return &TraceMismatch{seq, i, "receipt", fmt.Sprint(w.Receipt), fmt.Sprint(g.Receipt)}
		case w.Outcome.Status != g.Outcome.Status:
			return &TraceMismatch{seq, i, "outcome.status", w.Outcome.Status, g.Outcome.Status}
		case w.Outcome.Verdict != g.Outcome.Verdict:
			return &TraceMismatch{seq, i, "outcome.verdict", w.Outcome.Verdict, g.Outcome.Verdict}
		case w.Outcome.Effect != g.Outcome.Effect:
			return &TraceMismatch{seq, i, "outcome.effect", w.Outcome.Effect, g.Outcome.Effect}
		case w.Outcome.Receipt != g.Outcome.Receipt:
			return &TraceMismatch{seq, i, "outcome.receipt", fmt.Sprint(w.Outcome.Receipt), fmt.Sprint(g.Outcome.Receipt)}
		case !slices.Equal(w.Outcome.Jobs, g.Outcome.Jobs):
			return &TraceMismatch{seq, i, "outcome.jobs", fmt.Sprintf("%+v", w.Outcome.Jobs), fmt.Sprintf("%+v", g.Outcome.Jobs)}
		}
	}
	if len(want) != len(got) {
		return &TraceMismatch{seq, limit, "length", fmt.Sprint(len(want)), fmt.Sprint(len(got))}
	}
	return nil
}

// CompareTraceStreams compares parallel sequences of traces and returns the first divergence.
func CompareTraceStreams(want, got [][]TraceStep) *TraceMismatch {
	limit := min(len(want), len(got))
	for seq := range limit {
		if diff := CompareTrace(seq, want[seq], got[seq]); diff != nil {
			return diff
		}
	}
	if len(want) != len(got) {
		return &TraceMismatch{limit, 0, "sequence_count", fmt.Sprint(len(want)), fmt.Sprint(len(got))}
	}
	return nil
}

// DecodeGoParityNDJSON decodes the 5-element JSON array lines emitted by the Go parity driver.
func DecodeGoParityNDJSON(raw []byte, lengths []int) ([][]TraceStep, error) {
	for seq, n := range lengths {
		if n < 0 {
			return nil, fmt.Errorf("negative trace length %d at seq %d", n, seq)
		}
	}
	out := make([][]TraceStep, len(lengths))
	sc := bufio.NewScanner(bytes.NewReader(raw))
	sc.Buffer(make([]byte, 64<<10), 4<<20)
	for seq, n := range lengths {
		var steps []TraceStep
		for range n {
			if !sc.Scan() {
				if err := sc.Err(); err != nil {
					return nil, err
				}
				return nil, fmt.Errorf("unexpected EOF at seq %d step %d", seq, len(steps))
			}
			step, err := decodeParityRow(sc.Bytes())
			if err != nil {
				return nil, fmt.Errorf("seq %d step %d: %w", seq, len(steps), err)
			}
			steps = append(steps, step)
		}
		out[seq] = steps
	}
	if sc.Scan() {
		return nil, fmt.Errorf("trailing NDJSON line beyond expected %d sequences", len(lengths))
	}
	return out, sc.Err()
}

func decodeParityRow(line []byte) (TraceStep, error) {
	var elems []json.RawMessage
	if err := json.Unmarshal(line, &elems); err != nil {
		return TraceStep{}, err
	}
	if len(elems) != 5 {
		return TraceStep{}, fmt.Errorf("expected 5-element parity array, got %d", len(elems))
	}
	for i, raw := range elems {
		trimmed := bytes.TrimSpace(raw)
		if len(trimmed) == 0 || bytes.Equal(trimmed, []byte("null")) {
			return TraceStep{}, fmt.Errorf("parity element %d must be non-null", i)
		}
	}
	var step TraceStep
	targets := []any{&step.Epoch, &step.Revision, &step.Closed, &step.Receipt}
	for i, dst := range targets {
		if err := json.Unmarshal(elems[i], dst); err != nil {
			return TraceStep{}, fmt.Errorf("parity element %d: %w", i, err)
		}
	}
	dec := json.NewDecoder(bytes.NewReader(elems[4]))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&step.Outcome); err != nil {
		return TraceStep{}, fmt.Errorf("parity element 4: %w", err)
	}
	if dec.More() {
		return TraceStep{}, fmt.Errorf("parity element 4: unexpected trailing JSON data")
	}
	return step, nil
}

// EvaluateReferenceEvents executes events against p.Reference(epoch) and captures every step.
func EvaluateReferenceEvents(p *fari5.Program, epoch uint64, events []rt.Event) ([]TraceStep, error) {
	_, step, err := p.Reference(epoch)
	if err != nil {
		return nil, err
	}
	curEpoch := epoch
	var curRev, curReceipt uint64
	var curClosed bool
	trace := make([]TraceStep, 0, len(events))
	for _, e := range events {
		out, err := step(e)
		if err != nil {
			return nil, err
		}
		if out.Status != "late" {
			curRev = e.Revision
			curReceipt = out.Receipt
			curClosed = e.Finished || e.Cancelled
		}
		trace = append(trace, TraceStep{
			Epoch:    curEpoch,
			Revision: curRev,
			Closed:   curClosed,
			Receipt:  curReceipt,
			Outcome:  out,
		})
	}
	return trace, nil
}

// Schedules180 returns all 180 (6!/(2!*2!)) causal interleavings of timing.fari's
// four independent producer streams while preserving each producer's internal order.
func Schedules180() [][]string {
	streams := [][]string{
		{"quiet first", "loud second"},
		{"dark", "bright"},
		{"still"},
		{"partial apart"},
	}
	var orders [][]string
	var visit func([]string)
	visit = func(prefix []string) {
		if len(prefix) == 6 {
			orders = append(orders, slices.Clone(prefix))
			return
		}
		for i, stream := range streams {
			if len(stream) > 0 {
				streams[i] = stream[1:]
				visit(append(prefix, stream[0]))
				streams[i] = stream
			}
		}
	}
	visit(nil)
	return orders
}

// TimingCorpus holds the 181 admitted event sequences, reference trace steps,
// and Erlang literal terms for timing.fari parity verification.
type TimingCorpus struct {
	Events      [][]rt.Event
	WantTraces  [][]TraceStep
	ErlangTerms []byte
}

// BuildTimingCorpus drives all 180 causal observation orders of timing.fari
// (plus cancellation and stale/duplicate/wrong-epoch redeliveries) through
// p.Reference(7) and builds expected trace vectors for cross-target comparison.
func BuildTimingCorpus(p *fari5.Program) (*TimingCorpus, error) {
	orders := Schedules180()
	if len(orders) != 180 {
		return nil, fmt.Errorf("expected 180 schedules, got %d", len(orders))
	}
	allEvents := make([][]rt.Event, 0, len(orders)+1)
	for i, order := range orders {
		h := timingHost{b: timingBinding("timing"), level: 256}
		var events []rt.Event
		c, step, err := p.Reference(7)
		if err != nil {
			return nil, err
		}
		s, err := rt.Bind(c, h.b, func(v rt.Event) (rt.Outcome, error) {
			events = append(events, v)
			return step(v)
		})
		if err != nil {
			return nil, err
		}
		preview, err := sendTimingEvents(s, &h, order...)
		if err != nil {
			_, _ = s.Cancel()
			return nil, fmt.Errorf("order %d preview: %w", i, err)
		}
		if preview.Status != "preview" || preview.Verdict != "no" {
			_, _ = s.Cancel()
			return nil, fmt.Errorf("order %d: unexpected preview %+v", i, preview)
		}
		stale := events[len(events)-1]
		if i == 0 {
			cancel := rt.Event{
				Epoch:     7,
				Receipt:   stale.Receipt + 1,
				Revision:  stale.Revision + 1,
				Cancelled: true,
				Values:    make([]rt.Value, len(stale.Values)),
			}
			allEvents = append(allEvents, append(slices.Clone(events), cancel, stale, cancel))
		}
		final, err := sendTimingEvents(s, &h, "correct together", "close frames", "close speech", "close still", "close caption")
		_, _ = s.Cancel()
		if err != nil {
			return nil, fmt.Errorf("order %d final: %w", i, err)
		}
		if final.Status != "final" || final.Verdict != "yes" {
			return nil, fmt.Errorf("order %d: unexpected final %+v", i, final)
		}
		wrong := stale
		wrong.Epoch--
		events = slices.Insert(events, 7, events[6], stale, wrong)
		allEvents = append(allEvents, append(events, events[len(events)-1]))
	}

	contract := p.Contract()
	wantTraces := make([][]TraceStep, len(allEvents))
	var terms bytes.Buffer
	for seq, evs := range allEvents {
		steps, err := EvaluateReferenceEvents(p, 7, evs)
		if err != nil {
			return nil, fmt.Errorf("reference seq %d: %w", seq, err)
		}
		wantTraces[seq] = steps
		terms.WriteByte('[')
		for i, e := range evs {
			if i > 0 {
				terms.WriteString(",\n")
			}
			st := steps[i]
			out := st.Outcome
			fmt.Fprintf(&terms, "{#{epoch=>%d,revision=>%d,receipt=>%d,worker=>%d,request=>%d,failed=>%t,changed=>%t,finished=>%t,cancelled=>%t,valid=>%t",
				e.Epoch, e.Revision, e.Receipt, e.Worker, e.Request, e.Failed, e.Changed, e.Finished, e.Cancelled, e.Valid)
			for j, v := range e.Values {
				if contract.Measures[j].Op == "text" {
					fmt.Fprintf(&terms, ",value%d=><<%q>>", j, v.Text)
				} else {
					fmt.Fprintf(&terms, ",value%d=>%d", j, v.Number)
				}
			}
			variant := strings.ToUpper(out.Verdict[:1]) + out.Verdict[1:]
			fmt.Fprintf(&terms, "},#{epoch=>%d,revision=>%d,closed=>%t,receipt=>%d",
				st.Epoch, st.Revision, st.Closed, st.Receipt)
			for j, job := range out.Jobs {
				fmt.Fprintf(&terms, ",job%d=>#{request=>%d,response=>%d,failed=>%t,retired=>%t}",
					j+1, job.Request, job.Response, job.Failed, job.Retired)
			}
			fmt.Fprintf(&terms, "},#{status=><<%q>>,verdict=>'%s',effect=><<%q>>,receipt=>%d}}",
				out.Status, variant, out.Effect, out.Receipt)
		}
		terms.WriteString("].\n")
	}

	return &TimingCorpus{
		Events:      allEvents,
		WantTraces:  wantTraces,
		ErlangTerms: terms.Bytes(),
	}, nil
}

func timingBinding(name string) rt.Binding {
	b := rt.Binding{
		Scope:    "demo",
		Epoch:    7,
		Audience: "reader",
		Clock:    media.Clock{ID: "pts", Num: 1, Den: 1000},
		Interval: media.Interval{End: 20},
		Sources: map[string]media.Track{
			"comlink": {Kind: media.Audio, Clock: media.Clock{ID: "pcm", Num: 1, Den: 16000}, Mapping: &media.Mapping{}},
			"prompt":  {Kind: media.Text},
		},
	}
	if name == "timing" {
		b.Sources["reference"] = media.Track{Kind: media.Image}
		b.Sources["clip"] = media.Track{Kind: media.Video}
		b.Interval.End = 40
	}
	return b
}

type timingHost struct {
	b      rt.Binding
	level  uint64
	frames uint64
}

func (h *timingHost) event(name string) (rt.ReplayEvent, error) {
	e := rt.ReplayEvent{Op: "observe"}
	m := &media.Measurement{Epoch: h.b.Epoch, Seq: 1, Ref: "opaque", Interval: h.b.Interval}
	layout := media.ImageInfo{Width: 64, Height: 36, Orientation: 1, ColorSpace: "gray8"}
	switch {
	case name == "cancel":
		return rt.ReplayEvent{Op: "cancel"}, nil
	case strings.HasPrefix(name, "close "):
		id := strings.TrimPrefix(name, "close ")
		through := h.b.Interval.End
		if id == "speech" {
			through = through*16 + 320
		}
		return rt.ReplayEvent{Op: "advance", Track: id, Epoch: h.b.Epoch, Through: through}, nil
	case name == "still":
		e.Track = "still"
		m.Image, m.Bytes, m.Value = &layout, 64*36, 64*36*255
	case name == "dark" || name == "bright":
		e.Track = "frames"
		h.frames++
		m.Seq = h.frames
		m.Video, m.Bytes = &media.VideoInfo{Frame: layout, DecodeOrder: h.frames}, 64*36
		m.Interval = media.Interval{End: 20}
		if name == "bright" {
			m.Interval = media.Interval{Start: 20, End: 40}
			m.Value = 64 * 36 * 255
		}
	case strings.HasPrefix(name, "partial ") || strings.HasPrefix(name, "correct "):
		e.Track = "caption"
		kind, cue, _ := strings.Cut(name, " ")
		if kind == "correct" {
			m.Seq = 2
		}
		m.Text = &media.TextInfo{UTF8: cue, Revision: m.Seq, Partial: kind == "partial"}
	case strings.HasPrefix(name, "loud ") || strings.HasPrefix(name, "quiet "):
		e.Track = "speech"
		if strings.HasSuffix(name, "second") {
			m.Seq = 2
		}
		if strings.HasPrefix(name, "loud") {
			m.Value = h.level
		}
		at := int64(m.Seq-1) * 320
		m.Interval = media.Interval{Start: at, End: at + 320}
		m.Audio, m.Bytes = &media.AudioInfo{Rate: 16000, Channels: 1, Frames: 320, Layout: "mono", Origin: uint64(at)}, 640
	default:
		return rt.ReplayEvent{}, fmt.Errorf("unknown fixture %q", name)
	}
	e.Measurement = m
	return e, nil
}

func sendTimingEvents(s *rt.Session, h *timingHost, names ...string) (rt.Reply, error) {
	var r rt.Reply
	for _, name := range names {
		ev, err := h.event(name)
		if err != nil {
			return rt.Reply{}, err
		}
		switch ev.Op {
		case "observe":
			r, err = s.Observe(ev.Track, *ev.Measurement)
		case "advance":
			r, err = s.Advance(ev.Track, ev.Epoch, ev.Through)
		case "cancel":
			r, err = s.Cancel()
		default:
			return replayEventOpError(ev.Op)
		}
		if err != nil {
			return rt.Reply{}, fmt.Errorf("%s: %w", name, err)
		}
	}
	return r, nil
}

func replayEventOpError(op string) (rt.Reply, error) {
	return rt.Reply{}, fmt.Errorf("unexpected replay op %q", op)
}

// SelfhostPolicy describes one generated Fari policy participating in wire/internal/selfhost.
type SelfhostPolicy struct {
	Source  string
	Output  string
	Package string
	Async   bool
	App     bool
}

// DiscoverSelfhostPolicies discovers all self-hosted policies under wireRoot
// using the exact rules of wire/internal/selfhost/main.go.
func DiscoverSelfhostPolicies(wireRoot string) ([]SelfhostPolicy, error) {
	list := []SelfhostPolicy{
		{Source: "grammar/stream_policy.fari", Output: "grammar/stream_policy_gen.go", Package: "grammar"},
		{Source: "../examples/fari2/hedge_policy.fari", Output: "hedge/policy_gen.go", Package: "hedge"},
	}
	err := filepath.WalkDir(wireRoot, func(path string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil || !d.IsDir() {
			return walkErr
		}
		if d.Name() == "testdata" || d.Name() == "vendor" {
			return filepath.SkipDir
		}
		rel, err := filepath.Rel(wireRoot, path)
		if err != nil {
			return err
		}
		if filepath.Base(filepath.Dir(rel)) == "internal" && strings.HasSuffix(d.Name(), "policy") {
			source := filepath.ToSlash(filepath.Join(rel, "policy.fari"))
			if filepath.ToSlash(rel) == "cmd/media-eval/internal/evalpolicy" {
				source = "../examples/fari5/timing.fari"
			}
			actor := filepath.Join(path, "actor.fari")
			async := false
			if _, err := os.Stat(actor); err == nil {
				if _, err := os.Stat(filepath.Join(path, "policy.fari")); !os.IsNotExist(err) {
					return fmt.Errorf("%s: expected only one of policy.fari or actor.fari", rel)
				}
				source = filepath.ToSlash(filepath.Join(rel, "actor.fari"))
				async = true
			} else if !os.IsNotExist(err) {
				return err
			}
			isApp := false
			if srcBytes, rerr := os.ReadFile(filepath.Join(wireRoot, filepath.FromSlash(source))); rerr == nil {
				isApp = frontend.IsApplication(srcBytes)
			}
			list = append(list, SelfhostPolicy{
				Source:  source,
				Output:  filepath.ToSlash(filepath.Join(rel, "policy_gen.go")),
				Package: d.Name(),
				Async:   async,
				App:     isApp,
			})
			return filepath.SkipDir
		}
		return nil
	})
	return list, err
}
