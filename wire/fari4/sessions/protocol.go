package sessions

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/WillBeebe/fari/wire/fari4/spec"
	"github.com/WillBeebe/fari/wire/limits"
)

var validActs = map[string]bool{
	"say":     true,
	"teach":   true,
	"refer":   true,
	"echo":    true,
	"which":   true,
	"clarify": true,
	"part":    true,
	"end":     true,
	"cancel":  true,
}

// LocalAction is one projected local endpoint transition for a role.
type LocalAction struct {
	Dir      string // "send", "recv", or "deadline"
	Act      string
	Payload  spec.Type
	CodecID  string
	RefLabel string
	To       string
	Span     spec.Span
}

// LocalView is the per-role projection of a two-peer application protocol.
type LocalView struct {
	Protocol  string
	Role      string
	InitState string
	States    map[string][]LocalAction
	Terminals map[string]bool
}

// ProjectProtocol projects a two-peer protocol onto one role's local session view.
func ProjectProtocol(proto spec.ProtocolDefIR, role string) LocalView {
	lv := LocalView{
		Protocol:  proto.ID.String(),
		Role:      role,
		States:    make(map[string][]LocalAction),
		Terminals: make(map[string]bool, len(proto.Terminals)),
	}
	if len(proto.Transitions) > 0 {
		lv.InitState = proto.Transitions[0].From
	}
	for _, t := range proto.Terminals {
		lv.Terminals[t] = true
	}
	for _, tr := range proto.Transitions {
		if tr.Deadline {
			lv.States[tr.From] = append(lv.States[tr.From], LocalAction{
				Dir:  "deadline",
				To:   tr.To,
				Span: tr.Span,
			})
			continue
		}
		dir := ""
		if tr.Sender == role {
			dir = "send"
		} else if tr.Receiver == role {
			dir = "recv"
		} else {
			continue
		}
		lv.States[tr.From] = append(lv.States[tr.From], LocalAction{
			Dir:      dir,
			Act:      tr.Act,
			Payload:  tr.Payload,
			CodecID:  tr.CodecID,
			RefLabel: tr.RefLabel,
			To:       tr.To,
			Span:     tr.Span,
		})
	}
	return lv
}

// CheckDuality verifies that two local session views are exact duals of each other:
// every send in a matches a receive in b with identical act, payload, codec, and target state,
// and vice versa, with matching initial, deadline, and terminal states.
func CheckDuality(a, b LocalView, span spec.Span) *spec.Diag {
	if a.InitState != b.InitState {
		return spec.NewDiag(spec.ErrProtocol, span,
			"protocol duality mismatch: initial states %q vs %q", a.InitState, b.InitState)
	}
	if len(a.Terminals) != len(b.Terminals) {
		return spec.NewDiag(spec.ErrProtocol, span,
			"protocol duality mismatch: terminal state counts differ (%d vs %d)", len(a.Terminals), len(b.Terminals))
	}
	for _, t := range slices.Sorted(maps.Keys(a.Terminals)) {
		if !b.Terminals[t] {
			return spec.NewDiag(spec.ErrProtocol, span,
				"protocol duality mismatch: terminal state %q missing in peer view", t)
		}
	}
	if len(a.States) != len(b.States) {
		return spec.NewDiag(spec.ErrProtocol, span,
			"protocol duality mismatch: active state counts differ (%d vs %d)", len(a.States), len(b.States))
	}
	for _, state := range slices.Sorted(maps.Keys(a.States)) {
		actsA := a.States[state]
		actsB, ok := b.States[state]
		if !ok || len(actsA) != len(actsB) {
			return spec.NewDiag(spec.ErrProtocol, span,
				"protocol duality mismatch at state %q: transition counts differ", state)
		}
		matched := make([]bool, len(actsB))
		for _, ea := range actsA {
			wantDir := ea.Dir
			switch ea.Dir {
			case "send":
				wantDir = "recv"
			case "recv":
				wantDir = "send"
			}
			found := false
			for j, eb := range actsB {
				if matched[j] {
					continue
				}
				if eb.Dir == wantDir && eb.Act == ea.Act && eb.CodecID == ea.CodecID &&
					eb.RefLabel == ea.RefLabel && eb.To == ea.To && spec.EqualType(ea.Payload, eb.Payload) {
					matched[j] = true
					found = true
					break
				}
			}
			if !found {
				return spec.NewDiag(spec.ErrProtocol, ea.Span,
					"protocol duality mismatch at state %q: no dual %s transition for %s %s -> %s",
					state, wantDir, ea.Dir, ea.Act, ea.To)
			}
		}
	}
	return nil
}

