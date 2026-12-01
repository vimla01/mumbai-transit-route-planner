# Lokal -- Mumbai transit route planner
#
# Phase 1 runs on the Python standard library only, so there is nothing to
# install. Phase 2 will add a venv target for osmnx/networkx.

PYTHON ?= python3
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

.PHONY: gtfs
gtfs: ## Build the GTFS feed into data/gtfs/
	$(PYTHON) -m pipeline.build_gtfs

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
distclean: clean ## Also remove downloaded raw data
	rm -rf data/raw

.PHONY: all
all: fetch gtfs test ## Fetch, build and test
