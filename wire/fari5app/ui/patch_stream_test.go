package ui

import (
	"reflect"
	"testing"

	"github.com/WillBeebe/fari/wire/fari5app/ir"
)

func makeKeyedList(keys ...string) *ViewNode {
	ch := make([]*ViewNode, len(keys))
	for i, k := range keys {
		ch[i] = &ViewNode{
			Kind:    "element",
			Tag:     "li",
			Key:     k,
			Classes: []string{"row"},
			Attrs:   map[string]string{"data-label": "item-" + k},
			Children: []*ViewNode{
				{Kind: "text", Text: "Label " + k},
			},
		}
	}
	return &ViewNode{
		Kind:     "element",
		Tag:      "ul",
		Classes:  []string{"list"},
		Children: ch,
	}
}

func TestKeyedDiffAndPatchRoundTripAndLISMinimalMoves(t *testing.T) {
	// Case 1: Move a single item from end to front (10 items -> LIS is 9, only 1 move!).
	oldTree := makeKeyedList("k0", "k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8", "k9")
	newTree := makeKeyedList("k9", "k0", "k1", "k2", "k3", "k4", "k5", "k6", "k7", "k8")
	newTree.Children[0].Children[0].Text = "Label k9 updated"

	plan, err := DiffViewTrees(oldTree, newTree, "k9")
	if err != nil {
		t.Fatalf("DiffViewTrees: %v", err)
	}
	if plan.Moves != 1 || plan.Inserts != 0 || plan.Removes != 0 {
		t.Fatalf("expected 1 LIS move, 0 inserts, 0 removes; got moves=%d inserts=%d removes=%d", plan.Moves, plan.Inserts, plan.Removes)
	}
	if !plan.PreservedFocus {
		t.Fatalf("expected PreservedFocus=true for active key k9")
	}
	hasSetFocus := false
	for _, op := range plan.Ops {
		if op.Kind == PatchSetFocus && op.Key == "k9" {
			hasSetFocus = true
		}
	}
	if !hasSetFocus {
		t.Fatalf("expected PatchSetFocus op for moved active focus key k9")
	}

	patched, err := ApplyPatchPlan(oldTree, plan)
	if err != nil {
		t.Fatalf("ApplyPatchPlan: %v", err)
	}
	if !reflect.DeepEqual(patched, newTree) {
		t.Fatalf("patched tree mismatch:\ngot:  %+v\nwant: %+v", patched, newTree)
	}

	// Case 2: Mixed remove, insert, reorder, and text/attr update.
	a := makeKeyedList("a", "b", "c", "d", "e")
	b := makeKeyedList("e", "b", "x", "d", "y", "a")
	b.Children[1].Attrs["data-state"] = "active"
	b.Children[3].Children[0].Text = "Modified D"

	plan2, err := DiffViewTrees(a, b, "b")
	if err != nil {
		t.Fatalf("DiffViewTrees mixed: %v", err)
	}
	if plan2.Removes != 1 || plan2.Inserts != 2 {
		t.Fatalf("expected 1 remove (c) and 2 inserts (x,y); got removes=%d inserts=%d", plan2.Removes, plan2.Inserts)
	}
	patched2, err := ApplyPatchPlan(a, plan2)
	if err != nil {
		t.Fatalf("ApplyPatchPlan mixed: %v", err)
	}
	if !reflect.DeepEqual(patched2, b) {
		t.Fatalf("mixed patch round-trip failed")
	}

	// Case 3: Reject duplicate and unsafe keys.
	dupTree := makeKeyedList("a", "a")
	if _, err := DiffViewTrees(a, dupTree, ""); err == nil {
		t.Fatalf("expected duplicate key rejection")
	}
	unsafeTree := makeKeyedList("__proto__")
	if _, err := DiffViewTrees(a, unsafeTree, ""); err == nil {
		t.Fatalf("expected __proto__ key rejection")
	}
}

