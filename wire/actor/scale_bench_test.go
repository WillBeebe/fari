package actor

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/WillBeebe/comlink/experiments/fari/wire/limits"
	"github.com/WillBeebe/comlink/experiments/fari/wire/link"
	"github.com/WillBeebe/comlink/internal/handset"
	"github.com/WillBeebe/nexum/v3/circuit"
	"github.com/WillBeebe/nexum/v3/decision"
	"github.com/WillBeebe/nexum/v3/nex"
)

var (
	scaleDigest = strings.Repeat("ab", 32)
	scaleTokens = []uint16{1, 2, 3, 4}
)

func scaleEchoHandler(_ context.Context, msg Message) (Reply, error) {
	return Reply{Kind: "echo", Tokens: msg.Receipt.Tokens, Line: 1}, nil
}

func runScaleMesh(ctx context.Context, actors, tickets, runID int) error {
	if actors < 2 || actors > maxActors {
		return fmt.Errorf("actors %d out of v0 bounds [2, %d]", actors, maxActors)
	}
	if tickets < 1 || tickets > maxTickets {
		return fmt.Errorf("tickets %d out of v0 bounds [1, %d]", tickets, maxTickets)
	}
	m, err := NewMesh(ctx, scaleDigest)
	if err != nil {
		return err
	}
	defer m.Close()

	names := make([]string, actors)
	for i := range actors {
		names[i] = fmt.Sprintf("a%d", i)
		if err := m.Spawn(names[i], scaleEchoHandler); err != nil {
			return err
		}
	}

	// Pipeline at most half the v0 mailbox depth per recipient so workers stay
	// saturated without hitting the non-blocking Send cap of mailboxSize (32).
	perActorCap := max(1, mailboxSize/2)
	inFlight := make([][]*Future, actors)

	for i := range tickets {
		toIdx := i % actors
		fromIdx := (toIdx + 1) % actors
		for len(inFlight[toIdx]) >= perActorCap {
			if _, err := inFlight[toIdx][0].Await(ctx); err != nil {
				return err
			}
			inFlight[toIdx] = inFlight[toIdx][1:]
		}
		ticket := fmt.Sprintf("t%d_%d", runID, i)
		f, err := m.Send(names[fromIdx], names[toIdx], ticket, "say", scaleTokens)
		if err != nil {
			return err
		}
		inFlight[toIdx] = append(inFlight[toIdx], f)
	}

	// Await remaining unconsumed futures tracked inside inFlight.
	for toIdx := range actors {
		for _, f := range inFlight[toIdx] {
			if _, err := f.Await(ctx); err != nil {
				return err
			}
		}
	}
	m.Close()
	return nil
}

func countOpenFDs() int {
	entries, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		return -1
	}
	// Subtract 1 for the ReadDir handle itself while open.
	return max(0, len(entries)-1)
}

func countFariTmpDirs() int {
	entries, err := os.ReadDir("/tmp")
	if err != nil {
		return -1
	}
	n := 0
	for _, e := range entries {
		if strings.HasPrefix(e.Name(), "fari-") {
			n++
		}
	}
	return n
}

// measureMeshResources executes one complete untimed pass while polling
// /proc/self/fd and /tmp/fari-* to capture true concurrent peaks without
// perturbing timed benchmark iterations.
func measureMeshResources(b *testing.B, actors, tickets int) (peakTotalFDs, peakDeltaFDs, peakTmpDirs int) {
	b.Helper()
	baseFDs := countOpenFDs()
	baseTmp := countFariTmpDirs()
	var maxFDs atomic.Int64
	var maxTmp atomic.Int64
	maxFDs.Store(int64(baseFDs))
	maxTmp.Store(int64(baseTmp))

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		fdTicker := time.NewTicker(250 * time.Microsecond)
		tmpTicker := time.NewTicker(1 * time.Millisecond)
		defer fdTicker.Stop()
		defer tmpTicker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-fdTicker.C:
				if cur := int64(countOpenFDs()); cur > maxFDs.Load() {
					maxFDs.Store(cur)
				}
			case <-tmpTicker.C:
				if cur := int64(countFariTmpDirs()); cur > maxTmp.Load() {
					maxTmp.Store(cur)
				}
			}
		}
	})

	ctx, cancel := context.WithTimeout(b.Context(), 5*time.Minute)
	err := runScaleMesh(ctx, actors, tickets, 999999)
	cancel()
	close(stop)
	wg.Wait()
	if err != nil {
		b.Fatalf("resource probe (%d actors, %d tickets) failed: %v", actors, tickets, err)
	}
	// Check one final sample in case poll missed teardown cleanup verification.
	peakTotalFDs = int(maxFDs.Load())
	if baseFDs >= 0 && peakTotalFDs >= baseFDs {
		peakDeltaFDs = peakTotalFDs - baseFDs
	}
	tmpNow := int(maxTmp.Load())
	if baseTmp >= 0 && tmpNow >= baseTmp {
		peakTmpDirs = tmpNow - baseTmp
	} else {
		peakTmpDirs = tmpNow
	}
	return peakTotalFDs, peakDeltaFDs, peakTmpDirs
}