// CheckProtocol verifies a declared application protocol against the initial two-peer profile,
// single-chooser rule, terminal and deadline structure, disjoint on-wire discriminators via codecs,
// duality between roles, and the product with the base 9-act StreamState machine.
func (c *Checker) CheckProtocol(proto spec.ProtocolDefIR, codecs spec.CodecRegistry, prof spec.Profile) []*spec.Diag {
	var diags spec.DiagList

	// 1. Two-peer initial profile.
	if len(proto.Roles) != 2 {
		diags.Add(spec.NewDiag(spec.ErrProtocol, proto.Span,
			"initial profile requires exactly 2 protocol roles, got %d", len(proto.Roles)))
		return diags
	}
	if proto.Roles[0] == "" || proto.Roles[1] == "" || proto.Roles[0] == proto.Roles[1] {
		diags.Add(spec.NewDiag(spec.ErrProtocol, proto.Span,
			"protocol roles must be two distinct non-empty names, got %q and %q", proto.Roles[0], proto.Roles[1]))
		return diags
	}
	roleToPeer := map[string]string{
		proto.Roles[0]: "a",
		proto.Roles[1]: "b",
	}

	// 2. Transitions and terminal states.
	if len(proto.Transitions) == 0 {
		diags.Add(spec.NewDiag(spec.ErrProtocol, proto.Span, "protocol %q must declare at least one transition", proto.ID))
		return diags
	}
	if len(proto.Terminals) == 0 {
		diags.Add(spec.NewDiag(spec.ErrProtocol, proto.Span, "protocol %q must declare at least one terminal state", proto.ID))
		return diags
	}
	terminals := make(map[string]bool, len(proto.Terminals))
	for _, t := range proto.Terminals {
		if t == "" {
			diags.Add(spec.NewDiag(spec.ErrProtocol, proto.Span, "terminal state name must be non-empty"))
			continue
		}
		if terminals[t] {
			diags.Add(spec.NewDiag(spec.ErrProtocol, proto.Span, "duplicate terminal state %q", t))
		}
		terminals[t] = true
	}

	byFrom := make(map[string][]spec.ProtocolTransitionIR)
	for _, tr := range proto.Transitions {
		if tr.From == "" || tr.To == "" {
			diags.Add(spec.NewDiag(spec.ErrProtocol, tr.Span, "protocol transition must have non-empty From and To states"))
			continue
		}
		if terminals[tr.From] {
			diags.Add(spec.NewDiag(spec.ErrProtocol, tr.Span,
				"terminal state %q cannot have outgoing transitions", tr.From))
		}
		byFrom[tr.From] = append(byFrom[tr.From], tr)
	}

	// 3. Per-state checks: single chooser, deadline uniqueness, valid roles/acts, target validity,
	//    codec fit, and disjoint on-wire discriminators.
	lim := prof.Wire
	if lim.FrameSymbols <= 0 {
		lim = limits.V1
	}

	type payloadBounds struct {
		minUnits uint64
		maxUnits uint64
		hasCodec bool
		shape    wirePrefixShape
	}
	trBounds := make([]payloadBounds, len(proto.Transitions))
	trIdx := make(map[string][]int)

	for i, tr := range proto.Transitions {
		trIdx[tr.From] = append(trIdx[tr.From], i)
		if !terminals[tr.To] && len(byFrom[tr.To]) == 0 {
			diags.Add(spec.NewDiag(spec.ErrProtocol, tr.Span,
				"transition target state %q is neither terminal nor has outgoing transitions", tr.To))
		}
		if tr.Deadline {
			continue
		}
		if _, ok := roleToPeer[tr.Sender]; !ok {
			diags.Add(spec.NewDiag(spec.ErrProtocol, tr.Span, "unknown sender role %q", tr.Sender))
		}
		if _, ok := roleToPeer[tr.Receiver]; !ok {
			diags.Add(spec.NewDiag(spec.ErrProtocol, tr.Span, "unknown receiver role %q", tr.Receiver))
		}
		if tr.Sender == tr.Receiver && tr.Sender != "" {
			diags.Add(spec.NewDiag(spec.ErrProtocol, tr.Span, "transition sender and receiver cannot be the same role %q", tr.Sender))
		}
		if !validActs[tr.Act] {
			diags.Add(spec.NewDiag(spec.ErrProtocol, tr.Span, "unknown Fari base act %q in protocol transition", tr.Act))
			continue
		}

		// Derive payload encoding bounds and wire prefix shape via CodecRegistry (unified "nibbles" carrier).
		pb := payloadBounds{minUnits: 1, maxUnits: 1}
		if tr.Act == "cancel" {
			pb.minUnits = 0
			pb.maxUnits = 0
		}
		if tr.Payload != nil {
			if codecs != nil {
				desc, cdiag := codecs.DerivePacked1(tr.Payload, "nibbles", tr.Span)
				if cdiag != nil {
					diags.Add(cdiag)
				} else {
					pb.minUnits = desc.MinUnits
					pb.maxUnits = desc.MaxUnits
					pb.hasCodec = true
					pb.shape = deriveWirePrefixShape(tr.Payload, &desc)
					if fitDiag := codecs.CheckWireFit(tr.Payload, desc.Family, tr.Act == "end", prof, tr.Span); fitDiag != nil {
						diags.Add(fitDiag)
					}
				}
			} else {
				pb.shape = deriveWirePrefixShape(tr.Payload, nil)
				if pb.shape.digest == "" && tr.CodecID != "" {
					pb.shape.digest = tr.CodecID
				}
			}
		} else {
			pb.shape = wirePrefixShape{empty: true, digest: tr.CodecID}
		}
		trBounds[i] = pb
	}

	// Single chooser, duplicate deadline, and prefix-free on-wire discriminator checks per state.
	type seenAlt struct {
		shape wirePrefixShape
		span  spec.Span
	}
	sortedStates := slices.Sorted(maps.Keys(trIdx))
	for _, state := range sortedStates {
		indices := trIdx[state]
		chooser := ""
		deadlineCount := 0
		actAlts := make(map[string][]seenAlt)
		for _, idx := range indices {
			tr := proto.Transitions[idx]
			if tr.Deadline {
				deadlineCount++
				if deadlineCount > 1 {
					diags.Add(spec.NewDiag(spec.ErrProtocol, tr.Span,
						"state %q has multiple deadline transitions", state))
				}
				continue
			}
			if chooser == "" {
				chooser = tr.Sender
			} else if tr.Sender != chooser {
				diags.Add(spec.NewDiag(spec.ErrProtocol, tr.Span,
					"state %q has multiple choosing roles (%q and %q); initial profile requires a single chooser per state",
					state, chooser, tr.Sender))
			}
			curShape := trBounds[idx].shape
			overlapped := false
			for _, prev := range actAlts[tr.Act] {
				if wirePrefixShapesOverlap(prev.shape, curShape) {
					d := spec.NewDiag(spec.ErrProtocol, tr.Span,
						"state %q has overlapping transitions on base act %q without prefix-free on-wire discriminators",
						state, tr.Act)
					d.WithRelated(prev.span, "conflicting alternative declared here")
					diags.Add(d)
					overlapped = true
					break
				}
			}
			if !overlapped {
				actAlts[tr.Act] = append(actAlts[tr.Act], seenAlt{shape: curShape, span: tr.Span})
			}
		}
	}

	if diags.HasErrors() {
		diags.Sort()
		return diags
	}

	// 3b. Verify forward reachability from initState and backward reachability to terminals
	//     so unreachable states and deadlocked cycles are rejected deterministically.
	initState := proto.Transitions[0].From
	reachable := map[string]bool{initState: true}
	fwdQueue := []string{initState}
	for len(fwdQueue) > 0 {
		st := fwdQueue[0]
		fwdQueue = fwdQueue[1:]
		for _, idx := range trIdx[st] {
			to := proto.Transitions[idx].To
			if !reachable[to] {
				reachable[to] = true
				fwdQueue = append(fwdQueue, to)
			}
		}
	}

	revEdges := make(map[string][]string)
	for _, tr := range proto.Transitions {
		revEdges[tr.To] = append(revEdges[tr.To], tr.From)
	}
	canTerminate := make(map[string]bool, len(terminals))
	bwdQueue := slices.Sorted(maps.Keys(terminals))
	for _, t := range bwdQueue {
		canTerminate[t] = true
	}
	for len(bwdQueue) > 0 {
		st := bwdQueue[0]
		bwdQueue = bwdQueue[1:]
		for _, from := range revEdges[st] {
			if !canTerminate[from] {
				canTerminate[from] = true
				bwdQueue = append(bwdQueue, from)
			}
		}
	}

	for _, state := range sortedStates {
		if terminals[state] {
			continue
		}
		stSpan := proto.Transitions[trIdx[state][0]].Span
		if !reachable[state] {
			diags.Add(spec.NewDiag(spec.ErrProtocol, stSpan,
				"protocol state %q is unreachable from initial state %q", state, initState))
		}
		if !canTerminate[state] {
			diags.Add(spec.NewDiag(spec.ErrProtocol, stSpan,
				"protocol state %q cannot reach any terminal state (deadlocked cycle)", state))
		}
	}
	if diags.HasErrors() {
		diags.Sort()
		return diags
	}

	// 4. Duality check between projected role views.
	view0 := ProjectProtocol(proto, proto.Roles[0])
	view1 := ProjectProtocol(proto, proto.Roles[1])
	if d := CheckDuality(view0, view1, proto.Span); d != nil {
		diags.Add(d)
	}

	// 4b. SCC net-positive <part> cycle check: for each peer, build the non-closing
	//     subgraph over reachable states (excluding that peer's <end>/<cancel> resets)
	//     and run Tarjan's SCC. Any <part> edge whose endpoints lie in the same SCC
	//     forms an unbounded <part> accumulation cycle -> F4-SIZE.
	reachableStates := slices.Sorted(maps.Keys(reachable))
	for _, peer := range []string{"a", "b"} {
		adj := make(map[string][]string, len(reachableStates))
		var partEdges []int
		for i, tr := range proto.Transitions {
			if !reachable[tr.From] {
				continue
			}
			if !tr.Deadline && roleToPeer[tr.Sender] == peer && (tr.Act == "end" || tr.Act == "cancel") {
				// Closing the stream resets accumulated <part> length to 0.
				continue
			}
			adj[tr.From] = append(adj[tr.From], tr.To)
			if !tr.Deadline && roleToPeer[tr.Sender] == peer && tr.Act == "part" {
				partEdges = append(partEdges, i)
			}
		}
		if len(partEdges) == 0 {
			continue
		}
		for st := range adj {
			slices.Sort(adj[st])
		}
		sccOf := protocolTarjanSCC(reachableStates, adj)
		reportedSCC := make(map[int]bool)
		for _, idx := range partEdges {
			tr := proto.Transitions[idx]
			if sccOf[tr.From] == sccOf[tr.To] && !reportedSCC[sccOf[tr.From]] {
				reportedSCC[sccOf[tr.From]] = true
				diags.Add(spec.NewDiag(spec.ErrSize, tr.Span,
					"protocol cycle through state %q accumulates unbounded <part> stream for peer %q (exceeds stream limit %d)",
					tr.To, peer, lim.StreamSymbols))
			}
		}
	}
	if diags.HasErrors() {
		diags.Sort()
		return diags
	}

	// 5. Memoized BFS product check over abstract product states with the base
	//    9-act StreamState machine. Merging equivalent abstract states avoids
	//    exponential blowup on diamond protocols while preserving exact tail
	//    accumulation, citation validity, and affine Answer tracking.
	citedLabelSet := make(map[string]struct{})
	hasCitations := false
	for _, tr := range proto.Transitions {
		if tr.Deadline {
			continue
		}
		if tr.RefLabel != "" {
			clean := strings.TrimPrefix(tr.RefLabel, "@")
			citedLabelSet[clean] = struct{}{}
			citedLabelSet[strings.ToLower(clean)] = struct{}{}
			hasCitations = true
		}
		if tr.Act == "refer" || tr.Act == "echo" || tr.Act == "which" || tr.Act == "clarify" {
			hasCitations = true
		}
	}
	citedLabels := slices.Sorted(maps.Keys(citedLabelSet))

	absFrameClass := func(st *StreamState, id string, idToSlot map[string]int) string {
		if id == "" {
			return ""
		}
		rec, ok := st.Seen[id]
		if !ok || rec == nil {
			return ""
		}
		cls := "c"
		switch rec.Kind {
		case "which":
			cls = "w"
		case "part":
			cls = "p"
		case "cancel":
			cls = "x"
		}
		ans := "0"
		if rec.Answered {
			ans = "1"
		}
		liveTail := "0"
		if rec.Kind == "part" {
			if pend := st.Pending[rec.Sender]; pend != nil && pend.TailID == rec.ID {
				liveTail = "1"
			}
		}
		slot, exists := idToSlot[rec.ID]
		if !exists {
			slot = len(idToSlot) + 1
			idToSlot[rec.ID] = slot
		}
		return fmt.Sprintf("%s:%s:%s:%s#%d", rec.Sender, cls, ans, liveTail, slot)
	}

	abstractKey := func(state string, st *StreamState, labels map[string]string, lastID string) string {
		var b strings.Builder
		b.WriteString(state)
		for _, peer := range []string{"a", "b"} {
			b.WriteByte('|')
			if pend := st.Pending[peer]; pend != nil {
				fmt.Fprintf(&b, "1:%d", pend.MaxAcc)
			} else {
				b.WriteByte('0')
			}
		}
		if hasCitations {
			idToSlot := make(map[string]int, len(citedLabels)+1)
			b.WriteByte('|')
			b.WriteString(absFrameClass(st, lastID, idToSlot))
			for _, lbl := range citedLabels {
				b.WriteByte('|')
				id := labels[lbl]
				if id == "" {
					id = labels[strings.ToLower(lbl)]
				}
				b.WriteString(absFrameClass(st, id, idToSlot))
			}
		}
		return b.String()
	}

	type bfsNode struct {
		state   string
		stream  *StreamState
		labels  map[string]string
		lastID  string
		stepNum int
	}
	rootStream := NewStreamState(spec.ScopeID("proto:"+proto.ID.String()), lim)
	rootLabels := make(map[string]string)
	initKey := abstractKey(initState, rootStream, rootLabels, "")
	visitedAbs := map[string]bool{initKey: true}
	queue := []bfsNode{{
		state:  initState,
		stream: rootStream,
		labels: rootLabels,
	}}
	maxExplored := 512
	if prof.MaxExpandedSteps > 0 && prof.MaxExpandedSteps < uint64(maxExplored) {
		maxExplored = int(prof.MaxExpandedSteps)
	}
	explored := 0

	for len(queue) > 0 && explored < maxExplored {
		cur := queue[0]
		queue = queue[1:]
		explored++

		if terminals[cur.state] {
			if d := cur.stream.Finish(proto.Span); d != nil {
				diags.Add(d)
			}
			continue
		}

		for _, idx := range trIdx[cur.state] {
			tr := proto.Transitions[idx]
			if tr.Deadline {
				nextStream := cur.stream.Clone()
				if terminals[tr.To] {
					if d := nextStream.Finish(tr.Span); d != nil {
						diags.Add(d)
					}
					continue
				}
				key := abstractKey(tr.To, nextStream, cur.labels, cur.lastID)
				if !visitedAbs[key] {
					visitedAbs[key] = true
					queue = append(queue, bfsNode{
						state:   tr.To,
						stream:  nextStream,
						labels:  maps.Clone(cur.labels),
						lastID:  cur.lastID,
						stepNum: cur.stepNum,
					})
				}
				continue
			}

			nextStream := cur.stream.Clone()
			nextLabels := maps.Clone(cur.labels)
			peer := roleToPeer[tr.Sender]
			stepNum := cur.stepNum + 1
			frameID := fmt.Sprintf("p%d_%s_%s", stepNum, cur.state, tr.Act)

			refID := ""
			if tr.RefLabel != "" {
				clean := strings.TrimPrefix(tr.RefLabel, "@")
				if id, ok := nextLabels[clean]; ok {
					refID = id
				} else if id, ok := nextLabels[strings.ToLower(clean)]; ok {
					refID = id
				} else if cur.lastID != "" {
					// If the protocol uses a symbolic label (e.g. @ask) for the frame that entered
					// this state, bind it to the latest admitted frame in this path.
					refID = cur.lastID
				} else {
					refID = clean // will be rejected by StreamState as unknown reference
				}
			} else if (tr.Act == "end" || tr.Act == "cancel" || tr.Act == "part") && nextStream.Pending[peer] != nil {
				refID = nextStream.Pending[peer].TailID
			}

			pb := trBounds[idx]
			req := spec.FrameStepReq{
				Circuit: nextStream.Circuit,
				Sender:  peer,
				Kind:    tr.Act,
				MinLen:  pb.minUnits,
				MaxLen:  pb.maxUnits,
				RefID:   refID,
				FrameID: frameID,
				Span:    tr.Span,
			}
			if _, d := nextStream.Step(req); d != nil {
				diags.Add(d)
				continue
			}

			// Bind state names and act name as symbolic labels for downstream citations.
			nextLabels[tr.To] = frameID
			nextLabels[strings.ToLower(tr.To)] = frameID
			nextLabels[tr.From] = frameID
			nextLabels[tr.Act] = frameID

			if terminals[tr.To] {
				if d := nextStream.Finish(tr.Span); d != nil {
					diags.Add(d)
				}
				continue
			}

			key := abstractKey(tr.To, nextStream, nextLabels, frameID)
			if !visitedAbs[key] {
				visitedAbs[key] = true
				queue = append(queue, bfsNode{
					state:   tr.To,
					stream:  nextStream,
					labels:  nextLabels,
					lastID:  frameID,
					stepNum: stepNum,
				})
			}
		}
	}

	if len(queue) > 0 {
		diags.Add(spec.NewDiag(spec.ErrLimit, proto.Span,
			"protocol %q product exploration exceeded limit of %d states (%d remaining)",
			proto.ID, maxExplored, len(queue)).
			WithConstraint(fmt.Sprintf("explored <= %d", maxExplored)))
	}

	diags.Sort()
	return diags
}

