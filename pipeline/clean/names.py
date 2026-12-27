"""Station name matching: Mobond timetable names <-> OpenStreetMap names.

WHY this module is conservative by design:
the timetable spells stations its own way ("MAHALAKSHMI", "GTB NAGAR",
"CSMT") while OSM uses other spellings ("Mahalaxmi", "Guru Tegh Bahadur
Nagar", "Mumbai CSMT"). Getting one of these wrong does not produce an error --
it produces a station in the wrong place and journeys that are quietly absurd.

So the rule is: deterministic normalisation does the easy work, a
hand-verified `aliases.csv` does the rest, and fuzzy matching may only ever
*suggest* a candidate for a human to approve. There is no automatic fuzzy
merge anywhere in this pipeline.
"""
from __future__ import annotations

import csv
import difflib
import logging
import math
import re
from dataclasses import dataclass
from pathlib import Path

log = logging.getLogger("lokal.pipeline.names")

PIPELINE_DIR = Path(__file__).resolve().parents[1]
ALIASES_CSV = PIPELINE_DIR / "aliases.csv"

#: How far an OSM node may sit from where we believe a station is before we
#: refuse to trust the match. During investigation the worst genuine
#: disagreement across 122 stations was 232 m, so 400 m is a generous ceiling
#: that still rejects a match to the wrong station (nearest neighbours on these
#: lines are ~350 m apart at the very tightest).
MAX_MATCH_METRES = 400.0

#: Words that carry no identity and only get in the way of comparison.
_NOISE = re.compile(r"\b(RAILWAY|STATION|LOCAL|SUBURBAN)\b")
_JUNCTION = re.compile(r"\b(JUNCTION|JN)\b")
_LINE_SUFFIX = re.compile(r"\((WESTERN|HARBOUR|CENTRAL|TRANS[- ]HARBOUR)\s*LINE\)")
_NON_ALNUM = re.compile(r"[^A-Z0-9]+")


def normalise(name: str) -> str:
    """Collapse a station name to a comparison key.

    Deliberately boring and reversible in the head: uppercase, drop
    apostrophes, fold "Junction"/"Jn" together, strip an OSM line-disambiguation
    suffix, reduce punctuation to single spaces.

    >>> normalise("King's Circle")
    'KINGS CIRCLE'
    >>> normalise("Diva Junction") == normalise("DIVA JN")
    True
    >>> normalise("Jogeshwari (Western Line)")
    'JOGESHWARI'
    """
    s = name.upper().replace("'", "").replace("`", "")
    s = _LINE_SUFFIX.sub(" ", s)
    s = _JUNCTION.sub("JN", s)
    s = _NOISE.sub(" ", s)
    s = _NON_ALNUM.sub(" ", s)
    return re.sub(r"\s+", " ", s).strip()


#: Mobond suffixes "METRO" to a metro station that shares its name with a
#: suburban one -- CHURCHGATE METRO, DADAR METRO, CSMT METRO. It is a
#: disambiguator, not part of the name, and OSM does not use it.
_METRO_SUFFIX = re.compile(r"\bMETRO\b")


def normalise_metro(name: str) -> str:
    """`normalise`, plus dropping Mobond's METRO disambiguator.

    WHY THIS IS NOT PART OF `normalise`
    Stripping METRO globally would make "DADAR METRO" and the suburban "DADAR"
    the same key, which is precisely the silent auto-merge this project
    forbids: they are different stations 700 m apart. It is safe only when the
    candidate pool has already been narrowed to subway stations, where no
    suburban station can be matched by accident.

    >>> normalise_metro("CHURCHGATE METRO")
    'CHURCHGATE'
    >>> normalise_metro("DADAR METRO") == normalise("DADAR")
    True
    """
    return re.sub(r"\s+", " ", _METRO_SUFFIX.sub(" ", normalise(name))).strip()


def subway_stations(osm: list["OsmStation"]) -> list["OsmStation"]:
    """The OSM features tagged as metro stations.

    This is the structural substitute for the coordinate sanity check that
    suburban matching gets from the source's own lat/lon table: Mobond's
    `all_stations_lat_lon.csv` carries almost no metro stations, so there is
    nothing to check a match against. Restricting candidates by OSM tag is a
    stronger filter than a distance threshold anyway -- it cannot match a
    suburban station at all.
    """
    return [o for o in osm if o.station == "subway"]


#: Two subway nodes sharing a name and sitting closer than this are taken to
#: be one station. 250 m is chosen against the measured minimum spacing
#: between genuinely different metro stations, 638 m: there is a 2.5x margin,
#: so this cannot quietly fuse two real stations. Anything further apart is
#: reported as ambiguous and left for a human.
DUPLICATE_NODE_MAX_M = 250.0


