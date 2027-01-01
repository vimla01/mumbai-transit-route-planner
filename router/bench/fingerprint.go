package main

import (
	"fmt"
	"sort"
	"strings"
)

// The reproducible part of the report.
//
// WHY THIS EXISTS
// docs/BENCHMARKS.md is generated and committed, and a committed generated
// file has a failure mode nothing else in this repo has: it can go stale
// against its own generator and still look perfectly current. That is not
// hypothetical -- `runFootpaths` was added to the harness and the committed
// report went months without the section, documenting an engine that no
// longer existed.
//
// Timings cannot be checked, because they move with the machine; that is the
// whole reason the report records its load average. But most of the report is
// NOT timings. Rounds, routes scanned, nodes settled, edges relaxed, feed
// counts and allocations per query depend on the algorithm, the feed and the
// seed -- and on nothing else. Those reproduce exactly, so they can be
// verified, and `make bench-check` does.
//
// The counters are collected into package state rather than threaded through
// eight reporting functions. This is a single-run command with one report; a
// collector parameter on every signature would be noise for no isolation that
// matters here.

type fpEntry struct{ key, value string }

var fingerprint []fpEntry

// fpAdd records one reproducible counter. Call it next to the w() that prints
// the same number, so the two cannot drift apart unnoticed.
func fpAdd(key string, value any) {
	fingerprint = append(fingerprint, fpEntry{key, fmt.Sprint(value)})
}

const fingerprintHeading = "## Reproducible counters"

func writeFingerprint(w func(string, ...any)) {
	w("\n%s\n\n", fingerprintHeading)
	w("These depend on the algorithm, the feed and the seed -- not on the\n")
	w("machine -- so they are identical on any run and on any laptop. Every\n")
	w("other number above moves with the hardware. `make bench-check`\n")
	w("regenerates the report and fails if any of these changed, which is how\n")
	w("this file is stopped from going stale against its own generator.\n\n")
	w("| counter | value |\n|---|---|\n")
	for _, e := range fingerprint {
		w("| %s | %s |\n", e.key, e.value)
	}
	w("\n")
}

// parseFingerprint reads the counters back out of a generated report.
func parseFingerprint(markdown string) ([]fpEntry, error) {
	i := strings.Index(markdown, fingerprintHeading)
	if i < 0 {
		return nil, fmt.Errorf("no %q section: the report predates this check, so regenerate it with `make bench`", fingerprintHeading)
	}
	var out []fpEntry
	for _, line := range strings.Split(markdown[i:], "\n") {
		line = strings.TrimSpace(line)
		if !strings.HasPrefix(line, "|") {
			// The table ends at the first non-table line after it starts.
			if len(out) > 0 {
				break
			}
			continue
		}
		cells := strings.Split(strings.Trim(line, "|"), "|")
		if len(cells) != 2 {
			continue
		}
		key := strings.TrimSpace(cells[0])
		value := strings.TrimSpace(cells[1])
		// Skip the header row and its separator.
		if key == "counter" || strings.HasPrefix(key, "---") {
			continue
		}
		out = append(out, fpEntry{key, value})
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("the %q section is empty", fingerprintHeading)
	}
	return out, nil
}

// diffFingerprints reports every difference in human terms. It returns every
// difference rather than the first, because a feed rebuild changes many at
// once and seeing one of them at a time would be a poor way to find out.
func diffFingerprints(committed, fresh []fpEntry) []string {
	index := func(es []fpEntry) map[string]string {
		m := make(map[string]string, len(es))
		for _, e := range es {
			m[e.key] = e.value
		}
		return m
	}
	was, now := index(committed), index(fresh)

	keys := make([]string, 0, len(was)+len(now))
	seen := map[string]bool{}
	for _, e := range append(append([]fpEntry{}, committed...), fresh...) {
		if !seen[e.key] {
			seen[e.key] = true
			keys = append(keys, e.key)
		}
	}
	sort.Strings(keys)

	var diffs []string
	for _, k := range keys {
		w, okW := was[k]
		n, okN := now[k]
		switch {
		case !okW:
			// A new counter means the harness grew a section the committed
			// report has never seen -- exactly the staleness this catches.
			diffs = append(diffs, fmt.Sprintf("%s: not in the committed report, now %s", k, n))
		case !okN:
			diffs = append(diffs, fmt.Sprintf("%s: was %s, no longer measured", k, w))
		case w != n:
			diffs = append(diffs, fmt.Sprintf("%s: was %s, now %s", k, w, n))
		}
	}
	return diffs
}

// sprintf exists so tests can drive writeFingerprint with a plain collector.
func sprintf(format string, args ...any) string { return fmt.Sprintf(format, args...) }
