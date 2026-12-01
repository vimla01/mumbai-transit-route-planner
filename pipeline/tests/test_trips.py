"""Tests for trip assembly: travel order, midnight un-wrap, through joins."""
from __future__ import annotations

import doctest
import unittest

from pipeline.clean import trips as trips_mod
from pipeline.clean.notes import parse_note
from pipeline.clean.trips import (
    Trip,
    TripStop,
    _travel_order,
    _unwrap,
    join_through_services,
    validate_trips,
)
from pipeline.mumbaidb import Stop
from pipeline.report import RunReport


def load_tests(loader, tests, ignore):  # noqa: ARG001
    tests.addTests(doctest.DocTestSuite(trips_mod))
    return tests


def stop(station, idx, minutes):
    return Stop(train_seq=1, station=station, station_idx=idx, minutes=minutes,
                platform="", side="")


def trip(trip_id, pairs, line="W", number=None, note="", pattern="S"):
    """pairs: [(station, station_idx, minutes)]"""
    return Trip(
        trip_id=trip_id,
        train_number=number if number is not None else trip_id,
        line_code=line,
        lines_served=[line],
        origin=pairs[0][0],
        destination=pairs[-1][0],
        attrs=parse_note(note, pattern),
        stops=[TripStop(station=s, minutes=m, platform="", side="", station_idx=i)
               for s, i, m in pairs],
        note_raw=note,
        service_pattern_raw=pattern,
    )


class UnwrapTest(unittest.TestCase):
    def test_monotonic_input_is_untouched(self):
        self.assertEqual(_unwrap([540, 545, 600]), [540, 545, 600])

    def test_single_wrap_adds_one_day(self):
        self.assertEqual(_unwrap([1430, 1438, 10]), [1430, 1438, 1450])

    def test_times_never_wrap_twice_for_one_crossing(self):
        got = _unwrap([1438, 5, 20, 35])
        self.assertEqual(got, [1438, 1445, 1460, 1475])
        self.assertLess(got[-1], 2 * 1440)

    def test_equal_times_do_not_trigger_a_wrap(self):
        # Two calls recorded in the same minute is plausible at adjacent stops.
        self.assertEqual(_unwrap([540, 540, 541]), [540, 540, 541])


class TravelOrderTest(unittest.TestCase):
    def test_plain_trip_orders_by_clock(self):
        stops = [stop("C", 2, 550), stop("A", 0, 540), stop("B", 1, 545)]
        self.assertEqual([s.station for s in _travel_order(stops)], ["A", "B", "C"])

    def test_branch_crossing_trip_is_not_reordered_by_station_index(self):
        # The real shape of Harbour train 98902: Goregaon(17) -> Vadala Road(7)
        # -> GTB Nagar(18) -> Panvel(34). Station index falls, then rises.
        # Sorting by index would interleave the two branches.
        stops = [
            stop("GOREGAON", 17, 450),
            stop("MAHIM JN", 9, 477),
            stop("VADALA ROAD", 7, 490),
            stop("GTB NAGAR", 18, 495),
            stop("PANVEL", 34, 552),
        ]
        got = [s.station for s in _travel_order(stops)]
        self.assertEqual(got, ["GOREGAON", "MAHIM JN", "VADALA ROAD", "GTB NAGAR", "PANVEL"])

    def test_midnight_wrapped_trip_is_rotated_to_start_before_midnight(self):
        # Stored times for a 23:50 -> 00:30 run; sorted by clock they would
        # start in the small hours.
        stops = [stop("A", 0, 1430), stop("B", 1, 1438), stop("C", 2, 10),
                 stop("D", 3, 30)]
        self.assertEqual([s.station for s in _travel_order(stops)], ["A", "B", "C", "D"])

    def test_two_stop_trip_is_left_in_clock_order(self):
        stops = [stop("B", 1, 545), stop("A", 0, 540)]
        self.assertEqual([s.station for s in _travel_order(stops)], ["A", "B"])


