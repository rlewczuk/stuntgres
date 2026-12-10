from __future__ import annotations

import signal
import socket
import threading
import time
import unittest

import stuntgres.waiting as waiting
from stuntgres import errors, generators
from stuntgres._gentypes import PQGen, PQGenConn, Ready, Wait
from stuntgres.pq import DiagnosticField, PGconn, PGresult
from tests import support


class WaitUnitTest(unittest.TestCase):
    """Specify synchronous readiness with owned sockets and literal outcomes."""

    def _pair(self) -> tuple[socket.socket, socket.socket]:
        reader, writer = socket.socketpair()
        self.addCleanup(reader.close)
        self.addCleanup(writer.close)
        return reader, writer

    def test_returns_value(self) -> None:
        """Readable readiness and the generator's return value survive driving."""
        reader, writer = self._pair()
        writer.sendall(b"x")

        def operation() -> PQGen[tuple[str, int]]:
            ready = yield Wait.R
            return "done", ready

        gen = operation()
        self.addCleanup(gen.close)
        self.assertEqual(
            waiting.wait(gen, reader.fileno(), timeout=10), ("done", Ready.R)
        )

    def test_write_ready(self) -> None:
        """A fresh socket reports writable readiness for a combined request."""
        reader, _ = self._pair()

        def operation() -> PQGen[int]:
            return (yield Wait.RW)

        gen = operation()
        self.addCleanup(gen.close)
        ready = waiting.wait(gen, reader.fileno(), timeout=10)
        self.assertTrue(ready & Ready.W)

    def test_timeout(self) -> None:
        """A whole-call timeout is an OperationalError and closes the generator."""
        reader, _ = self._pair()

        def operation() -> PQGen[None]:
            while True:
                yield Wait.R

        gen = operation()
        self.addCleanup(gen.close)
        with self.assertRaises(errors.WaitTimeout) as raised:
            waiting.wait(gen, reader.fileno(), timeout=0.05)
        self.assertEqual(str(raised.exception), "timeout expired")
        self.assertIsInstance(raised.exception, errors.OperationalError)
        self.assertIsNone(gen.gi_frame)

    def test_interval(self) -> None:
        """Three empty intervals deliver three literal zero masks."""
        reader, _ = self._pair()

        def operation() -> PQGen[list[int]]:
            masks = []
            for _ in range(3):
                masks.append((yield Wait.R))
            return masks

        gen = operation()
        self.addCleanup(gen.close)
        self.assertEqual(
            waiting.wait(gen, reader.fileno(), timeout=10, interval=0.01),
            [0, 0, 0],
        )

    def test_generator_error_propagates(self) -> None:
        """The original generator error escapes and leaves no suspended frame."""
        reader, writer = self._pair()
        writer.sendall(b"x")
        error = ValueError("x")

        def operation() -> PQGen[None]:
            yield Wait.R
            raise error

        gen = operation()
        self.addCleanup(gen.close)
        with self.assertRaises(ValueError) as raised:
            waiting.wait(gen, reader.fileno(), timeout=10)
        self.assertIs(raised.exception, error)
        self.assertEqual(str(raised.exception), "x")
        self.assertIsNone(gen.gi_frame)

    def test_hangup_wakes_the_generator(self) -> None:
        """Peer closure wakes a read waiter instead of consuming its timeout."""
        reader, writer = self._pair()
        writer.close()

        def operation() -> PQGen[int]:
            return (yield Wait.R)

        gen = operation()
        self.addCleanup(gen.close)
        self.assertNotEqual(waiting.wait(gen, reader.fileno(), timeout=10), 0)

    def test_wait_conn(self) -> None:
        """Startup follows changing descriptors and closes on its own timeout."""
        reader, writer = self._pair()
        writable, _ = self._pair()
        writer.sendall(b"x")
        self.assertNotEqual(reader.fileno(), writable.fileno())
        masks: list[int] = []

        def operation() -> PQGenConn[str]:
            masks.append((yield reader.fileno(), Wait.R))
            masks.append((yield writable.fileno(), Wait.W))
            return "connected"

        gen = operation()
        self.addCleanup(gen.close)
        self.assertEqual(waiting.wait_conn(gen, timeout=10), "connected")
        self.assertEqual(masks, [Ready.R, Ready.W])

        def stalled() -> PQGenConn[None]:
            while True:
                yield writable.fileno(), Wait.R

        pending = stalled()
        self.addCleanup(pending.close)
        with self.assertRaises(errors.WaitTimeout) as raised:
            waiting.wait_conn(pending, timeout=0.05)
        self.assertEqual(str(raised.exception), "timeout expired")
        self.assertIsNone(pending.gi_frame)

    def test_interrupted_and_make_lock(self) -> None:
        """Blocking helpers expose KeyboardInterrupt and threading.Lock."""
        self.assertEqual(waiting.INTERRUPTED, (KeyboardInterrupt,))
        lock = waiting.make_lock()
        self.assertIs(type(lock), type(threading.Lock()))
        self.assertFalse(lock.locked())

    def test_finish_locked_uncontended(self) -> None:
        """Uncontended finish_locked skips cancel and runs finish under lock."""
        lock = waiting.make_lock()
        events: list[str] = []

        def cancel() -> None:
            events.append("cancel")

        def finish() -> None:
            self.assertTrue(lock.locked())
            events.append("finish")

        waiting.finish_locked(lock, cancel, finish)
        self.assertEqual(events, ["finish"])
        self.assertFalse(lock.locked())

    def test_finish_locked_contended(self) -> None:
        """Contended finish_locked calls cancel before waiting for lock release."""
        lock = waiting.make_lock()
        acquired = threading.Event()
        cancelled = threading.Event()
        events: list[str] = []

        def holder() -> None:
            with lock:
                acquired.set()
                self.assertTrue(cancelled.wait(5))
                events.append("released")

        thread = threading.Thread(target=holder)
        thread.start()
        self.addCleanup(thread.join, 5)
        self.assertTrue(acquired.wait(5))

        def cancel() -> None:
            events.append("cancel")
            cancelled.set()

        def finish() -> None:
            self.assertTrue(lock.locked())
            events.append("finish")

        waiting.finish_locked(lock, cancel, finish)
        thread.join(5)
        self.assertEqual(events, ["cancel", "released", "finish"])
        self.assertFalse(lock.locked())

    def test_finish_locked_releases_on_error(self) -> None:
        """Lock is released even when finish raises."""
        lock = waiting.make_lock()

        def fail() -> None:
            raise RuntimeError("boom")

        with self.assertRaisesRegex(RuntimeError, "boom"):
            waiting.finish_locked(lock, lambda: None, fail)
        self.assertFalse(lock.locked())

    def test_assign_attr(self) -> None:
        """Blocking assign_attr dispatches to set_<name>(value)."""
        recorded: list[object] = []

        class Stub:
            def set_autocommit(self, value: object) -> None:
                recorded.append(value)

        waiting.assign_attr(Stub(), "autocommit", True)
        self.assertEqual(recorded, [True])


