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

## Quickstart

Phase 1 needs only Python 3.12+ and the standard library; Phase 2 adds osmnx
in a local venv.

```bash
make fetch      # download raw sources into data/raw/
make gtfs       # build the feed into data/gtfs/
make footpaths  # derive walking transfers (needs the venv; downloads OSM)
make gtfs       # rebuild so transfers.txt picks the footpaths up
make test       # 134 offline tests
make report     # show the build's coverage + problem report
```

Phase 1 needs no dependencies. `make footpaths` creates a venv and installs
osmnx on first run.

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