// BenchmarkActorScale measures end-to-end actor mesh throughput and latency
// at current v0 limits (8/64 actors x 64/256 tickets) with a trivial echo handler.
func BenchmarkActorScale(b *testing.B) {
	cases := []struct {
		actors  int
		tickets int
	}{
		{8, 64},
		{8, 256},
		{64, 64},
		{64, 256},
	}

	for _, tc := range cases {
		name := fmt.Sprintf("actors=%d/tickets=%d", tc.actors, tc.tickets)
		b.Run(name, func(b *testing.B) {
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				ctx, cancel := context.WithTimeout(b.Context(), 5*time.Minute)
				err := runScaleMesh(ctx, tc.actors, tc.tickets, i)
				cancel()
				if err != nil {
					b.Fatalf("mesh run failed: %v", err)
				}
			}
			b.StopTimer()

			elapsed := b.Elapsed()
			totalTickets := float64(b.N * tc.tickets)
			b.ReportMetric(float64(elapsed.Nanoseconds())/totalTickets, "ns/ticket")
			b.ReportMetric(float64(elapsed.Nanoseconds())/1e6/totalTickets, "ms/ticket")

			peakFDs, deltaFDs, peakTmp := measureMeshResources(b, tc.actors, tc.tickets)
			b.ReportMetric(float64(peakFDs), "peak-fds")
			b.ReportMetric(float64(deltaFDs), "delta-fds")
			b.ReportMetric(float64(peakTmp), "peak-tmpdirs")
		})
	}
}

type benchPeer struct {
	phone  *handset.Phone
	events chan handset.Event
	key    nex.Identity
}

func benchNumber(name string) string { return "mother00" + strings.Repeat(name, 120) }

func benchConnectPeer(ctx context.Context, dir string, issuer circuit.Identity, self, other string) (*benchPeer, error) {
	id, err := circuit.NewIdentity()
	if err != nil {
		return nil, err
	}
	pub, err := id.Public()
	if err != nil {
		return nil, err
	}
	cred, err := circuit.Mint(issuer, benchNumber(self), pub)
	if err != nil {
		return nil, err
	}
	key, err := nex.NewIdentity()
	if err != nil {
		return nil, err
	}
	cfg := handset.Config{
		Identity:   id,
		Credential: cred,
		Roots:      map[string]string{"mother00": base64.StdEncoding.EncodeToString(cred.Mother)},
		Local:      &handset.LocalConfig{Dir: dir, Peers: []string{benchNumber(other)}, Only: true},
	}
	p := &benchPeer{key: key, events: make(chan handset.Event, 16)}
	p.phone, err = handset.Connect(ctx, cfg, "", "", "", func(e handset.Event) {
		select {
		case p.events <- e:
		case <-ctx.Done():
		}
	})
	return p, err
}

func benchReceive(ctx context.Context, p *benchPeer, call, kind, from string) (handset.Event, error) {
	select {
	case e := <-p.events:
		if e.Call != call || e.Type != kind || e.Packet.From != benchNumber(from) {
			return handset.Event{}, fmt.Errorf("unexpected event: %+v", e)
		}
		return e, nil
	case <-ctx.Done():
		return handset.Event{}, ctx.Err()
	}
}

type benchTurn struct {
	From    string   `json:"from"`
	Tokens  []uint16 `json:"tokens"`
	Kind    string   `json:"kind"`
	ReplyTo string   `json:"reply_to,omitempty"`
	Salt    string   `json:"salt"`
}

type benchEnvelope struct {
	benchTurn
	Seq       int    `json:"seq"`
	Signature []byte `json:"sig"`
}

