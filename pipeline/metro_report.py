"""Resolve Mumbai Metro stations to OSM coordinates, and report what it cannot.

    python3 -m pipeline.metro_report

WHY THIS IS A REPORT AND NOT PART OF THE BUILD
The project's rule is that fuzzy matching may only SUGGEST: unmatched station
names are printed for review and nothing is merged silently. Metro needs that
more than suburban rail did, for a reason specific to the data.

Suburban matching has a safety net: Mobond ships `all_stations_lat_lon.csv`,
so every OSM match can be checked against the source's own idea of where the
station is, and a match more than 400 m away is refused. That table covers
almost no metro stations -- 0 of 27 on Line 3, 0 of 30 on Lines 7/2A -- so for
metro there is nothing to check against.

Two structural checks replace it:

  1. Candidates are restricted to OSM features tagged `station=subway`. This
     is stronger than a distance threshold: it cannot match a suburban station
     at all, so "CHURCHGATE METRO" can never be merged into the Churchgate
     443 m away on the Western line.
  2. Consecutive stations on a line must be a plausible distance apart. Metro
     stops sit 600 m to 1.9 km apart; a match that puts two neighbours 5 km
     apart, or on top of each other, is wrong even if the name looks right.

What this prints is input for `aliases.csv`, which a human edits. Running it
changes nothing.
"""

from __future__ import annotations

import argparse
import difflib
import logging
import sys
import zipfile
from pathlib import Path

from . import mumbaidb
from .clean import names as N
from .fetch import sources

log = logging.getLogger("lokal.pipeline.metro_report")

#: Plausible spacing between consecutive metro stations, in metres. Measured
#: across the three lines' matched pairs: min 638, median ~1150, max 1891.
#: The bounds are deliberately loose -- this is a blunder detector, not a
#: precision instrument.
MIN_GAP_M = 300.0
MAX_GAP_M = 3000.0


def _resolve_line(
    stations: list[str],
    pool: list[N.OsmStation],
    aliases: dict[str, str],
    manual: dict[str, tuple[float, float]],
) -> tuple[dict[str, N.OsmStation | tuple[float, float]], list[str], dict[str, list[str]]]:
    """Match one line's stations against the subway pool.

    Returns (resolved, unmatched, ambiguous). Nothing is guessed: a name that
    maps to two OSM nodes is reported as ambiguous rather than resolved to
    whichever came first.
    """
    by_key: dict[str, list[N.OsmStation]] = {}
    for o in pool:
        by_key.setdefault(N.normalise_metro(o.name), []).append(o)

    resolved: dict[str, N.OsmStation | tuple[float, float]] = {}
    unmatched: list[str] = []
    ambiguous: dict[str, list[str]] = {}

    for name in stations:
        if name in manual:
            resolved[name] = manual[name]
            continue
        # load_aliases() keys on normalise(), so look up with the same key --
        # the raw name misses anything with punctuation, e.g. CHAKALA(JB NAGAR).
        key = N.normalise_metro(aliases.get(N.normalise(name), name))
        cands = by_key.get(key, [])
        if len(cands) == 1:
            resolved[name] = cands[0]
        elif len(cands) > 1:
            ambiguous[name] = [f"{c.name} @ {c.lat:.5f},{c.lon:.5f}" for c in cands]
        else:
            unmatched.append(name)
    return resolved, unmatched, ambiguous


def _pos(v: N.OsmStation | tuple[float, float]) -> tuple[float, float]:
    return v.pos if isinstance(v, N.OsmStation) else v


def _similarity(a: str, b: str) -> float:
    """0..1 similarity of two station names, after metro normalisation."""
    return difflib.SequenceMatcher(
        None, N.normalise_metro(a), N.normalise_metro(b)).ratio()


def _suggest(pool: list[N.OsmStation], name: str,
             at: tuple[float, float] | None, limit: int = 3):
    """Rank OSM subway candidates for a human to judge.

    WHY NOT DISTANCE ALONE
    The interpolated position is only as good as the resolved neighbours it
    comes from, and on Line 1 half the stations are unresolved -- so several
    unmatched names collapse onto the same expected point and get identical,
    useless suggestion lists. Name similarity is the independent signal: OSM
    calls the Line 1 stations "Andheri L1" and "Ghatkopar L1", which no
    distance ranking was ever going to surface but which a string comparison
    finds immediately.

    Neither signal is trusted on its own and nothing here is applied; the
    ranking exists so the human reads three candidates instead of a hundred.
    """
    out = []
    for o in pool:
        sim = _similarity(name, o.name)
        dist = N.haversine_m(at, o.pos) if at else float("inf")
        # Similarity dominates; distance breaks ties and demotes a lookalike
        # on the wrong side of the city. Scaled so 1 km ~ 0.1 of similarity.
        score = sim - (min(dist, 20000.0) / 10000.0) * 0.5
        out.append((score, dist, sim, o))
    out.sort(key=lambda t: -t[0])
    return out[:limit]


def _expected_position(
    stations: list[str],
    idx: int,
    resolved: dict[str, N.OsmStation | tuple[float, float]],
) -> tuple[float, float] | None:
    """Guess where an unmatched station should be, from its matched neighbours.

    This is the replacement for the reference coordinate the suburban matcher
    gets for free. A station between two resolved neighbours sits roughly
    half way between them; one at the end of the line is extrapolated from the
    two nearest resolved stations. It is only ever used to RANK suggestions
    for review -- never to place a station.
    """
    before = next((s for s in reversed(stations[:idx]) if s in resolved), None)
    after = next((s for s in stations[idx + 1:] if s in resolved), None)
    if before and after:
        a, b = _pos(resolved[before]), _pos(resolved[after])
        return ((a[0] + b[0]) / 2, (a[1] + b[1]) / 2)
    known = [s for s in stations if s in resolved]
    if not known:
        return None
    nearest = min(known, key=lambda s: abs(stations.index(s) - idx))
    return _pos(resolved[nearest])


