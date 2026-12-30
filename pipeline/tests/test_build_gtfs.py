"""End-to-end build tests.

Two layers:

* `SyntheticBuildTest` runs the whole pipeline against a database we encode
  ourselves. It is offline, fast, and covers the awkward cases on purpose.
* `RealDataGoldenTest` runs against the actual mumbaidb.zip if it has been
  downloaded, and is skipped otherwise, so the suite still passes on a clean
  checkout and in CI without shipping licensed data.
"""
from __future__ import annotations

import collections
import csv
import doctest
import json
import tempfile
import unittest
from pathlib import Path

from pipeline import build_gtfs
from pipeline.build_gtfs import build, gtfs_time, stop_id_for
from pipeline.fetch import sources
from pipeline.tests import fixtures

REAL_ZIP = sources.MUMBAIDB_PATH
REAL_OSM = sources.OSM_STATIONS_PATH


def load_tests(loader, tests, ignore):  # noqa: ARG001
    tests.addTests(doctest.DocTestSuite(build_gtfs))
    return tests


def read_rows(path: Path) -> list[dict[str, str]]:
    with open(path, newline="", encoding="utf-8") as fh:
        return list(csv.DictReader(fh))


class HelperTest(unittest.TestCase):
    def test_gtfs_time_keeps_hours_past_midnight(self):
        self.assertEqual(gtfs_time(0), "00:00:00")
        self.assertEqual(gtfs_time(540), "09:00:00")
        self.assertEqual(gtfs_time(1439), "23:59:00")
        self.assertEqual(gtfs_time(1440), "24:00:00")
        self.assertEqual(gtfs_time(1540), "25:40:00")

    def test_stop_ids_are_safe_and_readable(self):
        self.assertEqual(stop_id_for("MAHIM JN"), "MAHIM_JN")
        self.assertEqual(stop_id_for("SEAWOOD DARAVE KARAVE"), "SEAWOOD_DARAVE_KARAVE")
        self.assertEqual(stop_id_for("Dadar"), "DADAR")

    def test_distinct_names_get_distinct_ids(self):
        self.assertNotEqual(stop_id_for("MATUNGA"), stop_id_for("MATUNGA ROAD"))


