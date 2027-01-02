# Lokal -- Mumbai transit route planner
#
# Phase 1 (GTFS) runs on the Python standard library only -- nothing to install.
# Phase 2 (footpaths) needs osmnx, so it uses the venv built by `make venv`.

PYTHON ?= python3
VENV   := .venv
VPY    := $(VENV)/bin/python
GO     ?= go
ROUTER := router
export PYTHONPATH := .

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z0-9_-]+:.*?## ' $(MAKEFILE_LIST) \
	  | awk 'BEGIN{FS=":.*?## "}{printf "  \033[36m%-18s\033[0m %s\n", $$1, $$2}'

.PHONY: fetch
fetch: ## Download the raw sources into data/raw/ (never committed)
	$(PYTHON) -c "from pipeline.fetch import download; \
	    download.fetch_mumbaidb(); download.fetch_osm_stations()"

.PHONY: refetch
refetch: ## Re-download the raw sources, ignoring the cache
	$(PYTHON) -c "from pipeline.fetch import download; \
	    download.fetch_mumbaidb(force=True); download.fetch_osm_stations(force=True)"

.PHONY: venv
venv: $(VPY) ## Create the venv and install the Phase 2 geospatial stack
$(VPY):
	$(PYTHON) -m venv $(VENV)
	$(VPY) -m pip install --quiet --upgrade pip
	$(VPY) -m pip install --quiet "osmnx>=2.0"
	@echo "venv ready: $(VPY)"

.PHONY: gtfs
gtfs: ## Build the GTFS feed into data/gtfs/
	$(PYTHON) -m pipeline.build_gtfs

.PHONY: footpaths
footpaths: venv ## Derive walking transfers from the OSM walk graph (slow: downloads)
	$(VPY) -m pipeline.build_footpaths

.PHONY: footpaths-dry
footpaths-dry: ## Show footpath clusters and graph sizes without downloading
	$(PYTHON) -m pipeline.build_footpaths --dry-run

.PHONY: walkgraph
walkgraph: venv ## Export the OSM walking network for the engine (slow: downloads)
	$(VPY) -m pipeline.build_walk_graph

.PHONY: walkgraph-adopt
walkgraph-adopt: ## Stamp existing walk-graph caches as current (migration only)
	$(VPY) -m pipeline.build_walk_graph --adopt-cache

.PHONY: walkgraph-dry
walkgraph-dry: ## Show walk graph batches and area without downloading
	$(VPY) -m pipeline.build_walk_graph --dry-run

# A lat,lng contains a comma, and $(or ...) splits its arguments on commas --
# so $(or $(FROM),19.028,72.837) passes "19.028" and drops the longitude.
# Plain ?= defaults avoid the function entirely.
FROM ?= 19.0280,72.8370
TO   ?= 18.9340,72.8270
AT   ?= 09:00
DAY  ?= weekday

.PHONY: door
door: ## Door-to-door query: make door FROM=19.028,72.837 TO=18.934,72.827
	cd $(ROUTER) && $(GO) run ./cmd/lokal -feed ../data/gtfs \
	  -from-at "$(FROM)" -to-at "$(TO)" -depart "$(AT)" -day "$(DAY)"

.PHONY: serve
serve: ## Run the REST API: make serve ADDR=:8080 CORS=http://localhost:5173
	cd $(ROUTER) && $(GO) run ./cmd/lokal -serve -feed ../data/gtfs \
	  -addr $(or $(ADDR),:8080) -cors "$(CORS)" -v

.PHONY: api-smoke
api-smoke: ## Curl the running API (needs `make serve` in another shell)
	@curl -sS localhost$(or $(ADDR),:8080)/health | head -c 400; echo
	@curl -sS "localhost$(or $(ADDR),:8080)/route?from=ANDHERI&to=CSMT&depart=09:00" | head -c 900; echo

.PHONY: web
web: ## Run the frontend dev server (proxies /api to the engine)
	cd web && npm install --no-audit --no-fund && npm run dev

.PHONY: web-build
web-build: ## Type-check and build the frontend into web/dist
	cd web && npm install --no-audit --no-fund && npm run build

.PHONY: bench
bench: ## Measure the engine and write docs/BENCHMARKS.md
	cd $(ROUTER) && $(GO) run ./bench -feed ../data/gtfs -n $(or $(N),1000) -out ../docs/BENCHMARKS.md

.PHONY: docs-check
docs-check: ## Fail if README.md's quoted numbers have drifted from their sources
	$(PYTHON) tools/check_docs.py $(or $(WEB_TESTS),)

