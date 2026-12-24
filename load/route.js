// Load test for the Lokal routing API.
//
// Phase 6 measured ONE query at a time, in-process, with no HTTP and no
// concurrency. That says nothing about the thing most likely to bite in
// production: the Planner is shared by every request, and its scratch space
// (RAPTOR labels, the walk-search heap) comes from sync.Pools. Under
// concurrency those pools are the contended resource. This test exists to
// measure what happens there.
//
// WHY AN OPEN MODEL. The steady and ramp scenarios use arrival-rate
// executors, not a fixed number of VUs. With fixed VUs (a "closed" model)
// each VU waits for its response before sending the next request, so when the
// server slows down the test sends FEWER requests -- the load generator
// politely backs off and the queue never builds. Real users do not back off,
// so a closed model systematically hides the overload behaviour we are trying
// to find. An arrival-rate executor holds the offered load constant no matter
// how slow the server gets, which is the only way to see a queue form.
//
// Run it with `make load-smoke` / `make load` / `make load-ramp`.

import http from 'k6/http';
import exec from 'k6/execution';
import { check } from 'k6';
import { Trend, Rate } from 'k6/metrics';

const BASE = __ENV.BASE_URL || 'http://127.0.0.1:8080';
const SCENARIO = __ENV.SCENARIO || 'smoke';
const RATE = Number(__ENV.RATE || 200);
const DURATION = __ENV.DURATION || '60s';
const PEAK = Number(__ENV.PEAK || 600);

// k6 counts every 4xx as a failed request by default. A 422 here is a correct,
// deliberate answer ("that point is outside the walk network"), so leaving the
// default in place would bury a real 5xx under a steady background of expected
// 422s and make the failure-rate threshold useless. Telling k6 which statuses
// are expected keeps http_req_failed meaning "the server broke".
http.setResponseCallback(http.expectedStatuses(200, 422));

// ---------------------------------------------------------------- metrics
//
// Latency alone cannot tell you whether a run is comparable to the last one:
// if the query mix drifts, or the server starts returning empty results, the
// numbers move for reasons that have nothing to do with speed. These record
// what the server actually DID, so a latency change can be attributed.

const journeysReturned = new Trend('lokal_journeys_returned');
const raptorRounds = new Trend('lokal_raptor_rounds');
const walkNodesSettled = new Trend('lokal_walk_nodes_settled');
const emptyResults = new Rate('lokal_empty_results');
const outsideCoverage = new Rate('lokal_outside_coverage');

// ---------------------------------------------------------------- scenarios

// preAllocatedVUs follows Little's Law: a VU is busy for one request's
// duration, so concurrency = arrival rate x latency. At 50 req/s and ~10 ms
// that is 0.5 VUs; these bounds leave room for an order of magnitude more
// before k6 has to allocate mid-test (which would show up as a latency spike
// caused by the load generator rather than the server).
const steadyVUs = Math.max(10, Math.ceil(RATE / 5));

const allScenarios = {
  // Proves the script and the server agree before spending minutes on a real
  // run. One VU, a fixed number of iterations, no timing claims.
  smoke: {
    executor: 'shared-iterations',
    vus: 1,
    iterations: 40,
    maxDuration: '60s',
  },
  // Constant offered load. This is the measurement run.
  steady: {
    executor: 'constant-arrival-rate',
    rate: RATE,
    timeUnit: '1s',
    duration: DURATION,
    preAllocatedVUs: steadyVUs,
    maxVUs: Math.max(100, RATE * 4),
    gracefulStop: '10s',
  },
  // Climbs until something gives, to find the knee rather than assume it.
  ramp: {
    executor: 'ramping-arrival-rate',
    startRate: 20,
    timeUnit: '1s',
    preAllocatedVUs: 50,
    maxVUs: Math.max(200, PEAK * 2),
    stages: [
      { target: Math.round(PEAK * 0.25), duration: '20s' },
      { target: Math.round(PEAK * 0.5), duration: '20s' },
      { target: Math.round(PEAK * 0.75), duration: '20s' },
      { target: PEAK, duration: '20s' },
      { target: PEAK, duration: '20s' },
    ],
    gracefulStop: '10s',
  },
};

