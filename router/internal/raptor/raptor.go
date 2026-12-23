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

// Access is a stop reachable on foot from an address, with the walking time
// to get there (for an origin) or away from it (for a destination).
type Access struct {
	Stop    gtfs.StopIdx
	Seconds gtfs.Seconds
}

// Query is a single earliest-arrival request.
//
// There are two ways to say where a journey begins and ends. For a
// stop-to-stop query, set Origin and Destination. For an address-to-address
// query, set From and To to the stops reachable on foot from each address,
// each with its walking time; those override Origin and Destination.
//
// WHY MULTI-SOURCE IS INSIDE RAPTOR AND NOT A WRAPPER
// Running one search per candidate station and taking the best would give the
// right answer but do k times the work, and it would break target pruning:
// each search would prune against its own destination arrival rather than the
// best found across all of them. Feeding every access stop in as a round-0
// label lets one search do it, which is what the RAPTOR paper's
// "multi-criteria initialisation" is for.
type Query struct {
	Origin      gtfs.StopIdx
	Destination gtfs.StopIdx
	From        []Access
	To          []Access
	Departure   gtfs.Seconds
	Day         gtfs.Day
	// MaxRounds is the maximum number of trips a journey may use.
	// Zero means DefaultMaxRounds.
	MaxRounds int
}

// sources returns the round-0 labels this query starts from.
func (q Query) sources() []Access {
	if len(q.From) > 0 {
		return q.From
	}
	return []Access{{Stop: q.Origin, Seconds: 0}}
}

// targets returns the stops that count as arriving, with their egress walks.
func (q Query) targets() []Access {
	if len(q.To) > 0 {
		return q.To
	}
	return []Access{{Stop: q.Destination, Seconds: 0}}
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
	// WalkSeconds is the total time spent walking on footpaths between stops.
	// It excludes the street access and egress walks below.
	WalkSeconds gtfs.Seconds

	// AccessStop is the stop this journey boarded from, and AccessSeconds the
	// street walk to reach it. Both are zero-valued for a stop-to-stop query.
	AccessStop    gtfs.StopIdx
	AccessSeconds gtfs.Seconds
	// EgressStop is the stop this journey ended at, and EgressSeconds the
	// street walk from there to the destination address.
	EgressStop    gtfs.StopIdx
	EgressSeconds gtfs.Seconds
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
	access              gtfs.Seconds // hopOrigin only: the street walk in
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

	// zeroChange marks stops where no interchange time is charged: the stops
	// a journey starts from. A traveller standing at the origin, or arriving
	// on foot from the street, has not yet begun a transfer.
	zeroChange []bool
	// targets is this query's egress set, cached for the pruning bound.
	targets []Access
}

// changeTime is the interchange time charged before boarding at p.
//
// This mirrors gtfs.Feed.ChangeTime but over a SET of change-free stops
// rather than a single origin, because an address-to-address query has one
// per access station. For a stop-to-stop query the set holds exactly the
// origin, so the two agree exactly -- which is what keeps the correctness
// oracle comparing like with like.
func (s *Searcher) changeTime(p gtfs.StopIdx) gtfs.Seconds {
	if s.zeroChange[p] {
		return 0
	}
	return s.feed.MinTransfer[p]
}

