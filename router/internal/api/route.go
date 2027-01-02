package api

import (
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"lokal/internal/gtfs"
	"lokal/internal/plan"
	"lokal/internal/raptor"
	"lokal/internal/walk"
)

// maxTransferWalkCeilingMetres bounds what a caller may ask for. Past this the
// parameter stops being a budget and starts being "show me everything", which
// is what 0 is for.
const maxTransferWalkCeilingMetres = 10000.0

// istZone is the timezone a bare "now" is interpreted in. The feed is Mumbai
// suburban rail, whose service day is Asia/Kolkata; using the server's local
// zone would give a different answer on a machine in another country.
var istZone = time.FixedZone("IST", 5*3600+1800)

// placeDTO is one end of a leg: a station, or a bare coordinate for the
// street walk at either end of the journey.
type placeDTO struct {
	StopID string  `json:"stop_id,omitempty"`
	Name   string  `json:"name,omitempty"`
	Lat    float64 `json:"lat"`
	Lon    float64 `json:"lon"`
}

type legDTO struct {
	Kind    string   `json:"kind"` // "walk" or "ride"
	From    placeDTO `json:"from"`
	To      placeDTO `json:"to"`
	Depart  string   `json:"depart"`
	Arrive  string   `json:"arrive"`
	Seconds int      `json:"seconds"`
	Metres  float64  `json:"metres,omitempty"`
	// TripID is the feed's identifier for this vehicle run, always present on
	// a ride leg. TrainNo is the operator's public train number, which the
	// Mumbai feed supplies but another feed might not.
	TripID   string `json:"trip_id,omitempty"`
	TrainNo  string `json:"train_number,omitempty"`
	RouteID  string `json:"route_id,omitempty"`
	Line     string `json:"line,omitempty"`
	Class    string `json:"service_class,omitempty"`
	Headsign string `json:"headsign,omitempty"`
	// Mode is "metro" or "suburban"; the UI colours and labels legs by it.
	Mode string `json:"mode,omitempty"`
	AC   bool   `json:"air_conditioned,omitempty"`
	// Intermediate lists the stations passed through without changing.
	Intermediate []string `json:"intermediate,omitempty"`
}

type journeyDTO struct {
	Depart      string   `json:"depart"`
	Arrive      string   `json:"arrive"`
	Seconds     int      `json:"seconds"`
	Transfers   int      `json:"transfers"`
	Trips       int      `json:"trips"`
	WalkSeconds int      `json:"walk_seconds"`
	Legs        []legDTO `json:"legs"`
}

type statsDTO struct {
	AccessCandidates int `json:"access_candidates"`
	EgressCandidates int `json:"egress_candidates"`
	WalkSearches     int `json:"walk_searches"`
	WalkNodesSettled int `json:"walk_nodes_settled"`
	RaptorRounds     int `json:"raptor_rounds"`
	RoutesScanned    int `json:"raptor_routes_scanned"`
}

type routeResponse struct {
	Query    queryEcho    `json:"query"`
	Count    int          `json:"count"`
	Journeys []journeyDTO `json:"journeys"`
	Stats    statsDTO     `json:"stats"`
	// Note explains an empty result, or a result that breaks the walking
	// budget, so a client need not guess.
	Note string `json:"note,omitempty"`
}

type queryEcho struct {
	From   placeDTO `json:"from"`
	To     placeDTO `json:"to"`
	Depart string   `json:"depart"`
	Day    string   `json:"day"`
}

// endpoint is a resolved origin or destination, plus how it was named.
type endpoint struct {
	endpoint plan.Endpoint
	point    plan.Point
	stopID   string // set when the caller named a station
	name     string
}