if (!allScenarios[SCENARIO]) {
  throw new Error(`unknown SCENARIO ${SCENARIO}; use smoke, steady or ramp`);
}

// Thresholds are the pass/fail contract, which is what makes this runnable in
// CI rather than a thing someone eyeballs. They are split by request kind on
// purpose: a station-to-station query and a door-to-door query do different
// amounts of work, so a single aggregate p95 over a mixed workload would move
// whenever the MIX changed and mean nothing.
//
// The limits come from a measured baseline at the default 200 req/s on a 12
// core laptop -- station p95 2.8 ms, door p95 25.6 ms, /stops p95 1.3 ms (see
// docs/LOAD_TESTING.md) -- with roughly 5x headroom. They are deliberately not
// tight: this runs on a developer machine alongside a browser, so a limit set
// near the measurement would fail for reasons that have nothing to do with the
// code. They are tight enough that losing an order of magnitude trips them.
const thresholds = {
  'checks': ['rate==1.00'],
  'http_req_failed{kind:station}': ['rate==0'],
  'http_req_failed{kind:stops}': ['rate==0'],
  'http_req_failed{kind:door}': ['rate==0'],
  'http_req_duration{kind:station}': [`p(95)<${__ENV.P95_STATION || 30}`],
  'http_req_duration{kind:door}': [`p(95)<${__ENV.P95_DOOR || 150}`],
  'http_req_duration{kind:stops}': [`p(95)<${__ENV.P95_STOPS || 30}`],
  // An empty answer is a legitimate 200, but if most answers were empty the
  // latency figures would be measuring the server giving up, not routing.
  'lokal_empty_results': ['rate<0.35'],
};

// dropped_iterations only exists under an arrival-rate executor, and a
// threshold on a metric that was never registered is a startup error.
if (SCENARIO !== 'smoke') {
  // THE threshold that matters: k6 drops an iteration when it cannot start it
  // on schedule, which means the offered rate was not actually delivered. Any
  // drop makes every latency number below it an understatement.
  thresholds['dropped_iterations'] = ['count==0'];
}

export const options = {
  scenarios: { [SCENARIO]: allScenarios[SCENARIO] },
  thresholds,
  // The summary is exported to JSON by the runner script; these are the
  // percentiles worth keeping. p99 is included because a pool that
  // occasionally misses is a tail problem, not a median problem.
  summaryTrendStats: ['avg', 'min', 'med', 'p(95)', 'p(99)', 'max'],
};

// ---------------------------------------------------------------- setup

// setup() runs once. It pulls the real station list off the server so the
// query mix is built from the feed that is actually loaded, rather than from
// station ids hard-coded here that could drift out of date silently.
export function setup() {
  const health = http.get(`${BASE}/health`);
  if (health.status !== 200) {
    throw new Error(`${BASE}/health returned ${health.status}; is the server up?`);
  }
  const h = health.json();
  console.log(
    `feed ${h.feed_version}: ${h.stops} stops, ${h.trips} trips, ` +
    `${h.walk_nodes} walk nodes, walk access to ${h.stops_with_walk_access}/${h.stops} (${h.status})`
  );

  const res = http.get(`${BASE}/stops`);
  if (res.status !== 200) {
    throw new Error(`${BASE}/stops returned ${res.status}`);
  }
  const stops = res.json('stops');
  if (!stops || stops.length < 2) {
    throw new Error('need at least two stops to build queries');
  }
  return { stops };
}

// ---------------------------------------------------------------- helpers

// A seeded PRNG, so a given iteration always issues the same query no matter
// which VU picks it up or how many VUs there are. Math.random() cannot be
// seeded, which would make two runs incomparable: a latency difference might
// just be a different draw of queries. mulberry32 is small enough to read.
function mulberry32(seed) {
  let a = seed;
  return function () {
    a = (a + 0x6d2b79f5) | 0;
    let t = Math.imul(a ^ (a >>> 15), 1 | a);
    t = (t + Math.imul(t ^ (t >>> 7), 61 | t)) ^ t;
    return ((t ^ (t >>> 14)) >>> 0) / 4294967296;
  };
}

