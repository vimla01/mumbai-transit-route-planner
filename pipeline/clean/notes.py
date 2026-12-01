"""Turn the source's free-text service fields into structured attributes.

The source gives two strings per train:

  service_pattern  "S" | "F" | "SF" | "F*" | "F-Adh" | "F-Bo-Bhy-Vs-Vr" | ...
  note             "AC, Not on Sunday, (BO PF2)" | "15 CAR" | "Ladies Spl." | ...

WHY parse rather than pass through: routing needs to know that a train is fast
(it skips stops, so it is a different route), and a passenger needs to know it
is AC or ladies-only *before* boarding. But the strings are human notes, not a
schema: 63 distinct note values on Western alone, with inconsistent spelling
("Not on Sunday & Holiday", "...and Holidays", "...& Holiday." with a full
stop). So we match deliberately loose patterns and -- this is the important
part -- we COUNT anything we did not recognise and report it, so an unparsed
note becomes a visible warning instead of a silently dropped attribute.
"""
from __future__ import annotations

import re
from dataclasses import dataclass

#: Service class, which determines the GTFS route a trip belongs to.
SLOW, FAST, SEMI_FAST = "slow", "fast", "semi_fast"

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
        # Six Western trains ship an empty pattern. Slow is the safe default
        # (it claims fewer skipped stops than the data supports), but the
        # caller is told it was a guess.
        return SLOW, False
    head = m.group(1).upper()
    return {"S": SLOW, "F": FAST, "SF": SEMI_FAST}[head], True


# -- note ------------------------------------------------------------------
_AC = re.compile(r"\bAC\b")
_LADIES = re.compile(r"\bLADIES\b")
_CARS = re.compile(r"\b(\d{1,2})\s*CAR\b")
_PLATFORM_HINT = re.compile(r"\(([A-Z]{2,4})\s*PF\s*([0-9A-Z]+)\)")
# "Not on Sunday", "...and Holiday", "...& Holidays", with or without a full stop.
_NOT_SUNDAY = re.compile(r"NOT\s+ON\s+SUNDAY")
_NOT_SATURDAY = re.compile(r"NOT\s+ON\s+SATURDAY")
_HOLIDAY = re.compile(r"HOLIDAY")
#: Through-running markers: this train continues onto another line.
_THROUGH = re.compile(r"\b(HARBOUR|BORIVALI TRAIN)\b|\b(FROM|TO)\s+THANE\b")


@dataclass(frozen=True)
class ServiceAttributes:
    """Everything we could extract about one train's service."""

    service_class: str  # slow | fast | semi_fast
    is_ac: bool
    is_ladies_special: bool
    car_count: int | None  # 12 or 15 where stated, else None
    runs_sunday: bool
    runs_saturday: bool
    holiday_sensitive: bool  # note mentions holidays; we cannot model which
    through_running: bool
    platform_hints: tuple[tuple[str, str], ...]  # (station abbrev, platform)
    pattern_recognised: bool
    unparsed_fragments: tuple[str, ...]


#: Note fragments we understand but which carry no routing meaning. Listing
#: them explicitly keeps them out of `unparsed_fragments`, so that field stays
#: a genuine "we did not understand this" signal.
_KNOWN_NOISE = (
    "GENERAL ON SATURDAY AND SUNDAY",
    "GENERAL ON SUNDAY",
    "SUNDAY GENERAL",
    "3 COACHES FOR LADIES FROM KALYAN END",
    "3 COACHES FOR LADIES FROM KASARA END",
    "3 COACHES FOR LADIES FROM CSMT END",
    "3 COACHES FOR LADIES FROM THANE END",
    "ONLY PASS HOLDERS ALLOWED",
    "FLYING RANEE",
    "BORIVALI TRAIN",
    "HARBOUR",
    "FROM THANE",
    "TO THANE",
    "LADIES SPL",
    "LADIES SPECIAL",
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
    """
    upper = (note or "").upper()
    service_class, recognised = classify_pattern(service_pattern)

    cars = _CARS.search(upper)
    hints = tuple((m.group(1), m.group(2)) for m in _PLATFORM_HINT.finditer(upper))

    not_sunday = bool(_NOT_SUNDAY.search(upper))
    not_saturday = bool(_NOT_SATURDAY.search(upper))

    # Work out which comma-separated fragments we failed to account for.
    unparsed: list[str] = []
    for frag in (f.strip(" .") for f in upper.split(",")):
        if not frag:
            continue
        if _AC.fullmatch(frag) or _CARS.fullmatch(frag) or _PLATFORM_HINT.fullmatch(frag):
            continue
        if _NOT_SUNDAY.search(frag) or _NOT_SATURDAY.search(frag):
            continue
        if any(known in frag for known in _KNOWN_NOISE):
            continue
        unparsed.append(frag)

    return ServiceAttributes(
        service_class=service_class,
        is_ac=bool(_AC.search(upper)),
        is_ladies_special=bool(_LADIES.search(upper)),
        car_count=int(cars.group(1)) if cars else None,
        runs_sunday=not not_sunday,
        runs_saturday=not not_saturday,
        holiday_sensitive=bool(_HOLIDAY.search(upper)),
        through_running=bool(_THROUGH.search(upper)),
        platform_hints=hints,
        pattern_recognised=recognised,
        unparsed_fragments=tuple(unparsed),
    )
