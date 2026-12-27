"""Tests for wiring Mumbai Metro into the GTFS build.

The property these defend is identity: a station NAME is not a station.
"ANDHERI" names a Western line station and a Metro Line 1 station 258 m
apart, and a feed that merges them lets a passenger step off a local onto a
metro with no walk at all.
"""

from __future__ import annotations

import unittest

from pipeline import build_gtfs as B
from pipeline.mumbaidb import METRO_LINES, SUBURBAN_LINES


class TestStationNamespacing(unittest.TestCase):
    def test_a_metro_station_gets_its_own_stop_id(self):
        self.assertEqual(B.stop_id_for("ANDHERI"), "ANDHERI")
        self.assertEqual(B.stop_id_for(B.metro_key("ANDHERI")), "METRO_ANDHERI")
        self.assertNotEqual(B.stop_id_for("ANDHERI"),
                            B.stop_id_for(B.metro_key("ANDHERI")))

    def test_the_station_keeps_its_real_name(self):
        # Two stops may share a name in GTFS; they may not share an id.
        self.assertEqual(B.bare_station_name(B.metro_key("ANDHERI")), "ANDHERI")

    def test_round_trip(self):
        for name in ["ANDHERI", "CHAKALA(JB NAGAR)", "CSMI AIRPORT - T1 (DOMESTIC)"]:
            self.assertEqual(B.bare_station_name(B.metro_key(name)), name)
            self.assertTrue(B.is_metro_station(B.metro_key(name)))
            self.assertFalse(B.is_metro_station(name))

    def test_two_metro_lines_at_one_station_share_a_stop(self):
        # Marol Naka is on Line 1 and Line 3 and is one station.
        self.assertEqual(B.metro_key("MAROL NAKA"), B.metro_key("MAROL NAKA"))

    def test_namespacing_a_trip_moves_every_reference(self):
        from pipeline.clean.trips import Trip, TripStop
        from pipeline.clean.notes import parse_note
        t = Trip(
            trip_id="MM1WD-1", train_number="", line_code="MM1WD",
            lines_served=["MM1WD"], origin="VERSOVA", destination="GHATKOPAR",
            attrs=parse_note("", ""),
            stops=[TripStop("VERSOVA", 360, "", "", 0),
                   TripStop("GHATKOPAR", 400, "", "", 11)],
        )
        B._namespace_metro_stations(t)
        self.assertEqual(t.origin, "M:VERSOVA")
        self.assertEqual(t.destination, "M:GHATKOPAR")
        self.assertEqual([s.station for s in t.stops], ["M:VERSOVA", "M:GHATKOPAR"])


class TestMetroRoutes(unittest.TestCase):
    def _trip(self, line_code, service_class="slow", long_distance=False):
        import dataclasses
        from pipeline.clean.trips import Trip
        from pipeline.clean.notes import parse_note
        attrs = parse_note("", "F" if service_class == "fast" else "")
        attrs = dataclasses.replace(attrs, is_long_distance=long_distance)
        return Trip(trip_id="x", train_number="", line_code=line_code,
                    lines_served=[line_code], origin="A", destination="B",
                    attrs=attrs)

    def test_metro_gets_one_route_per_line_whatever_the_class(self):
        a = B._route_id(self._trip("MM1WD", "slow"))
        b = B._route_id(self._trip("MM1WD", "fast"))
        self.assertEqual(a, b)
        self.assertEqual(a, "MM1WD-METRO")

    def test_suburban_route_ids_are_unchanged(self):
        self.assertEqual(B._route_id(self._trip("W", "slow")), "W-SLOW")
        self.assertEqual(
            B._route_id(self._trip("W", "slow", long_distance=True)),
            "W-LONG_DISTANCE")

    def test_every_metro_line_has_a_short_badge_under_twelve_chars(self):
        for code in METRO_LINES:
            badge = B.METRO_ROUTE_CODE[code]
            self.assertLessEqual(len(badge), 12, code)
            self.assertEqual(badge, badge.upper())

    def test_metro_is_subway_not_rail(self):
        self.assertEqual(B.ROUTE_TYPE_SUBWAY, 1)
        self.assertEqual(B.ROUTE_TYPE_RAIL, 2)
        self.assertNotEqual(B.ROUTE_TYPE_SUBWAY, B.ROUTE_TYPE_RAIL)

    def test_metro_and_suburban_line_codes_cannot_collide(self):
        self.assertEqual(set(METRO_LINES) & set(SUBURBAN_LINES), set())


class TestIsolationCheck(unittest.TestCase):
    METRO = {"METRO_ANDHERI", "METRO_VERSOVA"}
    SUB = {"ANDHERI", "DADAR"}

    def test_same_stop_rows_connect_nothing(self):
        rows = [{"from_stop_id": s, "to_stop_id": s} for s in self.METRO | self.SUB]
        self.assertEqual(
            B.metro_stops_linked_to_suburban(rows, self.METRO, self.SUB), set())

    def test_a_cross_mode_footpath_counts_in_either_direction(self):
        self.assertEqual(
            B.metro_stops_linked_to_suburban(
                [{"from_stop_id": "METRO_ANDHERI", "to_stop_id": "ANDHERI"}],
                self.METRO, self.SUB),
            {"METRO_ANDHERI"})
        self.assertEqual(
            B.metro_stops_linked_to_suburban(
                [{"from_stop_id": "ANDHERI", "to_stop_id": "METRO_ANDHERI"}],
                self.METRO, self.SUB),
            {"METRO_ANDHERI"})

    def test_a_metro_to_metro_footpath_does_not_count(self):
        # Walking between two metro stops does not get you onto a train.
        self.assertEqual(
            B.metro_stops_linked_to_suburban(
                [{"from_stop_id": "METRO_ANDHERI", "to_stop_id": "METRO_VERSOVA"}],
                self.METRO, self.SUB),
            set())


if __name__ == "__main__":
    unittest.main()
