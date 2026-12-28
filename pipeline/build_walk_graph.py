#!/usr/bin/env python3
"""Export an OpenStreetMap walking network for the Go engine.

    .venv/bin/python -m pipeline.build_walk_graph [--dry-run] [--buffer 1500]

Writes two flat files the Go engine reads directly:

    data/gtfs/walk_nodes.txt   node_id,lat,lon
    data/gtfs/walk_edges.txt   from_node,to_node,metres

WHY A SEPARATE ARTIFACT FROM PHASE 2
Phase 2 only needed walking routes BETWEEN STATIONS, so it downloaded eight
small clusters around the station pairs that were close enough to matter.
Phase 4 has to route from an arbitrary address, so it needs the network
everywhere a journey might start -- which the spec scopes as ~1.5 km around
every station, not all of Mumbai.

WHY BATCHED AND CACHED
This is the largest download in the project. Stations are batched
geographically, each batch's buffer polygon is fetched and cached as GraphML,
and the batches are merged afterwards. A failure or timeout therefore costs one
batch rather than the whole run, and re-running resumes.

WHY A POLYGON RATHER THAN A BOUNDING BOX
The suburban network is a 150 km sprawl from Churchgate to Dahanu and Khopoli.
Its bounding box is mostly sea, forest and the Western Ghats. Buffering the
stations themselves and taking the union asks Overpass for the corridor that
actually exists, which is roughly a tenth of the area.
"""
from __future__ import annotations

import argparse
import csv
import datetime as dt
import json
import logging
import time
import math
import sys
from pathlib import Path

from .build_footpaths import Station, load_stops
from .clean.names import haversine_m
from .fetch import sources
from .report import RunReport

log = logging.getLogger("lokal.pipeline.walkgraph")

#: How far around each station the walking network is kept.
DEFAULT_BUFFER_M = 1500.0

#: Stations per download batch. Small enough that one Overpass query stays
#: well inside its limits, large enough that neighbouring stations on the same
#: stretch of line share a request.
BATCH_SIZE = 12

#: Bumped whenever the DOWNLOAD path changes in a way that makes an existing
#: cached batch wrong rather than merely old.
#:
#: WHY THIS EXISTS: a cached GraphML file records what was downloaded, not how.
#: When the MultiPolygon bug was fixed, batches 00-05 were re-fetched and
#: 06-10 were served from a cache produced by the broken code, so the export
#: merged five correct batches with five that covered a third of their area.
#: Nothing complained; it surfaced only because a later validation gate noticed
#: 68 stations had no walk network near them. A cache that cannot say which
#: code wrote it will do this again, so now every batch carries a marker and a
#: mismatch means re-download.
#:
#: History:
#:   1 - initial, single graph_from_polygon call per batch (BROKEN for
#:       MultiPolygon buffers: fetched only one part)
#:   2 - fetches every polygon part and composes them (BROKEN differently: a
#:       part that failed on a CONNECTION error was warned about and skipped,
#:       and the batch was then cached and stamped as complete. One refused
#:       TCP connection to Overpass left Boisar 17.8 km from the nearest walk
#:       node, permanently, because the cache was never reconsidered.)
#:   3 - records how many parts were requested and how many were fetched, and
#:       refuses to stamp a batch whose parts did not all succeed
#:
#: A third bug was found after format 3 and did NOT get a version of its own:
#: a part can succeed and still come back short. Shapely reports a union of
#: overlapping buffers as ONE polygon, so a two-lobed shape joined through a
#: narrow neck never reached polygon_parts, and osmnx returned a single lobe.
#: Batch 11 cached 2 of 2 parts, honestly, and still stopped 1.5 km short of
#: Mumbra. Bumping the version would have invalidated all sixteen batches and
#: re-downloaded the region to fix one of them -- and would still have been
#: provenance, not proof. `repair_station_coverage` instead checks every batch
#: against the thing it is FOR, cached or freshly fetched, on every run. A
#: check that does not care which code wrote the file needs no version to tell
#: it apart.
CACHE_FORMAT_VERSION = 3

