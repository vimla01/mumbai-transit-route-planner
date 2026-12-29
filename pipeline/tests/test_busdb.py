"""Tests for the bus half of mumbaidb.zip.

The property that matters here is not "does it decode" but "does it tell the
truth about what is missing". Phase 9 concluded that BEST buses cannot be
routed from this archive because it states one time per trip and no
intermediate stop times. That conclusion is only worth anything if the code
that counts those times would notice when it stopped being true.
"""

from __future__ import annotations

import io
import json
import struct
import unittest
import zipfile
from pathlib import Path

from pipeline import busdb
from pipeline.report import RunReport

REPO = Path(__file__).resolve().parents[2]
ARCHIVE = REPO / "data" / "raw" / "mobond" / "mumbaidb.zip"


def obf(text: str) -> bytes:
    """Encode the way the archive does, so the tests build real input."""
    return bytes(255 - b for b in text.encode("utf-8"))


def blob(*lines: str) -> bytes:
    return obf(json.dumps({"time_text": "\n\n".join(lines) + "\n\n"}))


def time_file(entries: list[tuple[str, bytes]]) -> bytes:
    """Assemble an EN_b3: plain big-endian index, then complemented blobs."""
    index, offset = b"", 0
    for name, body in entries:
        index += struct.pack(">I", len(name)) + name.encode("ascii")
        index += struct.pack(">I", offset)
        offset += len(body)
    # The header is the entry bytes minus 4, so that index_len + 8 lands
    # just past the index -- which is how the real EN_b3 files count.
    return struct.pack(">I", len(index) - 4) + index + b"".join(b for _, b in entries)


class TestDeobfuscate(unittest.TestCase):
    def test_it_is_its_own_inverse(self):
        for s in (b"", b"BEST", bytes(range(256))):
            self.assertEqual(busdb.deobfuscate(busdb.deobfuscate(s)), s)

    def test_it_is_the_complement_and_not_a_xor_with_0xff_lookalike(self):
        # 255 - b and b ^ 0xFF are the same function on bytes; this pins the
        # behaviour so a "simplification" to something else gets caught.
        self.assertEqual(busdb.deobfuscate(b"\x00\x01\xfe\xff"), b"\xff\xfe\x01\x00")


class TestParseStops(unittest.TestCase):
    def test_a_plain_stop_splits_into_name_and_area(self):
        (s,) = busdb.parse_stops(obf("SHITALADEVI MANDIR:MAHIM (W)"))
        self.assertEqual((s.name, s.area), ("SHITALADEVI MANDIR", "MAHIM (W)"))

    def test_a_name_containing_colons_splits_on_the_last_one(self):
        # This is a real BEST stop. Splitting on the first colon would file it
        # under the area "ELECTRIC HOUSE:COLABA" and lose the depot name.
        (s,) = busdb.parse_stops(obf("COLABA DEPOT:ELECTRIC HOUSE:COLABA"))
        self.assertEqual(s.name, "COLABA DEPOT:ELECTRIC HOUSE")
        self.assertEqual(s.area, "COLABA")

    def test_a_stop_with_no_area_keeps_its_whole_name(self):
        (s,) = busdb.parse_stops(obf("DEPOT"))
        self.assertEqual((s.name, s.area), ("DEPOT", ""))
        self.assertEqual(s.full, "DEPOT")

    def test_blank_lines_are_not_stops(self):
        self.assertEqual(len(busdb.parse_stops(obf("A:X\n\n\nB:Y\n"))), 2)


