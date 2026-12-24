"""Tests for how validator output is folded into our own run report.

The point of these: a validator whose findings are waved through is
decoration. The rule under test is that an UNKNOWN notice fails, while a
notice we have reviewed and recorded a reason for does not -- so a new problem
cannot hide among familiar ones.
"""
from __future__ import annotations

import unittest

from pipeline import validate_feed as vf
from pipeline.report import RunReport


def notice(code: str, severity: str, total: int = 1, sample: dict | None = None) -> dict:
    return {
        "code": code,
        "severity": severity,
        "totalNotices": total,
        "sampleNotices": [sample or {"csvRowNumber": 2}],
    }


class SummariseTest(unittest.TestCase):
    def test_accepted_notice_does_not_fail(self):
        run = RunReport()
        vf.summarise({"notices": [notice("unknown_column", "INFO", 23)]}, run, strict=False)
        self.assertTrue(run.ok)
        self.assertEqual(run.counts["validate"]["accepted_notices"], 23)

    def test_unknown_error_fails(self):
        run = RunReport()
        vf.summarise({"notices": [notice("decreasing_stop_time_distance", "ERROR", 4)]},
                     run, strict=False)
        self.assertFalse(run.ok)
        self.assertEqual(run.errors[0].kind, "unaccepted_notice")
        self.assertIn("decreasing_stop_time_distance", run.errors[0].detail)

    def test_unknown_warning_warns_but_passes(self):
        run = RunReport()
        vf.summarise({"notices": [notice("something_new", "WARNING")]}, run, strict=False)
        self.assertTrue(run.ok, "an unfamiliar warning should not fail a normal run")
        self.assertEqual(run.warnings[0].kind, "unaccepted_notice")

    def test_strict_turns_an_unknown_warning_into_a_failure(self):
        run = RunReport()
        vf.summarise({"notices": [notice("something_new", "WARNING")]}, run, strict=True)
        self.assertFalse(run.ok)

    def test_strict_still_accepts_reviewed_notices(self):
        # Strictness is about UNFAMILIAR findings, not about re-litigating ones
        # we have already decided on.
        run = RunReport()
        vf.summarise({"notices": [notice("unknown_column", "INFO", 23)]}, run, strict=True)
        self.assertTrue(run.ok)

    def test_an_empty_report_is_clean(self):
        run = RunReport()
        vf.summarise({"notices": []}, run, strict=True)
        self.assertTrue(run.ok)
        self.assertEqual(run.counts["validate"]["notice_codes"], 0)

    def test_severity_counts_are_recorded(self):
        run = RunReport()
        vf.summarise(
            {"notices": [notice("unknown_column", "INFO", 23),
                         notice("missing_recommended_file", "WARNING", 1)]},
            run, strict=False,
        )
        self.assertEqual(run.counts["validate"]["info_notices"], 23)
        self.assertEqual(run.counts["validate"]["warning_notices"], 1)

    def test_failure_detail_carries_a_sample(self):
        run = RunReport()
        vf.summarise(
            {"notices": [notice("brand_new_problem", "ERROR", 1, {"stopId": "DADAR"})]},
            run, strict=False,
        )
        self.assertIn("DADAR", run.errors[0].detail)


class AcceptedListTest(unittest.TestCase):
    def test_every_acceptance_carries_a_reason(self):
        # An acceptance without a reason is just a mute button.
        for code, reason in vf.ACCEPTED.items():
            with self.subTest(code=code):
                self.assertGreater(len(reason), 30,
                                   f"{code} is accepted without a real explanation")

    def test_accepting_nothing_structural(self):
        # These would mean the feed is actually broken; they must never be
        # accepted, however noisy they get.
        forbidden = {
            "decreasing_stop_time_distance",
            "stop_time_with_arrival_before_previous_departure_time",
            "foreign_key_violation",
            "duplicated_column",
            "missing_required_file",
            "missing_required_field",
            "invalid_time",
        }
        self.assertEqual(forbidden & set(vf.ACCEPTED), set())


class ValidatorLocationTest(unittest.TestCase):
    def test_no_download_reports_where_to_put_the_jar(self):
        if vf.VALIDATOR_JAR.exists():
            self.skipTest("validator already downloaded")
        with self.assertRaises(vf.ValidatorMissing) as ctx:
            vf.ensure_validator(download=False)
        self.assertIn(str(vf.VALIDATOR_JAR), str(ctx.exception))
