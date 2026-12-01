"""Turn the source's free-text service fields into structured attributes.

The source gives two strings per train:

  service_pattern  "S" | "F" | "SF" | "F*" | "F-Adh" | "F-Bo-Bhy-Vs-Vr" | ...
  note             "AC, Not on Sunday, (BO PF2)" | "15 CAR" | "Ladies Spl." | ...

WHY parse rather than pass through: routing needs to know a train is fast (it
skips stops, so it is effectively a different route), a passenger needs to know
it is AC or ladies-only *before* boarding, and we must not serve a Sunday-only
train on a Tuesday. But these strings are human notes, not a schema -- 63
distinct note values on Western alone, with inconsistent spelling ("Not on
Sunday & Holiday", "...and Holidays", "...& Holiday." with a full stop).

So we match deliberately loose patterns and -- the important part -- we COUNT
every fragment we did not recognise and report it, so an unparsed note becomes
a visible warning instead of a silently dropped attribute. That is how the
"Sunday Only" train and the long-distance expresses below were found.
"""
from __future__ import annotations

import re
from dataclasses import dataclass

#: Service class, which determines the GTFS route a trip belongs to.
SLOW, FAST, SEMI_FAST = "slow", "fast", "semi_fast"

#: Day indices follow datetime.date.weekday(): Monday is 0, Sunday is 6.
MONDAY, SATURDAY, SUNDAY = 0, 5, 6
ALL_DAYS = frozenset(range(7))
DAY_ABBR = ("MO", "TU", "WE", "TH", "FR", "SA", "SU")
DAY_NAMES = (
    "monday", "tuesday", "wednesday", "thursday", "friday", "saturday", "sunday",
)
#: How each day is spelled in the notes, longest-first so "SATURDAY" is not
#: shadowed by a shorter token while scanning.
_DAY_WORDS = {
    "MONDAY": 0, "TUESDAY": 1, "WEDNESDAY": 2, "THURSDAY": 3,
    "FRIDAY": 4, "SATURDAY": 5, "SUNDAY": 6,
}

# -- service_pattern --------------------------------------------------------
# "S" slow (stops everywhere). "F" fast (skips stops). "SF" semi-fast.
# A trailing "*" and any "-..." suffix are halt qualifiers describing WHICH
# stops a fast train still makes ("F-Adh" = fast, but calls at Andheri). The
# actual halts come from the stop records, so for classification we only need
# the leading letters.
_PATTERN_HEAD = re.compile(r"^\s*(SF|S|F)\s*\*?", re.IGNORECASE)


def classify_pattern(service_pattern: str) -> tuple[str, bool]:
    """-> (service class, recognised?).

    >>> classify_pattern("S")
    ('slow', True)
    >>> classify_pattern("F-Bo-Bhy-Vs-Vr")
    ('fast', True)
    >>> classify_pattern("SF*-Vik-Mul")
    ('semi_fast', True)
    >>> classify_pattern("")
    ('slow', False)
    """
    m = _PATTERN_HEAD.match(service_pattern or "")
    if not m:
        # A handful of Western trains ship an empty pattern. Slow is the safe
        # default -- it claims fewer skipped stops than the data supports --
        # but the caller is told it was a guess.
        return SLOW, False
    head = m.group(1).upper()
    return {"S": SLOW, "F": FAST, "SF": SEMI_FAST}[head], True


# -- note ------------------------------------------------------------------
_AC = re.compile(r"\bAC\b")
_LADIES = re.compile(r"\bLADIES\b")
_CARS = re.compile(r"\b(\d{1,2})\s*CARS?\b")
_PLATFORM_HINT = re.compile(r"\(?\b([A-Z]{2,4})\s*PF\s*([0-9A-Z]+)\b\)?")
_HOLIDAY = re.compile(r"HOLIDAY")
#: Through-running markers: this train continues onto another line.
_THROUGH = re.compile(r"\b(HARBOUR|BORIVALI TRAIN)\b|\b(FROM|TO)\s+THANE\b")

#: "Not on Sunday", "Not on Thursday & Friday", "Not on Saturday and Sunday".
_NOT_ON = re.compile(r"NOT\s+ON\s+([A-Z &,]+?)(?:$|,|\.)")
#: "Sunday Only", "Only on Sunday".
_ONLY_TRAILING = re.compile(r"\b([A-Z]+DAY)\s+ONLY\b")
_ONLY_LEADING = re.compile(r"\bONLY\s+ON\s+([A-Z &,]+?)(?:$|,|\.)")

#: Long-distance / non-suburban services that Mobond lists inside the Western
#: index: expresses, MEMUs, shuttles and passenger trains. They call at
#: suburban stations but are not local services, and some require a
#: reservation, so they must be distinguishable. NB "SPL" is deliberately
#: paired with a negative lookahead for LADIES, because "Ladies Spl." is a
#: suburban local.
_LONG_DISTANCE = re.compile(
    r"\b(EXP|EXPRESS|MEMU|SHUTTLE|PASSENGER|DEMU)\b|\bFLYING RANEE\b"
)
_SPECIAL = re.compile(r"\bSPL\b")


def _days_in(text: str) -> set[int]:
    """Day indices named in a fragment like 'SATURDAY AND SUNDAY'."""
    return {idx for word, idx in _DAY_WORDS.items() if re.search(rf"\b{word}\b", text)}


