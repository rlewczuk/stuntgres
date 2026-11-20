"""Tests of stuntgres/types/timestamp.py; no database."""
from __future__ import annotations

import datetime as dt
import unittest
import zoneinfo
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres._transformer import Transformer
from stuntgres.types import timestamp as module
from tests.adapt_util import FakeConnection, FakePGconn

RANGE = " is out of the range Python can represent"
UTC = dt.timezone.utc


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


def have_zone(name: str) -> bool:
    """Tell whether this Python has the time zone database entry."""
    try:
        zoneinfo.ZoneInfo(name)
    except (KeyError, ValueError, OSError):
        return False
    return True


class TimestampTest(unittest.TestCase):
    """datetime parameters and the timestamp type."""

    def fails(self, message: str, oid: int, data: bytes, **parameters: bytes) -> None:
        with self.assertRaises(e.DataError) as caught:
            load(oid, data, **parameters)
        self.assertEqual(str(caught.exception), message)

    def test_dump_naive(self) -> None:
        eq = self.assertEqual
        eq(
            dump(dt.datetime(2000, 1, 2, 3, 4, 5, 6)),
            (b"2000-01-02 03:04:05.000006", 1114),
        )
        eq(dump(dt.datetime(2000, 1, 2, 3, 4, 5)), (b"2000-01-02 03:04:05", 1114))
        eq(dump(dt.datetime(1, 1, 1)), (b"0001-01-01 00:00:00", 1114))
        eq(dump(dt.datetime(99, 7, 4, 1, 2, 3)), (b"0099-07-04 01:02:03", 1114))
        eq(
            dump(dt.datetime(9999, 12, 31, 23, 59, 59, 999999)),
            (b"9999-12-31 23:59:59.999999", 1114),
        )

    def test_dump_aware(self) -> None:
        eq = self.assertEqual
        tz = offset(hours=5, minutes=30)
        eq(
            dump(dt.datetime(2000, 1, 2, 3, 4, 5, 6, tzinfo=tz)),
            (b"2000-01-02 03:04:05.000006+05:30", 1184),
        )
        eq(
            dump(dt.datetime(2000, 1, 2, 3, 4, 5, tzinfo=UTC)),
            (b"2000-01-02 03:04:05+00:00", 1184),
        )
        eq(
            dump(dt.datetime(2000, 1, 2, 3, 4, 5, tzinfo=offset(hours=-8))),
            (b"2000-01-02 03:04:05-08:00", 1184),
        )
        tz = offset(hours=1, minutes=2, seconds=3)
        eq(
            dump(dt.datetime(2000, 1, 2, 3, 4, 5, tzinfo=tz)),
            (b"2000-01-02 03:04:05+01:02:03", 1184),
        )

    def test_load_timestamp(self) -> None:
        eq = self.assertEqual
        eq(load(1114, b"2000-01-01 00:00:00"), dt.datetime(2000, 1, 1))
        eq(
            load(1114, b"2000-01-01 12:34:56.123456"),
            dt.datetime(2000, 1, 1, 12, 34, 56, 123456),
        )
        eq(
            load(1114, b"2000-01-01 12:34:56.5"),
            dt.datetime(2000, 1, 1, 12, 34, 56, 500000),
        )
        eq(
            load(1114, b"2000-01-01 12:34:56.0001"),
            dt.datetime(2000, 1, 1, 12, 34, 56, 100),
        )
        eq(load(1114, b"0001-01-01 00:00:00"), dt.datetime(1, 1, 1))
        eq(load(1114, b"0099-07-04 01:02:03"), dt.datetime(99, 7, 4, 1, 2, 3))
        eq(
            load(1114, b"9999-12-31 23:59:59.999999"),
            dt.datetime(9999, 12, 31, 23, 59, 59, 999999),
        )
        self.assertIsNone(load(1114, b"2000-01-01 00:00:00").tzinfo)

    def test_load_timestamp_errors(self) -> None:
        for text in (
            b"infinity", b"-infinity", b"0001-12-31 23:59:59 BC",
            b"4713-11-24 00:00:00 BC", b"10000-01-01 00:00:00",
            b"294276-12-31 23:59:59.999999",
        ):
            self.fails(f"timestamp value {text.decode()!r}" + RANGE, 1114, text)
        only = ", only ISO is supported"
        for text, style in (
            (b"01/02/2000 03:04:05.6", b"SQL, MDY"),
            (b"Sun Jan 02 03:04:05.6 2000", b"Postgres, MDY"),
            (b"02.01.2000 03:04:05.6", b"German, DMY"),
        ):
            self.fails(
                f"cannot parse timestamp value {text.decode()!r}: the session's"
                f" DateStyle is {style.decode()!r}" + only,
                1114, text, DateStyle=style,
            )
        self.fails("cannot parse timestamp value '2000-01-01'", 1114, b"2000-01-01")


