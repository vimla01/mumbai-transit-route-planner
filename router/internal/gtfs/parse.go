package gtfs

import (
	"fmt"
	"math"
	"strconv"
	"strings"
)

// ParseFinite reads a float out of a feed file and rejects anything that is
// not a finite number.
//
// WHY THIS EXISTS: strconv.ParseFloat accepts "NaN", and a validity check of
// the shape `v < lo || v > hi` does NOT reject it, because every ordered
// comparison with NaN is false. Every float this package and the walk package
// read was checked that way, or not checked at all.
//
// The walking network showed what that costs. walk_edges.txt had exactly one
// guard on edge length, `if m < 0`, and a single NaN slipped past it AND past
// checkEdgeLengths, whose whole purpose is to catch a bad export -- because
// `NaN < greatCircle` is also false. The engine then started normally,
// reported "status":"ok" on /health, and answered a door-to-door query with
// 200 and an empty journey list: NaN poisoned the distances, so no node ever
// compared as nearer and access_candidates came back 0.
//
// A malformed number in a generated data file silently removing the ability
// to route, while health says ok, is the opposite of the "missing data must
// fail loudly" rule this project is built on. So the rejection lives at the
// boundary where text becomes a float, where it cannot be forgotten.
//
// The API package has its own copy of this idea, for query parameters. The
// duplication is deliberate: that one reports a 400 to a caller, this one
// refuses to load a file.
func ParseFinite(s string) (float64, error) {
	v, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
	if err != nil {
		return 0, err
	}
	if math.IsNaN(v) {
		return 0, fmt.Errorf("%q is not a number", s)
	}
	if math.IsInf(v, 0) {
		return 0, fmt.Errorf("%q is infinite", s)
	}
	return v, nil
}

// ParseCoord reads a latitude or longitude, bounded by limit (90 or 180).
//
// The bound is as much use as the finiteness check: a stop at latitude 500
// parses, places itself nowhere real, and then quietly fails to be near
// anything. Because ParseFinite has already excluded NaN, the comparison
// below does what it appears to do.
func ParseCoord(s string, limit float64) (float64, error) {
	v, err := ParseFinite(s)
	if err != nil {
		return 0, err
	}
	if v < -limit || v > limit {
		return 0, fmt.Errorf("%q is outside -%.0f..%.0f", s, limit, limit)
	}
	return v, nil
}