// protocolTarjanSCC computes strongly connected components over sorted states
// in deterministic order and returns a map from state name to SCC ID.
func protocolTarjanSCC(states []string, adj map[string][]string) map[string]int {
	index := 0
	sccID := 0
	indices := make(map[string]int, len(states))
	lowlink := make(map[string]int, len(states))
	onStack := make(map[string]bool, len(states))
	sccOf := make(map[string]int, len(states))
	var stack []string

	var strongConnect func(v string)
	strongConnect = func(v string) {
		index++
		indices[v] = index
		lowlink[v] = index
		stack = append(stack, v)
		onStack[v] = true

		for _, w := range adj[v] {
			if indices[w] == 0 {
				strongConnect(w)
				if lowlink[w] < lowlink[v] {
					lowlink[v] = lowlink[w]
				}
			} else if onStack[w] {
				if indices[w] < lowlink[v] {
					lowlink[v] = indices[w]
				}
			}
		}

		if lowlink[v] == indices[v] {
			sccID++
			for {
				w := stack[len(stack)-1]
				stack = stack[:len(stack)-1]
				onStack[w] = false
				sccOf[w] = sccID
				if w == v {
					break
				}
			}
		}
	}

	for _, st := range states {
		if indices[st] == 0 {
			strongConnect(st)
		}
	}
	return sccOf
}

