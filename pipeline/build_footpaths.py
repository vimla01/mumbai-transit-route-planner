#!/usr/bin/env python3
"""Derive station-to-station walking transfers from the OpenStreetMap walk network.

    .venv/bin/python -m pipeline.build_footpaths [--dry-run] [--force]

Writes `data/derived/footpaths.csv`, which `build_gtfs.py` folds into
`transfers.txt`. Keeping it as a separate cached artifact matters because this
step is the only expensive one in the pipeline -- it downloads road network
from Overpass -- while the GTFS build is seconds. One writer owns
transfers.txt (build_gtfs); this module only produces its input.

WHY ONLY SOME PAIRS
-------------------
We want every station pair within 1 km *walking*. Straight-line distance is a
lower bound on walking distance, so any such pair is also within 1 km
straight-line. That makes a cheap geometric filter provably lossless: we only
build walk graphs around pairs within `CANDIDATE_MAX_STRAIGHT_M`, which is a
handful of clusters rather than all of Mumbai.

WHY TRANSITIVE CLOSURE
----------------------
RAPTOR relaxes footpaths once per round, and a round is a transfer. If
A->B and B->C are footpaths but A->C is not, then walking A->B->C would cost a
whole extra round, and RAPTOR would report it as an extra *transfer* even
though the traveller never boarded a train. The RAPTOR paper therefore
requires the footpath set to be transitively closed. The footpath graph here is
tiny, so we close it exactly and record how many hops each entry came from.

WHY NOT DADAR
-------------
Dadar Western and Dadar Central share one coordinate in the source, so a walk
graph has nothing to compute between them: the path would be 0 m. Changing
line at a shared-name station is an intra-station transfer time instead, which
`build_gtfs.py` emits from `pipeline/transfer_times.csv`. See
docs/DATA_SOURCES.md §4.3.
"""
from __future__ import annotations

import argparse
import csv
import logging
import math
import sys
from dataclasses import dataclass
from pathlib import Path

from .clean.names import haversine_m, read_csv_rows
from .fetch import sources
from .report import RunReport

log = logging.getLogger("lokal.pipeline.footpaths")

#: Walking speed used to turn metres into seconds. 4.5 km/h is a brisk-but-
#: realistic urban pace; it is a single constant so it can be tuned in one place.
WALK_SPEED_KMPH = 4.5

#: Geometric pre-filter. Straight-line distance is a lower bound on walking
#: distance, so this can never exclude a pair that is within
#: FOOTPATH_MAX_WALK_M on foot. The margin above that limit is slack for
#: street networks that wander.
CANDIDATE_MAX_STRAIGHT_M = 1200.0

#: Keep a direct footpath only if the walking route is at most this long.
FOOTPATH_MAX_WALK_M = 1000.0

#: How far beyond the stations a cluster's walk graph extends, so routes can
#: leave the straight line between two stations and come back.
GRAPH_BUFFER_M = 1500.0

#: If a station is further than this from the nearest walkable node, the walk
#: network near it is too sparse to trust and we refuse rather than guess.
SNAP_MAX_M = 300.0

#: A closed footpath longer than this is almost certainly a chain of hops that
#: nobody would walk; we keep it (closure must be complete) but flag it.
CLOSURE_SANITY_M = 2500.0

DERIVED_DIR = sources.REPO_ROOT / "data" / "derived"
FOOTPATHS_CSV = DERIVED_DIR / "footpaths.csv"
WALK_GRAPH_DIR = sources.RAW_DIR / "osm" / "walk"

METRES_PER_DEGREE_LAT = 111_320.0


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
    """Read the stops the Phase 1 build produced."""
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