class SyntheticBuildTest(unittest.TestCase):
    """A two-line network exercising every transformation at once."""

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        root = Path(cls.tmp.name)
        cls.out = root / "gtfs"
        cls.zip_path = zip_path = root / "db.zip"
        cls.osm_path = osm_path = root / "osm.json"

        coords = {
            "ALPHA": (19.000, 72.800),
            "BETA": (19.010, 72.810),
            "GAMMA": (19.020, 72.820),
            "DELTA": (19.030, 72.830),
            "JUNCTION": (19.040, 72.840),
        }
        fixtures.build_zip(
            zip_path,
            {
                "W": {
                    "stations": ["ALPHA", "BETA", "JUNCTION"],
                    "trains": [
                        # 1: ordinary slow local
                        {"origin_idx": 0, "destination_idx": 2, "pattern": "S"},
                        # 2: AC fast, not on Sunday
                        {"origin_idx": 0, "destination_idx": 2, "pattern": "F",
                         "note": "AC, 15 CAR, Not on Sunday"},
                        # 3: crosses midnight
                        {"origin_idx": 0, "destination_idx": 2, "pattern": "S"},
                        # 4: Sunday only -> must be excluded entirely
                        {"origin_idx": 0, "destination_idx": 2, "pattern": "S",
                         "note": "Sunday Only"},
                        # 5: long-distance express
                        {"origin_idx": 0, "destination_idx": 2, "pattern": "F",
                         "note": "Somewhere - Mumbai Exp"},
                        # 6: through service, Western half only
                        {"origin_idx": 0, "destination_idx": 2, "pattern": "S",
                         "note": "HARBOUR"},
                    ],
                    "numbers": {1: "90001", 2: "90002", 3: "90003", 4: "90004",
                                5: "19001", 6: "98702"},
                    "records": {
                        "ALPHA": [(1, 540, 1), (2, 600, 2), (3, 1430, 1), (4, 700, 1),
                                  (5, 800, 3), (6, 900, 1)],
                        "BETA": [(1, 545, 1), (3, 1438, 1), (4, 705, 1), (6, 905, 1)],
                        "JUNCTION": [(1, 550, 2), (2, 610, 2), (3, 10, 1), (4, 710, 1),
                                     (5, 815, 1), (6, 910, 2)],
                        # stale duplicate spelling -> must be ignored
                        "ALPHAA": [(1, 999, 1)],
                    },
                },
                "H": {
                    "stations": ["JUNCTION", "GAMMA", "DELTA"],
                    "trains": [
                        # the same physical train 98702, full run
                        {"origin_idx": 0, "destination_idx": 2, "pattern": "S"},
                    ],
                    "numbers": {1: "98702"},
                    "records": {
                        "JUNCTION": [(1, 910, 2)],
                        "GAMMA": [(1, 920, 1)],
                        "DELTA": [(1, 930, 1)],
                    },
                },
            },
            coordinates=coords,
        )
        osm_path.write_text(
            json.dumps(fixtures.osm_payload([(n.title(), *c) for n, c in coords.items()])),
            encoding="utf-8",
        )
        # Footpaths for THIS feed's own stops. Passing a path explicitly also
        # guards the bug this test caught: build() must never silently merge
        # whatever footpaths happen to sit in the default location.
        cls.footpaths = root / "footpaths.csv"
        cls.footpaths.write_text(
            "from_stop_id,to_stop_id,walk_metres,walk_seconds,hops,straight_line_metres\n"
            "ALPHA,BETA,400.0,320,1,350.0\n"
            "BETA,ALPHA,400.0,320,1,350.0\n",
            encoding="utf-8",
        )
        cls.report = build(cls.out, zip_path=zip_path, osm_path=osm_path,
                           lines=["W", "H"], footpaths_path=cls.footpaths)
        cls.stops = read_rows(cls.out / "stops.txt")
        cls.trips = read_rows(cls.out / "trips.txt")
        cls.stop_times = read_rows(cls.out / "stop_times.txt")
        cls.routes = read_rows(cls.out / "routes.txt")
        cls.calendar = read_rows(cls.out / "calendar.txt")
        cls.transfers = read_rows(cls.out / "transfers.txt")

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def test_build_reports_no_errors(self):
        self.assertTrue(self.report.ok, self.report.render())

    def test_all_required_gtfs_files_are_written(self):
        for name in ("agency.txt", "stops.txt", "routes.txt", "trips.txt",
                     "stop_times.txt", "calendar.txt", "transfers.txt",
                     "feed_info.txt"):
            with self.subTest(name=name):
                self.assertTrue((self.out / name).exists(), name)

    def test_sunday_only_train_is_not_in_the_feed(self):
        self.assertNotIn("90004", [t["trip_id"] for t in self.trips])

    def test_through_service_is_one_trip_spanning_both_lines(self):
        matches = [t for t in self.trips if t["trip_id"] == "98702"]
        self.assertEqual(len(matches), 1)
        self.assertEqual(matches[0]["lokal_through_running"], "1")
        self.assertEqual(sorted(matches[0]["lokal_lines"].split("|")), ["H", "W"])
        seq = [r["stop_id"] for r in self.stop_times if r["trip_id"] == "98702"]
        self.assertEqual(seq, ["ALPHA", "BETA", "JUNCTION", "GAMMA", "DELTA"])

    def test_midnight_crossing_trip_uses_gtfs_24h_plus_times(self):
        times = [r["arrival_time"] for r in self.stop_times if r["trip_id"] == "90003"]
        self.assertEqual(times, ["23:50:00", "23:58:00", "24:10:00"])

    def test_stop_times_are_monotonic_within_every_trip(self):
        by_trip: dict[str, list[tuple[int, str]]] = {}
        for r in self.stop_times:
            by_trip.setdefault(r["trip_id"], []).append(
                (int(r["stop_sequence"]), r["departure_time"])
            )
        for trip_id, rows in by_trip.items():
            rows.sort()
            times = [r[1] for r in rows]
            with self.subTest(trip=trip_id):
                self.assertEqual(times, sorted(times))

    def test_stop_sequence_starts_at_one_and_has_no_gaps(self):
        by_trip: dict[str, list[int]] = {}
        for r in self.stop_times:
            by_trip.setdefault(r["trip_id"], []).append(int(r["stop_sequence"]))
        for trip_id, seqs in by_trip.items():
            with self.subTest(trip=trip_id):
                self.assertEqual(sorted(seqs), list(range(1, len(seqs) + 1)))

    def test_long_distance_train_gets_its_own_flagged_route(self):
        trip = next(t for t in self.trips if t["trip_id"] == "19001")
        self.assertEqual(trip["lokal_is_long_distance"], "1")
        self.assertEqual(trip["route_id"], "W-LONG_DISTANCE")
        route = next(r for r in self.routes if r["route_id"] == "W-LONG_DISTANCE")
        self.assertEqual(route["lokal_is_suburban"], "0")

    def test_local_routes_are_marked_suburban(self):
        for route in self.routes:
            if route["route_id"] != "W-LONG_DISTANCE":
                with self.subTest(route=route["route_id"]):
                    self.assertEqual(route["lokal_is_suburban"], "1")

    def test_fast_and_slow_are_separate_routes(self):
        ids = {r["route_id"] for r in self.routes}
        self.assertIn("W-SLOW", ids)
        self.assertIn("W-FAST", ids)

    def test_service_attributes_survive_into_trips(self):
        trip = next(t for t in self.trips if t["trip_id"] == "90002")
        self.assertEqual(trip["lokal_is_ac"], "1")
        self.assertEqual(trip["lokal_car_count"], "15")
        self.assertEqual(trip["lokal_service_class"], "fast")

    def test_no_calendar_service_runs_on_sunday(self):
        self.assertTrue(self.calendar)
        for row in self.calendar:
            with self.subTest(service=row["service_id"]):
                self.assertEqual(row["sunday"], "0")

    def test_every_trip_points_at_a_real_route_and_service(self):
        route_ids = {r["route_id"] for r in self.routes}
        service_ids = {r["service_id"] for r in self.calendar}
        for t in self.trips:
            self.assertIn(t["route_id"], route_ids)
            self.assertIn(t["service_id"], service_ids)

    def test_every_stop_time_points_at_a_real_stop_and_trip(self):
        stop_ids = {s["stop_id"] for s in self.stops}
        trip_ids = {t["trip_id"] for t in self.trips}
        for r in self.stop_times:
            self.assertIn(r["stop_id"], stop_ids)
            self.assertIn(r["trip_id"], trip_ids)

    def test_every_stop_has_a_coordinate(self):
        for s in self.stops:
            with self.subTest(stop=s["stop_id"]):
                self.assertTrue(s["stop_lat"] and s["stop_lon"])
                self.assertNotEqual(float(s["stop_lat"]), 0.0)

    def test_no_orphan_stops(self):
        used = {r["stop_id"] for r in self.stop_times}
        self.assertEqual({s["stop_id"] for s in self.stops}, used)

    def test_transfers_cover_every_stop_with_a_positive_time(self):
        same_station = [t for t in self.transfers
                        if t["from_stop_id"] == t["to_stop_id"]]
        self.assertEqual(len(same_station), len(self.stops))
        for t in self.transfers:
            self.assertEqual(t["transfer_type"], "2")
            self.assertGreater(int(t["min_transfer_time"]), 0)

    def test_footpaths_are_merged_into_transfers(self):
        walk = [t for t in self.transfers if t["lokal_source"] == "footpath"]
        self.assertEqual(len(walk), 2)
        row = next(t for t in walk if t["from_stop_id"] == "ALPHA")
        self.assertEqual(row["to_stop_id"], "BETA")
        self.assertEqual(row["min_transfer_time"], "320")
        self.assertEqual(row["lokal_walk_metres"], "400.0")

    def test_footpath_to_an_unknown_stop_is_an_error(self):
        """A feed and its footpaths must be built from the same stop set."""
        with tempfile.TemporaryDirectory() as d:
            bad = Path(d) / "bad.csv"
            bad.write_text(
                "from_stop_id,to_stop_id,walk_metres,walk_seconds,hops,straight_line_metres\n"
                "ALPHA,NOWHERE,400.0,320,1,350.0\n",
                encoding="utf-8",
            )
            report = build(Path(d) / "out", zip_path=self.zip_path,
                           osm_path=self.osm_path, lines=["W", "H"],
                           footpaths_path=bad)
        self.assertIn("footpath_references_unknown_stop",
                      {p.kind for p in report.errors})

    def test_stale_station_file_did_not_become_a_stop(self):
        self.assertNotIn("ALPHAA", [s["stop_id"] for s in self.stops])


