package walk

import (
	"math"
	"math/rand"
	"os"
	"testing"
)

func realGraph(tb testing.TB) *Graph {
	tb.Helper()
	dir := os.Getenv("LOKAL_FEED")
	if dir == "" {
		dir = "../../../data/gtfs"
	}
	g, err := Load(dir)
	if err != nil {
		// Mirrors feedtest.skipOrFail, which this package cannot import
		// without a cycle: feedtest depends on walk.
		if os.Getenv("LOKAL_REQUIRE_REAL_FEED") != "" {
			tb.Fatalf("LOKAL_REQUIRE_REAL_FEED is set but there is no exported walk graph: %v", err)
		}
		tb.Skipf("no exported walk graph: %v", err)
	}
	return g
}

func bucketBenchPairs(g *Graph, n int, seed int64) [][2]int32 {
	rng := rand.New(rand.NewSource(seed))
	total := int32(g.NumNodes())
	out := make([][2]int32, 0, n)
	for len(out) < n {
		a, b := rng.Int31n(total), rng.Int31n(total)
		if a == b || g.StraightLineM(a, b) < 500 {
			continue
		}
		out = append(out, [2]int32{a, b})
	}
	return out
}

// TestBucketDijkstraAgreesWithHeap checks the experiment is a fair comparison.
// A bucket queue that quietly returned wrong distances would of course be
// fast, so the timing below only means something if this passes.
//
// The two cannot agree bit for bit: one sums float32 metres in float64, the
// other sums integer centimetres. They must agree to within the quantisation,
// which is at most a centimetre per edge traversed.
func TestBucketDijkstraAgreesWithHeap(t *testing.T) {
	g := realGraph(t)
	s := NewSearcher(g)
	q := newBucketQueue(g)
	pairs := bucketBenchPairs(g, 40, 5)

	var worst float64
	checked := 0
	for _, p := range pairs {
		want, _, okA := s.Dijkstra(p[0], p[1])
		got, _, okB := s.bucketDijkstra(q, p[0], p[1])
		if okA != okB {
			t.Fatalf("%d->%d: heap reachable=%v, bucket reachable=%v", p[0], p[1], okA, okB)
		}
		if !okA {
			continue
		}
		checked++
		if d := math.Abs(got - want); d > worst {
			worst = d
		}
	}
	if checked == 0 {
		t.Fatal("no reachable pairs")
	}
	t.Logf("%d pairs agreed; largest difference %.4f m (centimetre quantisation)", checked, worst)
	if worst > 0.5 {
		t.Fatalf("bucket Dijkstra differs by %.4f m, more than quantisation explains", worst)
	}
}

func BenchmarkBucketDijkstra(b *testing.B) {
	g := realGraph(b)
	s := NewSearcher(g)
	q := newBucketQueue(g)
	pairs := bucketBenchPairs(g, 256, 11)
	var settled int
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p := pairs[i%len(pairs)]
		_, st, _ := s.bucketDijkstra(q, p[0], p[1])
		settled += st.NodesSettled
	}
	b.StopTimer()
	b.ReportMetric(float64(settled)/float64(b.N), "nodes/op")
}

// BenchmarkHeapDijkstra is the same loop through the 4-ary heap, so the two
// differ only in the priority queue. The external BenchmarkDijkstra uses the
// same pairs and seed; this one exists so both appear in one `go test -bench`
// run on an equally warm machine.
func BenchmarkHeapDijkstra(b *testing.B) {
	g := realGraph(b)
	s := NewSearcher(g)
	pairs := bucketBenchPairs(g, 256, 11)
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
