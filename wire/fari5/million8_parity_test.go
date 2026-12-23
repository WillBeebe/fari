package fari5

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"go/format"
	"go/parser"
	"go/token"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/WillBeebe/fari/wire/fari4/media"
	"github.com/WillBeebe/fari/wire/fari5/plan"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
	"github.com/WillBeebe/fari/wire/million8cat"
)

const (
	m8CountID           = 1_000_000
	m8WordBytes         = 20
	m8MaxWindowWords    = 144
	m8MaxTextWindow     = 1151
	wantCaptionDigestV1 = "c21d7ca1997624e95fa46e0760310390f49ae814f730326bf5b0bf1bdb7b1b26"
	wantSpectralPin     = "f4610d135203c8d3c254a30449d5ec1fe024e156216c08319954a0abd29431ac"
	wantPicturePin      = "08636f50511e885fe226b169b2f21032fc60390ad391e1cef9c61265cb06412b"
	wantBytePin         = "9cedcd456e6f5a64f041d2fd2b0cb8789a06f5ee222969ca37fe7a1bacefb612"
)

// --- Independent simple reference projector (zero shared runtime/million8cat projection code) ---

type simpleTrackState struct {
	spec      plan.ObsTrack
	schema    *million8cat.Schema
	nextSeq   uint64
	watermark int64
	advanced  bool
	done      bool
	cues      map[string]simpleCueState
}

type simpleCueState struct {
	revision uint64
	final    bool
}

type simpleEntry struct {
	track          string
	schema         string
	interval       media.Interval
	captureID      string
	parentPTS      int64
	hasParentPTS   bool
	sampleIndex    uint64
	hasSampleIndex bool
	frameCount     uint64
	cueID          string
	final          bool
	text           string
	words          [][8]uint32
}

type simpleProjector struct {
	contract plan.Contract
	epoch    uint64
	interval media.Interval
	refStep  plan.Transition
	tracks   map[string]*simpleTrackState
	order    []string
	entries  []simpleEntry
	gaps     uint64
	revision uint64
	receipt  uint64
	closed   bool
	terminal plan.Outcome
}

func newSimpleProjector(t *testing.T, p *Program, b rt.ObsBinding) *simpleProjector {
	t.Helper()
	c, refStep, err := p.Reference(b.Epoch)
	if err != nil {
		t.Fatalf("p.Reference(%d): %v", b.Epoch, err)
	}
	tracks := make(map[string]*simpleTrackState, len(c.Observations.Tracks))
	order := make([]string, 0, len(c.Observations.Tracks))
	for _, tr := range c.Observations.Tracks {
		sc, ok := million8cat.LookupSchema(tr.Schema)
		if !ok {
			t.Fatalf("unknown schema %q", tr.Schema)
		}
		tracks[tr.ID] = &simpleTrackState{
			spec:    tr,
			schema:  sc,
			nextSeq: 1,
			cues:    make(map[string]simpleCueState),
		}
		order = append(order, tr.ID)
	}
	return &simpleProjector{
		contract: c,
		epoch:    b.Epoch,
		interval: b.Interval,
		refStep:  refStep,
		tracks:   tracks,
		order:    order,
	}
}

func unpackWords20Simple(packed []byte) ([][8]uint32, error) {
	if len(packed) == 0 || len(packed)%m8WordBytes != 0 {
		return nil, media.ErrInvalid
	}
	nWords := len(packed) / m8WordBytes
	if nWords > m8MaxWindowWords {
		return nil, media.ErrInvalid
	}
	out := make([][8]uint32, nWords)
	for w := range nWords {
		buf := packed[w*m8WordBytes : (w+1)*m8WordBytes]
		var bitPos uint
		for lane := range 8 {
			var v uint32
			for range 20 {
				bIdx := bitPos / 8
				bShift := 7 - (bitPos % 8)
				bit := (uint32(buf[bIdx]) >> bShift) & 1
				v = (v << 1) | bit
				bitPos++
			}
			if v >= m8CountID {
				return nil, media.ErrInvalid
			}
			out[w][lane] = v
		}
	}
	return out, nil
}

func decodeByteWindowSimple(words [][8]uint32) ([]byte, error) {
	if len(words) < 1 || len(words) > m8MaxWindowWords {
		return nil, media.ErrInvalid
	}
	n := int(words[0][0])
	if n < 0 || n > m8MaxTextWindow || len(words) != (n+8)/8 {
		return nil, media.ErrInvalid
	}
	out := make([]byte, n)
	for flat := 1; flat <= n; flat++ {
		v := words[flat/8][flat%8]
		if v > 255 {
			return nil, media.ErrInvalid
		}
		out[flat-1] = byte(v)
	}
	for flat := n + 1; flat < len(words)*8; flat++ {
		if words[flat/8][flat%8] != 0 {
			return nil, media.ErrInvalid
		}
	}
	return out, nil
}