type wirePrefixShape struct {
	empty     bool
	anyPrefix bool
	tags      map[uint32]struct{}
	hasRange  bool
	rangeLo   uint64
	rangeHi   uint64
	digest    string
}

func deriveWirePrefixShape(payload spec.Type, desc *spec.CodecDescriptor) wirePrefixShape {
	var sh wirePrefixShape
	if desc != nil {
		sh.digest = desc.Digest
		if len(desc.Tags) > 0 {
			sh.tags = make(map[uint32]struct{}, len(desc.Tags))
			for tag := range desc.Tags {
				sh.tags[tag] = struct{}{}
			}
			return sh
		}
	}
	if payload == nil {
		sh.empty = true
		return sh
	}
	in, _ := spec.UnwrapLabel(spec.Deref(payload))
	if in == nil {
		sh.anyPrefix = true
		return sh
	}
	switch x := in.(type) {
	case *spec.TPrim:
		switch x.Kind {
		case spec.PrimUnit:
			sh.empty = true
		case spec.PrimBool:
			sh.tags = map[uint32]struct{}{0: {}, 1: {}}
		case spec.PrimGlyph:
			if x.Alphabet > 0 {
				sh.hasRange = true
				sh.rangeLo = 0
				sh.rangeHi = uint64(x.Alphabet - 1)
			} else {
				sh.anyPrefix = true
			}
		case spec.PrimToken:
			sh.hasRange = true
			sh.rangeLo = 0
			sh.rangeHi = 63
		default:
			sh.anyPrefix = true
		}
	case *spec.TOption, *spec.TResult:
		sh.tags = map[uint32]struct{}{0: {}, 1: {}}
	case *spec.TQuantity:
		lo, okL := x.Low.IsConst()
		hi, okH := x.High.IsConst()
		if okL && okH && lo.Sign() >= 0 && lo.IsUint64() && hi.Sign() >= 0 && hi.IsUint64() && lo.Cmp(hi) <= 0 {
			sh.hasRange = true
			sh.rangeLo = lo.Uint64()
			sh.rangeHi = hi.Uint64()
		} else {
			sh.anyPrefix = true
		}
	case *spec.TFin:
		if n, okN := x.N.IsConst(); okN && n.Sign() > 0 && n.IsUint64() {
			sh.hasRange = true
			sh.rangeLo = 0
			sh.rangeHi = n.Uint64() - 1
		} else {
			sh.anyPrefix = true
		}
	case *spec.TTuple:
		for _, el := range x.Elems {
			sub := deriveWirePrefixShape(el, nil)
			if !sub.empty {
				sub.digest = sh.digest
				return sub
			}
		}
		sh.empty = true
	case *spec.TRecord:
		fields, _ := spec.SortRowFields(x.Fields)
		for _, f := range fields {
			sub := deriveWirePrefixShape(f.Type, nil)
			if !sub.empty {
				sub.digest = sh.digest
				return sub
			}
		}
		sh.empty = true
	default:
		sh.anyPrefix = true
	}
	return sh
}