#: Attempts per polygon part before giving up. Overpass is a free, shared,
#: heavily rate-limited service; a refused connection is usually temporary.
#:
#: WHY THESE NUMBERS: the first run with retries still lost a part in batches
#: 13 and 15 to `[Errno 111] Connection refused`, so 3 attempts spread over
#: 15 s was measurably not enough. Connection *refused* at the TCP level means
#: the host is shedding load, and Overpass sheds in minutes, not seconds. Four
#: attempts at 15/30/60 s spans 105 s per part instead of 15. The cost of
#: being wrong is asymmetric: waiting another minute is cheap, while giving up
#: wastes the batch's whole download. Note this only widens the window -- it is
#: not a guarantee, which is exactly why the incomplete batch is still refused
#: a cache marker rather than retried into submission.
PART_FETCH_ATTEMPTS = 4
#: Seconds to wait after the Nth failed attempt (doubling).
PART_RETRY_BASE_SECONDS = 15.0

#: A connected component smaller than this is an orphan fragment, not a street
#: network. Dropping it stops a station snapping onto a path to nowhere.
MIN_COMPONENT_NODES = 25

#: How far a station may sit from the walking network before the export fails.
STATION_SNAP_MAX_M = 400.0

#: Metric CRS for the Mumbai region (UTM zone 43N). Buffering has to happen in
#: metres, not degrees, or the buffer would be lopsided north to south.
METRIC_CRS = "EPSG:32643"
WGS84 = "EPSG:4326"

WALK_GRAPH_DIR = sources.RAW_DIR / "osm" / "walk_full"
NODES_OUT = sources.GTFS_DIR / "walk_nodes.txt"
EDGES_OUT = sources.GTFS_DIR / "walk_edges.txt"


def batch_stations(stations: list[Station], size: int = BATCH_SIZE) -> list[list[Station]]:
    """Group stations into geographically coherent batches.

    Sorting by latitude then longitude follows the lines, which run broadly
    north-south, so a batch covers one stretch of corridor rather than points
    scattered across the region.
    """
    ordered = sorted(stations, key=lambda s: (s.lat, s.lon))
    return [ordered[i : i + size] for i in range(0, len(ordered), size)]


def buffer_polygon(stations: list[Station], buffer_m: float):
    """Union of circles of radius buffer_m around each station, in WGS84."""
    import geopandas as gpd
    from shapely.geometry import Point

    points = gpd.GeoSeries([Point(s.lon, s.lat) for s in stations], crs=WGS84)
    buffered = points.to_crs(METRIC_CRS).buffer(buffer_m).union_all()
    return gpd.GeoSeries([buffered], crs=METRIC_CRS).to_crs(WGS84).iloc[0]


def marker_path(index: int) -> Path:
    """Sidecar recording how a cached batch was produced."""
    return WALK_GRAPH_DIR / f"batch_{index:02d}.meta.json"


def batch_fingerprint(batch: list[Station], buffer_m: float) -> dict:
    """What a cached batch must match to still be valid.

    The station list is included because the buffers are built from it: if
    stops.txt changes, the area a batch should cover changes with it.
    """
    return {
        "format_version": CACHE_FORMAT_VERSION,
        "buffer_m": round(float(buffer_m), 3),
        "stations": sorted(s.stop_id for s in batch),
    }


def cache_is_current(index: int, batch: list[Station], buffer_m: float) -> tuple[bool, str]:
    """-> (usable?, why not). A missing marker counts as stale."""
    path = marker_path(index)
    if not path.exists():
        return False, "no marker (cached by an older version of this script)"
    try:
        stored = json.loads(path.read_text(encoding="utf-8"))
    except (OSError, json.JSONDecodeError) as exc:
        return False, f"unreadable marker: {exc}"
    want = batch_fingerprint(batch, buffer_m)
    for key in ("format_version", "buffer_m", "stations"):
        if stored.get(key) != want[key]:
            return False, f"{key} changed ({stored.get(key)!r} -> {want[key]!r})"
    # Completeness, not just provenance. A batch missing a polygon part is not
    # a smaller batch; it is a batch with a hole in it, and once the file is on
    # disk the hole is invisible. Format 2 cached such holes permanently.
    got, wanted = stored.get("parts_fetched"), stored.get("parts_requested")
    if got is None or wanted is None:
        return False, "marker does not record part completeness"
    if got != wanted:
        return False, f"only {got} of {wanted} polygon parts were fetched"
    return True, ""


