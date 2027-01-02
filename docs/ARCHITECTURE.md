# Architecture

## Principle

The pipeline and the routing engine are separate programs that share nothing
but files. The pipeline writes versioned GTFS into `data/gtfs/`; the Go engine
reads only those files. Updating a timetable must never require touching Go
code, and no transit route is ever hardcoded anywhere.

```
  sources                 pipeline (Python)                    engine (Go)
  ───────                 ─────────────────                    ───────────
  mumbaidb.zip  ──┐
                  ├──> fetch ─> decode ─> trips ─> match ─> validate ─> write ──> data/gtfs/*.txt ──> load ─> RAPTOR / TD-Dijkstra ─> REST
  OSM Overpass  ──┘                                                                                      │
  OSM walk graph ───────────────> footpaths (Phase 2) ──────────────────────> transfers.txt ──────────────┘
```

## Module layout

| module | responsibility |
|---|---|
| `pipeline/fetch/sources.py` | every URL and on-disk path, in one place |
| `pipeline/fetch/download.py` | fetching, with validation at the boundary |
| `pipeline/mumbaidb.py` | the binary format: index + 4-byte stop records |
| `pipeline/clean/notes.py` | free text → structured service attributes |
| `pipeline/clean/trips.py` | transpose, un-wrap midnight, join through-services |
| `pipeline/clean/names.py` | station name matching and coordinate resolution |
| `pipeline/build_footpaths.py` | OSM walk graph → station-to-station footpaths |
| `pipeline/build_gtfs.py` | orchestration, validation gates, GTFS writing |
| `pipeline/report.py` | the structured run report |
| `pipeline/aliases.csv` | hand-verified name aliases, with provenance |
| `pipeline/transfer_times.csv` | per-station interchange times |

Each stage is a pure function of its inputs plus a `RunReport`, so each is
testable alone. `pipeline/tests/fixtures.py` can *encode* a synthetic
`mumbaidb.zip`, which is why 289 tests run offline in under four seconds.

## Decisions, and why

### Errors are collected, then the build fails once
A pipeline that raises on the first bad row tells you nothing about the next
fifty. Every stage appends to a `RunReport`; the orchestrator prints the whole
picture and exits non-zero if anything is an error. This still fails loudly —
it just tells you everything first. The split is deliberate:

- **error** — the feed is wrong, the build must fail
- **warning** — suspicious but usable
- **count** — a fact for the coverage report

Both real bugs found so far surfaced as *warnings* first (a `Sunday Only` note
and `Nandurbar - Mumbai Exp` in the unparsed-fragment tally), which is the
design working.

### Stops are station-level, not per-platform
One stop per station name, 123 of them. The source gives a single coordinate
per station even where two lines meet — Dadar Western and Dadar Central are the
same point — so modelling per-line platforms would mean inventing coordinates.
Interchanges are therefore a **minimum transfer time** at the stop
(`transfers.txt` type 2) rather than a walkable path. Phase 2 adds genuine
footpaths between *differently named* nearby stations (Parel ↔ Prabhadevi,
355 m) where a walk graph has something real to compute.

Revisit this if per-platform coordinates ever become available; the stop model
is the one thing here that would ripple into the Go loader.

### Travel order comes from the clock, not the station index
The tempting approach — order a trip's calls by their position in the line's
station list — is wrong on branches. The Harbour index concatenates two
branches meeting at Vadala Road (index 7): 8–17 run to Goregaon, 18–34 to
Panvel. Train 98902 runs Goregaon(17) → Vadala Road(7) → GTB Nagar(18) →
Panvel(34), so its index sequence falls then rises, and sorting by index
interleaves the branches into a trip that teleports.

So we order by time, and handle the clock's single failure — the midnight wrap
— by rotating at the largest gap between consecutive calls. On a wrapped trip
that gap is roughly a day; on a normal trip it is a few minutes.

### Fuzzy matching may only suggest
A wrong station match does not raise an error, it quietly moves a station and
produces absurd journeys. So deterministic normalisation does the easy work,
`aliases.csv` records human sign-off for the rest, and `suggest_aliases` prints
candidates for review. There is no automatic fuzzy merge. Every accepted alias
is additionally checked against the source's own coordinate, and a match more
than 400 m away is refused outright.

### No pandas in Phase 1
At 53k rows the transforms are joins, sorts and a group-by. The standard
library expresses them directly, the whole phase installs nothing, and every
import is explainable. `requirements.txt` keeps `osmnx`/`networkx` ready for
Phase 2, where genuine graph and geospatial work begins.

### Weekday services only
The suburban lines ship one dataset whose only day information is free text.
A Sunday timetable derived by subtracting "not on Sunday" trains would look
plausible and be wrong — the railways publish a genuinely different Sunday
schedule. A Sunday query returning nothing is the honest answer. Calendar
services are keyed on each train's actual running-day set, so a
"Not on Thursday & Friday" train gets its own entry instead of being rounded
to a convenient one.

Known gap: public holidays are not modelled. Trains whose note mentions
holidays carry `lokal_holiday_sensitive=1` so the limitation is visible.

### Long-distance trains are flagged, not dropped
Mobond's Western index includes 21 expresses, MEMUs and shuttles. They call at
suburban stations but are not locals and some need a reservation. They get
their own route with `lokal_is_suburban=0`: the router can filter them in
Phase 3, and keeping flagged data is reversible where deleting it is not.