func TestVirtualWindowBounds(t *testing.T) {
	// 500 raw items capped at MaxItems=128, ItemHeight=28, Viewport=8, Overscan=2.
	w0 := ComputeVirtualWindow(500, 128, 0, 28, 8, 2)
	if w0.TotalItems != 128 || w0.StartIndex != 0 || w0.EndIndex != 10 || w0.VisibleCount != 10 || w0.TopSpacerPX != 0 {
		t.Fatalf("unexpected top window: %+v", w0)
	}
	// Mid-scroll at 280px (item 10): window [8, 20), 12 items max!
	wMid := ComputeVirtualWindow(500, 128, 280, 28, 8, 2)
	if wMid.StartIndex != 8 || wMid.EndIndex != 20 || wMid.VisibleCount != 12 || wMid.TopSpacerPX != 224 || wMid.BottomSpacerPX != (128-20)*28 {
		t.Fatalf("unexpected mid window: %+v", wMid)
	}
	// Overscroll clamped cleanly.
	wEnd := ComputeVirtualWindow(500, 128, 999999, 28, 8, 2)
	if wEnd.EndIndex != 128 || wEnd.StartIndex != 118 || wEnd.BottomSpacerPX != 0 || wEnd.VisibleCount != 10 {
		t.Fatalf("unexpected bottom window: %+v", wEnd)
	}
}

func TestGraphLayoutDeterminismAndCycleSafety(t *testing.T) {
	nodesA := []GraphNodeInput{
		{ID: "job-c", Label: "Deploy", Status: "queued"},
		{ID: "job-a", Label: "Ingest", Status: "completed"},
		{ID: "job-b1", Label: "Lint", Status: "running"},
		{ID: "job-b2", Label: "Test", Status: "provisional", Provisional: true},
	}
	nodesB := []GraphNodeInput{nodesA[3], nodesA[1], nodesA[0], nodesA[2]}
	edges := []GraphEdgeInput{
		{From: "job-a", To: "job-b1"},
		{From: "job-a", To: "job-b2"},
		{From: "job-b1", To: "job-c"},
		{From: "job-b2", To: "job-c"},
	}

	g1, err := LayoutGraph(nodesA, edges, DefaultGraphLayoutOptions())
	if err != nil {
		t.Fatalf("LayoutGraph(nodesA): %v", err)
	}
	g2, err := LayoutGraph(nodesB, edges, DefaultGraphLayoutOptions())
	if err != nil {
		t.Fatalf("LayoutGraph(nodesB): %v", err)
	}
	if !reflect.DeepEqual(g1, g2) {
		t.Fatalf("LayoutGraph depended on input order")
	}
	if g1.CycleFound || len(g1.Nodes) != 4 || len(g1.Edges) != 4 {
		t.Fatalf("unexpected DAG layout: %+v", g1)
	}
	// Verify layer ordering: job-a at layer 0, job-b1/b2 at layer 1, job-c at layer 2.
	layers := map[string]int{}
	for _, n := range g1.Nodes {
		layers[n.ID] = n.Layer
	}
	if layers["job-a"] != 0 || layers["job-b1"] != 1 || layers["job-b2"] != 1 || layers["job-c"] != 2 {
		t.Fatalf("unexpected DAG layers: %v", layers)
	}

	// Cycle safety: terminates cleanly and flags CycleFound.
	cyc, err := LayoutGraph(
		[]GraphNodeInput{{ID: "x", Label: "X"}, {ID: "y", Label: "Y"}},
		[]GraphEdgeInput{{From: "x", To: "y"}, {From: "y", To: "x"}},
		DefaultGraphLayoutOptions(),
	)
	if err != nil || !cyc.CycleFound || len(cyc.Nodes) != 2 {
		t.Fatalf("expected cycle-safe layout, got err=%v cyc=%+v", err, cyc)
	}
}

