package ui

import (
	"sort"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

// StreamEvent represents one typed message delivered by a host-supplied SSE or
// WebSocket stream channel.
type StreamEvent struct {
	Seq           uint64 `json:"seq"`
	Epoch         uint64 `json:"epoch"`
	EventID       string `json:"event_id"`
	Kind          string `json:"kind"`
	JobID         string `json:"job_id,omitempty"`
	Provisional   bool   `json:"provisional,omitempty"`
	SupersedesSeq uint64 `json:"supersedes_seq,omitempty"`
	TimestampMS   int64  `json:"timestamp_ms,omitempty"`
	Payload       Value  `json:"payload"`
}

// StreamRejection records why an incoming event was not committed.
type StreamRejection struct {
	Seq    uint64 `json:"seq"`
	Epoch  uint64 `json:"epoch"`
	Reason string `json:"reason"` // cancelled, queue_full, duplicate, stale_epoch, reorder_full, invalid_seq
}

// StreamStats captures observable bounded-memory and ordering metrics for a stream.
type StreamStats struct {
	Name              string `json:"name"`
	Transport         string `json:"transport"`
	Channel           string `json:"channel"`
	Connected         bool   `json:"connected"`
	Cancelled         bool   `json:"cancelled"`
	Epoch             uint64 `json:"epoch"`
	LastCommittedSeq  uint64 `json:"last_committed_seq"`
	QueueLimit        uint64 `json:"queue_limit"`
	IngressLen        int    `json:"ingress_len"`
	ReorderLen        int    `json:"reorder_len"`
	CommittedCount    uint64 `json:"committed_count"`
	DuplicatesIgnored uint64 `json:"duplicates_ignored"`
	StaleEpochIgnored uint64 `json:"stale_epoch_ignored"`
	DroppedCount      uint64 `json:"dropped_count"`
	ReconnectCount    uint64 `json:"reconnect_count"`
}

// StreamController implements the deterministic, bounded-queue host-supplied
// stream channel semantics shared by Go SSR and the generated JS runtime.
//
// Visibility & Recovery Invariant:
//   - Events enter a hard-bounded ingress queue (cap <= QueueLimit).
//   - Drain commits events in strict sequence order when SequenceOrdered is true,
//     holding future sequences in a bounded reorder buffer (cap <= QueueLimit).
//   - State visibility advances ONLY when an event passes Commit; disconnecting
//     before Commit discards buffered un-committed transport frames and allows
//     clean redelivery on reconnect; disconnecting after Commit preserves
//     LastCommittedSeq so redelivery of <= LastCommittedSeq is deduplicated
//     idempotently (zero duplicate state mutations).
type StreamController struct {
	spec              ir.UIStreamSpec
	connected         bool
	cancelled         bool
	epoch             uint64
	lastCommittedSeq  uint64
	ingress           []StreamEvent
	reorder           map[uint64]StreamEvent
	committedCount    uint64
	duplicatesIgnored uint64
	staleEpochIgnored uint64
	droppedCount      uint64
	reconnectCount    uint64
	rejections        []StreamRejection
}

// NewStreamController constructs a bounded host-supplied stream controller.
func NewStreamController(spec ir.UIStreamSpec) (*StreamController, error) {
	if spec.QueueLimit == 0 {
		return nil, ir.NewDiag(ir.ErrBound, spec.Span, "UI stream %q requires positive QueueLimit", spec.Name)
	}
	if spec.Transport != ir.StreamSSE && spec.Transport != ir.StreamWS {
		return nil, ir.NewDiag(ir.ErrProtocol, spec.Span, "UI stream %q invalid transport %q", spec.Name, spec.Transport)
	}
	return &StreamController{
		spec:      spec,
		connected: true,
		epoch:     1,
		ingress:   make([]StreamEvent, 0, min(int(spec.QueueLimit), 64)),
		reorder:   make(map[uint64]StreamEvent),
	}, nil
}

// Enqueue pushes an event from the host channel into the bounded ingress queue.
// Returns (true, "") on acceptance or (false, reason) on deterministic rejection.
func (sc *StreamController) Enqueue(ev StreamEvent) (bool, string) {
	if sc.cancelled {
		sc.recordRejection(ev.Seq, ev.Epoch, "cancelled")
		return false, "cancelled"
	}
	if !sc.connected {
		sc.recordRejection(ev.Seq, ev.Epoch, "disconnected")
		return false, "disconnected"
	}
	if sc.spec.SequenceOrdered && ev.Seq == 0 {
		sc.recordRejection(ev.Seq, ev.Epoch, "invalid_seq")
		return false, "invalid_seq"
	}
	if ev.Epoch > 0 && ev.Epoch < sc.epoch {
		sc.staleEpochIgnored++
		sc.recordRejection(ev.Seq, ev.Epoch, "stale_epoch")
		return false, "stale_epoch"
	}
	if uint64(len(sc.ingress)) >= sc.spec.QueueLimit {
		sc.droppedCount++
		sc.recordRejection(ev.Seq, ev.Epoch, "queue_full")
		return false, "queue_full"
	}
	sc.ingress = append(sc.ingress, ev)
	return true, ""
}

// Drain processes all currently queued ingress events up to QueueLimit, committing
// ready events in order via commitFn and buffering out-of-order future events
// within the bounded reorder buffer.
func (sc *StreamController) Drain(commitFn func(StreamEvent) error) ([]StreamEvent, error) {
	if sc.cancelled {
		sc.ingress = sc.ingress[:0]
		clear(sc.reorder)
		return nil, nil
	}
	var committed []StreamEvent
	queue := append([]StreamEvent(nil), sc.ingress...)
	sc.ingress = sc.ingress[:0]

	flushReady := func() error {
		for !sc.cancelled {
			nextSeq := sc.lastCommittedSeq + 1
			buffered, ok := sc.reorder[nextSeq]
			if !ok {
				break
			}
			if buffered.Epoch > 0 && buffered.Epoch < sc.epoch {
				delete(sc.reorder, nextSeq)
				sc.staleEpochIgnored++
				sc.recordRejection(buffered.Seq, buffered.Epoch, "stale_epoch")
				continue
			}
			if commitFn != nil {
				if err := commitFn(buffered); err != nil {
					return err
				}
			}
			delete(sc.reorder, nextSeq)
			sc.lastCommittedSeq = buffered.Seq
			sc.committedCount++
			committed = append(committed, buffered)
		}
		return nil
	}
	if sc.spec.SequenceOrdered {
		if err := flushReady(); err != nil {
			return committed, err
		}
	}

	for _, ev := range queue {
		if sc.cancelled {
			break
		}
		if ev.Epoch > 0 && ev.Epoch < sc.epoch {
			sc.staleEpochIgnored++
			sc.recordRejection(ev.Seq, ev.Epoch, "stale_epoch")
			continue
		}
		if !sc.spec.SequenceOrdered {
			if commitFn != nil {
				if err := commitFn(ev); err != nil {
					return committed, err
				}
			}
			sc.lastCommittedSeq = max(sc.lastCommittedSeq, ev.Seq)
			sc.committedCount++
			committed = append(committed, ev)
			continue
		}

		// Sequence-ordered channel.
		if ev.Seq <= sc.lastCommittedSeq {
			sc.duplicatesIgnored++
			sc.recordRejection(ev.Seq, ev.Epoch, "duplicate")
			continue
		}
		expected := sc.lastCommittedSeq + 1
		if ev.Seq == expected {
			if commitFn != nil {
				if err := commitFn(ev); err != nil {
					return committed, err
				}
			}
			delete(sc.reorder, ev.Seq)
			sc.lastCommittedSeq = ev.Seq
			sc.committedCount++
			committed = append(committed, ev)

			// Flush contiguous buffered future sequences.
			if err := flushReady(); err != nil {
				return committed, err
			}
			continue
		}

		// Future out-of-order event: hold in bounded reorder buffer.
		if _, exists := sc.reorder[ev.Seq]; exists {
			sc.duplicatesIgnored++
			sc.recordRejection(ev.Seq, ev.Epoch, "duplicate")
			continue
		}
		if uint64(len(sc.reorder)) >= sc.spec.QueueLimit {
			sc.droppedCount++
			sc.recordRejection(ev.Seq, ev.Epoch, "reorder_full")
			continue
		}
		sc.reorder[ev.Seq] = ev
	}
	return committed, nil
}

// Disconnect simulates a transport interruption. Any uncommitted ingress or
// out-of-order buffered frames are dropped cleanly while LastCommittedSeq stays
// pinned at the last visible committed point.
func (sc *StreamController) Disconnect() {
	sc.connected = false
	sc.ingress = sc.ingress[:0]
	clear(sc.reorder)
}

// Reconnect re-establishes the host stream channel on a strictly higher epoch
// and returns the exact resume cursor (LastCommittedSeq + 1).
func (sc *StreamController) Reconnect(newEpoch uint64) uint64 {
	if sc.cancelled {
		return sc.lastCommittedSeq + 1
	}
	if newEpoch <= sc.epoch {
		newEpoch = sc.epoch + 1
	}
	sc.epoch = newEpoch
	sc.connected = true
	sc.reconnectCount++
	sc.ingress = sc.ingress[:0]
	clear(sc.reorder)
	return sc.lastCommittedSeq + 1
}

// Cancel permanently stops the stream channel and clears all buffered state so
// cancelled subscriptions release memory immediately and ignore late deliveries.
func (sc *StreamController) Cancel() {
	sc.cancelled = true
	sc.connected = false
	sc.ingress = sc.ingress[:0]
	clear(sc.reorder)
}

// PendingReorderSeqs returns the sorted sequence numbers currently buffered out-of-order.
func (sc *StreamController) PendingReorderSeqs() []uint64 {
	if len(sc.reorder) == 0 {
		return nil
	}
	out := make([]uint64, 0, len(sc.reorder))
	for k := range sc.reorder {
		out = append(out, k)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// Stats returns a snapshot of stream ordering and bounded-memory metrics.
func (sc *StreamController) Stats() StreamStats {
	return StreamStats{
		Name:              sc.spec.Name,
		Transport:         string(sc.spec.Transport),
		Channel:           sc.spec.Channel,
		Connected:         sc.connected,
		Cancelled:         sc.cancelled,
		Epoch:             sc.epoch,
		LastCommittedSeq:  sc.lastCommittedSeq,
		QueueLimit:        sc.spec.QueueLimit,
		IngressLen:        len(sc.ingress),
		ReorderLen:        len(sc.reorder),
		CommittedCount:    sc.committedCount,
		DuplicatesIgnored: sc.duplicatesIgnored,
		StaleEpochIgnored: sc.staleEpochIgnored,
		DroppedCount:      sc.droppedCount,
		ReconnectCount:    sc.reconnectCount,
	}
}

func (sc *StreamController) recordRejection(seq, epoch uint64, reason string) {
	// Bounded ring of last 64 rejections so diagnostics never leak memory.
	if len(sc.rejections) >= 64 {
		copy(sc.rejections, sc.rejections[1:])
		sc.rejections[len(sc.rejections)-1] = StreamRejection{Seq: seq, Epoch: epoch, Reason: reason}
		return
	}
	sc.rejections = append(sc.rejections, StreamRejection{Seq: seq, Epoch: epoch, Reason: reason})
}
