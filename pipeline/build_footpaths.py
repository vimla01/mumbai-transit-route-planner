#!/usr/bin/env python3
"""Derive station-to-station walking transfers from the OpenStreetMap walk network.

    .venv/bin/python -m pipeline.build_footpaths [--max-walk 1300]

Writes `data/derived/footpaths.csv`, which `build_gtfs.py` folds into
`transfers.txt`. Keeping it a separate cached artifact matters because the GTFS
build is seconds and must stay offline, while this reads the exported walking
network. One writer owns transfers.txt (build_gtfs); this produces its input.

ONE GRAPH, ONE ANSWER
---------------------
Footpaths used to be measured on eight small walk graphs downloaded just for
the station pairs that were close enough to matter, while the Go engine routed
street walking on the full network from `build_walk_graph.py`. Two graphs meant
two answers to the same question: a footpath baked into transfers.txt could
disagree with the engine's own A* about how far apart two stations are. Both
now read the same exported graph, so a walk is a walk wherever it is measured.
It also means this step downloads nothing.

WHY ONE DIJKSTRA PER STATION
----------------------------
A search from each station with a distance cutoff finds every station within
that cutoff in one expansion, so 123 searches replace a search per candidate
pair. The cutoff bounds the work: at 1.3 km a search settles a few hundred
nodes out of 60,000.

WHY TRANSITIVE CLOSURE
----------------------
RAPTOR relaxes footpaths once per round, and a round is a transfer. If A->B
and B->C are footpaths but A->C is not, walking A->B->C costs a whole extra
round, and RAPTOR reports it as a transfer the traveller never made. The
RAPTOR paper therefore requires the footpath set to be transitively closed.
Note that closure and a distance cap cannot both hold -- 600 m + 600 m exceeds
any 1 km cap -- so the set is closed exactly and long composed paths are
flagged rather than dropped. See docs/DATA_SOURCES.md 8.3.

WHY NOT DADAR
-------------
Dadar Western and Dadar Central share one coordinate in the source, so a walk
graph has nothing to compute between them: the path would be 0 m. Changing
line at a shared-name station is an intra-station transfer time instead, which
`build_gtfs.py` emits from `pipeline/transfer_times.csv`. See
docs/DATA_SOURCES.md 4.3.
"""
from __future__ import annotations

import argparse
import csv
import logging
import math
import sys
from dataclasses import dataclass
from pathlib import Path

from .clean import walkgraph
from .clean.names import haversine_m, read_csv_rows
from .fetch import sources
from .report import RunReport

log = logging.getLogger("lokal.pipeline.footpaths")

#: Walking speed used to turn metres into seconds. Must match
#: router/internal/walk.WalkSpeedKMPH, or a 400 m station footpath and a 400 m
#: street walk would take different times inside one journey.
WALK_SPEED_KMPH = 4.5

#: Keep a directly routed footpath only if the walk is at most this long.
#:
#: Mumbai's rail corridors are pedestrian barriers -- crossable only at a
#: bridge -- so walking distance runs 1.1x to 3.2x the straight line
#: (docs/DATA_SOURCES.md 8.1). At 1000 m only two interchanges qualified, and
#: real ones such as Matunga to Matunga Road (367 m apart, 1178 m on foot)
#: fell outside. 1300 m admits them while still describing a walk somebody
#: would actually make: about 17 minutes.
FOOTPATH_MAX_WALK_M = 1300.0

#: Geometric pre-filter for the report of what we expect to find. Straight-line
#: distance is a lower bound on walking distance, so a pair outside this can
#: never be inside the walking cap.
CANDIDATE_MAX_STRAIGHT_M = 1300.0

#: If a station is further than this from the nearest walkable node, the walk
#: network near it is too sparse to trust and it is skipped rather than guessed.
SNAP_MAX_M = 400.0

#: A closed footpath longer than this is a chain of hops nobody would walk; it
#: is kept, because closure must be complete, but flagged.
CLOSURE_SANITY_M = 2500.0

DERIVED_DIR = sources.REPO_ROOT / "data" / "derived"
FOOTPATHS_CSV = DERIVED_DIR / "footpaths.csv"


@dataclass(frozen=True)
class Station:
    stop_id: str
    name: str
    lat: float
    lon: float

    @property
    def pos(self) -> tuple[float, float]:
        return (self.lat, self.lon)


def load_stops(gtfs_dir: Path) -> list[Station]:
    """Read the stops the GTFS build produced."""
    path = gtfs_dir / "stops.txt"
    if not path.exists():
        raise FileNotFoundError(
            f"{path} not found -- run `make gtfs` first; footpaths are derived "
            f"from the stops in the feed."
        )
    out = []
    with open(path, newline="", encoding="utf-8") as fh:
        for row in csv.DictReader(fh):
            out.append(
                Station(
                    stop_id=row["stop_id"],
                    name=row["stop_name"],
                    lat=float(row["stop_lat"]),
                    lon=float(row["stop_lon"]),
                )
            )
    return out