def write_marker(
    index: int,
    batch: list[Station],
    buffer_m: float,
    graph,
    parts_requested: int,
    parts_fetched: int,
) -> None:
    data = batch_fingerprint(batch, buffer_m)
    data["parts_requested"] = parts_requested
    data["parts_fetched"] = parts_fetched
    data["nodes"] = graph.number_of_nodes()
    data["edges"] = graph.number_of_edges()
    data["written_at"] = dt.datetime.now(dt.timezone.utc).isoformat(timespec="seconds")
    marker_path(index).write_text(json.dumps(data, indent=1) + "\n", encoding="utf-8")


def stored_part_counts(index: int) -> tuple[int, int]:
    """(parts_requested, parts_fetched) from an existing marker.

    Used when a cached batch is repaired and re-stamped: the repair says
    nothing about how many polygon parts the original download got, so those
    numbers are carried over rather than re-invented.
    """
    stored = json.loads(marker_path(index).read_text(encoding="utf-8"))
    return int(stored["parts_requested"]), int(stored["parts_fetched"])


def is_empty_response(exc: BaseException) -> bool:
    """Did Overpass answer and have nothing, or did it not answer?

    These are opposite situations and format 2 conflated them. A buffer over
    open water genuinely contains no footway, and skipping it is right. A
    refused connection means the area is unknown, and skipping it writes a
    hole into a cache that is then trusted forever.

    Matched by class NAME so this does not depend on which osmnx version is
    installed, nor import its private error module.
    """
    return type(exc).__name__ in {
        "InsufficientResponseError",   # osmnx >= 1.6
        "EmptyOverpassResponse",       # osmnx < 1.6
    }


def polygon_parts(poly) -> list:
    """Split a buffer union into its separate blobs.

    WHY THIS MATTERS: stations in one batch are grouped by latitude, so a batch
    spans several lines and its 1.5 km buffers form a MultiPolygon of disjoint
    pieces -- Jogeshwari on the Western line and Rabale on the Trans-Harbour
    are 20 km apart. `osmnx.graph_from_polygon` fetched only ONE piece of such
    a MultiPolygon, so each batch silently covered a fraction of its area and
    68 stations ended up with no walkable network near them. Requesting each
    piece separately and composing the results fixes it.
    """
    if poly.geom_type == "MultiPolygon":
        return list(poly.geoms)
    return [poly]


def polygon_area_km2(stations: list[Station], buffer_m: float) -> float:
    import geopandas as gpd
    from shapely.geometry import Point

    points = gpd.GeoSeries([Point(s.lon, s.lat) for s in stations], crs=WGS84)
    return points.to_crs(METRIC_CRS).buffer(buffer_m).union_all().area / 1e6


def fetch_part(ox, part, batch_index: int, part_label, report):
    """Download one polygon part, retrying transport failures.

    part_label only names the request in reports. It is whatever
    identifies the shape being asked for -- a part number for a
    polygon part, a stop id for a single-station repair buffer --
    so a reader of the report can tell the two apart.

    Returns (graph, None) on success, or (None, reason) where reason is
    "empty" when Overpass answered with no walkable way -- a complete answer
    -- or "unreachable" when it could not be asked. The caller must treat
    those differently: only the first is safe to cache.
    """
    last: BaseException | None = None
    for attempt in range(1, PART_FETCH_ATTEMPTS + 1):
        try:
            return ox.graph_from_polygon(
                part, network_type="walk", simplify=True, truncate_by_edge=True
            ), None
        except Exception as exc:  # noqa: BLE001 - Overpass can fail many ways
            last = exc
            if is_empty_response(exc):
                # A buffer over open water or bare hillside legitimately has
                # no walkable way in it. That is an answer, not a failure.
                report.warn(
                    "walkgraph",
                    "polygon_part_empty",
                    f"batch {batch_index:02d} part {part_label}: no walkable "
                    f"way in this polygon ({type(exc).__name__})",
                )
                return None, "empty"
            if attempt < PART_FETCH_ATTEMPTS:
                wait = PART_RETRY_BASE_SECONDS * (2 ** (attempt - 1))
                log.warning(
                    "batch %02d part %s: %s; retrying in %.0fs (%d/%d)",
                    batch_index, part_label, type(exc).__name__, wait,
                    attempt, PART_FETCH_ATTEMPTS,
                )
                time.sleep(wait)
    report.error(
        "walkgraph",
        "polygon_part_unreachable",
        f"batch {batch_index:02d} part {part_label}: "
        f"{type(last).__name__}: {last}",
    )
    return None, "unreachable"


