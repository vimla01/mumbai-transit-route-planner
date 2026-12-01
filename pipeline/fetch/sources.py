"""Where raw data comes from, and where it lands on disk.

Single place to change a URL. Nothing else in the pipeline hardcodes one.
"""
from __future__ import annotations

from pathlib import Path

REPO_ROOT = Path(__file__).resolve().parents[2]
RAW_DIR = REPO_ROOT / "data" / "raw"
GTFS_DIR = REPO_ROOT / "data" / "gtfs"

#: m-Indicator's timetable database. Proprietary compilation -- never committed.
MUMBAIDB_URL = "https://cdn.mobond.com/mi/mumbaidb.zip"
MUMBAIDB_PATH = RAW_DIR / "mobond" / "mumbaidb.zip"

#: OpenStreetMap station nodes (ODbL). Authoritative for stops.txt geometry.
OVERPASS_URL = "https://overpass-api.de/api/interpreter"
OSM_STATIONS_PATH = RAW_DIR / "osm" / "stations.json"

#: Bounding box covering the whole suburban network, including the far reaches
#: (Dahanu Road in the north, Kasara/Khopoli in the east, Uran in the south).
#: A tighter box silently loses stations -- it did during investigation.
OSM_BBOX = (18.40, 72.60, 20.10, 73.60)  # south, west, north, east

OVERPASS_QUERY = """
[out:json][timeout:240];
(
  node["railway"~"^(station|halt)$"]({s},{w},{n},{e});
  node["public_transport"="station"]["railway"]({s},{w},{n},{e});
  way["railway"~"^(station|halt)$"]({s},{w},{n},{e});
);
out center tags;
"""


def overpass_query() -> str:
    s, w, n, e = OSM_BBOX
    return OVERPASS_QUERY.format(s=s, w=w, n=n, e=e)
