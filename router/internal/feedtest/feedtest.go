// Package feedtest builds small synthetic GTFS feeds on disk for tests.
//
// WHY synthetic feeds rather than the real one: the real feed has 3,141 trips,
// so a failure in it tells you something is wrong but not what. A six-stop
// network where you can see every departure makes each behaviour -- a tight
// connection that must be refused, a footpath that must be preferred, a train
// past midnight -- a test you can reason about by hand.
//
// It lives in its own package, rather than a _test.go file, so that raptor,
// tddijkstra and the oracle tests can all share it.
package feedtest

import (
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lokal/internal/gtfs"
	"lokal/internal/walk"
)

// Builder accumulates a feed's contents.
type Builder struct {
	stops     []string // "id,name,lat,lon"
	calendar  []string // "service_id,mon..sun"
	routes    map[string]bool
	trips     []string // "route_id,service_id,trip_id,headsign,class,mode"
	stopTimes []string // "trip_id,arr,dep,stop_id,seq"
	transfers []string // "from,to,type,seconds"
	walkNodes []walkNode
	walkEdges []walkEdge

	// Validity window and agencies. Empty unless Validity() is called, so the
	// default fixture is a feed that declares no window.
	start, end, timezone string
	agencies             []string
}

// New starts a builder with a single Monday-to-Friday service called "WD".
func New() *Builder {
	return &Builder{
		calendar: []string{"WD,1,1,1,1,1,0,0"},
		routes:   map[string]bool{},
	}
}

// Stop adds a stop with a default minimum transfer time of 4 minutes.
func (b *Builder) Stop(id string, lat, lon float64) *Builder {
	b.stops = append(b.stops, fmt.Sprintf("%s,%s,%f,%f", id, id, lat, lon))
	b.transfers = append(b.transfers, fmt.Sprintf("%s,%s,2,240", id, id))
	return b
}

// Stops adds several stops in a line, 1 km apart, which is enough geometry for
// tests that do not care about exact coordinates.
func (b *Builder) Stops(ids ...string) *Builder {
	for i, id := range ids {
		b.Stop(id, 19.0+float64(i)*0.009, 72.8)
	}
	return b
}

// MinTransfer overrides a stop's minimum interchange time, in seconds.
func (b *Builder) MinTransfer(id string, seconds int) *Builder {
	out := b.transfers[:0]
	want := fmt.Sprintf("%s,%s,", id, id)
	for _, row := range b.transfers {
		if !strings.HasPrefix(row, want) {
			out = append(out, row)
		}
	}
	b.transfers = append(out, fmt.Sprintf("%s,%s,2,%d", id, id, seconds))
	return b
}

// Footpath adds a one-way walking connection. Call twice for both directions.
func (b *Builder) Footpath(from, to string, seconds int) *Builder {
	b.transfers = append(b.transfers, fmt.Sprintf("%s,%s,2,%d", from, to, seconds))
	return b
}

// Service adds a calendar entry. days is seven 0/1 values, Monday first.
func (b *Builder) Service(id string, days ...int) *Builder {
	parts := make([]string, 0, 8)
	parts = append(parts, id)
	for _, d := range days {
		parts = append(parts, fmt.Sprintf("%d", d))
	}
	b.calendar = append(b.calendar, strings.Join(parts, ","))
	return b
}

// Call is one stop on a trip: a stop id and a clock time, e.g. "09:05".
type Call struct {
	Stop string
	Time string
}

// At is shorthand for a Call.
func At(stop, clock string) Call { return Call{Stop: stop, Time: clock} }

// Trip adds a trip on the given route and service, calling at each stop in
// turn. Times accept "HH:MM" or "HH:MM:SS", and hours past 23 are allowed.
func (b *Builder) Trip(routeID, serviceID, tripID string, calls ...Call) *Builder {
	return b.trip(routeID, serviceID, tripID, "suburban", calls)
}

