// Package api serves the routing engine over HTTP.
//
//	GET /health                 liveness plus what is loaded
//	GET /stops                  every station, with coordinates and lines
//	GET /route?from=&to=&...    Pareto journeys, door to door
//
// CONCURRENCY: the feed and the walking network are read-only once loaded, so
// every request shares one Planner. The mutable scratch lives in searchers
// drawn from sync.Pools inside the Planner, which is why the server needs no
// lock of its own.
package api

import (
	"net/http"
	"time"

	"log/slog"

	"github.com/go-chi/chi/v5"

	"lokal/internal/plan"
)

// Options configures the server.
type Options struct {
	// RequestTimeout bounds a single request. Zero means DefaultTimeout.
	RequestTimeout time.Duration
	// CORSOrigin enables CORS for exactly this origin. Empty disables it.
	CORSOrigin string
	// MaxAccessStations and MaxAccessMetres cap what a client may ask for, so
	// one request cannot make the server do unbounded first/last-mile work.
	MaxAccessStations int
	MaxAccessMetres   float64

	// Now supplies the current time, defaulting to time.Now.
	//
	// WHY IT IS INJECTABLE: /health reports whether the timetable has
	// expired. Testing that against the real clock would mean either waiting
	// for a date to arrive or writing a test that starts passing, or failing,
	// on its own one morning. A clock argument makes the boundaries exact.
	Now func() time.Time
}

// Defaults for Options.
const (
	DefaultTimeout           = 5 * time.Second
	DefaultMaxAccessStations = 8
	DefaultMaxAccessMetres   = 3000.0
)

func (o Options) withDefaults() Options {
	if o.Now == nil {
		o.Now = time.Now
	}
	if o.RequestTimeout <= 0 {
		o.RequestTimeout = DefaultTimeout
	}
	if o.MaxAccessStations <= 0 {
		o.MaxAccessStations = DefaultMaxAccessStations
	}
	if o.MaxAccessMetres <= 0 {
		o.MaxAccessMetres = DefaultMaxAccessMetres
	}
	return o
}

// Server holds everything a request needs.
type Server struct {
	planner *plan.Planner
	log     *slog.Logger
	opt     Options
}

// now is the server's clock, injectable for tests.
func (s *Server) now() time.Time { return s.opt.Now() }

// NewServer builds a server over an already-loaded network.
func NewServer(planner *plan.Planner, log *slog.Logger, opt Options) *Server {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Server{planner: planner, log: log, opt: opt.withDefaults()}
}

// Handler returns the routed, wrapped HTTP handler.
func (s *Server) Handler() http.Handler {
	r := chi.NewRouter()
	r.Use(withRequestID)
	r.Use(withRecover(s.log))
	r.Use(withLogging(s.log))
	r.Use(withCORS(s.opt.CORSOrigin))
	// A timeout here rather than per handler so every route gets one, and so
	// a slow client cannot hold a searcher out of the pool indefinitely.
	r.Use(func(next http.Handler) http.Handler {
		return http.TimeoutHandler(next, s.opt.RequestTimeout, `{"error":{"code":"timeout","message":"request took too long"}}`)
	})

	r.Get("/health", s.handleHealth)
	r.Get("/stops", s.handleStops)
	r.Get("/route", s.handleRoute)

	r.NotFound(func(w http.ResponseWriter, req *http.Request) {
		writeError(w, req, s.log, http.StatusNotFound, codeInvalidParameter,
			"no such endpoint; try /health, /stops or /route", "")
	})
	r.MethodNotAllowed(func(w http.ResponseWriter, req *http.Request) {
		writeError(w, req, s.log, http.StatusMethodNotAllowed, codeInvalidParameter,
			"this endpoint is read-only; use GET", "")
	})
	return r
}

