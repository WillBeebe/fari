package sessions

import (
	"fmt"
	"maps"
	"math"
	"slices"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/limits"
)

// CheckActorMesh enforces the v1 (or profile) actor mesh admission algebra (Chapter 05):
//   - Actors <= lim.Actors (16,384 in v1)
//   - Worker slots <= lim.Actors (16,384 in v1), counting each shared pool's threads once
//     plus each unpooled deployment's count * threads
//   - Per-member threads <= shared pool threads
//   - Cumulative admitted tickets <= lim.Tickets (65,536 in v1)
//   - Simultaneously outstanding tickets per recipient <= lim.MailboxDepth (512 in v1),
//     including individual and group sends
func (c *Checker) CheckActorMesh(req spec.ActorMeshReq, prof spec.Profile) (spec.ActorMeshAdmission, *spec.Diag) {
	lim := prof.Wire
	if lim.Actors <= 0 {
		lim = limits.V1
	}
	maxActors := uint64(lim.Actors)
	maxWorkers := uint64(lim.Actors)
	maxTickets := uint64(lim.Tickets)
	maxMailbox := uint64(lim.MailboxDepth)

	var adm spec.ActorMeshAdmission

	// 1. Count shared pool capacities once each (sorted for deterministic diagnostics).
	for _, poolName := range slices.Sorted(maps.Keys(req.Pools)) {
		capThreads := req.Pools[poolName]
		if capThreads == 0 {
			return adm, spec.NewDiag(spec.ErrBudget, req.Span,
				"shared worker pool %q must have positive thread capacity", poolName)
		}
		if capThreads > math.MaxUint64-adm.Workers || adm.Workers+capThreads > maxWorkers {
			return adm, spec.NewDiag(spec.ErrBudget, req.Span,
				"worker slot total exceeds mesh limit %d", maxWorkers).
				WithConstraint(fmt.Sprintf("workers <= %d", maxWorkers))
		}
		adm.Workers += capThreads
	}

	// 2. Count deployed actors and unpooled worker slots.
	for _, dep := range req.Deployments {
		if dep.Count > math.MaxUint64-adm.Actors {
			return adm, spec.NewDiag(spec.ErrBudget, req.Span,
				"actor count overflows uint64 (exceeds mesh limit %d)", maxActors).
				WithConstraint(fmt.Sprintf("actors <= %d", maxActors))
		}
		if adm.Actors+dep.Count > maxActors {
			return adm, spec.NewDiag(spec.ErrBudget, req.Span,
				"actor count %d exceeds mesh limit %d", adm.Actors+dep.Count, maxActors).
				WithConstraint(fmt.Sprintf("actors <= %d", maxActors))
		}
		adm.Actors += dep.Count

		if dep.Pool != "" {
			poolCap, ok := req.Pools[dep.Pool]
			if !ok {
				return adm, spec.NewDiag(spec.ErrProtocol, req.Span,
					"actor deployment %q references unknown shared pool %q", dep.Name, dep.Pool)
			}
			if dep.Threads > poolCap {
				return adm, spec.NewDiag(spec.ErrBudget, req.Span,
					"actor deployment %q requests %d threads per member, exceeding shared pool %q capacity %d",
					dep.Name, dep.Threads, dep.Pool, poolCap).
					WithConstraint(fmt.Sprintf("member_threads <= %d", poolCap))
			}
			continue
		}

		// Unpooled deployment: count * threads (default 1 thread if 0).
		threads := dep.Threads
		if threads == 0 {
			threads = 1
		}
		if dep.Count > 0 && threads > math.MaxUint64/dep.Count {
			return adm, spec.NewDiag(spec.ErrBudget, req.Span,
				"unpooled worker slot product overflows for deployment %q", dep.Name)
		}
		needed := dep.Count * threads
		if needed > math.MaxUint64-adm.Workers {
			return adm, spec.NewDiag(spec.ErrBudget, req.Span,
				"worker slot count overflows uint64 (exceeds mesh limit %d)", maxWorkers).
				WithConstraint(fmt.Sprintf("workers <= %d", maxWorkers))
		}
		if adm.Workers+needed > maxWorkers {
			return adm, spec.NewDiag(spec.ErrBudget, req.Span,
				"worker slot count %d exceeds mesh limit %d", adm.Workers+needed, maxWorkers).
				WithConstraint(fmt.Sprintf("workers <= %d", maxWorkers))
		}
		adm.Workers += needed
	}

	// 3. Check pending per-recipient mailboxes (sorted for deterministic diagnostics)
	//    and atomic reservation of sends.
	pending := make(map[string]uint64, len(req.PendingPerRecv))
	maps.Copy(pending, req.PendingPerRecv)
	for _, recv := range slices.Sorted(maps.Keys(pending)) {
		cur := pending[recv]
		if cur > adm.MaxOutstanding {
			adm.MaxOutstanding = cur
		}
		if cur > maxMailbox {
			return adm, spec.NewDiag(spec.ErrBudget, req.Span,
				"recipient %q already has %d outstanding tickets, exceeding limit %d",
				recv, cur, maxMailbox).
				WithConstraint(fmt.Sprintf("outstanding <= %d", maxMailbox))
		}
	}

	for _, send := range req.Sends {
		n := uint64(len(send.Recipients))
		if n > math.MaxUint64-adm.NewTickets {
			return adm, spec.NewDiag(spec.ErrBudget, req.Span, "ticket count overflow")
		}
		adm.NewTickets += n
		for _, recv := range send.Recipients {
			next := pending[recv] + 1
			pending[recv] = next
			if next > adm.MaxOutstanding {
				adm.MaxOutstanding = next
			}
			if next > maxMailbox {
				return adm, spec.NewDiag(spec.ErrBudget, req.Span,
					"recipient %q outstanding tickets (%d) exceeds mailbox limit %d",
					recv, next, maxMailbox).
					WithConstraint(fmt.Sprintf("outstanding <= %d", maxMailbox))
			}
		}
	}

	if adm.NewTickets > math.MaxUint64-req.CumulativeSent {
		return adm, spec.NewDiag(spec.ErrBudget, req.Span, "cumulative ticket count overflow")
	}
	adm.TotalTickets = req.CumulativeSent + adm.NewTickets
	if adm.TotalTickets > maxTickets {
		return adm, spec.NewDiag(spec.ErrBudget, req.Span,
			"cumulative admitted tickets (%d) exceeds mesh limit %d", adm.TotalTickets, maxTickets).
			WithConstraint(fmt.Sprintf("tickets <= %d", maxTickets))
	}

	return adm, nil
}

