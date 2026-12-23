package main

import (
	"fmt"
	"math"
	"sort"
	"time"
)

// sample collects timings and derives a distribution.
//
// WHY PERCENTILES AND NOT A MEAN: routing latency is not symmetric. Most
// queries finish quickly and a few -- long journeys across the whole network,
// or ones that reach every stop -- take much longer. A mean hides that tail
// behind the common case, and the tail is what a user actually waits for. The
// median says what a typical request costs; p95 says what a bad one costs.
type sample struct {
	durations []time.Duration
}

func (s *sample) add(d time.Duration) { s.durations = append(s.durations, d) }

func (s *sample) sorted() []time.Duration {
	out := make([]time.Duration, len(s.durations))
	copy(out, s.durations)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// quantile returns the q-th quantile using nearest-rank, which needs no
// interpolation and never invents a value the data does not contain.
func (s *sample) quantile(q float64) time.Duration {
	d := s.sorted()
	if len(d) == 0 {
		return 0
	}
	idx := int(math.Ceil(q*float64(len(d)))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= len(d) {
		idx = len(d) - 1
	}
	return d[idx]
}

func (s *sample) median() time.Duration { return s.quantile(0.50) }
func (s *sample) p95() time.Duration    { return s.quantile(0.95) }
func (s *sample) p99() time.Duration    { return s.quantile(0.99) }

func (s *sample) mean() time.Duration {
	if len(s.durations) == 0 {
		return 0
	}
	var total time.Duration
	for _, d := range s.durations {
		total += d
	}
	return total / time.Duration(len(s.durations))
}

func (s *sample) min() time.Duration {
	d := s.sorted()
	if len(d) == 0 {
		return 0
	}
	return d[0]
}

func (s *sample) max() time.Duration {
	d := s.sorted()
	if len(d) == 0 {
		return 0
	}
	return d[len(d)-1]
}

func (s *sample) count() int { return len(s.durations) }

// micros renders a duration in microseconds, which is the scale everything
// here lands on.
func micros(d time.Duration) string {
	return fmt.Sprintf("%.1f", float64(d.Nanoseconds())/1000.0)
}

// counter accumulates an integer metric so it can be reported per query.
type counter struct {
	total int64
	n     int64
}

func (c *counter) add(v int) {
	c.total += int64(v)
	c.n++
}

func (c *counter) perQuery() float64 {
	if c.n == 0 {
		return 0
	}
	return float64(c.total) / float64(c.n)
}
