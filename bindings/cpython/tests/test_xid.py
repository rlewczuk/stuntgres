"""Tests of Xid."""
from __future__ import annotations

import datetime
import unittest

from stuntgres import errors as e
from stuntgres._xid import MAX_FORMAT_ID, MAX_PART_BYTES, Xid, need_xid


class XidTest(unittest.TestCase):
    def test_from_parts(self) -> None:
        xid = Xid.from_parts(42, "exp3-a", "branch")
        self.assertEqual(
            (xid.format_id, xid.gtrid, xid.bqual), (42, "exp3-a", "branch")
        )
        self.assertEqual((xid.prepared, xid.owner, xid.database), (None, None, None))
        self.assertEqual(str(xid), "42_ZXhwMy1h_YnJhbmNo")
        self.assertEqual(repr(xid), "Xid(42, 'exp3-a', 'branch')")
        self.assertEqual(Xid.__module__, "stuntgres")
        self.assertEqual((MAX_FORMAT_ID, MAX_PART_BYTES), (2147483647, 64))

    def test_encoding(self) -> None:
        cases = [
            ((0, "", ""), "0__"),
            ((1, "a", "b"), "1_YQ==_Yg=="),
            ((2147483647, "ab", "abc"), "2147483647_YWI=_YWJj"),
            ((7, "caf\u00e9 \u20ac", "x_y"), "7_Y2Fmw6kg4oKs_eF95"),
            ((5, "?>?", "~~~"), "5_Pz4/_fn5+"),
        ]
        for parts, text in cases:
            xid = Xid.from_parts(*parts)
            self.assertEqual(str(xid), text)
            back = Xid.from_string(text)
            self.assertEqual(tuple(back), parts)
            self.assertEqual(back, xid)
        longest = Xid.from_parts(2147483647, "g" * 64, "b" * 64)
        self.assertEqual(len(str(longest)), 188)

    def test_sequence(self) -> None:
        xid = Xid.from_parts(42, "g", "b")
        self.assertEqual(len(xid), 3)
        self.assertEqual((xid[0], xid[1], xid[2], xid[-1]), (42, "g", "b", "b"))
        self.assertEqual(list(xid), [42, "g", "b"])
        with self.assertRaises(IndexError):
            xid[3]
        format_id, gtrid, bqual = xid
        self.assertEqual((format_id, gtrid, bqual), (42, "g", "b"))

    def test_equality(self) -> None:
        one = Xid.from_parts(42, "g", "b")
        two = Xid(42, "g", "b", datetime.datetime(2024, 1, 1), "alice", "app")
        self.assertEqual(one, two)
        self.assertEqual(hash(one), hash(two))
        self.assertNotEqual(one, Xid.from_parts(42, "g", "c"))
        self.assertNotEqual(one, (42, "g", "b"))
        self.assertEqual(len({one, two}), 1)

    def test_from_parts_checks(self) -> None:
        for args, error, text in [
            ((-1, "g", "b"), ValueError,
             "format_id must be a non-negative 32-bit integer"),
            ((2147483648, "g", "b"), ValueError,
             "format_id must be a non-negative 32-bit integer"),
            (("1", "g", "b"), TypeError, "format_id must be an int"),
            ((True, "g", "b"), TypeError, "format_id must be an int"),
            ((1, b"g", "b"), TypeError, "gtrid must be a str"),
            ((1, "g", None), TypeError, "bqual must be a str"),
            ((1, "g" * 65, "b"), ValueError, "gtrid must be at most 64 bytes"),
            ((1, "g", "\u20ac" * 22), ValueError, "bqual must be at most 64 bytes"),
        ]:
            with self.assertRaises(error) as caught:
                Xid.from_parts(*args)  # type: ignore[arg-type]
            self.assertEqual(str(caught.exception), text)
        self.assertEqual(Xid.from_parts(1, "g", "\u20ac" * 21).bqual, "\u20ac" * 21)

    def test_from_string_of_a_foreign_identifier(self) -> None:
        for text in [
            "my-transaction", "", "42_ZXhwMy1h", "42_ZXhwMy1h_YnJhbmNo_x",
            "x_ZXhwMy1h_YnJhbmNo", "42_ZXhw*y1h_YnJhbmNo", "42_ZXhwMy1_YnJhbmNo",
            "42_/w==_YnJhbmNo", "2147483648_YQ==_Yg==", "12345678901_YQ==_Yg==",
            "-1_YQ==_Yg==",
        ]:
            xid = Xid.from_string(text)
            self.assertEqual(tuple(xid), (None, text, None), text)
            self.assertEqual(str(xid), text)
        self.assertEqual(repr(Xid.from_string("it's")), "Xid(None, \"it's\", None)")
        with self.assertRaises(TypeError) as caught:
            Xid.from_string(b"x")  # type: ignore[arg-type]
        self.assertEqual(
            str(caught.exception), "a transaction identifier must be a str"
        )

    def test_need_xid(self) -> None:
        xid = Xid.from_parts(1, "a", "b")
        self.assertIs(need_xid(xid), xid)
        self.assertEqual(tuple(need_xid("1_YQ==_Yg==")), (1, "a", "b"))
        self.assertEqual(tuple(need_xid("plain")), (None, "plain", None))
        with self.assertRaises(e.ProgrammingError) as caught:
            need_xid(5)
        self.assertEqual(
            str(caught.exception),
            "a transaction identifier must be a Xid or a str, got int",
        )
