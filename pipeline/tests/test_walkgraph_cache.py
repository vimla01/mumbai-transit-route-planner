"""Tests for the walk-graph batch cache.

The property defended here is that a cache never claims to be something it
is not. Two bugs have now come from exactly that:

  format 1  one polygon part of a MultiPolygon was fetched; the batch was
            cached as if it covered the whole area.
  format 2  a part that failed on a CONNECTION error was skipped with a
            warning; the batch was then cached and stamped complete. One
            refused TCP connection left Boisar 17.8 km from the nearest walk
            node, and because the marker said "current" it was never
            reconsidered.

Both were invisible on disk. The marker now records completeness, and a
transport failure refuses to stamp it.
"""

from __future__ import annotations

import json
import tempfile
import unittest
from pathlib import Path
from unittest import mock

from pipeline import build_walk_graph as W


class FakeStation:
    def __init__(self, stop_id, lat, lon):
        self.stop_id, self.lat, self.lon = stop_id, lat, lon

    @property
    def pos(self):
        return (self.lat, self.lon)


BATCH = [FakeStation("BOISAR", 19.80, 72.75), FakeStation("PALGHAR", 19.69, 72.76)]


class FakeGraph:
    def number_of_nodes(self):
        return 100

    def number_of_edges(self):
        return 300


class TestEmptyVersusUnreachable(unittest.TestCase):
    """The distinction format 2 did not make."""

    def test_an_empty_overpass_answer_is_an_answer(self):
        for name in ("InsufficientResponseError", "EmptyOverpassResponse"):
            exc = type(name, (Exception,), {})()
            self.assertTrue(W.is_empty_response(exc), name)

    def test_a_connection_failure_is_not_an_answer(self):
        import socket
        for exc in (ConnectionError("refused"),
                    TimeoutError("timed out"),
                    socket.gaierror("no DNS"),
                    OSError("network unreachable")):
            self.assertFalse(W.is_empty_response(exc), type(exc).__name__)

    def test_the_real_failure_that_broke_boisar(self):
        # requests wraps it, but the class name is what we match on.
        exc = type("ConnectionError", (Exception,), {})(
            "HTTPSConnectionPool(host='overpass-api.de', port=443): "
            "Max retries exceeded")
        self.assertFalse(W.is_empty_response(exc))


class TestFetchPartRetries(unittest.TestCase):
    def setUp(self):
        from pipeline.report import RunReport
        self.report = RunReport()

    def _ox(self, side_effect):
        ox = mock.Mock()
        ox.graph_from_polygon.side_effect = side_effect
        return ox

    def test_a_transient_failure_is_retried_and_succeeds(self):
        g = FakeGraph()
        ox = self._ox([ConnectionError("refused"), g])
        with mock.patch("time.sleep"):
            got, why = W.fetch_part(ox, object(), 15, 3, self.report)
        self.assertIs(got, g)
        self.assertIsNone(why)
        self.assertEqual(ox.graph_from_polygon.call_count, 2)

    def test_it_gives_up_after_the_attempt_limit_and_reports_unreachable(self):
        ox = self._ox(ConnectionError("refused"))
        with mock.patch("time.sleep"):
            got, why = W.fetch_part(ox, object(), 15, 3, self.report)
        self.assertIsNone(got)
        self.assertEqual(why, "unreachable")
        self.assertEqual(ox.graph_from_polygon.call_count, W.PART_FETCH_ATTEMPTS)
        self.assertFalse(self.report.ok, "an unreachable part must be an error")

    def test_an_empty_polygon_is_not_retried(self):
        empty = type("InsufficientResponseError", (Exception,), {})
        ox = self._ox(empty("nothing here"))
        with mock.patch("time.sleep"):
            got, why = W.fetch_part(ox, object(), 2, 0, self.report)
        self.assertIsNone(got)
        self.assertEqual(why, "empty")
        self.assertEqual(ox.graph_from_polygon.call_count, 1,
                         "retrying a complete answer wastes a request")
        self.assertTrue(self.report.ok, "an empty polygon is not an error")


