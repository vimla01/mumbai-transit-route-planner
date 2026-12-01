package raptor_test

import (
	"testing"

	"lokal/internal/feedtest"
	"lokal/internal/gtfs"
	"lokal/internal/raptor"
)

func search(t *testing.T, f *gtfs.Feed, from, to, depart string, rounds int) raptor.Result {
	t.Helper()
	res, err := raptor.NewSearcher(f).Search(raptor.Query{
		Origin:      feedtest.MustStop(t, f, from),
		Destination: feedtest.MustStop(t, f, to),
		Departure:   feedtest.MustTime(t, depart),
		Day:         gtfs.Monday,
		MaxRounds:   rounds,
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	return res
}

func wantArrival(t *testing.T, res raptor.Result, clock string) raptor.Journey {
	t.Helper()
	j, ok := res.Fastest()
	if !ok {
		t.Fatalf("no journey found, wanted arrival %s", clock)
	}
	if got := j.Arrival.String(); got != feedtest.MustTime(t, clock).String() {
		t.Fatalf("arrival = %s, want %s", got, clock)
	}
	return j
}

// A single train, no changes: the simplest thing that must work.
func TestDirectTrip(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B", "C").
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"), feedtest.At("C", "09:20")).
		Load(t)

	res := search(t, f, "A", "C", "08:00", 0)
	j := wantArrival(t, res, "09:20")
	if j.Transfers != 0 || j.Trips != 1 {
		t.Fatalf("transfers = %d, trips = %d; want 0 and 1", j.Transfers, j.Trips)
	}
	if len(j.Legs) != 1 || j.Legs[0].Kind != raptor.LegRide {
		t.Fatalf("legs = %+v", j.Legs)
	}
	if got := len(j.Legs[0].Intermediate); got != 1 {
		t.Fatalf("intermediate stops = %d, want 1 (B)", got)
	}
	if f.StopIDs[j.Legs[0].Intermediate[0]] != "B" {
		t.Fatalf("intermediate stop = %s, want B", f.StopIDs[j.Legs[0].Intermediate[0]])
	}
}

// Departing after the only train has gone must find nothing, not the train.
func TestDepartureAfterLastTrain(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B").
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Load(t)
	if res := search(t, f, "A", "B", "09:01", 0); len(res.Journeys) != 0 {
		t.Fatalf("expected no journey, got %+v", res.Journeys)
	}
}

func TestBoardingAtTheOriginNeedsNoChangeTime(t *testing.T) {
	// The traveller is already at A, so a train leaving at exactly the query
	// time is catchable even though A's minimum transfer is 4 minutes.
	f := feedtest.New().
		Stops("A", "B").
		MinTransfer("A", 240).
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Load(t)
	wantArrival(t, search(t, f, "A", "B", "09:00", 0), "09:10")
}

func TestTransferRespectsMinimumChangeTime(t *testing.T) {
	// Arrive at B at 09:10. B needs 8 minutes to change. The 09:15 onward
	// train is therefore NOT catchable; the 09:20 one is.
	f := feedtest.New().
		Stops("A", "B", "C").
		MinTransfer("B", 480).
		Trip("R1", "WD", "IN", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Trip("R2", "WD", "TIGHT", feedtest.At("B", "09:15"), feedtest.At("C", "09:25")).
		Trip("R2", "WD", "OK", feedtest.At("B", "09:20"), feedtest.At("C", "09:30")).
		Load(t)

	j := wantArrival(t, search(t, f, "A", "C", "08:00", 0), "09:30")
	if j.Transfers != 1 {
		t.Fatalf("transfers = %d, want 1", j.Transfers)
	}
	if got := f.Trips[j.Legs[1].Trip].GTFSTripID; got != "OK" {
		t.Fatalf("took trip %s; the 09:15 connection is too tight to make", got)
	}
}

func TestConnectionExactlyAtTheMinimumIsAllowed(t *testing.T) {
	// Arrive 09:10, 4 minute change, depart 09:14: exactly enough.
	f := feedtest.New().
		Stops("A", "B", "C").
		MinTransfer("B", 240).
		Trip("R1", "WD", "IN", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Trip("R2", "WD", "OUT", feedtest.At("B", "09:14"), feedtest.At("C", "09:24")).
		Load(t)
	wantArrival(t, search(t, f, "A", "C", "08:00", 0), "09:24")
}

func TestFootpathIsUsedAsAWalkLeg(t *testing.T) {
	// A train to B, a 5 minute walk B->X, then a train X->C.
	f := feedtest.New().
		Stops("A", "B", "X", "C").
		Footpath("B", "X", 300).
		Footpath("X", "B", 300).
		Trip("R1", "WD", "IN", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Trip("R2", "WD", "OUT", feedtest.At("X", "09:30"), feedtest.At("C", "09:40")).
		Load(t)

	j := wantArrival(t, search(t, f, "A", "C", "08:00", 0), "09:40")
	if len(j.Legs) != 3 {
		t.Fatalf("legs = %d, want 3 (ride, walk, ride): %+v", len(j.Legs), j.Legs)
	}
	if j.Legs[1].Kind != raptor.LegWalk {
		t.Fatalf("middle leg should be a walk, got %s", j.Legs[1].Kind)
	}
	if j.WalkSeconds != 300 {
		t.Fatalf("walk seconds = %d, want 300", j.WalkSeconds)
	}
	// Two trains means one transfer: the walk is not a transfer of its own.
	if j.Transfers != 1 {
		t.Fatalf("transfers = %d, want 1", j.Transfers)
	}
}

func TestWalkOnlyJourney(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B").
		Footpath("A", "B", 600).
		Footpath("B", "A", 600).
		Trip("R1", "WD", "T1", feedtest.At("A", "23:00"), feedtest.At("B", "23:30")).
		Load(t)

	res := search(t, f, "A", "B", "09:00", 0)
	j := wantArrival(t, res, "09:10")
	if j.Trips != 0 || j.Transfers != 0 {
		t.Fatalf("walk-only journey: trips = %d, transfers = %d", j.Trips, j.Transfers)
	}
	if len(j.Legs) != 1 || j.Legs[0].Kind != raptor.LegWalk {
		t.Fatalf("legs = %+v", j.Legs)
	}
}

func TestParetoFastestVersusFewestTransfers(t *testing.T) {
	// Direct slow train arrives 10:00 with no change.
	// Two fast trains arrive 09:40 with one change.
	// Both must be offered: neither dominates the other.
	f := feedtest.New().
		Stops("A", "B", "C").
		MinTransfer("B", 120).
		Trip("SLOW", "WD", "DIRECT", feedtest.At("A", "09:00"), feedtest.At("B", "09:30"), feedtest.At("C", "10:00")).
		Trip("F1", "WD", "LEG1", feedtest.At("A", "09:05"), feedtest.At("B", "09:20")).
		Trip("F2", "WD", "LEG2", feedtest.At("B", "09:25"), feedtest.At("C", "09:40")).
		Load(t)

	res := search(t, f, "A", "C", "08:00", 0)
	if len(res.Journeys) != 2 {
		t.Fatalf("want 2 Pareto journeys, got %d: %+v", len(res.Journeys), res.Journeys)
	}
	few, _ := res.FewestTransfers()
	fast, _ := res.Fastest()
	if few.Transfers != 0 || few.Arrival != feedtest.MustTime(t, "10:00") {
		t.Fatalf("fewest-transfers journey = %+v", few)
	}
	if fast.Transfers != 1 || fast.Arrival != feedtest.MustTime(t, "09:40") {
		t.Fatalf("fastest journey = %+v", fast)
	}
	// Ordered by increasing trips, so the fewest-change option comes first.
	if res.Journeys[0].Trips > res.Journeys[1].Trips {
		t.Fatal("journeys should be ordered by increasing number of trips")
	}
}

func TestADominatedOptionIsNotOffered(t *testing.T) {
	// A one-change route that is also SLOWER than the direct train is strictly
	// worse on both axes, so it must not appear in the Pareto set.
	f := feedtest.New().
		Stops("A", "B", "C").
		Trip("SLOW", "WD", "DIRECT", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"), feedtest.At("C", "09:20")).
		Trip("F1", "WD", "LEG1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Trip("F2", "WD", "LEG2", feedtest.At("B", "09:40"), feedtest.At("C", "10:00")).
		Load(t)

	res := search(t, f, "A", "C", "08:00", 0)
	if len(res.Journeys) != 1 {
		t.Fatalf("want 1 journey, got %d: %+v", len(res.Journeys), res.Journeys)
	}
	if res.Journeys[0].Transfers != 0 {
		t.Fatalf("the surviving journey should be the direct one, got %+v", res.Journeys[0])
	}
}

func TestMaxRoundsCapsTheNumberOfTrips(t *testing.T) {
	// A chain needing three trains. With MaxRounds=2 it must not be found.
	b := feedtest.New().Stops("A", "B", "C", "D").MinTransfer("B", 60).MinTransfer("C", 60)
	b.Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"))
	b.Trip("R2", "WD", "T2", feedtest.At("B", "09:20"), feedtest.At("C", "09:30"))
	b.Trip("R3", "WD", "T3", feedtest.At("C", "09:40"), feedtest.At("D", "09:50"))
	f := b.Load(t)

	if res := search(t, f, "A", "D", "08:00", 2); len(res.Journeys) != 0 {
		t.Fatalf("two rounds cannot reach D in three trains, got %+v", res.Journeys)
	}
	j := wantArrival(t, search(t, f, "A", "D", "08:00", 3), "09:50")
	if j.Trips != 3 {
		t.Fatalf("trips = %d, want 3", j.Trips)
	}
}

func TestTimesPastMidnight(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B", "C").
		Trip("R1", "WD", "LATE", feedtest.At("A", "23:50"), feedtest.At("B", "24:10"), feedtest.At("C", "25:40")).
		Load(t)
	j := wantArrival(t, search(t, f, "A", "C", "23:00", 0), "25:40")
	if j.Arrival.String() != "25:40:00" {
		t.Fatalf("arrival rendered as %s", j.Arrival)
	}
}

func TestServiceDayIsRespected(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B").
		Service("SAT", 0, 0, 0, 0, 0, 1, 0).
		Trip("R1", "WD", "WEEKDAY", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Trip("R1", "SAT", "SATURDAY", feedtest.At("A", "10:00"), feedtest.At("B", "10:10")).
		Load(t)

	s := raptor.NewSearcher(f)
	a := feedtest.MustStop(t, f, "A")
	bStop := feedtest.MustStop(t, f, "B")

	mon, err := s.Search(raptor.Query{Origin: a, Destination: bStop, Departure: 0, Day: gtfs.Monday})
	if err != nil {
		t.Fatal(err)
	}
	if j, _ := mon.Fastest(); j.Arrival != feedtest.MustTime(t, "09:10") {
		t.Fatalf("Monday arrival = %s", j.Arrival)
	}

	sat, err := s.Search(raptor.Query{Origin: a, Destination: bStop, Departure: 0, Day: gtfs.Saturday})
	if err != nil {
		t.Fatal(err)
	}
	if j, _ := sat.Fastest(); j.Arrival != feedtest.MustTime(t, "10:10") {
		t.Fatalf("Saturday arrival = %s", j.Arrival)
	}

	sun, err := s.Search(raptor.Query{Origin: a, Destination: bStop, Departure: 0, Day: gtfs.Sunday})
	if err != nil {
		t.Fatal(err)
	}
	if len(sun.Journeys) != 0 {
		t.Fatalf("this feed has no Sunday service, got %+v", sun.Journeys)
	}
}

func TestUnreachableDestination(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B", "ISLAND").
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Trip("R2", "WD", "T2", feedtest.At("ISLAND", "09:00"), feedtest.At("ISLAND", "09:01")).
		Load(t)
	if res := search(t, f, "A", "ISLAND", "08:00", 0); len(res.Journeys) != 0 {
		t.Fatalf("expected no journey to an unconnected stop, got %+v", res.Journeys)
	}
}

func TestOriginEqualsDestination(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B").
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Load(t)
	res := search(t, f, "A", "A", "09:00", 0)
	// Already there: nothing to offer, and certainly no train.
	for _, j := range res.Journeys {
		if j.Trips > 0 {
			t.Fatalf("a journey from A to A should not board a train: %+v", j)
		}
	}
}

func TestSearcherIsReusableAcrossQueries(t *testing.T) {
	// Scratch space is reused between searches; stale state would show up as
	// a second query returning the first one's answer.
	f := feedtest.New().
		Stops("A", "B", "C").
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"), feedtest.At("C", "09:20")).
		Trip("R1", "WD", "T2", feedtest.At("A", "10:00"), feedtest.At("B", "10:10"), feedtest.At("C", "10:20")).
		Load(t)

	s := raptor.NewSearcher(f)
	a, c := feedtest.MustStop(t, f, "A"), feedtest.MustStop(t, f, "C")
	for _, tc := range []struct{ depart, want string }{
		{"08:00", "09:20"},
		{"09:30", "10:20"},
		{"08:00", "09:20"},
		{"10:30", ""},
	} {
		res, err := s.Search(raptor.Query{
			Origin: a, Destination: c,
			Departure: feedtest.MustTime(t, tc.depart), Day: gtfs.Monday,
		})
		if err != nil {
			t.Fatal(err)
		}
		j, ok := res.Fastest()
		if tc.want == "" {
			if ok {
				t.Fatalf("depart %s: expected no journey, got %s", tc.depart, j.Arrival)
			}
			continue
		}
		if !ok || j.Arrival != feedtest.MustTime(t, tc.want) {
			t.Fatalf("depart %s: arrival = %s, want %s", tc.depart, j.Arrival, tc.want)
		}
	}
}

func TestJourneyLegsAreContiguousAndOrdered(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B", "X", "C").
		MinTransfer("B", 120).
		Footpath("B", "X", 300).
		Footpath("X", "B", 300).
		Trip("R1", "WD", "IN", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Trip("R2", "WD", "OUT", feedtest.At("X", "09:30"), feedtest.At("C", "09:40")).
		Load(t)

	j := wantArrival(t, search(t, f, "A", "C", "08:00", 0), "09:40")
	if j.Legs[0].From != feedtest.MustStop(t, f, "A") {
		t.Fatal("first leg must start at the origin")
	}
	if j.Legs[len(j.Legs)-1].To != feedtest.MustStop(t, f, "C") {
		t.Fatal("last leg must end at the destination")
	}
	for i := 1; i < len(j.Legs); i++ {
		if j.Legs[i-1].To != j.Legs[i].From {
			t.Fatalf("leg %d ends at %s but leg %d starts at %s",
				i-1, f.StopIDs[j.Legs[i-1].To], i, f.StopIDs[j.Legs[i].From])
		}
		if j.Legs[i].DepartAt < j.Legs[i-1].ArriveAt {
			t.Fatalf("leg %d departs before leg %d arrives", i, i-1)
		}
	}
}

// ---- real feed ----

func TestRealFeedAndheriToCSMT(t *testing.T) {
	f := feedtest.LoadRealFeed(t)
	res := search(t, f, "ANDHERI", "CSMT", "09:00", 0)
	if len(res.Journeys) == 0 {
		t.Fatal("no Andheri -> CSMT journey at 09:00 on a weekday")
	}
	fast, _ := res.Fastest()
	// A direct Harbour-line run is about 46 minutes; anything under 25 or
	// over 90 would mean something is wrong with the data or the search.
	dur := fast.Arrival - fast.Departure
	if dur < 25*60 || dur > 90*60 {
		t.Fatalf("Andheri -> CSMT took %s, which is implausible", dur)
	}
	if fast.Departure < feedtest.MustTime(t, "09:00") {
		t.Fatalf("journey departs %s, before the requested 09:00", fast.Departure)
	}
	for _, j := range res.Journeys {
		if j.Transfers > 4 {
			t.Errorf("journey with %d transfers should not be offered", j.Transfers)
		}
	}
	t.Logf("%d Pareto options; fastest %s -> %s (%s, %d transfers)",
		len(res.Journeys), fast.Departure, fast.Arrival,
		fast.Arrival-fast.Departure, fast.Transfers)
}

func TestRealFeedJourneysAreSelfConsistent(t *testing.T) {
	f := feedtest.LoadRealFeed(t)
	s := raptor.NewSearcher(f)
	pairs := [][2]string{
		{"ANDHERI", "CSMT"}, {"CHURCHGATE", "VIRAR"}, {"THANE", "PANVEL"},
		{"DADAR", "KALYAN"}, {"BORIVALI", "BANDRA"}, {"VASHI", "CSMT"},
		{"PAREL", "ANDHERI"}, {"KURLA", "CHURCHGATE"},
	}
	for _, pr := range pairs {
		res, err := s.Search(raptor.Query{
			Origin:      feedtest.MustStop(t, f, pr[0]),
			Destination: feedtest.MustStop(t, f, pr[1]),
			Departure:   feedtest.MustTime(t, "09:00"),
			Day:         gtfs.Monday,
		})
		if err != nil {
			t.Fatalf("%s -> %s: %v", pr[0], pr[1], err)
		}
		if len(res.Journeys) == 0 {
			t.Errorf("%s -> %s: no journey at 09:00 on a weekday", pr[0], pr[1])
			continue
		}
		for _, j := range res.Journeys {
			if j.Departure < feedtest.MustTime(t, "09:00") {
				t.Errorf("%s -> %s: departs %s, before the query time", pr[0], pr[1], j.Departure)
			}
			if j.Arrival <= j.Departure {
				t.Errorf("%s -> %s: arrives %s, at or before departure %s",
					pr[0], pr[1], j.Arrival, j.Departure)
			}
			for i := 1; i < len(j.Legs); i++ {
				if j.Legs[i-1].To != j.Legs[i].From {
					t.Errorf("%s -> %s: legs are not contiguous", pr[0], pr[1])
					break
				}
				// Every train-to-train change must respect the interchange time.
				prev, next := j.Legs[i-1], j.Legs[i]
				if prev.Kind == raptor.LegRide && next.Kind == raptor.LegRide {
					gap := next.DepartAt - prev.ArriveAt
					if gap < f.MinTransfer[next.From] {
						t.Errorf("%s -> %s: change at %s allows only %ds but needs %ds",
							pr[0], pr[1], f.StopIDs[next.From], gap, f.MinTransfer[next.From])
					}
				}
			}
		}
	}
}
