"""Tests of the global adapters map (stuntgres/_defaults.py); no database."""
from __future__ import annotations

import datetime as dt
import decimal
import unittest
import uuid

from stuntgres import _defaults, adapt
from stuntgres._transformer import Transformer
from stuntgres.types import array
from stuntgres.types.json import Json, Jsonb
from tests.adapt_util import FakeConnection

DUMPERS = {
    bool: "BoolDumper", int: "IntDumper", float: "FloatDumper",
    decimal.Decimal: "DecimalDumper", str: "StrDumper", bytes: "BytesDumper",
    bytearray: "BytesDumper", memoryview: "BytesDumper", dt.date: "DateDumper",
    dt.time: "TimeDumper", dt.datetime: "DatetimeDumper",
    dt.timedelta: "TimedeltaDumper", uuid.UUID: "UUIDDumper", Json: "JsonDumper",
    Jsonb: "JsonbDumper", list: "ListDumper",
}
LOADERS = {
    0: "TextLoader", 16: "BoolLoader", 17: "ByteaLoader", 19: "TextLoader",
    20: "IntLoader", 21: "IntLoader", 23: "IntLoader", 25: "TextLoader",
    26: "IntLoader", 114: "JsonLoader", 700: "FloatLoader", 701: "FloatLoader",
    705: "TextLoader", 1042: "TextLoader", 1043: "TextLoader", 1082: "DateLoader",
    1083: "TimeLoader", 1114: "TimestampLoader", 1184: "TimestamptzLoader",
    1186: "IntervalLoader", 1266: "TimetzLoader", 1700: "NumericLoader",
    2950: "UUIDLoader", 3802: "JsonbLoader",
}
ARRAYS = {
    16: 1000, 17: 1001, 19: 1003, 20: 1016, 21: 1005, 23: 1007, 25: 1009, 26: 1028,
    114: 199, 700: 1021, 701: 1022, 1042: 1014, 1043: 1015, 1082: 1182, 1083: 1183,
    1114: 1115, 1184: 1185, 1186: 1187, 1266: 1270, 1700: 1231, 2950: 2951,
    3802: 3807,
}


