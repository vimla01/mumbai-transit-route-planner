package feedtest

import (
	"fmt"
	"math"
	"math/rand"
	"sort"
	"testing"

	"lokal/internal/gtfs"
)

// ---- a network large enough to be worth searching ----
//
// WHY THIS EXISTS
// The hand-built feeds elsewhere in this package have six stops, because a
// test you can check on paper is the point of them. The correctness oracle
// wants the opposite: a network big enough that a thousand random queries
// exercise branching, interchange, overtaking and footpath relaxation rather
// than the same two journeys over and over.
//
// Until now the oracle got that from the real feed. That makes it invisible to
// CI, because data/ is gitignored for licensing reasons -- so on a clean
// checkout the most important test in the project skips, silently, and the
// build goes green anyway. A generated network is weaker evidence than the
// real one and is not a substitute for it, but "two independent algorithms
// agree on a thousand queries over a 60-stop network" is a real claim, and it
// is one CI can check on every push.
//
// WHAT IT DELIBERATELY DOES NOT DO
// It does not try to look like Mumbai. Nothing here is a timetable, and no
// number in it should ever be quoted as one. It is shaped only to be hard for
// a router: lines that share interchanges, express patterns that overtake the
// stopping ones, and walkable gaps between nearby stops.

// SyntheticOptions shapes a generated network. The zero value is usable and
// gives the defaults described on each field.
type SyntheticOptions struct {
	// Seed fixes the layout. The same seed gives the same network on every
	// machine, so a failure is reproducible. Default 1.
	Seed int64
	// Stops is the total number of stops. Default 60.
	Stops int
	// Lines is how many corridors run through them. Default 6.
	Lines int
	// Hubs is how many stops are shared interchanges. Every line calls at two
	// of them, which is what connects the network. Default 6.
	Hubs int
	// HeadwayMinutes is the gap between successive departures on a pattern.
	// Default 12.
	HeadwayMinutes int
	// FirstHour and LastHour bound the service day. Default 5 and 23.
	FirstHour, LastHour int
}

func (o *SyntheticOptions) withDefaults() {
	if o.Seed == 0 {
		o.Seed = 1
	}
	if o.Stops == 0 {
		o.Stops = 60
	}
	if o.Lines == 0 {
		o.Lines = 6
	}
	if o.Hubs == 0 {
		o.Hubs = 6
	}
	if o.HeadwayMinutes == 0 {
		o.HeadwayMinutes = 12
	}
	if o.FirstHour == 0 {
		o.FirstHour = 5
	}
	if o.LastHour == 0 {
		o.LastHour = 23
	}
}

// Bounds of the generated area. Roughly the size of the Mumbai suburban
// network so that distances, and therefore run times, are plausible -- but the
// positions inside it are random, not real.
const (
	synMinLat, synMaxLat = 18.90, 19.30
	synMinLon, synMaxLon = 72.78, 73.02
	// synFootpathM is how far apart two stops may be and still be joined by a
	// walking transfer.
	synFootpathM = 1200.0
	// synWalkSpeedMS is the walking speed footpath times are derived from.
	synWalkSpeedMS = 1.2
	// Stopping and express services run at different speeds, in metres per
	// second. 35 km/h and 55 km/h.
	synSlowSpeedMS = 9.7
	synFastSpeedMS = 15.3
	// synDwellSec is added at every intermediate call.
	synDwellSec = 30
)

