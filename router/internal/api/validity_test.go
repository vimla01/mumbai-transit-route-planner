package api_test

import (
	"log/slog"
	"net/http"
	"testing"
	"time"

	"lokal/internal/api"
	"lokal/internal/feedtest"
	"lokal/internal/plan"
)

// WHY /health CARRIES THE FEED'S EXPIRY
//
// An expired timetable produces journeys that look exactly like good ones:
// plausible times, real stations, wrong trains. Nothing in a /route response
// can reveal it. /health is the only place that says, which makes these the
// only tests that can catch a router quietly serving stale advice.
//
// The clock is injected so the boundaries are exact. Testing this against
// time.Now() would mean a test that starts failing on its own one morning in
// April 2027, which is the worst possible way to learn about it.

func healthServer(t *testing.T, start, end, tz string, now time.Time) http.Handler {
	t.Helper()
	b := feedtest.New()
	b.Stop("SOUTH", 19.000, 72.800)
	b.Stop("NORTH", 19.036, 72.800)
	b.Trip("R1", "WD", "T1", feedtest.At("SOUTH", "09:00"), feedtest.At("NORTH", "09:20"))
	b.WalkLattice(19.000, 72.800, 19.036, 72.818, 5, 3)
	if start != "" {
		b.Validity(start, end, tz)
	}
	f, g := b.LoadWithWalk(t)
	p, err := plan.NewPlanner(f, g)
	if err != nil {
		t.Fatalf("NewPlanner: %v", err)
	}
	return api.NewServer(p, slog.New(slog.DiscardHandler), api.Options{
		Now: func() time.Time { return now },
	}).Handler()
}

type healthBody struct {
	Status        string `json:"status"`
	FeedStatus    string `json:"feed_status"`
	FeedEndDate   string `json:"feed_end_date"`
	DaysRemaining *int   `json:"feed_days_remaining"`
	FeedPublished string `json:"feed_published"`
	FeedAgeDays   *int   `json:"feed_age_days"`
}

func ist(t *testing.T, s string) time.Time {
	t.Helper()
	loc, err := time.LoadLocation("Asia/Kolkata")
	if err != nil {
		t.Fatal(err)
	}
	when, err := time.ParseInLocation("2006-01-02 15:04", s, loc)
	if err != nil {
		t.Fatal(err)
	}
	return when
}

func TestHealthReportsFeedValidity(t *testing.T) {
	for _, tc := range []struct {
		name       string
		now        string
		wantStatus string
		wantFeed   string
		wantDays   int
	}{
		{"well inside the window", "2026-06-01 09:00", "ok", "current", 320},
		{"a week out", "2027-04-12 09:00", "ok", "expiring_soon", 5},
		{"the last valid day", "2027-04-17 23:00", "ok", "expiring_soon", 0},
		{"the day after", "2027-04-18 00:30", "degraded", "expired", -1},
		{"long expired", "2027-05-17 09:00", "degraded", "expired", -30},
		{"before it starts", "2026-01-01 09:00", "degraded", "not_yet_started", 471},
	} {
		t.Run(tc.name, func(t *testing.T) {
			h := healthServer(t, "20260417", "20270417", "Asia/Kolkata", ist(t, tc.now))
			rec := get(t, h, "/health")
			var body healthBody
			decode(t, rec, &body)

			if body.Status != tc.wantStatus {
				t.Errorf("status = %q, want %q", body.Status, tc.wantStatus)
			}
			if body.FeedStatus != tc.wantFeed {
				t.Errorf("feed_status = %q, want %q", body.FeedStatus, tc.wantFeed)
			}
			if body.FeedEndDate != "2027-04-17" {
				t.Errorf("feed_end_date = %q", body.FeedEndDate)
			}
			if body.DaysRemaining == nil || *body.DaysRemaining != tc.wantDays {
				t.Errorf("feed_days_remaining = %v, want %d", body.DaysRemaining, tc.wantDays)
			}
		})
	}
}