class TestParseRoutes(unittest.TestCase):
    def test_it_reads_the_name_and_the_ordered_indices(self):
        (r,) = busdb.parse_routes(obf("1(Up),0,0,1,2,2,3"), stop_count=4)
        self.assertEqual(r.name, "1(Up)")
        self.assertEqual(r.stop_indices, [0, 0, 1, 2, 2, 3])

    def test_the_direction_suffix_is_not_part_of_the_route_number(self):
        up, dn = busdb.parse_routes(obf("1(Up),0\n1(Dn),0"), stop_count=1)
        self.assertEqual(up.number, dn.number)
        self.assertEqual(up.number, "1")

    def test_a_route_number_without_a_suffix_survives(self):
        (r,) = busdb.parse_routes(obf("BKC-22,0"), stop_count=1)
        self.assertEqual(r.number, "BKC-22")

    def test_an_index_past_the_end_of_the_stop_list_is_an_error(self):
        # The two files disagreeing means the archive is corrupt. Dropping the
        # route instead would silently shorten a line nobody asked about.
        with self.assertRaises(busdb.BusDBError):
            busdb.parse_routes(obf("9(Up),0,1,2"), stop_count=2)

    def test_a_negative_index_is_an_error_too(self):
        with self.assertRaises(busdb.BusDBError):
            busdb.parse_routes(obf("9(Up),-1"), stop_count=2)


class TestParseTimeIndex(unittest.TestCase):
    def test_it_reads_names_and_offsets_in_order(self):
        raw = time_file([("1(Up)", b"aaa"), ("1(Dn)", b"bbbb")])
        entries, start = busdb.parse_time_index(raw)
        self.assertEqual(entries, [("1(Up)", 0), ("1(Dn)", 3)])
        self.assertEqual(raw[start:], b"aaabbbb")

    def test_a_truncated_file_is_an_error_not_a_silent_empty_index(self):
        with self.assertRaises(busdb.BusDBError):
            busdb.parse_time_index(b"\x00\x01")

    def test_an_index_longer_than_the_file_is_an_error(self):
        with self.assertRaises(busdb.BusDBError):
            busdb.parse_time_index(struct.pack(">I", 10_000) + b"junk")

    def test_a_declared_index_that_overruns_the_file_is_caught_up_front(self):
        # The entries here are perfectly well formed; only the declared index
        # length is wrong. Without the bounds check the loop walks off the end
        # of the buffer and dies with struct.error instead of saying what is
        # wrong with the file.
        good = time_file([("1(Up)", b"aaa")])
        entries = good[4:]
        broken = struct.pack(">I", len(entries) + 4_000) + entries
        with self.assertRaises(busdb.BusDBError):
            busdb.parse_time_index(broken)


class TestParseDepartures(unittest.TestCase):
    def test_a_morning_time(self):
        self.assertEqual(busdb.parse_departures(blob("04:20 AM A - B")),
                         [4 * 3600 + 20 * 60])

    def test_midnight_is_zero_not_twelve_hundred(self):
        # 12 AM is the start of the day. Treating it as hour 12 would move
        # every midnight departure to noon.
        self.assertEqual(busdb.parse_departures(blob("12:00 AM A - B")), [0])

    def test_noon_is_twelve_hundred_not_zero(self):
        self.assertEqual(busdb.parse_departures(blob("12:00 PM A - B")), [12 * 3600])

    def test_an_evening_time_passes_noon(self):
        self.assertEqual(busdb.parse_departures(blob("11:45 PM A - B")),
                         [23 * 3600 + 45 * 60])

    def test_every_trip_line_yields_one_departure(self):
        got = busdb.parse_departures(
            blob("06:00 AM A - B", "06:30 AM A - B", "07:15 PM A - B"))
        self.assertEqual(got, [6 * 3600, 6 * 3600 + 1800, 19 * 3600 + 900])

    def test_trailing_padding_after_the_json_is_tolerated(self):
        # The real blobs carry a few bytes of junk after the closing brace.
        self.assertEqual(
            busdb.parse_departures(blob("05:00 AM A - B") + b"\x00\xff\x7f"),
            [5 * 3600])

    def test_a_blob_with_no_json_is_an_error(self):
        with self.assertRaises(busdb.BusDBError):
            busdb.parse_departures(obf("not json at all"))