### Footpaths are a cached artifact, not part of the GTFS build
Deriving footpaths downloads road network; building the feed takes seconds.
Mixing them would make every feed rebuild slow and online. So
`build_footpaths.py` writes `data/derived/footpaths.csv` and `build_gtfs.py`
folds it into `transfers.txt`. One module owns `transfers.txt`, and the GTFS
build still works with no footpaths present — it warns and emits same-station
times only.

`build_gtfs.build()` takes `footpaths_path` explicitly rather than always
reading the default location. That is not ceremony: a test caught the feed
being merged with footpaths derived for a *different* stop set, which is now a
hard error (`footpath_references_unknown_stop`).

### Only clustered station pairs get a walk graph
We want pairs within 1 km on foot. Straight-line distance is a lower bound on
walking distance, so filtering on it first is provably lossless — and it turns
"download Mumbai" into 8 small clusters, ~169 km². The filter width must stay
at least as wide as the walking cap or the guarantee breaks, which is asserted
in the tests rather than left as a comment.

### Node snapping is hand-rolled
osmnx's `nearest_nodes` needs scikit-learn for an unprojected graph. A cluster
graph has a few thousand nodes and we snap about thirty stations, so a
vectorised haversine is exact, instant, and avoids a heavy dependency used for
nothing else.

### Closure over cap
See docs/DATA_SOURCES.md §8.3. Transitive closure and a distance cap cannot
both hold, and RAPTOR needs closure for its transfer counts to mean anything.
We close exactly within each cluster, record `hops` per entry, and warn on
anything over 2.5 km instead of silently dropping it.

### The closure is computed in whole seconds, not in metres
Closing over metres and converting the total to seconds once is the better
physical estimate and the wrong thing to ship. Each direct edge's walking time
is rounded **up** to a whole second, so a multi-hop closure entry priced from
metres comes out up to a second per hop faster than any chain of the edges it
is made of. The feed would then contain its own counterexample: `A -> C` at
1118 s next to `A -> B -> C` at 1119 s.

That stayed invisible while only the closure was ever read. It became a
138-in-1000 query disagreement the moment the engine gained a second way to
relax footpaths (below), which is the whole argument for having two.

## Note for Phase 3 (the Go loader)

`route_id` is **not** a RAPTOR route. Trips on `W-FAST` have different halt
patterns (`F-Adh` calls at Andheri, plain `F` does not), and RAPTOR requires
that every trip on a route share one stop sequence. The loader must group trips
into RAPTOR routes by **identical stop sequence**, then sort each group by
departure time. Expect noticeably more RAPTOR routes than the 9 GTFS routes.

`transfers.txt` mixes two kinds of row, distinguished by `lokal_source`:
same-stop rows (`from_stop_id == to_stop_id`) carry the minimum interchange
time at a station, and `footpath` rows connect two different stations with
`lokal_walk_metres` and `lokal_hops`. The router needs both: the first bounds a
platform change, the second is a walk leg to surface in the journey.

Non-standard columns are prefixed `lokal_`. GTFS consumers ignore unknown
fields, so the feed stays valid while carrying what the router needs.

---

# Phase 3 — the routing engine (Go)

```
router/
├── cmd/lokal/            query CLI (Phase 5 puts REST in front of the same engine)
├── internal/gtfs/        loader -> flat arrays, time types, EarliestTrip
├── internal/raptor/      RAPTOR + journey reconstruction
├── internal/tddijkstra/  time-expanded Dijkstra (the oracle)
├── internal/feedtest/    synthetic feed builder shared by the tests
└── internal/oracle/      the cross-check: 1000 seeded queries
```

Standard library only. No chi yet (Phase 5), no third-party anything.

## Flat arrays, not a graph of structs

191 stops and 71,110 stop times fit in a few hundred kilobytes as parallel
`int32` slices. Stored that way, RAPTOR's inner loop walks memory
sequentially; a pointer-rich object graph of the same data would be several
times larger and scattered across the heap. So the layout is the one from the
RAPTOR paper: grouped by route, then trip, then stop, with a transposed index
from each stop back to the routes serving it.

`StopIdx`, `RouteIdx` and `TripIdx` are distinct named types, so passing one
where another is expected is a compile error rather than a silently wrong
lookup into the wrong array.

## `route_id` is not a RAPTOR route

This is the loader's main job. RAPTOR requires every trip on a route to visit
the same stops in the same order, because scanning a route means walking one
array. The feed's `W-FAST` contains trips with different halt patterns, so
trips are regrouped by their actual stop sequence: **9 GTFS routes become 375
RAPTOR routes.**

A second, subtler requirement: trips within a route must not overtake one
another, because `EarliestTrip` binary-searches them. Two trains calling at
exactly the same stops normally do not overtake, but nothing guarantees it, and
the real feed contains **2 cases that do**. The loader detects this and splits
the offending pattern into as few non-overtaking bands as necessary. A test
asserts the invariant over the whole feed.

## One change-time rule, shared by both algorithms

`Feed.ChangeTime(stop, origin)` returns zero at the journey's origin and
`MinTransfer[stop]` everywhere else. Both RAPTOR and the Dijkstra oracle call
it rather than reimplementing the rule.

