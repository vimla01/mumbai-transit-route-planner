// Package raptor implements RAPTOR: Round-bAsed Public Transit Optimized
// Router (Delling, Pajor, Werneck).
//
// WHY RAPTOR RATHER THAN DIJKSTRA
// A timetable is not a static graph. The cost of "travel from Andheri to
// Bandra" depends on when you arrive at Andheri, because you catch a different
// train. Dijkstra copes with that only by expanding a time-dependent or
// time-expanded graph, which is large and slow. RAPTOR drops the graph
// entirely: it works in ROUNDS, where round k holds the earliest arrival at
// every stop using at most k trips. Each round scans every route that touches
// a stop improved in the previous round, walking that route's stop array once.
// No priority queue, no graph, and a natural answer to "fastest with at most
// one change", which is what people actually ask for.
//
// THE ROUND INVARIANT
// After round k, tau[k][p] is the earliest arrival at p using at most k trips.
// Boarding decisions in round k read tau[k-1], never tau[k]. That is not a
// detail: reading tau[k] would let one round chain unlimited trips, and the
// transfer counts (and so the Pareto set) would be meaningless.
package raptor

import (
	"fmt"

	"lokal/internal/gtfs"
)

// DefaultMaxRounds caps the search at four changes. Mumbai's suburban network
// is a handful of mostly parallel lines; journeys needing more than four
// changes do not exist in practice, and the cap bounds the work per query.
const DefaultMaxRounds = 5

// Query is a single earliest-arrival request.
type Query struct {
	Origin      gtfs.StopIdx
	Destination gtfs.StopIdx
	Departure   gtfs.Seconds
	Day         gtfs.Day
	// MaxRounds is the maximum number of trips a journey may use.
	// Zero means DefaultMaxRounds.
	MaxRounds int
}

// LegKind distinguishes riding a train from walking between stops.
type LegKind uint8

const (
	LegRide LegKind = iota
	LegWalk
)

func (k LegKind) String() string {
	if k == LegWalk {
		return "walk"
	}
	return "ride"
}

// Leg is one continuous part of a journey.
type Leg struct {
	Kind     LegKind
	From, To gtfs.StopIdx
	DepartAt gtfs.Seconds
	ArriveAt gtfs.Seconds

	// Ride legs only.
	Trip  gtfs.TripIdx
	Route gtfs.RouteIdx
	// Intermediate holds the stops passed through between From and To,
	// exclusive of both, in travel order.
	Intermediate []gtfs.StopIdx
}

// Journey is one complete itinerary.
type Journey struct {
	Legs      []Leg
	Departure gtfs.Seconds
	Arrival   gtfs.Seconds
	// Transfers is the number of train-to-train changes, i.e. ride legs minus
	// one. A walk-only journey has no transfers.
	Transfers int
	// Trips is the number of ride legs, which is the RAPTOR round that found
	// this journey.
	Trips int
	// WalkSeconds is the total time spent walking on footpaths.
	WalkSeconds gtfs.Seconds
}

// Stats records the work a search did, for the Phase 6 benchmarks.
type Stats struct {
	Rounds          int
	RoutesScanned   int
	StopsVisited    int
	TripBoardings   int
	FootpathsRelaxd int
}

// Result is the Pareto set of journeys plus the search's statistics.
type Result struct {
	// Journeys are Pareto-optimal on (arrival time, number of trips), ordered
	// by increasing number of trips. The first is the fewest-changes option
	// and the last is normally the fastest.
	Journeys []Journey
	Stats    Stats
}

// Fastest returns the earliest-arriving journey, and false if none was found.
func (r Result) Fastest() (Journey, bool) {
	best, ok := Journey{Arrival: gtfs.Invalid}, false
	for _, j := range r.Journeys {
		if j.Arrival < best.Arrival {
			best, ok = j, true
		}
	}
	return best, ok
}

// FewestTransfers returns the journey with the fewest changes.
func (r Result) FewestTransfers() (Journey, bool) {
	if len(r.Journeys) == 0 {
		return Journey{}, false
	}
	return r.Journeys[0], true
}