// Mumbai sits near 19 degrees N. One degree of latitude is ~111,320 m
// everywhere; one degree of longitude shrinks by cos(latitude), which here is
// about 0.945. Ignoring that would stretch the jitter east-west by ~6%.
const METRES_PER_DEG_LAT = 111320;

function jitter(rng, stop, maxMetres) {
  const dNorth = (rng() * 2 - 1) * maxMetres;
  const dEast = (rng() * 2 - 1) * maxMetres;
  const lat = stop.lat + dNorth / METRES_PER_DEG_LAT;
  const lon =
    stop.lon + dEast / (METRES_PER_DEG_LAT * Math.cos((stop.lat * Math.PI) / 180));
  return `${lat.toFixed(5)},${lon.toFixed(5)}`;
}

// Two DIFFERENT stations. A query whose origin equals its destination is
// answered trivially and would quietly make the test easier.
function pickPair(rng, stops) {
  const a = Math.floor(rng() * stops.length);
  let b = Math.floor(rng() * stops.length);
  if (b === a) b = (a + 1) % stops.length;
  return [stops[a], stops[b]];
}

// Spread departures across the service day. Always querying 09:00 would keep
// the same slice of stop_times hot in cache and flatter the result.
function pickDeparture(rng) {
  const hour = 5 + Math.floor(rng() * 18); // 05:00 .. 22:00
  const minute = Math.floor(rng() * 60);
  return `${String(hour).padStart(2, '0')}:${String(minute).padStart(2, '0')}`;
}

// ---------------------------------------------------------------- the test

export default function (data) {
  const rng = mulberry32(exec.scenario.iterationInTest + 1);
  const stops = data.stops;
  const roll = rng();

  if (roll < 0.05) {
    // The front end calls /stops once on load. It is a big response and no
    // routing at all, so it checks JSON encoding throughput rather than the
    // search -- a different bottleneck worth keeping an eye on.
    const res = http.get(`${BASE}/stops`, { tags: { kind: 'stops' } });
    check(res, { 'stops: 200': (r) => r.status === 200 }, { kind: 'stops' });
    return;
  }

  const [from, to] = pickPair(rng, stops);
  const depart = pickDeparture(rng);
  const doorToDoor = roll >= 0.75; // 20% of all traffic

  let url;
  let kind;
  if (doorToDoor) {
    // The expensive path: an A* walk search at BOTH ends before RAPTOR runs.
    kind = 'door';
    url = `${BASE}/route?from=${jitter(rng, from, 800)}&to=${jitter(rng, to, 800)}&depart=${depart}`;
  } else {
    // The common path: the user picked two stations from a list.
    kind = 'station';
    url = `${BASE}/route?from=${from.id}&to=${to.id}&depart=${depart}`;
  }

  const res = http.get(url, { tags: { kind } });

  // A door-to-door query can legitimately fail with 422 outside_coverage:
  // a couple of stations (Diva Jn, Mumbra) have no OSM pedestrian network
  // near them, so a point jittered around them has no way in or out. That is
  // a known data gap, not a server fault. It is recorded so the rate is
  // visible -- if it ever climbs, the walk graph lost coverage.
  const coverageMiss = res.status === 422;
  outsideCoverage.add(coverageMiss, { kind });

  const ok = check(
    res,
    {
      'route: answered': (r) => r.status === 200 || r.status === 422,
      'route: json body': (r) => {
        try {
          return r.json() !== null;
        } catch (e) {
          return false;
        }
      },
    },
    { kind }
  );

  if (!ok || res.status !== 200) return;

  const body = res.json();
  journeysReturned.add(body.count, { kind });
  emptyResults.add(body.count === 0, { kind });
  if (body.stats) {
    raptorRounds.add(body.stats.raptor_rounds, { kind });
    walkNodesSettled.add(body.stats.walk_nodes_settled, { kind });
  }
}
