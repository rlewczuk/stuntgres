"""Tests of ServerCursor and Connection.cursor(name)."""
from __future__ import annotations

from typing import Any

import stuntgres
from stuntgres import errors as e
from stuntgres import rows
from stuntgres._servercur_base import ServerCursorBase
from stuntgres.cursor import Cursor
from stuntgres.server_cursor import ServerCursor
from tests.dbapi_util import ConnTestCase, run, status

SEVEN = "select g as id, 'n' || g as name from generate_series(1, 7) g"


class ServerCursorTest(ConnTestCase):
    def setUp(self) -> None:
        super().setUp()
        self.conn = self.connect()

    def test_names(self) -> None:
        self.assertIs(stuntgres.ServerCursor, ServerCursor)
        self.assertEqual(ServerCursor.__module__, "stuntgres")
        self.assertTrue(issubclass(ServerCursor, ServerCursorBase))
        self.assertFalse(issubclass(ServerCursor, Cursor))
        self.assertIs(type(self.conn).server_cursor_factory, ServerCursor)

    def test_cursor_with_a_name(self) -> None:
        conn = self.conn
        cur = conn.cursor("big")
        self.assertIs(type(cur), ServerCursor)
        self.assertEqual((cur.name, cur.scrollable, cur.withhold), ("big", None, False))
        self.assertIs(cur.connection, conn)
        self.assertEqual(status(conn), "IDLE")
        cur = conn.cursor(
            "s", row_factory=rows.dict_row, scrollable=True, withhold=True
        )
        self.assertEqual((cur.name, cur.scrollable, cur.withhold), ("s", True, True))
        self.assertIs(cur.row_factory, rows.dict_row)
        self.assertIs(type(conn.cursor()), Cursor)

    def test_execute_and_fetch(self) -> None:
        cur = self.conn.cursor("c")
        self.assertIs(cur.execute(SEVEN + " where g <> %s", (4,)), cur)
        self.assertEqual(status(self.conn), "INTRANS")
        description = cur.description
        assert description is not None
        self.assertEqual([column.name for column in description], ["id", "name"])
        self.assertEqual((cur.rownumber, cur.rowcount), (0, -1))
        self.assertEqual(cur.fetchone(), (1, "n1"))
        self.assertEqual(cur.fetchmany(), [(2, "n2")])
        self.assertEqual(cur.fetchmany(2), [(3, "n3"), (5, "n5")])
        self.assertEqual(cur.fetchmany(0), [])
        self.assertEqual(cur.rownumber, 4)
        cur.arraysize = 5
        self.assertEqual(cur.fetchmany(), [(6, "n6"), (7, "n7")])
        self.assertEqual(cur.fetchall(), [])
        self.assertIsNone(cur.fetchone())
        self.assertEqual(cur.rownumber, 6)
        self.assertIsNone(cur.nextset())
        cur.close()
        self.assertIs(cur.closed, True)
        cur.close()
        self.assertEqual(run(self.conn, "select count(*) from pg_cursors"), [(b"0",)])
        with self.assertRaises(e.InterfaceError) as caught:
            cur.fetchone()
        self.assertEqual(str(caught.exception), "the cursor is closed")

    def test_iteration_fetches_itersize_rows_at_a_time(self) -> None:
        cur = self.conn.cursor("c")
        cur.itersize = 3
        cur.execute(SEVEN)
        seen: list[Any] = []
        for row in cur:
            seen.append((row[0], cur.rownumber))
        self.assertEqual(
            seen, [(1, 3), (2, 3), (3, 3), (4, 6), (5, 6), (6, 6), (7, 7)]
        )
        cur.execute("select generate_series(1, 6)")
        self.assertEqual([row[0] for row in cur], [1, 2, 3, 4, 5, 6])
        self.assertEqual(cur.rownumber, 6)

    def test_scroll(self) -> None:
        cur = self.conn.cursor("c", scrollable=True)
        cur.execute(SEVEN)
        self.assertIsNone(cur.scroll(2))
        self.assertEqual(cur.fetchone(), (3, "n3"))
        cur.scroll(-2)
        self.assertEqual(cur.fetchone(), (2, "n2"))
        cur.scroll(6, "absolute")
        self.assertEqual(cur.fetchall(), [(7, "n7")])
        cur.scroll(0, mode="absolute")
        self.assertEqual(cur.rownumber, 0)
        with self.assertRaises(IndexError) as caught:
            cur.scroll(8)
        self.assertEqual(str(caught.exception), "the position is outside the result")
        self.assertIsNone(cur.rownumber)

    def test_with_block_closes(self) -> None:
        with self.conn.cursor("c") as cur:
            cur.execute(SEVEN)
            self.assertEqual(run(self.conn, "select name from pg_cursors"), [(b"c",)])
        self.assertIs(cur.closed, True)
        self.assertEqual(run(self.conn, "select count(*) from pg_cursors"), [(b"0",)])

    def test_withhold_outlives_the_transaction(self) -> None:
        conn = self.conn
        cur = conn.cursor("h", withhold=True)
        cur.execute(SEVEN)
        self.assertEqual(cur.fetchone(), (1, "n1"))
        conn.commit()
        self.assertEqual(cur.fetchone(), (2, "n2"))
        conn.commit()
        cur.close()
        self.assertEqual(status(conn), "IDLE")

    def test_autocommit(self) -> None:
        conn = self.conn
        conn.autocommit = True
        cur = conn.cursor("h", withhold=True)
        cur.execute(SEVEN)
        self.assertEqual(status(conn), "IDLE")
        self.assertEqual(cur.fetchmany(2), [(1, "n1"), (2, "n2")])
        cur.close()
        self.assertEqual(run(conn, "select count(*) from pg_cursors"), [(b"0",)])
        cur = conn.cursor("c")
        with self.assertRaises(e.InternalError) as caught:
            cur.execute(SEVEN)
        self.assertEqual(caught.exception.sqlstate, "25P01")
        self.assertEqual(
            str(caught.exception),
            "DECLARE CURSOR can only be used in transaction blocks",
        )
        self.assertIsNone(cur.description)
        cur.close()

    def test_transaction_block(self) -> None:
        conn = self.conn
        with conn.transaction():
            with conn.cursor("c") as cur:
                cur.execute(SEVEN)
                self.assertEqual(cur.fetchone(), (1, "n1"))
        self.assertEqual(status(conn), "IDLE")

    def test_what_a_server_cursor_does_not_do(self) -> None:
        cur = self.conn.cursor("c")
        with self.assertRaises(e.NotSupportedError) as caught:
            cur.executemany("select %s", [(1,), (2,)])
        self.assertEqual(
            str(caught.exception),
            "executemany() is not supported on a server-side cursor",
        )
        self.assertFalse(hasattr(cur, "copy"))
        self.assertFalse(hasattr(cur, "callproc"))
        with self.assertRaises(e.ProgrammingError) as caught_fetch:
            cur.fetchmany(0)
        self.assertEqual(
            str(caught_fetch.exception),
            "no result available: execute a statement first",
        )

    def test_closed_connection(self) -> None:
        cur = self.conn.cursor("c")
        cur.execute(SEVEN)
        self.conn.close()
        with self.assertRaises(e.OperationalError) as caught:
            cur.fetchone()
        self.assertEqual(str(caught.exception), "the connection is closed")
        cur.close()
        self.assertIs(cur.closed, True)
        with self.assertRaises(e.OperationalError):
            self.conn.cursor("again")

    def test_repr(self) -> None:
        cur = self.conn.cursor("c")
        self.assertRegex(
            repr(cur), r"^<stuntgres\.ServerCursor \[no result\] at 0x[0-9a-f]+>$"
        )
        cur.execute(SEVEN)
        cur.fetchone()
        self.assertRegex(
            repr(cur), r"^<stuntgres\.ServerCursor \[TUPLES_OK\] at 0x[0-9a-f]+>$"
        )
        cur.close()
        self.assertRegex(
            repr(cur), r"^<stuntgres\.ServerCursor \[closed\] at 0x[0-9a-f]+>$"
        )
