from __future__ import annotations

import time
import unittest
from types import SimpleNamespace
from typing import Any, Callable

from stuntgres import errors
from stuntgres import generators
from stuntgres._gentypes import Ready, Wait
from stuntgres.pq import DiagnosticField, ExecStatus, PGconn, PGnotify, PGresult
from tests import support


class _Connection:
    def __init__(
        self,
        flushes: tuple[int, ...] = (0,),
        busy: tuple[int, ...] = (0,),
        results: tuple[Any, ...] = (),
        notifications: tuple[object, ...] = (),
    ) -> None:
        self.calls: list[Any] = []
        self.flushes = iter(flushes)
        self.busy = iter(busy)
        self.results = iter(results)
        self.notifications = iter(notifications)
        self.notify_handler: Callable[[Any], None] | None = None
        self.transaction_status = 0
        self.current_busy = 0

    def flush(self) -> int:
        """Record a flush and return the next scripted value."""
        self.calls.append("flush")
        return next(self.flushes)

    def consume_input(self) -> None:
        """Record input consumption without changing scripted readiness."""
        self.calls.append("consume_input")

    def is_busy(self) -> int:
        """Record and expose the next scripted busy state."""
        self.calls.append("is_busy")
        self.current_busy = next(self.busy)
        return self.current_busy

    def notifies(self) -> object | None:
        """Record dequeuing and return queued Python objects."""
        self.calls.append("notifies")
        return next(self.notifications, None)

    def get_result(self) -> Any:
        """Reject retrieval while busy and record every result access."""
        assert self.current_busy == 0, "get_result called while busy"
        self.calls.append("get_result")
        return next(self.results)

    def get_cancel(self) -> Any:
        """Reject acquiring a cancellation handle on the idle fake."""
        self.calls.append("get_cancel")
        raise AssertionError("idle connection must not acquire a cancel handle")


class GeneratorsUnitTest(unittest.TestCase):
    """Specify readiness, call ordering and collection boundaries without a DB."""

    def test_send_done_at_once(self) -> None:
        """An already flushed query returns None without yielding."""
        conn = _Connection()
        gen = generators.send(conn)
        self.addCleanup(gen.close)
        with self.assertRaises(StopIteration) as stopped:
            next(gen)
        self.assertIsNone(stopped.exception.value)
        self.assertEqual(conn.calls, ["flush"])

    def test_send_loops(self) -> None:
        """NONE makes no progress and readable readiness consumes before flushing."""
        conn = _Connection(flushes=(1, 1, 0))
        gen = generators.send(conn)
        self.addCleanup(gen.close)
        self.assertEqual(next(gen), Wait.RW)
        self.assertEqual(conn.calls, ["flush"])
        self.assertEqual(gen.send(Ready.NONE), Wait.RW)
        self.assertEqual(conn.calls, ["flush"])
        self.assertEqual(gen.send(Ready.W), Wait.RW)
        self.assertEqual(conn.calls, ["flush", "flush"])
        with self.assertRaises(StopIteration) as stopped:
            gen.send(Ready.RW)
        self.assertIsNone(stopped.exception.value)
        self.assertEqual(conn.calls, ["flush", "flush", "consume_input", "flush"])

    def test_fetch_ignores_ready_none(self) -> None:
        """Fetch waits through NONE and never retrieves a busy result."""
        result = object()
        conn = _Connection(busy=(1, 1, 0), results=(result,))
        gen = generators.fetch(conn)
        self.addCleanup(gen.close)
        self.assertEqual(next(gen), Wait.R)
        self.assertEqual(conn.calls, ["is_busy"])
        self.assertEqual(gen.send(Ready.NONE), Wait.R)
        self.assertEqual(conn.calls, ["is_busy"])
        self.assertEqual(gen.send(Ready.R), Wait.R)
        self.assertEqual(
            conn.calls, ["is_busy", "consume_input", "notifies", "is_busy"]
        )
        with self.assertRaises(StopIteration) as stopped:
            gen.send(Ready.R)
        self.assertIs(stopped.exception.value, result)
        self.assertEqual(conn.calls, [
            "is_busy", "consume_input", "notifies", "is_busy", "consume_input",
            "notifies", "is_busy", "notifies", "get_result",
        ])

    def test_fetch_delivers_notifications(self) -> None:
        """Both queued notification callbacks precede result retrieval."""
        first, second, result = object(), object(), object()
        conn = _Connection(results=(result,), notifications=(first, second))
        conn.notify_handler = conn.calls.append
        gen = generators.fetch(conn)
        self.addCleanup(gen.close)
        with self.assertRaises(StopIteration) as stopped:
            next(gen)
        self.assertIs(stopped.exception.value, result)
        self.assertEqual(conn.calls, [
            "is_busy", "notifies", first, "notifies", second, "notifies", "get_result",
        ])

    def test_fetch_many_stops_at_copy(self) -> None:
        """Collection includes COPY_OUT without retrieving beyond its boundary."""
        first, copy = SimpleNamespace(status=2), SimpleNamespace(status=3)
        conn = _Connection(busy=(0, 0), results=(first, copy))
        gen = generators.fetch_many(conn)
        self.addCleanup(gen.close)
        with self.assertRaises(StopIteration) as stopped:
            next(gen)
        self.assertEqual(stopped.exception.value, [first, copy])
        self.assertEqual(conn.calls, [
            "is_busy", "notifies", "get_result", "is_busy", "notifies", "get_result",
        ])

    def test_cancel_when_idle(self) -> None:
        """Idle cancellation returns an empty list without obtaining a handle."""
        conn = _Connection()
        gen = generators.cancel(conn)
        self.addCleanup(gen.close)
        with self.assertRaises(StopIteration) as stopped:
            next(gen)
        self.assertEqual(stopped.exception.value, [])
        self.assertEqual(conn.calls, [])