def cluster(pairs: list[tuple[Station, Station, float]]) -> list[list[Station]]:
    """Group stations that are chained together by candidate pairs.

    One walk graph per cluster, rather than one per pair, so overlapping
    neighbourhoods are downloaded once.
    """
    parent: dict[str, str] = {}

    def find(x: str) -> str:
        parent.setdefault(x, x)
        while parent[x] != x:
            parent[x] = parent[parent[x]]
            x = parent[x]
        return x

    def union(x: str, y: str) -> None:
        rx, ry = find(x), find(y)
        if rx != ry:
            parent[rx] = ry

    by_id: dict[str, Station] = {}
    for a, b, _ in pairs:
        by_id[a.stop_id] = a
        by_id[b.stop_id] = b
        union(a.stop_id, b.stop_id)

    groups: dict[str, list[Station]] = {}
    for sid, st in by_id.items():
        groups.setdefault(find(sid), []).append(st)
    return [sorted(g, key=lambda s: s.stop_id) for g in groups.values()]


def padded_bbox(stations: list[Station], buffer_m: float) -> tuple[float, float, float, float]:
    """(west, south, east, north) around these stations, padded by buffer_m."""
    lats = [s.lat for s in stations]
    lons = [s.lon for s in stations]
    dlat = buffer_m / METRES_PER_DEGREE_LAT
    mid_lat = (min(lats) + max(lats)) / 2
    # A degree of longitude shrinks with latitude, so convert using cos(lat).
    dlon = buffer_m / (METRES_PER_DEGREE_LAT * max(math.cos(math.radians(mid_lat)), 0.01))
    return (min(lons) - dlon, min(lats) - dlat, max(lons) + dlon, max(lats) + dlat)


def bbox_area_km2(bbox: tuple[float, float, float, float]) -> float:
    west, south, east, north = bbox
    h = haversine_m((south, west), (north, west)) / 1000
    w = haversine_m((south, west), (south, east)) / 1000
    return h * w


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
) -> dict[tuple[str, str], tuple[float, int]]:
    """Close the footpath set under composition (Floyd-Warshall).

    Returns {(from, to): (metres, hops)}. `hops` is 1 for a directly routed
    footpath and higher for one implied by walking via another station --
    recorded so the feed can show where an entry came from.
    """
    nodes = sorted({n for pair in direct for n in pair})
    dist: dict[str, dict[str, float]] = {a: {} for a in nodes}
    hops: dict[str, dict[str, int]] = {a: {} for a in nodes}
    for (a, b), m in direct.items():
        dist[a][b] = m
        hops[a][b] = 1

    for k in nodes:
        for i in nodes:
            if k not in dist[i]:
                continue
            for j, kj in dist[k].items():
                if i == j:
                    continue
                through = dist[i][k] + kj
                if through < dist[i].get(j, math.inf):
                    dist[i][j] = through
                    hops[i][j] = hops[i][k] + hops[k][j]

    out: dict[tuple[str, str], tuple[float, int]] = {}
    for a in nodes:
        for b, m in dist[a].items():
            out[(a, b)] = (m, hops[a][b])
            if m > CLOSURE_SANITY_M and report:
                report.warn(
                    "footpaths",
                    "closure_footpath_very_long",
                    f"{a} -> {b} is {m:.0f} m over {hops[a][b]} hop(s); kept because "
                    f"RAPTOR needs a closed footpath set",
                )
    return out


def _nearest_graph_nodes(graph, stations: list[Station]) -> dict[str, tuple[int, float]]:
    """Snap each station to the nearest walkable node. -> {stop_id: (node, metres)}

    WHY hand-rolled: osmnx's own `nearest_nodes` needs scikit-learn to search an
    unprojected graph, or the graph to be reprojected first. A cluster graph has
    tens of thousands of nodes and we snap about thirty stations, so a
    vectorised haversine over the node coordinates is exact, instant, and saves
    a heavy dependency we would use for nothing else.
    """
    import numpy as np

    node_ids = list(graph.nodes)
    lats = np.fromiter((graph.nodes[n]["y"] for n in node_ids), dtype=float, count=len(node_ids))
    lons = np.fromiter((graph.nodes[n]["x"] for n in node_ids), dtype=float, count=len(node_ids))

    radius = 6371000.0
    out: dict[str, tuple[int, float]] = {}
    for st in stations:
        phi0 = math.radians(st.lat)
        phi = np.radians(lats)
        dphi = phi - phi0
        dlam = np.radians(lons - st.lon)
        h = np.sin(dphi / 2) ** 2 + math.cos(phi0) * np.cos(phi) * np.sin(dlam / 2) ** 2
        dist = 2 * radius * np.arcsin(np.sqrt(h))
        i = int(np.argmin(dist))
        out[st.stop_id] = (node_ids[i], float(dist[i]))
    return out


