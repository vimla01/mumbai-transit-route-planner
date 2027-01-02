// Package walk routes pedestrians over the OpenStreetMap walking network.
//
// The graph comes from the pipeline as two flat files, walk_nodes.txt and
// walk_edges.txt, and is held in compressed sparse row form: one array of
// edge targets, one of edge lengths, and an offset per node. Same reasoning as
// the GTFS loader -- a ~100,000 node graph of structs and pointers would be
// several times larger and scattered, where this is two contiguous arrays the
// search walks in order.
package walk

import (
	"bufio"
	"encoding/csv"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strconv"

	"lokal/internal/gtfs"
	"lokal/internal/spatial"
)

// WalkSpeedKMPH must match pipeline/build_footpaths.py's WALK_SPEED_KMPH.
//
// WHY THE DUPLICATION IS DELIBERATE: station-to-station footpaths are baked
// into transfers.txt by the pipeline, while street walking is computed here at
// query time. If the two speeds drifted apart, a 400 m station footpath and a
// 400 m street walk would take different times in the same journey. The
// constant is asserted against the feed's own footpaths in the tests.
const WalkSpeedKMPH = 4.5

// metresPerSecond is the walking pace used to convert distance to time.
const metresPerSecond = WalkSpeedKMPH * 1000 / 3600

// Seconds converts a walking distance to a duration, rounded up so a transfer
// is never understated.
func Seconds(metres float64) gtfs.Seconds {
	return gtfs.Seconds(math.Ceil(metres / metresPerSecond))
}

// NoNode marks an absent node.
const NoNode int32 = -1

// Graph is the pedestrian network.
type Graph struct {
	Lat []float64
	Lon []float64

	// Compressed sparse row adjacency: node n's edges are
	// EdgeTarget[EdgeStart[n]:EdgeStart[n+1]].
	EdgeTarget []int32
	EdgeMetres []float32
	EdgeStart  []int32

	// Earth-centred Cartesian coordinates, one per node, precomputed at load.
	// These exist purely so the A* heuristic costs no trigonometry; see
	// ChordM. 3 x 8 bytes x 62k nodes is about 1.5 MB, which buys back ~27%
	// of this server's CPU under load (docs/LOAD_TESTING.md).
	ecefX, ecefY, ecefZ []float64

	index *spatial.Grid
}

// NumNodes returns the node count.
func (g *Graph) NumNodes() int { return len(g.Lat) }

// NumEdges returns the directed edge count.
func (g *Graph) NumEdges() int { return len(g.EdgeTarget) }

// Load reads walk_nodes.txt and walk_edges.txt from dir.
func Load(dir string) (*Graph, error) {
	nodesPath := filepath.Join(dir, "walk_nodes.txt")
	edgesPath := filepath.Join(dir, "walk_edges.txt")

	lat, lon, err := readNodes(nodesPath)
	if err != nil {
		return nil, err
	}
	if len(lat) == 0 {
		return nil, fmt.Errorf("%s: no nodes", nodesPath)
	}

	from, to, metres, err := readEdges(edgesPath, len(lat))
	if err != nil {
		return nil, err
	}

	g := &Graph{Lat: lat, Lon: lon}
	// Build CSR by counting then filling, rather than appending per node,
	// which would allocate a slice header per node.
	counts := make([]int32, len(lat)+1)
	for _, f := range from {
		counts[f]++
	}
	g.EdgeStart = make([]int32, len(lat)+1)
	var total int32
	for n := 0; n < len(lat); n++ {
		g.EdgeStart[n] = total
		total += counts[n]
	}
	g.EdgeStart[len(lat)] = total
	g.EdgeTarget = make([]int32, total)
	g.EdgeMetres = make([]float32, total)
	fill := make([]int32, len(lat))
	for i := range from {
		at := g.EdgeStart[from[i]] + fill[from[i]]
		g.EdgeTarget[at] = to[i]
		g.EdgeMetres[at] = metres[i]
		fill[from[i]]++
	}

	// 500 m cells keep a handful of nodes per cell at city density.
	g.index = spatial.New(g.Lat, g.Lon, 500)
	g.buildCartesian()

	if err := g.checkEdgeLengths(); err != nil {
		return nil, err
	}
	return g, nil
}

