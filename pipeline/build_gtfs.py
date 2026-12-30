#!/usr/bin/env python3
"""Build a GTFS feed for the Mumbai suburban network.

    python3 -m pipeline.build_gtfs [--force] [--suggest-aliases] [--out DIR]

Pipeline shape (each stage is independently testable):

    fetch -> decode -> assemble trips -> resolve stations -> validate -> write

Output is versioned plain files in data/gtfs/. The Go engine reads only those,
so updating a timetable never requires touching Go code.

DESIGN NOTES
------------
Stops are STATION-level: one stop per station name, 123 of them. The source
gives a single coordinate per station even where two lines meet (Dadar Western
and Dadar Central are one point), so modelling per-line platforms would mean
inventing coordinates. Interchanges are therefore expressed as a minimum
transfer time at the stop (transfers.txt, type 2) rather than as a walkable
path. See docs/DATA_SOURCES.md §4.3.

Routes are line x service class: W-SLOW, W-FAST, C-SEMI_FAST, and so on,
because a fast local genuinely serves a different stop set from a slow one.
Note that trips on one GTFS route still vary in their halts ("F-Adh" calls at
Andheri, plain "F" does not), so the Go loader must group trips into RAPTOR
routes by identical stop sequence rather than trusting route_id. That is a
Phase 3 concern, flagged in docs/ARCHITECTURE.md.
"""
from __future__ import annotations

import argparse
import csv
import datetime as dt
import logging
import re
import sys
from pathlib import Path

from .clean import names as names_mod
from .build_footpaths import load_footpaths
from .clean.notes import DAY_NAMES, service_id_for
from .clean.trips import Trip, build_line_trips, join_through_services, validate_trips
from .fetch import download, sources
from .mumbaidb import METRO_LINES, SUBURBAN_LINES, decode_all, read_station_coordinates
from .report import RunReport

log = logging.getLogger("lokal.pipeline.build")

AGENCY_ID = "IR-MUMBAI-SUBURBAN"

#: Where someone who finds a problem in this feed can report it. The validator
#: asks for a contact route, and a feed nobody can report a fault against is
#: not much of a published artifact.
FEED_URL = "https://github.com/vimla01/mumbai-transit-route-planner"
ROUTE_TYPE_RAIL = 2
#: GTFS route_type for metro/subway. Metro is NOT rail here: a router that
#: treats them alike would offer a 3-minute metro headway and a 20-minute
#: local as the same kind of wait, and a UI could not colour them apart.
ROUTE_TYPE_SUBWAY = 1

#: Metro runs under different operators from the suburban railway, so it gets
#: its own agency rather than being filed under Indian Railways.
#:
#: The name is deliberately generic. Lines 1, 3 and 7/2A are run by different
#: companies, and this project does not assert corporate detail it has not
#: verified against a primary source. agency_url points at this repository for
#: the same reason: it is the honest contact for an unofficial feed, and
#: naming an operator's website would imply an endorsement that does not exist.
METRO_AGENCY_ID = "MUMBAI-METRO"

#: Metro station keys are namespaced, because a station NAME is not a station.
#:
#: "ANDHERI" is a Western line station and ALSO a Metro Line 1 station, 776 m
#: apart, and "GHATKOPAR" likewise. Keying stops on the bare name would merge
#: each pair into one stop with one coordinate -- the router would then let a
#: passenger step off a local and onto a metro with no walk at all, which is
#: wrong by about four minutes on every journey that does it.
#:
#: The prefix is internal. It never reaches the feed: stop_id becomes
#: METRO_ANDHERI and stop_name stays "Andheri", which is what the station is
#: actually called. Two stops may share a name in GTFS; they may not share an
#: id.
#:
#: It also does the opposite job where that is right. Line 1 and Line 3 both
#: call at MAROL NAKA and both get the same key, so they share one stop and
#: interchange there -- which is correct, because OSM maps it as one station
#: (see docs/DATA_SOURCES.md 10.6).
METRO_KEY_PREFIX = "M:"

#: Short route badges. GTFS wants these short and consistent-case.
METRO_ROUTE_CODE = {"MM1WD": "M1", "MM3WD": "M3", "MMAD": "M7-2A"}

#: Compact codes for route_short_name. GTFS wants a short, consistent-case
#: badge; the readable description goes in route_long_name.
_CLASS_CODE = {"slow": "S", "fast": "F", "semi-fast": "SF", "long-distance": "LD"}