def run(zip_path: Path, osm_path: Path, out: "object" = sys.stdout) -> int:
    """Print the report. Returns the number of names needing review."""
    p = lambda *a: print(*a, file=out)  # noqa: E731

    osm = N.load_osm_stations(osm_path)
    pool = N.subway_stations(osm)
    pool, collapsed = N.collapse_duplicate_nodes(pool)
    aliases = N.load_aliases(scope="metro")
    manual = N.load_manual_coords()

    p(f"OSM features: {len(osm)} total, {len(pool)} usable station=subway")
    p(f"aliases.csv: {len(aliases)} aliases, {len(manual)} manual coordinates")
    if collapsed:
        p(f"\nDUPLICATE NODES FOLDED (same name, within "
          f"{N.DUPLICATE_NODE_MAX_M:.0f} m -- one station mapped twice):")
        for name, spread, n in collapsed:
            p(f"  {n}x {name}, {spread:.0f} m apart")

    needs_review = 0
    with zipfile.ZipFile(zip_path) as zf:
        p(f"\nsource version: {mumbaidb.read_version(zf) or 'unknown'}")
        for code, label in mumbaidb.METRO_LINES.items():
            ld = mumbaidb.decode_line(zf, code)
            resolved, unmatched, ambiguous = _resolve_line(
                ld.stations, pool, aliases, manual)

            p(f"\n{'=' * 72}\n{label}  [{code}]  "
              f"{len(ld.stations)} stations, {len(ld.trains)} trains")
            p(f"  resolved {len(resolved)}  ambiguous {len(ambiguous)}  "
              f"unmatched {len(unmatched)}")

            # Structural check on what did resolve.
            bad_gaps = []
            for a, b in zip(ld.stations, ld.stations[1:]):
                if a in resolved and b in resolved:
                    d = N.haversine_m(_pos(resolved[a]), _pos(resolved[b]))
                    if not (MIN_GAP_M <= d <= MAX_GAP_M):
                        bad_gaps.append((a, b, d))
            if bad_gaps:
                p("\n  IMPLAUSIBLE SPACING -- these matches are probably wrong:")
                for a, b, d in bad_gaps:
                    p(f"    {a} -> {b}: {d:.0f} m")
                needs_review += len(bad_gaps)
            else:
                p("  consecutive spacing: all resolved pairs within "
                  f"{MIN_GAP_M:.0f}-{MAX_GAP_M:.0f} m")

            # Two stations resolving to one node means a wrong alias: the
            # suburban matcher checks this and metro must too, because
            # nothing else would notice until journeys started teleporting.
            seen: dict[tuple[float, float], str] = {}
            clashes = []
            for name, v in resolved.items():
                at = _pos(v)
                if at in seen:
                    clashes.append((seen[at], name, at))
                seen[at] = name
            if clashes:
                p("\n  COLLISION -- two stations resolved to the same node:")
                for a, b, at in clashes:
                    p(f"    {a} and {b} -> {at[0]:.5f},{at[1]:.5f}")
                needs_review += len(clashes)

            if ambiguous:
                p("\n  AMBIGUOUS -- one name, several subway nodes. Pick one in "
                  "aliases.csv:")
                for name, cands in ambiguous.items():
                    p(f"    {name}")
                    for c in cands:
                        p(f"        {c}")
                needs_review += len(ambiguous)

            if unmatched:
                p("\n  UNMATCHED -- suggestions ranked by distance from where the "
                  "line says\n  the station should be. NOT applied; copy into "
                  "aliases.csv after checking:")
                for name in unmatched:
                    idx = ld.stations.index(name)
                    want = _expected_position(ld.stations, idx, resolved)
                    p(f"    {name}")
                    if want is None:
                        p("        (no resolved neighbour; ranking by name only)")
                    for _, dist, sim, o in _suggest(pool, name, want):
                        far = "" if dist == float("inf") else f"{dist:7.0f} m"
                        p(f"        {far:>9s}  name {sim:4.0%}  {o.name}")
                needs_review += len(unmatched)

    p(f"\n{'=' * 72}")
    p(f"{needs_review} name(s) need review before the metro feed can be built.")
    p("Nothing above has been applied. Edit pipeline/aliases.csv yourself.")
    return needs_review


def main(argv: list[str] | None = None) -> int:
    ap = argparse.ArgumentParser(description=__doc__.splitlines()[0])
    ap.add_argument("--zip", type=Path, default=sources.MUMBAIDB_PATH)
    ap.add_argument("--osm", type=Path, default=sources.OSM_STATIONS_PATH)
    args = ap.parse_args(argv)
    logging.basicConfig(level=logging.WARNING)
    if args.zip is None or not args.zip.exists():
        print(f"error: no mumbaidb.zip at {args.zip}; run `make fetch`", file=sys.stderr)
        return 2
    if not args.osm.exists():
        print(f"error: no OSM stations at {args.osm}; run `make fetch`", file=sys.stderr)
        return 2
    run(args.zip, args.osm)
    return 0


if __name__ == "__main__":
    raise SystemExit(main())
