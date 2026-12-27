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