// checkEdgeLengths enforces the precondition A* depends on.
//
// A*'s heuristic is a straight-line distance to the target. That only never
// over-estimates while every edge is AT LEAST as long as the straight line
// between its endpoints -- then h(u) <= straight(u,v) + h(v) <= w(u,v) + h(v)
// by the triangle inequality, which is exactly the consistency A* needs. An
// edge shorter than its own straight line breaks that, and A* starts returning
// paths that are slightly too long while still claiming to be optimal.
//
// The check is made against the exact great-circle distance, which is the
// stricter test: the heuristic itself uses the chord, which is never longer,
// so passing here implies the chord bound holds too.
//
// Real street geometry always satisfies it: a way's length is measured along
// its shape, which cannot be shorter than the chord between its ends. So a
// violation means the export is wrong, and silently routing on it would give
// subtly wrong answers rather than an error. This check found exactly that in
// a synthetic test fixture.
func (g *Graph) checkEdgeLengths() error {
	for n := int32(0); n < int32(g.NumNodes()); n++ {
		for e := g.EdgeStart[n]; e < g.EdgeStart[n+1]; e++ {
			target := g.EdgeTarget[e]
			length := float64(g.EdgeMetres[e])
			straight := g.StraightLineM(n, target)
			// Tolerance absorbs float32 storage and the exporter's 2-decimal
			// rounding; it is far below anything that could matter.
			tolerance := math.Max(1.0, straight*0.001)
			if length < straight-tolerance {
				return fmt.Errorf(
					"walk graph: edge %d->%d is %.2f m but its endpoints are %.2f m apart; "+
						"an edge shorter than its straight line breaks the A* heuristic",
					n, target, length, straight)
			}
		}
	}
	return nil
}

func readNodes(path string) ([]float64, []float64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, fmt.Errorf("walk graph: %w (run `make walkgraph`)", err)
	}
	defer f.Close()

	r := csv.NewReader(bufio.NewReaderSize(f, 1<<20))
	r.FieldsPerRecord = -1
	r.ReuseRecord = true
	if _, err := r.Read(); err != nil {
		return nil, nil, fmt.Errorf("%s: reading header: %w", path, err)
	}

	var lat, lon []float64
	for line := 2; ; line++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, fmt.Errorf("%s:%d: %w", path, line, err)
		}
		if len(rec) < 3 {
			return nil, nil, fmt.Errorf("%s:%d: want node_id,lat,lon", path, line)
		}
		id, err := strconv.Atoi(rec[0])
		if err != nil {
			return nil, nil, fmt.Errorf("%s:%d: bad node_id: %w", path, line, err)
		}
		// Ids must be dense and in order, which is what the exporter writes.
		// Checking it here means the rest of the package can index directly.
		if id != len(lat) {
			return nil, nil, fmt.Errorf("%s:%d: node ids must be 0..n-1 in order, got %d at position %d",
				path, line, id, len(lat))
		}
		y, err := gtfs.ParseCoord(rec[1], 90)
		if err != nil {
			return nil, nil, fmt.Errorf("%s:%d: bad lat: %w", path, line, err)
		}
		x, err := gtfs.ParseCoord(rec[2], 180)
		if err != nil {
			return nil, nil, fmt.Errorf("%s:%d: bad lon: %w", path, line, err)
		}
		lat = append(lat, y)
		lon = append(lon, x)
	}
	return lat, lon, nil
}

func readEdges(path string, numNodes int) ([]int32, []int32, []float32, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("walk graph: %w (run `make walkgraph`)", err)
	}
	defer f.Close()

	r := csv.NewReader(bufio.NewReaderSize(f, 1<<20))
	r.FieldsPerRecord = -1
	r.ReuseRecord = true
	if _, err := r.Read(); err != nil {
		return nil, nil, nil, fmt.Errorf("%s: reading header: %w", path, err)
	}

	var from, to []int32
	var metres []float32
	for line := 2; ; line++ {
		rec, err := r.Read()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s:%d: %w", path, line, err)
		}
		if len(rec) < 3 {
			return nil, nil, nil, fmt.Errorf("%s:%d: want from_node,to_node,metres", path, line)
		}
		a, err := strconv.Atoi(rec[0])
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s:%d: bad from_node: %w", path, line, err)
		}
		b, err := strconv.Atoi(rec[1])
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s:%d: bad to_node: %w", path, line, err)
		}
		if a < 0 || a >= numNodes || b < 0 || b >= numNodes {
			return nil, nil, nil, fmt.Errorf("%s:%d: edge %d->%d is outside 0..%d",
				path, line, a, b, numNodes-1)
		}
		// ParseFinite, not strconv.ParseFloat: a NaN here passed both the
		// `m < 0` guard below and checkEdgeLengths, and silently poisoned
		// every distance computed through this edge.
		m, err := gtfs.ParseFinite(rec[2])
		if err != nil {
			return nil, nil, nil, fmt.Errorf("%s:%d: bad metres: %w", path, line, err)
		}
		if m < 0 {
			return nil, nil, nil, fmt.Errorf("%s:%d: negative edge length %v", path, line, m)
		}
		from = append(from, int32(a))
		to = append(to, int32(b))
		metres = append(metres, float32(m))
	}
	return from, to, metres, nil
}

