package gtfs_test

import (
	"log/slog"
	"strings"
	"testing"
	"time"

	"lokal/internal/feedtest"
	"lokal/internal/gtfs"
)

func twoStops(b *feedtest.Builder) *feedtest.Builder {
	b.Stop("A", 19.0, 72.8)
	b.Stop("B", 19.1, 72.8)
	b.Trip("R", "WD", "T", feedtest.At("A", "09:00"), feedtest.At("B", "09:10"))
	return b
}

func TestLoadReadsTheValidityWindowInTheAgencysTimezone(t *testing.T) {
	b := twoStops(feedtest.New()).Validity("20260417", "20270417", "Asia/Kolkata")
	f := b.Load(t)

	if !f.Validity.Declared() {
		t.Fatal("window not loaded")
	}
	if got := f.Validity.Location.String(); got != "Asia/Kolkata" {
		t.Fatalf("timezone = %s, want Asia/Kolkata", got)
	}
	// The dates must be midnight IST, not midnight UTC relabelled.
	if h, m, _ := f.Validity.Start.Clock(); h != 0 || m != 0 {
		t.Fatalf("start is %v, want midnight in Asia/Kolkata", f.Validity.Start)
	}
	if got := f.Validity.End.Format("2006-01-02"); got != "2027-04-17" {
		t.Fatalf("end = %s", got)
	}
}

func TestAFeedWithoutAWindowLoadsAndReportsUnknown(t *testing.T) {
	// feed_info dates are optional in GTFS and agency.txt is not needed to
	// route, so this must load rather than fail.
	f := twoStops(feedtest.New()).Load(t)
	if f.Validity.Declared() {
		t.Fatal("claimed a window it never declared")
	}
	if got := f.Validity.StatusAt(time.Now()); got != gtfs.FeedUnknown {
		t.Fatalf("status = %s, want unknown", got)
	}
}

func TestABrokenDateFailsTheLoad(t *testing.T) {
	// Guessing at an unparseable date would be inventing timetable metadata,
	// which is the one thing this project will not do.
	b := twoStops(feedtest.New()).Validity("not-a-date", "20270417", "Asia/Kolkata")
	dir := b.Write(t)
	_, _, err := gtfs.Load(dir, slog.New(slog.DiscardHandler))
	if err == nil {
		t.Fatal("an unparseable feed_start_date was accepted")
	}
	if !strings.Contains(err.Error(), "feed_start_date") {
		t.Fatalf("error does not name the field: %v", err)
	}
}

func TestAnEndBeforeTheStartFailsTheLoad(t *testing.T) {
	b := twoStops(feedtest.New()).Validity("20270417", "20260417", "Asia/Kolkata")
	dir := b.Write(t)
	_, _, err := gtfs.Load(dir, slog.New(slog.DiscardHandler))
	if err == nil {
		t.Fatal("a window that ends before it starts was accepted")
	}
}

func TestAnUnknownTimezoneFailsTheLoad(t *testing.T) {
	b := twoStops(feedtest.New()).Validity("20260417", "20270417", "Mars/Olympus_Mons")
	dir := b.Write(t)
	_, _, err := gtfs.Load(dir, slog.New(slog.DiscardHandler))
	if err == nil {
		t.Fatal("an unknown agency_timezone was accepted")
	}
}

func TestAgenciesDisagreeingOnTheTimezoneFailsTheLoad(t *testing.T) {
	// GTFS requires one timezone per feed. Letting the first agency win would
	// silently pick a clock for the other one.
	b := twoStops(feedtest.New()).
		Validity("20260417", "20270417", "Asia/Kolkata").
		SecondAgency("Europe/London")
	dir := b.Write(t)
	_, _, err := gtfs.Load(dir, slog.New(slog.DiscardHandler))
	if err == nil {
		t.Fatal("a feed with two timezones was accepted")
	}
	if !strings.Contains(err.Error(), "timezone") {
		t.Fatalf("unhelpful error: %v", err)
	}
}

func TestTheRealFeedDeclaresAWindow(t *testing.T) {
	// The pipeline always writes one. If this ever fails, build_gtfs.py
	// stopped emitting the dates and nothing else would notice.
	f := feedtest.LoadRealFeed(t)
	if !f.Validity.Declared() {
		t.Fatal("the built feed declares no validity window")
	}
	if f.Validity.Location.String() != "Asia/Kolkata" {
		t.Fatalf("timezone = %s", f.Validity.Location)
	}
	t.Logf("feed valid %s..%s (%s)",
		f.Validity.Start.Format("2006-01-02"),
		f.Validity.End.Format("2006-01-02"),
		f.Validity.Describe(time.Now()))
}
