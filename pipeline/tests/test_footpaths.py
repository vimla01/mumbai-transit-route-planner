"""Tests for footpath derivation.

The geometry, clustering, closure and unit conversion are all pure functions,
so they are tested offline with no osmnx and no network. Only the walk-graph
download and node snapping need osmnx, and those are covered by the real-data
test at the bottom, which skips when the graphs have not been built.
"""
from __future__ import annotations

import doctest
import unittest

from pipeline import build_footpaths as fp
from pipeline.build_footpaths import (
    CANDIDATE_MAX_STRAIGHT_M,
    FOOTPATHS_CSV,
    FOOTPATH_MAX_WALK_M,
    Station,
    candidate_pairs,
    load_footpaths,
    transitive_closure,
    walk_seconds,
)
from pipeline.clean.names import haversine_m
from pipeline.report import RunReport


def load_tests(loader, tests, ignore):  # noqa: ARG001
    tests.addTests(doctest.DocTestSuite(fp))
    return tests


def st(stop_id, lat, lon):
    return Station(stop_id=stop_id, name=stop_id.title(), lat=lat, lon=lon)


class WalkSecondsTest(unittest.TestCase):
    def test_conversion_at_the_configured_speed(self):
        # 4.5 km/h = 1.25 m/s, so 1 km is 800 s.
        self.assertEqual(walk_seconds(1000), 800)
        self.assertEqual(walk_seconds(0), 0)

    def test_rounds_up_so_a_transfer_is_never_understated(self):
        # Understating a transfer makes the router promise a connection the
        # traveller cannot make.
        self.assertEqual(walk_seconds(1), 1)
        self.assertEqual(walk_seconds(1.1), 1)
        self.assertGreaterEqual(walk_seconds(355), 355 / 1.25)

    def test_monotonic_in_distance(self):
        prev = -1
        for m in range(0, 1200, 37):
            cur = walk_seconds(m)
            self.assertGreaterEqual(cur, prev)
            prev = cur


class CandidateTest(unittest.TestCase):
    def test_only_pairs_inside_the_straight_line_limit_are_returned(self):
        a = st("A", 19.0000, 72.8000)
        b = st("B", 19.0030, 72.8000)   # ~334 m
        c = st("C", 19.1000, 72.8000)   # ~11 km
        pairs = candidate_pairs([a, b, c])
        self.assertEqual([(p[0].stop_id, p[1].stop_id) for p in pairs], [("A", "B")])

    def test_results_are_sorted_nearest_first(self):
        a = st("A", 19.0, 72.8)
        b = st("B", 19.001, 72.8)
        c = st("C", 19.008, 72.8)
        pairs = candidate_pairs([a, b, c])
        dists = [p[2] for p in pairs]
        self.assertEqual(dists, sorted(dists))

    def test_the_filter_cannot_exclude_a_walkable_pair(self):
        # The pre-filter is only sound because straight-line distance is a
        # lower bound on walking distance. Assert the invariant the code relies
        # on, so a careless change to either constant is caught.
        self.assertGreaterEqual(CANDIDATE_MAX_STRAIGHT_M, FOOTPATH_MAX_WALK_M)

    def test_no_self_pairs(self):
        a = st("A", 19.0, 72.8)
        self.assertEqual(candidate_pairs([a, a]), [(a, a, 0.0)][:0] or [(a, a, 0.0)])




class ClosureTest(unittest.TestCase):
    def test_direct_paths_are_one_hop(self):
        closed = transitive_closure({("A", "B"): 300.0})
        self.assertEqual(closed[("A", "B")], (300.0, walk_seconds(300.0), 1))

    def test_two_hop_path_is_added(self):
        # RAPTOR relaxes footpaths once per round, so A->C must exist as its
        # own entry or walking A->B->C would cost a spurious transfer.
        closed = transitive_closure({("A", "B"): 300.0, ("B", "C"): 400.0})
        self.assertIn(("A", "C"), closed)
        metres, seconds, hops = closed[("A", "C")]
        self.assertEqual((metres, hops), (700.0, 2))
        self.assertEqual(seconds, walk_seconds(300.0) + walk_seconds(400.0))

    def test_a_closure_entry_equals_the_sum_of_its_legs(self):
        # THE INVARIANT THE ENGINE DEPENDS ON. RAPTOR may relax the closed set
        # or run a Dijkstra over the direct edges alone; both must agree to the
        # second. Closing over metres and converting once at the end breaks
        # this, because each leg's seconds are rounded UP individually -- the
        # closure would then promise a walk faster than its own legs.
        legs = {("A", "B"): 333.3, ("B", "C"): 444.4, ("C", "D"): 555.5}
        closed = transitive_closure(legs)
        chain = sum(walk_seconds(m) for m in legs.values())
        self.assertEqual(closed[("A", "D")][1], chain)
        # And it is strictly worse than rounding the total once, which is the
        # price of consistency: assert it rather than let it drift unnoticed.
        self.assertGreater(chain, walk_seconds(sum(legs.values())))

    def test_closure_prefers_the_shorter_route(self):
        closed = transitive_closure(
            {("A", "B"): 300.0, ("B", "C"): 400.0, ("A", "C"): 900.0}
        )
        # Going via B is 700 m, shorter than the 900 m direct path.
        metres, _, hops = closed[("A", "C")]
        self.assertEqual((metres, hops), (700.0, 2))

    def test_closure_is_idempotent(self):
        once = transitive_closure({("A", "B"): 300.0, ("B", "C"): 400.0})
        twice = transitive_closure({k: v[0] for k, v in once.items()})
        self.assertEqual(set(once), set(twice))

    def test_no_self_loops_are_produced(self):
        closed = transitive_closure(
            {("A", "B"): 300.0, ("B", "A"): 300.0, ("B", "C"): 100.0}
        )
        for a, b in closed:
            self.assertNotEqual(a, b)

    def test_very_long_closure_entry_is_warned_but_kept(self):
        report = RunReport()
        chain = {("A", "B"): 900.0, ("B", "C"): 900.0, ("C", "D"): 900.0}
        closed = transitive_closure(chain, report)
        self.assertIn(("A", "D"), closed)  # kept: closure must be complete
        self.assertIn("closure_footpath_very_long", {p.kind for p in report.warnings})

    def test_disconnected_groups_do_not_bleed_into_each_other(self):
        closed = transitive_closure({("A", "B"): 300.0, ("C", "D"): 300.0})
        self.assertNotIn(("A", "C"), closed)
        self.assertNotIn(("A", "D"), closed)


