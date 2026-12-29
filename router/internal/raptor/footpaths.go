package raptor

import "lokal/internal/gtfs"

// FootpathStrategy selects how a round's walking phase is computed.
//
// Both strategies answer the same question -- "given the stops improved this
// round, where else can I be, on foot, and when?" -- and both must answer it
// identically. They differ only in what they demand of the feed.
type FootpathStrategy uint8

const (
	// ClosureFootpaths scans the transitively closed footpath set once per
	// improved stop. This is RAPTOR as published, and it is the zero value so
	// that nothing changes unless a caller asks.
	//
	// COST: the closure makes every connected component a clique, so a
	// component of n stops holds n(n-1) entries. Mumbai's rail network is 191
	// stops in small components -- 362 entries, nothing. A bus feed is not:
	// 9,673 stops at a 1,300 m cap measured 78,499,808 entries, with a single
	// component of 8,834 (docs/DATA_SOURCES.md 10.3).
	ClosureFootpaths FootpathStrategy = iota

	// DijkstraFootpaths runs a multi-source Dijkstra over the DIRECT footpath
	// edges instead, seeded with the stops improved this round.
	//
	// This is the same shortest-path computation the closure precomputed, done
	// on demand. It needs no closure, so the feed keeps O(E) walking edges
	// rather than O(V^2) -- which is the difference between a bus feed being
	// impossible and being merely large.
	DijkstraFootpaths
)

func (m FootpathStrategy) String() string {
	if m == DijkstraFootpaths {
		return "dijkstra"
	}
	return "closure"
}

// SetFootpathStrategy chooses the walking phase. It takes effect on the next
// Search; a Searcher may be switched between queries, which is what lets the
// benchmark run both over one feed.
func (s *Searcher) SetFootpathStrategy(m FootpathStrategy) { s.footpaths = m }

// relaxFootpaths dispatches to the configured strategy.
func (s *Searcher) relaxFootpaths(k int, q Query, stats *Stats) {
	if s.footpaths == DijkstraFootpaths {
		s.relaxFootpathsDijkstra(k, stats)
		return
	}
	s.relaxFootpathsClosure(k, stats)
}

// relaxFootpathsClosure walks from every stop improved this round.
//
// It reads a SNAPSHOT of the newly marked stops and does not chain: a stop
// reached by walking is not itself used as a walk origin in the same pass.
// That is why the footpath set must be transitively closed (see
// docs/DATA_SOURCES.md 8.3) -- without closure, a two-leg walk would be
// deferred to the next round and counted as a trip the traveller never took.
func (s *Searcher) relaxFootpathsClosure(k int, stats *Stats) {
	f := s.feed
	snapshot := len(s.markedNext)
	for i := 0; i < snapshot; i++ {
		p := s.markedNext[i]
		base := s.tau[k][p]
		if base == gtfs.Invalid {
			continue
		}
		for _, fp := range f.FootpathsFrom(p) {
			stats.FootpathsRelaxd++
			cand := base + fp.Seconds
			if cand < s.tau[k][fp.To] && cand < s.targetBound() {
				s.improveByWalk(k, fp.To, p, base, cand)
			}
		}
	}
}