// Nearest snaps a lat/lon to the closest walkable node within maxDistM.
func (g *Graph) Nearest(lat, lon, maxDistM float64) (int32, float64, bool) {
	n, ok := g.index.NearestOne(lat, lon, maxDistM)
	if !ok {
		return NoNode, 0, false
	}
	return n.Index, n.DistanceM, true
}

// StraightLineM is the exact great-circle distance between two nodes.
//
// This is the honest geodesic measure, used to validate the graph at load and
// by the tests. The A* hot loop uses ChordM instead; see why there.
func (g *Graph) StraightLineM(a, b int32) float64 {
	return spatial.HaversineM(g.Lat[a], g.Lon[a], g.Lat[b], g.Lon[b])
}

// heuristicShrink makes the heuristic's sphere very slightly smaller than the
// real one, which guarantees the chord stays under the arc even after
// floating-point error.
//
// WHY IT IS NEEDED. In exact arithmetic a chord is never longer than its arc.
// In float64 it can be, by a hair: the Cartesian coordinates are around
// 6.4e6 m, where one ulp is about 1.2e-9 m, and ChordM subtracts two such
// numbers to get a difference of metres. That cancellation leaves an absolute
// error around 1e-8 m, while haversine -- which works from angle differences
// and never forms the large intermediate -- is far better conditioned. So for
// two nodes 60 m apart, the computed chord can come out a few nanometres above
// the computed arc, and a heuristic that over-estimates, even by nanometres,
// is no longer provably admissible. A test on the real graph caught exactly
// this.
//
// Shrinking the radius by one part in a million scales every chord down by the
// same factor, which costs nothing at query time because it folds into the
// precomputed coordinates. The margin it creates is ~1 mm per km -- a hundred
// thousand times the rounding error it has to absorb, and still a hundred
// times SMALLER than the +-0.06 m quantisation the graph already carries from
// storing edge lengths as float32. It weakens the heuristic by 0.0001%.
const heuristicShrink = 1 - 1e-6

// buildCartesian projects every node onto a sphere of radius EarthRadiusM,
// once, so the heuristic can be a subtraction and a square root.
func (g *Graph) buildCartesian() {
	n := len(g.Lat)
	g.ecefX = make([]float64, n)
	g.ecefY = make([]float64, n)
	g.ecefZ = make([]float64, n)
	const r = spatial.EarthRadiusM * heuristicShrink
	for i := 0; i < n; i++ {
		phi := g.Lat[i] * math.Pi / 180
		lambda := g.Lon[i] * math.Pi / 180
		cosPhi := math.Cos(phi)
		g.ecefX[i] = r * cosPhi * math.Cos(lambda)
		g.ecefY[i] = r * cosPhi * math.Sin(lambda)
		g.ecefZ[i] = r * math.Sin(phi)
	}
}

// ChordM is the straight-line distance THROUGH the sphere between two nodes --
// the chord, not the arc. It is the A* heuristic.
//
// WHY A CHORD RATHER THAN THE GREAT-CIRCLE DISTANCE. Profiling under load
// showed 27% of all server CPU inside the heuristic, almost entirely in
// math.Sin/Cos/Asin: haversine costs four transcendental calls for every node
// A* pops. This costs three subtractions, three multiplications and a square
// root, with no trigonometry at all, because the trig was done once at load.
//
// WHY IT IS STILL CORRECT. A chord is never longer than the arc it subtends,
// so for any two nodes
//
//	ChordM(u,v) <= StraightLineM(u,v) <= EdgeMetres(u,v)
//
// where the second inequality is what checkEdgeLengths enforces. And ChordM
// is a plain Euclidean distance in three dimensions, so it obeys the triangle
// inequality exactly. Together those give
//
//	h(u) = ChordM(u,goal) <= ChordM(u,v) + ChordM(v,goal) <= w(u,v) + h(v)
//
// which is consistency -- strictly stronger than the admissibility A* needs,
// and it means no node is ever re-expanded. An approximation such as the
// equirectangular formula would have been faster still, but it can OVER-
// estimate, which silently breaks optimality; this cannot, by construction.
//
// The first inequality holds in exact arithmetic but not quite in float64,
// so the coordinates carry a deliberate margin; see heuristicShrink.
//
// The accuracy cost is nil in practice. Chord and arc differ by a relative
// (d/R)^2/24, which over a 5 km walk is about 3 parts in 100 million -- far
// below the centimetre that storing edge lengths as float32 already costs, so
// A* explores the same nodes it did before.
func (g *Graph) ChordM(a, b int32) float64 {
	dx := g.ecefX[a] - g.ecefX[b]
	dy := g.ecefY[a] - g.ecefY[b]
	dz := g.ecefZ[a] - g.ecefZ[b]
	return math.Sqrt(dx*dx + dy*dy + dz*dz)
}
