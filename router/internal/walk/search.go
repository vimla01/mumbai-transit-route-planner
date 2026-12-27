package walk

import "math"

// Stats records the work a walk search did, for the Phase 6 comparison.
type Stats struct {
	NodesSettled int // popped from the queue and finalised
	EdgesRelaxed int
	PushCount    int
}

// Searcher holds reusable scratch for repeated searches over one graph.
//
// Clearing a 100,000-entry distance array per query would cost more than most
// queries, so entries carry a generation stamp instead: a value is only
// believed when its stamp matches the current search. Resetting is then a
// single counter increment.
type Searcher struct {
	g     *Graph
	dist  []float64
	stamp []int32
	done  []bool
	gen   int32
	heap  nodeHeap
}

// NewSearcher prepares scratch space for searches over g.
func NewSearcher(g *Graph) *Searcher {
	n := g.NumNodes()
	return &Searcher{
		g:     g,
		dist:  make([]float64, n),
		stamp: make([]int32, n),
		done:  make([]bool, n),
	}
}

func (s *Searcher) reset() {
	s.gen++
	s.heap = s.heap[:0]
}

func (s *Searcher) distance(n int32) float64 {
	if s.stamp[n] != s.gen {
		return math.Inf(1)
	}
	return s.dist[n]
}

func (s *Searcher) settled(n int32) bool {
	return s.stamp[n] == s.gen && s.done[n]
}

func (s *Searcher) setDistance(n int32, d float64) {
	s.stamp[n] = s.gen
	s.dist[n] = d
	s.done[n] = false
}

// AStar returns the walking distance in metres from `from` to `to`.
//
// The heuristic is ChordM, the straight line through the sphere to the target.
// It is CONSISTENT, and therefore admissible: an edge's stored length is the
// geodesic length of the street geometry, which is never shorter than the
// great-circle distance between its endpoints, which in turn is never shorter
// than the chord. So no path can be shorter than the chord to the target.
// Admissibility is what makes A* return the true shortest path rather than
// merely a good one -- an over-estimating heuristic would be faster and
// sometimes wrong. The full argument is on ChordM in graph.go.
func (s *Searcher) AStar(from, to int32) (float64, Stats, bool) {
	return s.search(from, to, true)
}

// Dijkstra is the same search with the heuristic switched off.
//
// WHY IT SHARES A* 's LOOP: the point of keeping both is to measure what the
// heuristic buys. If they had separate implementations the comparison would
// also be measuring the difference between two pieces of code. Here the only
// difference is whether h is added, so the node counts attribute cleanly to
// the heuristic.
func (s *Searcher) Dijkstra(from, to int32) (float64, Stats, bool) {
	return s.search(from, to, false)
}

func (s *Searcher) search(from, to int32, useHeuristic bool) (float64, Stats, bool) {
	var stats Stats
	if from < 0 || to < 0 || int(from) >= s.g.NumNodes() || int(to) >= s.g.NumNodes() {
		return 0, stats, false
	}
	if from == to {
		return 0, stats, true
	}
	s.reset()

	h := func(n int32) float64 {
		if !useHeuristic {
			return 0
		}
		return s.g.ChordM(n, to)
	}

	s.setDistance(from, 0)
	s.heap.push(node{id: from, priority: h(from)})
	stats.PushCount++

	for len(s.heap) > 0 {
		cur := s.heap.pop()
		if s.settled(cur.id) {
			continue
		}
		s.done[cur.id] = true
		stats.NodesSettled++

		if cur.id == to {
			return s.distance(to), stats, true
		}

		base := s.distance(cur.id)
		lo, hi := s.g.EdgeStart[cur.id], s.g.EdgeStart[cur.id+1]
		for e := lo; e < hi; e++ {
			next := s.g.EdgeTarget[e]
			stats.EdgesRelaxed++
			if s.settled(next) {
				continue
			}
			cand := base + float64(s.g.EdgeMetres[e])
			if cand < s.distance(next) {
				s.setDistance(next, cand)
				s.heap.push(node{id: next, priority: cand + h(next)})
				stats.PushCount++
			}
		}
	}
	return 0, stats, false
}