def parse_days(note_upper: str) -> tuple[frozenset[int], bool]:
    """Which days a train runs, from its note. -> (days, any_restriction_found)

    Negative restrictions subtract; a positive "X only" replaces the whole set.

    >>> sorted(parse_days("NOT ON SUNDAY")[0])
    [0, 1, 2, 3, 4, 5]
    >>> sorted(parse_days("NOT ON SATURDAY AND SUNDAY")[0])
    [0, 1, 2, 3, 4]
    >>> sorted(parse_days("SUNDAY ONLY, (BO PF2)")[0])
    [6]
    >>> sorted(parse_days("NOT ON THURSDAY & FRIDAY")[0])
    [0, 1, 2, 5, 6]
    >>> parse_days("")[1]
    False
    """
    # A positive restriction is absolute, so it is checked first.
    for pattern in (_ONLY_TRAILING, _ONLY_LEADING):
        m = pattern.search(note_upper)
        if m:
            only = _days_in(m.group(1))
            if only:
                return frozenset(only), True

    days = set(ALL_DAYS)
    found = False
    for m in _NOT_ON.finditer(note_upper):
        excluded = _days_in(m.group(1))
        if excluded:
            days -= excluded
            found = True
    return frozenset(days), found


@dataclass(frozen=True)
class ServiceAttributes:
    """Everything we could extract about one train's service."""

    service_class: str  # slow | fast | semi_fast
    is_ac: bool
    is_ladies_special: bool
    car_count: int | None  # 12 or 15 where stated, else None
    runs_days: frozenset[int]  # Monday=0 .. Sunday=6
    holiday_sensitive: bool  # note mentions holidays; we cannot model which
    through_running: bool
    is_long_distance: bool  # express/MEMU/shuttle, not a suburban local
    platform_hints: tuple[tuple[str, str], ...]
    pattern_recognised: bool
    day_restriction_found: bool
    unparsed_fragments: tuple[str, ...]

    @property
    def runs_sunday(self) -> bool:
        return SUNDAY in self.runs_days

    @property
    def runs_saturday(self) -> bool:
        return SATURDAY in self.runs_days

    @property
    def weekday_days(self) -> frozenset[int]:
        """The days this train runs, excluding Sunday.

        Phase 1 emits no Sunday service: the source's day information is free
        text, and a Sunday timetable derived by subtracting "not on Sunday"
        trains would look plausible and be wrong, because the railways publish
        a genuinely different Sunday schedule.
        """
        return frozenset(self.runs_days - {SUNDAY})


#: Note fragments we understand but which carry no routing meaning. Listing
#: them explicitly keeps them out of `unparsed_fragments`, so that field stays
#: a genuine "we did not understand this" signal.
_KNOWN_NOISE = (
    "GENERAL ON SATURDAY AND SUNDAY",
    "GENERAL ON SUNDAY",
    "SUNDAY GENERAL",
    "COACHES FOR LADIES",
    "ONLY PASS HOLDERS ALLOWED",
    "LADIES SPL",
    "LADIES SPECIAL",
    "HARBOUR",
    "BORIVALI TRAIN",
    "FROM THANE",
    "TO THANE",
)


def parse_note(note: str, service_pattern: str) -> ServiceAttributes:
    """Extract structured attributes from one train's pattern + note.

    >>> a = parse_note("AC, Not on Sunday, (BO PF2)", "F")
    >>> a.is_ac, a.runs_sunday, a.service_class
    (True, False, 'fast')
    >>> parse_note("15 CAR, Not on Sunday", "S").car_count
    15
    >>> parse_note("", "S").runs_sunday
    True
    >>> sorted(parse_note("Sunday Only, (BO PF2)", "S").weekday_days)
    []
    >>> parse_note("Nandurbar - Mumbai Exp", "F").is_long_distance
    True
    >>> parse_note("Ladies Spl, Not on Sunday & Holiday", "S").is_long_distance
    False
    """
    upper = (note or "").upper()
    service_class, recognised = classify_pattern(service_pattern)

    cars = _CARS.search(upper)
    hints = tuple((m.group(1), m.group(2)) for m in _PLATFORM_HINT.finditer(upper))
    days, restriction = parse_days(upper)

    long_distance = bool(_LONG_DISTANCE.search(upper)) or (
        bool(_SPECIAL.search(upper)) and not _LADIES.search(upper)
    )

    # Work out which comma-separated fragments we failed to account for.
    unparsed: list[str] = []
    for frag in (f.strip(" .") for f in upper.split(",")):
        if not frag:
            continue
        if _AC.fullmatch(frag) or _CARS.fullmatch(frag) or _PLATFORM_HINT.fullmatch(frag):
            continue
        if _NOT_ON.search(frag) or _ONLY_TRAILING.search(frag) or _ONLY_LEADING.search(frag):
            continue
        if _LONG_DISTANCE.search(frag) or _SPECIAL.search(frag):
            continue  # recognised as a long-distance service name
        if any(known in frag for known in _KNOWN_NOISE):
            continue
        unparsed.append(frag)

    return ServiceAttributes(
        service_class=service_class,
        is_ac=bool(_AC.search(upper)),
        is_ladies_special=bool(_LADIES.search(upper)),
        car_count=int(cars.group(1)) if cars else None,
        runs_days=days,
        holiday_sensitive=bool(_HOLIDAY.search(upper)),
        through_running=bool(_THROUGH.search(upper)),
        is_long_distance=long_distance,
        platform_hints=hints,
        pattern_recognised=recognised,
        day_restriction_found=restriction,
        unparsed_fragments=tuple(unparsed),
    )


def service_id_for(days: frozenset[int]) -> str:
    """Deterministic, readable calendar service_id for a set of days.

    >>> service_id_for(frozenset({0,1,2,3,4}))
    'MO-TU-WE-TH-FR'
    >>> service_id_for(frozenset({0,1,2,3,4,5}))
    'MO-TU-WE-TH-FR-SA'
    """
    return "-".join(DAY_ABBR[d] for d in sorted(days))
