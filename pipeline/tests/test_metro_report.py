"""Tests for metro station matching.

The point of these is the SAFETY property, not the hit rate: metro names must
never resolve to a suburban station, because Mobond's "CHURCHGATE METRO" and
the Western line's "CHURCHGATE" are different stations 443 m apart and merging
them would corrupt every journey through either.
"""

from __future__ import annotations

import unittest

from pipeline import metro_report
from pipeline.clean import names as N


def osm(name, lat, lon, station="", railway="station"):
    return N.OsmStation(name=name, lat=lat, lon=lon, railway=railway, station=station)


class TestNormaliseMetro(unittest.TestCase):
    def test_drops_the_metro_disambiguator(self):
        self.assertEqual(N.normalise_metro("CHURCHGATE METRO"), "CHURCHGATE")
        self.assertEqual(N.normalise_metro("DADAR METRO"), "DADAR")

    def test_agrees_with_normalise_when_there_is_no_suffix(self):
        for name in ["VERSOVA", "Saki Naka", "D N Nagar", "Aarey JVLR"]:
            self.assertEqual(N.normalise_metro(name), N.normalise(name))

    def test_plain_normalise_keeps_metro_so_suburban_cannot_collide(self):
        # This is the invariant that makes normalise_metro safe to scope to
        # the subway pool: the GLOBAL normaliser must still tell them apart.
        self.assertNotEqual(N.normalise("DADAR METRO"), N.normalise("DADAR"))


class TestSubwayPool(unittest.TestCase):
    def test_keeps_only_subway_tagged_features(self):
        pool = N.subway_stations([
            osm("Churchgate", 18.93548, 72.82717),                    # suburban
            osm("Churchgate", 18.93149, 72.82694, station="subway"),  # metro
            osm("Dadar East", 19.01625, 72.85223, station="monorail"),
        ])
        self.assertEqual([(o.name, o.lat) for o in pool],
                         [("Churchgate", 18.93149)])

    def test_metro_name_cannot_match_a_suburban_station(self):
        everything = [
            osm("Churchgate", 18.93548, 72.82717),
            osm("Churchgate", 18.93149, 72.82694, station="subway"),
        ]
        resolved, unmatched, ambiguous = metro_report._resolve_line(
            ["CHURCHGATE METRO"], N.subway_stations(everything), {}, {})
        self.assertEqual(unmatched, [])
        self.assertEqual(ambiguous, {})
        # The subway node, not the suburban one 443 m away.
        self.assertAlmostEqual(resolved["CHURCHGATE METRO"].lat, 18.93149)

    def test_with_no_subway_node_it_reports_unmatched_rather_than_guessing(self):
        only_suburban = [osm("Churchgate", 18.93548, 72.82717)]
        resolved, unmatched, ambiguous = metro_report._resolve_line(
            ["CHURCHGATE METRO"], N.subway_stations(only_suburban), {}, {})
        self.assertEqual(resolved, {})
        self.assertEqual(unmatched, ["CHURCHGATE METRO"])


class TestAmbiguity(unittest.TestCase):
    def test_two_nodes_with_one_name_are_reported_not_picked(self):
        pool = [
            osm("Marol Naka", 19.10850, 72.87858, station="subway"),
            osm("Marol Naka", 19.10815, 72.87949, station="subway"),
        ]
        resolved, unmatched, ambiguous = metro_report._resolve_line(
            ["MAROL NAKA"], pool, {}, {})
        self.assertEqual(resolved, {})
        self.assertEqual(unmatched, [])
        self.assertIn("MAROL NAKA", ambiguous)
        self.assertEqual(len(ambiguous["MAROL NAKA"]), 2)


class TestAliasesAndManualCoords(unittest.TestCase):
    def test_an_alias_is_applied_when_given(self):
        pool = [osm("Ghatkopar L1", 19.08600, 72.90800, station="subway")]
        resolved, unmatched, _ = metro_report._resolve_line(
            ["GHATKOPAR"], pool, {"GHATKOPAR": "Ghatkopar L1"}, {})
        self.assertEqual(unmatched, [])
        self.assertEqual(resolved["GHATKOPAR"].name, "Ghatkopar L1")

    def test_a_manual_coordinate_wins_over_matching(self):
        pool = [osm("Somewhere Else", 19.0, 72.9, station="subway")]
        resolved, _, _ = metro_report._resolve_line(
            ["BKC"], pool, {}, {"BKC": (19.0654, 72.8686)})
        self.assertEqual(resolved["BKC"], (19.0654, 72.8686))


class TestSuggestions(unittest.TestCase):
    def test_name_similarity_surfaces_a_match_distance_would_miss(self):
        # The real Line 1 case: the interpolated position lands on the wrong
        # station, so distance alone ranks Jagruti Nagar first.
        pool = [
            osm("Jagruti Nagar", 19.0900, 72.9100, station="subway"),
            osm("Ghatkopar L1", 19.0860, 72.9080, station="subway"),
        ]
        at = (19.0900, 72.9100)  # exactly on Jagruti Nagar
        ranked = metro_report._suggest(pool, "GHATKOPAR", at)
        self.assertEqual(ranked[0][3].name, "Ghatkopar L1")

    def test_it_ranks_by_name_alone_when_there_is_no_position(self):
        pool = [
            osm("Versova", 19.1310, 72.8210, station="subway"),
            osm("Andheri L1", 19.1190, 72.8470, station="subway"),
        ]
        ranked = metro_report._suggest(pool, "ANDHERI", None)
        self.assertEqual(ranked[0][3].name, "Andheri L1")

    def test_nothing_is_applied_by_suggesting(self):
        pool = [osm("Andheri L1", 19.1190, 72.8470, station="subway")]
        metro_report._suggest(pool, "ANDHERI", None)
        resolved, unmatched, _ = metro_report._resolve_line(
            ["ANDHERI"], pool, {}, {})
        self.assertEqual(resolved, {})
        self.assertEqual(unmatched, ["ANDHERI"])


class TestExpectedPosition(unittest.TestCase):
    def test_a_station_between_two_known_ones_is_interpolated(self):
        stations = ["A", "B", "C"]
        resolved = {
            "A": osm("A", 19.00, 72.80, station="subway"),
            "C": osm("C", 19.02, 72.80, station="subway"),
        }
        got = metro_report._expected_position(stations, 1, resolved)
        self.assertAlmostEqual(got[0], 19.01)

    def test_none_when_nothing_on_the_line_resolved(self):
        self.assertIsNone(
            metro_report._expected_position(["A", "B"], 0, {}))


class TestLineScope(unittest.TestCase):
    def test_only_the_three_mumbai_metro_lines_are_declared(self):
        from pipeline import mumbaidb
        self.assertEqual(sorted(mumbaidb.METRO_LINES), ["MM1WD", "MM3WD", "MMAD"])

    def test_metro_and_suburban_line_codes_do_not_overlap(self):
        from pipeline import mumbaidb
        self.assertEqual(
            set(mumbaidb.METRO_LINES) & set(mumbaidb.SUBURBAN_LINES), set())

    def test_no_weekend_variant_is_in_scope(self):
        # Guards the documented decision: no Saturday/Sunday service is built,
        # because MMAD's three variants carry no day labels and assigning them
        # by train count would be fabrication.
        from pipeline import mumbaidb
        for code in mumbaidb.METRO_LINES:
            self.assertFalse(code.endswith("WE"), code)


if __name__ == "__main__":
    unittest.main()
