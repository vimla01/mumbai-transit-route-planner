// Package gtfs loads a GTFS feed into flat arrays laid out for RAPTOR.
//
// WHY FLAT ARRAYS instead of a graph of structs with pointers:
// the whole network is ~123 stops and ~53,000 stop times, which fits in a few
// hundred kilobytes if stored as parallel slices of int32. Laid out this way
// the inner loops of RAPTOR walk memory sequentially, which is the difference
// between a cache hit and a cache miss on every stop time. A pointer-rich
// object graph of the same data would be several times larger and scattered
// across the heap. int32 indexes are used throughout rather than pointers for
// the same reason.
//
// The layout is the standard one from the RAPTOR paper (Delling, Pajor,
// Werneck): data is grouped by route, then by trip, then by stop, with a
// transposed index from each stop back to the routes serving it.
package gtfs

// StopIdx indexes Stops. RouteIdx and TripIdx index routes and trips.
// They are distinct named types so that passing one where another is expected
// is a compile error.
type (
	StopIdx  int32
	RouteIdx int32
	TripIdx  int32
)

const NoStop StopIdx = -1

// Route is a RAPTOR route: a set of trips that all call at exactly the same
// stops, in the same order, and that do not overtake one another.
//
// This is NOT a GTFS route_id. On this feed "W-FAST" contains trips with
// different halt patterns (one calls at Andheri, another skips it), and RAPTOR
// requires a single stop sequence per route so that scanning a route means
// walking one array. The loader therefore regroups trips by their actual stop
// sequence, and splits a group further if trips inside it overtake, because
// the "earliest catchable trip" search assumes they do not.
type Route struct {
	GTFSRouteID string
	// Stops of this route, in travel order: Feed.RouteStops[StopsStart:StopsEnd].
	StopsStart, StopsEnd int32
	// Trips of this route, ordered by departure from the first stop:
	// Feed.RouteTrips[TripsStart:TripsEnd].
	TripsStart, TripsEnd int32
}

func (r Route) NumStops() int32 { return r.StopsEnd - r.StopsStart }
func (r Route) NumTrips() int32 { return r.TripsEnd - r.TripsStart }

// Trip is one physical vehicle run.
type Trip struct {
	GTFSTripID string
	Headsign   string
	Route      RouteIdx
	Days       DayMask
	// Times of this trip: Feed.Arrivals/Departures[TimesStart : TimesStart+n],
	// where n is the stop count of the owning route.
	TimesStart int32
	// Service attributes carried through from the pipeline.
	ServiceClass string
	// Mode is "metro" or "suburban", straight from the feed's lokal_mode.
	// It is read rather than inferred: a metro trip carries no train number
	// and its service class is always the default "slow", so a consumer
	// guessing from those fields would label it "train , slow".
	Mode         string
	TrainNumber  string
	IsAC         bool
	LongDistance bool
}

// Footpath is a walking connection between two different stops.
type Footpath struct {
	To      StopIdx
	Seconds Seconds
}

// Feed is the loaded, read-only network.
//
// Nothing in here is mutated after Load returns, which is what makes it safe
// to share across concurrent requests without a lock (Phase 5 relies on this).
type Feed struct {
	// ---- stops ----
	StopIDs   []string
	StopNames []string
	StopLat   []float64
	StopLon   []float64
	// MinTransfer[p] is the minimum time needed at stop p between getting off
	// one vehicle and boarding another. From transfers.txt rows where
	// from_stop_id == to_stop_id.
	MinTransfer []Seconds

	// ---- routes and trips ----
	Routes []Route
	Trips  []Trip
	// RouteStops holds every route's stop sequence back to back.
	RouteStops []StopIdx
	// RouteTrips holds every route's trip indexes back to back, time-ordered.
	RouteTrips []TripIdx
	// Arrivals and Departures hold every trip's times back to back, in the
	// same order as the owning route's stops.
	Arrivals   []Seconds
	Departures []Seconds

	// ---- transposed index: stop -> routes calling there ----
	// For stop p, the routes serving it are StopRoutes[StopRoutesStart[p]:
	// StopRoutesStart[p+1]], and StopRoutePos holds, at the same offsets, the
	// position of p within that route's stop sequence. A route that calls at
	// the same stop twice appears twice, once per position.
	StopRoutes      []RouteIdx
	StopRoutePos    []int32
	StopRoutesStart []int32

	// ---- footpaths, grouped by origin stop ----
	// For stop p: Footpaths[FootpathsStart[p]:FootpathsStart[p+1]].
	//
	// This is the TRANSITIVELY CLOSED set: if you can walk a->b and b->c,
	// there is also an a->c entry. RAPTOR's own footpath pass needs that
	// (see raptor.relaxFootpaths), and it costs n(n-1) entries per connected
	// component.
	Footpaths      []Footpath
	FootpathsStart []int32

	// DirectFootpaths is the same data WITHOUT the closure: only the edges
	// that were actually routed over the street network, marked lokal_hops=1
	// by the pipeline. Walking a->c still works, by walking a->b->c.
	//
	// WHY BOTH: the closure is quadratic in the size of a component, which is
	// fine for 191 rail stations (362 entries) and fatal for a bus feed
	// (9,673 stops measured at 78,499,808 entries -- docs/DATA_SOURCES.md
	// 10.3). The Dijkstra footpath strategy relaxes these instead and needs
	// no closure at all. Same layout, same accessor shape.
	DirectFootpaths      []Footpath
	DirectFootpathsStart []int32

	// FeedVersion is the source timetable's own version stamp.
	FeedVersion string

	// Validity is the window the feed declares it is good for, in the
	// agency's own timezone. See validity.go for why the engine cares.
	Validity Validity

	stopByID map[string]StopIdx
}

