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
	"sort"
)

const earthRadiusM = 6371000.0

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
	return 2 * earthRadiusM * math.Asin(math.Sqrt(h))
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

// Nearest returns up to k points within maxDistM of the query, closest first.
//
// It expands square rings of cells around the query cell. A ring at distance
// `ring` is at least (ring-1)*cellM metres away, so once that lower bound
// exceeds both maxDistM and the k-th best distance found so far, no later ring
// can contain a closer point and the search stops. That is what keeps this
// exact rather than approximate.
func (g *Grid) Nearest(lat, lon float64, k int, maxDistM float64) []Neighbour {
	if k <= 0 || g.Len() == 0 {
		return nil
	}
	r0, c0 := g.rowCol(lat, lon)
	found := make([]Neighbour, 0, k+8)
	maxRing := g.rows
	if g.cols > maxRing {
		maxRing = g.cols
	}

	for ring := 0; ring <= maxRing; ring++ {
		// Lower bound on the distance to anything in this ring.
		if ring > 1 {
			lower := float64(ring-1) * g.cellM
			if lower > maxDistM {
				break
			}
			if len(found) >= k && lower > found[k-1].DistanceM {
				break
			}
		}
		for _, rc := range ringCells(r0, c0, ring, g.rows, g.cols) {
			start, end := g.cellStart[rc], g.cellStart[rc+1]
			for _, idx := range g.order[start:end] {
				d := HaversineM(lat, lon, g.lat[idx], g.lon[idx])
				if d <= maxDistM {
					found = append(found, Neighbour{Index: idx, DistanceM: d})
				}
			}
		}
		if len(found) > 1 {
			sort.Slice(found, func(a, b int) bool {
				if found[a].DistanceM != found[b].DistanceM {
					return found[a].DistanceM < found[b].DistanceM
				}
				return found[a].Index < found[b].Index
			})
		}
		if len(found) > k {
			found = found[:k]
		}
	}
	return found
}

// NearestOne returns the single closest point, and false when none is within
// maxDistM.
func (g *Grid) NearestOne(lat, lon, maxDistM float64) (Neighbour, bool) {
	got := g.Nearest(lat, lon, 1, maxDistM)
	if len(got) == 0 {
		return Neighbour{}, false
	}
	return got[0], true
}

// ringCells lists the cells exactly `ring` steps from (r0,c0), clipped to the
// grid. Ring 0 is the centre cell itself.
func ringCells(r0, c0, ring, rows, cols int) []int32 {
	if ring == 0 {
		return []int32{int32(r0*cols + c0)}
	}
	var out []int32
	add := func(r, c int) {
		if r >= 0 && r < rows && c >= 0 && c < cols {
			out = append(out, int32(r*cols+c))
		}
	}
	for c := c0 - ring; c <= c0+ring; c++ {
		add(r0-ring, c)
		add(r0+ring, c)
	}
	for r := r0 - ring + 1; r <= r0+ring-1; r++ {
		add(r, c0-ring)
		add(r, c0+ring)
	}
	return out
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
