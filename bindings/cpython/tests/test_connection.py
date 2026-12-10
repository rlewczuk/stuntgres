"""Tests of Connection: connect, close and the plain members."""
from __future__ import annotations

import socket
import threading
import time
from typing import Any
from unittest import mock

from stuntgres import errors as e
from stuntgres import generators, pq, rows
from stuntgres.connection import Connection
from tests import support

SLEEP = b"do $$ begin raise notice 'started'; perform pg_sleep(30); end $$"


class ConnectionTest(support.DatabaseTestCase):
    def connect(self, conninfo: str | None = None, **kwargs: Any) -> Connection:
        if conninfo is None:
            conninfo = self.conninfo
        conn = Connection.connect(conninfo, **kwargs)
        self.addCleanup(conn.close)
        return conn

    def test_connect(self) -> None:
        conn = self.connect()
        self.assertIs(type(conn), Connection)
        self.assertEqual(Connection.__module__, "stuntgres")
        self.assertRegex(
            repr(conn),
            r"^<stuntgres\.Connection \[open\] at 0x[0-9a-f]+>$",
        )
        self.assertIs(conn._autocommit, False)
        self.assertIs(conn.row_factory, rows.tuple_row)
        self.assertIsNone(conn.cursor_factory)
        self.assertIs(type(conn.lock), type(threading.Lock()))
        self.assertIs(conn.closed, False)
        self.assertEqual(conn.pgconn.transaction_status, pq.TransactionStatus.IDLE)
        self.assertEqual(
            conn.info.dbname,
            support.conninfo_dict(self.conninfo)["dbname"],
        )
        self.assertIs(conn.__enter__(), conn)

    def test_connect_arguments(self) -> None:
        class Factory:
            pass

        conn = self.connect(
            autocommit=True, row_factory=rows.dict_row, cursor_factory=Factory
        )
        self.assertIs(conn._autocommit, True)
        self.assertIs(conn.row_factory, rows.dict_row)
        self.assertIs(conn.cursor_factory, Factory)

    def test_connect_with_keywords(self) -> None:
        given = support.conninfo_dict(self.conninfo)
        conn = self.connect("", **given)
        self.assertEqual(conn.info.dbname, given["dbname"])
        wrong = self.conninfo.replace("dbname=" + given["dbname"], "dbname=nosuch_db")
        conn = self.connect(wrong, dbname=given["dbname"], application_name="it's me")
        self.assertEqual(conn.info.dbname, given["dbname"])
        self.assertEqual(conn.info.parameter_status("application_name"), "it's me")

    def test_bad_connection_string(self) -> None:
        with self.assertRaises(e.ProgrammingError) as caught:
            Connection.connect("nosuch=1")
        self.assertEqual(str(caught.exception), 'invalid connection option "nosuch"')
        with self.assertRaises(e.ProgrammingError) as caught:
            Connection.connect(self.conninfo, nosuch=1)
        self.assertEqual(str(caught.exception), 'invalid connection option "nosuch"')
        with self.assertRaises(e.ProgrammingError) as caught:
            Connection.connect(self.conninfo, connect_timeout="x")
        self.assertEqual(str(caught.exception), "bad value for connect_timeout: 'x'")

    def test_rejected_by_the_server(self) -> None:
        with self.assertRaises(e.OperationalError) as caught:
            Connection.connect(self.conninfo, options="-c nosuch_setting=1")
        text = str(caught.exception)
        self.assertTrue(text.startswith("connection failed: "), text)
        self.assertIn('unrecognized configuration parameter "nosuch_setting"', text)

    @support.only_modes("oracle", "server")
    def test_connection_refused(self) -> None:
        with self.assertRaises(e.OperationalError) as caught:
            Connection.connect("host=127.0.0.1 port=1 sslmode=disable")
        self.assertTrue(
            str(caught.exception).startswith(
                'connection failed: connection to server at "127.0.0.1", port 1'
                " failed: Connection refused"
            ),
            str(caught.exception),
        )

    @support.only_modes("oracle", "server")
    def test_connect_timeout(self) -> None:
        silent = socket.socket()
        self.addCleanup(silent.close)
        silent.bind(("127.0.0.1", 0))
        silent.listen(1)
        port = silent.getsockname()[1]
        started = time.monotonic()
        with self.assertRaises(e.ConnectionTimeout) as caught:
            Connection.connect(
                f"host=127.0.0.1 port={port} dbname=x user=y sslmode=disable"
                " gssencmode=disable",
                connect_timeout=1,
            )
        elapsed = time.monotonic() - started
        self.assertEqual(str(caught.exception), "connection timeout expired")
        self.assertIsInstance(caught.exception, e.OperationalError)
        self.assertGreaterEqual(elapsed, 2.0)
        self.assertLess(elapsed, 10.0)

    def test_close(self) -> None:
        conn = self.connect()
        conn.close()
        self.assertIs(conn.closed, True)
        self.assertIs(conn.broken, False)
        self.assertEqual(conn.pgconn.status, pq.ConnStatus.BAD)
        self.assertRegex(
            repr(conn),
            r"^<stuntgres\.Connection \[closed\] at 0x[0-9a-f]+>$",
        )
        conn.close()
        with self.assertRaises(e.OperationalError) as caught:
            conn.cursor()
        self.assertEqual(str(caught.exception), "the connection is closed")
        self.assertIs(conn.lock.locked(), False)

    def test_wait_drives_a_generator(self) -> None:
        conn = self.connect()
        conn.pgconn.send_query(b"select 1; select 2")
        with conn.lock:
            results = conn.wait(generators.execute(conn.pgconn))
        self.assertEqual([r.get_rows(0, 1) for r in results], [[(b"1",)], [(b"2",)]])

    def test_close_does_not_wait_for_a_statement(self) -> None:
        conn = self.connect()
        conn.pgconn.send_query(b"select pg_sleep(30)")
        started = time.monotonic()
        conn.close()
        self.assertLess(time.monotonic() - started, 10.0)
        self.assertIs(conn.closed, True)

    def test_close_from_another_thread(self) -> None:
        conn = self.connect()
        seen: list[Any] = []
        running = threading.Event()
        outcome: list[Any] = []

        def announcing(inner: Any) -> Any:
            try:
                wanted = next(inner)
                while True:
                    if seen:
                        running.set()
                    wanted = inner.send((yield wanted))
            except StopIteration as stop:
                return stop.value
            finally:
                inner.close()

        def worker() -> None:
            conn.pgconn.notice_handler = seen.append
            conn.pgconn.send_query(SLEEP)
            with conn.lock:
                results = conn.wait(announcing(generators.execute(conn.pgconn)))
            outcome.extend(
                (r.status, r.error_field(pq.DiagnosticField.SQLSTATE)) for r in results
            )

        thread = threading.Thread(target=worker)
        thread.start()
        self.addCleanup(thread.join)
        self.assertTrue(running.wait(10))
        started = time.monotonic()
        conn.close()
        thread.join()
        self.assertLess(time.monotonic() - started, 10.0)
        self.assertEqual(outcome, [(pq.ExecStatus.FATAL_ERROR, b"57014")])
        self.assertIs(conn.closed, True)

    def test_close_does_not_suppress_note_status(self) -> None:
        conn = self.connect()
        in_wait = threading.Event()
        cancelled = threading.Event()
        observed: list[tuple[bool, bool, bool]] = []
        errors: list[BaseException] = []
        real_cancel = conn._cancel_handle

        class SpyCancel:
            def cancel(self) -> None:
                real_cancel.cancel()
                cancelled.set()

        def gen() -> Any:
            in_wait.set()
            if not cancelled.wait(10):
                raise TimeoutError("close() did not invoke cancel()")
            conn.pgconn.finish()
            return None
            yield  # pragma: no cover

        def worker() -> None:
            try:
                with conn.lock:
                    conn.wait(gen())
                    observed.append((conn._closed, conn._broken, conn.broken))
            except BaseException as exc:
                errors.append(exc)

        with mock.patch.object(conn, "_cancel_handle", SpyCancel()):
            thread = threading.Thread(target=worker)
            thread.start()
            self.addCleanup(thread.join, 10)
            self.addCleanup(cancelled.set)
            self.assertTrue(in_wait.wait(10))
            conn.close()
            thread.join(10)
        self.assertFalse(thread.is_alive())
        self.assertEqual(errors, [])
        self.assertEqual(observed, [(False, True, True)])
        self.assertEqual((conn.closed, conn.broken), (True, False))

    def test_named_cursor_comes_from_the_factory_attribute(self) -> None:
        conn = self.connect()
        factory = type(conn).server_cursor_factory  # type: ignore[attr-defined]
        made = conn.cursor("big")
        self.assertIs(type(made), factory)
        self.assertEqual(made.name, "big")  # type: ignore[attr-defined]

    def test_named_cursor_goes_to_the_feature_hook(self) -> None:
        calls: list[Any] = []

        def factory(connection: Any, name: str, **kwargs: Any) -> str:
            calls.append((connection, name, kwargs))
            return "cursor object"

        conn = self.connect()
        conn.server_cursor_factory = factory  # type: ignore[attr-defined]
        made = conn.cursor("big", scrollable=True, withhold=True)
        self.assertEqual(made, "cursor object")
        self.assertEqual(
            calls,
            [(
                conn, "big",
                {"row_factory": rows.tuple_row, "scrollable": True, "withhold": True},
            )],
        )

    def test_named_cursor_factory_unavailable(self) -> None:
        class DescriptorUnavailable(Connection):
            @property
            def server_cursor_factory(self) -> Any:
                raise AttributeError("factory disabled")

        class NoneFactory(Connection):
            server_cursor_factory = None

        for cls in (DescriptorUnavailable, NoneFactory):
            with self.subTest(factory=cls.__name__):
                conn = cls.connect(self.conninfo)
                self.addCleanup(conn.close)
                with self.assertRaises(e.NotSupportedError) as caught:
                    conn.cursor("portal")
                self.assertEqual(str(caught.exception), "named cursors are not available")
                self.assertFalse(conn.lock.locked())
                self.assertEqual(conn.execute("select 1").fetchone(), (1,))

        result = object()

        class CustomFactory(Connection):
            @staticmethod
            def server_cursor_factory(
                connection: Connection,
                name: str,
                *,
                row_factory: rows.RowFactory,
                scrollable: bool,
                withhold: bool,
            ) -> object:
                self.assertIs(connection, conn)
                self.assertEqual(name, "portal")
                self.assertIs(row_factory, rows.dict_row)
                self.assertIs(scrollable, True)
                self.assertIs(withhold, True)
                return result

        conn = CustomFactory.connect(self.conninfo)
        self.addCleanup(conn.close)
        self.assertIs(
            conn.cursor("portal", row_factory=rows.dict_row, scrollable=True, withhold=True),
            result,
        )

        failure = AttributeError("factory invocation failed")

        def fail(*args: Any, **kwargs: Any) -> object:
            raise failure

        conn.server_cursor_factory = fail
        with self.assertRaises(AttributeError) as caught:
            conn.cursor("portal")
        self.assertIs(caught.exception, failure)
        self.assertFalse(conn.lock.locked())
        self.assertEqual(conn.execute("select 1").fetchone(), (1,))

    def test_cursor_factory_is_called(self) -> None:
        calls: list[Any] = []

        def factory(connection: Any, **kwargs: Any) -> str:
            calls.append((connection, kwargs))
            return "cursor object"

        conn = self.connect(cursor_factory=factory)
        self.assertEqual(conn.cursor(), "cursor object")
        self.assertEqual(conn.cursor(row_factory=rows.dict_row), "cursor object")
        self.assertEqual(
            calls,
            [
                (conn, {"row_factory": rows.tuple_row}),
                (conn, {"row_factory": rows.dict_row}),
            ],
        )
