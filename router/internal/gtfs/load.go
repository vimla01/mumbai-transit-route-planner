package gtfs

import (
	"encoding/csv"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Stats reports what Load found, for logging and for the benchmark harness.
type Stats struct {
	Stops             int
	GTFSRoutes        int
	RaptorRoutes      int
	Trips             int
	StopTimes         int
	Footpaths         int
	DirectFootpaths   int
	OvertakingSplits  int
	TripsWithoutDays  int
	DroppedShortTrips int
}

func (s Stats) LogAttrs() []any {
	return []any{
		"stops", s.Stops,
		"gtfs_routes", s.GTFSRoutes,
		"raptor_routes", s.RaptorRoutes,
		"trips", s.Trips,
		"stop_times", s.StopTimes,
		"footpaths", s.Footpaths,
		"direct_footpaths", s.DirectFootpaths,
		"overtaking_splits", s.OvertakingSplits,
	}
}

// utf8BOM is the byte-order mark some CSV exporters prepend to a file. Left in
// place it makes the first column name unmatchable, so headers are trimmed of
// it. Written as a rune constant rather than a literal mark for obvious reasons.
const utf8BOM = string(rune(0xFEFF))

// table reads a GTFS CSV into a header map plus rows, tolerating the extra
// non-standard `lokal_*` columns the pipeline adds.
type table struct {
	col  map[string]int
	rows [][]string
}

func (t *table) get(row []string, name string) string {
	i, ok := t.col[name]
	if !ok || i >= len(row) {
		return ""
	}
	return strings.TrimSpace(row[i])
}

func (t *table) has(name string) bool {
	_, ok := t.col[name]
	return ok
}

func readTable(dir, name string) (*table, error) {
	f, err := os.Open(filepath.Join(dir, name))
	if err != nil {
		return nil, err
	}
	defer f.Close()

	r := csv.NewReader(f)
	r.FieldsPerRecord = -1 // rows may be short; `get` handles that
	r.ReuseRecord = false

	header, err := r.Read()
	if err != nil {
		return nil, fmt.Errorf("%s: reading header: %w", name, err)
	}
	col := make(map[string]int, len(header))
	for i, h := range header {
		// A UTF-8 BOM on the first header cell is common in exported CSVs and
		// would make the first column name unmatchable.
		col[strings.TrimPrefix(strings.TrimSpace(h), utf8BOM)] = i
	}

	var rows [][]string
	for {
		row, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, fmt.Errorf("%s: %w", name, err)
		}
		rows = append(rows, row)
	}
	return &table{col: col, rows: rows}, nil
}

// rawTrip accumulates a trip's stop times before they are flattened.
type rawTrip struct {
	gtfsID       string
	gtfsRouteID  string
	headsign     string
	serviceID    string
	serviceClass string
	mode         string
	trainNumber  string
	isAC         bool
	longDistance bool
	seq          []int32 // stop_sequence, used only for ordering
	stops        []StopIdx
	arr          []Seconds
	dep          []Seconds
}