// ToTargets runs one Dijkstra from `from` and reports the distance to each
// target it can reach within maxDistM.
//
// For k targets this beats k separate A* searches, because one expansion
// serves them all. The planner still uses A* per candidate station (that is
// what Phase 4 specifies), and the tests use this to check every A* result at
// once -- two routines agreeing on 100 distances is a better check than
// either agreeing with my expectations.
func (s *Searcher) ToTargets(from int32, targets []int32, maxDistM float64) (map[int32]float64, Stats) {
	var stats Stats
	out := make(map[int32]float64, len(targets))
	if from < 0 || int(from) >= s.g.NumNodes() || len(targets) == 0 {
		return out, stats
	}
	want := make(map[int32]bool, len(targets))
	for _, t := range targets {
		if t >= 0 && int(t) < s.g.NumNodes() {
			want[t] = true
		}
	}
	if want[from] {
		out[from] = 0
		delete(want, from)
	}
	if len(want) == 0 {
		return out, stats
	}

	s.reset()
	s.setDistance(from, 0)
	s.heap.push(node{id: from, priority: 0})
	stats.PushCount++

	for len(s.heap) > 0 && len(want) > 0 {
		cur := s.heap.pop()
		if s.settled(cur.id) {
			continue
		}
		base := s.distance(cur.id)
		// Everything still queued is at least this far, so once the frontier
		// passes the cutoff no remaining target can be within it.
		if base > maxDistM {
			break
		}
		s.done[cur.id] = true
		stats.NodesSettled++

		if want[cur.id] {
			out[cur.id] = base
			delete(want, cur.id)
		}

		lo, hi := s.g.EdgeStart[cur.id], s.g.EdgeStart[cur.id+1]
		for e := lo; e < hi; e++ {
			next := s.g.EdgeTarget[e]
			stats.EdgesRelaxed++
			if s.settled(next) {
				continue
			}
			cand := base + float64(s.g.EdgeMetres[e])
			if cand > maxDistM {
				continue
			}
			if cand < s.distance(next) {
				s.setDistance(next, cand)
				s.heap.push(node{id: next, priority: cand})
				stats.PushCount++
			}
		}
	}
	return out, stats
}

// ---- heap ----
//
// Written out rather than using container/heap so the hot loop has no
// interface dispatch; the benchmark should measure the search, not boxing.
//
// WHY FOUR CHILDREN AND NOT TWO. Profiling the API under load put pop() at
// 21% of all server CPU, which makes the heap's memory behaviour worth caring
// about rather than just its comparison count.
//
// A node is 16 bytes, so a 4-ary heap's four children are 64 contiguous bytes
// -- exactly one cache line. Sifting down therefore touches one line per
// level instead of two scattered ones, and there are half as many levels,
// because the tree is log4(n) deep rather than log2(n). The comparison count
// barely moves: four children cost three comparisons to find the smallest
// against a binary heap's one, but over half the depth. The win is cache
// traffic, not arithmetic -- which is why the arity is a constant that can be
// set back to 2 and re-measured rather than a number asserted to be best.
//
// Both sift loops use the "hole" method: the value being moved is held in a
// register and each level writes one element, instead of swapping (two writes
// per level) and re-reading what was just written.
const heapArity = 4

type node struct {
	id       int32
	priority float64
}

type nodeHeap []node

func (h *nodeHeap) push(n node) {
	*h = append(*h, n)
	s := *h
	i := len(s) - 1
	for i > 0 {
		parent := (i - 1) / heapArity
		if s[parent].priority <= n.priority {
			break
		}
		s[i] = s[parent]
		i = parent
	}
	s[i] = n
}

func (h *nodeHeap) pop() node {
	s := *h
	top := s[0]
	last := len(s) - 1
	*h = s[:last]
	if last == 0 {
		return top
	}
	// The last element is re-inserted from the root downwards. Holding it
	// here rather than writing it to s[0] first is what makes this the hole
	// method: it is written exactly once, at the end.
	moved := s[last]
	s = s[:last]

	i := 0
	for {
		first := heapArity*i + 1
		if first >= last {
			break
		}
		end := first + heapArity
		if end > last {
			end = last
		}
		// Scan the contiguous run of children for the smallest.
		small := first
		best := s[first].priority
		for c := first + 1; c < end; c++ {
			if s[c].priority < best {
				small, best = c, s[c].priority
			}
		}
		if best >= moved.priority {
			break
		}
		s[i] = s[small]
		i = small
	}
	s[i] = moved
	return top
}