def collapse_duplicate_nodes(
    pool: list["OsmStation"], max_m: float = DUPLICATE_NODE_MAX_M
) -> tuple[list["OsmStation"], list[tuple[str, float, int]]]:
    """Fold OSM nodes that are the same station recorded more than once.

    WHY THIS IS NOT THE AUTO-MERGE THE PROJECT FORBIDS
    That rule is about fuzzy name matching joining two DIFFERENT stations.
    This joins nodes whose names are already exactly equal after
    normalisation and which sit within `max_m` of each other -- OSM mapping
    the same station twice, or the two halves of one interchange that OSM
    itself does not distinguish (Marol Naka carries no line suffix, unlike
    Dahisar (East), which OSM tags [Line 7] / [Line 2] / [Line 9]).

    It is also not silent: the collapses are returned so the caller can print
    them, and a pair further apart than `max_m` is left ambiguous instead.

    The first node of each group wins. Averaging the positions would invent a
    coordinate that is not any station's, and at these distances it would
    change nothing.

    Returns (deduplicated pool, [(name, metres apart, how many), ...]).
    """
    groups: dict[str, list[OsmStation]] = {}
    for o in pool:
        groups.setdefault(normalise(o.name), []).append(o)

    out: list[OsmStation] = []
    collapsed: list[tuple[str, float, int]] = []
    for members in groups.values():
        if len(members) == 1:
            out.append(members[0])
            continue
        spread = max(haversine_m(a.pos, b.pos)
                     for a in members for b in members)
        if spread <= max_m:
            out.append(members[0])
            collapsed.append((members[0].name, spread, len(members)))
        else:
            out.extend(members)  # too far apart to be one station: stay ambiguous
    return out, collapsed


def haversine_m(a: tuple[float, float], b: tuple[float, float]) -> float:
    """Great-circle distance in metres between (lat, lon) pairs."""
    radius = 6371000.0
    lat1, lat2 = math.radians(a[0]), math.radians(b[0])
    dlat = lat2 - lat1
    dlon = math.radians(b[1] - a[1])
    h = math.sin(dlat / 2) ** 2 + math.cos(lat1) * math.cos(lat2) * math.sin(dlon / 2) ** 2
    return 2 * radius * math.asin(math.sqrt(h))


def read_csv_rows(path: Path) -> list[dict[str, str]]:
    """Read a CSV whose leading `#` lines are comments.

    The hand-maintained data files (aliases.csv, transfer_times.csv) document
    their own provenance in comments at the top. csv.DictReader would take the
    first comment line as the header, so comments are stripped first.
    """
    if not path.exists():
        return []
    lines = [
        ln for ln in path.read_text(encoding="utf-8").splitlines()
        if ln.strip() and not ln.lstrip().startswith("#")
    ]
    return list(csv.DictReader(lines))


@dataclass(frozen=True)
class Alias:
    timetable_name: str
    osm_name: str
    note: str


def load_aliases(path: Path | None = None, scope: str | None = None) -> dict[str, str]:
    """Load hand-verified aliases -> {normalised timetable name: OSM name}.

    The file is the human sign-off record. Every row was checked by eye against
    the coordinate distance printed by `suggest_aliases`.

    WHY ROWS CAN BE SCOPED
    Some station names belong to two different networks. "ANDHERI" is a
    Western line station AND a Metro Line 1 station, 700 m apart, and the
    metro one is OSM's "Andheri L1". A global row saying
    `ANDHERI -> Andheri L1` would be a false statement about the suburban
    station even though suburban matching happens to prefer its exact match
    and would never read it.

    So a row may carry `scope`. An empty scope means every caller, as before.
    A row scoped "metro" is returned only when `scope="metro"` is asked for,
    which is what keeps metro decisions out of the suburban build.
    """
    path = path or ALIASES_CSV
    out: dict[str, str] = {}
    if not path.exists():
        log.warning("no aliases file at %s", path)
        return out
    for row in read_csv_rows(path):
        tt = (row.get("timetable_name") or "").strip()
        osm = (row.get("osm_name") or "").strip()
        row_scope = (row.get("scope") or "").strip().lower()
        if not tt or not osm:
            continue
        if row_scope and row_scope != (scope or ""):
            continue
        out[normalise(tt)] = osm
    log.info("loaded %d station aliases from %s (scope=%s)",
             len(out), path, scope or "global")
    return out


