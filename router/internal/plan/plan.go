// Package plan answers address-to-address journeys.
//
// It is the piece that joins the three others: a spatial index finds candidate
// stations near each address, A* on the walking network measures how long it
// really takes to reach them, and those times become RAPTOR's round-0 labels
// and egress offsets.
//
// WHY WALK TO SEVERAL STATIONS AND NOT JUST THE NEAREST
// The nearest station is frequently the wrong one. An address between Parel
// and Lower Parel is a few hundred metres from both, but one is on the Central
// line and the other on the Western, so which is better depends entirely on
// where you are going. Handing RAPTOR every nearby station, each with its own
// walking offset, lets the search decide -- and because they all go into one
// search, it costs barely more than a single-source query.
package plan

import (
	"context"
	"fmt"
	"sort"
	"sync"

	"lokal/internal/gtfs"
	"lokal/internal/raptor"
	"lokal/internal/spatial"
	"lokal/internal/walk"
)

// Defaults for Options.
const (
	DefaultMaxAccessStations = 4
	// DefaultMaxAccessMetres is a WALKING distance, and Mumbai's walking
	// distances run 1.1x to 3.2x the straight line because rail corridors are
	// only crossable at bridges (docs/DATA_SOURCES.md 8.1). At 1500 m this cap
	// rejected an address 1150 m from Dadar, because the walk round the
	// Western line is 1582 m. 2000 m keeps the cap honest about what a
	// reasonable walk to a station is while allowing for the detour.
	DefaultMaxAccessMetres = 2000.0
	// DefaultMaxDirectWalkMetres bounds the "just walk the whole way" option.
	// Beyond about half an hour on foot, offering it is noise.
	DefaultMaxDirectWalkMetres = 2500.0
	// DefaultMaxTransferWalkSeconds is the walking budget: the longest single
	// walking transfer a journey may contain before it stops being advice and
	// starts being an insult. 1600 s is 2 km at walk.WalkSpeedKMPH.
	//
	// WHY THIS IS A FILTER ON RESULTS AND NOT A CAP ON THE FOOTPATH SET:
	// RAPTOR requires the footpath set to be transitively closed, and the
	// requirement is load-bearing, not decorative. Bounding the set was tried
	// and measurably broke the search -- see the comment on dropLongWalks.
	DefaultMaxTransferWalkSeconds gtfs.Seconds = 1600
	// snapMaxMetres is how far a point may be from the walking network before
	// we refuse to guess. Beyond this the address is somewhere the graph does
	// not cover, and a snap would silently relocate the journey.
	snapMaxMetres = 500.0
)

// Point is a geographic location.
type Point struct {
	Lat, Lon float64
}

// NoStop marks an Endpoint that is a bare coordinate.
const NoStop gtfs.StopIdx = -1

// Endpoint is where a journey begins or ends: either a street address, or a
// named station.
//
// WHY THE DISTINCTION MATTERS: resolving a station to its coordinate and then
// searching for nearby stations very nearly works, but it charges the walk
// from the station's point to the street node it snapped to, and it can offer
// a neighbouring station as the boarding point. Asking for ANDHERI should mean
// Andheri, so a named stop short-circuits the first/last-mile search.
type Endpoint struct {
	Point Point
	Stop  gtfs.StopIdx
}

// AtPoint is an endpoint at a coordinate.
func AtPoint(p Point) Endpoint { return Endpoint{Point: p, Stop: NoStop} }

// AtStop is an endpoint at a named station.
func AtStop(s gtfs.StopIdx, p Point) Endpoint { return Endpoint{Point: p, Stop: s} }

// IsStop reports whether this endpoint names a station.
func (e Endpoint) IsStop() bool { return e.Stop != NoStop }

// Options tunes the first and last mile.
type Options struct {
	// MaxAccessStations is how many candidate stations to consider at each end.
	MaxAccessStations int
	// MaxAccessMetres caps the street walk to or from a station.
	MaxAccessMetres float64
	// MaxDirectWalkMetres caps the walk-the-whole-way option. Negative
	// disables it.
	MaxDirectWalkMetres float64
	// MaxRounds limits trips per journey; zero means RAPTOR's default.
	MaxRounds int
	// MaxTransferWalkSeconds is the walking budget for a single walking
	// transfer between two stops. Zero means the default; negative disables
	// the budget and returns every journey the search found.
	MaxTransferWalkSeconds gtfs.Seconds
}

