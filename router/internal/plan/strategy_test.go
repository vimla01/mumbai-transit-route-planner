package plan_test

import (
	"context"
	"testing"

	"lokal/internal/feedtest"
	"lokal/internal/gtfs"
	"lokal/internal/plan"
	"lokal/internal/raptor"
)

// WHY THESE EXIST
//
// The oracle proves the two footpath strategies compute the same journeys.
// These are about the WIRING, which that proof cannot touch: a flag that
// silently does nothing leaves every correctness test green and the feature
// unreachable.
//
// That equivalence also dictates how the tests must work. Because both
// strategies return identical journeys, comparing journeys can NEVER detect a
// planner running the wrong one. The only observable difference is how much
// work it did, so these assert on raptor.Stats.FootpathsRelaxd.

// walkChain is three stations in a row, close enough to walk between, on a
// street lattice. A train serves the ends; the middle is reachable only on
// foot, so every search has a real walking phase to relax.
func walkChain(t *testing.T, mode raptor.FootpathStrategy) (*plan.Planner, *gtfs.Feed) {
	t.Helper()
	b := feedtest.New()
	b.Stop("WEST", 19.000, 72.800)
	b.Stop("MID", 19.000, 72.806)
	b.Stop("EAST", 19.000, 72.812)
	b.Footpath("WEST", "MID", 480)
	b.Footpath("MID", "WEST", 480)
	b.Footpath("MID", "EAST", 480)
	b.Footpath("EAST", "MID", 480)
	// The closure entry for the two-hop walk, as the pipeline would emit it.
	b.Footpath("WEST", "EAST", 960)
	b.Footpath("EAST", "WEST", 960)
	b.Trip("R1", "WD", "T1", feedtest.At("WEST", "09:00"), feedtest.At("EAST", "09:30"))
	b.WalkLattice(19.000, 72.800, 19.006, 72.812, 3, 5)
	f, g := b.LoadWithWalk(t)

	p, err := plan.NewPlannerWithOptions(f, g, plan.PlannerOptions{
		AllowPartialCoverage: true,
		Footpaths:            mode,
	})
	if err != nil {
		t.Fatalf("NewPlannerWithOptions(%s): %v", mode, err)
	}
	return p, f
}

func planOnce(t *testing.T, p *plan.Planner, f *gtfs.Feed) ([]plan.Journey, plan.Stats) {
	t.Helper()
	west, _ := f.StopByID("WEST")
	east, _ := f.StopByID("EAST")
	js, st, err := p.Plan(context.Background(),
		plan.AtStop(west, plan.Point{Lat: f.StopLat[west], Lon: f.StopLon[west]}),
		plan.AtStop(east, plan.Point{Lat: f.StopLat[east], Lon: f.StopLon[east]}),
		gtfs.Seconds(8*3600+30*60), gtfs.Monday, plan.Options{})
	if err != nil {
		t.Fatalf("Plan: %v", err)
	}
	return js, st
}

func TestPlannerHonoursTheConfiguredStrategy(t *testing.T) {
	closureP, f := walkChain(t, raptor.ClosureFootpaths)
	dijkstraP, _ := walkChain(t, raptor.DijkstraFootpaths)

	if got := closureP.FootpathStrategy(); got != raptor.ClosureFootpaths {
		t.Fatalf("asked for closure, planner reports %s", got)
	}
	if got := dijkstraP.FootpathStrategy(); got != raptor.DijkstraFootpaths {
		t.Fatalf("asked for dijkstra, planner reports %s", got)
	}

	cj, cs := planOnce(t, closureP, f)
	dj, ds := planOnce(t, dijkstraP, f)

	if len(cj) == 0 {
		t.Fatal("no journey found: the fixture proves nothing")
	}
	if cs.Raptor.FootpathsRelaxd == 0 || ds.Raptor.FootpathsRelaxd == 0 {
		t.Fatal("no footpaths were relaxed: the fixture proves nothing")
	}
	// The whole point: the flag changes the work done. If these were equal the
	// strategy would not be reaching RAPTOR at all.
	if cs.Raptor.FootpathsRelaxd == ds.Raptor.FootpathsRelaxd {
		t.Fatalf("both strategies relaxed %d footpaths: the setting is not reaching RAPTOR",
			cs.Raptor.FootpathsRelaxd)
	}
	// ...and it must not change the answer.
	if len(cj) != len(dj) || cj[0].Arrival != dj[0].Arrival {
		t.Fatalf("strategies disagree: closure %v, dijkstra %v", cj[0].Arrival, dj[0].Arrival)
	}
}

// TestPooledSearchersKeepTheirStrategy is the regression this file is really
// for. Searchers are pooled and reused across requests. Setting the strategy
// only when one is first constructed would make a planner serve its early
// queries correctly and later ones with whatever the previous borrower left
// behind -- intermittently, under concurrency, and invisibly, because both
// strategies return the same journeys.
func TestPooledSearchersKeepTheirStrategy(t *testing.T) {
	closureP, f := walkChain(t, raptor.ClosureFootpaths)
	dijkstraP, _ := walkChain(t, raptor.DijkstraFootpaths)

	_, cs := planOnce(t, closureP, f)
	_, ds := planOnce(t, dijkstraP, f)
	wantClosure, wantDijkstra := cs.Raptor.FootpathsRelaxd, ds.Raptor.FootpathsRelaxd

	// Interleave so each planner borrows and returns while the other does too.
	for i := 0; i < 20; i++ {
		if _, st := planOnce(t, closureP, f); st.Raptor.FootpathsRelaxd != wantClosure {
			t.Fatalf("iteration %d: closure planner relaxed %d footpaths, want %d",
				i, st.Raptor.FootpathsRelaxd, wantClosure)
		}
		if _, st := planOnce(t, dijkstraP, f); st.Raptor.FootpathsRelaxd != wantDijkstra {
			t.Fatalf("iteration %d: dijkstra planner relaxed %d footpaths, want %d",
				i, st.Raptor.FootpathsRelaxd, wantDijkstra)
		}
	}
}
