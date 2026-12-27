package spatial_test

import (
	"math"
	"math/rand"
	"sort"
	"testing"

	"lokal/internal/spatial"
)

// bruteForce is the obviously-correct nearest-neighbour search. Every
// interesting test below checks the grid against it rather than against my
// expectations: an indexing structure's only job is to agree with the naive
// version while being faster, so that is exactly what to assert.
func bruteForce(lat, lon []float64, qLat, qLon float64, k int, maxD float64) []spatial.Neighbour {
	var all []spatial.Neighbour
	for i := range lat {
		d := spatial.HaversineM(qLat, qLon, lat[i], lon[i])
		if d <= maxD {
			all = append(all, spatial.Neighbour{Index: int32(i), DistanceM: d})
		}
	}
	sort.Slice(all, func(a, b int) bool {
		if all[a].DistanceM != all[b].DistanceM {
			return all[a].DistanceM < all[b].DistanceM
		}
		return all[a].Index < all[b].Index
	})
	if len(all) > k {
		all = all[:k]
	}
	return all
}

func TestHaversineKnownDistances(t *testing.T) {
	// One degree of latitude is about 111.2 km anywhere.
	d := spatial.HaversineM(19.0, 72.8, 20.0, 72.8)
	if math.Abs(d-111195) > 500 {
		t.Fatalf("one degree of latitude = %.0f m, want about 111195", d)
	}
	// One degree of longitude at 19 N is about 105.2 km, noticeably less.
	d = spatial.HaversineM(19.0, 72.8, 19.0, 73.8)
	if math.Abs(d-105140) > 1000 {
		t.Fatalf("one degree of longitude at 19N = %.0f m, want about 105140", d)
	}
	if got := spatial.HaversineM(19.0, 72.8, 19.0, 72.8); got != 0 {
		t.Fatalf("distance to self = %v, want 0", got)
	}
}

func TestHaversineIsSymmetric(t *testing.T) {
	a := spatial.HaversineM(19.018404, 72.843324, 19.0073619, 72.8359111)
	b := spatial.HaversineM(19.0073619, 72.8359111, 19.018404, 72.843324)
	if a != b {
		t.Fatalf("asymmetric: %v vs %v", a, b)
	}
}

func TestEmptyGrid(t *testing.T) {
	g := spatial.New(nil, nil, 500)
	if g.Len() != 0 {
		t.Fatalf("Len = %d", g.Len())
	}
	if got := g.Nearest(19.0, 72.8, 5, 1000); got != nil {
		t.Fatalf("Nearest on an empty grid = %v", got)
	}
	if _, ok := g.NearestOne(19.0, 72.8, 1000); ok {
		t.Fatal("NearestOne on an empty grid should report false")
	}
}

func TestSinglePoint(t *testing.T) {
	g := spatial.New([]float64{19.0}, []float64{72.8}, 500)
	n, ok := g.NearestOne(19.0, 72.8, 10)
	if !ok || n.Index != 0 || n.DistanceM != 0 {
		t.Fatalf("got %+v ok=%v", n, ok)
	}
	if _, ok := g.NearestOne(19.5, 72.8, 1000); ok {
		t.Fatal("a point 55 km away should not be within 1 km")
	}
}

func TestMaxDistanceIsRespected(t *testing.T) {
	lat := []float64{19.000, 19.010, 19.100}
	lon := []float64{72.800, 72.800, 72.800}
	g := spatial.New(lat, lon, 500)
	// 19.010 is about 1113 m away; 19.100 about 11 km.
	got := g.Nearest(19.0, 72.8, 10, 1200)
	if len(got) != 2 {
		t.Fatalf("within 1200 m: got %d, want 2 (%+v)", len(got), got)
	}
	got = g.Nearest(19.0, 72.8, 10, 500)
	if len(got) != 1 || got[0].Index != 0 {
		t.Fatalf("within 500 m: got %+v", got)
	}
}

func TestResultsAreSortedNearestFirst(t *testing.T) {
	rng := rand.New(rand.NewSource(7))
	n := 500
	lat := make([]float64, n)
	lon := make([]float64, n)
	for i := range lat {
		lat[i] = 19.0 + rng.Float64()*0.2
		lon[i] = 72.8 + rng.Float64()*0.2
	}
	g := spatial.New(lat, lon, 500)
	got := g.Nearest(19.1, 72.9, 20, 50000)
	for i := 1; i < len(got); i++ {
		if got[i-1].DistanceM > got[i].DistanceM {
			t.Fatalf("result %d (%v) is further than result %d (%v)",
				i-1, got[i-1].DistanceM, i, got[i].DistanceM)
		}
	}
}

