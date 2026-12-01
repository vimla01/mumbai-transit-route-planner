"""Assemble decoded stop records into trips, in GTFS shape.

Three non-obvious transformations happen here, each one verified against the
data (docs/DATA_SOURCES.md §4):

1. TRANSPOSE. The source stores the day station-by-station; GTFS stores it
   trip-by-trip. We group records by train and order them along the line.

   Ordering uses the CLOCK, not the station's position in the line's index.
   WHY: index order looks tempting -- the index is laid out along the line --
   but it is wrong on branches. The Harbour index concatenates two branches
   that meet at Vadala Road (index 7): 8..17 run out to Goregaon, 18..34 down
   to Panvel. Train 98902 runs Goregaon(17) -> Vadala Road(7) -> GTB Nagar(18)
   -> Panvel(34), so its index sequence falls and then rises. Sorting by index
   would interleave the two halves and produce a trip that teleports.

   The clock is reliable within a service day; its one failure is the midnight
   wrap below, which we detect from the size of the gap rather than assuming
   anything about geography.

2. UN-WRAP MIDNIGHT. No stored time is ever >= 1440: a train running
   23:58 -> 01:40 is stored as 1438 then 100. Once the stops are in travel
   order, any drop in time means a day boundary was crossed, so we add 1440
   and keep going. GTFS wants exactly this ("25:40:00"), because a feed that
   wrapped would make the trip appear to travel backwards in time and any
   router would reject or mis-order it.

   This was checked exhaustively: all 115 core trains whose clock order
   disagrees with their travel order are midnight crossers, and every one
   becomes monotonic after this step. So a remaining violation is a real
   defect and we fail the build on it.

3. JOIN THROUGH SERVICES. 186 official train numbers appear on two lines.
   Train 98702 is listed as GOREGAON->MAHIM JN on Western (note "HARBOUR") and
   GOREGAON->CSMT on Harbour: one physical train, written down twice so it
   shows on both lines' station boards. Emitting both would create a phantom
   trip and let the router "transfer" at Mahim Jn from a train to itself --
   a bug the TD-Dijkstra oracle could never catch, since both algorithms would
   read the same wrong feed. So we merge by train number.
"""
from __future__ import annotations

import logging
from dataclasses import dataclass, field

from ..mumbaidb import LineData, Stop, TrainDef
from .notes import ServiceAttributes, parse_note

log = logging.getLogger("lokal.pipeline.trips")

MINUTES_PER_DAY = 1440

#: A gap this large between consecutive calls means the stops were sorted
#: across a midnight wrap, not that a train waited. The longest real gap
#: between calls on these lines is a few minutes; a wrapped trip shows a gap of
#: roughly a full day, so anything in between is comfortably separated.
WRAP_GAP_MINUTES = 240


@dataclass
class TripStop:
    station: str
    #: Minutes since midnight of the service day; may exceed 1440 after
    #: un-wrapping, which is what GTFS's "25:40:00" encodes.
    minutes: int
    platform: str
    side: str
    station_idx: int


@dataclass
class Trip:
    trip_id: str
    train_number: str
    line_code: str  # the line that owns the longest leg of this trip
    lines_served: list[str]  # every line this train appears on
    origin: str
    destination: str
    attrs: ServiceAttributes
    stops: list[TripStop] = field(default_factory=list)
    service_pattern_raw: str = ""
    note_raw: str = ""

    @property
    def departure(self) -> int:
        return self.stops[0].minutes

    @property
    def arrival(self) -> int:
        return self.stops[-1].minutes

    @property
    def crosses_midnight(self) -> bool:
        return self.arrival >= MINUTES_PER_DAY


def _travel_order(stops: list[Stop]) -> list[Stop]:
    """Put one train's calls into travel order using their times.

    Sorting by time is correct except when the trip crosses midnight, because
    then the small hours sort to the front. We find the largest gap between
    consecutive calls: on a wrapped trip that gap is the ~22 hours between the
    last call before midnight and the first one after, so rotating to start
    just after it recovers the true order.
    """
    ordered = sorted(stops, key=lambda s: (s.minutes, s.station_idx))
    if len(ordered) < 3:
        return ordered
    gap, at = max(
        (ordered[i + 1].minutes - ordered[i].minutes, i) for i in range(len(ordered) - 1)
    )
    if gap >= WRAP_GAP_MINUTES:
        ordered = ordered[at + 1 :] + ordered[: at + 1]
    return ordered