// hop records how a stop label was reached, so a journey can be rebuilt.
type hopKind uint8

const (
	hopNone hopKind = iota
	hopOrigin
	hopRide
	hopWalk
)

type hop struct {
	kind                hopKind
	trip                gtfs.TripIdx
	route               gtfs.RouteIdx
	boardPos, alightPos int32
	from                gtfs.StopIdx
	departAt            gtfs.Seconds
	arriveAt            gtfs.Seconds
}

// Searcher holds the scratch space for repeated searches over one feed.
//
// WHY REUSE: a query allocates arrays proportional to rounds x stops. Doing
// that per request would make allocation, not routing, the dominant cost in a
// benchmark. A Searcher is NOT safe for concurrent use; the feed behind it is
// read-only, so Phase 5 keeps a sync.Pool of Searchers over one shared Feed.
type Searcher struct {
	feed *gtfs.Feed

	tau  [][]gtfs.Seconds // tau[k][p]: earliest arrival at p with <= k trips
	hops [][]hop          // provenance, same shape as tau
	best []gtfs.Seconds   // best[p]: earliest arrival at p over all rounds

	marked     []gtfs.StopIdx
	markedNext []gtfs.StopIdx
	inMarked   []bool

	queueRoute []gtfs.RouteIdx // routes to scan this round
	queuePos   []int32         // earliest boarding position per queued route
	queuedAt   []int32         // per-route position, or -1 when not queued
	rounds     int
}

// NewSearcher prepares scratch space for searches over f.
func NewSearcher(f *gtfs.Feed) *Searcher {
	return &Searcher{feed: f}
}

func (s *Searcher) resize(maxRounds int) {
	n := s.feed.NumStops()
	if s.rounds < maxRounds+1 || len(s.best) != n {
		s.tau = make([][]gtfs.Seconds, maxRounds+1)
		s.hops = make([][]hop, maxRounds+1)
		for k := range s.tau {
			s.tau[k] = make([]gtfs.Seconds, n)
			s.hops[k] = make([]hop, n)
		}
		s.best = make([]gtfs.Seconds, n)
		s.inMarked = make([]bool, n)
		s.queuedAt = make([]int32, len(s.feed.Routes))
		s.rounds = maxRounds + 1
	}
	for k := 0; k <= maxRounds; k++ {
		for p := range s.tau[k] {
			s.tau[k][p] = gtfs.Invalid
			s.hops[k][p] = hop{}
		}
	}
	for p := range s.best {
		s.best[p] = gtfs.Invalid
		s.inMarked[p] = false
	}
	for r := range s.queuedAt {
		s.queuedAt[r] = -1
	}
	s.marked = s.marked[:0]
	s.markedNext = s.markedNext[:0]
}

func (s *Searcher) mark(p gtfs.StopIdx) {
	if !s.inMarked[p] {
		s.inMarked[p] = true
		s.markedNext = append(s.markedNext, p)
	}
}

// rotate promotes the stops improved during this round to be the next round's
// frontier. Keeping this in one place matters: an earlier version swapped the
// buffers by hand before relaxing footpaths, so the relaxation read an empty
// frontier and walking from the origin silently never happened.
func (s *Searcher) rotate() {
	for _, p := range s.markedNext {
		s.inMarked[p] = false
	}
	s.marked, s.markedNext = s.markedNext, s.marked[:0]
}