// BenchmarkActorScaleBreakdown decomposes one sequential actor ticket into its
// exact per-ticket sub-operations matching wire/link/pair.go and wire/actor/mesh.go:
//   - temp_dir: os.MkdirTemp + os.RemoveAll
//   - key_generation: 3x circuit.NewIdentity + 2x circuit.Mint + 2x nex.NewIdentity + 2x Public
//   - handset_connect: 2x handset.Connect + Dial/ring/answer setup + 2x phone.Close (per-ticket pre-created subdirs)
//   - signing: SHA-256 binding + 2x decision.New + 2x (decision.Sign + Graph.Merge Sender/Receiver + canonical JSON)
//   - transfer: 2x (phone.Act("say") + receive + Packet json.Marshal) over an open call
//   - full_pair_ticket: complete sequential link.WithPairContext + 2x pair.Send reference baseline
func BenchmarkActorScaleBreakdown(b *testing.B) {
	b.Run("temp_dir", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			dir, err := os.MkdirTemp("/tmp", "fari-bench-")
			if err != nil {
				b.Fatal(err)
			}
			if err := os.RemoveAll(dir); err != nil {
				b.Fatal(err)
			}
		}
	})

	b.Run("key_generation", func(b *testing.B) {
		for i := 0; i < b.N; i++ {
			issuer, err := circuit.NewIdentity()
			if err != nil {
				b.Fatal(err)
			}
			for _, role := range []string{"a", "b"} {
				id, err := circuit.NewIdentity()
				if err != nil {
					b.Fatal(err)
				}
				pub, err := id.Public()
				if err != nil {
					b.Fatal(err)
				}
				if _, err := circuit.Mint(issuer, benchNumber(role), pub); err != nil {
					b.Fatal(err)
				}
				dk, err := nex.NewIdentity()
				if err != nil {
					b.Fatal(err)
				}
				if _, err := dk.Public(); err != nil {
					b.Fatal(err)
				}
			}
		}
	})

	b.Run("handset_connect", func(b *testing.B) {
		// Pre-generate identities, credentials, and directories so this stage
		// isolates handset.Connect + Dial/Answer + Close cleanly.
		b.StopTimer()
		issuer, err := circuit.NewIdentity()
		if err != nil {
			b.Fatal(err)
		}
		idA, _ := circuit.NewIdentity()
		pubA, _ := idA.Public()
		credA, _ := circuit.Mint(issuer, benchNumber("a"), pubA)
		idB, _ := circuit.NewIdentity()
		pubB, _ := idB.Public()
		credB, _ := circuit.Mint(issuer, benchNumber("b"), pubB)
		roots := map[string]string{"mother00": base64.StdEncoding.EncodeToString(credA.Mother)}
		dirs := make([]string, b.N)
		for i := range b.N {
			d, err := os.MkdirTemp("/tmp", "fari-hc-")
			if err != nil {
				b.Fatal(err)
			}
			dirs[i] = d
		}
		b.Cleanup(func() {
			for _, d := range dirs {
				os.RemoveAll(d)
			}
		})
		b.StartTimer()

		for i := 0; i < b.N; i++ {
			ctx, cancel := context.WithTimeout(b.Context(), 10*time.Second)
			evA := make(chan handset.Event, 8)
			evB := make(chan handset.Event, 8)
			cfgA := handset.Config{
				Identity: idA, Credential: credA, Roots: roots,
				Local: &handset.LocalConfig{Dir: dirs[i], Peers: []string{benchNumber("b")}, Only: true},
			}
			cfgB := handset.Config{
				Identity: idB, Credential: credB, Roots: roots,
				Local: &handset.LocalConfig{Dir: dirs[i], Peers: []string{benchNumber("a")}, Only: true},
			}
			pA, err := handset.Connect(ctx, cfgA, "", "", "", func(e handset.Event) {
				select {
				case evA <- e:
				case <-ctx.Done():
				}
			})
			if err != nil {
				cancel()
				b.Fatal(err)
			}
			pB, err := handset.Connect(ctx, cfgB, "", "", "", func(e handset.Event) {
				select {
				case evB <- e:
				case <-ctx.Done():
				}
			})
			if err != nil {
				pA.Close()
				cancel()
				b.Fatal(err)
			}
			call, err := pA.Dial(ctx, benchNumber("b"))
			if err != nil {
				pB.Close()
				pA.Close()
				cancel()
				b.Fatal(err)
			}
			var got handset.Event
			select {
			case got = <-evB:
			case <-ctx.Done():
				b.Fatal(ctx.Err())
			}
			if got.Call != call || got.Type != "ring" {
				b.Fatalf("bad ring: %+v", got)
			}
			if err := pB.Act(ctx, call, "answer", ""); err != nil {
				b.Fatal(err)
			}
			select {
			case got = <-evA:
			case <-ctx.Done():
				b.Fatal(ctx.Err())
			}
			if got.Call != call || got.Type != "answer" {
				b.Fatalf("bad answer: %+v", got)
			}
			pB.Close()
			pA.Close()
			cancel()
		}
	})

	b.Run("signing", func(b *testing.B) {
		keyA, err := nex.NewIdentity()
		if err != nil {
			b.Fatal(err)
		}
		pubA, err := keyA.Public()
		if err != nil {
			b.Fatal(err)
		}
		keyB, err := nex.NewIdentity()
		if err != nil {
			b.Fatal(err)
		}
		pubB, err := keyB.Public()
		if err != nil {
			b.Fatal(err)
		}
		authors := map[string]string{"a": pubA.ID(), "b": pubB.ID()}
		callID := nex.Hash("bench-call")

		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			binding := sha256.Sum256([]byte("fari/actor/1\x00" + scaleDigest + "\x00a0\x00a1\x00t0"))
			ledger := nex.Hash([]string{"fari/stream/v0", callID, hex.EncodeToString(binding[:]), pubA.ID(), pubB.ID()})
			gA, err := decision.New(ledger, []nex.Public{pubA, pubB})
			if err != nil {
				b.Fatal(err)
			}
			gB, err := decision.New(ledger, []nex.Public{pubA, pubB})
			if err != nil {
				b.Fatal(err)
			}
			last := ""
			step := func(from, kind, replyTo string, seq int, signer nex.Identity, sG, rG *decision.Graph) string {
				var salt [16]byte
				rand.Read(salt[:])
				t := benchTurn{From: from, Kind: kind, ReplyTo: replyTo, Salt: hex.EncodeToString(salt[:]), Tokens: scaleTokens}
				rec := decision.Record{
					Ledger: ledger,
					Author: authors[from],
					Scope:  nex.Hash([]string{"fari/stream/v0", from}),
					Content: nex.Hash(struct {
						Seq  int
						Turn benchTurn
					}{seq, t}),
					Previous: sG.Head(authors[from]),
				}
				if last != "" && rec.Previous != last {
					rec.Parents = []string{last}
				}
				n, err := decision.Sign(signer, rec)
				if err != nil {
					b.Fatal(err)
				}
				if err := sG.Merge([]decision.Node{n}); err != nil {
					b.Fatal(err)
				}
				wire, err := json.Marshal(benchEnvelope{t, seq, n.Signature})
				if err != nil {
					b.Fatal(err)
				}
				var env benchEnvelope
				d := json.NewDecoder(bytes.NewReader(wire))
				d.DisallowUnknownFields()
				if err := d.Decode(&env); err != nil {
					b.Fatal(err)
				}
				canon, _ := json.Marshal(env)
				if !bytes.Equal(wire, canon) {
					b.Fatal("noncanonical")
				}
				recR := decision.Record{
					Ledger: ledger,
					Author: authors[from],
					Scope:  nex.Hash([]string{"fari/stream/v0", from}),
					Content: nex.Hash(struct {
						Seq  int
						Turn benchTurn
					}{seq, env.benchTurn}),
					Previous: rG.Head(authors[from]),
				}
				if last != "" && recR.Previous != last {
					recR.Parents = []string{last}
				}
				if err := rG.Merge([]decision.Node{{Record: recR, Signature: env.Signature}}); err != nil {
					b.Fatal(err)
				}
				return n.ID()
			}
			reqID := step("a", "say", "", 1, keyA, gA, gB)
			last = reqID
			_ = step("b", "echo", reqID, 2, keyB, gB, gA)
		}
	})

	b.Run("transfer", func(b *testing.B) {
		dir, err := os.MkdirTemp("/tmp", "fari-xfer-")
		if err != nil {
			b.Fatal(err)
		}
		defer os.RemoveAll(dir)
		ctx, cancel := context.WithTimeout(b.Context(), 5*time.Minute)
		defer cancel()
		issuer, err := circuit.NewIdentity()
		if err != nil {
			b.Fatal(err)
		}
		pA, err := benchConnectPeer(ctx, dir, issuer, "a", "b")
		if err != nil {
			b.Fatal(err)
		}
		defer pA.phone.Close()
		pB, err := benchConnectPeer(ctx, dir, issuer, "b", "a")
		if err != nil {
			b.Fatal(err)
		}
		defer pB.phone.Close()
		call, err := pA.phone.Dial(ctx, benchNumber("b"))
		if err != nil {
			b.Fatal(err)
		}
		if _, err := benchReceive(ctx, pB, call, "ring", "a"); err != nil {
			b.Fatal(err)
		}
		if err := pB.phone.Act(ctx, call, "answer", ""); err != nil {
			b.Fatal(err)
		}
		if _, err := benchReceive(ctx, pA, call, "answer", "b"); err != nil {
			b.Fatal(err)
		}
		payloadReq := strings.Repeat("r", 340)
		payloadResp := strings.Repeat("e", 410)

		b.ResetTimer()
		for i := 0; i < b.N; i++ {
			if err := pA.phone.Act(ctx, call, "say", payloadReq); err != nil {
				b.Fatal(err)
			}
			ev1, err := benchReceive(ctx, pB, call, "say", "a")
			if err != nil {
				b.Fatal(err)
			}
			ev1.Packet.Body = make([]byte, len(payloadReq)+28)
			if _, err := json.Marshal(ev1.Packet); err != nil {
				b.Fatal(err)
			}
			if err := pB.phone.Act(ctx, call, "say", payloadResp); err != nil {
				b.Fatal(err)
			}
			ev2, err := benchReceive(ctx, pA, call, "say", "b")
			if err != nil {
				b.Fatal(err)
			}
			ev2.Packet.Body = make([]byte, len(payloadResp)+28)
			if _, err := json.Marshal(ev2.Packet); err != nil {
				b.Fatal(err)
			}
		}
		b.StopTimer()
	})

	b.Run("full_pair_ticket", func(b *testing.B) {
		ctx, cancel := context.WithTimeout(b.Context(), 5*time.Minute)
		defer cancel()
		for i := 0; i < b.N; i++ {
			binding := sha256.Sum256([]byte(fmt.Sprintf("fari/actor/1\x00%s\x00a0\x00a1\x00t%d", scaleDigest, i)))
			err := link.WithPairContext(ctx, hex.EncodeToString(binding[:]), func(pair *link.Pair) error {
				rec, err := pair.Send("a", "say", scaleTokens, "")
				if err != nil {
					return err
				}
				reply, err := scaleEchoHandler(ctx, Message{From: "a0", To: "a1", Ticket: "t", Receipt: rec})
				if err != nil {
					return err
				}
				if _, err := pair.Send("b", reply.Kind, reply.Tokens, rec.ID); err != nil {
					return err
				}
				return nil
			})
			if err != nil && !errors.Is(err, context.Canceled) {
				b.Fatal(err)
			}
		}
	})
}