// MetroTrip adds a trip whose lokal_mode is "metro". Real metro trips carry no
// train number and no meaningful service class, so a consumer that infers the
// mode from those fields gets it wrong; this lets a test build that shape
// without needing the real Mumbai feed.
func (b *Builder) MetroTrip(routeID, serviceID, tripID string, calls ...Call) *Builder {
	return b.trip(routeID, serviceID, tripID, "metro", calls)
}

func (b *Builder) trip(routeID, serviceID, tripID, mode string, calls []Call) *Builder {
	b.routes[routeID] = true
	b.trips = append(b.trips, fmt.Sprintf("%s,%s,%s,%s,slow,%s",
		routeID, serviceID, tripID, lastStop(calls), mode))
	for i, c := range calls {
		t := normaliseClock(c.Time)
		b.stopTimes = append(b.stopTimes, fmt.Sprintf("%s,%s,%s,%s,%d", tripID, t, t, c.Stop, i+1))
	}
	return b
}

// Write renders the feed into a temporary directory and returns its path.
// Validity declares a feed_info window, in the given IANA timezone, which is
// also written to agency.txt. Both are left out entirely unless this is
// called, so the default fixture exercises the "feed declares nothing" path.
func (b *Builder) Validity(start, end, timezone string) *Builder {
	b.start, b.end, b.timezone = start, end, timezone
	b.agencies = append(b.agencies,
		fmt.Sprintf("A%d,Test agency,https://example.invalid,%s", len(b.agencies)+1, timezone))
	return b
}

// SecondAgency adds another agency with its own timezone, for the test that
// a feed disagreeing with itself is rejected.
func (b *Builder) SecondAgency(timezone string) *Builder {
	b.agencies = append(b.agencies,
		fmt.Sprintf("A%d,Other agency,https://example.invalid,%s", len(b.agencies)+1, timezone))
	return b
}

func (b *Builder) feedInfo() string {
	if b.start == "" && b.end == "" {
		return "feed_publisher_name,feed_lang,feed_version\ntest,en,TEST\n"
	}
	return "feed_publisher_name,feed_lang,feed_version,feed_start_date,feed_end_date\n" +
		fmt.Sprintf("test,en,TEST,%s,%s\n", b.start, b.end)
}