class TestTimesPerTripLine(unittest.TestCase):
    """The count the Phase 9 conclusion rests on."""

    def test_the_real_shape_is_one_time_per_line(self):
        self.assertEqual(
            busdb.times_per_trip_line(blob("04:20 AM A - B", "05:00 AM A - B")),
            [1, 1])

    def test_a_line_with_a_departure_and_an_arrival_is_counted_as_two(self):
        # If the archive ever ships running times this is what it would look
        # like, and the report must notice rather than keep reporting zero.
        self.assertEqual(
            busdb.times_per_trip_line(blob("04:20 AM A - 05:10 AM B")), [2])

    def test_blank_lines_are_not_trip_lines(self):
        self.assertEqual(busdb.times_per_trip_line(blob("04:20 AM A - B")), [1])


class TestDecodeOperator(unittest.TestCase):
    def _archive(self, b1: str, b2: str, entries) -> zipfile.ZipFile:
        buf = io.BytesIO()
        with zipfile.ZipFile(buf, "w") as zf:
            zf.writestr("bus/TEST/EN_b1", obf(b1))
            zf.writestr("bus/TEST/EN_b2", obf(b2))
            zf.writestr("bus/TEST/EN_b3", time_file(entries))
        return zipfile.ZipFile(buf)

    def test_it_joins_routes_to_their_timetables_by_name(self):
        zf = self._archive(
            "1(Up),0,1\n1(Dn),1,0",
            "ALPHA:AREA\nBETA:AREA",
            [("1(Up)", blob("06:00 AM A - B")),
             ("1(Dn)", blob("07:00 AM B - A", "08:30 PM B - A"))])
        data = busdb.decode_operator(zf, "TEST")
        self.assertEqual([s.name for s in data.stops], ["ALPHA", "BETA"])
        by = {r.name: r for r in data.routes}
        self.assertEqual(by["1(Up)"].departures, [6 * 3600])
        self.assertEqual(by["1(Dn)"].departures, [7 * 3600, 20 * 3600 + 1800])
        self.assertEqual(data.trips, 3)

    def test_a_timetable_for_an_unlisted_route_is_skipped_not_crashed(self):
        zf = self._archive("1(Up),0", "ALPHA:AREA",
                           [("1(Up)", blob("06:00 AM A - B")),
                            ("99(Up)", blob("09:00 AM X - Y"))])
        data = busdb.decode_operator(zf, "TEST")
        self.assertEqual(data.trips, 1)

    def test_a_route_with_no_timetable_has_no_trips(self):
        zf = self._archive("1(Up),0\n2(Up),0", "ALPHA:AREA",
                           [("1(Up)", blob("06:00 AM A - B"))])
        data = busdb.decode_operator(zf, "TEST")
        self.assertEqual({r.name: len(r.departures) for r in data.routes},
                         {"1(Up)": 1, "2(Up)": 0})

    def test_an_operator_that_is_not_in_the_archive_is_an_error(self):
        zf = self._archive("1(Up),0", "ALPHA:AREA", [("1(Up)", blob("06:00 AM A"))])
        with self.assertRaises(busdb.BusDBError):
            busdb.decode_operator(zf, "NOPE")


@unittest.skipUnless(ARCHIVE.exists(), "needs data/raw/mobond/mumbaidb.zip")
class TestAgainstTheRealArchive(unittest.TestCase):
    """The Phase 9 finding, asserted against the actual source."""

    def test_no_operator_states_more_than_one_time_per_trip(self):
        from pipeline import bus_report
        report = bus_report.run(ARCHIVE, RunReport())
        self.assertEqual(
            report.counts["bus"]["trip_lines_with_more_than_one_time"], 0,
            "the archive gained running times; docs/DATA_SOURCES.md 13 is stale")
        self.assertTrue(report.ok)

    def test_best_is_decoded_at_the_scale_phase_9_recorded(self):
        from pipeline import bus_report
        c = bus_report.run(ARCHIVE, RunReport(), operators=["BEST"]).counts["bus"]
        self.assertEqual(c["BEST_stops"], 2705)
        self.assertEqual(c["BEST_route_directions"], 1063)
        self.assertEqual(c["BEST_trips"], 80666)
        self.assertEqual(c["BEST_stops_with_coordinates"], 0)

    def test_every_route_direction_resolves_its_stops(self):
        # The cross-file check: a route index out of range would raise, so
        # reaching the end proves EN_b1 and EN_b2 agree for every operator.
        with zipfile.ZipFile(ARCHIVE) as zf:
            for code in sorted(busdb.MUMBAI_OPERATORS):
                data = busdb.decode_operator(zf, code)
                self.assertTrue(data.routes, code)
                self.assertTrue(all(r.stop_indices for r in data.routes), code)


