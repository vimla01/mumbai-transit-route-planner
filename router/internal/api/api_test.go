package api_test

import (
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"lokal/internal/api"
	"lokal/internal/feedtest"
	"lokal/internal/plan"
	"lokal/internal/raptor"
)

// testServer builds a two-station network with a street lattice and serves it.
func testServer(t *testing.T, opt api.Options) http.Handler {
	t.Helper()
	b := feedtest.New()
	b.Stop("SOUTH", 19.000, 72.800)
	b.Stop("NORTH", 19.036, 72.800)
	b.Trip("R1", "WD", "T1", feedtest.At("SOUTH", "09:00"), feedtest.At("NORTH", "09:20"))
	b.Trip("R1", "WD", "T2", feedtest.At("SOUTH", "10:00"), feedtest.At("NORTH", "10:20"))
	b.WalkLattice(19.000, 72.800, 19.036, 72.818, 5, 3)
	f, g := b.LoadWithWalk(t)
	p, err := plan.NewPlanner(f, g)
	if err != nil {
		t.Fatalf("NewPlanner: %v", err)
	}
	return api.NewServer(p, slog.New(slog.DiscardHandler), opt).Handler()
}

// testServerWith is testServer with the footpath strategy chosen.
func testServerWith(t *testing.T, mode raptor.FootpathStrategy) http.Handler {
	t.Helper()
	b := feedtest.New()
	b.Stop("SOUTH", 19.000, 72.800)
	b.Stop("NORTH", 19.036, 72.800)
	b.Trip("R1", "WD", "T1", feedtest.At("SOUTH", "09:00"), feedtest.At("NORTH", "09:20"))
	b.WalkLattice(19.000, 72.800, 19.036, 72.818, 5, 3)
	f, g := b.LoadWithWalk(t)
	p, err := plan.NewPlannerWithOptions(f, g, plan.PlannerOptions{Footpaths: mode})
	if err != nil {
		t.Fatalf("NewPlannerWithOptions: %v", err)
	}
	return api.NewServer(p, slog.New(slog.DiscardHandler), api.Options{}).Handler()
}

func get(t *testing.T, h http.Handler, target string) *httptest.ResponseRecorder {
	t.Helper()
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, target, nil))
	return rec
}

func decode(t *testing.T, rec *httptest.ResponseRecorder, into any) {
	t.Helper()
	body, _ := io.ReadAll(rec.Body)
	if err := json.Unmarshal(body, into); err != nil {
		t.Fatalf("decoding %q: %v", string(body), err)
	}
}

func TestHealth(t *testing.T) {
	rec := get(t, testServer(t, api.Options{}), "/health")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		Status    string `json:"status"`
		Stops     int    `json:"stops"`
		Trips     int    `json:"trips"`
		WalkNodes int    `json:"walk_nodes"`
	}
	decode(t, rec, &body)
	if body.Status != "ok" || body.Stops != 2 || body.Trips != 2 || body.WalkNodes == 0 {
		t.Fatalf("unexpected health body: %+v", body)
	}
}

// TestHealthReportsTheFootpathStrategy pins the one field nothing else can
// check. Both strategies return identical journeys, so no route response and
// no journey comparison can tell you which one a process is actually running.
// /health is the only place that says, which makes a hardcoded answer there
// worse than useless -- it would be a confident wrong label on a benchmark.
func TestHealthReportsTheFootpathStrategy(t *testing.T) {
	for _, tc := range []struct {
		mode raptor.FootpathStrategy
		want string
	}{
		{raptor.ClosureFootpaths, "closure"},
		{raptor.DijkstraFootpaths, "dijkstra"},
	} {
		rec := get(t, testServerWith(t, tc.mode), "/health")
		var body struct {
			Footpaths string `json:"footpath_strategy"`
		}
		decode(t, rec, &body)
		if body.Footpaths != tc.want {
			t.Fatalf("planner running %s: /health says %q, want %q",
				tc.mode, body.Footpaths, tc.want)
		}
	}
}

func TestStops(t *testing.T) {
	rec := get(t, testServer(t, api.Options{}), "/stops")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		Count int `json:"count"`
		Stops []struct {
			ID  string  `json:"id"`
			Lat float64 `json:"lat"`
		} `json:"stops"`
	}
	decode(t, rec, &body)
	if body.Count != 2 || len(body.Stops) != 2 {
		t.Fatalf("count = %d", body.Count)
	}
	if body.Stops[0].Lat == 0 {
		t.Fatal("stop has no latitude")
	}
}

