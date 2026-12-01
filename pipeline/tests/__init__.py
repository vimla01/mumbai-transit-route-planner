"""Pipeline tests. Offline by design: every unit test builds its own synthetic
source with pipeline.tests.fixtures, so the suite never touches the network.

Pipeline logging is silenced here so test output shows test results, not the
run report we are deliberately provoking.
"""
import logging

logging.getLogger("lokal").setLevel(logging.CRITICAL)