@unittest.skipUnless(
    REAL_ZIP.exists() and REAL_OSM.exists(),
    f"needs {REAL_ZIP} and {REAL_OSM}; run `make fetch`",
)
class RealDataGoldenTest(unittest.TestCase):
    """Golden assertions against the real timetable.

    These numbers are recorded in docs/DATA_SOURCES.md. If the upstream
    database changes they will move, and that is the point: the test tells us
    the data changed rather than letting a silent shift through.
    """

    @classmethod
    def setUpClass(cls):
        cls.tmp = tempfile.TemporaryDirectory()
        cls.out = Path(cls.tmp.name) / "gtfs"
        cls.report = build(cls.out, zip_path=REAL_ZIP, osm_path=REAL_OSM)
        cls.stops = read_rows(cls.out / "stops.txt")
        cls.trips = read_rows(cls.out / "trips.txt")
        cls.stop_times = read_rows(cls.out / "stop_times.txt")

    @classmethod
    def tearDownClass(cls):
        cls.tmp.cleanup()

    def test_build_has_no_errors(self):
        self.assertTrue(self.report.ok, self.report.render())

    def test_station_count(self):
        # 123 suburban + 68 metro. Metro is 69 station slots across the three
        # lines, but Marol Naka is on Lines 1 and 3 and is one station.
        self.assertEqual(len(self.stops), 191)
        by_mode = collections.Counter(r["lokal_mode"] for r in self.stops)
        self.assertEqual(by_mode["suburban"], 123)
        self.assertEqual(by_mode["metro"], 68)

    def test_the_two_andheris_are_two_stops(self):
        # A station NAME is not a station: the Western line Andheri and the
        # Metro Line 1 Andheri are 258 m apart. Merging them would delete the
        # walk between them on every journey that changes there.
        andheris = [r for r in self.stops if r["stop_name"] == "Andheri"]
        self.assertEqual(len(andheris), 2)
        self.assertEqual({r["stop_id"] for r in andheris},
                         {"ANDHERI", "METRO_ANDHERI"})
        self.assertEqual({r["lokal_mode"] for r in andheris},
                         {"suburban", "metro"})

    def test_marol_naka_is_one_stop_on_two_metro_lines(self):
        marol = [r for r in self.stops if r["stop_id"] == "METRO_MAROL_NAKA"]
        self.assertEqual(len(marol), 1)
        self.assertEqual(sorted(marol[0]["lokal_lines"].split("|")),
                         ["MM1WD", "MM3WD"])

    def test_metro_routes_are_subway_type_under_their_own_agency(self):
        routes = read_rows(self.out / "routes.txt")
        metro = [r for r in routes if r["route_type"] == "1"]
        self.assertEqual(len(metro), 3)
        for r in metro:
            self.assertEqual(r["agency_id"], "MUMBAI-METRO")
            self.assertEqual(r["lokal_is_suburban"], "0")
        self.assertTrue(all(r["route_type"] == "2"
                            for r in routes if r["route_type"] != "1"))

    def test_through_services_were_merged(self):
        counts = self.report.counts["trips"]
        # 3328 suburban + 813 metro. Metro trains carry no train numbers, so
        # none of them can be merged into a through service.
        self.assertEqual(counts["trips_before_join"], 4141)
        self.assertEqual(counts["through_services_merged"], 186)
        self.assertEqual(counts["trips_after_join"], 3955)

    def test_every_station_resolved_to_a_coordinate(self):
        self.assertEqual(len(self.stops), self.report.counts["match"]["stations_served_by_a_trip"])

    def test_train_98902_crosses_both_harbour_branches_as_one_trip(self):
        seq = [
            r["stop_id"] for r in sorted(
                (r for r in self.stop_times if r["trip_id"] == "98902"),
                key=lambda r: int(r["stop_sequence"]),
            )
        ]
        self.assertEqual(seq[0], "GOREGAON")
        self.assertEqual(seq[-1], "PANVEL")
        # Vadala Road is the junction between the two branches.
        self.assertIn("VADALA_ROAD", seq)
        self.assertLess(seq.index("MAHIM_JN"), seq.index("VADALA_ROAD"))
        self.assertLess(seq.index("VADALA_ROAD"), seq.index("GTB_NAGAR"))

    def test_dadar_is_a_single_stop_serving_two_lines(self):
        dadar = [s for s in self.stops if s["stop_id"] == "DADAR"]
        self.assertEqual(len(dadar), 1)
        self.assertEqual(sorted(dadar[0]["lokal_lines"].split("|")), ["C", "W"])

    def test_dadar_has_the_longest_interchange_time(self):
        # Same-station rows only: a stop now also appears as the origin of
        # footpath rows, and keying on from_stop_id alone would pick one of
        # those instead of the interchange time.
        transfers = {
            r["from_stop_id"]: int(r["min_transfer_time"])
            for r in read_rows(self.out / "transfers.txt")
            if r["from_stop_id"] == r["to_stop_id"]
        }
        self.assertEqual(transfers["DADAR"], 8 * 60)
        self.assertGreater(transfers["DADAR"], transfers["BORIVALI"])

    def test_no_coordinate_is_outside_the_mumbai_region(self):
        for s in self.stops:
            lat, lon = float(s["stop_lat"]), float(s["stop_lon"])
            with self.subTest(stop=s["stop_id"]):
                self.assertTrue(18.0 < lat < 20.5, f"{s['stop_id']} lat {lat}")
                self.assertTrue(72.0 < lon < 74.0, f"{s['stop_id']} lon {lon}")

    def test_all_stop_times_are_monotonic(self):
        by_trip: dict[str, list[tuple[int, str]]] = {}
        for r in self.stop_times:
            by_trip.setdefault(r["trip_id"], []).append(
                (int(r["stop_sequence"]), r["departure_time"])
            )
        bad = []
        for trip_id, rows in by_trip.items():
            rows.sort()
            times = [t for _, t in rows]
            if times != sorted(times):
                bad.append(trip_id)
        self.assertEqual(bad, [])

    def test_a_morning_andheri_to_csmt_option_exists(self):
        """Phase 3's headline query needs data to work with: a Harbour train
        calling at Andheri before 09:00 and reaching CSMT afterwards."""
        andheri = {
            r["trip_id"]: r["departure_time"]
            for r in self.stop_times
            if r["stop_id"] == "ANDHERI" and "08:00:00" <= r["departure_time"] <= "09:00:00"
        }
        csmt = {r["trip_id"]: r["arrival_time"]
                for r in self.stop_times if r["stop_id"] == "CSMT"}
        through = [t for t in andheri if t in csmt and csmt[t] > andheri[t]]
        self.assertTrue(through, "no Andheri->CSMT trip in the 08:00-09:00 window")


