"""Decode the bus half of `mumbaidb.zip`.

The archive carries two unrelated formats. `local/<LINE>/` holds suburban rail
as an `index` plus one binary file per station, which `mumbaidb.py` decodes.
`bus/<OPERATOR>/` holds three flat files instead, and nothing in the project
read them until Phase 9 asked whether BEST buses could be routed.

    bus/BEST/EN_b1    routes:   "1(Up),0,0,1,2,2,3,..."  stop indices into b2
    bus/BEST/EN_b2    stops:    "MAHIM CHURCH/ BUS STATION:MAHIM (W)"
    bus/BEST/EN_b3    times:    [index][per-route JSON blobs]

All three are stored as the **bitwise complement** of UTF-8: every byte is
`255 - b`. That is obfuscation, not encryption, and it is the only thing
standing between the file and `cat`. EN_b3's index is plain big-endian binary
and is NOT complemented; only the blobs it points at are.

WHAT THIS CANNOT DO, AND WHY IT MATTERS
`EN_b3` gives one clock time per trip -- when the bus leaves its first stop --
and nothing else. No arrival at the terminus, no time at any intermediate
stop, no running time. A route with 43 stops yields 43 ordered names and a
single departure. Building GTFS `stop_times` from that means inventing the
other 42 times, which the project forbids, so this module exists to REPORT the
shape of the data rather than to feed the build. See docs/DATA_SOURCES.md §13.
"""

from __future__ import annotations

import json
import re
import struct
import zipfile
from dataclasses import dataclass, field

#: Operators in the archive that serve the Mumbai metropolitan region. The
#: archive also ships KMT (Kolhapur), PUNE and an empty DELHI tree; they are
#: real data but another city's, so they are not listed here.
MUMBAI_OPERATORS = {
    "BEST": "Brihanmumbai Electric Supply & Transport",
    "TMT": "Thane Municipal Transport",
    "NMMT": "Navi Mumbai Municipal Transport",
    "KDMT": "Kalyan-Dombivli Municipal Transport",
    "MBMT": "Mira-Bhayandar Municipal Transport",
    "VVMT": "Vasai-Virar Municipal Transport",
}

#: A clock time as the blobs write it: "04:20 AM".
TIME_RE = re.compile(r"\b(\d{1,2}):(\d{2})\s*([AP])M\b")


class BusDBError(Exception):
    """The archive is not shaped the way this decoder expects."""


def deobfuscate(raw: bytes) -> bytes:
    """Undo the archive's byte complement.

    Its own inverse: applying it twice returns the input. Kept as a named
    function rather than inlined so the tests can say what is being asserted.
    """
    return bytes(255 - b for b in raw)


@dataclass(frozen=True)
class BusStop:
    name: str       #: "MAHIM CHURCH/ BUS STATION"
    area: str       #: "MAHIM (W)"

    @property
    def full(self) -> str:
        return f"{self.name}:{self.area}" if self.area else self.name


@dataclass
class BusRoute:
    name: str              #: "1(Up)"
    stop_indices: list[int]
    departures: list[int] = field(default_factory=list)   #: seconds after midnight

    @property
    def number(self) -> str:
        """"1(Up)" -> "1". The direction is a suffix, not part of the number."""
        return self.name.rsplit("(", 1)[0] if self.name.endswith(")") else self.name


@dataclass
class OperatorData:
    code: str
    stops: list[BusStop]
    routes: list[BusRoute]

    @property
    def trips(self) -> int:
        return sum(len(r.departures) for r in self.routes)


def parse_stops(raw: bytes) -> list[BusStop]:
    """EN_b2 -> one stop per line, "NAME:AREA".

    The name may itself contain colons -- "COLABA DEPOT:ELECTRIC HOUSE:COLABA"
    is one stop -- so the split is on the LAST colon, not the first.
    """
    out = []
    for line in deobfuscate(raw).decode("utf-8", "replace").splitlines():
        if not line.strip():
            continue
        name, sep, area = line.rpartition(":")
        out.append(BusStop(name, area) if sep else BusStop(line, ""))
    return out


