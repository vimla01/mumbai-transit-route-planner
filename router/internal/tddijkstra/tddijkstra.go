// Package tddijkstra computes earliest arrival with Dijkstra over a
// time-expanded view of the timetable.
//
// WHY THIS EXISTS: it is the correctness oracle for RAPTOR. The two algorithms
// share only the loaded feed and the change-time rule; they agree on nothing
// else about how to search. So when RAPTOR's best arrival matches this one
// across a thousand random queries, that is real evidence rather than a test
// confirming its own implementation. It is also the honest baseline for the
// Phase 6 benchmark: "RAPTOR is faster" is only a claim worth making against a
// correct alternative on the same data.
//
// THE GRAPH
// Dijkstra needs edge costs that do not depend on arrival time, which a
// timetable violates. The standard fix is to expand time into the graph:
//
//	stop node p        -- "standing at stop p"
//	aboard node (t,i)  -- "on trip t, having just arrived at its i-th stop"
//
//	board    stop p        -> aboard (t,i+1)   at Arrival(t,i+1)
//	         for the earliest trip t of each route calling at p that a
//	         traveller ready at p can catch
//	ride     aboard (t,i)  -> aboard (t,i+1)   at Arrival(t,i+1)
//	alight   aboard (t,i)  -> stop stops[i]    at Arrival(t,i), free
//	walk     stop p        -> stop q           at label + footpath seconds
//
// An aboard node's label is always exactly Arrival(t,i), which is what keeps
// the expansion monotone and Dijkstra valid. Change time is charged only on a
// board edge, never on a ride, so staying on a train through a stop is free --
// matching RAPTOR.
//
// WHY ONLY THE EARLIEST CATCHABLE TRIP PER ROUTE: trips within a route never
// overtake one another (the loader guarantees it by splitting routes that
// would), so the earliest trip a traveller can catch arrives at every later
// stop no later than any subsequent trip. It dominates them, and the rest can
// be skipped without affecting the result.
package tddijkstra

import (
	"container/heap"
	"fmt"

	"lokal/internal/gtfs"
)

// Query is an earliest-arrival request. It intentionally mirrors
// raptor.Query's fields so the oracle test can feed both the same input.
type Query struct {
	Origin      gtfs.StopIdx
	Destination gtfs.StopIdx
	Departure   gtfs.Seconds
	Day         gtfs.Day
}

// Stats records the work done, for the Phase 6 comparison.
type Stats struct {
	NodesSettled int
	EdgesRelaxed int
	PushCount    int
}

type item struct {
	node int32
	time gtfs.Seconds
}

// pq is a min-heap on time. Written out rather than pulled from a library so
// the benchmark measures the algorithm and not somebody's generic container.
type pq []item

func (p pq) Len() int            { return len(p) }
func (p pq) Less(i, j int) bool  { return p[i].time < p[j].time }
func (p pq) Swap(i, j int)       { p[i], p[j] = p[j], p[i] }
func (p *pq) Push(x interface{}) { *p = append(*p, x.(item)) }
func (p *pq) Pop() interface{} {
	old := *p
	n := len(old)
	it := old[n-1]
	*p = old[:n-1]
	return it
}

// Searcher holds reusable scratch space for repeated queries over one feed.
type Searcher struct {
	feed    *gtfs.Feed
	dist    []gtfs.Seconds
	settled []bool
	queue   pq
	// aboardBase is where aboard-node ids begin, immediately after stop nodes.
	aboardBase int32
	// owner maps a flat stop-time index back to the trip that owns it, built
	// lazily by buildOwner.
	owner []gtfs.TripIdx
}

// NewSearcher prepares scratch space for searches over f.
func NewSearcher(f *gtfs.Feed) *Searcher {
	n := int32(f.NumStops())
	total := n + int32(len(f.Arrivals))
	return &Searcher{
		feed:       f,
		dist:       make([]gtfs.Seconds, total),
		settled:    make([]bool, total),
		aboardBase: n,
	}
}

// aboardNode is the node id for "on trip t, just arrived at position pos".
func (s *Searcher) aboardNode(t gtfs.TripIdx, pos int32) int32 {
	return s.aboardBase + s.feed.Trips[t].TimesStart + pos
}