That is not tidiness, it is what makes the oracle mean anything: if the two
searches disagreed about transfer times they would disagree on nearly every
query, and the cross-check would be testing the discrepancy rather than the
algorithms.

## Two footpath strategies, one answer

`raptor.FootpathStrategy` selects how a round's walking phase is computed:

- **`ClosureFootpaths`** (default) scans the transitively closed set once per
  improved stop. RAPTOR as published.
- **`DijkstraFootpaths`** runs a multi-source Dijkstra over the *direct* edges,
  seeded with the stops improved this round.

They compute the same thing. The closure precomputes every stop-to-stop
walking distance into the feed; the Dijkstra derives them on demand. The
oracle package holds both to the standard RAPTOR and TD-Dijkstra are held to:
identical journeys on 1000 seeded queries, not merely similar ones.

**Why bother, when the closure is faster here?** Because the closure is
quadratic in component size. A component of n stops needs n(n-1) entries. At
191 rail stations that is 362 entries and the scan wins. At bus scale it was
measured at 78,499,808 entries in a single 8,834-stop component
(docs/DATA_SOURCES.md §13.5), which is what put buses out of scope. The
Dijkstra needs only the directly routed edges, whose count grows with how
densely stops are packed rather than with n squared.

**The one thing the Dijkstra has to be careful about.** Its provenance records
the stop where *walking began*, not the intermediate stop the path ran
through. Recording the intermediate would be truthful about the path and wrong
about the journey: it would split one walk into a chain of legs where the
closure reports one, and the two strategies would differ in output shape
without differing in any answer. Carrying the origin through keeps them
byte-comparable, so any difference the oracle sees is a real one.

**Selecting it.** `-footpaths closure|dijkstra` on the CLI and the server;
`plan.PlannerOptions.Footpaths` in code. The Planner sets it on every borrow
from the Searcher pool rather than once at construction — a pooled Searcher
carries whatever the last borrower configured, and because the two strategies
return identical journeys, a leak there would be invisible in every response
and detectable only in the relaxation counts. `/health` reports the live
strategy for the same reason: nothing in a route response reveals it.

**Ties are reported, not smoothed over.** RAPTOR's objective is (arrival time,
number of trips). When two trains reach a stop in the same minute the
algorithm has no basis to prefer either, and which one it names depends on the
order stops were marked -- exactly what the two strategies change. One query in
1000 names a different, equally good train. The test classifies that as a tie
and counts it separately rather than hiding it behind a tolerance, because a
tolerance wide enough to swallow it would also swallow a real regression.

## The round invariant

After round *k*, `tau[k][p]` is the earliest arrival at `p` using at most *k*
trips. Boarding decisions in round *k* read `tau[k-1]`, never `tau[k]`.
Reading `tau[k]` would let a single round chain unlimited trips, and every
transfer count — and therefore the whole Pareto set — would be meaningless.

Footpath relaxation reads a **snapshot** of the stops improved in the round and
does not chain, which is precisely why the footpath set must be transitively
closed (§8.3 of DATA_SOURCES). Without closure a two-leg walk slips into the
next round and is reported as a trip nobody took.

## Why a time-expanded Dijkstra as the oracle

Dijkstra needs edge costs independent of arrival time, which a timetable
violates. Expanding time into the graph fixes that:

```
stop node p        "standing at stop p"
aboard node (t,i)  "on trip t, having just arrived at its i-th stop"

board   stop p       -> aboard (t,i+1)  at Arrival(t,i+1)   [charges change time]
ride    aboard (t,i) -> aboard (t,i+1)  at Arrival(t,i+1)   [free]
alight  aboard (t,i) -> stop stops[i]   at Arrival(t,i)     [free]
walk    stop p       -> stop q          at label + footpath
```

An aboard node's label is always exactly `Arrival(t,i)`, which keeps the
expansion monotone so Dijkstra stays valid. Change time is charged only on a
board edge, so staying aboard through a stop is free — matching RAPTOR.

Only the **earliest catchable trip** per (route, position) needs a board edge:
trips in a route never overtake, so the earliest one dominates all later ones
at every subsequent stop.

## Pareto set

A journey is kept only when its round strictly improves on every earlier
round. More trips for an equal or later arrival is never worth offering, so
`W-FAST` arriving at the same minute as a direct train with one more change is
dropped rather than shown. The result is ordered by increasing trips, so the
first entry is the fewest-changes option and the last is the fastest.

## Scratch reuse and concurrency

A query needs arrays of size rounds x stops. Allocating those per request would
make allocation, not routing, the dominant cost in Phase 6's benchmark, so a
`Searcher` owns reusable buffers. A `Searcher` is **not** safe for concurrent
use; the `Feed` behind it is read-only after `Load` returns. Phase 5 therefore
keeps one shared `Feed` and a `sync.Pool` of `Searcher`s.

---

# Phase 4 — first and last mile

```
pipeline/build_walk_graph.py   OSM walk network  -> data/gtfs/walk_{nodes,edges}.txt
router/internal/spatial/       uniform grid nearest-neighbour index
router/internal/walk/          walk graph + A* + Dijkstra
router/internal/plan/          address -> stations -> RAPTOR -> address
```

## Why a second walk-graph artifact