// Synthetic builds a generated network as a Builder, ready to Write or Load.
//
// The result is deterministic in opt.Seed.
func Synthetic(opt SyntheticOptions) *Builder {
	opt.withDefaults()
	rng := rand.New(rand.NewSource(opt.Seed))
	b := New()

	// Place the stops. Hubs come first so their ids are stable.
	type pt struct {
		id       string
		lat, lon float64
	}
	pts := make([]pt, opt.Stops)
	for i := range pts {
		pts[i] = pt{
			id:  fmt.Sprintf("S%03d", i),
			lat: synMinLat + rng.Float64()*(synMaxLat-synMinLat),
			lon: synMinLon + rng.Float64()*(synMaxLon-synMinLon),
		}
		b.Stop(pts[i].id, pts[i].lat, pts[i].lon)
	}

	// Walking transfers between stops that happen to land near each other.
	// These are what make the oracle check footpath relaxation, which is the
	// part of RAPTOR most easily got wrong.
	for i := 0; i < len(pts); i++ {
		for j := i + 1; j < len(pts); j++ {
			m := haversine(pts[i].lat, pts[i].lon, pts[j].lat, pts[j].lon)
			if m > synFootpathM {
				continue
			}
			secs := int(m/synWalkSpeedMS) + 1
			b.Footpath(pts[i].id, pts[j].id, secs)
			b.Footpath(pts[j].id, pts[i].id, secs)
		}
	}

	// Deal the non-hub stops round-robin so every stop is on at least one
	// line. A stop no line calls at would make its queries unreachable and
	// weaken the oracle without telling anyone.
	hubs := opt.Hubs
	if hubs > opt.Stops {
		hubs = opt.Stops
	}
	lineStops := make([][]int, opt.Lines)
	rest := rng.Perm(opt.Stops - hubs)
	for n, k := range rest {
		li := n % opt.Lines
		lineStops[li] = append(lineStops[li], hubs+k)
	}

	for li := 0; li < opt.Lines; li++ {
		// Two hubs per line, which is what ties the lines into one network.
		for _, h := range rng.Perm(hubs)[:min(2, hubs)] {
			lineStops[li] = append(lineStops[li], h)
		}
		// Order the calls along a corridor. Without this a "line" would
		// zig-zag across the map and its run times would be nonsense.
		axis := rng.Float64() * 2 * math.Pi
		proj := func(i int) float64 {
			return pts[i].lat*math.Cos(axis) + pts[i].lon*math.Sin(axis)
		}
		ids := lineStops[li]
		sort.Slice(ids, func(a, c int) bool { return proj(ids[a]) < proj(ids[c]) })

		route := fmt.Sprintf("L%d", li)
		// The stopping pattern calls everywhere; the express pattern calls at
		// every other stop and runs faster. They are different stop sequences,
		// so the loader groups them into different RAPTOR routes -- which is
		// exactly the case where an express overtaking a stopper is legal and
		// must still produce the right answer.
		stopping := ids
		express := make([]int, 0, len(ids)/2+2)
		for n, id := range ids {
			if n == 0 || n == len(ids)-1 || n%2 == 0 {
				express = append(express, id)
			}
		}

		addPattern := func(tag string, seq []int, speed float64, class string) {
			if len(seq) < 2 {
				return
			}
			// Run times are computed once and reused by every departure on
			// the pattern. WHY: RAPTOR assumes trips within one route do not
			// overtake each other. Giving every trip on a pattern the same
			// run times and spacing them by a fixed headway guarantees that,
			// so a failure means a router bug and never a bad fixture.
			offsets := make([]int, len(seq))
			for n := 1; n < len(seq); n++ {
				a, c := pts[seq[n-1]], pts[seq[n]]
				run := int(haversine(a.lat, a.lon, c.lat, c.lon)/speed) + 1
				offsets[n] = offsets[n-1] + run + synDwellSec
			}
			headway := opt.HeadwayMinutes * 60
			for t := opt.FirstHour * 3600; t <= opt.LastHour*3600; t += headway {
				tripID := fmt.Sprintf("%s-%s-%05d", route, tag, t)
				calls := make([]Call, len(seq))
				for n, id := range seq {
					calls[n] = Call{Stop: pts[id].id, Time: hhmmss(t + offsets[n])}
				}
				b.TripClass(route, "WD", tripID, class, calls...)
				// And the reverse direction, which is a separate pattern.
				rev := make([]Call, len(seq))
				for n := range seq {
					rev[n] = Call{
						Stop: pts[seq[len(seq)-1-n]].id,
						Time: hhmmss(t + offsets[n]),
					}
				}
				b.TripClass(route, "WD", tripID+"-R", class, rev...)
			}
		}
		addPattern("S", stopping, synSlowSpeedMS, "slow")
		addPattern("X", express, synFastSpeedMS, "fast")
	}
	return b
}

// TripClass is Trip with an explicit lokal_service_class, so a generated feed
// can carry the fast/slow distinction the real one has.
func (b *Builder) TripClass(routeID, serviceID, tripID, class string, calls ...Call) *Builder {
	b.routes[routeID] = true
	b.trips = append(b.trips, fmt.Sprintf("%s,%s,%s,%s,%s",
		routeID, serviceID, tripID, lastStop(calls), class))
	for i, c := range calls {
		t := normaliseClock(c.Time)
		b.stopTimes = append(b.stopTimes, fmt.Sprintf("%s,%s,%s,%s,%d", tripID, t, t, c.Stop, i+1))
	}
	return b
}

// LoadSynthetic generates a network and loads it, failing the test on error.
func LoadSynthetic(t *testing.T, opt SyntheticOptions) *gtfs.Feed {
	t.Helper()
	f, _, err := gtfs.Load(Synthetic(opt).Write(t), nil)
	if err != nil {
		t.Fatalf("loading the generated network: %v", err)
	}
	return f
}

func hhmmss(s int) string {
	return fmt.Sprintf("%02d:%02d:%02d", s/3600, (s/60)%60, s%60)
}