def parse_routes(raw: bytes, stop_count: int) -> list[BusRoute]:
    """EN_b1 -> "NAME,idx,idx,..." with indices into the EN_b2 stop list.

    An index outside that list means the two files disagree about the
    operator, which is a corrupt archive rather than a route we can skip, so
    it raises instead of dropping the route quietly.
    """
    routes = []
    for line in deobfuscate(raw).decode("utf-8", "replace").splitlines():
        if not line.strip():
            continue
        name, _, rest = line.partition(",")
        idx = [int(tok) for tok in rest.split(",") if tok.strip()]
        for i in idx:
            if not 0 <= i < stop_count:
                raise BusDBError(
                    f"route {name!r} refers to stop index {i}, but the stop "
                    f"file has {stop_count} entries")
        routes.append(BusRoute(name, idx))
    return routes


def parse_time_index(raw: bytes) -> tuple[list[tuple[str, int]], int]:
    """EN_b3's header -> ([(route name, blob offset)], where the blobs start).

    Layout: a uint32 giving the index length, then repeated
    `uint32 name_length | name | uint32 offset`. Offsets are relative to the
    end of the index. This part is NOT complemented -- only the blobs are.
    """
    if len(raw) < 4:
        raise BusDBError("time file is too short to hold an index length")
    (index_len,) = struct.unpack_from(">I", raw, 0)
    end = index_len + 8
    if not 8 <= end <= len(raw):
        raise BusDBError(f"index length {index_len} does not fit in {len(raw)} bytes")

    entries, off = [], 4
    while off < end - 4:
        (n,) = struct.unpack_from(">I", raw, off)
        off += 4
        if n == 0 or off + n + 4 > end:
            raise BusDBError(f"index entry at byte {off} has implausible length {n}")
        name = raw[off:off + n].decode("ascii", "replace")
        off += n
        (blob_off,) = struct.unpack_from(">I", raw, off)
        off += 4
        entries.append((name, blob_off))
    return entries, end


def parse_departures(blob: bytes) -> list[int]:
    """One route's JSON blob -> departure times, seconds after midnight.

    The blob is `{"time_text": "04:20 AM A - B\\n\\n05:00 AM A - B\\n\\n"}`,
    one line per trip, and is followed by a few bytes of padding that are not
    JSON -- hence the trim to the last closing brace.

    Each line carries exactly ONE time. That is the finding this whole module
    exists to make checkable: see the module docstring.
    """
    text = deobfuscate(blob).decode("utf-8", "replace")
    close = text.rfind("}")
    if close < 0:
        raise BusDBError("blob contains no JSON object")
    body = json.loads(text[:close + 1]).get("time_text", "")

    out = []
    for line in body.split("\n"):
        if not line.strip():
            continue
        m = TIME_RE.search(line)
        if not m:
            continue
        hour, minute, half = int(m.group(1)), int(m.group(2)), m.group(3)
        hour = hour % 12 + (12 if half == "P" else 0)
        out.append(hour * 3600 + minute * 60)
    return out


def times_per_trip_line(blob: bytes) -> list[int]:
    """How many clock times each trip line carries.

    Separate from parse_departures because it answers the question that
    decides whether buses are routable at all. A line with one time gives a
    departure and nothing else; a line with two or more would give a running
    time, from which intermediate stops could at least be interpolated.
    """
    text = deobfuscate(blob).decode("utf-8", "replace")
    close = text.rfind("}")
    if close < 0:
        raise BusDBError("blob contains no JSON object")
    body = json.loads(text[:close + 1]).get("time_text", "")
    return [len(TIME_RE.findall(line)) for line in body.split("\n") if line.strip()]


def decode_operator(zf: zipfile.ZipFile, code: str) -> OperatorData:
    """Read one `bus/<CODE>/` tree out of an open archive."""
    try:
        b1 = zf.read(f"bus/{code}/EN_b1")
        b2 = zf.read(f"bus/{code}/EN_b2")
        b3 = zf.read(f"bus/{code}/EN_b3")
    except KeyError as exc:
        raise BusDBError(f"operator {code} is not in this archive: {exc}") from exc

    stops = parse_stops(b2)
    routes = parse_routes(b1, len(stops))
    by_name = {r.name: r for r in routes}

    entries, data_start = parse_time_index(b3)
    bounds = [o for _, o in entries] + [len(b3) - data_start]
    for i, (name, off) in enumerate(entries):
        blob = b3[data_start + off:data_start + bounds[i + 1]]
        route = by_name.get(name)
        if route is None:
            # A timetable for a route the route file does not list. Recorded
            # by the caller rather than raising: it is a gap in the source,
            # not a decoding failure.
            continue
        try:
            route.departures = parse_departures(blob)
        except (BusDBError, json.JSONDecodeError):
            route.departures = []
    return OperatorData(code, stops, routes)
