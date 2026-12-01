"""Tests for parsing the source's free-text service fields."""
from __future__ import annotations

import doctest
import unittest

from pipeline.clean import notes
from pipeline.clean.notes import FAST, SEMI_FAST, SLOW, parse_days, parse_note, service_id_for


def load_tests(loader, tests, ignore):  # noqa: ARG001
    tests.addTests(doctest.DocTestSuite(notes))
    return tests


class PatternTest(unittest.TestCase):
    def test_leading_letters_decide_the_class(self):
        cases = {
            "S": SLOW, "F": FAST, "SF": SEMI_FAST,
            "F*": FAST, "SF*-Vik-Mul": SEMI_FAST,
            "F-Adh": FAST, "F-Bo-Bhy-Vs-Vr": FAST,
            "F-No halt at Bo": FAST, "SF-Bhandup": SEMI_FAST,
        }
        for raw, expected in cases.items():
            with self.subTest(raw=raw):
                self.assertEqual(notes.classify_pattern(raw)[0], expected)

    def test_semi_fast_is_not_mistaken_for_slow(self):
        # "SF" starts with S; a naive startswith("S") check would call it slow.
        self.assertEqual(notes.classify_pattern("SF")[0], SEMI_FAST)

    def test_empty_pattern_defaults_to_slow_but_flags_itself(self):
        cls, recognised = notes.classify_pattern("")
        self.assertEqual(cls, SLOW)
        self.assertFalse(recognised)


class DayTest(unittest.TestCase):
    def test_all_seven_days_when_the_note_says_nothing(self):
        self.assertEqual(parse_days("")[0], frozenset(range(7)))

    def test_negative_restrictions_subtract(self):
        self.assertEqual(sorted(parse_days("NOT ON SUNDAY")[0]), [0, 1, 2, 3, 4, 5])
        self.assertEqual(sorted(parse_days("NOT ON SATURDAY AND SUNDAY")[0]), [0, 1, 2, 3, 4])
        self.assertEqual(sorted(parse_days("NOT ON FRIDAY & SATURDAY")[0]), [0, 1, 2, 3, 6])

    def test_spelling_variants_all_parse(self):
        # These six spellings all appear in the real data.
        for variant in (
            "NOT ON SUNDAY",
            "NOT ON SUNDAY AND HOLIDAY",
            "NOT ON SUNDAY & HOLIDAY",
            "NOT ON SUNDAY & HOLIDAYS",
            "NOT ON SUNDAY AND HOLIDAYS",
            "NOT ON SUNDAY & HOLIDAY.",
        ):
            with self.subTest(variant=variant):
                self.assertNotIn(6, parse_days(variant)[0])

    def test_positive_restriction_replaces_the_whole_set(self):
        # This is the bug that shipped a Sunday-only train as a weekday train.
        self.assertEqual(sorted(parse_days("SUNDAY ONLY, (BO PF2)")[0]), [6])
        self.assertEqual(sorted(parse_days("ONLY ON SATURDAY")[0]), [5])

    def test_sunday_only_train_has_no_weekday_service(self):
        self.assertEqual(parse_note("Sunday Only", "S").weekday_days, frozenset())

    def test_weekday_days_always_drops_sunday(self):
        attrs = parse_note("", "S")
        self.assertIn(6, attrs.runs_days)
        self.assertNotIn(6, attrs.weekday_days)
        self.assertEqual(sorted(attrs.weekday_days), [0, 1, 2, 3, 4, 5])


class AttributeTest(unittest.TestCase):
    def test_ac_and_car_count_and_ladies(self):
        a = parse_note("AC, 15 CAR, Not on Sunday", "F")
        self.assertTrue(a.is_ac)
        self.assertEqual(a.car_count, 15)
        self.assertFalse(a.is_ladies_special)
        self.assertFalse(a.runs_sunday)

    def test_ladies_special_is_detected(self):
        self.assertTrue(parse_note("Ladies Spl. Sunday General", "S").is_ladies_special)
        self.assertTrue(
            parse_note("3 Coaches for Ladies from Kalyan end", "S").is_ladies_special
        )

    def test_holiday_sensitivity_is_recorded_not_modelled(self):
        self.assertTrue(parse_note("Not on Sunday & Holiday", "S").holiday_sensitive)
        self.assertFalse(parse_note("Not on Sunday", "S").holiday_sensitive)

    def test_through_running_markers(self):
        self.assertTrue(parse_note("HARBOUR", "S").through_running)
        self.assertTrue(parse_note("From Thane", "S").through_running)
        self.assertTrue(parse_note("To Thane, Not on Sunday", "S").through_running)
        self.assertFalse(parse_note("AC", "S").through_running)

    def test_long_distance_services_are_flagged(self):
        for note in (
            "Nandurbar - Mumbai Exp",
            "Surat - Virar Memu",
            "Virar - Valsad Shuttle",
            "Bandra T - Udhna Passenger",
            "Valsad-Mumbai Spl",
            "Flying Ranee (Only Pass Holders Allowed)",
        ):
            with self.subTest(note=note):
                self.assertTrue(parse_note(note, "F").is_long_distance, note)

    def test_ladies_special_is_not_long_distance(self):
        # "Spl" appears in both "Ladies Spl." and "Valsad-Mumbai Spl"; only the
        # latter is a long-distance service.
        self.assertFalse(parse_note("Ladies Spl, Not on Sunday", "S").is_long_distance)
        self.assertFalse(parse_note("Sunday General, Ladies Spl", "S").is_long_distance)

    def test_recognised_notes_leave_no_unparsed_fragments(self):
        for note in ("AC", "15 CAR", "Not on Sunday", "AC, Not on Sunday", "", "HARBOUR"):
            with self.subTest(note=note):
                self.assertEqual(parse_note(note, "S").unparsed_fragments, ())

    def test_unknown_fragment_is_surfaced(self):
        attrs = parse_note("Hauled by a dragon", "S")
        self.assertIn("HAULED BY A DRAGON", attrs.unparsed_fragments)


class ServiceIdTest(unittest.TestCase):
    def test_ids_are_deterministic_and_readable(self):
        self.assertEqual(service_id_for(frozenset({0, 1, 2, 3, 4, 5})), "MO-TU-WE-TH-FR-SA")
        self.assertEqual(service_id_for(frozenset({5})), "SA")

    def test_day_order_does_not_depend_on_set_iteration_order(self):
        self.assertEqual(
            service_id_for(frozenset({4, 0, 2})), service_id_for(frozenset({2, 4, 0}))
        )


if __name__ == "__main__":
    unittest.main()