func (o Options) withDefaults() Options {
	if o.MaxAccessStations <= 0 {
		o.MaxAccessStations = DefaultMaxAccessStations
	}
	if o.MaxAccessMetres <= 0 {
		o.MaxAccessMetres = DefaultMaxAccessMetres
	}
	if o.MaxDirectWalkMetres == 0 {
		o.MaxDirectWalkMetres = DefaultMaxDirectWalkMetres
	}
	if o.MaxTransferWalkSeconds == 0 {
		o.MaxTransferWalkSeconds = DefaultMaxTransferWalkSeconds
	}
	return o
}

// WalkLeg is a street walk between an address and a station, or between the
// two addresses.
type WalkLeg struct {
	Metres  float64
	Seconds gtfs.Seconds
	// Stop is the station end of the walk; -1 for a direct address-to-address
	// walk.
	Stop gtfs.StopIdx
}

// Journey is a complete door-to-door itinerary.
type Journey struct {
	// Access is the walk from the origin address to the boarding station, and
	// Egress the walk from the final station to the destination address. Either
	// may be nil when the journey is entirely on foot.
	Access  *WalkLeg
	Egress  *WalkLeg
	Transit *raptor.Journey
	// DirectWalk is set instead of Transit when the whole journey is walked.
	DirectWalk *WalkLeg

	Departure gtfs.Seconds
	Arrival   gtfs.Seconds
	Transfers int
	Trips     int
	// WalkSeconds counts every walking second: access, egress, inter-station
	// footpaths and a direct walk.
	WalkSeconds gtfs.Seconds
}

// Duration is the door-to-door time.
func (j Journey) Duration() gtfs.Seconds { return j.Arrival - j.Departure }

// Stats reports the work a plan did.
type Stats struct {
	AccessCandidates int
	EgressCandidates int
	AccessSearches   int
	WalkNodesSettled int
	Raptor           raptor.Stats
	// WalkBudgetRelaxed is set when every journey found exceeded the walking
	// budget, so the budget was ignored rather than return nothing for a
	// destination that is genuinely reachable.
	WalkBudgetRelaxed bool
}

// Planner holds the loaded network.
//
// It is safe for concurrent use. The feed and the walk graph are read-only
// after loading, so any number of goroutines may share them; the mutable
// scratch space lives in the searchers, which come from pools.
//
// WHY POOLS: a walk searcher owns arrays sized to the graph (~100,000 nodes),
// and a RAPTOR searcher owns rounds x stops. Allocating those per request
// would make the garbage collector, not the routing, the thing the server
// spends its time on.
type Planner struct {
	feed  *gtfs.Feed
	graph *walk.Graph

	stopIndex *spatial.Grid
	// stopNode[p] is the walking node nearest stop p, or walk.NoNode.
	stopNode []int32
	// stopSnapM[p] is how far stop p sits from that node.
	stopSnapM []float64

	walkPool   sync.Pool
	raptorPool sync.Pool

	// footpaths is the walking strategy every borrowed Searcher is set to.
	// It is fixed for the Planner's lifetime, so a pooled Searcher can never
	// come back configured for a different one.
	footpaths raptor.FootpathStrategy

	coverage Coverage
}

// Feed exposes the loaded timetable, which is read-only.
func (p *Planner) Feed() *gtfs.Feed { return p.feed }

// Graph exposes the loaded walking network, which is read-only.
func (p *Planner) Graph() *walk.Graph { return p.graph }

// FootpathStrategy reports which walking strategy this planner searches with.
func (p *Planner) FootpathStrategy() raptor.FootpathStrategy { return p.footpaths }

func (p *Planner) borrowWalk() *walk.Searcher {
	if s, ok := p.walkPool.Get().(*walk.Searcher); ok && s != nil {
		return s
	}
	return walk.NewSearcher(p.graph)
}

func (p *Planner) returnWalk(s *walk.Searcher) { p.walkPool.Put(s) }

func (p *Planner) borrowRaptor() *raptor.Searcher {
	s, ok := p.raptorPool.Get().(*raptor.Searcher)
	if !ok || s == nil {
		s = raptor.NewSearcher(p.feed)
	}
	// Set on every borrow rather than only at construction. A Searcher from
	// the pool was configured by whoever last used it, and this is one field
	// write against a search that costs microseconds.
	s.SetFootpathStrategy(p.footpaths)
	return s
}

func (p *Planner) returnRaptor(s *raptor.Searcher) { p.raptorPool.Put(s) }