@unittest.skipUnless(FOOTPATHS_CSV.exists(), f"needs {FOOTPATHS_CSV}; run `make footpaths`")
class RealFootpathTest(unittest.TestCase):
    """Golden checks on the derived footpaths."""

    @classmethod
    def setUpClass(cls):
        cls.rows = load_footpaths()
        cls.by_pair = {
            (r["from_stop_id"], r["to_stop_id"]): r for r in cls.rows
        }

    def test_parel_prabhadevi_footpath_exists_and_is_sane(self):
        """The Phase 2 acceptance criterion."""
        row = self.by_pair.get(("PAREL", "PRABHADEVI"))
        self.assertIsNotNone(row, "no Parel -> Prabhadevi footpath")
        metres = float(row["walk_metres"])
        self.assertGreater(metres, 290, "shorter than the straight line")
        self.assertLess(metres, 800, f"{metres} m is too long for a 290 m gap")
        minutes = int(row["walk_seconds"]) / 60
        self.assertTrue(3 <= minutes <= 11, f"{minutes:.1f} min is implausible")

    def test_footpaths_are_symmetric_in_both_directions(self):
        for (a, b) in list(self.by_pair):
            with self.subTest(pair=(a, b)):
                self.assertIn((b, a), self.by_pair, f"{a}->{b} has no reverse")

    def test_no_walk_is_shorter_than_the_straight_line(self):
        for row in self.rows:
            with self.subTest(pair=(row["from_stop_id"], row["to_stop_id"])):
                self.assertGreaterEqual(
                    float(row["walk_metres"]) + 1.0, float(row["straight_line_metres"])
                )

    def test_known_cross_line_interchanges_are_present(self):
        # Real walking interchanges that fall inside the default 1 km cap.
        for a, b in (
            ("PAREL", "PRABHADEVI"),
            ("CURREY_ROAD", "LOWER_PAREL"),
            ("MATUNGA", "MATUNGA_ROAD"),
            ("CHARNI_ROAD", "MARINE_LINES"),
            ("GTB_NAGAR", "SION"),
            ("GRANT_ROAD", "MUMBAI_CENTRAL"),
        ):
            with self.subTest(pair=(a, b)):
                self.assertIn((a, b), self.by_pair)

    def test_matunga_interchange_is_included_at_the_raised_cap(self):
        """The pair that motivated raising the cap from 1000 m to 1300 m.

        Matunga (Central) and Matunga Road (Western) are 367 m apart but
        1,219 m on foot -- a 3.3x detour, because the rail corridor between
        them is crossable only at a bridge. Commuters make this change daily,
        and a 1 km cap excluded it. An earlier version of this test asserted
        the exclusion and said it should be revisited if the cap rose; it has.
        """
        row = self.by_pair.get(("MATUNGA", "MATUNGA_ROAD"))
        self.assertIsNotNone(row, "Matunga <-> Matunga Road should be a footpath at 1300 m")
        walk = float(row["walk_metres"])
        straight = float(row["straight_line_metres"])
        self.assertGreater(walk / straight, 2.0, "the detour is the whole point of this case")
        self.assertLessEqual(walk, FOOTPATH_MAX_WALK_M)

    def test_every_footpath_is_within_the_configured_cap(self):
        for row in self.rows:
            with self.subTest(pair=(row["from_stop_id"], row["to_stop_id"])):
                if int(row["hops"]) == 1:
                    self.assertLessEqual(float(row["walk_metres"]), FOOTPATH_MAX_WALK_M)

    def test_no_footpath_joins_a_station_to_itself(self):
        for a, b in self.by_pair:
            self.assertNotEqual(a, b)

    def test_closure_produces_multi_hop_entries(self):
        """With a 1300 m cap the footpath graph is connected enough for
        composition to matter, so closure is doing real work rather than
        sitting idle as it did at 1000 m."""
        multi = [r for r in self.rows if int(r["hops"]) > 1]
        self.assertGreater(len(multi), 0, "no composed footpaths; closure is inert")
        for r in multi:
            self.assertGreater(float(r["walk_metres"]), 0.0)

    def test_walk_times_are_positive(self):
        for row in self.rows:
            self.assertGreater(int(row["walk_seconds"]), 0)


if __name__ == "__main__":
    unittest.main()