// Search returns the earliest arrival time at the destination, or
// gtfs.Invalid when it cannot be reached.
func (s *Searcher) Search(q Query) (gtfs.Seconds, Stats, error) {
	f := s.feed
	n := gtfs.StopIdx(f.NumStops())
	if q.Origin < 0 || q.Origin >= n {
		return gtfs.Invalid, Stats{}, fmt.Errorf("origin stop %d out of range", q.Origin)
	}
	if q.Destination < 0 || q.Destination >= n {
		return gtfs.Invalid, Stats{}, fmt.Errorf("destination stop %d out of range", q.Destination)
	}

	for i := range s.dist {
		s.dist[i] = gtfs.Invalid
		s.settled[i] = false
	}
	s.queue = s.queue[:0]

	var stats Stats
	target := int32(q.Destination)

	s.dist[q.Origin] = q.Departure
	heap.Push(&s.queue, item{node: int32(q.Origin), time: q.Departure})
	stats.PushCount++

	for s.queue.Len() > 0 {
		cur := heap.Pop(&s.queue).(item)
		if s.settled[cur.node] {
			continue
		}
		s.settled[cur.node] = true
		stats.NodesSettled++

		if cur.node == target {
			return cur.time, stats, nil
		}

		if cur.node < s.aboardBase {
			s.expandStop(gtfs.StopIdx(cur.node), cur.time, q, &stats)
		} else {
			s.expandAboard(cur.node-s.aboardBase, cur.time, &stats)
		}
	}
	return gtfs.Invalid, stats, nil
}

// expandStop relaxes the board and walk edges leaving a stop.
func (s *Searcher) expandStop(p gtfs.StopIdx, now gtfs.Seconds, q Query, stats *Stats) {
	f := s.feed

	// Boarding needs the change time, which is zero only at the origin.
	ready := now + f.ChangeTime(p, q.Origin)
	routes, positions := f.RoutesAt(p)
	for i, r := range routes {
		pos := positions[i]
		last := f.Routes[r].NumStops() - 1
		if pos >= last {
			continue // nowhere further to ride on this route
		}
		stats.EdgesRelaxed++
		ti := f.EarliestTrip(r, pos, ready, q.Day)
		if ti < 0 {
			continue
		}
		t := f.RouteTripSlice(r)[ti]
		s.relax(s.aboardNode(t, pos+1), f.Arrival(t, pos+1), stats)
	}

	for _, fp := range f.FootpathsFrom(p) {
		stats.EdgesRelaxed++
		s.relax(int32(fp.To), now+fp.Seconds, stats)
	}
}

// expandAboard relaxes the ride and alight edges leaving an aboard node.
func (s *Searcher) expandAboard(stopTimeIdx int32, now gtfs.Seconds, stats *Stats) {
	f := s.feed
	t, pos, ok := s.locate(stopTimeIdx)
	if !ok {
		return
	}
	route := f.Routes[f.Trips[t].Route]
	stops := f.RouteStops[route.StopsStart:route.StopsEnd]

	// Alight: free, and lands at exactly this arrival time.
	stats.EdgesRelaxed++
	s.relax(int32(stops[pos]), now, stats)

	// Ride on to the next stop, if there is one.
	if pos+1 < route.NumStops() {
		stats.EdgesRelaxed++
		s.relax(s.aboardNode(t, pos+1), f.Arrival(t, pos+1), stats)
	}
}

func (s *Searcher) relax(node int32, at gtfs.Seconds, stats *Stats) {
	if s.settled[node] || at >= s.dist[node] {
		return
	}
	s.dist[node] = at
	heap.Push(&s.queue, item{node: node, time: at})
	stats.PushCount++
}

// locate maps a flat stop-time index back to its (trip, position).
//
// The reverse map is built lazily on first use because most queries settle
// only a fraction of the aboard nodes, but every query that touches one needs
// the whole map; a binary search over trip offsets would cost a log factor on
// the hottest path in the oracle.
func (s *Searcher) locate(stopTimeIdx int32) (gtfs.TripIdx, int32, bool) {
	if s.owner == nil {
		s.buildOwner()
	}
	if stopTimeIdx < 0 || int(stopTimeIdx) >= len(s.owner) {
		return 0, 0, false
	}
	t := s.owner[stopTimeIdx]
	return t, stopTimeIdx - s.feed.Trips[t].TimesStart, true
}

func (s *Searcher) buildOwner() {
	f := s.feed
	s.owner = make([]gtfs.TripIdx, len(f.Arrivals))
	for ti := range f.Trips {
		t := gtfs.TripIdx(ti)
		n := f.Routes[f.Trips[t].Route].NumStops()
		start := f.Trips[t].TimesStart
		for pos := int32(0); pos < n; pos++ {
			s.owner[start+pos] = t
		}
	}
}

// EarliestArrival is a convenience wrapper that allocates a Searcher per call.
// Use a Searcher directly in hot loops.
func EarliestArrival(f *gtfs.Feed, q Query) (gtfs.Seconds, Stats, error) {
	return NewSearcher(f).Search(q)
}
