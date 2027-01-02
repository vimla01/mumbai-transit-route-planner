"""Check that the numbers quoted in README.md still match their source.

WHY THIS EXISTS
README.md summarises figures that live somewhere else: latency percentiles
from docs/BENCHMARKS.md, walk-graph sizes from the same file, the size of the
frontend suite. Summaries are worth having -- nobody reads a benchmark report
to learn what a project is -- but a copied number has no link back to its
source and goes stale in silence.

That is not hypothetical. During one working session the README's latency
table kept figures from a superseded benchmark run for a full round of
changes, and the frontend test count was written wrong twice. Each time the
text was confident and wrong, which is worse than vague and right.

So: every figure the README copies is parsed back out of both files and
compared. A number the README does not mention is not checked -- the point is
to stop duplication from drifting, not to force the README to quote anything.

    python3 tools/check_docs.py          # exit 1 and list every mismatch

Run `make docs-check`. `make bench-check` is the companion for the benchmark
report itself: this file checks README against the report, that one checks the
report against a fresh run.
"""
from __future__ import annotations

import re
import sys
from pathlib import Path
from typing import NamedTuple

ROOT = Path(__file__).resolve().parent.parent
FIXTURE_TIMES = "testdata/smoke-feed/stop_times.txt"


class Mismatch(NamedTuple):
    """One disagreement, or one claim that could not be checked at all.

    UNVERIFIABLE IS A FAILURE, NOT A PASS
    The first version of this file skipped a claim whose source it could not
    find, and so passed while checking almost nothing -- the report had no
    counters section yet, and every walk-graph assertion quietly did nothing.
    A check that cannot find its source has not agreed with it.
    """

    what: str
    readme: str
    source: str
    where: str
    # Most claims are copied INTO README.md, which is why `readme` is named
    # that. Some are one link further down the chain -- an expectation in a
    # test file that must match the fixture it asserts against -- so the label
    # is overridable rather than hardcoded, to stop the output naming the
    # wrong file as the source of a value.
    claimed_in: str = "README.md"

    def __str__(self) -> str:
        return (
            f"{self.what}\n"
            f"    {self.claimed_in} says : {self.readme}\n"
            f"    {self.where} says : {self.source}"
        )


def _round_us(value: str) -> str:
    """Render a microsecond figure the way the README quotes it.

    BENCHMARKS.md prints one decimal place ("126.8 us"); the README rounds to
    a whole number ("127 us"), because a tenth of a microsecond is noise at
    this scale and pretending otherwise invites false precision. The check has
    to round the same way or it would fail on every single run.
    """
    return str(round(float(value)))


def check_latency_table(readme: str, bench: str) -> list[Mismatch]:
    """README's RAPTOR vs TD-Dijkstra summary against the generated report."""
    out: list[Mismatch] = []
    for row in ("median", "p95"):
        in_bench = re.search(
            rf"^\|\s*{row}\s*\|\s*([\d.]+) us\s*\|\s*([\d.]+) us\s*\|", bench, re.M
        )
        in_readme = re.search(
            rf"^\|\s*{row}\s*\|\s*(\d+) us\s*\|\s*(\d+) us\s*\|", readme, re.M
        )
        if not in_readme:
            # A row the README does not summarise is not an error: the point
            # is to stop duplication drifting, not to force duplication.
            continue
        if not in_bench:
            out.append(
                Mismatch(
                    f"benchmark table, {row} row",
                    f"RAPTOR {in_readme[1]} us, TD-Dijkstra {in_readme[2]} us",
                    "no such row -- cannot verify",
                    "docs/BENCHMARKS.md",
                )
            )
            continue
        want = (_round_us(in_bench[1]), _round_us(in_bench[2]))
        got = (in_readme[1], in_readme[2])
        if got != want:
            out.append(
                Mismatch(
                    f"benchmark table, {row} row",
                    f"RAPTOR {got[0]} us, TD-Dijkstra {got[1]} us",
                    f"RAPTOR {want[0]} us, TD-Dijkstra {want[1]} us",
                    "docs/BENCHMARKS.md",
                )
            )
    return out


def check_counters(readme: str, bench: str) -> list[Mismatch]:
    """Figures the README repeats from the report's reproducible counters.

    These are the ones that cannot move with the machine, so a difference is
    always a real difference rather than a slow laptop.
    """
    out: list[Mismatch] = []
    counters = {
        k.strip(): v.strip()
        for k, v in re.findall(r"^\|\s*([^|]+?)\s*\|\s*([^|]+?)\s*\|$", bench, re.M)
    }

    def compare(what: str, claimed: str, key: str, transform=lambda v: v) -> None:
        """Compare one README claim with one counter, or say it cannot be."""
        if key not in counters:
            out.append(
                Mismatch(
                    what,
                    claimed,
                    f"no counter {key!r} -- cannot verify; "
                    "regenerate the report with `make bench`",
                    "docs/BENCHMARKS.md",
                )
            )
            return
        expected = transform(counters[key])
        if claimed != expected:
            out.append(Mismatch(what, claimed, expected, "docs/BENCHMARKS.md"))

    m = re.search(r"walking network is ([\d,]+) nodes and ([\d,]+) directed edges", readme)
    if m:
        compare("walking network nodes", m[1].replace(",", ""), "walk graph nodes")
        compare("walking network edges", m[2].replace(",", ""), "walk graph directed edges")

    total_of = lambda v: v.partition(" of ")[2].strip()
    m = re.search(r"\*\*all (\d+) stations\*\*", readme)
    if m:
        compare("station count", m[1], "stations the walk graph reaches", total_of)
    m = re.search(r"(\d+) of (\d+) stations have street within", readme)
    if m:
        compare("station coverage", m[2], "stations the walk graph reaches", total_of)
    return out