// Search runs RAPTOR and returns the Pareto set of journeys.
func (s *Searcher) Search(q Query) (Result, error) {
	f := s.feed
	n := gtfs.StopIdx(f.NumStops())
	if q.Origin < 0 || q.Origin >= n {
		return Result{}, fmt.Errorf("origin stop %d out of range", q.Origin)
	}
	if q.Destination < 0 || q.Destination >= n {
		return Result{}, fmt.Errorf("destination stop %d out of range", q.Destination)
	}
	maxRounds := q.MaxRounds
	if maxRounds <= 0 {
		maxRounds = DefaultMaxRounds
	}
	s.resize(maxRounds)

	var stats Stats

	// ---- round 0: we are at the origin, and can walk from it ----
	// The origin is marked so round 1 boards there, and footpaths are relaxed
	// straight away so a journey may begin on foot.
	s.tau[0][q.Origin] = q.Departure
	s.best[q.Origin] = q.Departure
	s.hops[0][q.Origin] = hop{kind: hopOrigin, arriveAt: q.Departure}
	s.mark(q.Origin)
	s.relaxFootpaths(0, q, &stats)
	s.rotate()

	// ---- rounds 1..maxRounds ----
	used := 0
	for k := 1; k <= maxRounds; k++ {
		// A round starts from the previous round's labels: a journey with at
		// most k trips includes every journey with at most k-1.
		copy(s.tau[k], s.tau[k-1])
		copy(s.hops[k], s.hops[k-1])

		// Collect the routes touching any improved stop, remembering the
		// earliest position at which we could board each one.
		s.queueRoute = s.queueRoute[:0]
		s.queuePos = s.queuePos[:0]
		for _, p := range s.marked {
			routes, positions := f.RoutesAt(p)
			for i, r := range routes {
				pos := positions[i]
				if at := s.queuedAt[r]; at < 0 {
					s.queuedAt[r] = int32(len(s.queueRoute))
					s.queueRoute = append(s.queueRoute, r)
					s.queuePos = append(s.queuePos, pos)
				} else if pos < s.queuePos[at] {
					s.queuePos[at] = pos
				}
			}
		}

		for i, r := range s.queueRoute {
			s.scanRoute(k, r, s.queuePos[i], q, &stats)
			s.queuedAt[r] = -1
		}
		stats.RoutesScanned += len(s.queueRoute)

		s.relaxFootpaths(k, q, &stats)
		s.rotate()
		used = k
		if len(s.marked) == 0 {
			// Nothing improved, so no later round can improve anything either.
			break
		}
	}
	stats.Rounds = used

	return Result{Journeys: s.collect(q, used), Stats: stats}, nil
}

// scanRoute walks one route once, riding the earliest catchable trip and
// boarding an earlier one whenever a stop makes that possible.
func (s *Searcher) scanRoute(k int, r gtfs.RouteIdx, startPos int32, q Query, stats *Stats) {
	f := s.feed
	route := f.Routes[r]
	stops := f.RouteStops[route.StopsStart:route.StopsEnd]
	trips := f.RouteTripSlice(r)

	currentTrip := int32(-1) // index into trips, -1 = not aboard
	boardPos := int32(-1)

	for pos := startPos; pos < int32(len(stops)); pos++ {
		p := stops[pos]
		stats.StopsVisited++

		if currentTrip >= 0 {
			t := trips[currentTrip]
			arr := f.Arrival(t, pos)
			// Target pruning: an arrival that cannot beat what we already know
			// about this stop, or about the destination, can never contribute
			// to an answer, so it is not worth propagating.
			limit := s.best[p]
			if s.best[q.Destination] < limit {
				limit = s.best[q.Destination]
			}
			if arr < limit {
				s.tau[k][p] = arr
				s.best[p] = arr
				s.hops[k][p] = hop{
					kind:      hopRide,
					trip:      t,
					route:     r,
					boardPos:  boardPos,
					alightPos: pos,
					from:      stops[boardPos],
					departAt:  f.Departure(t, boardPos),
					arriveAt:  arr,
				}
				s.mark(p)
			}
		}

		// Could we board something earlier here? Note tau[k-1], not tau[k]:
		// boarding must consume a round.
		prev := s.tau[k-1][p]
		if prev == gtfs.Invalid {
			continue
		}
		ready := prev + f.ChangeTime(p, q.Origin)
		if currentTrip < 0 || ready <= f.Departure(trips[currentTrip], pos) {
			if ti := f.EarliestTrip(r, pos, ready, q.Day); ti >= 0 && ti != currentTrip {
				currentTrip = ti
				boardPos = pos
				stats.TripBoardings++
			}
		}
	}
}

