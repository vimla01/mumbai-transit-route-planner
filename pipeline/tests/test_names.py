"""Tests for station name matching -- the part most able to put a station in
the wrong place, so the tests lean on the refusal paths."""
from __future__ import annotations

import doctest
import json
import tempfile
import unittest
from pathlib import Path

from pipeline.clean import names as names_mod
from pipeline.clean.names import (
    MAX_MATCH_METRES,
    OsmStation,
    haversine_m,
    load_aliases,
    load_manual_coords,
    match_stations,
    normalise,
    suggest_aliases,
)
from pipeline.report import RunReport
from pipeline.tests import fixtures

PIPELINE_DIR = Path(__file__).resolve().parents[1]


def load_tests(loader, tests, ignore):  # noqa: ARG001
    tests.addTests(doctest.DocTestSuite(names_mod))
    return tests


class NormaliseTest(unittest.TestCase):
    def test_real_spelling_variants_collapse_together(self):
        pairs = [
            ("King's Circle", "KINGS CIRCLE"),
            ("Diva Junction", "DIVA JN"),
            ("Mahim Jn", "MAHIM JN"),
            ("Jogeshwari (Western Line)", "Jogeshwari"),
            ("CBD Belapur", "cbd belapur"),
            ("Baman-Dongri", "BAMAN DONGRI"),
        ]
        for a, b in pairs:
            with self.subTest(a=a, b=b):
                self.assertEqual(normalise(a), normalise(b))

    def test_genuinely_different_stations_do_not_collapse(self):
        # Matunga and Matunga Road are 375 m apart on different lines; merging
        # them would silently delete an interchange.
        self.assertNotEqual(normalise("MATUNGA"), normalise("MATUNGA ROAD"))
        self.assertNotEqual(normalise("DADAR"), normalise("DADAR EAST"))

    def test_noise_words_are_dropped(self):
        self.assertEqual(normalise("Andheri Railway Station"), "ANDHERI")


class HaversineTest(unittest.TestCase):
    def test_known_distance(self):
        # Parel (C) to Prabhadevi (W): ~355 m, the Phase 2 footpath target.
        d = haversine_m((19.0, 72.83), (19.0, 72.83))
        self.assertEqual(round(d), 0)
        d = haversine_m((19.0000, 72.8300), (19.0032, 72.8300))
        self.assertAlmostEqual(d, 355, delta=10)

    def test_symmetry(self):
        a, b = (19.018404, 72.843324), (19.0073619, 72.8359111)
        self.assertAlmostEqual(haversine_m(a, b), haversine_m(b, a), places=6)


class MatchTest(unittest.TestCase):
    def setUp(self):
        self.osm = [
            OsmStation("Andheri", 19.1193613, 72.8467688, "station"),
            OsmStation("Mahalaxmi", 18.9822972, 72.8241306, "station"),
            OsmStation("Faraway Place", 18.0, 72.0, "station"),
        ]
        self.reference = {
            "ANDHERI": (19.1193613, 72.8467688),
            "MAHALAKSHMI": (18.9822972, 72.8241306),
            "GAVHAN": (18.9390661, 73.0177371),
            "WRONGPLACE": (19.2, 72.9),
        }

    def test_exact_name_match(self):
        resolved, unresolved = match_stations(
            ["ANDHERI"], self.osm, self.reference, {}, {}, RunReport()
        )
        self.assertEqual(unresolved, [])
        self.assertEqual(resolved["ANDHERI"].source, "osm_exact")
        self.assertEqual(resolved["ANDHERI"].osm_name, "Andheri")

    def test_alias_match(self):
        resolved, unresolved = match_stations(
            ["MAHALAKSHMI"], self.osm, self.reference,
            {"MAHALAKSHMI": "Mahalaxmi"}, {}, RunReport(),
        )
        self.assertEqual(unresolved, [])
        self.assertEqual(resolved["MAHALAKSHMI"].source, "osm_alias")

    def test_manual_coordinate_is_the_last_resort(self):
        resolved, unresolved = match_stations(
            ["GAVHAN"], self.osm, self.reference, {},
            {"GAVHAN": (18.9390661, 73.0177371)}, RunReport(),
        )
        self.assertEqual(unresolved, [])
        self.assertEqual(resolved["GAVHAN"].source, "manual")

    def test_station_with_no_match_is_returned_not_guessed(self):
        resolved, unresolved = match_stations(
            ["NOWHERE"], self.osm, self.reference, {}, {}, RunReport()
        )
        self.assertEqual(unresolved, ["NOWHERE"])
        self.assertNotIn("NOWHERE", resolved)

    def test_name_match_far_from_reference_is_refused(self):
        # An alias pointing at the wrong town must not be accepted just
        # because the name lines up.
        report = RunReport()
        resolved, unresolved = match_stations(
            ["WRONGPLACE"], self.osm, self.reference,
            {"WRONGPLACE": "Faraway Place"}, {}, report,
        )
        self.assertEqual(unresolved, ["WRONGPLACE"])
        self.assertNotIn("WRONGPLACE", resolved)
        self.assertIn("osm_match_too_far", {p.kind for p in report.errors})

    def test_nearest_candidate_wins_when_a_name_is_duplicated(self):
        osm = [
            OsmStation("Jogeshwari", 19.1369988, 72.8491822, "station"),
            OsmStation("Jogeshwari", 19.1300000, 72.8400000, "station"),
        ]
        resolved, _ = match_stations(
            ["JOGESHWARI"], osm, {"JOGESHWARI": (19.1369988, 72.8491822)}, {}, {}, RunReport()
        )
        self.assertLess(resolved["JOGESHWARI"].distance_from_reference_m, 5)

    def test_matching_never_applies_fuzzy_results_automatically(self):
        # "Mahalakshmi" vs "Mahalaxmi" is an easy fuzzy win, but without an
        # alias row it must stay unresolved -- no silent auto-merge.
        resolved, unresolved = match_stations(
            ["MAHALAKSHMI"], self.osm, self.reference, {}, {}, RunReport()
        )
        self.assertEqual(unresolved, ["MAHALAKSHMI"])
        self.assertEqual(resolved, {})