Phase 2 needed walking routes only *between stations*, so it downloaded eight
small clusters around the station pairs close enough to matter. Phase 4 routes
from an arbitrary address, so it needs the network everywhere a journey might
start. `build_walk_graph.py` exports the union of 1.5 km buffers around all 123
stations — 644 km², fetched as 11 cached batches so a timeout costs one batch
rather than the run.

It is a bounded area on purpose. The network stretches 150 km from Churchgate
to Dahanu and Khopoli, and its *bounding box* is mostly sea, forest and the
Western Ghats; buffering the stations themselves asks Overpass for the corridor
that actually exists.

## Caches declare how they were made

Each downloaded batch is stored with a sidecar `batch_NN.meta.json` recording
the cache format version, the buffer radius and the station list it covers. A
cached batch is used only when all three still match; otherwise it is
re-downloaded.

This exists because of a specific failure. Fixing the MultiPolygon bug made
batches 00–05 correct, while 06–10 were served from caches written by the
broken code, so the export merged five good batches with five that covered a
third of their area. Nothing errored — it surfaced only because a later
validation gate noticed 68 stations had no walk network within 400 m. A cache
keyed on *inputs* but not on the *code that produced it* will do that again.

`--adopt-cache` stamps an existing cache as current without re-downloading. It
is a migration tool for a cache verified some other way, and it warns on every
batch it touches, because trusting an unverified cache is the thing this
mechanism exists to stop.

## Why a grid rather than a k-d tree

Either would work. The grid wins twice here. The points are violently
non-uniform — 191 stations strung along lines, or ~72,000 walk nodes dense in
the city and sparse beyond — and a grid degrades by having empty cells, where a
k-d tree's balancing buys little. And the query that matters is "k nearest
within a radius", which a grid answers by expanding rings of cells: a ring at
distance *r* is at least `(r-1) * cellSize` away, so once that bound exceeds
both the radius and the k-th best distance, no later ring can hold anything
closer and the search provably stops.

Distances are haversine metres throughout. Comparing in degrees would be wrong
by about 6% in longitude at Mumbai's latitude — enough to pick the wrong
station.

## A*'s heuristic, and the invariant it needs

The heuristic is the great-circle distance to the target. It is admissible
because a street's stored length is measured along its geometry, which can
never be shorter than the chord between its endpoints. Then
`h(u) <= straight(u,v) + h(v) <= w(u,v) + h(v)` by the triangle inequality,
which is exactly the consistency A* requires.

That precondition is invisible, so the loader now **enforces** it: an edge
shorter than its own straight line is rejected at load. A synthetic test
fixture violated it and A* duly returned paths about 0.1 m too long while still
claiming optimality — a wrong answer that no amount of staring at the search
would have revealed.

A* and plain Dijkstra deliberately **share one relaxation loop**, differing
only in whether `h` is added. Keeping both is for measuring what the heuristic
buys, and separate implementations would also be measuring the difference
between two pieces of code.

## Why walk to several stations

The nearest station is frequently the wrong one. An address between Parel and
Lower Parel is a few hundred metres from both, but one is on the Central line
and the other on the Western, so which is better depends entirely on the
destination. So every nearby station is handed to RAPTOR with its own walking
offset, and the search decides.

This is `Query.From` / `Query.To`: multi-source initialisation inside RAPTOR
rather than a wrapper around it. Running one search per candidate would give
the same answer but do *k* times the work, and would break target pruning —
each search would prune against its own destination arrival instead of the best
found across all of them.

Candidates are narrowed by straight-line distance first, which is a lower bound
on walking distance and therefore cannot discard a station that would have
qualified. Each survivor then gets a real A* search, because Phase 2 measured
walking detours of up to 3.2× where a rail corridor has to be crossed.

## The change-time rule, generalised

`gtfs.Feed.ChangeTime(stop, origin)` charges nothing at a single origin.
Multi-source needs a *set* of change-free stops, so `raptor.Searcher` has its
own `changeTime` over a `zeroChange` bitmap. For a stop-to-stop query that set
holds exactly the origin, so the two agree exactly — which is what keeps the
Phase 3 correctness oracle comparing like with like. The oracle still passes
unchanged after the refactor, which is the evidence that it does.

Arriving on foot from the street counts as change-free: the access walk is
modelled explicitly, and a traveller walking in from the road has not yet begun
a transfer.

## Walking the whole way

If the two addresses are close, the answer is "walk", not "take two trains to
go 400 metres". The planner runs one A* between the snapped origin and
destination and offers it when it is under `MaxDirectWalkMetres` (2.5 km by
default). It then Pareto-filters every option on (arrival time, trips), so a
walk that beats the train survives and one that does not is dropped.

---

# Phase 5 — the HTTP API

```
router/internal/api/     chi router, handlers, middleware, error shapes
router/internal/api/redact.go    what a log line may say about a caller
router/internal/gtfs/validity.go feed start/end dates, and what they mean now
router/cmd/lokal         -serve runs the API; without it, the same binary
                         answers a single query on the command line
```

Standard library plus chi, as specified. One binary serves both modes because
they load exactly the same network; a separate server command would duplicate
the loading and the flags for nothing.

## Endpoints