// relaxFootpaths walks from every stop improved this round.
//
// It reads a SNAPSHOT of the newly marked stops and does not chain: a stop
// reached by walking is not itself used as a walk origin in the same pass.
// That is why the footpath set must be transitively closed (see
// docs/DATA_SOURCES.md 8.3) -- without closure, a two-leg walk would be
// deferred to the next round and counted as a trip the traveller never took.
func (s *Searcher) relaxFootpaths(k int, q Query, stats *Stats) {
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
			if cand < s.tau[k][fp.To] && cand < s.best[q.Destination] {
				s.tau[k][fp.To] = cand
				s.best[fp.To] = cand
				s.hops[k][fp.To] = hop{
					kind:     hopWalk,
					from:     p,
					departAt: base,
					arriveAt: cand,
				}
				s.mark(fp.To)
			}
		}
	}
}

// collect turns the per-round labels at the destination into a Pareto set.
//
// A journey is kept only when its round strictly improves on every earlier
// round: more trips for the same or a later arrival is never worth offering.
func (s *Searcher) collect(q Query, usedRounds int) []Journey {
	var out []Journey
	bestSoFar := gtfs.Invalid
	for k := 0; k <= usedRounds; k++ {
		arr := s.tau[k][q.Destination]
		if arr == gtfs.Invalid || arr >= bestSoFar {
			continue
		}
		bestSoFar = arr
		j, err := s.reconstruct(q, k)
		if err != nil {
			continue
		}
		out = append(out, j)
	}
	return out
}

// reconstruct walks the hop labels backwards from the destination.
func (s *Searcher) reconstruct(q Query, k int) (Journey, error) {
	f := s.feed
	var legs []Leg
	p := q.Destination
	round := k

	// A journey cannot have more legs than rounds plus one walk per round,
	// so this bound simply refuses to loop forever on a corrupt label.
	for step := 0; step <= 2*(k+1)+2; step++ {
		h := s.hops[round][p]
		switch h.kind {
		case hopOrigin:
			reverse(legs)
			return finish(legs, q), nil

		case hopWalk:
			legs = append(legs, Leg{
				Kind:     LegWalk,
				From:     h.from,
				To:       p,
				DepartAt: h.departAt,
				ArriveAt: h.arriveAt,
			})
			p = h.from
			// Walking happens inside a round, so the round does not change.

		case hopRide:
			route := f.Routes[h.route]
			stops := f.RouteStops[route.StopsStart:route.StopsEnd]
			var mid []gtfs.StopIdx
			if h.alightPos > h.boardPos+1 {
				mid = append(mid, stops[h.boardPos+1:h.alightPos]...)
			}
			legs = append(legs, Leg{
				Kind:         LegRide,
				From:         h.from,
				To:           p,
				DepartAt:     h.departAt,
				ArriveAt:     h.arriveAt,
				Trip:         h.trip,
				Route:        h.route,
				Intermediate: mid,
			})
			p = h.from
			round--
			if round < 0 {
				return Journey{}, fmt.Errorf("ran out of rounds rebuilding the journey")
			}

		default:
			return Journey{}, fmt.Errorf("no label for stop %d in round %d", p, round)
		}
	}
	return Journey{}, fmt.Errorf("journey reconstruction did not terminate")
}

func finish(legs []Leg, q Query) Journey {
	j := Journey{Legs: legs, Departure: q.Departure}
	rides := 0
	for _, l := range legs {
		if l.Kind == LegRide {
			rides++
		} else {
			j.WalkSeconds += l.ArriveAt - l.DepartAt
		}
	}
	j.Trips = rides
	j.Transfers = rides - 1
	if j.Transfers < 0 {
		j.Transfers = 0
	}
	if len(legs) > 0 {
		j.Arrival = legs[len(legs)-1].ArriveAt
		j.Departure = legs[0].DepartAt
	}
	return j
}

func reverse(legs []Leg) {
	for i, k := 0, len(legs)-1; i < k; i, k = i+1, k-1 {
		legs[i], legs[k] = legs[k], legs[i]
	}
}
