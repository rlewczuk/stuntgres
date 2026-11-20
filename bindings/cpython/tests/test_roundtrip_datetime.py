"""Round trips of date, time, timetz, timestamp, timestamptz and interval."""
from __future__ import annotations

import datetime as dt
import zoneinfo

from stuntgres import errors as e
from tests.adapt_db import AdaptTestCase

RANGE = " is out of the range Python can represent"
UTC = dt.timezone.utc
TZ530 = dt.timezone(dt.timedelta(hours=5, minutes=30))
TD = dt.timedelta


class DateTimeRoundTripTest(AdaptTestCase):
    """Columns of every date and time type, and the session settings."""

    def test_columns(self) -> None:
        self.query(
            "create table t (d date, tm time, tmz timetz, ts timestamp,"
            " tsz timestamptz, iv interval)"
        )
        row = (
            dt.date(2000, 1, 2), dt.time(3, 4, 5, 6), dt.time(3, 4, 5, tzinfo=TZ530),
            dt.datetime(2000, 1, 2, 3, 4, 5, 6),
            dt.datetime(2000, 1, 2, 3, 4, 5, 6, tzinfo=TZ530),
            TD(days=1, seconds=2, microseconds=3),
        )
        self.query("insert into t values (%s, %s, %s, %s, %s, %s)", row)
        got = self.one("select * from t")
        self.assertEqual(got, row)
        self.assertEqual(self.oids, [1082, 1083, 1266, 1114, 1184, 1186])
        self.assertEqual(got[2].utcoffset(), TD(hours=5, minutes=30))
        self.assertEqual(got[4].utcoffset(), TD(0))
        self.assertEqual((got[4].day, got[4].hour, got[4].minute), (1, 21, 34))
        zone = self.pgconn.parameter_status(b"TimeZone")
        assert zone is not None
        self.assertEqual(str(got[4].tzinfo), zone.decode())
        self.assertEqual(self.query("select * from t where tsz = %s", (row[4],)), [got])

    def test_parameter_types(self) -> None:
        params = (
            dt.date(2000, 1, 2), dt.time(3, 4, 5), dt.time(3, 4, 5, tzinfo=UTC),
            dt.datetime(2000, 1, 2), dt.datetime(2000, 1, 2, tzinfo=UTC), TD(1),
        )
        self.query("select %s, %s, %s, %s, %s, %s", params)
        self.assertEqual(self.oids, [1082, 1083, 1266, 1114, 1184, 1186])

    def test_expressions(self) -> None:
        eq = self.assertEqual
        day = dt.date(2000, 1, 2)
        row = self.one("select %s + 1, %s - date '2000-01-01'", (day, day))
        eq(row, (dt.date(2000, 1, 3), 1))
        row = self.one("select %s + interval '1 day'", (day,))
        eq(row, (dt.datetime(2000, 1, 3),))
        stamp = dt.datetime(2000, 1, 2, 3, 4, 5, 6)
        row = self.one("select %s + interval '1 day', %s::date", (stamp, stamp))
        eq(row, (dt.datetime(2000, 1, 3, 3, 4, 5, 6), day))
        aware = stamp.replace(tzinfo=TZ530)
        row = self.one("select %s at time zone 'UTC'", (aware,))
        eq(row, (dt.datetime(2000, 1, 1, 21, 34, 5, 6),))
        params = (TD(days=1, seconds=2), TD(hours=36))
        row = self.one("select %s * 2, date '2000-01-01' + %s", params)
        eq(row, (TD(days=2, seconds=4), dt.datetime(2000, 1, 2, 12)))
        row = self.one("select %s + interval '1 hour'", (dt.time(3, 4, 5, 6),))
        eq(row, (dt.time(4, 4, 5, 6),))

    def test_limits(self) -> None:
        eq = self.assertEqual
        row = (
            dt.date(1, 1, 1), dt.date(9999, 12, 31), dt.time(0, 0),
            dt.time(23, 59, 59, 999999), dt.datetime(1, 1, 1),
            dt.datetime(9999, 12, 31, 23, 59, 59, 999999),
            dt.datetime(1, 1, 1, tzinfo=UTC),
            dt.datetime(9999, 12, 31, 23, 59, 59, 999999, tzinfo=UTC),
            TD.max, TD.min, TD(microseconds=-1),
        )
        eq(self.one("select " + ", ".join(["%s"] * len(row)), row), row)
        got = self.one("select '0099-07-04'::date, '0099-07-04 01:02:03'::timestamp")
        eq(got, (dt.date(99, 7, 4), dt.datetime(99, 7, 4, 1, 2, 3)))

    def test_values_python_cannot_represent(self) -> None:
        for kind, text in (
            ("date", "infinity"), ("date", "-infinity"), ("date", "0044-03-15 BC"),
            ("date", "10000-01-01"), ("time", "24:00:00"),
            ("timetz", "24:00:00-15:59"), ("timestamp", "infinity"),
            ("timestamp", "0001-12-31 23:59:59 BC"),
            ("timestamp", "10000-01-01 00:00:00"), ("timestamptz", "-infinity"),
            ("timestamptz", "10000-01-01 00:00:00+00"),
            ("timestamptz", "0001-12-31 23:59:59+00 BC"), ("interval", "infinity"),
            ("interval", "178000000 years"), ("interval", "1000000000 days"),
        ):
            self.fails(
                e.DataError,
                f"{kind} value {text!r}" + RANGE,
                f"select '{text}'::{kind}",
            )
        self.assertEqual(self.one("select 1"), (1,))

    def test_session_time_zone(self) -> None:
        eq = self.assertEqual
        self.query("set timezone = 'Europe/Warsaw'")
        row = self.one(
            "select '2021-07-01 10:00:00+00'::timestamptz,"
            " '2021-10-31 00:30:00+00'::timestamptz,"
            " '2021-10-31 01:30:00+00'::timestamptz,"
            " '1900-01-01 00:00:00+00'::timestamptz"
        )
        instants = [
            dt.datetime(2021, 7, 1, 10, tzinfo=UTC),
            dt.datetime(2021, 10, 31, 0, 30, tzinfo=UTC),
            dt.datetime(2021, 10, 31, 1, 30, tzinfo=UTC),
            dt.datetime(1900, 1, 1, tzinfo=UTC),
        ]
        eq([v.astimezone(UTC) for v in row], instants)
        eq([(v.hour, v.minute) for v in row], [(12, 0), (2, 30), (2, 30), (1, 24)])
        offsets = ["2:00:00", "2:00:00", "1:00:00", "1:24:00"]
        eq([str(v.utcoffset()) for v in row], offsets)
        try:
            zoneinfo.ZoneInfo("Europe/Warsaw")
        except (KeyError, ValueError, OSError):
            names = ["UTC+02:00", "UTC+02:00", "UTC+01:00", "UTC+01:24"]
            folds = [0, 0, 0, 0]
        else:
            names = ["Europe/Warsaw"] * 4
            folds = [0, 0, 1, 0]
        eq([str(v.tzinfo) for v in row], names)
        eq([v.fold for v in row], folds)
        query = "select %s = '2021-10-31 01:30:00+00'::timestamptz"
        eq(self.one(query, (row[2],)), (True,))

    def test_time_zone_python_does_not_know(self) -> None:
        eq = self.assertEqual
        self.query("set timezone = '<+0530>-5:30'")
        value = self.one("select '2021-07-01 10:00:00+00'::timestamptz")[0]
        eq(value, dt.datetime(2021, 7, 1, 15, 30, tzinfo=TZ530))
        eq(str(value.tzinfo), "UTC+05:30")
        eq(self.one("select '12:00:00+00'::timetz"), (dt.time(12, 0, tzinfo=UTC),))

    def test_time_zone_moves_value_out_of_range(self) -> None:
        eq = self.assertEqual
        self.query("set timezone = 'Asia/Kolkata'")
        self.fails(
            e.DataError,
            "timestamptz value '10000-01-01 05:29:59.999999+05:30'" + RANGE,
            "select '9999-12-31 23:59:59.999999+00'::timestamptz",
        )
        value = self.one("select '1900-01-01 00:00:00+00'::timestamptz")[0]
        eq((value.hour, value.minute, value.second), (5, 21, 10))
        eq(value.utcoffset(), TD(hours=5, minutes=21, seconds=10))

    def test_date_style(self) -> None:
        eq = self.assertEqual
        self.query("set datestyle = 'German'")
        only = ": the session's DateStyle is 'German, DMY', only ISO is supported"
        self.fails(
            e.DataError,
            "cannot parse date value '02.01.2000'" + only,
            "select '2000-01-02'::date",
        )
        self.fails(
            e.DataError,
            "cannot parse timestamp value '02.01.2000 03:04:05'" + only,
            "select '2000-01-02 03:04:05'::timestamp",
        )
        self.fails(
            e.DataError,
            "cannot parse timestamptz value '02.01.2000 03:04:05 UTC'" + only,
            "select '2000-01-02 03:04:05+00'::timestamptz",
        )
        row = self.one("select '03:04:05.6'::time, '03:04:05.6+01'::timetz")
        plus1 = dt.timezone(TD(hours=1))
        eq(row, (dt.time(3, 4, 5, 600000), dt.time(3, 4, 5, 600000, tzinfo=plus1)))
        day, stamp = dt.date(2000, 1, 2), dt.datetime(2000, 1, 2, 3, 4, 5)
        query = "select %s::text, %s = '2000-01-02 03:04:05'::timestamp"
        eq(self.one(query, (day, stamp)), ("02.01.2000", True))

    def test_dumps_are_read_alike_in_every_date_style(self) -> None:
        query = (
            "select to_char(%s, 'YYYY-MM-DD'),"
            " to_char(%s, 'YYYY-MM-DD HH24:MI:SS.US')"
        )
        params = (dt.date(99, 1, 2), dt.datetime(2000, 1, 2, 3, 4, 5, 6))
        for style in ("SQL, DMY", "Postgres, MDY", "German", "ISO, DMY"):
            self.query(f"set datestyle = '{style}'")
            row = self.one(query, params)
            self.assertEqual(row, ("0099-01-02", "2000-01-02 03:04:05.000006"), style)
        row = self.one("select '2000-01-02'::date, '2000-01-02 03:04:05'::timestamp")
        self.assertEqual(row, (dt.date(2000, 1, 2), dt.datetime(2000, 1, 2, 3, 4, 5)))

    def test_interval_style(self) -> None:
        eq = self.assertEqual
        values = (
            TD(days=1, seconds=2, microseconds=3), TD(microseconds=-1),
            TD(days=-1, seconds=5), TD(minutes=-90),
        )
        query = (
            "select %s = interval '1 day 2 seconds 3 microseconds',"
            " %s = interval '-1 microseconds', %s = interval '-1 day +5 seconds',"
            " %s = interval '-90 minutes'"
        )
        for style in ("sql_standard", "postgres_verbose", "iso_8601", "postgres"):
            self.query(f"set intervalstyle = '{style}'")
            eq(self.one(query, values), (True, True, True, True), style)
        self.query("set intervalstyle = 'iso_8601'")
        self.fails(
            e.DataError,
            "cannot parse interval value 'P1D': the session's IntervalStyle is"
            " 'iso_8601', only postgres is supported",
            "select '1 day'::interval",
        )

    def test_interval_months_and_years(self) -> None:
        row = self.one(
            "select '1 year 2 mons 3 days 04:05:06.789'::interval,"
            " '-1 mons +1 day'::interval, '14 mons'::interval,"
            " '1.5 days'::interval, '1 week'::interval"
        )
        clock = TD(hours=4, minutes=5, seconds=6, microseconds=789000)
        expected = (
            TD(days=428) + clock, TD(days=-29), TD(days=425), TD(hours=36),
            TD(days=7),
        )
        self.assertEqual(row, expected)