// HandlerContext enforces actor handler and role restrictions (Chapter 05, T05-20, T05-21):
//   - Single reply per successful arm with an allowed act
//   - Handlers cannot send or await other actors, even through callbacks (F4-ROLE)
//   - `previous` is only available in serial roles, never in threaded roles (F4-ROLE)
type HandlerContext struct {
	Role             string
	Mode             string // "serial" or "threaded"
	InHandler        bool
	Replied          bool
	ReplyAct         string
	ReplySpan        spec.Span
	AllowedReplyActs map[string]bool
}

// NewHandlerContext creates a HandlerContext for one actor handler arm.
func NewHandlerContext(role, mode string, allowedActs ...string) *HandlerContext {
	allowed := make(map[string]bool, len(allowedActs))
	for _, a := range allowedActs {
		allowed[a] = true
	}
	return &HandlerContext{
		Role:             role,
		Mode:             mode,
		InHandler:        true,
		AllowedReplyActs: allowed,
	}
}

// Clone forks the HandlerContext for checking alternate handler arms.
func (h *HandlerContext) Clone() *HandlerContext {
	return &HandlerContext{
		Role:             h.Role,
		Mode:             h.Mode,
		InHandler:        h.InHandler,
		Replied:          h.Replied,
		ReplyAct:         h.ReplyAct,
		ReplySpan:        h.ReplySpan,
		AllowedReplyActs: maps.Clone(h.AllowedReplyActs),
	}
}

// CheckReadPrevious enforces that reading `previous` (directly or through a helper)
// requires serial mode (T05-20 -> F4-ROLE).
func (h *HandlerContext) CheckReadPrevious(span spec.Span) *spec.Diag {
	if h.Mode != "serial" {
		return spec.NewDiag(spec.ErrRole, span,
			"reading previous in role %q requires serial mode, but role is %q", h.Role, h.Mode)
	}
	return nil
}