// TestAnExpiredFeedStillAnswers is the deliberate half of the design. Going
// dark on the expiry date helps nobody: Mumbai's suburban timetable changes
// slowly, and a router that refuses to answer is strictly worse than one that
// answers and says how old its data is.
func TestAnExpiredFeedStillAnswers(t *testing.T) {
	h := healthServer(t, "20260417", "20270417", "Asia/Kolkata", ist(t, "2027-06-01 09:00"))
	rec := get(t, h, "/route?from=SOUTH&to=NORTH")
	if rec.Code != http.StatusOK {
		t.Fatalf("an expired feed refused to route: status %d", rec.Code)
	}
}

func TestHealthOnAFeedWithNoWindow(t *testing.T) {
	// Unknown must not degrade: feed_info dates are optional in GTFS, so
	// most third-party feeds look like this and are not faulty.
	h := healthServer(t, "", "", "", time.Now())
	rec := get(t, h, "/health")
	var body healthBody
	decode(t, rec, &body)

	if body.Status != "ok" {
		t.Errorf("status = %q, want ok", body.Status)
	}
	if body.FeedStatus != "unknown" {
		t.Errorf("feed_status = %q, want unknown", body.FeedStatus)
	}
	// Omitted rather than reported as a misleading zero.
	if body.FeedEndDate != "" || body.DaysRemaining != nil {
		t.Errorf("dates reported for a feed that declared none: %+v", body)
	}
}

// TestFeedExpiryIsJudgedInMumbaiTime is the one a UTC server would fail.
// At 22:00 UTC on the last valid day it is already tomorrow in Mumbai.
func TestFeedExpiryIsJudgedInMumbaiTime(t *testing.T) {
	instant := time.Date(2027, 4, 17, 22, 0, 0, 0, time.UTC)
	h := healthServer(t, "20260417", "20270417", "Asia/Kolkata", instant)
	rec := get(t, h, "/health")
	var body healthBody
	decode(t, rec, &body)

	if body.FeedStatus != "expired" {
		t.Fatalf("feed_status = %q, want expired: it is 2027-04-18 in Mumbai", body.FeedStatus)
	}
}

// TestHealthReportsHowOldTheDataIs is the companion to the expiry fields, and
// the more honest of the two. feed_days_remaining counts down to a date the
// pipeline chose by adding a year to the source stamp; feed_age_days counts
// up from the stamp, which is the only date the source actually supplies.
func TestHealthReportsHowOldTheDataIs(t *testing.T) {
	h := healthServer(t, "20260417", "20270417", "Asia/Kolkata", ist(t, "2026-12-29 09:00"))
	rec := get(t, h, "/health")
	var body healthBody
	decode(t, rec, &body)

	if body.FeedPublished != "2026-04-17" {
		t.Errorf("feed_published = %q", body.FeedPublished)
	}
	if body.FeedAgeDays == nil || *body.FeedAgeDays != 256 {
		t.Errorf("feed_age_days = %v, want 256", body.FeedAgeDays)
	}
	// The pair is the point: comfortably current, and two-thirds of a year old.
	if body.FeedStatus != "current" {
		t.Errorf("feed_status = %q, want current", body.FeedStatus)
	}
	if body.DaysRemaining == nil || *body.FeedAgeDays <= *body.DaysRemaining {
		t.Errorf("fixture is uninteresting: age %v vs remaining %v",
			body.FeedAgeDays, body.DaysRemaining)
	}
}

func TestHealthOmitsAgeWhenTheFeedHasNoDates(t *testing.T) {
	h := healthServer(t, "", "", "", time.Now())
	rec := get(t, h, "/health")
	var body healthBody
	decode(t, rec, &body)
	if body.FeedPublished != "" || body.FeedAgeDays != nil {
		t.Errorf("age reported for a feed with no dates: %+v", body)
	}
}
