package link

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/WillBeebe/comlink/endpoint"
	"github.com/WillBeebe/fari/wire/limits"
	"github.com/WillBeebe/nexum/v3/circuit"
	"github.com/WillBeebe/nexum/v3/nex"
)

// DefaultPairPoolLanes returns the default number of independent local Comlink
// handset pairs held by a v1 PairPool. Each pair uses MaxCalls=1 so calls never
// serialize on a single endpoint.Phone.mu during circuit verification, while
// remaining bounded well below endpoint.MaxCallsLimit (128).
func DefaultPairPoolLanes() int {
	return min(max(runtime.GOMAXPROCS(0)*2, 8), 64)
}

// PairPoolStats reports lifetime counters for a PairPool.
type PairPoolStats struct {
	MaxLanes  int
	Dialed    int64
	Reused    int64
	Retired   int64
	Exchanges int64
}

type lanePeer struct {
	num    string
	phone  *endpoint.Phone
	events chan endpoint.Event
}

func (p *lanePeer) receiveFrom(ctx context.Context, call, kind, fromNum string) (endpoint.Event, error) {
	select {
	case e := <-p.events:
		if e.Call != call || e.Type != kind || e.Packet.From != fromNum {
			return endpoint.Event{}, errors.New("unexpected handset event")
		}
		return e, nil
	case <-ctx.Done():
		return endpoint.Event{}, ctx.Err()
	}
}

type pairLane struct {
	dir  string
	call string
	a, b *lanePeer
	once sync.Once
}

func (l *pairLane) healthy() bool {
	return l != nil && l.a != nil && l.b != nil && l.a.phone.Connected() && l.b.phone.Connected() &&
		len(l.a.events) == 0 && len(l.b.events) == 0
}

func (l *pairLane) close() {
	l.once.Do(func() {
		if l.a != nil && l.a.phone != nil {
			l.a.phone.Close()
		}
		if l.b != nil && l.b.phone != nil {
			l.b.phone.Close()
		}
		if l.dir != "" {
			for _, lp := range []*lanePeer{l.a, l.b} {
				if lp != nil && lp.num != "" {
					sum := sha256.Sum256([]byte(lp.num))
					_ = os.Remove(filepath.Join(l.dir, fmt.Sprintf("%x.sock", sum[:16])))
				}
			}
		}
	})
}

func laneNumber(role string, seq uint64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("fari/lane/%s/%d", role, seq)))
	// 8 ("mother00") + 64 (hex) + 56 (role repeat) = 128 chars matching [0-9a-z]{128}.
	return fmt.Sprintf("mother00%x%s", sum, strings.Repeat(role, 56))
}

// PairPool shares a bounded set of authenticated local Comlink handset pairs
// across many fari/stream/v1 exchanges. Every Exchange runs its own fresh,
// independently signed two-turn Dialogue bound to a caller-supplied digest,
// matching migrated listener semantics, and releases its handset lane while
// the caller's handler runs so handlers may block concurrently without deadlock.
type PairPool struct {
	ctx       context.Context
	cancel    context.CancelFunc
	maxLanes  int
	wide      bool
	tokens    chan struct{}
	idle      chan *pairLane
	nextSeq   atomic.Uint64
	dialed    atomic.Int64
	reused    atomic.Int64
	retired   atomic.Int64
	exchanges atomic.Int64

	mu        sync.Mutex
	closed    bool
	initDone  bool
	dir       string
	issuer    circuit.Identity
	roots     map[string]string
	keyA      nex.Identity
	pubA      nex.Public
	keyB      nex.Identity
	pubB      nex.Public
	active    map[*pairLane]struct{}
	wg        sync.WaitGroup
	closeOnce sync.Once
}

