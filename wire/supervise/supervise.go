// Package supervise runs bounded one-for-one restarts of Fari workers.
// The caller supplies an activation that reloads its own durable state.
// Only the failed worker restarts. A supervisor lends budget to that worker
// without rerunning a parent or disturbing any healthy siblings.
package supervise

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"sync"
)

var (
	// ErrExhausted means that every node on the failing worker's path has
	// spent its budget. The initial activation is always free.
	ErrExhausted = errors.New("restart budget exhausted")
	// ErrRunning prevents overlapping activations of the same named worker.
	ErrRunning = errors.New("worker already running")
	// ErrPanic replaces panic values, which may contain private actor data.
	ErrPanic   = errors.New("worker panicked")
	errExited  = errors.New("worker exited without returning")
	identifier = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)
)

type retryError struct{ cause error }

func (e *retryError) Error() string { return e.cause.Error() }
func (e *retryError) Unwrap() error { return e.cause }

// Retry explicitly marks an activation as safe to repeat. Retry(nil) is nil.
// Leave application errors and uncertain delivery outcomes unmarked. If a
// worker can panic after a side effect, its durable state must support
// deduplication or reconciliation before repeating that effect.
func Retry(err error) error {
	if err == nil {
		return nil
	}
	return &retryError{cause: err}
}

// Ordinary %w context preserves a retry marker. A joined error requires
// explicit authorization for the whole failure, not just one branch.
func retryable(err error) bool {
	for ; err != nil; err = errors.Unwrap(err) {
		if _, ok := err.(*retryError); ok {
			return true
		}
	}
	return false
}

// Event records one restart authorization in charge order. Used is the
// cumulative spend of Supervisor, including any earlier runs or siblings.
// It contains no job data, error strings or panic values.
type Event struct {
	Name, Supervisor string
	Used, Limit      int
}

type node struct {
	name        string
	parent      *node
	used, limit int
	running     bool
}

// Tree holds in-memory budgets for one supervision lifetime. Limits never
// refill on success or escalation. A fresh tree starts with fresh limits.
// A Tree is safe for concurrent use and must not be copied after first use.
type Tree struct {
	mu     sync.Mutex
	nodes  map[string]*node
	events []Event
}

func New() *Tree { return &Tree{} }

// Add registers one Fari name with a nonnegative restart limit. An empty
// parent starts an independent root. Otherwise the parent must already
// exist. Names cannot be redefined or reparented, so cycles are impossible.
func (t *Tree) Add(name, parent string, limit int) error {
	if !identifier.MatchString(name) || limit < 0 {
		return errors.New("invalid supervision name or restart limit")
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.nodes[name] != nil {
		return fmt.Errorf("duplicate supervision node %q", name)
	}
	p := t.nodes[parent]
	if parent != "" && p == nil {
		return errors.New("unknown supervision parent")
	}
	if t.nodes == nil {
		t.nodes = make(map[string]*node)
	}
	t.nodes[name] = &node{name: name, parent: p, limit: limit}
	return nil
}

// Events returns a snapshot. Its caller may modify the returned slice.
func (t *Tree) Events() []Event {
	t.mu.Lock()
	defer t.mu.Unlock()
	return slices.Clone(t.events)
}

// Restart reservations across siblings are atomic. The tree lock is never
// held across an activation or a wait for its completion.
func (t *Tree) restart(ctx context.Context, worker *node) error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return err
	}
	for p := worker; p != nil; p = p.parent {
		if p.used < p.limit {
			p.used++
			t.events = append(t.events, Event{Name: worker.name, Supervisor: p.name, Used: p.used, Limit: p.limit})
			return nil
		}
	}
	return ErrExhausted
}

// Run starts attempt in a fresh goroutine. A panic or a failure explicitly
// marked with Retry spends the nearest remaining budget, beginning at name,
// then activates the same worker in a new goroutine. With root -> singers
// -> luna, one restart at each level permits at most four attempts for Luna
// if no siblings have spent the shared budgets. Other errors return as-is.
//
// Cancellation stops further retries. To prevent overlapping access to
// durable state Run waits for the active callback to finish, so blocking
// attempts must observe ctx and return when it is canceled.
func (t *Tree) Run(ctx context.Context, name string, attempt func() error) error {
	if ctx == nil || attempt == nil {
		return errors.New("missing worker context or activation")
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	t.mu.Lock()
	worker := t.nodes[name]
	if worker == nil {
		t.mu.Unlock()
		return errors.New("unknown supervised worker")
	}
	if worker.running {
		t.mu.Unlock()
		return ErrRunning
	}
	worker.running = true
	t.mu.Unlock()
	defer func() {
		t.mu.Lock()
		worker.running = false
		t.mu.Unlock()
	}()

	for {
		err := activate(ctx, attempt)
		if stopped := ctx.Err(); stopped != nil {
			return stopped
		}
		if !retryable(err) {
			return err
		}
		if stop := t.restart(ctx, worker); stop != nil {
			if stop == ErrExhausted {
				// Preserve errors.Is for the original failure. A joined
				// exhaustion is terminal even if a caller supervises Run.
				return fmt.Errorf("%w for %q: %w", stop, name, err)
			}
			return stop
		}
	}
}

func activate(ctx context.Context, attempt func() error) error {
	done := make(chan error, 1)
	go func() {
		// Goexit also runs defers but is neither a panic nor permission to
		// repeat an operation. It must still release the waiting supervisor.
		result := errExited
		defer func() {
			if recover() != nil {
				result = Retry(ErrPanic)
			}
			done <- result
		}()
		if err := ctx.Err(); err != nil {
			result = err
			return
		}
		result = attempt()
	}()
	return <-done
}
