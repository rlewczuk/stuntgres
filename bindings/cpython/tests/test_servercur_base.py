"""Tests of the base of the server-side cursors: statements and generators."""
from __future__ import annotations

from typing import Any
from unittest import mock

from stuntgres import errors as e
from stuntgres import rows
from stuntgres._cursor_base import BaseCursor, _CursorBase
from stuntgres._servercur_base import ServerCursorBase
from tests.dbapi_util import ConnTestCase, run, status

SEVEN = "select g as id, 'n' || g as name from generate_series(1, 7) g"
NO_RESULT = "no result available: execute a statement first"


class ServerCursorBaseTest(ConnTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.conn = self.connect()
        self.sent: list[bytes] = []
        pgconn_type = type(self.conn.pgconn)
        for name in ("send_query", "send_query_params", "send_describe_portal"):
            real = getattr(pgconn_type, name)

            def spy(pgconn: Any, command: bytes, *args: Any, _real: Any = real) -> Any:
                self.sent.append(command)
                return _real(pgconn, command, *args)

            patcher = mock.patch.object(pgconn_type, name, spy)
            patcher.start()
            self.addCleanup(patcher.stop)

    def drive(self, gen: Any) -> Any:
        with self.conn.lock:
            return self.conn.wait(gen)

    def cursor(self, name: str = "c", **kwargs: Any) -> ServerCursorBase:
        return ServerCursorBase(self.conn, name, **kwargs)

    def test_new_cursor(self) -> None:
        cur = self.cursor("big")
        self.assertIsInstance(cur, _CursorBase)
        self.assertNotIsInstance(cur, BaseCursor)
        self.assertFalse(hasattr(cur, "_results"))
        self.assertFalse(hasattr(cur, "_rowcount"))
        self.assertEqual(
            (cur.name, cur.scrollable, cur.withhold, cur.itersize, cur.arraysize),
            ("big", None, False, 100, 1),
        )
        self.assertIs(cur.connection, self.conn)
        self.assertIs(cur.row_factory, rows.tuple_row)
        self.assertIsNone(cur.description)
        self.assertIsNone(cur.rownumber)
        self.assertEqual(cur.rowcount, -1)
        self.assertIsNone(cur.lastrowid)
        self.assertIsNone(cur.setinputsizes([]))
        self.assertIsNone(cur.setoutputsize(1))
        self.assertEqual(self.sent, [])
        for gen in (cur._fetch_gen(1), cur._scroll_gen(1)):
            with self.assertRaises(e.ProgrammingError) as caught:
                self.drive(gen)
            self.assertEqual(str(caught.exception), NO_RESULT)
        with self.assertRaises(e.ProgrammingError) as caught:
            self.cursor("")
        self.assertEqual(str(caught.exception), "a server-side cursor needs a name")

    def test_declare_describe_fetch_close(self) -> None:
        cur = self.cursor()
        self.assertIsNone(self.drive(cur._declare_gen(SEVEN)))
        self.assertEqual(
            self.sent, [b"BEGIN", b'DECLARE "c" CURSOR FOR ' + SEVEN.encode(), b"c"]
        )
        self.assertEqual(status(self.conn), "INTRANS")
        description = cur.description
        assert description is not None
        self.assertEqual(
            [tuple(column) for column in description],
            [
                ("id", 23, None, 4, None, None, None),
                ("name", 25, None, None, None, None, None),
            ],
        )
        self.assertIs(cur.description, description)
        self.assertEqual((cur.rownumber, cur.rowcount), (0, -1))
        self.assertIsNone(cur.pgresult)
        self.assertIsNone(cur.statusmessage)
        del self.sent[:]
        self.assertEqual(self.drive(cur._fetch_gen(1)), [(1, "n1")])
        self.assertEqual(
            self.drive(cur._fetch_gen(3)), [(2, "n2"), (3, "n3"), (4, "n4")]
        )
        self.assertEqual((cur.rownumber, cur.rowcount), (4, -1))
        self.assertEqual(cur.statusmessage, "FETCH 3")
        self.assertEqual(
            self.drive(cur._fetch_gen(None)), [(5, "n5"), (6, "n6"), (7, "n7")]
        )
        self.assertEqual(self.drive(cur._fetch_gen(2)), [])
        self.assertEqual(cur.rownumber, 7)
        self.assertEqual(
            self.sent,
            [
                b'FETCH FORWARD 1 FROM "c"', b'FETCH FORWARD 3 FROM "c"',
                b'FETCH FORWARD ALL FROM "c"', b'FETCH FORWARD 2 FROM "c"',
            ],
        )
        del self.sent[:]
        self.assertIsNone(self.drive(cur._close_gen()))
        self.assertEqual(
            self.sent,
            [b"SELECT 1 FROM pg_catalog.pg_cursors WHERE name = $1", b'CLOSE "c"'],
        )
        self.assertIs(cur.closed, True)
        self.assertIsNone(cur.description)
        self.assertEqual(status(self.conn), "INTRANS")
        self.assertEqual(run(self.conn, "select count(*) from pg_cursors"), [(b"0",)])
        del self.sent[:]
        self.drive(cur._close_gen())
        self.assertEqual(self.sent, [])
        with self.assertRaises(e.InterfaceError) as caught:
            self.drive(cur._fetch_gen(1))
        self.assertEqual(str(caught.exception), "the cursor is closed")

    def test_the_declare_statement(self) -> None:
        cases = [
            ({}, b'DECLARE "c" CURSOR FOR select 1'),
            ({"scrollable": True}, b'DECLARE "c" SCROLL CURSOR FOR select 1'),
            ({"scrollable": False}, b'DECLARE "c" NO SCROLL CURSOR FOR select 1'),
            ({"withhold": True}, b'DECLARE "c" CURSOR WITH HOLD FOR select 1'),
            (
                {"scrollable": True, "withhold": True},
                b'DECLARE "c" SCROLL CURSOR WITH HOLD FOR select 1',
            ),
        ]
        for kwargs, statement in cases:
            cur = self.cursor(**kwargs)
            self.drive(cur._declare_gen("select 1"))
            self.assertEqual(self.sent[-2], statement)
            self.drive(cur._close_gen())

    def test_the_name_is_quoted(self) -> None:
        cur = self.cursor('My "Cur"')
        self.drive(cur._declare_gen("select 1 as one where false"))
        self.assertEqual(
            self.sent[1:],
            [b'DECLARE "My ""Cur""" CURSOR FOR select 1 as one where false',
             b'My "Cur"'],
        )
        description = cur.description
        assert description is not None
        self.assertEqual([column.name for column in description], ["one"])
        self.assertEqual(self.drive(cur._fetch_gen(None)), [])
        self.assertEqual(self.sent[-1], b'FETCH FORWARD ALL FROM "My ""Cur"""')
        self.drive(cur._close_gen())
        self.assertEqual(self.sent[-1], b'CLOSE "My ""Cur"""')

    def test_parameters_and_row_factory(self) -> None:
        cur = self.cursor(row_factory=rows.dict_row)
        with self.assertRaises(e.ProgrammingError) as caught:
            self.drive(cur._declare_gen(SEVEN + " where g > %s", {"a": 1}))
        self.assertEqual(
            str(caught.exception),
            "the query has positional placeholders (%s) but the parameters are a"
            " mapping",
        )
        self.assertEqual(self.sent, [])
        self.drive(cur._declare_gen(SEVEN + " where g > %s and 'n%%' <> %s", (5, "x")))
        self.assertEqual(
            self.sent[-2],
            b'DECLARE "c" CURSOR FOR ' + SEVEN.encode()
            + b" where g > $1 and 'n%' <> $2",
        )
        self.assertEqual(
            self.drive(cur._fetch_gen(None)),
            [{"id": 6, "name": "n6"}, {"id": 7, "name": "n7"}],
        )
        cur.row_factory = rows.tuple_row
        self.assertEqual(self.drive(cur._fetch_gen(None)), [])

    def test_withhold(self) -> None:
        cur = self.cursor("h", withhold=True)
        self.drive(cur._declare_gen(SEVEN))
        self.assertEqual(self.drive(cur._fetch_gen(2)), [(1, "n1"), (2, "n2")])
        self.conn.commit()
        self.assertEqual(status(self.conn), "IDLE")
        self.assertEqual(self.drive(cur._fetch_gen(1)), [(3, "n3")])
        self.assertEqual(status(self.conn), "INTRANS")
        self.conn.commit()
        del self.sent[:]
        self.drive(cur._close_gen())
        self.assertEqual(
            self.sent,
            [b"SELECT 1 FROM pg_catalog.pg_cursors WHERE name = $1", b'CLOSE "h"'],
        )
        self.assertEqual(status(self.conn), "IDLE")
        self.assertEqual(run(self.conn, "select count(*) from pg_cursors"), [(b"0",)])

    def test_errors(self) -> None:
        cur = self.cursor()
        with self.assertRaises(e.ProgrammingError) as caught:
            self.drive(cur._declare_gen("select * from nosuch"))
        self.assertEqual(caught.exception.sqlstate, "42P01")
        self.assertIsNone(cur.description)
        with self.assertRaises(e.ProgrammingError) as caught:
            self.drive(cur._fetch_gen(1))
        self.assertEqual(str(caught.exception), NO_RESULT)
        self.conn.rollback()
        with self.assertRaises(e.ProgrammingError) as caught:
            self.drive(cur._declare_gen("select 1; select 2"))
        self.assertEqual(caught.exception.sqlstate, "42601")
        self.conn.rollback()
        self.drive(cur._declare_gen(SEVEN))
        self.conn.rollback()
        with self.assertRaises(e.InvalidCursorName) as caught_gone:
            self.drive(cur._fetch_gen(1))
        self.assertEqual(caught_gone.exception.sqlstate, "34000")
        self.assertEqual(
            str(caught_gone.exception).splitlines()[0], 'cursor "c" does not exist'
        )