func (s *Server) handleRoute(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()

	from, err := s.resolveEndpoint(q.Get("from"))
	if err != nil {
		s.rejectEndpoint(w, r, "from", err)
		return
	}
	to, err := s.resolveEndpoint(q.Get("to"))
	if err != nil {
		s.rejectEndpoint(w, r, "to", err)
		return
	}

	depart, err := parseDeparture(q.Get("depart"))
	if err != nil {
		writeError(w, r, s.log, http.StatusBadRequest, codeInvalidParameter, err.Error(), "depart")
		return
	}

	dayRaw := q.Get("day")
	if dayRaw == "" {
		dayRaw = "weekday"
	}
	day, err := gtfs.ParseDay(dayRaw)
	if err != nil {
		writeError(w, r, s.log, http.StatusBadRequest, codeInvalidParameter,
			"day must be a weekday name, or weekday/weekend", "day")
		return
	}

	opt := plan.Options{MaxRounds: raptor.DefaultMaxRounds}
	if v := q.Get("k"); v != "" {
		k, err := strconv.Atoi(v)
		if err != nil || k < 1 || k > s.opt.MaxAccessStations {
			writeError(w, r, s.log, http.StatusBadRequest, codeInvalidParameter,
				fmt.Sprintf("k must be a whole number from 1 to %d", s.opt.MaxAccessStations), "k")
			return
		}
		opt.MaxAccessStations = k
	}
	if v := q.Get("max_walk"); v != "" {
		m, err := parseFinite(v)
		if err != nil || m <= 0 || m > s.opt.MaxAccessMetres {
			writeError(w, r, s.log, http.StatusBadRequest, codeInvalidParameter,
				fmt.Sprintf("max_walk must be metres between 1 and %.0f", s.opt.MaxAccessMetres), "max_walk")
			return
		}
		opt.MaxAccessMetres = m
	}
	// The walking budget, in metres for consistency with max_walk, converted
	// to seconds because that is what a footpath actually stores. 0 turns the
	// budget off and returns every journey the search found, long walks
	// included -- the search is correct either way, this only decides what we
	// are willing to recommend.
	if v := q.Get("max_transfer_walk"); v != "" {
		m, err := parseFinite(v)
		if err != nil || m < 0 || m > maxTransferWalkCeilingMetres {
			writeError(w, r, s.log, http.StatusBadRequest, codeInvalidParameter,
				fmt.Sprintf("max_transfer_walk must be metres between 0 and %.0f",
					maxTransferWalkCeilingMetres), "max_transfer_walk")
			return
		}
		if m == 0 {
			opt.MaxTransferWalkSeconds = -1 // disabled
		} else {
			opt.MaxTransferWalkSeconds = walk.Seconds(m)
		}
	}

	journeys, stats, err := s.planner.Plan(r.Context(), from.endpoint, to.endpoint, depart, day, opt)
	if err != nil {
		if errors.Is(err, r.Context().Err()) && r.Context().Err() != nil {
			writeError(w, r, s.log, http.StatusGatewayTimeout, codeTimeout,
				"the search did not finish in time", "")
			return
		}
		// The planner's refusals are about coverage: a point too far from the
		// street network, or a feed and walk graph that disagree.
		writeError(w, r, s.log, http.StatusUnprocessableEntity, codeOutsideCoverage, err.Error(), "")
		return
	}

	resp := routeResponse{
		Query: queryEcho{
			From:   placeDTO{StopID: from.stopID, Name: from.name, Lat: from.point.Lat, Lon: from.point.Lon},
			To:     placeDTO{StopID: to.stopID, Name: to.name, Lat: to.point.Lat, Lon: to.point.Lon},
			Depart: depart.String(),
			Day:    day.String(),
		},
		Journeys: s.journeyDTOs(journeys, from, to),
		Stats: statsDTO{
			AccessCandidates: stats.AccessCandidates,
			EgressCandidates: stats.EgressCandidates,
			WalkSearches:     stats.AccessSearches,
			WalkNodesSettled: stats.WalkNodesSettled,
			RaptorRounds:     stats.Raptor.Rounds,
			RoutesScanned:    stats.Raptor.RoutesScanned,
		},
	}
	resp.Count = len(resp.Journeys)
	if resp.Count == 0 {
		// An answerable query with no answer is a 200, not an error: nothing
		// was wrong with the request.
		resp.Note = "no journey found; try a later departure, a different day, or a larger max_walk"
		resp.Journeys = []journeyDTO{}
	} else if stats.WalkBudgetRelaxed {
		// Say so rather than quietly hand back a 45-minute walk: every journey
		// found needs a longer walking transfer than the budget allows, and
		// returning nothing for a destination that IS reachable would be worse.
		resp.Note = "every journey found needs a walking transfer longer than " +
			"max_transfer_walk; returning them anyway because the destination " +
			"is otherwise unreachable"
	}
	writeJSON(w, s.log, http.StatusOK, resp)
}

