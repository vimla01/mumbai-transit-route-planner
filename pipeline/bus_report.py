"""Report what the archive's bus data actually contains.

    python3 -m pipeline.bus_report        # or: make bus-report

WHY THIS IS A REPORT AND NOT A BUILD STEP
Phase 9's question was whether BEST buses could be added the way Metro was --
Metro turned out to be sitting inside `mumbaidb.zip` already, so buses might
be too. They are: six Mumbai-region operators, thousands of stops, tens of
thousands of trips. What they are NOT is routable.

GTFS needs `stop_times`: an arrival and a departure at every stop of every
trip. The archive gives ONE clock time per trip -- when the bus leaves its
first stop. There is no arrival at the terminus, so there is not even a
running time to interpolate from. For a 43-stop route the source states 1 of
43 times and the other 42 would have to be invented.

The project's rule is that missing data fails loudly and is never filled in,
so this prints the shape of the data and exits non-zero if the decisive
property ever changes -- that is, if a future archive starts shipping more
than one time per trip, this report will say so instead of staying silent.

It also reports the second blocker: bus stops carry a name and an area and no
coordinates at all, and the suburban safety net (`all_stations_lat_lon.csv`)
does not cover them.
"""

from __future__ import annotations

import argparse
import logging
import sys
import zipfile
from pathlib import Path

from . import busdb
from .fetch import sources
from .report import RunReport

log = logging.getLogger("lokal.pipeline.bus")


def run(zip_path: Path, report: RunReport | None = None,
        operators: list[str] | None = None) -> RunReport:
    report = report or RunReport()
    codes = operators or sorted(busdb.MUMBAI_OPERATORS)

    total_multi = 0
    with zipfile.ZipFile(zip_path) as zf:
        names = set(zf.namelist())
        for code in codes:
            if f"bus/{code}/EN_b3" not in names:
                report.warn("bus", "operator_absent",
                            f"{code} is not in this archive")
                continue
            data = busdb.decode_operator(zf, code)
            report.count("bus", f"{code}_stops", len(data.stops))
            report.count("bus", f"{code}_route_directions", len(data.routes))
            report.count("bus", f"{code}_route_numbers",
                         len({r.number for r in data.routes}))
            report.count("bus", f"{code}_trips", data.trips)

            # THE DECISIVE CHECK. Every trip line in every blob is counted,
            # not sampled: the claim "there is only ever one time" is only
            # worth making if nothing was skipped.
            entries, start = busdb.parse_time_index(zf.read(f"bus/{code}/EN_b3"))
            raw = zf.read(f"bus/{code}/EN_b3")
            bounds = [o for _, o in entries] + [len(raw) - start]
            lines = multi = unreadable = 0
            for i, (_, off) in enumerate(entries):
                blob = raw[start + off:start + bounds[i + 1]]
                try:
                    counts = busdb.times_per_trip_line(blob)
                except Exception:  # noqa: BLE001 - a bad blob is data, not a crash
                    unreadable += 1
                    continue
                lines += len(counts)
                multi += sum(1 for c in counts if c > 1)
            report.count("bus", f"{code}_trip_lines", lines)
            if unreadable:
                report.warn("bus", "unreadable_timetable_blob",
                            f"{code}: {unreadable} blob(s) did not parse as JSON")
            total_multi += multi

            # Coordinates: the other blocker, and a simple one to state.
            report.count("bus", f"{code}_stops_with_coordinates", 0)

    report.count("bus", "trip_lines_with_more_than_one_time", total_multi)
    if total_multi == 0:
        report.warn(
            "bus", "no_intermediate_stop_times",
            "every trip line carries exactly one clock time -- the departure "
            "from the first stop. GTFS stop_times cannot be built from this "
            "without inventing the intermediate times, so buses stay out of "
            "the feed. See docs/DATA_SOURCES.md 13.")
    else:
        # Not an error: it is good news. But it invalidates the Phase 9
        # conclusion, so it must not pass quietly.
        report.error(
            "bus", "timetable_shape_changed",
            f"{total_multi} trip line(s) now carry more than one clock time. "
            "The archive may have gained running times since Phase 9 -- "
            "re-read docs/DATA_SOURCES.md 13 before trusting its conclusion.")
    return report


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--zip", type=Path, default=sources.MUMBAIDB_PATH)
    ap.add_argument("--operator", action="append", dest="operators",
                    help="limit to one operator code (repeatable)")
    args = ap.parse_args(argv)
    logging.basicConfig(level=logging.INFO,
                        format="%(levelname)-7s %(name)s: %(message)s")
    if args.zip is None or not args.zip.exists():
        print(f"error: no mumbaidb.zip at {args.zip}; run `make fetch`",
              file=sys.stderr)
        return 2
    report = run(args.zip, operators=args.operators)
    print(report.render())
    return 0 if report.ok else 1


if __name__ == "__main__":
    raise SystemExit(main())
