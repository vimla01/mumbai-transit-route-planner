"""Decoder for Mobond's `mumbaidb.zip` -- the m-Indicator timetable database.

WHY a hand-written binary decoder at all:
Mumbai has no official open transit feed. The only machine-readable source with
complete stop-by-stop timings is the database shipped inside the m-Indicator
Android app. It is a custom binary format, so there is no library to call --
the format below was recovered from the app and re-derived independently here
by parsing the file and checking the result against known trains.

LAYOUT
------
The zip holds one directory per line: `local/<LINE>/`, e.g. `local/W/` for
Western. Inside:

  `index`            -- the line's station list and train definitions
  `<STATION NAME>`   -- one file per station, holding that station's whole day
                        as fixed 4-byte records (one per calling train)

So the file is stored *station-major*: to reconstruct a trip you must read
every station file on the line and group the records by train. That is the
inverse of how GTFS stores it (trip-major), and the transposition is the main
job of this module.

`index` is a sequence of length-prefixed blocks, all integers big-endian:

  u32 n, n bytes   comma-separated station names, in geographic order along
                   the line. A station's position in THIS list is its index,
                   and every other structure refers to stations by that index.
  u8 n, n bytes    terminus label A (e.g. "CHURCHGATE")   -- display only
  u8 n, n bytes    terminus label B (e.g. "VIRAR, DAHANU") -- display only
  u32 block_len    then, until block_len bytes are consumed, one train each:
                     u16 origin station index
                     u16 destination station index
                     u8  direction code (NOT a day-of-week code; see below)
                     u8 len, len bytes  service pattern ("S", "F", "F-Adh", ...)
                     u8 len, len bytes  free-text note ("AC, Not on Sunday", ...)
  u32 n, n bytes   platform override table: comma-separated triples
                   (record-key-hex, platform, side)
  u32 n, n bytes   train numbers: newline-separated "<1-based train seq>,<number>"
  u32 n, n bytes   trailer: 3-byte packed pairs, purpose not identified

A station file is a flat array of 4-byte records. Bit layout, where the record
is bytes b0 b1 b2 b3:

  train_seq = b2 + ((b1 & 0x0F) << 8)      1-based index into the index's trains
  minutes   = (b0 << 4) | ((b1 & 0xF0) >> 4)   minutes since midnight
  platform  = (b3 >> 3) & 0x1F             0 = unknown
  override  = (b3 & 0x04) != 0             look the record up in the override table
  side      = b3 & 0x03                    1=L 2=R 3=both, 0=unknown

Note how `minutes` and `train_seq` share byte b1: 12 bits each, so minutes tops
out at 4095 and the train sequence at 4095. 12 bits is enough for 68 hours, but
the data never uses that headroom -- see `MIDNIGHT_WRAPS` below.

CAVEATS BAKED INTO THE DATA (all verified, see docs/DATA_SOURCES.md §4)
-----------------------------------------------------------------------
1. MIDNIGHT_WRAPS: no stored time is ever >= 1440. A train running 23:58 -> 01:40
   is stored as 1438 then 100. Un-wrapping is `pipeline.clean.trips`' job, not
   this module's -- a decoder should report what the bytes say.
2. DUPLICATE STATION FILES: Mobond ships stale extra spellings (C/AMBERNATH
   beside C/AMBARNATH). Only names present in the `index` list are canonical;
   this module ignores the rest and counts them.
3. THROUGH SERVICES: a train that runs onto another line is listed in BOTH
   lines' indexes under the same official train number. Joining them is
   `pipeline.clean.trips`' job.
"""
from __future__ import annotations

import logging
import re
import struct
import zipfile
from dataclasses import dataclass, field
from pathlib import Path

log = logging.getLogger("lokal.pipeline.mumbaidb")

#: Suburban rail lines we build in Phase 1, mapped to a human name.
#: Metro/Monorail/Pune/Neral-Matheran exist in the same file and are
#: deliberately left for a later phase.
SUBURBAN_LINES: dict[str, str] = {
    "W": "Western",
    "C": "Central",
    "H": "Harbour",
    "T": "Trans-Harbour",
    "U": "Nerul-Uran",
}

