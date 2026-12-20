package schedule

import (
	"slices"
	"sync"
	"testing"
	"testing/synctest"
)

func TestReadyLanesTakeTurnsAndRetire(t *testing.T) {
	var mu sync.Mutex
	var order []int
	p := New(&mu, 1, func(n int) {
		// Callbacks can take the caller's lock.
		mu.Lock()
		order = append(order, n)
		mu.Unlock()
	})
	for round := range 3 {
		mu.Lock()
		if p.running != 0 || len(p.lanes) != 0 {
			t.Errorf("round %d started with workers or lanes", round)
		}
		// Admit the entire batch atomically. A hot lane gets one turn
		// before the two other lanes, even with a long waiting queue.
		for i := range 128 {
			p.Push("hot", 1, i)
		}
		p.Push("short", 1, 200)
		p.Push("short", 1, 201)
		p.Push("single", 1, 300)
		mu.Unlock()
		p.Wait()
		want := []int{0, 200, 300, 1, 201}
		for i := 2; i < 128; i++ {
			want = append(want, i)
		}
		if !slices.Equal(order, want) {
			t.Fatalf("round %d dispatch order = %v", round, order)
		}
		order = nil
		mu.Lock()
		if p.running != 0 || p.busy != 0 || len(p.lanes) != 0 || p.ready.len() != 0 || p.Queued() != 0 {
			t.Errorf("round %d left workers, lanes or queued jobs behind", round)
		}
		mu.Unlock()
	}
}

func TestWidthLimitsDrainAndJoin(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		started := make(chan int, 9)
		release := make(chan struct{})
		p := New(&mu, 4, func(n int) {
			started <- n
			<-release
		})
		mu.Lock()
		for i := range 4 {
			p.Push("wide", 2, i)
		}
		mu.Unlock()
		synctest.Wait()
		mu.Lock()
		if p.running != 2 || p.busy != 2 || p.Pending("wide") != 2 {
			t.Errorf("width two: running=%d busy=%d pending=%d", p.running, p.busy, p.Pending("wide"))
		}
		p.Push("serial", 1, 4)
		p.Push("serial", 1, 5)
		p.Push("other", 2, 6)
		p.Push("other", 2, 7)
		p.Push("waiting", 1, 8)
		mu.Unlock()
		synctest.Wait()
		mu.Lock()
		if p.busy != p.Size() || p.Queued() != 5 || p.Pending("serial") != 1 || p.Pending("waiting") != 1 {
			t.Errorf("at capacity: busy=%d queued=%d", p.busy, p.Queued())
		}
		drained := p.Drain()
		slices.Sort(drained) // no cross-lane order is required during shutdown
		if !slices.Equal(drained, []int{2, 3, 5, 7, 8}) {
			t.Errorf("drained jobs = %v", drained)
		}
		if p.Queued() != 0 || p.Pending("wide") != 0 || len(p.Drain()) != 0 {
			t.Error("drain left queued jobs behind")
		}
		mu.Unlock()
		joined := false
		go func() {
			p.Wait()
			joined = true
		}()
		synctest.Wait()
		if joined {
			t.Error("Wait returned while callbacks were active")
		}
		close(release)
		synctest.Wait()
		if !joined {
			t.Fatal("Wait did not return after callbacks exited")
		}
		close(started)
		var ran []int
		for n := range started {
			ran = append(ran, n)
		}
		slices.Sort(ran)
		if !slices.Equal(ran, []int{0, 1, 4, 6}) {
			t.Fatalf("ran jobs = %v", ran)
		}
	})
}

func TestLaneWidthIsFixedOnlyWhileInUse(t *testing.T) {
	var mu sync.Mutex
	reject := func(fn func()) {
		t.Helper()
		defer func() {
			if recover() == nil {
				t.Error("invalid width accepted")
			}
		}()
		fn()
	}
	var ran []int
	run := func(n int) { ran = append(ran, n) }
	reject(func() { New(&mu, 0, run) })
	p := New(&mu, 2, run)
	mu.Lock()
	reject(func() { p.Push("key", 0, -1) })
	reject(func() { p.Push("key", 3, -1) })
	p.Push("key", 1, 1)
	reject(func() { p.Push("key", 2, -1) })
	mu.Unlock()
	p.Wait()
	mu.Lock()
	p.Push("key", 2, 2)
	mu.Unlock()
	p.Wait()
	if !slices.Equal(ran, []int{1, 2}) {
		t.Fatalf("admitted jobs = %v", ran)
	}
}

func TestBusyQueueCompactsAndReleasesJobs(t *testing.T) {
	var q queue[*int]
	const depth = 130
	for i := range depth {
		q.push(&i)
	}
	for i := range 4096 {
		if got := *q.pop(); got != i {
			t.Fatalf("pop = %d, want %d", got, i)
		}
		next := i + depth
		q.push(&next)
		if q.len() != depth || len(q.items) > 2*depth {
			t.Fatalf("queue failed to compact at job %d", i)
		}
	}
	for q.len() != 0 {
		q.pop()
	}
	for _, ptr := range q.items[:cap(q.items)] {
		if ptr != nil {
			t.Fatal("drained queue still retains a job")
		}
	}
}

func TestWideLaneImmediateWakeupAndDrainPreservesActive(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var mu sync.Mutex
		started := make(chan int, 8)
		release := make(chan struct{})
		p := New(&mu, 4, func(n int) {
			started <- n
			<-release
		})
		mu.Lock()
		for i := range 6 {
			p.Push("wide", 4, i)
		}
		if p.running != 4 {
			t.Fatalf("wide-lane Push woke %d workers, want 4", p.running)
		}
		mu.Unlock()
		synctest.Wait()

		mu.Lock()
		p.Push("idle", 1, 99)
		if p.busy != 4 || p.Pending("wide") != 2 || p.Pending("idle") != 1 {
			t.Fatalf("busy=%d pending(wide)=%d pending(idle)=%d", p.busy, p.Pending("wide"), p.Pending("idle"))
		}
		drained := p.Drain()
		slices.Sort(drained)
		if !slices.Equal(drained, []int{4, 5, 99}) {
			t.Fatalf("drained=%v, want [4 5 99]", drained)
		}
		if p.lanes["wide"] == nil || p.lanes["wide"].active != 4 {
			t.Fatalf("Drain dropped active lane: %+v", p.lanes["wide"])
		}
		if p.lanes["idle"] != nil {
			t.Fatalf("Drain kept idle lane: %+v", p.lanes["idle"])
		}
		mu.Unlock()

		close(release)
		p.Wait()
		mu.Lock()
		if len(p.lanes) != 0 {
			t.Fatalf("lanes not cleaned after Wait: %d", len(p.lanes))
		}
		mu.Unlock()
	})
}

func BenchmarkScheduleWideLane(b *testing.B) {
	var mu sync.Mutex
	p := New(&mu, 4, func(int) {})
	b.ReportAllocs()
	for b.Loop() {
		mu.Lock()
		for i := range 64 {
			p.Push("wide", 4, i)
		}
		mu.Unlock()
		p.Wait()
	}
}