func parseStrictObjectSimple(raw []byte) (map[string]any, error) {
	if !utf8.Valid(raw) {
		return nil, media.ErrInvalid
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.UseNumber()
	var obj map[string]any
	if err := dec.Decode(&obj); err != nil || obj == nil {
		return nil, media.ErrInvalid
	}
	if _, err := dec.Token(); err != io.EOF {
		return nil, media.ErrInvalid
	}
	obsOnly, ok := obj["observation_only"].(bool)
	if !ok || !obsOnly {
		return nil, media.ErrInvalid
	}
	return obj, nil
}

func parseJSONUint64(v any) (uint64, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	var out uint64
	if _, err := fmt.Sscanf(string(n), "%d", &out); err != nil || fmt.Sprintf("%d", out) != string(n) {
		return 0, false
	}
	return out, true
}

func (sp *simpleProjector) stepEvent(ev rt.Replay8Event) (plan.Outcome, error) {
	if sp.closed {
		return plan.Outcome{}, media.ErrClosed
	}
	switch ev.Op {
	case "cancel":
		sp.revision++
		sp.receipt++
		out, err := sp.refStep(plan.Event{
			Epoch:     sp.epoch,
			Revision:  sp.revision,
			Receipt:   sp.receipt,
			Cancelled: true,
			Values:    make([]plan.Value, sp.contract.MeasureCount()),
		})
		if out.Status != "preview" && out.Status != "final" && out.Status != "abstain" {
			out.Verdict = ""
		}
		sp.closed = true
		sp.terminal = out
		return out, err

	case "advance":
		tr, ok := sp.tracks[ev.Track]
		if !ok {
			return plan.Outcome{}, media.ErrPermit
		}
		if ev.Epoch != sp.epoch {
			return plan.Outcome{}, media.ErrEpoch
		}
		if tr.done || (tr.advanced && ev.Through < tr.watermark) {
			return plan.Outcome{}, media.ErrLate
		}
		tr.watermark = ev.Through
		tr.advanced = true
		if ev.Through >= sp.interval.End {
			tr.done = true
		}
		return sp.publish(false)

	case "gap":
		tr, ok := sp.tracks[ev.Track]
		if !ok {
			return plan.Outcome{}, media.ErrPermit
		}
		if ev.Epoch != sp.epoch {
			return plan.Outcome{}, media.ErrEpoch
		}
		if tr.done || (tr.advanced && ev.Interval.Start < tr.watermark) {
			return plan.Outcome{}, media.ErrLate
		}
		if ev.Seq != tr.nextSeq {
			return plan.Outcome{}, media.ErrSequence
		}
		tr.nextSeq++
		sp.gaps++
		return sp.publish(true)

	case "observe8":
		sm := ev.Sample
		if sm == nil {
			return plan.Outcome{}, media.ErrInvalid
		}
		tr, ok := sp.tracks[ev.Track]
		if !ok {
			return plan.Outcome{}, media.ErrPermit
		}
		if sm.Epoch != sp.epoch {
			return plan.Outcome{}, media.ErrEpoch
		}
		if tr.done || (tr.advanced && sm.Interval.Start < tr.watermark) {
			return plan.Outcome{}, media.ErrLate
		}
		if sm.Seq != tr.nextSeq {
			return plan.Outcome{}, media.ErrSequence
		}
		if sm.Interval.Start >= sm.Interval.End || sm.Interval.End <= sp.interval.Start || sm.Interval.Start >= sp.interval.End {
			return plan.Outcome{}, media.ErrOutside
		}
		words, err := unpackWords20Simple(sm.PackedWords)
		if err != nil {
			return plan.Outcome{}, err
		}
		if len(words) < tr.spec.MinWords || len(words) > tr.spec.MaxWords {
			return plan.Outcome{}, media.ErrInvalid
		}

		entry := simpleEntry{
			track:          tr.spec.ID,
			schema:         tr.schema.ID,
			interval:       sm.Interval,
			captureID:      sm.CaptureID,
			parentPTS:      sm.ParentPTS,
			hasParentPTS:   sm.HasParentPTS,
			sampleIndex:    sm.SampleIndex,
			hasSampleIndex: sm.HasSampleIndex,
			frameCount:     sm.FrameCount,
			words:          words,
		}

		replaceIdx := -1
		if tr.schema.TextSchema {
			raw, err := decodeByteWindowSimple(words)
			if err != nil {
				return plan.Outcome{}, err
			}
			if uint64(len(raw)) > tr.spec.MaxBytes {
				return plan.Outcome{}, media.ErrInvalid
			}
			switch tr.schema.ID {
			case million8cat.SchemaDialogueBytes1:
				if !utf8.Valid(raw) {
					return plan.Outcome{}, media.ErrInvalid
				}
				entry.text = string(raw)
			case million8cat.SchemaRoutingBytes1:
				obj, err := parseStrictObjectSimple(raw)
				if err != nil {
					return plan.Outcome{}, err
				}
				route, ok := obj["route"].(string)
				if !ok || !utf8.ValidString(route) {
					return plan.Outcome{}, media.ErrInvalid
				}
				entry.text = route
			case million8cat.SchemaCaptionsBytes1:
				obj, err := parseStrictObjectSimple(raw)
				if err != nil {
					return plan.Outcome{}, err
				}
				cueID, _ := obj["cue_id"].(string)
				text, textOK := obj["text"].(string)
				rev, revOK := parseJSONUint64(obj["revision"])
				fin, finOK := obj["final"].(bool)
				if strings.TrimSpace(cueID) == "" || !textOK || !revOK || !finOK {
					return plan.Outcome{}, media.ErrInvalid
				}
				if sm.CueID != "" && sm.CueID != cueID {
					return plan.Outcome{}, media.ErrInvalid
				}
				if sm.Revision != 0 && sm.Revision != rev {
					return plan.Outcome{}, media.ErrInvalid
				}
				if sm.Final && !fin {
					return plan.Outcome{}, media.ErrInvalid
				}
				if prev, seen := tr.cues[cueID]; seen {
					if prev.final || rev <= prev.revision {
						return plan.Outcome{}, media.ErrSuperseded
					}
					for idx, existing := range sp.entries {
						if existing.track == tr.spec.ID && existing.cueID == cueID {
							replaceIdx = idx
							break
						}
					}
				}
				tr.cues[cueID] = simpleCueState{revision: rev, final: fin}
				entry.cueID = cueID
				entry.final = fin
				entry.text = text
			}
		}

		tr.nextSeq++
		if replaceIdx >= 0 {
			sp.entries[replaceIdx] = entry
		} else {
			sp.entries = append(sp.entries, entry)
		}
		return sp.publish(true)

	default:
		return plan.Outcome{}, media.ErrInvalid
	}
}

func (sp *simpleProjector) publish(changed bool) (plan.Outcome, error) {
	seenTracks := make(map[string]bool, len(sp.tracks))
	partial := false
	for _, e := range sp.entries {
		seenTracks[e.track] = true
		if e.schema == million8cat.SchemaCaptionsBytes1 && !e.final {
			partial = true
		}
	}
	allSeen := len(seenTracks) == len(sp.tracks)
	allDone := true
	for _, id := range sp.order {
		if !sp.tracks[id].done {
			allDone = false
			break
		}
	}
	var preview, final, abstain bool
	if allDone {
		final = true
		if !allSeen || partial || sp.gaps != 0 {
			abstain = true
		}
	} else if allSeen && changed {
		preview = true
	}
	if changed || final {
		sp.revision++
	}
	sp.receipt++

	vals := make([]plan.Value, sp.contract.MeasureCount())
	valid := false
	if (preview || final) && !abstain && sp.gaps == 0 {
		valid = sp.projectValues(vals)
	}
	out, err := sp.refStep(plan.Event{
		Epoch:    sp.epoch,
		Receipt:  sp.receipt,
		Revision: sp.revision,
		Changed:  preview,
		Finished: final,
		Valid:    valid,
		Values:   vals,
	})
	if err == nil {
		if out.Status != "preview" && out.Status != "final" && out.Status != "abstain" {
			out.Verdict = ""
		}
		if final {
			sp.closed = true
			sp.terminal = out
		}
	}
	return out, err
}

func (sp *simpleProjector) projectValues(out []plan.Value) bool {
	byTrack := make(map[string][]int, len(sp.tracks))
	for i, e := range sp.entries {
		byTrack[e.track] = append(byTrack[e.track], i)
	}
	parentLeft := make(map[string]bool)
	for _, j := range sp.contract.Observations.Joins {
		if j.Kind == "parent" {
			parentLeft[j.Left] = true
		}
	}
	for _, tr := range sp.contract.Observations.Tracks {
		rows := byTrack[tr.ID]
		if uint64(len(rows)) != tr.Count {
			return false
		}
		if tr.Schema == million8cat.SchemaCaptionsBytes1 {
			slices.SortFunc(rows, func(i, j int) int {
				if d := cmp.Compare(sp.entries[i].interval.Start, sp.entries[j].interval.Start); d != 0 {
					return d
				}
				return cmp.Compare(sp.entries[i].cueID, sp.entries[j].cueID)
			})
			continue
		}
		slices.SortFunc(rows, func(i, j int) int {
			return cmp.Compare(sp.entries[i].interval.Start, sp.entries[j].interval.Start)
		})
		if !parentLeft[tr.ID] {
			for k := 1; k < len(rows); k++ {
				if sp.entries[rows[k]].interval.Start == sp.entries[rows[k-1]].interval.Start {
					return false
				}
			}
		}
	}

	for _, j := range sp.contract.Observations.Joins {
		if j.Kind != "parent" {
			return false
		}
		lt := sp.tracks[j.Left].spec
		checkSampleIdx := lt.Schema == million8cat.SchemaNoiseCausal1
		left := byTrack[j.Left]
		right := byTrack[j.Right]
		if len(left) == 0 || len(left) != len(right) {
			return false
		}
		matched := make([]int, len(right))
		used := make([]bool, len(left))
		for ri, rIdx := range right {
			r := sp.entries[rIdx]
			found := false
			for li, lIdx := range left {
				l := sp.entries[lIdx]
				ok := l.captureID != "" && r.captureID != "" && l.captureID == r.captureID &&
					l.hasParentPTS && l.parentPTS == r.interval.Start
				if ok && checkSampleIdx {
					ok = l.hasSampleIndex == r.hasSampleIndex &&
						(!l.hasSampleIndex || (l.sampleIndex == r.sampleIndex && l.frameCount == r.frameCount))
				}
				if !ok {
					continue
				}
				if found || used[li] {
					return false
				}
				matched[ri] = lIdx
				used[li] = true
				found = true
			}
			if !found {
				return false
			}
		}
		byTrack[j.Left] = matched
	}

	noiseLane := map[string]int{
		"rms": 0, "peak": 1, "stereo_side": 2, "first_diff": 3,
		"second_diff": 4, "sign_change": 5, "near_rail": 6, "quiet_floor": 7,
	}
	motionLane := map[string]int{
		"mean_luma": 0, "luma_std2": 1, "dark_fraction": 2, "highlight_fraction": 3,
		"mean_abs_diff": 4, "moved_fraction": 5, "positive_diff": 6, "negative_diff": 7,
	}
	tileLane := map[string]int{
		"shadow": 0, "highlight": 1, "edge": 2, "flatness": 3,
		"texture": 4, "isolated_detail": 5, "chroma": 6, "motion": 7,
	}

	for i, m := range sp.contract.Observations.Measures {
		rows := byTrack[m.Track]
		if m.Index >= uint64(len(rows)) {
			return false
		}
		row := sp.entries[rows[m.Index]]
		switch m.Op {
		case "text", "route_text":
			out[i].Text = row.text
		case "band_bin":
			div := [3]uint32{10000, 100, 1}[m.Band%3]
			out[i].Number = uint64((row.words[0][m.Band/3] / div) % 100)
		case "feature":
			var lane int
			switch row.schema {
			case million8cat.SchemaNoiseCausal1:
				lane = noiseLane[m.Field]
			case million8cat.SchemaMotion1:
				lane = motionLane[m.Field]
			default:
				return false
			}
			out[i].Number = uint64(row.words[0][lane])
		case "tile":
			wordIdx := int(m.TileY)*16 + int(m.TileX)
			out[i].Number = uint64(row.words[wordIdx][tileLane[m.Field]])
		default:
			return false
		}
	}
	return true
}

// --- Compiled GoLibrary + GoExecutable harness ---

const compiledM8LibDriver = `package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"

	"github.com/WillBeebe/fari/wire/fari4/media"
	"github.com/WillBeebe/fari/wire/fari5/runtime"
)

type liveRequest struct {
	Binding runtime.ObsBinding
	Events  []runtime.Replay8Event
}

type liveStepResult struct {
	Op      string
	Reply   runtime.Reply
	Err     string
	ErrKind string
}

type liveResponse struct {
	BindErr  string
	Steps    []liveStepResult
	Terminal runtime.Reply
	TermDone bool
}

type actorRequest struct {
	Epoch  uint64
	Fault  string
	Traces [][]runtime.Event
}

func errKind(err error) string {
	switch {
	case err == nil:
		return ""
	case errors.Is(err, media.ErrSuperseded):
		return "ErrSuperseded"
	case errors.Is(err, media.ErrInvalid):
		return "ErrInvalid"
	case errors.Is(err, media.ErrClosed):
		return "ErrClosed"
	case errors.Is(err, media.ErrPermit):
		return "ErrPermit"
	case errors.Is(err, media.ErrEpoch):
		return "ErrEpoch"
	case errors.Is(err, media.ErrSequence):
		return "ErrSequence"
	case errors.Is(err, media.ErrLate):
		return "ErrLate"
	case errors.Is(err, media.ErrOutside):
		return "ErrOutside"
	default:
		return "Other"
	}
}

func runLive() error {
	var req liveRequest
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		return err
	}
	s, err := Open8(req.Binding)
	if err != nil {
		return json.NewEncoder(os.Stdout).Encode(liveResponse{BindErr: err.Error()})
	}
	defer s.Cancel()

	resp := liveResponse{Steps: make([]liveStepResult, 0, len(req.Events))}
	for _, ev := range req.Events {
		var r runtime.Reply
		var stepErr error
		switch ev.Op {
		case "observe8":
			if ev.Sample == nil {
				stepErr = media.ErrInvalid
			} else {
				r, stepErr = s.Observe8(ev.Track, *ev.Sample)
			}
		case "gap":
			r, stepErr = s.Gap(ev.Track, ev.Epoch, ev.Seq, ev.Interval)
		case "advance":
			r, stepErr = s.Advance(ev.Track, ev.Epoch, ev.Through)
		case "cancel":
			r, stepErr = s.Cancel()
		default:
			stepErr = fmt.Errorf("unknown op %q", ev.Op)
		}
		res := liveStepResult{Op: ev.Op, Reply: r}
		if stepErr != nil {
			res.Err = stepErr.Error()
			res.ErrKind = errKind(stepErr)
		}
		resp.Steps = append(resp.Steps, res)
	}
	resp.Terminal, resp.TermDone = s.Terminal()
	return json.NewEncoder(os.Stdout).Encode(resp)
}

func runActor() error {
	var req actorRequest
	if err := json.NewDecoder(os.Stdin).Decode(&req); err != nil {
		return err
	}
	var out bytes.Buffer
	enc := json.NewEncoder(&out)
	for _, trace := range req.Traces {
		s, err := Initial(req.Epoch)
		if err != nil {
			return err
		}
		for _, v := range trace {
			e, err := Admit(v)
			if err != nil {
				return err
			}
			step, err := NextTurn(s, e)
			if err != nil {
				return err
			}
			if req.Fault != "skip-write" {
				s = step.State()
			}
			o, err := OutcomeOf(step)
			if err != nil {
				return err
			}
			if err := enc.Encode([]any{s.Epoch(), s.Revision(), s.Closed(), s.Receipt(), o}); err != nil {
				return err
			}
		}
	}
	_, err := os.Stdout.Write(out.Bytes())
	return err
}

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: driver <live|actor>")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "live":
		err = runLive()
	case "actor":
		err = runActor()
	default:
		err = fmt.Errorf("unknown mode %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
`

type liveStepResult struct {
	Op      string
	Reply   rt.Reply
	Err     string
	ErrKind string
}

type liveResponse struct {
	BindErr  string
	Steps    []liveStepResult
	Terminal rt.Reply
	TermDone bool
}

type compiledM8Harness struct {
	p      *Program
	libBin string
	exeBin string
}

func offlineM8Env() []string {
	env := make([]string, 0, len(os.Environ())+4)
	for _, kv := range os.Environ() {
		if strings.HasPrefix(kv, "GOWORK=") || strings.HasPrefix(kv, "GOPROXY=") ||
			strings.HasPrefix(kv, "GOTOOLCHAIN=") || strings.HasPrefix(kv, "GOFLAGS=") {
			continue
		}
		env = append(env, kv)
	}
	return append(env, "GOWORK=off", "GOPROXY=off", "GOTOOLCHAIN=local", "GOFLAGS=")
}

func buildCompiledM8Harness(t *testing.T, p *Program, pkg string) *compiledM8Harness {
	t.Helper()
	libSrc, err := p.GoLibrary(pkg)
	if err != nil {
		t.Fatalf("GoLibrary(%s): %v", pkg, err)
	}
	exeSrc, err := p.GoExecutable()
	if err != nil {
		t.Fatalf("GoExecutable(%s): %v", pkg, err)
	}
	for _, src := range [][]byte{libSrc, exeSrc} {
		if formatted, ferr := format.Source(src); ferr != nil || !bytes.Equal(formatted, src) {
			t.Fatalf("generated Go not gofmt-clean: %v", ferr)
		}
		if _, perr := parser.ParseFile(token.NewFileSet(), "gen.go", src, parser.ParseComments); perr != nil {
			t.Fatalf("generated Go parse failed: %v", perr)
		}
	}

	dir := t.TempDir()
	libMain := bytes.Replace(libSrc, []byte("package "+pkg+"\n"), []byte("package main\n"), 1)
	libFile := filepath.Join(dir, "lib.go")
	driverFile := filepath.Join(dir, "driver.go")
	exeFile := filepath.Join(dir, "exe.go")
	if err := os.WriteFile(libFile, libMain, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(driverFile, []byte(compiledM8LibDriver), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(exeFile, exeSrc, 0o600); err != nil {
		t.Fatal(err)
	}

	libBin := filepath.Join(dir, pkg+"_lib_bin")
	exeBin := filepath.Join(dir, pkg+"_exe_bin")
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()

	for _, job := range []struct {
		out  string
		srcs []string
	}{
		{libBin, []string{libFile, driverFile}},
		{exeBin, []string{exeFile}},
	} {
		args := append([]string{"build", "-mod=readonly", "-buildvcs=false", "-o", job.out}, job.srcs...)
		cmd := exec.CommandContext(ctx, "go", args...)
		cmd.Env = offlineM8Env()
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("go build %s failed: %v\n%s", job.out, err, out)
		}
	}

	return &compiledM8Harness{p: p, libBin: libBin, exeBin: exeBin}
}

func (h *compiledM8Harness) runLibLive(t *testing.T, b rt.ObsBinding, events []rt.Replay8Event) liveResponse {
	t.Helper()
	payload, err := json.Marshal(struct {
		Binding rt.ObsBinding
		Events  []rt.Replay8Event
	}{Binding: b, Events: events})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.libBin, "live")
	cmd.Stdin = bytes.NewReader(payload)
	raw, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("compiled GoLibrary live failed: %v\n%s", err, raw)
	}
	var resp liveResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		t.Fatalf("decode GoLibrary live output: %v\n%s", err, raw)
	}
	return resp
}