func wirePrefixShapesOverlap(a, b wirePrefixShape) bool {
	if a.digest != "" && b.digest != "" && a.digest == b.digest {
		return true
	}
	if a.empty || b.empty || a.anyPrefix || b.anyPrefix {
		return true
	}
	if len(a.tags) > 0 && len(b.tags) > 0 {
		for k := range a.tags {
			if _, ok := b.tags[k]; ok {
				return true
			}
		}
		return false
	}
	if a.hasRange && b.hasRange {
		return a.rangeLo <= b.rangeHi && b.rangeLo <= a.rangeHi
	}
	if len(a.tags) > 0 && b.hasRange {
		for k := range a.tags {
			if b.rangeLo <= uint64(k) && uint64(k) <= b.rangeHi {
				return true
			}
		}
		return false
	}
	if a.hasRange && len(b.tags) > 0 {
		for k := range b.tags {
			if a.rangeLo <= uint64(k) && uint64(k) <= a.rangeHi {
				return true
			}
		}
		return false
	}
	return true
}

// EndpointState is a linear session endpoint helper tracking one peer's state,
// generation, settlement status, and underlying StreamState.
type EndpointState struct {
	Circuit    spec.ScopeID
	Protocol   spec.ProtocolDefIR
	Role       string
	Peer       string
	State      string
	Generation uint64
	Consumed   bool
	Settled    bool
	Stream     *StreamState
	terminals  map[string]bool
	byFrom     map[string][]spec.ProtocolTransitionIR
}

