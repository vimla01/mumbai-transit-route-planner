package plan

// Internal because dropLongWalks is the unit under test and exporting it only
// to test it would widen the package's surface for no caller's benefit.

import (
	"math/rand"
	"testing"

	"lokal/internal/feedtest"

	"lokal/internal/gtfs"
	"lokal/internal/raptor"
)

func walkJourney(walkSeconds gtfs.Seconds) Journey {
	return Journey{Transit: &raptor.Journey{
		Legs: []raptor.Leg{
			{Kind: raptor.LegRide, DepartAt: 0, ArriveAt: 600},
			{Kind: raptor.LegWalk, DepartAt: 600, ArriveAt: 600 + walkSeconds},
		},
	}}
}

func TestTheWalkingBudgetDropsAnAbsurdTransferWalk(t *testing.T) {
	// 4100 s is about 5.1 km: the walk the router really did offer before the
	// budget existed (METRO_D_N_NAGAR -> METRO_BANGUR_NAGAR, 68 minutes).
	in := []Journey{walkJourney(300), walkJourney(4100), walkJourney(1200)}
	out, relaxed := dropLongWalks(in, DefaultMaxTransferWalkSeconds)
	if relaxed {
		t.Fatalf("budget was relaxed although two journeys were within it")
	}
	if len(out) != 2 {
		t.Fatalf("kept %d journeys, want 2", len(out))
	}
	for _, j := range out {
		for _, leg := range j.Transit.Legs {
			if leg.Kind == raptor.LegWalk &&
				leg.ArriveAt-leg.DepartAt > DefaultMaxTransferWalkSeconds {
				t.Errorf("a journey over the budget survived: %d s",
					leg.ArriveAt-leg.DepartAt)
			}
		}
	}
}

func TestTheBudgetIsPerLegNotPerJourney(t *testing.T) {
	// Three ordinary 1200 s transfers total 3600 s, far over the budget, but
	// no single one is unreasonable: the traveller is never asked to walk 5 km
	// in one go, so the journey stands.
	j := Journey{Transit: &raptor.Journey{Legs: []raptor.Leg{
		{Kind: raptor.LegWalk, DepartAt: 0, ArriveAt: 1200},
		{Kind: raptor.LegRide, DepartAt: 1200, ArriveAt: 1800},
		{Kind: raptor.LegWalk, DepartAt: 1800, ArriveAt: 3000},
		{Kind: raptor.LegRide, DepartAt: 3000, ArriveAt: 3600},
		{Kind: raptor.LegWalk, DepartAt: 3600, ArriveAt: 4800},
	}}}
	if got, _ := dropLongWalks([]Journey{j}, DefaultMaxTransferWalkSeconds); len(got) != 1 {
		t.Fatalf("kept %d journeys, want 1", len(got))
	}
}

func TestExactlyTheBudgetIsAllowed(t *testing.T) {
	in := []Journey{walkJourney(DefaultMaxTransferWalkSeconds)}
	if got, _ := dropLongWalks(in, DefaultMaxTransferWalkSeconds); len(got) != 1 {
		t.Fatalf("a walk of exactly the budget was dropped")
	}
	// One second over, alongside a journey that fits: the over-budget one goes.
	in = []Journey{walkJourney(300), walkJourney(DefaultMaxTransferWalkSeconds + 1)}
	got, relaxed := dropLongWalks(in, DefaultMaxTransferWalkSeconds)
	if len(got) != 1 || relaxed {
		t.Fatalf("a walk one second over the budget was kept (%d kept, relaxed=%v)",
			len(got), relaxed)
	}
}

func TestANegativeBudgetDisablesTheFilter(t *testing.T) {
	in := []Journey{walkJourney(300), walkJourney(9999)}
	if got, _ := dropLongWalks(in, -1); len(got) != 2 {
		t.Fatalf("kept %d journeys, want both", len(got))
	}
}