// targetBound is the best arrival at the destination found so far, including
// each target's egress walk. Target pruning compares against this.
func (s *Searcher) targetBound() gtfs.Seconds {
	bound := gtfs.Invalid
	for _, t := range s.targets {
		if s.best[t.Stop] == gtfs.Invalid {
			continue
		}
		if v := s.best[t.Stop] + t.Seconds; v < bound {
			bound = v
		}
	}
	return bound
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
		s.zeroChange = make([]bool, n)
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
		s.zeroChange[p] = false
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
	sources, targets := q.sources(), q.targets()
	for _, a := range sources {
		if a.Stop < 0 || a.Stop >= n {
			return Result{}, fmt.Errorf("origin stop %d out of range", a.Stop)
		}
		if a.Seconds < 0 {
			return Result{}, fmt.Errorf("negative access time for stop %d", a.Stop)
		}
	}
	for _, a := range targets {
		if a.Stop < 0 || a.Stop >= n {
			return Result{}, fmt.Errorf("destination stop %d out of range", a.Stop)
		}
		if a.Seconds < 0 {
			return Result{}, fmt.Errorf("negative egress time for stop %d", a.Stop)
		}
	}
	maxRounds := q.MaxRounds
	if maxRounds <= 0 {
		maxRounds = DefaultMaxRounds
	}
	s.resize(maxRounds)
	s.targets = targets

	var stats Stats

	// ---- round 0: the stops we can start from, and walks out of them ----
	// Each source is labelled with the time we can be there, so a station a
	// ten minute walk away starts ten minutes later than one at our feet.
	// Sources are marked so round 1 boards there, and footpaths are relaxed
	// straight away so a journey may begin by walking between stations.
	for _, a := range sources {
		at := q.Departure + a.Seconds
		if at >= s.tau[0][a.Stop] {
			continue // a nearer access stop already reaches this one sooner
		}
		s.tau[0][a.Stop] = at
		s.best[a.Stop] = at
		s.hops[0][a.Stop] = hop{kind: hopOrigin, arriveAt: at, access: a.Seconds}
		s.zeroChange[a.Stop] = true
		s.mark(a.Stop)
	}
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

	return Result{Journeys: s.collect(q, targets, used), Stats: stats}, nil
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
			if bound := s.targetBound(); bound < limit {
				limit = bound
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
		ready := prev + s.changeTime(p)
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
func (s *Searcher) relaxFootpaths(k int, _ Query, stats *Stats) {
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
func (s *Searcher) collect(q Query, targets []Access, usedRounds int) []Journey {
	var out []Journey
	bestSoFar := gtfs.Invalid
	for k := 0; k <= usedRounds; k++ {
		// With several possible egress stations, the arrival that counts is
		// the best of (arrive at station + walk from it to the address).
		arr, at, egress := gtfs.Invalid, gtfs.StopIdx(-1), gtfs.Seconds(0)
		for _, t := range targets {
			if s.tau[k][t.Stop] == gtfs.Invalid {
				continue
			}
			if v := s.tau[k][t.Stop] + t.Seconds; v < arr {
				arr, at, egress = v, t.Stop, t.Seconds
			}
		}
		if arr == gtfs.Invalid || arr >= bestSoFar {
			continue
		}
		bestSoFar = arr
		j, err := s.reconstruct(q, at, k)
		if err != nil {
			continue
		}
		j.EgressStop = at
		j.EgressSeconds = egress
		j.Arrival = arr
		out = append(out, j)
	}
	return out
}

// reconstruct walks the hop labels backwards from the destination.
func (s *Searcher) reconstruct(q Query, end gtfs.StopIdx, k int) (Journey, error) {
	f := s.feed
	var legs []Leg
	p := end
	round := k
	var accessStop gtfs.StopIdx = -1
	var accessSeconds gtfs.Seconds

	// A journey cannot have more legs than rounds plus one walk per round,
	// so this bound simply refuses to loop forever on a corrupt label.
	for step := 0; step <= 2*(k+1)+2; step++ {
		h := s.hops[round][p]
		switch h.kind {
		case hopOrigin:
			accessStop, accessSeconds = p, h.access
			reverse(legs)
			j := finish(legs, q)
			j.AccessStop, j.AccessSeconds = accessStop, accessSeconds
			return j, nil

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
	} else {
		// No train and no footpath: the access and egress walks meet at one
		// station, so the whole journey is on foot. collect sets the arrival.
		j.Arrival = q.Departure
	}
	return j
}

func reverse(legs []Leg) {
	for i, k := 0, len(legs)-1; i < k; i, k = i+1, k-1 {
		legs[i], legs[k] = legs[k], legs[i]
	}
}