class TestBusReport(unittest.TestCase):
    """Does the report NOTICE when the archive changes shape?

    Every finding in docs/DATA_SOURCES.md 13 depends on this. A report that
    can only ever say "one time per trip" is not evidence of anything, so
    these build an archive that breaks the finding and check it is caught.
    """

    def _archive(self, entries, b1="1(Up),0\n", b2="ALPHA:AREA\n") -> Path:
        import tempfile
        tmp = tempfile.NamedTemporaryFile(suffix=".zip", delete=False)
        self.addCleanup(lambda: Path(tmp.name).unlink(missing_ok=True))
        with zipfile.ZipFile(tmp, "w") as zf:
            zf.writestr("bus/BEST/EN_b1", obf(b1))
            zf.writestr("bus/BEST/EN_b2", obf(b2))
            zf.writestr("bus/BEST/EN_b3", time_file(entries))
        tmp.close()
        return Path(tmp.name)

    def test_one_time_per_trip_is_reported_and_is_not_an_error(self):
        from pipeline import bus_report
        path = self._archive([("1(Up)", blob("06:00 AM A - B", "07:00 AM A - B"))])
        r = bus_report.run(path, RunReport(), operators=["BEST"])
        self.assertEqual(r.counts["bus"]["trip_lines_with_more_than_one_time"], 0)
        self.assertEqual(r.counts["bus"]["BEST_trip_lines"], 2)
        self.assertTrue(r.ok)
        self.assertIn("no_intermediate_stop_times", repr(r.warnings))

    def test_a_running_time_appearing_in_the_source_is_an_ERROR(self):
        # The day the archive ships "06:00 AM A - 06:45 AM B", buses become
        # routable and the Phase 9 conclusion is obsolete. Staying silent
        # about that would be the worst outcome of all.
        from pipeline import bus_report
        path = self._archive([("1(Up)", blob("06:00 AM A - 06:45 AM B"))])
        r = bus_report.run(path, RunReport(), operators=["BEST"])
        self.assertEqual(r.counts["bus"]["trip_lines_with_more_than_one_time"], 1)
        self.assertFalse(r.ok, "a changed timetable shape must fail the report")
        self.assertIn("timetable_shape_changed", repr(r.errors))

    def test_the_counter_sums_across_operators_not_just_the_last_one(self):
        from pipeline import bus_report
        import tempfile
        tmp = tempfile.NamedTemporaryFile(suffix=".zip", delete=False)
        self.addCleanup(lambda: Path(tmp.name).unlink(missing_ok=True))
        with zipfile.ZipFile(tmp, "w") as zf:
            for code in ("BEST", "TMT"):
                zf.writestr(f"bus/{code}/EN_b1", obf("1(Up),0\n"))
                zf.writestr(f"bus/{code}/EN_b2", obf("ALPHA:AREA\n"))
                zf.writestr(f"bus/{code}/EN_b3",
                            time_file([("1(Up)", blob("06:00 AM A - 06:45 AM B"))]))
        tmp.close()
        r = bus_report.run(Path(tmp.name), RunReport(), operators=["BEST", "TMT"])
        self.assertEqual(r.counts["bus"]["trip_lines_with_more_than_one_time"], 2)

    def test_an_operator_missing_from_the_archive_is_a_warning_not_a_crash(self):
        from pipeline import bus_report
        path = self._archive([("1(Up)", blob("06:00 AM A - B"))])
        r = bus_report.run(path, RunReport(), operators=["BEST", "KDMT"])
        self.assertIn("operator_absent", repr(r.warnings))
        self.assertTrue(r.ok)
