package fari5

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/WillBeebe/fari/wire/fari4/media"
	"github.com/WillBeebe/fari/wire/fari4/media/otp"
	rt "github.com/WillBeebe/fari/wire/fari5/runtime"
)

func send(t *testing.T, s *rt.Session, h *host, names ...string) rt.Reply {
	t.Helper()
	var r rt.Reply
	var err error
	for _, name := range names {
		r, err = deliver(s, h.event(name))
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
	return r
}

func TestAlignmentIsDeclared(t *testing.T) {
	src := example(t, "timing")
	for _, tc := range []struct {
		join        bool
		uncertainty uint64
		want        string
	}{{true, 0, "yes"}, {true, 1, "abstain"}, {false, 1, "yes"}} {
		code := src
		if !tc.join {
			code = bytes.Replace(src, []byte("join speech to frames unique"), nil, 1)
		}
		p, err := Compile(code, "timing")
		requireOK(t, err)
		h := host{b: binding("timing"), level: 256}
		// Padding keeps uncertainty inside the window. Only the cross-track
		// alignment can be ambiguous, never the outer edge.
		h.b.Interval = media.Interval{Start: -10, End: 50}
		h.b.Sources["comlink"].Mapping.Error = tc.uncertainty
		s, err := p.Open(h.b)
		requireOK(t, err)
		send(t, s, &h, "still", "bright", "dark", "quiet first", "loud second", "partial apart", "correct together")
		r := send(t, s, &h, "close frames", "close speech", "close caption", "close still")
		if r.Verdict != tc.want {
			t.Fatalf("%+v: %+v", tc, r)
		}
	}
}

func TestRecordingRefusal(t *testing.T) {
	src := bytes.Replace(example(t, "caption"), []byte("preview answer"), []byte("record reader\n    preview answer"), 1)
	p, err := Compile(src, "recording")
	requireOK(t, err)
	h := host{b: binding("caption"), level: 256}
	h.b.MaxBytes = 645
	if _, err := p.Open(h.b); !errors.Is(err, media.ErrPermit) {
		t.Fatal(err)
	}
	for name, grant := range h.b.Sources {
		grant.Recordable = true
		h.b.Sources[name] = grant
	}
	s, err := p.Open(h.b)
	requireOK(t, err)
	defer s.Cancel()
	send(t, s, &h, "loud block", "partial quiet")
	if _, err := deliver(s, h.event("correct louder")); !errors.Is(err, media.ErrBackpressure) {
		t.Fatal(err)
	}
	if _, err := deliver(s, h.event("correct loud")); !errors.Is(err, media.ErrRetryMismatch) {
		t.Fatal(err)
	}
	if _, err := deliver(s, h.event("close caption")); !errors.Is(err, media.ErrBackpressure) {
		t.Fatal(err)
	}
	_, err = s.Gap("caption", 7, 2, h.b.Interval)
	requireOK(t, err)
	if r := send(t, s, &h, "close speech", "close caption"); r.Status != "abstain" || r.Gaps != 1 {
		t.Fatal(r)
	}
}

func TestBoundedPerception(t *testing.T) {
	// Authorize one level request on the reference still. The decision
	// must actually consume the result and the declared join.
	src := strings.Replace(string(example(t, "timing")), "preview answer", "measure score = level still 0 model brightness-v1 budget 2\n    preview answer", 1)
	src = strings.Replace(src, "if distance0", "if score == 0 or distance0", 1)
	p, err := Compile([]byte(src), "effect")
	requireOK(t, err)
	collision, err := Compile([]byte(strings.ReplaceAll(src, "score", "host")), "effect")
	requireOK(t, err)
	effects := collision.Explain().InferredEffects
	if !strings.Contains(effects["host"], "grants") || !strings.Contains(effects["measure.host"], "brightness-v1") {
		t.Fatal(effects)
	}
	// Capture the real owner's admissions, including dispatch before the
	// worker runs and the independent watermarks while it is outstanding.
	var traces [][]rt.Event
	capture := func(t *testing.T, b rt.Binding) *rt.Session {
		c, step, err := p.Reference(b.Epoch)
		requireOK(t, err)
		var events []rt.Event
		s, err := rt.Bind(c, b, func(e rt.Event) (rt.Outcome, error) {
			events = append(events, e)
			return step(e)
		})
		requireOK(t, err)
		t.Cleanup(func() { traces = append(traces, events) })
		return s
	}
	t.Run("OTP", func(t *testing.T) {
		for _, name := range []string{"erl", "erlc"} {
			if _, err := exec.LookPath(name); err != nil && os.Getenv("FARI_REQUIRE_OTP") != "1" {
				t.Skip(err)
			}
		}
		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
		defer cancel()
		pool, err := otp.New(ctx, 1)
		requireOK(t, err)
		defer pool.Close()
		h := host{b: binding("timing"), level: 256}
		s := capture(t, h.b)
		defer s.Cancel()
		before := send(t, s, &h, "still", "dark", "bright", "quiet first", "loud second", "partial apart", "correct together")
		if before.Verdict != "abstain" {
			t.Fatal("decided without level", before)
		}
		r, err := s.Perceive(ctx, "score", 7, 1, pool.Work)
		requireOK(t, err)
		if r.Receipt != 9 || r.Request != 8 || r.Effect != "complete" || r.Worker != 1 || r.Status != "preview" || r.Verdict != "yes" {
			t.Fatal(r)
		}
		r = send(t, s, &h, "close caption", "close frames", "close speech", "close still")
		if r.Status != "final" || r.Verdict != "yes" {
			t.Fatal(r)
		}
	})
	for _, tc := range []string{"success", "failure", "crash", "cancel", "excess", "wrong model"} {
		t.Run(tc, func(t *testing.T) {
			h := host{b: binding("timing"), level: 256}
			s := capture(t, h.b)
			defer s.Cancel()
			send(t, s, &h, "still", "dark", "bright", "quiet first", "loud second", "partial apart", "correct together")
			ctx, stop := context.WithTimeout(t.Context(), time.Second)
			defer stop()
			started, release := make(chan media.Task, 1), make(chan struct{})
			worker := func(ctx context.Context, task media.Task) (media.Result, error) {
				started <- task
				select {
				case <-ctx.Done():
				case <-release:
				}
				r := media.Result{ModelRevision: task.ModelRevision, Value: 1, Cost: 2}
				switch tc {
				case "failure":
					return r, media.ErrEffect
				case "crash":
					panic("worker crash")
				case "excess":
					r.Cost++
				case "wrong model":
					r.ModelRevision = "obsolete"
				}
				return r, nil
			}
			if _, err := s.Perceive(ctx, "undeclared", 7, 1, worker); !errors.Is(err, media.ErrEffect) {
				t.Fatal(err)
			}
			if _, err := s.Perceive(ctx, "score", 6, 1, worker); !errors.Is(err, media.ErrEpoch) {
				t.Fatal(err)
			}
			type outcome struct {
				r   rt.Reply
				err error
			}
			done := make(chan outcome, 1)
			go func() { r, err := s.Perceive(ctx, "score", 7, 1, worker); done <- outcome{r, err} }()
			select {
			case task := <-started:
				if task.Budget != 2 || task.ModelRevision != "brightness-v1" || task.Source.Track != "still" || task.Source.Epoch != 7 {
					t.Fatal(task)
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
			snapshot := s.Workers()
			if len(snapshot) != 1 || snapshot[0] != (rt.Ticket{Request: 8}) {
				t.Fatal(snapshot)
			}
			snapshot[0].Request = 0
			if _, err := s.Perceive(ctx, "score", 7, 1, worker); !errors.Is(err, media.ErrDuplicate) {
				t.Fatal(err)
			}
			if r := send(t, s, &h, "close speech", "close still", "close frames", "close caption"); r.Status != "waiting" || r.Pending != 1 || r.Receipt != 12 || r.Effect != "none" {
				t.Fatal("unsettled work", r)
			}
			if tc == "cancel" {
				if r := send(t, s, &h, "cancel"); r.Status != "cancelled" || r.Receipt != 13 || r.Pending != 0 || r.Effect != "cancel" {
					t.Fatal(r)
				}
			} else {
				close(release)
			}
			select {
			case got := <-done:
				want := rt.Ticket{Request: 8, Response: 13, Failed: tc != "success"}
				if tc == "cancel" {
					want = rt.Ticket{Request: 8, Retired: true}
				} else if got.r.Pending != 0 || got.r.Request != 8 || got.r.Worker != 1 || got.r.Receipt != 13 || (got.r.Effect == "fail") != want.Failed {
					t.Fatal(got)
				}
				if jobs := s.Workers(); len(jobs) != 1 || jobs[0] != want {
					t.Fatal(jobs, want)
				}
				switch tc {
				case "cancel":
					if !errors.Is(got.err, media.ErrClosed) || got.r.Status != "" {
						t.Fatal(got)
					}
				case "success":
					if got.err != nil || got.r.Status != "final" || got.r.Verdict != "yes" {
						t.Fatal(got)
					}
				default:
					if got.err == nil || got.r.Status != "abstain" || got.r.Gaps != 1 {
						t.Fatal(got)
					}
				}
			case <-ctx.Done():
				t.Fatal(ctx.Err())
			}
		})
	}
	t.Run("WorkerParity", func(t *testing.T) {
		if len(traces) == 0 {
			t.Skip("no live traces selected")
		}
		nativeParity(t, p, traces)
	})
}

func TestReplayUsesEventTime(t *testing.T) {
	p, err := Compile(bytes.Replace(example(t, "caption"), []byte("2000 ms"), []byte("1 ms"), 1), "deadline")
	requireOK(t, err)
	input, err := os.ReadFile("../../examples/fari5/caption.json")
	requireOK(t, err)
	for _, late := range []bool{false, true} {
		data := input
		want := "final"
		if late {
			data = bytes.Replace(data, []byte(`"Track":"caption","Epoch":7`), []byte(`"Track":"caption","ElapsedMS":1,"Epoch":7`), 1)
			want = "cancelled"
		}
		var out bytes.Buffer
		err = rt.Replay(bytes.NewReader(data), &out, func(b rt.Binding) (*rt.Session, error) {
			s, err := p.Open(b)
			time.Sleep(5 * time.Millisecond)
			return s, err
		})
		requireOK(t, err)
		if !strings.Contains(out.String(), `"Status":"`+want+`"`) {
			t.Fatal(out.String())
		}
	}
}

func TestDeadlineCancels(t *testing.T) {
	b := binding("caption")
	p, err := Compile(bytes.Replace(example(t, "caption"), []byte("2000 ms"), []byte("5 ms"), 1), "deadline")
	requireOK(t, err)
	s, err := p.Open(b)
	requireOK(t, err)
	select {
	case <-s.Done():
		if r, ok := s.Terminal(); !ok || r.Status != "cancelled" {
			t.Fatal(r)
		}
	case <-time.After(time.Second):
		t.Fatal("window leaked")
	}
	if _, err := s.Advance("speech", 7, 320); !errors.Is(err, media.ErrClosed) {
		t.Fatal(err)
	}
}