.PHONY: bench-check
bench-check: ## Fail if docs/BENCHMARKS.md is stale (checks reproducible counters only)
	cd $(ROUTER) && $(GO) run ./bench -feed ../data/gtfs -n $(or $(N),1000) -check ../docs/BENCHMARKS.md

.PHONY: bench-go
bench-go: ## Go benchmarks: ns/op, allocs/op, custom work counters
	cd $(ROUTER) && $(GO) test ./internal/... -run XXX -bench . -benchmem

.PHONY: bench-walk
bench-walk: ## Benchmark A* against plain Dijkstra on the walking network
	cd $(ROUTER) && $(GO) test ./internal/walk/ -run XXX -bench . -benchmem

.PHONY: k6
k6: ## Download the pinned k6 load-test tool into data/raw/ (gitignored)
	./load/install_k6.sh

.PHONY: load-smoke
load-smoke: ## Load test: 40 iterations, 1 VU -- checks the script, not the speed
	SCENARIO=smoke ./load/run.sh

.PHONY: load
load: ## Load test at a constant rate: make load RATE=200 DURATION=60s
	SCENARIO=steady RATE=$(or $(RATE),200) DURATION=$(or $(DURATION),60s) ./load/run.sh

.PHONY: load-ramp
load-ramp: ## Climb the offered rate until something gives: make load-ramp PEAK=2000
	SCENARIO=ramp PEAK=$(or $(PEAK),1500) ./load/run.sh

.PHONY: profile
profile: ## Capture CPU/heap profiles while under load: make profile RATE=1200
	RATE=$(or $(RATE),1200) ./load/profile.sh

.PHONY: validate
validate: venv ## Validate the feed with MobilityData's GTFS validator (needs Java)
	$(VPY) -m pipeline.validate_feed

.PHONY: validate-strict
validate-strict: venv ## Validate, treating warnings as failures too
	$(VPY) -m pipeline.validate_feed --strict

.PHONY: bus-report
bus-report: ## Report what the archive's bus data contains (and what it lacks)
	$(PYTHON) -m pipeline.bus_report

.PHONY: metro-report
metro-report: ## Match Mumbai Metro stations to OSM and print what needs review
	$(PYTHON) -m pipeline.metro_report

.PHONY: suggest-aliases
suggest-aliases: ## Build, printing alias candidates for any unmatched station
	$(PYTHON) -m pipeline.build_gtfs --suggest-aliases

.PHONY: web-icons
web-icons: venv ## Regenerate the PWA icons into web/public/ (needs Pillow)
	$(VPY) -m pip install --quiet Pillow
	$(VPY) web/tools/make_icons.py

.PHONY: test
test: test-pipeline test-router test-web ## Run every test suite

.PHONY: test-pipeline
test-pipeline: ## Run the pipeline test suite (offline)
	$(PYTHON) -m unittest discover -s pipeline/tests -t .
	$(PYTHON) -m unittest discover -s tools/tests -t .

.PHONY: test-router
test-router: ## Run the Go engine tests, including the correctness oracle
	cd $(ROUTER) && $(GO) test ./... -count=1

.PHONY: test-web
test-web: ## Run the frontend unit tests (formatting, colours, API client, service worker)
	cd web && npm install --no-audit --no-fund && npm test

.PHONY: test-strict
test-strict: ## Like `test`, but a missing feed FAILS instead of skipping
	$(PYTHON) -m unittest discover -s pipeline/tests -t .
	$(PYTHON) -m unittest discover -s tools/tests -t .
	cd $(ROUTER) && LOKAL_REQUIRE_REAL_FEED=1 $(GO) test ./... -count=1

.PHONY: ci
ci: ## Run locally what .github/workflows/ci.yml runs (no data needed)
	$(MAKE) router-vet
	cd $(ROUTER) && $(GO) mod tidy -diff
	cd $(ROUTER) && $(GO) test ./... -count=1
	cd $(ROUTER) && $(GO) test -race -count=1 \
	  ./internal/api/ ./internal/plan/ ./internal/walk/ ./internal/spatial/
	$(PYTHON) -m unittest discover -s pipeline/tests -t .
	$(PYTHON) -m unittest discover -s tools/tests -t .
	cd web && npm run build
	cd web && npm test

.PHONY: skips
skips: ## List the tests that skip when the feed has not been built
	@cd $(ROUTER) && $(GO) test ./... -count=1 -v 2>/dev/null \
	  | grep -E '^[[:space:]]*--- SKIP' | sed 's/^ *--- SKIP: //' | sort -u

