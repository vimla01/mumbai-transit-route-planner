package raptor_test

import (
	"math/rand"
	"testing"

	"lokal/internal/feedtest"
	"lokal/internal/gtfs"
	"lokal/internal/raptor"
)

// These measure allocation and per-operation cost, which `go test -bench` does
// well. The latency DISTRIBUTION lives in ./bench, because a benchmark's mean
// over an iteration count it chose itself hides the tail, and the tail is what
// a user waits for.

func benchQueries(f *gtfs.Feed, n int, seed int64) []raptor.Query {
	rng := rand.New(rand.NewSource(seed))
	stops := gtfs.StopIdx(f.NumStops())
	out := make([]raptor.Query, 0, n)
	for len(out) < n {
		o, d := gtfs.StopIdx(rng.Intn(int(stops))), gtfs.StopIdx(rng.Intn(int(stops)))
		if o == d {
			continue
		}
		out = append(out, raptor.Query{
			Origin: o, Destination: d,
			Departure: gtfs.Seconds(4*3600 + rng.Intn(19*3600)),
			Day:       gtfs.Monday,
		})
	}
	return out
}

func BenchmarkRaptorSearch(b *testing.B) {
	f := loadFeedForBench(b)
	s := raptor.NewSearcher(f)
	qs := benchQueries(f, 256, 7)
	var rounds, routes int
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		res, err := s.Search(qs[i%len(qs)])
		if err != nil {
			b.Fatal(err)
		}
		rounds += res.Stats.Rounds
		routes += res.Stats.RoutesScanned
	}
	b.StopTimer()
	b.ReportMetric(float64(rounds)/float64(b.N), "rounds/op")
	b.ReportMetric(float64(routes)/float64(b.N), "routes/op")
}

// BenchmarkRaptorSearchFresh allocates a Searcher per query, which is what a
// server would do without pooling. The gap against BenchmarkRaptorSearch is
// the justification for the sync.Pool in plan.Planner.
func BenchmarkRaptorSearchFresh(b *testing.B) {
	f := loadFeedForBench(b)
	qs := benchQueries(f, 256, 7)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := raptor.NewSearcher(f).Search(qs[i%len(qs)]); err != nil {
			b.Fatal(err)
		}
	}
}

func loadFeedForBench(b *testing.B) *gtfs.Feed {
	b.Helper()
	f, ok := feedtest.TryRealFeed()
	if ok {
		return f
	}
	b.Skip("no feed in data/gtfs; run `make gtfs` in the repo root")
	return nil
}