def uncovered_stations(graph, batch: list[Station], max_m: float) -> list[Station]:
    """Stations in this batch with no walkable node within max_m.

    Used to check a downloaded batch against the only thing we actually need
    from it: that every station it was fetched FOR has street near it.
    """
    coords = [(d["y"], d["x"]) for _, d in graph.nodes(data=True)]
    if not coords:
        return list(batch)
    out = []
    for st in batch:
        if min(haversine_m(st.pos, c) for c in coords) > max_m:
            out.append(st)
    return out


def refetch_for_station(ox, st: Station, buffer_m: float, batch_index: int,
                        report):
    """Fetch one station's own buffer, for a station its batch polygon missed.

    WHY THIS EXISTS: a batch's area is the union of its stations' buffers, and
    Shapely will report that union as a SINGLE polygon whenever two lobes
    overlap at all -- even by 100 m. `polygon_parts` therefore sees nothing to
    split, and osmnx returns only one lobe, exactly as it does for a
    MultiPolygon. Batch 11 was the case that showed it: the union of Thane,
    Kalva, Digha Gaon, Mumbra and Diva is one polygon joined through a ~100 m
    neck, and the download stopped dead at longitude 73.0097. Mumbra and Diva
    were reported 1,456 m and 3,368 m from the nearest walkable node while
    OpenStreetMap had street 24 m and 59 m away. Asking for the same polygon's
    convex hull returned all of it, which is how the polygon -- not the data --
    was identified as the problem.

    Rather than guess at which shapes osmnx will mishandle, the batch is
    checked against what it was for and any station it missed is fetched on
    its own. A single-station buffer is a circle, which has no lobes to lose.

    Returns (graph, reason) with the same meaning as fetch_part: "empty" is a
    complete answer -- this station really has no walkable way near it -- and
    "unreachable" is a hole the caller must not cache.
    """
    poly = buffer_polygon([st], buffer_m)
    g, why_not = fetch_part(ox, poly, batch_index, f"{st.stop_id} buffer", report)
    if g is None and why_not == "unreachable":
        report.error(
            "walkgraph",
            "station_refetch_unreachable",
            f"{st.stop_id}: its batch polygon returned no street near it and "
            "its own buffer could not be fetched either",
        )
    return g, why_not


def repair_station_coverage(ox, graph, batch: list[Station], buffer_m: float,
                            batch_index: int, report):
    """Make sure every station in this batch has street near it, or say why not.

    Returns (graph, unreachable) where unreachable counts the repairs that
    could not be downloaded at all. A non-zero count means the batch has a
    hole in it and must not be stamped as current.

    WHY THIS RUNS ON CACHED BATCHES TOO: the batch 11 truncation was invisible
    on disk and invisible in the marker, which said 2 of 2 parts and meant it.
    No record of how a cache was produced could have caught it, so this does
    not ask. It measures the one property the download exists to provide --
    street near each station -- and measures it every run, whether the graph
    came off disk or off Overpass.
    """
    missed = uncovered_stations(graph, batch, STATION_SNAP_MAX_M)
    if not missed:
        return graph, 0

    unreachable = 0
    for st in missed:
        report.warn(
            "walkgraph",
            "station_missing_from_batch_polygon",
            f"{st.stop_id}: batch {batch_index:02d}'s graph has no street "
            f"within {STATION_SNAP_MAX_M:.0f} m; fetching its own buffer",
        )
        extra, why_not = refetch_for_station(ox, st, buffer_m, batch_index, report)
        if extra is not None:
            graph = nx_compose(graph, extra)
            report.count("walkgraph", "station_buffers_refetched")
        elif why_not == "unreachable":
            unreachable += 1

    still = uncovered_stations(graph, batch, STATION_SNAP_MAX_M)
    log.info("batch %02d: repaired %d of %d uncovered station(s); now %d nodes",
             batch_index, len(missed) - len(still), len(missed),
             graph.number_of_nodes())
    # A station still far from street AFTER its own circular buffer came back
    # is a fact about Mumbai, not a hole in the download, so it does not block
    # the stamp. The final coverage gate decides whether that fact is
    # acceptable; blocking here would re-download the batch on every run for
    # ever without the answer ever changing.
    for st in still:
        report.warn(
            "walkgraph",
            "station_not_repaired",
            f"{st.stop_id}: still no street within "
            f"{STATION_SNAP_MAX_M:.0f} m after fetching its own buffer",
        )
    return graph, unreachable


