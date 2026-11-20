"""Tests of the COPY text format."""
from __future__ import annotations

import unittest

from stuntgres._copyfmt import format_row, parse_row


class FormatRowTest(unittest.TestCase):
    def test_plain_values(self) -> None:
        self.assertEqual(format_row([b"1", b"one"]), b"1\tone\n")
        self.assertEqual(format_row([b"x"]), b"x\n")
        self.assertEqual(format_row([]), b"\n")

    def test_null_and_empty(self) -> None:
        self.assertEqual(format_row([None, b"", None]), b"\\N\t\t\\N\n")

    def test_the_text_backslash_n_is_no_null(self) -> None:
        self.assertEqual(format_row([b"\\N"]), b"\\\\N\n")

    def test_special_characters(self) -> None:
        value = b"tab\there\nnl\\back\rcr\x08bs\x0cff\x0bvt"
        self.assertEqual(
            format_row([value]),
            b"tab\\there\\nnl\\\\back\\rcr\\bbs\\fff\\vvt\n",
        )

    def test_other_bytes_pass(self) -> None:
        value = bytes(range(1, 8)) + bytes(range(14, 32)) + b"caf\xc3\xa9 \xe2\x82\xac"
        self.assertEqual(format_row([value]), value + b"\n")

    def test_bytea_hex(self) -> None:
        self.assertEqual(format_row([b"\\x00ff5c"]), b"\\\\x00ff5c\n")


class ParseRowTest(unittest.TestCase):
    def test_plain_values(self) -> None:
        self.assertEqual(parse_row(b"1\tone\n"), [b"1", b"one"])
        self.assertEqual(parse_row(b"1\tone"), [b"1", b"one"])
        self.assertEqual(parse_row(b"x\n"), [b"x"])

    def test_null_and_empty(self) -> None:
        self.assertEqual(parse_row(b"\\N\t\t\\N\n"), [None, b"", None])
        self.assertEqual(parse_row(b"\n"), [b""])

    def test_the_text_backslash_n_is_no_null(self) -> None:
        self.assertEqual(parse_row(b"\\\\N\n"), [b"\\N"])

    def test_rows_as_postgresql_writes_them(self) -> None:
        # Observed from COPY TO STDOUT of PostgreSQL 18.6 (FEATURES 2.3).
        self.assertEqual(
            parse_row(
                b"tab\\there\\nnl\\\\back\\rcr\\bbs\\fff\\vvt"
                b"\t\\\\x00ff5c\t{1,NULL,3}\t\\N\n"
            ),
            [
                b"tab\there\nnl\\back\rcr\x08bs\x0cff\x0bvt",
                b"\\x00ff5c", b"{1,NULL,3}", None,
            ],
        )
        self.assertEqual(
            parse_row(b"\t\\\\x\t{}\t\\\\N\n"), [b"", b"\\x", b"{}", b"\\N"]
        )
        self.assertEqual(
            parse_row(b"\\\\N\t\\N\t\\N\tcaf\xc3\xa9 \xe2\x82\xac\n"),
            [b"\\N", None, None, b"caf\xc3\xa9 \xe2\x82\xac"],
        )

    def test_another_backslashed_character_is_itself(self) -> None:
        self.assertEqual(parse_row(b"a\\qb\tc\\.\n"), [b"aqb", b"c."])

    def test_round_trip(self) -> None:
        row = [b"a\tb", None, b"", b"\\", b"\n\r", b"\\N", b"x\\ty"]
        self.assertEqual(parse_row(format_row(row)), row)
