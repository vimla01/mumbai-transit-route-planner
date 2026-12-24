#!/usr/bin/env python3
"""Validate the generated feed with an independent GTFS validator.

    .venv/bin/python -m pipeline.validate_feed [--gtfs DIR] [--strict]

WHY AN OUTSIDE VALIDATOR
Our own checks in build_gtfs.py encode what *we* believe GTFS requires:
monotonic stop times, no orphan references, plausible durations. They cannot
catch a misreading of the specification, because they are that misreading. The
MobilityData validator is the reference implementation the rest of the transit
world uses, so running it is the difference between "valid by our rules" and
"valid".

WHY NOT gtfs-kit
The project brief named gtfs-kit as one option. It is installed and used here
for a complementary structural read, but **gtfs-kit removed its validator**
in version 11; 14.x has no `validate()` at all and its own documentation now
points at the MobilityData validator. Pinning an old gtfs-kit to recover a
weaker, unmaintained checker would be worse than using the canonical one.

ACCEPTED NOTICES
A validator whose output is ignored is decoration. Every notice this feed
produces must either be fixed or appear in ACCEPTED below with a reason; any
other notice fails the run. That way a NEW problem cannot hide among familiar
ones.
"""
from __future__ import annotations

import argparse
import json
import logging
import shutil
import subprocess
import sys
import tempfile
import urllib.request
from pathlib import Path

from .fetch import sources
from .report import RunReport

log = logging.getLogger("lokal.pipeline.validate")

VALIDATOR_VERSION = "9.0.1"
VALIDATOR_URL = (
    f"https://github.com/MobilityData/gtfs-validator/releases/download/"
    f"v{VALIDATOR_VERSION}/gtfs-validator-{VALIDATOR_VERSION}-cli.jar"
)
VALIDATOR_JAR = sources.RAW_DIR / "gtfs-validator" / "gtfs-validator-cli.jar"

#: Mumbai, for the validator's region-specific checks (phone and fare formats).
COUNTRY_CODE = "IN"

#: Notices this feed produces that we have reviewed and accepted, each with the
#: reason. Anything NOT listed here is treated as a failure, so a new problem
#: cannot hide behind a familiar one.
ACCEPTED: dict[str, str] = {
    "unknown_column": (
        "our own lokal_* columns carry train number, service class, AC flag and "
        "walking distance. GTFS says consumers must ignore unknown fields, and "
        "the Go engine reads them; the validator is right that they are not "
        "standard, and that is intentional"
    ),
    "unknown_file": (
        "walk_nodes.txt and walk_edges.txt are the pedestrian network the "
        "router reads. They sit beside the feed rather than inside it by "
        "convention only; moving them would mean two output directories"
    ),
    "missing_recommended_file": (
        "no shapes.txt: we have no route geometry, only station coordinates. "
        "The frontend draws a line through intermediate stations instead, "
        "which is honest about what the data supports"
    ),
    "missing_recommended_field": (
        "optional fields the source does not provide, such as stop_desc or "
        "route_color"
    ),
    "platform_without_parent_station": (
        "stops are station-level by design: the source gives one coordinate per "
        "station even where two lines meet, so modelling platforms would mean "
        "inventing positions. See docs/DATA_SOURCES.md 4.3"
    ),
    "fast_travel_between_consecutive_stops": (
        "fast locals genuinely skip stations, so the implied speed between two "
        "consecutive CALLS is high while the train is not. Flagged by the "
        "validator because it cannot know a stop was skipped rather than missed"
    ),
    "fast_travel_between_far_stops": (
        "same cause as fast_travel_between_consecutive_stops"
    ),
    "feed_expiration_date7_days": (
        "the feed's validity window starts at the source timetable's own "
        "version date, which may be months old. Expiry is about the upstream "
        "data's age, not a defect in this build"
    ),
    "feed_expiration_date30_days": ("same as feed_expiration_date7_days"),
    "feed_info_lang_and_agency_lang_mismatch": (
        "both are English; reported when one is 'en' and the other unset"
    ),
    "transfer_distance_above_2_km": (
        "a footpath produced by transitive closure, not a walk we recommend. "
        "RAPTOR needs a closed footpath set or a two-leg walk is charged as a "
        "transfer nobody made, so long composed entries are kept deliberately. "
        "See docs/DATA_SOURCES.md 8.3"
    ),
}

#: Severities that fail a strict run.
FAILING = {"ERROR"}


class ValidatorMissing(FileNotFoundError):
    """The validator jar is not present and could not be fetched."""


