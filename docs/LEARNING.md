# Learning notes

What each phase taught, and the questions an interviewer is likely to ask
about it. Written to be re-read before an interview, so the answers are here
too — but the point is to be able to reconstruct them, not recite them.

---

# Phase 1 — Data investigation and the GTFS pipeline

## Concepts

### GTFS, in one page
A transit feed is a set of CSV files with foreign keys between them:

| file | one row is | key relationships |
|---|---|---|
| `agency.txt` | the operator | — |
| `stops.txt` | a place you can board | — |
| `routes.txt` | a named group of trips | → `agency_id` |
| `trips.txt` | one vehicle running once | → `route_id`, `service_id` |
| `stop_times.txt` | one trip calling at one stop | → `trip_id`, `stop_id` |
| `calendar.txt` | which days a `service_id` runs | — |
| `transfers.txt` | how changing between stops works | → `stop_id` |

The shape to internalise: `stop_times` is the big table (53,117 rows here),
and it is where a router spends its time. Everything else is small.

Two conventions that matter:
- **Times can exceed 24:00.** A trip departing 23:58 and arriving 01:40 is
  written `23:58:00` → `25:40:00`, not wrapped. Times are relative to the
  *service day*, not the clock.
- **`stop_sequence` defines order**, not the times. It must increase along the
  trip; gaps are allowed but we emit 1..n.

### Why a timetable router is not a graph shortest-path problem
Walking is time-independent: an edge costs the same whenever you arrive.
Transit is not — arriving at Andheri at 08:59 versus 09:01 can change your
journey by twenty minutes, because you catch a different train. So the cost of
an "edge" depends on *when you get there*, which is why plain Dijkstra over a
static graph is the wrong model and RAPTOR/time-dependent Dijkstra exist.
Phase 3 implements both.

### Transposing station-major data into trip-major
The source stores a day station-by-station: `local/W/ANDHERI` is a flat array
of 4-byte records, one per train calling there. GTFS wants the inverse. The
transposition is: read every station file, group records by train id, then put
each train's calls in travel order. That grouping is the whole job of
`pipeline/clean/trips.py`.

### Bit-packing
Each stop record is 4 bytes carrying a train id, a time, a platform and a
platform side. Time and train id share a byte: 12 bits each.

```
train_seq = b2 | ((b1 & 0x0F) << 8)        # low 8 bits + 4 high bits
minutes   = (b0 << 4) | ((b1 & 0xF0) >> 4) # high 8 bits + 4 low bits
```

12 bits holds 0–4095, so minutes could express 68 hours — but this source
never uses the headroom, which is exactly why times wrap at midnight and have
to be un-wrapped.

### Data provenance as an engineering concern
Three sources, three different problems: one had no licence but complete data,
one had a clean licence but was unreachable by script, one was openly licensed
and complete only for geometry. The design response was to **narrow the
dependency**: take only the timetable from the proprietary source, take
geometry from OpenStreetMap, and use each to validate the other. The 39 m
median agreement between them is what makes either trustworthy.

## Things that were not obvious until the data was examined

1. **Times wrap at midnight.** 93 trips cross it. The source stores `100` for
   01:40; GTFS needs `25:40:00`.
2. **186 trains are listed twice.** Through services appear in both lines'
   indexes under one train number. Emitting both creates a phantom trip and
   lets a router "transfer" from a train to itself.
3. **Branch lines break index ordering.** The Harbour index concatenates two
   branches, so a trip's station-index sequence can fall and then rise.
4. **Multi-line stations have one coordinate.** Dadar Western and Dadar Central
   are the same point, so an interchange there is a transfer *time*, not a walk.
5. **Day validity is prose**, in six different spellings, including one
   positive restriction (`Sunday Only`) that inverts the usual logic.
6. **Stale duplicate station files** ship alongside the real ones (985 records
   across five files) and must be dropped, not merged.

## Mistakes worth remembering

**A circular test.** The first investigation concluded that every
ordering anomaly was a midnight crossing. The test ordered stops by station
index, applied the un-wrap, then checked monotonicity — but the un-wrap
*forces* monotonicity by construction, so the check could never fail. The real
cause was branch crossing, and it only surfaced because an independent
validation gate (`implausible_trip_duration`) flagged trips "lasting" ten days.

Lesson: a test whose assertion is guaranteed by the transformation it is
testing proves nothing. Validate against something the transformation does not
control — here, physical plausibility.

**Counting before filtering.** The first coverage numbers included the stale
duplicate station files, overstating `stop_times` by 985. Count what you will
actually use.

## Likely interview questions

**Why build a GTFS feed instead of querying the timetable directly?**
GTFS is the input format every timetable routing algorithm in the literature
assumes, so it decouples data acquisition from routing: the pipeline can change
source entirely and the Go engine never changes. It also makes the data
testable on its own, and gives the project a second deliverable.

**How do you store times past midnight, and why not just wrap?**
As minutes past the service day's midnight, emitted as `25:40:00`. Wrapping
makes a trip appear to travel backwards in time, which breaks the monotonicity
every router relies on, and makes "the last train" unrepresentable.

**You found the same train listed on two lines. How did you detect and fix it?**
Grouped all trips by official train number and found 186 numbers on two
different lines. The longer listing is the complete run and the shorter is a
subset kept for the other line's station boards, so I merge them, keep the
longer stop sequence, verify the times agree on shared stops, and intersect
the day restrictions so the stricter one wins.

**Why not model Dadar Western and Dadar Central as separate stops?**
Because the data has one coordinate for Dadar, so the two platforms would have
identical positions and any computed footpath between them would be 0 m. A
minimum transfer time expresses the real cost (about 8 minutes across a
crowded footbridge) without inventing geometry. If per-platform coordinates
appeared, I would switch to parent stations — it is the one modelling choice
that would ripple into the router.

**How do you avoid silently merging two different stations?**
Three layers. Deterministic normalisation handles spelling and punctuation.
A hand-verified `aliases.csv` records every judgement call with its distance
evidence. Fuzzy matching only ever *prints suggestions*. On top of that, every
accepted match is checked against an independent coordinate, and a
disagreement over 400 m is refused — so a wrong alias fails the build instead
of relocating a station.

**Your feed has no Sunday service. Isn't that a gap?**
It is, and a deliberate one. The source's only day information is free text,
so a Sunday timetable could only be derived by subtracting "not on Sunday"
trains from the weekday set. That produces a plausible-looking schedule that
is wrong, because the railways publish a genuinely different Sunday timetable.
Returning nothing is a better failure than returning a confident wrong answer.

**How would you know if the upstream data changed under you?**
The golden tests assert the headline numbers — 3,328 listings, 186 merges,
3,142 trips, 123 stations — and the structural invariants separately. If
upstream changes, the golden tests fail and tell me the data moved; if my code
breaks, the structural tests fail. Those are different signals and I want to
be able to tell them apart.

**Why no pandas?**
At 53k rows the operations are joins, sorts and a group-by that the standard
library expresses directly. Zero dependencies means the phase installs
nothing, runs anywhere, and every import is explainable. I would reach for
pandas when the data outgrows memory-at-a-glance or when I want its join and
reshape semantics — which is Phase 2, where osmnx and networkx earn their place.

## Read before Phase 2

- GTFS `transfers.txt`: `transfer_type` 0–3, and what `min_transfer_time`
  means for a router
- Dijkstra on a walk graph, and why footpaths must be **transitively closed**
  for RAPTOR's footpath relaxation to be correct
- osmnx basics: `graph_from_polygon`, `network_type="walk"`, projecting to a
  metric CRS before measuring anything
- Why RAPTOR needs footpaths between stops rather than a full street graph

---

# Phase 2 — Footpaths from the walk network

## Concepts

### Why a timetable router needs footpaths at all
A journey is rarely train-only. Changing lines at Parel means walking to
Prabhadevi; reaching a station from an address means walking too. RAPTOR models
this as **footpaths**: directed station-to-station walking edges with a
duration. They are deliberately not a full street graph — RAPTOR works over
stops, so the street network is collapsed into stop-to-stop durations before
the algorithm ever runs.

### Transitive closure, and why RAPTOR demands it
RAPTOR works in rounds; round *k* is "journeys using at most *k* trips". After
each round it relaxes footpaths **once**. So if A→B and B→C exist but A→C does
not, a traveller walking A→B→C only gets there in the *next* round, which
RAPTOR accounts for as an extra trip — a transfer that never happened. Hence
the requirement: the footpath set must be transitively closed.

The uncomfortable corollary, which the data made concrete: **closure and a
distance cap are mutually exclusive.** 600 m + 600 m = 1,200 m, which no 1 km
cap can contain. Every real implementation picks one; we close exactly and warn
on long composed paths rather than pretend the cap is closed.

### Straight-line distance as an admissible lower bound
Great-circle distance can never exceed walking distance, so filtering candidate
pairs geometrically before routing them cannot discard a pair that would have
qualified. This is the same property that makes haversine an admissible A*
heuristic in Phase 4 — the lower-bound idea does real work twice.

### Graph connectivity is a thing to check, not assume
osmnx's default keeps only the largest connected component. If a station snaps
into an isolated fragment it becomes unreachable and its footpaths silently
vanish. Worth asserting: all 8 clusters came back as single components, and the
worst station snap was 55 m.

## The finding that mattered

Mumbai's rail corridors are **pedestrian barriers**. Measured detour factors
ran from 1.03× to **3.21×**:

- Matunga ↔ Matunga Road: 367 m apart, **1,178 m on foot**
- Kurla ↔ Tilaknagar: 1,167 m apart, **3,606 m on foot** (around a rail yard)
- Parel ↔ Prabhadevi: 290 m apart, 322 m on foot (1.11× — no barrier between them)

Consequence: a 1 km walking cap admitted only **two** interchanges out of 28
candidate pairs. Straight-line distance would have predicted far more. This is
exactly why footpaths are routed on a real network instead of estimated from
coordinates.

The cap was later raised to **1,300 m** — about a 17-minute walk — on that
evidence, which admits 14 interchanges including Matunga ↔ Matunga Road. The
number was chosen by looking at the measured distribution of real walking
distances, not by picking a rounder figure. A benchmark-shaped lesson in a
data-shaped place: the default that sounds reasonable and the default the data
supports are different numbers.

## Mistakes worth remembering

**A test that encoded my assumption instead of reality.** I wrote
`test_known_cross_line_interchanges_are_present` asserting Matunga ↔ Matunga
Road would be a footpath, because 367 m is obviously walkable. The data said
1,178 m. The fix was not to loosen the test but to invert it: there is now a
test asserting the pair is *excluded*, with the measured distance and the
reason in its docstring, so the surprise is recorded knowledge rather than a
thing to rediscover.

**A global default masquerading as an input.** `build_gtfs` read
`data/derived/footpaths.csv` unconditionally, so building a *synthetic* feed in
a test merged it with the *real* footpaths and errored on unknown stop ids. The
path is now an explicit parameter, and a mismatch is a hard error. A function
that silently reaches for global state is not a pure stage, however much it
looks like one.

## Likely interview questions

**What is a footpath in a transit feed, and why not just use a street graph?**
A directed stop-to-stop walking edge with a duration, in `transfers.txt`.
RAPTOR operates over stops, not street nodes, so the street network is
pre-collapsed into stop-to-stop durations. Keeping the street graph in the
routing loop would multiply the search space for no gain on this query type.

**Why must footpaths be transitively closed?**
Because RAPTOR relaxes them once per round, and a round is a trip. Without
closure a two-leg walk is charged an extra trip, so the Pareto front reports
transfers the traveller never made. And since closure cannot coexist with a
distance cap, that is a trade-off to state explicitly rather than a detail.

**How do you avoid downloading all of Mumbai's street network?**
Filter candidate pairs by straight-line distance first. It is a lower bound on
walking distance, so the filter cannot lose a qualifying pair, and it reduced
the problem to 8 clusters totalling ~169 km².

**Your feed only has two footpaths. Isn't that broken?**
No — it is the 1 km cap meeting Mumbai's geography. Walking distances here run
up to 3.2× the straight line because rail corridors are only crossable at
bridges, so genuine interchanges like Matunga ↔ Matunga Road measure 1,178 m.
I kept the specified 1 km default and made the cap a flag, with the measured
distances documented, so the decision to raise it is made on evidence.

**How would you validate footpaths without ground truth?**
Three cheap invariants that catch most errors: a walking route can never be
shorter than the straight line (a build gate); footpaths must be symmetric for
pedestrians; and every station must snap to the walk network within a few tens
of metres. Then one hand-checked case — Parel ↔ Prabhadevi at 322 m and 4.3
minutes, which matches the real walk.

## Read before Phase 3

- RAPTOR: rounds, marked stops, the route-scanning loop, target pruning
- Why RAPTOR routes are **stop-sequence groups**, not GTFS `route_id`s
- Pareto optimality over (arrival time, number of transfers)
- Time-dependent Dijkstra as a correctness oracle, and why agreeing on arrival
  time is a weaker claim than agreeing on the whole journey

---

# Phase 3 — RAPTOR, time-dependent Dijkstra, and the oracle

## Concepts

### Why timetable routing is not shortest-path
Walking is time-independent: an edge costs the same whenever you reach it.
Transit is not — reaching Andheri at 08:59 or 09:01 can change your journey by
twenty minutes, because you catch a different train. So "the cost of an edge"
is a *function of arrival time*, and plain Dijkstra over a static graph is
simply the wrong model.

There are two standard fixes, and this phase implements both:

1. **Expand time into the graph** (time-dependent / time-expanded Dijkstra):
   add a node per vehicle-at-stop event so every edge cost becomes constant
   again. Correct, conceptually simple, and large.
2. **Abandon the graph** (RAPTOR): work in rounds over the timetable arrays
   directly. No priority queue, no graph, and transfers fall out for free.

### RAPTOR in one paragraph
Round *k* computes the earliest arrival at every stop using at most *k* trips.
Each round collects the routes touching any stop that improved in the previous
round, scans each such route once along its stop array — riding the earliest
catchable trip and re-boarding whenever an earlier trip becomes available —
then relaxes footpaths. It stops when a round improves nothing. Because round
number equals trip count, the sequence of per-round arrivals at the destination
*is* the Pareto front over (arrival time, transfers).

### The two optimisations that make it fast
- **Marked stops**: only stops improved last round can lead to new
  improvements, so only routes touching those stops are scanned.
- **Target pruning**: an arrival that cannot beat the best known arrival at the
  destination can never contribute to an answer, so it is not propagated.

### Pareto optimality
A journey is *dominated* if another is at least as good on every axis and
better on one. Offering a dominated option is noise: nobody wants one more
change for the same arrival time. Keeping a per-round best and admitting a
round only when it strictly improves gives the non-dominated set directly.

### Bit-level and layout concerns
`int32` indexes rather than pointers, parallel slices rather than structs,
grouped by route then trip then stop. The whole network is a few hundred
kilobytes laid out this way, so the hot loop is sequential reads. This is the
same instinct as the Phase 1 decoder's bit-packing: the data is small, so make
it dense and let the cache do the work.

## The mistake worth remembering

**A buffer swap that silently disabled a feature.** The round-0 footpath
relaxation ran *after* I had already rotated the frontier buffers, so it read
an empty frontier and walking from the origin never happened. Nothing crashed
and most queries were unaffected, because most journeys begin with a train. It
surfaced only because a test asserted a walk-only journey from A to B.

Two lessons. First, the fix was to give the rotation a name
(`Searcher.rotate`) and call it in one place, rather than swapping slices by
hand at each site — an operation worth doing twice is worth naming. Second,
the test that caught it was the one case I nearly did not write, because
"obviously you'd just walk" felt too trivial to test.

## Likely interview questions

**Explain RAPTOR to someone who knows Dijkstra.**
Dijkstra explores by cost order and needs a priority queue and a graph.
RAPTOR explores by *number of trips*: round k is "everywhere you can be using
at most k trains". Each round scans whole routes as arrays rather than
relaxing edges, so there is no queue and no graph, and the round index gives
you the transfer count for free. On a timetable it is typically an order of
magnitude faster, and it answers "fastest with at most one change" natively.

**Why must round k read round k−1's labels when deciding what to board?**
Because boarding is what consumes a round. If round k could board using labels
it wrote in round k, one round could chain arbitrarily many trips, every
arrival would collapse into round 1, and the transfer counts — the whole
reason to use RAPTOR — would be fiction.

**What is target pruning and when does it help?**
Before propagating an arrival at a stop, compare it to the best arrival known
at the destination; if it cannot beat that, discard it. It helps most on long
queries where large parts of the network are reachable but irrelevant. It can
never change the answer, because a label worse than a known destination
arrival cannot be part of a better journey to that destination.

**Why do GTFS routes need regrouping before RAPTOR can use them?**
RAPTOR scans a route as one array of stops, so every trip on a route must
visit the same stops in the same order. GTFS `route_id` is an operational
label: this feed's `W-FAST` mixes trips that call at Andheri with trips that
skip it. Regrouping by actual stop pattern turned 9 GTFS routes into 375
RAPTOR routes. There is a second requirement too — trips on a route must not
overtake each other, because the earliest-catchable-trip lookup is a binary
search. The real feed had 2 overtaking cases, which the loader splits.

**How do you know your router is correct?**
By cross-checking it against a different algorithm rather than against my own
expectations. A time-dependent Dijkstra over a time-expanded graph computes
earliest arrival by completely different means; 1,000 seeded random queries
must give identical arrival times. A bug would have to exist identically in
both to survive. The arrival time is the weaker claim, so a separate check
replays each reconstructed journey against the timetable: every leg's
departure and arrival must match the trip it claims to use, legs must be
contiguous, and every train-to-train change must respect the interchange time.

**Why is agreeing on arrival time weaker than agreeing on the journey?**
Because a search can report the right number and hand back nonsense legs. The
oracle pins the number; the journey validator pins the itinerary. They fail
for different reasons, which is the point of having both.

**How did you choose the five-round cap?**
Measured it, rather than guessed. Comparing the 5-round cap against a 12-round
run over the same 1,000 queries, no query does worse — and the deepest optimal
journey uses exactly 5 trips. So the cap is sufficient with **zero** headroom
on this network, which is worth knowing: if the Metro is added in a later
phase, that test is the one that will catch the cap becoming too small.

**Is the engine thread-safe?**
The `Feed` is read-only once loaded, so any number of goroutines may share it.
A `Searcher` owns mutable scratch buffers and is not safe to share; Phase 5
keeps a `sync.Pool` of them over one `Feed`. Reusing scratch matters because
otherwise allocation, not routing, dominates the benchmark.

## Read before Phase 4

- k-d trees and uniform grids for nearest-neighbour lookup on ~123 points
- A\* with the haversine heuristic, and why admissibility (never
  over-estimating) is what preserves optimality
- Multi-source RAPTOR initialisation: feeding several k-nearest stations in as
  initial arrivals, each with its own walking offset

---

# Phase 4 — first and last mile

## Concepts

### Nearest-neighbour search, and why a grid can be exact
A uniform grid buckets points by cell. To find the k nearest to a query, scan
the query's cell, then the ring of cells around it, then the next ring. The
termination argument is the whole trick: anything in ring *r* is at least
`(r-1) * cellSize` metres away, so once that lower bound exceeds both the search
radius and the current k-th best distance, no later ring can contain anything
closer. That makes the result **exact**, not approximate — a distinction worth
being able to state, because grid-based search is often assumed to be a
heuristic.

### A* and admissibility
A* orders its queue by `f(n) = g(n) + h(n)`, where `g` is the distance walked
so far and `h` is an estimate of what remains. It returns the true shortest
path only while `h` never over-estimates (admissible); for a graph search where
nodes are settled once, you also want consistency,
`h(u) <= w(u,v) + h(v)`.

Great-circle distance to the target satisfies both, because a street's length
is measured along its shape and so is at least the chord between its ends.
Then the triangle inequality gives consistency directly. Over-estimate and A*
gets faster and sometimes wrong — which is exactly what happened here when a
test fixture contained a 2 km "street" between points 5.5 km apart.

### Multi-source and multi-target search
The textbook RAPTOR starts from one stop. Address-to-address needs several
starting stations, each reachable at a different time, and several finishing
stations, each a different walk from the door. Both generalise cleanly:
sources become round-0 labels at `departure + walk`, and targets contribute
`arrival + walk` when deciding what counts as having arrived. One search
handles the lot, which matters because target pruning needs a single bound
across all of them.

### Lower bounds do double duty
Straight-line distance is a lower bound on walking distance. In Phase 2 that
made the candidate-pair filter provably lossless. In Phase 4 it narrows access
stations before any routing, and it is the A* heuristic. The same property,
three jobs — worth recognising when it appears.

## The mistakes worth remembering

**A download that silently fetched a third of what it asked for.** Stations are
batched by latitude, so one batch spans several lines and its 1.5 km buffers
form a *MultiPolygon* of disjoint blobs — Jogeshwari on the Western line and
Rabale on the Trans-Harbour are 20 km apart. `osmnx.graph_from_polygon` fetched
only one blob of each MultiPolygon. No error, no warning: 11 batches downloaded
"successfully", 37,000 nodes landed on disk, and Goregaon had no walkable street
within 3.4 km.

What caught it was a validation gate, not the download: the exporter checks
that every station has walk network within 400 m, and 68 stations failed. Two
things to take from that. First, **a successful HTTP request is not a
successful download** — the only thing that proves you got the data is checking
the data. Second, my first explanation was wrong: I assumed the connected
components were the problem (I had wrongly kept only the largest, which was a
real but separate bug) and fixed that before measuring where the nodes actually
were. Measuring the merged graph's coverage directly took one query and would
have pointed straight at it.

**A test fixture that was physically impossible.** To test A* against Dijkstra
on non-geometric edge lengths, I added random links of 2–5 km between lattice
nodes that were up to 5.5 km apart. Some edges were therefore *shorter than the
straight line between their own endpoints*, which made the haversine heuristic
inadmissible, and A* returned a path 0.1 m longer than Dijkstra's.

My first instinct was that A* had a bug. It did not: the data was impossible.
The right fix was not to loosen the comparison but to **make the precondition
explicit** — the walk-graph loader now rejects any edge shorter than its own
chord, with the reasoning in a comment. An assumption the correctness of an
algorithm rests on should be enforced by the code that loads the data, not left
in the author's head.

## Likely interview questions

**How do you find the nearest station to a point, and why not just scan all of them?**
At 123 stations a linear scan is genuinely fine and I would not pretend
otherwise. The index earns its place on the walking network, which has ~100,000
nodes and gets snapped on every request. A uniform grid of 500 m cells answers
"k nearest within a radius" by expanding rings and stopping when the next ring
cannot contain anything closer, which is exact rather than approximate.

**Why a grid instead of a k-d tree?**
Mostly because the termination proof is three lines and the points are very
non-uniform, so a grid just has empty cells where a k-d tree's balancing buys
little. A k-d tree would also be a reasonable answer; what I would not accept
is an approximate structure here, because picking the wrong access station
changes the journey.