def load_cached_batch(ox, cache: Path, index: int, batch: list[Station],
                      buffer_m: float, report):
    """Load a batch off disk and hold it to the same standard as a fresh one.

    A cache is a claim, and this one has lied twice (see CACHE_FORMAT_VERSION).
    Loading is therefore not a shortcut past the coverage check; it is just a
    cheaper way to obtain the graph that the check then runs on.
    """
    graph = ox.load_graphml(cache)
    before = graph.number_of_nodes()
    graph, unreachable = repair_station_coverage(
        ox, graph, batch, buffer_m, index, report)
    if unreachable:
        # The marker still says "current", and about its PARTS that is true,
        # so it is left alone. This error is what stops the run.
        report.error(
            "walkgraph", "batch_repair_unreachable",
            f"batch {index:02d}: a station's repair buffer could not be "
            "fetched. Re-run `make walkgraph`.",
        )
        return graph
    if graph.number_of_nodes() != before:
        # Write the repair back, so the next run does not pay for it again,
        # and refresh the marker's node and edge counts so the file on disk
        # and the file describing it stay the same file. The part counts are
        # carried over: a repair says nothing about the original download.
        requested, fetched = stored_part_counts(index)
        ox.save_graphml(graph, cache)
        write_marker(index, batch, buffer_m, graph,
                     parts_requested=requested, parts_fetched=fetched)
        report.count("walkgraph", "repaired_caches_rewritten")
        log.info("batch %02d: repaired cache written back", index)
    return graph


def nx_compose(a, b):
    """networkx.compose, imported where it is used rather than at module load.

    build() imports networkx lazily so that `--help` and the unit tests do not
    pay for the geospatial stack; this keeps that true for the helpers too.
    """
    import networkx as nx
    return nx.compose(a, b)


