"""Lokal data pipeline: scattered Mumbai transit sources -> a clean GTFS feed.

The Go routing engine reads ONLY the files this package writes to data/gtfs/.
Updating a timetable must never require touching Go code.
"""
