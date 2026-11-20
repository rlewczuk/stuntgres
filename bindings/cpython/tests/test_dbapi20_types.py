"""Tests of the PEP 249 type objects and constructors (stuntgres/dbapi20.py)."""
from __future__ import annotations

import datetime as dt
import os
import time
import unittest

from stuntgres import dbapi20


class TypeObjectsTest(unittest.TestCase):
    """STRING, BINARY, NUMBER, DATETIME and ROWID against type OIDs."""

    def test_membership(self) -> None:
        groups = {
            "STRING": (25, 1043, 1042, 19),
            "BINARY": (17,),
            "NUMBER": (21, 23, 20, 700, 701, 1700),
            "DATETIME": (1082, 1083, 1266, 1114, 1184, 1186),
            "ROWID": (26,),
        }
        every = [oid for oids in groups.values() for oid in oids] + [16, 114, 2950, 0]
        for name, oids in groups.items():
            obj = getattr(dbapi20, name)
            for oid in every:
                self.assertEqual(obj == oid, oid in oids, (name, oid))
                self.assertEqual(oid == obj, oid in oids, (name, oid))
                self.assertEqual(obj != oid, oid not in oids, (name, oid))
            self.assertEqual(obj.oids, frozenset(oids))
            self.assertEqual(obj.name, name)
            self.assertEqual(repr(obj), "stuntgres." + name)

    def test_other_operands(self) -> None:
        self.assertFalse(dbapi20.STRING == "text")
        self.assertTrue(dbapi20.STRING != "text")
        self.assertFalse(dbapi20.STRING == dbapi20.BINARY)
        self.assertTrue(dbapi20.STRING == dbapi20.STRING)
        self.assertFalse(dbapi20.NUMBER == 23.5)
        with self.assertRaises(TypeError):
            hash(dbapi20.STRING)

    def test_description_use(self) -> None:
        type_code = 1043
        self.assertTrue(type_code == dbapi20.STRING)
        self.assertIn(type_code, [dbapi20.NUMBER, dbapi20.STRING])


class ConstructorsTest(unittest.TestCase):
    """Date, Time, Timestamp, their *FromTicks twins and Binary."""

    def setUp(self) -> None:
        saved = os.environ.get("TZ")

        def restore() -> None:
            if saved is None:
                os.environ.pop("TZ", None)
            else:
                os.environ["TZ"] = saved
            time.tzset()

        self.addCleanup(restore)

    def test_plain(self) -> None:
        eq = self.assertEqual
        eq(dbapi20.Date(2000, 1, 2), dt.date(2000, 1, 2))
        eq(dbapi20.Time(3, 4, 5), dt.time(3, 4, 5))
        eq(dbapi20.Timestamp(2000, 1, 2, 3, 4, 5), dt.datetime(2000, 1, 2, 3, 4, 5))
        self.assertIs(type(dbapi20.Date(2000, 1, 2)), dt.date)
        self.assertIsNone(dbapi20.Timestamp(2000, 1, 2, 3, 4, 5).tzinfo)

    def test_from_ticks_use_local_time(self) -> None:
        eq = self.assertEqual
        ticks = 946782245.75  # 2000-01-02 03:04:05.75 UTC
        os.environ["TZ"] = "UTC"
        time.tzset()
        eq(dbapi20.DateFromTicks(ticks), dt.date(2000, 1, 2))
        eq(dbapi20.TimeFromTicks(ticks), dt.time(3, 4, 5))
        eq(dbapi20.TimestampFromTicks(ticks), dt.datetime(2000, 1, 2, 3, 4, 5))
        os.environ["TZ"] = "XYZ-05:30"  # POSIX notation: 5 h 30 min east of UTC
        time.tzset()
        eq(dbapi20.DateFromTicks(ticks), dt.date(2000, 1, 2))
        eq(dbapi20.TimeFromTicks(ticks), dt.time(8, 34, 5))
        eq(dbapi20.TimestampFromTicks(ticks), dt.datetime(2000, 1, 2, 8, 34, 5))
        os.environ["TZ"] = "XYZ+04"  # 4 h west of UTC
        time.tzset()
        eq(dbapi20.DateFromTicks(ticks), dt.date(2000, 1, 1))
        eq(dbapi20.TimestampFromTicks(ticks), dt.datetime(2000, 1, 1, 23, 4, 5))
        eq(dbapi20.TimestampFromTicks(0), dt.datetime(1969, 12, 31, 20, 0, 0))
        self.assertIsNone(dbapi20.TimestampFromTicks(ticks).tzinfo)

    def test_binary(self) -> None:
        eq = self.assertEqual
        eq(dbapi20.Binary(b"\x00\xff"), b"\x00\xff")
        eq(dbapi20.Binary(bytearray(b"ab")), b"ab")
        eq(dbapi20.Binary(memoryview(b"mv")), b"mv")
        eq(dbapi20.Binary(b""), b"")
        self.assertIs(type(dbapi20.Binary(bytearray(b"ab"))), bytes)