// Load reads a GTFS feed from dir.
func Load(dir string, log *slog.Logger) (*Feed, Stats, error) {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	var st Stats
	f := &Feed{stopByID: map[string]StopIdx{}}

	// ---- stops ----
	stops, err := readTable(dir, "stops.txt")
	if err != nil {
		return nil, st, err
	}
	for _, row := range stops.rows {
		id := stops.get(row, "stop_id")
		if id == "" {
			continue
		}
		lat, err := strconv.ParseFloat(stops.get(row, "stop_lat"), 64)
		if err != nil {
			return nil, st, fmt.Errorf("stops.txt: stop %s has bad stop_lat: %w", id, err)
		}
		lon, err := strconv.ParseFloat(stops.get(row, "stop_lon"), 64)
		if err != nil {
			return nil, st, fmt.Errorf("stops.txt: stop %s has bad stop_lon: %w", id, err)
		}
		if _, dup := f.stopByID[id]; dup {
			return nil, st, fmt.Errorf("stops.txt: duplicate stop_id %s", id)
		}
		f.stopByID[id] = StopIdx(len(f.StopIDs))
		f.StopIDs = append(f.StopIDs, id)
		f.StopNames = append(f.StopNames, stops.get(row, "stop_name"))
		f.StopLat = append(f.StopLat, lat)
		f.StopLon = append(f.StopLon, lon)
	}
	if len(f.StopIDs) == 0 {
		return nil, st, fmt.Errorf("stops.txt: no stops")
	}
	st.Stops = len(f.StopIDs)

	// ---- calendar ----
	serviceDays, err := loadCalendar(dir)
	if err != nil {
		return nil, st, err
	}

	// ---- trips ----
	tripsTbl, err := readTable(dir, "trips.txt")
	if err != nil {
		return nil, st, err
	}
	raw := make(map[string]*rawTrip, len(tripsTbl.rows))
	gtfsRouteSet := map[string]struct{}{}
	for _, row := range tripsTbl.rows {
		id := tripsTbl.get(row, "trip_id")
		if id == "" {
			continue
		}
		if _, dup := raw[id]; dup {
			return nil, st, fmt.Errorf("trips.txt: duplicate trip_id %s", id)
		}
		rt := &rawTrip{
			gtfsID:       id,
			gtfsRouteID:  tripsTbl.get(row, "route_id"),
			headsign:     tripsTbl.get(row, "trip_headsign"),
			serviceID:    tripsTbl.get(row, "service_id"),
			serviceClass: tripsTbl.get(row, "lokal_service_class"),
			mode:         tripsTbl.get(row, "lokal_mode"),
			trainNumber:  tripsTbl.get(row, "lokal_train_number"),
			isAC:         tripsTbl.get(row, "lokal_is_ac") == "1",
			longDistance: tripsTbl.get(row, "lokal_is_long_distance") == "1",
		}
		raw[id] = rt
		gtfsRouteSet[rt.gtfsRouteID] = struct{}{}
	}
	st.GTFSRoutes = len(gtfsRouteSet)

	// ---- stop_times ----
	times, err := readTable(dir, "stop_times.txt")
	if err != nil {
		return nil, st, err
	}
	for _, row := range times.rows {
		tripID := times.get(row, "trip_id")
		rt, ok := raw[tripID]
		if !ok {
			return nil, st, fmt.Errorf("stop_times.txt: row references unknown trip_id %s", tripID)
		}
		stopID := times.get(row, "stop_id")
		p, ok := f.stopByID[stopID]
		if !ok {
			return nil, st, fmt.Errorf("stop_times.txt: trip %s references unknown stop_id %s", tripID, stopID)
		}
		seq, err := strconv.Atoi(times.get(row, "stop_sequence"))
		if err != nil {
			return nil, st, fmt.Errorf("stop_times.txt: trip %s has bad stop_sequence: %w", tripID, err)
		}
		arr, err := ParseTime(times.get(row, "arrival_time"))
		if err != nil {
			return nil, st, fmt.Errorf("stop_times.txt: trip %s: %w", tripID, err)
		}
		dep, err := ParseTime(times.get(row, "departure_time"))
		if err != nil {
			return nil, st, fmt.Errorf("stop_times.txt: trip %s: %w", tripID, err)
		}
		rt.seq = append(rt.seq, int32(seq))
		rt.stops = append(rt.stops, p)
		rt.arr = append(rt.arr, arr)
		rt.dep = append(rt.dep, dep)
		st.StopTimes++
	}

	// Order each trip's calls by stop_sequence. GTFS does not promise the file
	// is sorted, and a mis-ordered trip would look like it travels backwards.
	tripIDs := make([]string, 0, len(raw))
	for id := range raw {
		tripIDs = append(tripIDs, id)
	}
	sort.Strings(tripIDs) // deterministic route numbering across runs

	type patternKey struct {
		route string
		stops string
	}
	grouped := map[patternKey][]*rawTrip{}

	for _, id := range tripIDs {
		rt := raw[id]
		if len(rt.stops) < 2 {
			st.DroppedShortTrips++
			log.Warn("dropping trip with fewer than two stops", "trip_id", id, "stops", len(rt.stops))
			continue
		}
		order := make([]int, len(rt.seq))
		for i := range order {
			order[i] = i
		}
		sort.SliceStable(order, func(a, b int) bool { return rt.seq[order[a]] < rt.seq[order[b]] })
		permute(rt, order)

		for i := 1; i < len(rt.arr); i++ {
			if rt.arr[i] < rt.dep[i-1] {
				return nil, st, fmt.Errorf(
					"stop_times.txt: trip %s goes backwards in time at stop %s (%s then %s)",
					id, f.StopIDs[rt.stops[i]], rt.dep[i-1], rt.arr[i])
			}
		}

		// A trip whose service_id is missing from calendar.txt gets an empty
		// day mask, so it runs on no day and can never be boarded. That is the
		// safe failure: it is logged rather than silently treated as daily.
		if _, ok := serviceDays[rt.serviceID]; !ok {
			st.TripsWithoutDays++
			log.Warn("trip references a service_id absent from calendar.txt",
				"trip_id", id, "service_id", rt.serviceID)
		}

		key := patternKey{route: rt.gtfsRouteID, stops: stopKey(rt.stops)}
		grouped[key] = append(grouped[key], rt)
	}

	// ---- build RAPTOR routes ----
	keys := make([]patternKey, 0, len(grouped))
	for k := range grouped {
		keys = append(keys, k)
	}
	sort.Slice(keys, func(a, b int) bool {
		if keys[a].route != keys[b].route {
			return keys[a].route < keys[b].route
		}
		return keys[a].stops < keys[b].stops
	})

	for _, key := range keys {
		group := grouped[key]
		// Time-order the trips by departure from the first stop.
		sort.SliceStable(group, func(a, b int) bool { return group[a].dep[0] < group[b].dep[0] })

		// RAPTOR's binary search for the earliest catchable trip assumes trips
		// on a route do not overtake each other. Two trains calling at exactly
		// the same stops normally do not, but nothing guarantees it, so split
		// the group into as few non-overtaking bands as necessary rather than
		// silently returning wrong answers.
		bands := splitNonOvertaking(group)
		if len(bands) > 1 {
			st.OvertakingSplits += len(bands) - 1
			log.Info("split a stop pattern into non-overtaking routes",
				"gtfs_route", key.route, "bands", len(bands), "trips", len(group))
		}

		for _, band := range bands {
			r := Route{
				GTFSRouteID: key.route,
				StopsStart:  int32(len(f.RouteStops)),
			}
			f.RouteStops = append(f.RouteStops, band[0].stops...)
			r.StopsEnd = int32(len(f.RouteStops))
			r.TripsStart = int32(len(f.RouteTrips))

			routeIdx := RouteIdx(len(f.Routes))
			for _, rt := range band {
				tripIdx := TripIdx(len(f.Trips))
				f.Trips = append(f.Trips, Trip{
					GTFSTripID:   rt.gtfsID,
					Headsign:     rt.headsign,
					Route:        routeIdx,
					Days:         serviceDays[rt.serviceID],
					TimesStart:   int32(len(f.Arrivals)),
					ServiceClass: rt.serviceClass,
					Mode:         rt.mode,
					TrainNumber:  rt.trainNumber,
					IsAC:         rt.isAC,
					LongDistance: rt.longDistance,
				})
				f.Arrivals = append(f.Arrivals, rt.arr...)
				f.Departures = append(f.Departures, rt.dep...)
				f.RouteTrips = append(f.RouteTrips, tripIdx)
			}
			r.TripsEnd = int32(len(f.RouteTrips))
			f.Routes = append(f.Routes, r)
		}
	}
	st.RaptorRoutes = len(f.Routes)
	st.Trips = len(f.Trips)

	buildStopRoutes(f)

	// ---- transfers ----
	if err := loadTransfers(dir, f, &st, log); err != nil {
		return nil, st, err
	}

	// ---- feed_info and agency: the validity window ----
	// Neither is required to route, so a feed without them loads and reports
	// FeedUnknown rather than failing. A feed with a BROKEN one does fail:
	// an unparseable date or an unknown timezone is a build mistake, and
	// guessing at it would be inventing the thing we refuse to invent.
	loc, err := readAgencyTimezone(dir)
	if err != nil {
		return nil, st, err
	}
	f.Validity.Location = loc
	if err := readFeedInfo(dir, f, loc); err != nil {
		return nil, st, err
	}
	if f.Validity.Declared() {
		log.Info("feed validity",
			"start", f.Validity.Start.Format("2006-01-02"),
			"end", f.Validity.End.Format("2006-01-02"),
			"timezone", loc.String())
	}

	log.Info("loaded GTFS feed", st.LogAttrs()...)
	return f, st, nil
}