#: Mumbai Metro lines, mapped to a human name.
#:
#: WHY THESE THREE AND NOT EVERY METRO-SHAPED DIRECTORY
#: The archive's own `config.json` lists twelve "local" lines, and these are
#: the metro ones among them: MM1WD, MM3WD and MMAD. Monorail (MONO1) is not
#: in that list at all -- the app files it under `facilites` as a separate
#: mode -- and Navi Mumbai Metro (NMM1) is a different city's system that
#: touches this network only at Belapur. Both are out of scope by decision,
#: not by oversight.
#:
#: WHY THE "WD" CODES AND NOT THE "WE" ONES
#: Each metro line ships a weekday directory and one or more weekend
#: variants. Phase 1 emits no Saturday or Sunday service, because the
#: suburban source's only day information is free text and a fabricated
#: weekend timetable is worse than none. Adding metro-only weekend service
#: would make a Sunday query return metro journeys and no trains, which reads
#: as "the trains are not running" -- false, and worse than an empty result.
#:
#: There is a second reason not to guess: MMAD has three variants with 305,
#: 244 and 217 trains, and nothing in the archive says which days each one
#: covers. Assigning them by train count would be fabrication.
#:
#: Note MM1WD and MM1WE are byte-identical (3,336 identical stop records), so
#: Line 1 has one timetable all week regardless.
METRO_LINES: dict[str, str] = {
    "MM1WD": "Metro Line 1",
    "MM3WD": "Metro Line 3 (Aqua)",
    # Lines 7 and 2A are published as one through-running service that changes
    # line at Dahisar (East); the archive stores them as a single 30-station
    # directory and this pipeline keeps them that way.
    "MMAD": "Metro Lines 7 & 2A",
}

#: Record size in the per-station files.
RECORD_SIZE = 4

_u32 = lambda b, o: struct.unpack_from(">I", b, o)[0]  # noqa: E731
_u16 = lambda b, o: struct.unpack_from(">H", b, o)[0]  # noqa: E731


class MumbaiDBError(Exception):
    """Raised only for structural damage -- a file we cannot parse at all."""


@dataclass(frozen=True)
class TrainDef:
    """One train as the index declares it (not yet its stop times)."""

    seq: int  # 1-based position in the index; station records point at this
    number: str  # official railway number, e.g. "90171"; "" if absent
    origin_idx: int
    destination_idx: int
    origin: str
    destination: str
    direction_code: int
    service_pattern: str  # "S" | "F" | "SF" | "F-Adh" | ...
    note: str  # free text: "AC, Not on Sunday", "15 CAR", ...


@dataclass(frozen=True)
class Stop:
    """One calling point: a train stopping at a station at a time."""

    train_seq: int
    station: str
    station_idx: int
    minutes: int  # as stored, i.e. possibly wrapped past midnight
    platform: str
    side: str


@dataclass
class LineData:
    """Everything we decoded for one line."""

    code: str
    name: str
    stations: list[str]
    trains: list[TrainDef]
    stops: list[Stop]
    ignored_station_files: list[str] = field(default_factory=list)

    @property
    def trains_by_seq(self) -> dict[int, TrainDef]:
        return {t.seq: t for t in self.trains}


_SIDE = {1: "L", 2: "R", 3: "B"}


def _parse_index(data: bytes, line_code: str) -> tuple[list[str], list[TrainDef]]:
    """Parse one line's `index` file into its station list and train definitions."""
    off = 0

    def take_u32_block() -> bytes:
        nonlocal off
        n = _u32(data, off)
        off += 4
        chunk = data[off : off + n]
        off += n
        return chunk

    def skip_u8_block() -> None:
        nonlocal off
        n = data[off]
        off += 1 + n

    stations = take_u32_block().decode("utf-8", "replace").split(",")
    skip_u8_block()  # terminus label A -- display only, we derive termini ourselves
    skip_u8_block()  # terminus label B

    block_len = _u32(data, off)
    off += 4
    end = off + block_len
    raw_trains: list[tuple[int, int, int, str, str]] = []
    while off < end:
        origin_idx = _u16(data, off)
        dest_idx = _u16(data, off + 2)
        direction = data[off + 4]
        n = data[off + 5]
        off += 6
        pattern = data[off : off + n].decode("utf-8", "replace")
        off += n
        n = data[off]
        off += 1
        note = data[off : off + n].decode("utf-8", "replace")
        off += n
        raw_trains.append((origin_idx, dest_idx, direction, pattern, note))

    if off < len(data):  # platform override table -- not needed for routing
        take_u32_block()

    numbers: dict[int, str] = {}
    if off < len(data):
        text = take_u32_block().decode("utf-8", "replace")
        for row in text.split("\n"):
            if "," not in row:
                continue
            seq_s, number = row.split(",", 1)
            seq_s = seq_s.strip()
            if seq_s.isdigit():
                numbers[int(seq_s)] = number.strip()

    trains: list[TrainDef] = []
    for i, (o_idx, d_idx, direction, pattern, note) in enumerate(raw_trains, start=1):
        trains.append(
            TrainDef(
                seq=i,
                number=numbers.get(i, ""),
                origin_idx=o_idx,
                destination_idx=d_idx,
                # An out-of-range index would mean we mis-parsed; surface it as
                # an empty name so validation catches it rather than crashing.
                origin=stations[o_idx] if o_idx < len(stations) else "",
                destination=stations[d_idx] if d_idx < len(stations) else "",
                direction_code=direction,
                service_pattern=pattern,
                note=note,
            )
        )
    log.debug("line %s: %d stations, %d trains", line_code, len(stations), len(trains))
    return stations, trains


