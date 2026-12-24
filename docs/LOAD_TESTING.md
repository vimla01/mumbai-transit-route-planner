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

Constant-rate runs, 20–30s each:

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

A ramp to 4000 req/s produced 109,860 dropped iterations, a door-to-door p95
of 9.09 s, and the first real failures: 17% of door-to-door requests, which is
the server's own 5 s `http.TimeoutHandler` cutting them off.

### What this says

**Capacity is about 1,200 req/s for this mix.** Up to there, latency grows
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
Phase 6 measured in process. Two A* searches over a 61,729-node walk graph
dominate; RAPTOR itself is the cheap part.

### The open question

At the knee the server was using ~3.6 cores and k6 ~2.2, leaving about **6 of
12 cores idle**. So the ceiling is *not* raw CPU, and this test does not say
what it is.

It is not the load generator either. Splitting the same 1500 req/s across two
independent k6 processes produced 620 dropped iterations against 630 for a
single process — the same wall, so the limit belongs to the server. (Tail
latency did improve when split, so the latency figures *above* the knee are
pessimistic; the capacity figure is not.)

Finding the actual cause needs a profile, not another load test:
`net/http/pprof` on the server during a 1200 req/s run. Plausible suspects, in
no particular order, are the per-request goroutine and response buffer that
`http.TimeoutHandler` allocates, GC pressure from JSON encoding, and loopback
TCP. **This is the next thing to do, and it is unmeasured today.**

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