func runScalePoolRoundV1(ctx context.Context, poolSize, runID int) (link.PairPoolStats, error) {
	if poolSize < 1 || poolSize+1 > limits.V1.Actors {
		return link.PairPoolStats{}, fmt.Errorf("pool size %d out of v1 bounds [1, %d]", poolSize, limits.V1.Actors-1)
	}
	m, err := NewMeshV1(ctx, scaleDigest)
	if err != nil {
		return link.PairPoolStats{}, err
	}
	defer m.Close()

	if err := m.Spawn("conductor", scaleEchoHandler); err != nil {
		return link.PairPoolStats{}, err
	}
	if err := m.SpawnPool("choir", poolSize, scaleEchoHandler); err != nil {
		return link.PairPoolStats{}, err
	}
	gf, err := m.SendGroup("conductor", "choir", fmt.Sprintf("r%d", runID), "say", scaleTokens)
	if err != nil {
		return link.PairPoolStats{}, err
	}
	out, err := gf.AwaitAll(ctx, 0)
	if err != nil {
		return m.SessionStats(), err
	}
	if out.Replied != poolSize || len(out.Results) != poolSize {
		return m.SessionStats(), fmt.Errorf("expected %d verified replies, got %d", poolSize, out.Replied)
	}
	seenIDs := make(map[string]struct{}, poolSize)
	for i, r := range out.Results {
		if r.From != "conductor" || r.To != fmt.Sprintf("choir[%d]", i) || r.Ticket != fmt.Sprintf("r%d[%d]", runID, i) ||
			r.Request.Seq != 1 || r.Response.Seq != 2 || r.Response.ReplyTo != r.Request.ID ||
			len(r.Request.ID) != 64 || len(r.Response.ID) != 64 || len(r.Response.Root) != 64 ||
			r.Request.Root == r.Response.Root || !slices.Equal(r.Response.Tokens, scaleTokens) {
			return m.SessionStats(), fmt.Errorf("unverified reply at index %d: %+v", i, r)
		}
		if _, dup := seenIDs[r.Response.ID]; dup {
			return m.SessionStats(), fmt.Errorf("duplicate response ID at index %d", i)
		}
		seenIDs[r.Response.ID] = struct{}{}
	}
	st := m.SessionStats()
	m.Close()
	return st, nil
}