**What makes A* correct, and how would you know if it were not?**
The heuristic must never over-estimate the remaining distance. Great-circle
distance qualifies because a street is at least as long as the chord between
its ends. I know it holds because A* is cross-checked against plain Dijkstra on
the same graph: same answers, fewer nodes settled. On the real network that is
3.4× fewer nodes and 3.6× less time, with the same distances to the micrometre.

**Why consider several stations rather than the nearest?**
Because proximity and usefulness are different things. An address between Parel
and Lower Parel is metres from both, but they are on different lines, so which
is better depends on where you are going. Handing RAPTOR all of them with their
walking offsets lets the search decide, and since they go into one search it
costs almost nothing over a single source.

**Doesn't multi-source RAPTOR break target pruning?**
It would if you ran one search per candidate — each would prune against its own
destination arrival instead of the best across all of them. Doing it inside the
search keeps one bound: the minimum over targets of (best arrival at that
station + its egress walk).

**How do you avoid recomputing the walk graph for every request?**
It is loaded once and is read-only, like the feed. The per-request cost is
snapping two points and a handful of A* searches. The searcher's scratch arrays
are reused across queries using generation stamps rather than clearing 100,000
entries — the benchmark reports zero allocations per operation, which is how I
know.

**Your walk graph has several disconnected components. Is that a bug?**
No, and assuming otherwise was a bug of its own. The buffered area covers
150 km from Churchgate to Dahanu, and consecutive outer stations are 20 km
apart, so a 1.5 km buffer leaves real gaps. You genuinely cannot walk from
Dahanu to Churchgate, and A* reporting "unreachable" is correct. What must be
excluded is a tiny orphan fragment such as a stranded footway, because a
station snapping onto one would look routable and go nowhere — so components
below 25 nodes are dropped and every station is then checked to be within
400 m of a kept node.

**What happens if someone asks for a journey from the middle of the sea?**
It errors with the distance to the nearest walkable street. The planner refuses
to snap further than 500 m, because a silent snap would relocate the journey
and return a confident answer to a question nobody asked.

## Read before Phase 5

- `net/http` handler patterns and `chi` routing
- `context` deadlines, and propagating a request timeout into a search loop
- `sync.Pool` for per-request scratch over shared read-only state
- `log/slog` structured logging, and what belongs in a request log line

---

# Phase 5 — the HTTP API

## Concepts

### What belongs in a status code
A status code is a category, not a mood. The distinction that took thought
here was 422 versus 200-with-nothing. A coordinate in the Arabian Sea parsed
fine but cannot be served, so the request is unprocessable: 422. A Sunday
query parses fine *and* is served fine — the answer is simply that no train
runs, which is information, not failure: 200 with an empty list and a note.
Returning 404 for "no route found" is a common habit and it is wrong; nothing
was missing.

### Error codes are an API contract, messages are not
Clients branch on `error.code`. Once shipped, a code cannot change without
breaking them, so codes are few and stable (`invalid_parameter`,
`unknown_stop`, `outside_coverage`, `timeout`). The human `message` is free to
be reworded. Keeping them in separate fields is what makes that possible.

### Read-only state plus pooled scratch
The pattern worth remembering: separate what is *immutable after load* from
what is *mutable per request*. The feed and walk graph are the former, so every
goroutine shares one copy with no lock. Searchers are the latter, so they come
from a `sync.Pool`. Get that split right and the concurrency story is one
sentence; get it wrong and you reach for mutexes around things that never
change.

### Graceful shutdown
`srv.Shutdown(ctx)` stops accepting new connections and lets in-flight requests
finish. Without it, a redeploy cuts responses off mid-body, and the client sees
a truncated JSON document rather than an error it can retry.

## The thing I got wrong first

**Resolving a station to its coordinate and routing from there.** It looks
equivalent — Andheri *is* a point — but the planner then snapped that point to
the street network, charged the snap distance as a walk, and bracketed the
journey with two zero-length walking legs. `from=ANDHERI&to=CSMT` returned
three legs where it should return one.

The fix was a type: `plan.Endpoint` is either a `Point` or a `Stop`, and a
named stop short-circuits the first/last-mile search instead of going through
it. Worth noticing that the bug was invisible in the planner's own tests,
which only ever passed coordinates; it appeared the moment the API offered a
second way to say where you are.

## Likely interview questions

**How do you keep a routing engine safe under concurrent requests?**
By splitting state. The feed and walking network are built once at startup and
never written again, so any number of goroutines read them without
synchronisation. Everything mutable — the round labels, the distance arrays —
lives in a searcher that comes from a `sync.Pool` and goes back when the
request ends. There is no mutex anywhere in the request path, and a `-race`
test with 64 overlapping requests is what backs that rather than the design
merely looking right.

**Why pool the searchers instead of allocating per request?**
A walk searcher owns an array sized to the graph, about 100,000 float64s, and
a RAPTOR searcher owns rounds × stops. Allocating those per request puts
hundreds of kilobytes of garbage per query on the heap, and the benchmark
would then be measuring the allocator. Pooling makes the steady-state
allocation per request effectively zero.

**A client asks for a route on a Sunday and there are no trains. What do you return?**
200 with an empty journey list and a note explaining why. The request was
well-formed and the server answered it correctly; "no trains run" is the
answer. I reserve 4xx for requests I cannot act on — a malformed time, an
unknown stop, a coordinate outside the walking network.

**How would a user report a bug in a specific request?**
Every response carries an `X-Request-Id`, every error body repeats it, and the
structured log line for that request is keyed on it. They quote the token and
we find the exact request with its parameters, status and duration.

**Your timeout does not interrupt the search. Is that a problem?**
Not at this size, and I would rather state the limitation than pretend
otherwise. A full door-to-door plan here is well under a millisecond, so the
context is checked between stages rather than inside the relaxation loops —
polling per edge would cost more than it could save. `http.TimeoutHandler`
still bounds the response, so a client always gets an answer. If the graph grew
by an order of magnitude I would push cancellation into the loops.

## Read before Phase 6

- `testing.B`, `b.ReportMetric`, and why `-benchmem` matters for this engine
- percentile latency from a sample, and why p95 is reported rather than a mean
- how to state machine specs so a benchmark number means something later

---

# Phase 6 — measuring, and being wrong about it

## Concepts

### Why percentiles, not means
Latency distributions in routing are skewed: a long right tail of queries that
traverse the whole network. The mean sits somewhere unhelpful between the
common case and the tail. The median says what a typical request costs; p95
and p99 say what a bad one costs, and a bad one is what a user remembers.
Nearest-rank percentiles report a value that was actually measured rather than
interpolating between two.

### A benchmark is an experiment, and experiments have artifacts
Two separate measurement bugs changed the conclusions here, and neither was
visible in the code:

- `container/heap` takes `any`, so every push boxes. TD-Dijkstra was paying
  3,361 allocations per query for the standard library's calling convention,
  not for its algorithm — a 33% penalty that would have been reported as
  RAPTOR's advantage.
- The walking benchmark was timing unreachable node pairs. Both algorithms
  exhaust the component and fail, A* paying for a heuristic that can prune
  nothing. That measured failure speed and called it search speed.

The lesson is procedural: when a benchmark result surprises you, suspect the
measurement before the algorithm.

### Fewer nodes explored is not faster
A* settled far fewer nodes than Dijkstra on the street graph and still lost
at p95, because its heuristic cost a haversine per node pushed — four trig
calls and a square root — against an addition and a comparison. Node counts
are a proxy for work, and a proxy can be wrong when the per-node cost differs.

> **Later addendum.** This was diagnosed correctly and then left alone for too
> long. Profiling the API under load showed the same haversine was 27% of all
> server CPU, and replacing it with a chord over precomputed Cartesian
> coordinates made A* win at every percentile while settling the same nodes.
> The analysis above was right; the mistake was treating it as an explanation
> rather than a to-do. See *A profile is worth a hundred guesses* below.

## The claim I had to retract

Earlier in this project I reported that A* was "3.6x faster and explores 3.4x
fewer nodes" than Dijkstra. The node count held up. The speed did not: that
measurement was taken on a synthetic 3,600-node lattice with uniform edge
lengths, which is close to the best case for a geometric heuristic. On the real
street graph, with the measurement artifact removed, A* is about 1.5x faster at
the median and *slower* at p95.

(That p95 loss has since been fixed — not by re-measuring, but by making the
heuristic cheaper. A* now wins at every percentile. The retraction stands as
written: it was true of the code at the time.)

Reporting a synthetic number as though it described the real system is the
exact failure the project brief warns against: "do not claim any algorithm is
faster without benchmarking it on the same data and queries." I did it anyway,
in passing, in a progress note. Worth remembering that the rule is easiest to
break when you are not formally benchmarking.

## Likely interview questions

**Is RAPTOR faster than Dijkstra?**
On this data, yes: about 1.4x at the median and 2.4x at p95, over 1,000 seeded
queries where both agree on the answer 100% of the time. I would not state it
more strongly than that, because it is one network of 123 stops — the result
could differ on a dense bus network with thousands of stops and far more routes
per stop.

**Why does RAPTOR win more in the tail than at the median?**
Because its work is bounded by rounds. Five rounds over the routes touching
marked stops is roughly the same cost whatever the query, whereas Dijkstra's
settled-node count grows with how much of the network a long journey reaches.
The hard queries are where the structural advantage shows.

**Your A* explores fewer nodes but is sometimes slower. Why keep it?**
Because it wins at the median, where most requests live, and because the
first/last mile runs several short searches per plan — exactly the shape A*
suits. If the p95 mattered more than the median I would reconsider, or make
the heuristic cheaper by projecting coordinates to metres once at load and
using Euclidean distance, which is still admissible and has no trig.

**How do you stop a benchmark from lying to you?**
Fix the seed so the queries are identical across runs, record the machine, run
each query once and time it individually rather than trusting an averaged
loop, and print the correctness match rate next to the timings so a comparison
between two algorithms is visibly a comparison of the same computation. And
when a number surprises you, check the harness first.

**What would you measure next?**
The API under concurrent load, which these numbers do not cover at all —
single-query latency says nothing about behaviour at 500 requests per second
with a pool under contention. That needs k6 or vegeta against `make serve`.

## Read before Phase 7

- Leaflet layers, polylines and fitBounds
- debouncing user input against an HTTP API
- rendering a Pareto set so "fastest" and "fewest changes" are both legible

---

# Phase 7 — the frontend

## Concepts

### Imperative libraries inside a declarative framework
Leaflet owns a DOM subtree and mutates it. React wants to own the DOM and
derive it from state. The standard reconciliation is a binding library; the
alternative is to give the imperative library a `ref` it can own, create it
once in an effect with an empty dependency list, and let other effects push
changes in. The rule that makes the second approach work: **one effect owns
one layer group and clears it on every re-run.** Forget the clear and
repeated searches silently accumulate polylines.

### Proxy beats CORS in development
A dev-server proxy makes the browser see one origin, so no CORS headers are
needed and nothing is relaxed to make development work. Keep CORS as an
explicit, single-origin option for deployments that genuinely need it rather
than as the default.

### Pareto sets have to be explained, not just listed
The engine returns options that are each best at something. Shown as a bare
list they look like arbitrary duplicates. Naming the ends of the trade-off —
"Fastest", "Fewest changes" — turns a confusing list into a choice.

### Domain details leak all the way to the UI
`25:40:00` is a correct GTFS time and a nonsense clock reading. The decision
made back in Phase 1 — store times past midnight rather than wrapping them —
reappears here as a rendering rule. A data convention chosen for the router's
correctness still has to be translated for a human at the other end of the
stack.

## Likely interview questions

**Why not react-leaflet?**
It would have been a reasonable choice and I would not argue hard against it.
I drove Leaflet directly because the surface is small — a tile layer, circle
markers, polylines — and a binding's job is reconciling two models of the DOM,
which is cost I did not need to pay, plus a dependency that has to track my
React version. The pattern is a ref for the map, one effect to create it, and
one effect per layer group that clears before redrawing.

**How does the map avoid redrawing everything on each state change?**
Separate effects with separate dependency arrays: stations redraw only when
the station list changes, the journey only when the selection changes, the
endpoint pins only when an endpoint moves. The map itself is created once.

**How do you keep a slow response from overwriting a newer one?**
Every search aborts the previous `AbortController` before starting. Without
that, a slow query issued first can land after a fast one issued second and
replace correct results with stale ones — a bug that only appears on a bad
connection, which is exactly when the user is least forgiving.

**How do you draw a train route that follows the railway?**
The API returns each ride leg's intermediate stations as ids, and the client
already holds the full station list from `/stops`, so it resolves them locally
and draws a polyline through them. Sending coordinates on every leg would have
made the route response substantially larger for data the client already has.

**How did you choose the line colours?**
For contrast against a muted basemap and from each other, including under
common forms of colour blindness — the pairs most likely to appear together
(Western against Central, Harbour against Trans-Harbour) differ in lightness
as well as hue, so they stay distinguishable in greyscale. Colour is also
never the only signal: walking legs are dashed and thinner regardless.

## Read before the later phases

- Docker multi-stage builds: Go binary plus static assets in one small image
- GitHub Actions: caching Go modules and npm, and running the pipeline tests
- k6 or vegeta against `make serve`, which is the measurement Phase 6 is missing

---

# Independent validation

## The concept worth keeping

**Your own validator tests your own understanding.** `build_gtfs.py` checks
monotonic times, referential integrity and plausible durations — every one of
those is a rule I decided mattered. If I had misread the GTFS specification,
my checks would enforce the misreading faithfully and report a clean build.

The only way out of that loop is a validator somebody else wrote. The
MobilityData validator is the reference implementation; running it is the
difference between "valid by our rules" and "valid". It found three real
defects our 169 tests could not, because none of them was a rule we knew to
write.

## Accepted lists, or: how not to neuter a validator

A validator you run and then ignore is decoration. The pattern here: every
notice must either be **fixed** or appear in an `ACCEPTED` dict **with a
written reason**, and anything not in that dict fails the run. A test asserts
that no acceptance is shorter than a sentence, and a second test forbids ever
accepting the structural codes (`foreign_key_violation`,
`missing_required_field`, and friends) however noisy they become.

That is what stops the familiar-noise problem: without it, the twenty-third
`unknown_column` trains you to skim, and the one new error scrolls past.

## Likely interview questions

**You wrote your own validation. Why run someone else's too?**
Because mine encodes my reading of the spec. If that reading is wrong, my
checks enforce the error and report success. An independent implementation is
the only thing that can catch a misunderstanding rather than a mistake. It
found three real defects — an over-long `route_short_name`, inconsistent
casing, and a missing contact URL — none of which I would have thought to test.

**The brief said gtfs-kit. Why MobilityData?**
Because gtfs-kit removed its validator in v11 and its own docs now point at
MobilityData's. I still use gtfs-kit as a second structural reader — a
different library parsing the feed and agreeing on every row count is
independent evidence the writer is sane — but pinning an old release to
resurrect a weaker, unmaintained checker would have been the worse choice. I'd
rather deviate from the brief and say why than follow it into a dead end.

**You accepted 28 notices. Isn't that just silencing the tool?**
It would be if acceptance were silent. Each one is a dict entry with a reason
in prose, anything unfamiliar fails the run, and the structural codes can never
be accepted at all. The accepted set is a record of decisions, not a mute
button — and it is reviewable in a diff.

**Which accepted notice are you least comfortable with?**
`unknown_file` for `walk_nodes.txt` and `walk_edges.txt`. They genuinely are
not GTFS, and the clean fix is a separate directory with its own flag on the
engine. I left them because it would mean threading a second path through the
loader, the CLI, the server and the planner for a cosmetic gain. If the feed
were ever published for others to consume, I would move them first.

---

# Load testing

Phase 6 benchmarked one query at a time, in process. It left one question
open, and it was the one most likely to matter: the `Planner` is shared by
every request and its scratch space comes from `sync.Pool`s, so what happens
when requests arrive at once? `make load` answers that. Full results and
method are in `docs/LOAD_TESTING.md`.

## Concepts

### Open vs closed load models

This is the idea that makes or breaks a load test, and it is easy to get
wrong.

A **closed** model fixes the number of virtual users. Each one waits for its
response before sending the next request. That means when the server slows
down, the test sends *fewer* requests per second — the load generator backs
off, the queue never builds, and the overload behaviour you were trying to
find never happens. You end up measuring a system that politely paces itself.

An **open** model fixes the *arrival rate*. Requests are issued on a schedule
regardless of whether earlier ones have come back, so the queue is allowed to
grow. Real users behave this way: nobody waits for your p99 before deciding to
open the app.

Closed models aren't wrong — they model a fixed pool of clients, like a
connection pool or a batch worker. They're just wrong for a public HTTP API.
This test uses k6's `constant-arrival-rate` and `ramping-arrival-rate`.

The corollary is that **dropped iterations are the most important number in
the output**. If the generator could not start a request on schedule, the
offered rate was never actually delivered, and every latency figure in that
run is an understatement. A load test that reports a beautiful p95 while
silently dropping a third of its iterations is worse than no test.

### Little's Law, and why it sizes the VU pool

Concurrency = arrival rate × latency. At 200 req/s and 5 ms, you need one
busy VU. This is why the steady scenario preallocates VUs from the rate
rather than guessing: if k6 has to allocate more mid-run, the allocation shows
up as a latency spike caused by *the load generator*, and you spend an hour
chasing a bug in your server that was never there.

It is also the sanity check on the results. At 600 req/s the run peaked at 6
VUs — 600 × ~4.3 ms ≈ 2.6, same order. If the observed concurrency had been
wildly off, the test would have been measuring something other than what it
claimed.

### Thresholds turn a load test into a gate

A load test whose output a human reads is a thing that gets run once and then
rots. Encoding the expectation as a threshold makes it a pass/fail check that
exits non-zero, which is the difference between "I measured this in October"
and "this is still true."

Two details matter. **Split thresholds by request kind.** A door-to-door query
does roughly 10× the work of a station-to-station one, so a single aggregate
p95 over a mixed workload moves whenever the *mix* changes — it measures the
test, not the server. **And set them from measurement, with headroom.** The
limits here are ~5–10× the observed values, which sounds lax but is the point:
this runs on a laptop next to a browser, and a threshold that fails for
unrelated reasons gets deleted within a week.

### Measure what the server did, not just how long it took

Latency alone can't tell you two runs are comparable. A server returning "no
journey found" for everything looks *fast*. So the script records work
counters pulled from the response: journeys returned, RAPTOR rounds, walk
nodes settled, and the share of empty results — with a threshold on the last
one, asserting the run was actually routing.

`lokal_walk_nodes_settled` turned out to be the most useful of them. It sits
at 0 for station queries and p95 ≈1,300 for door-to-door, which is direct
confirmation that the two request kinds exercise the paths they're supposed
to, rather than something being silently short-circuited.

### Expected failures have to be taught to the tool

k6 treats every 4xx as a failed request. A door-to-door query near Diva Jn or
Mumbra correctly returns 422 — those stations have no OSM pedestrian network
near them — so the default would have produced a permanent background failure
rate, under which a real 5xx would be invisible.

`http.setResponseCallback(http.expectedStatuses(200, 422))` keeps
`http_req_failed` meaning "the server broke", and the 422 rate is recorded as
its own metric so a coverage regression still shows up. The general lesson:
when a signal is noisy by design, fix the definition of the signal rather than
raising the threshold until it stops complaining.

## What it found

Capacity is **~1,200 req/s** for this mix before the queue outgrows the
drain. Below that, nothing drops. Above it, latency goes superlinear.

Two results worth remembering:

**The server queues rather than failing.** Not one 5xx below 2000 req/s, even
with a 6,698-request backlog. The `http.TimeoutHandler` only starts shedding
at roughly 3× capacity. For a read-only API that is exactly right.

**The pools held.** No errors, no starvation. When demand exceeded supply the
`sync.Pool` just allocated, which is what it's for.

## The thing I got wrong, and what the profile said

I first wrote that the ceiling was **not CPU**, because at the knee the server
used ~3.6 of 12 cores and k6 ~2.2, leaving half the machine apparently idle.
I listed three suspects: the per-request goroutine and buffer
`http.TimeoutHandler` allocates, GC pressure from JSON encoding, and loopback
TCP.

**The conclusion was wrong and all three suspects were wrong.** Both errors are
worth keeping, because they're the same class of mistake twice: trusting a
number without checking what it measures.

### Error one: `%CPU` is not throughput

`%CPU` counts *time scheduled on a core*. It says nothing about work done —
and this machine's cores are not interchangeable. An i5-1334U is 2
performance cores (4.6 GHz, hyperthreaded) plus 8 efficiency cores (3.4 GHz)
in a 15 W package. A thread parked on a throttled E-core reports 100% CPU
while doing a fraction of a P-core's work.

Measured, the machine's parallel speedup for the engine's hottest operation
tops out at **4.7x a single core at 12 workers**, not 12x. So "3.4 cores for
the server plus 2.2 for the generator" was close to saturating the box, not
leaving it idle. The ceiling *is* throughput — I was reading the wrong meter.

The sub-lesson: my first version of that scaling table ran ascending with no
cooldown, and showed throughput peaking at 8 workers then collapsing to 1.5x
at 12. That would have produced a confident write-up about Go scheduler
collapse on hybrid CPUs. It was heat. Running the levels in descending order
with a 20 s gap gives a clean monotonic curve. Third time in this project a
benchmark artifact nearly became a finding.

### Error two: guessing where time goes

The profile took ten minutes and settled it. 30 s at 1200 req/s:

| | share of server CPU |
|---|---|
| `walk.Searcher.search` (A\*) | **61.2%** |
| `spatial.HaversineM` | **30.2%** |
| `raptor.Searcher.Search` | 17.6% |
| `encoding/json` | 1.8% |
| `runtime.mallocgc` | 1.1% |

The A\* heuristic dominates: `Graph.StraightLineM` is 28.3% of all server CPU,
92% of it inside `HaversineM`. Roughly **27% of everything this server does is
trig** — `math.Sin` 11.2%, `math.Asin` 10.2%, `math.Cos` ~5.8%.

Meanwhile `TimeoutHandler` was 6.7% of allocated *bytes* and negligible CPU,
JSON was 1.8%, and GC was 1.1%. I would have spent a day optimising things
worth under 3% combined.

What makes this satisfying is that it's the Phase 6 result from the other
direction. The benchmark already said A\* settles 3.4x fewer nodes but loses
at p95 because "the haversine heuristic costs four trig calls per node where
Dijkstra costs an addition." I wrote that sentence and still didn't predict
the hot spot. A micro-benchmark told me the shape; only the profile told me
the magnitude.

### What I'd do next

Cheapen the heuristic. An equirectangular approximation needs one `cos`
precomputed per search instead of three trig calls plus an `asin` per node
popped. The constraint is admissibility — A\* is only correct if the heuristic
never *over*estimates — so it needs a safety factor and re-verification
against the oracle and `Graph.checkEdgeLengths`. Worth ~20-25% of server CPU
if it holds, and it wouldn't change how many nodes get settled, which
`lokal_walk_nodes_settled` already records. That means the load test can tell
a real win from an accidentally easier workload.

