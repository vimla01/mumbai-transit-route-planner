package plan_test

import (
	"context"
	"math/rand"
	"testing"

	"lokal/internal/feedtest"
	"lokal/internal/gtfs"
	"lokal/internal/plan"
	"lokal/internal/raptor"
)

// twoStationNetwork builds a street lattice with a station at each end of it
// and one train between them. The lattice has no diagonals, so every walking
// distance is a Manhattan distance and can be checked by hand.
func twoStationNetwork(t *testing.T) (*plan.Planner, *gtfs.Feed) {
	t.Helper()
	b := feedtest.New()
	b.Stop("SOUTH", 19.000, 72.800)
	b.Stop("NORTH", 19.036, 72.800)
	b.Trip("R1", "WD", "T1", feedtest.At("SOUTH", "09:00"), feedtest.At("NORTH", "09:20"))
	b.Trip("R1", "WD", "T2", feedtest.At("SOUTH", "10:00"), feedtest.At("NORTH", "10:20"))
	b.WalkLattice(19.000, 72.800, 19.036, 72.818, 5, 3)
	f, g := b.LoadWithWalk(t)
	p, err := plan.NewPlanner(f, g)
	if err != nil {
		t.Fatalf("NewPlanner: %v", err)
	}
	return p, f
}

func TestPlannerSnapsEveryStop(t *testing.T) {
	p, f := twoStationNetwork(t)
	for i := 0; i < f.NumStops(); i++ {
		if p.StopNode(gtfs.StopIdx(i)) < 0 {
			t.Fatalf("stop %s did not snap to the walk graph", f.StopIDs[i])
		}
	}
}

func TestNewPlannerRejectsAStopOffTheWalkGraph(t *testing.T) {
	// A station far from any street is a configuration error worth catching at
	// startup, not a request that quietly returns nothing.
	b := feedtest.New()
	b.Stop("ONGRID", 19.000, 72.800)
	b.Stop("MAROONED", 21.000, 75.000)
	b.Trip("R1", "WD", "T1", feedtest.At("ONGRID", "09:00"), feedtest.At("MAROONED", "09:20"))
	b.WalkLattice(19.000, 72.800, 19.018, 72.809, 3, 3)
	f, g := b.LoadWithWalk(t)
	if _, err := plan.NewPlanner(f, g); err == nil {
		t.Fatal("expected NewPlanner to reject a stop off the walking network")
	}
}