class JoinThroughServicesTest(unittest.TestCase):
    def test_subset_listing_is_absorbed_into_the_longer_run(self):
        # Mirrors train 98702: Western lists Goregaon->Mahim Jn, Harbour lists
        # the full Goregaon->CSMT run.
        western = trip("98702", [("GOREGAON", 18, 450), ("MAHIM JN", 10, 477)],
                       line="W", note="HARBOUR")
        harbour = trip("98702", [("GOREGAON", 17, 450), ("MAHIM JN", 9, 477),
                                 ("CSMT", 0, 510)], line="H")
        report = RunReport()
        out = join_through_services([western, harbour], report)
        self.assertEqual(len(out), 1)
        self.assertEqual(len(out[0].stops), 3)
        self.assertEqual(out[0].destination, "CSMT")
        self.assertEqual(sorted(out[0].lines_served), ["H", "W"])
        self.assertTrue(out[0].attrs.through_running)

    def test_merged_trip_takes_the_stricter_day_restriction(self):
        a = trip("98710", [("A", 0, 100), ("B", 1, 110)], line="W",
                 note="HARBOUR, Not on Sunday & Holiday")
        b = trip("98710", [("A", 0, 100), ("B", 1, 110), ("C", 2, 120)], line="H")
        out = join_through_services([a, b], RunReport())
        self.assertNotIn(6, out[0].attrs.runs_days)

    def test_time_disagreement_on_a_shared_stop_is_warned(self):
        a = trip("55555", [("A", 0, 100), ("B", 1, 110)], line="W")
        b = trip("55555", [("A", 0, 100), ("B", 1, 999), ("C", 2, 1000)], line="H")
        report = RunReport()
        join_through_services([a, b], report)
        self.assertIn("through_service_time_mismatch", {p.kind for p in report.warnings})

    def test_same_number_twice_on_one_line_is_an_error(self):
        a = trip("77777", [("A", 0, 100), ("B", 1, 110)], line="W")
        b = trip("77777", [("A", 0, 200), ("B", 1, 210)], line="W")
        report = RunReport()
        out = join_through_services([a, b], report)
        self.assertIn("duplicate_train_number_same_line", {p.kind for p in report.errors})
        self.assertEqual(len(out), 1)

    def test_unnumbered_trips_are_never_merged(self):
        a = trip("W-1", [("A", 0, 100), ("B", 1, 110)], line="W", number="")
        b = trip("W-2", [("A", 0, 200), ("B", 1, 210)], line="W", number="")
        out = join_through_services([a, b], RunReport())
        self.assertEqual(len(out), 2)

    def test_single_listing_passes_through_unchanged(self):
        a = trip("90001", [("A", 0, 100), ("B", 1, 110)])
        out = join_through_services([a], RunReport())
        self.assertEqual(out, [a])


class ValidateTest(unittest.TestCase):
    def test_clean_trip_produces_no_errors(self):
        report = RunReport()
        validate_trips([trip("90001", [("A", 0, 540), ("B", 1, 550)])], report)
        self.assertTrue(report.ok, report.render())

    def test_backwards_times_are_an_error(self):
        report = RunReport()
        validate_trips([trip("90001", [("A", 0, 600), ("B", 1, 500)])], report)
        self.assertIn("non_monotonic_stop_times", {p.kind for p in report.errors})

    def test_duplicate_trip_ids_are_an_error(self):
        report = RunReport()
        validate_trips(
            [trip("90001", [("A", 0, 540), ("B", 1, 550)]),
             trip("90001", [("A", 0, 560), ("B", 1, 570)])],
            report,
        )
        self.assertIn("duplicate_trip_id", {p.kind for p in report.errors})

    def test_absurd_duration_is_an_error(self):
        # This is the gate that caught the branch-ordering bug: a trip that
        # "lasted" ten days because the un-wrap fired repeatedly.
        report = RunReport()
        validate_trips([trip("90001", [("A", 0, 100), ("B", 1, 14562)])], report)
        self.assertIn("implausible_trip_duration", {p.kind for p in report.errors})

    def test_zero_duration_is_an_error(self):
        report = RunReport()
        validate_trips([trip("90001", [("A", 0, 540), ("B", 1, 540)])], report)
        self.assertIn("non_positive_duration", {p.kind for p in report.errors})


if __name__ == "__main__":
    unittest.main()