// NewEndpoint creates a live linear EndpointState at the protocol's initial state.
func NewEndpoint(circuit spec.ScopeID, proto spec.ProtocolDefIR, role string, lim limits.Limits, span spec.Span) (*EndpointState, *spec.Diag) {
	if len(proto.Roles) != 2 {
		return nil, spec.NewDiag(spec.ErrProtocol, span, "endpoint requires a two-peer protocol")
	}
	peer := ""
	switch role {
	case proto.Roles[0]:
		peer = "a"
	case proto.Roles[1]:
		peer = "b"
	default:
		return nil, spec.NewDiag(spec.ErrProtocol, span, "role %q is not part of protocol %q", role, proto.ID)
	}
	if len(proto.Transitions) == 0 {
		return nil, spec.NewDiag(spec.ErrProtocol, span, "protocol %q has no transitions", proto.ID)
	}
	terms := make(map[string]bool, len(proto.Terminals))
	for _, t := range proto.Terminals {
		terms[t] = true
	}
	byFrom := make(map[string][]spec.ProtocolTransitionIR)
	for _, tr := range proto.Transitions {
		byFrom[tr.From] = append(byFrom[tr.From], tr)
	}
	return &EndpointState{
		Circuit:    circuit,
		Protocol:   proto,
		Role:       role,
		Peer:       peer,
		State:      proto.Transitions[0].From,
		Generation: 1,
		Stream:     NewStreamState(circuit, lim),
		terminals:  terms,
		byFrom:     byFrom,
	}, nil
}

