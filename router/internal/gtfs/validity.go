package gtfs

import (
	"fmt"
	"time"
)

// WHY A FEED HAS AN EXPIRY AND WHY THE ENGINE HAS TO CARE
//
// feed_info.txt declares the window the timetable is good for. Nothing stops a
// router serving queries after it closes, and that is exactly the problem: an
// expired feed answers in the same confident tone as a current one. The
// journey looks right, the times are plausible, and the train was retimed in
// April. This is the same failure the pipeline refuses when it will not invent
// a timetable, and the service worker refuses when it will not cache a plan.
//
// The engine does NOT refuse to serve an expired feed. Mumbai's suburban
// timetable changes slowly, and a router that goes dark on the expiry date is
// worse than one that answers and says how old its data is. So: serve, and say
// so loudly, in every place a human or a machine might look.

// ExpiryWarningDays is how long before the end date the feed starts being
// reported as expiring. Seven days matches the GTFS best-practice notice the
// MobilityData validator raises, so our warning and the validator's agree
// rather than being two different opinions about the same feed.
const ExpiryWarningDays = 7

// FeedStatus is where today sits relative to the feed's declared window.
type FeedStatus uint8

const (
	// FeedCurrent: today is inside the window with room to spare.
	FeedCurrent FeedStatus = iota
	// FeedExpiringSoon: inside the window, but within ExpiryWarningDays of
	// the end. Nothing is wrong yet; somebody needs to rebuild the feed.
	FeedExpiringSoon
	// FeedExpired: past the end date. Answers may be wrong and nothing in
	// them will say so.
	FeedExpired
	// FeedNotYetStarted: before the start date. Rare, and usually means a
	// feed was published ahead of a timetable change.
	FeedNotYetStarted
	// FeedUnknown: the feed declared no window. Not an error -- feed_info.txt
	// is optional in GTFS, and the dates within it are optional too.
	FeedUnknown
)

func (s FeedStatus) String() string {
	switch s {
	case FeedCurrent:
		return "current"
	case FeedExpiringSoon:
		return "expiring_soon"
	case FeedExpired:
		return "expired"
	case FeedNotYetStarted:
		return "not_yet_started"
	default:
		return "unknown"
	}
}

// OK reports whether the feed can be trusted as it stands.
//
// FeedUnknown counts as OK, which is a judgement rather than an oversight.
// feed_info.txt and its dates are both optional in GTFS, so a feed that
// declares no window is ordinary, not broken -- most third-party feeds are
// like this. Treating "I cannot tell" as a fault would mark them all degraded
// and teach whoever reads the health check to ignore it. The distinction is
// not lost: feed_status reports "unknown" explicitly for anyone who looks.
//
// FeedExpiringSoon is also OK. Nothing is wrong yet; somebody needs to
// rebuild the feed before it stops being true.
func (s FeedStatus) OK() bool {
	return s == FeedCurrent || s == FeedExpiringSoon || s == FeedUnknown
}

// Validity is the window a feed declares, and the timezone it means it in.
type Validity struct {
	// Start and End are the declared dates, midnight in Location. Zero when
	// the feed did not declare them.
	Start, End time.Time
	// Location is the agency's timezone.
	//
	// WHY NOT JUST USE THE SERVER'S CLOCK: GTFS dates are calendar dates in
	// the agency's timezone, not instants. "Expired on 2027-04-17" means the
	// end of that day in Mumbai. A server in UTC would call the feed expired
	// five and a half hours early, and one in Los Angeles half a day late.
	// The feed says which timezone it means; this honours it.
	Location *time.Location
}

// Declared reports whether the feed gave a window at all.
func (v Validity) Declared() bool { return !v.Start.IsZero() && !v.End.IsZero() }

// StatusAt classifies `now` against the window.
//
// `now` is an argument rather than time.Now() so this is a pure function: the
// tests pin the boundaries exactly instead of waiting for a date to arrive.
func (v Validity) StatusAt(now time.Time) FeedStatus {
	if !v.Declared() {
		return FeedUnknown
	}
	today := v.today(now)
	if today.Before(v.Start) {
		return FeedNotYetStarted
	}
	// The end date is INCLUSIVE: a feed valid to the 17th is good all day on
	// the 17th. Comparing against the start of that day instead would retire
	// the feed a day early, every time.
	if today.After(v.End) {
		return FeedExpired
	}
	if v.DaysRemainingAt(now) <= ExpiryWarningDays {
		return FeedExpiringSoon
	}
	return FeedCurrent
}

// DaysRemainingAt is how many whole days the feed is still good for, counting
// today. It is negative once the feed has expired, and zero on the last day.
func (v Validity) DaysRemainingAt(now time.Time) int {
	if !v.Declared() {
		return 0
	}
	return int(v.End.Sub(v.today(now)).Hours() / 24)
}

// today is `now` reduced to a calendar date in the feed's timezone.
func (v Validity) today(now time.Time) time.Time {
	loc := v.Location
	if loc == nil {
		loc = time.UTC
	}
	t := now.In(loc)
	return time.Date(t.Year(), t.Month(), t.Day(), 0, 0, 0, 0, loc)
}

// AgeDaysAt is how long ago the feed's data was published: today minus
// feed_start_date, in whole days.
//
// WHY THIS IS REPORTED ALONGSIDE DaysRemainingAt
// The two numbers come from very different places. The start date is the
// source archive's own stamp -- a fact. The end date is the pipeline adding a
// year to it because GTFS wants an end date and nothing in the source supplies
// one (pipeline/build_gtfs.py, FEED_VALIDITY_DAYS). So "109 days remaining" is
// a statement about an assumption, and "published 256 days ago" is a statement
// about the data. Reporting only the first would be reassuring and nearly
// content-free.
func (v Validity) AgeDaysAt(now time.Time) int {
	if v.Start.IsZero() {
		return 0
	}
	return int(v.today(now).Sub(v.Start).Hours() / 24)
}

// Describe is a one-line summary for a log line or an operator.
func (v Validity) Describe(now time.Time) string {
	if !v.Declared() {
		return "feed declares no validity window"
	}
	s := v.StatusAt(now)
	days := v.DaysRemainingAt(now)
	switch s {
	case FeedExpired:
		return fmt.Sprintf("feed EXPIRED %d day(s) ago, on %s; journeys may be wrong",
			-days, v.End.Format("2006-01-02"))
	case FeedExpiringSoon:
		return fmt.Sprintf("feed expires in %d day(s), on %s; rebuild it",
			days, v.End.Format("2006-01-02"))
	case FeedNotYetStarted:
		return fmt.Sprintf("feed does not start until %s", v.Start.Format("2006-01-02"))
	default:
		return fmt.Sprintf("feed valid until %s (%d days)", v.End.Format("2006-01-02"), days)
	}
}

// parseFeedDate reads a GTFS YYYYMMDD date in the given timezone.
func parseFeedDate(s string, loc *time.Location) (time.Time, error) {
	if s == "" {
		return time.Time{}, nil
	}
	if loc == nil {
		loc = time.UTC
	}
	t, err := time.ParseInLocation("20060102", s, loc)
	if err != nil {
		return time.Time{}, fmt.Errorf("bad GTFS date %q: %w", s, err)
	}
	return t, nil
}
