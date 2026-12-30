package gtfs

import (
	"testing"
	"time"
)

// WHY THESE ARE ALL BOUNDARY TESTS
//
// Everything interesting about a validity window happens on two days of the
// year. A test that checks "today is inside the window" passes for 364 days
// whatever the comparison is, including a wrong one -- so the comparison is
// pinned at the edges instead, where off-by-one and off-by-timezone live.

var mumbai = mustLoad("Asia/Kolkata")

func mustLoad(name string) *time.Location {
	loc, err := time.LoadLocation(name)
	if err != nil {
		panic(err)
	}
	return loc
}

// window builds a validity in Mumbai time.
func window(start, end string) Validity {
	s, err := parseFeedDate(start, mumbai)
	if err != nil {
		panic(err)
	}
	e, err := parseFeedDate(end, mumbai)
	if err != nil {
		panic(err)
	}
	return Validity{Start: s, End: e, Location: mumbai}
}

// at is an instant in Mumbai time.
func at(s string) time.Time {
	t, err := time.ParseInLocation("2006-01-02 15:04", s, mumbai)
	if err != nil {
		panic(err)
	}
	return t
}

func TestStatusAtTheBoundaries(t *testing.T) {
	v := window("20260417", "20270417")

	for _, tc := range []struct {
		when string
		want FeedStatus
	}{
		{"2026-04-16 23:59", FeedNotYetStarted},
		{"2026-04-17 00:00", FeedCurrent}, // the first day counts
		{"2027-04-09 12:00", FeedCurrent}, // 8 days left
		{"2027-04-10 12:00", FeedExpiringSoon},
		{"2027-04-17 00:00", FeedExpiringSoon}, // the last day is still valid
		{"2027-04-17 23:59", FeedExpiringSoon}, // ...all of it
		{"2027-04-18 00:00", FeedExpired},
	} {
		if got := v.StatusAt(at(tc.when)); got != tc.want {
			t.Errorf("at %s: got %s, want %s", tc.when, got, tc.want)
		}
	}
}

// TestTheEndDateIsInclusive is the off-by-one that would otherwise retire
// every feed a day early, on every feed, forever.
func TestTheEndDateIsInclusive(t *testing.T) {
	v := window("20260417", "20270417")
	last := at("2027-04-17 06:00")
	if v.StatusAt(last) == FeedExpired {
		t.Fatal("the feed expired on its own last valid day")
	}
	if got := v.DaysRemainingAt(last); got != 0 {
		t.Fatalf("days remaining on the last day = %d, want 0", got)
	}
}

func TestDaysRemaining(t *testing.T) {
	v := window("20260417", "20270417")
	for _, tc := range []struct {
		when string
		want int
	}{
		{"2027-04-17 09:00", 0},
		{"2027-04-16 09:00", 1},
		{"2027-04-10 09:00", 7},
		{"2027-04-18 09:00", -1}, // negative once past
		{"2027-04-27 09:00", -10},
	} {
		if got := v.DaysRemainingAt(at(tc.when)); got != tc.want {
			t.Errorf("at %s: got %d days, want %d", tc.when, got, tc.want)
		}
	}
}

// TestTheWindowIsReadInTheAgencysTimezone is the whole reason Location exists.
//
// At 22:00 UTC on the 17th it is already the 18th in Mumbai, so a feed valid
// through the 17th has expired there. A server comparing against its own UTC
// clock would still be calling it current, and one in Los Angeles would have
// retired it most of a day early.
func TestTheWindowIsReadInTheAgencysTimezone(t *testing.T) {
	v := window("20260417", "20270417")

	// 2027-04-17 22:00 UTC == 2027-04-18 03:30 IST: expired in Mumbai.
	instant := time.Date(2027, 4, 17, 22, 0, 0, 0, time.UTC)
	if got := v.StatusAt(instant); got != FeedExpired {
		t.Fatalf("got %s, want expired: it is already the 18th in Mumbai", got)
	}

	// The control: an engine that ignored agency_timezone entirely, reading
	// the same dates and the same clock as UTC. It is still the 17th there,
	// so it would happily keep serving an expired timetable. Both dates are
	// parsed in UTC as well -- mixing IST dates with a UTC clock would be a
	// third, different bug, not the one being demonstrated.
	us, _ := parseFeedDate("20260417", time.UTC)
	ue, _ := parseFeedDate("20270417", time.UTC)
	naive := Validity{Start: us, End: ue, Location: time.UTC}
	if got := naive.StatusAt(instant); got == FeedExpired {
		t.Fatalf("fixture is wrong: a UTC-only engine should still see this as %s", got)
	}

	// And the converse: 2027-04-17 18:00 IST is the 17th in Mumbai and still
	// the 17th in UTC, so both agree. Only the overlap hours differ.
	if got := v.StatusAt(at("2027-04-17 18:00")); got == FeedExpired {
		t.Fatal("expired while it is still the 17th in Mumbai")
	}
}