func (h *compiledM8Harness) runLibActor(t *testing.T, epoch uint64, fault string, traces [][]rt.Event) []byte {
	t.Helper()
	payload, err := json.Marshal(struct {
		Epoch  uint64
		Fault  string
		Traces [][]rt.Event
	}{Epoch: epoch, Fault: fault, Traces: traces})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.libBin, "actor")
	cmd.Stdin = bytes.NewReader(payload)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("compiled GoLibrary actor failed: %v\n%s", err, out)
	}
	return out
}

func (h *compiledM8Harness) runExeReplay(t *testing.T, b rt.ObsBinding, events []rt.Replay8Event) ([]rt.Reply, string, error) {
	t.Helper()
	payload, err := json.Marshal(struct {
		Binding rt.ObsBinding
		Events  []rt.Replay8Event
	}{Binding: b, Events: events})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, h.exeBin)
	var stdout, stderr bytes.Buffer
	cmd.Stdin = bytes.NewReader(payload)
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	runErr := cmd.Run()
	if runErr != nil {
		return nil, stderr.String(), runErr
	}
	var replies []rt.Reply
	dec := json.NewDecoder(&stdout)
	for {
		var r rt.Reply
		err := dec.Decode(&r)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return nil, stderr.String(), fmt.Errorf("decode exe Reply: %w", err)
		}
		replies = append(replies, r)
	}
	return replies, stderr.String(), nil
}

// --- Observation & fixture construction helpers ---

func m8BindingFromContract(t *testing.T, p *Program, epoch uint64) rt.ObsBinding {
	t.Helper()
	c := p.Contract()
	pts := media.Clock{ID: c.Clock, Num: 1, Den: 1000}
	sources := make(map[string]rt.ObsTrackGrant, len(c.Observations.Tracks))
	for _, tr := range c.Observations.Tracks {
		sc, ok := million8cat.LookupSchema(tr.Schema)
		if !ok {
			t.Fatalf("missing schema %q", tr.Schema)
		}
		pin := ""
		if sc.TextSchema {
			pin = million8cat.ByteCodecPin()
		}
		clk := pts
		var mp *media.Mapping
		if tr.Clock != c.Clock {
			clk = media.Clock{ID: tr.Clock, Num: 1, Den: 16000}
			m := media.Mapping{Error: 0}
			mp = &m
		}
		sources[tr.Source] = rt.ObsTrackGrant{
			ID:           tr.ID,
			Source:       tr.Source,
			Schema:       tr.Schema,
			SchemaDigest: tr.SchemaDigest,
			Timing:       tr.Timing,
			TextCodecPin: pin,
			Clock:        clk,
			Mapping:      mp,
		}
	}
	return rt.ObsBinding{
		Scope:    "parity_scope",
		Audience: c.Audience,
		Epoch:    epoch,
		Clock:    pts,
		Interval: media.Interval{Start: 0, End: 100},
		Sources:  sources,
	}
}

func m8PackWords(t *testing.T, words []million8cat.Word) []byte {
	t.Helper()
	b, err := million8cat.PackWords(words)
	if err != nil {
		t.Fatalf("PackWords: %v", err)
	}
	return b
}

func m8PackBytes(t *testing.T, data []byte) []byte {
	t.Helper()
	words, err := million8cat.EncodeByteWindow(data)
	if err != nil {
		t.Fatalf("EncodeByteWindow: %v", err)
	}
	return m8PackWords(t, words)
}

func m8PackCaption(t *testing.T, cueID string, rev uint64, final bool, text string) []byte {
	t.Helper()
	raw, err := million8cat.EncodeCaptionRecord(million8cat.CaptionRecord{
		CueID: cueID, StartPTSNS: 10_000_000, EndPTSNS: 40_000_000,
		Revision: rev, Final: final, Text: text,
	})
	if err != nil {
		t.Fatalf("EncodeCaptionRecord: %v", err)
	}
	return m8PackBytes(t, raw)
}

func m8PackBand12(t *testing.T, bin uint32) []byte {
	t.Helper()
	// Band 12 is lane 4 (12/3), component 0 (*10000).
	return m8PackWords(t, []million8cat.Word{{0, 0, 0, 0, million8cat.ID(bin * 10000), 0, 0, 0}})
}

func m8PackTileGrid(t *testing.T, wordIdx, lane int, val uint32) []byte {
	t.Helper()
	words := make([]million8cat.Word, 144)
	words[wordIdx][lane] = million8cat.ID(val)
	return m8PackWords(t, words)
}

type avCheckConfig struct {
	prompt, target, cue string
	cueRev              uint64
	cueFinal            bool
	band12, rails       uint32
	delta, moved, flat  uint32
	audCap, noiCap      string
	noiParentPTS        int64
	noiHasParent        bool
	audSampleIdx        uint64
	audHasSampleIdx     bool
	audFrameCount       uint64
	noiSampleIdx        uint64
	noiHasSampleIdx     bool
	noiFrameCount       uint64
	vidCap, motCap      string
	motParentPTS        int64
	motHasParent        bool
}

func defaultAVCheckConfig() avCheckConfig {
	return avCheckConfig{
		prompt:          "check",
		target:          "av",
		cue:             "moving",
		cueRev:          1,
		cueFinal:        true,
		band12:          70,
		rails:           500,
		delta:           100000,
		moved:           300000,
		flat:            600000,
		audCap:          "mic",
		noiCap:          "mic",
		noiParentPTS:    10,
		noiHasParent:    true,
		audSampleIdx:    512,
		audHasSampleIdx: true,
		audFrameCount:   512,
		noiSampleIdx:    512,
		noiHasSampleIdx: true,
		noiFrameCount:   512,
		vidCap:          "cam",
		motCap:          "cam",
		motParentPTS:    10,
		motHasParent:    true,
	}
}

func avCheckPerTrackStreams(t *testing.T, epoch uint64, cfg avCheckConfig) [][]rt.Replay8Event {
	t.Helper()
	span := media.Interval{Start: 10, End: 40}
	routeJSON := fmt.Sprintf(`{"route":%q,"observation_only":true}`, cfg.target)
	mkObs := func(tr string, sm rt.ObsSample) rt.Replay8Event {
		return rt.Replay8Event{Op: "observe8", Track: tr, Sample: &sm}
	}
	mkAdv := func(tr string) rt.Replay8Event {
		return rt.Replay8Event{Op: "advance", Track: tr, Epoch: epoch, Through: 100}
	}
	return [][]rt.Replay8Event{
		{mkObs("msg", rt.ObsSample{Epoch: epoch, Seq: 1, Interval: span, PackedWords: m8PackBytes(t, []byte(cfg.prompt))}), mkAdv("msg")},
		{mkObs("routing", rt.ObsSample{Epoch: epoch, Seq: 1, Interval: span, PackedWords: m8PackBytes(t, []byte(routeJSON))}), mkAdv("routing")},
		{mkObs("sub", rt.ObsSample{Epoch: epoch, Seq: 1, Interval: span, CueID: "cue-1", Revision: cfg.cueRev, Final: cfg.cueFinal, PackedWords: m8PackCaption(t, "cue-1", cfg.cueRev, cfg.cueFinal, cfg.cue)}), mkAdv("sub")},
		{mkObs("sound", rt.ObsSample{Epoch: epoch, Seq: 1, Interval: span, CaptureID: cfg.audCap, SampleIndex: cfg.audSampleIdx, HasSampleIndex: cfg.audHasSampleIdx, FrameCount: cfg.audFrameCount, PackedWords: m8PackBand12(t, cfg.band12)}), mkAdv("sound")},
		{mkObs("noise", rt.ObsSample{Epoch: epoch, Seq: 1, Interval: span, CaptureID: cfg.noiCap, ParentPTS: cfg.noiParentPTS, HasParentPTS: cfg.noiHasParent, SampleIndex: cfg.noiSampleIdx, HasSampleIndex: cfg.noiHasSampleIdx, FrameCount: cfg.noiFrameCount, PackedWords: m8PackWords(t, []million8cat.Word{{0, 0, 0, 0, 0, 0, million8cat.ID(cfg.rails), 0}})}), mkAdv("noise")},
		{mkObs("frames", rt.ObsSample{Epoch: epoch, Seq: 1, Interval: span, CaptureID: cfg.vidCap, PackedWords: m8PackTileGrid(t, 72, 7, cfg.delta)}), mkAdv("frames")},
		{mkObs("motion", rt.ObsSample{Epoch: epoch, Seq: 1, Interval: span, CaptureID: cfg.motCap, ParentPTS: cfg.motParentPTS, HasParentPTS: cfg.motHasParent, PackedWords: m8PackWords(t, []million8cat.Word{{0, 0, 0, 0, 0, million8cat.ID(cfg.moved), 0, 0}})}), mkAdv("motion")},
		{mkObs("still", rt.ObsSample{Epoch: epoch, Seq: 1, Interval: span, PackedWords: m8PackTileGrid(t, 72, 3, cfg.flat)}), mkAdv("still")},
	}
}

