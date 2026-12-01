# Architecture

## Principle

The pipeline and the routing engine are separate programs that share nothing
but files. The pipeline writes versioned GTFS into `data/gtfs/`; the Go engine
reads only those files. Updating a timetable must never require touching Go
code, and no transit route is ever hardcoded anywhere.

```
  sources                 pipeline (Python)                    engine (Go)
  ───────                 ─────────────────                    ───────────
  mumbaidb.zip  ──┐
                  ├──> fetch ─> decode ─> trips ─> match ─> validate ─> write ──> data/gtfs/*.txt ──> load ─> RAPTOR / TD-Dijkstra ─> REST
  OSM Overpass  ──┘                                                                                      │
  OSM walk graph ───────────────> footpaths (Phase 2) ──────────────────────> transfers.txt ──────────────┘
```

## Module layout

| module | responsibility |
|---|---|
| `pipeline/fetch/sources.py` | every URL and on-disk path, in one place |
| `pipeline/fetch/download.py` | fetching, with validation at the boundary |
| `pipeline/mumbaidb.py` | the binary format: index + 4-byte stop records |
| `pipeline/clean/notes.py` | free text → structured service attributes |
| `pipeline/clean/trips.py` | transpose, un-wrap midnight, join through-services |
| `pipeline/clean/names.py` | station name matching and coordinate resolution |
| `pipeline/build_gtfs.py` | orchestration, validation gates, GTFS writing |
| `pipeline/report.py` | the structured run report |
| `pipeline/aliases.csv` | hand-verified name aliases, with provenance |
| `pipeline/transfer_times.csv` | per-station interchange times |

Each stage is a pure function of its inputs plus a `RunReport`, so each is
testable alone. `pipeline/tests/fixtures.py` can *encode* a synthetic
`mumbaidb.zip`, which is why 103 tests run offline in under a second.

## Decisions, and why

### Errors are collected, then the build fails once
A pipeline that raises on the first bad row tells you nothing about the next
fifty. Every stage appends to a `RunReport`; the orchestrator prints the whole
picture and exits non-zero if anything is an error. This still fails loudly —
it just tells you everything first. The split is deliberate:

- **error** — the feed is wrong, the build must fail
- **warning** — suspicious but usable
- **count** — a fact for the coverage report

Both real bugs found so far surfaced as *warnings* first (a `Sunday Only` note
and `Nandurbar - Mumbai Exp` in the unparsed-fragment tally), which is the
design working.

### Stops are station-level, not per-platform
One stop per station name, 123 of them. The source gives a single coordinate
per station even where two lines meet — Dadar Western and Dadar Central are the
same point — so modelling per-line platforms would mean inventing coordinates.
Interchanges are therefore a **minimum transfer time** at the stop
(`transfers.txt` type 2) rather than a walkable path. Phase 2 adds genuine
footpaths between *differently named* nearby stations (Parel ↔ Prabhadevi,
355 m) where a walk graph has something real to compute.

Revisit this if per-platform coordinates ever become available; the stop model
is the one thing here that would ripple into the Go loader.

### Travel order comes from the clock, not the station index
The tempting approach — order a trip's calls by their position in the line's
station list — is wrong on branches. The Harbour index concatenates two
branches meeting at Vadala Road (index 7): 8–17 run to Goregaon, 18–34 to
Panvel. Train 98902 runs Goregaon(17) → Vadala Road(7) → GTB Nagar(18) →
Panvel(34), so its index sequence falls then rises, and sorting by index
interleaves the branches into a trip that teleports.

So we order by time, and handle the clock's single failure — the midnight wrap
— by rotating at the largest gap between consecutive calls. On a wrapped trip
that gap is roughly a day; on a normal trip it is a few minutes.

### Fuzzy matching may only suggest
A wrong station match does not raise an error, it quietly moves a station and
produces absurd journeys. So deterministic normalisation does the easy work,
`aliases.csv` records human sign-off for the rest, and `suggest_aliases` prints
candidates for review. There is no automatic fuzzy merge. Every accepted alias
is additionally checked against the source's own coordinate, and a match more
than 400 m away is refused outright.

### No pandas in Phase 1
At 53k rows the transforms are joins, sorts and a group-by. The standard
library expresses them directly, the whole phase installs nothing, and every
import is explainable. `requirements.txt` keeps `osmnx`/`networkx` ready for
Phase 2, where genuine graph and geospatial work begins.

### Weekday services only
The suburban lines ship one dataset whose only day information is free text.
A Sunday timetable derived by subtracting "not on Sunday" trains would look
plausible and be wrong — the railways publish a genuinely different Sunday
schedule. A Sunday query returning nothing is the honest answer. Calendar
services are keyed on each train's actual running-day set, so a
"Not on Thursday & Friday" train gets its own entry instead of being rounded
to a convenient one.

Known gap: public holidays are not modelled. Trains whose note mentions
holidays carry `lokal_holiday_sensitive=1` so the limitation is visible.

### Long-distance trains are flagged, not dropped
Mobond's Western index includes 21 expresses, MEMUs and shuttles. They call at
suburban stations but are not locals and some need a reservation. They get
their own route with `lokal_is_suburban=0`: the router can filter them in
Phase 3, and keeping flagged data is reversible where deleting it is not.

## Note for Phase 3 (the Go loader)

`route_id` is **not** a RAPTOR route. Trips on `W-FAST` have different halt
patterns (`F-Adh` calls at Andheri, plain `F` does not), and RAPTOR requires
that every trip on a route share one stop sequence. The loader must group trips
into RAPTOR routes by **identical stop sequence**, then sort each group by
departure time. Expect noticeably more RAPTOR routes than the 9 GTFS routes.

Non-standard columns are prefixed `lokal_`. GTFS consumers ignore unknown
fields, so the feed stays valid while carrying what the router needs.
