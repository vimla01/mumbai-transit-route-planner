#!/usr/bin/env bash
# Run one k6 scenario against the routing API.
#
# By default this builds the engine, starts it, waits for /health, runs the
# scenario and shuts the server down again, so a load test is one command and
# always measures a known build. Point BASE_URL at an already-running server
# to skip all of that.
#
# WHY IT STARTS ITS OWN SERVER: `make serve` passes -v, which logs one line
# per request. At a few hundred requests a second that is a measurable amount
# of synchronous stderr I/O inside the handler, and it would be charged to the
# router. The server started here deliberately runs without -v.
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
SCENARIO="${SCENARIO:-smoke}"
PORT="${PORT:-8089}"
FEED="${FEED:-$ROOT/data/gtfs}"
K6="${K6:-$ROOT/data/raw/k6/k6-v2.4.0-linux-amd64/k6}"
REPORTS="$ROOT/data/reports"

if [ ! -x "$K6" ]; then
  if command -v k6 >/dev/null 2>&1; then
    K6="$(command -v k6)"
  else
    echo "k6 not found. Run: make k6" >&2
    exit 1
  fi
fi

if [ ! -f "$FEED/stops.txt" ]; then
  echo "no feed at $FEED -- run: make gtfs" >&2
  exit 1
fi

mkdir -p "$REPORTS"

OWN_SERVER=0
if [ -z "${BASE_URL:-}" ]; then
  BASE_URL="http://127.0.0.1:$PORT"
  OWN_SERVER=1
fi

SERVER_PID=""
cleanup() {
  if [ -n "$SERVER_PID" ] && kill -0 "$SERVER_PID" 2>/dev/null; then
    kill "$SERVER_PID" 2>/dev/null || true
    wait "$SERVER_PID" 2>/dev/null || true
  fi
}
trap cleanup EXIT

if [ "$OWN_SERVER" = 1 ]; then
  echo "building the engine ..."
  (cd "$ROOT/router" && go build -o bin/lokal ./cmd/lokal)

  echo "starting the API on :$PORT (quiet) ..."
  "$ROOT/router/bin/lokal" -serve -feed "$FEED" -addr ":$PORT" \
    >"$REPORTS/load_server.log" 2>&1 &
  SERVER_PID=$!

  # Loading the feed and the 61k-node walk graph takes a moment. Poll rather
  # than sleep a fixed amount, so a slow machine does not fail and a fast one
  # does not wait.
  for _ in $(seq 1 100); do
    if curl -sSf "$BASE_URL/health" >/dev/null 2>&1; then break; fi
    if ! kill -0 "$SERVER_PID" 2>/dev/null; then
      echo "server exited during startup:" >&2
      cat "$REPORTS/load_server.log" >&2
      exit 1
    fi
    sleep 0.2
  done
  curl -sSf "$BASE_URL/health" >/dev/null || {
    echo "server did not become healthy in 20s" >&2
    cat "$REPORTS/load_server.log" >&2
    exit 1
  }

  # One warm-up request per kind. The first call through the Planner allocates
  # the sync.Pool's scratch buffers and lets the Go runtime settle its heap;
  # charging that one-off cost to the first measured request would show up as
  # a tail outlier that has nothing to do with steady-state behaviour.
  curl -sS "$BASE_URL/route?from=ANDHERI&to=CSMT&depart=09:00" >/dev/null || true
  curl -sS "$BASE_URL/route?from=19.0280,72.8370&to=18.9340,72.8270&depart=09:00" >/dev/null || true
fi

SUMMARY="$REPORTS/load_$SCENARIO.json"
echo "running scenario '$SCENARIO' against $BASE_URL"
echo

set +e
BASE_URL="$BASE_URL" SCENARIO="$SCENARIO" \
  "$K6" run \
    --summary-mode full \
    --summary-export "$SUMMARY" \
    "$ROOT/load/route.js"
STATUS=$?
set -e

echo
echo "summary JSON: $SUMMARY"
if [ "$OWN_SERVER" = 1 ]; then
  echo "server log:   $REPORTS/load_server.log"
fi

# k6 exits non-zero when a threshold fails. Propagate that, so `make load` can
# be a CI gate rather than something a human has to read.
exit $STATUS
