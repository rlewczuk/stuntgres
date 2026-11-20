"""Tests of stuntgres/types/datetime.py (date, time, timetz); no database."""
from __future__ import annotations

import datetime as dt
import unittest
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres._transformer import Transformer
from stuntgres.types import datetime as module
from tests.adapt_util import FakeConnection, FakePGconn

RANGE = " is out of the range Python can represent"


class NoOffset(dt.tzinfo):
    """A time zone that gives no offset without a date."""

    def utcoffset(self, when: dt.datetime | None) -> dt.timedelta | None:
        return None

    def __repr__(self) -> str:
        return "NoOffset()"


def make(**parameters: bytes) -> Transformer:
    """A transformer with the adapters of the module and session parameters."""
    m = adapt.AdaptersMap()
    module.register_default_adapters(m)
    session = {name.encode(): value for name, value in parameters.items()}
    return Transformer(FakeConnection(FakePGconn(session), m))


def dump(value: Any) -> tuple[bytes | None, int]:
    """Dump one parameter; return (text, oid)."""
    values, oids = make().dump_sequence([value])
    return values[0], oids[0]


def load(oid: int, data: bytes, **parameters: bytes) -> Any:
    """Load one value of the type with this OID."""
    return make(**parameters).get_loader(oid).load(data)


def offset(**fields: int) -> dt.timezone:
    """A fixed-offset time zone."""
    return dt.timezone(dt.timedelta(**fields))