class WaitTest(support.DatabaseTestCase):
    """Exercise synchronous waiting against independent database expectations."""

    def setUp(self) -> None:
        """Acquire an isolated database without sharing another test's objects."""
        super().setUp()

    def _connect(self) -> PGconn:
        gen = generators.connect(self.conninfo.encode())
        self.addCleanup(gen.close)
        conn = waiting.wait_conn(gen, timeout=10)
        self.addCleanup(conn.finish)
        return conn

    def _results(self, results: list[PGresult]) -> list[PGresult]:
        for result in results:
            self.addCleanup(result.clear)
        return results

    def _execute(self, conn: PGconn, query: bytes) -> list[PGresult]:
        conn.send_query(query)
        gen = generators.execute(conn)
        self.addCleanup(gen.close)
        return self._results(waiting.wait(gen, conn.socket, timeout=10))

    def _cancel(self, conn: PGconn) -> None:
        gen = generators.cancel(conn)
        self.addCleanup(gen.close)
        results = self._results(waiting.wait(gen, conn.socket, timeout=10))
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].status, 7)
        self.assertEqual(results[0].error_field(DiagnosticField.SQLSTATE), b"57014")
        self.assertEqual(conn.transaction_status, 0)

    def test_connect_and_execute(self) -> None:
        """Connection startup and execution retain both ordered tuple results."""
        conn = self._connect()
        results = self._execute(conn, b"select 1 as a; select 2 as b")
        self.assertEqual(len(results), 2)
        self.assertEqual([result.status for result in results], [2, 2])
        self.assertEqual(results[0].get_rows(0, 9), [(b"1",)])
        self.assertEqual(results[1].get_rows(0, 9), [(b"2",)])

    def test_statement_timeout_and_cancel(self) -> None:
        """Driver timeout leaves an active statement for explicit cancellation."""
        conn = self._connect()
        seen: list[PGresult] = []
        conn.notice_handler = seen.append
        conn.send_query(
            b"do $$ begin raise notice 'started'; perform pg_sleep(30); end $$"
        )
        gen = generators.execute(conn)
        self.addCleanup(gen.close)
        with self.assertRaises(errors.WaitTimeout) as raised:
            waiting.wait(gen, conn.socket, timeout=0.2)
        self.assertEqual(str(raised.exception), "timeout expired")
        self.assertEqual(conn.transaction_status, 1)
        deadline = time.monotonic() + 10
        while not seen:
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0, "started notice deadline expired")
            support.wait_readable(conn.socket, remaining)
            conn.consume_input()
            conn.is_busy()
        self._cancel(conn)

    def test_interval_reaches_the_generator(self) -> None:
        """Empty intervals reach the wrapped fetch before final read readiness."""
        conn = self._connect()
        conn.send_query(b"select pg_sleep(0.3)")
        masks: list[int] = []

        def recording(inner: PQGen[list[PGresult]]) -> PQGen[list[PGresult]]:
            try:
                wanted = next(inner)
                while True:
                    ready = yield wanted
                    masks.append(ready)
                    wanted = inner.send(ready)
            except StopIteration as stopped:
                return stopped.value
            finally:
                inner.close()

        gen = recording(generators.fetch_many(conn))
        self.addCleanup(gen.close)
        results = self._results(waiting.wait(
            gen, conn.socket, timeout=10, interval=0.05
        ))
        self.assertGreaterEqual(masks.count(0), 3)
        self.assertEqual(masks[-1], Ready.R)
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].status, 2)

    def test_keyboard_interrupt(self) -> None:
        """SIGINT closes driving but leaves cancellation and reuse to the caller."""
        if threading.current_thread() is not threading.main_thread():
            self.skipTest("SIGINT requires the main thread")
        conn = self._connect()
        previous = signal.signal(signal.SIGINT, signal.default_int_handler)
        self.addCleanup(signal.signal, signal.SIGINT, previous)
        seen: list[PGresult] = []
        conn.notice_handler = seen.append
        started = threading.Event()
        main_ident = threading.main_thread().ident
        assert main_ident is not None

        def announcing(inner: PQGen[list[PGresult]]) -> PQGen[list[PGresult]]:
            try:
                wanted = next(inner)
                while True:
                    if seen:
                        started.set()
                    wanted = inner.send((yield wanted))
            except StopIteration as stopped:
                return stopped.value
            finally:
                inner.close()

        def interrupt() -> None:
            if started.wait(10):
                signal.pthread_kill(main_ident, signal.SIGINT)

        helper = threading.Thread(target=interrupt)

        def join_helper() -> None:
            helper.join(11)
            self.assertFalse(helper.is_alive(), "SIGINT helper failed to finish")

        self.addCleanup(join_helper)
        helper.start()
        conn.send_query(
            b"do $$ begin raise notice 'started'; perform pg_sleep(30); end $$"
        )
        gen = announcing(generators.execute(conn))
        self.addCleanup(gen.close)
        with self.assertRaises(KeyboardInterrupt):
            waiting.wait(gen, conn.socket, timeout=15)
        self.assertIsNone(gen.gi_frame)
        self.assertEqual(conn.status, 0)
        self.assertEqual(conn.transaction_status, 1)
        self._cancel(conn)
        results = self._execute(conn, b"select 1")
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].get_rows(0, 9), [(b"1",)])

    @support.only_modes("oracle", "server")
    def test_connect_timeout(self) -> None:
        """An accepting endpoint that never answers cannot outlive the deadline."""
        listener = socket.socket()
        self.addCleanup(listener.close)
        listener.bind(("127.0.0.1", 0))
        listener.listen(1)
        port = listener.getsockname()[1]
        conninfo = (
            f"host=127.0.0.1 port={port} dbname=x user=y "
            "sslmode=disable gssencmode=disable"
        ).encode()
        gen = generators.connect(conninfo)
        self.addCleanup(gen.close)
        with self.assertRaises(errors.WaitTimeout) as raised:
            waiting.wait_conn(gen, timeout=0.2)
        self.assertEqual(str(raised.exception), "timeout expired")
        self.assertIsNone(gen.gi_frame)

    @support.only_modes("oracle", "server")
    def test_connect_refused(self) -> None:
        """Refused startup preserves the prescribed OperationalError prefix."""
        gen = generators.connect(b"host=127.0.0.1 port=1 sslmode=disable")
        self.addCleanup(gen.close)
        with self.assertRaises(errors.OperationalError) as raised:
            waiting.wait_conn(gen, timeout=10)
        self.assertTrue(str(raised.exception).startswith(
            'connection failed: connection to server at "127.0.0.1", '
            'port 1 failed: Connection refused'
        ))