func TestRouteByStopID(t *testing.T) {
	rec := get(t, testServer(t, api.Options{}), "/route?from=SOUTH&to=NORTH&depart=08:00&day=weekday")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Count    int `json:"count"`
		Journeys []struct {
			Depart string `json:"depart"`
			Arrive string `json:"arrive"`
			Trips  int    `json:"trips"`
			Legs   []struct {
				Kind   string `json:"kind"`
				TripID string `json:"trip_id"`
			} `json:"legs"`
		} `json:"journeys"`
	}
	decode(t, rec, &body)
	if body.Count == 0 {
		t.Fatalf("no journeys: %s", rec.Body.String())
	}
	j := body.Journeys[0]
	if j.Arrive != "09:20:00" {
		t.Fatalf("arrive = %s, want 09:20:00", j.Arrive)
	}
	// Naming both ends as stations must give exactly one ride leg: no
	// zero-length street walks bracketing it.
	if len(j.Legs) != 1 || j.Legs[0].Kind != "ride" {
		t.Fatalf("legs = %+v", j.Legs)
	}
	if j.Legs[0].TripID != "T1" {
		t.Fatalf("trip = %q, want T1", j.Legs[0].TripID)
	}
	if j.Trips != 1 {
		t.Fatalf("trips = %d, want 1", j.Trips)
	}
}

func TestRouteByCoordinates(t *testing.T) {
	rec := get(t, testServer(t, api.Options{}),
		"/route?from=19.000,72.809&to=19.036,72.809&depart=08:00")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Count    int `json:"count"`
		Journeys []struct {
			Legs []struct {
				Kind   string  `json:"kind"`
				Metres float64 `json:"metres"`
			} `json:"legs"`
		} `json:"journeys"`
	}
	decode(t, rec, &body)
	if body.Count == 0 {
		t.Fatalf("no journeys: %s", rec.Body.String())
	}
	// A door-to-door journey must begin and end on foot.
	var sawWalk bool
	for _, j := range body.Journeys {
		for _, l := range j.Legs {
			if l.Kind == "walk" && l.Metres > 0 {
				sawWalk = true
			}
		}
	}
	if !sawWalk {
		t.Fatalf("no walking leg with a distance: %s", rec.Body.String())
	}
}

func TestDayDefaultsToWeekday(t *testing.T) {
	rec := get(t, testServer(t, api.Options{}), "/route?from=SOUTH&to=NORTH&depart=08:00")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d", rec.Code)
	}
	var body struct {
		Query struct {
			Day string `json:"day"`
		} `json:"query"`
	}
	decode(t, rec, &body)
	if body.Query.Day != "monday" {
		t.Fatalf("day = %q, want monday (the weekday stand-in)", body.Query.Day)
	}
}

func TestNoJourneyIsNotAnError(t *testing.T) {
	// Nothing runs on Sunday in this feed. The request was valid, so this is a
	// 200 with an empty list, not a 4xx.
	rec := get(t, testServer(t, api.Options{}), "/route?from=SOUTH&to=NORTH&depart=08:00&day=sunday")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var body struct {
		Count    int    `json:"count"`
		Note     string `json:"note"`
		Journeys []any  `json:"journeys"`
	}
	decode(t, rec, &body)
	if body.Count != 0 {
		t.Fatalf("count = %d, want 0", body.Count)
	}
	if body.Note == "" {
		t.Fatal("an empty result should explain itself")
	}
	if body.Journeys == nil {
		t.Fatal("journeys should be [] rather than null, so clients can iterate")
	}
}

