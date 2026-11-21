"""Tests of the base of the server-side cursors: MOVE, re-execution, CLOSE."""
from __future__ import annotations

from typing import Any
from unittest import mock

from stuntgres import errors as e
from stuntgres._servercur_base import ServerCursorBase
from tests.dbapi_util import ConnTestCase, run, status

SEVEN = "select g as id, 'n' || g as name from generate_series(1, 7) g"
OUTSIDE = "the position is outside the result"


class ServerCursorMoveTest(ConnTestCase):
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

    def test_scroll(self) -> None:
        cur = self.cursor(scrollable=True)
        self.drive(cur._declare_gen(SEVEN))
        del self.sent[:]
        self.assertIsNone(self.drive(cur._scroll_gen(2)))
        self.assertEqual(cur.rownumber, 2)
        self.assertEqual(self.drive(cur._fetch_gen(1)), [(3, "n3")])
        self.drive(cur._scroll_gen(-3))
        self.assertEqual(self.drive(cur._fetch_gen(1)), [(1, "n1")])
        self.drive(cur._scroll_gen(5, "absolute"))
        self.assertEqual(self.drive(cur._fetch_gen(1)), [(6, "n6")])
        self.drive(cur._scroll_gen(0, "relative"))
        self.drive(cur._scroll_gen(7, "absolute"))
        self.assertEqual(cur.rownumber, 7)
        self.assertEqual(self.drive(cur._fetch_gen(1)), [])
        self.drive(cur._scroll_gen(-1))
        self.assertEqual(self.drive(cur._fetch_gen(None)), [(7, "n7")])
        self.drive(cur._scroll_gen(0, "absolute"))
        self.assertEqual(self.drive(cur._fetch_gen(1)), [(1, "n1")])
        self.assertEqual(
            [s for s in self.sent if s.startswith(b"MOVE")],
            [
                b'MOVE ABSOLUTE 2 FROM "c"', b'MOVE ABSOLUTE 0 FROM "c"',
                b'MOVE ABSOLUTE 5 FROM "c"', b'MOVE ABSOLUTE 7 FROM "c"',
                b'MOVE ABSOLUTE 6 FROM "c"', b'MOVE ABSOLUTE 0 FROM "c"',
            ],
        )

    def test_scroll_outside_the_result(self) -> None:
        cur = self.cursor(scrollable=True)
        self.drive(cur._declare_gen(SEVEN))
        del self.sent[:]
        for gen in (cur._scroll_gen(-1), cur._scroll_gen(-1, "absolute")):
            with self.assertRaises(IndexError) as caught:
                self.drive(gen)
            self.assertEqual(str(caught.exception), OUTSIDE)
        self.assertEqual(self.sent, [])
        self.assertEqual(cur.rownumber, 0)
        with self.assertRaises(ValueError) as caught_mode:
            self.drive(cur._scroll_gen(1, "sideways"))
        self.assertEqual(
            str(caught_mode.exception),
            "bad mode 'sideways': use 'relative' or 'absolute'",
        )
        with self.assertRaises(IndexError) as caught:
            self.drive(cur._scroll_gen(8))
        self.assertEqual(str(caught.exception), OUTSIDE)
        self.assertEqual(self.sent, [b'MOVE ABSOLUTE 8 FROM "c"'])
        self.assertIsNone(cur.rownumber)
        self.assertEqual(self.drive(cur._fetch_gen(1)), [])
        self.assertIsNone(cur.rownumber)
        with self.assertRaises(e.ProgrammingError) as caught_pos:
            self.drive(cur._scroll_gen(-1))
        self.assertEqual(
            str(caught_pos.exception),
            "the position of the cursor is not known: use scroll(value, 'absolute')",
        )
        self.drive(cur._scroll_gen(6, "absolute"))
        self.assertEqual(cur.rownumber, 6)
        self.assertEqual(self.drive(cur._fetch_gen(None)), [(7, "n7")])

    def test_no_scroll_cursor_moves_forward_only(self) -> None:
        cur = self.cursor(scrollable=False)
        self.drive(cur._declare_gen(SEVEN))
        self.drive(cur._scroll_gen(0, "absolute"))
        self.assertEqual(self.drive(cur._fetch_gen(2)), [(1, "n1"), (2, "n2")])
        self.drive(cur._scroll_gen(3))
        self.assertEqual(self.drive(cur._fetch_gen(1)), [(6, "n6")])
        with self.assertRaises(e.OperationalError) as caught:
            self.drive(cur._scroll_gen(-2))
        self.assertEqual(caught.exception.sqlstate, "55000")
        self.assertEqual(
            str(caught.exception).splitlines()[0], "cursor can only scan forward"
        )
        self.assertEqual(status(self.conn), "INERROR")

    def test_executing_again_closes_the_first_cursor(self) -> None:
        cur = self.cursor()
        self.drive(cur._declare_gen(SEVEN))
        self.drive(cur._fetch_gen(2))
        del self.sent[:]
        self.drive(cur._declare_gen("select 'again' as word"))
        self.assertEqual(
            self.sent,
            [
                b"SELECT 1 FROM pg_catalog.pg_cursors WHERE name = $1", b'CLOSE "c"',
                b"DECLARE \"c\" CURSOR FOR select 'again' as word", b"c",
            ],
        )
        self.assertEqual(cur.rownumber, 0)
        description = cur.description
        assert description is not None
        self.assertEqual([column.name for column in description], ["word"])
        self.assertEqual(self.drive(cur._fetch_gen(None)), [("again",)])

    def test_close_when_the_cursor_is_gone(self) -> None:
        cur = self.cursor()
        self.drive(cur._declare_gen(SEVEN))
        self.conn.rollback()
        del self.sent[:]
        self.drive(cur._close_gen())
        self.assertEqual(self.sent, [])
        self.assertIs(cur.closed, True)
        cur = self.cursor()
        self.drive(cur._declare_gen(SEVEN))
        self.conn.rollback()
        run(self.conn, "select 1")
        del self.sent[:]
        self.drive(cur._close_gen())
        self.assertEqual(
            self.sent, [b"SELECT 1 FROM pg_catalog.pg_cursors WHERE name = $1"]
        )
        self.assertEqual(status(self.conn), "INTRANS")
        cur = self.cursor()
        self.drive(cur._declare_gen(SEVEN))
        with self.assertRaises(e.DataError):
            run(self.conn, "select 1/0")
        del self.sent[:]
        self.drive(cur._close_gen())
        self.assertEqual(self.sent, [])
        self.assertEqual(status(self.conn), "INERROR")