class DefaultsTest(unittest.TestCase):
    """What the global map holds once every type module is registered."""

    def test_global_map(self) -> None:
        self.assertIsInstance(_defaults.adapters, adapt.AdaptersMap)
        self.assertIs(adapt.context_adapters(None), _defaults.adapters)

    def test_dumpers(self) -> None:
        m = _defaults.adapters
        for cls, name in DUMPERS.items():
            self.assertEqual(m.get_dumper(cls).__name__, name, cls)
        self.assertEqual(len(m._dumpers), len(DUMPERS))
        self.assertTrue(all(fmt == 0 for _, fmt in m._dumpers))

    def test_loaders(self) -> None:
        m = _defaults.adapters
        for oid, name in LOADERS.items():
            self.assertEqual(m.get_loader(oid).__name__, name, oid)
        for oid, array_oid in ARRAYS.items():
            cls = m.get_loader(array_oid)
            self.assertTrue(issubclass(cls, array.ArrayLoader), array_oid)
            self.assertEqual((cls.base_oid, cls.delimiter), (oid, ","))
            self.assertEqual(m.get_array_oid(oid), array_oid)
        self.assertEqual(len(m._loaders), len(LOADERS) + len(ARRAYS))
        self.assertEqual(len(m._array_oids), len(ARRAYS))
        self.assertIsNone(m.get_loader(600))

    def test_every_python_type_dumps(self) -> None:
        tz = dt.timezone(dt.timedelta(hours=5, minutes=30))
        params = [
            None, True, 1, 2**40, 2**70, 1.5, decimal.Decimal("1.50"), "x", b"\x00",
            bytearray(b"a"), memoryview(b"b"), dt.date(2000, 1, 2), dt.time(3, 4, 5),
            dt.time(3, 4, 5, tzinfo=tz), dt.datetime(2000, 1, 2, 3, 4, 5),
            dt.datetime(2000, 1, 2, 3, 4, 5, tzinfo=tz), dt.timedelta(days=1),
            uuid.UUID(int=5), Json({"a": 1}), Jsonb([1]), [1, None], [[1.5]], ["a"],
            [], [dt.date(2000, 1, 2)], [uuid.UUID(int=5)], [Jsonb(1)],
            [dt.datetime(2000, 1, 2, tzinfo=tz)], [dt.timedelta(seconds=1)],
        ]
        values, oids = Transformer().dump_sequence(params)
        self.assertEqual(
            oids,
            [
                0, 16, 23, 20, 1700, 701, 1700, 0, 17, 17, 17, 1082, 1083, 1266, 1114,
                1184, 1186, 2950, 114, 3802, 1007, 1022, 0, 0, 1182, 2951, 3807, 1185,
                1187,
            ],
        )
        self.assertEqual(
            values,
            [
                None, b"t", b"1", b"1099511627776", b"1180591620717411303424", b"1.5",
                b"1.50", b"x", b"\\x00", b"\\x61", b"\\x62", b"2000-01-02",
                b"03:04:05", b"03:04:05+05:30", b"2000-01-02 03:04:05",
                b"2000-01-02 03:04:05+05:30", b"+1 days +0 seconds +0 microseconds",
                b"00000000-0000-0000-0000-000000000005", b'{"a": 1}', b"[1]",
                b'{"1",NULL}', b'{{"1.5"}}', b'{"a"}', b"{}", b'{"2000-01-02"}',
                b'{"00000000-0000-0000-0000-000000000005"}', b'{"1"}',
                b'{"2000-01-02 00:00:00+05:30"}',
                b'{"+0 days +1 seconds +0 microseconds"}',
            ],
        )

    def test_every_core_type_loads(self) -> None:
        tx = Transformer()
        cells = {
            16: b"t", 17: b"\\x00ff", 19: b"n", 20: b"5", 21: b"5", 23: b"5",
            25: b"x", 26: b"5", 114: b"[1]", 700: b"1.5", 701: b"1.5", 1042: b"x ",
            1043: b"x", 1082: b"2000-01-02", 1083: b"03:04:05",
            1114: b"2000-01-02 03:04:05", 1184: b"2000-01-02 03:04:05+00",
            1186: b"1 day", 1266: b"03:04:05+00", 1700: b"1.50",
            2950: b"00000000-0000-0000-0000-000000000005", 3802: b"[1]", 600: b"(1,2)",
        }
        utc = dt.timezone.utc
        expected = {
            16: True, 17: b"\x00\xff", 19: "n", 20: 5, 21: 5, 23: 5, 25: "x", 26: 5,
            114: [1], 700: 1.5, 701: 1.5, 1042: "x ", 1043: "x",
            1082: dt.date(2000, 1, 2), 1083: dt.time(3, 4, 5),
            1114: dt.datetime(2000, 1, 2, 3, 4, 5),
            1184: dt.datetime(2000, 1, 2, 3, 4, 5, tzinfo=utc),
            1186: dt.timedelta(days=1), 1266: dt.time(3, 4, 5, tzinfo=utc),
            1700: decimal.Decimal("1.50"), 2950: uuid.UUID(int=5), 3802: [1],
            600: "(1,2)",
        }
        for oid, data in cells.items():
            self.assertEqual(tx.get_loader(oid).load(data), expected[oid], oid)
        self.assertEqual(
            tx.get_loader(1185).load(b'{"2000-01-02 03:04:05+00",NULL}'),
            [dt.datetime(2000, 1, 2, 3, 4, 5, tzinfo=utc), None],
        )
        self.assertEqual(
            tx.get_loader(3807).load(b'{"{\\"a\\": 1}","null",NULL}'),
            [{"a": 1}, None, None],
        )
        self.assertEqual(tx.get_loader(1017).load(b'{"(1,2)"}'), '{"(1,2)"}')

    def test_connection_map_is_a_copy(self) -> None:
        conn = FakeConnection()
        conn.adapters.register_loader(600, adapt.Loader)
        self.assertIs(conn.adapters.get_loader(600), adapt.Loader)
        self.assertIsNone(_defaults.adapters.get_loader(600))
        self.assertEqual(conn.adapters.get_loader(23).__name__, "IntLoader")
