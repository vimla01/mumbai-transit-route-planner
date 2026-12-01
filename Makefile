# Lokal -- Mumbai transit route planner
#
# Phase 1 (GTFS) runs on the Python standard library only -- nothing to install.
# Phase 2 (footpaths) needs osmnx, so it uses the venv built by `make venv`.

PYTHON ?= python3
VENV   := .venv
VPY    := $(VENV)/bin/python
export PYTHONPATH := .

.DEFAULT_GOAL := help

.PHONY: help
help: ## Show this help
	@grep -hE '^[a-zA-Z_-]+:.*?## ' $(MAKEFILE_LIST) \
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

.PHONY: suggest-aliases
suggest-aliases: ## Build, printing alias candidates for any unmatched station
	$(PYTHON) -m pipeline.build_gtfs --suggest-aliases

.PHONY: test
test: ## Run the pipeline test suite (offline)
	$(PYTHON) -m unittest discover -s pipeline/tests -t . -v

.PHONY: report
report: ## Show the last build report
	@cat data/gtfs/BUILD_REPORT.txt

.PHONY: clean
clean: ## Remove the generated feed (keeps downloaded raw data)
	rm -rf data/gtfs

.PHONY: distclean
distclean: clean ## Also remove downloaded raw data and derived footpaths
	rm -rf data/raw data/derived

.PHONY: all
all: fetch gtfs footpaths ## Fetch, build the feed, derive footpaths, rebuild
	$(MAKE) gtfs
	$(MAKE) test
