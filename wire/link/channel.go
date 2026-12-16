package link

import (
	"bufio"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/internal/handset"
	"github.com/WillBeebe/nexum/v3/circuit"
)

const (
	channelHeader = 8 // uint32 total and offset, both big endian
	channelChunk  = circuit.MaxText - channelHeader
)

// Channel joins two disposable Comlink handsets over an authenticated
// transport. The application owns turn order. A failed transfer is terminal.
type Channel struct {
	limit            int
	ctx              context.Context
	cancel           context.CancelFunc
	dir, other, call string
	phone            *handset.Phone
	events           chan handset.Event
	conn             net.Conn
	stopTransport    func() error
	draining, closed chan struct{}
	relay            sync.WaitGroup
	op               sync.Mutex
	once             sync.Once
	err              error
}

// OpenChannel takes ownership of transport, including on failure. Its Close
// must interrupt concurrent reads and writes. The caller and callee must run
// concurrently with opposite roles and the same SHA-256 program digest.
// Authentication of the remote host (e.g. by SSH) is required for enrollment.
// The context bounds both enrollment and the lifetime of the call under
// fari/stream/v0 (1 MiB messages).
func OpenChannel(ctx context.Context, transport io.ReadWriteCloser, caller bool, binding string) (*Channel, error) {
	return openChannel(ctx, transport, caller, binding, limits.V0)
}

// OpenChannelV1 is the Fari 2 / fari/stream/v1 variant of OpenChannel
// supporting messages up to 16 MiB.
func OpenChannelV1(ctx context.Context, transport io.ReadWriteCloser, caller bool, binding string) (*Channel, error) {
	return openChannel(ctx, transport, caller, binding, limits.V1)
}

func openChannel(ctx context.Context, transport io.ReadWriteCloser, caller bool, binding string, lim limits.Limits) (*Channel, error) {
	if transport == nil {
		return nil, errors.New("missing channel transport")
	}
	if ctx == nil || !isHex(binding, 64) {
		transport.Close()
		return nil, errors.New("channel requires a context and a SHA-256 hex binding")
	}
	ctx, cancel := context.WithCancel(ctx)
	c := &Channel{
		limit: lim.ChannelBytes,
		ctx:   ctx, cancel: cancel, stopTransport: sync.OnceValue(transport.Close),
		// One full message may arrive before the application calls Receive.
		events:   make(chan handset.Event, (lim.ChannelBytes+channelChunk-1)/channelChunk+3),
		draining: make(chan struct{}), closed: make(chan struct{}),
	}
	context.AfterFunc(ctx, func() { c.stopTransport() })
	err := ctx.Err()
	if err == nil {
		err = c.open(transport, caller, strings.ToLower(binding))
	}
	if err != nil || ctx.Err() != nil {
		if ctx.Err() != nil {
			err = ctx.Err()
		}
		c.Close()
		return nil, fmt.Errorf("open Comlink channel: %w", err)
	}
	context.AfterFunc(ctx, func() { c.Close() })
	return c, nil
}

