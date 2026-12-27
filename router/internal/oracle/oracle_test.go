// Package oracle_test cross-checks RAPTOR against time-dependent Dijkstra.
//
// WHY THIS IS THE MOST IMPORTANT TEST IN THE PROJECT
// Every other test asserts what I believed the answer should be. This one
// asserts that two independently written algorithms, which share only the
// loaded feed and the change-time rule, reach the same earliest arrival on a
// thousand queries. A bug would have to exist identically in a round-based
// scan and in a Dijkstra over a time-expanded graph to survive it.
//
// It is also what makes the Phase 6 benchmark meaningful: comparing the speed
// of two implementations is only interesting once they are known to compute
// the same thing.
package oracle_test

import (
	"fmt"
	"math/rand"
	"sort"
	"testing"

	"lokal/internal/feedtest"
	"lokal/internal/gtfs"
	"lokal/internal/raptor"
	"lokal/internal/tddijkstra"
)

// oracleSeed is fixed so a failure is reproducible: the same seed produces the
// same thousand queries on every run and every machine.
const oracleSeed = 20261201

// oracleRounds is deliberately far above raptor.DefaultMaxRounds. The oracle
// is testing whether the two searches agree, not whether a five-round cap is
// enough -- that is measured separately by TestDefaultRoundCapLosesNothing.
const oracleRounds = 12

type query struct {
	origin, dest gtfs.StopIdx
	depart       gtfs.Seconds
	day          gtfs.Day
}

func (q query) describe(f *gtfs.Feed) string {
	return fmt.Sprintf("%s -> %s departing %s on a %s",
		f.StopIDs[q.origin], f.StopIDs[q.dest], q.depart, q.day)
}

// randomQueries builds n reproducible queries over the feed.
//
// Departure times span 04:00 to 23:00, which is the span of real service;
// sampling uniformly over the whole day would waste most queries on hours
// when nothing runs and weaken the test.
func randomQueries(f *gtfs.Feed, n int, seed int64, days []gtfs.Day) []query {
	rng := rand.New(rand.NewSource(seed))
	stops := gtfs.StopIdx(f.NumStops())
	out := make([]query, 0, n)
	for len(out) < n {
		o := gtfs.StopIdx(rng.Intn(int(stops)))
		d := gtfs.StopIdx(rng.Intn(int(stops)))
		if o == d {
			continue
		}
		out = append(out, query{
			origin: o,
			dest:   d,
			depart: gtfs.Seconds(4*3600 + rng.Intn(19*3600)),
			day:    days[rng.Intn(len(days))],
		})
	}
	return out
}

// TestRaptorMatchesTimeDependentDijkstra is the Phase 3 correctness oracle.
func TestRaptorMatchesTimeDependentDijkstra(t *testing.T) {
	f := feedtest.LoadRealFeed(t)
	runOracle(t, f, "the real feed", randomQueries(f, 1000, oracleSeed,
		[]gtfs.Day{gtfs.Monday, gtfs.Saturday}))
}

// TestRaptorMatchesTimeDependentDijkstraOnGeneratedNetwork is the same oracle
// over a network built in code rather than loaded from data/.
//
// WHY BOTH
// The real feed is the better test: it has the quirks that generated data
// cannot invent, and it is the thing the engine actually serves. But it is
// gitignored, so it is exactly the test CI cannot run -- and before this
// existed, a clean checkout ran `go test ./...`, skipped the oracle, and
// printed ok. This one always runs. It is weaker evidence and does not
// replace the test above; it is there so that "CI is green" means something
// about correctness rather than only about compilation.
func TestRaptorMatchesTimeDependentDijkstraOnGeneratedNetwork(t *testing.T) {
	// Only weekdays: the generated calendar has one weekday-only service, so
	// Saturday queries would all be unreachable and prove nothing.
	f := feedtest.LoadSynthetic(t, feedtest.SyntheticOptions{Seed: oracleSeed})
	t.Logf("generated network: %d stops, %d trips, %d routes",
		f.NumStops(), len(f.Trips), len(f.Routes))
	runOracle(t, f, "the generated network",
		randomQueries(f, 1000, oracleSeed, []gtfs.Day{gtfs.Monday}))
}