def load_manual_coords(path: Path | None = None) -> dict[str, tuple[float, float]]:
    """Load last-resort hand-entered coordinates from aliases.csv.

    Only for a station OpenStreetMap does not have. Each row carries its own
    provenance note in the file.
    """
    path = path or ALIASES_CSV
    out: dict[str, tuple[float, float]] = {}
    for row in read_csv_rows(path or ALIASES_CSV):
        name = (row.get("timetable_name") or "").strip()
        lat, lon = (row.get("manual_lat") or "").strip(), (row.get("manual_lon") or "").strip()
        if not name or not lat or not lon:
            continue
        try:
            out[name] = (float(lat), float(lon))
        except ValueError:
            log.warning("aliases.csv: bad manual coordinate for %s", name)
    if out:
        log.info("loaded %d manual coordinate(s): %s", len(out), ", ".join(sorted(out)))
    return out


@dataclass
class OsmStation:
    name: str
    lat: float
    lon: float
    railway: str
    #: OSM's `station` tag: "subway", "monorail", "light_rail", or "" for
    #: heavy rail. Metro matching filters on this, which is what keeps the
    #: underground Churchgate (Line 3) apart from the suburban Churchgate
    #: 443 m away. Defaulted so existing callers are unaffected.
    station: str = ""

    @property
    def pos(self) -> tuple[float, float]:
        return (self.lat, self.lon)


def load_osm_stations(path: Path) -> list[OsmStation]:
    """Read an Overpass JSON dump into station features.

    `way` elements carry a `center`; `node` elements carry lat/lon directly.
    `railway=proposed` and `subway_entrance` are dropped -- a proposed station
    has no trains and an entrance is not a stop.
    """
    import json

    data = json.loads(Path(path).read_text(encoding="utf-8"))
    out: list[OsmStation] = []
    for el in data.get("elements", []):
        tags = el.get("tags") or {}
        name = tags.get("name")
        railway = tags.get("railway", "")
        if not name or railway in ("proposed", "subway_entrance", "construction"):
            continue
        if el.get("type") == "node":
            lat, lon = el.get("lat"), el.get("lon")
        else:
            centre = el.get("center") or {}
            lat, lon = centre.get("lat"), centre.get("lon")
        if lat is None or lon is None:
            continue
        out.append(OsmStation(
            name=name, lat=float(lat), lon=float(lon), railway=railway,
            station=tags.get("station", "") or "",
        ))
    log.info("loaded %d usable OSM station features from %s", len(out), path)
    return out


@dataclass
class MatchResult:
    """Outcome of resolving one timetable station to a coordinate."""

    timetable_name: str
    lat: float
    lon: float
    source: str  # "osm_exact" | "osm_alias" | "manual"
    osm_name: str = ""
    distance_from_reference_m: float | None = None


def match_stations(
    timetable_names: list[str],
    osm: list[OsmStation],
    reference_coords: dict[str, tuple[float, float]],
    aliases: dict[str, str],
    manual_coords: dict[str, tuple[float, float]] | None = None,
    report=None,
) -> tuple[dict[str, MatchResult], list[str]]:
    """Resolve every timetable station name to a coordinate.

    Resolution order, most trustworthy first:
      1. an exact match on the normalised name,
      2. a hand-verified alias from aliases.csv,
      3. a manual coordinate from aliases.csv (for stations OSM lacks).

    `reference_coords` are the source's own coordinates. They are NOT used as
    output -- they are the sanity check that an OSM match is in the right place
    and that two different stations did not resolve to the same node.

    Returns (resolved, unresolved_names). Unresolved names are returned, never
    guessed; the caller decides whether that fails the build.
    """
    by_norm: dict[str, list[OsmStation]] = {}
    for st in osm:
        by_norm.setdefault(normalise(st.name), []).append(st)

    manual_coords = manual_coords or {}
    resolved: dict[str, MatchResult] = {}
    unresolved: list[str] = []

    for name in timetable_names:
        key = normalise(name)
        ref = reference_coords.get(name)

        candidates = by_norm.get(key)
        source = "osm_exact"
        if not candidates:
            alias_target = aliases.get(key)
            if alias_target:
                candidates = by_norm.get(normalise(alias_target))
                source = "osm_alias"

        if candidates:
            # More than one node can share a name (separate Western/Harbour
            # nodes for Jogeshwari, for instance). Pick the one nearest the
            # reference point; with no reference, take the first deterministically.
            if ref:
                chosen = min(candidates, key=lambda s: haversine_m(ref, s.pos))
                dist = haversine_m(ref, chosen.pos)
            else:
                chosen = sorted(candidates, key=lambda s: (s.name, s.lat, s.lon))[0]
                dist = None

            if dist is not None and dist > MAX_MATCH_METRES:
                # Name says yes, geography says no. Refuse rather than place a
                # station in the wrong suburb.
                if report:
                    report.error(
                        "match",
                        "osm_match_too_far",
                        f"{name} matched OSM '{chosen.name}' but they are {dist:.0f} m "
                        f"apart (limit {MAX_MATCH_METRES:.0f} m)",
                    )
                unresolved.append(name)
                continue

            resolved[name] = MatchResult(
                timetable_name=name,
                lat=chosen.lat,
                lon=chosen.lon,
                source=source,
                osm_name=chosen.name,
                distance_from_reference_m=dist,
            )
            if report:
                report.count("match", source)
            continue

        if name in manual_coords:
            lat, lon = manual_coords[name]
            resolved[name] = MatchResult(
                timetable_name=name, lat=lat, lon=lon, source="manual"
            )
            if report:
                report.count("match", "manual")
            continue

        unresolved.append(name)

    return resolved, unresolved