if __name__ == "__main__":
    unittest.main()


class FeedValidityWindowTest(unittest.TestCase):
    """The declared window, and how honest the build is about it.

    feed_start_date is a FACT: the source archive's own version stamp.
    feed_end_date is an ASSUMPTION: the stamp plus FEED_VALIDITY_DAYS, because
    GTFS wants an end date and nothing in mumbaidb.zip supplies one. The
    engine's expiry warning reads that assumption, so the build has to be
    loud about how old the source actually is -- otherwise a feed built from
    an eight-month-old archive reports a comfortable "valid for another year"
    and nobody is any the wiser.
    """

    def build_with_version(self, version):
        """Build the smallest possible feed stamped with `version`."""
        tmp = tempfile.TemporaryDirectory()
        self.addCleanup(tmp.cleanup)
        root = Path(tmp.name)
        out = root / "gtfs"
        coords = {"ALPHA": (19.00, 72.80), "BETA": (19.05, 72.80)}
        zip_path = root / "mumbaidb.zip"
        fixtures.build_zip(
            zip_path,
            {
                "W": {
                    "stations": ["ALPHA", "BETA"],
                    "trains": [{"origin_idx": 0, "destination_idx": 1, "pattern": "S"}],
                    "numbers": {1: "90001"},
                    "records": {"ALPHA": [(1, 0, 1)], "BETA": [(1, 10, 1)]},
                }
            },
            version=version,
            coordinates=coords,
        )
        osm_path = root / "osm.json"
        osm_path.write_text(
            json.dumps(fixtures.osm_payload([(n.title(), *c) for n, c in coords.items()])),
            encoding="utf-8",
        )
        footpaths = root / "footpaths.csv"
        footpaths.write_text(
            "from_stop_id,to_stop_id,walk_metres,walk_seconds,hops,straight_line_metres\n",
            encoding="utf-8",
        )
        report = build(out, zip_path=zip_path, osm_path=osm_path,
                       lines=["W"], footpaths_path=footpaths)
        rows = read_rows(out / "feed_info.txt")
        return report, rows[0]

    def test_start_date_comes_from_the_source_stamp(self):
        _, info = self.build_with_version("20260417")
        self.assertEqual(info["feed_start_date"], "20260417")

    def test_end_date_is_the_stamp_plus_the_declared_policy(self):
        # Pinned against the constant rather than a hardcoded date, so the
        # test says "the policy is applied" instead of restating the policy.
        import datetime as dt

        _, info = self.build_with_version("20260417")
        start = dt.date(2026, 4, 17)
        want = start + dt.timedelta(days=build_gtfs.FEED_VALIDITY_DAYS)
        self.assertEqual(info["feed_end_date"], want.strftime("%Y%m%d"))

    def test_an_old_source_is_reported_and_warned_about(self):
        import datetime as dt

        old = dt.date.today() - dt.timedelta(days=build_gtfs.SOURCE_AGE_WARN_DAYS + 40)
        report, _ = self.build_with_version(old.strftime("%Y%m%d"))

        self.assertIn("source_timetable_is_old", {w.kind for w in report.warnings})
        age = report.counts["write"]["source_age_days"]
        self.assertEqual(age, build_gtfs.SOURCE_AGE_WARN_DAYS + 40)
        # It must stay a warning: an old source is a prompt to re-fetch, not a
        # reason to refuse to build. The data is still the best we have.
        self.assertTrue(report.ok, report.render())

    def test_a_fresh_source_is_not_warned_about(self):
        # Crying wolf on every build would teach everyone to ignore the one
        # that matters.
        import datetime as dt

        fresh = dt.date.today() - dt.timedelta(days=3)
        report, _ = self.build_with_version(fresh.strftime("%Y%m%d"))
        self.assertNotIn("source_timetable_is_old", {w.kind for w in report.warnings})
        self.assertEqual(report.counts["write"]["source_age_days"], 3)

    def test_the_age_is_always_reported_even_when_fresh(self):
        import datetime as dt

        fresh = dt.date.today() - dt.timedelta(days=1)
        report, _ = self.build_with_version(fresh.strftime("%Y%m%d"))
        self.assertIn("source_age_days", report.counts["write"])
