"""Assert that a running lokal server actually routes over testdata/smoke-feed.

WHY this exists: CI builds the Docker image and checks it exits non-zero with
no feed mounted. That proves the image starts and fails loudly -- it does not
prove it SERVES. An image whose binary could load a feed but never plan a
journey would pass that check. This closes the gap by mounting a feed the
repository owns and asserting on a journey whose every leg is checkable by
hand against testdata/smoke-feed/stop_times.txt.

WHY a fixture feed rather than the real one: the real feed is built from a
proprietary archive and is gitignored, so CI has never seen it and never will.

WHY the expectations are exact times and ids, not "count > 0": a smoke test
that only asserts the shape of the reply passes when the router returns the
wrong journey, which is the failure most worth catching. Every value below is
derived from the fixture, and the derivation is written next to it.

Anything missing from the reply is a FAILURE, not a skip. A checker that
quietly skips what it cannot find reports success while checking nothing.
"""

import json
import sys
import urllib.error
import urllib.parse
import urllib.request

# The fixture is three stops 3 km apart on one route, with a walk graph of four
# nodes. Node 0 sits 111 m south of stop S1, which is why a caller standing
# there walks 120 m (the declared edge length) to catch the train.
ORIGIN = "18.9990,72.8000"

# T1 calls at S1 09:00, S2 09:10, S3 09:20 -- see stop_times.txt. Departing at
# 08:50 the only sensible plan is: walk to S1, wait, ride T1 through to S3.
# Walking the whole 6.13 km instead would arrive well after 10:00, so a reply
# with no ride leg means the transit side of the router did nothing.
QUERY = {"from": ORIGIN, "to": "S3", "depart": "08:50", "day": "monday"}

EXPECT_HEALTH = {"status": "ok", "feed_version": "SMOKE", "stops": 3, "trips": 2,
                 "raptor_routes": 1, "walk_nodes": 4, "walk_edges": 6,
                 "stops_with_walk_access": 3}

EXPECT_JOURNEY = {"depart": "08:50:00", "arrive": "09:20:00", "seconds": 1800,
                  "transfers": 0, "trips": 1, "walk_seconds": 96}

EXPECT_LEGS = [
    {"kind": "walk", "metres": 120, "arrive": "08:51:36"},
    {"kind": "ride", "trip_id": "T1", "route_id": "R1", "mode": "suburban",
     "depart": "09:00:00", "arrive": "09:20:00"},
]


def get(base, path, params=None):
    """Fetch one endpoint. A server that is not there is reported as a
    sentence, not a traceback: in CI this usually means the container died
    during start-up, and the next thing to read is its logs."""
    url = base.rstrip("/") + path
    if params:
        url += "?" + urllib.parse.urlencode(params)
    try:
        with urllib.request.urlopen(url, timeout=10) as r:
            return json.load(r)
    except urllib.error.HTTPError as e:
        raise SystemExit(f"{url}: HTTP {e.code} {e.reason}") from None
    except urllib.error.URLError as e:
        raise SystemExit(f"{url}: could not reach the server: {e.reason}") from None


def compare(what, got, expected, failures):
    """Record one mismatch per expected key. A key the reply does not carry is
    a mismatch, not something to pass over."""
    for key, want in expected.items():
        if key not in got:
            failures.append(f"{what}: missing {key!r} (expected {want!r})")
        elif got[key] != want:
            failures.append(f"{what}: {key} is {got[key]!r}, expected {want!r}")


def main(argv):
    base = argv[1] if len(argv) > 1 else "http://localhost:8080"
    failures = []

    compare("/health", get(base, "/health"), EXPECT_HEALTH, failures)

    reply = get(base, "/route", QUERY)
    journeys = reply.get("journeys")
    if not journeys:
        failures.append(f"/route: no journeys in reply: {json.dumps(reply)[:400]}")
    else:
        j = journeys[0]
        compare("/route journey", j, EXPECT_JOURNEY, failures)
        legs = j.get("legs", [])
        if len(legs) != len(EXPECT_LEGS):
            failures.append(f"/route: {len(legs)} legs, expected {len(EXPECT_LEGS)}")
        else:
            for i, (got, want) in enumerate(zip(legs, EXPECT_LEGS)):
                compare(f"/route leg {i}", got, want, failures)

    if failures:
        print(f"smoke test FAILED ({len(failures)} mismatches):", file=sys.stderr)
        for f in failures:
            print(f"  - {f}", file=sys.stderr)
        return 1
    print("smoke test passed: the server loaded the fixture feed and planned "
          "a walk + ride journey arriving at 09:20:00")
    return 0


if __name__ == "__main__":
    sys.exit(main(sys.argv))