func (s *Server) rejectEndpoint(w http.ResponseWriter, r *http.Request, field string, err error) {
	switch {
	case errors.Is(err, errMissing):
		writeError(w, r, s.log, http.StatusBadRequest, codeMissingParameter,
			field+" is required, as lat,lng or a stop id", field)
	case errors.Is(err, errUnknownStop):
		writeError(w, r, s.log, http.StatusNotFound, codeUnknownStop, err.Error(), field)
	default:
		writeError(w, r, s.log, http.StatusBadRequest, codeInvalidParameter, err.Error(), field)
	}
}

var (
	errMissing     = errors.New("missing")
	errUnknownStop = errors.New("unknown stop")
)

// resolveEndpoint accepts "lat,lng" or a stop id.
//
// Accepting both is deliberate: the front end sends coordinates, but a human
// testing by hand, and every example in the docs, wants to say ANDHERI.
// parseFinite reads a float query parameter and rejects anything that is not a
// finite number.
//
// WHY THIS EXISTS, rather than strconv.ParseFloat at each site: ParseFloat
// accepts "NaN", and a range check of the shape `v < lo || v > hi` does NOT
// reject it -- every comparison with NaN is false, so NaN walks through a
// bounds check that looks airtight. All three float parameters this handler
// takes were written that way.
//
// Infinity was caught, but only by luck: `+Inf > hi` happens to be true. That
// is an accident of the bound's direction, not a check, and it stops being
// true the moment somebody writes a bound the other way round.
//
// What it cost before this existed:
//
//	?max_walk=NaN          -> 200, zero journeys, access_candidates: 0
//	?from=NaN,NaN          -> 422 "more than 500 m from any walkable street"
//
// The first is the worse one. Every `distance <= maxWalk` comparison was
// false, so the search quietly behaved as though walking were forbidden and
// the caller was told "no journey found" when the truth was "that is not a
// number". A wrong answer delivered confidently, which is the failure this
// project treats as most serious.
//
// Note it is the SAME bug as the one that let a GTFS clock parse onto the
// Invalid sentinel: a bounds check that does not reject the values its type
// allows but its domain does not.
func parseFinite(raw string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(raw), 64)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0, fmt.Errorf("%q is not a finite number", raw)
	}
	return v, nil
}

func (s *Server) resolveEndpoint(raw string) (endpoint, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return endpoint{}, errMissing
	}
	if strings.Contains(raw, ",") {
		parts := strings.SplitN(raw, ",", 2)
		lat, errLat := parseFinite(parts[0])
		lon, errLon := parseFinite(parts[1])
		if errLat != nil || errLon != nil {
			return endpoint{}, fmt.Errorf("%q is not lat,lng", raw)
		}
		if lat < -90 || lat > 90 || lon < -180 || lon > 180 {
			return endpoint{}, fmt.Errorf("%.5f,%.5f is not a valid coordinate", lat, lon)
		}
		pt := plan.Point{Lat: lat, Lon: lon}
		return endpoint{endpoint: plan.AtPoint(pt), point: pt}, nil
	}

	feed := s.planner.Feed()
	id := strings.ToUpper(raw)
	p, ok := feed.StopByID(id)
	if !ok {
		return endpoint{}, fmt.Errorf("%w: %q is not a stop id; see /stops", errUnknownStop, raw)
	}
	pt := plan.Point{Lat: feed.StopLat[p], Lon: feed.StopLon[p]}
	return endpoint{
		endpoint: plan.AtStop(p, pt),
		point:    pt,
		stopID:   feed.StopIDs[p],
		name:     feed.StopNames[p],
	}, nil
}

// parseDeparture accepts HH:MM, HH:MM:SS, "now", or nothing (meaning now).
func parseDeparture(raw string) (gtfs.Seconds, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" || strings.EqualFold(raw, "now") {
		n := time.Now().In(istZone)
		return gtfs.Seconds(n.Hour()*3600 + n.Minute()*60 + n.Second()), nil
	}
	switch strings.Count(raw, ":") {
	case 1:
		raw += ":00"
	case 2:
	default:
		return 0, fmt.Errorf("depart must be HH:MM or HH:MM:SS, got %q", raw)
	}
	secs, err := gtfs.ParseTime(raw)
	if err != nil {
		return 0, fmt.Errorf("depart must be HH:MM or HH:MM:SS, got %q", raw)
	}
	return secs, nil
}