// NewPairPoolV1 creates a lazy pool of up to maxLanes independent local Comlink
// handset pairs for fari/stream/v1 exchanges. Pass maxLanes <= 0 for
// DefaultPairPoolLanes. Call Close when finished to stop handsets, wipe keys,
// and remove the temporary socket directory.
func NewPairPoolV1(ctx context.Context, maxLanes int) (*PairPool, error) {
	if ctx == nil {
		return nil, errors.New("missing pair pool context")
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if maxLanes <= 0 {
		maxLanes = DefaultPairPoolLanes()
	}
	if maxLanes > endpoint.MaxCallsLimit {
		maxLanes = endpoint.MaxCallsLimit
	}
	run, cancel := context.WithCancel(ctx)
	p := &PairPool{
		ctx:      run,
		cancel:   cancel,
		maxLanes: maxLanes,
		tokens:   make(chan struct{}, maxLanes),
		idle:     make(chan *pairLane, maxLanes),
		active:   make(map[*pairLane]struct{}),
	}
	for range maxLanes {
		p.tokens <- struct{}{}
	}
	return p, nil
}

// NewPairPool64 creates a v1 transport pool for Fari 3 dialogues.
func NewPairPool64(ctx context.Context, maxLanes int) (*PairPool, error) {
	p, err := NewPairPoolV1(ctx, maxLanes)
	if err != nil {
		return nil, err
	}
	p.wide = true
	return p, nil
}

// Stats returns a snapshot of the pool's lifetime counters.
func (p *PairPool) Stats() PairPoolStats {
	if p == nil {
		return PairPoolStats{}
	}
	return PairPoolStats{
		MaxLanes:  p.maxLanes,
		Dialed:    p.dialed.Load(),
		Reused:    p.reused.Load(),
		Retired:   p.retired.Load(),
		Exchanges: p.exchanges.Load(),
	}
}

func (p *PairPool) ensureInit() error {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.closed {
		return context.Canceled
	}
	if p.initDone {
		return nil
	}
	issuer, err := circuit.NewIdentity()
	if err != nil {
		return err
	}
	issuerPub, err := issuer.Public()
	if err != nil {
		return err
	}
	keyA, err := nex.NewIdentity()
	if err != nil {
		return err
	}
	pubA, err := keyA.Public()
	if err != nil {
		return err
	}
	keyB, err := nex.NewIdentity()
	if err != nil {
		return err
	}
	pubB, err := keyB.Public()
	if err != nil {
		return err
	}
	// Keep Unix socket paths short even when TMPDIR is long on macOS.
	dir, err := os.MkdirTemp("/tmp", "fari-pool-")
	if err != nil {
		return err
	}
	p.dir = dir
	p.issuer = issuer
	p.roots = map[string]string{"mother00": base64.StdEncoding.EncodeToString(issuerPub.Signing)}
	p.keyA, p.pubA = keyA, pubA
	p.keyB, p.pubB = keyB, pubB
	p.initDone = true
	return nil
}

func (p *PairPool) connectPeer(selfNum, otherNum string) (*lanePeer, error) {
	id, err := circuit.NewIdentity()
	if err != nil {
		return nil, err
	}
	pub, err := id.Public()
	if err != nil {
		return nil, err
	}
	cred, err := circuit.Mint(p.issuer, selfNum, pub)
	if err != nil {
		return nil, err
	}
	cfg := endpoint.Config{
		Identity:   id,
		Credential: cred,
		Roots:      p.roots,
		Local:      &endpoint.LocalConfig{Dir: p.dir, Peers: []string{otherNum}, Only: true},
	}
	lp := &lanePeer{num: selfNum, events: make(chan endpoint.Event, 8)}
	// Bind the handset lifetime to p.ctx so completing one ticket never tears
	// down the shared listener or drops subsequent events.
	lp.phone, err = endpoint.Connect(p.ctx, cfg, "", "", "", func(e endpoint.Event) {
		select {
		case lp.events <- e:
		case <-p.ctx.Done():
		}
	})
	if err != nil {
		return nil, err
	}
	return lp, nil
}

func (p *PairPool) dialLane(ctx context.Context) (*pairLane, error) {
	opCtx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()

	if err := opCtx.Err(); err != nil {
		return nil, mapPoolErr(ctx, err)
	}
	seq := p.nextSeq.Add(1)
	numA, numB := laneNumber("a", seq), laneNumber("b", seq)
	l := &pairLane{dir: p.dir}
	var err error
	l.a, err = p.connectPeer(numA, numB)
	if err != nil {
		return nil, mapPoolErr(ctx, err)
	}
	l.b, err = p.connectPeer(numB, numA)
	if err != nil {
		l.close()
		return nil, mapPoolErr(ctx, err)
	}
	call, err := l.a.phone.Dial(opCtx, numB)
	if err != nil {
		l.close()
		return nil, mapPoolErr(ctx, err)
	}
	if _, err := l.b.receiveFrom(opCtx, call, "ring", numA); err != nil {
		l.close()
		return nil, mapPoolErr(ctx, err)
	}
	if err := l.b.phone.Act(opCtx, call, "answer", ""); err != nil {
		l.close()
		return nil, mapPoolErr(ctx, err)
	}
	if _, err := l.a.receiveFrom(opCtx, call, "answer", numB); err != nil {
		l.close()
		return nil, mapPoolErr(ctx, err)
	}
	l.call = call
	p.dialed.Add(1)
	return l, nil
}

func mapPoolErr(ctx context.Context, err error) error {
	if ce := ctx.Err(); ce != nil {
		return ce
	}
	return err
}

func (p *PairPool) acquire(ctx context.Context) (*pairLane, error) {
	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.ctx.Done():
		return nil, mapPoolErr(ctx, p.ctx.Err())
	case <-p.tokens:
	}
	if err := ctx.Err(); err != nil {
		p.tokens <- struct{}{}
		return nil, err
	}
	if err := p.ctx.Err(); err != nil {
		p.tokens <- struct{}{}
		return nil, mapPoolErr(ctx, err)
	}
	for {
		select {
		case l := <-p.idle:
			if l.healthy() {
				p.reused.Add(1)
				return l, nil
			}
			p.retire(l)
		default:
			l, err := p.dialLane(ctx)
			if err != nil {
				p.tokens <- struct{}{}
				return nil, err
			}
			p.mu.Lock()
			if p.closed {
				p.mu.Unlock()
				l.close()
				p.tokens <- struct{}{}
				return nil, mapPoolErr(ctx, context.Canceled)
			}
			p.active[l] = struct{}{}
			p.mu.Unlock()
			return l, nil
		}
	}
}

