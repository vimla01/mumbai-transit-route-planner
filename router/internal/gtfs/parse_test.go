package gtfs_test

import (
	"math"
	"testing"

	"lokal/internal/gtfs"
)

func TestParseFiniteAcceptsRealNumbers(t *testing.T) {
	cases := map[string]float64{
		"0":            0,
		"19.0760":      19.0760,
		"-0.5":         -0.5,
		"  72.8777  ":  72.8777, // the exporter has written padded columns before
		"1e2":          100,
		"-180":         -180,
		"0.000000001":  0.000000001,
		"123456789.25": 123456789.25,
	}
	for in, want := range cases {
		got, err := gtfs.ParseFinite(in)
		if err != nil {
			t.Errorf("ParseFinite(%q): unexpected error %v", in, err)
			continue
		}
		if got != want {
			t.Errorf("ParseFinite(%q) = %v, want %v", in, got, want)
		}
	}
}

// TestParseFiniteRejectsTheValuesFloat64AllowsButAMeasurementDoesNot is the
// whole point of the function. strconv.ParseFloat is happy with every string
// below, and each one then defeats an ordinary `v < lo || v > hi` check,
// because every ordered comparison with NaN is false and infinities sit
// outside any finite bound only by accident of which way it points.
func TestParseFiniteRejectsTheValuesFloat64AllowsButAMeasurementDoesNot(t *testing.T) {
	for _, in := range []string{
		"NaN", "nan", "NAN", "-NaN",
		"Inf", "inf", "+Inf", "-Inf", "Infinity", "-Infinity",
	} {
		if got, err := gtfs.ParseFinite(in); err == nil {
			t.Errorf("ParseFinite(%q) = %v, want an error", in, got)
		}
	}
}

func TestParseFiniteRejectsNonNumbers(t *testing.T) {
	for _, in := range []string{"", "   ", "abc", "1.2.3", "19,0", "0x10"} {
		if got, err := gtfs.ParseFinite(in); err == nil {
			t.Errorf("ParseFinite(%q) = %v, want an error", in, got)
		}
	}
}

func TestParseCoordBoundsTheValue(t *testing.T) {
	// The bound is inclusive: the poles and the antimeridian are real places.
	for _, in := range []string{"90", "-90", "0", "45.5"} {
		if _, err := gtfs.ParseCoord(in, 90); err != nil {
			t.Errorf("ParseCoord(%q, 90): unexpected error %v", in, err)
		}
	}
	for _, in := range []string{"90.0001", "-90.0001", "500", "-1e9"} {
		if got, err := gtfs.ParseCoord(in, 90); err == nil {
			t.Errorf("ParseCoord(%q, 90) = %v, want an error", in, got)
		}
	}
	// A longitude has a wider bound, and must not be judged by the latitude one.
	if _, err := gtfs.ParseCoord("179.9", 180); err != nil {
		t.Errorf("ParseCoord(179.9, 180): unexpected error %v", err)
	}
	if _, err := gtfs.ParseCoord("180.1", 180); err == nil {
		t.Error("ParseCoord(180.1, 180) should be rejected")
	}
}

// TestParseCoordRejectsNaNBeforeComparingIt pins the ordering that makes the
// bound meaningful. If ParseCoord compared first and checked finiteness
// afterwards -- or never -- NaN would pass, since `NaN < -90` and `NaN > 90`
// are both false. This is the exact shape of the bug that let a NaN
// coordinate into the feed loader.
func TestParseCoordRejectsNaNBeforeComparingIt(t *testing.T) {
	if !math.IsNaN(math.NaN()) {
		t.Fatal("sanity check failed")
	}
	if got, err := gtfs.ParseCoord("NaN", 90); err == nil {
		t.Errorf("ParseCoord(NaN, 90) = %v, want an error: "+
			"a bounds check alone never rejects NaN", got)
	}
}