#: Default minimum transfer time where transfer_times.csv has no entry.
#: How long after its SOURCE date the feed declares itself valid for.
#:
#: THIS NUMBER IS A POLICY, NOT A FACT. Nothing in mumbaidb.zip says how long
#: its timetable is good for -- the archive carries a version stamp and
#: nothing else. GTFS wants a feed_end_date, so one has to be chosen, and a
#: year is the interval Indian Railways has historically revised suburban
#: timetables on. It is a stated assumption, written down here rather than
#: buried as `+ 365` at the call site, because the engine's expiry warning
#: reads this date and would otherwise be confidently enforcing a guess.
#:
#: What IS a fact is the source's own date, which becomes feed_start_date.
#: That is why the build also reports how old the source is: the honest signal
#: about a feed's age is when its data was published, not when we decided it
#: should go stale.
FEED_VALIDITY_DAYS = 365

#: Warn when the source timetable is older than this at build time. Six months
#: is half the assumed validity: past it, a feed built today spends most of
#: its declared life describing a timetable nobody has checked.
SOURCE_AGE_WARN_DAYS = 180

DEFAULT_TRANSFER_MINUTES = 4

#: How far an OSM coordinate may sit from the source's own reference
#: coordinate before we treat it as a mismatch rather than a rounding
#: difference. Measured worst case during investigation was 232 m.
COORD_DISAGREEMENT_WARN_M = 250.0
COORD_DISAGREEMENT_FAIL_M = 600.0


def gtfs_time(minutes: int) -> str:
    """Minutes since midnight -> GTFS HH:MM:SS, hours past 23 allowed.

    >>> gtfs_time(540)
    '09:00:00'
    >>> gtfs_time(1540)
    '25:40:00'
    """
    return f"{minutes // 60:02d}:{minutes % 60:02d}:00"


def metro_key(station_name: str) -> str:
    """Namespace a metro station so it cannot collide with a suburban one.

    >>> metro_key("ANDHERI")
    'M:ANDHERI'
    """
    return METRO_KEY_PREFIX + station_name


def is_metro_station(key: str) -> bool:
    """Whether a station key belongs to the metro namespace.

    >>> is_metro_station("M:ANDHERI")
    True
    >>> is_metro_station("ANDHERI")
    False
    """
    return key.startswith(METRO_KEY_PREFIX)


def bare_station_name(key: str) -> str:
    """The station's own name, with any namespace removed.

    >>> bare_station_name("M:ANDHERI")
    'ANDHERI'
    >>> bare_station_name("ANDHERI")
    'ANDHERI'
    """
    return key[len(METRO_KEY_PREFIX):] if is_metro_station(key) else key


def stop_id_for(station_name: str) -> str:
    """Stable, readable stop_id. Readability matters: these ids show up in
    router logs and in every debugging session.

    >>> stop_id_for("MAHIM JN")
    'MAHIM_JN'
    >>> stop_id_for("SEAWOOD DARAVE KARAVE")
    'SEAWOOD_DARAVE_KARAVE'

    A metro station keeps its name but gets its own id, so the Metro Line 1
    Andheri and the Western line Andheri are two stops:

    >>> stop_id_for("M:ANDHERI")
    'METRO_ANDHERI'
    """
    prefix = "METRO_" if is_metro_station(station_name) else ""
    bare = bare_station_name(station_name)
    return prefix + re.sub(r"[^A-Z0-9]+", "_", bare.upper()).strip("_")


def load_transfer_minutes(path: Path) -> dict[str, int]:
    """Read per-station minimum transfer times (minutes)."""
    out: dict[str, int] = {}
    for row in names_mod.read_csv_rows(path):
        station = (row.get("station") or "").strip()
        value = (row.get("minutes") or "").strip()
        if not station or not value:
            continue
        try:
            out[station] = int(value)
        except ValueError:
            log.warning("transfer_times.csv: bad minutes for %s: %r", station, value)
    return out


def _write(path: Path, header: list[str], rows: list[dict]) -> int:
    path.parent.mkdir(parents=True, exist_ok=True)
    with open(path, "w", newline="", encoding="utf-8") as fh:
        writer = csv.DictWriter(fh, fieldnames=header, extrasaction="ignore")
        writer.writeheader()
        writer.writerows(rows)
    return len(rows)


