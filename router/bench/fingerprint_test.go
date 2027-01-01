package main

import (
	"strings"
	"testing"
)

// The parsing and comparison are pure, so they are tested without running a
// benchmark. The end-to-end behaviour -- that `-check` exits non-zero on a
// stale report -- is exercised by `make bench-check`, which needs the feed.

func render(entries []fpEntry) string {
	var b strings.Builder
	saved := fingerprint
	fingerprint = entries
	writeFingerprint(func(format string, args ...any) {
		b.WriteString(sprintf(format, args...))
	})
	fingerprint = saved
	return b.String()
}

func TestFingerprintSurvivesARoundTrip(t *testing.T) {
	want := []fpEntry{
		{"stops", "191"},
		{"RAPTOR rounds per query", "3.9"},
		{"queries where the two agree", "1000 of 1000"},
	}
	got, err := parseFingerprint(render(want))
	if err != nil {
		t.Fatalf("parseFingerprint: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("got %d entries, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("entry %d: got %+v, want %+v", i, got[i], want[i])
		}
	}
}

func TestFingerprintIgnoresTheSurroundingReport(t *testing.T) {
	// The section sits in a file full of other tables. Picking up a row from
	// the latency tables would make the check fail on every machine, which is
	// the fastest way to get a check deleted.
	report := "# Benchmarks\n\n## RAPTOR vs TD-Dijkstra\n\n" +
		"| | RAPTOR | TD-Dijkstra | ratio |\n|---|---|---|---|\n" +
		"| median | 126.8 us | 176.1 us | 1.39x |\n\n" +
		render([]fpEntry{{"stops", "191"}}) +
		"\n---\n\nRe-run with `make bench`.\n"
	got, err := parseFingerprint(report)
	if err != nil {
		t.Fatalf("parseFingerprint: %v", err)
	}
	if len(got) != 1 || got[0].key != "stops" {
		t.Errorf("picked up rows from another table: %+v", got)
	}
}

func TestAReportWithoutTheSectionIsAnError(t *testing.T) {
	// A report generated before this check existed. Treating it as "no
	// counters, so nothing differs" would make the check silently vacuous.
	_, err := parseFingerprint("# Benchmarks\n\nnothing here\n")
	if err == nil {
		t.Fatal("expected an error for a report with no fingerprint section")
	}
	if !strings.Contains(err.Error(), "make bench") {
		t.Errorf("the error should say how to fix it, got %q", err)
	}
}

func TestDiffReportsEveryKindOfChange(t *testing.T) {
	committed := []fpEntry{
		{"stops", "191"},
		{"trips", "3954"},
		{"retired counter", "7"},
	}
	fresh := []fpEntry{
		{"stops", "191"},
		{"trips", "4002"},
		{"new counter", "12"},
	}
	diffs := diffFingerprints(committed, fresh)
	joined := strings.Join(diffs, "\n")

	// All three at once, because a feed rebuild changes many and finding out
	// one at a time would be a poor way to learn that.
	for _, want := range []string{
		"trips: was 3954, now 4002",
		"new counter: not in the committed report, now 12",
		"retired counter: was 7, no longer measured",
	} {
		if !strings.Contains(joined, want) {
			t.Errorf("missing %q in:\n%s", want, joined)
		}
	}
	if strings.Contains(joined, "stops") {
		t.Errorf("an unchanged counter should not be reported:\n%s", joined)
	}
}

func TestIdenticalFingerprintsDiffToNothing(t *testing.T) {
	e := []fpEntry{{"stops", "191"}, {"trips", "3954"}}
	if d := diffFingerprints(e, e); len(d) != 0 {
		t.Errorf("expected no differences, got %v", d)
	}
}