Second: `spatial.Grid.Nearest` allocates 580,503 objects (~11 per request,
~23% of bytes), almost certainly a result slice that could be pooled the way
the searchers already are.


## Likely interview questions

**Why not just run 100 virtual users and see what happens?**
Because that's a closed model: each VU waits for its response, so if the
server slows down the test sends fewer requests and the queue never builds.
It measures a system that paces itself to whatever the server can manage,
which is the opposite of what overload testing is for. Fixing the arrival
rate instead lets the queue grow, which is what real traffic does.

**What's the first number you look at in the output?**
Dropped iterations. If the generator couldn't keep the schedule, the offered
rate wasn't delivered and every latency percentile below is an understatement.
It's the threshold I'd never relax.

**How did you choose the thresholds?**
Measured first, then set them at roughly 5–10× with headroom, split per
request kind. Splitting matters because door-to-door does ~10× the work of a
station query, so an aggregate p95 would drift whenever the mix changed and
tell me nothing about the server.

**Your load test shows the server maxing at 1200 req/s on 12 cores. Isn't
that slow?**
That framing contains the mistake I made. They aren't 12 equivalent cores —
it's 2 performance cores and 8 efficiency cores in a 15 W laptop chip, and
measured, its parallel speedup tops out at 4.7x single-core, not 12x. The
server plus the load generator were close to saturating it. The profile then
showed 61% of server CPU in the A\* walk search and 27% in trig inside the
heuristic, so the bottleneck is real work, in a place I can point at.

**Walk me through how you found that.**
`net/http/pprof` behind an opt-in flag, on its own listener, driving the API
at the knee with k6 and capturing a 30 s CPU profile from the steady state.
Separate listener for two reasons: the API wraps handlers in a 5 s
`TimeoutHandler`, which would truncate a 30 s profile every time, and
`/debug/pprof` shouldn't be reachable through the public router at all.

**Why is the profiler's own overhead not a problem?**
It is, a bit — the profiled run dropped 859 iterations at a rate that was
clean without profiling, which is about the 5% you'd expect. That's fine for
*attribution*, which is what a profile is for. It's not fine for capacity
numbers, so those come from unprofiled runs. Same reason block and mutex
profiling sit behind a second flag: they record every blocking event and would
change the thing being measured.

**What surprised you?**
How wrong my guesses were. I'd named `TimeoutHandler`, JSON encoding and
loopback TCP. They came to 6.7% of allocated bytes, 1.8% of CPU and 1.1% of
CPU respectively. I'd have spent a day optimising things worth under 3%
combined, and the actual answer — the haversine heuristic — was something
Phase 6 had already told me about in a sentence I wrote myself.

**Why is the load generator on the same machine a problem?**
It competes for the same cores — k6 used about 2.2 of 12 at the knee — so
every figure is a lower bound on what the engine would do with a generator
elsewhere. It also distorts tail latency more than capacity, which is why I
trust the ~1200 req/s number more than the p99s around it.

**What doesn't this test tell you?**
Anything about sustained behaviour — the longest run is 100 seconds, so a slow
leak or unbounded pool growth wouldn't show. Also nothing about real network
latency, TLS, or cold start after a deploy. It's a concurrency test, not a
soak test.

**You seeded the random query generator. Why bother?**
So iteration *n* issues the same query in every run, whatever the VU count.
Otherwise two runs draw different queries and a latency difference can't be
told apart from a difference in the workload — you lose the ability to say
whether a change made anything faster.

---

# A profile is worth a hundred guesses

The load test said capacity was ~1,200 req/s. The profile said 27% of all
server CPU was trigonometry inside the A* heuristic. This is what came of
acting on that.

## Concepts

### Precompute the expensive part of a distance

Haversine costs two sines, two cosines, an arcsine and a square root, and the
A* heuristic calls it once per node popped. But the *inputs* — each node's
latitude and longitude — never change. Only the pairing changes.

So project every node once at load onto a sphere in Cartesian coordinates:

```
x = R·cos(φ)·cos(λ),  y = R·cos(φ)·sin(λ),  z = R·sin(φ)
```

and the heuristic becomes the **chord** between two points, which is three
subtractions, three multiplications and a square root. No trigonometry in the
search at all. 62k nodes × 3 × 8 bytes ≈ 1.5 MB of memory to delete 27% of the
CPU. The general move: when a hot function's arguments come from a small fixed
set, the expensive part of it is usually loop-invariant in disguise.

### Chord vs arc, and why the cheap approximation is the wrong one

The obvious substitute is the equirectangular approximation. It is fast and
accurate — and it can **over-estimate**, which silently destroys A*'s
optimality guarantee. A* with an over-estimating heuristic still returns a
path and still reports success; it is just not necessarily the shortest. You
would need a safety factor, and you would have to justify its size.

The chord needs no such argument, because a straight line through a sphere is
never longer than the arc over its surface. That gives, for free:

```
ChordM(u,v) ≤ greatCircle(u,v) ≤ edgeMetres(u,v)
```

and since the chord is a plain Euclidean distance it satisfies the triangle
inequality exactly, so `h(u) ≤ w(u,v) + h(v)` — **consistency**, which is
stronger than admissibility and means no node is ever re-expanded.

The accuracy loss is nothing at these scales: chord and arc differ by a
relative (d/R)²/24, about three parts in a hundred million over a 5 km walk.
Measured on the real graph, within 5 km the chord understates the arc by at
most 5 mm — and essentially all of that 5 mm is the deliberate safety margin
below, not the geometry.

### Exact in mathematics, not quite in float64

The inequality above is a theorem. The test still failed.

The Cartesian coordinates are ~6.4×10⁶ m, where one ulp is ~1.2×10⁻⁹ m, and
the chord subtracts two such numbers to get a difference of metres. That
cancellation leaves an absolute error around 10⁻⁸ m. Haversine works from
*angle differences* and never forms the large intermediate, so it is much
better conditioned for short distances. Result: for two nodes 60 m apart, the
computed chord came out a few nanometres **above** the computed arc.

Nanometres do not matter physically. They matter logically: "provably
admissible" stops being provable. The fix is to shrink the heuristic's sphere
by one part in a million, which folds into the precomputed coordinates and
costs nothing at query time. The margin is ~1 mm per km — a hundred thousand
times the rounding error it absorbs, and still a hundred times *smaller* than
the ±0.06 m the graph already loses by storing edge lengths as float32.

The lesson worth keeping: a proof about real numbers is not a proof about
floating point, and the gap shows up exactly where you subtract large numbers
to get small ones.

### Measure the thing that shouldn't change, too

The headline was 1.51x on `BenchmarkAStar`. The number I actually trusted was
**nodes settled: 11,040 before, 11,034 after**. Unchanged node counts prove
the heuristic is exactly as strong, so the speedup is arithmetic rather than
a search that got lucky or a workload that got easier. Without that control,
"faster" and "exploring less thoroughly" are indistinguishable.

The load test records the same quantity as `lokal_walk_nodes_settled`, which
is why it is in there.

## Reading your own numbers honestly

Three things flattered this change, and all three needed saying out loud.

**The microbenchmark overstates it.** `BenchmarkAStar` searches node pairs
≥500 m apart across the whole graph, settling ~11,000 nodes. Real door-to-door
walks settle a p95 of ~1,400. On shorter searches the per-node heuristic is a
smaller slice of each query, so 1.51x is the ceiling, not the typical case.
The defensible service-time number is from 200 req/s, far from saturation:
**about 30%**.

**An 8x percentile improvement is not an 8x speedup.** At 1200 req/s the
door-to-door p95 went 144.6 ms → 18.4 ms. That is queueing: near saturation
latency goes roughly as 1/(capacity − load), so a 30% cut in service time
collapses the queue and the percentile falls much further than the service
time did. Both numbers are true; quoting the 8x as a speedup would not be.

**Total server CPU barely moved** — 335% → 326% at the same offered rate.
Consistent with the above, and worth reporting precisely because it looks like
it contradicts the headline.

## Likely interview questions

**You found the bottleneck was a heuristic. Why not just drop the heuristic
and use Dijkstra?**
Because the heuristic still wins — it settles 2.2x fewer nodes. The problem
was never that A* explored badly, it was that each node cost four trig calls.
Fix the constant factor and you keep the asymptotic win. After the change A*
beats Dijkstra at every percentile instead of losing at p95.

**Why a chord through the Earth rather than a faster flat-earth
approximation?**
Admissibility. Equirectangular can over-estimate, and an over-estimating
heuristic breaks A*'s optimality silently — you still get a path, it just
might not be shortest. A chord can never exceed its arc, so correctness falls
out of geometry instead of a tuning constant I'd have to defend.

**Doesn't a chord under-estimate, making the heuristic weaker?**
Yes, by (d/R)²/24 — about 3 parts in 10⁸ over a 5 km walk. Node counts were
identical before and after, so it cost nothing measurable. A weaker heuristic
is safe anyway; a stronger one is what breaks correctness.

**Your test failed on a theorem. What happened?**
Floating point. The Cartesian coordinates are ~6.4 million metres and the
chord subtracts them to get metres, so cancellation leaves ~10⁻⁸ m of error,
while haversine is better conditioned because it works from angle differences.
The computed chord could exceed the computed arc by nanometres. I shrank the
heuristic's sphere by 1 ppm, which folds into the precomputed coordinates and
costs nothing — a margin a hundred thousand times the error, and still smaller
than the float32 quantisation the edge lengths already carry.

**How do you know the speedup is real and not a different workload?**
Nodes settled were unchanged, 11,040 vs 11,034. Same search, same strength,
less arithmetic. That's the control.

**What's the honest speedup number?**
About 30% on service time, measured at 200 req/s where there's no queueing.
The 1.51x microbenchmark searches 8x further than production queries do, and
the 8x p95 improvement at 1200 req/s is a queueing effect near saturation.

**What's next?**
`spatial.Grid.Nearest` — 9.3% of server CPU, and all the haversine that's left
is inside it. That's coordinate snapping, not the search. It also allocates
~11 objects per request. *(Done — see below.)*

---

# The same trick twice, and an allocation that wouldn't die

`spatial.Grid.Nearest` turns a coordinate into the nearest walkable node. Every
door-to-door request does it at both ends. It was 9.3% of server CPU and all
the haversine that remained after the heuristic change.

## Concepts

### Rank by a cheap monotone proxy, measure exactly at the end

A nearest-neighbour scan over 500 m cells examines ~600 points to return one.
The old code called haversine on every one of them.

But a scan only needs to *order* candidates — it doesn't need their distances
until it returns. The chord grows monotonically with the arc, so ranking by
squared chord gives exactly the same winner, with no trigonometry and no
square root. Exact haversine then runs on the handful of points actually
returned, so the distance a user is shown is unchanged to the last bit.

The general pattern: **separate the comparison key from the reported value.**
A comparison key only has to be order-preserving; it can be far cheaper than
the real quantity. Squared distances instead of distances is the classic case,
and this is the same idea one step further.

One care point: the `maxDistM` cutoff. Filtering on the cheap key risks
dropping a point the exact test would have kept, so the pre-filter carries a
small slack and the exact test runs on the survivors. Slack can only admit
extra candidates, never lose a real one — the error is made safe by direction
rather than by being small.

### Sorting inside a loop you also truncate

The old code appended everything in a ring to a list, called `sort.Slice`, then
truncated to k. Per ring. Three times a query.

That is three compounding mistakes: it re-sorted elements already in order, it
sorted hundreds of items to keep one, and `sort.Slice` works through a
reflection-based swapper that allocates. With k between 1 and 8, inserting
into a sorted array of length k is O(k), allocation-free, and obviously
correct. **When k is tiny and n is not, "sort then truncate" is the wrong
shape** — you want a bounded insert.

### `append` is why your stack buffer is on the heap

Getting to zero allocations took two changes, and the second was not obvious.

`NearestOne` keeps a one-element array on the stack and passes it in as
backing storage. That still allocated. `go build -gcflags=-m` said
`moved to heap: one`.

First cause: the search returned its result struct **by value**, and that
struct held a slice pointing at the caller's array — returning it makes the
array escape. Fixed by filling a caller-owned struct through a pointer.

It *still* allocated. Second cause: the insert did `buf = append(buf, ...)`.
`append` may replace the backing array, so escape analysis treats the array as
leaking regardless of whether it ever grows. Pre-sizing the buffer to k and
tracking the fill count with an integer removed the last allocation.

Worth remembering as a pair: **returning a struct by value can heap-allocate
something it points at, and `append` on a borrowed buffer defeats stack
allocation even when it never grows.** Neither is visible in the source; both
are visible in `-gcflags=-m`. I guessed the first and was right, guessed the
compiler would then be happy and was wrong.

## What it bought

`BenchmarkGraphNearest`, real 61,729-node graph, cool start both times:

| | before | after |
|---|---|---|
| per snap | 29,585 ns | **1,535 ns** (19.3x) |
| bytes | 4,275 B | **0 B** |
| allocations | 12 | **0** |

Grid snapping fell from 9.34% to 1.65% of server CPU, and the capacity knee
moved from ~1,200 req/s to ~1,900. At 1500 req/s the door-to-door p95 is
15.9 ms with nothing dropped, against 855 ms and 630 dropped originally.

19x is more than removing trigonometry can explain on its own. Most of it is
the per-ring `sort.Slice`: reflection, repeated work, and allocation in the
hot loop. The haversine was the line the profile pointed at; the sort was the
bigger cost sitting next to it. **A profile names a function, not a reason —
you still have to read it.**

## The number I did not report

Total server CPU in the profile fell 326% → 168% at the same offered rate.
That reads as halving the cost of a request, and it is in none of the docs,
because removing a 9.3% function cannot halve total CPU and the arithmetic
doesn't work. GC wasn't the hidden explanation either: `mallocgc` was 1.1%
before and 1.4% after, so the ~36 allocations per request that disappeared
were never costing meaningful CPU.

The likely answer is that CPU-seconds aren't comparable across runs on this
chip — when it throttles, the same work occupies a core longer and the profile
records *more* CPU-seconds for it. The earlier profiles ran after long load
sweeps; this one after a cooldown.

So the claims rest on three things that do survive: a cool-start
microbenchmark, a share-of-profile ratio measured within single runs, and a
drop-count threshold. That is the fourth time on this project that a number
moved for thermal reasons rather than code reasons.

## Likely interview questions

**You made a nearest-neighbour search 19x faster. What was actually slow?**
Three things, and the one the profile named was not the biggest. It called
haversine on every candidate it examined — about 600 per query — which I
replaced with a squared-chord comparison on precomputed coordinates. But it
also called `sort.Slice` after every ring and then truncated to k, which
re-sorted finished work through a reflection-based swapper that allocates. And
it built a slice of cell ids per ring. The trig was the visible cost; the sort
was the larger one.

**If you rank by chord, aren't the distances you return wrong?**
No — ranking and reporting are separate. The chord is monotone in the arc, so
it picks the same points; exact haversine then runs on just those, and the
`maxDistM` cutoff is applied to the exact value. The returned distance is
identical to before, which a brute-force test over all 61,729 real nodes
checks on both the node and the distance.

**How did you get to zero allocations?**
A stack array for k=1, plus two fixes escape analysis forced. The search had
returned its result struct by value while that struct pointed at the caller's
array, so returning it made the array escape; it fills a caller-owned struct
through a pointer now. And the insert used `append`, which can swap the
backing array and so defeats stack allocation even when it never grows —
pre-sizing to k and counting the fill removed it. `-gcflags=-m` told me both;
I had guessed only the first.

**Why not a k-d tree?**
The grid was already the right structure — geographic points are extremely
non-uniform and a grid degrades into empty cells rather than rebalancing, and
ring expansion gives a three-line termination proof. None of what was slow was
the index's shape. It was the constant factor inside the scan, which is
exactly the thing a profile is good at finding and an asymptotic argument is
not.

---

# The 4-ary heap, and being right for the wrong reason

After the first two rounds, `walk.nodeHeap.pop` was the largest single line in
the profile at 21% of server CPU.

## Concepts

### Why arity 4 and not 2

A binary heap is log2(n) deep; a 4-ary heap is log4(n), so half as many
levels. That sounds like it should cost more comparisons — finding the
smallest of four children takes three comparisons against a binary heap's one
— and roughly it does, per level. The counts nearly cancel.

The reason to do it anyway is **memory**. A `node` here is 16 bytes, so four
children are 64 contiguous bytes: exactly one cache line. Sifting down touches
one line per level instead of two scattered ones, over half as many levels.
On a graph where the heap holds thousands of entries and nothing fits in L1,
cache traffic is the cost that matters, not comparison count.

### The hole method

Both sift loops originally *swapped*: two writes per level, and each level
re-read the element it had just written. The hole method holds the moving
value in a register, writes one element per level, and writes the moving value
once at the end. Same number of comparisons, roughly half the writes.

### Measure the two separately, or you learn nothing

Arity and the hole method went in together, which would normally make them
impossible to attribute. Making the arity a **constant** fixes that: the same
code compiles at 2 or 4, so each can be measured alone.

That turned out to matter, because the answer was not what I predicted:

| | A\* | Dijkstra |
|---|---|---|
| original (swap, binary) | 1.342 ms | 1.233 ms |
| hole method, still binary | 1.214 ms | 1.114 ms |
| hole method, 4-ary | **1.188 ms** | **1.078 ms** |

**The hole method was worth ~10 points; the arity change added 2 to 3.** The
cache-line argument — the interesting one, the one I led with — is the smaller
half. Most of the win came from writing less, which I had bundled in almost as
an afterthought. Had they shipped together I would have written up a confident,
wrong explanation of my own benchmark.

### A constant also lets you check you are at the optimum

Because the arity was parameterised, 8 cost one more measurement rather than
an assumption:

| arity | Dijkstra median |
|---|---|
| 2 | 1.114 ms |
| 4 | **1.078 ms** |
| 8 | 1.124 ms |

Eight children span two cache lines and cost seven comparisons a level, and it
lands back around binary performance. Four is a measured optimum, not a number
copied from a blog post.

### Testing a data structure needs something that is not that data structure

`TestAStarAgreesWithDijkstra` cannot validate this heap: both algorithms use
it, so a heap that mis-orders corrupts both identically and the comparison
still passes. A shared dependency makes two "independent" implementations
agree on being wrong.

So the heap is tested directly against `sort.Float64s` — pushes and pops
interleaved the way a search actually drives it, with the parent/child
invariant asserted throughout. And since a passing test proves nothing until
you know it can fail, three deliberate mutations were introduced: an
off-by-one in the child index (caught), push using a binary parent while pop
used 4-ary (caught), and `>=` flipped to `>` in the sift-down stop condition
(not caught — and correctly so, since it only differs on ties, where stopping
early still leaves a valid heap).

## What it bought, and what it did not

Net ~12% off both walk searches, and the capacity knee moved from ~1,900 to
~2,300 req/s — at 2000 req/s the server now drops nothing, where it dropped
262 before.

But `pop` is **still** the largest line, 19.8% against 21.3%. Making a heap
12% cheaper moves its share by a point and a half. It does not change what the
search does, which is pop eleven to thirteen thousand nodes scattered across a
62k-node graph and miss cache on most of them.

Getting past that is a different shape, not a better constant: a bucket queue
exploiting integer weights, or fewer pops via bidirectional search or
contraction hierarchies. Those are design changes. The bucket queue is measured
below — it loses. The other two are not measured here, so neither is claimed.

## Likely interview questions

**Why would a 4-ary heap be faster when it does more comparisons?**
Because comparisons aren't the bottleneck, cache misses are. A node is 16
bytes, so four children sit in one 64-byte cache line, and the tree is half as
deep — one cache line per level over half the levels. The extra comparisons
happen on data already in L1.

**How much did the arity actually buy?**
Two to three percent. The other ten came from switching the sift loops from
swapping to the hole method, which I changed at the same time. I only know the
split because I made the arity a constant and measured 2 and 4 with otherwise
identical code — otherwise I'd have attributed all of it to the arity and been
mostly wrong.

**Why not arity 8 or 16?**
I measured 8: it's worse than 4 and about the same as binary. Eight children
span two cache lines, which gives back the thing that made 4 work, and costs
seven comparisons per level.

**How do you know the heap is correct?**
Directly, against `sort.Float64s`, with interleaved pushes and pops and the
invariant checked throughout — not via the search tests, because A* and
Dijkstra share this heap and would fail together. I also mutated the code
three ways to confirm the tests actually catch breakage; two were caught and
the third was a genuine no-op.

**Is the heap still your bottleneck?**
Yes — `pop` is 19.8% of server CPU, still the largest line. That's intrinsic
to settling ~12,000 scattered nodes per search. A bucket queue was the obvious
next step; I built it and it was 4.4x slower. See below.

---

# The bucket queue that lost, and why that's worth keeping

Dial's algorithm is the textbook answer to "my priority queue dominates and my
weights are integers": one bucket per distance value, O(1) insert and
extract-min, no comparison tree. I built it. It is **4.4x slower** than the
4-ary heap and is not used.

## Concepts

### Dial's pays for buckets it scans, not just buckets it uses

The complexity is O(m + D/w) — D the distance range a search covers, w the
bucket width. The `m` term is the attractive part; the `D/w` term is the one
that decides it, because an empty bucket still costs a probe.

That is a good trade for dense graphs with small integer weights, which is
what Dial's was designed for. This graph is the opposite: edge lengths are
centimetre-precise and a search spans kilometres.

I sized it before writing any code:

| bucket width | probes/search | pops/search | ratio |
|---|---|---|---|
| 1 cm (lossless) | 1,421,201 | 11,670 | **122x** |
| 10 cm | 142,120 | 11,670 | 12.2x |
| 1 m | 14,212 | 11,670 | 1.2x |

122 probes per useful pop. Production is worse — walks are capped at 2.5 km
and settle only ~1,400 nodes, so the ratio there is nearer 178x. **Short
searches are worse for bucketing, not better**, because the centimetre range
barely shrinks while the node count collapses.

### Measuring it anyway

The project's rule is that no algorithm is called faster without benchmarking
it on the same data and queries. That cuts both ways, so a prediction of
"slower" needed the same evidence:

| | time | nodes settled |
|---|---|---|
| 4-ary heap | **1.08 ms** | 12,864 |
| Dial bucket queue | 4.84 ms | 12,923 |

Identical work, 4.4x the time. And the arithmetic closes: ~1.42 M probes at
~2.6 ns is ~3.7 ms of scanning on top of ~1.1 ms of search. Getting a
prediction confirmed to that precision is the part that makes it worth having
built rather than argued.

### Why the obvious rescue isn't available

Widening buckets to 1 m fixes the ratio. It also means nodes inside a bucket
pop in arbitrary order, so a node can be finalised up to w above its true
distance.

That is unaffordable here for reasons that have nothing to do with speed: the
oracle asserts A\* and Dijkstra agree **exactly** over 1,000 queries, the
distances are shown to users, and they have to stay consistent with the
footpaths the Python pipeline bakes into `transfers.txt`. An approximation
deep in the queue would quietly unpick a correctness story the whole project
rests on, to save a fraction of 20% of CPU.