// CheckSendOrAwait forbids actor handlers from sending to or awaiting other actors,
// including indirectly through callbacks (T05-21 -> F4-ROLE).
func (h *HandlerContext) CheckSendOrAwait(op string, viaCallback bool, span spec.Span) *spec.Diag {
	if h.InHandler {
		if viaCallback {
			return spec.NewDiag(spec.ErrRole, span,
				"actor handler in role %q cannot %s another actor through a callback", h.Role, op)
		}
		return spec.NewDiag(spec.ErrRole, span,
			"actor handler in role %q cannot %s another actor", h.Role, op)
	}
	return nil
}

// RecordReply records the single reply obligation for this handler arm.
func (h *HandlerContext) RecordReply(act string, span spec.Span) *spec.Diag {
	if h.Replied {
		d := spec.NewDiag(spec.ErrUse, span,
			"handler arm in role %q has already replied (via %s)", h.Role, h.ReplyAct)
		if !h.ReplySpan.IsZero() {
			d.WithRelated(h.ReplySpan, "reply obligation was already fulfilled here")
		}
		return d
	}
	if len(h.AllowedReplyActs) > 0 && !h.AllowedReplyActs[act] {
		return spec.NewDiag(spec.ErrProtocol, span,
			"act %q is not an allowed reply act for role %q", act, h.Role)
	}
	h.Replied = true
	h.ReplyAct = act
	h.ReplySpan = span
	return nil
}

// CheckComplete verifies the handler arm fulfilled its single reply obligation.
func (h *HandlerContext) CheckComplete(span spec.Span) *spec.Diag {
	if !h.Replied {
		return spec.NewDiag(spec.ErrUse, span,
			"handler arm in role %q finished without fulfilling its reply obligation", h.Role)
	}
	return nil
}

// CheckReplyReuse verifies that only the initiating sender can reuse a reply
// as its own actor reply value.
func CheckReplyReuse(currentActor, replyInitiator string, span spec.Span) *spec.Diag {
	if currentActor != replyInitiator {
		return spec.NewDiag(spec.ErrRole, span,
			"actor %q cannot reuse reply initiated by %q", currentActor, replyInitiator)
	}
	return nil
}

// TicketState tracks a linear Ticket<M, I, From, To, A> obligation (T05-19).
type TicketState struct {
	Mesh        spec.ScopeID
	ID          string
	From        string
	To          string
	Generation  uint64
	Settled     bool
	TimedOut    bool
	SettledSpan spec.Span
}

// NewTicketState creates a fresh unsettled linear TicketState.
func NewTicketState(mesh spec.ScopeID, id, from, to string) *TicketState {
	return &TicketState{
		Mesh:       mesh,
		ID:         id,
		From:       from,
		To:         to,
		Generation: 1,
	}
}

// Await consumes the linear ticket. Reusing a settled or timed-out ticket fails with F4-USE (T05-19).
func (t *TicketState) Await(span spec.Span) *spec.Diag {
	if t == nil {
		return spec.NewDiag(spec.ErrUse, span, "nil ticket")
	}
	if t.Settled {
		reason := "already settled"
		if t.TimedOut {
			reason = "already settled by timeout"
		}
		d := spec.NewDiag(spec.ErrUse, span, "cannot await ticket %q: %s", t.ID, reason).
			WithOrigin(t.ID)
		if !t.SettledSpan.IsZero() {
			d.WithRelated(t.SettledSpan, "ticket was consumed here")
		}
		return d
	}
	t.Settled = true
	t.SettledSpan = span
	return nil
}

// Timeout settles the linear ticket due to deadline expiry; subsequent awaits fail with F4-USE (T05-19).
func (t *TicketState) Timeout(span spec.Span) *spec.Diag {
	if t == nil {
		return spec.NewDiag(spec.ErrUse, span, "nil ticket")
	}
	if t.Settled {
		return spec.NewDiag(spec.ErrUse, span, "ticket %q has already been settled", t.ID).
			WithOrigin(t.ID)
	}
	t.Settled = true
	t.TimedOut = true
	t.Generation++
	t.SettledSpan = span
	return nil
}

// CheckScopeExit verifies a branch-local ticket has been settled before leaving scope.
func (t *TicketState) CheckScopeExit(span spec.Span) *spec.Diag {
	if t != nil && !t.Settled {
		return spec.NewDiag(spec.ErrUse, span,
			"unsettled linear ticket %q cannot leave scope", t.ID).
			WithOrigin(t.ID)
	}
	return nil
}