class TimestamptzTest(unittest.TestCase):
    """The timestamptz type and the session's time zone."""

    def fails(self, message: str, data: bytes, **parameters: bytes) -> None:
        with self.assertRaises(e.DataError) as caught:
            load(1184, data, **parameters)
        self.assertEqual(str(caught.exception), message)

    def test_without_session_zone(self) -> None:
        eq = self.assertEqual
        value = load(1184, b"2000-01-01 00:00:00+00")
        eq(value, dt.datetime(2000, 1, 1, tzinfo=UTC))
        self.assertIs(value.tzinfo, UTC)
        value = load(1184, b"2000-07-01 18:04:56.123456+05:30")
        eq(value, dt.datetime(2000, 7, 1, 12, 34, 56, 123456, tzinfo=UTC))
        eq(value.utcoffset(), dt.timedelta(hours=5, minutes=30))
        eq((value.hour, value.minute, value.microsecond), (18, 4, 123456))
        value = load(1184, b"1899-12-31 20:29:08-03:30:52")
        eq(value, dt.datetime(1900, 1, 1, tzinfo=UTC))
        eq(value.utcoffset(), -dt.timedelta(hours=3, minutes=30, seconds=52))
        value = load(1184, b"1999-12-31 12:00:00-12")
        eq(value, dt.datetime(2000, 1, 1, tzinfo=UTC))
        eq(load(1184, b"0001-01-01 00:00:00+00"), dt.datetime(1, 1, 1, tzinfo=UTC))
        eq(
            load(1184, b"9999-12-31 23:59:59.999999+00"),
            dt.datetime(9999, 12, 31, 23, 59, 59, 999999, tzinfo=UTC),
        )
        value = load(1184, b"0001-01-01 00:19:32+00:19:32")
        eq(value.utcoffset(), dt.timedelta(minutes=19, seconds=32))
        eq((value.year, value.hour, value.minute, value.second), (1, 0, 19, 32))

    def test_zone_python_does_not_know(self) -> None:
        for name in (b"<+0530>-5:30", b"<+03>-03", b"-03:30", b"No/Such_Zone", b""):
            value = load(1184, b"2000-01-01 05:30:00+05:30", TimeZone=name)
            self.assertEqual(value, dt.datetime(2000, 1, 1, tzinfo=UTC))
            self.assertEqual(value.tzinfo, offset(hours=5, minutes=30))
        self.assertIsNone(module.session_zone(None))
        self.assertIsNone(module.session_zone(b"\xff"))
        self.assertIsNone(module.session_zone(b"../etc/passwd"))

    def test_session_zone(self) -> None:
        if not have_zone("Europe/Warsaw"):
            self.skipTest("this Python has no time zone database")
        eq = self.assertEqual
        warsaw = zoneinfo.ZoneInfo("Europe/Warsaw")
        self.assertIs(module.session_zone(b"Europe/Warsaw"), warsaw)
        value = load(1184, b"2000-07-01 14:34:56.123456+02", TimeZone=b"Europe/Warsaw")
        eq(value, dt.datetime(2000, 7, 1, 12, 34, 56, 123456, tzinfo=UTC))
        self.assertIs(value.tzinfo, warsaw)
        eq((value.hour, value.utcoffset()), (14, dt.timedelta(hours=2)))
        value = load(1184, b"2000-01-01 01:00:00+01", TimeZone=b"Europe/Warsaw")
        eq(value, dt.datetime(2000, 1, 1, tzinfo=UTC))
        self.assertIs(value.tzinfo, warsaw)
        value = load(1184, b"1900-01-01 01:24:00+01:24", TimeZone=b"Europe/Warsaw")
        eq(value, dt.datetime(1900, 1, 1, tzinfo=UTC))
        self.assertIs(value.tzinfo, warsaw)

    def test_repeated_hour_sets_fold(self) -> None:
        if not have_zone("Europe/Warsaw"):
            self.skipTest("this Python has no time zone database")
        eq = self.assertEqual
        first = load(1184, b"2021-10-31 02:30:00+02", TimeZone=b"Europe/Warsaw")
        second = load(1184, b"2021-10-31 02:30:00+01", TimeZone=b"Europe/Warsaw")
        eq((first.fold, first.utcoffset()), (0, dt.timedelta(hours=2)))
        eq((second.fold, second.utcoffset()), (1, dt.timedelta(hours=1)))
        eq(first.astimezone(UTC), dt.datetime(2021, 10, 31, 0, 30, tzinfo=UTC))
        eq(second.astimezone(UTC), dt.datetime(2021, 10, 31, 1, 30, tzinfo=UTC))
        self.assertIsInstance(second.tzinfo, zoneinfo.ZoneInfo)

    def test_offset_python_disagrees_with(self) -> None:
        if not have_zone("Europe/Warsaw"):
            self.skipTest("this Python has no time zone database")
        value = load(1184, b"2000-07-01 13:00:00+01", TimeZone=b"Europe/Warsaw")
        self.assertEqual(value, dt.datetime(2000, 7, 1, 12, tzinfo=UTC))
        self.assertEqual(value.tzinfo, offset(hours=1))

    def test_out_of_range(self) -> None:
        for text in (
            b"infinity", b"-infinity", b"0001-12-31 23:59:59+00 BC",
            b"0001-12-31 20:29:08-03:30:52 BC", b"4714-11-24 00:00:00+00 BC",
            b"10000-01-01 05:29:59.999999+05:30", b"294276-12-31 23:59:59.999999+00",
        ):
            self.fails(f"timestamptz value {text.decode()!r}" + RANGE, text)

    def test_other_styles(self) -> None:
        only = ", only ISO is supported"
        for text, style in (
            (b"01/02/2000 03:04:05.6 UTC", b"SQL, MDY"),
            (b"Sun Jan 02 03:04:05.6 2000 UTC", b"Postgres, MDY"),
            (b"02.01.2000 03:04:05.6 UTC", b"German, DMY"),
        ):
            self.fails(
                f"cannot parse timestamptz value {text.decode()!r}: the session's"
                f" DateStyle is {style.decode()!r}" + only,
                text, DateStyle=style,
            )
        self.fails(
            "cannot parse timestamptz value '2000-01-01 00:00:00'",
            b"2000-01-01 00:00:00",
        )

    def test_registration(self) -> None:
        m = adapt.AdaptersMap()
        module.register_default_adapters(m)
        self.assertIs(m.get_dumper(dt.datetime), module.DatetimeDumper)
        self.assertIs(m.get_loader(1114), module.TimestampLoader)
        self.assertIs(m.get_loader(1184), module.TimestamptzLoader)
        self.assertIsNone(m.get_loader(1186))