def build(
    gtfs_dir: Path | None = None,
    buffer_m: float = DEFAULT_BUFFER_M,
    force: bool = False,
    dry_run: bool = False,
    report: RunReport | None = None,
    force_batches: set[int] | None = None,
    adopt_cache: bool = False,
) -> RunReport:
    report = report or RunReport()
    gtfs_dir = gtfs_dir or sources.GTFS_DIR
    stations = load_stops(gtfs_dir)
    batches = batch_stations(stations)
    report.count("walkgraph", "stations", len(stations))
    report.count("walkgraph", "batches", len(batches))

    if dry_run:
        try:
            total = polygon_area_km2(stations, buffer_m)
            log.info("total buffered area: %.0f km2 at %.0f m", total, buffer_m)
        except ImportError:
            log.warning("geopandas not installed; cannot compute the area")
        for i, batch in enumerate(batches):
            lats = [s.lat for s in batch]
            log.info(
                "batch %02d: %2d stations, lat %.3f..%.3f (%s)",
                i, len(batch), min(lats), max(lats),
                ", ".join(s.stop_id for s in batch[:4]) + ("..." if len(batch) > 4 else ""),
            )
        return report

    import networkx as nx
    import osmnx as ox

    ox.settings.cache_folder = str(sources.RAW_DIR / "osm" / "osmnx_cache")
    ox.settings.use_cache = True
    WALK_GRAPH_DIR.mkdir(parents=True, exist_ok=True)

    graphs = []
    for i, batch in enumerate(batches):
        cache = WALK_GRAPH_DIR / f"batch_{i:02d}.graphml"
        current, why = cache_is_current(i, batch, buffer_m)
        stale = force or (force_batches is not None and i in force_batches)

        if cache.exists() and adopt_cache and not current:
            # One-time migration: stamp a cache we have independently checked
            # instead of paying to download it again.
            g = ox.load_graphml(cache)
            # Adopting is the one place that stamps a cache nobody checked, so
            # it is the last place that should skip the coverage check.
            g, _ = repair_station_coverage(ox, g, batch, buffer_m, i, report)
            # An adopted cache was not fetched by this run, so its part count
            # is unknown. Claiming 1 of 1 would be a lie; claiming completeness
            # is the whole point of adopting, so it is recorded as self-
            # consistent and the warning below says it is unverified.
            write_marker(i, batch, buffer_m, g, parts_requested=0, parts_fetched=0)
            report.warn("walkgraph", "cache_adopted",
                        f"batch {i:02d}: marker written for an unverified cache ({why})")
            log.info("batch %02d: adopted existing cache", i)
            graphs.append(g)
            continue

        if cache.exists() and not stale and current:
            log.info("batch %02d: cached", i)
            graphs.append(
                load_cached_batch(ox, cache, i, batch, buffer_m, report))
            continue

        if cache.exists() and not stale and not current:
            report.warn("walkgraph", "cache_stale",
                        f"batch {i:02d}: re-downloading because {why}")
            log.warning("batch %02d: cache is stale (%s); re-downloading", i, why)
        poly = buffer_polygon(batch, buffer_m)
        parts = polygon_parts(poly)
        log.info("batch %02d: downloading %d stations, %.0f km2 in %d polygon part(s)",
                 i, len(batch), polygon_area_km2(batch, buffer_m), len(parts))
        subs = []
        empty_parts = 0
        unreachable_parts = 0
        for j, part in enumerate(parts):
            g_part, why_not = fetch_part(ox, part, i, j, report)
            if g_part is not None:
                subs.append(g_part)
            elif why_not == "empty":
                empty_parts += 1
            else:
                unreachable_parts += 1
        if not subs:
            report.error("walkgraph", "batch_download_failed",
                         f"batch {i:02d} returned no walkable network at all")
            continue

        g = nx.compose_all(subs) if len(subs) > 1 else subs[0]
        log.info("batch %02d: %d nodes, %d edges from %d of %d part(s)",
                 i, g.number_of_nodes(), g.number_of_edges(), len(subs), len(parts))

        # Check the batch against the only thing it is for, and repair what it
        # missed. See refetch_for_station for why a polygon can come back with
        # a lobe silently absent.
        g, repair_unreachable = repair_station_coverage(
            ox, g, batch, buffer_m, i, report)
        unreachable_parts += repair_unreachable

        if unreachable_parts:
            # Do NOT stamp this cache. The graphml is still written so the
            # next run has something to start from, but without a current
            # marker it will be re-downloaded rather than believed. This is
            # the whole lesson of format 2: a hole that is cached as complete
            # is never reconsidered.
            ox.save_graphml(g, cache)
            report.error(
                "walkgraph",
                "batch_incomplete_not_cached",
                f"batch {i:02d}: {unreachable_parts} polygon(s) could not be "
                "fetched; the batch is NOT marked current and will be "
                "re-downloaded. Re-run `make walkgraph`.",
            )
            graphs.append(g)
            continue

        ox.save_graphml(g, cache)
        # parts_requested counts only the parts that should have returned
        # data: a genuinely empty polygon is a complete answer.
        write_marker(i, batch, buffer_m, g,
                     parts_requested=len(parts) - empty_parts,
                     parts_fetched=len(subs))
        graphs.append(g)

    log.info("merging %d batch graphs", len(graphs))
    merged = nx.compose_all(graphs) if len(graphs) > 1 else graphs[0]
    report.count("walkgraph", "merged_nodes", merged.number_of_nodes())
    report.count("walkgraph", "merged_edges", merged.number_of_edges())

    # Keep every component big enough to be a real street network.
    #
    # WHY NOT JUST THE LARGEST: the buffered area is NOT connected, and
    # assuming it was is a mistake I made first time round. The network runs
    # 150 km from Churchgate to Dahanu, and consecutive outer stations are 20 km
    # apart, so a 1.5 km buffer around each leaves genuine gaps. Keeping only
    # the largest component threw away everything outside Greater Mumbai and
    # left 68 stations with no walkable network near them.
    #
    # Separate components are correct, not a defect: you cannot walk from
    # Dahanu to Churchgate, and A* returning "unreachable" between them is the
    # right answer. What must be excluded is a tiny orphan fragment -- a
    # stranded footway -- because a station snapping onto one would look
    # routable and go nowhere.
    undirected = merged.to_undirected()
    components = sorted(nx.connected_components(undirected), key=len, reverse=True)
    keep: set = set()
    kept_components = 0
    for comp in components:
        if len(comp) >= MIN_COMPONENT_NODES:
            keep |= comp
            kept_components += 1
    log.info(
        "%d connected component(s); keeping %d with >= %d nodes (%d of %d nodes)",
        len(components), kept_components, MIN_COMPONENT_NODES, len(keep),
        merged.number_of_nodes(),
    )
    report.count("walkgraph", "components_found", len(components))
    report.count("walkgraph", "components_kept", kept_components)
    report.count("walkgraph", "largest_component_nodes", len(components[0]))

    # Every station must have walkable network near it, in SOME kept component.
    kept_coords = [(merged.nodes[n]["y"], merged.nodes[n]["x"]) for n in keep]
    for st in stations:
        nearest = min(haversine_m(st.pos, c) for c in kept_coords)
        if nearest > STATION_SNAP_MAX_M:
            report.error(
                "walkgraph",
                "station_far_from_walk_network",
                f"{st.stop_id} is {nearest:.0f} m from the nearest kept walk node",
            )
        else:
            report.count("walkgraph", "stations_with_walk_network")

    write_flat_files(merged, keep, report)
    return report


