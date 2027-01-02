# Lokal — Mumbai Transit Route Planner

[![CI](https://github.com/vimla01/mumbai-transit-route-planner/actions/workflows/ci.yml/badge.svg)](https://github.com/vimla01/mumbai-transit-route-planner/actions/workflows/ci.yml)

A multimodal public-transport route planner for Mumbai, with the data pipeline
and the routing algorithms built from scratch. No Google Maps Directions API.

Mumbai has no official open transit feed. Lokal converts scattered
community and government sources into a clean GTFS feed, then routes on top of
it with RAPTOR and time-dependent Dijkstra written by hand in Go.

> **Unofficial and unaffiliated.** Not connected to Indian Railways, Western
> Railway, Central Railway, Mobond or m-Indicator. Schedule data only — there
> is no live running information. Do not rely on it to catch a train.

## Status

| phase | scope | state |
|---|---|---|
| 1 | Data investigation + GTFS pipeline | **done** |
| 2 | Footpaths from the OSM walk graph | **done** |
| 3 | Router core: RAPTOR + TD-Dijkstra oracle | **done** |
| 4 | First/last mile: spatial index + A* | **done** |
| 5 | REST API (Go, chi) | **done** |
| 6 | Benchmarks | **done** |
| 7 | React + Leaflet frontend | **done** |
| — | Independent GTFS validation | **done** |
| — | Load testing (k6) | **done** |
| — | Docker image + GitHub Actions CI | **done** |
| 8 | Mumbai Metro (lines 1, 3, 7+2A) | **done** — 68 metro stops in the feed, routable end to end |
| — | Walk-graph coverage repair | **done** — 191 of 191 stations have street within 400 m |
| — | Installable PWA (manifest, service worker, offline shell) | **done** |
| — | Feed expiry: the engine knows how old its timetable is | **done** |
| — | Footpath relaxation without a transitive closure | **done** — identical journeys, O(E) storage instead of O(V²) |
| 9 | BEST buses (stretch) | **investigated, not built** — the source has no intermediate stop times, and a feed that does would blow the footpath closure up 217,000× |

## What Phase 1 produces

A GTFS feed in `data/gtfs/` covering the Mumbai suburban network, plus Metro
lines 1, 3 and 7+2A (Phase 8):

| | |
|---|---|
| stops | 191 — 123 suburban (Western, Central, Harbour, Trans-Harbour, Nerul–Uran) + 68 metro |
| routes | 12 — 9 suburban (`route_type=2`) + 3 metro (`route_type=1`) under a second agency |
| trips | 3,954 — 3,141 suburban + 813 metro |
| stop_times | 71,110 |
| calendar | 4 weekday services — **no Sunday service**, and no weekend metro, deliberately |
| transfers | 553 — same-station interchange times plus walking footpaths, 106 of them between metro and suburban |

Metro and suburban stations that share a name are **separate stops**: `ANDHERI`
and `METRO_ANDHERI` are 410 m apart and joined by a footpath, not merged.

## What Phase 3 produces

A routing engine in Go (standard library only) that reads nothing but the
files in `data/gtfs/`:

| | |
|---|---|
| RAPTOR | round-based earliest arrival, marked stops, target pruning, max 5 rounds |
| Pareto set | fastest vs fewest changes, on (arrival time, number of trips) |
| TD-Dijkstra | Dijkstra over a time-expanded graph, used as the correctness oracle |
| journeys | per-leg board/alight stops, times, train number, intermediate stops, walk legs |

The loader regroups the feed's 9 GTFS routes into **375 RAPTOR routes** by
stop pattern, because RAPTOR needs one stop sequence per route and a fast
local serves a different stop set from a slow one.

```
$ make route FROM=ANDHERI TO=CSMT AT=09:00

option 1: depart 09:02:00, arrive 09:48:00 (46m, 0 transfers)
    train 46m  ANDHERI 09:02:00 -> CSMT 09:48:00  [98724 Csmt, slow]
option 2: depart 09:03:00, arrive 09:44:00 (41m, 1 transfer)
    train 16m  ANDHERI 09:03:00 -> DADAR 09:19:00  [90238 Churchgate, fast]
    train 15m  DADAR 09:29:00 -> CSMT 09:44:00     [95310 Csmt, fast]

oracle: TD-Dijkstra arrival 09:44:00; RAPTOR best 09:44:00  AGREE
```

The feed passes the **MobilityData GTFS validator with zero errors**
(`make validate`), so it is valid by the reference implementation's reading of
the spec and not only by our own checks.

Correctness is established by a cross-check, not by self-assertion: 1,000
seeded random queries must give RAPTOR the same earliest arrival as the
independently written time-dependent Dijkstra (`make oracle`).

## What Phase 4 produces

Door-to-door routing from any coordinate, not just station to station:

| | |
|---|---|
| spatial index | uniform grid, exact k-nearest-within-radius by ring expansion |
| walk graph | OSM pedestrian network around every station, as flat CSR arrays |
| A\* | chord heuristic over precomputed Cartesian coordinates; cross-checked against plain Dijkstra on the same graph |
| multi-source RAPTOR | every nearby station fed in as a round-0 label with its own walking offset |

```
$ make door FROM=19.0280,72.8370 TO=18.9340,72.8270

option 1: depart 09:00:00, arrive ...
    walk   origin -> DADAR
    train  DADAR -> CHURCHGATE
    walk   CHURCHGATE -> destination
```

The nearest station is often the wrong one — an address between Parel and
Lower Parel is metres from both, but they are on different lines. So every
station within reach is handed to RAPTOR with its real walking time and the
search picks.

The walking network is 71,855 nodes and 190,548 directed edges, and reaches
**all 191 stations**. That last part was not free: the download is batched by
area, and a batch whose polygon came back silently truncated left two stations
with no street within 1.5 km — so each batch is now checked against the
stations it was fetched for, and any it missed is re-fetched on its own. See
[docs/DATA_SOURCES.md](docs/DATA_SOURCES.md) §12.

## What Phase 5 produces

A read-only JSON API over the same engine (`make serve`):

```
GET /health                                   what is loaded
GET /stops                                    every station
GET /route?from=&to=&depart=&day=             Pareto journeys, door to door
    &max_transfer_walk=2000                   walking budget per transfer; 0 disables
```

`from` and `to` take either `lat,lng` or a stop id, so the front end can send
coordinates while a human types `ANDHERI`. Errors carry a stable `code`, a
human `message` and the `request_id` that also appears in the logs. A valid
query with no answer is a 200 with an empty list and a note, not a 404.

The feed and walking network are immutable after load, so one `Planner` is
shared across all requests with no lock; per-request scratch comes from
`sync.Pool`. A `-race` test fires 64 overlapping requests to back that.

### The logs do not record where anyone went

A door-to-door query carries the caller's position: `from=19.01234,72.84567`
is five decimal places, about a metre. A sequence of those with timestamps is
a record of someone's movements, and nothing about routing needs it once the
answer is sent. Two paths were writing it down.

The request logger wrote the query string verbatim. Worse, `writeError` logged
the rejection message — which embeds the value the caller sent — at **WARN,
the default level**, so it needed no `-v` and fired exactly when somebody had
fumbled their own coordinates:

```
level=WARN msg="request rejected" code=outside_coverage
  detail="origin 72.84567,19.01234 is more than 500 m from any walkable street"
```

Both now go through [`router/internal/api/redact.go`](router/internal/api/redact.go).
Coordinates are coarsened to two decimal places — about 1.1 km, enough to see
that queries from one part of the city are failing and not enough to say which
building they started in — and the same line now reads:

```
level=WARN msg="request rejected" code=outside_coverage
  query="depart=09:00&from=72.85,19.01&to=CSMT"
  detail="origin 72.85,19.01 is more than 500 m from any walkable street"
```

The response to the caller is untouched at full precision: they sent it, and
echoing it back is how a swapped latitude and longitude gets spotted.

It is an **allowlist**. A parameter nobody has vetted is logged by name only,
as `(redacted)`. A denylist leaks the next parameter somebody adds, on the day
they add it, because leaking is the default and remembering is the exception.

Writing the end-to-end test found a hole in the first version of the fix: a
value with one stray keystroke — `19.01234,72.84567x` — fails to parse as a
coordinate, and the code took "unparseable" to mean "must be a stop id" and
logged it whole. A near-miss coordinate is still a location, so any value for
`from` or `to` that still carries three or more decimal places after
coarsening is dropped entirely.

Fixing two call sites does not stop a third. `"query", r.URL.RawQuery` is the
obvious thing to type, it looks correct, and it would pass every other test in
the package — the tests that would catch it are the ones nobody has written yet
for the new line. So a test parses the package's own AST and fails if `RawQuery`
appears outside a `redactQuery()` call. It reads the AST rather than grepping
because the first version matched the comment in `redact.go` that *quotes*
`r.URL.RawQuery` while explaining the bug; a guard that cannot tell code from
prose about code ends up silenced, and a silenced guard is a deleted one.

An audit of every logging call in the router confirmed those were the only two
paths carrying caller input — feed-loading and startup lines carry feed data,
not requests. The panic handler gained the *redacted* query it never had: a
crash line with only a path is the hardest line in the system to act on, and
redaction makes the query safe to keep.

### The browser tells OpenStreetMap less than it could

Every map tile is a request to `tile.openstreetmap.org`, a third party, and
each carries a `Referer`. The app keeps no state in its URL today, so that
header says nothing about anyone's journey — but adding shareable links
(`?from=19.01,72.84`) would hand origin and destination to OSM's servers on
every tile, silently and from the moment it shipped.

`no-referrer` is not the answer. The [OSM Tile Usage
Policy](https://operations.osmfoundation.org/policies/tiles/) requires web
clients to send a valid `Referer` and says a proxy must not strip or blank it,
so suppressing it would be a policy violation rather than a hardening. The
shell sets `strict-origin-when-cross-origin`: the origin alone, enough to
identify the app as the policy asks, never the path or query. It is also the
modern browser default, so the tag pins the behaviour rather than inheriting
it.

## What Phase 6 produces

[docs/BENCHMARKS.md](docs/BENCHMARKS.md), regenerated by `make bench`, with
machine specs and 1,000 seeded queries:

| | RAPTOR | TD-Dijkstra |
|---|---|---|
| median | 142 us | 196 us |
| p95 | 227 us | 492 us |
| allocs/op | 9 | 0 |
| agreement | 100.0% (1000 of 1000) | |

Rounded from the generated report, which is the authoritative copy — these
move with the machine and the report records the load average it ran under.

Correctness match rate is printed beside the timings, because comparing two
algorithms means nothing unless they compute the same thing.

The A\* result was the interesting one: it settled far fewer nodes than plain
Dijkstra on the street graph, won at the median, and **lost at p95** — the
haversine heuristic cost four trig calls per node where Dijkstra costs an
addition. Fewer nodes explored is not the same as faster.

That is now fixed rather than merely explained. Profiling under load
(`make profile`) showed the same heuristic burning 27% of all server CPU, so
it was replaced by a chord distance over precomputed Cartesian coordinates —
no trigonometry in the search at all. A\* now wins at **every** percentile —
the p95 ratio went 0.79x → 1.03x on the graph it was measured on, and is 1.47x
on today's larger one — while settling exactly as many nodes. See
[docs/LOAD_TESTING.md](docs/LOAD_TESTING.md).

## What Phase 7 produces

A React + TypeScript + Leaflet front end in [web/](web/):

- station search with prefix matching, or click the map / a station to set an end
- departure time and day picker
- Pareto alternatives labelled **Fastest** and **Fewest changes**, each with a
  proportional ribbon of its legs in line colours
- the journey drawn through its intermediate stations so it follows the
  railway; walking legs dashed, change points ringed
- intermediate stops listed per leg, times past midnight marked `+1`
- a station search usable entirely from the keyboard: an ARIA combobox with
  arrow keys, Home/End, Enter to choose, Escape to dismiss, and the match
  count announced to a screen reader
- journey cards that announce a 49-character summary rather than their whole
  itinerary, and that expand their legs through a sibling disclosure instead
  of nesting interactive content inside a button
- a search result that is announced even when it is empty: the server always
  explains why nothing was found, but that note rendered in a plain `<p>`, so
  a screen-reader user heard "Searching" and then silence
- a map pane that is a labelled landmark rather than an anonymous focus stop:
  Leaflet puts `tabindex="0"` on its container, and the `aria-label` it carried
  was being discarded because a bare `<div>` is `role=generic`, where ARIA does
  not support it
- a **longest transfer walk** control (1 km / 2 km / 3 km / no limit) wired to
  the engine's `max_transfer_walk`, defaulting to the same 2 km the engine
  uses so the UI and `curl` answer alike. When every route needs a longer walk
  than the budget allows, the server relaxes it and says so, and that note is
  shown whether or not any journeys came back.

```bash
make serve   # engine on :8080
make web     # front end on :5173, proxying /api to the engine
```

The dev server proxies `/api`, so the browser sees one origin and the engine
needs no CORS headers during development.

`make test-web` runs 168 tests over the frontend, and every source file under `web/src/` now has some. Most are pure logic — GTFS
clock formatting, the WCAG rule that picks badge text colour, the API client's
query building and error handling, the service worker's caching policy, the station combobox's keyboard rules,
and the rule that decides when to warn about a stale timetable — and cover
the parts where being wrong is silent.

Two files are the exception to that rule and load jsdom: the station field's
ARIA wiring, and the journey card's structure. Attributes like
`aria-activedescendant` and `aria-expanded` *are* the feature, nobody using a
mouse ever sees them, and no amount of testing the reducer tells you whether
the component calls it. The pragma is per-file, so everything else still runs
with no DOM at all.

Writing the second of those found a bug that had been shipping in plain sight.
The expanded leg list rendered *inside* the journey's `<button>`, which looked
perfect and was three faults at once: a `<button>` may not contain `<ol>` or
the interactive `<details>` disclosures, so the markup was invalid; a control's
accessible name is built from its descendants, so the button announced itself
with the entire itinerary — **232 characters**, every intermediate station
included, read out on focus; and clicking "3 stops on the way" bubbled to the
button, so opening a disclosure also re-selected the journey. Moving the list
out to a sibling of the button fixed all three and took the name to 49
characters.

A third file tests the **stylesheet** itself, which is not as odd as it sounds.
jsdom applies no CSS, so every assertion about a `hidden` leg list passes
against a DOM that honours `hidden` for free — while the real page, which does
apply CSS, would have rendered all of them at once. `hidden` works by a UA rule
of `display: none`, and `.legs` sets `display: flex`, which outranks it. The
guard is one line, `[hidden] { display: none !important; }`, and nothing in the
component suite can tell you it is there. The contrast tests reimplement the WCAG formula rather than importing
the one under test, for the same reason the engine checks RAPTOR against
TD-Dijkstra — a test that calls the same function agrees with a wrong
implementation. All 33 mutations tried against them were caught, and writing
them turned up a real bug: `Number("")` is `0` rather than `NaN`, so an empty
time string slipped past the guard in `clock()` and rendered as
`00:undefined`.

## Installing it as an app

The front end is a Progressive Web App: Chrome on Android and Safari on iOS
will offer to add it to the home screen, where it opens full-screen with no
browser chrome. There is no app store, no second codebase, and no second API —
the installed app is the same bundle the browser loads.

Three pieces make that work, all in [web/public/](web/public/):

- **[manifest.webmanifest](web/public/manifest.webmanifest)** — the name, the
  theme colour, `display: standalone`, and the icons. One icon is marked
  `maskable`, which means the launcher may crop it to whatever shape the
  device prefers (circle, squircle, teardrop). A maskable icon must keep its
  mark inside the middle ~80%, so
  [tools/make_icons.py](web/tools/make_icons.py) draws it at 68% scale,
  which measures out to a 20.5% clear margin above and below the mark,
  against 7.0% on the plain icon. `make web-icons` regenerates all five
  PNGs; they are generated rather than hand-drawn so those margins are a
  number in the source, not something someone eyeballed in an editor.
- **[sw.js](web/public/sw.js)** — the service worker, written by hand.
- **[src/lib/pwa.ts](web/src/lib/pwa.ts)** — registration, the offline
  indicator, and the update prompt.

### What the service worker will and will not cache

What a service worker caches is a product decision, not a build setting, which
is why this one is 154 hand-written lines rather than a Workbox config:

| request | policy | why |
| --- | --- | --- |
| `/route` plans | **never cached** | A journey plan is advice about one moment. Serving yesterday's plan would look like the app working and be wrong invisibly — the same failure the pipeline refuses when it declines to invent a timetable. |
| navigations | network-first, cached shell as fallback | Network-first is what makes a deployed update reachable; cache-first would pin users to an old build until the cache happened to be cleared. |
| `/api/stops` | network-first, cache fallback, then an empty list | The station list changes with a rebuild, not with the clock, so a stale one is honest. |
| hashed JS/CSS | cache-first | Vite content-hashes these filenames, so a cached one can never be stale. |
| OSM map tiles | **not intercepted at all** | The [OSM Tile Usage Policy](https://operations.osmfoundation.org/policies/tiles/) prohibits bulk and offline tile caching by name. The worker returns without calling `respondWith`, so the browser's own HTTP cache handles tiles exactly as it would without a worker. |
| anything non-GET | not intercepted | Cache storage only holds GET. |

Offline, the app opens, says so, and shows the stations it already knows;
it does not pretend it can still plan a journey.

When a new worker is waiting, the app shows an **Update** link rather than
reloading underneath you mid-journey — a silent reload would throw away a plan
someone was reading on a platform. Clicking it posts `skip-waiting` to the
waiting worker and reloads once `controllerchange` fires, with a guard so the
reload happens exactly once.

`sw.test.ts` loads the **real** `public/sw.js` through `new Function` with fake
`caches`, `fetch` and `self`, so the tests exercise the file that actually
ships rather than a copy of its logic. All 7 mutations tried against it were
caught — including the one that matters most, turning navigation cache-first,
which only fails a test that has *both* a populated cache and a live network.

## Knowing when the timetable has gone stale

`feed_info.txt` declares the window the timetable is good for. Until now
nothing checked it, and that is the project's own failure mode: **an expired
feed answers in exactly the same confident tone as a current one.** The
stations are real, the times are plausible, and the train was retimed in
April. Nothing in a `/route` response can reveal it.

The engine now reads the window — and reads it in the **agency's timezone**,
which is the part that is easy to get wrong. GTFS dates are calendar dates in
`agency_timezone`, not instants. At 22:00 UTC on a feed's last valid day it is
already tomorrow in Mumbai, so a server comparing against its own UTC clock
would keep serving an expired timetable for five and a half hours, and one in
Los Angeles would retire it most of a day early.

It is reported in three places, because an operator, a monitor, and a
passenger all need to find out differently:

```bash
$ lokal -from ANDHERI -to CSMT            # stderr, before any answer
warning: feed EXPIRED 211 day(s) ago, on 2026-06-01; journeys may be wrong

$ curl -s localhost:8080/health
  "status": "degraded",
  "feed_status": "expired",
  "feed_end_date": "2026-06-01",
  "feed_days_remaining": -211
```

and a banner in the web app saying the timetable expired and that journeys are
still planned from it.

**It does not refuse to serve.** Mumbai's suburban timetable changes slowly,
and a router that goes dark on its expiry date is strictly worse than one that
answers and says how old its data is. Serve, and say so loudly, everywhere.

**An undeclared window is `unknown`, not a fault.** `feed_info.txt` and its
dates are both optional in GTFS, so most third-party feeds have no window.
Marking them degraded would teach whoever reads the health check to ignore it.

### The expiry date is an assumption, and says so

Building the warning exposed a weaker link behind it. `feed_start_date` is a
fact — the source archive's own version stamp. `feed_end_date` is **the stamp
plus a year**, because GTFS requires an end date and nothing in
`mumbaidb.zip` supplies one. So an expiry warning enforces a number the
pipeline invented.

Two changes make that honest rather than hidden:

- the interval is a named, documented policy (`FEED_VALIDITY_DAYS`) instead of
  a bare `+ 365` at the call site, and
- both the build and `/health` report **how old the source actually is**,
  which is the number nobody can argue with.

```
$ make gtfs
WARNING [write] source_timetable_is_old: the source timetable is dated
2026-04-17, 256 days ago; the feed will still declare itself valid until
2027-04-17. Run `make refetch` to check for a newer one

$ curl -s localhost:8080/health
  "feed_status": "current",      "feed_days_remaining": 109,
  "feed_published": "2026-04-17", "feed_age_days": 256
```

Those two lines are the whole point. A feed can be comfortably *current* and
built from eight-month-old data at the same time, and only one of the numbers
says so.

## Removing the closure requirement

RAPTOR's footpath pass does not chain: a stop reached by walking is not then
used as a walk origin in the same pass. That is why the footpath set has to be
*transitively closed* — otherwise a two-leg walk slips into the next round and
gets counted as a train change that never happened.

Closure is quadratic. A connected component of n stops becomes a clique with
n(n−1) entries: 362 for 191 rail stations, and **78,499,808** measured for a
9,673-stop bus feed. That, not data sourcing, is what put buses out of scope.

The engine now has a second way to do it, selected by
`raptor.FootpathStrategy`:

- `ClosureFootpaths` (default) — scan the closed set. RAPTOR as published.
- `DijkstraFootpaths` — a multi-source Dijkstra over the *directly routed*
  edges, seeded with the stops improved this round.

Chaining is what Dijkstra does anyway, so the property the closure was
precomputed to supply comes for free and the feed no longer needs it at all.

**They are held to the oracle standard, not to "looks right".** The two must
produce identical journeys — leg for leg, not merely equal arrival times — on
1000 seeded queries over the real feed and 1000 over a generated network, so
CI checks it with no data present.

That comparison found a real bug on its first run. The pipeline closed the
footpath set over **metres** and converted once at the end; the engine sums
**per-edge seconds**, each rounded up. So 166 of 362 closure entries claimed a
walk 1–3 seconds faster than the legs they were composed of — the feed
contained its own counterexample, and had since Phase 2:

```
ANDHERI -> METRO_WESTERN_EXP_HIGHWAY         1118 s   (closure said)
ANDHERI -> ... -> METRO_WESTERN_EXP_HIGHWAY  1119 s   (its own legs said)
```

Nothing had noticed because the closure was the only footpath set anything
read. The pipeline now closes over whole seconds, and the 138-in-1000 query
disagreement went to **zero**.

One query in 1000 still differs, and the test says so rather than hiding it: a
different train is named on one leg — 12:11 instead of 12:12, both reaching
Kurla at 12:17. RAPTOR's objective is (arrival, trips), which does not
distinguish them. That is classified as a **tie** and counted separately,
because a tolerance wide enough to swallow it would swallow a regression too.

The Dijkstra is **not** faster here — roughly 5–10% slower at the median, which
is what a heap costs against a flat array scan at this size. The storage is the
point:

| | closure | Dijkstra |
|---|---|---|
| footpath entries the feed must hold | 362 | 152 |
| footpath edges relaxed per query | 255 | 150 |

Either strategy can be selected at run time, so the comparison is something
you can reproduce rather than take on trust:

```bash
lokal -footpaths dijkstra -from NERUL -to METRO_VIDHAN_BHAVAN -depart 04:13 -day saturday
lokal -serve -footpaths dijkstra        # /health reports which one is live
```

An unknown value is an error, not a fall back to the default — otherwise
`-footpaths dijkstar` would quietly benchmark the closure and report the number
as the Dijkstra's.

`make bench` emits this comparison; run it on an idle machine, as
[docs/BENCHMARKS.md](docs/BENCHMARKS.md) requires.

This removes the quadratic-storage objection to buses. It does not make buses
possible on its own — the source archive still has no intermediate stop times
and the per-mode cap problem is untouched. See
[docs/DATA_SOURCES.md](docs/DATA_SOURCES.md) §13.7.

## What the load test produces

`make load` builds the engine, starts it, drives it with
[k6](https://k6.io/) and fails the run if a threshold is breached, so it works
as a CI gate rather than something a human reads. Results and method are in
[docs/LOAD_TESTING.md](docs/LOAD_TESTING.md).

The workload is a realistic mix — 75% station-to-station, 20% door-to-door,
5% `/stops` — driven at a constant **arrival rate** rather than by a fixed
number of virtual users, because a fixed-VU test backs off when the server
slows down and never builds the queue you are trying to observe.

| offered req/s | dropped | station p95 | door-to-door p95 | 5xx |
|---|---|---|---|---|
| 200 | 0 | 2.8 ms | 25.6 ms | 0 |
| 1000 | 0 | 18.5 ms | 60.4 ms | 0 |
| 1200 | 0 | 48.9 ms | 144.6 ms | 0 |
| 1500 | 630 | 515.6 ms | 855.4 ms | 0 |

That table is the **baseline**: capacity is about **1,200 req/s** for this mix
before the three optimisation rounds below, and about **2,300** after. The
shared `Planner` and its `sync.Pool` scratch held up under concurrency, and
the server **queues rather than failing** — not one 5xx below 2000 req/s.

`make profile` then captures `net/http/pprof` profiles while the API is driven
at the knee, which answered where the ceiling comes from — and corrected a
wrong guess. I had read "3.6 of 12 cores busy" as proof the server was not
CPU-bound. But an i5-1334U is 2 performance cores plus 8 efficiency cores at
15 W, and measured, its parallel speedup tops out at **4.7x single-core, not
12x**; the box was close to saturated. The profile located the real cost:

| | share of server CPU |
|---|---|
| `walk.Searcher.search` (A\*) | **61.2%** |
| `spatial.HaversineM` | **30.2%** |
| `raptor.Searcher.Search` | 17.6% |
| `encoding/json` | 1.8% |
| `runtime.mallocgc` | 1.1% |

Roughly **27% of all server CPU was trig inside the A\* heuristic** — the same
cost Phase 6 found from the other direction when A\* lost at p95 despite
settling far fewer nodes. The three things I had guessed at instead
(`http.TimeoutHandler`, JSON encoding, loopback TCP) came to under 3% of CPU
combined.

So the heuristic was replaced. Node positions are projected once at load into
Earth-centred Cartesian coordinates, and the heuristic becomes the **chord**
through the sphere: three subtractions, three multiplications and a square
root, no trigonometry. A chord is never longer than the arc it subtends, so
unlike an equirectangular approximation it cannot over-estimate and break
A\*'s optimality — no tuning constant required.

| | before | after |
|---|---|---|
| heuristic share of server CPU | 28.3% | **5.2%** |
| `BenchmarkAStar` median | 2.248 ms | **1.485 ms** |
| nodes settled per search | 11,040 | 11,034 |
| door-to-door p95 @ 200 req/s | 25.6 ms | **18.1 ms** |
| door-to-door p95 @ 1200 req/s | 144.6 ms | **18.4 ms** |

Nodes settled are unchanged, which is the point — the heuristic is exactly as
strong, so the gain is arithmetic rather than a different search. The 8x at
1200 req/s is a queueing effect near saturation; the honest service-time
improvement is the 200 req/s row, about 30%.

The profile's next line was `spatial.Grid.Nearest` — coordinate snapping — at
9.3% of CPU and all the remaining haversine. The same trick applied again
(rank candidates by squared chord, compute exact haversine only for the few
actually returned), plus two fixes the profile did *not* name: a `sort.Slice`
called after every ring and then truncated to k, and a slice allocated per
ring.

| | before | after |
|---|---|---|
| `BenchmarkGraphNearest` | 29,585 ns | **1,535 ns** (19.3x) |
| allocations per snap | 12 | **0** |
| grid share of server CPU | 9.34% | **1.65%** |

A third round replaced the binary heap behind both walk searches with a 4-ary
one using the hole method — `node` is 16 bytes, so four children are exactly
one cache line. Net ~12% off A\* and Dijkstra. The arity was left as a
constant so each half could be measured separately, which was worth doing:
**the hole method was ~10 points and the arity change only 2 to 3**, the
opposite of what the cache-line argument predicted. Arity 8 was measured too,
and is worse than 4.

A fourth round is in the repo as a **negative result**: `pop` was still the
largest line, so I built a Dial bucket queue — and it is 4.4x slower
(4.84 ms against 1.08 ms, same nodes settled). Dial's pays for every bucket it
scans, and at lossless centimetre width this graph scans 122 buckets per
useful pop. Wider buckets would fix that and lose exactness, which the oracle
and the Python-generated footpaths both forbid. The code and its benchmark
stay in `bucketqueue.go`, off the request path, so the next person to have the
same idea gets the answer in one run.

**Together the three shipped rounds moved the capacity knee from ~1,200 to ~2,300 req/s.**
At 2000 req/s the server now drops nothing, where originally it dropped 6,698.
Details, the caveats, the floating-point subtlety that needed a deliberate
safety margin, and one tempting number the docs deliberately *don't* quote are
in [docs/LOAD_TESTING.md](docs/LOAD_TESTING.md).

## Quickstart

Phase 1 needs only Python 3.12+ and the standard library; Phase 2 adds osmnx
in a local venv.

```bash
make fetch      # download raw sources into data/raw/
make gtfs       # build the feed into data/gtfs/
make footpaths  # derive walking transfers (needs the venv; downloads OSM)
make gtfs       # rebuild so transfers.txt picks the footpaths up
make walkgraph  # export the OSM walking network (slow: downloads)
make test       # Python + Go test suites
make route      # route Andheri -> CSMT and cross-check against the oracle
make oracle     # 1000 seeded queries: RAPTOR vs TD-Dijkstra
make door       # door-to-door routing between two coordinates
make bench-walk # A* vs Dijkstra on the walking network
make serve      # run the REST API on :8080
make bench      # regenerate docs/BENCHMARKS.md
make bench-go   # ns/op, B/op, allocs/op
make validate   # check the feed with MobilityData's GTFS validator
make report     # show the build's coverage + problem report
make k6         # download the pinned k6 load-test tool
make load       # load test the API at 200 req/s (fails on a threshold breach)
make load-ramp  # climb the offered rate until something gives
make profile    # capture pprof profiles while under load
make metro-report # match metro stations to OSM; prints what needs review
make web-icons  # regenerate the PWA icons into web/public/
make ci         # everything CI runs, locally, with no data needed
make docker-run # build the image and serve with data/gtfs mounted read-only
```

Phase 1 needs no dependencies and Phase 3 needs only Go 1.24+.
`make footpaths` creates a venv and installs osmnx on first run.

`make help` lists every target.

## How it works

```
data/raw/mumbaidb.zip ──┐
                        ├─> decode ─> assemble trips ─> resolve stations ─> validate ─> data/gtfs/*.txt
data/raw/osm/*.json ────┘
```

Footpaths between nearby stations are derived separately from the
OpenStreetMap walk network and cached, because that step downloads road data
while the feed build is offline and fast.

The timetable source is a custom binary format, stored station-by-station;
GTFS wants it trip-by-trip. The pipeline transposes it, un-wraps times that
run past midnight, and merges the 186 through-services that the source lists
twice under one train number. Station coordinates come from OpenStreetMap,
cross-checked against the source's own coordinates.

Reading guide:

- [docs/DATA_SOURCES.md](docs/DATA_SOURCES.md) — every source, its licence, its
  coverage, the data-quality findings that shaped the design, and why buses
  are a redesign rather than a download (§13)
- [docs/ARCHITECTURE.md](docs/ARCHITECTURE.md) — module layout and the design
  decisions, with the reasoning
- [docs/LOAD_TESTING.md](docs/LOAD_TESTING.md) — what the API does under
  concurrent load, how it was measured, which of those numbers are
  reproducible on a shared desktop and which are not
- [docs/LEARNING.md](docs/LEARNING.md) — the concepts, and the interview
  questions this phase should prepare you to answer

## Running it in Docker

```bash
make docker-run                 # or:
docker build -t lokal .
docker run --rm -p 8080:8080 -v "$PWD/data/gtfs:/feed:ro" lokal
```

9.1 MB, distroless, non-root, static binary. The **feed is not in the image**
and will not be — it is derived from a proprietary source, so it is mounted at
run time and an image started without it exits non-zero with a clear error
rather than serving something made up. Inside the container, `make door`'s
query returns the same answer with the same work counters as it does on the
host: 2 + 4 candidate stations, 8 A\* searches, 4,589 walk nodes settled, 604
routes scanned.

## A clock that could read past the end of its own type

GTFS times deliberately exceed 24 hours: a train leaving at 23:50 and arriving
at 01:40 the next morning is written `25:40:00`. So the hour field cannot be
bounded at 24 — and it was not bounded at all. `Seconds` is an `int32`, which
means a big enough hour wrapped round **without an error**:

| input | parsed to | |
|---|---|---|
| `999999:00:00` | `-694970896` | a negative time of day |
| `596523:14:07` | `2147483647` | exactly `Invalid`, the "unreachable" sentinel |

The second is the worse one. `Invalid` is what the router uses to mean *no such
journey*, and it is deliberately the maximum `int32` so that every real time
beats it under `<`. A parsed time landing on it makes a train that exists
indistinguishable from one that does not.

Both were reachable from a URL. `?depart=999999:00:00` returned **200** with
`"depart":"-193047:-28:-16"` and a journey lasting 695,004,496 seconds; the
sentinel collision came back as `"depart":"--:--:--"`. They now return 400,
while `25:40:00` — and `48:00:00`, the new bound — still return 200. The bound
is two whole service days; Mumbai's real feed runs to `25:49:00`.

**A fuzz target is what should have found this**, so there is one now. It
asserts properties rather than outputs: a time that parsed is non-negative, is
not the sentinel, is within the documented bound, and survives a render-and-
reparse round trip — which is exactly what `?depart=` does to it.

```bash
make fuzz                # 60s campaign, or FUZZTIME=5m
```

1.5M executions found nothing further. The seed corpus keeps both bad inputs,
so `go test` alone catches a regression without fuzzing anything; removing the
bound makes four seeds fail by name. Fuzzing is deliberately **not** in `make
ci` — a time-boxed random search is not a pass/fail gate, and a flaky gate gets
ignored.

## The same hole, one type over

Finding the clock bug suggested a question: where else does a bounds check
decide whether untrusted input is acceptable? The handler takes three floats —
`from`/`to` coordinates, `max_walk`, `max_transfer_walk` — and all three were
written the same way:

```go
lat, err := strconv.ParseFloat(v, 64)
if lat < -90 || lat > 90 { ... reject ... }
```

`ParseFloat` accepts `"NaN"`, and **every comparison with NaN is false**, so
that check admits it. All three did.

| request | before | after |
|---|---|---|
| `?max_walk=NaN` | **200**, zero journeys | 400 |
| `?max_transfer_walk=NaN` | **200** | 400 |
| `?from=NaN,NaN` | 422 "more than 500 m from any walkable street" | 400 |

`max_walk=NaN` is the one that mattered. Every `distance <= maxWalk`
comparison was false, so the search quietly behaved as though walking were
forbidden — `access_candidates: 0` — and the caller was told **"no journey
found"** when the truth was "that is not a number". The same door-to-door
query with a real `max_walk` returns a journey.

Infinity *was* rejected, but only by luck: `+Inf > 90` happens to be true.
That is an accident of which way the bound points, not a check, and it is now
pinned by a test so a bound written the other way round cannot reopen it.

All four sites now go through one `parseFinite` helper, and an AST-based test
insists `strconv.ParseFloat` appears nowhere else in the package — the same
guard style used to keep raw query strings out of the logs. Writing that guard
found a **fourth** site I had missed, in the log-redaction code, which would
otherwise have written a confident `NaN,NaN` into a log line as though it were
a coarsened position.

## The same hole again, this time in the data files

Having fixed the query parameters, the obvious next question was whether the
*feed loader* had the same shape. It did, in three places — and one of them
was worse than anything the API could do.

`walk_edges.txt` had a single guard on edge length:

```go
if m < 0 { return error }
```

A `NaN` passes it. It also passes `checkEdgeLengths`, the consistency check
written specifically to catch a bad export, because `NaN < greatCircle` is
false too. So one malformed number produced this:

```
$ curl .../health
{"status":"ok", ... "walk_nodes":4,"walk_edges":6, ...}

$ curl '.../route?from=18.9990,72.8000&to=S3&depart=08:50'
{"count":0,"journeys":[],"stats":{"access_candidates":0, ...}}
```

The engine started, **reported itself healthy**, and returned an empty result
for a journey it had answered a moment earlier — because NaN poisoned the
distances, so no node ever compared as nearer. No error, no warning, no
non-zero exit. For a project whose first rule is *missing data must fail
loudly*, that is the worst possible failure mode.

Stop and node coordinates had no range check at all, so a latitude of 500
loaded fine and placed a station nowhere.

All four sites now go through `gtfs.ParseFinite` / `gtfs.ParseCoord`:

```
walk_edges.txt:2: bad metres: "NaN" is not a number
stops.txt: stop S1 has bad stop_lat: "NaN" is not a number
stops.txt: stop S1 has bad stop_lat: "500.0" is outside -90..90
```

File, line, value, and exit 1.

## Continuous integration

Four jobs on every push: the Go engine (gofmt, vet, `go mod tidy -diff`,
tests, race detector), the Python pipeline, the frontend (type-check, build
and unit tests), and the Docker image.

The interesting part is what CI *cannot* do. `data/` is gitignored for
licensing reasons, so a runner starts with no feed — and **sixteen tests skip,
including the RAPTOR vs TD-Dijkstra oracle**, while `go test ./...` still
prints `ok` for every package. A badge like that is worse than none.

Three things make it honest:

- The oracle also runs over a **network generated in code** — 60 stops, 2,184
  trips, 24 RAPTOR routes, with express patterns that overtake the stopping
  ones and walking transfers between nearby stops. 1,000 seeded queries, 992
  reachable, and RAPTOR and TD-Dijkstra must agree on every one. A mutation
  test confirmed it bites: ignoring the change time, dropping footpath
  relaxation, an off-by-one in route scanning and a missed re-boarding were
  all caught. (Removing the target-pruning bound was *not* caught — correctly,
  since pruning changes work rather than answers.)
- Every test that skipped for want of the feed is **listed in the job
  summary**, and `LOKAL_REQUIRE_REAL_FEED=1` turns those skips into failures
  for a local `make test-strict`.
- The Docker job proves the image **serves**, not just that it builds. It used
  to do two things: build the image, and check it exits non-zero with no feed.
  Both are failure paths — an image whose binary loaded a feed but could never
  plan a journey would have passed them. It now also mounts
  `testdata/smoke-feed`, three stops and two trips the repository owns, and
  asserts an *exact* journey: walk 120 m to S1, ride trip `T1` on route `R1`,
  arrive **09:20:00**. Those values are readable straight off the fixture's
  `stop_times.txt`, which is the point — a smoke test that only checks
  `count > 0` passes when the router returns the wrong answer, which is the
  failure most worth catching. Run it locally with `make docker-smoke`.

Mutating the fixture confirms the check bites: moving `T1`'s arrival at S3 by
seven minutes fails with `arrive is '09:27:00', expected '09:20:00'`, and
stopping the container turns a traceback into
`could not reach the server: [Errno 111] Connection refused`.

CI deliberately runs **no benchmarks**. A shared runner's timings would be
noise, and `docs/BENCHMARKS.md` only ever comes from `make bench` on a known
machine.

`make bench-check` is the exception, and it checks the half of the report that
*is* reproducible. A committed generated file has a failure mode nothing else
here has: it can go stale against its own generator and still look current.
That is not hypothetical — `runFootpaths` was added to the harness and the
committed report went months without the section, describing an engine that no
longer existed.

Timings cannot be verified; they move with the machine, which is why the report
records its load average. But rounds, routes scanned, nodes settled, edges
relaxed, feed counts and allocations per query depend on the algorithm, the
feed and the seed and on nothing else. The report ends with those 30 counters
under **Reproducible counters**, and `make bench-check` regenerates the report
and fails if any of them moved:

```
docs/BENCHMARKS.md is out of date -- 2 counter(s) differ:

  RAPTOR rounds per query: was 4.2, now 3.9
  stops: was 190, now 191
```

The claim that these are machine-independent is not taken on faith: a check run
at load 7.08 matched a reference generated at the same moment, and every
counter in it matched the report taken at load 0.51.

It needs the feed, so CI cannot run it; it is a local gate before committing a
benchmark change. The parsing and comparison are unit-tested and run in CI.

`make docs-check` closes the other half of the same gap. This README *copies*
figures that live in `docs/BENCHMARKS.md` — latency percentiles, the walking
network's size, the station count — because nobody reads a benchmark report to
find out what a project is. A copied number has no link back to its source and
goes stale in silence: during one session the latency table here kept figures
from a superseded run for a full round of changes, and the frontend test count
was written wrong twice. Each time the text was confident and wrong, which is
worse than vague and right.

So every figure this file copies is parsed back out of both files and compared,
rounding the same way the prose does. Pass the suite size to check it too:

```bash
make docs-check                 # compares README against docs/BENCHMARKS.md
make docs-check WEB_TESTS=168   # also checks the quoted frontend test count
```

**A claim whose source is missing is a failure, not a pass.** The first version
skipped those and so reported success having checked almost nothing — the same
way a guard rots when its target is renamed. It now says which figure it could
not verify and why.

"On a known machine" used to mean "trust me". It no longer does: the report
records the load average at the start and end of the run, so a reader can see
what the numbers were measured against instead of taking my word for it.

It also repeats the closure-vs-Dijkstra comparison five times and prints the
spread of the ratio, because that comparison is a few percent and a single pass
cannot tell a few percent from the scheduler. On one busy run the p99 ratio read
2.42x; across repetitions the same code gives 0.77x to 1.09x. The report draws
its conclusion from the measured spread rather than asserting one, and will tell
you to re-run on a quieter machine rather than quote a number it cannot support.

## Data and licensing

Generated and downloaded data are **not committed**; `make fetch` rebuilds
them. The train timetable originates from a proprietary third-party
compilation, so it is regenerated at build time and never enters this
repository. Station geometry and the walk network come from OpenStreetMap,
© OpenStreetMap contributors, available under the
[ODbL](https://opendatacommons.org/licenses/odbl/).

Code in this repository is the author's own work. See
[docs/DATA_SOURCES.md §5](docs/DATA_SOURCES.md) for the full licence table.