class TestMarkerCompleteness(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.patch = mock.patch.object(W, "WALK_GRAPH_DIR", Path(self.tmp.name))
        self.patch.start()

    def tearDown(self):
        self.patch.stop()
        self.tmp.cleanup()

    def _write(self, requested, fetched):
        W.write_marker(7, BATCH, W.DEFAULT_BUFFER_M, FakeGraph(),
                       parts_requested=requested, parts_fetched=fetched)

    def test_a_complete_batch_is_current(self):
        self._write(2, 2)
        ok, why = W.cache_is_current(7, BATCH, W.DEFAULT_BUFFER_M)
        self.assertTrue(ok, why)

    def test_a_batch_missing_a_part_is_never_current(self):
        self._write(11, 10)
        ok, why = W.cache_is_current(7, BATCH, W.DEFAULT_BUFFER_M)
        self.assertFalse(ok)
        self.assertIn("10 of 11", why)

    def test_a_format_2_marker_without_part_counts_is_stale(self):
        # Every cache written by the broken version must be re-downloaded,
        # because none of them can say whether it has a hole.
        data = W.batch_fingerprint(BATCH, W.DEFAULT_BUFFER_M)
        data["nodes"] = 100
        W.marker_path(7).write_text(json.dumps(data), encoding="utf-8")
        ok, why = W.cache_is_current(7, BATCH, W.DEFAULT_BUFFER_M)
        self.assertFalse(ok)
        self.assertIn("completeness", why)

    def test_changing_the_station_list_still_invalidates(self):
        self._write(2, 2)
        other = BATCH + [FakeStation("VIRAR", 19.46, 72.81)]
        ok, why = W.cache_is_current(7, other, W.DEFAULT_BUFFER_M)
        self.assertFalse(ok)
        self.assertIn("stations", why)

    def test_the_format_version_was_bumped_past_the_broken_one(self):
        self.assertGreaterEqual(W.CACHE_FORMAT_VERSION, 3)


if __name__ == "__main__":
    unittest.main()


# Batch 11's real geometry, to scale. The union of these five stations'
# buffers is ONE Shapely polygon -- Thane/Kalva/Digha in the west and
# Mumbra/Diva in the east, joined through a neck about 100 m wide -- so
# polygon_parts had nothing to split and osmnx returned the western lobe
# alone, stopping dead at longitude 73.0097.
THANE = FakeStation("THANE", 19.18618, 72.97545)
KALVA = FakeStation("KALVA", 19.19743, 72.99843)
DIGHA = FakeStation("DIGHA_GAON", 19.17726, 73.00320)
MUMBRA = FakeStation("MUMBRA", 19.18994, 73.02308)
DIVA = FakeStation("DIVA_JN", 19.18970, 73.04142)
BATCH_11 = [THANE, KALVA, DIGHA, MUMBRA, DIVA]


class NodesView:
    """Just enough of a networkx graph for uncovered_stations."""

    def __init__(self, coords):
        self._coords = coords

    def __call__(self, data=True):
        return [(i, {"y": lat, "x": lon})
                for i, (lat, lon) in enumerate(self._coords)]


class GraphWithNodes(FakeGraph):
    def __init__(self, coords):
        self.coords = list(coords)
        self.nodes = NodesView(self.coords)

    def number_of_nodes(self):
        return len(self.coords)


class TestUncoveredStations(unittest.TestCase):
    """A batch is only worth what it covers, so check it against that."""

    def test_the_lobe_that_batch_eleven_lost(self):
        # Street everywhere in the western lobe, nothing past 73.0097.
        west = GraphWithNodes([(s.lat, s.lon) for s in (THANE, KALVA, DIGHA)])
        missed = W.uncovered_stations(west, BATCH_11, W.STATION_SNAP_MAX_M)
        self.assertEqual([s.stop_id for s in missed], ["MUMBRA", "DIVA_JN"])

    def test_a_fully_covered_batch_reports_nothing(self):
        whole = GraphWithNodes([(s.lat, s.lon) for s in BATCH_11])
        self.assertEqual(W.uncovered_stations(whole, BATCH_11,
                                              W.STATION_SNAP_MAX_M), [])

    def test_a_graph_with_no_nodes_misses_every_station(self):
        # min() over an empty sequence raises, and the answer it would have
        # given is "all of them" anyway.
        self.assertEqual(
            W.uncovered_stations(GraphWithNodes([]), BATCH_11, 400.0),
            BATCH_11)

    def test_the_limit_is_the_distance_asked_for(self):
        # 0.0009 deg of latitude is 100.1 m here, so 101 m keeps it and
        # 100 m does not. The limit is a real threshold, not a rounded guess.
        near = GraphWithNodes([(MUMBRA.lat + 0.0009, MUMBRA.lon)])
        self.assertEqual(W.uncovered_stations(near, [MUMBRA], 101.0), [])
        self.assertEqual(W.uncovered_stations(near, [MUMBRA], 100.0), [MUMBRA])

    def test_the_nearest_node_decides_not_the_first(self):
        # A far node listed first must not shadow a near one listed later.
        g = GraphWithNodes([(DIVA.lat, DIVA.lon), (MUMBRA.lat, MUMBRA.lon)])
        self.assertEqual(W.uncovered_stations(g, [MUMBRA], 400.0), [])


class TestRefetchForStation(unittest.TestCase):
    def setUp(self):
        from pipeline.report import RunReport
        self.report = RunReport()

    def test_it_asks_for_that_station_alone(self):
        # The whole point: a single-station buffer is a circle, and a circle
        # has no second lobe for osmnx to drop.
        g = FakeGraph()
        ox = mock.Mock()
        ox.graph_from_polygon.return_value = g
        with mock.patch.object(W, "buffer_polygon") as bp:
            got, why = W.refetch_for_station(ox, MUMBRA, 1200.0, 11, self.report)
        bp.assert_called_once_with([MUMBRA], 1200.0)
        self.assertIs(got, g)
        self.assertIsNone(why)
        self.assertTrue(self.report.ok)

    def test_an_unreachable_refetch_is_an_error(self):
        # This one must stop the batch being stamped: it is a hole, not a fact.
        ox = mock.Mock()
        ox.graph_from_polygon.side_effect = ConnectionError("refused")
        with mock.patch.object(W, "buffer_polygon"), mock.patch("time.sleep"):
            got, why = W.refetch_for_station(ox, MUMBRA, 1200.0, 11, self.report)
        self.assertIsNone(got)
        self.assertEqual(why, "unreachable")
        self.assertFalse(self.report.ok)

    def test_an_empty_refetch_is_a_fact_not_a_hole(self):
        # A station with genuinely no walkable way inside its own circle is a
        # complete answer. Treating it as a failure would make the batch
        # re-download on every run, for ever, without ever changing.
        empty = type("InsufficientResponseError", (Exception,), {})
        ox = mock.Mock()
        ox.graph_from_polygon.side_effect = empty("nothing here")
        with mock.patch.object(W, "buffer_polygon"), mock.patch("time.sleep"):
            got, why = W.refetch_for_station(ox, MUMBRA, 1200.0, 11, self.report)
        self.assertIsNone(got)
        self.assertEqual(why, "empty")
        self.assertTrue(self.report.ok, "an empty circle is not a download failure")


class TestRepairStationCoverage(unittest.TestCase):
    """The wiring: who gets re-fetched, and what blocks the stamp.

    Format 3 can honestly record "2 of 2 parts fetched" for a batch that
    stops 1.5 km short of a station, so completeness of the DOWNLOAD is not
    completeness of the RESULT. This checks the result.
    """

    def setUp(self):
        from pipeline.report import RunReport
        self.report = RunReport()
        # compose is the only networkx call in the helper; keep the test free
        # of the geospatial stack by merging coordinate lists instead.
        patch = mock.patch.object(
            W, "nx_compose",
            lambda a, b: GraphWithNodes(a.coords + b.coords))
        patch.start()
        self.addCleanup(patch.stop)

    def _west_lobe(self):
        return GraphWithNodes([(s.lat, s.lon) for s in (THANE, KALVA, DIGHA)])

    def test_a_covered_batch_downloads_nothing(self):
        whole = GraphWithNodes([(s.lat, s.lon) for s in BATCH_11])
        with mock.patch.object(W, "refetch_for_station") as rf:
            g, unreachable = W.repair_station_coverage(
                None, whole, BATCH_11, 1200.0, 11, self.report)
        rf.assert_not_called()
        self.assertIs(g, whole)
        self.assertEqual(unreachable, 0)

    def test_each_uncovered_station_gets_its_own_fetch(self):
        def fake(ox, st, buffer_m, idx, report):
            return GraphWithNodes([(st.lat, st.lon)]), None

        with mock.patch.object(W, "refetch_for_station", side_effect=fake) as rf:
            g, unreachable = W.repair_station_coverage(
                None, self._west_lobe(), BATCH_11, 1200.0, 11, self.report)
        self.assertEqual([c.args[1].stop_id for c in rf.call_args_list],
                         ["MUMBRA", "DIVA_JN"])
        self.assertEqual(unreachable, 0)
        self.assertEqual(W.uncovered_stations(g, BATCH_11, W.STATION_SNAP_MAX_M),
                         [], "the repaired graph must cover the whole batch")

    def test_an_unreachable_repair_is_counted_so_the_batch_is_not_stamped(self):
        with mock.patch.object(W, "refetch_for_station",
                               return_value=(None, "unreachable")):
            _, unreachable = W.repair_station_coverage(
                None, self._west_lobe(), BATCH_11, 1200.0, 11, self.report)
        self.assertEqual(unreachable, 2)

    def test_a_station_that_stays_uncovered_does_not_block_the_stamp(self):
        # Its own circle came back and there is genuinely no street in it.
        # Refusing to stamp here would re-download the batch on every run for
        # ever, and the answer would never change.
        with mock.patch.object(W, "refetch_for_station",
                               return_value=(GraphWithNodes([]), None)):
            _, unreachable = W.repair_station_coverage(
                None, self._west_lobe(), BATCH_11, 1200.0, 11, self.report)
        self.assertEqual(unreachable, 0)
        self.assertIn("station_not_repaired", repr(self.report.warnings))

    def test_an_empty_own_buffer_is_not_an_unreachable_one(self):
        # Overpass answered for the station's own circle and there was no
        # walkable way in it. That is a complete answer about Mumbai, so it
        # must not be counted as a download hole -- counting it would stop
        # the batch being stamped and re-download it for ever.
        with mock.patch.object(W, "refetch_for_station",
                               return_value=(None, "empty")):
            _, unreachable = W.repair_station_coverage(
                None, self._west_lobe(), BATCH_11, 1200.0, 11, self.report)
        self.assertEqual(unreachable, 0)


class TestLoadCachedBatch(unittest.TestCase):
    """A cached batch is checked like a fetched one, and repairs are kept."""

    def setUp(self):
        from pipeline.report import RunReport
        self.report = RunReport()
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        d = mock.patch.object(W, "WALK_GRAPH_DIR", Path(self.tmp.name))
        d.start()
        self.addCleanup(d.stop)
        c = mock.patch.object(
            W, "nx_compose",
            lambda a, b: GraphWithNodes(a.coords + b.coords))
        c.start()
        self.addCleanup(c.stop)
        # The original download's part counts, which a repair must not invent.
        W.write_marker(11, BATCH_11, 1200.0, GraphWithNodes([]),
                       parts_requested=2, parts_fetched=2)
        self.cache = Path(self.tmp.name) / "batch_11.graphml"
        self.cache.write_text("<graphml/>")

    def _ox(self, loaded):
        ox = mock.Mock()
        ox.load_graphml.return_value = loaded
        return ox

    def test_a_covered_cache_is_returned_untouched(self):
        whole = GraphWithNodes([(s.lat, s.lon) for s in BATCH_11])
        ox = self._ox(whole)
        got = W.load_cached_batch(ox, self.cache, 11, BATCH_11, 1200.0, self.report)
        self.assertIs(got, whole)
        ox.save_graphml.assert_not_called()

    def test_a_truncated_cache_is_repaired_and_written_back(self):
        # Exactly batch 11: the file on disk is honest about its parts and
        # still stops 1.5 km short of Mumbra.
        west = GraphWithNodes([(s.lat, s.lon) for s in (THANE, KALVA, DIGHA)])
        ox = self._ox(west)
        with mock.patch.object(
                W, "refetch_for_station",
                side_effect=lambda o, st, b, i, r: (GraphWithNodes([(st.lat, st.lon)]), None)):
            got = W.load_cached_batch(ox, self.cache, 11, BATCH_11, 1200.0, self.report)

        self.assertEqual(
            W.uncovered_stations(got, BATCH_11, W.STATION_SNAP_MAX_M), [])
        ox.save_graphml.assert_called_once_with(got, self.cache)

        marker = json.loads(W.marker_path(11).read_text())
        self.assertEqual(marker["nodes"], 5, "the marker must describe the repaired file")
        self.assertEqual((marker["parts_requested"], marker["parts_fetched"]), (2, 2),
                         "a repair says nothing about the original download")
        self.assertTrue(W.cache_is_current(11, BATCH_11, 1200.0)[0])

    def test_a_cache_whose_repair_is_unreachable_is_left_alone_and_errors(self):
        west = GraphWithNodes([(s.lat, s.lon) for s in (THANE, KALVA, DIGHA)])
        ox = self._ox(west)
        with mock.patch.object(W, "refetch_for_station",
                               return_value=(None, "unreachable")):
            W.load_cached_batch(ox, self.cache, 11, BATCH_11, 1200.0, self.report)
        ox.save_graphml.assert_not_called()
        self.assertFalse(self.report.ok)

    def test_a_partly_repaired_cache_is_not_written_back(self):
        # Mumbra repairs, Diva cannot be reached. The graph in memory is now
        # better than the file, which is tempting -- but writing it back under
        # a marker that says "current" caches a hole, and a cached hole is
        # never reconsidered. That is the format 2 bug, with a nicer cause.
        west = GraphWithNodes([(s.lat, s.lon) for s in (THANE, KALVA, DIGHA)])
        ox = self._ox(west)

        def one_each(o, st, b, i, r):
            if st.stop_id == "MUMBRA":
                return GraphWithNodes([(st.lat, st.lon)]), None
            return None, "unreachable"

        with mock.patch.object(W, "refetch_for_station", side_effect=one_each):
            got = W.load_cached_batch(ox, self.cache, 11, BATCH_11, 1200.0,
                                      self.report)

        self.assertEqual([s.stop_id for s in
                          W.uncovered_stations(got, BATCH_11, W.STATION_SNAP_MAX_M)],
                         ["DIVA_JN"], "the partial repair did happen in memory")
        ox.save_graphml.assert_not_called()
        marker = json.loads(W.marker_path(11).read_text())
        self.assertEqual(marker["nodes"], 0, "the marker must still describe the file")
        self.assertFalse(self.report.ok)
