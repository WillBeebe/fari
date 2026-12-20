// Package otp runs a checked Fari brightness model on a local OTP supervisor.
// The private packet stream carries a correlation ID and one bounded feature.
// No media, transcript, capability or identifying source metadata crosses it.
package otp

import (
	"context"
	_ "embed"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"sync"
	"time"

	"github.com/WillBeebe/fari/wire/fari4"
	"github.com/WillBeebe/fari/wire/fari4/media"
)

// Revision is the only supported model. Cost is one feature evaluation.
const Revision = "brightness-v1"

//go:embed level.fari
var model []byte

//go:embed fari_media_pool.erl
var supervisor []byte

var ErrStopped = errors.New("media: OTP pool stopped")

type response struct {
	result media.Result
	err    error
}

// Pool has no waiting queue. A cancellation keeps its slot until the broker
// confirms that the worker exited. The supervisor owns each invocation.
type Pool struct {
	mu      sync.Mutex
	next    uint64
	limit   int
	pending map[uint64]chan response
	in      io.WriteCloser
	stop    context.CancelFunc
	done    chan struct{}
}

func compile(ctx context.Context, dir string) error {
	actor, err := fari4.CompileAsyncErlang(model, "fari_media_level")
	if err != nil {
		return err
	}
	for name, src := range map[string][]byte{"fari_media_pool.erl": supervisor, "fari_media_level.erl": actor} {
		if err := os.WriteFile(filepath.Join(dir, name), src, 0600); err != nil {
			return err
		}
	}
	cmd := exec.CommandContext(ctx, "erlc", "-Werror", "fari_media_level.erl", "fari_media_pool.erl")
	cmd.Dir = dir
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("compile OTP perception: %w: %s", err, out)
	}
	return nil
}

// New starts one private Erlang VM. The capacity must be in [1,32].
// The caller must cancel ctx or call Close when finished with the pool.
func New(ctx context.Context, capacity int) (*Pool, error) {
	return start(ctx, capacity, compile)
}

func start(ctx context.Context, capacity int, build func(context.Context, string) error) (*Pool, error) {
	if capacity < 1 || capacity > 32 {
		return nil, media.ErrInvalid
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	dir, err := os.MkdirTemp("", "fari-media-")
	if err != nil {
		return nil, err
	}
	// Keep the private beam files for dynamically started children.
	ctx, stop := context.WithCancel(ctx)
	started := false
	defer func() {
		if !started {
			stop()
			os.RemoveAll(dir)
		}
	}()
	if err := build(ctx, dir); err != nil {
		return nil, err
	}
	cmd := exec.CommandContext(ctx, "erl", "+S", "2:2", "-noshell", "-noinput", "-kernel", "logger_level", "emergency", "-pa", dir,
		"-s", "fari_media_pool", "main", "-extra", strconv.Itoa(capacity))
	cmd.Dir = dir
	in, err := cmd.StdinPipe()
	if err != nil {
		return nil, err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	started = true
	p := &Pool{limit: capacity, pending: make(map[uint64]chan response), in: in, stop: stop, done: make(chan struct{})}
	ready := make(chan struct{})
	go func() {
		defer func() {
			p.mu.Lock()
			clear(p.pending)
			close(p.done)
			p.mu.Unlock()
		}()
		defer os.RemoveAll(dir)
		defer cmd.Wait()
		defer stop()
		var hello [3]byte
		if _, err := io.ReadFull(out, hello[:]); err != nil || hello != [3]byte{0, 1, byte(capacity)} {
			return
		}
		close(ready)
		p.receive(out)
	}()
	select {
	case <-ready:
		return p, nil
	case <-p.done:
		return nil, ErrStopped
	case <-time.After(10 * time.Second):
		p.Close()
		return nil, errors.New("media: OTP pool startup timed out")
	}
}

func (p *Pool) Close() {
	p.stop()
	<-p.done
}

func (p *Pool) receive(out io.Reader) {
	// Two-byte big-endian length prefix followed by ID and result code.
	for {
		var head [11]byte
		if _, err := io.ReadFull(out, head[:]); err != nil {
			return
		}
		n := binary.BigEndian.Uint16(head[:])
		id := binary.BigEndian.Uint64(head[2:])
		var reply response
		switch {
		case n == 15 && head[10] == 0:
			var data [6]byte
			if _, err := io.ReadFull(out, data[:]); err != nil {
				return
			}
			v, u, c := data[0], binary.BigEndian.Uint32(data[1:]), data[5]
			if v > 1 || u > 1_000_000 || c != 1 {
				return
			}
			reply.result = media.Result{ModelRevision: Revision, Value: uint64(v), UncertaintyPPM: uint64(u), Cost: uint64(c)}
		case n == 9 && head[10] == 1:
			reply.err = context.Canceled
		case n == 9 && head[10] == 2:
			reply.err = media.ErrBackpressure
		case n == 9 && head[10] == 3:
			reply.err = media.ErrEffect
		default:
			return
		}
		p.mu.Lock()
		dest := p.pending[id]
		delete(p.pending, id)
		p.mu.Unlock()
		if dest == nil {
			return
		}
		dest <- reply
	}
}

// Work implements media.Worker. A cancelled or failed request is never retried.
func (p *Pool) Work(ctx context.Context, t media.Task) (media.Result, error) {
	if t.Kind != media.Level || (t.Source.Kind != media.Image && t.Source.Kind != media.Video) ||
		t.ModelRevision != Revision || t.Budget < 1 || t.Value > 255 {
		return media.Result{}, media.ErrEffect
	}
	p.mu.Lock()
	if err := ctx.Err(); err != nil {
		p.mu.Unlock()
		return media.Result{}, err
	}
	select {
	case <-p.done:
		p.mu.Unlock()
		return media.Result{}, ErrStopped
	default:
	}
	if len(p.pending) >= p.limit || p.next == ^uint64(0) {
		p.mu.Unlock()
		return media.Result{}, media.ErrBackpressure
	}
	p.next++
	id := p.next
	result := make(chan response, 1)
	p.pending[id] = result
	// The most an unresponsive broker can accumulate is 32 submissions
	// plus 32 cancellations, each at most 12 bytes, below pipe capacity.
	packet := [12]byte{0, 10, 1}
	binary.BigEndian.PutUint64(packet[3:], id)
	packet[11] = byte(t.Value)
	_, err := p.in.Write(packet[:])
	p.mu.Unlock()
	if err != nil {
		p.stop()
		return media.Result{}, ErrStopped
	}
	select {
	case <-ctx.Done():
		p.mu.Lock()
		if p.pending[id] != nil {
			packet[1], packet[2] = 9, 2
			if _, err := p.in.Write(packet[:11]); err != nil {
				p.stop()
			}
		}
		p.mu.Unlock()
		return media.Result{}, ctx.Err()
	case <-p.done:
		return media.Result{}, ErrStopped
	case r := <-result:
		if ctx.Err() != nil {
			return media.Result{}, ctx.Err()
		}
		return r.result, r.err
	}
}