// permute reorders a raw trip's parallel slices by the given index order.
func permute(rt *rawTrip, order []int) {
	seq := make([]int32, len(order))
	stops := make([]StopIdx, len(order))
	arr := make([]Seconds, len(order))
	dep := make([]Seconds, len(order))
	for i, o := range order {
		seq[i], stops[i], arr[i], dep[i] = rt.seq[o], rt.stops[o], rt.arr[o], rt.dep[o]
	}
	rt.seq, rt.stops, rt.arr, rt.dep = seq, stops, arr, dep
}

func stopKey(stops []StopIdx) string {
	var b strings.Builder
	b.Grow(len(stops) * 5)
	for _, p := range stops {
		b.WriteString(strconv.Itoa(int(p)))
		b.WriteByte(',')
	}
	return b.String()
}

// splitNonOvertaking partitions time-ordered trips into bands within which no
// trip overtakes another. Greedy first-fit: each trip joins the first band
// whose last trip it never passes. In a clean feed this returns one band.
func splitNonOvertaking(group []*rawTrip) [][]*rawTrip {
	var bands [][]*rawTrip
	for _, rt := range group {
		placed := false
		for bi := range bands {
			last := bands[bi][len(bands[bi])-1]
			if dominates(last, rt) {
				bands[bi] = append(bands[bi], rt)
				placed = true
				break
			}
		}
		if !placed {
			bands = append(bands, []*rawTrip{rt})
		}
	}
	return bands
}

