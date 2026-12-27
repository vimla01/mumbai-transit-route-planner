// Package spatial answers "which of these points are nearest to here?".
//
// WHY A UNIFORM GRID RATHER THAN A K-D TREE
// Both are O(log n)-ish in practice and either would do. The grid wins on two
// counts for this data. First, the points are geographic and extremely
// non-uniform -- 123 stations strung along lines, or 100,000 walk nodes dense
// in the city and sparse beyond -- and a grid degrades gracefully by just
// having empty cells, whereas a k-d tree's balance work buys little. Second,
// the query that matters is "k nearest within a radius", which a grid answers
// by expanding rings of cells and stopping as soon as the next ring cannot
// contain anything closer. That termination proof is three lines; the k-d tree
// equivalent needs careful bound tracking.
//
// Distances are haversine metres throughout, so results are true nearest
// neighbours on the sphere, not nearest in degrees -- which would be wrong by
// about 6% in longitude at Mumbai's latitude.
package spatial

import (
	"math"
)

// EarthRadiusM is the mean Earth radius used by every distance in this
// project. Exported so other packages measure with the same sphere.
const EarthRadiusM = 6371000.0

// metresPerDegreeLat is constant enough over a city-sized area.
const metresPerDegreeLat = 111320.0

// HaversineM returns the great-circle distance between two lat/lon points.
func HaversineM(lat1, lon1, lat2, lon2 float64) float64 {
	p1 := lat1 * math.Pi / 180
	p2 := lat2 * math.Pi / 180
	dp := p2 - p1
	dl := (lon2 - lon1) * math.Pi / 180
	h := math.Sin(dp/2)*math.Sin(dp/2) +
		math.Cos(p1)*math.Cos(p2)*math.Sin(dl/2)*math.Sin(dl/2)
	return 2 * EarthRadiusM * math.Asin(math.Sqrt(h))
}

// Neighbour is one result of a nearest-neighbour query.
type Neighbour struct {
	Index     int32 // index into the points the grid was built from
	DistanceM float64
}

// Grid indexes points by latitude/longitude cell.
type Grid struct {
	lat, lon []float64

	cellM          float64
	minLat, minLon float64
	dLat, dLon     float64 // cell size in degrees
	rows, cols     int
	cellStart      []int32 // prefix offsets into order, length rows*cols+1
	order          []int32 // point indexes grouped by cell

	// Earth-centred Cartesian coordinates, one per point, projected once at
	// build time. A query scans every point in the cells it visits -- several
	// hundred for the walk graph -- and a haversine each was 9.3% of server
	// CPU under load. Comparing squared chords instead needs no trigonometry
	// at all, and ranks identically because the chord grows monotonically with
	// the arc. Exact haversine is still computed, but only for the handful of
	// points actually returned. See Nearest.
	//
	// walk.Graph keeps its own copy of the same projection for the A*
	// heuristic. That is ~1.5 MB duplicated, which is deliberate: sharing one
	// array would couple two packages through a representation neither owns,
	// to save less memory than the graph's edge arrays use.
	px, py, pz []float64
}

// New builds an index over the given points. cellM is the cell edge length in
// metres; around 500 m keeps a handful of points per cell for both the station
// set and the walk graph.
func New(lat, lon []float64, cellM float64) *Grid {
	g := &Grid{lat: lat, lon: lon, cellM: cellM}
	if len(lat) == 0 {
		g.rows, g.cols = 1, 1
		g.cellStart = []int32{0, 0}
		return g
	}
	g.project()
	minLat, maxLat := lat[0], lat[0]
	minLon, maxLon := lon[0], lon[0]
	for i := range lat {
		minLat = math.Min(minLat, lat[i])
		maxLat = math.Max(maxLat, lat[i])
		minLon = math.Min(minLon, lon[i])
		maxLon = math.Max(maxLon, lon[i])
	}
	midLat := (minLat + maxLat) / 2
	g.dLat = cellM / metresPerDegreeLat
	// A degree of longitude shortens with latitude, so the cell's longitude
	// span must widen to stay square in metres.
	g.dLon = cellM / (metresPerDegreeLat * math.Max(math.Cos(midLat*math.Pi/180), 0.01))
	g.minLat, g.minLon = minLat, minLon
	g.rows = int((maxLat-minLat)/g.dLat) + 1
	g.cols = int((maxLon-minLon)/g.dLon) + 1

	counts := make([]int32, g.rows*g.cols+1)
	cellOf := make([]int32, len(lat))
	for i := range lat {
		c := g.cell(lat[i], lon[i])
		cellOf[i] = c
		counts[c]++
	}
	g.cellStart = make([]int32, g.rows*g.cols+1)
	var total int32
	for c := 0; c < g.rows*g.cols; c++ {
		g.cellStart[c] = total
		total += counts[c]
	}
	g.cellStart[g.rows*g.cols] = total
	g.order = make([]int32, total)
	fill := make([]int32, g.rows*g.cols)
	for i := range lat {
		c := cellOf[i]
		g.order[g.cellStart[c]+fill[c]] = int32(i)
		fill[c]++
	}
	return g
}

