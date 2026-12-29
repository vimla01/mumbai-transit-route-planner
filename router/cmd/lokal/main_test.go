package main

import (
	"strings"
	"testing"

	"lokal/internal/raptor"
)

// A typo in -footpaths must be an error, not a shrug. If an unknown value fell
// back to the default, `-footpaths dijkstar` would quietly benchmark the
// closure and report the number as the Dijkstra's -- a wrong measurement
// presented as a right one, which is the failure this project exists to avoid.
func TestParseFootpathStrategy(t *testing.T) {
	for _, tc := range []struct {
		in   string
		want raptor.FootpathStrategy
	}{
		{"closure", raptor.ClosureFootpaths},
		{"dijkstra", raptor.DijkstraFootpaths},
	} {
		got, err := parseFootpathStrategy(tc.in)
		if err != nil {
			t.Fatalf("%q: unexpected error %v", tc.in, err)
		}
		if got != tc.want {
			t.Fatalf("%q: got %s, want %s", tc.in, got, tc.want)
		}
	}

	for _, bad := range []string{"", "dijkstar", "Closure", "CLOSURE", "none", "raptor"} {
		if _, err := parseFootpathStrategy(bad); err == nil {
			t.Fatalf("%q was accepted; an unknown strategy must fail loudly", bad)
		} else if !strings.Contains(err.Error(), bad) {
			t.Fatalf("%q: error does not name the bad value: %v", bad, err)
		}
	}
}

// The String() round-trip is what /health reports, so it has to parse back.
func TestStrategyNamesRoundTrip(t *testing.T) {
	for _, m := range []raptor.FootpathStrategy{
		raptor.ClosureFootpaths, raptor.DijkstraFootpaths,
	} {
		got, err := parseFootpathStrategy(m.String())
		if err != nil {
			t.Fatalf("%s: %v", m, err)
		}
		if got != m {
			t.Fatalf("%s round-tripped to %s", m, got)
		}
	}
}
