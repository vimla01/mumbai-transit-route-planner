package api_test

import (
	"bytes"
	"log/slog"
	"net/http"
	"strings"
	"testing"

	"lokal/internal/api"
	"lokal/internal/feedtest"
	"lokal/internal/plan"
)

/* End-to-end: no precise location reaches the log.
 *
 * The unit tests in redact_internal_test.go pin the rules. This file proves
 * the SERVER uses them, by running real requests through the real handler
 * chain with a real slog handler and reading what came out. A redaction
 * function nothing calls would pass those unit tests and leak anyway.
 *
 * The logger here is at Debug so both paths are captured at once: the request
 * line (INFO, needs -v in production) and the rejection line (WARN, which is
 * the DEFAULT level and was the worse leak of the two).
 */

// precise is a coordinate inside the test walk lattice, with five decimal
// places -- about a metre, the precision a browser's geolocation returns.
const (
	preciseLat = "19.01234"
	preciseLon = "72.80567"
	precise    = preciseLat + "," + preciseLon
)

func loggingServer(t *testing.T) (http.Handler, *bytes.Buffer) {
	t.Helper()
	b := feedtest.New()
	b.Stop("SOUTH", 19.000, 72.800)
	b.Stop("NORTH", 19.036, 72.800)
	b.Trip("R1", "WD", "T1", feedtest.At("SOUTH", "09:00"), feedtest.At("NORTH", "09:20"))
	b.WalkLattice(19.000, 72.800, 19.036, 72.818, 5, 3)
	f, g := b.LoadWithWalk(t)
	p, err := plan.NewPlanner(f, g)
	if err != nil {
		t.Fatalf("NewPlanner: %v", err)
	}
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	return api.NewServer(p, log, api.Options{}).Handler(), &buf
}

func call(t *testing.T, h http.Handler, target string) {
	t.Helper()
	get(t, h, target)
}

// assertNoPreciseLocation is the claim of this whole file.
func assertNoPreciseLocation(t *testing.T, logged string) {
	t.Helper()
	for _, forbidden := range []string{preciseLat, preciseLon, precise} {
		if strings.Contains(logged, forbidden) {
			t.Errorf("the log contains %q, which locates the caller to about a metre:\n%s",
				forbidden, logged)
		}
	}
}

func TestASuccessfulQueryDoesNotLogThePreciseOrigin(t *testing.T) {
	h, buf := loggingServer(t)
	call(t, h, "/route?from="+precise+"&to=NORTH&depart=09:00")

	logged := buf.String()
	if !strings.Contains(logged, "msg=request") {
		t.Fatalf("expected a request log line, got:\n%s", logged)
	}
	assertNoPreciseLocation(t, logged)
	// The coarse form must still be there: this is redaction, not deletion,
	// and a log with no location at all cannot answer "are queries from the
	// north of the city failing?"
	if !strings.Contains(logged, "19.01,72.81") {
		t.Errorf("expected a coarsened coordinate in the log, got:\n%s", logged)
	}
}

func TestARejectedCoordinateDoesNotLeakAtTheDefaultLevel(t *testing.T) {
	h, buf := loggingServer(t)
	// Far outside the walk lattice: this is the 422 path, and it logs at WARN
	// -- the level a production server runs at WITHOUT -v.
	call(t, h, "/route?from=19.99999,72.99999&to=NORTH&depart=09:00")

	logged := buf.String()
	if !strings.Contains(logged, "request rejected") {
		t.Fatalf("expected a rejection log line, got:\n%s", logged)
	}
	if strings.Contains(logged, "19.99999") || strings.Contains(logged, "72.99999") {
		t.Errorf("a rejected coordinate reached the log at full precision:\n%s", logged)
	}
	if !strings.Contains(logged, "20.00,73.00") {
		t.Errorf("expected the coarsened coordinate in the rejection line, got:\n%s", logged)
	}
}

func TestAMalformedCoordinateDoesNotLeakThroughTheErrorMessage(t *testing.T) {
	h, buf := loggingServer(t)
	// A trailing character makes this unparseable, and the message echoes the
	// raw value back to the caller. The caller may have it; the log may not.
	call(t, h, "/route?from="+precise+"x&to=NORTH&depart=09:00")

	logged := buf.String()
	assertNoPreciseLocation(t, logged)
}

func TestTheCallerStillSeesTheirOwnCoordinateInFull(t *testing.T) {
	h, _ := loggingServer(t)
	rec := get(t, h, "/route?from=19.99999,72.99999&to=NORTH&depart=09:00")

	// Redaction is about the log, not the response. Echoing the value back is
	// how somebody spots that they swapped latitude and longitude, so
	// coarsening it here would break the feature to protect data the caller
	// already has.
	body := rec.Body.String()
	if !strings.Contains(body, "19.99999") {
		t.Errorf("the error body should echo what the caller sent, got:\n%s", body)
	}
}

func TestAnUnknownParameterIsNotLoggedByValue(t *testing.T) {
	h, buf := loggingServer(t)
	call(t, h, "/route?from=SOUTH&to=NORTH&depart=09:00&home_address=12+Hill+Road")

	logged := buf.String()
	// The allowlist is the point: a parameter nobody has vetted is logged by
	// name only, so the next one added does not leak on the day it ships.
	if strings.Contains(logged, "Hill") {
		t.Errorf("an unvetted parameter's value reached the log:\n%s", logged)
	}
	if !strings.Contains(logged, "home_address=(redacted)") {
		t.Errorf("expected the parameter to be named but not valued, got:\n%s", logged)
	}
}
