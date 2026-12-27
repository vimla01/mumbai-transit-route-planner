package gtfs

import (
	"os"
	"path/filepath"
	"testing"
)

// feedDir points at the real feed the pipeline builds. Tests that need it skip
// when it is absent, so a clean checkout still passes.
func feedDir(t *testing.T) string {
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

// writeFeed writes a minimal synthetic feed and returns its directory.
func writeFeed(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	base := map[string]string{
		"stops.txt": "stop_id,stop_name,stop_lat,stop_lon\n" +
			"A,A,19.00,72.80\nB,B,19.01,72.81\nC,C,19.02,72.82\n",
		"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday\n" +
			"WD,1,1,1,1,1,0,0\n",
		"routes.txt":    "route_id,route_type\nR1,2\n",
		"trips.txt":     "route_id,service_id,trip_id\nR1,WD,T1\n",
		"transfers.txt": "from_stop_id,to_stop_id,transfer_type,min_transfer_time\nA,A,2,120\nB,B,2,120\nC,C,2,120\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"T1,09:00:00,09:00:00,A,1\nT1,09:10:00,09:10:00,B,2\nT1,09:20:00,09:20:00,C,3\n",
	}
	for k, v := range files {
		base[k] = v
	}
	for name, body := range base {
		if body == "" {
			continue
		}
		if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestLoadSyntheticFeed(t *testing.T) {
	f, st, err := Load(writeFeed(t, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Stops != 3 || st.Trips != 1 || st.StopTimes != 3 {
		t.Fatalf("unexpected stats: %+v", st)
	}
	if got := len(f.Routes); got != 1 {
		t.Fatalf("routes = %d, want 1", got)
	}
	a, _ := f.StopByID("A")
	c, _ := f.StopByID("C")
	if seq := f.RouteStopSlice(0); len(seq) != 3 || seq[0] != a || seq[2] != c {
		t.Fatalf("route stop sequence wrong: %v", seq)
	}
	if got := f.Arrival(0, 2); got != 9*3600+20*60 {
		t.Fatalf("arrival at C = %s, want 09:20:00", got)
	}
	if got := f.MinTransfer[a]; got != 120 {
		t.Fatalf("min transfer at A = %d, want 120", got)
	}
}

func TestStopSequenceIsOrderedByStopSequenceNotFileOrder(t *testing.T) {
	// GTFS does not promise stop_times.txt is sorted. A loader that trusted
	// file order would build a trip that travels backwards.
	dir := writeFeed(t, map[string]string{
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"T1,09:20:00,09:20:00,C,3\nT1,09:00:00,09:00:00,A,1\nT1,09:10:00,09:10:00,B,2\n",
	})
	f, _, err := Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	seq := f.RouteStopSlice(0)
	for i, want := range []string{"A", "B", "C"} {
		if f.StopIDs[seq[i]] != want {
			t.Fatalf("position %d = %s, want %s", i, f.StopIDs[seq[i]], want)
		}
	}
}

func TestTimesPastMidnightLoad(t *testing.T) {
	dir := writeFeed(t, map[string]string{
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"T1,23:50:00,23:50:00,A,1\nT1,24:10:00,24:10:00,B,2\nT1,25:40:00,25:40:00,C,3\n",
	})
	f, _, err := Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := f.Arrival(0, 2); got != 25*3600+40*60 {
		t.Fatalf("25:40:00 loaded as %s", got)
	}
	if got := f.Arrival(0, 2).String(); got != "25:40:00" {
		t.Fatalf("round-trip = %s", got)
	}
}

func TestBackwardsTripIsRejected(t *testing.T) {
	dir := writeFeed(t, map[string]string{
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"T1,09:00:00,09:00:00,A,1\nT1,08:50:00,08:50:00,B,2\n",
	})
	if _, _, err := Load(dir, nil); err == nil {
		t.Fatal("expected a trip travelling backwards in time to be rejected")
	}
}

func TestTripsAreGroupedByStopPatternNotGTFSRoute(t *testing.T) {
	// Two trips on one GTFS route with different halt patterns -- exactly the
	// fast/slow case in the real feed -- must become two RAPTOR routes.
	dir := writeFeed(t, map[string]string{
		"trips.txt": "route_id,service_id,trip_id\nR1,WD,SLOW\nR1,WD,FAST\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"SLOW,09:00:00,09:00:00,A,1\nSLOW,09:10:00,09:10:00,B,2\nSLOW,09:20:00,09:20:00,C,3\n" +
			"FAST,09:30:00,09:30:00,A,1\nFAST,09:45:00,09:45:00,C,2\n",
	})
	f, st, err := Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.GTFSRoutes != 1 {
		t.Fatalf("GTFS routes = %d, want 1", st.GTFSRoutes)
	}
	if st.RaptorRoutes != 2 {
		t.Fatalf("RAPTOR routes = %d, want 2 (one per stop pattern)", st.RaptorRoutes)
	}
	_ = f
}

func TestOvertakingTripsAreSplitIntoSeparateRoutes(t *testing.T) {
	// Same stops, but the second departure overtakes the first. RAPTOR's
	// binary search for the earliest catchable trip assumes this cannot
	// happen, so the loader must split them.
	dir := writeFeed(t, map[string]string{
		"trips.txt": "route_id,service_id,trip_id\nR1,WD,SLOWBOAT\nR1,WD,SPRINTER\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"SLOWBOAT,09:00:00,09:00:00,A,1\nSLOWBOAT,10:00:00,10:00:00,B,2\nSLOWBOAT,11:00:00,11:00:00,C,3\n" +
			"SPRINTER,09:05:00,09:05:00,A,1\nSPRINTER,09:15:00,09:15:00,B,2\nSPRINTER,09:25:00,09:25:00,C,3\n",
	})
	_, st, err := Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.RaptorRoutes != 2 {
		t.Fatalf("RAPTOR routes = %d, want 2 (overtaking must split)", st.RaptorRoutes)
	}
	if st.OvertakingSplits != 1 {
		t.Fatalf("overtaking splits = %d, want 1", st.OvertakingSplits)
	}
}

func TestNonOvertakingTripsShareOneRoute(t *testing.T) {
	dir := writeFeed(t, map[string]string{
		"trips.txt": "route_id,service_id,trip_id\nR1,WD,T1\nR1,WD,T2\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"T1,09:00:00,09:00:00,A,1\nT1,09:10:00,09:10:00,B,2\nT1,09:20:00,09:20:00,C,3\n" +
			"T2,09:30:00,09:30:00,A,1\nT2,09:40:00,09:40:00,B,2\nT2,09:50:00,09:50:00,C,3\n",
	})
	_, st, err := Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.RaptorRoutes != 1 || st.OvertakingSplits != 0 {
		t.Fatalf("want 1 route and no splits, got %d routes / %d splits",
			st.RaptorRoutes, st.OvertakingSplits)
	}
}

func TestUnknownStopReferenceIsAnError(t *testing.T) {
	dir := writeFeed(t, map[string]string{
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"T1,09:00:00,09:00:00,A,1\nT1,09:10:00,09:10:00,GHOST,2\n",
	})
	if _, _, err := Load(dir, nil); err == nil {
		t.Fatal("expected an unknown stop_id to be rejected")
	}
}

func TestFootpathsAndMinTransferAreSeparated(t *testing.T) {
	dir := writeFeed(t, map[string]string{
		"transfers.txt": "from_stop_id,to_stop_id,transfer_type,min_transfer_time\n" +
			"A,A,2,240\nB,B,2,480\nC,C,2,240\nA,B,2,300\nB,A,2,300\n",
	})
	f, st, err := Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Footpaths != 2 {
		t.Fatalf("footpaths = %d, want 2", st.Footpaths)
	}
	a, _ := f.StopByID("A")
	b, _ := f.StopByID("B")
	if f.MinTransfer[b] != 480 {
		t.Fatalf("min transfer at B = %d, want 480", f.MinTransfer[b])
	}
	fps := f.FootpathsFrom(a)
	if len(fps) != 1 || fps[0].To != b || fps[0].Seconds != 300 {
		t.Fatalf("footpaths from A = %+v", fps)
	}
}

func TestChangeTimeIsZeroAtTheOrigin(t *testing.T) {
	f, _, err := Load(writeFeed(t, nil), nil)
	if err != nil {
		t.Fatal(err)
	}
	a, _ := f.StopByID("A")
	b, _ := f.StopByID("B")
	if got := f.ChangeTime(a, a); got != 0 {
		t.Fatalf("change time at the origin = %d, want 0", got)
	}
	if got := f.ChangeTime(b, a); got != f.MinTransfer[b] {
		t.Fatalf("change time away from the origin = %d, want %d", got, f.MinTransfer[b])
	}
}

func TestEarliestTripRespectsReadyTimeAndDay(t *testing.T) {
	dir := writeFeed(t, map[string]string{
		"calendar.txt": "service_id,monday,tuesday,wednesday,thursday,friday,saturday,sunday\n" +
			"WD,1,1,1,1,1,0,0\nSAT,0,0,0,0,0,1,0\n",
		"trips.txt": "route_id,service_id,trip_id\nR1,WD,T1\nR1,SAT,T2\n",
		"stop_times.txt": "trip_id,arrival_time,departure_time,stop_id,stop_sequence\n" +
			"T1,09:00:00,09:00:00,A,1\nT1,09:10:00,09:10:00,B,2\nT1,09:20:00,09:20:00,C,3\n" +
			"T2,10:00:00,10:00:00,A,1\nT2,10:10:00,10:10:00,B,2\nT2,10:20:00,10:20:00,C,3\n",
	})
	f, _, err := Load(dir, nil)
	if err != nil {
		t.Fatal(err)
	}
	// On a Monday only T1 runs, so a traveller ready at 08:00 catches it.
	if got := f.EarliestTrip(0, 0, 8*3600, Monday); got != 0 {
		t.Fatalf("Monday earliest trip index = %d, want 0", got)
	}
	// Ready after T1 has gone: nothing left on Monday.
	if got := f.EarliestTrip(0, 0, 9*3600+1, Monday); got != -1 {
		t.Fatalf("after the last Monday departure, got index %d, want -1", got)
	}
	// On Saturday only T2 runs, which is the second trip in time order.
	if got := f.EarliestTrip(0, 0, 8*3600, Saturday); got != 1 {
		t.Fatalf("Saturday earliest trip index = %d, want 1", got)
	}
	// Sunday has no service in this feed at all.
	if got := f.EarliestTrip(0, 0, 0, Sunday); got != -1 {
		t.Fatalf("Sunday earliest trip index = %d, want -1", got)
	}
}

func TestParseTime(t *testing.T) {
	cases := map[string]Seconds{
		"00:00:00": 0,
		"09:00:00": 9 * 3600,
		"23:59:59": 23*3600 + 59*60 + 59,
		"24:00:00": 24 * 3600,
		"25:40:00": 25*3600 + 40*60,
	}
	for in, want := range cases {
		got, err := ParseTime(in)
		if err != nil {
			t.Fatalf("ParseTime(%q): %v", in, err)
		}
		if got != want {
			t.Fatalf("ParseTime(%q) = %d, want %d", in, got, want)
		}
	}
	for _, bad := range []string{"", "9:00", "aa:bb:cc", "09:70:00", "09:00:99"} {
		if _, err := ParseTime(bad); err == nil {
			t.Fatalf("ParseTime(%q) should have failed", bad)
		}
	}
}

// ---- real feed ----

func TestLoadRealFeed(t *testing.T) {
	f, st, err := Load(feedDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("stats: %+v", st)
	// 123 suburban stops + 68 metro. Metro contributes 69 station slots
	// across its three lines, but Marol Naka is on Lines 1 and 3 and is one
	// station.
	if st.Stops != 191 {
		t.Errorf("stops = %d, want 191", st.Stops)
	}
	if st.Trips != 3954 {
		t.Errorf("trips = %d, want 3954", st.Trips)
	}
	if st.StopTimes != 71110 {
		t.Errorf("stop_times = %d, want 71110", st.StopTimes)
	}
	// The whole point of regrouping: many more RAPTOR routes than GTFS routes.
	if st.RaptorRoutes <= st.GTFSRoutes {
		t.Errorf("RAPTOR routes (%d) should exceed GTFS routes (%d)",
			st.RaptorRoutes, st.GTFSRoutes)
	}
	if _, ok := f.StopByID("ANDHERI"); !ok {
		t.Error("ANDHERI missing from the feed")
	}
	if _, ok := f.StopByID("CSMT"); !ok {
		t.Error("CSMT missing from the feed")
	}
}

func TestRealFeedInvariants(t *testing.T) {
	f, _, err := Load(feedDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	// Every trip's times must be non-decreasing along its route.
	for ti := range f.Trips {
		r := f.Trips[ti].Route
		n := f.Routes[r].NumStops()
		for pos := int32(1); pos < n; pos++ {
			if f.Arrival(TripIdx(ti), pos) < f.Departure(TripIdx(ti), pos-1) {
				t.Fatalf("trip %s goes backwards at position %d",
					f.Trips[ti].GTFSTripID, pos)
			}
		}
	}
	// Every stop must be served by at least one route, or it is dead weight.
	for p := 0; p < f.NumStops(); p++ {
		routes, _ := f.RoutesAt(StopIdx(p))
		if len(routes) == 0 {
			t.Errorf("stop %s is served by no route", f.StopIDs[p])
		}
	}
	// Footpaths must point at real stops and be symmetric.
	for p := 0; p < f.NumStops(); p++ {
		for _, fp := range f.FootpathsFrom(StopIdx(p)) {
			if fp.To < 0 || int(fp.To) >= f.NumStops() {
				t.Fatalf("footpath from %s points outside the feed", f.StopIDs[p])
			}
			found := false
			for _, back := range f.FootpathsFrom(fp.To) {
				if back.To == StopIdx(p) {
					found = true
				}
			}
			if !found {
				t.Errorf("footpath %s->%s has no reverse",
					f.StopIDs[p], f.StopIDs[fp.To])
			}
		}
	}
}

func TestRealFeedNoOvertakingWithinRoutes(t *testing.T) {
	// This is the invariant EarliestTrip's binary search depends on.
	f, _, err := Load(feedDir(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	for ri := range f.Routes {
		trips := f.RouteTripSlice(RouteIdx(ri))
		n := f.Routes[ri].NumStops()
		for i := 1; i < len(trips); i++ {
			for pos := int32(0); pos < n; pos++ {
				if f.Departure(trips[i], pos) < f.Departure(trips[i-1], pos) {
					t.Fatalf("route %d: trip %s overtakes %s at position %d",
						ri, f.Trips[trips[i]].GTFSTripID,
						f.Trips[trips[i-1]].GTFSTripID, pos)
				}
			}
		}
	}
}
