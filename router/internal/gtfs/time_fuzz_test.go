package gtfs

import "testing"

// FuzzParseTime states what ParseTime promises, rather than what it returns
// for particular inputs.
//
// WHY FUZZ THIS ONE FUNCTION: it is the only place in the engine where a
// string from outside -- a feed column, or the API's ?depart= parameter --
// becomes a number the routing invariants depend on. Everything downstream
// assumes a time is non-negative and is not the "never" sentinel. A table test
// only checks the rows somebody thought of, and nobody thinks of
// "596523:14:07".
//
// The two seeds below are not hypothetical. Before the maxHour bound existed
// they both parsed WITHOUT error:
//
//	999999:00:00 -> -694970896   a negative time of day
//	596523:14:07 -> 2147483647   exactly Invalid, i.e. "unreachable"
//
// Both were reachable over HTTP and answered 200. They are kept as seeds so
// the corpus carries its own history: a regression here is caught by `go test`
// alone, with no fuzzing run required, because seeds execute as normal tests.
//
// Run a real campaign with:
//
//	go test ./internal/gtfs/ -run=Fuzz -fuzz=FuzzParseTime -fuzztime=60s
func FuzzParseTime(f *testing.F) {
	seeds := []string{
		"00:00:00",                 // midnight
		"08:50:00",                 // an ordinary morning
		"23:59:59",                 // last second of the calendar day
		"25:40:00",                 // past midnight, which GTFS requires us to accept
		"48:00:00",                 // the bound itself, which must still parse
		"49:00:00",                 // one hour past it, which must not
		"999999:00:00",             // overflowed to a negative
		"596523:14:07",             // landed exactly on Invalid
		"-1:00:00",                 // negative hour
		"00:60:00",                 // minute out of range
		"00:00:60",                 // second out of range
		"1:2:3",                    // unpadded, which Atoi accepts
		"",                         // empty
		"::",                       // right shape, no digits
		"10:00",                    // too few fields
		"10:00:00:00",              // too many fields
		" 09:00:00 ",               // surrounding space, which is trimmed
		"+9:00:00",                 // Atoi accepts a leading plus
		"99999999999:0:0",          // fits in int64, so only the bound stops it
		"99999999999999999999:0:0", // past int64, so Atoi itself fails
	}
	for _, s := range seeds {
		f.Add(s)
	}

	f.Fuzz(func(t *testing.T, in string) {
		got, err := ParseTime(in)
		if err != nil {
			// Rejecting an input is always allowed. The contract is only
			// about what ParseTime says when it claims success.
			return
		}

		// Invariant 1: a time that parsed is a real point in a service day.
		// Routing compares times with `<` throughout; a negative one would
		// win every comparison and silently become the earliest arrival.
		if got < 0 {
			t.Fatalf("ParseTime(%q) = %d: negative time of day", in, got)
		}

		// Invariant 2: no real time may collide with the sentinel. Invalid
		// means "unreachable"; a parsed value equal to it would make a train
		// that exists indistinguishable from one that does not.
		if got == Invalid {
			t.Fatalf("ParseTime(%q) = Invalid: a real time collided with the sentinel", in)
		}

		// Invariant 3: the bound is the one the comment claims. Stated as a
		// number rather than as maxHour*3600 so that widening maxHour has to
		// be a deliberate edit here too.
		if got > 48*3600+59*60+59 {
			t.Fatalf("ParseTime(%q) = %d: past the documented 48-hour bound", in, got)
		}

		// Invariant 4: rendering and re-reading is stable. This is what makes
		// the value safe to put in an API response and accept back again --
		// exactly the round trip ?depart= performs.
		again, err := ParseTime(got.String())
		if err != nil {
			t.Fatalf("ParseTime(%q) = %d, which rendered to %q and would not parse: %v",
				in, got, got.String(), err)
		}
		if again != got {
			t.Fatalf("round trip changed the value: ParseTime(%q) = %d -> %q -> %d",
				in, got, got.String(), again)
		}
	})
}
