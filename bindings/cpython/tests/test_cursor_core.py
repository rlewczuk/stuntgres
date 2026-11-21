"""Tests of the cursor core: execute and the facts about its result."""
from __future__ import annotations

import unittest
from stuntgres import adapt
from stuntgres import errors as e
from stuntgres import rows
from stuntgres._column import Column
from stuntgres._cursor_base import BaseCursor
from stuntgres.cursor import Cursor
from tests.dbapi_util import ConnTestCase, status


def raw_rows(cur: Cursor) -> list[tuple[bytes | None, ...]]:
    """The cells of the current result as the server sent them."""
    assert cur.pgresult is not None
    return cur.pgresult.get_rows(0, cur.pgresult.ntuples)


class CompositionTest(unittest.TestCase):
    def test_bases(self) -> None:
        self.assertEqual(
            [cls.__name__ for cls in Cursor.__mro__],
            [
                "Cursor", "CursorFeatures", "BaseCursor", "BaseCursorFeatures",
                "OptionalMixin", "NextsetMixin", "ManyMixin", "FetchMixin",
                "CurCore", "object",
            ],
        )
        self.assertEqual(Cursor.__module__, "stuntgres")
        self.assertTrue(issubclass(Cursor, BaseCursor))


class CursorCoreTest(ConnTestCase):
    def test_new_cursor(self) -> None:
        conn = self.connect()
        cur = conn.cursor()
        self.assertIs(type(cur), Cursor)
        self.assertIs(cur.connection, conn)
        self.assertEqual(cur.arraysize, 1)
        self.assertIsNone(cur.description)
        self.assertEqual(cur.rowcount, -1)
        self.assertIsNone(cur.statusmessage)
        self.assertIsNone(cur.pgresult)
        self.assertIs(cur.closed, False)
        self.assertIs(cur.row_factory, rows.tuple_row)
        self.assertIsInstance(cur.adapters, adapt.AdaptersMap)
        self.assertIsNot(cur.adapters, conn.adapters)
        self.assertIs(adapt.context_pgconn(cur), conn.pgconn)
        self.assertRegex(
            repr(cur),
            r"^<stuntgres\.Cursor \[no result\] at 0x[0-9a-f]+>$",
        )
        self.assertEqual(status(conn), "IDLE")

    def test_execute_returns_the_cursor(self) -> None:
        conn = self.connect()
        cur = conn.cursor()
        self.assertIs(cur.execute("select 1 as one, 'x' as two"), cur)
        self.assertEqual(raw_rows(cur), [(b"1", b"x")])
        self.assertEqual(cur.rowcount, 1)
        self.assertEqual(cur.statusmessage, "SELECT 1")
        self.assertEqual(status(conn), "INTRANS")
        self.assertRegex(repr(cur), r"^<stuntgres\.Cursor \[TUPLES_OK\] at 0x")
        description = cur.description
        assert description is not None
        self.assertIs(type(description[0]), Column)
        self.assertEqual(
            [tuple(column) for column in description],
            [
                ("one", 23, None, 4, None, None, None),
                ("two", 25, None, None, None, None, None),
            ],
        )
        self.assertIs(cur.description, description)

    def test_connection_execute(self) -> None:
        conn = self.connect()
        cur = conn.execute("select %s::int + 1", (41,))
        self.assertIs(type(cur), Cursor)
        self.assertEqual(raw_rows(cur), [(b"42",)])
        self.assertIsNot(conn.execute("select 1"), cur)

    def test_statement_without_rows(self) -> None:
        conn = self.connect()
        cur = conn.cursor()
        cur.execute("create table t (id int primary key, v text)")
        self.assertIsNone(cur.description)
        self.assertEqual(cur.rowcount, -1)
        self.assertEqual(cur.statusmessage, "CREATE TABLE")
        self.assertRegex(repr(cur), r"\[COMMAND_OK\]")
        cur.execute("insert into t values (1, 'a'), (2, 'b')")
        self.assertIsNone(cur.description)
        self.assertEqual(cur.rowcount, 2)
        self.assertEqual(cur.statusmessage, "INSERT 0 2")
        cur.execute("select id, v from t where false")
        self.assertEqual(cur.rowcount, 0)
        self.assertEqual(cur.statusmessage, "SELECT 0")
        description = cur.description
        assert description is not None
        self.assertEqual([column.name for column in description], ["id", "v"])
        cur.execute("")
        self.assertIsNone(cur.description)
        self.assertEqual(cur.rowcount, -1)
        self.assertIsNone(cur.statusmessage)
        self.assertRegex(repr(cur), r"\[EMPTY_QUERY\]")

    def test_error_leaves_no_result(self) -> None:
        conn = self.connect()
        cur = conn.cursor()
        cur.execute("select 1")
        with self.assertRaises(e.ProgrammingError) as caught:
            cur.execute("select * from nosuch")
        self.assertEqual(type(caught.exception).__name__, "UndefinedTable")
        self.assertIsNone(cur.pgresult)
        self.assertIsNone(cur.description)
        self.assertEqual(cur.rowcount, -1)
        self.assertIsNone(cur.statusmessage)
        self.assertEqual(status(conn), "INERROR")
        self.assertIs(conn.lock.locked(), False)

    def test_close(self) -> None:
        conn = self.connect()
        cur = conn.cursor()
        cur.execute("select 1")
        cur.close()
        self.assertIs(cur.closed, True)
        self.assertIsNone(cur.description)
        self.assertEqual(cur.rowcount, -1)
        self.assertIsNone(cur.pgresult)
        self.assertRegex(repr(cur), r"^<stuntgres\.Cursor \[closed\] at 0x")
        cur.close()
        with self.assertRaises(e.InterfaceError) as caught:
            cur.execute("select 1")
        self.assertIs(type(caught.exception), e.InterfaceError)
        self.assertEqual(str(caught.exception), "the cursor is closed")
        with conn.cursor() as managed:
            self.assertIs(managed.execute("select 1"), managed)
        self.assertIs(managed.closed, True)

    def test_closed_connection_execution_clears_previous_result(self) -> None:
        """A failed re-execution releases results surviving connection close."""
        for query, params in (
            ("select 1 as one", None),
            ("select %s::int as one", (1,)),
        ):
            with self.subTest(query=query):
                conn = self.connect()
                cur = conn.cursor()
                self.addCleanup(cur.close)
                cur.execute(query, params)
                self.assertEqual(raw_rows(cur), [(b"1",)])
                self.assertEqual(cur.rowcount, 1)
                self.assertEqual(cur.statusmessage, "SELECT 1")
                previous = cur.pgresult
                assert previous is not None
                description = cur.description
                assert description is not None
                self.assertEqual([column.name for column in description], ["one"])
                self.assertIs(cur.description, description)
                conn.close()
                self.assertIsNotNone(previous._ptr)
                self.assertEqual(raw_rows(cur), [(b"1",)])
                with self.assertRaises(e.OperationalError) as caught:
                    cur.execute(query, params)
                self.assertIs(type(caught.exception), e.OperationalError)
                self.assertEqual(str(caught.exception), "the connection is closed")
                self.assertIs(cur.closed, False)
                self.assertIsNone(cur.pgresult)
                self.assertIsNone(cur.description)
                self.assertEqual(cur.rowcount, -1)
                self.assertIsNone(cur.statusmessage)
                self.assertIsNone(previous._ptr)
                self.assertIs(conn.lock.locked(), False)
                cur.close()
                cur.close()

    def test_row_factory_failure_leaves_no_result(self) -> None:
        """Factory setup failures release old and newly published results."""
        for query, params in (
            ("select 1 as one", None),
            ("select %s::int as one", (1,)),
        ):
            with self.subTest(query=query):
                conn = self.connect()
                cur = conn.cursor()
                self.addCleanup(cur.close)
                cur.execute(query, params)
                self.assertEqual(raw_rows(cur), [(b"1",)])
                self.assertEqual(cur.rowcount, 1)
                self.assertEqual(cur.statusmessage, "SELECT 1")
                previous = cur.pgresult
                assert previous is not None
                description = cur.description
                assert description is not None
                self.assertEqual([column.name for column in description], ["one"])
                self.assertIs(cur.description, description)
                cur.execute("create temp table factory_state (id int)")
                self.assertIsNone(previous._ptr)
                command = cur.pgresult
                assert command is not None
                failure = RuntimeError("row factory failed")
                acquired = []

                def raising_factory(cursor: Cursor) -> rows.RowMaker:
                    """Inspect live metadata before rejecting row construction."""
                    columns = cursor.description
                    assert columns is not None
                    self.assertEqual([column.name for column in columns], ["one"])
                    assert cursor.pgresult is not None
                    acquired.append(cursor.pgresult)
                    raise failure

                cur.row_factory = raising_factory
                with self.assertRaises(RuntimeError) as caught:
                    cur.execute(query, params)
                self.assertIs(caught.exception, failure)
                self.assertIsNone(command._ptr)
                self.assertEqual(len(acquired), 1)
                self.assertIsNone(acquired[0]._ptr)
                self.assertIsNone(cur.pgresult)
                self.assertIsNone(cur.description)
                self.assertEqual(cur.rowcount, -1)
                self.assertIsNone(cur.statusmessage)
                self.assertIs(cur.closed, False)
                self.assertIs(conn.lock.locked(), False)
                self.assertEqual(status(conn), "INTRANS")
                cur.row_factory = rows.tuple_row
                cur.execute(query, params)
                self.assertEqual(raw_rows(cur), [(b"1",)])
                self.assertEqual(cur.rowcount, 1)
                self.assertEqual(cur.statusmessage, "SELECT 1")

    def test_loader_factory_failure_leaves_no_result(self) -> None:
        """Public cursor-local loader registration exercises setup cleanup."""
        for query, params in (
            ("select 1 as one", None),
            ("select %s::int as one", (1,)),
        ):
            with self.subTest(query=query):
                conn = self.connect()
                cur = conn.cursor()
                self.addCleanup(cur.close)
                cur.execute(query, params)
                self.assertEqual(raw_rows(cur), [(b"1",)])
                self.assertEqual(cur.rowcount, 1)
                self.assertEqual(cur.statusmessage, "SELECT 1")
                previous = cur.pgresult
                assert previous is not None
                description = cur.description
                assert description is not None
                self.assertEqual([column.name for column in description], ["one"])
                self.assertIs(cur.description, description)
                original_loader = cur.adapters.get_loader(23)
                connection_loader = conn.adapters.get_loader(23)
                global_loader = adapt.context_adapters(None).get_loader(23)
                failure = RuntimeError("loader factory failed")

                class RaisingLoader(adapt.Loader):
                    """Reject construction rather than loading a fetched value."""

                    def __init__(
                        self, oid: int, context: adapt.AdaptContext | None = None
                    ) -> None:
                        raise failure

                cur.adapters.register_loader(23, RaisingLoader)
                self.assertIs(conn.adapters.get_loader(23), connection_loader)
                self.assertIs(
                    adapt.context_adapters(None).get_loader(23), global_loader
                )
                with self.assertRaises(RuntimeError) as caught:
                    cur.execute(query, params)
                self.assertIs(caught.exception, failure)
                self.assertIsNone(previous._ptr)
                self.assertIsNone(cur.pgresult)
                self.assertIsNone(cur.description)
                self.assertEqual(cur.rowcount, -1)
                self.assertIsNone(cur.statusmessage)
                self.assertIs(cur.closed, False)
                self.assertIs(conn.lock.locked(), False)
                self.assertEqual(status(conn), "INTRANS")
                cur.adapters.register_loader(23, original_loader)
                cur.execute(query, params)
                self.assertEqual(raw_rows(cur), [(b"1",)])
                self.assertEqual(cur.rowcount, 1)
                self.assertEqual(cur.statusmessage, "SELECT 1")