// relaxFootpathsDijkstra computes the same thing without a closure.
//
// Seeded with every stop improved this round, it settles stops in order of
// arrival time over the DIRECT edges. Chaining is no longer a problem to be
// designed around -- it is just what Dijkstra does -- so a two-leg walk is
// found inside the round, charged no trip, exactly as the closure intends.
//
// THE ONE SUBTLETY: the provenance records the stop where WALKING BEGAN, not
// the intermediate stop the path happened to pass through. Recording the
// intermediate would be truthful about the path and wrong about the journey:
// it would split one walk into a chain of legs, where the closure reports one.
// Carrying the origin through keeps the two strategies' output identical, so
// any difference between them is a real disagreement and not a formatting one.
func (s *Searcher) relaxFootpathsDijkstra(k int, stats *Stats) {
	f := s.feed
	// The drain loop below always empties the heap, so this truncation is
	// provably redundant today -- removing it changes neither answers nor
	// relaxation counts. It stays as one assignment of insurance against a
	// future early exit from that loop, which would otherwise leak entries
	// into the next round. Said plainly rather than left to look load-bearing.
	s.walkHeap = s.walkHeap[:0]
	snapshot := len(s.markedNext)
	for i := 0; i < snapshot; i++ {
		p := s.markedNext[i]
		base := s.tau[k][p]
		if base == gtfs.Invalid {
			continue
		}
		// A seed walks from itself, departing when it was reached.
		s.walkFrom[p] = p
		s.walkDepart[p] = base
		s.pushWalk(walkItem{stop: p, at: base})
	}

	for len(s.walkHeap) > 0 {
		it := s.popWalk()
		// Stale entry: this stop was improved after the entry was pushed, so
		// a fresher entry for it is also in the heap. Cheaper to skip it here
		// than to find and fix the old entry when the improvement happened.
		//
		// This is an OPTIMISATION, not a correctness guard, and the comment
		// says so because the distinction matters when reading the tests. The
		// relaxation pushes on every improvement, which makes it
		// label-correcting: a stale entry can only ever propose an arrival no
		// earlier than the fresh one, so the `cand <` guards reject whatever
		// it proposes, and the fresh entry fixes anything left pessimistic.
		// Deleting this line changes no answer on 1000 queries; it raises
		// footpath edges relaxed per query from 150 to 167.
		if it.at != s.tau[k][it.stop] {
			continue
		}
		origin, departAt := s.walkFrom[it.stop], s.walkDepart[it.stop]
		for _, fp := range f.DirectFootpathsFrom(it.stop) {
			stats.FootpathsRelaxd++
			cand := it.at + fp.Seconds
			// targetBound() is the same target-pruning check the closure
			// strategy makes, kept so the two do identical work for identical
			// reasons. On this network it never actually prunes: removing it
			// leaves the relaxation count at 150. It is cheap and may bite on
			// a denser one, so it stays -- but it is not earning its keep yet.
			if cand < s.tau[k][fp.To] && cand < s.targetBound() {
				s.walkFrom[fp.To] = origin
				s.walkDepart[fp.To] = departAt
				s.improveByWalk(k, fp.To, origin, departAt, cand)
				s.pushWalk(walkItem{stop: fp.To, at: cand})
			}
		}
	}
}

// improveByWalk records that `to` is reached at `arrive` by walking from
// `origin`, which was itself reached at `depart`. Both strategies go through
// here so the label they write cannot drift apart.
func (s *Searcher) improveByWalk(k int, to, origin gtfs.StopIdx, depart, arrive gtfs.Seconds) {
	s.tau[k][to] = arrive
	s.best[to] = arrive
	s.hops[k][to] = hop{
		kind:     hopWalk,
		from:     origin,
		departAt: depart,
		arriveAt: arrive,
	}
	s.mark(to)
}

// walkItem is one entry in the Dijkstra frontier.
type walkItem struct {
	stop gtfs.StopIdx
	at   gtfs.Seconds
}

// The frontier is a plain binary min-heap over arrival time. It is NOT
// container/heap: that needs an interface, which boxes every item and shows up
// as allocations in a hot loop the Phase 6 benchmarks measure at microseconds.
// Twenty lines of sift-up/sift-down keep the search allocation-free.
//
// Its ORDER is a performance property and its COMPLETENESS is a correctness
// one. Scrambling the order costs ~7% more relaxations and changes no answer,
// so the oracle cannot see it; losing an entry loses journeys, so the oracle
// can. See walkheap_internal_test.go, which tests the structure directly.

func (s *Searcher) pushWalk(it walkItem) {
	s.walkHeap = append(s.walkHeap, it)
	i := len(s.walkHeap) - 1
	for i > 0 {
		parent := (i - 1) / 2
		if s.walkHeap[parent].at <= s.walkHeap[i].at {
			break
		}
		s.walkHeap[parent], s.walkHeap[i] = s.walkHeap[i], s.walkHeap[parent]
		i = parent
	}
}

func (s *Searcher) popWalk() walkItem {
	top := s.walkHeap[0]
	last := len(s.walkHeap) - 1
	s.walkHeap[0] = s.walkHeap[last]
	s.walkHeap = s.walkHeap[:last]

	i := 0
	for {
		left, right := 2*i+1, 2*i+2
		small := i
		if left < last && s.walkHeap[left].at < s.walkHeap[small].at {
			small = left
		}
		if right < last && s.walkHeap[right].at < s.walkHeap[small].at {
			small = right
		}
		if small == i {
			return top
		}
		s.walkHeap[i], s.walkHeap[small] = s.walkHeap[small], s.walkHeap[i]
		i = small
	}
}