class GeneratorsTest(support.DatabaseTestCase):
    """Exercise generator results against independent PostgreSQL literals."""

    def setUp(self) -> None:
        """Acquire an isolated fixture and a generator-established connection."""
        super().setUp()
        self.conn = self._connect()

    def _connect(self, conninfo: bytes | None = None) -> PGconn:
        conn = support.run_gen_conn(generators.connect(
            self.conninfo.encode() if conninfo is None else conninfo
        ))
        self.addCleanup(conn.finish)
        return conn

    def _results(self, results: list[PGresult]) -> list[PGresult]:
        for result in results:
            self.addCleanup(result.clear)
        return results

    def _execute(self, query: bytes, conn: PGconn | None = None) -> list[PGresult]:
        target = self.conn if conn is None else conn
        target.send_query(query)
        return self._results(support.run_gen(generators.execute(target), target.socket))

    def _cancel_started(self) -> None:
        started: list[bytes | None] = []

        def notice(result: PGresult) -> None:
            started.append(result.error_field(DiagnosticField.MESSAGE_PRIMARY))

        self.conn.notice_handler = notice
        self.conn.send_query(
            b"do $$ begin raise notice 'started'; perform pg_sleep(30); end $$"
        )
        deadline = time.monotonic() + 10.0
        support.run_gen(generators.send(self.conn), self.conn.socket)
        while b"started" not in started:
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0.0, "started notice deadline expired")
            support.wait_readable(self.conn.socket, remaining)
            self.conn.consume_input()
            self.conn.is_busy()
        results = self._results(support.run_gen(
            generators.cancel(self.conn), self.conn.socket
        ))
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].status, ExecStatus.FATAL_ERROR)
        self.assertEqual(results[0].error_field(DiagnosticField.SQLSTATE), b"57014")
        self.assertEqual(
            results[0].error_field(DiagnosticField.MESSAGE_PRIMARY),
            b"canceling statement due to user request",
        )

    def test_connect(self) -> None:
        """Connection establishment transfers an open nonblocking PGconn."""
        self.assertIsInstance(self.conn, PGconn)
        self.assertEqual(self.conn.status, 0)
        self.assertEqual(self.conn.nonblocking, 1)

    def test_connect_errors(self) -> None:
        """Malformed conninfo preserves its diagnostic and finishes the connection."""
        with self.assertRaises(errors.OperationalError) as caught:
            self._connect(b"nonsense")
        self.assertEqual(str(caught.exception), (
            'connection failed: missing "=" after "nonsense" in connection info string'
        ))
        self.assertIsNone(caught.exception.pgconn.pgconn_ptr)

    @support.only_modes("oracle", "server")
    def test_connect_refused_host(self) -> None:
        """TCP refusal reports the independently specified diagnostic prefix."""
        with self.assertRaises(errors.OperationalError) as caught:
            self._connect(b"host=127.0.0.1 port=1 sslmode=disable")
        self.assertTrue(str(caught.exception).startswith(
            'connection failed: connection to server at "127.0.0.1", port 1 '
            'failed: Connection refused'
        ), str(caught.exception))

    @support.only_modes("oracle", "server")
    def test_connect_missing_database(self) -> None:
        """A missing database reports the exact fatal diagnostic suffix."""
        with self.assertRaises(errors.OperationalError) as caught:
            self._connect((self.conninfo + " dbname=nosuchdb").encode())
        self.assertTrue(str(caught.exception).endswith(
            'failed: FATAL:  database "nosuchdb" does not exist'
        ), str(caught.exception))

    @support.only_modes("oracle", "server")
    def test_connect_closed_early(self) -> None:
        """Closing during startup unwinds the unfinished connection generator."""
        gen = generators.connect(self.conninfo.encode())
        self.addCleanup(gen.close)
        fileno, wanted = next(gen)
        self.assertEqual(wanted, Wait.W)
        gen.close()
        self.assertIsNone(gen.gi_frame)

    def test_execute_multi(self) -> None:
        """Multiple statements retain both tuple results in statement order."""
        results = self._execute(b"select 1 as a; select 2 as b")
        self.assertEqual([r.status for r in results], [
            ExecStatus.TUPLES_OK, ExecStatus.TUPLES_OK,
        ])
        self.assertEqual(results[0].get_rows(0, 9), [(b"1",)])
        self.assertEqual(results[1].get_rows(0, 9), [(b"2",)])
        self.assertEqual(self.conn.transaction_status, 0)

    def test_execute_error_in_the_middle(self) -> None:
        """A SQL error remains a result and prevents the third statement."""
        results = self._execute(b"select 1; select 1/0; select 3")
        self.assertEqual([r.status for r in results], [
            ExecStatus.TUPLES_OK, ExecStatus.FATAL_ERROR,
        ])
        self.assertEqual(results[1].error_field(DiagnosticField.SQLSTATE), b"22012")

    def test_large_parameter(self) -> None:
        """An eight-megabyte parameter is flushed without pinning flush counts."""
        self.conn.send_query_params(b"select length($1::text)", [b"x" * 8_000_000])
        results = self._results(support.run_gen(
            generators.execute(self.conn), self.conn.socket
        ))
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].get_rows(0, 9), [(b"8000000",)])

    def test_large_result(self) -> None:
        """A two-megabyte result is consumed completely."""
        results = self._execute(b"select repeat('y', 2000000)")
        self.assertEqual(len(results), 1)
        self.assertEqual(len(results[0].get_value(0, 0)), 2000000)

    def test_stops_at_copy_out(self) -> None:
        """Execution returns at COPY_OUT and leaves teardown to finish the session."""
        results = self._execute(b"copy (select 1) to stdout")
        self.assertEqual([r.status for r in results], [ExecStatus.COPY_OUT])

    def test_notifications_during_execute(self) -> None:
        """Execution delivers the in-band notification from the same backend."""
        got: list[PGnotify] = []
        self.conn.notify_handler = got.append
        results = self._execute(b"listen gch; notify gch, 'in-band'")
        self.assertEqual([r.status for r in results], [
            ExecStatus.COMMAND_OK, ExecStatus.COMMAND_OK,
        ])
        self.assertEqual(got, [PGnotify(b"gch", self.conn.backend_pid, b"in-band")])

    def test_notifies(self) -> None:
        """An out-of-band notification is shared by the result and handler."""
        self._execute(b"listen gch")
        other = self._connect()
        got: list[PGnotify] = []
        self.conn.notify_handler = got.append
        self._execute(b"notify gch, 'out-of-band'", other)
        found = support.run_gen(generators.notifies(self.conn), self.conn.socket)
        self.assertEqual(found, [PGnotify(b"gch", other.backend_pid, b"out-of-band")])
        self.assertEqual(got, found)
        self.assertIs(got[0], found[0])

    def test_notifies_ready_none(self) -> None:
        """An empty notification interval returns control with an empty list."""
        gen = generators.notifies(self.conn)
        self.addCleanup(gen.close)
        self.assertEqual(next(gen), Wait.R)
        with self.assertRaises(StopIteration) as stopped:
            gen.send(Ready.NONE)
        self.assertEqual(stopped.exception.value, [])

    def test_cancel(self) -> None:
        """A started command is cancelled and its connection can execute again."""
        self._cancel_started()
        self.assertEqual(self.conn.transaction_status, 0)
        results = self._execute(b"select 8")
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].get_value(0, 0), b"8")

    def test_cancel_in_transaction(self) -> None:
        """Cancellation aborts a transaction until an explicit rollback."""
        self._execute(b"begin")
        self._cancel_started()
        self.assertEqual(self.conn.transaction_status, 3)
        results = self._execute(b"rollback")
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].command_status, b"ROLLBACK")
        self.assertEqual(self.conn.transaction_status, 0)

    def test_cancel_when_idle(self) -> None:
        """The cancellation generator returns no results for an idle connection."""
        self.assertEqual(self._results(support.run_gen(
            generators.cancel(self.conn), self.conn.socket
        )), [])
