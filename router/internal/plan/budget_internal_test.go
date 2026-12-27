package plan

// Internal because dropLongWalks is the unit under test and exporting it only
// to test it would widen the package's surface for no caller's benefit.

import (
	"testing"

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
