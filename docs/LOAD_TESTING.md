# Load testing

`docs/BENCHMARKS.md` measures one query at a time, in process, with no HTTP.
That is the right way to compare RAPTOR against time-dependent Dijkstra, but
it deliberately removes everything this document is about: many requests at
once, sharing one `Planner`, through the network stack and the JSON encoder.

This file records what the API does under concurrent load, and how that was
measured. Unlike `BENCHMARKS.md`, it is written by hand — `make load` prints
the numbers and writes a JSON summary, but it does not generate this page.

## Running it

```sh
make k6            # download the pinned k6 (data/raw/, gitignored)
make load-smoke    # 40 iterations, 1 VU -- proves the script works
make load          # 200 req/s for 60s -- the measurement run
make load-ramp     # climb the rate until something gives
make profile       # drive it at the knee and capture pprof profiles
```

`make load` builds the engine, starts it, waits for `/health`, runs the
scenario, and shuts it down, so every run measures a known build. Set
`BASE_URL` to test a server that is already running instead.

Overrides: `make load RATE=500 DURATION=30s`, `make load-ramp PEAK=2000`.

## What the workload is

The script reads the station list from `/stops` at startup, so the queries are
built from the feed that is actually loaded rather than from station ids
hard-coded in the test that could silently drift. The mix is:

| share | request | why it is there |
|---|---|---|
| 75% | `/route` between two stations | the common case: the user picked two stations from a list |
| 20% | `/route` between two coordinates | the expensive case: an A* walk search at **both** ends before RAPTOR runs |
| 5% | `/stops` | the front end calls it once on load; a large response and no routing at all, so it measures JSON throughput rather than the search |

Departure times are spread over 05:00–22:00. Always querying 09:00 would keep
the same slice of `stop_times` hot in cache and flatter the result.

Queries are drawn from a seeded PRNG keyed on the k6 iteration number, so
iteration *n* issues the same query in every run regardless of how many VUs
are active. Without that, two runs would draw different queries and a latency
difference could not be told apart from a difference in the workload.

## Why an open model

The steady and ramp scenarios use k6's **arrival-rate** executors, not a fixed
number of VUs.

With a fixed VU count — a *closed* model — each VU waits for its response
before sending the next request. When the server slows down, the test sends
*fewer* requests: the load generator backs off politely and the queue never
builds. That hides exactly the behaviour worth finding. Real users do not back
off, so the offered rate must be held constant no matter how slow the server
gets. That is an *open* model, and it is the only way to watch a queue form.

The consequence is that `dropped_iterations` is the single most important
metric in the output. k6 drops an iteration when it cannot start it on
schedule, which means the offered rate was **not actually delivered** — so
every latency figure in a run with drops is an understatement, and the
threshold on it is `count==0`.

## Results

Measured on a 13th Gen Intel i5-1334U (12 logical cores), Go 1.27.5,
k6 2.4.0, over loopback, feed version 20260417.

**Caveat that matters: the load generator and the server share the same 12
cores.** At the knee k6 was using about 2.2 of them. Every number below is
therefore a *lower bound* on what the engine would do with a generator on a
separate machine.

**And the caveat has teeth.** Re-running the 2,000 req/s point four times on
the same binary and feed, on a day when an editor and a browser were also
using the box, gave 698, 966, 389 and 1,656 dropped iterations and a station
p95 ranging from 124 ms to 349 ms — a 4× spread with nothing changed. Load
average during the runs was 13.8 on 12 cores. The table below was taken on a
quiet machine; near the knee, where the queue is the thing being measured,
these numbers are **not reproducible on a desktop doing anything else**, and
a difference of less than about 2× between two sweeps says nothing. The
low-rate rows (200 req/s), where the server is nowhere near saturated, are
the stable ones and the honest service-time figures.

### Did the bigger walk graph cost anything?