func TestParameterErrors(t *testing.T) {
	h := testServer(t, api.Options{})
	cases := []struct {
		name   string
		target string
		status int
		code   string
		field  string
	}{
		{"missing from", "/route?to=NORTH", http.StatusBadRequest, "missing_parameter", "from"},
		{"missing to", "/route?from=SOUTH", http.StatusBadRequest, "missing_parameter", "to"},
		{"unknown stop", "/route?from=NOWHERE&to=NORTH", http.StatusNotFound, "unknown_stop", "from"},
		{"bad coordinate", "/route?from=91.0,72.8&to=NORTH", http.StatusBadRequest, "invalid_parameter", "from"},
		{"junk coordinate", "/route?from=abc,def&to=NORTH", http.StatusBadRequest, "invalid_parameter", "from"},
		{"bad depart", "/route?from=SOUTH&to=NORTH&depart=9am", http.StatusBadRequest, "invalid_parameter", "depart"},
		{"bad day", "/route?from=SOUTH&to=NORTH&day=caturday", http.StatusBadRequest, "invalid_parameter", "day"},
		{"k too large", "/route?from=SOUTH&to=NORTH&k=999", http.StatusBadRequest, "invalid_parameter", "k"},
		{"k not a number", "/route?from=SOUTH&to=NORTH&k=lots", http.StatusBadRequest, "invalid_parameter", "k"},
		{"max_walk too large", "/route?from=SOUTH&to=NORTH&max_walk=99999", http.StatusBadRequest, "invalid_parameter", "max_walk"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := get(t, h, tc.target)
			if rec.Code != tc.status {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.status, rec.Body.String())
			}
			var body struct {
				Error struct {
					Code      string `json:"code"`
					Message   string `json:"message"`
					Field     string `json:"field"`
					RequestID string `json:"request_id"`
				} `json:"error"`
			}
			decode(t, rec, &body)
			if body.Error.Code != tc.code {
				t.Errorf("code = %q, want %q", body.Error.Code, tc.code)
			}
			if body.Error.Field != tc.field {
				t.Errorf("field = %q, want %q", body.Error.Field, tc.field)
			}
			if body.Error.Message == "" {
				t.Error("error has no message")
			}
			if body.Error.RequestID == "" {
				t.Error("error has no request id to quote back at us")
			}
		})
	}
}

func TestPointOutsideCoverageIsUnprocessable(t *testing.T) {
	rec := get(t, testServer(t, api.Options{}), "/route?from=25.0,80.0&to=NORTH&depart=08:00")
	if rec.Code != http.StatusUnprocessableEntity {
		t.Fatalf("status = %d, want 422 (body %s)", rec.Code, rec.Body.String())
	}
	var body struct {
		Error struct {
			Code string `json:"code"`
		} `json:"error"`
	}
	decode(t, rec, &body)
	if body.Error.Code != "outside_coverage" {
		t.Fatalf("code = %q", body.Error.Code)
	}
}

func TestUnknownEndpointAndMethod(t *testing.T) {
	h := testServer(t, api.Options{})
	if rec := get(t, h, "/nope"); rec.Code != http.StatusNotFound {
		t.Fatalf("unknown path status = %d", rec.Code)
	}
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodPost, "/route", nil))
	if rec.Code != http.StatusMethodNotAllowed {
		t.Fatalf("POST status = %d, want 405", rec.Code)
	}
}

func TestRequestIDHeaderAlwaysPresent(t *testing.T) {
	rec := get(t, testServer(t, api.Options{}), "/health")
	if rec.Header().Get("X-Request-Id") == "" {
		t.Fatal("no X-Request-Id header")
	}
}

func TestCORSIsOffByDefault(t *testing.T) {
	rec := get(t, testServer(t, api.Options{}), "/health")
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "" {
		t.Fatalf("CORS header present without being configured: %q", got)
	}
}

func TestCORSWhenConfigured(t *testing.T) {
	h := testServer(t, api.Options{CORSOrigin: "http://localhost:5173"})
	rec := get(t, h, "/health")
	if got := rec.Header().Get("Access-Control-Allow-Origin"); got != "http://localhost:5173" {
		t.Fatalf("CORS header = %q", got)
	}
	// A preflight must not reach the handler.
	pre := httptest.NewRecorder()
	h.ServeHTTP(pre, httptest.NewRequest(http.MethodOptions, "/route", nil))
	if pre.Code != http.StatusNoContent {
		t.Fatalf("preflight status = %d, want 204", pre.Code)
	}
}

func TestContentTypeIsJSON(t *testing.T) {
	for _, target := range []string{"/health", "/stops", "/route?from=SOUTH&to=NORTH"} {
		rec := get(t, testServer(t, api.Options{}), target)
		if ct := rec.Header().Get("Content-Type"); ct != "application/json; charset=utf-8" {
			t.Errorf("%s: content-type = %q", target, ct)
		}
	}
}