def check_web_test_count(readme: str, actual: int | None) -> list[Mismatch]:
    """README's frontend suite size against a real count.

    `actual` is None when the count was not supplied, because running the
    suite needs node_modules. Skipping is correct there -- a check that cannot
    run is not a check that passed, and `make docs-check` reports the skip.
    """
    m = re.search(r"`make test-web` runs (\d+) tests", readme)
    if not m or actual is None:
        return []
    if int(m[1]) != actual:
        return [
            Mismatch(
                "frontend test count",
                m[1],
                str(actual),
                "vitest",
            )
        ]
    return []


def count_python_tests() -> int:
    """Count the pipeline suite without running it.

    `unittest` can load a suite and report its size, so this is exact and
    costs milliseconds. The frontend has no equivalent without node_modules,
    which is why that count stays an argument -- but a count this file can
    work out for itself should never be an argument, or the check quietly
    stops running the day somebody forgets to pass it.
    """
    import unittest

    suite = unittest.TestLoader().discover(
        start_dir=str(ROOT / "pipeline" / "tests"), top_level_dir=str(ROOT)
    )
    return suite.countTestCases()


def check_python_test_count(text: str, where: str, actual: int) -> list[Mismatch]:
    """A doc's claim about the size of the pipeline suite.

    ARCHITECTURE.md said "103 tests run offline" long after there were 289.
    Nobody noticed, because nothing connects a sentence to the thing it
    describes.
    """
    m = re.search(r"(\d+) tests run offline", text)
    if not m:
        return []
    if int(m[1]) != actual:
        return [Mismatch(f"pipeline test count in {where}", m[1], str(actual), "unittest")]
    return []


def check_smoke_fixture(readme: str, checker: str, times: str) -> list[Mismatch]:
    """Check the chain README -> smoke_check.py -> testdata/smoke-feed.

    The README quotes the smoke test's expected arrival. That number is an
    assertion in testdata/smoke_check.py, which in turn is only meaningful if
    it matches the fixture's stop_times.txt. Two links, both checked here, so
    that editing the fixture cannot leave either the checker or the prose
    quietly describing a journey the feed no longer offers.
    """
    out: list[Mismatch] = []

    # The fixture is the source of truth: T1's last call is the arrival the
    # whole chain is about. Parsed rather than hardcoded so that moving the
    # train moves the expectation too.
    last_t1 = [r.split(",") for r in times.strip().splitlines()[1:]
               if r.startswith("T1,")]
    if not last_t1:
        return [Mismatch("smoke fixture", "-", "no T1 rows", FIXTURE_TIMES)]
    fixture_arrival = last_t1[-1][1]

    m = re.search(r'"arrive": "(\d\d:\d\d:\d\d)"', checker)
    if not m:
        out.append(Mismatch("smoke expected arrival", "-", "not found",
                            FIXTURE_TIMES, claimed_in="testdata/smoke_check.py"))
    elif m.group(1) != fixture_arrival:
        out.append(Mismatch("smoke expected arrival", m.group(1),
                            fixture_arrival, FIXTURE_TIMES,
                            claimed_in="testdata/smoke_check.py"))

    m = re.search(r"arrive \*\*(\d\d:\d\d:\d\d)\*\*", readme)
    if not m:
        out.append(Mismatch("README smoke arrival", "-", "not found",
                            "README.md"))
    elif m.group(1) != fixture_arrival:
        out.append(Mismatch("README smoke arrival", m.group(1),
                            fixture_arrival, FIXTURE_TIMES))
    return out


def run(web_test_count: int | None = None) -> list[Mismatch]:
    readme = (ROOT / "README.md").read_text()
    bench = (ROOT / "docs" / "BENCHMARKS.md").read_text()
    architecture = (ROOT / "docs" / "ARCHITECTURE.md").read_text()
    python_tests = count_python_tests()
    return [
        *check_latency_table(readme, bench),
        *check_counters(readme, bench),
        *check_web_test_count(readme, web_test_count),
        *check_python_test_count(architecture, "docs/ARCHITECTURE.md", python_tests),
        *check_python_test_count(readme, "README.md", python_tests),
        *check_smoke_fixture(
            readme,
            (ROOT / "testdata" / "smoke_check.py").read_text(),
            (ROOT / FIXTURE_TIMES).read_text(),
        ),
    ]


def main(argv: list[str]) -> int:
    count: int | None = None
    if len(argv) > 1:
        count = int(argv[1])
    else:
        print("note: frontend test count not supplied, so that check is skipped")

    problems = run(count)
    if not problems:
        print("README.md agrees with its sources.")
        return 0

    print(f"README.md is out of date -- {len(problems)} mismatch(es):\n", file=sys.stderr)
    for p in problems:
        print(f"  {p}\n", file=sys.stderr)
    print(
        "A summary that has drifted from its source is worse than no summary.\n"
        "Update README.md, or regenerate the source with `make bench`.",
        file=sys.stderr,
    )
    return 1


if __name__ == "__main__":
    raise SystemExit(main(sys.argv))
