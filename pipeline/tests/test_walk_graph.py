"""Tests for the walking-network export, especially its cache markers.

WHY THE MARKERS GET THIS MUCH ATTENTION: the bug they exist to prevent cost an
hour and produced a feed that looked fine. The MultiPolygon fix made batches
00-05 correct, batches 06-10 were served from caches written by the broken
code, and the merged export covered a third of the area for half the network.
Nothing errored. These tests pin the rule that a cache which cannot prove how
it was made is not trusted.
"""
from __future__ import annotations

import json
import unittest
from pathlib import Path
from tempfile import TemporaryDirectory

from pipeline import build_walk_graph as wg
from pipeline.build_footpaths import Station


def station(stop_id: str, lat: float = 19.0, lon: float = 72.8) -> Station:
    return Station(stop_id=stop_id, name=stop_id.title(), lat=lat, lon=lon)


class MarkerTest(unittest.TestCase):
    def setUp(self):
        self.tmp = TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.original = wg.WALK_GRAPH_DIR
        wg.WALK_GRAPH_DIR = Path(self.tmp.name)
        self.addCleanup(lambda: setattr(wg, "WALK_GRAPH_DIR", self.original))
        self.batch = [station("ALPHA"), station("BETA")]

    def write(self, index: int, data: dict) -> None:
        wg.marker_path(index).write_text(json.dumps(data), encoding="utf-8")

    def complete(self, buffer_m: float = 1500.0) -> dict:
        """A marker for a batch whose every polygon part was fetched.

        `batch_fingerprint` alone is no longer a current marker: format 3 also
        requires the part counts, because format 2 could not tell a complete
        cache from one with a failed download silently missing from it.
        """
        fp = wg.batch_fingerprint(self.batch, buffer_m)
        fp["parts_requested"] = 2
        fp["parts_fetched"] = 2
        return fp

    def test_fingerprint_contains_what_makes_a_cache_valid(self):
        fp = wg.batch_fingerprint(self.batch, 1500.0)
        self.assertEqual(fp["format_version"], wg.CACHE_FORMAT_VERSION)
        self.assertEqual(fp["buffer_m"], 1500.0)
        self.assertEqual(fp["stations"], ["ALPHA", "BETA"])

    def test_fingerprint_station_order_does_not_matter(self):
        a = wg.batch_fingerprint([station("B"), station("A")], 1500.0)
        b = wg.batch_fingerprint([station("A"), station("B")], 1500.0)
        self.assertEqual(a, b)

    def test_missing_marker_is_stale(self):
        ok, why = wg.cache_is_current(0, self.batch, 1500.0)
        self.assertFalse(ok)
        self.assertIn("no marker", why)

    def test_matching_marker_is_current(self):
        self.write(0, self.complete())
        ok, why = wg.cache_is_current(0, self.batch, 1500.0)
        self.assertTrue(ok, why)

    def test_older_format_version_is_stale(self):
        # This is exactly the case that shipped a broken export: the cache was
        # fine for version 1 and wrong for version 2.
        fp = wg.batch_fingerprint(self.batch, 1500.0)
        fp["format_version"] = wg.CACHE_FORMAT_VERSION - 1
        self.write(0, fp)
        ok, why = wg.cache_is_current(0, self.batch, 1500.0)
        self.assertFalse(ok)
        self.assertIn("format_version", why)

    def test_changed_buffer_is_stale(self):
        self.write(0, wg.batch_fingerprint(self.batch, 1500.0))
        ok, why = wg.cache_is_current(0, self.batch, 1000.0)
        self.assertFalse(ok)
        self.assertIn("buffer_m", why)

    def test_changed_station_set_is_stale(self):
        # The buffers are built from the stations, so a different station list
        # means the cache covers the wrong ground.
        self.write(0, wg.batch_fingerprint(self.batch, 1500.0))
        ok, why = wg.cache_is_current(0, self.batch + [station("GAMMA")], 1500.0)
        self.assertFalse(ok)
        self.assertIn("stations", why)

    def test_corrupt_marker_is_stale_not_an_exception(self):
        wg.marker_path(0).write_text("{not json", encoding="utf-8")
        ok, why = wg.cache_is_current(0, self.batch, 1500.0)
        self.assertFalse(ok)
        self.assertIn("unreadable", why)

    def test_write_marker_then_current(self):
        class FakeGraph:
            def number_of_nodes(self):
                return 42

            def number_of_edges(self):
                return 99

        wg.write_marker(3, self.batch, 1500.0, FakeGraph(),
                        parts_requested=2, parts_fetched=2)
        ok, why = wg.cache_is_current(3, self.batch, 1500.0)
        self.assertTrue(ok, why)
        stored = json.loads(wg.marker_path(3).read_text(encoding="utf-8"))
        self.assertEqual(stored["nodes"], 42)
        self.assertEqual(stored["edges"], 99)
        self.assertIn("written_at", stored)

    def test_markers_are_per_batch(self):
        self.write(0, wg.batch_fingerprint(self.batch, 1500.0))
        ok, _ = wg.cache_is_current(1, self.batch, 1500.0)
        self.assertFalse(ok, "batch 1 must not be validated by batch 0's marker")


class PolygonPartsTest(unittest.TestCase):
    """polygon_parts is the fix for the download bug; it must split a
    MultiPolygon and leave a single Polygon alone."""

    class FakePoly:
        def __init__(self, kind, geoms=()):
            self.geom_type = kind
            self.geoms = geoms

    def test_single_polygon_is_one_part(self):
        poly = self.FakePoly("Polygon")
        self.assertEqual(wg.polygon_parts(poly), [poly])

    def test_multipolygon_is_split(self):
        a, b, c = self.FakePoly("Polygon"), self.FakePoly("Polygon"), self.FakePoly("Polygon")
        multi = self.FakePoly("MultiPolygon", (a, b, c))
        self.assertEqual(wg.polygon_parts(multi), [a, b, c])


class BatchingTest(unittest.TestCase):
    def test_batches_cover_every_station_exactly_once(self):
        stations = [station(f"S{i}", lat=19.0 + i * 0.01) for i in range(30)]
        batches = wg.batch_stations(stations, size=12)
        seen = [s.stop_id for b in batches for s in b]
        self.assertEqual(sorted(seen), sorted(s.stop_id for s in stations))
        self.assertEqual(len(seen), len(set(seen)), "a station appears in two batches")

    def test_batch_size_is_respected(self):
        stations = [station(f"S{i}", lat=19.0 + i * 0.01) for i in range(25)]
        batches = wg.batch_stations(stations, size=12)
        self.assertEqual([len(b) for b in batches], [12, 12, 1])

    def test_batches_follow_the_lines(self):
        # Sorted by latitude, so a batch is one stretch of corridor rather than
        # points scattered across the region.
        stations = [station(f"S{i}", lat=19.0 + (29 - i) * 0.01) for i in range(30)]
        batches = wg.batch_stations(stations, size=10)
        for b in batches:
            lats = [s.lat for s in b]
            self.assertEqual(lats, sorted(lats))
        self.assertLess(max(s.lat for s in batches[0]), min(s.lat for s in batches[-1]))


if __name__ == "__main__":
    unittest.main()
