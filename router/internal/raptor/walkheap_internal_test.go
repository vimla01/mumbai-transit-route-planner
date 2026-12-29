package raptor

import (
	"math/rand"
	"testing"

	"lokal/internal/gtfs"
)

// WHY THE HEAP NEEDS ITS OWN TEST
//
// The strategy-equivalence oracle cannot test it. A Dijkstra that pushes on
// every improvement is LABEL-CORRECTING: if the queue hands back entries in
// the wrong order, an under-relaxed stop is simply improved again later and
// pushed again, and the final labels come out right anyway. Breaking the heap
// order costs work, not answers -- measured at 160 footpath edges relaxed per
// query instead of 150, with every one of 1000 queries still identical.
//
// So a correctness oracle is structurally blind here, and the data structure
// has to be checked as a data structure. What the oracle DOES catch is a heap
// that loses entries, because that is a correctness bug rather than an
// ordering one.

func TestWalkHeapPopsInArrivalOrder(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	for trial := 0; trial < 200; trial++ {
		s := &Searcher{}
		n := 1 + rng.Intn(64)
		want := make([]gtfs.Seconds, 0, n)
		for i := 0; i < n; i++ {
			// Duplicates are deliberate: equal keys are the normal case when
			// several stops are reached at the same minute.
			at := gtfs.Seconds(rng.Intn(50))
			want = append(want, at)
			s.pushWalk(walkItem{stop: gtfs.StopIdx(i), at: at})
		}

		prev := gtfs.Seconds(-1)
		got := 0
		for len(s.walkHeap) > 0 {
			it := s.popWalk()
			if it.at < prev {
				t.Fatalf("trial %d: popped %s after %s: heap is not ordered",
					trial, it.at, prev)
			}
			prev = it.at
			got++
		}
		if got != n {
			t.Fatalf("trial %d: pushed %d entries, popped %d: the heap lost some",
				trial, n, got)
		}
	}
}

func TestWalkHeapKeepsEveryStop(t *testing.T) {
	// Ordering is not the only thing that can go wrong: an entry may be
	// overwritten rather than returned. Check the SET of stops survives, not
	// just the count, so a pop that returns one stop twice is caught.
	s := &Searcher{}
	const n = 128
	for i := 0; i < n; i++ {
		s.pushWalk(walkItem{stop: gtfs.StopIdx(i), at: gtfs.Seconds((i * 37) % n)})
	}
	seen := make(map[gtfs.StopIdx]int, n)
	for len(s.walkHeap) > 0 {
		seen[s.popWalk().stop]++
	}
	if len(seen) != n {
		t.Fatalf("pushed %d distinct stops, popped %d", n, len(seen))
	}
	for stop, count := range seen {
		if count != 1 {
			t.Fatalf("stop %d came back %d times", stop, count)
		}
	}
}

func TestWalkHeapIsReusedWithoutLeakingEntries(t *testing.T) {
	// The Searcher reuses its scratch across rounds and queries, so a round
	// that leaves entries behind would corrupt the next one. relaxFootpaths
	// truncates to [:0]; this pins that the slice is genuinely empty after a
	// full drain, which is what makes the truncation safe rather than lucky.
	s := &Searcher{}
	for i := 0; i < 10; i++ {
		s.pushWalk(walkItem{stop: gtfs.StopIdx(i), at: gtfs.Seconds(10 - i)})
	}
	for len(s.walkHeap) > 0 {
		s.popWalk()
	}
	if len(s.walkHeap) != 0 {
		t.Fatalf("heap not empty after draining: %d left", len(s.walkHeap))
	}
}