// NumStops returns the number of stops in the feed.
func (f *Feed) NumStops() int { return len(f.StopIDs) }

// StopByID resolves a GTFS stop_id. The bool is false when it is unknown.
func (f *Feed) StopByID(id string) (StopIdx, bool) {
	p, ok := f.stopByID[id]
	return p, ok
}

// RouteStopSlice returns route r's stop sequence.
func (f *Feed) RouteStopSlice(r RouteIdx) []StopIdx {
	rt := f.Routes[r]
	return f.RouteStops[rt.StopsStart:rt.StopsEnd]
}

// RouteTripSlice returns route r's trips, ordered by departure time.
func (f *Feed) RouteTripSlice(r RouteIdx) []TripIdx {
	rt := f.Routes[r]
	return f.RouteTrips[rt.TripsStart:rt.TripsEnd]
}

// RoutesAt returns the routes serving stop p, together with p's position in
// each route's stop sequence.
func (f *Feed) RoutesAt(p StopIdx) (routes []RouteIdx, positions []int32) {
	lo, hi := f.StopRoutesStart[p], f.StopRoutesStart[p+1]
	return f.StopRoutes[lo:hi], f.StopRoutePos[lo:hi]
}

// FootpathsFrom returns the walking connections leaving stop p, from the
// transitively closed set.
func (f *Feed) FootpathsFrom(p StopIdx) []Footpath {
	return f.Footpaths[f.FootpathsStart[p]:f.FootpathsStart[p+1]]
}

// DirectFootpathsFrom returns only the street-routed walking connections
// leaving stop p -- no closure entries. Chaining these reaches everything
// FootpathsFrom does, at the same total walking time.
func (f *Feed) DirectFootpathsFrom(p StopIdx) []Footpath {
	return f.DirectFootpaths[f.DirectFootpathsStart[p]:f.DirectFootpathsStart[p+1]]
}

// Arrival is the time trip t reaches the stop at position pos of its route.
func (f *Feed) Arrival(t TripIdx, pos int32) Seconds {
	return f.Arrivals[f.Trips[t].TimesStart+pos]
}

// Departure is the time trip t leaves the stop at position pos of its route.
func (f *Feed) Departure(t TripIdx, pos int32) Seconds {
	return f.Departures[f.Trips[t].TimesStart+pos]
}

// ChangeTime is how long a traveller needs at stop p before boarding.
//
// It is zero at the journey's origin, because the traveller is already there,
// and MinTransfer[p] everywhere else. Both RAPTOR and the time-dependent
// Dijkstra call THIS function rather than reimplementing the rule, because the
// correctness oracle compares their arrival times: if the two disagreed about
// transfer times they would disagree on every query and the oracle would be
// testing nothing.
func (f *Feed) ChangeTime(p, origin StopIdx) Seconds {
	if p == origin {
		return 0
	}
	return f.MinTransfer[p]
}

// EarliestTrip finds the first trip of route r that a traveller ready at
// position pos at time ready can board, skipping trips that do not run on day.
// It returns the index into the route's trip slice, or -1 if none can be
// caught.
//
// Trips within a route are time-ordered and non-overtaking (the loader
// guarantees it), so a binary search is valid. The day filter is applied
// afterwards by scanning forward, which is cheap because a feed day usually
// contains most trips.
func (f *Feed) EarliestTrip(r RouteIdx, pos int32, ready Seconds, day Day) int32 {
	trips := f.RouteTripSlice(r)
	lo, hi := 0, len(trips)
	for lo < hi {
		mid := int(uint(lo+hi) >> 1)
		if f.Departure(trips[mid], pos) < ready {
			lo = mid + 1
		} else {
			hi = mid
		}
	}
	for i := lo; i < len(trips); i++ {
		if f.Trips[trips[i]].Days.Runs(day) {
			return int32(i)
		}
	}
	return -1
}
