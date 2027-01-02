package api

import (
	"fmt"
	"net/url"
	"regexp"
	"sort"
	"strings"
)

// Keeping location data out of the logs.
//
// WHY THIS FILE EXISTS
// This API answers "how do I get from here to there". A door-to-door query
// carries the caller's position as `from=19.01234,72.84567`: five decimal
// places, which is about a metre. Written to a log with a timestamp, a
// sequence of those is a record of where somebody was and where they went.
// Nothing about routing needs that precision afterwards, so it is not kept.
//
// Two paths leaked it. The request logger wrote `r.URL.RawQuery` verbatim, and
// writeError logged the rejection message -- which embeds the coordinate the
// caller sent -- at WARN, the DEFAULT level. The second was the worse of the
// two: it needed no -v, and it fired exactly when someone had fumbled their
// own location.

// coarsePlaces is how many decimal places of a coordinate reach a log line.
// Two is roughly 1.1 km of latitude: enough to see that queries from one part
// of the city are failing, not enough to say which building they began in.
// The response to the CALLER keeps full precision -- they sent it, and echoing
// it back is how they spot a typo.
const coarsePlaces = 2

// maxLoggedValue bounds one logged value. `from` and `to` are free-form text
// from the caller, and an unbounded value is a way to flood the log or bury a
// line in noise.
const maxLoggedValue = 48

// loggableParams are safe to log verbatim: every one is a small scalar drawn
// from a fixed set or a bounded range, and none of them says where anyone is.
var loggableParams = map[string]bool{
	"depart":            true,
	"day":               true,
	"k":                 true,
	"max_walk":          true,
	"max_transfer_walk": true,
}

// locationParams may carry a position, so their values are coarsened.
var locationParams = map[string]bool{"from": true, "to": true}

// redactQuery renders a query string for a log line.
//
// It is an ALLOWLIST, which is the whole design. A denylist leaks the next
// parameter somebody adds, on the day they add it, because the leak is the
// default and remembering to list it is the exception. Here an unrecognised
// parameter is logged by name only until someone decides its value is safe.
func redactQuery(raw string) string {
	if raw == "" {
		return ""
	}
	values, err := url.ParseQuery(raw)
	if err != nil {
		// Never fall back to the raw string. A query that would not parse is
		// precisely the one that might carry something unexpected.
		return "(unparseable)"
	}
	keys := make([]string, 0, len(values))
	for k := range values {
		keys = append(keys, k)
	}
	// Map iteration order is random, and a log line that reorders itself
	// between requests cannot be diffed or grepped reliably.
	sort.Strings(keys)

	var b strings.Builder
	for _, k := range keys {
		for _, v := range values[k] {
			if b.Len() > 0 {
				b.WriteByte('&')
			}
			b.WriteString(clampValue(k))
			b.WriteByte('=')
			b.WriteString(redactValue(k, v))
		}
	}
	return b.String()
}

func redactValue(key, value string) string {
	switch {
	case locationParams[key]:
		if coarse, ok := coarsenPair(value); ok {
			return coarse
		}
		// NOT a clean coordinate -- but "not parseable" is a long way from
		// "not a location". `19.01234,72.84567x` is one stray keystroke from
		// a position to the metre, and an earlier version of this function
		// logged it verbatim on the reasoning that anything which failed to
		// parse must be a stop id. The end-to-end test in privacy_test.go
		// caught that, which is the entire reason it tests the typo case.
		//
		// So: rewrite any coordinate pair hiding inside the value, then
		// refuse the whole value if precise decimals survive that.
		cleaned := coarsenCoords(value)
		if precisePlaces.MatchString(cleaned) {
			return "(redacted)"
		}
		// Nothing location-shaped left, so it is a stop id: a named public
		// place, and the thing you need to reproduce a routing bug.
		return clampValue(cleaned)
	case loggableParams[key]:
		return clampValue(value)
	default:
		return "(redacted)"
	}
}

func clampValue(v string) string {
	if len(v) <= maxLoggedValue {
		return v
	}
	return v[:maxLoggedValue] + "..."
}

// coordPair matches a "lat,lon" pair of decimals anywhere in a string.
var coordPair = regexp.MustCompile(`(-?\d+\.\d+)\s*,\s*(-?\d+\.\d+)`)

// precisePlaces matches a number carrying more decimal places than coarsening
// leaves behind. A lone 19.01234 is half a position, which is still more than
// a log needs, so a location parameter holding one is dropped entirely rather
// than guessed at.
var precisePlaces = regexp.MustCompile(`\d+\.\d{3,}`)

// coarsenPair reduces a bare "lat,lon" value to coarsePlaces.
func coarsenPair(value string) (string, bool) {
	v := strings.TrimSpace(value)
	lat, lon, ok := splitPair(v)
	if !ok {
		return "", false
	}
	return formatCoarse(lat, lon), true
}

func splitPair(v string) (float64, float64, bool) {
	a, b, found := strings.Cut(v, ",")
	if !found {
		return 0, 0, false
	}
	// parseFinite, not strconv.ParseFloat: "NaN,NaN" is not a coordinate
	// pair, and formatting it to two decimal places would put a confident
	// "NaN,NaN" in the log as though it were a coarsened position. Refusing
	// it here sends the value down redactValue's fallback path instead.
	lat, errLat := parseFinite(a)
	lon, errLon := parseFinite(b)
	if errLat != nil || errLon != nil {
		return 0, 0, false
	}
	return lat, lon, true
}

func formatCoarse(lat, lon float64) string {
	return fmt.Sprintf("%.*f,%.*f", coarsePlaces, lat, coarsePlaces, lon)
}

// coarsenCoords reduces every coordinate pair inside a free-form string.
//
// The rejection messages are built by this package but EMBED what the caller
// sent, so "19.01234,72.84567 is not lat,lng" would otherwise put a precise
// position in the log. The message returned to the caller is untouched: this
// runs only on the copy that is logged.
func coarsenCoords(msg string) string {
	return coordPair.ReplaceAllStringFunc(msg, func(m string) string {
		lat, lon, ok := splitPair(m)
		if !ok {
			return m
		}
		return formatCoarse(lat, lon)
	})
}