// dominates reports whether b is at or behind a at every stop, which is what
// "does not overtake" means for two trips on the same stop sequence.
func dominates(a, b *rawTrip) bool {
	for i := range a.arr {
		if b.arr[i] < a.arr[i] || b.dep[i] < a.dep[i] {
			return false
		}
	}
	return true
}

// buildStopRoutes fills the transposed stop -> routes index.
func buildStopRoutes(f *Feed) {
	n := len(f.StopIDs)
	counts := make([]int32, n+1)
	for ri := range f.Routes {
		for _, p := range f.RouteStopSlice(RouteIdx(ri)) {
			counts[p]++
		}
	}
	f.StopRoutesStart = make([]int32, n+1)
	var total int32
	for p := 0; p < n; p++ {
		f.StopRoutesStart[p] = total
		total += counts[p]
	}
	f.StopRoutesStart[n] = total

	f.StopRoutes = make([]RouteIdx, total)
	f.StopRoutePos = make([]int32, total)
	fill := make([]int32, n)
	for ri := range f.Routes {
		for pos, p := range f.RouteStopSlice(RouteIdx(ri)) {
			at := f.StopRoutesStart[p] + fill[p]
			f.StopRoutes[at] = RouteIdx(ri)
			f.StopRoutePos[at] = int32(pos)
			fill[p]++
		}
	}
}

func loadCalendar(dir string) (map[string]DayMask, error) {
	tbl, err := readTable(dir, "calendar.txt")
	if err != nil {
		return nil, err
	}
	out := map[string]DayMask{}
	for _, row := range tbl.rows {
		id := tbl.get(row, "service_id")
		if id == "" {
			continue
		}
		var mask DayMask
		for d := Monday; d <= Sunday; d++ {
			if tbl.get(row, d.String()) == "1" {
				mask.Set(d)
			}
		}
		out[id] = mask
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("calendar.txt: no services")
	}
	return out, nil
}

func loadTransfers(dir string, f *Feed, st *Stats, log *slog.Logger) error {
	n := len(f.StopIDs)
	f.MinTransfer = make([]Seconds, n)
	byStop := make([][]Footpath, n)
	directByStop := make([][]Footpath, n)

	tbl, err := readTable(dir, "transfers.txt")
	if err != nil {
		if os.IsNotExist(err) {
			log.Warn("no transfers.txt: no interchange times and no footpaths")
			flattenFootpaths(f, byStop, directByStop)
			return nil
		}
		return err
	}

	// lokal_hops is our own column: 1 for an edge routed over the street
	// network, more for one the transitive closure added. A feed that lacks
	// it (anyone else's) cannot be split, so every edge counts as direct.
	// That is the SAFE fallback rather than the convenient one: a Dijkstra
	// over the closed set returns the same distances as over the direct set,
	// because every closure edge is itself a shortest path. It only costs
	// time, never correctness -- measured, not assumed: running the Dijkstra
	// strategy over the closed set gives identical journeys on all 1000
	// oracle queries, at 373 footpath edges relaxed per query instead of 150.
	hasHops := tbl.has("lokal_hops")
	if !hasHops {
		log.Warn("transfers.txt has no lokal_hops column: " +
			"treating every footpath as directly routed")
	}

	for _, row := range tbl.rows {
		fromID, toID := tbl.get(row, "from_stop_id"), tbl.get(row, "to_stop_id")
		from, ok := f.stopByID[fromID]
		if !ok {
			return fmt.Errorf("transfers.txt: unknown from_stop_id %s", fromID)
		}
		to, ok := f.stopByID[toID]
		if !ok {
			return fmt.Errorf("transfers.txt: unknown to_stop_id %s", toID)
		}
		secs := Seconds(0)
		if v := tbl.get(row, "min_transfer_time"); v != "" {
			parsed, err := strconv.Atoi(v)
			if err != nil {
				return fmt.Errorf("transfers.txt: %s->%s has bad min_transfer_time: %w", fromID, toID, err)
			}
			secs = Seconds(parsed)
		}
		if from == to {
			// Same-stop row: the minimum time to change vehicles here.
			f.MinTransfer[from] = secs
			continue
		}
		fp := Footpath{To: to, Seconds: secs}
		byStop[from] = append(byStop[from], fp)
		st.Footpaths++

		hops := tbl.get(row, "lokal_hops")
		if !hasHops || hops == "1" {
			directByStop[from] = append(directByStop[from], fp)
			st.DirectFootpaths++
		}
	}
	flattenFootpaths(f, byStop, directByStop)
	return nil
}