**A constraint from somewhere else in the system can rule out an optimisation
no profile would object to.**

### Lazy deletion and intrusive storage are incompatible

The first version used an intrusive chain — one `next` slot per node — plus
lazy deletion: when a node is relaxed to a shorter distance, push it again and
skip the stale copy on pop. That is exactly how the binary heap works.

It is wrong here. With one slot per *node* rather than per *entry*, a node
sitting in two buckets corrupts both chains. It surfaced as a reachable target
reported unreachable, on the agreement test's first run.

The fix is a real decrease-key: doubly-linked buckets, so a node is unlinked
from its old bucket in O(1) and moved. Worth remembering as a rule — **lazy
deletion needs storage per insertion; intrusive storage allows only one slot
per node. You can have either, not both.**

### What would actually fit

A radix heap: exponentially widening buckets, ~log2(335,863) ≈ 19 of them,
redistributed as the minimum advances. Exact, and it never scans a long run of
empties. Considerably more intricate than a 4-ary heap, unmeasured here, so
unclaimed.

## Likely interview questions

**Why did you keep code that lost?**
Because the measurement is the result. The next person to look at that profile
will have the same idea — `pop` is 20% of CPU and the weights are integers —
and the benchmark answers it in one run instead of a day. A negative result
that is reproducible is cheaper to keep than to rediscover.

**How did you know to size it before building it?**
Dial's cost is dominated by buckets scanned, so the ratio of distance range to
nodes settled decides it. Both were a short instrumented run away. It came out
at 122 probes per pop, which predicted the ~4x loss I later measured — so the
cheap calculation and the expensive experiment agreed, which is the point of
doing the cheap one first.

**You could have used wider buckets.**
Only by giving up exactness: nodes within a bucket pop in arbitrary order, so
distances drift by up to the bucket width. The oracle checks A\* and Dijkstra
agree exactly on 1,000 queries, and the distances have to match what the
Python pipeline bakes into the feed. The blocker wasn't performance, it was a
constraint from the other end of the system.

**What was the bug?**
I reused the heap's lazy-deletion pattern with an intrusive chain. One
`next` slot per node can't hold a node in two buckets, so pushing a relaxed
node a second time corrupted both chains — a reachable target came back
unreachable. Dial's needs a genuine decrease-key with doubly-linked buckets.

**So what would you do next?**
Stop optimising the queue. Four rounds in, the cost is settling ~12,000
scattered nodes and missing cache on most of them. Popping them faster has
roughly run out; popping fewer of them — bidirectional search, contraction
hierarchies — is the next real step, and it's a design change rather than an
optimisation.

---

# Shipping it: Docker, CI, and a green badge that means something

Seven phases and four optimisation rounds in, the gap was not an algorithm. It
was that nothing proved the project builds anywhere but this laptop, and
nothing checked it on push.

## Concepts

### The licensing constraint reaches all the way into CI

`data/` is gitignored because the timetable derives from a proprietary source.
That decision was made in Phase 1 for legal reasons, and it has a consequence
nobody writes down at the time: **a CI runner has no feed**.

So on a clean checkout, fifteen tests skip. Including this one:

```
--- SKIP: TestRaptorMatchesTimeDependentDijkstra
```

That is the correctness oracle — the single test the whole project leans on.
And `go test ./...` prints `ok` for every package anyway. The only visible
symptom is the run time: `oracle` goes from 0.892s to 0.038s, `walk` from
2.879s to 0.097s. Nobody reads run times.

**A badge that is green for the wrong reason is worse than no badge**, because
it stops people looking. The same is true of a test suite that skips quietly:
a skip is a decision not to check something, and decisions should be visible.

### Two fixes, because one is not enough

**Make the gap loud.** `LOKAL_REQUIRE_REAL_FEED=1` turns every
"no feed, so skip" into "no feed, so fail". CI does not set it — CI genuinely
has no feed — but `make test-strict` does, so a local run cannot silently lose
the real-data tests either. And the CI job *lists* the skipped tests in its
summary, so the reader is told what was not checked instead of inferring it.

**Make CI able to check the thing that matters.** `feedtest.Synthetic` builds
a network in code: 60 stops, 6 lines, 2,184 trips, 24 RAPTOR routes, express
patterns that overtake the stopping ones, and walking transfers between stops
that land near each other. It needs no data, so it always runs.

It is deliberately *not* a model of Mumbai — nothing in it is a timetable and
no number from it is ever quoted as one. It is shaped only to be hard for a
router.

### Generated fixtures have one rule you must not break

RAPTOR assumes trips within a route do not overtake each other. A generator
that emits random run times per trip violates that, and the oracle then fails
on a **fixture** bug while looking exactly like a router bug — the worst
possible failure mode for a correctness test.

So every trip on a pattern shares one precomputed set of run times and is
spaced by a fixed headway. Overtaking is then structurally impossible within a
route, and it still happens *between* routes, because the express pattern is a
different stop sequence and therefore a different RAPTOR route. That is the
case worth testing, and it is legal.

### A test that passes first time has told you nothing yet

The generated oracle passed on the first run. That is not evidence; a test
that cannot fail passes too. So, mutation testing — deliberately break RAPTOR
and check the oracle notices:

| mutation | caught? |
|---|---|
| ignore the change time when boarding | **yes** |
| drop footpath relaxation entirely | **yes** |
| skip the boarding stop in route scanning | **yes** |
| never re-board an earlier trip | **yes** |
| remove the target-pruning bound | **no** |

The last one is the interesting row. It is **correct** that it was not caught:
target pruning is an optimisation, so removing it makes the search do more
work and return the same answers. An oracle that flagged it would be wrong.
The same thing happened with the 4-ary heap, where changing `>=` to `>` was
genuinely benign. **A mutation that survives is either a gap in the test or a
mutation that changes nothing — and you have to work out which.**

### Why the image does not contain the data

A single-stage image with the feed baked in would be simpler to run and is not
an option: distributing the image would distribute the licensed data. So the
feed is a read-only mount, and an image started without one exits non-zero
with a clear error.

That is the same rule as everywhere else in this project — **missing data
fails loudly, it is never filled in** — enforced one layer further out than
usual.

### Distroless, and what it costs

The final stage is `distroless/static`: no shell, no package manager, no libc,
9.1 MB, non-root. Nothing to pivot to if the process is compromised, and no
CVEs to patch in utilities the engine never calls. It works because
`CGO_ENABLED=0` makes a static binary with no dynamic linking at all.

The price is real: `docker exec` into it gives you nothing. That is acceptable
*here* specifically because the engine is one stateless process whose only
state is a read-only feed — there is nothing inside to inspect that `/health`
and the logs do not already show. On a service with local state the trade
would go the other way.

### A thing CI should refuse to do

No benchmarks. A shared runner's timings are noise — different host, noisy
neighbours, no thermal control — and this project has already been burned
twice by benchmark artifacts that looked like results. `docs/BENCHMARKS.md`
comes from `make bench` on a known machine or it does not get written.

## Likely interview questions

**Your CI can't run your most important test. Isn't that a design failure?**
It is a consequence of a licensing decision I'd make again. What would be a
failure is hiding it. So the oracle runs twice: once on the real feed, locally
and in `make test-strict`, and once on a network generated in code, which CI
runs on every push. The skipped tests are printed in the job summary, so the
badge means "the generated oracle agreed on 1,000 queries", not "nothing
broke".

**How do you know the generated oracle is worth anything?**
I broke RAPTOR four different ways and it caught all four. A fifth mutation —
deleting the target-pruning bound — it didn't catch, which is correct, because
pruning changes how much work the search does and not what it returns.

**Why not commit a small real feed as a fixture?**
Because any subset of the real feed is still derived from the proprietary
source; "small" isn't a licence. Generated data has no such problem, and for
this purpose it's sufficient: the oracle tests whether two algorithms agree,
and that question doesn't need the data to be true, only to be hard.

**What's in your Docker image?**
One static Go binary on distroless/static, 9.1 MB, non-root. Not the feed —
that's a read-only mount, because baking it in would mean distributing
licensed data. An image with no feed mounted exits non-zero rather than
serving anything.

**Why no benchmarks in CI?**
Because I'd have to believe the numbers. Shared runners vary by host and
neighbour, and I've already had two benchmark results on this project turn out
to be thermal artifacts rather than findings. Numbers come from `make bench`
on a machine whose specs are written down in BENCHMARKS.md.

**Your `go.mod` had chi marked `// indirect`.**
It did, and `go mod tidy -diff` now runs in CI so it can't drift again. It was
harmless, but it's exactly the class of thing that is invisible until a tool
checks for it.

---

# Adding a second mode: a station name is not a station

Wiring Mumbai Metro into the feed took the stop count from 123 to 191 and the
trips from 3,141 to 3,954. Almost none of the difficulty was in the timetable.

## Concepts

### The identity bug that a name-keyed feed cannot see

`stop_id_for(name)` had been correct for 123 stations because suburban station
names are unique. They are not unique across *modes*. "Andheri" is a Western
line station and a Metro Line 1 station **258 m apart**; "Ghatkopar" likewise.

Key the stops on the bare name and the two merge into one stop with one
coordinate. Nothing crashes. The feed loads, the stop count looks plausible,
the oracle passes — and every journey that changes between a local and the
metro is wrong by the four minutes of walking that the merge deleted.

So metro stations carry an internal namespace, `M:ANDHERI`, which never
reaches the feed: `stop_id` becomes `METRO_ANDHERI` and `stop_name` stays
"Andheri". **Two stops may share a name in GTFS; they may not share an id.**
That is the right model — there really are two stations called Andheri.

The same mechanism does the opposite job where that is correct. Lines 1 and 3
both call at Marol Naka and both get the same key, so they share one stop and
interchange there, because OSM maps it as one station.

### Where to put the namespace

Not in the decoder. The decoder's job is to report what the source says, and
the source says "ANDHERI" — which Andheri that is depends on the line it was
read from, and only the builder knows that. Putting mode knowledge in the
decoder would have made it lie about its input.

### Two networks, two kinds of evidence

Suburban matching checks every OSM result against Mobond's own coordinate for
the station and refuses anything more than 400 m away. That table has almost
no metro entries, so metro cannot use the same check.

The wrong fix is to loosen the suburban check so one code path serves both.
The right one is two paths: suburban keeps its reference-coordinate check,
metro restricts candidates to OSM features tagged `station=subway` — which
*cannot* match a suburban station — and then checks the line's consecutive
spacing. Each network gets the strongest check its evidence supports.

### A feed can be complete and useless

With metro stops in the feed and no walking transfers to the suburban network,
everything still worked. Metro-to-metro routed. Local-to-local routed. The
stop count was right. What could not happen was the only reason to add metro:
take a local to Andheri, change onto Line 1.

The oracle saw it — reachability fell from the usual level to **440 of 1,000
queries** — but only because the oracle happens to sample across the whole
network. Nothing was *asserting* the two modes were connected.

So the build now asserts it: if there are metro stops and not one of them has
a walking transfer to a suburban stop, that is a hard error with the fix in
the message. **The failure mode of adding a disconnected component is silence,
so something has to go looking for it.**

### Read the mode, do not infer it

A metro trip has no train number and its service class is always the default
"slow", so a consumer guessing from those fields prints `train  , slow`. The
feed therefore states `lokal_mode` on both stops and trips and the router
reads it. Inferring "this has no train number so it is probably a metro" would
work until the first suburban trip with a missing number.

### What needed no change at all

The Go engine reads neither `routes.txt` nor `agency.txt` — RAPTOR routes are
derived from stop sequences in `stop_times.txt`. So metro became routable with
no change to the routing core: new trips, new stop patterns, new RAPTOR
routes, automatically. The engine changes were all presentation.

## Likely interview questions

**You added a mode. What broke?**
Nothing crashed, which was the problem. Station identity was keyed on the
name, and "Andheri" names two stations 258 m apart on different networks.
Merging them would have silently deleted the walk between them on every
multimodal journey. The fix was to namespace the stop_id and keep the real
name, since GTFS allows two stops to share a name but not an id.

**How did you know the networks were disconnected?**
The oracle's reachability dropped to 440 of 1,000 — but that was luck, not
design: nothing asserted connectivity. So the build now fails if no metro stop
has a walking transfer to a suburban stop. A disconnected component fails
silently by default, so you have to test for it on purpose.

**Why two matching code paths instead of one?**
Because the evidence differs. Suburban matches are checked against the
source's own coordinate for each station; that table has almost nothing for
metro. Rather than weaken the suburban check to fit both, metro gets a
different one — candidates restricted to subway-tagged OSM nodes, which can't
match a suburban station at all, plus a line-spacing check.

**Did the router need changing?**
Not the routing. It builds RAPTOR routes from stop sequences and never reads
routes.txt, so metro trips became routable for free. What changed was
labelling: a metro leg has no train number, so the engine now reads a mode
field from the feed rather than guessing from empty columns.

---

# A cache is a claim, and this one was lying

## Concepts

Adding metro meant re-exporting the walking network. The export came back with
15 stations stranded — and five of them were suburban stations that had worked
fine since Phase 2. Boisar was **17.8 km** from the nearest walk node. Nothing
about adding a metro line should move Boisar.

### Eliminating, not guessing

The instinct is to suspect the thing you just changed. The discipline is to
find evidence that *distinguishes* hypotheses instead of confirming one.

| Suspect | Test | Result |
|---|---|---|
| Component filter dropped it | how many nodes were kept? | 66,701 of 66,701 — all of them |
| Merge lost nodes | what was `merged_nodes`? | already 66,701 — loss was earlier |
| The area genuinely has no footway | a neighbour in the same batch? | Kelve Road had a node **6 m** away |

Each check killed a hypothesis without needing the next one to be true. That
narrowed it to a single claim: batch 15 had downloaded, produced a graph, and
that graph covered some of its stations and none of Boisar.

Forcing a re-download of that one batch printed the answer:

```
WARNING polygon_part_empty: batch 15 part 3: ConnectionError:
HTTPSConnectionPool(host='overpass-api.de', port=443): Max retries exceeded
batch 15: 1820 nodes, 4310 edges from 10 part(s)    (was 874 nodes)
```

### Two opposite facts, one handler

The fetch loop caught every exception, logged `polygon_part_empty`, carried
on, and then wrote the cache marker as complete. But "empty" and "failed" are
opposites:

- **Overpass answered and there is no footway here.** True of a buffer over
  open water. Skipping it is correct.
- **Overpass could not be asked.** The area is *unknown*. Skipping it writes a
  hole.

Conflating them turned a momentary network blip into permanent corruption,
because a cache is trusted by construction. Every run afterwards printed
`batch 15: cached` and never looked again. The failure was invisible for
months and only surfaced because an unrelated change made me re-read the
coverage report.

### Three properties a cache needs

1. **Distinguish an answer from a non-answer.** `is_empty_response()` matches
   the osmnx empty-result exceptions *by class name* — so it survives an
   osmnx upgrade and does not import a private module — and treats everything
   else as transport failure.
2. **Retry what is retryable.** Three attempts, exponential backoff. A blip
   now costs 15 seconds.
3. **Refuse to stamp an incomplete result.** If a part is still unreachable,
   the GraphML is saved so the next run has a head start, but the **marker is
   not written** and the run reports an error. No marker means no trust means
   re-download.

The cache format version went 2 → 3, which invalidates every existing marker.
That is the point: any batch could be hiding the same hole, and there is no
way to tell a complete format-2 cache from a holed one — the format never
recorded the difference. A schema that cannot express the thing you now need
to check is a schema you have to retire.

### Proving the tests can fail

Eleven tests, mutation-tested against three deliberate regressions — every
failure treated as empty (the original bug), completeness dropped from the
staleness check, and retries disabled. All three were caught by a named test.
A test that has never been seen to fail is a guess about what it covers.

## Likely interview questions

**Describe a bug that was hard to find.**
A walking-network export had five stations with no nearby footpath, in an area
that had worked for months. It wasn't the code I had just changed — it was a
cache written during an unrelated run six weeks earlier. One refused TCP
connection had been recorded as "this polygon has no footways", and because
caches are trusted by construction, nothing ever re-checked it. I found it by
eliminating the pipeline stages one at a time with counters that already
existed: the kept-node count matched the merged-node count exactly, so
everything after the download was innocent.

**What's the actual defect — the exception handling or the cache?**
The cache, and specifically its schema. Over-broad exception handling made the
hole; the cache made it permanent and unfalsifiable. The marker recorded
*that* a batch was fetched but not *how completely*, so no amount of later
care could tell a good cache from a bad one. I bumped the format version,
which invalidates everything, because that question is unanswerable for
existing data.

**Why not just catch the narrower exception?**
I did, but catching `InsufficientResponseError` instead of `Exception` only
stops this one. The general version is that "I got nothing" and "I couldn't
ask" must never share a code path, and the durable artifact has to record
which one happened. Narrow catches alone would have left the next
unanticipated exception falling into the same trap.

**Why match the exception by class name instead of importing it?**
osmnx renamed it between 1.5 and 1.6, and it lives in a private module. An
import would make the pipeline crash on one version and silently misbehave on
the other — which is the same failure mode I was fixing.

**You'd already written a comment about this exact bug. Why did it recur?**
The comment documented it for the batch layer; the bug came back one layer
down, per polygon-part. Writing down a lesson is not the same as enforcing it.
What actually prevents it now is a structural check — the marker must record
parts fetched and parts requested, and they must be equal — not a comment
asking the next reader to remember.

---

# Transitive closure is a clique factory

## Concepts

RAPTOR requires the footpath set to be **transitively closed**: if you can walk
A→B and B→C, there must be a direct A→C entry. Otherwise walking A→B→C burns an
extra round, and RAPTOR reports a transfer the traveller never made.

Phase 2 closed the set and measured the cost as small: 28 direct footpaths,
12 added by closure, 40 total. Phase 8 added 68 metro stations and the set went
to **362**. Trips grew 26%; footpaths grew **9×**.

### Why it is superlinear

Closure makes every connected component of the footpath graph a **complete
graph**. A component of n stations contributes n(n−1) directed footpaths. The
measured total is exactly Σ n(n−1) over the components — 362, to the entry.

The components themselves are the whole story:

```
sizes: 10, 9, 8, 7, 5, 4, 4, 4, 3, 3, 3, 3, 2 ×11
```

The 10-station component alone yields 90 footpaths. It is south Mumbai:

```
CHARNI_ROAD, CHURCHGATE, CSMT, MARINE_LINES, + six Line 3 metro stations
```

Before metro, those four suburban stations sat in small separate components.
Line 3 runs underneath them, each of its stations within 1,300 m of one or two
of them — so the metro stations acted as **bridges**, merging components. The
cap never changed. The cost of closure is not driven by how many footpaths you
add; it is driven by whether what you add **joins things that were separate**.

This is the same shape as union-find: adding one edge between two components of
size a and b takes the closure from a(a−1) + b(b−1) to (a+b)(a+b−1), an
increase of 2ab. One 1.2 km footpath can be worth dozens of entries.

### Both consequences were measurable

**RAPTOR slowed down.** Footpaths are relaxed once per round, so query cost
tracks the closed set. Median went 118.9 µs → 287.5 µs — more than the 26%
trip growth accounts for.

**The router started advising 68-minute walks.** Sampling 400 random
station-to-station queries, the longest walking transfer inside a returned
journey was 5,129 m. It is genuinely Pareto-optimal for its transfer count, so
RAPTOR is correct by the objective it was given. The objective is the problem,
not the algorithm.

## Likely interview questions

**Why must the footpath set be transitively closed?**
RAPTOR relaxes footpaths once per round, and a round *is* a transfer. If A→C
is missing, reaching C from A costs two rounds, so the itinerary reports two
transfers for one walk. Closure is what makes the transfer count mean
something — it is a correctness requirement, not an optimisation.

**What does closure cost?**
It makes each connected component a clique: n(n−1) entries for n stations. So
the cost is quadratic in component size, and the thing that drives it is
*merging* components, not adding edges. When I added metro, six Line 3
stations bridged four previously separate south-Mumbai clusters into one
10-station component — 90 footpaths from that component alone, out of 362.

**You can't have both closure and a distance cap. How do you resolve it?**
You can't, and pretending otherwise is the bug. If A→B and B→C are each 1.2 km,
A→C is 2.4 km and any 1.3 km cap breaks closure. I close exactly, record each
entry's hop count, and warn above 2.5 km rather than dropping it — dropping
would silently reintroduce the phantom-transfer bug the closure exists to
prevent.

**So your router tells people to walk 5 km. Is that a bug?**
Not in the search — it's Pareto-optimal for its transfer count, and the oracle
confirms RAPTOR agrees with time-dependent Dijkstra. It's a gap between the
objective and what a traveller wants. The search is right; the *advice* needs
a walking budget.

---

# The fix that proved itself wrong

## Concepts

The obvious way to stop a router advising a 5 km walk is to delete the long
footpaths. Close the set as before, then drop everything over a budget B.

There is even a proof that this is safe. The closure distance `w` is a
shortest-path metric, so the triangle inequality holds, and for
`S_B = {(u,v) : w(u,v) ≤ B}`:

```
w(u,v) + w(v,x) ≤ B   ⟹   w(u,x) ≤ w(u,v) + w(v,x) ≤ B
```

Every composed walk that *fits* the budget keeps its direct entry. Only walks
the traveller has refused go missing. I implemented it, and the numbers were
everything you would want: 362 footpaths down to 188, longest 7,183 m down to
1,995 m, RAPTOR's median query 287 µs down to 144 µs, and across 397 sampled
queries **not a single arrival time changed**.

### Then the oracle failed

RAPTOR and TD-Dijkstra went from 1000/1000 agreement to 11 disagreements.

The proof is correct. It answers the wrong question. It shows the bounded set
is closed for within-budget walks — it says nothing about whether **RAPTOR can
find them**. RAPTOR keeps one label per (stop, round): the earliest arrival.
And a stop reached *on foot* cannot be walked from again. Those two facts
interact:

```
NERUL -> METRO_VIDHAN_BHAVAN, Saturday 04:13
  RAPTOR       06:48:00
  TD-Dijkstra  06:07:09
```

RAPTOR can reach Churchgate at 05:40 — by walking from CSMT. That beats the
05:46 train arrival, so it owns the label. But a walked-to stop is not a legal
walk origin, so the last 1,585 m to Vidhan Bhavan is unreachable, and the
train arrival that *could* have walked it is shadowed by a better number.

With the set closed this is impossible: the composed CSMT → Vidhan Bhavan
footpath exists as one hop. **Closure is not a formality. It is the
precondition that makes one label per stop sufficient.** I had read it as an
implementation detail of transfer counting; it is load-bearing for
completeness.

### What a benchmark cannot tell you

Every signal I had said the change was good. Fewer footpaths, faster queries,
identical arrival times on 397 sampled queries. The sample was not wrong — it
was measuring arrival times on queries where the answer happened not to
change. The oracle was the only thing checking a *different* property: that
the answer is optimal at all. A performance win and an unchanged golden are
not evidence of correctness.