class SuggestTest(unittest.TestCase):
    def test_suggestions_are_ranked_by_distance(self):
        osm = [
            OsmStation("Far", 19.5, 72.9, "station"),
            OsmStation("Near", 19.0001, 72.8001, "station"),
        ]
        out = suggest_aliases(["X"], osm, {"X": (19.0, 72.8)})
        self.assertEqual(out["X"][0][1] < out["X"][1][1], True)
        self.assertEqual(out["X"][0][0], "Near")


class DataFileTest(unittest.TestCase):
    """The checked-in data files must stay loadable and self-consistent."""

    def test_aliases_file_loads(self):
        aliases = load_aliases(PIPELINE_DIR / "aliases.csv")
        self.assertGreaterEqual(len(aliases), 16)
        self.assertEqual(aliases[normalise("CSMT")], "Mumbai CSMT")

    def test_manual_coords_file_loads_and_is_in_mumbai(self):
        manual = load_manual_coords(PIPELINE_DIR / "aliases.csv")
        self.assertIn("GAVHAN", manual)
        lat, lon = manual["GAVHAN"]
        # Sanity-bound the coordinate so a typo cannot place it in the sea.
        self.assertTrue(18.0 < lat < 20.5, lat)
        self.assertTrue(72.0 < lon < 74.0, lon)

    def test_comment_lines_are_not_parsed_as_data(self):
        aliases = load_aliases(PIPELINE_DIR / "aliases.csv")
        self.assertFalse(any(k.startswith("#") for k in aliases))


class LoadOsmTest(unittest.TestCase):
    def test_proposed_and_entrance_features_are_skipped(self):
        payload = {
            "elements": [
                {"type": "node", "id": 1, "lat": 19.0, "lon": 72.8,
                 "tags": {"name": "Real", "railway": "station"}},
                {"type": "node", "id": 2, "lat": 19.1, "lon": 72.9,
                 "tags": {"name": "Someday", "railway": "proposed"}},
                {"type": "node", "id": 3, "lat": 19.2, "lon": 72.95,
                 "tags": {"name": "Door", "railway": "subway_entrance"}},
                {"type": "way", "id": 4, "center": {"lat": 19.3, "lon": 73.0},
                 "tags": {"name": "AreaStation", "railway": "station"}},
                {"type": "node", "id": 5, "lat": 19.4, "lon": 73.1,
                 "tags": {"railway": "station"}},  # unnamed
            ]
        }
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "osm.json"
            p.write_text(json.dumps(payload), encoding="utf-8")
            got = names_mod.load_osm_stations(p)
        self.assertEqual(sorted(s.name for s in got), ["AreaStation", "Real"])

    def test_way_centre_is_used_as_the_position(self):
        with tempfile.TemporaryDirectory() as d:
            p = Path(d) / "osm.json"
            p.write_text(json.dumps(fixtures.osm_payload([("A", 19.0, 72.8)])), encoding="utf-8")
            got = names_mod.load_osm_stations(p)
        self.assertEqual((got[0].lat, got[0].lon), (19.0, 72.8))


if __name__ == "__main__":
    unittest.main()