// Len returns the number of indexed points.
func (g *Grid) Len() int { return len(g.lat) }

func (g *Grid) rowCol(lat, lon float64) (int, int) {
	r := int((lat - g.minLat) / g.dLat)
	c := int((lon - g.minLon) / g.dLon)
	return clamp(r, 0, g.rows-1), clamp(c, 0, g.cols-1)
}

func (g *Grid) cell(lat, lon float64) int32 {
	r, c := g.rowCol(lat, lon)
	return int32(r*g.cols + c)
}

// project places every indexed point on the sphere in Cartesian coordinates,
// once, so that queries can compare chords instead of calling haversine.
func (g *Grid) project() {
	n := len(g.lat)
	g.px = make([]float64, n)
	g.py = make([]float64, n)
	g.pz = make([]float64, n)
	for i := 0; i < n; i++ {
		x, y, z := toCartesian(g.lat[i], g.lon[i])
		g.px[i], g.py[i], g.pz[i] = x, y, z
	}
}

func toCartesian(lat, lon float64) (x, y, z float64) {
	phi := lat * math.Pi / 180
	lambda := lon * math.Pi / 180
	cosPhi := math.Cos(phi)
	return EarthRadiusM * cosPhi * math.Cos(lambda),
		EarthRadiusM * cosPhi * math.Sin(lambda),
		EarthRadiusM * math.Sin(phi)
}

// chordOf converts a great-circle distance to the chord that subtends it.
// Used to carry the ring lower bound into the space the scan compares in.
func chordOf(arcM float64) float64 {
	return 2 * EarthRadiusM * math.Sin(arcM/(2*EarthRadiusM))
}

// candidate is a point under consideration, ranked by squared chord so the
// scan needs neither a square root nor any trigonometry.
type candidate struct {
	index   int32
	chordSq float64
}

// topK keeps the k smallest candidates in ascending order.
//
// The previous version called sort.Slice after every ring, which both
// allocated (sort.Slice boxes the less function) and re-sorted work already
// done. k here is 1 to 8, so an insertion into a sorted array is cheaper than
// any real sort and needs no allocation at all.
// buf is sized to k up front and n counts how many slots are filled, rather
// than growing with append. append would let the backing array change, which
// the escape analyser treats as the array leaking -- and that pushed
// NearestOne's stack buffer onto the heap, costing the allocation this whole
// path exists to avoid.
type topK struct {
	buf []candidate
	n   int
	k   int
}

func (t *topK) offer(index int32, chordSq float64) {
	// Full and worse than everything kept: nothing to do. This is the common
	// case once the first cell has been scanned.
	if t.n == t.k && chordSq >= t.buf[t.n-1].chordSq {
		return
	}
	if t.n < t.k {
		t.n++
	}
	i := t.n - 1
	for i > 0 {
		prev := t.buf[i-1]
		// Ties break on index, preserving the old behaviour exactly so that
		// equidistant points still come back in a deterministic order.
		if prev.chordSq < chordSq || (prev.chordSq == chordSq && prev.index < index) {
			break
		}
		t.buf[i] = prev
		i--
	}
	t.buf[i] = candidate{index: index, chordSq: chordSq}
}

func (t *topK) worst() float64 {
	return t.buf[t.n-1].chordSq
}

// kept returns the filled prefix, closest first.
func (t *topK) kept() []candidate {
	return t.buf[:t.n]
}

