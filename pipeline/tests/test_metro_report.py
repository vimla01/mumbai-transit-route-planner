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
            ["CHURCHGATE METRO"], everything, {}, {})
        self.assertEqual(unmatched, [])
        self.assertEqual(ambiguous, {})
        # The subway node, not the suburban one 443 m away.
        self.assertAlmostEqual(resolved["CHURCHGATE METRO"].lat, 18.93149)
        self.assertEqual(resolved["CHURCHGATE METRO"].source, "osm_metro")

    def test_with_no_subway_node_it_reports_unmatched_rather_than_guessing(self):
        only_suburban = [osm("Churchgate", 18.93548, 72.82717)]
        resolved, unmatched, ambiguous = metro_report._resolve_line(
            ["CHURCHGATE METRO"], only_suburban, {}, {})
        self.assertEqual(resolved, {})
        self.assertEqual(unmatched, ["CHURCHGATE METRO"])


class TestAmbiguity(unittest.TestCase):
    def test_namesakes_too_far_apart_to_fold_are_reported_not_picked(self):
        pool = [
            osm("Kurla", 19.0650, 72.8790, station="subway"),
            osm("Kurla", 19.1000, 72.9100, station="subway"),   # ~4.8 km away
        ]
        resolved, unmatched, ambiguous = metro_report._resolve_line(
            ["KURLA"], pool, {}, {})
        self.assertEqual(resolved, {})
        self.assertEqual(unmatched, [])
        self.assertIn("KURLA", ambiguous)
        self.assertEqual(len(ambiguous["KURLA"]), 2)

    def test_namesakes_close_enough_are_folded_into_one_station(self):
        # Marol Naka: the Line 1 / Line 3 interchange, 103 m apart in OSM.
        pool = [
            osm("Marol Naka", 19.10850, 72.87858, station="subway"),
            osm("Marol Naka", 19.10815, 72.87949, station="subway"),
        ]
        resolved, unmatched, ambiguous = metro_report._resolve_line(
            ["MAROL NAKA"], pool, {}, {})
        self.assertEqual((unmatched, ambiguous), ([], {}))
        self.assertIn("MAROL NAKA", resolved)


class TestAliasesAndManualCoords(unittest.TestCase):
    def test_an_alias_is_applied_when_given(self):
        pool = [osm("Ghatkopar L1", 19.08600, 72.90800, station="subway")]
        resolved, unmatched, _ = metro_report._resolve_line(
            ["GHATKOPAR"], pool, {"GHATKOPAR": "Ghatkopar L1"}, {})
        self.assertEqual(unmatched, [])
        self.assertEqual(resolved["GHATKOPAR"].osm_name, "Ghatkopar L1")
        self.assertEqual(resolved["GHATKOPAR"].source, "osm_metro_alias")

    def test_a_manual_coordinate_wins_over_matching(self):
        pool = [osm("Somewhere Else", 19.0, 72.9, station="subway")]
        resolved, _, _ = metro_report._resolve_line(
            ["BKC"], pool, {}, {"BKC": (19.0654, 72.8686)})
        self.assertEqual((resolved["BKC"].lat, resolved["BKC"].lon),
                         (19.0654, 72.8686))
        self.assertEqual(resolved["BKC"].source, "manual")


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


class TestDuplicateNodeCollapsing(unittest.TestCase):
    def test_folds_two_nodes_with_one_name_that_are_close(self):
        pool = [
            osm("Marol Naka", 19.10850, 72.87858, station="subway"),
            osm("Marol Naka", 19.10815, 72.87949, station="subway"),
        ]
        out, collapsed = N.collapse_duplicate_nodes(pool)
        self.assertEqual(len(out), 1)
        self.assertEqual(len(collapsed), 1)
        name, spread, n = collapsed[0]
        self.assertEqual((name, n), ("Marol Naka", 2))
        self.assertLess(spread, N.DUPLICATE_NODE_MAX_M)

    def test_leaves_far_apart_namesakes_ambiguous(self):
        # Two real stations that happen to share a name must NOT be fused.
        pool = [
            osm("Churchgate", 18.93548, 72.82717, station="subway"),
            osm("Churchgate", 18.90000, 72.80000, station="subway"),
        ]
        out, collapsed = N.collapse_duplicate_nodes(pool)
        self.assertEqual(len(out), 2)
        self.assertEqual(collapsed, [])
        # And they then surface as ambiguous rather than being picked.
        _, _, ambiguous = metro_report._resolve_line(["CHURCHGATE"], pool, {}, {})
        self.assertIn("CHURCHGATE", ambiguous)

    def test_the_threshold_has_margin_over_real_station_spacing(self):
        # Closest genuinely different metro stations measured: 638 m.
        self.assertLess(N.DUPLICATE_NODE_MAX_M, 638 / 2)

    def test_collapsing_keeps_a_real_node_not_an_average(self):
        a = osm("Eksar", 19.24038, 72.84345, station="subway")
        b = osm("Eksar", 19.24032, 72.84342, station="subway")
        out, _ = N.collapse_duplicate_nodes([a, b])
        self.assertIn((out[0].lat, out[0].lon), [(a.lat, a.lon), (b.lat, b.lon)])