func (s *Server) journeyDTOs(journeys []plan.Journey, from, to endpoint) []journeyDTO {
	feed := s.planner.Feed()
	stopPlace := func(p gtfs.StopIdx) placeDTO {
		return placeDTO{
			StopID: feed.StopIDs[p], Name: feed.StopNames[p],
			Lat: feed.StopLat[p], Lon: feed.StopLon[p],
		}
	}
	origin := placeDTO{StopID: from.stopID, Name: from.name, Lat: from.point.Lat, Lon: from.point.Lon}
	dest := placeDTO{StopID: to.stopID, Name: to.name, Lat: to.point.Lat, Lon: to.point.Lon}

	out := make([]journeyDTO, 0, len(journeys))
	for _, j := range journeys {
		dto := journeyDTO{
			Depart:      j.Departure.String(),
			Arrive:      j.Arrival.String(),
			Seconds:     int(j.Duration()),
			Transfers:   j.Transfers,
			Trips:       j.Trips,
			WalkSeconds: int(j.WalkSeconds),
		}

		if j.DirectWalk != nil {
			dto.Legs = append(dto.Legs, legDTO{
				Kind: "walk", From: origin, To: dest,
				Depart: j.Departure.String(), Arrive: j.Arrival.String(),
				Seconds: int(j.DirectWalk.Seconds), Metres: round1(j.DirectWalk.Metres),
			})
			out = append(out, dto)
			continue
		}

		at := j.Departure
		if j.Access != nil {
			dto.Legs = append(dto.Legs, legDTO{
				Kind: "walk", From: origin, To: stopPlace(j.Access.Stop),
				Depart: at.String(), Arrive: (at + j.Access.Seconds).String(),
				Seconds: int(j.Access.Seconds), Metres: round1(j.Access.Metres),
			})
		}
		if j.Transit != nil {
			for _, leg := range j.Transit.Legs {
				l := legDTO{
					From: stopPlace(leg.From), To: stopPlace(leg.To),
					Depart: leg.DepartAt.String(), Arrive: leg.ArriveAt.String(),
					Seconds: int(leg.ArriveAt - leg.DepartAt),
				}
				if leg.Kind == raptor.LegWalk {
					l.Kind = "walk"
				} else {
					t := feed.Trips[leg.Trip]
					l.Kind = "ride"
					l.TripID = t.GTFSTripID
					l.TrainNo = t.TrainNumber
					l.RouteID = feed.Routes[leg.Route].GTFSRouteID
					l.Line = lineOf(l.RouteID)
					l.Mode = t.Mode
					// "slow"/"fast" is a suburban distinction. Metro trips
					// carry the pipeline's default "slow", which would assert
					// something about the service that the source never says,
					// so the field is omitted rather than passed through.
					if t.Mode != "metro" {
						l.Class = t.ServiceClass
					}
					l.Headsign = t.Headsign
					l.AC = t.IsAC
					for _, p := range leg.Intermediate {
						l.Intermediate = append(l.Intermediate, feed.StopIDs[p])
					}
				}
				dto.Legs = append(dto.Legs, l)
			}
		}
		if j.Egress != nil {
			start := j.Arrival - j.Egress.Seconds
			dto.Legs = append(dto.Legs, legDTO{
				Kind: "walk", From: stopPlace(j.Egress.Stop), To: dest,
				Depart: start.String(), Arrive: j.Arrival.String(),
				Seconds: int(j.Egress.Seconds), Metres: round1(j.Egress.Metres),
			})
		}
		out = append(out, dto)
	}
	return out
}

// lineOf pulls the line code out of a route id such as "W-FAST".
func lineOf(routeID string) string {
	if i := strings.IndexByte(routeID, '-'); i > 0 {
		return routeID[:i]
	}
	return routeID
}

func round1(v float64) float64 {
	return float64(int64(v*10+0.5)) / 10
}