.PHONY: fuzz
fuzz: ## Fuzz the GTFS clock parser (FUZZTIME=60s by default)
	@# The seed corpus runs as ordinary unit tests under `make test`, so the
	@# known-bad inputs are always checked. This target is the search for the
	@# ones nobody has thought of yet, and is deliberately NOT in `make ci`:
	@# a time-boxed random search is not a pass/fail gate, and a flaky gate
	@# gets ignored. A crasher it finds is written to
	@# router/internal/gtfs/testdata/fuzz/ and should be committed.
	cd $(ROUTER) && $(GO) test ./internal/gtfs/ -run=NONE \
	  -fuzz=FuzzParseTime -fuzztime=$(or $(FUZZTIME),60s)

.PHONY: oracle
oracle: ## Run only the RAPTOR vs TD-Dijkstra correctness oracle, verbosely
	cd $(ROUTER) && $(GO) test ./internal/oracle/ -count=1 -v

.PHONY: docker
docker: ## Build the engine image (the feed is mounted, never baked in)
	docker build -t lokal:latest .

.PHONY: docker-run
docker-run: docker ## Run the image with data/gtfs mounted read-only on :8080
	docker run --rm -p $(or $(PORT),8080):8080 \
	  -v "$(CURDIR)/data/gtfs:/feed:ro" lokal:latest \
	  -serve -feed /feed -addr :8080 -cors "$(CORS)"

.PHONY: docker-smoke
docker-smoke: ## Prove the image SERVES: run it against testdata/smoke-feed and check a journey
	@# `make docker` proves the image builds, and CI proves it exits non-zero
	@# with no feed. Neither proves it can plan a journey. This does.
	@#
	@# WHY a fixture feed rather than data/gtfs: data/gtfs is built from a
	@# proprietary archive and is gitignored, so CI has never seen it and never
	@# will. testdata/smoke-feed is three stops the repository owns, small
	@# enough that the expected answer is checkable by hand against
	@# stop_times.txt -- which is the point: the checker asserts exact times,
	@# not merely that something came back.
	docker build -t lokal:smoke .
	@# Clear a container left behind by an interrupted run. `|| true` rather
	@# than make's `-` prefix, which prints "Error 1 (ignored)" on the normal
	@# path where there is nothing to stop.
	@docker stop lokal-smoke >/dev/null 2>&1 || true
	docker run --rm -d --name lokal-smoke -p $(or $(PORT),8088):8080 \
	  -v "$(CURDIR)/testdata/smoke-feed:/feed:ro" lokal:smoke
	@# Poll rather than sleep for a fixed time: start-up is fast on this feed,
	@# but a fixed sleep either wastes it or flakes on a loaded CI runner.
	@for i in $$(seq 1 30); do \
	  curl -sf localhost:$(or $(PORT),8088)/health >/dev/null && break; \
	  sleep 1; \
	done
	@# Print the container's logs either way -- they are the first thing to
	@# read when the check fails -- then stop it, then report the real status.
	@$(PYTHON) -I testdata/smoke_check.py http://localhost:$(or $(PORT),8088); \
	  status=$$?; \
	  docker logs lokal-smoke; \
	  docker stop lokal-smoke >/dev/null; \
	  exit $$status

.PHONY: router-build
router-build: ## Build the query CLI into router/bin/lokal
	cd $(ROUTER) && $(GO) build -o bin/lokal ./cmd/lokal

.PHONY: router-vet
router-vet: ## gofmt check and go vet the routing engine
	cd $(ROUTER) && test -z "$$(gofmt -l .)" || (echo "gofmt needed:"; gofmt -l .; exit 1)
	cd $(ROUTER) && $(GO) vet ./...

.PHONY: route
route: ## Example query: make route ROUTE_FROM=ANDHERI ROUTE_TO=CSMT AT=09:00
	cd $(ROUTER) && $(GO) run ./cmd/lokal -feed ../data/gtfs \
	  -from "$(or $(ROUTE_FROM),ANDHERI)" -to "$(or $(ROUTE_TO),CSMT)" \
	  -depart "$(AT)" -day "$(DAY)" -oracle

.PHONY: report
report: ## Show the last build report
	@cat data/reports/gtfs_build.txt

.PHONY: clean
clean: ## Remove the generated feed and router build output (keeps raw data)
	rm -rf data/gtfs router/bin

.PHONY: distclean
distclean: clean ## Also remove downloaded raw data and derived footpaths
	rm -rf data/raw data/derived

.PHONY: all
all: fetch gtfs footpaths ## Fetch, build the feed, derive footpaths, rebuild
	$(MAKE) gtfs
	$(MAKE) test