func TestAWalkOnlyJourneyIsNeverDroppedByTheTransferBudget(t *testing.T) {
	// A direct address-to-address walk has no Transit and is bounded by
	// MaxDirectWalkMetres instead; the transfer budget must not touch it.
	in := []Journey{{DirectWalk: &WalkLeg{Metres: 2400, Seconds: 1920}}}
	if got, _ := dropLongWalks(in, DefaultMaxTransferWalkSeconds); len(got) != 1 {
		t.Fatalf("kept %d journeys, want 1", len(got))
	}
}

func TestTheDefaultBudgetIsAboutTwoKilometres(t *testing.T) {
	// Guards the constant against drifting away from what the docs claim.
	metres := float64(DefaultMaxTransferWalkSeconds) * (4.5 * 1000 / 3600)
	if metres < 1900 || metres > 2100 {
		t.Fatalf("default budget is %.0f m, documented as about 2000 m", metres)
	}
}

// The budget is a preference, not a constraint: it must never be the reason a
// reachable destination comes back with nothing. Vidhan Bhavan late at night
// is the real case -- the metro has stopped and the only way out is a 2.8 km
// walk, which is poor advice but better than "no route".
func TestTheBudgetGivesUpRatherThanReturnNothing(t *testing.T) {
	only := []Journey{walkJourney(4100)}
	got, relaxed := dropLongWalks(only, DefaultMaxTransferWalkSeconds)
	if len(got) != 1 {
		t.Fatalf("kept %d journeys; the only option must survive", len(got))
	}
	if !relaxed {
		t.Errorf("the caller was not told the budget had been relaxed")
	}
}

func TestAnEmptyResultStaysEmptyWithoutClaimingRelaxation(t *testing.T) {
	got, relaxed := dropLongWalks(nil, DefaultMaxTransferWalkSeconds)
	if len(got) != 0 || relaxed {
		t.Fatalf("got %d journeys, relaxed=%v; want 0 and false", len(got), relaxed)
	}
}

// TestTheBudgetKeepsItsPropertiesOnAGeneratedNetwork is the CI-runnable half
// of the walking-budget evidence.
//
// WHY IT EXISTS: the thorough version of this check,
// TestTheWalkingBudgetOnlyRemovesAdvice, needs the real Mumbai feed, which is
// gitignored -- so it is exactly the test CI cannot run. This project has been
// bitten by that before (a clean checkout once skipped the correctness oracle
// and still printed ok), so the invariants get a generated network too.
//
// The generated network's footpaths top out around 1,200 m, well under the
// 2,000 m default, so the budget here is deliberately smaller: the property
// under test is budget-relative, and a budget nothing exceeds would prove
// nothing at all. The final check asserts the budget actually bit.
func TestTheBudgetKeepsItsPropertiesOnAGeneratedNetwork(t *testing.T) {
	f := feedtest.LoadSynthetic(t, feedtest.SyntheticOptions{Seed: 20261227})
	rs := raptor.NewSearcher(f)
	rng := rand.New(rand.NewSource(20261227))
	n := gtfs.StopIdx(f.NumStops())

	// ~625 m at the generator's walking pace: inside the spread of its
	// footpaths, so some journeys clear it and some do not.
	const budget gtfs.Seconds = 500

	var withJourneys, trimmed, relaxedCount int
	for i := 0; i < 600; i++ {
		o, d := gtfs.StopIdx(rng.Intn(int(n))), gtfs.StopIdx(rng.Intn(int(n)))
		if o == d {
			continue
		}
		res, err := rs.Search(raptor.Query{
			Origin: o, Destination: d,
			Departure: gtfs.Seconds(6*3600 + rng.Intn(14*3600)),
			Day:       gtfs.Monday,
		})
		if err != nil {
			t.Fatalf("RAPTOR: %v", err)
		}
		if len(res.Journeys) == 0 {
			continue
		}
		withJourneys++

		in := make([]Journey, 0, len(res.Journeys))
		for k := range res.Journeys {
			tj := res.Journeys[k]
			in = append(in, Journey{Transit: &tj, Arrival: tj.Arrival})
		}
		out, relaxed := dropLongWalks(in, budget)

		// 1. Never empty a result that had journeys in it.
		if len(out) == 0 {
			t.Fatalf("%s -> %s: the budget removed all %d journeys",
				f.StopIDs[o], f.StopIDs[d], len(in))
		}
		// 2. Never arrive EARLIER than the unfiltered set: the budget may
		//    only remove options, never invent one. It is deliberately not
		//    asserted that the fastest arrival is unchanged -- dropping a
		//    journey that was fastest only because it walked 5 km is the
		//    budget working, not failing. See TestTheBudgetMayGiveUpSpeed.
		if fastest(out) < fastest(in) {
			t.Errorf("%s -> %s: filtering produced an EARLIER arrival %d -> %d",
				f.StopIDs[o], f.StopIDs[d], fastest(in), fastest(out))
		}
		// 3. An over-budget walk survives only when the budget was relaxed.
		if !relaxed {
			for _, j := range out {
				for _, leg := range j.Transit.Legs {
					if leg.Kind == raptor.LegWalk && leg.ArriveAt-leg.DepartAt > budget {
						t.Errorf("%s -> %s: a %d s walk survived unrelaxed",
							f.StopIDs[o], f.StopIDs[d], leg.ArriveAt-leg.DepartAt)
					}
				}
			}
		}
		if relaxed {
			relaxedCount++
		} else if len(out) < len(in) {
			trimmed++
		}
	}

	t.Logf("%d answered pairs: %d trimmed, %d relaxed", withJourneys, trimmed, relaxedCount)
	if withJourneys < 100 {
		t.Fatalf("only %d pairs were answerable; the sample proves too little", withJourneys)
	}
	if trimmed+relaxedCount == 0 {
		t.Fatal("the budget never bit, so this test proved nothing; lower it")
	}
}

