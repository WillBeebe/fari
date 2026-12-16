package link

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"net"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/WillBeebe/nexum/v3/circuit"
)

// Observe the bytes a host transport would carry, between the Unix sockets.
type channelWire struct {
	net.Conn
	mu  sync.Mutex
	raw bytes.Buffer
}

func (w *channelWire) Write(p []byte) (int, error) {
	w.mu.Lock()
	w.raw.Write(p)
	w.mu.Unlock()
	return w.Conn.Write(p)
}

func (w *channelWire) snapshot() []byte {
	w.mu.Lock()
	defer w.mu.Unlock()
	return bytes.Clone(w.raw.Bytes())
}

func openChannels(t *testing.T, ctx context.Context) (*Channel, *Channel, *channelWire) {
	t.Helper()
	left, right := net.Pipe()
	wire := &channelWire{Conn: left}
	binding := strings.Repeat("ab", 32)
	var a *Channel
	var errA error
	done := make(chan struct{})
	go func() {
		a, errA = OpenChannel(ctx, wire, true, binding)
		close(done)
	}()
	b, errB := OpenChannel(ctx, right, false, strings.ToUpper(binding))
	<-done
	for _, c := range []*Channel{a, b} {
		if c != nil {
			t.Cleanup(func() {
				if err := c.Close(); err != nil {
					t.Error(err)
				}
				if _, err := os.Stat(c.dir); !os.IsNotExist(err) {
					t.Error("leaked socket directory", c.dir, err)
				}
			})
		}
	}
	if errA != nil || errB != nil {
		t.Fatal("opening", errA, errB)
	}
	if a.call != b.call || a.dir == b.dir || a.phone == b.phone || a.other != b.phone.Config.Credential.Number || b.other != a.phone.Config.Credential.Number {
		t.Fatal("expected one call between independent handsets")
	}
	return a, b, wire
}

func TestChannelSplitHandsets(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	a, b, wire := openChannels(t, ctx)
	round := func(from, to *Channel, body []byte) {
		t.Helper()
		if err := from.Send(body); err != nil {
			t.Fatal(err)
		}
		got, err := to.Receive()
		if err != nil || !bytes.Equal(got, body) {
			t.Fatalf("got %d bytes, expected %d, %v", len(got), len(body), err)
		}
	}
	if err := a.Send(make([]byte, channelLimit+1)); err == nil {
		t.Fatal("sent oversized message")
	}
	marker := []byte("private-actor-payload-f1")
	data := bytes.Repeat(append(bytes.Clone(marker), 0, 255, 254, '\n'), 10000)
	if len(data) <= 256<<10 {
		t.Fatal("short fixture")
	}
	round(a, b, data)
	round(b, a, make([]byte, channelLimit))
	round(a, b, nil)
	round(b, a, data[:channelChunk])
	round(a, b, data[:channelChunk+1])
	raw := wire.snapshot()
	if bytes.Contains(raw, marker) || bytes.Contains(raw, []byte("signing_private")) {
		t.Fatal("plaintext on transport")
	}
	for _, side := range []*Channel{a, b} {
		id := side.phone.Config.Identity
		for _, key := range [][]byte{id.Signing, id.Encryption} {
			if bytes.Contains(raw, []byte(base64.StdEncoding.EncodeToString(key))) {
				t.Fatal("private key on transport")
			}
		}
	}
	packets := 0
	for _, line := range bytes.Split(bytes.TrimSpace(raw), []byte{'\n'}) {
		var frame struct {
			Packet *circuit.Packet `json:"packet"`
		}
		if err := json.Unmarshal(line, &frame); err != nil {
			t.Fatal(err)
		}
		if p := frame.Packet; p != nil && p.Type == "say" {
			if p.Verify(a.phone.Config.Credential.Owner) != nil || p.Call != a.call || p.To != a.other || len(p.Body) < channelHeader+28 || len(p.Body) > circuit.MaxText+28 || bytes.Contains(p.Body, marker) {
				t.Fatal("expected a signed sealed Comlink speech packet")
			}
			packets++
		}
	}
	if packets != (len(data)+channelChunk-1)/channelChunk+1+2 {
		t.Fatalf("got %d encrypted chunks", packets)
	}
}

func TestChannelEnrollment(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	for _, binding := range []string{"bad", strings.Repeat("x", 64), strings.Repeat("a", 64)} {
		left, right := net.Pipe()
		done := make(chan error, 1)
		go func() { _, err := OpenChannel(ctx, left, true, binding); done <- err }()
		_, errB := OpenChannel(ctx, right, false, strings.Repeat("b", 64))
		if errA := <-done; errA == nil || errB == nil || ctx.Err() != nil {
			t.Fatal("binding check", errA, errB)
		}
	}
	for _, caller := range []bool{true, false} {
		left, right := net.Pipe()
		wait, stop := context.WithTimeout(ctx, 25*time.Millisecond)
		_, err := OpenChannel(wait, left, caller, strings.Repeat("a", 64))
		stop()
		right.Close()
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatal("did not interrupt enrollment", err)
		}
	}
}

func TestChannelRejectsBrokenMessages(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	for _, test := range []struct {
		name          string
		total, offset uint32
		size          int
	}{
		{"offset", 2, 1, 1},
		{"truncated", channelChunk + 1, 0, channelChunk},
		{"oversized", uint32(channelLimit) + 1, 0, channelChunk},
		{"short", channelChunk, 0, 1},
	} {
		t.Run(test.name, func(t *testing.T) {
			a, b, _ := openChannels(t, ctx)
			frame := make([]byte, channelHeader+test.size)
			binary.BigEndian.PutUint32(frame, test.total)
			binary.BigEndian.PutUint32(frame[4:], test.offset)
			if err := a.phone.Act(ctx, a.call, "say", string(frame)); err != nil {
				t.Fatal(err)
			}
			if err := a.Close(); err != nil {
				t.Fatal(err)
			}
			got, err := b.Receive()
			if got != nil || err == nil || ctx.Err() != nil {
				t.Fatal("accepted or hung on bad chunk", err)
			}
			if test.name == "truncated" && !errors.Is(err, io.ErrUnexpectedEOF) {
				t.Fatal("missing truncation", err)
			}
			if err := b.Send(nil); err == nil {
				t.Fatal("reused channel after invalid transfer")
			}
		})
	}
}

func TestChannelCloseAndCancel(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	a, b, _ := openChannels(t, ctx)
	sent := make(chan error, 1)
	go func() { sent <- a.Send([]byte("last")) }()
	if msg, err := b.Receive(); err != nil || string(msg) != "last" {
		t.Fatal(err)
	}
	if err := b.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-sent; err != nil {
		t.Fatal("lost final acknowledgement", err)
	}
	if _, err := a.Receive(); !errors.Is(err, io.EOF) {
		t.Fatal("expected remote EOF", err)
	}

	a, b, _ = openChannels(t, ctx)
	blocked := make(chan error, 2)
	for _, c := range []*Channel{a, b} {
		go func() { _, err := c.Receive(); blocked <- err }()
	}
	cancel()
	for range 2 {
		select {
		case err := <-blocked:
			if err == nil {
				t.Fatal("cancellation returned success")
			}
		case <-time.After(2 * time.Second):
			t.Fatal("cancellation did not unblock Receive")
		}
	}
}