def build(
    gtfs_dir: Path | None = None,
    force: bool = False,
    dry_run: bool = False,
    report: RunReport | None = None,
    max_walk_m: float = FOOTPATH_MAX_WALK_M,
) -> RunReport:
    """Derive footpaths. `max_walk_m` caps how far a transfer may be walked.

    The cap matters more than it looks. Mumbai's rail corridors are pedestrian
    barriers -- you cross at a bridge -- so walking distance runs 1.1x to 3.2x
    the straight line. At the 1 km default, real interchanges such as Matunga
    (Central) to Matunga Road (Western), 367 m apart but 1,178 m on foot, fall
    outside it. Raising the cap admits them; it also admits longer walks the
    router may rank above a train. The measured numbers are in
    docs/DATA_SOURCES.md so the trade-off is made on evidence.
    """
    report = report or RunReport()
    # The geometric pre-filter is only lossless while it is at least as wide as
    # the walking cap, because straight-line distance is a lower bound.
    candidate_limit = max(CANDIDATE_MAX_STRAIGHT_M, max_walk_m)
    gtfs_dir = gtfs_dir or sources.GTFS_DIR

    stations = load_stops(gtfs_dir)
    report.count("footpaths", "stations_considered", len(stations))

    pairs = candidate_pairs(stations, candidate_limit)
    report.count("footpaths", "candidate_pairs_within_straight_line_limit", len(pairs))
    clusters = cluster(pairs)
    report.count("footpaths", "clusters", len(clusters))

    log.info(
        "%d candidate pairs across %d cluster(s)", len(pairs), len(clusters)
    )
    for idx, group in enumerate(sorted(clusters, key=lambda g: -len(g))):
        bbox = padded_bbox(group, GRAPH_BUFFER_M)
        log.info(
            "cluster %d: %d stations, bbox ~%.1f km2 (%s)",
            idx, len(group), bbox_area_km2(bbox),
            ", ".join(s.stop_id for s in group[:6]) + ("..." if len(group) > 6 else ""),
        )
    if dry_run:
        log.info("dry run: no graphs downloaded, no output written")
        return report

    # Imported here so the Phase 1 pipeline keeps working without the venv.
    import networkx as nx
    import osmnx as ox

    ox.settings.cache_folder = str(sources.RAW_DIR / "osm" / "osmnx_cache")
    ox.settings.use_cache = True
    WALK_GRAPH_DIR.mkdir(parents=True, exist_ok=True)

    direct: dict[tuple[str, str], float] = {}

    for idx, group in enumerate(sorted(clusters, key=lambda g: -len(g))):
        bbox = padded_bbox(group, GRAPH_BUFFER_M)
        cache = WALK_GRAPH_DIR / f"cluster_{idx:02d}.graphml"
        if cache.exists() and not force:
            log.info("cluster %d: loading cached walk graph %s", idx, cache.name)
            graph = ox.load_graphml(cache)
        else:
            log.info(
                "cluster %d: downloading walk network, bbox ~%.1f km2",
                idx, bbox_area_km2(bbox),
            )
            graph = ox.graph_from_bbox(
                bbox=bbox, network_type="walk", simplify=True, truncate_by_edge=True
            )
            ox.save_graphml(graph, cache)
        report.count("footpaths", f"cluster_{idx:02d}_graph_nodes", graph.number_of_nodes())

        # Snap each station to the nearest walkable node.
        nearest = _nearest_graph_nodes(graph, group)
        snapped: dict[str, int] = {}
        for st in group:
            node, snap_m = nearest[st.stop_id]
            if snap_m > SNAP_MAX_M:
                report.error(
                    "footpaths",
                    "station_too_far_from_walk_network",
                    f"{st.stop_id} is {snap_m:.0f} m from the nearest walkable node "
                    f"(limit {SNAP_MAX_M:.0f} m)",
                )
                continue
            snapped[st.stop_id] = node
            report.count("footpaths", "stations_snapped")

        # One Dijkstra per station over the cluster's walk graph. A cutoff
        # keeps it cheap; the margin above the limit is so a pair that is just
        # over the line still gets a measured distance for the report.
        by_node = {node: sid for sid, node in snapped.items()}
        for sid, node in snapped.items():
            lengths = nx.single_source_dijkstra_path_length(
                graph, node, cutoff=max_walk_m * 1.6, weight="length"
            )
            for other_node, metres in lengths.items():
                other = by_node.get(other_node)
                if other is None or other == sid:
                    continue
                if metres <= max_walk_m:
                    key = (sid, other)
                    if metres < direct.get(key, math.inf):
                        direct[key] = metres

    report.count("footpaths", "direct_footpaths_routed", len(direct))

    closed = transitive_closure(direct, report)
    report.count("footpaths", "footpaths_after_closure", len(closed))
    report.count(
        "footpaths",
        "footpaths_added_by_closure",
        len(closed) - len(direct),
    )

    DERIVED_DIR.mkdir(parents=True, exist_ok=True)
    by_id = {s.stop_id: s for s in stations}
    rows = []
    for (a, b), (metres, hops) in sorted(closed.items()):
        rows.append(
            {
                "from_stop_id": a,
                "to_stop_id": b,
                "walk_metres": round(metres, 1),
                "walk_seconds": walk_seconds(metres),
                "hops": hops,
                "straight_line_metres": round(haversine_m(by_id[a].pos, by_id[b].pos), 1),
            }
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

    # Sanity gate: a walking route can never be shorter than the straight line.
    for row in rows:
        if row["walk_metres"] < row["straight_line_metres"] - 1.0:
            report.error(
                "footpaths",
                "walk_shorter_than_straight_line",
                f"{row['from_stop_id']} -> {row['to_stop_id']}: "
                f"walk {row['walk_metres']} m < straight {row['straight_line_metres']} m",
            )
    return report


def load_footpaths(path: Path | None = None) -> list[dict[str, str]]:
    """Read the cached footpaths, or an empty list if they have not been built."""
    path = path or FOOTPATHS_CSV
    if not path.exists():
        return []
    return read_csv_rows(path)


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Derive walking transfers from OSM.")
    ap.add_argument("--dry-run", action="store_true",
                    help="show the clusters and graph sizes without downloading")
    ap.add_argument("--force", action="store_true", help="re-download walk graphs")
    ap.add_argument("--max-walk", type=float, default=FOOTPATH_MAX_WALK_M,
                    metavar="METRES",
                    help=f"longest walking transfer to keep (default {FOOTPATH_MAX_WALK_M:.0f} m)")
    ap.add_argument("--gtfs", type=Path, default=None, help="GTFS directory to read stops from")
    ap.add_argument("-v", "--verbose", action="store_true")
    args = ap.parse_args(argv)

    logging.basicConfig(
        level=logging.DEBUG if args.verbose else logging.INFO,
        format="%(levelname)-7s %(name)s: %(message)s",
    )
    report = build(args.gtfs, force=args.force, dry_run=args.dry_run,
                   max_walk_m=args.max_walk)
    print(report.render())
    if not report.ok:
        log.error("footpath build FAILED with %d error(s)", len(report.errors))
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