// Nearest returns up to k points within maxDistM of the query, closest first.
//
// It expands square rings of cells around the query cell. A ring at distance
// `ring` is at least (ring-1)*cellM metres away, so once that lower bound
// exceeds both maxDistM and the k-th best distance found so far, no later ring
// can contain a closer point and the search stops. That is what keeps this
// exact rather than approximate.
//
// The scan ranks by squared chord rather than great-circle distance. The two
// order points identically, because the chord grows monotonically with the
// arc, so the SELECTION is unchanged -- but the scan touches several hundred
// points per query and this way none of them costs a sine. Exact haversine is
// computed only for the points actually returned, and the maxDistM test is
// applied to that exact value, so the RESULT is unchanged too.
func (g *Grid) Nearest(lat, lon float64, k int, maxDistM float64) []Neighbour {
	t := topK{k: k}
	g.search(lat, lon, maxDistM, &t)
	if t.n == 0 {
		return nil
	}
	out := make([]Neighbour, 0, t.n)
	for _, c := range t.kept() {
		if d := HaversineM(lat, lon, g.lat[c.index], g.lon[c.index]); d <= maxDistM {
			out = append(out, Neighbour{Index: c.index, DistanceM: d})
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

// NearestOne returns the single closest point, and false when none is within
// maxDistM.
//
// It does not go through Nearest because this is the hot path -- every
// door-to-door request snaps at least two coordinates -- and a dedicated
// k=1 path keeps the whole query free of heap allocation.
func (g *Grid) NearestOne(lat, lon, maxDistM float64) (Neighbour, bool) {
	// The backing array stays on the stack: search fills a topK the caller
	// owns rather than returning one, so nothing here escapes.
	var one [1]candidate
	t := topK{buf: one[:], k: 1}
	g.search(lat, lon, maxDistM, &t)
	if t.n == 0 {
		return Neighbour{}, false
	}
	c := t.buf[0]
	d := HaversineM(lat, lon, g.lat[c.index], g.lon[c.index])
	if d > maxDistM {
		return Neighbour{}, false
	}
	return Neighbour{Index: c.index, DistanceM: d}, true
}

// search runs the ring expansion, filling t with the k best candidates by
// chord.
//
// It writes through a pointer rather than returning a topK so that a caller
// can hand it stack-allocated backing storage: returning the struct by value
// would make that array escape to the heap, which is the whole point of
// NearestOne having its own path.
func (g *Grid) search(lat, lon float64, maxDistM float64, t *topK) {
	k := t.k
	if k <= 0 || g.Len() == 0 {
		return
	}
	if t.buf == nil {
		t.buf = make([]candidate, k)
	}

	qx, qy, qz := toCartesian(lat, lon)
	// Pre-filter in chord space. The slack keeps the comparison from dropping
	// a point that haversine would have accepted: the exact test still runs
	// on the survivors, so slack can only admit extra candidates, never lose
	// a real one.
	limit := chordOf(maxDistM) * (1 + 1e-9)
	limitSq := limit * limit

	r0, c0 := g.rowCol(lat, lon)
	maxRing := g.rows
	if g.cols > maxRing {
		maxRing = g.cols
	}

	for ring := 0; ring <= maxRing; ring++ {
		if ring > 1 {
			lower := float64(ring-1) * g.cellM
			if lower > maxDistM {
				break
			}
			if t.n >= k {
				lowerChord := chordOf(lower)
				if lowerChord*lowerChord > t.worst() {
					break
				}
			}
		}
		g.scanRing(r0, c0, ring, qx, qy, qz, limitSq, t)
	}
}

// scanRing visits the cells exactly `ring` steps from (r0,c0), clipped to the
// grid. Ring 0 is the centre cell itself.
//
// The cells are walked directly rather than collected into a slice first,
// which is what the earlier version did -- that slice was one heap allocation
// per ring per query, and rings are the one thing a query always has several
// of.
func (g *Grid) scanRing(r0, c0, ring int, qx, qy, qz, limitSq float64, t *topK) {
	if ring == 0 {
		g.scanCell(r0, c0, qx, qy, qz, limitSq, t)
		return
	}
	for c := c0 - ring; c <= c0+ring; c++ {
		g.scanCell(r0-ring, c, qx, qy, qz, limitSq, t)
		g.scanCell(r0+ring, c, qx, qy, qz, limitSq, t)
	}
	for r := r0 - ring + 1; r <= r0+ring-1; r++ {
		g.scanCell(r, c0-ring, qx, qy, qz, limitSq, t)
		g.scanCell(r, c0+ring, qx, qy, qz, limitSq, t)
	}
}

func (g *Grid) scanCell(r, c int, qx, qy, qz, limitSq float64, t *topK) {
	if r < 0 || r >= g.rows || c < 0 || c >= g.cols {
		return
	}
	rc := r*g.cols + c
	for _, idx := range g.order[g.cellStart[rc]:g.cellStart[rc+1]] {
		dx := g.px[idx] - qx
		dy := g.py[idx] - qy
		dz := g.pz[idx] - qz
		d2 := dx*dx + dy*dy + dz*dz
		if d2 <= limitSq {
			t.offer(idx, d2)
		}
	}
}

func clamp(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}