class DateTimeTest(unittest.TestCase):
    """date, time and timetz in both directions."""

    def fails(self, message: str, oid: int, data: bytes, **parameters: bytes) -> None:
        with self.assertRaises(e.DataError) as caught:
            load(oid, data, **parameters)
        self.assertEqual(str(caught.exception), message)

    def test_dump_date(self) -> None:
        eq = self.assertEqual
        eq(dump(dt.date(2000, 1, 2)), (b"2000-01-02", 1082))
        eq(dump(dt.date(1, 1, 1)), (b"0001-01-01", 1082))
        eq(dump(dt.date(99, 1, 2)), (b"0099-01-02", 1082))
        eq(dump(dt.date(9999, 12, 31)), (b"9999-12-31", 1082))

    def test_dump_time(self) -> None:
        eq = self.assertEqual
        eq(dump(dt.time(3, 4, 5, 6)), (b"03:04:05.000006", 1083))
        eq(dump(dt.time(3, 4, 5)), (b"03:04:05", 1083))
        eq(dump(dt.time(0, 0)), (b"00:00:00", 1083))
        eq(dump(dt.time(23, 59, 59, 999999)), (b"23:59:59.999999", 1083))

    def test_dump_timetz(self) -> None:
        eq = self.assertEqual
        tz = offset(hours=5, minutes=30)
        eq(dump(dt.time(3, 4, 5, 6, tzinfo=tz)), (b"03:04:05.000006+05:30", 1266))
        eq(dump(dt.time(3, 4, 5, tzinfo=offset(hours=-8))), (b"03:04:05-08:00", 1266))
        eq(dump(dt.time(3, 4, 5, tzinfo=dt.timezone.utc)), (b"03:04:05+00:00", 1266))
        tz = offset(hours=1, minutes=2, seconds=3)
        eq(dump(dt.time(3, 4, 5, tzinfo=tz)), (b"03:04:05+01:02:03", 1266))

    def test_dump_time_without_fixed_offset(self) -> None:
        with self.assertRaises(e.DataError) as caught:
            dump(dt.time(1, 2, tzinfo=NoOffset()))
        self.assertEqual(
            str(caught.exception),
            "cannot dump the time datetime.time(1, 2, tzinfo=NoOffset()):"
            " its time zone has no fixed UTC offset",
        )

    def test_load_date(self) -> None:
        eq = self.assertEqual
        eq(load(1082, b"2000-01-01"), dt.date(2000, 1, 1))
        eq(load(1082, b"0001-01-01"), dt.date(1, 1, 1))
        eq(load(1082, b"0099-07-04"), dt.date(99, 7, 4))
        eq(load(1082, b"2024-02-29"), dt.date(2024, 2, 29))
        eq(load(1082, b"9999-12-31"), dt.date(9999, 12, 31))
        eq(load(1082, b"2000-01-02", DateStyle=b"ISO, DMY"), dt.date(2000, 1, 2))
        self.assertIs(type(load(1082, b"2000-01-01")), dt.date)

    def test_load_date_out_of_range(self) -> None:
        for text in (
            b"infinity", b"-infinity", b"0001-12-31 BC", b"0044-03-15 BC",
            b"4713-01-01 BC", b"10000-01-01", b"5874897-12-31",
        ):
            self.fails(f"date value {text.decode()!r}" + RANGE, 1082, text)

    def test_load_date_other_styles(self) -> None:
        only = ", only ISO is supported"
        for text, style, shown in (
            (b"01/02/2000", b"SQL, MDY", "'SQL, MDY'"),
            (b"02/01/2000", b"SQL, DMY", "'SQL, DMY'"),
            (b"01-02-2000", b"Postgres, MDY", "'Postgres, MDY'"),
            (b"02.01.2000", b"German, DMY", "'German, DMY'"),
            (b"15.03.0044 BC", b"German, DMY", "'German, DMY'"),
        ):
            self.fails(
                f"cannot parse date value {text.decode()!r}:"
                f" the session's DateStyle is {shown}" + only,
                1082, text, DateStyle=style,
            )
        self.fails("cannot parse date value 'junk'", 1082, b"junk")
        self.fails(
            "cannot parse date value 'junk'", 1082, b"junk", DateStyle=b"ISO, MDY"
        )

    def test_load_time(self) -> None:
        eq = self.assertEqual
        eq(load(1083, b"00:00:00"), dt.time(0, 0))
        eq(load(1083, b"23:59:59.999999"), dt.time(23, 59, 59, 999999))
        eq(load(1083, b"12:34:56.7"), dt.time(12, 34, 56, 700000))
        eq(load(1083, b"12:34:56.123456"), dt.time(12, 34, 56, 123456))
        eq(load(1083, b"12:34:56.0001"), dt.time(12, 34, 56, 100))
        value = load(1083, b"03:04:05.6", DateStyle=b"German, DMY")
        eq(value, dt.time(3, 4, 5, 600000))
        self.assertIsNone(load(1083, b"00:00:00").tzinfo)
        self.fails("time value '24:00:00'" + RANGE, 1083, b"24:00:00")
        self.fails("cannot parse time value '12:34'", 1083, b"12:34")

    def test_load_timetz(self) -> None:
        eq = self.assertEqual
        eq(load(1266, b"00:00:00+00"), dt.time(0, 0, tzinfo=dt.timezone.utc))
        eq(
            load(1266, b"12:34:56.789+05:30"),
            dt.time(12, 34, 56, 789000, tzinfo=offset(hours=5, minutes=30)),
        )
        eq(load(1266, b"12:00:00-08"), dt.time(12, 0, tzinfo=offset(hours=-8)))
        eq(
            load(1266, b"12:00:00+01:02:03"),
            dt.time(12, 0, tzinfo=offset(hours=1, minutes=2, seconds=3)),
        )
        eq(
            load(1266, b"23:59:59.999999-15:59"),
            dt.time(23, 59, 59, 999999, tzinfo=offset(hours=-15, minutes=-59)),
        )
        eq(
            load(1266, b"12:00:00+15:59:59").utcoffset(),
            dt.timedelta(hours=15, minutes=59, seconds=59),
        )
        eq(load(1266, b"12:00:00-00:00:30").utcoffset(), dt.timedelta(seconds=-30))
        eq(load(1266, b"12:00:00-08").utcoffset(), dt.timedelta(hours=-8))
        self.fails("timetz value '24:00:00-15:59'" + RANGE, 1266, b"24:00:00-15:59")
        self.fails("cannot parse timetz value '12:00:00'", 1266, b"12:00:00")

    def test_registration(self) -> None:
        m = adapt.AdaptersMap()
        module.register_default_adapters(m)
        same = self.assertIs
        same(m.get_dumper(dt.date), module.DateDumper)
        same(m.get_dumper(dt.time), module.TimeDumper)
        same(m.get_loader(1082), module.DateLoader)
        same(m.get_loader(1083), module.TimeLoader)
        same(m.get_loader(1266), module.TimetzLoader)
        self.assertIsNone(m.get_loader(1114))
