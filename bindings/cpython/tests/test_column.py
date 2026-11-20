"""Tests of the column objects of Cursor.description."""
from __future__ import annotations

import unittest
from typing import Any

from stuntgres import dbapi20, pq
from stuntgres._column import Column
from tests import support


class FakeResult:
    """What Column reads of a pq.PGresult: one column."""

    def __init__(self, name: bytes | None, ftype: int, fmod: int, fsize: int) -> None:
        self._column = (name, ftype, fmod, fsize)

    def fname(self, index: int) -> bytes | None:
        return self._column[0]

    def ftype(self, index: int) -> int:
        return self._column[1]

    def fmod(self, index: int) -> int:
        return self._column[2]

    def fsize(self, index: int) -> int:
        return self._column[3]


def column(ftype: int, fmod: int, fsize: int, name: bytes | None = b"c") -> Column:
    result: Any = FakeResult(name, ftype, fmod, fsize)
    return Column(result, 0)


class ColumnUnitTest(unittest.TestCase):
    def test_sequence(self) -> None:
        col = column(1700, 655366, -1, b"price")
        self.assertEqual(len(col), 7)
        self.assertEqual(tuple(col), ("price", 1700, None, None, 10, 2, None))
        self.assertEqual(col[0], "price")
        self.assertEqual(col[1], 1700)
        self.assertEqual(col[-1], None)
        self.assertEqual(col[4:6], (10, 2))
        self.assertEqual(
            (col.name, col.type_code, col.display_size, col.internal_size),
            ("price", 1700, None, None),
        )
        self.assertEqual((col.precision, col.scale, col.null_ok), (10, 2, None))
        with self.assertRaises(IndexError):
            col[7]
        self.assertEqual(repr(col), "<Column 'price', type OID 1700>")
        self.assertEqual(Column.__module__, "stuntgres")

    def test_name(self) -> None:
        self.assertEqual(column(23, -1, 4, None).name, "column_1")
        result: Any = FakeResult(b"za\xbf\xf3\xb3\xe6", 23, -1, 4)
        self.assertEqual(
            Column(result, 0, "iso8859-2").name, "za\u017c\u00f3\u0142\u0107"
        )
        self.assertEqual(
            Column(result, 3, "iso8859-2").name,
            Column(result, 0, "iso8859-2").name,
        )

    def test_type_objects(self) -> None:
        self.assertTrue(column(1043, 14, -1)[1] == dbapi20.STRING)
        self.assertTrue(column(23, -1, 4).type_code == dbapi20.NUMBER)
        self.assertFalse(column(23, -1, 4).type_code == dbapi20.STRING)

    def test_derived_values(self) -> None:
        # (ftype, fmod, fsize) -> (display_size, internal_size, precision, scale)
        cases = {
            (16, -1, 1): (None, 1, None, None),              # bool
            (21, -1, 2): (None, 2, None, None),              # int2
            (23, -1, 4): (None, 4, None, None),              # int4
            (20, -1, 8): (None, 8, None, None),              # int8
            (700, -1, 4): (None, 4, None, None),             # float4
            (701, -1, 8): (None, 8, None, None),             # float8
            (1700, -1, -1): (None, None, None, None),        # numeric
            (1700, 655366, -1): (None, None, 10, 2),         # numeric(10,2)
            (1700, 327684, -1): (None, None, 5, 0),          # numeric(5)
            (1700, 65536504, -1): (None, None, 1000, 500),   # numeric(1000,500)
            (1700, 198658, -1): (None, None, 3, -2),         # numeric(3,-2)
            (25, -1, -1): (None, None, None, None),          # text
            (1043, -1, -1): (None, None, None, None),        # varchar
            (1043, 14, -1): (10, None, None, None),          # varchar(10)
            (1042, 5, -1): (1, None, None, None),            # char
            (1042, 9, -1): (5, None, None, None),            # char(5)
            (19, -1, 64): (None, 64, None, None),            # name
            (17, -1, -1): (None, None, None, None),          # bytea
            (1082, -1, 4): (None, 4, None, None),            # date
            (1083, -1, 8): (None, 8, None, None),            # time
            (1083, 3, 8): (None, 8, 3, None),                # time(3)
            (1266, 0, 12): (None, 12, 0, None),              # timetz(0)
            (1114, 6, 8): (None, 8, 6, None),                # timestamp(6)
            (1184, 4, 8): (None, 8, 4, None),                # timestamptz(4)
            (1186, -1, 16): (None, 16, None, None),          # interval
            (1186, 2147418115, 16): (None, 16, 3, None),     # interval(3)
            (1186, 470351871, 16): (None, 16, None, None),   # interval day to second
            (1186, 268435458, 16): (None, 16, 2, None),      # interval second(2)
            (2950, -1, 16): (None, 16, None, None),          # uuid
            (3802, -1, -1): (None, None, None, None),        # jsonb
            (1015, 14, -1): (None, None, None, None),        # varchar(10)[]
            (1560, 3, -1): (3, None, None, None),            # bit(3)
            (1562, 8, -1): (8, None, None, None),            # varbit(8)
            (1562, -1, -1): (None, None, None, None),        # varbit
        }
        for (ftype, fmod, fsize), expected in cases.items():
            col = column(ftype, fmod, fsize)
            self.assertEqual(tuple(col[2:6]), expected, (ftype, fmod, fsize))
            self.assertIsNone(col.null_ok)