def _unwrap(minutes_in_travel_order: list[int]) -> list[int]:
    """Add a day's worth of minutes each time the clock goes backwards.

    >>> _unwrap([1438, 1450, 10, 100])
    [1438, 1450, 1450, 1540]
    >>> _unwrap([540, 545, 600])
    [540, 545, 600]
    """
    out: list[int] = []
    added = 0
    for m in minutes_in_travel_order:
        value = m + added
        if out and value < out[-1]:
            added += MINUTES_PER_DAY
            value = m + added
        out.append(value)
    return out


def build_line_trips(line: LineData, report=None) -> list[Trip]:
    """Group one line's stop records into trips, ordered and un-wrapped."""
    by_train: dict[int, list[Stop]] = {}
    for st in line.stops:
        by_train.setdefault(st.train_seq, []).append(st)

    trains = line.trains_by_seq
    trips: list[Trip] = []

    for seq, stops in sorted(by_train.items()):
        train: TrainDef | None = trains.get(seq)
        if train is None:  # decoder already warned; nothing sane to emit
            continue

        if len(stops) < 2:
            if report:
                report.warn(
                    "trips",
                    "trip_with_fewer_than_two_stops",
                    f"{line.code} train {train.number or seq} has {len(stops)} stop(s); dropped",
                )
            continue

        ordered = _travel_order(stops)

        # A station appearing twice in one train would make ordering ambiguous.
        seen: set[str] = set()
        deduped: list[Stop] = []
        for s in ordered:
            if s.station in seen:
                if report:
                    report.warn(
                        "trips",
                        "duplicate_station_in_trip",
                        f"{line.code} train {train.number or seq} calls at {s.station} twice",
                    )
                continue
            seen.add(s.station)
            deduped.append(s)

        times = _unwrap([s.minutes for s in deduped])
        attrs = parse_note(train.note, train.service_pattern)

        if report:
            if not attrs.pattern_recognised:
                report.warn(
                    "trips",
                    "unrecognised_service_pattern",
                    f"{line.code} train {train.number or seq}: pattern "
                    f"{train.service_pattern!r} -> defaulted to slow",
                )
            for frag in attrs.unparsed_fragments:
                report.warn(
                    "trips", "unparsed_note_fragment",
                    f"{line.code} train {train.number or seq}: {frag!r}",
                )

        trips.append(
            Trip(
                trip_id=train.number or f"{line.code}-{seq}",
                train_number=train.number,
                line_code=line.code,
                lines_served=[line.code],
                origin=deduped[0].station,
                destination=deduped[-1].station,
                attrs=attrs,
                stops=[
                    TripStop(
                        station=s.station,
                        minutes=t,
                        platform=s.platform,
                        side=s.side,
                        station_idx=s.station_idx,
                    )
                    for s, t in zip(deduped, times)
                ],
                service_pattern_raw=train.service_pattern,
                note_raw=train.note,
            )
        )
    return trips


