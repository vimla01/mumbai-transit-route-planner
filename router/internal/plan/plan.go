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
	"fmt"
	"sort"

	"lokal/internal/gtfs"
	"lokal/internal/raptor"
	"lokal/internal/spatial"
	"lokal/internal/walk"
)

// Defaults for Options.
const (
	DefaultMaxAccessStations = 4
	DefaultMaxAccessMetres   = 1500.0
	// DefaultMaxDirectWalkMetres bounds the "just walk the whole way" option.
	// Beyond about half an hour on foot, offering it is noise.
	DefaultMaxDirectWalkMetres = 2500.0
	// snapMaxMetres is how far a point may be from the walking network before
	// we refuse to guess. Beyond this the address is somewhere the graph does
	// not cover, and a snap would silently relocate the journey.
	snapMaxMetres = 500.0
)

// Point is a geographic location.
type Point struct {
	Lat, Lon float64
}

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
}

// Planner holds the loaded network. It is read-only and safe to share; each
// call allocates its own searchers, so Phase 5 can pool them.
type Planner struct {
	feed  *gtfs.Feed
	graph *walk.Graph

	stopIndex *spatial.Grid
	// stopNode[p] is the walking node nearest stop p, or walk.NoNode.
	stopNode []int32
	// stopSnapM[p] is how far stop p sits from that node.
	stopSnapM []float64
}

// NewPlanner indexes the stops and snaps each one onto the walking network.
//
// Snapping every stop up front rather than per query is worth it: there are
// only 123 of them and they never move, and it surfaces a stop that the
// walking network does not cover at startup instead of mid-request.
func NewPlanner(feed *gtfs.Feed, graph *walk.Graph) (*Planner, error) {
	p := &Planner{
		feed:      feed,
		graph:     graph,
		stopIndex: spatial.New(feed.StopLat, feed.StopLon, 1000),
		stopNode:  make([]int32, feed.NumStops()),
		stopSnapM: make([]float64, feed.NumStops()),
	}
	var stranded []string
	for i := 0; i < feed.NumStops(); i++ {
		node, dist, ok := graph.Nearest(feed.StopLat[i], feed.StopLon[i], snapMaxMetres)
		if !ok {
			p.stopNode[i] = walk.NoNode
			stranded = append(stranded, feed.StopIDs[i])
			continue
		}
		p.stopNode[i] = node
		p.stopSnapM[i] = dist
	}
	if len(stranded) > 0 {
		return nil, fmt.Errorf(
			"%d stop(s) are more than %.0f m from the walking network: %v; "+
				"the walk graph does not cover them",
			len(stranded), snapMaxMetres, stranded)
	}
	return p, nil
}

// StopNode exposes the walking node a stop snapped to, for tests and tooling.
func (p *Planner) StopNode(s gtfs.StopIdx) int32 { return p.stopNode[s] }

// Plan routes from one address to another.
func (p *Planner) Plan(from, to Point, departure gtfs.Seconds, day gtfs.Day, opt Options) ([]Journey, Stats, error) {
	opt = opt.withDefaults()
	var stats Stats

	fromNode, fromSnap, ok := p.graph.Nearest(from.Lat, from.Lon, snapMaxMetres)
	if !ok {
		return nil, stats, fmt.Errorf(
			"origin %.5f,%.5f is more than %.0f m from any walkable street",
			from.Lat, from.Lon, snapMaxMetres)
	}
	toNode, toSnap, ok := p.graph.Nearest(to.Lat, to.Lon, snapMaxMetres)
	if !ok {
		return nil, stats, fmt.Errorf(
			"destination %.5f,%.5f is more than %.0f m from any walkable street",
			to.Lat, to.Lon, snapMaxMetres)
	}

	ws := walk.NewSearcher(p.graph)

	access, aStats := p.reach(ws, from, fromNode, fromSnap, opt, false)
	egress, eStats := p.reach(ws, to, toNode, toSnap, opt, true)
	stats.AccessCandidates = len(access)
	stats.EgressCandidates = len(egress)
	stats.AccessSearches = aStats.searches + eStats.searches
	stats.WalkNodesSettled = aStats.settled + eStats.settled

	var out []Journey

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

	if len(access) == 0 || len(egress) == 0 {
		// No station within reach at one end. A direct walk may still have
		// been found above, so this is not necessarily an error.
		return out, stats, nil
	}

	res, err := raptor.NewSearcher(p.feed).Search(raptor.Query{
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
		if c, ok := accessByStop[tj.AccessStop]; ok {
			j.Access = &WalkLeg{Metres: c.metres, Seconds: c.seconds, Stop: c.stop}
			j.WalkSeconds += c.seconds
		}
		if c, ok := egressByStop[tj.EgressStop]; ok {
			j.Egress = &WalkLeg{Metres: c.metres, Seconds: c.seconds, Stop: c.stop}
			j.WalkSeconds += c.seconds
		}
		j.WalkSeconds += tj.WalkSeconds
		out = append(out, j)
	}

	// Drop anything another option beats on both time and changes, then order
	// soonest-arriving last so the list reads fewest-changes to fastest.
	out = pareto(out)
	return out, stats, nil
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
	ws *walk.Searcher, point Point, node int32, snapM float64,
	opt Options, reverse bool,
) ([]candidate, reachStats) {
	var st reachStats
	near := p.stopIndex.Nearest(point.Lat, point.Lon, opt.MaxAccessStations, opt.MaxAccessMetres)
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