| | |
|---|---|
| `GET /health` | feed version and what is loaded — stops, trips, RAPTOR routes, walk nodes |
| `GET /stops` | every station with coordinates |
| `GET /route` | `from`, `to`, `depart`, `day`, optional `k`, `max_walk` and `max_transfer_walk` |

`from` and `to` accept **either** `lat,lng` or a stop id. The front end will
send coordinates; a human testing by hand wants to type `ANDHERI`. Naming a
station is not the same as sending its coordinate: a named stop short-circuits
the first/last-mile search entirely, so `from=ANDHERI&to=CSMT` returns one ride
leg rather than a ride bracketed by two zero-length street walks.

## Status codes mean different things

- **400** the request is malformed — a bad time, an unknown day, `k` out of range.
- **404** a stop id that does not exist, or an endpoint that does not exist.
- **422** the request parsed but the network cannot serve it: a coordinate more
  than 500 m from any walkable street.
- **504** the search did not finish inside the request timeout.
- **200 with an empty list** a valid question with no answer — no train on a
  Sunday, say. Nothing was wrong with the request, so it is not an error, and
  the body carries a `note` explaining the emptiness rather than leaving the
  client to guess.

Error bodies carry a stable `code` alongside the human `message`. Clients
branch on the code; the message may be reworded without breaking them. Every
error echoes the `request_id` that also appears in the log line and the
`X-Request-Id` header, so a user can quote one token back and we can find the
request.

## Concurrency

The feed and the walking network are immutable once loaded, so every request
shares one `Planner` with no lock. The mutable scratch — RAPTOR's rounds ×
stops arrays and the walk searcher's ~100,000-node distance array — lives in
searchers drawn from `sync.Pool`s inside the planner. Allocating those per
request would make the garbage collector, not the routing, the thing the
server spends its time on.

`TestConcurrentRequests` fires 64 overlapping requests across both modes and
runs under `-race`; that is what backs the claim rather than the structure
merely looking safe.

## Timeouts and cancellation

`http.TimeoutHandler` bounds every route, so a slow client cannot hold a pooled
searcher indefinitely. The planner checks `ctx.Err()` between stages but not
inside the search loops: a whole plan on this network is well under a
millisecond, so polling the context per relaxed edge would cost more than it
could ever save. A caller that cancels gets an answer at the next stage
boundary. That is a deliberate trade, and it would need revisiting if the
graph grew by an order of magnitude.

## CORS is off unless asked for

The API is read-only, but a wide-open CORS policy is still a decision rather
than a default. `-cors http://localhost:5173` turns it on for exactly one
origin, which is what Phase 7's dev server needs.

## A feed past its end date still answers, and says so

GTFS `feed_start_date` and `feed_end_date` are calendar dates in the agency's
timezone, not instants, and the end date is inclusive. `gtfs.Validity` holds
both plus the `*time.Location`, and every question is asked *at a time*:
`StatusAt(now)`, `DaysRemainingAt(now)`, `AgeDaysAt(now)`. The clock is an
argument rather than a call to `time.Now()`, because otherwise the only honest
test passes for 364 days a year and the suite begins failing by itself.

Refusing to serve an expired feed would be worse than the problem: a suburban
timetable changes slowly, a feed a few days past its date is still nearly
right, and going dark helps nobody. So the server routes as usual, warns on
stderr at startup, and `/health` reports `degraded` with the dates. An absent
window is `unknown` and stays healthy — the fields are optional in GTFS, and
marking every third-party feed degraded would make the signal meaningless.

The end date is a *policy*, not a fact: the source archive declares none, so
the pipeline adds `FEED_VALIDITY_DAYS`. `/health` therefore reports the feed's
real age beside the countdown, because a feed can be comfortably "current"
with months left on an invented window *and* built from data the better part
of a year old. Both are true at once, and only the age says so; without it the
health check is reassuring and nearly content-free.

## A sentinel nothing stopped the input from reaching

`Seconds` is an `int32` from the start of the service day; `Invalid` is
`1<<31 - 1`, the maximum, so that "never" loses every `<` comparison without a
special case. Routing depends on that.

`ParseTime` bounded minutes and seconds but not hours — GTFS needs `25:40:00`,
so there was no obvious ceiling and none was set. `999999:00:00` wrapped to
`-694970896`, and `596523:14:07` parsed to exactly `Invalid`: a real time that
the router would treat as a journey that does not exist. Neither returned an
error, and `?depart=` passes its value straight to this function, so both were
reachable over HTTP with a 200.

The bound is now 48 hours, two whole service days, against a real feed whose
latest call is `25:49:00`. Tests pin both directions: `999999:00:00`,
`596523:14:07` and `49:00:00` are 400, while `24:00:00` through `48:00:00`
stay 200 — over-rejecting here would surface as "no journey found" rather than
as an error.

The general rule this is an instance of: **a type that reserves a value needs
something at its parsing boundary that stops input from reaching it.** The
sentinel's definition and the parser were eighty lines apart in one file and
each was defensible alone.

`FuzzParseTime` states the contract — non-negative, not the sentinel, inside
the bound, stable across `String()` and back — rather than checking particular
rows, because the failing value was one nobody would have enumerated. Its seed
corpus runs under `go test`; the search itself is `make fuzz` and is kept out
of CI, since a time-boxed random search is not a pass/fail gate.

## A bounds check that admitted NaN

