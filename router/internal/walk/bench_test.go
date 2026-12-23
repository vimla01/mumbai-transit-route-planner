package walk_test

import (
	"math/rand"
	"testing"

	"lokal/internal/walk"
)

// These benchmarks exist to answer one question with numbers rather than
// assertion: what does the haversine heuristic actually buy on this graph?
// Both run the same relaxation loop over the same pairs, so the difference is
// the heuristic and nothing else. Full results land in docs/BENCHMARKS.md in
// Phase 6; this is the measurement, not the write-up.

// benchPairs draws reproducible node pairs that are a usable distance apart.
// Adjacent-node pairs would finish instantly and tell us nothing.
func benchPairs(g *walk.Graph, n int, seed int64) [][2]int32 {
	rng := rand.New(rand.NewSource(seed))
	total := int32(g.NumNodes())
	out := make([][2]int32, 0, n)
	for len(out) < n {
		a, b := rng.Int31n(total), rng.Int31n(total)
		if a == b {
			continue
		}
		if g.StraightLineM(a, b) < 500 {
			continue
		}
		out = append(out, [2]int32{a, b})
	}
	return out
}

func BenchmarkAStar(b *testing.B) {
	g := loadGraphForBench(b)
	s := walk.NewSearcher(g)
	pairs := benchPairs(g, 256, 11)
	var settled int
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := pairs[i%len(pairs)]
		_, st, _ := s.AStar(p[0], p[1])
		settled += st.NodesSettled
	}
	b.StopTimer()
	b.ReportMetric(float64(settled)/float64(b.N), "nodes/op")
}

func BenchmarkDijkstra(b *testing.B) {
	g := loadGraphForBench(b)
	s := walk.NewSearcher(g)
	pairs := benchPairs(g, 256, 11)
	var settled int
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := pairs[i%len(pairs)]
		_, st, _ := s.Dijkstra(p[0], p[1])
		settled += st.NodesSettled
	}
	b.StopTimer()
	b.ReportMetric(float64(settled)/float64(b.N), "nodes/op")
}

// loadGraphForBench prefers the real exported network and falls back to a
// lattice, so `go test -bench` works on a clean checkout. The fallback is
// reported, because a benchmark on synthetic data must not be mistaken for a
// measurement on Mumbai's streets.
func loadGraphForBench(b *testing.B) *walk.Graph {
	b.Helper()
	if g, ok := tryRealGraph(); ok {
		return g
	}
	b.Log("no exported walk graph; benchmarking a synthetic lattice instead")
	return latticeGraph(b, 60, 60)
}
