"""Decoder tests, including a round-trip against our own encoder.

The round-trip matters: if the encoder in fixtures.py and the decoder in
mumbaidb.py agree, then the format documented in mumbaidb's docstring is
self-consistent. It cannot prove our reading of Mobond's format is right --
only the real data does that, which test_integration.py checks.
"""
from __future__ import annotations

import doctest
import tempfile
import unittest
import zipfile
from pathlib import Path

from pipeline import mumbaidb
from pipeline.mumbaidb import _decode_record, decode_line, read_station_coordinates
from pipeline.report import RunReport
from pipeline.tests import fixtures


def load_tests(loader, tests, ignore):  # noqa: ARG001  (unittest hook)
    tests.addTests(doctest.DocTestSuite(mumbaidb))
    return tests


class RecordBitsTest(unittest.TestCase):
    def test_round_trip_over_the_whole_valid_range(self):
        # 12 bits each for minutes and train_seq, so check the corners plus a
        # spread of values rather than trusting one happy case.
        for minutes in (0, 1, 15, 16, 539, 1439, 1440, 2879, 4095):
            for seq in (1, 2, 255, 256, 257, 4095):
                for platform in (0, 1, 7, 31):
                    raw = fixtures.encode_station_file([(seq, minutes, platform)])
                    got_seq, got_min, got_plat, _side = _decode_record(raw)
                    self.assertEqual((got_seq, got_min, got_plat), (seq, minutes, platform))

    def test_minutes_and_train_seq_share_a_byte_without_bleeding(self):
        # seq 0x0F00 occupies the low nibble of b1; minutes 0x0F occupies the
        # high nibble. A sloppy shift would mix them.
        raw = fixtures.encode_station_file([(0x0F00, 0x00F, 0)])
        seq, minutes, _, _ = _decode_record(raw)
        self.assertEqual(seq, 0x0F00)
        self.assertEqual(minutes, 0x00F)


class DecodeLineTest(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.zip_path = Path(self.tmp.name) / "db.zip"
        fixtures.build_zip(
            self.zip_path,
            {
                "W": {
                    "stations": ["ALPHA", "BETA", "GAMMA"],
                    "trains": [
                        {"origin_idx": 0, "destination_idx": 2, "pattern": "S", "note": "AC"},
                        {"origin_idx": 2, "destination_idx": 0, "pattern": "F", "note": ""},
                    ],
                    "numbers": {1: "90001", 2: "90002"},
                    "records": {
                        "ALPHA": [(1, 540, 1), (2, 620, 2)],
                        "BETA": [(1, 545, 3), (2, 615, 1)],
                        "GAMMA": [(1, 550, 1), (2, 610, 4)],
                        # not in the station list -> stale duplicate, must be ignored
                        "ALPHAA": [(1, 999, 1)],
                    },
                }
            },
            coordinates={"ALPHA": (19.0, 72.8), "BETA": (19.1, 72.85)},
        )
        self.addCleanup(self.tmp.cleanup)

    def test_index_station_and_train_parsing(self):
        with zipfile.ZipFile(self.zip_path) as zf:
            line = decode_line(zf, "W", RunReport())
        self.assertEqual(line.stations, ["ALPHA", "BETA", "GAMMA"])
        self.assertEqual(len(line.trains), 2)
        self.assertEqual(line.trains[0].number, "90001")
        self.assertEqual(line.trains[0].origin, "ALPHA")
        self.assertEqual(line.trains[0].destination, "GAMMA")
        self.assertEqual(line.trains[0].note, "AC")
        self.assertEqual(line.trains[1].service_pattern, "F")

    def test_stale_station_file_is_ignored_and_reported(self):
        report = RunReport()
        with zipfile.ZipFile(self.zip_path) as zf:
            line = decode_line(zf, "W", report)
        self.assertEqual(line.ignored_station_files, ["ALPHAA"])
        self.assertNotIn("ALPHAA", {s.station for s in line.stops})
        kinds = {p.kind for p in report.warnings}
        self.assertIn("stale_station_file_ignored", kinds)

    def test_every_canonical_record_becomes_a_stop(self):
        with zipfile.ZipFile(self.zip_path) as zf:
            line = decode_line(zf, "W", RunReport())
        self.assertEqual(len(line.stops), 6)  # 3 stations x 2 trains

    def test_out_of_range_train_seq_is_warned_not_crashed(self):
        tmp = Path(self.tmp.name) / "bad.zip"
        fixtures.build_zip(
            tmp,
            {
                "W": {
                    "stations": ["ALPHA"],
                    "trains": [{"origin_idx": 0, "destination_idx": 0}],
                    "records": {"ALPHA": [(99, 540, 1)]},  # only 1 train exists
                }
            },
        )
        report = RunReport()
        with zipfile.ZipFile(tmp) as zf:
            line = decode_line(zf, "W", report)
        self.assertEqual(line.stops, [])
        self.assertIn("train_seq_out_of_range", {p.kind for p in report.warnings})

    def test_misaligned_station_file_is_an_error(self):
        tmp = Path(self.tmp.name) / "misaligned.zip"
        fixtures.build_zip(
            tmp,
            {"W": {"stations": ["ALPHA"], "trains": [{"origin_idx": 0, "destination_idx": 0}]}},
        )
        # Append a station file whose length is not a multiple of 4.
        with zipfile.ZipFile(tmp, "a") as zf:
            zf.writestr("local/W/ALPHA", b"\x00\x01\x02")
        report = RunReport()
        with zipfile.ZipFile(tmp) as zf:
            decode_line(zf, "W", report)
        self.assertIn("misaligned_station_file", {p.kind for p in report.errors})

    def test_coordinates_are_read_as_floats(self):
        with zipfile.ZipFile(self.zip_path) as zf:
            coords = read_station_coordinates(zf)
        self.assertEqual(coords["ALPHA"], (19.0, 72.8))
        self.assertEqual(len(coords), 2)


if __name__ == "__main__":
    unittest.main()
