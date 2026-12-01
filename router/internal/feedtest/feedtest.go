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
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lokal/internal/gtfs"
)

// Builder accumulates a feed's contents.
type Builder struct {
	stops     []string // "id,name,lat,lon"
	calendar  []string // "service_id,mon..sun"
	routes    map[string]bool
	trips     []string // "route_id,service_id,trip_id,headsign,class"
	stopTimes []string // "trip_id,arr,dep,stop_id,seq"
	transfers []string // "from,to,type,seconds"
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
	b.routes[routeID] = true
	b.trips = append(b.trips, fmt.Sprintf("%s,%s,%s,%s,slow", routeID, serviceID, tripID, lastStop(calls)))
	for i, c := range calls {
		t := normaliseClock(c.Time)
		b.stopTimes = append(b.stopTimes, fmt.Sprintf("%s,%s,%s,%s,%d", tripID, t, t, c.Stop, i+1))
	}
	return b
}

// Write renders the feed into a temporary directory and returns its path.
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
		"trips.txt": "route_id,service_id,trip_id,trip_headsign,lokal_service_class\n" +
			strings.Join(b.trips, "\n") + "\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			strings.Join(b.stopTimes, "\n") + "\n",
		"transfers.txt": "from_stop_id,to_stop_id,transfer_type,min_transfer_time\n" +
			strings.Join(b.transfers, "\n") + "\n",
		"feed_info.txt": "feed_publisher_name,feed_lang,feed_version\ntest,en,TEST\n",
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

// RealFeedDir locates the feed the pipeline builds, skipping if it is absent.
func RealFeedDir(t *testing.T) string {
	t.Helper()
	dir, err := filepath.Abs(filepath.Join("..", "..", "..", "data", "gtfs"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "stops.txt")); err != nil {
		t.Skipf("no feed at %s; run `make gtfs` in the repo root", dir)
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