func (c *Channel) open(t io.ReadWriteCloser, caller bool, binding string) error {
	// Comlink binds both numbers into its signed introduction and signed
	// dial/answer packets. A different program cannot use this credential.
	suffix := fmt.Sprintf("%x", sha256.Sum256([]byte("fari/channel/v1/"+binding)))
	self, other := number("a")[:64]+suffix, number("b")[:64]+suffix
	if !caller {
		self, other = other, self
	}
	c.other = other
	id, err := circuit.NewIdentity()
	if err != nil {
		return err
	}
	pub, err := id.Public()
	if err != nil {
		return err
	}
	// Keep any read-ahead for the first bytes of the native Comlink handshake.
	in := bufio.NewReaderSize(t, 4096)
	cred, err := enrollChannel(in, t, caller, self, other, pub)
	if err != nil {
		return err
	}
	c.dir, err = os.MkdirTemp("/tmp", "fari-channel-")
	if err != nil {
		return err
	}
	cfg := handset.Config{
		Identity: id, Credential: cred,
		Roots: map[string]string{"mother00": base64.StdEncoding.EncodeToString(cred.Mother)},
		Local: &handset.LocalConfig{Dir: c.dir, Peers: []string{other}, Only: true},
	}
	c.phone, err = handset.Connect(c.ctx, cfg, "", "", "", func(e handset.Event) {
		select {
		case c.events <- e:
		case <-c.closed:
		case <-c.ctx.Done():
		}
	})
	if err != nil {
		return err
	}
	if caller {
		return c.dial(in, t)
	}
	local, err := (&net.Dialer{}).DialContext(c.ctx, "unix", c.socket(self))
	if err != nil {
		return err
	}
	c.forward(local, in, t)
	ring, err := c.next("ring")
	if err != nil {
		return err
	}
	c.call = ring.Call
	return c.phone.Act(c.ctx, c.call, "answer", "")
}

// Only public material crosses the enrollment stream. The caller issues both
// credentials under one fresh authority and discards its private key.
func enrollChannel(in *bufio.Reader, out io.Writer, caller bool, self, other string, pub circuit.Public) (circuit.Credential, error) {
	type offer struct {
		Number string
		Owner  circuit.Public
	}
	read := func(v any) error {
		line, err := in.ReadSlice('\n')
		if err != nil {
			return err
		}
		return decode(line, v)
	}
	var cred circuit.Credential
	enc := json.NewEncoder(out)
	if !caller {
		if err := enc.Encode(offer{self, pub}); err != nil {
			return cred, err
		}
		if err := read(&cred); err != nil {
			return cred, err
		}
		if cred.Number != self || cred.Owner.ID() != pub.ID() || cred.Verify() != nil {
			return cred, errors.New("unexpected channel credential")
		}
		return cred, nil
	}
	var remote offer
	if err := read(&remote); err != nil {
		return cred, err
	}
	if remote.Number != other {
		return cred, errors.New("channel binding mismatch")
	}
	issuer, err := circuit.NewIdentity()
	if err != nil {
		return cred, err
	}
	remoteCred, err := circuit.Mint(issuer, other, remote.Owner)
	if err != nil {
		return cred, err
	}
	if err := enc.Encode(remoteCred); err != nil {
		return cred, err
	}
	return circuit.Mint(issuer, self, pub)
}

// Match the pinned handset/local.go socket name. Only a single connection
// between this call's two handsets is forwarded. No public listener is used.
func (c *Channel) socket(n string) string {
	sum := sha256.Sum256([]byte(n))
	return filepath.Join(c.dir, fmt.Sprintf("%x.sock", sum[:16]))
}

func (c *Channel) dial(in io.Reader, out io.Writer) error {
	listener, err := net.Listen("unix", c.socket(c.other))
	if err != nil {
		return err
	}
	type result struct {
		call string
		err  error
	}
	dialed := make(chan result, 1)
	go func() {
		call, err := c.phone.Dial(c.ctx, c.other)
		listener.Close() // also releases Accept if Dial failed before connecting
		dialed <- result{call, err}
	}()
	local, err := listener.Accept()
	listener.Close()
	if err == nil {
		c.forward(local, in, out)
	}
	r := <-dialed
	if r.err != nil {
		return r.err
	}
	if err != nil {
		return err
	}
	c.call = r.call
	_, err = c.next("answer")
	return err
}

func (c *Channel) forward(local net.Conn, in io.Reader, out io.Writer) {
	c.conn = local
	c.relay.Go(func() {
		io.Copy(local, in)
		local.Close()
	})
	c.relay.Go(func() {
		io.Copy(out, local)
		close(c.draining)
		local.Close()
		c.stopTransport()
	})
}