def candidate_pairs(
    stations: list[Station], limit: float = CANDIDATE_MAX_STRAIGHT_M
) -> list[tuple[Station, Station, float]]:
    """Station pairs close enough in a straight line to be worth routing."""
    out = []
    for i in range(len(stations)):
        for j in range(i + 1, len(stations)):
            a, b = stations[i], stations[j]
            d = haversine_m(a.pos, b.pos)
            if d <= limit:
                out.append((a, b, d))
    return sorted(out, key=lambda t: t[2])


def walk_seconds(metres: float) -> int:
    """Metres -> whole seconds at WALK_SPEED_KMPH, rounded up.

    >>> walk_seconds(0)
    0
    >>> walk_seconds(1000)  # 1 km at 4.5 km/h = 800 s
    800
    """
    return math.ceil(metres / (WALK_SPEED_KMPH * 1000 / 3600))


def transitive_closure(
    direct: dict[tuple[str, str], float], report: RunReport | None = None
) -> dict[tuple[str, str], tuple[float, int, int]]:
    """Close the footpath set under composition (Floyd-Warshall).

    Returns {(from, to): (metres, seconds, hops)}. `hops` is 1 for a directly
    routed footpath and higher for one implied by walking via another station.

    WHY THIS MINIMISES SECONDS AND NOT METRES
    The obvious version closes over metres and converts the total to seconds
    once at the end, which is the more accurate physical estimate. It is also
    inconsistent with the engine, and that matters more.

    The router has two ways to relax footpaths: scan this closed set, or run a
    Dijkstra over the direct edges only (raptor.FootpathStrategy). The second
    one sums per-edge `walk_seconds`, each of which is rounded UP. Closing over
    metres and rounding once therefore produces a closure entry up to one
    second per hop FASTER than any actual chain of direct edges -- the feed
    would be promising a walk quicker than the legs it is made of, and the two
    strategies would disagree on 138 of 1000 queries. Measured, not supposed.

    Closing over the rounded seconds makes the closure exactly what the
    direct edges compose to, so the two representations agree by construction.
    The cost is at most a couple of seconds of pessimism on a multi-hop walk.

    Metres are carried along the chosen path for reporting, so `walk_metres`
    still describes the route the time belongs to.
    """
    nodes = sorted({n for pair in direct for n in pair})
    secs: dict[str, dict[str, int]] = {a: {} for a in nodes}
    dist: dict[str, dict[str, float]] = {a: {} for a in nodes}
    hops: dict[str, dict[str, int]] = {a: {} for a in nodes}
    for (a, b), m in direct.items():
        secs[a][b] = walk_seconds(m)
        dist[a][b] = m
        hops[a][b] = 1

    for k in nodes:
        for i in nodes:
            if k not in secs[i]:
                continue
            for j, kj in secs[k].items():
                if i == j:
                    continue
                through = secs[i][k] + kj
                if through < secs[i].get(j, math.inf):
                    secs[i][j] = through
                    dist[i][j] = dist[i][k] + dist[k][j]
                    hops[i][j] = hops[i][k] + hops[k][j]

    out: dict[tuple[str, str], tuple[float, int, int]] = {}
    for a in nodes:
        for b, t in secs[a].items():
            m = dist[a][b]
            out[(a, b)] = (m, t, hops[a][b])
            if m > CLOSURE_SANITY_M and report:
                report.warn(
                    "footpaths",
                    "closure_footpath_very_long",
                    f"{a} -> {b} is {m:.0f} m over {hops[a][b]} hop(s); kept because "
                    f"RAPTOR needs a closed footpath set",
                )
    return out