// Send consumes e, validates the outbound transition and base StreamState step,
// and returns the linear successor EndpointState.
func (e *EndpointState) Send(act string, minLen, maxLen uint64, refID, frameID string, span spec.Span) (*EndpointState, *spec.Diag) {
	return e.transition(true, act, minLen, maxLen, refID, frameID, span)
}

// Receive consumes e, validates the inbound transition and base StreamState step,
// and returns the linear successor EndpointState.
func (e *EndpointState) Receive(act string, minLen, maxLen uint64, refID, frameID string, span spec.Span) (*EndpointState, *spec.Diag) {
	return e.transition(false, act, minLen, maxLen, refID, frameID, span)
}

func (e *EndpointState) transition(isSend bool, act string, minLen, maxLen uint64, refID, frameID string, span spec.Span) (*EndpointState, *spec.Diag) {
	if e == nil || e.Consumed || e.Settled {
		return nil, spec.NewDiag(spec.ErrUse, span, "endpoint has already been consumed or settled")
	}
	if e.terminals[e.State] {
		return nil, spec.NewDiag(spec.ErrProtocol, span, "cannot transition from terminal state %q", e.State)
	}

	var matched *spec.ProtocolTransitionIR
	for i := range e.byFrom[e.State] {
		tr := &e.byFrom[e.State][i]
		if tr.Deadline {
			continue
		}
		if tr.Act != act {
			continue
		}
		if isSend && tr.Sender == e.Role {
			matched = tr
			break
		}
		if !isSend && tr.Receiver == e.Role {
			matched = tr
			break
		}
	}
	if matched == nil {
		dir := "receive"
		if isSend {
			dir = "send"
		}
		return nil, spec.NewDiag(spec.ErrProtocol, span,
			"no legal %s transition on act %q for role %q in state %q", dir, act, e.Role, e.State)
	}

	senderPeer := e.Peer
	if !isSend {
		senderPeer = otherPeer(e.Peer)
	}
	nextStream := e.Stream.Clone()
	if _, d := nextStream.Step(spec.FrameStepReq{
		Circuit: e.Circuit,
		Sender:  senderPeer,
		Kind:    act,
		MinLen:  minLen,
		MaxLen:  maxLen,
		RefID:   refID,
		FrameID: frameID,
		Span:    span,
	}); d != nil {
		return nil, d
	}

	e.Consumed = true
	return &EndpointState{
		Circuit:    e.Circuit,
		Protocol:   e.Protocol,
		Role:       e.Role,
		Peer:       e.Peer,
		State:      matched.To,
		Generation: e.Generation,
		Stream:     nextStream,
		terminals:  e.terminals,
		byFrom:     e.byFrom,
	}, nil
}

