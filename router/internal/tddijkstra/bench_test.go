package tddijkstra_test

import (
	"math/rand"
	"testing"

	"lokal/internal/feedtest"
	"lokal/internal/gtfs"
	"lokal/internal/tddijkstra"
)

func BenchmarkTimeDependentDijkstra(b *testing.B) {
	f, ok := feedtest.TryRealFeed()
	if !ok {
		b.Skip("no feed in data/gtfs; run `make gtfs` in the repo root")
	}
	s := tddijkstra.NewSearcher(f)
	rng := rand.New(rand.NewSource(7))
	stops := gtfs.StopIdx(f.NumStops())
	qs := make([]tddijkstra.Query, 0, 256)
	for len(qs) < 256 {
		o, d := gtfs.StopIdx(rng.Intn(int(stops))), gtfs.StopIdx(rng.Intn(int(stops)))
		if o == d {
			continue
		}
		qs = append(qs, tddijkstra.Query{
			Origin: o, Destination: d,
			Departure: gtfs.Seconds(4*3600 + rng.Intn(19*3600)),
			Day:       gtfs.Monday,
		})
	}
	// Warm up: the searcher builds its stop-time owner map on first use.
	for i := 0; i < 10; i++ {
		_, _, _ = s.Search(qs[i])
	}
	var settled int
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_, st, err := s.Search(qs[i%len(qs)])
		if err != nil {
			b.Fatal(err)
		}
		settled += st.NodesSettled
	}
	b.StopTimer()
	b.ReportMetric(float64(settled)/float64(b.N), "settled/op")
}