func (b *Builder) Write(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	routeIDs := make([]string, 0, len(b.routes))
	for r := range b.routes {
		routeIDs = append(routeIDs, r)
	}
	files := map[string]string{
		"stops.txt": "stop_id,stop_name,stop_lat,stop_lon\n" +
			strings.Join(b.stops, "\n") + "\n",
		"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday\n" +
			strings.Join(b.calendar, "\n") + "\n",
		"routes.txt": "route_id,route_type\n" + joinSuffix(routeIDs, ",2") + "\n",
		"trips.txt": "route_id,service_id,trip_id,trip_headsign,lokal_service_class,lokal_mode\n" +
			strings.Join(b.trips, "\n") + "\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			strings.Join(b.stopTimes, "\n") + "\n",
		"transfers.txt": "from_stop_id,to_stop_id,transfer_type,min_transfer_time\n" +
			strings.Join(b.transfers, "\n") + "\n",
		"feed_info.txt": b.feedInfo(),
	}
	if b.timezone != "" {
		files["agency.txt"] = "agency_id,agency_name,agency_url,agency_timezone\n" +
			strings.Join(b.agencies, "\n") + "\n"
	}
	if len(b.walkNodes) > 0 {
		var nodes, edges strings.Builder
		nodes.WriteString("node_id,lat,lon\n")
		for i, n := range b.walkNodes {
			nodes.WriteString(fmt.Sprintf("%d,%.7f,%.7f\n", i, n.lat, n.lon))
		}
		edges.WriteString("from_node,to_node,metres\n")
		for _, e := range b.walkEdges {
			edges.WriteString(fmt.Sprintf("%d,%d,%.2f\n", e.a, e.b, e.metres))
		}
		files["walk_nodes.txt"] = nodes.String()
		files["walk_edges.txt"] = edges.String()
	}
	for name, body := range files {
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

// Load writes the feed and loads it, failing the test on any error.
func (b *Builder) Load(t *testing.T) *gtfs.Feed {
	t.Helper()
	f, _, err := gtfs.Load(b.Write(t), nil)
	if err != nil {
		t.Fatalf("loading synthetic feed: %v", err)
	}
	return f
}

// MustStop resolves a stop id, failing the test when it is absent.
func MustStop(t *testing.T, f *gtfs.Feed, id string) gtfs.StopIdx {
	t.Helper()
	p, ok := f.StopByID(id)
	if !ok {
		t.Fatalf("stop %q not in feed", id)
	}
	return p
}

// MustTime parses "HH:MM" or "HH:MM:SS", failing the test on a bad value.
func MustTime(t *testing.T, clock string) gtfs.Seconds {
	t.Helper()
	s, err := gtfs.ParseTime(normaliseClock(clock))
	if err != nil {
		t.Fatalf("bad clock %q: %v", clock, err)
	}
	return s
}

// RequireRealEnv names the environment variable that turns "no feed, so
// skip" into "no feed, so fail".
//
// WHY THIS EXISTS
// data/ is gitignored, so on a clean checkout fifteen tests skip -- including
// the RAPTOR/TD-Dijkstra oracle, which is the project's central correctness
// claim. `go test ./...` still prints ok for every package. A green run that
// quietly proved much less than the same command proves locally is worse than
// a red one, because nobody goes looking.
//
// Setting LOKAL_REQUIRE_REAL_FEED=1 makes the absence of the feed a failure.
// The CI job that builds the feed sets it; the job that cannot build it does
// not, and reports instead how many tests it skipped. Either way the gap is
// visible rather than inferred from a suspiciously short run time.
const RequireRealEnv = "LOKAL_REQUIRE_REAL_FEED"

// skipOrFail reports a missing real-data fixture, honouring RequireRealEnv.
func skipOrFail(t *testing.T, format string, args ...any) {
	t.Helper()
	if os.Getenv(RequireRealEnv) != "" {
		t.Fatalf("%s is set but "+format, append([]any{RequireRealEnv}, args...)...)
	}
	t.Skipf(format, args...)
}

// RealFeedDir locates the feed the pipeline builds, skipping if it is absent
// unless RequireRealEnv is set.
func RealFeedDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "..", "data", "gtfs"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "stops.txt")); err != nil {
		skipOrFail(t, "no feed at %s; run `make gtfs` in the repo root", dir)
	}
	return dir
}

// LoadRealFeed loads the pipeline's feed, skipping when it has not been built.
func LoadRealFeed(t *testing.T) *gtfs.Feed {
	t.Helper()
	f, _, err := gtfs.Load(RealFeedDir(t), nil)
	if err != nil {
		t.Fatalf("loading the real feed: %v", err)
	}
	return f
}

func normaliseClock(s string) string {
	if strings.Count(s, ":") == 1 {
		return s + ":00"
	}
	return s
}

func lastStop(calls []Call) string {
	if len(calls) == 0 {
		return ""
	}
	return calls[len(calls)-1].Stop
}

func joinSuffix(items []string, suffix string) string {
	out := make([]string, len(items))
	for i, s := range items {
		out[i] = s + suffix
	}
	return strings.Join(out, "\n")
}

// ---- walking network ----
//
// Tests for Phase 4 need a street network as well as a timetable. A lattice is
// used rather than random edges because its shortest paths are Manhattan
// distances, so the expected answer can be worked out on paper.

type walkNode struct{ lat, lon float64 }
type walkEdge struct {
	a, b   int32
	metres float64
}

// WalkNode adds a walkable node and returns its id.
func (b *Builder) WalkNode(lat, lon float64) int32 {
	b.walkNodes = append(b.walkNodes, walkNode{lat, lon})
	return int32(len(b.walkNodes) - 1)
}