type healthResponse struct {
	Status      string `json:"status"`
	FeedVersion string `json:"feed_version"`
	Stops       int    `json:"stops"`
	Trips       int    `json:"trips"`
	Routes      int    `json:"raptor_routes"`
	WalkNodes   int    `json:"walk_nodes"`
	WalkEdges   int    `json:"walk_edges"`
	// StopsWithWalkAccess says how many stations the walking network reaches.
	// When it is below Stops, door-to-door routing near the rest will find no
	// way in or out, and saying so here is better than a confusing empty result.
	StopsWithWalkAccess int `json:"stops_with_walk_access"`
	// Footpaths names the walking strategy this process is routing with.
	// Both return identical journeys, so this does not describe the answers;
	// it is here so a benchmark or a bug report records which one produced
	// the timings, rather than someone having to infer it from the flags.
	Footpaths string `json:"footpath_strategy"`

	// ---- how far the timetable can be trusted ----
	// A router serving an expired feed answers in exactly the same confident
	// tone as one serving a current feed. These fields are the only thing
	// that distinguishes them, so they are reported always, not only when
	// something is wrong.
	FeedStatus string `json:"feed_status"`
	// FeedEndDate is the last day the feed declares itself good for, or
	// empty when it declared no window.
	FeedEndDate string `json:"feed_end_date,omitempty"`
	// FeedDaysRemaining counts today in, and goes negative once expired.
	FeedDaysRemaining *int `json:"feed_days_remaining,omitempty"`
	// FeedPublished is feed_start_date: when the source timetable is dated.
	FeedPublished string `json:"feed_published,omitempty"`
	// FeedAgeDays is how old that data is.
	//
	// Reported next to FeedDaysRemaining because the two are not the same
	// kind of number. The start date is the source archive's own stamp; the
	// end date is the pipeline assuming a year of validity because GTFS
	// requires one. A feed can be "current, 109 days remaining" and built
	// from an eight-month-old timetable at the same time, and only this
	// field says so.
	FeedAgeDays *int `json:"feed_age_days,omitempty"`
}

func (s *Server) handleHealth(w http.ResponseWriter, r *http.Request) {
	feed := s.planner.Feed()
	graph := s.planner.Graph()
	validity := feed.Validity
	feedStatus := validity.StatusAt(s.now())

	// "degraded" already meant an incomplete walking network. An untrustworthy
	// timetable belongs in the same bucket: both are "this answers, but not
	// everything it says is sound", which is what a health check is for.
	status := "ok"
	if !s.planner.Coverage().Complete() || !feedStatus.OK() {
		status = "degraded"
	}

	var endDate string
	var daysRemaining *int
	if validity.Declared() {
		endDate = validity.End.Format("2006-01-02")
		d := validity.DaysRemainingAt(s.now())
		daysRemaining = &d
	}
	var published string
	var ageDays *int
	if !validity.Start.IsZero() {
		published = validity.Start.Format("2006-01-02")
		a := validity.AgeDaysAt(s.now())
		ageDays = &a
	}
	writeJSON(w, s.log, http.StatusOK, healthResponse{
		Status:      status,
		FeedVersion: feed.FeedVersion,
		Stops:       feed.NumStops(),
		Trips:       len(feed.Trips),
		Routes:      len(feed.Routes),
		WalkNodes:   graph.NumNodes(),
		WalkEdges:   graph.NumEdges(),

		StopsWithWalkAccess: s.planner.Coverage().Covered,
		Footpaths:           s.planner.FootpathStrategy().String(),

		FeedStatus:        feedStatus.String(),
		FeedEndDate:       endDate,
		FeedDaysRemaining: daysRemaining,
		FeedPublished:     published,
		FeedAgeDays:       ageDays,
	})
}

type stopDTO struct {
	ID    string   `json:"id"`
	Name  string   `json:"name"`
	Lat   float64  `json:"lat"`
	Lon   float64  `json:"lon"`
	Lines []string `json:"lines,omitempty"`
}

type stopsResponse struct {
	Count int       `json:"count"`
	Stops []stopDTO `json:"stops"`
}

func (s *Server) handleStops(w http.ResponseWriter, r *http.Request) {
	feed := s.planner.Feed()
	out := make([]stopDTO, 0, feed.NumStops())
	for i := 0; i < feed.NumStops(); i++ {
		out = append(out, stopDTO{
			ID:   feed.StopIDs[i],
			Name: feed.StopNames[i],
			Lat:  feed.StopLat[i],
			Lon:  feed.StopLon[i],
		})
	}
	writeJSON(w, s.log, http.StatusOK, stopsResponse{Count: len(out), Stops: out})
}