// runOracle searches every query both ways and fails on any disagreement.
//
// Shared by the real and generated runs so that neither can drift into being
// a laxer check than the other.
func runOracle(t *testing.T, f *gtfs.Feed, label string, queries []query) {
	t.Helper()
	rs := raptor.NewSearcher(f)
	ds := tddijkstra.NewSearcher(f)

	var reachable, unreachable, mismatches int
	for i, q := range queries {
		res, err := rs.Search(raptor.Query{
			Origin: q.origin, Destination: q.dest,
			Departure: q.depart, Day: q.day, MaxRounds: oracleRounds,
		})
		if err != nil {
			t.Fatalf("query %d (%s): RAPTOR: %v", i, q.describe(f), err)
		}
		raptorArrival := gtfs.Invalid
		if j, ok := res.Fastest(); ok {
			raptorArrival = j.Arrival
		}

		dijkstraArrival, _, err := ds.Search(tddijkstra.Query{
			Origin: q.origin, Destination: q.dest,
			Departure: q.depart, Day: q.day,
		})
		if err != nil {
			t.Fatalf("query %d (%s): TD-Dijkstra: %v", i, q.describe(f), err)
		}

		if raptorArrival != dijkstraArrival {
			mismatches++
			if mismatches <= 10 {
				t.Errorf("query %d (%s): RAPTOR %s, TD-Dijkstra %s",
					i, q.describe(f), raptorArrival, dijkstraArrival)
			}
			continue
		}
		if dijkstraArrival == gtfs.Invalid {
			unreachable++
		} else {
			reachable++
		}
	}
	if mismatches > 0 {
		t.Fatalf("%s: %d of %d queries disagreed", label, mismatches, len(queries))
	}
	t.Logf("%s: %d queries agreed: %d reachable, %d unreachable",
		label, len(queries), reachable, unreachable)

	// A test where nothing is reachable would pass while proving nothing.
	if reachable < len(queries)/2 {
		t.Fatalf("%s: only %d of %d queries found a journey; the oracle is "+
			"not exercising the search", label, reachable, len(queries))
	}
}

// TestDefaultRoundCapLosesNothing checks the production five-round cap against
// the generous cap the oracle uses. If this ever fails, DefaultMaxRounds is
// too small for this network and the engine is quietly returning slow answers.
func TestDefaultRoundCapLosesNothing(t *testing.T) {
	f := feedtest.LoadRealFeed(t)
	queries := randomQueries(f, 1000, oracleSeed, []gtfs.Day{gtfs.Monday, gtfs.Saturday})

	s := raptor.NewSearcher(f)
	worse, maxTripsSeen := 0, 0
	for i, q := range queries {
		capped, err := s.Search(raptor.Query{
			Origin: q.origin, Destination: q.dest, Departure: q.depart,
			Day: q.day, MaxRounds: raptor.DefaultMaxRounds,
		})
		if err != nil {
			t.Fatal(err)
		}
		generous, err := s.Search(raptor.Query{
			Origin: q.origin, Destination: q.dest, Departure: q.depart,
			Day: q.day, MaxRounds: oracleRounds,
		})
		if err != nil {
			t.Fatal(err)
		}
		a, b := gtfs.Invalid, gtfs.Invalid
		if j, ok := capped.Fastest(); ok {
			a = j.Arrival
		}
		if j, ok := generous.Fastest(); ok {
			b = j.Arrival
			if j.Trips > maxTripsSeen {
				maxTripsSeen = j.Trips
			}
		}
		if a != b {
			worse++
			if worse <= 5 {
				t.Errorf("query %d (%s): %d rounds gives %s but %d rounds gives %s",
					i, q.describe(f), raptor.DefaultMaxRounds, a, oracleRounds, b)
			}
		}
	}
	if worse > 0 {
		t.Fatalf("%d queries do worse under the default round cap", worse)
	}
	t.Logf("the %d-round cap costs nothing; the most trips any optimal journey used was %d",
		raptor.DefaultMaxRounds, maxTripsSeen)
}