func measurePoolResourcesV1(b *testing.B, poolSize int) (peakTotalFDs, peakDeltaFDs, peakTmpDirs int, st link.PairPoolStats) {
	b.Helper()
	baseFDs := countOpenFDs()
	baseTmp := countFariTmpDirs()
	var maxFDs atomic.Int64
	var maxTmp atomic.Int64
	maxFDs.Store(int64(baseFDs))
	maxTmp.Store(int64(baseTmp))

	stop := make(chan struct{})
	var wg sync.WaitGroup
	wg.Go(func() {
		ticker := time.NewTicker(1 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-stop:
				return
			case <-ticker.C:
				if cur := int64(countOpenFDs()); cur > maxFDs.Load() {
					maxFDs.Store(cur)
				}
				if cur := int64(countFariTmpDirs()); cur > maxTmp.Load() {
					maxTmp.Store(cur)
				}
			}
		}
	})

	ctx, cancel := context.WithTimeout(b.Context(), 5*time.Minute)
	var err error
	st, err = runScalePoolRoundV1(ctx, poolSize, 999999)
	cancel()
	close(stop)
	wg.Wait()
	if err != nil {
		b.Fatalf("v1 resource probe (pool=%d) failed: %v", poolSize, err)
	}
	peakTotalFDs = int(maxFDs.Load())
	if baseFDs >= 0 && peakTotalFDs >= baseFDs {
		peakDeltaFDs = peakTotalFDs - baseFDs
	}
	tmpNow := int(maxTmp.Load())
	if baseTmp >= 0 && tmpNow >= baseTmp {
		peakTmpDirs = tmpNow - baseTmp
	} else {
		peakTmpDirs = tmpNow
	}
	return peakTotalFDs, peakDeltaFDs, peakTmpDirs, st
}