def metro_stops_linked_to_suburban(
    transfer_rows: list[dict],
    metro_stop_ids: set[str],
    suburban_stop_ids: set[str],
) -> set[str]:
    """Metro stops a passenger can walk to or from the suburban network.

    Same-stop rows (transfer_type 2 against itself) are a minimum change
    time, not a walk, so they connect nothing.
    """
    linked: set[str] = set()
    for row in transfer_rows:
        a, b = row["from_stop_id"], row["to_stop_id"]
        if a == b:
            continue
        if a in metro_stop_ids and b in suburban_stop_ids:
            linked.add(a)
        elif b in metro_stop_ids and a in suburban_stop_ids:
            linked.add(b)
    return linked


def _namespace_metro_stations(trip: Trip) -> Trip:
    """Move one metro trip's station references into the metro namespace.

    Done here rather than in the decoder because the decoder's job is to
    report what the source says, and the source says "ANDHERI". Which ANDHERI
    that is depends on the line it was read from, which only the builder
    knows.
    """
    for st in trip.stops:
        st.station = metro_key(st.station)
    trip.origin = metro_key(trip.origin)
    trip.destination = metro_key(trip.destination)
    return trip


def _route_id(trip: Trip) -> str:
    """GTFS route for a trip: line x service class.

    Long-distance services (expresses, MEMUs, shuttles that Mobond lists inside
    the Western index) get their OWN route rather than being mixed in with the
    locals or dropped. Keeping them, flagged, is the reversible choice: the
    router can filter on `lokal_is_suburban` in Phase 3, and no data is lost
    in the meantime.
    """
    # Metro gets ONE route per line. Splitting by service class would be
    # meaningless there -- every metro train calls at every station, so the
    # class is always the default "slow" and the split would produce one
    # route anyway, named misleadingly.
    if trip.line_code in METRO_LINES:
        return f"{trip.line_code}-METRO"
    if trip.attrs.is_long_distance:
        return f"{trip.line_code}-LONG_DISTANCE"
    return f"{trip.line_code}-{trip.attrs.service_class.upper()}"


def _service_id(trip: Trip) -> str:
    """Which calendar service a trip belongs to.

    Phase 1 emits NO Sunday service. The source has one dataset whose only day
    information is free text like "Not on Sunday"; a Sunday timetable derived
    by subtraction would look plausible and be wrong, because the railways
    publish a genuinely different Sunday schedule. A Sunday query returning
    nothing is the honest answer. See docs/DATA_SOURCES.md §7.3.

    Services are therefore keyed on the train's running days minus Sunday, so
    a "Not on Thursday & Friday" train gets its own calendar entry rather than
    being rounded to the nearest convenient one.
    """
    return service_id_for(trip.attrs.weekday_days)


