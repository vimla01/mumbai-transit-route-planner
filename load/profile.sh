#!/usr/bin/env bash
# Capture CPU, heap and goroutine profiles while the API is under load.
#
# This is the tool that answered "why does throughput stop climbing?" -- a
# load test can only tell you THAT it stopped, never where the time went.
#
# Writes into data/reports/ (gitignored). Inspect with:
#   go tool pprof -top -cum  data/reports/cpu.pprof
#   go tool pprof -http=:8081 data/reports/cpu.pprof
set -euo pipefail

ROOT="$(cd "$(dirname "${BASH_SOURCE[0]}")/.." && pwd)"
RATE="${RATE:-1200}"
SECONDS_TO_PROFILE="${SECONDS_TO_PROFILE:-30}"
PORT="${PORT:-8099}"
PPROF_ADDR="${PPROF_ADDR:-127.0.0.1:6060}"
FEED="${FEED:-$ROOT/data/gtfs}"
K6="${K6:-$ROOT/data/raw/k6/k6-v2.4.0-linux-amd64/k6}"
REPORTS="$ROOT/data/reports"
# Profile for 30s inside a longer run, so the capture sits in the steady state
# rather than straddling ramp-up or the tail.
DURATION="${DURATION:-$((SECONDS_TO_PROFILE + 15))s}"

[ -x "$K6" ] || { command -v k6 >/dev/null && K6=$(command -v k6); } || {
  echo "k6 not found. Run: make k6" >&2; exit 1; }
[ -f "$FEED/stops.txt" ] || { echo "no feed at $FEED -- run: make gtfs" >&2; exit 1; }

mkdir -p "$REPORTS"
BASE="http://127.0.0.1:$PORT"

SERVER_PID=""
cleanup() {
  [ -n "$SERVER_PID" ] && kill -0 "$SERVER_PID" 2>/dev/null && {
    kill "$SERVER_PID" 2>/dev/null || true; wait "$SERVER_PID" 2>/dev/null || true; }
}
trap cleanup EXIT

echo "building ..."
(cd "$ROOT/router" && go build -o bin/lokal ./cmd/lokal)

# -pprof only. NOT -pprof-contention: block and mutex profiling record every
# blocking event, which changes the throughput being measured. Add that flag
# by hand when you want contention data, and treat it as a separate run.
echo "starting the API on :$PORT with pprof on $PPROF_ADDR ..."
"$ROOT/router/bin/lokal" -serve -feed "$FEED" -addr ":$PORT" -pprof "$PPROF_ADDR" \
  >"$REPORTS/profile_server.log" 2>&1 &
SERVER_PID=$!

for _ in $(seq 1 100); do
  curl -sSf "$BASE/health" >/dev/null 2>&1 && break
  kill -0 "$SERVER_PID" 2>/dev/null || { cat "$REPORTS/profile_server.log" >&2; exit 1; }
  sleep 0.2
done

# Warm the pools and the heap so the capture is steady-state.
curl -sS "$BASE/route?from=ANDHERI&to=CSMT&depart=09:00" >/dev/null || true
curl -sS "$BASE/route?from=19.0280,72.8370&to=18.9340,72.8270&depart=09:00" >/dev/null || true

echo "driving $RATE req/s for $DURATION ..."
BASE_URL="$BASE" SCENARIO=steady RATE="$RATE" DURATION="$DURATION" \
  "$K6" run --summary-mode compact "$ROOT/load/route.js" \
  >"$REPORTS/profile_k6.txt" 2>&1 &
K6_PID=$!

# Let the run reach steady state before capturing.
sleep 6
echo "capturing a ${SECONDS_TO_PROFILE}s CPU profile ..."
curl -sS "http://$PPROF_ADDR/debug/pprof/profile?seconds=$SECONDS_TO_PROFILE" -o "$REPORTS/cpu.pprof"
curl -sS "http://$PPROF_ADDR/debug/pprof/allocs" -o "$REPORTS/allocs.pprof"
curl -sS "http://$PPROF_ADDR/debug/pprof/heap" -o "$REPORTS/heap.pprof"
curl -sS "http://$PPROF_ADDR/debug/pprof/goroutine?debug=1" -o "$REPORTS/goroutine.txt"
wait $K6_PID 2>/dev/null || true

echo
echo "=============== top 20 by cumulative CPU ==============="
(cd "$ROOT/router" && go tool pprof -top -cum -nodecount=20 "$REPORTS/cpu.pprof" 2>/dev/null)
echo
echo "profiles in $REPORTS/{cpu,allocs,heap}.pprof"
echo "explore: go tool pprof -http=:8081 $REPORTS/cpu.pprof"