// BenchmarkActorScaleV1 measures end-to-end v1 pooled actor rounds (NewMeshV1
// -> Spawn conductor + SpawnPool -> SendGroup -> AwaitAll -> Close) with every
// reply verified over shared Comlink handset sessions at 64, 1,024, 10,000
// (plus conductor = 10,001), and 16,384 total actors.
func BenchmarkActorScaleV1(b *testing.B) {
	cases := []struct {
		name     string
		poolSize int
	}{
		{"actors=64/pool=63", 63},
		{"actors=1024/pool=1023", 1023},
		{"actors=10001/pool=10000", 10000},
		{"actors=16384/pool=16383", limits.V1.Actors - 1},
	}
	for _, tc := range cases {
		b.Run(tc.name, func(b *testing.B) {
			b.ResetTimer()
			var lastStats link.PairPoolStats
			for i := 0; i < b.N; i++ {
				ctx, cancel := context.WithTimeout(b.Context(), 5*time.Minute)
				st, err := runScalePoolRoundV1(ctx, tc.poolSize, i)
				cancel()
				if err != nil {
					b.Fatalf("v1 pool round failed: %v", err)
				}
				lastStats = st
			}
			b.StopTimer()

			elapsed := b.Elapsed()
			totalTickets := float64(b.N * tc.poolSize)
			b.ReportMetric(float64(elapsed.Nanoseconds())/totalTickets, "ns/ticket")
			b.ReportMetric(float64(elapsed.Nanoseconds())/1e6/totalTickets, "ms/ticket")
			b.ReportMetric(elapsed.Seconds()/float64(b.N), "s/round")
			b.ReportMetric(float64(lastStats.Dialed), "lanes-dialed")
			b.ReportMetric(float64(lastStats.Reused), "lanes-reused")

			peakFDs, deltaFDs, peakTmp, _ := measurePoolResourcesV1(b, tc.poolSize)
			b.ReportMetric(float64(peakFDs), "peak-fds")
			b.ReportMetric(float64(deltaFDs), "delta-fds")
			b.ReportMetric(float64(peakTmp), "peak-tmpdirs")
		})
	}
}