// Timeout settles e along a declared deadline edge and advances the generation
// so late peer responses from the prior generation cannot reenter.
func (e *EndpointState) Timeout(span spec.Span) (*EndpointState, *spec.Diag) {
	if e == nil || e.Consumed || e.Settled {
		return nil, spec.NewDiag(spec.ErrUse, span, "endpoint has already been consumed or settled")
	}
	var dl *spec.ProtocolTransitionIR
	for i := range e.byFrom[e.State] {
		if e.byFrom[e.State][i].Deadline {
			dl = &e.byFrom[e.State][i]
			break
		}
	}
	if dl == nil {
		return nil, spec.NewDiag(spec.ErrProtocol, span, "state %q has no deadline transition", e.State)
	}
	e.Consumed = true
	e.Settled = true
	return &EndpointState{
		Circuit:    e.Circuit,
		Protocol:   e.Protocol,
		Role:       e.Role,
		Peer:       e.Peer,
		State:      dl.To,
		Generation: e.Generation + 1,
		Settled:    e.terminals[dl.To],
		Stream:     e.Stream.Clone(),
		terminals:  e.terminals,
		byFrom:     e.byFrom,
	}, nil
}

// CheckGeneration verifies an inbound message matches the endpoint's live generation.
func (e *EndpointState) CheckGeneration(msgGen uint64, span spec.Span) *spec.Diag {
	if e == nil || e.Consumed {
		return spec.NewDiag(spec.ErrUse, span, "endpoint is no longer live")
	}
	if msgGen != e.Generation {
		return spec.NewDiag(spec.ErrUse, span,
			"stale generation %d rejected; live endpoint generation is %d", msgGen, e.Generation)
	}
	return nil
}

// Finish verifies the endpoint is at a terminal state and has no open streaming tails.
func (e *EndpointState) Finish(span spec.Span) *spec.Diag {
	if e == nil {
		return spec.NewDiag(spec.ErrUse, span, "nil endpoint")
	}
	if !e.terminals[e.State] {
		return spec.NewDiag(spec.ErrUse, span,
			"endpoint for role %q stopped in non-terminal state %q", e.Role, e.State)
	}
	return e.Stream.Finish(span)
}
