# Learning notes

What each phase taught, and the questions an interviewer is likely to ask
about it. Written to be re-read before an interview, so the answers are here
too — but the point is to be able to reconstruct them, not recite them.

---

# Phase 1 — Data investigation and the GTFS pipeline

## Concepts

### GTFS, in one page
A transit feed is a set of CSV files with foreign keys between them:

| file | one row is | key relationships |
|---|---|---|
| `agency.txt` | the operator | — |
| `stops.txt` | a place you can board | — |
| `routes.txt` | a named group of trips | → `agency_id` |
| `trips.txt` | one vehicle running once | → `route_id`, `service_id` |
| `stop_times.txt` | one trip calling at one stop | → `trip_id`, `stop_id` |
| `calendar.txt` | which days a `service_id` runs | — |
| `transfers.txt` | how changing between stops works | → `stop_id` |

The shape to internalise: `stop_times` is the big table (53,117 rows here),
and it is where a router spends its time. Everything else is small.

Two conventions that matter:
- **Times can exceed 24:00.** A trip departing 23:58 and arriving 01:40 is
  written `23:58:00` → `25:40:00`, not wrapped. Times are relative to the
  *service day*, not the clock.
- **`stop_sequence` defines order**, not the times. It must increase along the
  trip; gaps are allowed but we emit 1..n.

### Why a timetable router is not a graph shortest-path problem
Walking is time-independent: an edge costs the same whenever you arrive.
Transit is not — arriving at Andheri at 08:59 versus 09:01 can change your
journey by twenty minutes, because you catch a different train. So the cost of
an "edge" depends on *when you get there*, which is why plain Dijkstra over a
static graph is the wrong model and RAPTOR/time-dependent Dijkstra exist.
Phase 3 implements both.

### Transposing station-major data into trip-major
The source stores a day station-by-station: `local/W/ANDHERI` is a flat array
of 4-byte records, one per train calling there. GTFS wants the inverse. The
transposition is: read every station file, group records by train id, then put
each train's calls in travel order. That grouping is the whole job of
`pipeline/clean/trips.py`.

### Bit-packing
Each stop record is 4 bytes carrying a train id, a time, a platform and a
platform side. Time and train id share a byte: 12 bits each.

```
train_seq = b2 | ((b1 & 0x0F) << 8)        # low 8 bits + 4 high bits
minutes   = (b0 << 4) | ((b1 & 0xF0) >> 4) # high 8 bits + 4 low bits
```

12 bits holds 0–4095, so minutes could express 68 hours — but this source
never uses the headroom, which is exactly why times wrap at midnight and have
to be un-wrapped.

### Data provenance as an engineering concern
Three sources, three different problems: one had no licence but complete data,
one had a clean licence but was unreachable by script, one was openly licensed
and complete only for geometry. The design response was to **narrow the
dependency**: take only the timetable from the proprietary source, take
geometry from OpenStreetMap, and use each to validate the other. The 39 m
median agreement between them is what makes either trustworthy.

## Things that were not obvious until the data was examined

1. **Times wrap at midnight.** 93 trips cross it. The source stores `100` for
   01:40; GTFS needs `25:40:00`.
2. **186 trains are listed twice.** Through services appear in both lines'
   indexes under one train number. Emitting both creates a phantom trip and
   lets a router "transfer" from a train to itself.
3. **Branch lines break index ordering.** The Harbour index concatenates two
   branches, so a trip's station-index sequence can fall and then rise.
4. **Multi-line stations have one coordinate.** Dadar Western and Dadar Central
   are the same point, so an interchange there is a transfer *time*, not a walk.
5. **Day validity is prose**, in six different spellings, including one
   positive restriction (`Sunday Only`) that inverts the usual logic.
6. **Stale duplicate station files** ship alongside the real ones (985 records
   across five files) and must be dropped, not merged.

## Mistakes worth remembering

**A circular test.** The first investigation concluded that every
ordering anomaly was a midnight crossing. The test ordered stops by station
index, applied the un-wrap, then checked monotonicity — but the un-wrap
*forces* monotonicity by construction, so the check could never fail. The real
cause was branch crossing, and it only surfaced because an independent
validation gate (`implausible_trip_duration`) flagged trips "lasting" ten days.

Lesson: a test whose assertion is guaranteed by the transformation it is
testing proves nothing. Validate against something the transformation does not
control — here, physical plausibility.

**Counting before filtering.** The first coverage numbers included the stale
duplicate station files, overstating `stop_times` by 985. Count what you will
actually use.

## Likely interview questions

**Why build a GTFS feed instead of querying the timetable directly?**
GTFS is the input format every timetable routing algorithm in the literature
assumes, so it decouples data acquisition from routing: the pipeline can change
source entirely and the Go engine never changes. It also makes the data
testable on its own, and gives the project a second deliverable.

**How do you store times past midnight, and why not just wrap?**
As minutes past the service day's midnight, emitted as `25:40:00`. Wrapping
makes a trip appear to travel backwards in time, which breaks the monotonicity
every router relies on, and makes "the last train" unrepresentable.

**You found the same train listed on two lines. How did you detect and fix it?**
Grouped all trips by official train number and found 186 numbers on two
different lines. The longer listing is the complete run and the shorter is a
subset kept for the other line's station boards, so I merge them, keep the
longer stop sequence, verify the times agree on shared stops, and intersect
the day restrictions so the stricter one wins.

**Why not model Dadar Western and Dadar Central as separate stops?**
Because the data has one coordinate for Dadar, so the two platforms would have
identical positions and any computed footpath between them would be 0 m. A
minimum transfer time expresses the real cost (about 8 minutes across a
crowded footbridge) without inventing geometry. If per-platform coordinates
appeared, I would switch to parent stations — it is the one modelling choice
that would ripple into the router.

**How do you avoid silently merging two different stations?**
Three layers. Deterministic normalisation handles spelling and punctuation.
A hand-verified `aliases.csv` records every judgement call with its distance
evidence. Fuzzy matching only ever *prints suggestions*. On top of that, every
accepted match is checked against an independent coordinate, and a
disagreement over 400 m is refused — so a wrong alias fails the build instead
of relocating a station.

**Your feed has no Sunday service. Isn't that a gap?**
It is, and a deliberate one. The source's only day information is free text,
so a Sunday timetable could only be derived by subtracting "not on Sunday"
trains from the weekday set. That produces a plausible-looking schedule that
is wrong, because the railways publish a genuinely different Sunday timetable.
Returning nothing is a better failure than returning a confident wrong answer.

**How would you know if the upstream data changed under you?**
The golden tests assert the headline numbers — 3,328 listings, 186 merges,
3,142 trips, 123 stations — and the structural invariants separately. If
upstream changes, the golden tests fail and tell me the data moved; if my code
breaks, the structural tests fail. Those are different signals and I want to
be able to tell them apart.

**Why no pandas?**
At 53k rows the operations are joins, sorts and a group-by that the standard
library expresses directly. Zero dependencies means the phase installs
nothing, runs anywhere, and every import is explainable. I would reach for
pandas when the data outgrows memory-at-a-glance or when I want its join and
reshape semantics — which is Phase 2, where osmnx and networkx earn their place.

## Read before Phase 2

- GTFS `transfers.txt`: `transfer_type` 0–3, and what `min_transfer_time`
  means for a router
- Dijkstra on a walk graph, and why footpaths must be **transitively closed**
  for RAPTOR's footpath relaxation to be correct
- osmnx basics: `graph_from_polygon`, `network_type="walk"`, projecting to a
  metric CRS before measuring anything
- Why RAPTOR needs footpaths between stops rather than a full street graph