func TestAddressToAddressUsesAccessTrainEgress(t *testing.T) {
	p, f := twoStationNetwork(t)
	// Start one lattice step east of SOUTH, end one step east of NORTH.
	from := plan.Point{Lat: 19.000, Lon: 72.809}
	to := plan.Point{Lat: 19.036, Lon: 72.809}

	journeys, stats, err := p.Plan(context.Background(), plan.AtPoint(from), plan.AtPoint(to), feedtest.MustTime(t, "08:30"), gtfs.Monday, plan.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(journeys) == 0 {
		t.Fatal("no journey found")
	}
	var transit *plan.Journey
	for i := range journeys {
		if journeys[i].Transit != nil {
			transit = &journeys[i]
			break
		}
	}
	if transit == nil {
		t.Fatalf("no journey used a train: %+v", journeys)
	}
	if transit.Access == nil {
		t.Fatal("journey has no access walk")
	}
	if transit.Egress == nil {
		t.Fatal("journey has no egress walk")
	}
	if f.StopIDs[transit.Access.Stop] != "SOUTH" {
		t.Fatalf("boarded at %s, want SOUTH", f.StopIDs[transit.Access.Stop])
	}
	if f.StopIDs[transit.Egress.Stop] != "NORTH" {
		t.Fatalf("alighted at %s, want NORTH", f.StopIDs[transit.Egress.Stop])
	}
	// The train leaves SOUTH at 09:00 and reaches NORTH at 09:20; the egress
	// walk is added on top.
	if transit.Arrival <= feedtest.MustTime(t, "09:20") {
		t.Fatalf("arrival %s should be after the train reaches NORTH at 09:20", transit.Arrival)
	}
	if stats.AccessCandidates == 0 || stats.EgressCandidates == 0 {
		t.Fatalf("no access candidates: %+v", stats)
	}
	t.Logf("access %.0f m (%s), arrive %s, walked %s total",
		transit.Access.Metres, transit.Access.Seconds, transit.Arrival, transit.WalkSeconds)
}

func TestAccessWalkDelaysBoarding(t *testing.T) {
	// Departing so late that the walk to the station misses the 09:00 train
	// must push the journey onto the 10:00 one. This is the whole point of
	// feeding walking times in as initial arrivals rather than ignoring them.
	p, _ := twoStationNetwork(t)
	from := plan.Point{Lat: 19.000, Lon: 72.818} // two lattice steps out
	to := plan.Point{Lat: 19.036, Lon: 72.800}

	journeys, _, err := p.Plan(context.Background(), plan.AtPoint(from), plan.AtPoint(to), feedtest.MustTime(t, "08:55"), gtfs.Monday,
		plan.Options{MaxAccessMetres: 3000})
	if err != nil {
		t.Fatal(err)
	}
	var transit *plan.Journey
	for i := range journeys {
		if journeys[i].Transit != nil {
			transit = &journeys[i]
			break
		}
	}
	if transit == nil {
		t.Fatalf("no transit journey: %+v", journeys)
	}
	// ~1.9 km of walking at 4.5 km/h is about 25 minutes, so 08:55 + walk is
	// past 09:00 and the 10:00 train is the only option.
	if transit.Arrival < feedtest.MustTime(t, "10:20") {
		t.Fatalf("arrival %s; the access walk should have missed the 09:00 train",
			transit.Arrival)
	}
}

func TestDirectWalkOfferedForNearbyAddresses(t *testing.T) {
	p, _ := twoStationNetwork(t)
	from := plan.Point{Lat: 19.000, Lon: 72.800}
	to := plan.Point{Lat: 19.000, Lon: 72.809}

	journeys, _, err := p.Plan(context.Background(), plan.AtPoint(from), plan.AtPoint(to), feedtest.MustTime(t, "09:00"), gtfs.Monday, plan.Options{})
	if err != nil {
		t.Fatal(err)
	}
	var direct *plan.Journey
	for i := range journeys {
		if journeys[i].DirectWalk != nil {
			direct = &journeys[i]
			break
		}
	}
	if direct == nil {
		t.Fatalf("no walk-only option for two nearby addresses: %+v", journeys)
	}
	if direct.Trips != 0 || direct.Transfers != 0 {
		t.Fatalf("a walk has no trips: %+v", direct)
	}
	if direct.Arrival <= direct.Departure {
		t.Fatal("walking should take time")
	}
	if direct.WalkSeconds != direct.Arrival-direct.Departure {
		t.Fatalf("walk seconds %s should equal the duration %s",
			direct.WalkSeconds, direct.Arrival-direct.Departure)
	}
}

func TestDirectWalkCanBeDisabled(t *testing.T) {
	p, _ := twoStationNetwork(t)
	from := plan.Point{Lat: 19.000, Lon: 72.800}
	to := plan.Point{Lat: 19.000, Lon: 72.809}
	journeys, _, err := p.Plan(context.Background(), plan.AtPoint(from), plan.AtPoint(to), feedtest.MustTime(t, "09:00"), gtfs.Monday,
		plan.Options{MaxDirectWalkMetres: -1})
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range journeys {
		if j.DirectWalk != nil {
			t.Fatal("direct walk was disabled but still offered")
		}
	}
}

func TestNoStationWithinReach(t *testing.T) {
	// A tight access cap leaves no station usable; the planner must say so by
	// returning no transit option rather than inventing a long walk.
	p, _ := twoStationNetwork(t)
	from := plan.Point{Lat: 19.000, Lon: 72.818}
	to := plan.Point{Lat: 19.036, Lon: 72.818}
	journeys, _, err := p.Plan(context.Background(), plan.AtPoint(from), plan.AtPoint(to), feedtest.MustTime(t, "08:00"), gtfs.Monday,
		plan.Options{MaxAccessMetres: 50, MaxDirectWalkMetres: -1})
	if err != nil {
		t.Fatal(err)
	}
	if len(journeys) != 0 {
		t.Fatalf("expected no journeys, got %+v", journeys)
	}
}

func TestPointOffTheStreetNetworkIsAnError(t *testing.T) {
	p, _ := twoStationNetwork(t)
	far := plan.Point{Lat: 25.0, Lon: 80.0}
	near := plan.Point{Lat: 19.000, Lon: 72.800}
	if _, _, err := p.Plan(context.Background(), plan.AtPoint(far), plan.AtPoint(near), 0, gtfs.Monday, plan.Options{}); err == nil {
		t.Fatal("expected an error for an origin off the street network")
	}
	if _, _, err := p.Plan(context.Background(), plan.AtPoint(near), plan.AtPoint(far), 0, gtfs.Monday, plan.Options{}); err == nil {
		t.Fatal("expected an error for a destination off the street network")
	}
}

func TestPlannerPrefersTheUsefulStationNotTheNearest(t *testing.T) {
	// Two stations are almost equally close to the origin, but only one has a
	// train towards the destination. A planner that only ever used the nearest
	// station would fail this.
	b := feedtest.New()
	b.Stop("NEAR_USELESS", 19.000, 72.800)
	b.Stop("FAR_USEFUL", 19.000, 72.809)
	b.Stop("TARGET", 19.036, 72.809)
	// The only service runs FAR_USEFUL -> TARGET.
	b.Trip("R1", "WD", "T1", feedtest.At("FAR_USEFUL", "09:00"), feedtest.At("TARGET", "09:20"))
	// NEAR_USELESS has a train that goes nowhere helpful.
	b.Trip("R2", "WD", "T2", feedtest.At("NEAR_USELESS", "09:05"), feedtest.At("FAR_USEFUL", "09:40"))
	b.WalkLattice(19.000, 72.800, 19.036, 72.818, 5, 3)
	f, g := b.LoadWithWalk(t)
	p, err := plan.NewPlanner(f, g)
	if err != nil {
		t.Fatal(err)
	}

	// Sit slightly closer to NEAR_USELESS.
	from := plan.Point{Lat: 19.000, Lon: 72.8015}
	to := plan.Point{Lat: 19.036, Lon: 72.809}
	journeys, _, err := p.Plan(context.Background(), plan.AtPoint(from), plan.AtPoint(to), feedtest.MustTime(t, "08:00"), gtfs.Monday,
		plan.Options{MaxAccessMetres: 3000})
	if err != nil {
		t.Fatal(err)
	}
	var best *plan.Journey
	for i := range journeys {
		if journeys[i].Transit == nil {
			continue
		}
		if best == nil || journeys[i].Arrival < best.Arrival {
			best = &journeys[i]
		}
	}
	if best == nil {
		t.Fatalf("no transit journey: %+v", journeys)
	}
	if f.StopIDs[best.Access.Stop] != "FAR_USEFUL" {
		t.Fatalf("boarded at %s; the further station is the better one here",
			f.StopIDs[best.Access.Stop])
	}
	if best.Arrival > feedtest.MustTime(t, "09:30") {
		t.Fatalf("arrival %s suggests the wrong station was used", best.Arrival)
	}
}

func TestJourneyTimesAddUp(t *testing.T) {
	p, _ := twoStationNetwork(t)
	from := plan.Point{Lat: 19.000, Lon: 72.809}
	to := plan.Point{Lat: 19.036, Lon: 72.809}
	journeys, _, err := p.Plan(context.Background(), plan.AtPoint(from), plan.AtPoint(to), feedtest.MustTime(t, "08:00"), gtfs.Monday, plan.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for _, j := range journeys {
		if j.Arrival <= j.Departure {
			t.Fatalf("journey arrives at or before departure: %+v", j)
		}
		if j.Duration() != j.Arrival-j.Departure {
			t.Fatal("Duration disagrees with Arrival-Departure")
		}
		if j.Transit == nil {
			continue
		}
		// Arrival must be the train's arrival plus the egress walk.
		want := j.Transit.Arrival
		if j.Egress != nil {
			// raptor.Journey.Arrival already includes the egress offset.
			if j.Arrival != want {
				t.Fatalf("arrival %s but transit says %s", j.Arrival, want)
			}
		}
		// Access walk must fit before the first departure.
		if j.Access != nil && len(j.Transit.Legs) > 0 {
			boardAt := j.Transit.Legs[0].DepartAt
			if j.Departure+j.Access.Seconds > boardAt {
				t.Fatalf("access walk of %s from %s does not fit before boarding at %s",
					j.Access.Seconds, j.Departure, boardAt)
			}
		}
	}
}

func TestParetoOptionsAreNotDominated(t *testing.T) {
	p, _ := twoStationNetwork(t)
	from := plan.Point{Lat: 19.000, Lon: 72.809}
	to := plan.Point{Lat: 19.036, Lon: 72.809}
	journeys, _, err := p.Plan(context.Background(), plan.AtPoint(from), plan.AtPoint(to), feedtest.MustTime(t, "08:00"), gtfs.Monday, plan.Options{})
	if err != nil {
		t.Fatal(err)
	}
	for i, a := range journeys {
		for k, b := range journeys {
			if i == k {
				continue
			}
			if b.Arrival <= a.Arrival && b.Trips <= a.Trips &&
				(b.Arrival < a.Arrival || b.Trips < a.Trips) {
				t.Fatalf("journey %d is dominated by journey %d", i, k)
			}
		}
	}
}

// ---- real network ----

func TestRealNetworkAddressToAddress(t *testing.T) {
	f := feedtest.LoadRealFeed(t)
	g := feedtest.LoadRealWalkGraph(t)
	// Partial coverage, as the server runs: a couple of stations in sparsely
	// mapped parts of Thane district have no walkable street within 500 m, and
	// that must not stop every other journey being planned. The coverage is
	// asserted separately below so a thin patch stays visible rather than
	// being quietly tolerated.
	p, err := plan.NewPlannerWithOptions(f, g,
		plan.PlannerOptions{AllowPartialCoverage: true})
	if err != nil {
		t.Fatal(err)
	}
	cov := p.Coverage()
	t.Logf("walk graph reaches %d of %d stations", cov.Covered, cov.Total)
	if cov.Covered < cov.Total-3 {
		t.Fatalf("walk graph only reaches %d of %d stations (missing %v); "+
			"re-run `make walkgraph`", cov.Covered, cov.Total, cov.Uncovered)
	}

	// Two real Mumbai addresses: near Shivaji Park (Dadar) to near Churchgate.
	from := plan.Point{Lat: 19.0280, Lon: 72.8370}
	to := plan.Point{Lat: 18.9340, Lon: 72.8270}

	journeys, stats, err := p.Plan(context.Background(), plan.AtPoint(from), plan.AtPoint(to), feedtest.MustTime(t, "09:00"), gtfs.Monday, plan.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if len(journeys) == 0 {
		t.Fatal("no door-to-door journey found")
	}
	for i, j := range journeys {
		kind := "transit"
		if j.DirectWalk != nil {
			kind = "walk"
		}
		t.Logf("option %d (%s): depart %s arrive %s (%s), %d transfers, walking %s",
			i+1, kind, j.Departure, j.Arrival, j.Duration(), j.Transfers, j.WalkSeconds)
		if j.Arrival <= j.Departure {
			t.Errorf("option %d arrives at or before departure", i+1)
		}
		if j.Duration() > 4*3600 {
			t.Errorf("option %d takes %s, which is implausible", i+1, j.Duration())
		}
	}
	t.Logf("stats: %d access / %d egress candidates, %d A* searches, %d walk nodes settled",
		stats.AccessCandidates, stats.EgressCandidates, stats.AccessSearches, stats.WalkNodesSettled)
}

// TestTheWalkingBudgetOnlyRemovesAdvice measures what the budget costs on the
// real network: how often it removes an option, how often it has to give up,
// and whether it ever leaves a reachable pair with nothing.
//
// It also asserts the fastest arrival is unchanged. That is NOT a guarantee of
// the design -- if the fastest journey were the one with the unreasonable
// walk, dropping it would be the budget working correctly, and
// TestTheBudgetMayGiveUpSpeed pins that case down deliberately. It simply does
// not happen anywhere on this feed, across 387 reachable pairs, so the
// assertion is a tripwire: if it ever fires, check whether the new case is
// legitimate before assuming a bug.
func TestTheWalkingBudgetOnlyRemovesAdvice(t *testing.T) {
	f := feedtest.LoadRealFeed(t)
	g := feedtest.LoadRealWalkGraph(t)
	p, err := plan.NewPlannerWithOptions(f, g,
		plan.PlannerOptions{AllowPartialCoverage: true})
	if err != nil {
		t.Fatal(err)
	}
	rng := rand.New(rand.NewSource(20261227))
	n := gtfs.StopIdx(f.NumStops())
	checked, trimmed, emptied, relaxed := 0, 0, 0, 0
	var worstKept gtfs.Seconds

	for i := 0; i < 400; i++ {
		o, d := gtfs.StopIdx(rng.Intn(int(n))), gtfs.StopIdx(rng.Intn(int(n)))
		if o == d {
			continue
		}
		depart := gtfs.Seconds(5*3600 + rng.Intn(16*3600))
		from := plan.AtStop(o, plan.Point{Lat: f.StopLat[o], Lon: f.StopLon[o]})
		to := plan.AtStop(d, plan.Point{Lat: f.StopLat[d], Lon: f.StopLon[d]})

		off, _, err := p.Plan(context.Background(), from, to, depart, gtfs.Monday,
			plan.Options{MaxTransferWalkSeconds: -1})
		if err != nil || len(off) == 0 {
			continue
		}
		on, st, err := p.Plan(context.Background(), from, to, depart, gtfs.Monday,
			plan.Options{})
		if err != nil {
			t.Fatalf("planning with the budget failed: %v", err)
		}
		checked++
		if st.WalkBudgetRelaxed {
			relaxed++
		}

		if len(on) == 0 {
			emptied++
			t.Errorf("%s -> %s at %s: the budget removed all %d journeys",
				f.StopIDs[o], f.StopIDs[d], depart, len(off))
			continue
		}
		if len(on) < len(off) {
			trimmed++
		}
		if best(on) != best(off) {
			t.Errorf("%s -> %s at %s: fastest arrival moved %s -> %s "+
				"(not necessarily a bug -- see the comment on this test)",
				f.StopIDs[o], f.StopIDs[d], depart, best(off), best(on))
		}
		// A walk over the budget may only survive when the budget was
		// relaxed, which happens only when nothing else was on offer.
		for _, j := range on {
			if j.Transit == nil {
				continue
			}
			for _, leg := range j.Transit.Legs {
				if leg.Kind != raptor.LegWalk {
					continue
				}
				d := leg.ArriveAt - leg.DepartAt
				if d > worstKept {
					worstKept = d
				}
				if d > plan.DefaultMaxTransferWalkSeconds && !st.WalkBudgetRelaxed {
					t.Errorf("%s -> %s at %s: a %d s walking transfer survived "+
						"without the budget being relaxed",
						f.StopIDs[o], f.StopIDs[d], depart, d)
				}
			}
		}
	}

	t.Logf("%d reachable pairs: %d lost an option, %d had the budget relaxed, "+
		"%d returned nothing; longest walking transfer still offered %d s (%.0f m)",
		checked, trimmed, relaxed, emptied, worstKept,
		float64(worstKept)*(4.5*1000/3600))
	if checked < 100 {
		t.Fatalf("only %d pairs were reachable; the sample proves too little", checked)
	}
	if emptied > 0 {
		t.Errorf("the budget made %d reachable pairs unreachable", emptied)
	}
	if trimmed == 0 {
		t.Errorf("the budget removed nothing at all; it is not doing its job")
	}
}

func best(js []plan.Journey) gtfs.Seconds {
	out := js[0].Arrival
	for _, j := range js {
		if j.Arrival < out {
			out = j.Arrival
		}
	}
	return out
}
