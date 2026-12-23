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

	if err := g.checkEdgeLengths(); err != nil {
		return nil, err
	}
	return g, nil
}

// checkEdgeLengths enforces the precondition A* depends on.
//
// A*'s heuristic is the great-circle distance to the target. That only never
// over-estimates while every edge is AT LEAST as long as the straight line
// between its endpoints -- then h(u) <= straight(u,v) + h(v) <= w(u,v) + h(v)
// by the triangle inequality, which is exactly the consistency A* needs. An
// edge shorter than its own straight line breaks that, and A* starts returning
// paths that are slightly too long while still claiming to be optimal.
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
		y, err := strconv.ParseFloat(rec[1], 64)
		if err != nil {
			return nil, nil, fmt.Errorf("%s:%d: bad lat: %w", path, line, err)
		}
		x, err := strconv.ParseFloat(rec[2], 64)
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
		m, err := strconv.ParseFloat(rec[2], 64)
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

// StraightLineM is the great-circle distance between two nodes, which is the
// A* heuristic.
func (g *Graph) StraightLineM(a, b int32) float64 {
	return spatial.HaversineM(g.Lat[a], g.Lon[a], g.Lat[b], g.Lon[b])
}