func flattenTrackStreams(streams [][]rt.Replay8Event) []rt.Replay8Event {
	var out []rt.Replay8Event
	for _, s := range streams {
		out = append(out, s...)
	}
	return out
}

// --- 4-way differential parity assertion across SimpleProjector+Ref, Bind8+Ref, Compiled GoLibrary, Compiled GoExecutable ---

func assertFourWayTraceParity(
	t *testing.T,
	name string,
	h *compiledM8Harness,
	b rt.ObsBinding,
	events []rt.Replay8Event,
	wantStatus, wantVerdict string,
) []rt.Event {
	t.Helper()

	// 1. Independent simple projector + p.Reference(epoch).
	sp := newSimpleProjector(t, h.p, b)
	spOutcomes := make([]plan.Outcome, len(events))
	for i, ev := range events {
		out, err := sp.stepEvent(ev)
		if err != nil {
			t.Fatalf("%s: simpleProjector step %d (%s/%s): %v", name, i, ev.Op, ev.Track, err)
		}
		spOutcomes[i] = out
	}

	// 2. Host runtime.Bind8 + p.Reference(epoch) capturing admitted runtime.Events.
	c, refStep, err := h.p.Reference(b.Epoch)
	if err != nil {
		t.Fatalf("%s: Reference: %v", name, err)
	}
	var captured []rt.Event
	sess, err := rt.Bind8(c, b, func(v rt.Event) (rt.Outcome, error) {
		v.Values = slices.Clone(v.Values)
		captured = append(captured, v)
		return refStep(v)
	})
	if err != nil {
		t.Fatalf("%s: runtime.Bind8: %v", name, err)
	}
	defer sess.Cancel()

	var rtReplies []rt.Reply
	for i, ev := range events {
		var r rt.Reply
		var stepErr error
		switch ev.Op {
		case "observe8":
			r, stepErr = sess.Observe8(ev.Track, *ev.Sample)
		case "gap":
			r, stepErr = sess.Gap(ev.Track, ev.Epoch, ev.Seq, ev.Interval)
		case "advance":
			r, stepErr = sess.Advance(ev.Track, ev.Epoch, ev.Through)
		case "cancel":
			r, stepErr = sess.Cancel()
		default:
			t.Fatalf("unknown op %q", ev.Op)
		}
		if stepErr != nil {
			t.Fatalf("%s: runtime step %d (%s/%s): %v", name, i, ev.Op, ev.Track, stepErr)
		}
		rtReplies = append(rtReplies, r)
	}

	// 3. Compiled GoLibrary: Open8 live execution + pure Initial/Admit/NextTurn/OutcomeOf actor replay.
	libResp := h.runLibLive(t, b, events)
	if libResp.BindErr != "" {
		t.Fatalf("%s: compiled GoLibrary Open8 error: %s", name, libResp.BindErr)
	}
	if len(libResp.Steps) != len(events) {
		t.Fatalf("%s: GoLibrary steps=%d want=%d", name, len(libResp.Steps), len(events))
	}

	actorRows := h.runLibActor(t, b.Epoch, "", [][]rt.Event{captured})
	var refRows bytes.Buffer
	aRef, err := h.p.initial(b.Epoch)
	if err != nil {
		t.Fatalf("%s: p.initial: %v", name, err)
	}
	for _, ev := range captured {
		o, err := aRef.turn(ev)
		if err != nil {
			t.Fatalf("%s: ref.turn: %v", name, err)
		}
		st := aRef.state.Fields
		if err := json.NewEncoder(&refRows).Encode([]any{st["epoch"].Uint, st["revision"].Uint, st["closed"].Bool, st["receipt"].Uint, o}); err != nil {
			t.Fatal(err)
		}
	}
	if !bytes.Equal(actorRows, refRows.Bytes()) {
		t.Fatalf("%s: GoLibrary pure actor differs from Reference:\ngot:  %s\nwant: %s", name, actorRows, refRows.Bytes())
	}

	// 4. Compiled GoExecutable: unmodified Replay8 binary execution.
	exeReplies, stderr, exeErr := h.runExeReplay(t, b, events)
	if exeErr != nil {
		t.Fatalf("%s: compiled GoExecutable Replay8 failed: %v\nstderr: %s", name, exeErr, stderr)
	}
	if len(exeReplies) != len(events) {
		t.Fatalf("%s: GoExecutable replies=%d want=%d", name, len(exeReplies), len(events))
	}

	// Step-by-step comparison across all 4 engines.
	for i := range events {
		sOut := spOutcomes[i]
		rOut := rtReplies[i]
		lStep := libResp.Steps[i]
		eOut := exeReplies[i]

		if lStep.Err != "" {
			t.Fatalf("%s step %d: compiled GoLibrary unexpected error: %s (%s)", name, i, lStep.Err, lStep.ErrKind)
		}
		if sOut.Status != rOut.Status || sOut.Verdict != rOut.Verdict || sOut.Receipt != rOut.Receipt || sOut.Effect != rOut.Effect {
			t.Fatalf("%s step %d (%s/%s): simpleProjector=%+v != runtime=%+v", name, i, events[i].Op, events[i].Track, sOut, rOut)
		}
		if lStep.Reply != rOut {
			t.Fatalf("%s step %d: compiled GoLibrary=%+v != runtime=%+v", name, i, lStep.Reply, rOut)
		}
		if eOut != rOut {
			t.Fatalf("%s step %d: compiled GoExecutable=%+v != runtime=%+v", name, i, eOut, rOut)
		}
	}

	termRT, doneRT := sess.Terminal()
	termLib := libResp.Terminal
	termExe := exeReplies[len(exeReplies)-1]
	if !doneRT || !libResp.TermDone {
		t.Fatalf("%s: terminal done flags runtime=%v lib=%v", name, doneRT, libResp.TermDone)
	}
	if termRT != termLib || termRT != termExe {
		t.Fatalf("%s: terminal mismatch runtime=%+v lib=%+v exe=%+v", name, termRT, termLib, termExe)
	}
	if termRT.Status != wantStatus || termRT.Verdict != wantVerdict {
		t.Fatalf("%s: terminal = status=%q verdict=%q, want status=%q verdict=%q", name, termRT.Status, termRT.Verdict, wantStatus, wantVerdict)
	}
	return captured
}

// --- Requirement (1)(a)-(f): Comprehensive End-to-End Parity Tests ---