func (p *PairPool) retire(l *pairLane) {
	if l == nil {
		return
	}
	p.mu.Lock()
	_, existed := p.active[l]
	delete(p.active, l)
	p.mu.Unlock()
	l.close()
	if existed {
		p.retired.Add(1)
	}
}

func (p *PairPool) release(l *pairLane, healthy bool) {
	if healthy && l.healthy() {
		p.mu.Lock()
		if !p.closed {
			p.idle <- l
			p.mu.Unlock()
			p.tokens <- struct{}{}
			return
		}
		delete(p.active, l)
		p.mu.Unlock()
		l.close()
		p.retired.Add(1)
		p.tokens <- struct{}{}
		return
	}
	p.retire(l)
	p.tokens <- struct{}{}
}

func (p *PairPool) relay(ctx context.Context, from string, wire []byte) ([]byte, error) {
	l, err := p.acquire(ctx)
	if err != nil {
		return nil, err
	}
	healthy := false
	defer func() { p.release(l, healthy) }()

	opCtx, cancel := context.WithTimeout(p.ctx, 10*time.Second)
	defer cancel()
	stop := context.AfterFunc(ctx, cancel)
	defer stop()

	sender, receiver := l.a, l.b
	if from == "b" {
		sender, receiver = l.b, l.a
	}
	if err := sender.phone.Act(opCtx, l.call, "say", string(wire)); err != nil {
		return nil, mapPoolErr(ctx, err)
	}
	ev, err := receiver.receiveFrom(opCtx, l.call, "say", sender.num)
	if err != nil {
		return nil, mapPoolErr(ctx, err)
	}
	healthy = true
	return []byte(ev.Text), nil
}