func TestStreamControllerVisibilityInterruptionsReconnectAndBounds(t *testing.T) {
	sc, err := NewStreamController(ir.UIStreamSpec{
		Name:            "jobs",
		Transport:       ir.StreamSSE,
		Channel:         "jobs.events",
		QueueLimit:      8,
		SequenceOrdered: true,
		ReconnectMS:     500,
	})
	if err != nil {
		t.Fatalf("NewStreamController: %v", err)
	}

	var committed []uint64
	commitFn := func(ev StreamEvent) error {
		committed = append(committed, ev.Seq)
		return nil
	}

	// 1. Out-of-order: seq 2 arrives before seq 1 -> buffered, visible committed stays empty.
	if ok, r := sc.Enqueue(StreamEvent{Seq: 2, Epoch: 1, Kind: "progress"}); !ok {
		t.Fatalf("enqueue seq 2 failed: %s", r)
	}
	if _, err := sc.Drain(commitFn); err != nil {
		t.Fatal(err)
	}
	if len(committed) != 0 || sc.Stats().ReorderLen != 1 {
		t.Fatalf("seq 2 committed prematurely: committed=%v stats=%+v", committed, sc.Stats())
	}

	// 2. Interruption BEFORE commit visibility: disconnect drops uncommitted seq 2.
	sc.Disconnect()
	if sc.Stats().ReorderLen != 0 || sc.Stats().LastCommittedSeq != 0 {
		t.Fatalf("disconnect failed to clear uncommitted buffer cleanly: %+v", sc.Stats())
	}
	resumeFrom := sc.Reconnect(2)
	if resumeFrom != 1 {
		t.Fatalf("expected resume cursor 1, got %d", resumeFrom)
	}
	// Stale epoch=1 rejected after reconnect to epoch=2.
	if ok, reason := sc.Enqueue(StreamEvent{Seq: 1, Epoch: 1}); ok || reason != "stale_epoch" {
		t.Fatalf("expected stale_epoch rejection, got ok=%v reason=%q", ok, reason)
	}
	// Deliver seq 1 and seq 2 on epoch=2 -> both commit in strict order.
	sc.Enqueue(StreamEvent{Seq: 2, Epoch: 2})
	sc.Enqueue(StreamEvent{Seq: 1, Epoch: 2})
	if _, err := sc.Drain(commitFn); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(committed, []uint64{1, 2}) {
		t.Fatalf("expected [1 2], got %v", committed)
	}

	// 3. Interruption AFTER commit visibility: disconnect right after seq 2 committed,
	// reconnect replays seq 1, 2, 3 -> seq 1 & 2 deduplicated, seq 3 commits once!
	sc.Disconnect()
	resumeFrom = sc.Reconnect(3)
	if resumeFrom != 3 {
		t.Fatalf("expected resume cursor 3, got %d", resumeFrom)
	}
	sc.Enqueue(StreamEvent{Seq: 1, Epoch: 3})
	sc.Enqueue(StreamEvent{Seq: 2, Epoch: 3})
	sc.Enqueue(StreamEvent{Seq: 3, Epoch: 3})
	if _, err := sc.Drain(commitFn); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(committed, []uint64{1, 2, 3}) || sc.Stats().DuplicatesIgnored != 2 {
		t.Fatalf("post-commit recovery failed: committed=%v stats=%+v", committed, sc.Stats())
	}

	// 4. Hard bounded ingress queue: pushing 20 events into QueueLimit=8 drops 12 deterministically.
	for i := uint64(4); i < 24; i++ {
		sc.Enqueue(StreamEvent{Seq: i, Epoch: 3})
	}
	st := sc.Stats()
	if st.IngressLen != 8 || st.DroppedCount != 12 {
		t.Fatalf("bounded queue invariant violated: %+v", st)
	}

	// 5. Cancel stops further ingestion and clears buffers.
	sc.Cancel()
	if ok, reason := sc.Enqueue(StreamEvent{Seq: 100, Epoch: 3}); ok || reason != "cancelled" {
		t.Fatalf("expected cancelled rejection, got ok=%v reason=%q", ok, reason)
	}
	if sc.Stats().IngressLen != 0 || !sc.Stats().Cancelled {
		t.Fatalf("cancel failed to release buffers: %+v", sc.Stats())
	}
}
