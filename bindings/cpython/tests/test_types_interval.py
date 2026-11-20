"""Tests of stuntgres/types/interval.py; no database."""
from __future__ import annotations

import datetime as dt
import unittest
from typing import Any

from stuntgres import adapt
from stuntgres import errors as e
from stuntgres._transformer import Transformer
from stuntgres.types import interval as module
from tests.adapt_util import FakeConnection, FakePGconn

RANGE = " is out of the range Python can represent"
TD = dt.timedelta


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


def load(data: bytes, **parameters: bytes) -> Any:
    """Load one interval value."""
    return make(**parameters).get_loader(1186).load(data)


class IntervalTest(unittest.TestCase):
    """timedelta parameters and the interval type."""

    def fails(self, message: str, data: bytes, **parameters: bytes) -> None:
        with self.assertRaises(e.DataError) as caught:
            load(data, **parameters)
        self.assertEqual(str(caught.exception), message)

    def test_dump(self) -> None:
        eq = self.assertEqual
        eq(
            dump(TD(days=1, seconds=2, microseconds=3)),
            (b"+1 days +2 seconds +3 microseconds", 1186),
        )
        eq(dump(TD(0)), (b"+0 days +0 seconds +0 microseconds", 1186))
        eq(
            dump(TD(microseconds=-1)),
            (b"-1 days +86399 seconds +999999 microseconds", 1186),
        )
        eq(dump(TD(days=-1, seconds=5)), (b"-1 days +5 seconds +0 microseconds", 1186))
        eq(dump(TD(hours=36)), (b"+1 days +43200 seconds +0 microseconds", 1186))
        eq(dump(TD(minutes=-90)), (b"-1 days +81000 seconds +0 microseconds", 1186))
        eq(
            dump(TD.max),
            (b"+999999999 days +86399 seconds +999999 microseconds", 1186),
        )
        eq(dump(TD.min), (b"-999999999 days +0 seconds +0 microseconds", 1186))

    def test_load(self) -> None:
        eq = self.assertEqual
        eq(load(b"00:00:00"), TD(0))
        eq(load(b"1 day"), TD(days=1))
        eq(load(b"2 days"), TD(days=2))
        eq(load(b"-1 days"), TD(days=-1))
        eq(load(b"7 days"), TD(days=7))
        eq(load(b"00:00:01"), TD(seconds=1))
        eq(load(b"-00:00:01"), TD(seconds=-1))
        eq(load(b"01:00:00"), TD(hours=1))
        eq(load(b"100:00:00"), TD(hours=100))
        eq(load(b"00:00:00.000001"), TD(microseconds=1))
        eq(load(b"-00:00:00.000001"), TD(microseconds=-1))
        eq(load(b"1 day 00:00:00.5"), TD(days=1, microseconds=500000))
        eq(load(b"1 day 12:00:00"), TD(days=1, hours=12))
        eq(load(b"1 day -00:00:01"), TD(days=1, seconds=-1))
        eq(load(b"3 days -04:05:06"), TD(days=3, hours=-4, minutes=-5, seconds=-6))
        eq(load(b"999999999 days"), TD(days=999999999))
        eq(load(b"-999999999 days"), TD(days=-999999999))
        eq(
            load(b"2562047788:00:54.775807"),
            TD(hours=2562047788, seconds=54, microseconds=775807),
        )
        eq(load(b"1 day", IntervalStyle=b"postgres"), TD(days=1))
        self.assertIs(type(load(b"1 day")), TD)

    def test_load_months_and_years(self) -> None:
        eq = self.assertEqual
        eq(load(b"1 year"), TD(days=365))
        eq(load(b"2 years"), TD(days=730))
        eq(load(b"-1 years"), TD(days=-365))
        eq(load(b"1 mon"), TD(days=30))
        eq(load(b"2 mons"), TD(days=60))
        eq(load(b"11 mons"), TD(days=330))
        eq(load(b"-10 mons"), TD(days=-300))
        eq(load(b"1 year 2 mons"), TD(days=425))
        eq(load(b"1 mon 1 day"), TD(days=31))
        eq(load(b"-1 mons +1 day"), TD(days=-29))
        eq(load(b"1 mon -1 days +00:00:01"), TD(days=29, seconds=1))
        eq(
            load(b"1 year 2 mons 3 days 04:05:06.789"),
            TD(days=428, hours=4, minutes=5, seconds=6, microseconds=789000),
        )
        eq(
            load(b"-1 years -2 mons -3 days -04:05:06.789"),
            -TD(days=428, hours=4, minutes=5, seconds=6, microseconds=789000),
        )

    def test_out_of_range(self) -> None:
        for text in (
            b"infinity", b"-infinity", b"1000000000 days", b"-1000000000 days",
            b"178000000 years", b"-178000000 years",
        ):
            self.fails(f"interval value {text.decode()!r}" + RANGE, text)

    def test_other_styles(self) -> None:
        only = ", only postgres is supported"
        for text, style in (
            (b"+1-2 +3 +4:05:06.789", b"sql_standard"),
            (b"0", b"sql_standard"),
            (b"0-1", b"sql_standard"),
            (b"2 0:00:00", b"sql_standard"),
            (b"@ 1 year 2 mons 3 days 4 hours 5 mins 6.789 secs", b"postgres_verbose"),
            (b"@ 0", b"postgres_verbose"),
            (b"P1Y2M3DT4H5M6.789S", b"iso_8601"),
            (b"PT0S", b"iso_8601"),
        ):
            self.fails(
                f"cannot parse interval value {text.decode()!r}: the session's"
                f" IntervalStyle is {style.decode()!r}" + only,
                text, IntervalStyle=style,
            )
        self.fails("cannot parse interval value ''", b"")
        self.fails("cannot parse interval value 'junk'", b"junk")

    def test_sql_standard_clock_values_parse(self) -> None:
        eq = self.assertEqual
        eq(load(b"100:00:00", IntervalStyle=b"sql_standard"), TD(hours=100))
        eq(load(b"0:00:00.000001", IntervalStyle=b"sql_standard"), TD(microseconds=1))
        eq(load(b"-0:00:01", IntervalStyle=b"sql_standard"), TD(seconds=-1))

    def test_registration(self) -> None:
        m = adapt.AdaptersMap()
        module.register_default_adapters(m)
        self.assertIs(m.get_dumper(TD), module.TimedeltaDumper)
        self.assertIs(m.get_loader(1186), module.IntervalLoader)