### The fix that works

Budget the advice, not the data. The footpath set stays closed, the search
keeps every guarantee, and the filter runs on the journeys that come out:

- **Per leg, not per journey.** Three 1 km transfers are three ordinary walks.
  One 5 km transfer is the thing nobody does.
- **A preference, not a constraint.** A hard 2 km budget left 5 of 387
  reachable pairs with no journey at all, and no budget under 3.5 km avoided
  that. So when every journey breaks the budget, they are returned anyway with
  a note saying so. Making a reachable place unreachable is a worse failure
  than giving long-winded advice.
- **Exposed in the contract.** `max_transfer_walk`, with 0 meaning "show me
  everything".

Measured: 33 of 387 pairs lost an over-budget option, 5 had the budget
relaxed, **0 returned nothing, and 0 fastest arrivals changed**.

That last one is a measurement, not a property. Were the fastest journey the
one with the 5 km walk, the budget would drop it and offer a slower one —
correctly. It just never happens on this feed, because the long-walk options
are always the fewer-changes, later-arriving ones. Worth knowing which of your
green assertions are guarantees and which are facts about your data.

## Likely interview questions

**Tell me about a change you reverted.**
I bounded the footpath set by a walking budget. It halved query time and no
arrival time changed across 397 sampled queries — and it was wrong. RAPTOR
needs the footpath set transitively closed, because it keeps one label per
stop per round and a stop reached on foot can't be walked from again. Removing
the long composed footpaths made it miss journeys that were well inside the
budget. The correctness oracle caught it; nothing else did.

**You had a proof. What was wrong with it?**
Nothing — it just proved a different statement. It showed the bounded set is
closed for walks within the budget. The property I actually needed was that
RAPTOR can *find* those walks, and that depends on RAPTOR's labelling, not on
the metric. It's the difference between "the edge exists" and "the search can
use it".

**How did you find it, given every metric improved?**
Only the oracle looks at the right property. Benchmarks measure speed, and my
query sample compared arrival times on queries whose answers didn't change —
both can look perfect while the search quietly stops being optimal. That's the
argument for having a second, independent implementation: it's the only test
that can tell you the answer is wrong rather than just different or slower.

**Where does the budget live now, and why there?**
In the planner, on the journeys the search returns. The search stays
unconstrained and provably correct; the budget only decides what's worth
recommending. That also makes it a per-request parameter instead of something
baked into the feed at build time.

**Why is it a preference rather than a hard limit?**
Because I measured what a hard limit costs. At 2 km, 5 of 387 reachable pairs
returned nothing — late-evening journeys from Vidhan Bhavan where the metro
has stopped and the only way out genuinely is a 2.8 km walk. Returning "no
route" for somewhere you can actually get to is a worse answer than a long
walk, so the budget yields and the response says it yielded.

---

# The batch polygon that lost a lobe

Full write-up: `docs/DATA_SOURCES.md` §12.

## Concepts

### A validation gate can only see what it is standing in front of

The walk-graph build had a gate already: every station must have street within
400 m of it. It ran on the *merged* graph, after all sixteen batches were
composed. Two stations failed it, and a third — Manasarovar — did not, because
a neighbouring batch happened to cover the hole its own batch had left.

That third station is the lesson. The end-to-end gate was not weak, it was
*structurally unable* to see per-batch truncation: merging is exactly the step
that hides it. Moving the same check one level down, to each batch against the
stations it was fetched for, found a silent defect that no amount of
tightening the final gate could have found.

### Check the result, not the recipe

The bug was that Shapely reports a two-lobed union as a single `Polygon` —
correctly, since a 100 m neck does connect them — so the code that splits
MultiPolygons had nothing to split, and osmnx returned one lobe.

There were two fixes available:

| | What it assumes |
|---|---|
| Split on narrow necks, or request the convex hull | that I can predict which shapes osmnx mishandles |
| Check each station has street near it; re-fetch the ones that don't | nothing |

The first is a guess dressed as a fix, and the shape of the next bug would be
different. The second measures the one property the download exists to
provide. A circle around a single station has no second lobe to lose, so the
repair cannot fail the same way the thing it is repairing did.

### Provenance is not proof

The previous bug in this file (§11) was fixed by making the cache record *how*
it was produced: format version, parts requested, parts fetched. That was the
right fix for that bug.

It was no help at all here. Batch 11's marker said "format 3, 2 of 2 parts
fetched" and every word was true. The download succeeded; it just came back
short. No record of provenance can catch a defect that occurs *inside* a
successful request.

The practical consequence: because the new check asks about the result and not
about the code that produced it, it is valid on a cached batch too — so
`CACHE_FORMAT_VERSION` did **not** get bumped. Bumping it would have
invalidated all sixteen batches and re-downloaded the region to fix one of
them, and would still not have proved anything the check doesn't prove on its
own.

### "Nothing there" and "couldn't look", again

The same distinction from §11 came back in a new place. When a station's own
buffer is re-fetched:

- **unreachable** — Overpass could not be asked. A hole. Blocks the stamp, so
  the batch is re-downloaded next run.
- **empty** — Overpass answered and there is genuinely no walkable way in that
  circle. A fact about Mumbai. Does *not* block the stamp, because blocking
  would re-download the batch for ever and the answer would never change.

Getting this backwards does not corrupt data; it builds a cache that can never
settle. That is a different failure mode from §11's and it needed its own
test, because the first mutation run showed the two branches were
indistinguishable to everything I had written.

### The mutant that needed a mixed outcome

Eleven of twelve mutations were caught on the first run. The survivor removed
an early `return` so that a batch whose repair *partly* succeeded got written
back to disk anyway.

My tests had an all-succeed case and an all-fail case. In both, the mutant
behaves identically to the original: if everything repairs there is no error
to return early on, and if nothing repairs the graph never changed so there is
nothing to write. Only a case where *some* stations repair and one does not
separates them — and that is the dangerous case, because the graph in memory
really is better than the file, which is what makes writing it back tempting.

Lesson: a test suite made of pure successes and pure failures can miss the
branch that only exists for partial ones.

## Likely interview questions

**Your pipeline had a validation gate and it still shipped bad data. How?**
The gate ran after merging sixteen download batches. One batch stopped 1.5 km
short of two stations, and the gate caught those — but a third truncated
station passed, because a neighbouring batch's area happened to overlap it.
Merging hides per-batch defects by construction, so I added the same check per
batch, against the stations that batch was fetched for.

**What was the actual bug?**
A batch's download area is the union of circular buffers around its stations.
When two clusters of stations are far apart, that union is a dumbbell. Shapely
reports it as a single Polygon — accurately, since the lobes touch — so my
MultiPolygon-splitting code saw nothing to split, and osmnx returned one lobe.
Same polygon's convex hull returned all of it.

**How did you rule out everything else first?**
A point query at Mumbra returned 205 nodes with street 24 m away, so the data
existed. Re-fetching with the HTTP cache disabled was byte-identical, so it
wasn't a stale cache. The geometry was valid and simple, and the area was well
under the subdivision threshold. That left the shape itself, which the convex
hull experiment confirmed.

**Why not just fix the polygon?**
Because splitting on narrow necks, or using the hull, is a prediction about
which shapes the library mishandles — and I'd just been burned by a prediction
like that. Checking that each station has street near it, and re-fetching the
ones that don't, assumes nothing. A single-station buffer is a circle, so the
repair can't fail the way the original did.

**You bumped the cache format version for the previous bug. Why not this one?**
Because provenance couldn't have caught this one. The marker said "2 of 2
parts fetched" and that was true — the request succeeded and came back short.
Since the new check is about the result rather than about which code produced
it, it's valid on a cached batch, so it runs on every batch every run. Bumping
the version would have re-downloaded the whole region to fix one batch and
proved nothing extra.

**What did the fix actually buy, in numbers?**
The walk graph went from reaching 189 of 191 stations to all 191, and the
door-to-door benchmark from answering 88 of 100 queries to 90. Those two
queries weren't slow or wrong — they returned nothing, because the station
nearest the origin had been dropped from the walking network. The feed itself
didn't change at all: same 362 footpaths, same oracle agreement on 1000/1000
queries. It was a coverage bug, and it only showed up in coverage numbers.

**Which mutation survived, and what did it teach you?**
The one that writes a partly-repaired batch back to disk. My tests covered
"everything repaired" and "nothing repaired", and the mutant is
indistinguishable from the original in both. It only differs when some
stations repair and one doesn't — which is precisely the case where the
in-memory graph looks better than the file and writing it back caches a hole
under a marker that claims to be current.

---

# Phase 9: the stretch goal that was an architecture problem

Full write-up: `docs/DATA_SOURCES.md` §13.

## Concepts

### Percolation, and why "just lower the threshold" doesn't work

Adding 9,482 bus stops to the footpath graph at the current 1,300 m cap puts
**8,834 of 9,673 stops into one connected component**. Because RAPTOR needs
the footpath set transitively closed, and closure makes every component a
clique, that one component alone costs `n(n-1)` ≈ 78 million entries. Today
the whole table is 362.

The instinct is to lower the cap until the blob breaks up. Sweeping it shows
why that fails — the transition is sharp:

| cap | largest component | closure |
|---|---|---|
| 300 m | 482 | 1,287,626 |
| 400 m | **4,336** | 22,333,840 |

Between 300 m and 400 m the graph **percolates**: short-range links become
dense enough that a giant component forms all at once. This is the standard
behaviour of a random geometric graph, not an accident of Mumbai — below the
critical radius you get a mist of small clusters, above it one blob, and the
window in between is narrow.

What makes it decisive here is *where* the threshold sits. Staying under it
needs a cap near 200 m, and Lokal's metro-to-rail interchanges are 410 m
(Andheri), 516 m (CSMT), 559 m (Churchgate), 781 m (Dadar). A single global
cap cannot keep buses tractable and keep Metro connected. The parameter has
to stop being global before the data can be added at all.

### A stretch goal can be blocked by your own design, not by the data

The brief filed buses under "data sourcing": find a feed, match the names,
build it. Both halves of that turned out to be the easy part — a correctly
licensed, current feed with 2.68 million stop times exists and is one `curl`
away.

The blocker is the footpath closure, which is an engine decision made in
Phase 2 for 191 stations and never stress-tested at another scale. It is
correct, it is load-bearing (§8.3 is the record of what breaks without it),
and it has a hard ceiling nobody had measured.

Lesson: when a feature looks like a data problem, check what it does to the
invariants before going looking for the data. The measurement above took
twenty minutes and is worth more than a half-built bus pipeline.

### Obfuscation is not a format

The bus files are stored as the bitwise complement of UTF-8 — `255 - b`. One
line of Python undoes it. It stopped the data being found by `grep` and by
nothing else; the project already decoded the rail half of the same archive
without noticing the bus half was there.

Worth saying plainly because the practical consequence is the opposite of the
intent: the obfuscation did not protect the data, it just meant nobody checked
whether the data was usable. It wasn't.

### A report whose alarm has never been tested is not a safeguard

`make bus-report` exists to say "this archive still has only one time per
trip" — the fact the whole Phase 9 conclusion rests on. The first round of
mutation testing caught five mutants and missed three, and two of the misses
were the ones that mattered: zeroing the counter, and making the
"shape changed" branch unreachable. Both left every test green.

The reason is that all my tests used the real archive, where the answer is
always zero. A detector tested only on inputs where it should stay quiet
proves nothing. The fix was to build a synthetic archive containing
`"06:00 AM A - 06:45 AM B"` — a trip line with a running time — and assert the
report *fails*. That is the test that makes the other ones mean something.

## Likely interview questions

**Why are there no buses in a Mumbai transit planner?**
Two reasons, and only the second is interesting. The source I already had
turned out to contain six bus operators and 95,611 trips — but one clock time
per trip, when the bus leaves its first stop, and nothing else. No arrival, no
running time. Route 1 has 43 stops and the source states one of the 43 times,
so GTFS stop_times would be 98% invented. A licensed community feed with real
stop times does exist. Adding it breaks my footpath design.

**How does it break it?**
RAPTOR needs the footpath set transitively closed, and closure turns each
connected component into a clique. With 191 stations my largest component is
10 and the whole table is 362 entries. Adding 9,482 bus stops puts 8,834 of
them in one component, and the closure is 78 million entries — in a table that
RAPTOR scans from every marked stop on every round.

**So lower the walking cap?**
I measured that. The graph percolates between 300 m and 400 m: the largest
component goes 482 → 4,336 for a 100 m change. To stay below the transition I'd
need about 200 m, and my metro interchanges are 410 to 781 m — so Metro would
stop connecting to the suburban network. One global cap can't do both jobs.

**What would you actually do?**
Make the cap stop being global, or stop needing the closure. Per-mode caps,
or clustering a pair of bus shelters into one node before closing, or a RAPTOR
variant that relaxes footpaths without the closure precondition. All three are
redesigns of the part the oracle currently proves correct, so I wrote the
measurement down and left the decision open rather than half-building it.

**How do you know the "one time per trip" finding is still true?**
`make bus-report` counts it across every blob of every operator — 95,611 trip
lines, not a sample — and exits non-zero if any line ever carries two times.
I also mutation-tested the alarm, because my first version only ever ran
against the real archive where the count is zero; a detector that has never
seen a positive case isn't a detector.

---

# A server feature with no client is not shipped

Full write-up: the walking budget is `docs/DATA_SOURCES.md` §8.3c and the
entry above on bounding the footpath set.

## Concepts

### The gap between "the API supports it" and "a user can do it"

The walking budget was built properly: measured on 387 reachable pairs,
mutation-tested, documented, exposed as `max_transfer_walk`, and given a
relaxation note for the case where every route needs a long walk. Then it sat
there, because `web/src/lib/api.ts` never sent the parameter. The only way to
reach a feature of the product was `curl`.

Nothing was broken, no test failed, and the README described the parameter
accurately — which is exactly why it went unnoticed. Worth a habit: when a
request parameter is added, check both ends of the contract, because the
server's tests cannot tell you the client never calls it.

### `if (x)` is wrong when 0 is a value

The existing client did `if (params.maxWalk) q.set(...)`, which is fine there
because `max_walk` must be positive. Copying it for the budget would have
been a bug: **0 means "no limit"**, so truthiness would silently drop the one
setting a user picks deliberately, and the engine would apply its 2 km default
instead. It reads as `!== undefined` for that reason.

A good reminder that "falsy" and "unset" are different questions, and that
copying a nearby line is how you get the right answer to the wrong one.

### The leg with the least information was the one the feature is about

The journey ribbon gave each segment a tooltip: `Walk ${metres(leg.metres)}`.
But the engine stores footpaths as **seconds, not metres** — `Metres` is only
filled in for the first mile, the last mile and a direct walk. So a transfer
walk's tooltip evaluated to `"Walk "`, with the formatter returning `""` for
`undefined`.

That meant the single longest walk in a journey — a 68-minute transfer, the
precise thing the budget exists to filter — had the emptiest tooltip on the
page. The fix leads with duration, which every walk leg has, and appends the
distance only when it is actually known rather than deriving it from seconds
and presenting arithmetic as a measurement.

## Likely interview questions

**You built a walking budget and then found nobody could use it. How?**
It was complete on the server — parameter, validation, relaxation note, tests
— and the React client simply never sent the parameter. The server's tests
pass regardless of whether a client calls it, so nothing failed. Now the
control is in the panel and defaults to the engine's own 2 km, which I checked
by diffing five queries with and without the parameter: identical.

**Anything subtle in wiring it up?**
Two things. The existing client used `if (params.maxWalk)` to decide whether
to send a parameter, and for the budget 0 is a real value meaning "no limit" —
truthiness would have dropped exactly the setting a user chose on purpose, and
silently applied the default. And the ribbon tooltip read `leg.metres`, which
footpath legs don't carry, so the longest walk in the journey had an empty
tooltip. I used the duration instead rather than multiplying seconds by the
walking speed, because that would be presenting arithmetic as a measurement.

---

# Testing the frontend's pure logic

## Concepts

### `Number("")` is 0, not NaN

`clock()` turns a GTFS time into something displayable, and guarded its input
like this:

```ts
const [h, m] = gtfsTime.split(":");
const hours = Number(h);
if (Number.isNaN(hours)) return gtfsTime;   // looks defensive
```

It is not defensive. `"".split(":")` is `[""]`, so `m` is `undefined` and `h`
is `""` — and `Number("")` is **0**, which is not NaN. The guard never fires
and the function renders `"00:" + undefined`, i.e. `00:undefined`, straight
into the journey list.

The empty string is the odd one out in JavaScript's numeric coercion:
`Number("abc")` is NaN and gets caught, `Number(" ")` is 0, `Number([])` is 0.
Guarding the *hour* was the obvious thing; the bug was in the minute. The fix
checks `m === undefined` as well, and the first test I wrote for the function
found it.

### Test the formula against the formula, not against itself

`textOn()` picks black or white for a line badge by computing WCAG contrast.
The tempting test is to import its `contrast()` helper and check the answer
agrees — which proves nothing, because a wrong `contrast()` would make the
test agree with the wrong answer.

So the test **reimplements** relative luminance from the W3C definition and
asserts `textOn` picks whichever colour that independent calculation says is
better, for every line in the palette. It is the same tactic as checking
RAPTOR against time-dependent Dijkstra: a second implementation that can
disagree is worth more than a hundred assertions sharing one.

The mutation run bears this out — swapping the red and green luminance
coefficients, and dropping the sRGB gamma ramp entirely, were both caught.
Neither would have been by a test that called the same helper.

### Tests as a guard on a comment

`textOn`'s docstring claims Western (4.36) and Harbour (4.34) fall just short
of WCAG AA, and that this is a property of those two colours rather than of
the rule. That is a precise, checkable claim sitting in a comment where it
will quietly rot.

One test pins the two numbers; another asserts that **exactly** those two
colours fall short. If a line is recoloured, or a new one added badly, the
second test fails and names the comment that has become wrong. A comment that
a test enforces is documentation; one that nothing enforces is folklore.

## Likely interview questions

**You had no frontend tests. What did you add, and why those?**
39 tests over the two pure modules: GTFS clock formatting and the line-colour
contrast rule. I deliberately did not add component or DOM tests — the React
in this app is thin, and the places where being wrong is *silent* are the
formatters. A time past midnight rendering as 25:40, or a badge at contrast
2.2, both look fine in a screenshot.

**Did they find anything?**
Yes, immediately: `clock("")` returned `00:undefined`, because the NaN guard
was on the hour and `Number("")` is 0, not NaN.

**How do you test a contrast function without re-stating its own answer?**
Reimplement the WCAG formula in the test from the published definition and
check the function agrees. Same idea as the RAPTOR/TD-Dijkstra oracle. The
mutation run proved the point: swapping the red and green coefficients and
removing the gamma ramp were both caught, and a test sharing the helper would
have missed both.

**Why vitest 2 rather than the current one?**
vitest 5 needs vite ≥ 6 and this project pins vite 5.4.11. Upgrading the build
toolchain to add tests is the tail wagging the dog, so I pinned vitest 2.1.9,
which lists vite ^5.0.0 as its peer. It is a dev dependency, shares the vite
config, and adds nothing to the bundle — still 40 modules.

---

# Making it installable: the PWA

## Concepts

### What "installable" actually means

A Progressive Web App is not a wrapper, a build target, or a framework. It is
three files a browser looks for, and a promise you make about offline:

1. a **web app manifest** linked from `<head>`, giving a name, a start URL, a
   display mode and icons,
2. a **service worker** registered from the page, which can answer requests,
3. HTTPS (localhost counts, which is why `make web` can test it).

Satisfy those and Chrome offers "Add to home screen"; Safari has always
offered it, and reads the `apple-mobile-web-app-*` metas instead of the
manifest for the status-bar style. The installed app is the same bundle — no
second codebase, no store review, no 40 MB download. It is also, for a resume
project, the honest answer to "is there a mobile app?": there is, and it is
this one.

What you give up versus React Native is real and worth being able to say:
no push notifications on iOS before 16.4, no background location, no
App Store listing, and iOS evicts the cache after a few weeks of disuse.
For a route planner that needs the network to be useful anyway, none of
those are load-bearing.

### A service worker is a proxy you wrote, running in the browser

Once installed and activated, the worker sits between the page and the
network. Every `fetch` the page makes — documents, scripts, images, XHR —
fires a `fetch` event in the worker first. Calling `event.respondWith(p)`
makes the promise `p` the answer. Returning **without** calling it hands the
request back to the browser, which handles it exactly as if no worker existed.

That second option is the one people forget, and it is the one this project
leans on hardest. See the OSM tiles below.

The lifecycle has a shape that explains most PWA bugs:

```
install  -> (waiting) -> activate -> fetch...
```

A new worker installs while the old one is still controlling open pages, and
then **waits** — it will not take over until every page using the old one is
gone. `skipWaiting()` cuts the wait short; `clients.claim()` makes the newly
active worker take control of pages that loaded without one. Both are
deliberate choices, not boilerplate: skipping the wait means a page can have
its controller swapped mid-session, which is fine for a cache policy and would
not be fine if the worker and the page shared a protocol version.

### Caching is a product decision, so the worker is handwritten

The standard advice is to generate the worker with Workbox. I wrote
[`web/public/sw.js`](../web/public/sw.js) by hand — 154 lines — because every
interesting line in it is a judgement about what a stale answer would mean,
and I would rather defend those in an interview than defend a config file.

The rule that shapes the whole file:

> **A journey plan is advice about one specific moment.**

A cached plan is not a slightly old plan; it is a confident wrong answer, and
the user cannot tell. A 09:14 departure served at 11:00 looks exactly like a
working app. That is the same failure mode the pipeline refuses when it will
not invent a timetable — fabricated data that *looks* right is worse than a
loud failure. So `/route` responses are never cached, at any age, for any
reason, and the handler for them is one line: `return fetch(req)`.

Everything else falls out of asking "what does stale mean here?":

| request | policy | what stale would mean |
| --- | --- | --- |
| `/route` | never cached | a wrong answer that looks right |
| navigation | network-first | a user pinned to an old build |
| `/api/stops` | network-first, cache fallback | a missing new station — visible, recoverable |
| hashed JS/CSS | cache-first | impossible; the hash changes with the bytes |
| OSM tiles | not intercepted | not mine to decide (see below) |

### Network-first versus cache-first is an update story

For navigations the worker tries the network first and falls back to the
cached shell. Cache-first would be faster and is what most tutorials show, and
it is wrong here: with cache-first the worker keeps answering navigations from
the copy it already has, so **a deployed fix never reaches anyone** until the
cache is evicted. Network-first costs one round trip on a good connection and
guarantees the user is on the current build.

This is also the mutation the test suite nearly missed — see below.

### Caching map tiles would violate the tile policy