// TestParetoSetIsWellFormed checks the shape of the answer, not just its
// fastest member: options must improve strictly on both axes.
func TestParetoSetIsWellFormed(t *testing.T) {
	f := feedtest.LoadRealFeed(t)
	queries := randomQueries(f, 300, oracleSeed+1, []gtfs.Day{gtfs.Monday})
	s := raptor.NewSearcher(f)

	for i, q := range queries {
		res, err := s.Search(raptor.Query{
			Origin: q.origin, Destination: q.dest, Departure: q.depart, Day: q.day,
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(res.Journeys) == 0 {
			continue
		}
		for n := 1; n < len(res.Journeys); n++ {
			prev, cur := res.Journeys[n-1], res.Journeys[n]
			if cur.Trips <= prev.Trips {
				t.Fatalf("query %d (%s): journeys not ordered by trips (%d then %d)",
					i, q.describe(f), prev.Trips, cur.Trips)
			}
			if cur.Arrival >= prev.Arrival {
				t.Fatalf("query %d (%s): journey with more trips (%d) does not "+
					"arrive earlier (%s vs %s), so it is dominated and should "+
					"not be offered", i, q.describe(f), cur.Trips, cur.Arrival, prev.Arrival)
			}
		}
		for _, j := range res.Journeys {
			if j.Departure < q.depart {
				t.Fatalf("query %d (%s): journey departs %s, before the query time",
					i, q.describe(f), j.Departure)
			}
			if err := checkJourney(f, j); err != nil {
				t.Fatalf("query %d (%s): %v", i, q.describe(f), err)
			}
		}
	}
}

// checkJourney verifies a reconstructed itinerary is physically possible.
//
// The oracle compares arrival TIMES, which is a weaker claim than the journey
// being real: a search could report the right time and hand back nonsense
// legs. This closes that gap.
func checkJourney(f *gtfs.Feed, j raptor.Journey) error {
	if len(j.Legs) == 0 {
		return fmt.Errorf("journey has no legs but claims to arrive at %s", j.Arrival)
	}
	for i, leg := range j.Legs {
		if leg.ArriveAt < leg.DepartAt {
			return fmt.Errorf("leg %d arrives before it departs", i)
		}
		if i > 0 {
			prev := j.Legs[i-1]
			if prev.To != leg.From {
				return fmt.Errorf("leg %d starts at %s but leg %d ended at %s",
					i, f.StopIDs[leg.From], i-1, f.StopIDs[prev.To])
			}
			if leg.DepartAt < prev.ArriveAt {
				return fmt.Errorf("leg %d departs %s before leg %d arrives %s",
					i, leg.DepartAt, i-1, prev.ArriveAt)
			}
			if prev.Kind == raptor.LegRide && leg.Kind == raptor.LegRide {
				if gap := leg.DepartAt - prev.ArriveAt; gap < f.MinTransfer[leg.From] {
					return fmt.Errorf("change at %s allows %ds but needs %ds",
						f.StopIDs[leg.From], gap, f.MinTransfer[leg.From])
				}
			}
		}
		if leg.Kind != raptor.LegRide {
			continue
		}
		// The leg must match the timetable it claims to use.
		route := f.Routes[leg.Route]
		stops := f.RouteStops[route.StopsStart:route.StopsEnd]
		boardPos, alightPos := int32(-1), int32(-1)
		for pos, p := range stops {
			if p == leg.From && boardPos < 0 {
				boardPos = int32(pos)
			}
			if p == leg.To && boardPos >= 0 && int32(pos) > boardPos {
				alightPos = int32(pos)
				break
			}
		}
		if boardPos < 0 || alightPos < 0 {
			return fmt.Errorf("leg %d claims route %d does not visit %s then %s",
				i, leg.Route, f.StopIDs[leg.From], f.StopIDs[leg.To])
		}
		if got := f.Departure(leg.Trip, boardPos); got != leg.DepartAt {
			return fmt.Errorf("leg %d departs %s but the timetable says %s", i, leg.DepartAt, got)
		}
		if got := f.Arrival(leg.Trip, alightPos); got != leg.ArriveAt {
			return fmt.Errorf("leg %d arrives %s but the timetable says %s", i, leg.ArriveAt, got)
		}
		if !f.Trips[leg.Trip].Days.Runs(gtfs.Monday) && !f.Trips[leg.Trip].Days.Runs(gtfs.Saturday) {
			return fmt.Errorf("leg %d uses trip %s, which runs on no queried day",
				i, f.Trips[leg.Trip].GTFSTripID)
		}
	}
	if j.Arrival != j.Legs[len(j.Legs)-1].ArriveAt {
		return fmt.Errorf("journey arrival %s does not match its last leg", j.Arrival)
	}
	return nil
}

// TestOracleOnSyntheticEdgeCases runs the cross-check on small feeds built to
// provoke the cases the real timetable may not contain.
func TestOracleOnSyntheticEdgeCases(t *testing.T) {
	cases := map[string]*feedtest.Builder{
		"tight connection refused": feedtest.New().
			Stops("A", "B", "C").MinTransfer("B", 480).
			Trip("R1", "WD", "IN", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
			Trip("R2", "WD", "TIGHT", feedtest.At("B", "09:15"), feedtest.At("C", "09:25")).
			Trip("R2", "WD", "OK", feedtest.At("B", "09:20"), feedtest.At("C", "09:30")),

		"footpath beats waiting": feedtest.New().
			Stops("A", "B", "X", "C").
			Footpath("B", "X", 300).Footpath("X", "B", 300).
			Trip("R1", "WD", "IN", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
			Trip("R2", "WD", "SLOWSAME", feedtest.At("B", "10:30"), feedtest.At("C", "10:40")).
			Trip("R3", "WD", "FASTWALK", feedtest.At("X", "09:30"), feedtest.At("C", "09:40")),

		"past midnight": feedtest.New().
			Stops("A", "B", "C").
			Trip("R1", "WD", "LATE", feedtest.At("A", "23:50"), feedtest.At("B", "24:10"), feedtest.At("C", "25:40")),

		"three changes": feedtest.New().
			Stops("A", "B", "C", "D").
			MinTransfer("B", 60).MinTransfer("C", 60).
			Trip("R1", "WD", "T1", feedtest.At("A", "09:00"), feedtest.At("B", "09:10")).
			Trip("R2", "WD", "T2", feedtest.At("B", "09:20"), feedtest.At("C", "09:30")).
			Trip("R3", "WD", "T3", feedtest.At("C", "09:40"), feedtest.At("D", "09:50")),

		"branching with a shortcut": feedtest.New().
			Stops("A", "B", "C", "D").
			Trip("LOCAL", "WD", "ALLSTOPS", feedtest.At("A", "09:00"), feedtest.At("B", "09:15"),
				feedtest.At("C", "09:30"), feedtest.At("D", "09:45")).
			Trip("EXPRESS", "WD", "SKIP", feedtest.At("A", "09:10"), feedtest.At("D", "09:35")),

		"walk only": feedtest.New().
			Stops("A", "B").
			Footpath("A", "B", 600).Footpath("B", "A", 600).
			Trip("R1", "WD", "T1", feedtest.At("A", "23:00"), feedtest.At("B", "23:30")),
	}

	names := make([]string, 0, len(cases))
	for name := range cases {
		names = append(names, name)
	}
	sort.Strings(names)

	for _, name := range names {
		t.Run(name, func(t *testing.T) {
			f := cases[name].Load(t)
			rs := raptor.NewSearcher(f)
			ds := tddijkstra.NewSearcher(f)
			// Exhaustive over this tiny feed: every pair, every five minutes.
			for o := 0; o < f.NumStops(); o++ {
				for d := 0; d < f.NumStops(); d++ {
					if o == d {
						continue
					}
					for sec := gtfs.Seconds(8 * 3600); sec <= 24*3600; sec += 300 {
						q := query{origin: gtfs.StopIdx(o), dest: gtfs.StopIdx(d), depart: sec, day: gtfs.Monday}
						res, err := rs.Search(raptor.Query{
							Origin: q.origin, Destination: q.dest,
							Departure: q.depart, Day: q.day, MaxRounds: oracleRounds,
						})
						if err != nil {
							t.Fatal(err)
						}
						got := gtfs.Invalid
						if j, ok := res.Fastest(); ok {
							got = j.Arrival
							if err := checkJourney(f, j); err != nil {
								t.Fatalf("%s: %v", q.describe(f), err)
							}
						}
						want, _, err := ds.Search(tddijkstra.Query{
							Origin: q.origin, Destination: q.dest,
							Departure: q.depart, Day: q.day,
						})
						if err != nil {
							t.Fatal(err)
						}
						if got != want {
							t.Fatalf("%s: RAPTOR %s, TD-Dijkstra %s", q.describe(f), got, want)
						}
					}
				}
			}
		})
	}
}
