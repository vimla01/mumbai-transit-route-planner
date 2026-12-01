package tddijkstra_test

import (
	"testing"

	"lokal/internal/feedtest"
	"lokal/internal/gtfs"
	"lokal/internal/tddijkstra"
)

// WHY these tests exist separately from the oracle: the oracle proves RAPTOR
// and this agree. Agreement is worthless if both are wrong in the same way,
// and they do share the feed and the change-time rule. So the oracle's own
// answers are pinned here against times worked out by hand.

func arrive(t *testing.T, f *gtfs.Feed, from, to, depart string) gtfs.Seconds {
	t.Helper()
	got, _, err := tddijkstra.NewSearcher(f).Search(tddijkstra.Query{
		Origin:      feedtest.MustStop(t, f, from),
		Destination: feedtest.MustStop(t, f, to),
		Departure:   feedtest.MustTime(t, depart),
		Day:         gtfs.Monday,
	})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	return got
}

func wantTime(t *testing.T, got gtfs.Seconds, clock string) {
	t.Helper()
	if want := feedtest.MustTime(t, clock); got != want {
		t.Fatalf("arrival = %s, want %s", got, want)
	}
}

func TestDirectTrip(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B", "C").
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"), feedtest.At("C", "09:20")).
		Load(t)
	wantTime(t, arrive(t, f, "A", "C", "08:00"), "09:20")
	wantTime(t, arrive(t, f, "A", "B", "08:00"), "09:10")
	wantTime(t, arrive(t, f, "B", "C", "09:00"), "09:20")
}

func TestRidingThroughAStopCostsNoChangeTime(t *testing.T) {
	// B needs 30 minutes to change trains, but a passenger staying aboard
	// passes through it for free. Arrival at C must still be 09:20.
	f := feedtest.New().
		Stops("A", "B", "C").
		MinTransfer("B", 1800).
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"), feedtest.At("C", "09:20")).
		Load(t)
	wantTime(t, arrive(t, f, "A", "C", "08:00"), "09:20")
}