class ColumnTest(support.DatabaseTestCase):
    """The values the fake results above stand for come from the server."""

    def setUp(self) -> None:
        super().setUp()
        self.pgconn = pq.PGconn.connect(self.conninfo.encode())
        self.addCleanup(self.pgconn.finish)
        self.assertEqual(self.pgconn.status, 0, self.pgconn.error_message)

    def columns(self, sql: str) -> list[tuple[Any, ...]]:
        result = self.pgconn.exec_(sql.encode())
        self.assertEqual(result.status, pq.ExecStatus.TUPLES_OK, result.error_message)
        return [tuple(Column(result, i)) for i in range(result.nfields)]

    def test_expressions(self) -> None:
        self.assertEqual(
            self.columns(
                "select 1::int4, 1.5::numeric(10,2), 'a'::varchar(10), 'a'::char(5),"
                " '10:00'::time(3), '1 day'::interval(3), 'a'::text,"
                " '{1}'::int4[] as arr, 1.5::numeric(3,-2),"
                " now()::timestamptz(4) as ts, 1 as \"A b\""
            ),
            [
                ("int4", 23, None, 4, None, None, None),
                ("numeric", 1700, None, None, 10, 2, None),
                ("varchar", 1043, 10, None, None, None, None),
                ("bpchar", 1042, 5, None, None, None, None),
                ("time", 1083, None, 8, 3, None, None),
                ("interval", 1186, None, 16, 3, None, None),
                ("text", 25, None, None, None, None, None),
                ("arr", 1007, None, None, None, None, None),
                ("numeric", 1700, None, None, 3, -2, None),
                ("ts", 1184, None, 8, 4, None, None),
                ("A b", 23, None, 4, None, None, None),
            ],
        )

    def test_table_columns(self) -> None:
        result = self.pgconn.exec_(
            b"create table cols (id serial primary key, name varchar(20) not null,"
            b" price numeric(8,3), at timestamp(2), note text)"
        )
        self.assertEqual(result.status, pq.ExecStatus.COMMAND_OK, result.error_message)
        self.assertEqual(
            self.columns("select * from cols"),
            [
                ("id", 23, None, 4, None, None, None),
                ("name", 1043, 20, None, None, None, None),
                ("price", 1700, None, None, 8, 3, None),
                ("at", 1114, None, 8, 2, None, None),
                ("note", 25, None, None, None, None, None),
            ],
        )
        self.assertEqual(
            self.columns("select count(*), max(name), price * 2, 1, null from cols"
                         " group by price"),
            [
                ("count", 20, None, 8, None, None, None),
                ("max", 25, None, None, None, None, None),
                ("?column?", 1700, None, None, None, None, None),
                ("?column?", 23, None, 4, None, None, None),
                ("?column?", 25, None, None, None, None, None),
            ],
        )