The obvious "offline maps" feature is to cache `tile.openstreetmap.org`
responses. The [OSM Tile Usage
Policy](https://operations.osmfoundation.org/policies/tiles/) prohibits it by
name: bulk downloading is banned, and so are apps that offer to download an
area for offline use. The tiles are served by donated infrastructure.

So the worker checks the origin first and returns without `respondWith` for
anything cross-origin. The browser's ordinary HTTP cache still applies, which
is what the policy expects — the difference is that nothing is being
*collected*. This is a one-line guard that encodes a licence term, which is
why it has a test of its own.

### The maskable icon safe zone

Android launchers crop icons to whatever shape the device theme wants: circle,
squircle, rounded square, teardrop. An icon declared `"purpose": "maskable"`
is promising that its content survives the worst of those crops, which the
spec defines as the middle 80% — a circle inscribed in the square, roughly.

Draw the same artwork at full bleed and the launcher eats the ends of it. So
[`web/tools/make_icons.py`](../web/tools/make_icons.py) draws the mark at 68%
scale for the maskable variant, measured at a **20.5%** clear margin top and
bottom, against **7.0%** on the plain icon. The icons are generated rather
than drawn in an editor for the same reason the benchmarks are generated: the
margin is then a number in source control that someone can argue with.

### `dvh`, and why `100vh` is broken on phones

`100vh` on mobile Safari and Chrome means the viewport height *with the
browser chrome retracted* — so a `height: 100vh` layout is taller than the
visible area while the address bar is showing, and the bottom of it sits under
the bar. `100dvh` ("dynamic viewport height") tracks the actual current
height. The layout uses `height: 100%` first and `height: 100dvh` second, so
browsers that do not know `dvh` keep the old rule.

`env(safe-area-inset-*)` is the matching fix for notches and home indicators,
and it only reports non-zero if the viewport meta says `viewport-fit=cover`.
Padding is written `max(20px, env(safe-area-inset-left))` so the desktop
spacing is unchanged where the inset is 0.

Two more mobile details that are not cosmetic: inputs are `font-size: 16px`
because iOS Safari zooms the page when you focus a smaller one, and tap
targets are `min-height: 44px`, which is Apple's published minimum.

### Testing a file that is not a module

`public/sw.js` is not imported by the bundle — it is copied verbatim and run
by the browser in a worker scope with globals the test environment does not
have. Importing it in a test would fail at the first `self.addEventListener`.

The test loads the real file and injects fakes:

```ts
const SW = readFileSync("public/sw.js", "utf8");
new Function("self", "caches", "fetch", SW)(fakeSelf, fakeCaches, fakeFetch);
```

`new Function` compiles in the global scope with exactly the parameters named,
so `self`, `caches` and `fetch` inside the worker resolve to the fakes. The
listeners the worker registers land in `fakeSelf`, and the test fires them
with a synthetic event whose `respondWith` captures the promise.

The point is that it tests the **shipped file**, not a copy of its logic. A
reimplementation in a test is a second implementation that can drift.

### The mutant that nearly got away

Seven mutations were run against `sw.js`. Six were caught immediately. This
one survived:

```js
// original (network-first)
fetch(req).then((res) => { ... })
// mutant (cache-first)
caches.match(SHELL).then((r) => r ?? fetch(req)).then((res) => { ... })
```

The existing navigation test started from an **empty** cache. With no shell
cached, `caches.match` resolves `undefined`, the mutant falls through to the
network, and the test passes — against the exact bug it was supposed to cover.

Catching it needs a case with *both* a populated cache and a working network,
asserting the network response wins. That is the general lesson: a test only
distinguishes two policies if the state it runs in is one where the two
policies disagree. An empty cache makes cache-first and network-first
identical, so no assertion about the result can tell them apart.

## Likely interview questions

**Why a PWA and not React Native?**
The routing engine, the API and the whole front end already exist and work on
a phone browser. A PWA reuses all of it; React Native would be a second
codebase against the same API, for an app whose core feature needs the network
anyway. The trade I accepted is no iOS push before 16.4, no background
location, no store listing, and iOS evicting the cache after a few weeks idle
— none of which this app depends on.

**What does your service worker cache, and what doesn't it?**
The shell and the station list. Never journey plans. A plan is advice about
one moment, so a cached one is a confident wrong answer the user cannot
detect; that is the same reason the pipeline refuses to invent a timetable.
Hashed assets are cache-first because the hash makes staleness impossible.

**Why don't you cache map tiles for offline maps?**
The OSM Tile Usage Policy bans bulk and offline tile caching explicitly,
including "download this area" features. The worker returns without calling
`respondWith` for cross-origin requests, which leaves tiles to the browser's
normal HTTP cache — the behaviour the policy expects.

**Network-first or cache-first for the app shell, and why?**
Network-first. Cache-first means a deployed update is never picked up until
the cache happens to be cleared — users sit on an old build indefinitely.
Network-first costs one round trip and falls back to the cached shell when the
network is gone, which is the case offline support is actually for.

**How does a user get an update?**
A new worker installs and waits. The page detects the waiting worker and shows
an "Update" link rather than reloading underneath you — a silent reload would
throw away a plan someone is reading on a platform. Clicking it posts
`skip-waiting`, and the page reloads once on `controllerchange`, with a guard
because that event can fire more than once.

**How do you test a service worker without a browser?**
Read the real `public/sw.js` and run it through `new Function("self",
"caches", "fetch", src)` with fakes for those three globals. The registered
listeners are then callable directly with synthetic events. It tests the file
that ships rather than a copy of its logic.

**Did the tests actually catch anything?**
The mutation run did. Six of seven mutants died, but turning navigation
cache-first survived, because the test ran against an empty cache — where
cache-first and network-first behave identically. The fix was a case with a
populated cache *and* a live network. It is a good illustration that coverage
is not the same as discrimination.

**What is a maskable icon?**
An icon that promises its content survives the launcher cropping it to an
arbitrary shape; the guaranteed-visible area is the middle 80%. The generator
draws the maskable variant at 68% scale, which measures 20.5% clear top and
bottom versus 7.0% on the plain icon.

**Why `100dvh` instead of `100vh`?**
`100vh` on mobile means the height with the browser chrome retracted, so the
bottom of a `100vh` layout hides under the address bar. `100dvh` tracks the
real current height. `height: 100%` stays as the fallback for browsers without
`dvh`, and `env(safe-area-inset-*)` handles notches — which only reports
anything if the viewport meta sets `viewport-fit=cover`.

---

# Removing RAPTOR's closure requirement

## Concepts

### Why RAPTOR needs transitively closed footpaths at all

RAPTOR keeps one label per (stop, round): the earliest arrival. Its footpath
phase reads a snapshot of the stops improved this round and walks out of each
one, deliberately without chaining — a stop reached *by walking* is not then
used as a walk origin in the same pass.

That restriction is what forces closure. If you can walk A→B and B→C but the
feed holds no A→C entry, the two-leg walk gets deferred to the next round, and
a round is a trip. RAPTOR would report a transfer the traveller never made.

So the pipeline precomputes every stop-to-stop walking distance. The cost:
**a connected component of n stops becomes a clique with n(n−1) entries.**

### That cost is why buses were out of scope

At 191 rail stations the closure is 362 entries and nobody cares. The Phase 9
bus investigation measured what happens at bus scale: 9,673 stops at a 1,300 m
cap gave 41 components, the largest holding 8,834 stops, and a closure of
**78,499,808 entries**. Lowering the cap to 200 m fixes that and breaks every
metro interchange (Andheri 410 m, CSMT 516 m, Dadar 781 m).

The conclusion then was that buses needed a redesign, and it listed three
candidates. The third was "drop the closure requirement and use a RAPTOR
variant that relaxes footpaths differently". This chapter is that one.

### The variant: Dijkstra instead of a scan

Replace the snapshot-and-scan with a **multi-source Dijkstra over the direct
edges**, seeded with the stops improved this round and their arrival times.

Chaining is no longer a problem to be designed around; it is simply what
Dijkstra does: a stop improved by walking goes back on the frontier and is
walked from again, inside the same round, charging no trip. That is exactly
the property the closure was precomputed to provide — so the closure is no
longer needed, and the feed stores O(E) edges instead of O(V²).

```
closure:   for each marked stop p:  for each fp in closed(p):  relax
dijkstra:  seed heap with marked stops;  pop-min, relax direct edges, push
```

### The subtlety that keeps the output identical

A Dijkstra naturally records the *predecessor*: the stop the path came
through. Do that and a two-leg walk reconstructs as two walk legs, where the
closure reports one. The arrival times would match and every journey would
*look* different.

So the relaxation carries the **walk origin** — the stop where walking began —
rather than the predecessor, along with the time it was reached. One walk, one
leg, same as the closure. This is a reporting decision, not an algorithmic
one, and it is what makes the two strategies comparable field by field instead
of only on arrival time.

### The bug this found: round(a+b) ≠ round(a)+round(b)

The first comparison run disagreed on **138 of 1000** queries. Not by minutes —
by one to three seconds.

The pipeline closed the footpath set over **metres** (Floyd-Warshall on
distances) and converted the total to seconds once at the end. The engine
relaxes **whole seconds**, each rounded up per edge. So a three-hop closure
entry was up to two seconds faster than the three edges it was made of. The
feed contained its own counterexample:

```
ANDHERI -> METRO_WESTERN_EXP_HIGHWAY         1118 s   (closure says)
ANDHERI -> ... -> METRO_WESTERN_EXP_HIGHWAY  1119 s   (its own legs say)
```

166 of 362 entries were like this. Nothing had ever noticed, because until now
the closure was the *only* footpath set anything read — there was no second
opinion to contradict it. Closing over seconds instead dropped the
disagreement to zero and cost a couple of seconds of pessimism on long walks.

The general shape is worth remembering: **a precomputed table and the thing it
precomputes are two representations of one quantity, and they agree only if
they round at the same point.** Neither algorithm was wrong. The assumption
that `round(a+b)` equals `round(a)+round(b)` was.

### Ties, and why they are counted rather than tolerated

After the fix, one query in 1000 still differed. Same arrival, same transfers,
same walking time, same stops — a different *train* named on one leg, 12:11
versus 12:12, both reaching Kurla at 12:17.

That is not a bug. RAPTOR's objective is (arrival time, number of trips); two
trains arriving in the same minute are indistinguishable to it, and which one
wins depends on the order stops were marked — which is precisely what changing
the footpath strategy changes.

The tempting fix is a tolerance: compare arrival times only. That is worse
than useless, because a tolerance wide enough to swallow this would also
swallow a real regression. So the test classifies instead:

- **identical** — every observable field matches,
- **tied** — the optimality fields match exactly and only the named trip
  differs, which the objective does not define,
- **differs** — anything else, and the test fails.

Result: 0 differs, 1 tie on the real feed, 0 ties on the generated one. The
tie is logged with both journeys so it can be read rather than trusted.

### The honest benchmark result

The Dijkstra is **slower** here, by roughly 5–10% at the median across repeated
runs, and that is expected: a closure scan is a flat array walk, a Dijkstra is
a binary heap, and at 191 stations there is nothing for the asymptotics to bite
on. The stable, load-independent counters are the interesting ones:

| | closure | Dijkstra |
|---|---|---|
| footpath entries the feed must hold | 362 | 152 |
| footpath edges relaxed per query | 255 | 150 |

So the trade is explicit: the closure stores 2.4× the edges to avoid a heap.
At this size that is a good deal. It stops being one quadratically.

The heap is a hand-written binary min-heap rather than `container/heap`,
because that interface boxes every item and shows up as allocations in a loop
the Phase 6 benchmarks measure in microseconds.

### What the mutation round proved, including where it couldn't

Nine mutations were run against the new relaxation. Six died. The three that
lived are the interesting part, because all three are *performance* mutations
and the correctness oracle is structurally blind to them:

| mutation | answers | footpath edges relaxed/query |
|---|---|---|
| (as written) | — | 150 |
| drop the stale-entry skip | unchanged | 167 |
| scramble the heap order | unchanged | 160 |
| drop the heap reset between rounds | unchanged | 150 |
| drop target pruning in the walk phase | unchanged | 150 |
| relax the **closed** set instead of the direct edges | unchanged | 373 |

Three lessons came out of that table, and none of them were visible from the
green test run:

**The heap's order is a performance property; its completeness is a
correctness one.** Pushing on every improvement makes the relaxation
label-correcting: hand entries back in the wrong order and an under-relaxed
stop is simply improved and pushed again. Lose an entry, though, and journeys
disappear. That is why "pop an arbitrary element" died and "compare the wrong
way" did not — so the heap got its own unit test, as a data structure, which
is the right tool for a property the oracle cannot see.

**Two lines were not earning their keep, and the comments now say so.** The
heap reset is provably redundant (the drain loop empties it) and the
walk-phase target-pruning bound never fires on this network. Both stay — one
as insurance against a future early exit, one because it may bite on a denser
graph — but a comment claiming they were load-bearing would have been a lie
the next reader would believe.

**One survivor was a feature.** Relaxing the closed set instead of the direct
edges gives identical answers at 2.5× the edges, because every closure edge is
itself a shortest path. That is exactly the fallback the loader takes on a feed
with no `lokal_hops` column — somebody else's GTFS. Its survival is the
evidence that the fallback is safe, so the number is now in the comment that
makes the claim.

## Likely interview questions

**Why does RAPTOR need transitively closed footpaths?**
Because its footpath pass does not chain — a stop reached by walking is not a
walk origin in the same pass. Without closure, a two-leg walk is deferred to
the next round, and a round is a trip, so the engine reports a transfer that
never happened. Closure is the precondition that makes one label per stop
enough.

**What does closure cost, and when does that matter?**
A component of n stops becomes a clique: n(n−1) entries. 362 for 191 rail
stations. Measured at 78,499,808 for a 9,673-stop bus feed, in one component
of 8,834. That is what put buses out of scope — not data sourcing.

**How did you remove the requirement?**
Relax the round's footpaths with a multi-source Dijkstra over the directly
routed edges, seeded with the stops improved this round. Chaining is what
Dijkstra does, so the property closure was precomputed to supply comes for
free, and the feed stores O(E) edges instead of O(V²).

**How do you know the new strategy is correct?**
The same way RAPTOR is known to be correct: a second implementation and 1000
seeded queries. The two strategies must produce identical journeys, leg for
leg, not merely equal arrival times — on the real feed and on a generated
network so CI checks it without data.

**Did that find anything?**
Yes, immediately: 138 of 1000 queries disagreed by one to three seconds. The
pipeline closed over metres and rounded once; the engine sums per-edge seconds
each rounded up. 166 of 362 closure entries claimed a walk faster than their
own legs. Fixed by closing over seconds. It had been latent since Phase 2 and
was unfindable with one implementation.

**You still have one query that differs. Why is that acceptable?**
It is a tie in the objective: same arrival, same transfers, same walk, a
different train at 12:11 instead of 12:12 both arriving 12:17. RAPTOR has no
basis to prefer either. I classify it as a tie and count it rather than
widening the comparison to a tolerance, because a tolerance that hid this
would also hide a regression.

**Is the new strategy faster?**
No — about 5–10% slower at the median on this network, which is what I expected
and what I measured rather than assumed. A flat scan beats a heap at 191
stations. What changes is storage: 152 edges instead of 362, growing linearly
with density instead of quadratically with component size.

**How do you test that a configuration flag actually does something?**
Not with the journeys, which is the trap here: the two strategies are *proven*
to return identical ones, so no route response can reveal which is running. A
flag that silently did nothing would leave every correctness test green. The
only observable is work done, so the wiring tests assert on
`raptor.Stats.FootpathsRelaxd`, and `/health` reports the live strategy
because nothing else can. Both the "set it only at construction" and the
"hardcode /health" mutants are caught by those.

**Why set the strategy on every pool borrow rather than once?**
Searchers are pooled across requests. Configuring one only when it is first
constructed means a planner serves its early queries correctly and later ones
with whatever the previous borrower left behind — intermittently, under
concurrency, and invisibly, since both strategies give the same answers. One
field write against a search costing microseconds is the right price.

**A mutation survived. Doesn't that mean your tests are weak?**
It depends which mutation. Three survived here and all three were performance
changes that provably do not alter any answer — I measured each one's effect on
relaxation count to show it. A correctness oracle cannot and should not catch
those. The right response was to test the heap directly as a data structure,
and to correct two comments that implied redundant lines were load-bearing.

**So can you do buses now?**
Not yet, and the docs say so. This removes the quadratic-storage objection,
which was the hard one. The archive still has no intermediate stop times, a
licensed replacement feed would add 2.68 million stop_times whose performance
I have not measured, and the per-mode cap problem is untouched. Buses are now
blocked on measured work rather than on a design that could not work.

---

# Making the station search usable without a mouse

## Concepts

### A text box with a dropdown is a combobox, and that word has a spec

The station field looks like an input with a list under it. To assistive
technology it was an input with *nothing* under it: a screen reader announced
a plain text box, never said a list had appeared, never said how many stations
were in it, and never said which one anything was on. A keyboard user could
Tab through the suggestions only because each one happened to be a `<button>`,
which meant Tab walked through eight stations instead of leaving the field.

The WAI-ARIA Authoring Practices combobox pattern specifies what the markup
has to say:

| attribute | on | says |
|---|---|---|
| `role="combobox"` | the input | this is a text box with a popup |
| `aria-expanded` | the input | whether the popup is showing |
| `aria-controls` | the input | which element the popup is |
| `aria-autocomplete="list"` | the input | suggestions appear as you type |
| `aria-activedescendant` | the input | which option the arrow keys are on |
| `role="listbox"` | the list | this is a set of choices |
| `role="option"` + `aria-selected` | each item | this is one choice, highlighted or not |

Two consequences worth knowing:

**Options are not buttons.** A listbox option is a `<li role="option">`. Making
it focusable puts every suggestion in the tab order; the pattern instead keeps
focus on the input and uses `aria-activedescendant` to point at the highlighted
option. The highlight is therefore not a focus ring — it has to be painted.

**`aria-controls` must resolve even when collapsed.** So the `<ul>` stays in
the DOM and is `hidden`, rather than being conditionally rendered away. `hidden`
also takes it out of the accessibility tree, so a screen reader cannot find a
stale list of stations inside it.

### The keyboard rules went in a pure module

The navigation rules are fiddly and completely invisible to anyone testing
with a mouse — the same argument that put the GTFS clock and the contrast rule
under test. So they live in `lib/combobox.ts` as a pure function:

```ts
onKey(key, state, count) -> { state, select, preventDefault }
```

`preventDefault` is returned rather than decided in the component because it
is part of the behaviour, not a detail of it. An un-prevented ArrowDown
scrolls the page out from under the list. An un-prevented Enter submits the
form instead of choosing the station under the cursor.

And the converse matters just as much: **Enter must only be swallowed when it
has something to commit.** Swallow it unconditionally and a keyboard user
types a station name, presses Enter, and nothing happens at all. Tab is never
swallowed, because Tab has to keep moving focus.

### Writing the test first caught my own off-by-one

The first run failed on one case: ArrowUp when the list is open with nothing
highlighted. The implementation ran it through the wrapping helper —
`wrap(-1 - 1, 5)` is **3**, not 4 — so stepping back from "nothing" skipped the
last option. The fix is to treat "open with nothing active" as the same case
as "closed": go to the end explicitly.

That is the whole argument for extracting the reducer. The bug is one index
wrong on one key in one state, it has no visual symptom, and nobody would find
it by clicking.

### Why one test file loads jsdom, and the rest still do not

The frontend suite deliberately avoided DOM tests: the component layer is thin
and the silent failures live in the formatters. This component is the
exception that proves the rule. The ARIA attributes *are* the deliverable, and
a component that computed the right answer from the reducer and then ignored
it would pass every pure test.

So `SearchPanel.test.tsx` carries `// @vitest-environment jsdom` as a
per-file pragma. The pure-logic tests still run with no DOM at all, and the
dependency cost is four dev packages that never reach the bundle.

The mutation round found two things that only the DOM tests could pin, and
both needed a *particular* kind of assertion:

**`preventDefault` is unobservable through its consequences.** jsdom does not
scroll and does not do implicit form submission, so "Enter also submitted the
form" changes nothing it can see. The test has to assert on the event:
construct it with `createEvent.keyDown`, fire it, and check
`defaultPrevented`. Both "never prevent" and "always prevent" are caught that
way; the latter matters because it would trap Tab inside the field.

**`reconcile` looked like dead code until the right test existed.** Typing
already resets the highlight on every keystroke, so removing `reconcile`
changed nothing in any test that typed. It earns its keep on the other path:
the `stops` list changing under an open list. Pinning that needed a rerender
with a *different* stops array — and pinning that it is keyed on the match
count rather than the feed size needed one where the feed length stays at four
and only the matches shrink. Without that case, `reconcile(combo, stops.length)`
passes everything.

## Likely interview questions

**What makes an autocomplete accessible?**
It is a combobox, and the ARIA pattern says what the markup must expose:
`role="combobox"` with `aria-expanded`, `aria-controls` and
`aria-activedescendant` on the input, `role="listbox"` on the popup, and
`role="option"` with `aria-selected` on each item. Focus stays on the input
throughout — the options are not focusable, because that would put eight
stations in the tab order.

**Why aren't the suggestions buttons?**
A button is a thing you activate; an option is a thing you choose from a set.
Beyond the semantics, making each one focusable means Tab walks through the
whole list instead of leaving the field. `aria-activedescendant` is how the
pattern points at the current option without moving focus.

**Why is the list in the DOM when it is closed?**
`aria-controls` has to resolve to a real element. The `<ul>` is always
rendered and `hidden`, which both keeps the reference valid and removes it
from the accessibility tree so a screen reader cannot read a stale list.

**Where does the keyboard logic live, and why?**
In a pure module, `onKey(key, state, count)`, returning the next state plus
whether to select and whether to `preventDefault`. It is invisible logic with
no visual symptom when wrong — the same reason the GTFS clock and the contrast
rule are pure and tested. Writing the tests caught a real off-by-one: ArrowUp
from "nothing highlighted" skipped the last option, because wrapping -2 into a
list of 5 gives 3.

**You said no DOM tests. Why is there one now?**
Because here the DOM wiring is the feature. A component that read the reducer
correctly and then dropped the result would pass every pure test. It is one
file with a per-file jsdom pragma, so the rest of the suite is unchanged.

**How do you test something like preventDefault?**
Not through its consequences — jsdom neither scrolls nor implicitly submits
forms, so ignoring `preventDefault` looks identical. You assert on the event
itself: build it with `createEvent.keyDown`, dispatch it, and check
`defaultPrevented`. That catches both forgetting to call it and calling it
unconditionally, which would trap Tab in the field.

---

# Knowing when the timetable has gone stale

## Concepts

### An expired feed is the project's own failure mode

`feed_info.txt` declares `feed_start_date` and `feed_end_date`: the window the
publisher says the timetable is good for. Nothing in the engine read them.

That matters more here than it would in most systems, because of what an
expired feed looks like from outside. It does not error. It does not return
nothing. It returns a journey with real stations, plausible times and a train
number — computed correctly from data that stopped being true in April. This
is the same shape as the two failures the project already refuses by design:
the pipeline will not invent a timetable, and the service worker will not
cache a journey plan. Both for the same reason — **a confident wrong answer is
worse than a loud failure**, because the user cannot tell.

### GTFS dates are calendar dates in the agency's timezone

The subtle part. `feed_end_date: 20270417` is not an instant. It is a calendar
date, and GTFS says service dates are interpreted in `agency_timezone` — which
`agency.txt` declares, and which the loader had also never read.

So "has this feed expired?" is a question about **today in Mumbai**, not today
on whatever machine the server happens to run on:

```
2027-04-17 22:00 UTC  ==  2027-04-18 03:30 IST
```

A server comparing against its own UTC clock calls that feed current; in
Mumbai it expired three and a half hours ago. A server in Los Angeles has the
opposite bug and retires the feed most of a day early. The feed states which
timezone it means, so the engine loads it and honours it.

GTFS also requires every agency in one feed to share a timezone, so a feed
that breaks that rule is malformed. Letting the first agency silently win
would pick a clock for the other one.

### The end date is inclusive

A feed valid "to the 17th" is good for all of the 17th. Comparing `today`
against the start of the end date retires every feed a day early, on every
feed, forever — and it is the kind of bug that is invisible for 364 days a
year. It gets its own test for exactly that reason.

### Serve anyway, but say so — in three places

The tempting design is to refuse to route on an expired feed. That is worse
than the problem: Mumbai's suburban timetable changes slowly, a feed a week
past its date is still almost entirely right, and a router that goes dark
helps nobody.

So the engine serves, and reports, in three places because three different
people need to find out three different ways:

| who | where | how |
|---|---|---|
| whoever started it | stderr at startup | `warning: feed EXPIRED 211 day(s) ago…` |
| a monitor | `/health` | `status: degraded`, `feed_status`, `feed_days_remaining` |
| a passenger | a banner in the web app | "This timetable expired on …" |

stderr rather than the structured logger, because `-v` defaults to off and
this is precisely the message that must not depend on a verbosity flag.

The banner is amber, not red, and says journeys are *still planned from it*.
Red would claim the app is broken, which is a different and untrue statement:
the routing is correct, the data is old.

### "I cannot tell" is not "something is wrong"

`feed_info.txt` is optional in GTFS and its dates are optional within it, so a
feed that declares no window is ordinary rather than faulty — most
third-party feeds look like this. Treating unknown as degraded would mark all
of them unhealthy and teach whoever reads the health check to ignore it.

So `FeedUnknown` counts as OK, and the distinction is kept where it belongs:
`feed_status` reports `"unknown"` explicitly for anyone who looks. Crying wolf
is itself a bug.

### Injecting the clock is what makes any of this testable

Everything interesting about a validity window happens on two days of the
year. A test that asserts "today is inside the window" passes for 364 days
whatever the comparison is, including a wrong one.

So `Validity.StatusAt(now)` takes the time as an argument and the API server
takes an `Options.Now`. The tests then pin the boundaries exactly — the last
valid day, the first invalid one, and 22:00 UTC on the changeover. The
alternative is a test suite that starts failing on its own one morning in
April 2027, which is the worst possible way to find out.

### The warning was only as good as the date it enforced

Having built all of that, the obvious question is where `feed_end_date`
comes from. The answer was uncomfortable:

```python
start = date_from(version.txt)      # a fact: the archive's own stamp
end   = start + timedelta(days=365) # a number I made up
```

Nothing in `mumbaidb.zip` says how long its timetable is valid. GTFS requires
an end date, so one had to be chosen, and a year is roughly how often Indian
Railways revises suburban timetables. But the expiry machinery was now
enforcing a guess with the same confidence it would enforce a published date
— which is precisely the failure mode it was built to prevent, one level up.

There were three options. Drop the end date: honest, and makes the expiry
check impossible. Keep the guess silently: the check becomes theatre. Or
label it, which is what the pipeline does now — the interval is a named
constant carrying its own reasoning, and **the build and `/health` both report
how old the source actually is**, which is the number that needs no assumption:

```
feed_status: current     feed_days_remaining: 109    <- against an assumption
feed_published: 2026-04-17   feed_age_days: 256      <- against the stamp
```

All three are true at once. A feed can be comfortably current and built from
eight-month-old data, and only the last number says so. The build warns past
180 days — a warning, never an error, because old data is still the best data
available and refusing to build helps nobody.

The general lesson is about derived values. The moment a computed number is
written into a field that looks like data, its provenance is gone: a reader
cannot tell `feed_end_date` from a publisher's commitment. Either keep the
assumption out, or keep the fact beside it.

## Likely interview questions

**Where does your feed_end_date come from?**
`feed_start_date` is the source archive's version stamp, which is a fact.
`feed_end_date` is that plus a year, which is an assumption — nothing in the
source says how long the timetable is valid. It is a named constant with the
reasoning attached rather than a bare `+ 365`, and both the build and
`/health` report the source's real age next to it, because that number needs
no assumption. Otherwise the expiry warning would be enforcing a guess with
the confidence of a fact, which is the thing it exists to prevent.

**How does your router know its data is current?**
It reads the validity window from `feed_info.txt` and compares it against
today in the agency's timezone. The result goes to stderr at startup, into
`/health` as `feed_status` and `feed_days_remaining`, and into a banner in the
web app. Before this, an expired feed answered exactly like a current one.

**Why does the timezone matter for a date comparison?**
Because GTFS dates are calendar dates in `agency_timezone`, not instants. At
22:00 UTC on the last valid day it is already tomorrow in Mumbai, so a
UTC-only server keeps serving an expired feed for five and a half hours; a
server in Los Angeles retires it most of a day early. The feed says which
timezone it means.

**Why not just refuse to serve an expired feed?**
Because that is worse than the problem. The suburban timetable changes slowly,
a feed a few days past its date is still nearly right, and going dark helps
nobody. The right answer is to serve and be loud about it — which is also why
the startup warning goes to stderr rather than through the logger, since `-v`
defaults off.

**What if a feed has no dates at all?**
It reports `unknown` and stays healthy. The fields are optional in GTFS, so
most third-party feeds have no window; marking them degraded would make the
health check meaningless. Crying wolf is a bug in its own right.

**How do you test something that depends on today's date?**
Inject the clock. `StatusAt(now)` takes the time as an argument, so the tests
pin the exact boundaries — the last valid day, the first invalid one, and the
UTC/IST changeover hour. Otherwise the only honest test passes for 364 days a
year and the suite starts failing by itself in 2027.

**Which bug did writing it nearly introduce?**
Two. The end date is inclusive, so comparing against the start of that day
retires every feed a day early — invisible except on one day a year. And my
first timezone test built its control case wrong, mixing IST-parsed dates with
a UTC clock, which demonstrated a third bug rather than the one I meant.

---

# Telling a measurement from a coincidence

## Concepts

**The benchmark report was stale against its own generator.**
`docs/BENCHMARKS.md` is generated by `go run ./bench` and must never be
hand-edited. That rule protects the numbers from being massaged, but it does
nothing about a different failure: the generator grew a whole new section —
the closure-vs-Dijkstra comparison — and the committed report was never
regenerated, so the file documented an engine that no longer existed. A
generated artifact is only as current as its last run, and nothing in the
repository was tracking that. Checking in generated output means owning the
question "generated *when*, and from what?"

**Load average belongs in the report, not in the chat log.**
The machine table recorded CPU model, core count, Go version — everything
fixed — and omitted the one variable that actually moves the numbers: how busy
the machine was. Four separate times I decided not to regenerate the report
because load was 3–4 against a 0.84 baseline. That judgement lived in
conversation and would have been lost forever. It is now a row:

| Load average (1 / 5 / 15 min) | 0.51 / 0.95 / 0.75 |

and a closing line giving the load at the start *and* end of the run. Those two
being close is the point — the run takes seconds, which is short against a
1-minute decaying average, so a large jump means something else seized the
machine mid-run and the tail percentiles are measuring that instead.

Note the subtlety: `make bench` goes through `go run`, which compiles first, so
the 1-minute figure carries some of the Go toolchain's own work. That is why
all three averages are printed rather than just the first.

**One pass is enough for a big difference and useless for a small one.**
RAPTOR versus TD-Dijkstra is a stable 1.37–1.39x median on every run; a single
pass measures it fine. The two footpath strategies are within a few percent,
and there a single pass cannot separate the algorithms from the operating
system. Measured across repetitions, the p99 ratio came out:

```
run 1: 1.03x    run 2: 1.09x    run 3: 0.77x    (earlier run: 2.42x)
```

The same code, the same 1000 queries, four answers spanning 0.77x to 2.42x. The
first report I nearly committed contained the 2.42x and would have claimed the
Dijkstra's tail is 2.4x worse — a conclusion the data does not support. At 1000
queries the p99 *is a single query*, and a single query is exactly where a
scheduler hiccup lands.

The fix is to repeat the paired comparison (`footpathReps = 5`), report the
median across repetitions, and print the spread next to it. A ratio quoted
without its spread cannot be distinguished from noise.

**Alternate the order of the two things you are comparing.**
Each repetition now runs closure-then-Dijkstra on even passes and
Dijkstra-then-closure on odd ones. If one strategy is always measured second it
is always measured on a hotter CPU, and that bias lands entirely on one column
of the table.

**Ratios survive load; absolute numbers do not.**
One validation run landed while something else was using the machine. Absolute
medians more than doubled — 136 µs to 290 µs — while the median *ratio* stayed
at 1.03–1.09x. That is the empirical case for the line the report has always
ended with: *numbers move with the machine; the ratios between algorithms are
the point*.

**A generated report must derive its conclusions, not assert them.**
My first version of the stability paragraph hardcoded the sentence "The median
ratio holds still; the p99 ratio does not." That was true of the run I wrote it
on. On any run where the median *didn't* hold still, the report would have
printed a confident falsehood underneath numbers that contradicted it. The
prose is now branched on the measured spread against a named threshold
(`stableBand = 0.15`), and the report will tell you to re-run on a quieter
machine rather than quote a cost it cannot support. This is the same bug as the
invented `feed_end_date` one level down: a claim presented with more confidence
than its evidence earns.

**Deterministic counters are a free integrity check.**
Rounds (3.9), routes scanned (728), stops visited (8341), nodes settled (1054),
edges relaxed (4842) are identical between the old report and the new one,
because they depend on the algorithm and the seed, not the clock. Only the
timings moved. That is strong evidence the regenerated run is sound rather than
a different measurement of a different thing — and if one of those counters
*had* moved, it would mean a behavioural change hiding inside what looked like
a routine benchmark refresh.

## Likely interview questions

**Your benchmark says the Dijkstra is 1.06x slower. How do you know that is real?**
Because it was measured five times and the ratio stayed within a 0.02x band,
and the report prints that band. The p99 ratio from the same runs swung from
1.00x to 1.09x on a quiet machine and from 0.77x to 2.42x on a busy one, so I
don't quote a tail difference at all — the sample can't resolve one.

**Why is the p99 unreliable when the median isn't?**
With 1000 queries the median is the 500th value, surrounded by hundreds of
near-identical neighbours, so one perturbed sample barely shifts it. The p99 is
the 990th — effectively one query. Any scheduler preemption, page fault or
frequency change during that one query becomes "the tail latency". To report a
p99 honestly you need either far more samples or repetitions, and repetitions
were cheaper here.

**Why not just run it on an idle machine and stop worrying?**
Because "idle" is unverifiable after the fact. Recording the load average makes
the claim checkable by whoever reads the report, including me in six months.
And the repetition logic keeps working on a laptop that is never truly idle,
which is the realistic case.

**What is `stableBand = 0.15` and how did you choose it?**
It is the width a ratio's spread may have before the report refuses to draw a
conclusion from it. It is a judgement call, not a statistical test, and the
comment says so — the point of naming it as a constant is that it can be argued
with instead of being buried inside an `if`. A real alternative would be a
confidence interval over the repetitions; at five repetitions that would be
more arithmetic than evidence.

**What would you do differently with more time?**
Pin the process to a core set and disable frequency scaling, which removes the
two biggest noise sources; raise the repetition count and report a confidence
interval; and have CI fail if the committed report's feed version or
deterministic counters disagree with a fresh run, which is what would have
caught the report going stale in the first place.

---

# A button that read out the whole itinerary

## Concepts

**The accessible name is computed, and nobody shows it to you.**
Every control has an *accessible name* — the string a screen reader announces
when it takes focus. For a `<button>` with no `aria-label`, that name is built
by walking its descendants and joining their text. The journey card rendered
its expanded leg list inside the button, so the name became:

```
"09:00 → 09:4848 min Fastest1 change5 min walking WesternAndheri 09:00 →
 Dadar 09:25 fast · train 12345 3 stops on the way Bandra · Mahim · Matunga
 Road CentralDadar 09:30 → Csmt 09:48 slow 2 stops on the way Byculla ·
 Sandhurst Road"
```

232 characters, read out in full, on every focus. The page *looked* perfect —
that string is never drawn anywhere, which is exactly why it survived.

**`<button>` takes phrasing content, and `<details>` is interactive content.**
Two separate rules were broken. `<ol>` is flow content, not phrasing, so it may
not appear in a button at all. `<details>`/`<summary>` is *interactive* content,
and nesting one interactive control inside another is a WCAG 4.1.2 (Name, Role,
Value) failure in its own right — the inner control is focusable but has no
reachable role, and assistive technology flattens it into the outer control's
name.

**The third bug was behavioural, not just semantic.**
Clicking "3 stops on the way" bubbled to the button, so every disclosure toggle
also fired `onSelect`. That one a sighted mouse user could hit, and it had been
there the whole time.

All three have one cause and one fix: the list is now a *sibling* of the button
inside the `<li>`, and the `<li>` became the card so the border still wraps
both. Name: 232 → 49 characters.

**Whitespace in JSX is not whitespace in the DOM.**
JSX strips whitespace that spans a newline, so

```jsx
<span className="times">…</span>
<span className="dur">{duration(j.seconds)}</span>
```

puts those two spans *adjacent* in the DOM. On screen flexbox separates them
and it reads fine; in the accessible name they concatenate — `"09:4848 min"`,
`"Fastest1 change5 min walking"`. The fix is an explicit `{" "}`, which flex
layout ignores (whitespace-only text nodes are not flex items) and the name
algorithm does not.

**`hidden` loses to any author `display` rule.**
The leg lists stay mounted so `aria-controls` can name a real element, and are
hidden with the `hidden` attribute. But `hidden` hides via a *user-agent* rule
of `display: none`, and `.legs` sets `display: flex` — author styles outrank UA
styles, so every "hidden" list would have rendered in full. The guard is one
line:

```css
[hidden] { display: none !important; }
```

It is global rather than a fix at `.legs`, because the next component to add a
`display` rule beside a `hidden` attribute will hit the same thing.

**A test suite can be blind in a way that looks like coverage.**
This is the part worth remembering. jsdom applies no stylesheets. So the
component tests asserting `legList.hidden === true` pass in a DOM where
`hidden` is honoured for free — while the shipped page would show everything.
The tests were not wrong; they were *silent about the thing that could break*.
So the stylesheet gets its own test file that reads `index.css` as bytes and
asserts the guard exists, the same technique `sw.test.ts` uses on the real
service worker. Neither file covers the claim alone.

**Use the library's accessible-name computation, not your own.**
The first version of these tests imported `computeAccessibleName` from
`dom-accessibility-api`. It worked under `tsc --noEmit` and failed under
`tsc -b`: the package is a *transitive* dependency of Testing Library with
types its `exports` map does not expose. Rather than add a direct dependency,
the assertions became `getByRole("button", { name: … })`, which runs the same
algorithm through a public, typed API. A plain string must match the whole
name; a regular expression matches part of it.

## Likely interview questions

**How would you find a bug like this?**
Not by looking at the page, which is the point. Render the component and ask
the accessibility tree what it says — `getByRole("button", { name })` fails
loudly when the name is wrong. The structural version is cheaper still:
assert that no button contains `details`, `summary`, `ol`, or another button.
That is four lines and it holds the whole class of defect shut.

**Why not just put `aria-label` on the button and move on?**
It would fix the announcement and leave the invalid HTML and the bubbling
click. It also risks WCAG 2.5.3 (Label in Name): a voice-control user who says
"click 09:00" needs the visible text to appear in the accessible name, and a
hand-written label drifts from the visible text the first time either changes.
Fixing the structure fixes the name as a consequence, which is the better
direction.

**Why keep the hidden lists in the DOM at all?**
So `aria-controls` can point at something. `aria-controls` naming an element
that does not exist is worse than omitting it. It is the same decision the
station combobox makes with its listbox, and it costs nothing here — a handful
of journeys, each a few legs.

**Your tests passed before the fix. What does that tell you?**
There were no tests on this component at all; the suite had 125 tests and none
of them touched it. Coverage of the *other* files was not evidence about this
one. The more useful version of the question is the stylesheet: there I had
tests that passed and would have kept passing while the feature was broken in
the browser, because the test environment did not model the thing that breaks.
Knowing what your test environment does *not* simulate is part of knowing what
your tests mean.

**How do you know the fix works rather than just the tests passing?**
Seventeen mutations, all caught: moving the list back inside the button,
dropping each `{" "}` separator, removing `aria-expanded` and `aria-controls`,
un-hiding the lists, inverting both pluralisations, swapping the Pareto labels,
constant-folding `onSelect(i)` to `onSelect(0)`, and five against the
stylesheet including deleting the `!important`.

---

# The log that recorded where people went

## Concepts

**A routing API's query string is location data.**
`GET /route?from=19.01234,72.84567&to=18.94012,72.83567&depart=09:00` is a
person's position to about a metre, their destination, and when. The engine
needs all of it to answer. The *log* needs none of it after the answer is
sent, and a sequence of those lines with timestamps is a movement history.
This was not a hypothetical: the request logger passed `r.URL.RawQuery`
straight to `slog`.

**The worse leak was on the error path, at the default level.**
`writeError` logs its message at `WARN`. The server's default level *is*
`WARN` — `-v` only lifts it to `INFO` — so this needed no flag at all:

```
level=WARN msg="request rejected" code=outside_coverage
  detail="origin 72.84567,19.01234 is more than 500 m from any walkable street"
```

The messages are written by this package but *embed what the caller sent*. So
the path that recorded a precise location by default was the one taken by
someone who had just mistyped their own coordinates. The useful habit here is
to ask of every log line not "is this sensitive?" but "what is the worst input
that can reach it, and at what level?"

**Redact the log, not the response.**
The reply to the caller keeps full precision. They sent the value; echoing it
back is how a swapped latitude and longitude gets noticed. Only the logged
copy is coarsened. Those are two different audiences with two different
threat models, and conflating them breaks a feature to protect data its owner
already has.

**Two decimal places is a judgement, and it is written down.**
`coarsePlaces = 2` is about 1.1 km of latitude. Enough to answer "are queries
from the north of the city failing?", not enough to name a building. Full
deletion would have been safer and would have made that question
unanswerable. The constant carries its reasoning so the trade can be argued
with rather than rediscovered.

**Allowlist, not denylist — this is the part that generalises.**
Unrecognised parameters are logged by name only, as `(redacted)`. A denylist
protects the fields someone thought of on the day they wrote it and leaks
every field added afterwards, because leaking is the default and remembering
to add the field is the exception. An allowlist fails the other way: a new
parameter is uninformative in the logs until somebody decides it is safe,
which is a bug report rather than a breach.

**My own test found the hole in my own fix.**
The first version reasoned: if the value does not parse as `lat,lon`, it must
be a stop id, so log it. But `19.01234,72.84567x` is one stray keystroke from
a precise position and parses as neither. The end-to-end test caught it:

```
query="depart=09:00&from=19.01234,72.80567x&to=NORTH"
```

The `detail` was correctly coarsened; the `query` was not. The fix is two
layered rules rather than one — rewrite any coordinate pair found *inside* the
value, then refuse the whole value if a number with three or more decimal
places survives that. A lone `19.01234` is half a position and is dropped too.

**Unit tests would not have found it.**
They pinned the rules I had thought of. The end-to-end test runs real requests
through the real handler chain and reads what the real `slog` handler wrote,
so it also covers the rules I had not thought of — and the wiring, which a
redaction function nobody calls would pass every unit test without.

## Likely interview questions

**Why not just turn request logging off?**
Because then you cannot debug anything. The 404s, the 422s and the latency
tail all live in those lines. The question is not whether to log but at what
resolution, and the answer differs per field: a stop id is a public place and
stays, a coordinate is coarsened, an unvetted parameter is dropped.

**Is two decimal places actually enough protection?**
On its own, no, and the README says so rather than implying otherwise. About
1.1 km in Mumbai is a neighbourhood, and a coarse origin paired with a coarse
destination and a timestamp is still a weak trip record. It is a large
reduction in harm for a small loss of debuggability, not anonymisation. If
this held real user traffic the next steps are a retention limit and dropping
the location fields entirely outside a debug build.

**How do you know the redaction is actually wired in?**
Because the tests read the real log. Seven mutations were tried and all seven
caught — reverting the request logger to the raw query, dropping the
coarsening in `writeError`, logging unknown parameters by value, treating a
near-miss coordinate as a stop id, raising `coarsePlaces` to 5, removing the
key sort, and removing the length clamp.

**Why sort the query keys?**
Map iteration order in Go is deliberately randomised, so the same request
would log its parameters in a different order each time. That makes log lines
undiffable and breaks any grep or aggregation built on them. It costs one
`sort.Strings` on a handful of keys.

**Why clamp the value length?**
`from` and `to` are free-form text from the caller. An unbounded value is a
way to flood the log or bury a line in noise, and a log that nobody can read
protects nothing.

## Postscript: stopping the leak from coming back

Fixing the two call sites was the easy half. The hard half is that
`"query", r.URL.RawQuery` is the obvious thing for the next person to type,
it looks right, and it would pass every test in the package — because the
tests that would catch it are the ones nobody has written yet for the new
line. Defects that re-enter through a *plausible* edit need a guard, not a
test of the current code.

So a test parses the package's AST and fails if `RawQuery` appears anywhere
outside a `redactQuery()` call. Two details earned their keep:

**It reads the AST, not the text.** The first version matched source text and
failed instantly — on the comment in `redact.go` that *quotes*
`r.URL.RawQuery` while explaining the bug. A guard that cannot tell code from
prose about code has to be either silenced or weakened, and both of those end
with it deleted. Parsing costs ten lines and has no such failure mode.

**It checks its own wiring.** `if found == 0 { t.Error(...) }`. Without that,
renaming the field or deleting the call sites makes the test pass while
proving nothing — the classic way a guard rots into decoration. Mutating the
field name confirmed it fires.

**An audit, not a guess.** Every `log.*` call in the router was read: the
feed-loading and startup lines carry feed data, not requests, so the two
fixed paths were the only ones. The panic handler then *gained* the redacted
query it never had — a crash line carrying only a path is the hardest line in
the system to act on, and once the query is safe there is no reason to
withhold it.

**The client side has a third party in it.** Every map tile is a request to
`tile.openstreetmap.org` carrying a `Referer`. No coordinates live in this
app's URL today, so nothing leaks yet — but shareable links would change that
silently. The instinct is `no-referrer`; the policy forbids it, requiring a
valid `Referer` that a proxy must not blank. `strict-origin-when-cross-origin`
sends the origin only: identifies the app as the policy asks, reveals no path.
Verifying that requirement rather than assuming it is what stopped a
"hardening" that would have got the app blocked.

**One more interview question:** *your app does not leak anything today — why
spend time on it?* Because the leak arrives with a feature nobody will connect
to privacy. Shareable journey links are an obviously good idea, and the person
adding them will not be thinking about tile servers. A one-line default set
now costs nothing and removes the failure mode permanently.

---

# The label that was announced to nobody

## Concepts

**`aria-label` does nothing on a bare `<div>`.** The map container was
`<div className="map" aria-label="Journey map" />`. A `<div>` with no role
maps to `role=generic`, and ARIA does not support `aria-label` there — the
name is discarded. The attribute was present, spell-checked, and inert.

**Leaflet had already made it focusable.** Dumping the rendered container
showed what actually ships:

```
{"class":"map leaflet-container ...","aria-label":"Journey map","tabindex":"0"}
queryable by role region?: 0
```

So a keyboard user tabs *into* the map and hears nothing: a focusable element
with no accessible name and no role, which is WCAG 4.1.2. `role="region"` makes
the label count and turns the pane into a landmark people can jump to.

Not `role="application"` — that tells assistive technology to pass every
keystroke through to the widget, which costs more than it buys when every
endpoint is also reachable from the station combobox.

**A test can confirm the attribute and miss the defect.** `getByLabelText`
found "Journey map" perfectly well *before* the fix, because Testing Library
matches the attribute. `getByRole("region", { name })` goes through the
accessible-name computation and fails when the role cannot carry a name. When
testing accessibility, query the way the accessibility tree is built, not the
way the DOM is written — otherwise the test agrees with the bug.

**A dependency array can be a performance bug.** The station effect listed
`onPickStop`, and `App` rebuilds that callback whenever `picking`, `from` or
`to` change — which is every pick. So every pick cleared and recreated all 191
circle markers. Moving the handler into a ref (the pattern `onPick` already
used) leaves only `stops` in the list. Spying on `L.circleMarker` makes it
visible: 5 markers stay 5 across a re-render, where before they became 10.

## Likely interview questions

**How did you find a dead ARIA attribute?**
By rendering the component and asking for it by role rather than by label.
The label query passed either way; the role query is the one that models what
a screen reader does. Printing the container's real attributes also showed
Leaflet's `tabindex="0"`, which is what turned "cosmetic" into "WCAG failure".

**Why test a map at all, when jsdom does no layout?**
You don't test the pixels. You test the container's contract with assistive
technology, and the pure string logic — `legTooltip` branches on metro versus
suburban and falls back from `train_number` to `trip_id`, and a rendered map
will never show you it picked the wrong one. Seven mutations against those
branches were all caught.

**Why is `role="region"` load-bearing rather than decoration?**
Because the next person to tidy the markup will delete whatever looks
redundant. The comment and the test both say why it is there, and the test
asserts `tabIndex === 0` alongside it so the reason travels with the code.

---

# Silence is not a result

## Concepts

**An empty result is still a result, and it was announced as nothing.**
The sidebar's live region read:

```jsx
{busy ? "Searching" : journeys.length > 0 ? `${n} journeys found` : ""}
```

When a search found no journeys that evaluates to the empty string. The server
*does* always send a note explaining why — "no journey found; try a later
departure, a different day, or a larger max_walk" — but it rendered in a plain
`<p className="hint">` with no role, so it was never announced. A screen-reader
user heard "Searching", then nothing: audibly identical to the search having
silently failed, while everybody else could read the explanation on screen.

**The ternary hid the gap.** Three states crammed into one expression, and the
third is a bare `""` that reads as "nothing to say here" rather than as the
decision it actually is. Pulling it into `searchStatus(busy, count, note)`
forced the cases to be named, and the hole was obvious the moment they were.
The project's own rule already said this — *most tests are pure logic, because
the silent failures live there* — the live region had simply never been treated
as logic.

**Ordering matters once results and notes can coexist.** The walking-budget
note arrives *with* journeys, explaining why they break the budget. So the
count leads and the note follows; with no journeys the note *is* the result
and stands alone. `busy` wins over everything, because the previous search's
results are still in state while a new one runs and re-announcing them would
say the wrong thing at the wrong moment.

**Unit tests prove the rules; one end-to-end test proves the wiring.**
`searchStatus` has six unit tests and all six mutants were caught. None of
them says whether `App` calls it — a correct function nobody invokes passes
every unit test there is. So one test drives the real component with a stubbed
network, picks two stations from the combobox as a user would, and reads the
live region. Reverting `App` to the original inline expression makes exactly
that test fail, which is the strongest evidence available that it would have
caught the bug in the first place.

**Test the thing you did not break, too.** One of the three asserts the note
is *still visible on screen* for sighted users. The obvious bad fix — moving
the note into the `sr-only` span — would have fixed the announcement and
quietly removed the explanation from the page. Deleting that `<p>` makes that
test fail.

## Likely interview questions

**Why not just add `role="status"` to the note's `<p>`?**
It would work, and it would leave two live regions competing: the count and
the note would announce independently and in an order nobody controls. One
region with one composed string is predictable, and it makes "count first,
note second" an explicit decision rather than a race.

**How do you test an accessibility feature that has no visual form?**
Query the way the accessibility tree is built. `getAllByRole("status")` finds
live regions; reading their text is reading what would be spoken. The mistake
to avoid is asserting on class names or DOM structure, which pass whether or
not the announcement is right.

**Was this actually a bug for sighted users?**
No — and that is the point. The note was on screen the whole time and the
feature looked complete from every angle a developer normally checks. It was
only broken for people who could not see the screen, which is precisely the
class of defect that survives review.

---

# Checking the half of a benchmark that reproduces

## Concepts

**A committed generated file can rot silently.** `docs/BENCHMARKS.md` is
produced by `go run ./bench` and checked in. The rule "never hand-edit it"
protects the numbers from being massaged and does nothing about a different
failure: the generator grew a whole section — the closure-versus-Dijkstra
comparison — and the committed report went months without it, describing an
engine that no longer existed. Checking in generated output means owning the
question *generated when, and from what?*

**Split the report into the part that reproduces and the part that does not.**
Timings cannot be verified: they move with the machine, which is the entire
reason the report records its load average. But rounds, routes scanned, nodes
settled, edges relaxed, feed counts and allocations per query depend on the
algorithm, the feed and the seed — and on nothing else. Thirty such counters
now close the report, and `make bench-check` regenerates it and fails if any
moved.

This is the design constraint that matters: **a check that fails on every
machine but one gets deleted.** Restricting it to reproducible values is what
makes it survivable, and restricting it is only possible because the two kinds
of number were separated deliberately.

**The machine-independence claim was tested, not assumed.** The verification
happened to run on a badly loaded machine — load 7.08, Chrome at 68% — and
every counter still matched a reference generated moments earlier, and matched
the committed report taken at load 0.51. Timings in those runs differed by more
than 2×. That is the evidence the split is real.

**`allocs/op` is in; `B/op` and `ns/op` are out.** Allocation *counts* are
deterministic. Bytes are not — `B/op` for the pooled TD-Dijkstra was observed
at 7 on one run and 6 on another. One byte is enough to make a check fail for
no reason, and a check that cries wolf is worse than none.

**Record the counter next to the line that prints it.** Each `fpAdd` sits
beside the `w()` emitting the same number, so the two cannot drift apart
without somebody seeing both. The counters live in package state rather than
being threaded through eight reporting functions: this is a one-shot command
with one report, and a collector parameter on every signature would be noise
buying no isolation that matters.

**An unreadable report is an error, not an empty result.** A report generated
before this existed has no section. Treating that as "no counters, nothing
differs" would make the check silently vacuous — the same rot as a guard that
passes when its target is renamed. It errors instead, and the message says to
run `make bench`.

## Likely interview questions

**Why not check the timings too and allow a tolerance?**
Because picking the tolerance is picking between false alarms and a check that
never fires. Earlier measurements on this project showed the footpath p99
ratio swinging 0.77×–2.42× on identical code, so any tolerance wide enough to
survive that is wide enough to miss a real regression. Separating the
reproducible counters sidesteps the question instead of answering it badly.

**Why is this not in CI?**
It needs the GTFS feed, which is gitignored because the timetable comes from a
proprietary source. CI runs the parsing and comparison unit tests, which need
no data; the full check is a local gate. Saying exactly what a green badge does
and does not prove is a theme of this repo's CI, and this is part of it.

**What would this actually have caught?**
The missing footpath section, on the first run after the harness changed — a
new counter appears that the committed report has never seen, which the diff
reports by name. It would also catch a feed rebuild changing trip counts, and
any algorithm change that altered work done per query while leaving answers
correct.

## The same bug, one level up: a checker that checked nothing

`tools/check_docs.py` compares the figures this README copies against the
files they came from. Writing it reproduced, immediately, the exact failure
it was built to prevent.

The first version skipped any claim whose source it could not find. Run
against the real repository it printed **"README.md agrees with its sources"**
and exited 0 — while verifying almost nothing, because the benchmark report
had no counters section yet and every walk-graph assertion silently did
nothing at all.

That is the same rot as a guard that passes when its target is renamed, and
the same rot the fingerprint parser was already written to avoid (*"a report
with no section is an error, not an empty result"*). Knowing the rule did not
stop me writing it the wrong way in a different file twenty minutes later,
which is the more useful lesson: **"absent" and "agrees" must never be the
same branch**, and the only reliable way to find out which one you wrote is to
run the check against something it should fail on.

It now reports the claim it could not verify, names the missing counter, and
says how to produce it. Four claims currently come back that way, all pointing
at the one outstanding action: `make bench` on a quiet machine.

**Why check a README at all?** Because the alternative is to stop quoting
numbers in it, and a README with no numbers is worse. The duplication earns
its place; it just needs a link back to the source that a human will not
forget to follow.

## A green badge for a container that had never served anything

The CI job for the Docker image did two things: build it, and check that
running it with no feed exits non-zero. I had read that job several times
without noticing that **both assertions are failure paths**. Nothing in CI had
ever asked the container to plan a journey. An image that built cleanly,
started, parsed its flags, and then returned "no journey found" to every query
would have passed — with a green badge and a step named "It starts".

This is the same family as the two checkers already written up above, but one
level further out: not *a check that silently verifies nothing*, but *a set of
checks that collectively test only the half where things go wrong*. Failure
paths are easier to assert on — a non-zero exit needs no fixture — which is
exactly why a suite drifts towards them.

**The licensing constraint is what made the gap persist.** `data/gtfs` is
gitignored because it is derived from a proprietary archive, so the honest
answer had always been "CI cannot route; it has no feed". That is true, and it
quietly became a reason not to try. The feed CI cannot have is *the real one*.
Nothing stopped the repository from owning a small one of its own.

### Why a static fixture and not the generator

`internal/feedtest` already builds synthetic feeds, and reusing it was the
first instinct. Its `Write` takes a `*testing.T`, so it is reachable from Go
tests and from nothing else — certainly not from a container. The options were
to expose it as a command in the shipped module, or to write the feed out once
as plain CSV.

The CSV won on a property I did not expect to care about: **the expected
answer is readable**. `T1` calls at S1 09:00 and S3 09:20; the assertion says
09:20:00. Anyone can check the test against the fixture by eye. A generated
fixture would have made the expected value something you must run the
generator to learn, which is how an assertion ends up being whatever the code
happened to return.

### Getting the fixture wrong twice, visibly

The first draft put the three stops 1 km apart. The router answered correctly
and **walked the entire 2.1 km**, arriving 09:18:32 — 88 seconds before the
train. A passing test, a plausible-looking journey, and RAPTOR contributing
nothing to the result. Widening the stops to 3 km apart makes the ride the
only sensible plan.

The fixture also declares no `feed_start_date`. An earlier phase taught the
engine to notice an expired feed; a dated fixture would inherit that and the
smoke test would start failing some months from now for a reason that has
nothing to do with the image. **A test fixture with a date in it has a
shelf life.**

### Likely interview questions

- *Your CI was green. What was it not testing?* — The image's success path.
  Build plus "fails without a feed" are both failure assertions; nothing
  proved the container could answer a query.
- *Why not just assert HTTP 200?* — Because the router returning the wrong
  journey is a more likely bug than the router returning nothing, and 200
  cannot tell them apart. The check asserts exact times and trip ids.
- *How do you know the smoke test works?* — By breaking it: four mutations of
  the fixture, each caught with a specific message naming the field and both
  values. An assertion never observed failing is an assumption.
- *Why can't CI use the real data?* — It is derived from a proprietary
  archive and is gitignored. That constraint is real, but it only rules out
  *that* feed, not every feed.

## A sentinel a real value could reach

`Seconds` is an `int32` counting from the start of the service day, and
`Invalid` is `1<<31 - 1` — the maximum. That choice is written up a few
hundred lines into the type's own comment and it is a good one: routing
compares times with `<` everywhere, so making "never" the largest possible
value means it loses every comparison without a single special case.

What nobody checked is whether a *real* time could reach it.

`ParseTime` bounded minutes to 59 and seconds to 59, and bounded hours only
below, at `h < 0`. Hours legitimately exceed 23 in GTFS — `25:40:00` is how a
train arriving at 01:40 the next morning is written — so there was no obvious
ceiling to apply, and none was applied. Two consequences, both silent:

```
ParseTime("999999:00:00") -> -694970896   int32 wraparound, no error
ParseTime("596523:14:07") -> 2147483647   exactly Invalid, no error
```

The first is an ordinary overflow. The second is the interesting one: it is not
a crash, not a wrong number, but **a collision with the meaning of a number**.
A feed containing that string would describe a train the router would treat as
not existing.

### The lesson about sentinels

A sentinel is a value given a second meaning. That is safe exactly as long as
the first meaning cannot produce it — and that is a *parser* obligation, not a
property of the constant. `Invalid = MaxInt32` is correct. `ParseTime` letting
a caller construct `MaxInt32` is what broke it. The two pieces of code are in
the same file, eighty lines apart, and each is defensible on its own.

So: **whenever a type reserves a value, something must stop the input from
reaching it**, and that something belongs at the boundary where untrusted text
becomes the type.

### Why this was reachable from the internet

`parseDeparture` in the API hands `?depart=` straight to `ParseTime`. It
carefully checks the number of colons and then trusts the rest. So
`?depart=999999:00:00` answered **200** with `"depart":"-193047:-28:-16"` —
negative minutes and seconds, rendered by a `%02d` format that never
anticipated a negative — and a journey of 695,004,496 seconds. The sentinel
case answered 200 with `"depart":"--:--:--"`, leaking an internal marker into
a public response.

Input validation had been done at the API layer for coordinates, `k`,
`max_walk` and `day`. `depart` looked validated because it had a parse step.
**A parse is not a validation**; it only rejects what it cannot read, and this
parser could read nonsense perfectly well.

### Why a fuzz target, and what it asserts

A table test checks the rows somebody thought of. Nobody thinks of
`596523:14:07`. The fuzz target states the contract instead:

- a time that parsed is not negative,
- it is not the sentinel,
- it is inside the documented bound,
- and it survives `String()` then `ParseTime` unchanged.

That last one matters more than it looks: it is precisely the round trip the
API performs when it echoes a departure back to the caller.

1.5M executions found nothing beyond the two seeds. That is the usual outcome
and is not a waste: the value is the *stated contract* plus a corpus that runs
as ordinary unit tests. Deleting the bound makes four named seeds fail.

**Fuzzing is not in CI.** A time-boxed random search does not give the same
answer twice, and a gate that fails unpredictably gets switched off. It lives
behind `make fuzz`; only the seeds are a gate.

### Likely interview questions

- *Why not bound hours at 24?* — GTFS requires times past midnight to be
  written as 24+; the real Mumbai feed runs to `25:49:00`. The bound is 48,
  two whole service days, with a test asserting `24:00:00` through `48:00:00`
  are still accepted — over-rejecting here would look like "no journey found"
  rather than an error, which is harder to notice than a crash.
- *Is `MaxInt32` a bad choice of sentinel?* — No; it makes "never" lose every
  `<` comparison for free. The bug was that nothing stopped a parse from
  reaching it.
- *Why is a fuzz target better than more table rows here?* — Because the
  failure was at a value no one would enumerate. Fuzzing searches the space;
  the table records what the search found.
- *How do you know the fuzz target works?* — Removing the bound makes four
  seeds fail with specific messages. An assertion never seen failing is an
  assumption.

## The same bug in a different type, found by asking one question

The clock fix was barely committed before the obvious follow-up question paid
off: *where else does a bounds check decide whether untrusted input is
acceptable?*

The route handler parses three floats — two coordinates, `max_walk`,
`max_transfer_walk` — and all three looked like this:

```go
v, err := strconv.ParseFloat(raw, 64)
if err != nil || v < lo || v > hi {
    reject()
}
```

`ParseFloat` accepts the string `"NaN"`. **Every comparison with NaN is
false** — `NaN < lo` is false, `NaN > hi` is false — so the rejection never
fires. The validation was present. It just was not validation.

### Why one of the three was much worse than the others

`?from=NaN,NaN` degraded into a 422 saying the origin was "more than 500 m
from any walkable street". Wrong status, misleading message, no real harm.

`?max_walk=NaN` answered **200 with an empty journey list**. NaN became the
walking budget, every `distance <= maxWalk` comparison was false, and the
search reported `access_candidates: 0`. The caller was told *no journey
found*. The identical query with a sane `max_walk` returns a journey.

That distinction is the lesson worth keeping: **the dangerous failure is the
one that looks like a legitimate answer.** An error is self-announcing; "no
results" is not.

### Infinity was safe by accident

`+Inf` was rejected everywhere — because `+Inf > hi` is true. Nothing was
written to catch it; it fell out of which direction the bound happened to
point. A bound later rewritten as `if !(v >= lo && v <= hi)` would behave
differently, and nobody would have thought to re-check. Safety by luck is
indistinguishable from safety by design until the day it isn't, so both NaN
and Inf now have tests.

### The guard found a site I had not

Having fixed three call sites, I wrote an AST test insisting
`strconv.ParseFloat` appears nowhere in the package except inside the new
`parseFinite` helper. It failed immediately — on a **fourth** site in
`redact.go` that I had not looked at.

`splitPair` pulls a coordinate pair out of a log message so it can be coarsened
to ~1.1 km. Given `NaN,NaN` it would have parsed happily and written
`"NaN,NaN"` into the log formatted to two decimal places, as though it were a
real coarsened position. Harmless in itself, but it is the third time in this
project that a guard written to prevent a regression instead found a present
bug. They are cheap, and they do not only look forward.

### Likely interview questions

- *Why doesn't `v < lo || v > hi` reject NaN?* — IEEE 754 defines every
  ordered comparison involving NaN as false, including `NaN != NaN` being
  true. So a range check expressed as two rejections never fires, while one
  expressed as `!(v >= lo && v <= hi)` would. The first form is more common
  and is the one with the hole.
- *Which of the three was the real bug?* — `max_walk`. A silent 200 with no
  journeys is worse than a wrong error code, because the caller has no signal
  that anything went wrong.
- *Why an AST test rather than grep?* — The helper's own doc comment names
  `strconv.ParseFloat` twice while explaining the bug; a text match trips on
  prose about code. The parser is asked not to return comments.
- *How do you know the guard works?* — Reintroducing a raw `ParseFloat` at a
  call site fails it with a file and line, and independently fails the
  behavioural test `TestParameterErrors/NaN_max_walk`. Two different tests,
  one from the inside and one from the outside.

## When the check written to catch bad data is defeated by the bad data

Having fixed NaN in the query parameters, I asked whether the feed loader had
the same shape. It did, three times. One of them is the most instructive bug
in this project so far.

`walk_edges.txt` holds the street graph's edge lengths. Two things guard it:

```go
if m < 0 { return fmt.Errorf("negative edge length") }
```

and `checkEdgeLengths`, a function that exists for one reason — to verify that
every edge is at least as long as the straight line between its endpoints,
which is the precondition A\*'s heuristic depends on. Its comment says it
"found exactly that in a real export".

**A NaN defeats both.** `NaN < 0` is false, and `NaN < greatCircle` is false.
The purpose-built validator waved through the one value it could not handle.

### What it looked like from outside

```
/health  ->  {"status":"ok", "walk_nodes":4, "walk_edges":6, ...}
/route   ->  {"count":0,"journeys":[],"stats":{"access_candidates":0,...}}
```

The same query had returned a walk-and-ride journey a minute earlier. One
malformed number in one data file removed the engine's ability to route, and
every signal the system offers said it was fine.

That is the shape of failure this project treats as most serious, and it is
worth naming precisely: **not a crash, not an error, but a confident empty
answer from a component reporting itself healthy.**

### Why a validator can be defeated by what it validates

`checkEdgeLengths` is careful code. It reasons about the triangle inequality,
it uses the exact great-circle distance because that is the stricter test, and
it explains why. None of that helps, because its conclusion is drawn from a
comparison, and the input it most needed to reject is the one value for which
every comparison is false.

The general form: **a validator expressed as `reject if (comparison)` has a
blind spot exactly where comparison is undefined.** Checking for the blind
spot cannot be done from inside the comparison; it has to happen earlier, at
the point where text becomes a number.

So the fix is not a better check — it is a check in a different place.
`gtfs.ParseFinite` rejects NaN and the infinities at the parsing boundary,
before anything compares them, and `ParseCoord` layers the range test on top
*in that order*. A test is named
`TestParseCoordRejectsNaNBeforeComparingIt` so that swapping the two fails by
name rather than quietly.

### The coordinates had no check at all

A smaller find alongside it: `stops.txt` and `walk_nodes.txt` latitudes and
longitudes were parsed and used, with no range test. A latitude of 500 loads
happily. It does not crash; it puts a station nowhere, and surfaces weeks
later as "why is nothing ever near this stop". Bounded now, inclusive at the
poles and the antimeridian because those are real places.

### Likely interview questions

- *You already had a validator for edge lengths. Why did it miss this?* —
  Because it is a comparison, and every ordered comparison with NaN is false.
  The input it most needed to reject was invisible to the mechanism it used.
- *Why fix it at parse time instead of improving the check?* — Any number of
  comparisons downstream share the blind spot. There is exactly one place
  where the string becomes a float, so that is the only place a fix is
  complete.
- *Why does `api` keep its own copy of the helper?* — Different jobs. One
  returns 400 to a caller; the other refuses to start. Sharing them would
  force one of those behaviours on the other.
- *How did you know the failure was silent rather than loud?* — I injected a
  NaN into the fixture feed and watched `/health` say `ok` while the query
  returned an empty list. Reading the code suggested it; running it proved it.