Immediately after the clock bound went in, the same question asked of the
other parsed inputs found the same hole. `strconv.ParseFloat` accepts `"NaN"`,
and a check of the shape `v < lo || v > hi` does not reject it, because every
comparison with NaN is false. All three of the route handler's float
parameters were written that way.

`?max_walk=NaN` was answered **200 with zero journeys**: every
`distance <= maxWalk` test was false, so the search behaved as though walking
were forbidden and reported `access_candidates: 0`. The caller was told "no
journey found" — a confident wrong answer, which this project treats as worse
than an error. `?from=NaN,NaN` was less harmful but still misreported, coming
back as a 422 about walkable streets rather than a 400 about the parameter.

Infinity was rejected, but only because `+Inf > hi` is true. That is a
property of which direction the bound happens to point, not a check, so it is
now pinned by its own test.

All four sites — the two coordinates, the two metre limits — go through
`parseFinite`, and `parsefloat_internal_test.go` parses the package with
`go/parser` and fails if `strconv.ParseFloat` appears anywhere but inside it.
Writing that guard is what found the fourth site, in `redact.go`, where
`splitPair` would have formatted `NaN,NaN` to two decimal places and written
it to a log as though it were a coarsened position.

The guard is AST-based for the same reason the `RawQuery` one is: `parseFinite`'s
own comment names `strconv.ParseFloat` while explaining the bug, and a text
match would trip over the prose.

## The loader had the same hole, and it was worse

Asking the same question of the feed loader found three more sites, and one of
them defeated a check written for exactly this purpose.

`walk_edges.txt` guarded edge length with `if m < 0`. A NaN passes that, and
passes `checkEdgeLengths` too, since `NaN < greatCircle` is false. The engine
then loaded, answered `"status":"ok"` on /health, and returned
`count: 0, access_candidates: 0` for a door-to-door query it had answered
correctly a moment before: NaN had poisoned every distance, so no node ever
compared as nearer. Nothing logged, nothing exited non-zero.

`stops.txt` and `walk_nodes.txt` coordinates had no range check at all, so a
latitude of 500 loaded and put a station nowhere real — visible only much
later as a stop nothing is ever near.

`gtfs.ParseFinite` and `gtfs.ParseCoord` now sit at all four boundaries.
`walk` already imported `gtfs`, so one helper serves both packages; the `api`
package keeps its own, deliberately, because its job is to return 400 to a
caller while this one's is to refuse to load a file.

The ordering inside `ParseCoord` is the load-bearing part: finiteness is
checked *before* the bound, because a bound alone never rejects NaN. There is
a test named for that ordering, so reversing it fails by name.

## What a log line may say about a caller

A door-to-door query carries the caller's position: `from=19.01234,72.84567`
is about a metre. With a timestamp, a sequence of those is a movement history,
and nothing about routing needs it once the answer is sent.

`redact.go` coarsens coordinates to two decimal places — roughly 1.1 km,
enough to see that queries from one part of the city are failing and not
enough to name a building. The response to the caller keeps full precision:
they sent it, and echoing it back is how a swapped latitude and longitude gets
noticed. Two different audiences, two different threat models.

It is an **allowlist**. A parameter nobody has vetted is logged by name only.
A denylist protects the fields someone thought of and leaks every field added
afterwards, because leaking is the default and remembering is the exception.

Two paths leaked, and the worse one was `writeError`, which logs at `WARN` —
the *default* level, no `-v` required — and fires exactly when somebody has
fumbled their own coordinates. A test parses the package's AST and fails if
`RawQuery` appears outside `redactQuery()`, because the next person to type
`"query", r.URL.RawQuery` will be right in every way but one.

---

# Phase 6 — benchmarks

```
router/bench/            CLI: 1000 seeded queries, latency distribution, match rate
router/bench/fingerprint.go       the counters that reproduce, and `-check`
router/internal/*/bench_test.go   go test -bench: ns/op, B/op, allocs/op
docs/BENCHMARKS.md       generated by `make bench`, with machine specs
tools/check_docs.py      README's copied figures vs the files they came from
```

## Two tools because they answer different questions

`go test -bench` is the right tool for allocation and per-operation cost: it
handles warm-up, picks iteration counts and accounts for the allocator. It is
the wrong tool for a latency **distribution**, because it reports a mean over
an iteration count it chose itself.

Routing latency is not symmetric. Most queries are quick; a few cross the
whole network. A mean hides that tail behind the common case, and the tail is
what a user waits for. So `router/bench` runs a fixed set of seeded queries
once each, times them individually, and reports median, p95 and p99.

Nearest-rank percentiles, not interpolated ones: the number reported is always
a measurement that actually happened.

## The match rate sits next to the timings

Comparing two algorithms is meaningless if they are not computing the same
thing, so the benchmark re-checks that RAPTOR and the time-dependent Dijkstra
agree on every query and prints the rate beside the latencies. If it ever drops
below 100%, the report says in the body that the comparison cannot be read.

## Making the comparison fair cost more than running it

Two measurement artifacts had to be removed before the numbers meant anything:

1. **`container/heap` boxing.** TD-Dijkstra measured 3,361 allocations per
   query, every one of them an `item` boxed into an `any` by the standard
   library's interface. It made the algorithm look 33% slower than it is.
   Both searches now use a typed heap with sift operations written out.