func TestAnUndeclaredWindowIsUnknownRatherThanBroken(t *testing.T) {
	var v Validity
	if v.Declared() {
		t.Fatal("a zero Validity should not claim to declare a window")
	}
	if got := v.StatusAt(time.Now()); got != FeedUnknown {
		t.Fatalf("got %s, want unknown", got)
	}
	// Unknown must not degrade a health check: feed_info.txt is optional in
	// GTFS, so most third-party feeds have no window and are not faulty.
	if !FeedUnknown.OK() {
		t.Fatal("an undeclared window should not count as unhealthy")
	}
	if v.DaysRemainingAt(time.Now()) != 0 {
		t.Fatal("days remaining should be 0 with no window")
	}
}

func TestOnlyExpiredAndNotYetStartedAreUnhealthy(t *testing.T) {
	healthy := []FeedStatus{FeedCurrent, FeedExpiringSoon, FeedUnknown}
	unhealthy := []FeedStatus{FeedExpired, FeedNotYetStarted}
	for _, s := range healthy {
		if !s.OK() {
			t.Errorf("%s should be OK", s)
		}
	}
	for _, s := range unhealthy {
		if s.OK() {
			t.Errorf("%s should not be OK", s)
		}
	}
}

func TestDescribeSaysWhatIsWrong(t *testing.T) {
	v := window("20260417", "20270417")
	for _, tc := range []struct {
		when string
		want string
	}{
		{"2027-04-20 09:00", "EXPIRED 3 day(s) ago, on 2027-04-17"},
		{"2027-04-15 09:00", "expires in 2 day(s), on 2027-04-17"},
		{"2026-01-01 09:00", "does not start until 2026-04-17"},
		{"2026-06-01 09:00", "valid until 2027-04-17"},
	} {
		got := v.Describe(at(tc.when))
		if !contains(got, tc.want) {
			t.Errorf("at %s: %q does not contain %q", tc.when, got, tc.want)
		}
	}
	var none Validity
	if got := none.Describe(time.Now()); !contains(got, "no validity window") {
		t.Errorf("undeclared: %q", got)
	}
}

func TestParseFeedDate(t *testing.T) {
	got, err := parseFeedDate("20260417", mumbai)
	if err != nil {
		t.Fatal(err)
	}
	if got.Year() != 2026 || got.Month() != time.April || got.Day() != 17 {
		t.Fatalf("parsed to %v", got)
	}
	if got.Location() != mumbai {
		t.Fatalf("parsed into %v, want Asia/Kolkata", got.Location())
	}

	// An absent date is not an error: the fields are optional in GTFS.
	if z, err := parseFeedDate("", mumbai); err != nil || !z.IsZero() {
		t.Fatalf("empty date: %v, %v", z, err)
	}
	// A malformed one is. Guessing at it would be inventing timetable data.
	for _, bad := range []string{"2026-04-17", "17042026", "notadate", "2026041"} {
		if _, err := parseFeedDate(bad, mumbai); err == nil {
			t.Errorf("%q was accepted", bad)
		}
	}
}

func contains(haystack, needle string) bool {
	return len(haystack) >= len(needle) && indexOf(haystack, needle) >= 0
}

func indexOf(h, n string) int {
	for i := 0; i+len(n) <= len(h); i++ {
		if h[i:i+len(n)] == n {
			return i
		}
	}
	return -1
}

// TestAgeIsMeasuredFromThePublicationDate pins the number that is actually a
// fact. DaysRemainingAt counts down to a date the pipeline invented by adding
// a year to the source stamp; this counts up from the stamp itself.
func TestAgeIsMeasuredFromThePublicationDate(t *testing.T) {
	v := window("20260417", "20270417")
	for _, tc := range []struct {
		when string
		want int
	}{
		{"2026-04-17 09:00", 0},
		{"2026-04-18 09:00", 1},
		{"2026-12-29 09:00", 256},
		{"2027-04-17 09:00", 365},
		{"2027-06-01 09:00", 410}, // keeps counting past the declared end
	} {
		if got := v.AgeDaysAt(at(tc.when)); got != tc.want {
			t.Errorf("at %s: age %d, want %d", tc.when, got, tc.want)
		}
	}

	var none Validity
	if none.AgeDaysAt(time.Now()) != 0 {
		t.Error("age should be 0 with no start date")
	}
}

// TestAgeAndRemainingAreDifferentNumbers is the point of having both. A feed
// can be comfortably "current" and built from very old data at the same time,
// and only one of these two says so.
func TestAgeAndRemainingAreDifferentNumbers(t *testing.T) {
	v := window("20260417", "20270417")
	now := at("2026-12-29 09:00")
	age, left := v.AgeDaysAt(now), v.DaysRemainingAt(now)

	if v.StatusAt(now) != FeedCurrent {
		t.Fatal("fixture should be current")
	}
	if age <= left {
		t.Fatalf("fixture is uninteresting: age %d, remaining %d; "+
			"this test wants a feed that is older than it has left", age, left)
	}
}
