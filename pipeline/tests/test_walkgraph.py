"""Tests for the shared walking-network reader and router.

This module exists so footpaths are measured on the same graph the Go engine
routes on. Its correctness matters twice over: a bug here puts wrong distances
into transfers.txt, where nothing downstream can detect them.
"""
from __future__ import annotations

import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

from pipeline.clean import walkgraph


def write_graph(dir_: Path, nodes: list[tuple[float, float]], edges: list[tuple[int, int, float]]):
    """Write a graph in the exporter's format, both directions per edge."""
    (dir_ / "walk_nodes.txt").write_text(
        "node_id,lat,lon\n"
        + "".join(f"{i},{lat:.7f},{lon:.7f}\n" for i, (lat, lon) in enumerate(nodes)),
        encoding="utf-8",
    )
    rows = []
    for a, b, m in edges:
        rows.append(f"{a},{b},{m:.2f}")
        rows.append(f"{b},{a},{m:.2f}")
    (dir_ / "walk_edges.txt").write_text(
        "from_node,to_node,metres\n" + "\n".join(rows) + "\n", encoding="utf-8"
    )


class LoadTest(unittest.TestCase):
    def setUp(self):
        self.tmp = TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.dir = Path(self.tmp.name)

    def test_missing_files_say_what_to_run(self):
        with self.assertRaises(walkgraph.WalkGraphMissing) as ctx:
            walkgraph.load(self.dir)
        self.assertIn("make walkgraph", str(ctx.exception))

    def test_loads_nodes_and_adjacency(self):
        write_graph(self.dir, [(19.0, 72.8), (19.001, 72.8), (19.002, 72.8)],
                    [(0, 1, 111.0), (1, 2, 111.0)])
        g = walkgraph.load(self.dir)
        self.assertEqual(len(g), 3)
        self.assertEqual(g.num_edges, 4)  # two edges, both directions
        self.assertEqual(sorted(t for t, _ in g.neighbours(1)), [0, 2])
        self.assertEqual(sorted(t for t, _ in g.neighbours(0)), [1])

    def test_sparse_node_ids_are_rejected(self):
        # The exporter writes 0..n-1 in order; anything else means the two
        # files disagree and indexing straight into arrays would be wrong.
        (self.dir / "walk_nodes.txt").write_text(
            "node_id,lat,lon\n0,19.0,72.8\n5,19.1,72.8\n", encoding="utf-8")
        (self.dir / "walk_edges.txt").write_text(
            "from_node,to_node,metres\n0,1,100\n", encoding="utf-8")
        with self.assertRaises(ValueError):
            walkgraph.load(self.dir)

    def test_edge_outside_the_node_set_is_rejected(self):
        write_graph(self.dir, [(19.0, 72.8), (19.001, 72.8)], [])
        (self.dir / "walk_edges.txt").write_text(
            "from_node,to_node,metres\n0,9,100\n", encoding="utf-8")
        with self.assertRaises(ValueError):
            walkgraph.load(self.dir)


class HaversineTest(unittest.TestCase):
    def test_one_degree_of_latitude(self):
        d = walkgraph.haversine_m(19.0, 72.8, 20.0, 72.8)
        self.assertAlmostEqual(d, 111195, delta=500)

    def test_zero_distance(self):
        self.assertEqual(walkgraph.haversine_m(19.0, 72.8, 19.0, 72.8), 0.0)


class NodeIndexTest(unittest.TestCase):
    def setUp(self):
        self.tmp = TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.dir = Path(self.tmp.name)
        # A 5x5 lattice about 111 m apart.
        self.nodes = [(19.0 + r * 0.001, 72.8 + c * 0.001) for r in range(5) for c in range(5)]
        write_graph(self.dir, self.nodes, [])
        self.g = walkgraph.load(self.dir)
        self.idx = walkgraph.NodeIndex(self.g)

    def test_finds_the_nearest_node(self):
        hit = self.idx.nearest(19.0, 72.8, 50)
        self.assertIsNotNone(hit)
        node, dist = hit
        self.assertEqual(node, 0)
        self.assertLess(dist, 1.0)

    def test_agrees_with_brute_force(self):
        # The index's only job is to be faster than scanning, so check it
        # against scanning rather than against my expectations.
        for lat, lon in [(19.0023, 72.8017), (19.0041, 72.8039), (18.9995, 72.7996)]:
            want = min(
                range(len(self.nodes)),
                key=lambda i: walkgraph.haversine_m(lat, lon, *self.nodes[i]),
            )
            hit = self.idx.nearest(lat, lon, 10000)
            self.assertIsNotNone(hit)
            self.assertEqual(hit[0], want, f"for {lat},{lon}")

    def test_returns_none_beyond_the_limit(self):
        self.assertIsNone(self.idx.nearest(25.0, 80.0, 500))


class DijkstraTest(unittest.TestCase):
    def setUp(self):
        self.tmp = TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.dir = Path(self.tmp.name)

    def chain(self, lengths: list[float]):
        nodes = [(19.0 + i * 0.001, 72.8) for i in range(len(lengths) + 1)]
        edges = [(i, i + 1, m) for i, m in enumerate(lengths)]
        write_graph(self.dir, nodes, edges)
        return walkgraph.load(self.dir)

    def test_distances_along_a_chain(self):
        g = self.chain([100.0, 200.0, 300.0])
        d = walkgraph.dijkstra(g, 0, 10000)
        self.assertEqual(d[0], 0.0)
        self.assertEqual(d[1], 100.0)
        self.assertEqual(d[2], 300.0)
        self.assertEqual(d[3], 600.0)

    def test_cutoff_excludes_distant_nodes(self):
        g = self.chain([100.0, 200.0, 300.0])
        d = walkgraph.dijkstra(g, 0, 350)
        self.assertIn(2, d)      # 300 m
        self.assertNotIn(3, d)   # 600 m

    def test_takes_the_shorter_of_two_routes(self):
        # 0-1 direct is 500 m; 0-2-1 is 100 + 100 = 200 m.
        nodes = [(19.0, 72.8), (19.002, 72.8), (19.001, 72.8)]
        write_graph(self.dir, nodes, [(0, 1, 500.0), (0, 2, 100.0), (2, 1, 100.0)])
        g = walkgraph.load(self.dir)
        d = walkgraph.dijkstra(g, 0, 10000)
        self.assertEqual(d[1], 200.0)

    def test_unreachable_nodes_are_absent(self):
        nodes = [(19.0, 72.8), (19.001, 72.8), (19.5, 72.8)]
        write_graph(self.dir, nodes, [(0, 1, 100.0)])
        g = walkgraph.load(self.dir)
        d = walkgraph.dijkstra(g, 0, 10000)
        self.assertNotIn(2, d)

    def test_source_only_when_isolated(self):
        nodes = [(19.0, 72.8), (19.001, 72.8)]
        write_graph(self.dir, nodes, [])
        g = walkgraph.load(self.dir)
        self.assertEqual(walkgraph.dijkstra(g, 0, 1000), {0: 0.0})