// Exchange performs one independently signed fari/stream/v1 request/reply
// dialogue bound to binding (a 64-char lowercase hex SHA-256 digest) across a
// pooled local Comlink handset pair.
func (p *PairPool) Exchange(
	ctx context.Context,
	binding, reqKind string,
	reqTokens []uint16,
	handle func(Receipt) (replyKind string, replyTokens []uint16, err error),
) (Receipt, Receipt, error) {
	if p == nil {
		return Receipt{}, Receipt{}, errors.New("closed pair pool")
	}
	if ctx == nil {
		return Receipt{}, Receipt{}, errors.New("missing exchange context")
	}
	if err := ctx.Err(); err != nil {
		return Receipt{}, Receipt{}, err
	}
	if handle == nil {
		return Receipt{}, Receipt{}, errors.New("missing exchange handler")
	}
	if !isHex(binding, 64) || binding != strings.ToLower(binding) {
		return Receipt{}, Receipt{}, errors.New("expected a lowercase SHA-256 exchange binding")
	}
	if len(reqTokens) < 1 || len(reqTokens) > limits.V1.FrameSymbols {
		return Receipt{}, Receipt{}, errors.New("invalid frame")
	}

	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return Receipt{}, Receipt{}, mapPoolErr(ctx, context.Canceled)
	}
	p.wg.Add(1)
	p.mu.Unlock()
	defer p.wg.Done()

	if err := p.ensureInit(); err != nil {
		return Receipt{}, Receipt{}, mapPoolErr(ctx, err)
	}
	dialogue := NewDialogueV1
	if p.wide {
		dialogue = NewDialogue64
	}
	caller, err := dialogue(binding, true, p.keyA, p.pubB)
	if err != nil {
		return Receipt{}, Receipt{}, err
	}
	defer caller.close()
	callee, err := dialogue(binding, false, p.keyB, p.pubA)
	if err != nil {
		return Receipt{}, Receipt{}, err
	}
	defer callee.close()

	reqWire, localReq, err := caller.Sign(reqKind, reqTokens)
	if err != nil {
		return Receipt{}, Receipt{}, err
	}
	deliveredReq, err := p.relay(ctx, "a", reqWire)
	if err != nil {
		return Receipt{}, Receipt{}, err
	}
	reqReceipt, err := callee.Receive(deliveredReq)
	if err != nil {
		return Receipt{}, Receipt{}, err
	}
	if reqReceipt.ID != localReq.ID || reqReceipt.Root != localReq.Root {
		return Receipt{}, Receipt{}, errors.New("replicas diverged")
	}
	if err := ctx.Err(); err != nil {
		return Receipt{}, Receipt{}, err
	}

	replyKind, replyTokens, err := handle(reqReceipt)
	if err != nil {
		return Receipt{}, Receipt{}, err
	}
	if err := ctx.Err(); err != nil {
		return Receipt{}, Receipt{}, err
	}

	respWire, localResp, err := callee.Sign(replyKind, replyTokens)
	if err != nil {
		return Receipt{}, Receipt{}, err
	}
	deliveredResp, err := p.relay(ctx, "b", respWire)
	if err != nil {
		return Receipt{}, Receipt{}, err
	}
	respReceipt, err := caller.Receive(deliveredResp)
	if err != nil {
		return Receipt{}, Receipt{}, err
	}
	if respReceipt.ID != localResp.ID || respReceipt.Root != localResp.Root {
		return Receipt{}, Receipt{}, errors.New("replicas diverged")
	}
	if err := ctx.Err(); err != nil {
		return Receipt{}, Receipt{}, err
	}
	p.exchanges.Add(1)
	return reqReceipt, respReceipt, nil
}

// Close cancels all in-flight transfers, closes every handset pair, waits for
// active Exchange calls to exit, removes the socket directory, and wipes keys.
// It is idempotent.
func (p *PairPool) Close() {
	if p == nil {
		return
	}
	p.closeOnce.Do(func() {
		p.mu.Lock()
		p.closed = true
		p.cancel()
		lanes := make([]*pairLane, 0, len(p.active))
		for l := range p.active {
			lanes = append(lanes, l)
			delete(p.active, l)
		}
		p.mu.Unlock()

		for _, l := range lanes {
			l.close()
			p.retired.Add(1)
		}
		p.wg.Wait()

		for {
			select {
			case l := <-p.idle:
				l.close()
			default:
				p.mu.Lock()
				dir := p.dir
				p.dir = ""
				clear(p.keyA.Signing)
				clear(p.keyA.Encryption)
				clear(p.keyB.Signing)
				clear(p.keyB.Encryption)
				clear(p.issuer.Signing)
				clear(p.issuer.Encryption)
				p.mu.Unlock()
				if dir != "" {
					_ = os.RemoveAll(dir)
				}
				return
			}
		}
	})
}
