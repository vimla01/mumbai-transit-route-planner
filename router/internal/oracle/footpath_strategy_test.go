package oracle_test

import (
	"fmt"
	"strings"
	"testing"

	"lokal/internal/feedtest"
	"lokal/internal/gtfs"
	"lokal/internal/raptor"
)

// WHY THIS TEST EXISTS
//
// The closure strategy and the Dijkstra strategy are two ways of computing one
// thing: the walking frontier of a RAPTOR round. The closure precomputes every
// stop-to-stop walking distance into the feed; the Dijkstra works them out on
// demand from the directly routed edges. They are therefore held to the same
// standard as RAPTOR and TD-Dijkstra are -- not "both look plausible" but
// "produce the identical journey, leg for leg, on a thousand queries".
//
// The equality has to be exact rather than approximate because the whole
// argument for the Dijkstra strategy is that it is a drop-in replacement. If
// it returned journeys that were merely as fast but shaped differently, the
// claim would be much weaker and the API's output would change under users.

// compare classifies one query's two results.
//
// IDENTICAL is what we want and almost always get. TIED is the honest
// category: RAPTOR's objective is (arrival time, number of trips), so when two
// trains reach a stop at the same minute the algorithm has no basis to prefer
// either, and which one it names depends on the order stops were marked --
// which is precisely what the two strategies change. A tie is not a bug and
// papering over it with a tolerance would hide real ones, so it is counted
// and reported separately.
//
// Anything else is a DIFFERENCE: the strategies disagree about how good the
// journey is, which would sink the claim that one can replace the other.
type verdict int

const (
	identical verdict = iota
	tied
	differs
)

// journeyKey renders the part of a journey that the objective actually
// defines. Two journeys with the same key are equally good by every measure a
// caller can rank on; the fields left out (which trip, and therefore what time
// it departs) are the ones RAPTOR is free to choose between when they tie.
func journeyKey(f *gtfs.Feed, j raptor.Journey) string {
	var b strings.Builder
	fmt.Fprintf(&b, "arr=%s trips=%d transfers=%d walk=%s",
		j.Arrival, j.Trips, j.Transfers, j.WalkSeconds)
	for _, l := range j.Legs {
		fmt.Fprintf(&b, "|%s %s->%s @%s", l.Kind, f.StopIDs[l.From], f.StopIDs[l.To], l.ArriveAt)
	}
	return b.String()
}

// exactKey adds the fields a tie is allowed to differ in.
func exactKey(f *gtfs.Feed, j raptor.Journey) string {
	var b strings.Builder
	b.WriteString(journeyKey(f, j))
	fmt.Fprintf(&b, " dep=%s", j.Departure)
	for _, l := range j.Legs {
		fmt.Fprintf(&b, "|dep=%s trip=%d route=%d", l.DepartAt, l.Trip, l.Route)
	}
	return b.String()
}

func render(f *gtfs.Feed, r raptor.Result, key func(*gtfs.Feed, raptor.Journey) string) string {
	parts := make([]string, 0, len(r.Journeys))
	for _, j := range r.Journeys {
		parts = append(parts, key(f, j))
	}
	return strings.Join(parts, "\n")
}

func compare(f *gtfs.Feed, a, b raptor.Result) (verdict, string, string) {
	ka, kb := render(f, a, journeyKey), render(f, b, journeyKey)
	if ka != kb {
		return differs, ka, kb
	}
	ea, eb := render(f, a, exactKey), render(f, b, exactKey)
	if ea != eb {
		return tied, ea, eb
	}
	return identical, ea, eb
}

// runStrategyComparison searches every query with both strategies.
func runStrategyComparison(t *testing.T, f *gtfs.Feed, label string, queries []query) {
	t.Helper()

	closure := raptor.NewSearcher(f)
	closure.SetFootpathStrategy(raptor.ClosureFootpaths)
	dijkstra := raptor.NewSearcher(f)
	dijkstra.SetFootpathStrategy(raptor.DijkstraFootpaths)

	var withJourneys, mismatches, ties, walked int
	for i, q := range queries {
		rq := raptor.Query{
			Origin: q.origin, Destination: q.dest,
			Departure: q.depart, Day: q.day, MaxRounds: oracleRounds,
		}
		a, err := closure.Search(rq)
		if err != nil {
			t.Fatalf("query %d (%s): closure: %v", i, q.describe(f), err)
		}
		b, err := dijkstra.Search(rq)
		if err != nil {
			t.Fatalf("query %d (%s): dijkstra: %v", i, q.describe(f), err)
		}

		if len(a.Journeys) > 0 {
			withJourneys++
		}
		for _, j := range a.Journeys {
			if j.WalkSeconds > 0 {
				walked++
				break
			}
		}

		switch v, ka, kb := compare(f, a, b); v {
		case differs:
			mismatches++
			if mismatches <= 3 {
				t.Errorf("query %d (%s): strategies disagree on journey quality\nclosure:\n%s\n\ndijkstra:\n%s",
					i, q.describe(f), ka, kb)
			}
		case tied:
			ties++
			if ties == 1 {
				t.Logf("query %d (%s): equally good, different train named\nclosure:\n%s\n\ndijkstra:\n%s",
					i, q.describe(f), ka, kb)
			}
		}
	}

	if mismatches > 0 {
		t.Fatalf("%s: %d of %d queries disagreed", label, mismatches, len(queries))
	}
	// A run where nothing ever walks would pass trivially. Fail loudly instead
	// of reporting a green test that exercised none of the code under test.
	if walked == 0 {
		t.Fatalf("%s: no query produced a journey with a footpath leg; "+
			"this test proved nothing", label)
	}
	t.Logf("%s: %d queries, %d answered, %d used a footpath; "+
		"0 disagreements, %d ties (same arrival, different train named)",
		label, len(queries), withJourneys, walked, ties)
}

// TestFootpathStrategiesAgreeOnRealFeed is the headline check.
func TestFootpathStrategiesAgreeOnRealFeed(t *testing.T) {
	f := feedtest.LoadRealFeed(t)
	t.Logf("feed: %d closed footpaths, %d direct",
		len(f.Footpaths), len(f.DirectFootpaths))
	runStrategyComparison(t, f, "the real feed", randomQueries(f, 1000, oracleSeed,
		[]gtfs.Day{gtfs.Monday, gtfs.Saturday}))
}

// TestFootpathStrategiesAgreeOnGeneratedNetwork runs the same comparison on a
// network built in code, so a clean checkout with no data/ still checks it.
func TestFootpathStrategiesAgreeOnGeneratedNetwork(t *testing.T) {
	f := feedtest.LoadSynthetic(t, feedtest.SyntheticOptions{Seed: oracleSeed})
	runStrategyComparison(t, f, "the generated network",
		randomQueries(f, 1000, oracleSeed, []gtfs.Day{gtfs.Monday}))
}