// TestAgreesWithBruteForce is the real test: random points, random queries,
// several cell sizes, every result checked against the naive search.
func TestAgreesWithBruteForce(t *testing.T) {
	rng := rand.New(rand.NewSource(20261201))
	for _, n := range []int{1, 2, 17, 300, 2000} {
		lat := make([]float64, n)
		lon := make([]float64, n)
		for i := range lat {
			lat[i] = 18.9 + rng.Float64()*1.0
			lon[i] = 72.7 + rng.Float64()*0.6
		}
		for _, cell := range []float64{100, 500, 2000} {
			g := spatial.New(lat, lon, cell)
			for q := 0; q < 60; q++ {
				qLat := 18.9 + rng.Float64()*1.0
				qLon := 72.7 + rng.Float64()*0.6
				for _, k := range []int{1, 3, 10} {
					for _, maxD := range []float64{500, 5000, 100000} {
						want := bruteForce(lat, lon, qLat, qLon, k, maxD)
						got := g.Nearest(qLat, qLon, k, maxD)
						if len(got) != len(want) {
							t.Fatalf("n=%d cell=%.0f k=%d maxD=%.0f: got %d results, want %d",
								n, cell, k, maxD, len(got), len(want))
						}
						for i := range want {
							if math.Abs(got[i].DistanceM-want[i].DistanceM) > 1e-6 {
								t.Fatalf("n=%d cell=%.0f k=%d maxD=%.0f: result %d distance %v, want %v",
									n, cell, k, maxD, i, got[i].DistanceM, want[i].DistanceM)
							}
							// Index equality matters as well as distance: the
							// scan ranks by chord rather than great-circle
							// distance, so this is what pins the two orderings
							// together, ties included.
							if got[i].Index != want[i].Index {
								t.Fatalf("n=%d cell=%.0f k=%d maxD=%.0f: result %d is point %d, want %d",
									n, cell, k, maxD, i, got[i].Index, want[i].Index)
							}
						}
					}
				}
			}
		}
	}
}

func TestClusteredPointsDoNotBreakTermination(t *testing.T) {
	// All points in one cell, plus one far away: the ring expansion must not
	// stop before reaching the distant point when k demands it.
	lat := []float64{19.0, 19.0001, 19.0002, 19.0003, 19.5}
	lon := []float64{72.8, 72.8, 72.8, 72.8, 72.8}
	g := spatial.New(lat, lon, 200)
	got := g.Nearest(19.0, 72.8, 5, 100000)
	if len(got) != 5 {
		t.Fatalf("got %d results, want 5: %+v", len(got), got)
	}
	if got[4].Index != 4 {
		t.Fatalf("the distant point should be last, got index %d", got[4].Index)
	}
}

func TestKLargerThanPointCount(t *testing.T) {
	g := spatial.New([]float64{19.0, 19.001}, []float64{72.8, 72.8}, 500)
	if got := g.Nearest(19.0, 72.8, 50, 100000); len(got) != 2 {
		t.Fatalf("got %d results, want 2", len(got))
	}
}

func TestZeroKReturnsNothing(t *testing.T) {
	g := spatial.New([]float64{19.0}, []float64{72.8}, 500)
	if got := g.Nearest(19.0, 72.8, 0, 1000); got != nil {
		t.Fatalf("k=0 returned %v", got)
	}
}

func TestCollinearPointsAlongALine(t *testing.T) {
	// Stations on a rail line are nearly collinear, which leaves most cells
	// empty. The index must still work rather than scanning forever.
	n := 200
	lat := make([]float64, n)
	lon := make([]float64, n)
	for i := range lat {
		lat[i] = 19.0 + float64(i)*0.005
		lon[i] = 72.85
	}
	g := spatial.New(lat, lon, 500)
	got := g.Nearest(19.5, 72.85, 3, 5000)
	want := bruteForce(lat, lon, 19.5, 72.85, 3, 5000)
	if len(got) != len(want) {
		t.Fatalf("got %d, want %d", len(got), len(want))
	}
	for i := range want {
		if got[i].Index != want[i].Index {
			t.Fatalf("result %d: got index %d, want %d", i, got[i].Index, want[i].Index)
		}
	}
}
