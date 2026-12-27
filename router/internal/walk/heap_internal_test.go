package walk

// These tests are in the package rather than walk_test because nodeHeap is
// unexported, and it needs testing directly.
//
// The search-level tests cannot stand in for this. TestAStarAgreesWithDijkstra
// compares two algorithms that share this heap, so a heap that mis-orders
// would corrupt both of them identically and the comparison would still pass.
// The priority queue has to be checked against something that is not itself a
// priority queue.

import (
	"math/rand"
	"sort"
	"testing"
)

// checkInvariant asserts no child is smaller than its parent, which is the
// whole contract and the thing an arity change is most likely to break.
func checkInvariant(t *testing.T, h nodeHeap) {
	t.Helper()
	for i := 1; i < len(h); i++ {
		parent := (i - 1) / heapArity
		if h[parent].priority > h[i].priority {
			t.Fatalf("heap invariant violated: parent %d (%v) > child %d (%v), arity %d",
				parent, h[parent].priority, i, h[i].priority, heapArity)
		}
	}
}

func TestHeapPopsInSortedOrder(t *testing.T) {
	rng := rand.New(rand.NewSource(99))
	for _, n := range []int{1, 2, 3, 4, 5, 16, 17, 100, 1000} {
		var h nodeHeap
		want := make([]float64, 0, n)
		for i := 0; i < n; i++ {
			p := rng.Float64() * 1000
			h.push(node{id: int32(i), priority: p})
			want = append(want, p)
			checkInvariant(t, h)
		}
		sort.Float64s(want)

		got := make([]float64, 0, n)
		for len(h) > 0 {
			got = append(got, h.pop().priority)
			checkInvariant(t, h)
		}
		if len(got) != len(want) {
			t.Fatalf("n=%d: popped %d items, pushed %d", n, len(got), len(want))
		}
		for i := range want {
			if got[i] != want[i] {
				t.Fatalf("n=%d: item %d popped as %v, want %v", n, i, got[i], want[i])
			}
		}
	}
}

// TestHeapInterleavedPushPop is the pattern the search actually produces:
// pops and pushes alternate, so the heap is never simply filled then drained.
func TestHeapInterleavedPushPop(t *testing.T) {
	rng := rand.New(rand.NewSource(1234))
	var h nodeHeap
	var reference []float64
	id := int32(0)

	for step := 0; step < 20000; step++ {
		if len(h) == 0 || rng.Intn(100) < 55 {
			p := rng.Float64() * 1000
			h.push(node{id: id, priority: p})
			id++
			reference = append(reference, p)
			sort.Float64s(reference)
		} else {
			got := h.pop().priority
			want := reference[0]
			reference = reference[1:]
			if got != want {
				t.Fatalf("step %d: popped %v, want smallest %v", step, got, want)
			}
		}
		if step%97 == 0 {
			checkInvariant(t, h)
		}
		if len(h) != len(reference) {
			t.Fatalf("step %d: heap has %d items, reference %d", step, len(h), len(reference))
		}
	}
}

// TestHeapHandlesEqualPriorities guards the comparison boundary: a `<` written
// as `<=` in the sift loop still passes most random tests but loops or
// mis-orders when priorities tie, and ties are common here because many walk
// edges share a length.
func TestHeapHandlesEqualPriorities(t *testing.T) {
	var h nodeHeap
	for i := 0; i < 200; i++ {
		h.push(node{id: int32(i), priority: 42})
	}
	checkInvariant(t, h)
	for i := 0; i < 200; i++ {
		if got := h.pop(); got.priority != 42 {
			t.Fatalf("pop %d returned %v, want 42", i, got.priority)
		}
	}
	if len(h) != 0 {
		t.Fatalf("heap not drained: %d left", len(h))
	}
}

// TestHeapReusesBackingArray matters because Searcher.reset does h[:0] and
// expects the next search to be unaffected by the last one's contents.
func TestHeapReusesBackingArray(t *testing.T) {
	var h nodeHeap
	for i := 0; i < 500; i++ {
		h.push(node{id: int32(i), priority: float64(500 - i)})
	}
	h = h[:0]
	for i := 0; i < 10; i++ {
		h.push(node{id: int32(i), priority: float64(i)})
	}
	checkInvariant(t, h)
	for i := 0; i < 10; i++ {
		if got := h.pop(); got.priority != float64(i) {
			t.Fatalf("after reset, pop %d gave %v", i, got.priority)
		}
	}
}