def build(
    out_dir: Path,
    force: bool = False,
    suggest: bool = False,
    zip_path: Path | None = None,
    osm_path: Path | None = None,
    lines: list[str] | None = None,
    footpaths_path: Path | None = None,
) -> RunReport:
    """Run the whole pipeline and write a GTFS feed into `out_dir`.

    `zip_path`/`osm_path` let a caller supply sources directly instead of
    downloading them; the tests use that to run end-to-end against a synthetic
    database with no network access. `footpaths_path` likewise: a feed must be
    merged with the footpaths derived for ITS OWN stops, never with whatever
    happens to be in the default location. `lines` restricts which lines to decode,
    which the tests use too -- by default every line in SUBURBAN_LINES and
    METRO_LINES must be present, and a missing one is a hard failure rather
    than a quiet omission.
    """
    report = RunReport()

    # ---- fetch ---------------------------------------------------------
    zip_path = zip_path or download.fetch_mumbaidb(force=force)
    osm_path = osm_path or download.fetch_osm_stations(force=force)

    # ---- decode --------------------------------------------------------
    # By default every suburban AND metro line must be present; a missing one
    # is a hard failure rather than a quiet omission. Tests override `lines`
    # to run against a small synthetic database.
    decoded, version = decode_all(
        zip_path, report, lines or [*SUBURBAN_LINES, *METRO_LINES])
    import zipfile

    with zipfile.ZipFile(zip_path) as zf:
        reference_coords = read_station_coordinates(zf)
    report.count("decode", "reference_coordinates_available", len(reference_coords))

    # ---- assemble trips ------------------------------------------------
    all_trips: list[Trip] = []
    for code, line in decoded.items():
        trips = build_line_trips(line, report)
        if code in METRO_LINES:
            trips = [_namespace_metro_stations(t) for t in trips]
        report.count("trips", f"{code}_trips_before_join", len(trips))
        all_trips.extend(trips)
    report.count("trips", "trips_before_join", len(all_trips))

    all_trips = join_through_services(all_trips, report)
    report.count("trips", "trips_after_join", len(all_trips))

    # A train that runs ONLY on days this feed does not cover (i.e. Sunday)
    # must not be emitted at all -- serving it on a Tuesday would be a lie.
    kept: list[Trip] = []
    for t in all_trips:
        if not t.attrs.weekday_days:
            report.warn(
                "trips",
                "excluded_no_weekday_service",
                f"train {t.trip_id} runs only on "
                f"{sorted(t.attrs.runs_days)} (note: {t.note_raw!r})",
            )
            continue
        kept.append(t)
    report.count("trips", "trips_excluded_no_weekday_service", len(all_trips) - len(kept))
    all_trips = kept
    report.count("trips", "trips_long_distance", sum(1 for t in all_trips if t.attrs.is_long_distance))
    report.count(
        "trips", "trips_crossing_midnight", sum(1 for t in all_trips if t.crosses_midnight)
    )
    validate_trips(all_trips, report)

    # ---- resolve stations ----------------------------------------------
    # Only stations that actually have a trip calling at them become stops; an
    # orphan stop would otherwise sit in the feed forever.
    served: set[str] = {s.station for t in all_trips for s in t.stops}
    lines_by_station: dict[str, set[str]] = {}
    for t in all_trips:
        for s in t.stops:
            lines_by_station.setdefault(s.station, set()).update(t.lines_served)
    report.count("match", "stations_served_by_a_trip", len(served))

    osm_stations = names_mod.load_osm_stations(osm_path)
    aliases = names_mod.load_aliases()
    manual = names_mod.load_manual_coords()

    # The two networks are matched by different means, because the evidence
    # available differs: suburban results are checked against Mobond's own
    # coordinate for the station, and metro has no such table (see
    # docs/DATA_SOURCES.md 10.5). Splitting here keeps each check honest
    # rather than loosening the suburban one to accommodate metro.
    suburban_names = sorted(n for n in served if not is_metro_station(n))
    metro_names = sorted(n for n in served if is_metro_station(n))

    resolved, unresolved = names_mod.match_stations(
        suburban_names, osm_stations, reference_coords, aliases, manual, report
    )

    if metro_names:
        metro_resolved, metro_unresolved, metro_ambiguous = (
            names_mod.match_metro_stations(
                [bare_station_name(n) for n in metro_names],
                osm_stations,
                names_mod.load_aliases(scope="metro"),
                manual,
            )
        )
        # Put the namespace back on, so every downstream writer sees one
        # dictionary keyed the same way as `served`.
        for bare, m in metro_resolved.items():
            resolved[metro_key(bare)] = m
        unresolved.extend(metro_key(n) for n in metro_unresolved)
        for name, cands in metro_ambiguous.items():
            report.error(
                "match", "metro_station_is_ambiguous",
                f"{name} matches {len(cands)} subway nodes: {cands}",
            )
            unresolved.append(metro_key(name))
        report.count("match", "metro_stations_resolved", len(metro_resolved))

    if unresolved:
        for name in unresolved:
            report.error(
                "match",
                "station_has_no_coordinate",
                f"{name} could not be matched to OSM and has no manual coordinate",
            )
        if suggest:
            print("\n--- alias suggestions (for human review; nothing applied) ---")
            for name, cands in names_mod.suggest_aliases(
                unresolved, osm_stations, reference_coords
            ).items():
                print(f"\n{name}")
                for osm_name, dist, sim in cands:
                    print(f"    {osm_name:<40} {dist:8.0f} m   name similarity {sim:.2f}")
            print("\nAdd the correct rows to pipeline/aliases.csv, then rebuild.\n")

    # Cross-check OSM geometry against the source's own coordinates. This is
    # what keeps a wrong alias from quietly relocating a station.
    for name, m in resolved.items():
        if is_metro_station(name):
            # Expected and already explained: there is no reference
            # coordinate for metro, which is why the match was restricted to
            # subway-tagged nodes instead. Warning per station would bury the
            # suburban warnings that do mean something.
            continue
        d = m.distance_from_reference_m
        if d is None:
            report.warn("match", "no_reference_coordinate", name)
        elif d >= COORD_DISAGREEMENT_FAIL_M:
            report.error(
                "match", "coordinate_disagreement",
                f"{name}: OSM '{m.osm_name}' is {d:.0f} m from the reference point",
            )
        elif d >= COORD_DISAGREEMENT_WARN_M:
            report.warn(
                "match", "coordinate_disagreement",
                f"{name}: OSM '{m.osm_name}' is {d:.0f} m from the reference point",
            )

    # Two stations resolving to one point means an alias is wrong.
    by_point: dict[tuple[float, float], list[str]] = {}
    for name, m in resolved.items():
        by_point.setdefault((round(m.lat, 6), round(m.lon, 6)), []).append(name)
    for point, group in by_point.items():
        if len(group) > 1:
            report.error(
                "match", "stations_share_a_coordinate", f"{sorted(group)} all at {point}"
            )

    # ---- write ---------------------------------------------------------
    out_dir.mkdir(parents=True, exist_ok=True)

    agency_rows = [
        {
            "agency_id": AGENCY_ID,
            "agency_name": "Mumbai Suburban Railway (unofficial feed)",
            "agency_url": "https://indianrailways.gov.in/",
            "agency_timezone": "Asia/Kolkata",
            "agency_lang": "en",
        }
    ]
    if any(t.line_code in METRO_LINES for t in all_trips):
        agency_rows.append(
            {
                "agency_id": METRO_AGENCY_ID,
                "agency_name": "Mumbai Metro (unofficial feed)",
                # This repository, not an operator's site: see METRO_AGENCY_ID.
                "agency_url": FEED_URL,
                "agency_timezone": "Asia/Kolkata",
                "agency_lang": "en",
            }
        )
    _write(
        out_dir / "agency.txt",
        ["agency_id", "agency_name", "agency_url", "agency_timezone", "agency_lang"],
        agency_rows,
    )

    stop_rows = []
    for name in sorted(resolved):
        m = resolved[name]
        stop_rows.append(
            {
                "stop_id": stop_id_for(name),
                # The station's real name. Two stops may share a name in GTFS
                # -- there genuinely are two stations called Andheri -- and
                # they are told apart by stop_id, not by a decorated name.
                "stop_name": bare_station_name(name).title(),
                "stop_lat": f"{m.lat:.6f}",
                "stop_lon": f"{m.lon:.6f}",
                "location_type": 0,
                "timezone": "Asia/Kolkata",
                # extensions, useful to the router and to debugging
                "lokal_source_name": bare_station_name(name),
                "lokal_mode": "metro" if is_metro_station(name) else "suburban",
                "lokal_coord_source": m.source,
                "lokal_osm_name": m.osm_name,
                "lokal_lines": "|".join(sorted(lines_by_station.get(name, ()))),
            }
        )
    n = _write(
        out_dir / "stops.txt",
        [
            "stop_id", "stop_name", "stop_lat", "stop_lon", "location_type",
            "timezone", "lokal_source_name", "lokal_mode", "lokal_coord_source",
            "lokal_osm_name", "lokal_lines",
        ],
        stop_rows,
    )
    report.count("write", "stops", n)

    # routes: line x service class, only those actually used
    used_routes: dict[str, dict] = {}
    for t in all_trips:
        rid = _route_id(t)
        if t.line_code in METRO_LINES:
            used_routes.setdefault(
                rid,
                {
                    "route_id": rid,
                    "agency_id": METRO_AGENCY_ID,
                    "route_short_name": METRO_ROUTE_CODE.get(t.line_code, t.line_code),
                    "route_long_name": METRO_LINES[t.line_code],
                    "route_type": ROUTE_TYPE_SUBWAY,
                    # Metro is not the suburban railway, so this is 0. The
                    # router uses the flag to separate the two networks, not
                    # to judge either.
                    "lokal_is_suburban": 0,
                },
            )
            continue
        label = "long-distance" if t.attrs.is_long_distance else t.attrs.service_class.replace("_", "-")
        used_routes.setdefault(
            rid,
            {
                "route_id": rid,
                "agency_id": AGENCY_ID,
                # Short, uppercase and under 12 characters, as GTFS asks: this
                # is the badge a rider sees, not a description. "W long-distance"
                # was both too long and mixed-case, which the MobilityData
                # validator flagged. The readable form lives in route_long_name.
                "route_short_name": f"{t.line_code}-{_CLASS_CODE[label]}",
                "route_long_name": f"{SUBURBAN_LINES.get(t.line_code, t.line_code)} ({label})",
                "route_type": ROUTE_TYPE_RAIL,
                "lokal_is_suburban": int(not t.attrs.is_long_distance),
            },
        )
    n = _write(
        out_dir / "routes.txt",
        ["route_id", "agency_id", "route_short_name", "route_long_name", "route_type",
         "lokal_is_suburban"],
        [used_routes[k] for k in sorted(used_routes)],
    )
    report.count("write", "routes", n)

    # calendar: weekday only, deliberately no Sunday service
    try:
        start = dt.datetime.strptime(version, "%Y%m%d").date()
    except ValueError:
        start = dt.date.today()
        report.warn(
            "write", "unparseable_source_version",
            f"version.txt={version!r}; feed_start_date set to today instead",
        )
    end = start + dt.timedelta(days=FEED_VALIDITY_DAYS)

    # How old the SOURCE is, which is the number nobody can argue with. The
    # feed's declared window is derived from an assumption (FEED_VALIDITY_DAYS);
    # this is derived from the archive's own stamp.
    source_age = (dt.date.today() - start).days
    report.count("write", "source_age_days", source_age)
    if source_age > SOURCE_AGE_WARN_DAYS:
        report.warn(
            "write", "source_timetable_is_old",
            f"the source timetable is dated {start.isoformat()}, {source_age} days "
            f"ago; the feed will still declare itself valid until "
            f"{end.isoformat()}. Run `make refetch` to check for a newer one",
        )
    # One calendar row per distinct running-day set present in the feed, so no
    # trip is forced into a service that does not match its note.
    day_sets = {t.attrs.weekday_days for t in all_trips}
    cal_rows = []
    for days in sorted(day_sets, key=lambda d: (-len(d), sorted(d))):
        row = {
            "service_id": service_id_for(days),
            "start_date": start.strftime("%Y%m%d"),
            "end_date": end.strftime("%Y%m%d"),
        }
        for idx, day_name in enumerate(DAY_NAMES):
            row[day_name] = int(idx in days)
        cal_rows.append(row)
    _write(
        out_dir / "calendar.txt",
        ["service_id", "monday", "tuesday", "wednesday", "thursday", "friday",
         "saturday", "sunday", "start_date", "end_date"],
        cal_rows,
    )
    report.count("write", "calendar_services", len(cal_rows))

    # trips + stop_times
    trip_rows, st_rows = [], []
    for t in sorted(all_trips, key=lambda x: (x.line_code, x.departure, x.trip_id)):
        rid = _route_id(t)
        # direction_id: 0 = along increasing station index on the owning line.
        direction = 0 if t.stops[-1].station_idx >= t.stops[0].station_idx else 1
        trip_rows.append(
            {
                "route_id": rid,
                "service_id": _service_id(t),
                "trip_id": t.trip_id,
                "trip_headsign": bare_station_name(t.destination).title(),
                "direction_id": direction,
                # extensions the router and UI use
                "lokal_train_number": t.train_number,
                # Which network this trip belongs to. The router shows it
                # rather than inferring it: a metro trip has no train number
                # and its service class is always the default "slow", so
                # without this a metro leg would read "train  , slow".
                "lokal_mode": "metro" if t.line_code in METRO_LINES else "suburban",
                "lokal_service_class": t.attrs.service_class,
                "lokal_is_ac": int(t.attrs.is_ac),
                "lokal_is_ladies_special": int(t.attrs.is_ladies_special),
                "lokal_car_count": t.attrs.car_count or "",
                "lokal_holiday_sensitive": int(t.attrs.holiday_sensitive),
                "lokal_through_running": int(t.attrs.through_running),
                "lokal_is_long_distance": int(t.attrs.is_long_distance),
                "lokal_runs_days": "".join(
                    DAY_NAMES[d][:2].upper() for d in sorted(t.attrs.runs_days)
                ),
                "lokal_lines": "|".join(t.lines_served),
                "lokal_pattern_raw": t.service_pattern_raw,
                "lokal_note_raw": t.note_raw,
            }
        )
        for i, s in enumerate(t.stops, start=1):
            # Suburban locals have negligible dwell and the source records one
            # time per call, so arrival == departure. Stated, not hidden.
            clock = gtfs_time(s.minutes)
            st_rows.append(
                {
                    "trip_id": t.trip_id,
                    "arrival_time": clock,
                    "departure_time": clock,
                    "stop_id": stop_id_for(s.station),
                    "stop_sequence": i,
                    "lokal_platform": s.platform,
                    "lokal_platform_side": s.side,
                }
            )
    n = _write(
        out_dir / "trips.txt",
        ["route_id", "service_id", "trip_id", "trip_headsign", "direction_id",
         "lokal_train_number", "lokal_mode", "lokal_service_class", "lokal_is_ac",
         "lokal_is_ladies_special", "lokal_car_count", "lokal_holiday_sensitive",
         "lokal_through_running", "lokal_is_long_distance", "lokal_runs_days",
         "lokal_lines", "lokal_pattern_raw", "lokal_note_raw"],
        trip_rows,
    )
    report.count("write", "trips", n)
    n = _write(
        out_dir / "stop_times.txt",
        ["trip_id", "arrival_time", "departure_time", "stop_id", "stop_sequence",
         "lokal_platform", "lokal_platform_side"],
        st_rows,
    )
    report.count("write", "stop_times", n)

    # transfers: minimum change time at every stop (type 2, same stop).
    # Phase 2 appends station-to-station footpaths to this file.
    overrides = load_transfer_minutes(Path(__file__).parent / "transfer_times.csv")
    unknown = set(overrides) - set(resolved)
    for name in sorted(unknown):
        report.warn(
            "write", "transfer_time_for_unknown_station",
            f"transfer_times.csv lists {name}, which is not a stop in this feed",
        )
    tr_rows = []
    for name in sorted(resolved):
        minutes = overrides.get(name, DEFAULT_TRANSFER_MINUTES)
        sid = stop_id_for(name)
        tr_rows.append(
            {
                "from_stop_id": sid,
                "to_stop_id": sid,
                "transfer_type": 2,  # 2 = a minimum time is required
                "min_transfer_time": minutes * 60,
                "lokal_source": "transfer_times.csv" if name in overrides else "default",
                "lokal_walk_metres": "",
                "lokal_hops": "",
            }
        )
    report.count("write", "transfers_same_station", len(tr_rows))

    # Phase 2 footpaths: walking connections between DIFFERENT nearby stations,
    # derived from the OSM walk graph by pipeline/build_footpaths.py. They are
    # read from a cached file rather than computed here because deriving them
    # needs a road-network download; the GTFS build stays fast and offline.
    known_ids = {stop_id_for(n) for n in resolved}
    footpaths = load_footpaths(footpaths_path)
    if not footpaths:
        report.warn(
            "write",
            "no_footpaths_available",
            "data/derived/footpaths.csv is missing; transfers.txt has "
            "same-station times only. Run `make footpaths`.",
        )
    for fp in footpaths:
        a, b = fp["from_stop_id"], fp["to_stop_id"]
        if a not in known_ids or b not in known_ids:
            # A footpath to a stop this feed does not contain means the two
            # artifacts are out of step; that must not pass silently.
            report.error(
                "write",
                "footpath_references_unknown_stop",
                f"{a} -> {b} but the feed has no such stop; rebuild footpaths",
            )
            continue
        tr_rows.append(
            {
                "from_stop_id": a,
                "to_stop_id": b,
                "transfer_type": 2,
                "min_transfer_time": int(fp["walk_seconds"]),
                "lokal_source": "footpath",
                "lokal_walk_metres": fp["walk_metres"],
                "lokal_hops": fp["hops"],
            }
        )
    report.count("write", "transfers_footpath", len(footpaths))

    # A mode nothing walks to is a mode nobody can reach.
    #
    # WHY THIS IS A HARD ERROR AND NOT A WARNING
    # Metro stops with no footpath to the suburban network make a feed that
    # still routes: metro-to-metro works, local-to-local works, every test
    # passes, and the stop count looks right. What it cannot do is the only
    # reason to add metro at all -- take a local to Andheri and change onto
    # Line 1. The two Andheris are 258 m apart and nothing connects them.
    #
    # That failure is invisible unless you go looking, so the build goes
    # looking. The fix is to re-derive footpaths over the NEW stop list:
    #     make walkgraph && make footpaths && make gtfs
    metro_stop_ids = {
        stop_id_for(n) for n in resolved if is_metro_station(n)}
    if metro_stop_ids:
        suburban_stop_ids = {
            stop_id_for(n) for n in resolved if not is_metro_station(n)}
        linked = metro_stops_linked_to_suburban(
            tr_rows, metro_stop_ids, suburban_stop_ids)
        report.count("write", "metro_stops_linked_to_suburban", len(linked))
        if not linked:
            report.error(
                "write",
                "metro_network_is_isolated",
                f"none of the {len(metro_stop_ids)} metro stops has a walking "
                "transfer to the suburban network, so no journey can change "
                "between them. Re-derive footpaths over the new stop list: "
                "`make walkgraph && make footpaths && make gtfs`",
            )

    n = _write(
        out_dir / "transfers.txt",
        ["from_stop_id", "to_stop_id", "transfer_type", "min_transfer_time",
         "lokal_source", "lokal_walk_metres", "lokal_hops"],
        tr_rows,
    )
    report.count("write", "transfers", n)

    _write(
        out_dir / "feed_info.txt",
        ["feed_publisher_name", "feed_publisher_url", "feed_lang", "feed_version",
         "feed_start_date", "feed_end_date", "feed_contact_url"],
        [
            {
                "feed_publisher_name": "Lokal (unofficial, educational)",
                "feed_publisher_url": FEED_URL,
                "feed_contact_url": FEED_URL,
                "feed_lang": "en",
                "feed_version": version,
                "feed_start_date": start.strftime("%Y%m%d"),
                "feed_end_date": end.strftime("%Y%m%d"),
            }
        ],
    )

    # cross-feed referential integrity: every stop_times row points at a stop
    stop_ids = {r["stop_id"] for r in stop_rows}
    trip_ids = {r["trip_id"] for r in trip_rows}
    for r in st_rows:
        if r["stop_id"] not in stop_ids:
            report.error("validate", "stop_times_orphan_stop", r["stop_id"])
        if r["trip_id"] not in trip_ids:
            report.error("validate", "stop_times_orphan_trip", r["trip_id"])
    for r in trip_rows:
        if r["route_id"] not in used_routes:
            report.error("validate", "trip_orphan_route", r["route_id"])

    return report


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description="Build the Lokal GTFS feed.")
    ap.add_argument("--force", action="store_true", help="re-download raw sources")
    ap.add_argument("--out", type=Path, default=sources.GTFS_DIR, help="output directory")
    ap.add_argument("--suggest-aliases", action="store_true",
                    help="print alias candidates for any unmatched station")
    ap.add_argument("--footpaths", type=Path, default=None,
                    help="footpaths CSV to merge into transfers.txt")
    ap.add_argument("-v", "--verbose", action="store_true")
    args = ap.parse_args(argv)

    logging.basicConfig(
        level=logging.DEBUG if args.verbose else logging.INFO,
        format="%(levelname)-7s %(name)s: %(message)s",
    )

    try:
        report = build(args.out, args.force, args.suggest_aliases,
                       footpaths_path=args.footpaths)
    except download.FetchError as exc:
        log.error("%s", exc)
        return 2

    text = report.render()
    print(text)
    # The build report is ours, not part of the feed. Writing it into the GTFS
    # directory made a validator treat it as an unknown file, which is fair:
    # a feed directory should contain a feed.
    reports = sources.REPO_ROOT / "data" / "reports"
    reports.mkdir(parents=True, exist_ok=True)
    (reports / "gtfs_build.txt").write_text(text + "\n", encoding="utf-8")
    (reports / "gtfs_build.json").write_text(report.to_json() + "\n", encoding="utf-8")

    if not report.ok:
        log.error("build FAILED with %d error(s); see the report above", len(report.errors))
        return 1
    log.info("GTFS feed written to %s", args.out)
    return 0


if __name__ == "__main__":
    sys.exit(main())