2. **Unreachable pairs in the walking benchmark.** The walk graph is several
   components, so a random node pair is often unconnected. Both searches must
   then exhaust the whole component, and A*'s heuristic can prune nothing
   while still costing a haversine per node. Including those measured "how
   fast do these fail". Connectivity is now established before timing starts.

Both were found by reading the numbers and asking why, not by the code looking
wrong. That is the argument for generating a report rather than printing a
pair of timings.

## What the numbers say

RAPTOR is faster than the time-dependent Dijkstra on this data — about 1.4x at
the median and 2.4x at p95 — and the gap widens in the tail, which is where it
matters. It also allocates 6 times per query against the Dijkstra's 0, because
its round labels live in pooled scratch rather than on a heap.

A* against plain Dijkstra on the street graph is the more interesting result,
because it does **not** resolve cleanly: A* settles roughly 3.4x fewer nodes,
wins at the median, and *loses at p95*. The heuristic costs a haversine — four
trig calls and a square root — per node pushed, where Dijkstra's comparison is
an addition. On the long paths that make up p95, the heuristic prunes
proportionally less and the arithmetic dominates.

Fewer nodes explored is not the same as faster. That sentence is the whole
reason this phase exists.

## The machine is recorded, not assumed

The report states its load average at the start and end of the run. The hardware
table says what the machine *could* do; the load average says how much of it
this run actually got, and it is the variable that moves these numbers most.
Two benchmarks taken under load 4 and load 0.5 are not comparable, and without
that row nothing says which you are reading.

A single pass is enough for a large difference and useless for a small one.
RAPTOR versus TD-Dijkstra is a stable 1.37x on any run; the two footpath
strategies are within a few percent, where one pass cannot separate the
algorithms from the scheduler. That comparison is therefore repeated five
times, alternating which strategy runs first, and the report prints the
*spread* of the ratio alongside it. It also draws its conclusion from that
spread rather than asserting one — an earlier version hardcoded "the median
holds still, the p99 does not", which was true of the run it was written on
and would have printed a confident falsehood on any other.

## The reproducible half is checked; the rest is labelled

A committed generated file can go stale against its own generator and still
look current — `runFootpaths` was added to the harness and the report went
months without the section, describing an engine that no longer existed.

Timings cannot be verified. But rounds, routes scanned, nodes settled, edges
relaxed, feed counts and allocations per query depend on the algorithm, the
feed and the seed and on nothing else. Thirty such counters close the report,
and `make bench-check` regenerates it and fails if any moved. `allocs/op` is
in; `B/op` is not, having been observed to differ by one byte between runs —
a check that cries wolf is worse than none.

The design constraint is that **a check failing on every machine but one gets
deleted**. Restricting it to reproducible values is what makes it survivable,
and that is only possible because the two kinds of number were separated on
purpose.

---

# Phase 7 — the frontend

```
web/src/lib/api.ts         typed client; mirrors the Go DTOs by hand
web/src/lib/lines.ts       line colours, chosen for contrast and colour blindness
web/src/lib/combobox.ts    the station field's keyboard rules, as a pure reducer
web/src/lib/status.ts      what the live region announces after a search
web/src/components/        MapView (Leaflet), SearchPanel, JourneyList
web/public/sw.js           service worker; caches the shell, never a journey
web/vite.config.ts         dev proxy /api -> the Go engine
```

React 18 + TypeScript + Vite + Leaflet, with OSM tiles. No UI framework, no
state library: the whole app is one `App` component holding a dozen pieces of
state, and reaching for Redux at that size would be ceremony.

## Leaflet driven directly, not through a binding

`react-leaflet` is the idiomatic choice and would have been reasonable. The
map is driven directly instead: Leaflet owns its own DOM and mutates it
imperatively, which is precisely what React exists to avoid, so a binding
spends its effort reconciling the two and couples you to its support for your
React version.

The surface here is small — a tile layer, circle markers and polylines — so
the map lives in a ref, is created once, and effects push changes into it.
Each effect owns one `LayerGroup` and clears it on re-run, which is what stops
repeated searches piling up stale polylines.

## A dev proxy instead of CORS

`vite.config.ts` proxies `/api` to `localhost:8080`, so the browser sees a
single origin and the engine needs no CORS headers in development. CORS is
still supported (`-cors`) for a deployment that serves the two from different
hosts, but the default development path relaxes nothing.

## Drawing a journey

Ride legs are drawn through their intermediate stations rather than as a
straight line between board and alight, so the route follows the railway
instead of cutting across the city. The API returns intermediate stations as
ids; the client already holds `/stops`, so it resolves them locally rather
than the API repeating coordinates on every leg.

Walking legs are dashed and grey; ride legs take their line's colour and are
thicker. Every change point gets a ringed marker, because where you get off is
the part of a journey people most need to find on a map.

## Showing a Pareto set

The engine returns options where none is beaten on both arrival time and
number of changes. An unlabelled list leaves the user wondering why there is
more than one, so the two ends of the trade-off are named — "Fastest" and
"Fewest changes" — and each option carries a proportional ribbon of its legs
in line colours, which makes "one long train" versus "two short ones" legible
before reading any text.

## Times past midnight