// TestTheBudgetMayGiveUpSpeed pins down the one case the real feed happens not
// to contain, so the behaviour is a decision rather than an accident.
//
// When the FASTEST journey is the one with the unreasonable walk, the budget
// removes it and the traveller is offered a slower journey instead. That is
// the budget doing its job: "arrive 30 minutes later" beats "walk 5 km". It
// does mean the budget can change the fastest arrival, so no test may assert
// that it never does -- on the Mumbai feed it never did, across 387 reachable
// pairs, but that is a measurement and not a guarantee.
func TestTheBudgetMayGiveUpSpeed(t *testing.T) {
	fastWithLongWalk := Journey{Arrival: 9 * 3600, Transit: &raptor.Journey{
		Arrival: 9 * 3600,
		Legs: []raptor.Leg{
			{Kind: raptor.LegRide, DepartAt: 8 * 3600, ArriveAt: 8*3600 + 600},
			{Kind: raptor.LegWalk, DepartAt: 8*3600 + 600, ArriveAt: 8*3600 + 600 + 4100},
		},
	}}
	slowButWalkable := Journey{Arrival: 10 * 3600, Transit: &raptor.Journey{
		Arrival: 10 * 3600,
		Legs: []raptor.Leg{
			{Kind: raptor.LegRide, DepartAt: 8 * 3600, ArriveAt: 9 * 3600},
			{Kind: raptor.LegWalk, DepartAt: 9 * 3600, ArriveAt: 9*3600 + 300},
			{Kind: raptor.LegRide, DepartAt: 9*3600 + 600, ArriveAt: 10 * 3600},
		},
	}}

	out, relaxed := dropLongWalks(
		[]Journey{fastWithLongWalk, slowButWalkable}, DefaultMaxTransferWalkSeconds)
	if relaxed {
		t.Fatal("the budget was relaxed although a walkable journey existed")
	}
	if len(out) != 1 {
		t.Fatalf("kept %d journeys, want only the walkable one", len(out))
	}
	if out[0].Arrival != 10*3600 {
		t.Fatalf("kept the wrong journey: arrives %d", out[0].Arrival)
	}
	// The fastest arrival really did move, and that is the intended outcome.
	if fastest(out) == fastest([]Journey{fastWithLongWalk, slowButWalkable}) {
		t.Fatal("expected the fastest arrival to change in this scenario")
	}
}

func fastest(js []Journey) gtfs.Seconds {
	out := js[0].Transit.Arrival
	for _, j := range js {
		if j.Transit.Arrival < out {
			out = j.Transit.Arrival
		}
	}
	return out
}