def write_flat_files(graph, keep, report: RunReport) -> None:
    """Write the node and edge files the Go engine reads.

    Node ids are renumbered 0..n-1 rather than kept as OSM ids. OSM ids are
    64-bit and sparse; dense small indexes let the Go side store the graph as
    flat int32 arrays, which is the same reasoning as the GTFS loader.
    """
    NODES_OUT.parent.mkdir(parents=True, exist_ok=True)
    nodes = sorted(keep)
    index = {osm_id: i for i, osm_id in enumerate(nodes)}

    with open(NODES_OUT, "w", newline="", encoding="utf-8") as fh:
        w = csv.writer(fh)
        w.writerow(["node_id", "lat", "lon"])
        for osm_id in nodes:
            data = graph.nodes[osm_id]
            w.writerow([index[osm_id], f"{data['y']:.7f}", f"{data['x']:.7f}"])

    # Collapse the MultiDiGraph's parallel edges to the shortest length per
    # ordered pair: for walking, two ways between the same intersections are
    # interchangeable and only the shorter one can ever be on a shortest path.
    best: dict[tuple[int, int], float] = {}
    for u, v, data in graph.edges(data=True):
        if u not in index or v not in index:
            continue
        length = data.get("length")
        if length is None:
            continue
        a, b = index[u], index[v]
        if a == b:
            continue
        length = float(length)
        for key in ((a, b), (b, a)):
            # Pedestrians ignore one-way restrictions, so every edge is usable
            # in both directions. Emitting both makes the Go side's loader
            # trivial and keeps A* and Dijkstra symmetric.
            if length < best.get(key, math.inf):
                best[key] = length

    with open(EDGES_OUT, "w", newline="", encoding="utf-8") as fh:
        w = csv.writer(fh)
        w.writerow(["from_node", "to_node", "metres"])
        for (a, b), length in sorted(best.items()):
            w.writerow([a, b, f"{length:.2f}"])

    report.count("walkgraph", "exported_nodes", len(nodes))
    report.count("walkgraph", "exported_edges", len(best))
    log.info("wrote %d nodes to %s", len(nodes), NODES_OUT)
    log.info("wrote %d directed edges to %s", len(best), EDGES_OUT)


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Export an OSM walking network.")
    ap.add_argument("--dry-run", action="store_true", help="show batches and area only")
    ap.add_argument("--force", action="store_true", help="re-download every cached batch")
    ap.add_argument("--force-batches", default="", metavar="N,N,...",
                    help="re-download only these batch numbers, keeping the rest cached")
    ap.add_argument("--adopt-cache", action="store_true",
                    help="stamp existing caches as current instead of re-downloading them; "
                         "only for a cache you have checked by other means")
    ap.add_argument("--buffer", type=float, default=DEFAULT_BUFFER_M, metavar="METRES",
                    help=f"radius kept around each station (default {DEFAULT_BUFFER_M:.0f})")
    ap.add_argument("--gtfs", type=Path, default=None)
    ap.add_argument("-v", "--verbose", action="store_true")
    args = ap.parse_args(argv)

    logging.basicConfig(
        level=logging.DEBUG if args.verbose else logging.INFO,
        format="%(levelname)-7s %(name)s: %(message)s",
    )
    force_batches = {
        int(x) for x in args.force_batches.split(",") if x.strip().isdigit()
    } or None
    report = build(args.gtfs, buffer_m=args.buffer, force=args.force,
                   dry_run=args.dry_run, force_batches=force_batches,
                   adopt_cache=args.adopt_cache)
    print(report.render())
    return 0 if report.ok else 1


if __name__ == "__main__":
    sys.exit(main())
