package media

import (
	"context"
	"errors"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/media/internal/windowpolicy"
)

// Effect identifies host work. A result is a bounded value, never a raw
// transcript, image or accelerator buffer.
type Effect uint8

const (
	OCR Effect = iota + 1
	Transcribe
	TrackObjects
	Learned
	Level
)

var ErrEffect = errors.New("media: invalid perception request or result")

type Request struct {
	Epoch, Seq    uint64
	Kind          Effect
	ModelRevision string
	Budget        uint64
	Region        *Rect // original frame coordinates, contained by the admitted crop
}

// Task grants the worker a bounded view. The trusted host resolves Source
// against its buffer store and exposes only the permitted region.
type Task struct {
	Kind          Effect
	Source        SourceRef
	Value         uint64 // whole-region brightness for Level only
	ModelRevision string
	Budget        uint64
	Region        *Rect
}

// Result is one transform in the source lineage. The window stamps the source,
// effect and region. The worker reports only measurement and model metadata.
type Result struct {
	Kind                        Effect
	Source                      SourceRef
	Region                      *Rect
	ModelRevision               string
	Value, UncertaintyPPM, Cost uint64
}

type Worker func(context.Context, Task) (Result, error)

type operation struct {
	task   Task
	cancel context.CancelFunc
}

func (w *window) cancelFor(source SourceRef) {
	for op := range w.pending {
		if op.task.Source == source {
			op.cancel()
		}
	}
}

// Treat a failed worker as missing evidence and always release its slot.
func invoke(ctx context.Context, task Task, worker Worker) (result Result, err error) {
	defer func() {
		if recover() != nil {
			err = ErrEffect
		}
	}()
	return worker(ctx, task)
}

func (w *window) begin(ctx context.Context, p Permit, req Request) (*operation, context.Context, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.check(p, req.Epoch); err != nil {
		return nil, nil, err
	}
	if w.sealed {
		return nil, nil, ErrLate
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}
	i := w.find(p.stream.ID, req.Seq)
	if i < 0 || !label(req.ModelRevision) || req.Kind < OCR || req.Kind > Level || req.Budget == 0 {
		return nil, nil, ErrEffect
	}
	m := w.events[i]
	if ((req.Kind == OCR || req.Kind == Level) && m.frame() == nil) || (req.Kind == Transcribe && m.Audio == nil) || (req.Kind == TrackObjects && m.Video == nil) {
		return nil, nil, ErrEffect
	}
	if img := m.frame(); img != nil {
		allowed := img.region()
		if req.Region == nil {
			req.Region = &allowed
		}
		if !allowed.contains(*req.Region) || (req.Kind == Level && *req.Region != allowed) {
			return nil, nil, ErrPermit
		}
	} else if req.Region != nil {
		return nil, nil, ErrEffect
	}
	for _, r := range m.Results {
		if r.Kind == req.Kind {
			return nil, nil, ErrDuplicate
		}
	}
	for op := range w.pending {
		if op.task.Source == m.Source && op.task.Kind == req.Kind {
			return nil, nil, ErrDuplicate
		}
	}
	if uint64(len(w.pending)) >= w.cfg.MaxEvents {
		return nil, nil, ErrBackpressure
	}
	ctx, cancel := context.WithCancel(ctx)
	op := &operation{task: Task{Kind: req.Kind, Source: m.Source, Region: clonePtr(req.Region), ModelRevision: strings.Clone(req.ModelRevision), Budget: req.Budget}, cancel: cancel}
	if req.Kind == Level {
		op.task.Value = m.Value
	}
	w.pending[op] = struct{}{}
	return op, ctx, nil
}

// Perceive runs the worker on the caller's goroutine, outside the window lock.
// Workers must honor cancellation. An error or a refused result on a live
// source exposes a gap. Always consume the returned update, even on error,
// because completing the last outstanding task may settle the window.
func (w *Window) Perceive(ctx context.Context, p Permit, req Request, worker Worker) (Update, error) {
	if worker == nil {
		return Update{}, ErrEffect
	}
	op, ctx, err := w.begin(ctx, p, req)
	if err != nil {
		return Update{}, err
	}
	defer op.cancel()
	task := op.task
	task.Region = clonePtr(task.Region)
	r, err := invoke(ctx, task, worker)
	w.mu.Lock()
	defer w.mu.Unlock()
	delete(w.pending, op)
	if w.closed {
		return Update{}, ErrClosed
	}
	i := w.find(p.stream.ID, req.Seq)
	if i < 0 {
		// A revision or coalesced frame invalidated this request.
		u, updateErr := w.update(false)
		if updateErr != nil {
			return Update{}, updateErr
		}
		return u, ErrSuperseded
	}
	if ctx.Err() != nil {
		err = ctx.Err()
	}
	ok, checkErr := windowpolicy.AcceptResult(err == nil, r.ModelRevision == op.task.ModelRevision, r.Cost, op.task.Budget, r.UncertaintyPPM)
	if checkErr != nil {
		return Update{}, checkErr
	}
	if !ok {
		if err == nil {
			err = ErrEffect
		}
		w.gap(1)
	} else {
		r.Source = op.task.Source
		r.Kind = op.task.Kind
		r.Region = op.task.Region
		r.ModelRevision = op.task.ModelRevision
		w.events[i].Results = append(w.events[i].Results, r)
	}
	u, updateErr := w.update(true)
	if updateErr != nil {
		return Update{}, updateErr
	}
	return u, err
}
