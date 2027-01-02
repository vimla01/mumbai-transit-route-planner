"""Tests for the README consistency checker.

The check functions take text rather than reading files, so every case here
is a small literal. The point is not coverage of the regexes; it is that the
three behaviours that make this check worth having cannot be lost:

* a figure that has drifted is reported,
* a figure the README does not mention is not invented, and
* a figure whose source is missing is a FAILURE, not a silent pass.

The third is the one that needed a bug to learn. The first version skipped
claims it could not find a source for, so it passed while checking nothing.
"""
from __future__ import annotations

import unittest

from tools.check_docs import (
    check_counters,
    check_latency_table,
    check_python_test_count,
    check_web_test_count,
    count_python_tests,
)

BENCH = """
| | RAPTOR | TD-Dijkstra | ratio |
|---|---|---|---|
| median | 126.8 us | 176.1 us | 1.39x |
| p95 | 196.6 us | 439.3 us | 2.23x |

## Reproducible counters

| counter | value |
|---|---|
| walk graph nodes | 71855 |
| walk graph directed edges | 190548 |
| stations the walk graph reaches | 191 of 191 |
"""

README_GOOD = """
The walking network is 71,855 nodes and 190,548 directed edges, and reaches
**all 191 stations**.

| | RAPTOR | TD-Dijkstra |
|---|---|---|
| median | 127 us | 176 us |
| p95 | 197 us | 439 us |
"""


class LatencyTableTest(unittest.TestCase):
    def test_rounded_quotes_agree(self) -> None:
        # The report prints 126.8; the README rounds to 127. The check has to
        # round the same way or it would fail on every run.
        self.assertEqual(check_latency_table(README_GOOD, BENCH), [])

    def test_a_stale_quote_is_reported(self) -> None:
        stale = README_GOOD.replace("| median | 127 us | 176 us |", "| median | 146 us | 195 us |")
        problems = check_latency_table(stale, BENCH)
        self.assertEqual(len(problems), 1)
        self.assertIn("median", problems[0].what)
        self.assertIn("146", problems[0].readme)
        self.assertIn("127", problems[0].source)

    def test_a_row_the_readme_omits_is_not_invented(self) -> None:
        # The README summarises; it is not required to repeat every row.
        no_p95 = "\n".join(l for l in README_GOOD.splitlines() if "p95" not in l)
        self.assertEqual(check_latency_table(no_p95, BENCH), [])

    def test_a_row_with_no_source_cannot_be_verified(self) -> None:
        no_source = BENCH.replace("| median | 126.8 us | 176.1 us | 1.39x |", "")
        problems = check_latency_table(README_GOOD, no_source)
        self.assertEqual(len(problems), 1)
        self.assertIn("cannot verify", problems[0].source)


class CounterTest(unittest.TestCase):
    def test_matching_counters_pass(self) -> None:
        self.assertEqual(check_counters(README_GOOD, BENCH), [])

    def test_a_drifted_node_count_is_reported(self) -> None:
        stale = README_GOOD.replace("71,855 nodes", "71,199 nodes")
        problems = check_counters(stale, BENCH)
        self.assertEqual(len(problems), 1)
        self.assertIn("71199", problems[0].readme)
        self.assertIn("71855", problems[0].source)

    def test_a_missing_counters_section_is_a_failure(self) -> None:
        # THE bug this file exists for. With no counters section the first
        # version reported nothing and exited 0, having checked nothing.
        no_section = BENCH.split("## Reproducible counters")[0]
        problems = check_counters(README_GOOD, no_section)
        self.assertTrue(problems, "a claim with no source must not pass silently")
        for p in problems:
            self.assertIn("cannot verify", p.source)

    def test_the_station_total_is_read_not_the_covered_count(self) -> None:
        # "191 of 191" must compare against the TOTAL. A feed that grew to 200
        # stations with 191 covered should fail, not pass on the first number.
        grown = BENCH.replace("| stations the walk graph reaches | 191 of 191 |",
                              "| stations the walk graph reaches | 191 of 200 |")
        problems = check_counters(README_GOOD, grown)
        self.assertTrue(problems)
        self.assertIn("200", problems[0].source)


class WebTestCountTest(unittest.TestCase):
    README = "`make test-web` runs 168 tests over the frontend."

    def test_agreement(self) -> None:
        self.assertEqual(check_web_test_count(self.README, 168), [])

    def test_disagreement_is_reported(self) -> None:
        problems = check_web_test_count(self.README, 171)
        self.assertEqual(len(problems), 1)
        self.assertEqual(problems[0].readme, "168")
        self.assertEqual(problems[0].source, "171")

    def test_no_count_supplied_skips_rather_than_guesses(self) -> None:
        # Running the suite needs node_modules. Skipping is honest; inventing
        # a number would not be.
        self.assertEqual(check_web_test_count(self.README, None), [])


class PythonTestCountTest(unittest.TestCase):
    def test_a_stale_claim_is_caught(self) -> None:
        # The real case: ARCHITECTURE.md said 103 long after there were 289.
        problems = check_python_test_count("103 tests run offline in under a second", "doc", 289)
        self.assertEqual(len(problems), 1)
        self.assertEqual(problems[0].readme, "103")
        self.assertEqual(problems[0].source, "289")

    def test_a_current_claim_passes(self) -> None:
        self.assertEqual(check_python_test_count("289 tests run offline", "doc", 289), [])

    def test_a_doc_that_does_not_claim_a_count_is_left_alone(self) -> None:
        self.assertEqual(check_python_test_count("no numbers here", "doc", 289), [])

    def test_the_count_is_worked_out_rather_than_supplied(self) -> None:
        # The web count has to be passed in, because counting it needs node.
        # This one does not, so it must never be an argument -- an optional
        # argument is a check that stops running when somebody forgets it.
        self.assertGreater(count_python_tests(), 100)


if __name__ == "__main__":
    unittest.main()