// WalkEdge connects two nodes. Length is their great-circle distance, and the
// edge is usable in both directions, as pedestrian edges are.
func (b *Builder) WalkEdge(from, to int32) *Builder {
	n := b.walkNodes
	m := haversine(n[from].lat, n[from].lon, n[to].lat, n[to].lon)
	b.walkEdges = append(b.walkEdges, walkEdge{from, to, m}, walkEdge{to, from, m})
	return b
}

// WalkEdgeLength connects two nodes with an explicit length, for tests that
// need a detour the geometry would not imply -- a footbridge, or the long way
// round a rail corridor.
func (b *Builder) WalkEdgeLength(from, to int32, metres float64) *Builder {
	b.walkEdges = append(b.walkEdges, walkEdge{from, to, metres}, walkEdge{to, from, metres})
	return b
}

// WalkLattice covers a bounding box with a rows x cols grid of nodes joined to
// their orthogonal neighbours, and returns the node ids by [row][col].
func (b *Builder) WalkLattice(minLat, minLon, maxLat, maxLon float64, rows, cols int) [][]int32 {
	ids := make([][]int32, rows)
	dLat := (maxLat - minLat) / float64(rows-1)
	dLon := (maxLon - minLon) / float64(cols-1)
	for r := 0; r < rows; r++ {
		ids[r] = make([]int32, cols)
		for c := 0; c < cols; c++ {
			ids[r][c] = b.WalkNode(minLat+float64(r)*dLat, minLon+float64(c)*dLon)
		}
	}
	for r := 0; r < rows; r++ {
		for c := 0; c < cols; c++ {
			if c+1 < cols {
				b.WalkEdge(ids[r][c], ids[r][c+1])
			}
			if r+1 < rows {
				b.WalkEdge(ids[r][c], ids[r+1][c])
			}
		}
	}
	return ids
}

// LoadWithWalk writes the feed plus the walking network and loads both.
func (b *Builder) LoadWithWalk(t *testing.T) (*gtfs.Feed, *walk.Graph) {
	t.Helper()
	dir := b.Write(t)
	f, _, err := gtfs.Load(dir, nil)
	if err != nil {
		t.Fatalf("loading synthetic feed: %v", err)
	}
	g, err := walk.Load(dir)
	if err != nil {
		t.Fatalf("loading synthetic walk graph: %v", err)
	}
	return f, g
}

// LoadRealWalkGraph loads the pipeline's exported walking network, skipping
// when it has not been built.
func LoadRealWalkGraph(t *testing.T) *walk.Graph {
	t.Helper()
	dir := RealFeedDir(t)
	if _, err := os.Stat(filepath.Join(dir, "walk_nodes.txt")); err != nil {
		skipOrFail(t, "no walk graph in %s; run `make walkgraph`", dir)
	}
	g, err := walk.Load(dir)
	if err != nil {
		t.Fatalf("loading the real walk graph: %v", err)
	}
	return g
}

func haversine(lat1, lon1, lat2, lon2 float64) float64 {
	const r = 6371000.0
	p1 := lat1 * math.Pi / 180
	p2 := lat2 * math.Pi / 180
	dp := p2 - p1
	dl := (lon2 - lon1) * math.Pi / 180
	h := math.Sin(dp/2)*math.Sin(dp/2) + math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * r * math.Asin(math.Sqrt(h))
}

// TryRealFeed loads the pipeline's feed without a *testing.T, so benchmarks
// can use it and skip cleanly when it has not been built.
func TryRealFeed() (*gtfs.Feed, bool) {
	dir, err := filepath.Abs(filepath.Join("..", "..", "..", "data", "gtfs"))
	if err != nil {
		return nil, false
	}
	if _, err := os.Stat(filepath.Join(dir, "stops.txt")); err != nil {
		return nil, false
	}
	f, _, err := gtfs.Load(dir, nil)
	if err != nil {
		return nil, false
	}
	return f, true
}
