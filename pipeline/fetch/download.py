"""Download raw sources.

WHY this never invents data: if a source cannot be fetched the function raises
with the exact path the file must be placed at by hand. A pipeline that
silently continues with a stale or partial download produces a feed that looks
fine and routes people wrongly.
"""
from __future__ import annotations

import logging
import urllib.error
import urllib.request
import zipfile
from pathlib import Path

from . import sources

log = logging.getLogger("lokal.pipeline.fetch")

#: Generic client string. We deliberately send no identifying information.
USER_AGENT = "lokal-transit-pipeline/0.1 (+https://github.com/; open data research)"
TIMEOUT = 120


class FetchError(Exception):
    """A source could not be obtained. Message says what to place where."""


def _get(url: str, dest: Path) -> Path:
    dest.parent.mkdir(parents=True, exist_ok=True)
    req = urllib.request.Request(url, headers={"User-Agent": USER_AGENT})
    tmp = dest.with_suffix(dest.suffix + ".part")
    try:
        with urllib.request.urlopen(req, timeout=TIMEOUT) as resp, open(tmp, "wb") as fh:
            total = 0
            while chunk := resp.read(65536):
                fh.write(chunk)
                total += len(chunk)
    except (urllib.error.URLError, TimeoutError, OSError) as exc:
        tmp.unlink(missing_ok=True)
        raise FetchError(
            f"could not download {url}: {exc}\n"
            f"  -> download it manually and save it as: {dest}"
        ) from exc
    # Atomic replace so a half-written file is never mistaken for a good one.
    tmp.replace(dest)
    log.info("downloaded %s -> %s (%d bytes)", url, dest, total)
    return dest


def fetch_mumbaidb(force: bool = False) -> Path:
    """Download mumbaidb.zip, then prove it is a readable zip holding a timetable."""
    dest = sources.MUMBAIDB_PATH
    if dest.exists() and not force:
        log.info("using cached %s (pass --force to re-download)", dest)
    else:
        _get(sources.MUMBAIDB_URL, dest)

    # Validate immediately: a truncated zip or an error page saved as .zip must
    # fail here, not three stages later with a confusing struct error.
    try:
        with zipfile.ZipFile(dest) as zf:
            names = set(zf.namelist())
    except zipfile.BadZipFile as exc:
        raise FetchError(
            f"{dest} is not a valid zip ({exc}). Delete it and retry, or place a "
            f"good copy of mumbaidb.zip at that path."
        ) from exc
    required = {"version.txt", "local/W/index", "local/C/index", "local/H/index"}
    missing = required - names
    if missing:
        raise FetchError(f"{dest} is a zip but is missing expected entries: {sorted(missing)}")
    return dest


def fetch_osm_stations(force: bool = False) -> Path:
    """Query Overpass for station features in the Mumbai bbox."""
    dest = sources.OSM_STATIONS_PATH
    if dest.exists() and not force:
        log.info("using cached %s (pass --force to re-download)", dest)
        return dest
    dest.parent.mkdir(parents=True, exist_ok=True)
    body = sources.overpass_query().encode("utf-8")
    req = urllib.request.Request(
        sources.OVERPASS_URL, data=body, headers={"User-Agent": USER_AGENT}
    )
    tmp = dest.with_suffix(".part")
    try:
        with urllib.request.urlopen(req, timeout=TIMEOUT) as resp:
            tmp.write_bytes(resp.read())
    except (urllib.error.URLError, TimeoutError, OSError) as exc:
        tmp.unlink(missing_ok=True)
        raise FetchError(
            f"Overpass query failed: {exc}\n"
            f"  -> run the query in docs/DATA_SOURCES.md §2.2 at "
            f"https://overpass-turbo.eu and save the JSON as: {dest}"
        ) from exc
    tmp.replace(dest)
    log.info("fetched OSM stations -> %s (%d bytes)", dest, dest.stat().st_size)
    return dest