def match_metro_stations(
    timetable_names: list[str],
    osm: list[OsmStation],
    aliases: dict[str, str],
    manual_coords: dict[str, tuple[float, float]] | None = None,
) -> tuple[dict[str, MatchResult], list[str], dict[str, list[str]]]:
    """Resolve metro station names to coordinates.

    Separate from `match_stations` because the evidence available is
    different, not because the idea is. Suburban matching checks every result
    against Mobond's own coordinate for the station and refuses a match more
    than 400 m away; that table has almost no metro entries, so for metro
    there is nothing to check against.

    What replaces it:
      * candidates are only OSM features tagged `station=subway`, which
        cannot match a suburban station at all -- this is what keeps the
        Line 3 Churchgate apart from the Western line Churchgate 443 m away;
      * nodes that are the same station mapped twice are folded first;
      * the caller checks that the line's consecutive spacing stays plausible.

    Nothing is guessed. A name matching two nodes is returned as ambiguous
    rather than resolved to whichever came first, and a name matching none is
    returned unmatched.

    Returns (resolved, unmatched, ambiguous). `resolved` values carry
    `distance_from_reference_m = None`, because there is no reference.

    THE BUILD AND THE REPORT CALL THIS SAME FUNCTION. A report that disagreed
    with what the build does would be worse than no report.
    """
    manual_coords = manual_coords or {}
    pool, _ = collapse_duplicate_nodes(subway_stations(osm))

    by_key: dict[str, list[OsmStation]] = {}
    for o in pool:
        by_key.setdefault(normalise_metro(o.name), []).append(o)

    resolved: dict[str, MatchResult] = {}
    unmatched: list[str] = []
    ambiguous: dict[str, list[str]] = {}

    for name in timetable_names:
        if name in manual_coords:
            lat, lon = manual_coords[name]
            resolved[name] = MatchResult(
                timetable_name=name, lat=lat, lon=lon, source="manual")
            continue
        # load_aliases keys on normalise(), so look up with the same key: the
        # raw name misses anything with punctuation, e.g. CHAKALA(JB NAGAR).
        key = normalise_metro(aliases.get(normalise(name), name))
        cands = by_key.get(key, [])
        if len(cands) == 1:
            o = cands[0]
            resolved[name] = MatchResult(
                timetable_name=name, lat=o.lat, lon=o.lon,
                source="osm_metro_alias" if normalise(name) in aliases else "osm_metro",
                osm_name=o.name,
            )
        elif len(cands) > 1:
            ambiguous[name] = [f"{c.name} @ {c.lat:.5f},{c.lon:.5f}" for c in cands]
        else:
            unmatched.append(name)
    return resolved, unmatched, ambiguous


def suggest_aliases(
    unresolved: list[str],
    osm: list[OsmStation],
    reference_coords: dict[str, tuple[float, float]],
    limit: int = 3,
) -> dict[str, list[tuple[str, float, float]]]:
    """For each unresolved station, propose OSM candidates for HUMAN review.

    Ranked by distance from the reference coordinate, with a name-similarity
    score alongside. This output is printed for you to copy into aliases.csv;
    nothing here is applied automatically.

    Returns {timetable_name: [(osm_name, distance_m, name_similarity), ...]}.
    """
    out: dict[str, list[tuple[str, float, float]]] = {}
    for name in unresolved:
        ref = reference_coords.get(name)
        scored: list[tuple[str, float, float]] = []
        for st in osm:
            dist = haversine_m(ref, st.pos) if ref else float("inf")
            sim = difflib.SequenceMatcher(None, normalise(name), normalise(st.name)).ratio()
            scored.append((st.name, dist, sim))
        scored.sort(key=lambda t: (t[1], -t[2]))
        out[name] = scored[:limit]
    return out