// PlannerOptions configures construction.
type PlannerOptions struct {
	// AllowPartialCoverage keeps the planner usable when the walking network
	// does not reach every station.
	//
	// WHY THIS EXISTS: the strict default is right for a finished deployment —
	// a station with no walkable street near it means the walk graph is wrong,
	// and failing at startup says so loudly. But refusing to start at all also
	// takes down station-to-station routing, which needs no walking network
	// whatsoever. An engine that serves nothing because one feature's data is
	// incomplete is worse than one that serves what it can and says what it
	// cannot.
	AllowPartialCoverage bool

	// Footpaths selects how RAPTOR relaxes a round's walking phase. The zero
	// value is raptor.ClosureFootpaths, which is what the engine has always
	// done. See docs/ARCHITECTURE.md, "Two footpath strategies, one answer":
	// the two are proven to return identical journeys, so this is a
	// performance and feed-size choice, not a routing one.
	Footpaths raptor.FootpathStrategy
}

// Coverage reports how much of the network the walking graph reaches.
type Coverage struct {
	Total     int
	Covered   int
	Uncovered []string
}

// Complete reports whether every stop has walkable network near it.
func (c Coverage) Complete() bool { return len(c.Uncovered) == 0 }

// NewPlanner indexes the stops and snaps each one onto the walking network,
// failing if any stop is out of reach.
func NewPlanner(feed *gtfs.Feed, graph *walk.Graph) (*Planner, error) {
	return NewPlannerWithOptions(feed, graph, PlannerOptions{})
}

// NewPlannerWithOptions is NewPlanner with control over strictness.
//
// Snapping every stop up front rather than per query is worth it: there are
// only 123 of them and they never move, and it surfaces a stop the walking
// network does not cover at startup instead of mid-request.
func NewPlannerWithOptions(feed *gtfs.Feed, graph *walk.Graph, opt PlannerOptions) (*Planner, error) {
	p := &Planner{
		feed:      feed,
		graph:     graph,
		stopIndex: spatial.New(feed.StopLat, feed.StopLon, 1000),
		stopNode:  make([]int32, feed.NumStops()),
		stopSnapM: make([]float64, feed.NumStops()),
		footpaths: opt.Footpaths,
	}
	for i := 0; i < feed.NumStops(); i++ {
		node, dist, ok := graph.Nearest(feed.StopLat[i], feed.StopLon[i], snapMaxMetres)
		if !ok {
			// Left as NoNode, which reach() already skips, so an uncovered
			// station is simply never offered as a way in or out.
			p.stopNode[i] = walk.NoNode
			p.coverage.Uncovered = append(p.coverage.Uncovered, feed.StopIDs[i])
			continue
		}
		p.stopNode[i] = node
		p.stopSnapM[i] = dist
		p.coverage.Covered++
	}
	p.coverage.Total = feed.NumStops()

	if !opt.AllowPartialCoverage && !p.coverage.Complete() {
		return nil, fmt.Errorf(
			"%d stop(s) are more than %.0f m from the walking network: %v; "+
				"the walk graph does not cover them",
			len(p.coverage.Uncovered), snapMaxMetres, p.coverage.Uncovered)
	}
	return p, nil
}

// Coverage reports how much of the network the walking graph reaches.
func (p *Planner) Coverage() Coverage { return p.coverage }

// StopNode exposes the walking node a stop snapped to, for tests and tooling.
func (p *Planner) StopNode(s gtfs.StopIdx) int32 { return p.stopNode[s] }