def _decode_record(b: bytes) -> tuple[int, int, int, int]:
    """Unpack one 4-byte stop record -> (train_seq, minutes, platform, side_code)."""
    b0, b1, b2, b3 = b
    train_seq = b2 + ((b1 & 0x0F) << 8)
    minutes = (b0 << 4) | ((b1 & 0xF0) >> 4)
    platform = (b3 >> 3) & 0x1F
    side_code = b3 & 0x03
    return train_seq, minutes, platform, side_code


def decode_line(zf: zipfile.ZipFile, code: str, report=None) -> LineData:
    """Decode one line: its index plus every canonical station file."""
    try:
        stations, trains = _parse_index(zf.read(f"local/{code}/index"), code)
    except (KeyError, struct.error, IndexError) as exc:
        raise MumbaiDBError(f"line {code}: cannot parse index: {exc}") from exc

    canonical = {s: i for i, s in enumerate(stations)}
    prefix = f"local/{code}/"
    stops: list[Stop] = []
    ignored: list[str] = []

    for name in zf.namelist():
        if not name.startswith(prefix) or name.count("/") != 2 or name.endswith("/"):
            continue
        station = name[len(prefix) :]
        if station == "index" or station.startswith("."):
            continue  # "index" handled above; ".DS_Store" is packaging junk
        if station not in canonical:
            # Stale legacy spelling from an older DB revision -- dropping it is
            # correct; merging it would inject geographically impossible stops.
            ignored.append(station)
            continue

        data = zf.read(name)
        if len(data) % RECORD_SIZE:
            msg = f"{code}/{station}: {len(data)} bytes is not a multiple of {RECORD_SIZE}"
            if report:
                report.error("decode", "misaligned_station_file", msg)
            else:
                raise MumbaiDBError(msg)

        n_trains = len(trains)
        for off in range(0, len(data) - (RECORD_SIZE - 1), RECORD_SIZE):
            train_seq, minutes, platform, side_code = _decode_record(data[off : off + RECORD_SIZE])
            if not (1 <= train_seq <= n_trains):
                if report:
                    report.warn(
                        "decode",
                        "train_seq_out_of_range",
                        f"{code}/{station}@{off}: train_seq {train_seq} > {n_trains} trains",
                    )
                continue
            stops.append(
                Stop(
                    train_seq=train_seq,
                    station=station,
                    station_idx=canonical[station],
                    minutes=minutes,
                    platform=str(platform) if platform else "",
                    side=_SIDE.get(side_code, ""),
                )
            )

    if ignored and report:
        for station in sorted(ignored):
            report.warn(
                "decode",
                "stale_station_file_ignored",
                f"{code}/{station} is not in the index station list",
            )
    return LineData(
        code=code,
        name=SUBURBAN_LINES.get(code) or METRO_LINES.get(code) or code,
        stations=stations,
        trains=trains,
        stops=stops,
        ignored_station_files=sorted(ignored),
    )


def read_version(zf: zipfile.ZipFile) -> str:
    """The source's own version stamp, e.g. '20260417'. Recorded in the feed."""
    try:
        return zf.read("version.txt").decode("utf-8", "replace").strip()
    except KeyError:
        return ""


def read_station_coordinates(zf: zipfile.ZipFile) -> dict[str, tuple[float, float]]:
    """`local/all_stations_lat_lon.csv` -> {NAME: (lat, lon)}.

    Used only as a VALIDATOR: stops.txt coordinates come from OpenStreetMap
    (ODbL) so the feed's geometry is openly licensed. See DATA_SOURCES.md §7.2.
    """
    out: dict[str, tuple[float, float]] = {}
    try:
        raw = zf.read("local/all_stations_lat_lon.csv")
    except KeyError:
        return out
    for row in raw.decode("utf-8", "replace").splitlines():
        parts = row.split(",")
        if len(parts) < 3:
            continue
        try:
            out[parts[0].strip()] = (float(parts[1]), float(parts[2]))
        except ValueError:
            continue
    return out


def decode_all(zip_path: Path, report=None, lines: list[str] | None = None) -> tuple[dict[str, LineData], str]:
    """Decode the requested lines. Returns ({line_code: LineData}, source_version).

    `lines` defaults to the suburban set for backwards compatibility; the
    builder passes suburban + metro explicitly.
    """
    with zipfile.ZipFile(zip_path) as zf:
        version = read_version(zf)
        if report:
            report.source_version = version
        out: dict[str, LineData] = {}
        for code in lines or SUBURBAN_LINES:  # callers pass metro lines explicitly
            ld = decode_line(zf, code, report)
            out[code] = ld
            if report:
                report.count("decode", f"{code}_stations", len(ld.stations))
                report.count("decode", f"{code}_trains", len(ld.trains))
                report.count("decode", f"{code}_stop_records", len(ld.stops))
        return out, version
