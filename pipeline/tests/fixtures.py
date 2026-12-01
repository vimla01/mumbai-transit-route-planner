"""Build a synthetic mumbaidb.zip in memory for tests.

WHY: the real source is a 1.3 MB proprietary download. Tests that needed it
would be slow, network-dependent and impossible to run in CI without shipping
data we have no licence to ship. Encoding our own tiny database instead gives
us exact control over the edge cases (midnight wraps, branch crossings,
through services, stale station files) and keeps the suite offline.

The encoder here is the inverse of pipeline.mumbaidb's decoder, so a
round-trip test also proves the format documentation is right.
"""
from __future__ import annotations

import io
import struct
import zipfile


def encode_index(
    stations: list[str],
    trains: list[dict],
    numbers: dict[int, str] | None = None,
) -> bytes:
    """Encode one line's `index` file.

    `trains` entries take keys: origin_idx, destination_idx, direction (opt),
    pattern (opt), note (opt).
    """
    out = io.BytesIO()
    csv_names = ",".join(stations).encode("utf-8")
    out.write(struct.pack(">I", len(csv_names)))
    out.write(csv_names)
    for label in (b"TERMINUS_A", b"TERMINUS_B"):
        out.write(bytes([len(label)]))
        out.write(label)

    block = io.BytesIO()
    for t in trains:
        pattern = t.get("pattern", "S").encode("utf-8")
        note = t.get("note", "").encode("utf-8")
        block.write(struct.pack(">HH", t["origin_idx"], t["destination_idx"]))
        block.write(bytes([t.get("direction", 1)]))
        block.write(bytes([len(pattern)]))
        block.write(pattern)
        block.write(bytes([len(note)]))
        block.write(note)
    payload = block.getvalue()
    out.write(struct.pack(">I", len(payload)))
    out.write(payload)

    out.write(struct.pack(">I", 0))  # empty platform override table

    num_text = "\n".join(f"{seq},{num}" for seq, num in sorted((numbers or {}).items()))
    encoded = num_text.encode("utf-8")
    out.write(struct.pack(">I", len(encoded)))
    out.write(encoded)
    return out.getvalue()


def encode_station_file(records: list[tuple[int, int, int]]) -> bytes:
    """Encode one station file from (train_seq, minutes, platform) records.

    Exactly inverts pipeline.mumbaidb._decode_record.
    """
    out = bytearray()
    for train_seq, minutes, platform in records:
        b0 = (minutes >> 4) & 0xFF
        b1 = ((minutes & 0x0F) << 4) | ((train_seq >> 8) & 0x0F)
        b2 = train_seq & 0xFF
        b3 = (platform & 0x1F) << 3
        out += bytes((b0, b1, b2, b3))
    return bytes(out)


def build_zip(
    path,
    lines: dict[str, dict],
    version: str = "20260417",
    coordinates: dict[str, tuple[float, float]] | None = None,
) -> None:
    """Write a synthetic mumbaidb.zip.

    `lines` maps a line code to {"stations", "trains", "numbers", "records"},
    where `records` maps a station name to its list of (seq, minutes, platform).
    A station name in `records` that is absent from `stations` becomes a stale
    duplicate file, which is what §4.4 of the data notes describes.
    """
    with zipfile.ZipFile(path, "w") as zf:
        zf.writestr("version.txt", version)
        for code, spec in lines.items():
            zf.writestr(
                f"local/{code}/index",
                encode_index(spec["stations"], spec["trains"], spec.get("numbers")),
            )
            for station, records in spec.get("records", {}).items():
                zf.writestr(f"local/{code}/{station}", encode_station_file(records))
        if coordinates:
            rows = "\n".join(f"{n},{lat},{lon}" for n, (lat, lon) in coordinates.items())
            zf.writestr("local/all_stations_lat_lon.csv", rows)


def osm_payload(stations: list[tuple[str, float, float]]) -> dict:
    """An Overpass-shaped JSON document for the given (name, lat, lon) nodes."""
    return {
        "elements": [
            {"type": "node", "id": i, "lat": lat, "lon": lon,
             "tags": {"name": name, "railway": "station"}}
            for i, (name, lat, lon) in enumerate(stations, start=1)
        ]
    }