// Plan routes from one address to another.
//
// The context is checked between stages rather than inside the search loops.
// On this network a whole plan is well under a millisecond, so polling the
// context per relaxed edge would cost more than it could ever save; a caller
// that cancels gets an answer at the next stage boundary.
func (p *Planner) Plan(ctx context.Context, from, to Endpoint, departure gtfs.Seconds, day gtfs.Day, opt Options) ([]Journey, Stats, error) {
	opt = opt.withDefaults()
	var stats Stats

	if err := ctx.Err(); err != nil {
		return nil, stats, err
	}

	fromNode, fromSnap, ok := p.graph.Nearest(from.Point.Lat, from.Point.Lon, snapMaxMetres)
	if !ok {
		return nil, stats, fmt.Errorf(
			"origin %.5f,%.5f is more than %.0f m from any walkable street",
			from.Point.Lat, from.Point.Lon, snapMaxMetres)
	}
	toNode, toSnap, ok := p.graph.Nearest(to.Point.Lat, to.Point.Lon, snapMaxMetres)
	if !ok {
		return nil, stats, fmt.Errorf(
			"destination %.5f,%.5f is more than %.0f m from any walkable street",
			to.Point.Lat, to.Point.Lon, snapMaxMetres)
	}

	ws := p.borrowWalk()
	defer p.returnWalk(ws)

	access, aStats := p.reach(ws, from, fromNode, fromSnap, opt, false)
	egress, eStats := p.reach(ws, to, toNode, toSnap, opt, true)
	stats.AccessCandidates = len(access)
	stats.EgressCandidates = len(egress)
	stats.AccessSearches = aStats.searches + eStats.searches
	stats.WalkNodesSettled = aStats.settled + eStats.settled

	var out []Journey

	// Walking the whole way makes no sense between two named stations.
	if from.IsStop() && to.IsStop() {
		opt.MaxDirectWalkMetres = -1
	}

	// The whole journey on foot. Worth offering when the addresses are close:
	// nobody wants to be told to take two trains to go 400 metres.
	if opt.MaxDirectWalkMetres > 0 {
		if metres, st, found := ws.AStar(fromNode, toNode); found {
			stats.WalkNodesSettled += st.NodesSettled
			total := metres + fromSnap + toSnap
			if total <= opt.MaxDirectWalkMetres {
				secs := walk.Seconds(total)
				leg := &WalkLeg{Metres: total, Seconds: secs, Stop: -1}
				out = append(out, Journey{
					DirectWalk:  leg,
					Departure:   departure,
					Arrival:     departure + secs,
					WalkSeconds: secs,
				})
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return nil, stats, err
	}

	if len(access) == 0 || len(egress) == 0 {
		// No station within reach at one end. A direct walk may still have
		// been found above, so this is not necessarily an error.
		return out, stats, nil
	}

	rs := p.borrowRaptor()
	defer p.returnRaptor(rs)
	res, err := rs.Search(raptor.Query{
		From:      toAccess(access),
		To:        toAccess(egress),
		Departure: departure,
		Day:       day,
		MaxRounds: opt.MaxRounds,
	})
	if err != nil {
		return nil, stats, err
	}
	stats.Raptor = res.Stats

	accessByStop := byStop(access)
	egressByStop := byStop(egress)
	for i := range res.Journeys {
		tj := res.Journeys[i]
		j := Journey{
			Transit:   &tj,
			Departure: departure,
			Arrival:   tj.Arrival,
			Transfers: tj.Transfers,
			Trips:     tj.Trips,
		}
		// A zero-length access or egress means the caller named that station,
		// so there is no street walk to report.
		if c, ok := accessByStop[tj.AccessStop]; ok && c.seconds > 0 {
			j.Access = &WalkLeg{Metres: c.metres, Seconds: c.seconds, Stop: c.stop}
			j.WalkSeconds += c.seconds
		}
		if c, ok := egressByStop[tj.EgressStop]; ok && c.seconds > 0 {
			j.Egress = &WalkLeg{Metres: c.metres, Seconds: c.seconds, Stop: c.stop}
			j.WalkSeconds += c.seconds
		}
		j.WalkSeconds += tj.WalkSeconds
		out = append(out, j)
	}

	// Drop anything another option beats on both time and changes, then order
	// soonest-arriving last so the list reads fewest-changes to fastest.
	out = pareto(out)
	out, stats.WalkBudgetRelaxed = dropLongWalks(out, opt.MaxTransferWalkSeconds)
	return out, stats, nil
}

// dropLongWalks removes journeys containing a walking transfer longer than the
// budget. Journeys, not footpaths.
//
// WHY NOT BOUND THE FOOTPATH SET INSTEAD
// That was the obvious fix and it is wrong. RAPTOR needs the footpath set
// transitively closed, and bounding the set breaks closure for exactly the
// pairs the bound removes. The damage is not theoretical: with the set
// bounded at 2 km, the oracle found RAPTOR missing journeys that were well
// inside the budget. NERUL -> METRO_VIDHAN_BHAVAN on a Saturday is the case
// that showed it. RAPTOR reaches Churchgate at 05:40 ON FOOT from CSMT, and a
// stop reached on foot cannot be walked from again, so its label shadows the
// 05:46 TRAIN arrival that could have walked the last 1,585 m. It returned
// 06:48 where a 06:07 journey existed. Closure is what normally makes that
// impossible, because the composed CSMT -> Vidhan Bhavan footpath is present
// as a single hop.
//
// So the search keeps every footpath and stays correct, and the budget is
// applied to what we offer. The cost is only that over-budget journeys are
// computed before being discarded.
//
// The budget is deliberately per LEG rather than per journey: three separate
// 1 km transfers are three ordinary walks, while one 5 km transfer is the
// thing nobody will do.
//
// WHY IT GIVES UP WHEN NOTHING SURVIVES
// Measured over 387 reachable station pairs, a 2 km budget left 5 of them
// with no journey at all -- places like Vidhan Bhavan late in the evening,
// where the metro has stopped and the only way out really is a 2.8 km walk.
// Suppressing bad advice is worth doing; turning a reachable destination into
// "no route" is not, and no budget below 3.5 km avoided it. So the budget is
// a preference over the alternatives rather than a hard constraint: when
// every journey breaks it, the traveller gets them anyway and the caller is
// told through Stats.WalkBudgetRelaxed. The second return value says whether
// that happened.
func dropLongWalks(in []Journey, budget gtfs.Seconds) ([]Journey, bool) {
	if budget < 0 {
		return in, false
	}
	kept := make([]Journey, 0, len(in))
	for _, j := range in {
		if j.Transit == nil || withinWalkBudget(*j.Transit, budget) {
			kept = append(kept, j)
		}
	}
	if len(kept) == 0 && len(in) > 0 {
		return in, true
	}
	return kept, false
}

func withinWalkBudget(j raptor.Journey, budget gtfs.Seconds) bool {
	for _, leg := range j.Legs {
		if leg.Kind == raptor.LegWalk && leg.ArriveAt-leg.DepartAt > budget {
			return false
		}
	}
	return true
}

type candidate struct {
	stop    gtfs.StopIdx
	metres  float64
	seconds gtfs.Seconds
}

type reachStats struct {
	searches int
	settled  int
}

// reach measures the real walking time from an address to each nearby station.
//
// Candidates are first narrowed by straight-line distance, which is a lower
// bound on walking distance and therefore cannot discard a station that would
// have qualified. Each survivor then gets an A* search, because the street
// distance is what actually matters: Phase 2 measured detours of up to 3.2x
// where a rail corridor has to be crossed.
func (p *Planner) reach(
	ws *walk.Searcher, endpoint Endpoint, node int32, snapM float64,
	opt Options, reverse bool,
) ([]candidate, reachStats) {
	var st reachStats
	// A named station is the answer: no searching, and no walk charged.
	if endpoint.IsStop() {
		return []candidate{{stop: endpoint.Stop}}, st
	}
	near := p.stopIndex.Nearest(endpoint.Point.Lat, endpoint.Point.Lon,
		opt.MaxAccessStations, opt.MaxAccessMetres)
	out := make([]candidate, 0, len(near))
	for _, n := range near {
		stop := gtfs.StopIdx(n.Index)
		target := p.stopNode[stop]
		if target == walk.NoNode {
			continue
		}
		var metres float64
		var found bool
		var stats walk.Stats
		if reverse {
			// Walking from the station to the address. The pedestrian graph is
			// symmetric, but searching in the travel direction keeps the A*
			// heuristic pointed at the real target.
			metres, stats, found = ws.AStar(target, node)
		} else {
			metres, stats, found = ws.AStar(node, target)
		}
		st.searches++
		st.settled += stats.NodesSettled
		if !found {
			continue
		}
		total := metres + snapM + p.stopSnapM[stop]
		if total > opt.MaxAccessMetres {
			continue
		}
		out = append(out, candidate{stop: stop, metres: total, seconds: walk.Seconds(total)})
	}
	sort.Slice(out, func(a, b int) bool { return out[a].metres < out[b].metres })
	return out, st
}

func toAccess(cs []candidate) []raptor.Access {
	out := make([]raptor.Access, 0, len(cs))
	for _, c := range cs {
		out = append(out, raptor.Access{Stop: c.stop, Seconds: c.seconds})
	}
	return out
}

func byStop(cs []candidate) map[gtfs.StopIdx]candidate {
	out := make(map[gtfs.StopIdx]candidate, len(cs))
	for _, c := range cs {
		out[c.stop] = c
	}
	return out
}

// pareto keeps only journeys that nothing else beats on both arrival time and
// number of trips.
func pareto(in []Journey) []Journey {
	var out []Journey
	for i, a := range in {
		dominated := false
		for k, b := range in {
			if i == k {
				continue
			}
			betterOrEqual := b.Arrival <= a.Arrival && b.Trips <= a.Trips
			strictlyBetter := b.Arrival < a.Arrival || b.Trips < a.Trips
			if betterOrEqual && strictlyBetter {
				dominated = true
				break
			}
		}
		if !dominated {
			out = append(out, a)
		}
	}
	sort.SliceStable(out, func(a, b int) bool {
		if out[a].Trips != out[b].Trips {
			return out[a].Trips < out[b].Trips
		}
		return out[a].Arrival < out[b].Arrival
	})
	return out
}