GTFS times run past 24:00:00. Rendering `25:40:00` raw would confuse, and
wrapping it silently to `01:40` would lose the fact that it is the next day.
The client shows the wall-clock time with a marker, and journeys arriving
after midnight carry a `+1`.

## Accessibility is structural, not an attribute

Four defects here shared one shape: the screen looked right, so nothing
revealed them. They are worth listing because each is invisible to the only
check most people run, which is looking at it.

**The station field is a WAI-ARIA combobox.** Arrow keys, Home/End, Enter,
Escape, `aria-activedescendant`. The keyboard rules live in `lib/combobox.ts`
as a pure reducer, because the attributes *are* the feature and no amount of
testing the component tells you the reducer is right. Options are
`<li role="option">` and not buttons: making them buttons puts every
suggestion in the tab order, so Tab walks eight stations instead of leaving
the field.

**A journey card's button may not contain its own leg list.** It did. `<ol>`
is flow content and `<details>` is *interactive* content, neither of which a
`<button>` may hold — and an accessible name is computed from descendants, so
the control announced itself with the entire itinerary, 232 characters,
every intermediate station, on every focus. Moving the list to a sibling took
it to 49. Clicking "3 stops on the way" had also been firing the card's
`onSelect`, because the event bubbled.

**A label needs a role to survive.** The map was
`<div className="map" aria-label="Journey map">`. A bare `<div>` is
`role=generic`, where ARIA does not support `aria-label`, so the name was
discarded — while Leaflet had already set `tabindex="0"`, making it a
focusable element with no name and no role. `role="region"` fixes it.
Not `role="application"`, which would pass every keystroke to the widget for
more than it is worth when every endpoint is reachable from the combobox.

**An empty result is still a result.** The live region read
`journeys.length > 0 ? "N found" : ""`, so a search that found nothing
announced nothing: "Searching", then silence. The server always sends a note
explaining why, but it rendered in a plain `<p>` with no role. `lib/status.ts`
composes the announcement instead, and the note is read out when it is the
only answer there is.

The lesson that generalises: **query the way the accessibility tree is built,
not the way the DOM is written.** `getByLabelText` found the map's label
before the fix, because it matches the attribute.
`getByRole("region", { name })` goes through name computation and fails. A
test written the first way agrees with the bug.

## The stylesheet is tested, because jsdom does not apply it

Collapsed leg lists are hidden with the `hidden` attribute so `aria-controls`
can name a real element. But `hidden` hides via a *user-agent* rule of
`display: none`, and `.legs` sets `display: flex` — author styles win. Every
component test asserting `hidden === true` passes under jsdom, which applies
no CSS, while the shipped page would render all of them at once.

So `index.css` and `index.html` are read as bytes and asserted on directly:
the `[hidden] { display: none !important }` guard, the `sr-only` class not
using `display: none` (which would remove it from the accessibility tree and
silence every live region), and the referrer policy. Knowing what your test
environment does *not* simulate is part of knowing what your tests mean.

---

# Packaging — the image

```
Dockerfile                  two stages: golang:1.24-alpine -> distroless/static
.dockerignore               data/ and testdata/ never reach the daemon
testdata/smoke-feed/        three stops, two trips, four walk nodes
testdata/smoke_check.py     asserts one exact journey against a running server
```

The feed is **mounted, never baked in**. It is derived from a proprietary
archive, so an image carrying it could not be published, and one started
without it exits non-zero rather than serving something invented.

## Testing only the failure path proves less than it looks

The image job originally did two things: build the image, and check that
running it with no feed exits non-zero. Both are failure paths. An image whose
binary could load a feed but never plan a journey would pass both and show a
green badge.

The obvious fix — route a real query — is blocked by the same licensing rule
that keeps the feed out of the image: `data/gtfs` is gitignored, so a runner
has never seen it.

So the repository owns a feed of its own. `testdata/smoke-feed` is three stops
3 km apart on one route, two trips, and a four-node walk graph, written as
plain GTFS files rather than generated. `internal/feedtest` already builds
synthetic feeds, but its `Write` takes a `*testing.T`, so it cannot be reached
from a container; and a static fixture has a property a generated one does not
— the expected answer is *readable*, straight off `stop_times.txt`.

## The assertion is an exact journey, not a shape

`smoke_check.py` asserts a walk of 120 m to S1, a ride on trip `T1` of route
`R1`, and arrival at **09:20:00**. Not `count > 0`, and not HTTP 200: a smoke
test that only checks the shape of the reply passes when the router returns
the *wrong* journey, which is the failure most worth catching. A key the reply
does not carry is a mismatch, not something to skip — the same rule the
benchmark fingerprint and `tools/check_docs.py` follow, each having been
written after a checker that reported success while checking nothing.

Two details were settled by running it rather than reasoning about it. The
fixture's first draft put the stops 1 km apart; the router correctly walked
the whole 2.1 km and never boarded a train, so the test would have exercised
the walk graph and nothing else. Widening to 3 km makes the ride the only
sensible answer. And the fixture declares **no `feed_start_date`** — a dated
one would eventually expire and the smoke test would begin failing for a
reason that has nothing to do with the image.

Mutation confirms it bites: moving `T1`'s arrival at S3 by seven minutes fails
with `arrive is '09:27:00', expected '09:20:00'`, and three other mutants were
caught the same way.
