package walk

import "math"

// An experiment, kept because its result is the interesting part.
//
// Profiling put nodeHeap.pop at ~20% of server CPU even after the 4-ary
// rewrite, and the textbook answer to "the priority queue is the bottleneck
// and the weights are integers" is Dial's algorithm: one bucket per distance
// value, so insert and extract-min are O(1) and there is no comparison tree
// at all.
//
// WHY IT DOES NOT WIN HERE, which the benchmark below confirms. Dial's cost
// is O(m + D/w): it pays for every bucket it SCANS, empty or not, where D is
// the distance range covered and w the bucket width. That is a good trade
// when many nodes are packed into a small range of integer weights. This
// graph is the opposite. Edge lengths are centimetre-precise and a search
// covers kilometres, so at lossless width a search scans ~1.4 million buckets
// to settle ~11,700 nodes -- 122 scans per useful pop. Widening the buckets
// fixes the ratio and loses exactness, which is not a trade this project can
// make: the oracle asserts A* and Dijkstra agree exactly, and walking
// distances are shown to users.
//
// So this is measured, reported in docs/LOAD_TESTING.md, and not wired into
// the request path. See bucketDijkstra's benchmark in bench_test.go.

// bucketQueue is Dial's priority queue over integer centimetre distances.
//
// It is circular: a bucket holds every pending node whose tentative distance
// is congruent to its index, modulo the span. The span must exceed the
// largest edge, because that is the furthest ahead of the current scan
// position any relaxation can place a node -- so no two live distances ever
// collide in one bucket.
type bucketQueue struct {
	// edgeCm is EdgeMetres quantised to integer centimetres. The exporter
	// writes metres to two decimals, so this is lossless against the source
	// rather than a further approximation -- the agreement test measures the
	// residual at 0.1 mm. It lives here rather than on Graph so the request
	// path pays neither the 650 KB nor the startup pass for an experiment it
	// never runs.
	edgeCm []int32

	head   []int32 // first node in each bucket, or NoNode
	bstamp []int32 // generation per bucket, so reset is a counter bump
	next   []int32 // intrusive doubly-linked chain, one slot per graph node
	prev   []int32
	inB    []int32 // which bucket a node currently sits in, or NoNode
	nstamp []int32 // generation per node
	gen    int32
	span   int32
	cur    int32 // current scan position, in centimetres
	n      int   // live entries, so the scan knows when to stop
}

func newBucketQueue(g *Graph) *bucketQueue {
	edgeCm := make([]int32, len(g.EdgeMetres))
	var maxEdge int32
	for i, m := range g.EdgeMetres {
		cm := int32(math.Round(float64(m) * 100))
		edgeCm[i] = cm
		if cm > maxEdge {
			maxEdge = cm
		}
	}
	span := maxEdge + 1
	n := g.NumNodes()
	return &bucketQueue{
		edgeCm: edgeCm,
		head:   make([]int32, span),
		bstamp: make([]int32, span),
		next:   make([]int32, n),
		prev:   make([]int32, n),
		inB:    make([]int32, n),
		nstamp: make([]int32, n),
		span:   span,
	}
}

func (q *bucketQueue) reset() {
	q.gen++
	q.cur = 0
	q.n = 0
}

// queued reports whether node is currently in a bucket for this generation.
func (q *bucketQueue) queued(node int32) bool {
	return q.nstamp[node] == q.gen && q.inB[node] != NoNode
}

func (q *bucketQueue) unlink(node int32) {
	b := q.inB[node]
	p, nx := q.prev[node], q.next[node]
	if p == NoNode {
		q.head[b] = nx
	} else {
		q.next[p] = nx
	}
	if nx != NoNode {
		q.prev[nx] = p
	}
	q.inB[node] = NoNode
	q.n--
}

// push inserts node, or moves it down if it is already queued.
//
// A real decrease-key rather than the usual lazy-deletion trick, because the
// chain is intrusive: one next/prev slot per NODE, not per entry, so a node
// cannot sit in two buckets at once. Allowing duplicates would corrupt both
// chains -- which is exactly the bug the agreement test caught.
func (q *bucketQueue) push(node int32, distCm int32) {
	if q.queued(node) {
		q.unlink(node)
	}
	q.nstamp[node] = q.gen
	b := distCm % q.span
	if q.bstamp[b] != q.gen {
		q.bstamp[b] = q.gen
		q.head[b] = NoNode
	}
	nx := q.head[b]
	q.next[node] = nx
	q.prev[node] = NoNode
	if nx != NoNode {
		q.prev[nx] = node
	}
	q.head[b] = node
	q.inB[node] = b
	q.n++
}

// pop returns the node with the smallest tentative distance.
//
// Every live node lies in [cur, cur+span), because nothing is ever pushed
// behind the scan and no edge is longer than span -- so while anything is
// queued, a non-empty bucket is always found within one lap. The cost of the
// laps themselves is the whole story: this loop advances one centimetre at a
// time.
func (q *bucketQueue) pop() (int32, bool) {
	for q.n > 0 {
		b := q.cur % q.span
		if q.bstamp[b] == q.gen && q.head[b] != NoNode {
			node := q.head[b]
			q.unlink(node)
			return node, true
		}
		q.cur++
	}
	return NoNode, false
}

// bucketDijkstra is Dijkstra over integer centimetres, using the bucket queue
// instead of the binary/4-ary heap. It exists to be benchmarked against
// Searcher.Dijkstra on identical pairs, not to be used.
func (s *Searcher) bucketDijkstra(q *bucketQueue, from, to int32) (float64, Stats, bool) {
	var stats Stats
	if from < 0 || to < 0 || int(from) >= s.g.NumNodes() || int(to) >= s.g.NumNodes() {
		return 0, stats, false
	}
	if from == to {
		return 0, stats, true
	}
	s.reset()
	q.reset()

	s.setDistance(from, 0)
	q.push(from, 0)
	stats.PushCount++

	for {
		cur, ok := q.pop()
		if !ok {
			break
		}
		if s.settled(cur) {
			continue
		}
		s.done[cur] = true
		stats.NodesSettled++
		if cur == to {
			return s.distance(to) / 100, stats, true
		}

		base := int32(s.distance(cur))
		lo, hi := s.g.EdgeStart[cur], s.g.EdgeStart[cur+1]
		for e := lo; e < hi; e++ {
			nextNode := s.g.EdgeTarget[e]
			stats.EdgesRelaxed++
			if s.settled(nextNode) {
				continue
			}
			cand := base + q.edgeCm[e]
			if float64(cand) < s.distance(nextNode) {
				s.setDistance(nextNode, float64(cand))
				q.push(nextNode, cand)
				stats.PushCount++
			}
		}
	}
	return 0, stats, false
}