func (c *Channel) next(kind string) (handset.Event, error) {
	// Failed handshakes can disconnect before the handset has a call to
	// close. After setup, consume queued speech before the closed event.
	var failed <-chan struct{}
	if kind != "say" {
		failed = c.draining
	}
	select {
	case e := <-c.events:
		if e.Type == "closed" || e.Type == "disconnected" {
			return handset.Event{}, io.EOF
		}
		if e.Type != kind || e.Packet.From != c.other || e.Call == "" || (c.call != "" && c.call != e.Call) {
			return handset.Event{}, errors.New("unexpected channel event")
		}
		return e, nil
	case <-c.ctx.Done():
		return handset.Event{}, c.ctx.Err()
	case <-c.closed:
		return handset.Event{}, io.ErrClosedPipe
	case <-failed:
		return handset.Event{}, io.ErrUnexpectedEOF
	}
}

// Send transfers one binary message up to the channel's limit (1 MiB for v0,
// 16 MiB for v1). Success means the remote handset acknowledged all chunks.
// Application acceptance needs its own reply.
func (c *Channel) Send(data []byte) error {
	c.op.Lock()
	defer c.op.Unlock()
	if err := c.ctx.Err(); err != nil {
		return err
	}
	limit := c.maxBytes()
	if len(data) > limit {
		return fmt.Errorf("channel message exceeds %d MiB", limit>>20)
	}
	for offset := 0; ; {
		n := min(channelChunk, len(data)-offset)
		chunk := make([]byte, channelHeader+n)
		binary.BigEndian.PutUint32(chunk, uint32(len(data)))
		binary.BigEndian.PutUint32(chunk[4:], uint32(offset))
		copy(chunk[channelHeader:], data[offset:offset+n])
		if err := c.phone.Act(c.ctx, c.call, "say", string(chunk)); err != nil {
			c.Close()
			return err
		}
		offset += n
		if offset == len(data) {
			return nil
		}
	}
}

// Receive waits for exactly one complete message and never returns a prefix.
func (c *Channel) Receive() ([]byte, error) {
	c.op.Lock()
	defer c.op.Unlock()
	if err := c.ctx.Err(); err != nil {
		return nil, err
	}
	var data []byte
	for {
		e, err := c.next("say")
		if err != nil {
			c.Close()
			if data != nil && errors.Is(err, io.EOF) {
				return nil, io.ErrUnexpectedEOF
			}
			return nil, err
		}
		chunk := []byte(e.Text)
		if len(chunk) < channelHeader {
			c.Close()
			return nil, errors.New("short channel header")
		}
		total, offset := binary.BigEndian.Uint32(chunk), binary.BigEndian.Uint32(chunk[4:])
		if total > uint32(c.maxBytes()) || offset > total || offset != uint32(len(data)) || (data != nil && total != uint32(cap(data))) ||
			len(chunk)-channelHeader != int(min(channelChunk, total-offset)) {
			c.Close()
			return nil, errors.New("invalid channel chunk")
		}
		if data == nil {
			data = make([]byte, 0, total)
		}
		data = append(data, chunk[channelHeader:]...)
		if len(data) == cap(data) {
			return data, nil
		}
	}
}

func (c *Channel) maxBytes() int {
	if c.limit > 0 {
		return c.limit
	}
	return limits.V0.ChannelBytes
}

// Close retires the call and joins both forwarding goroutines. A normal
// close gives a final handset acknowledgement time to leave the Unix socket.
// Canceling the parent context immediately interrupts the transport instead.
func (c *Channel) Close() error {
	c.once.Do(func() {
		close(c.closed)
		if c.phone != nil {
			c.phone.Close()
		}
		if c.conn != nil {
			if c.call != "" {
				select {
				case <-c.draining:
				case <-c.ctx.Done():
				case <-time.After(time.Second):
				}
			}
			c.conn.Close()
		}
		c.cancel()
		c.err = c.stopTransport()
		c.relay.Wait()
		if c.dir != "" {
			c.err = errors.Join(c.err, os.RemoveAll(c.dir))
		}
	})
	return c.err
}