func flattenFootpaths(f *Feed, byStop, directByStop [][]Footpath) {
	n := len(f.StopIDs)
	f.FootpathsStart = make([]int32, n+1)
	f.DirectFootpathsStart = make([]int32, n+1)
	for p := 0; p < n; p++ {
		f.FootpathsStart[p] = int32(len(f.Footpaths))
		f.DirectFootpathsStart[p] = int32(len(f.DirectFootpaths))
		// Shortest first: RAPTOR relaxes all of them, but a stable useful
		// order makes journeys reproducible and debugging far easier.
		f.Footpaths = append(f.Footpaths, sortedByTime(byStop[p])...)
		f.DirectFootpaths = append(f.DirectFootpaths, sortedByTime(directByStop[p])...)
	}
	f.FootpathsStart[n] = int32(len(f.Footpaths))
	f.DirectFootpathsStart[n] = int32(len(f.DirectFootpaths))
}

func sortedByTime(fps []Footpath) []Footpath {
	sort.Slice(fps, func(a, b int) bool { return fps[a].Seconds < fps[b].Seconds })
	return fps
}

// readAgencyTimezone returns the timezone every agency in the feed shares.
//
// GTFS requires all agencies in one feed to use the same timezone, so a feed
// that breaks that rule is malformed and says so rather than having one
// agency's clock silently win. A missing agency.txt is tolerated -- it is not
// needed for routing -- and falls back to UTC.
func readAgencyTimezone(dir string) (*time.Location, error) {
	tbl, err := readTable(dir, "agency.txt")
	if err != nil {
		if os.IsNotExist(err) {
			return time.UTC, nil
		}
		return nil, err
	}
	name := ""
	for _, row := range tbl.rows {
		tz := tbl.get(row, "agency_timezone")
		if tz == "" {
			continue
		}
		if name != "" && tz != name {
			return nil, fmt.Errorf(
				"agency.txt: agencies disagree on the timezone (%s vs %s); "+
					"GTFS requires one per feed", name, tz)
		}
		name = tz
	}
	if name == "" {
		return time.UTC, nil
	}
	loc, err := time.LoadLocation(name)
	if err != nil {
		return nil, fmt.Errorf("agency.txt: unknown agency_timezone %q: %w", name, err)
	}
	return loc, nil
}

// readFeedInfo fills in the version and the validity window.
//
// feed_info.txt is optional in GTFS, and so are its dates, so absence is not
// an error. A date that will not parse IS one.
func readFeedInfo(dir string, f *Feed, loc *time.Location) error {
	tbl, err := readTable(dir, "feed_info.txt")
	if err != nil {
		if os.IsNotExist(err) {
			return nil
		}
		return err
	}
	if len(tbl.rows) == 0 {
		return nil
	}
	row := tbl.rows[0]
	f.FeedVersion = tbl.get(row, "feed_version")

	start, err := parseFeedDate(tbl.get(row, "feed_start_date"), loc)
	if err != nil {
		return fmt.Errorf("feed_info.txt: feed_start_date: %w", err)
	}
	end, err := parseFeedDate(tbl.get(row, "feed_end_date"), loc)
	if err != nil {
		return fmt.Errorf("feed_info.txt: feed_end_date: %w", err)
	}
	if !start.IsZero() && !end.IsZero() && end.Before(start) {
		return fmt.Errorf("feed_info.txt: feed_end_date %s is before feed_start_date %s",
			end.Format("2006-01-02"), start.Format("2006-01-02"))
	}
	f.Validity.Start, f.Validity.End = start, end
	return nil
}