def _merge_pair(a: Trip, b: Trip, report=None) -> Trip:
    """Merge two listings of the same physical train into one trip.

    The longer listing is the complete run; the shorter one is normally a strict
    subset kept for the other line's station boards. We verify that wherever
    both list the same station they agree on the time, and warn if not.
    """
    long_, short = (a, b) if len(a.stops) >= len(b.stops) else (b, a)
    long_times = {s.station: s.minutes for s in long_.stops}

    extra: list[TripStop] = []
    for s in short.stops:
        if s.station in long_times:
            if long_times[s.station] != s.minutes and report:
                report.warn(
                    "trips",
                    "through_service_time_mismatch",
                    f"train {long_.train_number} at {s.station}: "
                    f"{long_.line_code}={long_times[s.station]}m vs "
                    f"{short.line_code}={s.minutes}m",
                )
        else:
            extra.append(s)

    stops = long_.stops
    if extra:
        # Not a strict subset. Splice the extra calls in by time and re-check
        # monotonicity, rather than assuming either listing is complete.
        if report:
            report.warn(
                "trips",
                "through_service_not_a_subset",
                f"train {long_.train_number}: {short.line_code} adds "
                f"{len(extra)} stop(s) absent from {long_.line_code}",
            )
        stops = sorted(long_.stops + extra, key=lambda s: s.minutes)

    merged = Trip(
        trip_id=long_.trip_id,
        train_number=long_.train_number,
        line_code=long_.line_code,
        lines_served=sorted(set(long_.lines_served) | set(short.lines_served)),
        origin=stops[0].station,
        destination=stops[-1].station,
        # Keep the longer listing's attributes, but let either listing's
        # restrictions apply: if one says "not on Sunday", the train does not
        # run on Sunday.
        attrs=ServiceAttributes(
            service_class=long_.attrs.service_class,
            is_ac=long_.attrs.is_ac or short.attrs.is_ac,
            is_ladies_special=long_.attrs.is_ladies_special or short.attrs.is_ladies_special,
            car_count=long_.attrs.car_count or short.attrs.car_count,
            # Either listing's day restriction applies: if one half says the
            # train does not run on Sunday, the train does not run on Sunday.
            runs_days=long_.attrs.runs_days & short.attrs.runs_days,
            holiday_sensitive=long_.attrs.holiday_sensitive or short.attrs.holiday_sensitive,
            through_running=True,
            is_long_distance=long_.attrs.is_long_distance or short.attrs.is_long_distance,
            platform_hints=long_.attrs.platform_hints,
            pattern_recognised=long_.attrs.pattern_recognised,
            day_restriction_found=long_.attrs.day_restriction_found
            or short.attrs.day_restriction_found,
            unparsed_fragments=long_.attrs.unparsed_fragments,
        ),
        stops=stops,
        service_pattern_raw=long_.service_pattern_raw,
        note_raw=long_.note_raw,
    )
    return merged


def join_through_services(trips: list[Trip], report=None) -> list[Trip]:
    """Collapse trips that share an official train number into one trip each."""
    numbered: dict[str, list[Trip]] = {}
    unnumbered: list[Trip] = []
    for t in trips:
        if t.train_number:
            numbered.setdefault(t.train_number, []).append(t)
        else:
            unnumbered.append(t)

    out: list[Trip] = list(unnumbered)
    merged_count = 0
    for number, group in numbered.items():
        if len(group) == 1:
            out.append(group[0])
            continue
        if len({t.line_code for t in group}) == 1:
            # Same number twice on ONE line is a data defect, not a through
            # service -- we cannot tell which is real, so fail loudly.
            if report:
                report.error(
                    "trips",
                    "duplicate_train_number_same_line",
                    f"train {number} appears {len(group)} times on line "
                    f"{group[0].line_code}",
                )
            out.append(max(group, key=lambda t: len(t.stops)))
            continue
        current = group[0]
        for other in group[1:]:
            current = _merge_pair(current, other, report)
        merged_count += 1
        out.append(current)

    if report:
        report.count("trips", "through_services_merged", merged_count)
    log.info("merged %d through services", merged_count)
    return out


def validate_trips(trips: list[Trip], report=None) -> None:
    """Our own correctness gates. Anything here makes the feed unusable."""
    seen_ids: set[str] = set()
    for t in trips:
        if t.trip_id in seen_ids:
            report.error("validate", "duplicate_trip_id", f"{t.trip_id}")
        seen_ids.add(t.trip_id)

        if len(t.stops) < 2:
            report.error("validate", "trip_too_short", f"{t.trip_id} has {len(t.stops)} stop(s)")
            continue

        # Monotonic non-decreasing times. After un-wrapping, a violation means
        # our travel-order assumption failed for this train.
        for prev, nxt in zip(t.stops, t.stops[1:]):
            if nxt.minutes < prev.minutes:
                report.error(
                    "validate",
                    "non_monotonic_stop_times",
                    f"{t.trip_id}: {prev.station} {prev.minutes}m -> "
                    f"{nxt.station} {nxt.minutes}m",
                )
                break

        # A suburban trip that claims to take more than 8 hours is wrong; the
        # longest real run (CSMT-Khopoli / Churchgate-Dahanu) is well under 5.
        duration = t.arrival - t.departure
        if duration > 8 * 60:
            report.error(
                "validate",
                "implausible_trip_duration",
                f"{t.trip_id} {t.origin}->{t.destination} lasts {duration} min",
            )
        if duration <= 0:
            report.error(
                "validate", "non_positive_duration", f"{t.trip_id} lasts {duration} min"
            )