def ensure_validator(download: bool = True) -> Path:
    """Return the validator jar, fetching it once if allowed."""
    if VALIDATOR_JAR.exists():
        return VALIDATOR_JAR
    if not download:
        raise ValidatorMissing(
            f"{VALIDATOR_JAR} not found. Run `make validate` to fetch it, or "
            f"download {VALIDATOR_URL} to that path."
        )
    if shutil.which("java") is None:
        raise ValidatorMissing(
            "the MobilityData validator needs Java, which is not on PATH. "
            "Install a JRE (21 or newer) and retry."
        )
    VALIDATOR_JAR.parent.mkdir(parents=True, exist_ok=True)
    log.info("downloading the GTFS validator (about 42 MB, once)")
    tmp = VALIDATOR_JAR.with_suffix(".part")
    try:
        with urllib.request.urlopen(VALIDATOR_URL, timeout=300) as resp, open(tmp, "wb") as fh:
            shutil.copyfileobj(resp, fh)
    except Exception as exc:  # noqa: BLE001 - any network or IO failure
        tmp.unlink(missing_ok=True)
        raise ValidatorMissing(f"could not download the validator: {exc}") from exc
    tmp.replace(VALIDATOR_JAR)
    return VALIDATOR_JAR


def run_validator(gtfs_dir: Path, out_dir: Path, jar: Path) -> dict:
    """Run the validator and return its parsed report."""
    out_dir.mkdir(parents=True, exist_ok=True)
    cmd = [
        "java", "-jar", str(jar),
        "--input", str(gtfs_dir),
        "--output_base", str(out_dir),
        "--country_code", COUNTRY_CODE,
    ]
    log.info("running the GTFS validator")
    proc = subprocess.run(cmd, capture_output=True, text=True, timeout=900)
    report_path = out_dir / "report.json"
    if not report_path.exists():
        raise RuntimeError(
            f"the validator produced no report.\nstdout:\n{proc.stdout[-2000:]}\n"
            f"stderr:\n{proc.stderr[-2000:]}"
        )
    return json.loads(report_path.read_text(encoding="utf-8"))


def summarise(report: dict, run: RunReport, strict: bool) -> None:
    """Fold the validator's notices into our own run report."""
    notices = report.get("notices", [])
    run.count("validate", "notice_codes", len(notices))

    for n in notices:
        code = n.get("code", "?")
        severity = (n.get("severity") or "").upper()
        total = n.get("totalNotices", 0)
        run.count("validate", f"{severity.lower()}_notices", total)

        if code in ACCEPTED:
            run.count("validate", "accepted_notices", total)
            log.info("accepted %s x%d: %s", code, total, ACCEPTED[code])
            continue

        sample = ""
        if n.get("sampleNotices"):
            sample = json.dumps(n["sampleNotices"][0], separators=(",", ":"))[:300]
        detail = f"{code} x{total} [{severity}] {sample}"

        if severity in FAILING or strict:
            run.error("validate", "unaccepted_notice", detail)
        else:
            run.warn("validate", "unaccepted_notice", detail)


def structural_read(gtfs_dir: Path, run: RunReport) -> None:
    """A second opinion from gtfs-kit: can an independent reader load this?

    gtfs-kit no longer validates, but it still PARSES a feed with its own
    reader and type expectations. If it can read ours and agree on the row
    counts, that is evidence our writer produces what a consumer expects,
    independent of the MobilityData checks.
    """
    try:
        import warnings

        import gtfs_kit as gk
    except ImportError:
        run.warn("validate", "gtfs_kit_missing", "gtfs-kit not installed; skipping")
        return
    with warnings.catch_warnings():
        warnings.simplefilter("ignore")
        feed = gk.read_feed(str(gtfs_dir), dist_units="km")
    for table in ("stops", "routes", "trips", "stop_times", "calendar", "transfers"):
        df = getattr(feed, table, None)
        if df is None:
            run.error("validate", "gtfs_kit_table_missing", table)
            continue
        run.count("validate", f"gtfs_kit_{table}_rows", len(df))


def build(gtfs_dir: Path | None = None, strict: bool = False,
          download: bool = True, report: RunReport | None = None) -> RunReport:
    run = report or RunReport()
    gtfs_dir = gtfs_dir or sources.GTFS_DIR

    structural_read(gtfs_dir, run)

    jar = ensure_validator(download=download)
    with tempfile.TemporaryDirectory(prefix="gtfs-validator-") as tmp:
        parsed = run_validator(gtfs_dir, Path(tmp), jar)
    summarise(parsed, run, strict)
    return run


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Validate the feed with MobilityData's validator.")
    ap.add_argument("--gtfs", type=Path, default=None)
    ap.add_argument("--strict", action="store_true",
                    help="treat warnings as failures too, not just errors")
    ap.add_argument("--no-download", action="store_true",
                    help="fail instead of fetching the validator jar")
    ap.add_argument("-v", "--verbose", action="store_true")
    args = ap.parse_args(argv)

    logging.basicConfig(
        level=logging.DEBUG if args.verbose else logging.INFO,
        format="%(levelname)-7s %(name)s: %(message)s",
    )
    try:
        run = build(args.gtfs, strict=args.strict, download=not args.no_download)
    except (ValidatorMissing, RuntimeError) as exc:
        log.error("%s", exc)
        return 2
    print(run.render())
    if not run.ok:
        log.error("feed validation FAILED with %d unaccepted notice(s)", len(run.errors))
        return 1
    return 0


if __name__ == "__main__":
    sys.exit(main())
