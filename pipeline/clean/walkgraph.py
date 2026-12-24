"""Read the exported walking network and route on it.

WHY THIS EXISTS: footpaths used to be computed on eight small walk graphs
downloaded just for the station pairs that were close enough to matter, while
the Go engine routes street walking on the single full network exported by
`build_walk_graph.py`. Two graphs meant two answers to the same question --
a footpath baked into `transfers.txt` could disagree with the engine's own A*
about how far apart two stations are. They now share one graph, so a walk is a
walk wherever it is measured.

The format is the same pair of flat files the engine reads, held here as
compressed sparse row arrays for the same reason: it is a few hundred thousand
edges and a dict of lists would be far larger and slower.
"""
from __future__ import annotations

import csv
import heapq
import logging
import math
from array import array
from dataclasses import dataclass
from pathlib import Path

log = logging.getLogger("lokal.pipeline.walkgraph")

EARTH_RADIUS_M = 6371000.0


@dataclass
class WalkGraph:
    """The pedestrian network, as compressed sparse row adjacency."""

    lat: array  # 'd'
    lon: array  # 'd'
    edge_target: array  # 'i'
    edge_metres: array  # 'd'
    edge_start: array  # 'i', length n+1

    def __len__(self) -> int:
        return len(self.lat)

    @property
    def num_edges(self) -> int:
        return len(self.edge_target)

    def neighbours(self, node: int):
        """Yield (target, metres) for each edge leaving `node`."""
        for e in range(self.edge_start[node], self.edge_start[node + 1]):
            yield self.edge_target[e], self.edge_metres[e]


class WalkGraphMissing(FileNotFoundError):
    """Raised when the exported walk graph is not on disk."""


def load(gtfs_dir: Path) -> WalkGraph:
    """Load walk_nodes.txt and walk_edges.txt from a GTFS directory."""
    nodes_path = gtfs_dir / "walk_nodes.txt"
    edges_path = gtfs_dir / "walk_edges.txt"
    for p in (nodes_path, edges_path):
        if not p.exists():
            raise WalkGraphMissing(
                f"{p} not found. Footpaths are measured on the exported walking "
                f"network, so run `make walkgraph` first."
            )

    lat, lon = array("d"), array("d")
    with open(nodes_path, newline="", encoding="utf-8") as fh:
        for i, row in enumerate(csv.DictReader(fh)):
            if int(row["node_id"]) != i:
                raise ValueError(
                    f"{nodes_path}: node ids must be 0..n-1 in order; "
                    f"got {row['node_id']} at position {i}"
                )
            lat.append(float(row["lat"]))
            lon.append(float(row["lon"]))

    froms, tos, metres = array("i"), array("i"), array("d")
    with open(edges_path, newline="", encoding="utf-8") as fh:
        for row in csv.DictReader(fh):
            a, b = int(row["from_node"]), int(row["to_node"])
            if not (0 <= a < len(lat)) or not (0 <= b < len(lat)):
                raise ValueError(f"{edges_path}: edge {a}->{b} is outside the node set")
            froms.append(a)
            tos.append(b)
            metres.append(float(row["metres"]))

    # Count, then fill: building per-node lists would allocate a list header
    # for every one of 60,000 nodes.
    counts = [0] * (len(lat) + 1)
    for a in froms:
        counts[a] += 1
    edge_start = array("i", [0] * (len(lat) + 1))
    total = 0
    for n in range(len(lat)):
        edge_start[n] = total
        total += counts[n]
    edge_start[len(lat)] = total

    edge_target = array("i", [0]) * 0
    edge_target.extend([0] * total)
    edge_metres = array("d", [0.0]) * 0
    edge_metres.extend([0.0] * total)
    fill = [0] * len(lat)
    for i in range(len(froms)):
        a = froms[i]
        at = edge_start[a] + fill[a]
        edge_target[at] = tos[i]
        edge_metres[at] = metres[i]
        fill[a] += 1

    g = WalkGraph(lat=lat, lon=lon, edge_target=edge_target,
                  edge_metres=edge_metres, edge_start=edge_start)
    log.info("loaded walk graph: %d nodes, %d directed edges", len(g), g.num_edges)
    return g


def haversine_m(lat1: float, lon1: float, lat2: float, lon2: float) -> float:
    p1, p2 = math.radians(lat1), math.radians(lat2)
    dp = p2 - p1
    dl = math.radians(lon2 - lon1)
    h = math.sin(dp / 2) ** 2 + math.cos(p1) * math.cos(p2) * math.sin(dl / 2) ** 2
    return 2 * EARTH_RADIUS_M * math.asin(math.sqrt(h))


class NodeIndex:
    """A uniform grid over the walk nodes, for snapping a point to the network.

    Same structure as the Go engine's spatial index, and for the same reason:
    a linear scan over 60,000 nodes per station is slow enough to notice when
    it happens 123 times.
    """

    CELL_DEGREES = 0.005  # roughly 500 m

    def __init__(self, graph: WalkGraph):
        self.graph = graph
        self.cells: dict[tuple[int, int], list[int]] = {}
        for i in range(len(graph)):
            self.cells.setdefault(self._cell(graph.lat[i], graph.lon[i]), []).append(i)

    def _cell(self, lat: float, lon: float) -> tuple[int, int]:
        return (int(lat / self.CELL_DEGREES), int(lon / self.CELL_DEGREES))

    def nearest(self, lat: float, lon: float, max_m: float) -> tuple[int, float] | None:
        """Nearest node within max_m, or None."""
        r0, c0 = self._cell(lat, lon)
        rings = int(max_m / (self.CELL_DEGREES * 111320)) + 1
        best, best_d = None, float("inf")
        for ring in range(rings + 1):
            for r in range(r0 - ring, r0 + ring + 1):
                for c in range(c0 - ring, c0 + ring + 1):
                    # Only the ring's edge; inner cells were covered already.
                    if ring and abs(r - r0) != ring and abs(c - c0) != ring:
                        continue
                    for i in self.cells.get((r, c), ()):
                        d = haversine_m(lat, lon, self.graph.lat[i], self.graph.lon[i])
                        if d < best_d:
                            best, best_d = i, d
            if best is not None and best_d <= ring * self.CELL_DEGREES * 111320:
                break
        if best is None or best_d > max_m:
            return None
        return best, best_d


def dijkstra(graph: WalkGraph, source: int, cutoff_m: float) -> dict[int, float]:
    """Walking distance from `source` to every node within `cutoff_m`.

    One search per station beats one A* per candidate pair: the cutoff bounds
    the work, and every nearby station falls out of the same expansion.
    """
    dist: dict[int, float] = {source: 0.0}
    heap: list[tuple[float, int]] = [(0.0, source)]
    settled: set[int] = set()
    while heap:
        d, n = heapq.heappop(heap)
        if n in settled:
            continue
        settled.add(n)
        if d > cutoff_m:
            break
        for target, metres in graph.neighbours(n):
            if target in settled:
                continue
            nd = d + metres
            if nd <= cutoff_m and nd < dist.get(target, float("inf")):
                dist[target] = nd
                heapq.heappush(heap, (nd, target))
    return dist