func TestChangeTimeIsChargedWhenBoardingAgain(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B", "C").
		MinTransfer("B", 480).
		Trip("R1", "WD", "IN", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Trip("R2", "WD", "TIGHT", feedtest.At("B", "09:15"), feedtest.At("C", "09:25")).
		Trip("R2", "WD", "OK", feedtest.At("B", "09:20"), feedtest.At("C", "09:30")).
		Load(t)
	// 09:10 + 8 min = 09:18, so the 09:15 is missed and the 09:20 is taken.
	wantTime(t, arrive(t, f, "A", "C", "08:00"), "09:30")
}

func TestNoChangeTimeAtTheOrigin(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B").
		MinTransfer("A", 3600).
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Load(t)
	wantTime(t, arrive(t, f, "A", "B", "09:00"), "09:10")
}

func TestFootpath(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B").
		Footpath("A", "B", 600).Footpath("B", "A", 600).
		Trip("R1", "WD", "T1", feedtest.At("A", "23:00"), feedtest.At("B", "23:30")).
		Load(t)
	wantTime(t, arrive(t, f, "A", "B", "09:00"), "09:10")
}

func TestWalkThenRide(t *testing.T) {
	f := feedtest.New().
		Stops("A", "X", "C").
		Footpath("A", "X", 300).Footpath("X", "A", 300).
		Trip("R1", "WD", "T1", feedtest.At("X", "09:30"), feedtest.At("C", "09:40")).
		Load(t)
	// Walk A->X arriving 09:05, wait, board 09:30 (X needs 4 min, satisfied).
	wantTime(t, arrive(t, f, "A", "C", "09:00"), "09:40")
}

func TestUnreachableReturnsInvalid(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B", "ISLAND").
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Trip("R2", "WD", "T2", feedtest.At("ISLAND", "09:00"), feedtest.At("ISLAND", "09:01")).
		Load(t)
	if got := arrive(t, f, "A", "ISLAND", "08:00"); got != gtfs.Invalid {
		t.Fatalf("arrival = %s, want Invalid", got)
	}
}

func TestAfterTheLastTrain(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B").
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Load(t)
	if got := arrive(t, f, "A", "B", "09:01"); got != gtfs.Invalid {
		t.Fatalf("arrival = %s, want Invalid", got)
	}
}

func TestTimesPastMidnight(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B", "C").
		Trip("R1", "WD", "LATE", feedtest.At("A", "23:50"), feedtest.At("B", "24:10"), feedtest.At("C", "25:40")).
		Load(t)
	wantTime(t, arrive(t, f, "A", "C", "23:00"), "25:40")
}

func TestServiceDayIsRespected(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B").
		Service("SAT", 0, 0, 0, 0, 0, 1, 0).
		Trip("R1", "WD", "WEEKDAY", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Trip("R1", "SAT", "SATURDAY", feedtest.At("A", "10:00"), feedtest.At("B", "10:10")).
		Load(t)

	s := tddijkstra.NewSearcher(f)
	a, b := feedtest.MustStop(t, f, "A"), feedtest.MustStop(t, f, "B")
	for _, tc := range []struct {
		day  gtfs.Day
		want gtfs.Seconds
	}{
		{gtfs.Monday, feedtest.MustTime(t, "09:10")},
		{gtfs.Saturday, feedtest.MustTime(t, "10:10")},
		{gtfs.Sunday, gtfs.Invalid},
	} {
		got, _, err := s.Search(tddijkstra.Query{Origin: a, Destination: b, Departure: 0, Day: tc.day})
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("%s: arrival = %s, want %s", tc.day, got, tc.want)
		}
	}
}

func TestFasterLaterTrainWins(t *testing.T) {
	// Leaving later on an express must beat leaving earlier on a stopper.
	// A shortest-path search that minimised departure time instead of arrival
	// time would get this wrong.
	f := feedtest.New().
		Stops("A", "B", "C", "D").
		Trip("LOCAL", "WD", "STOPPER", feedtest.At("A", "09:00"), feedtest.At("B", "09:20"),
			feedtest.At("C", "09:40"), feedtest.At("D", "10:00")).
		Trip("EXP", "WD", "EXPRESS", feedtest.At("A", "09:10"), feedtest.At("D", "09:35")).
		Load(t)
	wantTime(t, arrive(t, f, "A", "D", "08:00"), "09:35")
}

func TestSearcherIsReusable(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B", "C").
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"), feedtest.At("C", "09:20")).
		Trip("R1", "WD", "T2", feedtest.At("A", "10:00"), feedtest.At("B", "10:10"), feedtest.At("C", "10:20")).
		Load(t)

	s := tddijkstra.NewSearcher(f)
	a, c := feedtest.MustStop(t, f, "A"), feedtest.MustStop(t, f, "C")
	for _, tc := range []struct {
		depart string
		want   gtfs.Seconds
	}{
		{"08:00", feedtest.MustTime(t, "09:20")},
		{"09:30", feedtest.MustTime(t, "10:20")},
		{"08:00", feedtest.MustTime(t, "09:20")},
		{"10:30", gtfs.Invalid},
	} {
		got, _, err := s.Search(tddijkstra.Query{
			Origin: a, Destination: c,
			Departure: feedtest.MustTime(t, tc.depart), Day: gtfs.Monday,
		})
		if err != nil {
			t.Fatal(err)
		}
		if got != tc.want {
			t.Fatalf("depart %s: arrival = %s, want %s", tc.depart, got, tc.want)
		}
	}
}

func TestOriginOutOfRangeIsAnError(t *testing.T) {
	f := feedtest.New().
		Stops("A", "B").
		Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
		Load(t)
	if _, _, err := tddijkstra.NewSearcher(f).Search(tddijkstra.Query{Origin: 99, Destination: 0}); err == nil {
		t.Fatal("expected an out-of-range origin to error")
	}
}

func TestRealFeedAndheriToCSMT(t *testing.T) {
	f := feedtest.LoadRealFeed(t)
	got := arrive(t, f, "ANDHERI", "CSMT", "09:00")
	if got == gtfs.Invalid {
		t.Fatal("no Andheri -> CSMT arrival at 09:00 on a weekday")
	}
	dur := got - feedtest.MustTime(t, "09:00")
	if dur < 25*60 || dur > 90*60 {
		t.Fatalf("Andheri -> CSMT arrival %s is implausible", got)
	}
	t.Logf("earliest arrival at CSMT: %s", got)
}