func TestMillion8EndToEndCompiledParity(t *testing.T) {
	avSrc := example(t, "av_check")
	avProg, err := Compile(avSrc, "av_check.fari")
	if err != nil {
		t.Fatalf("Compile av_check.fari: %v", err)
	}
	hAV := buildCompiledM8Harness(t, avProg, "avcheck")
	bAV := m8BindingFromContract(t, avProg, 7)

	// (a) All 5 RFC Section 7 base cases across all 8 domains.
	t.Run("a_RFC7_FiveCases", func(t *testing.T) {
		var allCaptured [][]rt.Event

		// 1. Base healthy AV active+moving -> final yes.
		cfg1 := defaultAVCheckConfig()
		allCaptured = append(allCaptured, assertFourWayTraceParity(t, "rfc7_1_yes", hAV, bAV, flattenTrackStreams(avCheckPerTrackStreams(t, 7, cfg1)), "final", "yes"))

		// 2. cue=still -> final no.
		cfg2 := defaultAVCheckConfig()
		cfg2.cue = "still"
		allCaptured = append(allCaptured, assertFourWayTraceParity(t, "rfc7_2_cue_still_no", hAV, bAV, flattenTrackStreams(avCheckPerTrackStreams(t, 7, cfg2)), "final", "no"))

		// 3. rails=501 -> abstain.
		cfg3 := defaultAVCheckConfig()
		cfg3.rails = 501
		allCaptured = append(allCaptured, assertFourWayTraceParity(t, "rfc7_3_rails_501_abstain", hAV, bAV, flattenTrackStreams(avCheckPerTrackStreams(t, 7, cfg3)), "abstain", "abstain"))

		// 4. moved=299999 -> final no.
		cfg4 := defaultAVCheckConfig()
		cfg4.moved = 299999
		allCaptured = append(allCaptured, assertFourWayTraceParity(t, "rfc7_4_moved_299999_no", hAV, bAV, flattenTrackStreams(avCheckPerTrackStreams(t, 7, cfg4)), "final", "no"))

		// 5a. Missing/mismatched parent join variants on av_check -> abstain.
		for _, sub := range []struct {
			label string
			mod   func(*avCheckConfig)
		}{
			{"motion_missing_parent_pts", func(c *avCheckConfig) { c.motHasParent = false }},
			{"motion_wrong_parent_pts", func(c *avCheckConfig) { c.motParentPTS = 99 }},
			{"motion_capture_id_mismatch", func(c *avCheckConfig) { c.motCap = "other_cam" }},
			{"noise_missing_parent_pts", func(c *avCheckConfig) { c.noiHasParent = false }},
			{"noise_sample_index_mismatch", func(c *avCheckConfig) { c.noiSampleIdx = 999 }},
			{"noise_frame_count_mismatch", func(c *avCheckConfig) { c.noiFrameCount = 256 }},
			{"noise_capture_id_mismatch", func(c *avCheckConfig) { c.noiCap = "other_mic" }},
		} {
			cfg5 := defaultAVCheckConfig()
			sub.mod(&cfg5)
			cap := assertFourWayTraceParity(t, "rfc7_5_"+sub.label, hAV, bAV, flattenTrackStreams(avCheckPerTrackStreams(t, 7, cfg5)), "abstain", "abstain")
			allCaptured = append(allCaptured, cap)
		}

		// Fault injection: suppressing state write in compiled GoLibrary actor must diverge.
		trueActor := hAV.runLibActor(t, 7, "", allCaptured[:1])
		faultActor := hAV.runLibActor(t, 7, "skip-write", allCaptured[:1])
		if bytes.Equal(trueActor, faultActor) {
			t.Fatal("compiled GoLibrary actor failed skip-write fault check")
		}

		// 5b. Ambiguous duplicate parent join on count-2 AudioCausal1/NoiseCausal1 contract -> abstain vs bijection -> yes.
		join2Src := `fari 5
export conversation join2_check
    window pts audience reader events 4 bytes 2048 deadline 2000 ms
    observations million8 catena8_v1
    track sound Obs<AudioCausal1> count 2 from spectrum clock pts read reader
    track noise Obs<NoiseCausal1> count 2 from monitor clock pts read reader
    join noise to sound parent
    measure a0 = band_bin sound 0 12
    measure a1 = band_bin sound 1 12
    measure n0 = feature noise 0 rms
    measure n1 = feature noise 1 rms
    preview answer
    final answer after all
end
decision answer
    return if a0 == 70 and a1 == 80 and n0 == 111 and n1 == 222 then Yes else No
end
`
		join2Prog, err := Compile([]byte(join2Src), "join2_check.fari")
		if err != nil {
			t.Fatalf("Compile join2_check: %v", err)
		}
		hJ2 := buildCompiledM8Harness(t, join2Prog, "join2check")
		bJ2 := m8BindingFromContract(t, join2Prog, 9)

		// Reverse audio order vs forward noise order -> valid parent bijection aligns correctly.
		validJ2 := []rt.Replay8Event{
			{Op: "observe8", Track: "sound", Sample: &rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 30, End: 50}, CaptureID: "mic", SampleIndex: 512, HasSampleIndex: true, FrameCount: 512, PackedWords: m8PackBand12(t, 80)}},
			{Op: "observe8", Track: "sound", Sample: &rt.ObsSample{Epoch: 9, Seq: 2, Interval: media.Interval{Start: 10, End: 30}, CaptureID: "mic", SampleIndex: 0, HasSampleIndex: true, FrameCount: 512, PackedWords: m8PackBand12(t, 70)}},
			{Op: "observe8", Track: "noise", Sample: &rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 60, End: 70}, CaptureID: "mic", ParentPTS: 10, HasParentPTS: true, SampleIndex: 0, HasSampleIndex: true, FrameCount: 512, PackedWords: m8PackWords(t, []million8cat.Word{{111}})}},
			{Op: "observe8", Track: "noise", Sample: &rt.ObsSample{Epoch: 9, Seq: 2, Interval: media.Interval{Start: 60, End: 70}, CaptureID: "mic", ParentPTS: 30, HasParentPTS: true, SampleIndex: 512, HasSampleIndex: true, FrameCount: 512, PackedWords: m8PackWords(t, []million8cat.Word{{222}})}},
			{Op: "advance", Track: "sound", Epoch: 9, Through: 100},
			{Op: "advance", Track: "noise", Epoch: 9, Through: 100},
		}
		assertFourWayTraceParity(t, "join2_valid_bijection", hJ2, bJ2, validJ2, "final", "yes")

		// Ambiguous parent join: both noise rows claim ParentPTS=10 & SampleIndex=0 (neither binds PTS=30).
		ambigJ2 := []rt.Replay8Event{
			validJ2[0],
			validJ2[1],
			{Op: "observe8", Track: "noise", Sample: &rt.ObsSample{Epoch: 9, Seq: 1, Interval: media.Interval{Start: 10, End: 30}, CaptureID: "mic", ParentPTS: 10, HasParentPTS: true, SampleIndex: 0, HasSampleIndex: true, FrameCount: 512, PackedWords: m8PackWords(t, []million8cat.Word{{111}})}},
			{Op: "observe8", Track: "noise", Sample: &rt.ObsSample{Epoch: 9, Seq: 2, Interval: media.Interval{Start: 30, End: 50}, CaptureID: "mic", ParentPTS: 10, HasParentPTS: true, SampleIndex: 0, HasSampleIndex: true, FrameCount: 512, PackedWords: m8PackWords(t, []million8cat.Word{{222}})}},
			{Op: "advance", Track: "sound", Epoch: 9, Through: 100},
			{Op: "advance", Track: "noise", Epoch: 9, Through: 100},
		}
		assertFourWayTraceParity(t, "join2_ambiguous_parent_abstain", hJ2, bJ2, ambigJ2, "abstain", "abstain")
	})

	// (b) Shuffled arrival interleavings across the 8 independent sources + cancellation.
	t.Run("b_ShuffledInterleavingsAndCancel", func(t *testing.T) {
		cfg := defaultAVCheckConfig()
		baseStreams := avCheckPerTrackStreams(t, 7, cfg)
		// Enhance sub stream with preview draft ("still", rev 1, Final=false) -> final ("moving", rev 2, Final=true) -> advance.
		span := media.Interval{Start: 10, End: 40}
		baseStreams[2] = []rt.Replay8Event{
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: span, CueID: "cue-1", Revision: 1, Final: false, PackedWords: m8PackCaption(t, "cue-1", 1, false, "still")}},
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 7, Seq: 2, Interval: span, CueID: "cue-1", Revision: 2, Final: true, PackedWords: m8PackCaption(t, "cue-1", 2, true, "moving")}},
			{Op: "advance", Track: "sub", Epoch: 7, Through: 100},
		}

		// Build 24 deterministic source-preserving schedules (all cyclic rotations + reverse + staggered waves).
		nStreams := len(baseStreams)
		for sched := range 24 {
			pos := make([]int, nStreams)
			var evs []rt.Replay8Event
			stepSeed := uint64(sched*2654435761 + 17)
			for {
				var avail []int
				for si := range nStreams {
					if pos[si] < len(baseStreams[si]) {
						avail = append(avail, si)
					}
				}
				if len(avail) == 0 {
					break
				}
				var pick int
				switch sched {
				case 0: // forward track order
					pick = avail[0]
				case 1: // reverse track order
					pick = avail[len(avail)-1]
				case 2: // observe-all first, then advance-all
					pick = avail[len(avail)-1]
					for _, si := range avail {
						if baseStreams[si][pos[si]].Op != "advance" {
							pick = si
							break
						}
					}
				default:
					stepSeed = stepSeed*6364136223846793005 + 1442695040888963407
					pick = avail[int((stepSeed>>32)%uint64(len(avail)))]
				}
				evs = append(evs, baseStreams[pick][pos[pick]])
				pos[pick]++
			}
			assertFourWayTraceParity(t, fmt.Sprintf("interleave_%02d", sched), hAV, bAV, evs, "final", "yes")
		}

		// Cancellation mid-flight agrees across all 4 engines.
		mid := flattenTrackStreams(baseStreams)[:8]
		mid = append(mid, rt.Replay8Event{Op: "cancel"})
		assertFourWayTraceParity(t, "mid_flight_cancel", hAV, bAV, mid, "cancelled", "")
	})

	// (c) Overlapping caption CueIDs, strict monotonic revisions, preview while Final=false, block settlement, reject post-Final edits.
	t.Run("c_CaptionCueIDsRevisionsAndFinality", func(t *testing.T) {
		span := media.Interval{Start: 10, End: 40}
		// Part 1: Single-cue preview -> blocked advance -> final=yes on av_check.
		cfgDraft := defaultAVCheckConfig()
		cfgDraft.cue = "still"
		cfgDraft.cueRev = 1
		cfgDraft.cueFinal = false
		assertFourWayTraceParity(t, "av_check_nonfinal_caption_blocks_settlement", hAV, bAV, flattenTrackStreams(avCheckPerTrackStreams(t, 7, cfgDraft)), "abstain", "abstain")

		// Live compiled GoLibrary: test strict monotonic revision rejection (dup rev, lower rev, post-Final rev) & recovery.
		subDraftObs := rt.ObsSample{Epoch: 7, Seq: 1, Interval: span, CueID: "cue-1", Revision: 1, Final: false, PackedWords: m8PackCaption(t, "cue-1", 1, false, "still")}
		subDupRev := rt.ObsSample{Epoch: 7, Seq: 2, Interval: span, CueID: "cue-1", Revision: 1, Final: true, PackedWords: m8PackCaption(t, "cue-1", 1, true, "dup")}
		subLowerRev := rt.ObsSample{Epoch: 7, Seq: 2, Interval: span, CueID: "cue-1", Revision: 0, Final: true, PackedWords: m8PackCaption(t, "cue-1", 0, true, "low")}
		subRev2Final := rt.ObsSample{Epoch: 7, Seq: 2, Interval: span, CueID: "cue-1", Revision: 2, Final: true, PackedWords: m8PackCaption(t, "cue-1", 2, true, "moving")}
		subPostFinal := rt.ObsSample{Epoch: 7, Seq: 3, Interval: span, CueID: "cue-1", Revision: 3, Final: true, PackedWords: m8PackCaption(t, "cue-1", 3, true, "still")}

		streams := avCheckPerTrackStreams(t, 7, cfgDraft)
		var negSeq []rt.Replay8Event
		for i, s := range streams {
			if i != 2 {
				negSeq = append(negSeq, s[0])
			}
		}
		negSeq = append(negSeq,
			rt.Replay8Event{Op: "observe8", Track: "sub", Sample: &subDraftObs},  // preview/no
			rt.Replay8Event{Op: "observe8", Track: "sub", Sample: &subDupRev},    // ErrSuperseded
			rt.Replay8Event{Op: "observe8", Track: "sub", Sample: &subLowerRev},  // ErrSuperseded
			rt.Replay8Event{Op: "observe8", Track: "sub", Sample: &subRev2Final}, // preview/yes
			rt.Replay8Event{Op: "observe8", Track: "sub", Sample: &subPostFinal}, // ErrSuperseded post-Final!
		)
		for _, s := range streams {
			negSeq = append(negSeq, s[len(s)-1]) // all advances -> should settle final/yes
		}
		liveNeg := hAV.runLibLive(t, bAV, negSeq)
		if liveNeg.BindErr != "" {
			t.Fatalf("BindErr = %s", liveNeg.BindErr)
		}
		idxPreview1, idxDup, idxLow, idxRev2, idxPost := 7, 8, 9, 10, 11
		if liveNeg.Steps[idxPreview1].Reply.Status != "preview" || liveNeg.Steps[idxPreview1].Reply.Verdict != "no" {
			t.Fatalf("draft preview = %+v, want preview/no", liveNeg.Steps[idxPreview1])
		}
		for _, rejIdx := range []int{idxDup, idxLow, idxPost} {
			if liveNeg.Steps[rejIdx].ErrKind != "ErrSuperseded" {
				t.Fatalf("step %d errKind = %q (%s), want ErrSuperseded", rejIdx, liveNeg.Steps[rejIdx].ErrKind, liveNeg.Steps[rejIdx].Err)
			}
		}
		if liveNeg.Steps[idxRev2].Reply.Status != "preview" || liveNeg.Steps[idxRev2].Reply.Verdict != "yes" {
			t.Fatalf("rev2 preview = %+v, want preview/yes", liveNeg.Steps[idxRev2])
		}
		if liveNeg.Terminal.Status != "final" || liveNeg.Terminal.Verdict != "yes" {
			t.Fatalf("terminal after post-Final rejection = %+v, want final/yes", liveNeg.Terminal)
		}

		// GoExecutable Replay8 also rejects post-Final update non-zero.
		if _, _, err := hAV.runExeReplay(t, bAV, negSeq); err == nil {
			t.Fatal("expected Replay8 executable to reject post-Final caption edit")
		}

		// Part 2: Compiled count-2 CaptionsBytes1 contract with overlapping CueIDs at EXACT same interval [10, 40).
		cap2Src := `fari 5
export conversation cap2_overlap
    window pts audience reader events 4 bytes 4096 deadline 2000 ms
    observations million8 catena8_v1
    track msg Obs<DialogueBytes1,256> count 1 from userin clock pts read reader
    track sub Obs<CaptionsBytes1,512> count 2 from subtitle clock pts read reader
    measure p = text msg 0
    measure c0 = text sub 0
    measure c1 = text sub 1
    preview answer
    final answer after all
end
decision answer
    return if p == "check" and c0 == "alpha-final" and c1 == "zeta-final" then Yes else No
end
`
		cap2Prog, err := Compile([]byte(cap2Src), "cap2_overlap.fari")
		if err != nil {
			t.Fatalf("Compile cap2_overlap: %v", err)
		}
		hCap2 := buildCompiledM8Harness(t, cap2Prog, "cap2overlap")
		bCap2 := m8BindingFromContract(t, cap2Prog, 3)

		msgObs := rt.Replay8Event{Op: "observe8", Track: "msg", Sample: &rt.ObsSample{Epoch: 3, Seq: 1, Interval: span, PackedWords: m8PackBytes(t, []byte("check"))}}
		msgAdv := rt.Replay8Event{Op: "advance", Track: "msg", Epoch: 3, Through: 100}

		// Blocked while cue-z remains Final=false even though preview runs on both cues.
		blockedOverlap := []rt.Replay8Event{
			msgObs,
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 1, Interval: span, CueID: "cue-z", Revision: 1, Final: false, PackedWords: m8PackCaption(t, "cue-z", 1, false, "zeta-draft")}},
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 2, Interval: span, CueID: "cue-a", Revision: 1, Final: true, PackedWords: m8PackCaption(t, "cue-a", 1, true, "alpha-final")}},
			msgAdv,
			{Op: "advance", Track: "sub", Epoch: 3, Through: 100},
		}
		assertFourWayTraceParity(t, "cap2_overlap_nonfinal_abstain", hCap2, bCap2, blockedOverlap, "abstain", "abstain")

		// Both arrival orders (cue-z then cue-a AND cue-a then cue-z) settle deterministically as final/yes!
		orderZA := []rt.Replay8Event{
			msgObs,
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 1, Interval: span, CueID: "cue-z", Revision: 1, Final: false, PackedWords: m8PackCaption(t, "cue-z", 1, false, "zeta-draft")}},
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 2, Interval: span, CueID: "cue-a", Revision: 1, Final: false, PackedWords: m8PackCaption(t, "cue-a", 1, false, "alpha-draft")}},
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 3, Interval: span, CueID: "cue-z", Revision: 2, Final: true, PackedWords: m8PackCaption(t, "cue-z", 2, true, "zeta-final")}},
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 4, Interval: span, CueID: "cue-a", Revision: 2, Final: true, PackedWords: m8PackCaption(t, "cue-a", 2, true, "alpha-final")}},
			msgAdv,
			{Op: "advance", Track: "sub", Epoch: 3, Through: 100},
		}
		orderAZ := []rt.Replay8Event{
			msgObs,
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 1, Interval: span, CueID: "cue-a", Revision: 1, Final: false, PackedWords: m8PackCaption(t, "cue-a", 1, false, "alpha-draft")}},
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 2, Interval: span, CueID: "cue-z", Revision: 1, Final: false, PackedWords: m8PackCaption(t, "cue-z", 1, false, "zeta-draft")}},
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 3, Interval: span, CueID: "cue-a", Revision: 2, Final: true, PackedWords: m8PackCaption(t, "cue-a", 2, true, "alpha-final")}},
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 4, Interval: span, CueID: "cue-z", Revision: 2, Final: true, PackedWords: m8PackCaption(t, "cue-z", 2, true, "zeta-final")}},
			msgAdv,
			{Op: "advance", Track: "sub", Epoch: 3, Through: 100},
		}
		assertFourWayTraceParity(t, "cap2_overlap_order_ZA", hCap2, bCap2, orderZA, "final", "yes")
		assertFourWayTraceParity(t, "cap2_overlap_order_AZ", hCap2, bCap2, orderAZ, "final", "yes")

		// Check post-Final edit & non-monotonic revision rejection on overlapping count-2 contract.
		cap2Neg := []rt.Replay8Event{
			orderZA[0], // msg obs
			orderZA[1], // cue-z rev 1 non-final (seq 1)
			orderZA[2], // cue-a rev 1 non-final (seq 2)
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 3, Interval: span, CueID: "cue-z", Revision: 1, Final: true, PackedWords: m8PackCaption(t, "cue-z", 1, true, "dup")}},
			orderZA[3], // cue-z rev 2 final (seq 3)
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 3, Seq: 4, Interval: span, CueID: "cue-z", Revision: 3, Final: true, PackedWords: m8PackCaption(t, "cue-z", 3, true, "post-final")}},
			orderZA[4], // cue-a rev 2 final (seq 4)
			orderZA[5], // msg adv
			orderZA[6], // sub adv
		}
		respNeg := hCap2.runLibLive(t, bCap2, cap2Neg)
		if respNeg.Steps[3].ErrKind != "ErrSuperseded" || respNeg.Steps[5].ErrKind != "ErrSuperseded" {
			t.Fatalf("cap2 expected ErrSuperseded at steps 3 and 5: %+v", respNeg.Steps)
		}
		if respNeg.Terminal.Status != "final" || respNeg.Terminal.Verdict != "yes" {
			t.Fatalf("cap2 recovery terminal = %+v, want final/yes", respNeg.Terminal)
		}
	})

	// (d) Real all-zero word vs explicit Gap across all 8 domains.
	t.Run("d_AllZeroWordVsExplicitGap", func(t *testing.T) {
		span := media.Interval{Start: 10, End: 40}
		// 1. On av_check.fari: real all-zero words on sound, noise, frames(144xWord{}), motion + cue="still", flat=600000 -> final/yes!
		zeroStreams := avCheckPerTrackStreams(t, 7, func() avCheckConfig {
			c := defaultAVCheckConfig()
			c.cue = "still"
			c.band12 = 0
			c.rails = 0
			c.delta = 0
			c.moved = 0
			return c
		}())
		// Replace sound, noise, frames, motion with literal zero byte buffers.
		zero20 := make([]byte, 20)
		zero2880 := make([]byte, 144*20)
		zeroStreams[3][0].Sample.PackedWords = zero20   // sound AudioCausal1
		zeroStreams[4][0].Sample.PackedWords = zero20   // noise NoiseCausal1
		zeroStreams[5][0].Sample.PackedWords = zero2880 // frames VideoTiles1
		zeroStreams[6][0].Sample.PackedWords = zero20   // motion Motion1
		assertFourWayTraceParity(t, "av_check_real_all_zero_words_final_yes", hAV, bAV, flattenTrackStreams(zeroStreams), "final", "yes")

		// Contrast immediately with an explicit Gap on noise -> MUST force abstain/abstain!
		gapStreams := slices.Clone(zeroStreams)
		gapStreams[4] = []rt.Replay8Event{
			{Op: "gap", Track: "noise", Epoch: 7, Seq: 1, Interval: span},
			{Op: "advance", Track: "noise", Epoch: 7, Through: 100},
		}
		assertFourWayTraceParity(t, "av_check_explicit_gap_forces_abstain", hAV, bAV, flattenTrackStreams(gapStreams), "abstain", "abstain")

		// 2. Compiled 8-domain zero-asserting contract checking genuine all-zero values on ALL 8 domains vs explicit Gap on any track.
		zero8Src := `fari 5
export conversation zero8_check
    window pts audience reader events 8 bytes 16384 deadline 2000 ms
    observations million8 catena8_v1
    track msg Obs<DialogueBytes1,256> count 1 from userin clock pts read reader
    track routing Obs<RoutingBytes1,256> count 1 from router clock pts read reader
    track sub Obs<CaptionsBytes1,512> count 1 from subtitle clock pts read reader
    track sound Obs<AudioCausal1> count 1 from spectrum clock pts read reader
    track noise Obs<NoiseCausal1> count 1 from monitor clock pts read reader
    track frames Obs<VideoTiles1> count 1 from camera clock pts read reader
    track motion Obs<Motion1> count 1 from movement clock pts read reader
    track still Obs<StillTiles1> count 1 from reference clock pts read reader
    join noise to sound parent
    join motion to frames parent
    measure p = text msg 0
    measure r = route_text routing 0
    measure c = text sub 0
    measure a = band_bin sound 0 12
    measure n = feature noise 0 near_rail
    measure v = tile frames 0 8 4 motion
    measure m = feature motion 0 moved_fraction
    measure s = tile still 0 8 4 flatness
    preview answer
    final answer after all
end
decision answer
    return if p == "" and r == "" and c == "" and a == 0 and n == 0 and v == 0 and m == 0 and s == 0 then Yes else No
end
`
		zProg, err := Compile([]byte(zero8Src), "zero8_check.fari")
		if err != nil {
			t.Fatalf("Compile zero8_check: %v", err)
		}
		hZ8 := buildCompiledM8Harness(t, zProg, "zero8check")
		bZ8 := m8BindingFromContract(t, zProg, 5)
		allZeroEvents := []rt.Replay8Event{
			{Op: "observe8", Track: "msg", Sample: &rt.ObsSample{Epoch: 5, Seq: 1, Interval: span, PackedWords: zero20}},
			{Op: "observe8", Track: "routing", Sample: &rt.ObsSample{Epoch: 5, Seq: 1, Interval: span, PackedWords: m8PackBytes(t, []byte(`{"route":"","observation_only":true}`))}},
			{Op: "observe8", Track: "sub", Sample: &rt.ObsSample{Epoch: 5, Seq: 1, Interval: span, CueID: "z", Revision: 1, Final: true, PackedWords: m8PackCaption(t, "z", 1, true, "")}},
			{Op: "observe8", Track: "sound", Sample: &rt.ObsSample{Epoch: 5, Seq: 1, Interval: span, CaptureID: "mic", PackedWords: zero20}},
			{Op: "observe8", Track: "noise", Sample: &rt.ObsSample{Epoch: 5, Seq: 1, Interval: span, CaptureID: "mic", ParentPTS: 10, HasParentPTS: true, PackedWords: zero20}},
			{Op: "observe8", Track: "frames", Sample: &rt.ObsSample{Epoch: 5, Seq: 1, Interval: span, CaptureID: "cam", PackedWords: zero2880}},
			{Op: "observe8", Track: "motion", Sample: &rt.ObsSample{Epoch: 5, Seq: 1, Interval: span, CaptureID: "cam", ParentPTS: 10, HasParentPTS: true, PackedWords: zero20}},
			{Op: "observe8", Track: "still", Sample: &rt.ObsSample{Epoch: 5, Seq: 1, Interval: span, PackedWords: zero2880}},
			{Op: "advance", Track: "msg", Epoch: 5, Through: 100},
			{Op: "advance", Track: "routing", Epoch: 5, Through: 100},
			{Op: "advance", Track: "sub", Epoch: 5, Through: 100},
			{Op: "advance", Track: "sound", Epoch: 5, Through: 100},
			{Op: "advance", Track: "noise", Epoch: 5, Through: 100},
			{Op: "advance", Track: "frames", Epoch: 5, Through: 100},
			{Op: "advance", Track: "motion", Epoch: 5, Through: 100},
			{Op: "advance", Track: "still", Epoch: 5, Through: 100},
		}
		assertFourWayTraceParity(t, "zero8_all_domains_final_yes", hZ8, bZ8, allZeroEvents, "final", "yes")

		// Replacing StillTiles1 (still) zero-word with explicit Gap -> abstain!
		gapStill := slices.Clone(allZeroEvents)
		gapStill[7] = rt.Replay8Event{Op: "gap", Track: "still", Epoch: 5, Seq: 1, Interval: span}
		assertFourWayTraceParity(t, "zero8_explicit_still_gap_abstain", hZ8, bZ8, gapStill, "abstain", "abstain")
	})

	// (e) VideoTiles1/StillTiles1 tile 71, 72, 143 boundaries & unused-tile reserved-ID rejection.
	t.Run("e_Tile71_72_143BoundariesAndUnusedReservedIDs", func(t *testing.T) {
		span := media.Interval{Start: 10, End: 40}
		tileSrc := `fari 5
export conversation tile_boundaries
    window pts audience reader events 2 bytes 8192 deadline 2000 ms
    observations million8 catena8_v1
    track vid Obs<VideoTiles1> count 1 from camera clock pts read reader
    track stl Obs<StillTiles1> count 1 from reference clock pts read reader
    measure v71 = tile vid 0 7 4 shadow
    measure v72 = tile vid 0 8 4 motion
    measure v143 = tile vid 0 15 8 chroma
    measure s71 = tile stl 0 7 4 shadow
    measure s72 = tile stl 0 8 4 flatness
    measure s143 = tile stl 0 15 8 edge
    preview answer
    final answer after all
end
decision answer
    return if v71 == 111111 and v72 == 222222 and v143 == 999999 and s71 == 333333 and s72 == 444444 and s143 == 888888 then Yes else No
end
`
		tileProg, err := Compile([]byte(tileSrc), "tile_boundaries.fari")
		if err != nil {
			t.Fatalf("Compile tile_boundaries: %v", err)
		}
		hTile := buildCompiledM8Harness(t, tileProg, "tilebounds")
		bTile := m8BindingFromContract(t, tileProg, 4)

		var vidWords, stlWords [144]million8cat.Word
		vidWords[71][0] = 111111  // (7,4) -> 4*16+7 = 71, shadow -> lane 0
		vidWords[72][7] = 222222  // (8,4) -> 4*16+8 = 72, motion -> lane 7
		vidWords[143][6] = 999999 // (15,8) -> 8*16+15 = 143, chroma -> lane 6
		stlWords[71][0] = 333333
		stlWords[72][3] = 444444  // flatness -> lane 3
		stlWords[143][2] = 888888 // edge -> lane 2

		validTileEvents := []rt.Replay8Event{
			{Op: "observe8", Track: "vid", Sample: &rt.ObsSample{Epoch: 4, Seq: 1, Interval: span, PackedWords: m8PackWords(t, vidWords[:])}},
			{Op: "observe8", Track: "stl", Sample: &rt.ObsSample{Epoch: 4, Seq: 1, Interval: span, PackedWords: m8PackWords(t, stlWords[:])}},
			{Op: "advance", Track: "vid", Epoch: 4, Through: 100},
			{Op: "advance", Track: "stl", Epoch: 4, Through: 100},
		}
		assertFourWayTraceParity(t, "tile_71_72_143_valid_boundaries", hTile, bTile, validTileEvents, "final", "yes")

		// Reject wrong frame sizes (71, 72, 143, 145 words) and reserved ID >= 1_000_000 in unused tiles 71, 72 (lane 0), 143 on av_check (measures only read tile 72!).
		packRaw20 := func(lanes [8]uint32) []byte {
			var dst [20]byte
			var acc uint32
			var n, j int
			for _, id := range lanes {
				acc = (acc << 20) | (id & 0xfffff)
				n += 20
				for n >= 8 {
					n -= 8
					dst[j] = byte(acc >> n)
					j++
				}
			}
			return dst[:]
		}

		for _, trName := range []string{"frames", "still"} {
			var events []rt.Replay8Event
			// Wrong byte lengths.
			for _, nWords := range []int{71, 72, 143, 145} {
				events = append(events, rt.Replay8Event{
					Op: "observe8", Track: trName,
					Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: span, PackedWords: make([]byte, nWords*20)},
				})
			}
			// Reserved IDs 1_000_000 / 0xfffff in UNUSED tiles 71, unused lane 0 of tile 72, and tile 143.
			for _, corrupt := range []struct {
				wordIdx int
				badWord []byte
			}{
				{71, packRaw20([8]uint32{million8cat.Count, 0, 0, 0, 0, 0, 0, 0})},
				{72, packRaw20([8]uint32{0xfffff, 0, 0, 0, 0, 0, 0, 600000})},
				{143, packRaw20([8]uint32{0, 0, 0, 0, 0, 0, 0, million8cat.Count})},
			} {
				buf := make([]byte, 144*20)
				copy(buf[corrupt.wordIdx*20:(corrupt.wordIdx+1)*20], corrupt.badWord)
				events = append(events, rt.Replay8Event{
					Op: "observe8", Track: trName,
					Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: span, PackedWords: buf},
				})
			}
			// Recovery on seq=1 with clean frame must succeed!
			clean := m8PackTileGrid(t, 72, 7, 100000)
			if trName == "still" {
				clean = m8PackTileGrid(t, 72, 3, 600000)
			}
			events = append(events, rt.Replay8Event{
				Op: "observe8", Track: trName,
				Sample: &rt.ObsSample{Epoch: 7, Seq: 1, Interval: span, PackedWords: clean},
			})

			liveResp := hAV.runLibLive(t, bAV, events)
			if liveResp.BindErr != "" {
				t.Fatalf("%s BindErr = %s", trName, liveResp.BindErr)
			}
			for i := 0; i < len(events)-1; i++ {
				if liveResp.Steps[i].ErrKind != "ErrInvalid" {
					t.Fatalf("%s invalid tile step %d got ErrKind=%q (%s), want ErrInvalid", trName, i, liveResp.Steps[i].ErrKind, liveResp.Steps[i].Err)
				}
				// Verify GoExecutable Replay8 also rejects the corrupted sample non-zero.
				if _, _, exeErr := hAV.runExeReplay(t, bAV, []rt.Replay8Event{events[i]}); exeErr == nil {
					t.Fatalf("%s Replay8 accepted invalid tile step %d", trName, i)
				}
			}
			last := liveResp.Steps[len(events)-1]
			if last.Err != "" || last.Reply.Status != "waiting" {
				t.Fatalf("%s recovery after rejected tiles failed: %+v", trName, last)
			}
		}
	})

	// (f) M8-BIND error on centered producer bound to AudioCausal1.
	t.Run("f_CenteredProducerBoundToAudioCausal1_M8BindError", func(t *testing.T) {
		specSchema, ok := million8cat.LookupSchema(million8cat.SchemaSpectralCenteredV1)
		if !ok {
			t.Fatal("missing SpectralCenteredV1")
		}

		// Case 1: Grant declares SpectralCenteredV1 (centered) on AudioCausal1 source "spectrum".
		bCentered := m8BindingFromContract(t, avProg, 7)
		g := bCentered.Sources["spectrum"]
		g.Schema = specSchema.ID
		g.SchemaDigest = specSchema.SchemaDigest
		g.Timing = string(specSchema.Timing) // "centered"
		bCentered.Sources["spectrum"] = g

		// Case 2: Grant keeps AudioCausal1 schema ID but supplies centered timing.
		bTiming := m8BindingFromContract(t, avProg, 7)
		g2 := bTiming.Sources["spectrum"]
		g2.Timing = "centered"
		bTiming.Sources["spectrum"] = g2

		_, refStep, err := avProg.Reference(7)
		if err != nil {
			t.Fatal(err)
		}
		validEvs := flattenTrackStreams(avCheckPerTrackStreams(t, 7, defaultAVCheckConfig()))

		for _, tc := range []struct {
			name    string
			binding rt.ObsBinding
		}{
			{"spectral_centered_v1_grant", bCentered},
			{"audio_causal1_centered_timing", bTiming},
		} {
			if _, bindErr := rt.Bind8(avProg.Contract(), tc.binding, refStep); bindErr == nil || !strings.Contains(bindErr.Error(), "M8-BIND") {
				t.Fatalf("%s runtime.Bind8 err = %v, want M8-BIND", tc.name, bindErr)
			}
			libResp := hAV.runLibLive(t, tc.binding, validEvs[:1])
			if !strings.Contains(libResp.BindErr, "M8-BIND") {
				t.Fatalf("%s GoLibrary Open8 BindErr = %q, want M8-BIND", tc.name, libResp.BindErr)
			}
			if _, stderr, exeErr := hAV.runExeReplay(t, tc.binding, validEvs); exeErr == nil || !strings.Contains(stderr, "M8-BIND") {
				t.Fatalf("%s GoExecutable Replay8 err=%v stderr=%q, want M8-BIND", tc.name, exeErr, stderr)
			}
		}
	})
}