The coverage repair (`docs/DATA_SOURCES.md` §12) grew the walking network
from 71,199 to 71,855 nodes, so the question is whether door-to-door got
slower. At 200 req/s, where the measurement is stable — three runs agreed
within 2% — against the committed post-optimisation row:

| 200 req/s | before | after the repair |
|---|---|---|
| station p95 | 2.2 ms | 2.56 ms |
| door-to-door p95 | 16.7 ms | 20.3 ms |

Door-to-door is 21% slower, which looks like the answer until you look at the
control. **A station query never touches the walk graph** — it is stop id to
stop id, pure RAPTOR — and it moved 16%, almost the same proportion. A cause
that only affects the walking network cannot move the query that does not use
it, so the common factor is the machine, not the graph.

That is as far as this box can take the question. Separating a 1% graph
growth from ambient noise needs a quiet machine, and the right instrument is
`make bench`, which measures in-process and showed A* settling 5,668 nodes
against 4,768 on a *different* random pair sample — not a comparison either.

Constant-rate runs, 20–30s each. These are the **baseline**, before the
heuristic change described further down; the after figures are in
[What it bought](#what-it-bought).

| offered req/s | dropped | station p95 | door-to-door p95 | 5xx |
|---|---|---|---|---|
| 200 | 0 | 2.8 ms | 25.6 ms | 0 |
| 500 | 0 | 2.5 ms | 25.4 ms | 0 |
| 1000 | 0 | 18.5 ms | 60.4 ms | 0 |
| 1100 | 0 | 33.6 ms | 71.4 ms | 0 |
| 1200 | 0 | 48.9 ms | 144.6 ms | 0 |
| 1300 | 16 | 74.4 ms | 184.9 ms | 0 |
| 1500 | 630 | 515.6 ms | 855.4 ms | 0 |
| 2000 | 6698 | 682.6 ms | 1.85 s | 0 |

After both optimisations below, the same sweep:

| offered req/s | dropped | station p95 | door-to-door p95 | 5xx |
|---|---|---|---|---|
| 200 | 0 | 2.2 ms | 16.7 ms | 0 |
| 1500 | 0 | 2.0 ms | 15.3 ms | 0 |
| 2000 | 0 | 2.0 ms | 11.1 ms | 0 |
| 2500 | 534 | 42.6 ms | 74.3 ms | 0 |

**The knee moved from roughly 1,200 req/s to roughly 2,300** across the three
rounds below. Note that k6 is now a comparable consumer of the shared box, so
part of what remains is the measurement rather than the engine.

A ramp to 4000 req/s produced 109,860 dropped iterations, a door-to-door p95
of 9.09 s, and the first real failures: 17% of door-to-door requests, which is
the server's own 5 s `http.TimeoutHandler` cutting them off.

### What this says

**Capacity is about 1,200 req/s for this mix** (≈2,300 after the three
changes described below). Up to there, latency grows
gently and nothing is dropped. Past it, the queue grows faster than it drains
and latency goes superlinear — the classic shape.

**Degradation is latency, not errors.** There is not a single 5xx anywhere
below 2000 req/s. Even at 2000, with a 6,698-iteration backlog, every request
that got served got a correct answer. The server queues rather than failing,
and the `TimeoutHandler` only begins shedding at roughly 3× capacity. For a
read-only API that is the behaviour you want.

**The searcher pools held.** This was the open question Phase 6 could not
answer: the `Planner` is shared by every request and its scratch space comes
from `sync.Pool`s. No corruption, no errors, and no sign of pool starvation —
when demand exceeded supply the pool simply allocated, which is what it is
designed to do.

**Door-to-door costs roughly 10× a station query**, which matches the ratio
Phase 6 measured in process. Several A* searches over the walking network
dominate; RAPTOR itself is the cheap part. (The graph was 61,729 nodes when
these runs were made and is 71,855 today, after Metro and the coverage repair
in `docs/DATA_SOURCES.md` §12. The figures below are left at the size they
were actually measured on rather than restated at a size nobody measured.)

### Where the ceiling comes from

An earlier version of this page said the ceiling was "not CPU" because the
server used only ~3.6 of 12 cores at the knee. **That was wrong**, and the
profile below says why. The error is recorded rather than quietly edited out,
because the mistake is the instructive part: `%CPU` counts *time scheduled on
a core*, which on this chip is not the same as work done.

This is a **13th Gen i5-1334U**: 10 cores / 12 threads, but only **2
performance cores** (4.6 GHz, hyperthreaded) and **8 efficiency cores**
(3.4 GHz), in a 15 W mobile package. Those twelve "cores" are not twelve
cores' worth of throughput.

Measured directly — the engine's hottest operation (haversine) at increasing
parallelism, run in descending order with a 20 s cooldown between levels so
heat does not leak from one measurement into the next:

| workers | Mops/s | speedup vs 1 |
|---|---|---|
| 1 | 18.9 | 1.00x |
| 2 | 37.3 | 1.97x |
| 4 | 47.7 | 2.52x |
| 6 | 62.2 | 3.29x |
| 8 | 73.8 | 3.90x |
| 10 | 84.0 | 4.44x |
| 12 | 88.8 | **4.70x** |

**The machine's real parallel ceiling is about 4.7x a single core, not 12x.**
So a server using "3.4 cores" of CPU time alongside a generator using "2.2"
was not leaving the box half idle — between them they were close to saturating
what this chip can actually deliver.

> A warning about that table. Run *ascending* with no cooldown, it instead
> shows throughput peaking at 8 workers and collapsing to 1.5x at 12 — which
> would have supported a confident and completely wrong conclusion about
> scheduler collapse. The chip was simply hot by the time the later levels
> ran. Same lesson as the A\* retraction in `docs/BENCHMARKS.md`: a benchmark
> is an experiment, and experiments have artifacts.

The load generator is still not the limiter, which was checked rather than
assumed: splitting the same 1500 req/s across two independent k6 processes
produced 620 dropped iterations against 630 for a single process — the same
wall. (Tail latency did improve when split, so the latency figures *above* the
knee are pessimistic; the capacity figure is not.)

## Profiling

`make profile` drives the API at 1200 req/s and captures CPU, heap and
goroutine profiles from `net/http/pprof`:

```sh
make profile                  # RATE=1200 by default
go tool pprof -top -cum data/reports/cpu.pprof
go tool pprof -http=:8081 data/reports/cpu.pprof
```

pprof is **opt-in** (`-pprof 127.0.0.1:6060`) and served on its own listener,
not as a route on the API router. Two reasons, both of which bite in practice:

1. The API wraps every handler in `http.TimeoutHandler` with a 5 s limit. A
   CPU profile runs for 30 s by design, so mounted there it would be cut off
   every time — and it would look like a broken profiler, not a timeout.
2. `/debug/pprof/cmdline` leaks the command line and `/debug/pprof/profile` is
   a free CPU-burn endpoint. On its own loopback port, no CORS change or route
   typo can expose it by accident.

Block and mutex profiling sit behind a second flag (`-pprof-contention`),
because they record every blocking event and so change the throughput being
measured. Capacity numbers and contention data have to come from separate runs.

### What the profile says

30 s at 1200 req/s, 100.65 s of samples (335% CPU). Two runs agreed within 1%.

| | share of server CPU |
|---|---|
| `plan.Planner.Plan` | 86.4% |
| &nbsp;&nbsp;`walk.Searcher.search` (A\*) | **61.2%** |
| &nbsp;&nbsp;&nbsp;&nbsp;`spatial.HaversineM` | **30.2%** |
| &nbsp;&nbsp;&nbsp;&nbsp;`walk.nodeHeap.pop` | 12.6% |
| &nbsp;&nbsp;`raptor.Searcher.Search` | 17.6% |
| `encoding/json` | 1.8% |
| `runtime.mallocgc` | 1.1% |

**The dominant cost is the A\* heuristic.** `Graph.StraightLineM` is 28.3% of
all server CPU and 92% of that is `HaversineM`. Counting the trig directly,
`math.Sin` 11.2% + `math.Asin` 10.2% + `math.Cos` ~5.8% means roughly **27% of
everything this server does is transcendental functions in the heuristic**.

That is the Phase 6 finding from the other direction. The benchmark said A\*
settles 3.4x fewer nodes but loses at p95 because "the haversine heuristic
costs four trig calls per node where Dijkstra costs an addition." Under
concurrent load, that cost is 27% of the machine.

**All three of my earlier suspects were wrong**, and it is worth recording by
how much:

| suspect | actual |
|---|---|
| `http.TimeoutHandler` goroutine + buffer | 6.7% of allocated *bytes*, negligible CPU |
| GC pressure from JSON encoding | `mallocgc` 1.1%, `encoding/json` 1.8% |
| loopback TCP | `net/http.(*conn).serve` 6.8% cumulative, which includes all of the above |

The searcher pools are confirmed healthy: `walk.NewSearcher` does not appear
in the top 60 allocation sites by object count, so across ~53,000 requests the
pool served nearly all of them. The few allocations that do happen are
consistent with `sync.Pool` being cleared at each GC, which is by design.

### What it led to: a cheaper heuristic

The profile pointed at one line, so that is what changed. `Graph.StraightLineM`
(haversine) was replaced as the A\* heuristic by `Graph.ChordM`.

Every node's position is projected once at load into Earth-centred Cartesian
coordinates. The heuristic is then the **chord** — the straight line *through*
the sphere — which costs three subtractions, three multiplications and a
square root, with no trigonometry at all. The trig happens once per node at
startup instead of once per node per search.

**Why a chord and not an equirectangular approximation.** The obvious cheap
substitute can *over*estimate, and an over-estimating heuristic silently
breaks A\*'s optimality — it would still return a path and still claim
success. A chord is never longer than the arc it subtends, so it cannot
over-estimate, by construction rather than by a tuning constant:

```
ChordM(u,v) <= StraightLineM(u,v) <= EdgeMetres(u,v)
```

and because a chord is a plain Euclidean distance it obeys the triangle
inequality exactly, giving `h(u) <= w(u,v) + h(v)` — consistency, which is
stronger than the admissibility A\* needs.

**One real subtlety, caught by a test.** That inequality holds in exact
arithmetic, not quite in float64. The Cartesian coordinates are around
6.4e6 m, where an ulp is ~1.2e-9 m, and the chord subtracts two such numbers
to get a difference of metres; haversine works from angle differences and
never forms the large intermediate, so it is better conditioned. For two nodes
60 m apart the computed chord came out a few nanometres *above* the computed
arc — and a heuristic that over-estimates by nanometres is still not provably
admissible. The fix is a deliberate margin: the heuristic's sphere is shrunk
by one part in a million, which folds into the precomputed coordinates and so
costs nothing at query time. That margin is ~1 mm per km, a hundred thousand
times the rounding error it absorbs and a hundred times smaller than the
+-0.06 m the graph already loses by storing edge lengths as float32.

`TestChordNeverExceedsGreatCircle` asserts the invariant over 200,000 random
pairs on the real graph and is what found the floating-point case.

### What it bought

**Microbenchmark** (`make bench-walk`, A\* only, from an equally cool machine):

| | before | after |
|---|---|---|
| median | 2.248 ms | **1.485 ms** (1.51x) |
| nodes settled | 11,040 | 11,034 |

Node counts are unchanged, which is the point: the heuristic is exactly as
strong, so the entire gain is cheaper arithmetic rather than a different
search. `lokal_walk_nodes_settled` in the load test says the same thing, which
is why that metric is recorded.

**A\* vs Dijkstra** (`make bench`, ratios within a single run, so machine state
cancels):

| | before | after |
|---|---|---|
| median | 1.59x | **2.42x** |
| p95 | **0.79x** (A\* slower) | **1.03x** (A\* faster) |
| nodes settled | 2.22x fewer | 2.22x fewer |

This retires the Phase 6 retraction. A\* used to lose at p95 because "the
haversine heuristic costs four trig calls per node where Dijkstra costs an
addition" — that was true, and it is now fixed rather than merely explained.
`docs/BENCHMARKS.md` is regenerated from the data and its verdict line changed
on its own.

**Under load** (same `make profile` method both times, 1200 req/s):

| | before | after |
|---|---|---|
| heuristic share of server CPU | 28.3% | **5.2%** |
| `walk.Searcher.search` share | 61.2% | 50.4% |
| dropped iterations | 859 | **0** |
| door-to-door p99 | 496 ms | **108 ms** |
| station p99 | 148 ms | **47 ms** |

**End to end, unprofiled:**

| offered req/s | metric | before | after |
|---|---|---|---|
| 200 | door p95 | 25.6 ms | **18.1 ms** |
| 1200 | door p95 | 144.6 ms | **18.4 ms** |
| 1200 | station p95 | 48.9 ms | **2.9 ms** |
| 1500 | dropped | 630 | **244** |

### Reading those numbers honestly

Three caveats, because the headline figures flatter the change.

**The microbenchmark overstates it.** `BenchmarkAStar` picks node pairs at
least 500 m apart across the whole graph and settles ~11,000 nodes per search.
Real door-to-door walks settle a p95 of ~1,400. On shorter searches the
per-node heuristic is a smaller slice of each query — fixed costs like snapping
the coordinate to a node matter more — so 1.51x is the ceiling, not the typical
case. The honest service-time figure is the 200 req/s row, far from
saturation: **about 30% faster**, not 51%.

**The 8x at 1200 req/s is a queueing effect, not an 8x speedup.** Near
saturation, latency goes as roughly 1/(capacity - load), so a ~30% cut in
service time collapses the queue and the percentile falls much further than
the service time did. Both numbers are real; they measure different things.

**Total server CPU barely moved** — 335% to 326% at the same offered rate.
That is consistent with the above: the heuristic got ~5x cheaper, but at
production search lengths it was a smaller share of each request than the
microbenchmark implies, and the faster run also served slightly more requests
because it dropped none.

### Second round: the snapping index

With the heuristic fixed, the profile's next line was `spatial.Grid.Nearest`
at 9.3% of server CPU — and **all** of the haversine that remained. That is
coordinate snapping, not searching: turning a lat/lon into the nearest
walkable node, which every door-to-door request does at both ends.

It had four separate costs, only one of which was obvious:

1. **A haversine per candidate examined.** With 500 m cells over a 62k-node
   graph, a query scans roughly 600 points across three rings. Six hundred
   sines to return one node.
2. **`sort.Slice` after every ring.** It sorted the whole accumulated list,
   then truncated to k — re-sorting work already done, once per ring, through
   a reflection-based swapper that allocates.
3. **A slice allocated per ring**, because `ringCells` built and returned the
   cell list before anything was scanned.
4. **The result slice**, even for `NearestOne`, which needs exactly one.

The fixes, in the same order:

**Rank by squared chord.** The same trick as the heuristic: project every
indexed point once at build time, then compare squared chords during the scan.
No trigonometry and no square root. The chord grows monotonically with the
arc, so the *selection* is identical — and exact haversine is still computed,
but only for the handful of points actually returned, so the distance a user
is shown is unchanged. The `maxDistM` test runs against that exact value; the
chord pre-filter carries a tiny slack so it can only ever admit extra
candidates, never discard a real one.

**Insertion instead of sorting.** k is 1 to 8, so keeping a sorted array of
the k best costs O(k) per candidate and allocates nothing. Ties still break on
index, so equidistant points come back in the same order as before.

**Walk the ring cells directly** rather than collecting them into a slice.

**Let the caller own the buffer.** `NearestOne` keeps a one-element array on
the stack and passes it in. Two details were needed to make that actually
work: `search` fills a caller-owned struct through a pointer instead of
returning one by value, and the top-k buffer is pre-sized rather than grown
with `append`. Either on its own left the array on the heap — `append` can
replace the backing array, which escape analysis treats as the array leaking.
`go build -gcflags=-m` is what settled it, after a guess that was wrong.

### What the second round bought

`BenchmarkGraphNearest` on the real 61,729-node graph, cool start, same
protocol before and after:

| | before | after |
|---|---|---|
| per snap | 29,585 ns | **1,535 ns** (19.3x) |
| bytes | 4,275 B | **0 B** |
| allocations | 12 | **0** |

Share of server CPU under load, from `make profile`:

| | before | after |
|---|---|---|
| grid snapping | 9.34% | **1.65%** |

And the capacity curve, which is the figure that survives this machine's
thermal behaviour best, because dropped iterations are a threshold rather
than a timing:

| offered req/s | original | after chord heuristic | after grid rewrite |
|---|---|---|---|
| 1200 | 0 dropped | 0 dropped | 0 dropped |
| 1500 | 630 dropped, door p95 855 ms | 244 dropped, 160 ms | **0 dropped, 15.9 ms** |
| 2000 | 6,698 dropped | — | **262 dropped** |
| 2500 | — | — | 1,854 dropped |

**The knee moved from about 1,200 req/s to about 1,900** — roughly 1.6x — and
at 1500 req/s the door-to-door p95 is now 15.9 ms against 855 ms originally.

### One number deliberately not quoted

Total server CPU in the profile fell from 326% to 168% at the same offered
rate, which would read as halving the cost of a request. **That is not a claim
this project makes**, because CPU-seconds are not comparable across runs on
this chip: when it throttles, the same work occupies a core for longer and the
profile records more CPU-seconds for it. The earlier profiles ran after long
load sweeps, this one after a cooldown.

Removing a 9.3% function cannot halve total CPU, and GC was not the hidden
explanation either — `runtime.mallocgc` was 1.1% before and 1.4% after, so the
~36 allocations per request that disappeared were never a meaningful CPU cost.
The figures above — a cool-start microbenchmark, a profile share, and a
drop-count threshold — are the ones that mean something.

### Third round: the priority queue

With snapping fixed, `walk.nodeHeap.pop` was the largest single line in the
profile at 21% of server CPU. A `node` is 16 bytes, so a 4-ary heap's four
children occupy exactly one 64-byte cache line, and the tree is half as deep.

Two things changed, and because they could easily be confused for each other
the arity was made a **constant** so each could be measured on its own:

1. **The hole method.** Both sift loops used to swap — two writes per level,
   re-reading what was just written. Now the value being moved is held and
   each level writes one element, with a single final write at the end.
2. **Arity 2 to 4.**

### What the third round bought

Medians of five runs, each from a cooled machine, real 61,729-node graph:

| | A\* | Dijkstra |
|---|---|---|
| original (swap, binary) | 1.342 ms | 1.233 ms |
| hole method, still binary | 1.214 ms | 1.114 ms |
| hole method, 4-ary | **1.188 ms** | **1.078 ms** |
| net | **-11.5%** | **-12.6%** |

**The arity change was the smaller half of it.** The hole method alone
accounts for about 10 points; going from two children to four adds 2 to 3
more. The prediction that cache lines would dominate was only mildly right —
most of the gain came from the write pattern, which was bundled in alongside
it. Worth recording, because the arity is the interesting-sounding change and
the memcpy-shaped one is what actually paid.

Since the arity is a constant, 8 was measured too rather than assumed away:

| arity | Dijkstra median |
|---|---|
| 2 | 1.114 ms |
| 4 | **1.078 ms** |
| 8 | 1.124 ms |

Eight children span two cache lines and cost seven comparisons per level, and
it lands back at roughly binary performance. Four is a real optimum here, not
a folk number.

Capacity, measured the same way as the earlier rounds:

| offered req/s | after grid rewrite | after heap |
|---|---|---|
| 1500 | 0 dropped | 0 dropped |
| 2000 | 262 dropped, door p95 197 ms | **0 dropped, 11.1 ms** |
| 2500 | 1,854 dropped | **534 dropped** |

**The knee moved from roughly 1,900 req/s to roughly 2,300.** `make bench`
also shows A\* pulling further ahead of Dijkstra, median ratio 2.42x to 2.62x
and p95 1.03x to 1.15x, since both share this heap but A\* pops fewer nodes.

### Fourth round: a bucket queue that didn't work

`pop` was still the largest line at 19.8% after the 4-ary rewrite, and the
textbook answer to "the priority queue dominates and the weights are integers"
is Dial's algorithm: one bucket per distance value, O(1) insert and
extract-min, no comparison tree at all.

It was built, measured, and **is not used**. The measurement is the deliverable.

#### Sizing it first

Edge lengths are exported to two decimals, so integer centimetres are lossless
against the source rather than a further approximation — the agreement test
puts the residual at 0.1 mm. The largest edge is 3,358.62 m, so the circular
bucket array needs 335,863 entries, about 2.7 MB of bucket state per searcher.

The number that decided it came first, before any code:

| bucket width | probes per search | pops per search | ratio |
|---|---|---|---|
| 1 cm (lossless) | 1,421,201 | 11,670 | **122x** |
| 10 cm | 142,120 | 11,670 | 12.2x |
| 1 m | 14,212 | 11,670 | 1.2x |

Dial's costs O(m + D/w): it pays for every bucket it **scans**, empty or not,
where D is the distance range covered and w the bucket width. That is a fine
trade when many nodes are packed into a small range of integer weights — the
case it was designed for. This graph is the opposite: centimetre-precise
weights over a search spanning kilometres, so at lossless width it scans 122
buckets for every useful pop.

Production is worse, not better. Street walks are capped at 2.5 km and settle
a p95 of ~1,400 nodes, so the ratio there is nearer 178x: shorter searches
cover a similar centimetre range while settling far fewer nodes.

#### Measured anyway

The project's rule — don't claim an algorithm is faster without benchmarking
it on the same data and queries — cuts both ways, so it was built. Same loop,
same pairs, same seed, only the queue differs:

| | time | nodes settled | allocations |
|---|---|---|---|
| 4-ary heap | **1.08 ms** | 12,864 | 0 |
| Dial bucket queue | 4.84 ms | 12,923 | 0 |

**4.4x slower**, with the same nodes settled — the same work through a much
more expensive queue. The arithmetic lands where the sizing table predicted:
~1.42 M probes at roughly 2.6 ns each is ~3.7 ms of pure scanning on top of
~1.1 ms of actual search.

#### Why widening the buckets is not available

The obvious rescue is wider buckets, and the table shows 1 m would fix the
ratio. It is not an option here. Nodes inside one bucket pop in arbitrary
order, so a width of w lets a node be finalised up to w above its true
distance. This project asserts that A\* and Dijkstra agree **exactly**, the
oracle checks it on 1,000 queries, and the resulting distances are shown to
users and must stay consistent with the footpaths the Python pipeline bakes
into `transfers.txt`. Trading exactness for queue speed would unpick all of
that to save a fraction of 20% of CPU.

#### The bug worth remembering

The first version used an intrusive chain with one `next` slot per node, and
lazy deletion — push a node again when it is relaxed to a shorter distance,
skip the stale copy on pop. That is standard for a binary heap and **wrong
here**: with one slot per node rather than per entry, a node sitting in two
buckets corrupts both chains. It showed up as a reachable target reported
unreachable, caught by the agreement test on the first run.

The fix is a real decrease-key: doubly-linked buckets, so a node can be
unlinked from its old bucket in O(1) and moved. Lazy deletion and intrusive
storage are not compatible — one needs an entry per insertion, the other
allows only one per node.

#### What would fit

A **radix heap** is the member of this family suited to a large weight range:
exponentially widening buckets, about log2(335,863) ≈ 19 of them, redistributed
as the minimum advances. It keeps exactness and never scans a long run of
empty buckets. It is also considerably more intricate than a 4-ary heap, and
it is not measured here, so nothing is claimed about it.

The code stays in `bucketqueue.go`, off the request path, with its benchmark.
It costs production nothing — the centimetre quantisation is built by
`newBucketQueue`, not by `Load`.

### Still outstanding

`pop` remains the largest single line at 19.8% of server CPU. Four rounds in,
the honest summary is that the walk search is near the limit of what a better
priority queue can give: the cost is settling eleven to thirteen thousand
nodes scattered across a 62k-node graph and missing cache on most of them.

Getting materially past it means popping fewer nodes, not popping them
faster — bidirectional search, or contraction hierarchies. Those are design
changes, and neither is measured here.


## Thresholds

The script fails the run (exit 99) if any of these are breached, so it works
as a CI gate rather than something a human reads:

| threshold | value | why |
|---|---|---|
| `dropped_iterations` | `count==0` | the offered rate was actually delivered |
| `http_req_failed{kind:*}` | `rate==0` | no 5xx |
| `http_req_duration{kind:station}` | `p(95)<30ms` | measured 2.8 ms, ~10× headroom |
| `http_req_duration{kind:door}` | `p(95)<150ms` | measured 25.6 ms, ~6× headroom |
| `http_req_duration{kind:stops}` | `p(95)<30ms` | measured 1.3 ms |
| `checks` | `rate==1.00` | every response parsed and was well-formed |
| `lokal_empty_results` | `rate<0.35` | see below |

Latency limits are split **per request kind**, not aggregated. A single p95
over a mixed workload moves whenever the mix changes, so it would measure the
test rather than the server.

They are loose on purpose. This runs on a developer laptop next to a browser;
a limit set near the measurement would fail for reasons unrelated to the code.
They are tight enough to catch losing an order of magnitude.

`lokal_empty_results` guards against a subtler failure: a server that answered
every request with "no journey found" would look *fast*. The threshold asserts
that the run was actually routing. It sits around 7–8%, which is genuine —
late-evening departures on some station pairs have no remaining service.

### Expected non-200s

A door-to-door query can legitimately return **422 `outside_coverage`**: Diva
Jn and Mumbra have no OSM pedestrian network near them (see
`docs/DATA_SOURCES.md`), so a point jittered around them has no way in or out.
That is a known data gap, not a server fault.

k6 counts every 4xx as a failed request by default, which would have buried a
real 5xx under a steady background of expected 422s. The script calls
`http.setResponseCallback(http.expectedStatuses(200, 422))` so `http_req_failed`
keeps meaning "the server broke", and records the 422 rate separately as
`lokal_outside_coverage` — if that ever climbs, the walk graph lost coverage.

## Custom metrics

Latency alone cannot tell you whether two runs are comparable. These record
what the server actually *did*, so a latency change can be attributed:

| metric | what it catches |
|---|---|
| `lokal_journeys_returned` | the answers are real, not empty |
| `lokal_empty_results` | the server is routing, not giving up |
| `lokal_outside_coverage` | walk-graph coverage regressions |
| `lokal_raptor_rounds` | the search is doing its usual number of rounds |
| `lokal_walk_nodes_settled` | the real work driver behind door-to-door cost |

The last one is the most useful: it sits at 0 for station queries and p95
≈1,300 nodes (max ~21,500) for door-to-door, which is a direct confirmation
that the two request kinds are doing the work we think they are.

## What this test does not cover

- **One machine, loopback.** No real network latency, no TLS, no proxy.
- **No sustained soak.** The longest run here is 100 s. A memory leak or
  unbounded pool growth would need hours to show.
- **Read-only.** The API has no writes, so there is no contention to test
  beyond the shared `Planner`.
- **Warm cache throughout.** The server is warmed before measurement, so this
  says nothing about cold-start behaviour after a deploy.