class TestAliasScoping(unittest.TestCase):
    """A metro alias must never be visible to the suburban build."""

    def _write(self, body):
        import tempfile
        from pathlib import Path
        d = tempfile.mkdtemp()
        p = Path(d) / "aliases.csv"
        p.write_text(
            "timetable_name,osm_name,manual_lat,manual_lon,verified_m,note,scope\n"
            + body, encoding="utf-8")
        return p

    def test_a_metro_row_is_hidden_from_the_global_scope(self):
        p = self._write("ANDHERI,Andheri L1,,,,metro station,metro\n")
        self.assertEqual(N.load_aliases(p), {})
        self.assertEqual(N.load_aliases(p, scope="metro"), {"ANDHERI": "Andheri L1"})

    def test_an_unscoped_row_is_visible_everywhere(self):
        p = self._write("CSMT,Mumbai CSMT,,,112,OSM prefixes Mumbai,\n")
        self.assertEqual(N.load_aliases(p), {"CSMT": "Mumbai CSMT"})
        self.assertEqual(N.load_aliases(p, scope="metro"), {"CSMT": "Mumbai CSMT"})

    def test_a_file_with_no_scope_column_behaves_as_before(self):
        import tempfile
        from pathlib import Path
        d = tempfile.mkdtemp()
        p = Path(d) / "aliases.csv"
        p.write_text("timetable_name,osm_name,manual_lat,manual_lon,verified_m,note\n"
                     "KALYAN,Kalyan Junction,,,90,OSM appends Junction\n",
                     encoding="utf-8")
        self.assertEqual(N.load_aliases(p), {"KALYAN": "Kalyan Junction"})


class TestAliasLookupKey(unittest.TestCase):
    def test_a_name_with_punctuation_finds_its_alias(self):
        # Regression: load_aliases keys on normalise(), so _resolve_line must
        # look up the same way. "CHAKALA(JB NAGAR)" normalises to
        # "CHAKALA JB NAGAR" and a raw-name lookup silently missed it.
        pool = [osm("Chakala - J.B. Nagar", 19.1110, 72.8600, station="subway")]
        aliases = {N.normalise("CHAKALA(JB NAGAR)"): "Chakala - J.B. Nagar"}
        resolved, unmatched, _ = metro_report._resolve_line(
            ["CHAKALA(JB NAGAR)"], pool, aliases, {})
        self.assertEqual(unmatched, [])
        self.assertEqual(resolved["CHAKALA(JB NAGAR)"].osm_name,
                         "Chakala - J.B. Nagar")


class TestShippedAliasFile(unittest.TestCase):
    """Checks on pipeline/aliases.csv that need no downloaded data."""

    def setUp(self):
        self.rows = N.read_csv_rows(N.ALIASES_CSV)
        self.metro = [r for r in self.rows
                      if (r.get("scope") or "").strip().lower() == "metro"]

    def test_every_metro_row_records_why(self):
        for r in self.metro:
            self.assertTrue((r.get("note") or "").strip(),
                            f"{r['timetable_name']} has no note")

    def test_no_metro_row_claims_a_verified_distance(self):
        # There is no reference coordinate to measure against for metro, so a
        # number here would be invented. See docs/DATA_SOURCES.md 10.5.
        for r in self.metro:
            self.assertEqual((r.get("verified_m") or "").strip(), "",
                             f"{r['timetable_name']} claims a verified_m")

    def test_names_that_exist_on_both_networks_are_metro_scoped(self):
        # ANDHERI and GHATKOPAR name a suburban station too. An unscoped row
        # for either would be a false statement in the sign-off record.
        scoped = {(r.get("timetable_name") or "").strip() for r in self.metro}
        for shared in ("ANDHERI", "GHATKOPAR"):
            matching = [r for r in self.rows
                        if (r.get("timetable_name") or "").strip() == shared]
            self.assertTrue(matching, f"{shared} row missing")
            self.assertIn(shared, scoped)

    def test_the_suburban_alias_set_is_unchanged_by_the_metro_rows(self):
        glob = N.load_aliases()
        for r in self.metro:
            self.assertNotIn(N.normalise(r["timetable_name"]), glob)