// --- Requirement (1)(g): Erlang/OTP execution parity when erlc/erl is installed ---

func TestMillion8ErlangOTPParity(t *testing.T) {
	avProg, err := Compile(example(t, "av_check"), "av_check.fari")
	if err != nil {
		t.Fatalf("Compile av_check.fari: %v", err)
	}
	erlSrc, err := avProg.Erlang("av_check")
	if err != nil {
		t.Fatalf("avProg.Erlang: %v", err)
	}
	if !bytes.Contains(erlSrc, []byte("-module('av_check').")) || !bytes.Contains(erlSrc, []byte(avProg.Explain().SourceDigest)) {
		t.Fatalf("generated av_check.erl missing module/source digest")
	}

	b := m8BindingFromContract(t, avProg, 7)
	c := avProg.Contract()

	captureTrace := func(cfg avCheckConfig) []rt.Event {
		_, refStep, err := avProg.Reference(7)
		if err != nil {
			t.Fatal(err)
		}
		var captured []rt.Event
		sess, err := rt.Bind8(c, b, func(v rt.Event) (rt.Outcome, error) {
			v.Values = slices.Clone(v.Values)
			captured = append(captured, v)
			return refStep(v)
		})
		if err != nil {
			t.Fatal(err)
		}
		defer sess.Cancel()
		for _, ev := range flattenTrackStreams(avCheckPerTrackStreams(t, 7, cfg)) {
			switch ev.Op {
			case "observe8":
				if _, err := sess.Observe8(ev.Track, *ev.Sample); err != nil {
					t.Fatal(err)
				}
			case "advance":
				if _, err := sess.Advance(ev.Track, ev.Epoch, ev.Through); err != nil {
					t.Fatal(err)
				}
			}
		}
		return captured
	}

	cfgYes := defaultAVCheckConfig()
	cfgNo := defaultAVCheckConfig()
	cfgNo.cue = "still"
	cfgAbs := defaultAVCheckConfig()
	cfgAbs.rails = 501
	traces := [][]rt.Event{captureTrace(cfgYes), captureTrace(cfgNo), captureTrace(cfgAbs)}
	stale := traces[0][len(traces[0])-2]
	cancelTrace := append(slices.Clone(traces[0][:len(traces[0])-1]), rt.Event{
		Epoch: 7, Receipt: stale.Receipt + 1, Revision: stale.Revision + 1,
		Cancelled: true, Values: make([]rt.Value, c.MeasureCount()),
	}, stale)
	traces = append(traces, cancelTrace)

	var terms bytes.Buffer
	for _, events := range traces {
		a, err := avProg.initial(7)
		if err != nil {
			t.Fatal(err)
		}
		terms.WriteByte('[')
		for i, e := range events {
			out, err := a.turn(e)
			if err != nil {
				t.Fatal(err)
			}
			state := a.state.Fields
			epoch, revision, closed := state["epoch"].Uint, state["revision"].Uint, state["closed"].Bool
			receipt := state["receipt"].Uint
			if i > 0 {
				terms.WriteString(",\n")
			}
			fmt.Fprintf(&terms, "{#{epoch=>%d,revision=>%d,receipt=>%d,worker=>%d,request=>%d,failed=>%t,changed=>%t,finished=>%t,cancelled=>%t,valid=>%t",
				e.Epoch, e.Revision, e.Receipt, e.Worker, e.Request, e.Failed, e.Changed, e.Finished, e.Cancelled, e.Valid)
			for j, v := range e.Values {
				if c.MeasureIsText(j) {
					fmt.Fprintf(&terms, ",value%d=><<%q>>", j, v.Text)
				} else {
					fmt.Fprintf(&terms, ",value%d=>%d", j, v.Number)
				}
			}
			variant := strings.ToUpper(out.Verdict[:1]) + out.Verdict[1:]
			fmt.Fprintf(&terms, "},#{epoch=>%d,revision=>%d,closed=>%t,receipt=>%d},#{status=><<%q>>,verdict=>'%s',effect=><<%q>>,receipt=>%d}}",
				epoch, revision, closed, receipt, out.Status, variant, out.Effect, out.Receipt)
		}
		terms.WriteString("].\n")
	}

	t.Run("OTP", func(t *testing.T) {
		for _, bin := range []string{"erlc", "erl"} {
			if _, err := exec.LookPath(bin); err != nil {
				if os.Getenv("FARI_REQUIRE_OTP") == "1" {
					t.Fatal(err)
				}
				t.Skipf("%s not installed; skipping Erlang/OTP execution parity (%v)", bin, err)
			}
		}

		const otpHarness = `-module(m8_otp_parity).
-export([check/1]).

check(Pin) ->
    Pin = av_check:source_sha256(),
    {ok, Traces} = file:consult("events.terms"),
    true = length(Traces) > 0,
    lists:foreach(fun replay/1, Traces),
    Trace = hd(Traces),
    {ok, Sup} = av_check:start_supervisor(7, 2),
    {ok, Pid, 7} = av_check:worker(Sup),
    Fresh = sys:get_state(Pid),
    Ref = erlang:monitor(process, Pid),
    exit(Pid, kill),
    receive {'DOWN', Ref, process, Pid, killed} -> ok after 5000 -> error(timeout) end,
    New = replacement(Sup, 1000),
    lists:foreach(fun({Event, _, _}) ->
        {reply, {ok, #{status := <<"late">>, effect := <<"none">>, receipt := 0}}}
            = av_check:request(New, Event, 5000),
        Fresh = (sys:get_state(New))#{epoch := 7}
    end, Trace),
    gen_server:stop(Sup).

replacement(_, 0) -> error(restart_timeout);
replacement(Sup, N) ->
    case av_check:worker(Sup) of
        {ok, Pid, 8} -> Pid;
        _ -> timer:sleep(2), replacement(Sup, N - 1)
    end.

replay(Events) ->
    {ok, Pid} = av_check:start_link(7),
    lists:foreach(fun({Event, State, Reply}) ->
        Ticket = av_check:send_request(Pid, Event),
        {reply, {ok, Reply}} = gen_server:wait_response(Ticket, 5000),
        State = sys:get_state(Pid)
    end, Events),
    av_check:stop(Pid).
`
		dir := t.TempDir()
		for name, data := range map[string][]byte{
			"av_check.erl":      erlSrc,
			"m8_otp_parity.erl": []byte(otpHarness),
			"events.terms":      terms.Bytes(),
		} {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
				t.Fatal(err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
		defer cancel()
		run := func(bin string, args ...string) {
			t.Helper()
			cmd := exec.CommandContext(ctx, bin, args...)
			cmd.Dir = dir
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("%s: %v\n%.1800s", bin, err, out)
			}
		}
		run("erlc", "-Werror", "av_check.erl", "m8_otp_parity.erl")
		run("erl", "+S", "2:2", "-noshell", "-pa", ".", "-eval", fmt.Sprintf("ok = m8_otp_parity:check(<<%q>>),halt().", avProg.raw))
	})
}

// --- Requirement (1)(h): Pins, Digests, Stdlib-Only million8cat, Zero Forbidden Compiler Imports ---

func TestMillion8PinsAndCompilerImportHygiene(t *testing.T) {
	// 1. examples/fari5/caption.fari keeps exact v1 interface digest.
	capProg, err := Compile(example(t, "caption"), "caption.fari")
	if err != nil {
		t.Fatalf("Compile caption.fari: %v", err)
	}
	if capProg.Contract().IsMillion8() || capProg.Contract().ABI() != "fari.conversation/1" {
		t.Fatalf("caption.fari contract changed unexpectedly: %+v", capProg.Contract())
	}
	if got := capProg.Explain().InterfaceDigest; got != wantCaptionDigestV1 {
		t.Fatalf("caption.fari digest = %s, want %s", got, wantCaptionDigestV1)
	}

	// 2. SpectralCenteredV1, PictureTilesV1, and ByteCodecPin pins hold.
	specBytes, err := os.ReadFile("../spectral/spectral-v1.json")
	if err != nil {
		t.Fatalf("read spectral-v1.json: %v", err)
	}
	picBytes, err := os.ReadFile("../picture/picture-v1.json")
	if err != nil {
		t.Fatalf("read picture-v1.json: %v", err)
	}
	specSchema, ok := million8cat.LookupSchema(million8cat.SchemaSpectralCenteredV1)
	if !ok {
		t.Fatal("missing SpectralCenteredV1")
	}
	if specSchema.CanonicalJSON != string(specBytes) || specSchema.BundleDigest != wantSpectralPin {
		t.Fatalf("SpectralCenteredV1 pin mismatch: digest=%s want=%s", specSchema.BundleDigest, wantSpectralPin)
	}
	if specSchema.Domain != 3 || specSchema.BandCount != 24 || specSchema.Timing != million8cat.TimingCentered || specSchema.LookaheadFrames != 1024 {
		t.Fatalf("SpectralCenteredV1 metadata mismatch: %+v", specSchema)
	}

	picSchema, ok := million8cat.LookupSchema(million8cat.SchemaPictureTilesV1)
	if !ok {
		t.Fatal("missing PictureTilesV1")
	}
	if picSchema.CanonicalJSON != string(picBytes) || picSchema.BundleDigest != wantPicturePin {
		t.Fatalf("PictureTilesV1 pin mismatch: digest=%s want=%s", picSchema.BundleDigest, wantPicturePin)
	}
	if picSchema.Domain != 5 || picSchema.MinWords != 144 || picSchema.MaxWords != 144 || picSchema.GridCols != 16 || picSchema.GridRows != 9 || picSchema.Timing != million8cat.TimingFrame {
		t.Fatalf("PictureTilesV1 metadata mismatch: %+v", picSchema)
	}

	if got := million8cat.ByteCodecPin(); got != wantBytePin {
		t.Fatalf("ByteCodecPin = %s, want %s", got, wantBytePin)
	}
	// Verify BundleDigest formula directly on schema SHA-256.
	specRawSum := sha256.Sum256(specBytes)
	gotBundle, err := million8cat.BundleDigest(hex.EncodeToString(specRawSum[:]))
	if err != nil || gotBundle != wantSpectralPin {
		t.Fatalf("BundleDigest(spectral-v1) = %s (%v), want %s", gotBundle, err, wantSpectralPin)
	}

	// 3. wire/million8cat non-test Go files import ONLY Go stdlib.
	fset := token.NewFileSet()
	m8Entries, err := os.ReadDir("../million8cat")
	if err != nil {
		t.Fatalf("readdir ../million8cat: %v", err)
	}
	checkedM8Files := 0
	for _, ent := range m8Entries {
		name := ent.Name()
		if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		checkedM8Files++
		af, err := parser.ParseFile(fset, filepath.Join("../million8cat", name), nil, parser.ImportsOnly)
		if err != nil {
			t.Fatalf("parse %s: %v", name, err)
		}
		for _, imp := range af.Imports {
			pkg := strings.Trim(imp.Path.Value, `"`)
			first, _, _ := strings.Cut(pkg, "/")
			if strings.Contains(first, ".") {
				t.Errorf("wire/million8cat/%s imports non-stdlib package %q", name, pkg)
			}
		}
	}
	if checkedM8Files == 0 {
		t.Fatal("checked 0 production Go files in wire/million8cat")
	}

	// 4. Zero forbidden imports across compiler packages.
	forbidden := []string{"cogitamus", "nectere", "nex", "spectral", "picture"}
	compilerDirs := []string{
		".",
		"./plan",
		"../fari4",
		"../fari4/bounds",
		"../fari4/codegen",
		"../fari4/core",
		"../fari4/cost",
		"../fari4/interp",
		"../fari4/sessions",
		"../fari4/spec",
		"../fari4/spelling",
		"../fari4/stylesheet",
		"../fari4/surface",
		"../fari4/syntax",
		"../fari4/uses",
		"../fari4/web",
		"../fari5app/ir",
		"../fari5app/frontend",
		"../fari5app/caps",
		"../fari5app/eval",
		"../fari5app/emitgo",
		"../fari5app/emitjs",
		"../fari5app/emitpy",
		"../fari5app/emitotp",
	}
	for _, dir := range compilerDirs {
		entries, err := os.ReadDir(dir)
		if err != nil {
			t.Fatalf("readdir %s: %v", dir, err)
		}
		for _, ent := range entries {
			name := ent.Name()
			if ent.IsDir() || !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				continue
			}
			af, err := parser.ParseFile(fset, filepath.Join(dir, name), nil, parser.ImportsOnly)
			if err != nil {
				t.Fatalf("parse %s/%s: %v", dir, name, err)
			}
			for _, imp := range af.Imports {
				pkg := strings.Trim(imp.Path.Value, `"`)
				for _, bad := range forbidden {
					if strings.Contains(pkg, bad) {
						t.Errorf("compiler file %s/%s imports forbidden package %q (matched %q)", dir, name, pkg, bad)
					}
				}
			}
		}
	}
}