// TestConcurrentRequests exercises the shared Planner and its searcher pools.
// Run with -race, this is what backs the claim that the engine is safe to
// share across goroutines.
func TestConcurrentRequests(t *testing.T) {
	h := testServer(t, api.Options{})
	targets := []string{
		"/route?from=SOUTH&to=NORTH&depart=08:00",
		"/route?from=19.000,72.809&to=19.036,72.809&depart=09:30",
		"/route?from=NORTH&to=SOUTH&depart=07:00",
		"/stops",
		"/health",
	}
	var wg sync.WaitGroup
	for i := 0; i < 64; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			rec := httptest.NewRecorder()
			h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, targets[i%len(targets)], nil))
			if rec.Code != http.StatusOK {
				t.Errorf("%s: status %d", targets[i%len(targets)], rec.Code)
			}
		}(i)
	}
	wg.Wait()
}

// metroServer serves a two-stop metro line, so the DTO can be checked without
// the real Mumbai feed (which CI does not have).
func metroServer(t *testing.T) http.Handler {
	t.Helper()
	b := feedtest.New()
	b.Stop("SOUTH", 19.000, 72.800)
	b.Stop("NORTH", 19.036, 72.800)
	b.MetroTrip("M3", "WD", "M1", feedtest.At("SOUTH", "09:00"), feedtest.At("NORTH", "09:20"))
	b.WalkLattice(19.000, 72.800, 19.036, 72.818, 5, 3)
	f, g := b.LoadWithWalk(t)
	p, err := plan.NewPlanner(f, g)
	if err != nil {
		t.Fatalf("NewPlanner: %v", err)
	}
	return api.NewServer(p, slog.New(slog.DiscardHandler), api.Options{}).Handler()
}

// A metro leg must say it is metro, and must NOT claim a service class.
// "slow" and "fast" are a suburban distinction; the pipeline's default would
// otherwise leak out as an assertion the source never makes.
func TestMetroLegCarriesItsModeAndNoServiceClass(t *testing.T) {
	rec := get(t, metroServer(t), "/route?from=SOUTH&to=NORTH&depart=09:00&day=weekday")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body %s", rec.Code, rec.Body.String())
	}
	var body struct {
		Journeys []struct {
			Legs []struct {
				Kind    string `json:"kind"`
				Mode    string `json:"mode"`
				Class   string `json:"service_class"`
				TrainNo string `json:"train_number"`
			} `json:"legs"`
		} `json:"journeys"`
	}
	decode(t, rec, &body)
	if len(body.Journeys) == 0 {
		t.Fatalf("no journeys: %s", rec.Body.String())
	}
	rides := 0
	for _, leg := range body.Journeys[0].Legs {
		if leg.Kind != "ride" {
			continue
		}
		rides++
		if leg.Mode != "metro" {
			t.Errorf("mode = %q, want %q", leg.Mode, "metro")
		}
		if leg.Class != "" {
			t.Errorf("service_class = %q, want it omitted for a metro leg", leg.Class)
		}
		if leg.TrainNo != "" {
			t.Errorf("train_number = %q, want it empty for a metro leg", leg.TrainNo)
		}
	}
	if rides != 1 {
		t.Fatalf("ride legs = %d, want 1", rides)
	}
	// The raw JSON must not contain the key at all, not merely an empty value.
	if strings.Contains(rec.Body.String(), "service_class") {
		t.Errorf("service_class present in metro response: %s", rec.Body.String())
	}
}

func TestMaxTransferWalkIsValidated(t *testing.T) {
	h := testServer(t, api.Options{})
	for _, bad := range []string{"-1", "abc", "99999"} {
		rec := get(t, h, "/route?from=SOUTH&to=NORTH&depart=09:00&day=weekday&max_transfer_walk="+bad)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("max_transfer_walk=%s gave status %d, want 400", bad, rec.Code)
		}
	}
	// 0 is valid and means "no budget".
	rec := get(t, h, "/route?from=SOUTH&to=NORTH&depart=09:00&day=weekday&max_transfer_walk=0")
	if rec.Code != http.StatusOK {
		t.Errorf("max_transfer_walk=0 gave status %d, want 200", rec.Code)
	}
}
