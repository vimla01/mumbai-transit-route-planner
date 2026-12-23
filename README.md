# Lokal — Mumbai Transit Route Planner

A multimodal public-transport route planner for Mumbai, with the data pipeline
and the routing algorithms built from scratch. No Google Maps Directions API.

Mumbai has no official open transit feed. Lokal converts scattered
community and government sources into a clean GTFS feed, then routes on top of
it with RAPTOR and time-dependent Dijkstra written by hand in Go.

> **Unofficial and unaffiliated.** Not connected to Indian Railways, Western
> Railway, Central Railway, Mobond or m-Indicator. Schedule data only — there
> is no live running information. Do not rely on it to catch a train.

## Status

| phase | scope | state |
|---|---|---|
| 1 | Data investigation + GTFS pipeline | **done** |
| 2 | Footpaths from the OSM walk graph | **done** |
| 3 | Router core: RAPTOR + TD-Dijkstra oracle | next |
| 4 | First/last mile: spatial index + A* | not started |
| 5 | REST API (Go, chi) | not started |
| 6 | Benchmarks | not started |
| 7 | React + Leaflet frontend | not started |

## What Phase 1 produces

A GTFS feed in `data/gtfs/` covering the Mumbai suburban network:

| | |
|---|---|
| stops | 123 stations (Western, Central, Harbour, Trans-Harbour, Nerul–Uran) |
| routes | 9 (line × slow/fast/semi-fast, plus flagged long-distance) |
| trips | 3,141 (3,142 physical trains, 1 excluded as Sunday-only) |
| stop_times | 53,095 |
| calendar | 4 weekday services — **no Sunday service**, deliberately |
| transfers | 127 — 123 same-station interchange times + 4 walking footpaths |

## What Phase 3 produces

A routing engine in Go (standard library only) that reads nothing but the
files in `data/gtfs/`:

| | |
|---|---|
| RAPTOR | round-based earliest arrival, marked stops, target pruning, max 5 rounds |
| Pareto set | fastest vs fewest changes, on (arrival time, number of trips) |
| TD-Dijkstra | Dijkstra over a time-expanded graph, used as the correctness oracle |
| journeys | per-leg board/alight stops, times, train number, intermediate stops, walk legs |

The loader regroups the feed's 9 GTFS routes into **375 RAPTOR routes** by
stop pattern, because RAPTOR needs one stop sequence per route and a fast
local serves a different stop set from a slow one.

```
$ make route FROM=ANDHERI TO=CSMT AT=09:00

option 1: depart 09:02:00, arrive 09:48:00 (46m, 0 transfers)
    train 46m  ANDHERI 09:02:00 -> CSMT 09:48:00  [98724 Csmt, slow]
option 2: depart 09:03:00, arrive 09:44:00 (41m, 1 transfer)
    train 16m  ANDHERI 09:03:00 -> DADAR 09:19:00  [90238 Churchgate, fast]
    train 15m  DADAR 09:29:00 -> CSMT 09:44:00     [95310 Csmt, fast]

oracle: TD-Dijkstra arrival 09:44:00; RAPTOR best 09:44:00  AGREE
```

Correctness is established by a cross-check, not by self-assertion: 1,000
seeded random queries must give RAPTOR the same earliest arrival as the
independently written time-dependent Dijkstra (`make oracle`).

## What Phase 4 produces

Door-to-door routing from any coordinate, not just station to station:

| | |
|---|---|
| spatial index | uniform grid, exact k-nearest-within-radius by ring expansion |
| walk graph | OSM pedestrian network around every station, as flat CSR arrays |
| A\* | haversine heuristic; cross-checked against plain Dijkstra on the same graph |
| multi-source RAPTOR | every nearby station fed in as a round-0 label with its own walking offset |

```
$ make door FROM=19.0280,72.8370 TO=18.9340,72.8270

option 1: depart 09:00:00, arrive ...
    walk   origin -> DADAR
    train  DADAR -> CHURCHGATE
    walk   CHURCHGATE -> destination
```

The nearest station is often the wrong one — an address between Parel and
Lower Parel is metres from both, but they are on different lines. So every
station within reach is handed to RAPTOR with its real walking time and the
search picks.

## What Phase 5 produces

A read-only JSON API over the same engine (`make serve`):

```
GET /health                                   what is loaded
GET /stops                                    every station
GET /route?from=&to=&depart=&day=             Pareto journeys, door to door
```

`from` and `to` take either `lat,lng` or a stop id, so the front end can send
coordinates while a human types `ANDHERI`. Errors carry a stable `code`, a
human `message` and the `request_id` that also appears in the logs. A valid
query with no answer is a 200 with an empty list and a note, not a 404.

The feed and walking network are immutable after load, so one `Planner` is
shared across all requests with no lock; per-request scratch comes from
`sync.Pool`. A `-race` test fires 64 overlapping requests to back that.

## Quickstart

Phase 1 needs only Python 3.12+ and the standard library; Phase 2 adds osmnx
in a local venv.

```bash
make fetch      # download raw sources into data/raw/
make gtfs       # build the feed into data/gtfs/
make footpaths  # derive walking transfers (needs the venv; downloads OSM)
make gtfs       # rebuild so transfers.txt picks the footpaths up
make walkgraph  # export the OSM walking network (slow: downloads)
make test       # Python + Go test suites
make route      # route Andheri -> CSMT and cross-check against the oracle
make oracle     # 1000 seeded queries: RAPTOR vs TD-Dijkstra
make door       # door-to-door routing between two coordinates
make bench-walk # A* vs Dijkstra on the walking network
make serve      # run the REST API on :8080
make report     # show the build's coverage + problem report
```

Phase 1 needs no dependencies and Phase 3 needs only Go 1.24+.
`make footpaths` creates a venv and installs osmnx on first run.

`make help` lists every target.

## How it works

```
data/raw/mumbaidb.zip ──┐
                        ├─> decode ─> assemble trips ─> resolve stations ─> validate ─> data/gtfs/*.txt
data/raw/osm/*.json ────┘
```

Footpaths between nearby stations are derived separately from the
OpenStreetMap walk network and cached, because that step downloads road data
while the feed build is offline and fast.

The timetable source is a custom binary format, stored station-by-station;
GTFS wants it trip-by-trip. The pipeline transposes it, un-wraps times that
run past midnight, and merges the 186 through-services that the source lists
twice under one train number. Station coordinates come from OpenStreetMap,
cross-checked against the source's own coordinates.

Reading guide:

- [docs/DATA_SOURCES.md](docs/DATA_SOURCES.md) — every source, its licence, its
  coverage, and five data-quality findings that shaped the design
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — module layout and the design
  decisions, with the reasoning
- [docs/LEARNING.md](docs/LEARNING.md) — the concepts, and the interview
  questions this phase should prepare you to answer

## Data and licensing

Generated and downloaded data are **not committed**; `make fetch` rebuilds
them. The train timetable originates from a proprietary third-party
compilation, so it is regenerated at build time and never enters this
repository. Station geometry and the walk network come from OpenStreetMap,
© OpenStreetMap contributors, available under the
[ODbL](https://opendatacommons.org/licenses/odbl/).

Code in this repository is the author's own work. See
[docs/DATA_SOURCES.md §5](docs/DATA_SOURCES.md) for the full licence table.