def build(
    gtfs_dir: Path | None = None,
    report: RunReport | None = None,
    max_walk_m: float = FOOTPATH_MAX_WALK_M,
    dry_run: bool = False,
) -> RunReport:
    report = report or RunReport()
    gtfs_dir = gtfs_dir or sources.GTFS_DIR

    stations = load_stops(gtfs_dir)
    report.count("footpaths", "stations_considered", len(stations))

    pairs = candidate_pairs(stations, max(CANDIDATE_MAX_STRAIGHT_M, max_walk_m))
    report.count("footpaths", "candidate_pairs_within_straight_line_limit", len(pairs))
    log.info(
        "%d station pairs are within %.0f m in a straight line, so at most that "
        "many can be within %.0f m on foot",
        len(pairs), max(CANDIDATE_MAX_STRAIGHT_M, max_walk_m), max_walk_m,
    )
    if dry_run:
        for a, b, d in pairs:
            log.info("  %-24s %-24s %6.0f m straight", a.stop_id, b.stop_id, d)
        return report

    graph = walkgraph.load(gtfs_dir)
    report.count("footpaths", "walk_graph_nodes", len(graph))
    report.count("footpaths", "walk_graph_edges", graph.num_edges)
    index = walkgraph.NodeIndex(graph)

    # Snap every station once.
    node_of: dict[str, int] = {}
    snap_of: dict[str, float] = {}
    for st in stations:
        hit = index.nearest(st.lat, st.lon, SNAP_MAX_M)
        if hit is None:
            report.warn(
                "footpaths",
                "station_not_on_walk_network",
                f"{st.stop_id} has no walkable node within {SNAP_MAX_M:.0f} m; "
                f"it can have no footpaths",
            )
            continue
        node_of[st.stop_id], snap_of[st.stop_id] = hit
        report.count("footpaths", "stations_snapped")

    # One bounded Dijkstra per station finds every station within the cap.
    by_node = {node: stop_id for stop_id, node in node_of.items()}
    direct: dict[tuple[str, str], float] = {}
    for st in stations:
        source = node_of.get(st.stop_id)
        if source is None:
            continue
        # The cutoff allows for the snap at both ends, so a pair is not lost
        # because each station sits a few metres off the carriageway.
        reach = walkgraph.dijkstra(graph, source, max_walk_m + 2 * SNAP_MAX_M)
        for node, metres in reach.items():
            other = by_node.get(node)
            if other is None or other == st.stop_id:
                continue
            total = metres + snap_of[st.stop_id] + snap_of[other]
            if total <= max_walk_m:
                key = (st.stop_id, other)
                if total < direct.get(key, math.inf):
                    direct[key] = total

    report.count("footpaths", "direct_footpaths_routed", len(direct))

    closed = transitive_closure(direct, report)
    report.count("footpaths", "footpaths_after_closure", len(closed))
    report.count("footpaths", "footpaths_added_by_closure", len(closed) - len(direct))

    DERIVED_DIR.mkdir(parents=True, exist_ok=True)
    by_id = {s.stop_id: s for s in stations}
    rows = []
    for (a, b), (metres, seconds, hops) in sorted(closed.items()):
        straight = haversine_m(by_id[a].pos, by_id[b].pos)
        rows.append(
            {
                "from_stop_id": a,
                "to_stop_id": b,
                "walk_metres": round(metres, 1),
                "walk_seconds": seconds,
                "hops": hops,
                "straight_line_metres": round(straight, 1),
            }
        )
        # A walking route can never be shorter than the straight line.
        if metres < straight - 1.0:
            report.error(
                "footpaths",
                "walk_shorter_than_straight_line",
                f"{a} -> {b}: walk {metres:.1f} m < straight {straight:.1f} m",
            )

    with open(FOOTPATHS_CSV, "w", newline="", encoding="utf-8") as fh:
        writer = csv.DictWriter(
            fh,
            fieldnames=["from_stop_id", "to_stop_id", "walk_metres", "walk_seconds",
                        "hops", "straight_line_metres"],
        )
        writer.writeheader()
        writer.writerows(rows)
    log.info("wrote %d footpaths to %s", len(rows), FOOTPATHS_CSV)
    return report


def load_footpaths(path: Path | None = None) -> list[dict[str, str]]:
    """Read the cached footpaths, or an empty list if they have not been built."""
    path = path or FOOTPATHS_CSV
    if not path.exists():
        return []
    return read_csv_rows(path)


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Derive walking transfers from OSM.")
    ap.add_argument("--max-walk", type=float, default=FOOTPATH_MAX_WALK_M,
                    metavar="METRES",
                    help=f"longest walking transfer to keep (default {FOOTPATH_MAX_WALK_M:.0f})")
    ap.add_argument("--dry-run", action="store_true",
                    help="list candidate pairs without routing them")
    ap.add_argument("--gtfs", type=Path, default=None)
    ap.add_argument("-v", "--verbose", action="store_true")
    args = ap.parse_args(argv)

    logging.basicConfig(
        level=logging.DEBUG if args.verbose else logging.INFO,
        format="%(levelname)-7s %(name)s: %(message)s",
    )
    try:
        report = build(args.gtfs, max_walk_m=args.max_walk, dry_run=args.dry_run)
    except walkgraph.WalkGraphMissing as exc:
        log.error("%s", exc)
        return 2
    print(report.render())
    if not report.ok:
        log.error("footpath build FAILED with %d error(s)", len(report.errors))
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
