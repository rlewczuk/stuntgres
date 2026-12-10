from __future__ import annotations

import asyncio
import socket
import time
import unittest
from typing import Any, Generator

from stuntgres import errors, generators, waiting_async
from stuntgres._gentypes import PQGen, PQGenConn, Ready, Wait
from stuntgres.pq import DiagnosticField, PGconn, PGresult
from stuntgres.waiting_async import wait_async, wait_conn_async
from tests import support


def _unregistered(case: unittest.TestCase, *filenos: int) -> None:
    loop = asyncio.get_running_loop()
    for fileno in filenos:
        case.assertIs(loop.remove_reader(fileno), False)
        case.assertIs(loop.remove_writer(fileno), False)


def _done(case: unittest.TestCase, gen: Generator[Any, Any, Any],
          *filenos: int) -> None:
    case.assertIsNone(gen.gi_frame)
    _unregistered(case, *filenos)


async def _done_async(case: unittest.TestCase, gen: Generator[Any, Any, Any],
                      *filenos: int) -> None:
    _done(case, gen, *filenos)


def _track(case: unittest.IsolatedAsyncioTestCase, gen: Generator[Any, Any, Any],
           *filenos: int) -> None:
    case.addCleanup(gen.close)
    case.addAsyncCleanup(_done_async, case, gen, *filenos)


async def _join(task: asyncio.Task[Any]) -> None:
    if not task.done():
        task.cancel()
    try:
        await task
    except asyncio.CancelledError:
        pass


class WaitAsyncUnitTest(unittest.IsolatedAsyncioTestCase):
    """Drive original socket generators without loading a native library."""

    def _pair(self) -> tuple[socket.socket, socket.socket]:
        first, second = socket.socketpair()
        self.addCleanup(first.close)
        self.addCleanup(second.close)
        first.setblocking(False)
        second.setblocking(False)
        return first, second

    async def test_returns_value(self) -> None:
        """Read readiness and immediate completion preserve returned values."""
        sock, peer = self._pair()
        peer.send(b"x")

        def operation() -> PQGen[tuple[str, int]]:
            ready = yield Wait.R
            return ("done", ready)

        def immediate() -> PQGen[tuple[str, int]]:
            return ("done", Ready.R)
            yield Wait.R

        for gen in (operation(), immediate()):
            _track(self, gen, sock.fileno())
            self.assertEqual(await wait_async(gen, sock.fileno()), ("done", Ready.R))
            _done(self, gen, sock.fileno())

    async def test_write_ready(self) -> None:
        """A fresh socket wakes for writing without synthesizing RW readiness."""
        sock, _ = self._pair()

        def operation() -> PQGen[int]:
            return (yield Wait.RW)

        gen = operation()
        _track(self, gen, sock.fileno())
        self.assertTrue((await wait_async(gen, sock.fileno())) & Ready.W)
        _done(self, gen, sock.fileno())

    async def test_timeout(self) -> None:
        """Intervals do not restart the whole-call timeout."""
        sock, _ = self._pair()
        received: list[int] = []

        def operation() -> PQGen[None]:
            while True:
                received.append((yield Wait.R))
                self.assertLess(len(received), 20, "whole-call timeout restarted")

        gen = operation()
        _track(self, gen, sock.fileno())
        with self.assertRaises(errors.WaitTimeout) as caught:
            await wait_async(gen, sock.fileno(), timeout=0.05, interval=0.01)
        self.assertEqual(str(caught.exception), "timeout expired")
        self.assertIsInstance(caught.exception, errors.OperationalError)
        self.assertTrue(all(value == 0 for value in received))
        _done(self, gen, sock.fileno())

    async def test_interval(self) -> None:
        """Three quiet intervals deliver three literal zero readiness values."""
        sock, _ = self._pair()

        def operation() -> PQGen[list[int]]:
            received = []
            for _ in range(3):
                received.append((yield Wait.R))
            return received

        gen = operation()
        _track(self, gen, sock.fileno())
        self.assertEqual(await wait_async(gen, sock.fileno(), interval=0.01), [0, 0, 0])
        _done(self, gen, sock.fileno())

    async def test_generator_error_propagates(self) -> None:
        """Both ordinary errors and BaseException escape with full cleanup."""
        sock, _ = self._pair()

        def operation(error: BaseException) -> PQGen[None]:
            yield Wait.W
            raise error

        for error in (ValueError("x"), KeyboardInterrupt("x")):
            gen = operation(error)
            _track(self, gen, sock.fileno())
            with self.assertRaises(type(error)) as caught:
                await wait_async(gen, sock.fileno())
            self.assertIs(type(caught.exception), type(error))
            self.assertEqual(str(caught.exception), "x")
            _done(self, gen, sock.fileno())

    async def test_cancelled_task(self) -> None:
        """Task cancellation closes an unreadable generator and its watchers."""
        sock, _ = self._pair()

        def operation() -> PQGen[None]:
            yield Wait.R

        gen = operation()
        _track(self, gen, sock.fileno())
        task = asyncio.create_task(wait_async(gen, sock.fileno()))
        self.addAsyncCleanup(_join, task)
        try:
            await asyncio.sleep(0)
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
            _done(self, gen, sock.fileno())
        finally:
            await _join(task)

    async def test_wait_conn_async(self) -> None:
        """Connection waits extract values and replace the descriptor each yield."""
        sock, _ = self._pair()
        other, peer = self._pair()
        first, second = sock.fileno(), other.fileno()
        peer.send(b"x")

        def initial() -> PQGenConn[str]:
            yield (first, Wait.W)
            return "connected"

        def switching() -> PQGenConn[tuple[str, int]]:
            yield (first, Wait.W)
            _unregistered(self, first)
            ready = yield (second, Wait.R)
            return ("switched", ready)

        gen = initial()
        _track(self, gen, first)
        self.assertEqual(await wait_conn_async(gen), "connected")
        _done(self, gen, first)
        changed = switching()
        _track(self, changed, first, second)
        self.assertEqual(await wait_conn_async(changed), ("switched", Ready.R))
        _done(self, changed, first, second)

    async def test_interrupted_and_make_lock(self) -> None:
        """Async helpers expose CancelledError/KeyboardInterrupt and asyncio.Lock."""
        self.assertEqual(
            waiting_async.INTERRUPTED, (asyncio.CancelledError, KeyboardInterrupt)
        )
        lock = waiting_async.make_lock()
        self.assertIs(type(lock), asyncio.Lock)
        self.assertFalse(lock.locked())

    async def test_finish_locked_uncontended(self) -> None:
        """Uncontended finish_locked skips cancel and runs finish under lock."""
        lock = waiting_async.make_lock()
        events: list[str] = []

        def cancel() -> None:
            events.append("cancel")

        def finish() -> None:
            self.assertTrue(lock.locked())
            events.append("finish")

        await waiting_async.finish_locked(lock, cancel, finish)
        self.assertEqual(events, ["finish"])
        self.assertFalse(lock.locked())

    async def test_finish_locked_contended(self) -> None:
        """Contended finish_locked calls cancel before awaiting lock release."""
        lock = waiting_async.make_lock()
        acquired = asyncio.Event()
        cancelled = asyncio.Event()
        events: list[str] = []

        async def holder() -> None:
            async with lock:
                acquired.set()
                await cancelled.wait()
                events.append("released")

        task = asyncio.create_task(holder())
        self.addAsyncCleanup(_join, task)
        await acquired.wait()

        def cancel() -> None:
            events.append("cancel")
            cancelled.set()

        def finish() -> None:
            self.assertTrue(lock.locked())
            events.append("finish")

        await waiting_async.finish_locked(lock, cancel, finish)
        await task
        self.assertEqual(events, ["cancel", "released", "finish"])
        self.assertFalse(lock.locked())

    async def test_finish_locked_releases_on_error(self) -> None:
        """Lock is released even when finish raises."""
        lock = waiting_async.make_lock()

        def fail() -> None:
            raise RuntimeError("boom")

        with self.assertRaisesRegex(RuntimeError, "boom"):
            await waiting_async.finish_locked(lock, lambda: None, fail)
        self.assertFalse(lock.locked())

    async def test_assign_attr(self) -> None:
        """Async assign_attr rejects synchronous assignment with exact message."""
        with self.assertRaises(AttributeError) as caught:
            waiting_async.assign_attr(object(), "autocommit", True)
        self.assertEqual(
            str(caught.exception),
            "'autocommit' cannot be assigned on an async connection:"
            " use 'await connection.set_autocommit(value)'",
        )


class WaitAsyncTest(support.AsyncDatabaseTestCase):
    """Check asynchronous protocol ownership against PostgreSQL literals."""

    async def _connect(self) -> PGconn:
        gen = generators.connect(self.conninfo.encode())
        self.addCleanup(gen.close)
        conn = await wait_conn_async(gen, timeout=10)
        self.addCleanup(conn.finish)
        self.addAsyncCleanup(_done_async, self, gen, conn.socket)
        _done(self, gen, conn.socket)
        return conn

    def _results(self, results: list[PGresult]) -> list[PGresult]:
        for result in results:
            self.addCleanup(result.clear)
        return results

    async def _drive(self, conn: PGconn, gen: PQGen[Any], *,
                     timeout: float = 10, interval: float | None = None) -> Any:
        _track(self, gen, conn.socket)
        value = await wait_async(gen, conn.socket, timeout=timeout, interval=interval)
        if isinstance(value, list):
            self._results(value)
        _done(self, gen, conn.socket)
        return value

    async def _execute(self, conn: PGconn, query: bytes) -> list[PGresult]:
        conn.send_query(query)
        return await self._drive(conn, generators.execute(conn))

    def _started(self, conn: PGconn) -> asyncio.Event:
        started = asyncio.Event()
        conn.notice_handler = lambda result: started.set()
        conn.send_query(
            b"do $$ begin raise notice 'started'; perform pg_sleep(30); end $$"
        )
        return started

    async def _cancel(self, conn: PGconn) -> None:
        results = await self._drive(conn, generators.cancel(conn))
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].status, 7)
        self.assertEqual(results[0].error_field(DiagnosticField.SQLSTATE), b"57014")
        self.assertEqual(conn.transaction_status, 0)

    async def test_connect_and_execute(self) -> None:
        """Connect nonblocking and retain both ordered statement results."""
        conn = await self._connect()
        self.assertEqual(conn.status, 0)
        self.assertEqual(conn.nonblocking, 1)
        results = await self._execute(conn, b"select 1 as a; select 2 as b")
        self.assertEqual(len(results), 2)
        self.assertEqual(results[0].get_rows(0, 9), [(b"1",)])
        self.assertEqual(results[1].get_rows(0, 9), [(b"2",)])

    async def test_loop_stays_responsive(self) -> None:
        """A ticker advances at least ten times during a 0.3 second query."""
        conn = await self._connect()
        ticks = 0

        async def ticker() -> None:
            nonlocal ticks
            while True:
                await asyncio.sleep(0.01)
                ticks += 1

        task = asyncio.create_task(ticker())
        self.addAsyncCleanup(_join, task)
        try:
            await self._execute(conn, b"select pg_sleep(0.3)")
            self.assertGreaterEqual(ticks, 10)
        finally:
            await _join(task)

    async def test_cancel_awaiting_task(self) -> None:
        """Cancelling a waiter leaves SQL active until explicit cancel and drain."""
        conn = await self._connect()
        started = self._started(conn)
        gen = generators.execute(conn)
        _track(self, gen, conn.socket)
        task = asyncio.create_task(wait_async(gen, conn.socket, timeout=10))
        self.addAsyncCleanup(_join, task)
        try:
            await asyncio.wait_for(started.wait(), 10)
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
            _done(self, gen, conn.socket)
            self.assertEqual(conn.transaction_status, 1)
            await self._cancel(conn)
            results = await self._execute(conn, b"select 5")
            self.assertEqual(len(results), 1)
            self.assertEqual(results[0].get_rows(0, 9), [(b"5",)])
        finally:
            await _join(task)

    async def test_timeout(self) -> None:
        """Timeout closes the waiter without cancelling the active statement."""
        conn = await self._connect()
        started = self._started(conn)
        gen = generators.execute(conn)
        with self.assertRaises(errors.WaitTimeout) as caught:
            await self._drive(conn, gen, timeout=0.2)
        self.assertEqual(str(caught.exception), "timeout expired")
        _done(self, gen, conn.socket)
        self.assertEqual(conn.transaction_status, 1)
        deadline = time.monotonic() + 10
        while not started.is_set():
            remaining = deadline - time.monotonic()
            self.assertGreater(remaining, 0, "started notice deadline expired")
            support.wait_readable(conn.socket, remaining)
            conn.consume_input()
            conn.is_busy()
        await self._cancel(conn)

    async def test_notifies_interval(self) -> None:
        """A quiet notification interval completes with an empty list."""
        conn = await self._connect()
        self.assertEqual(await self._drive(
            conn, generators.notifies(conn), interval=0.05
        ), [])

    async def test_large_parameter(self) -> None:
        """An eight-megabyte parameter retains its exact SQL length."""
        conn = await self._connect()
        conn.send_query_params(b"select length($1::text)", [b"x" * 8_000_000])
        results = await self._drive(conn, generators.execute(conn))
        self.assertEqual(len(results), 1)
        self.assertEqual(results[0].get_rows(0, 9), [(b"8000000",)])

    @support.only_modes("oracle", "server")
    async def test_connect_refused(self) -> None:
        """A refused TCP connection preserves the literal diagnostic prefix."""
        gen = generators.connect(b"host=127.0.0.1 port=1 sslmode=disable")
        _track(self, gen)
        with self.assertRaises(errors.OperationalError) as caught:
            await wait_conn_async(gen, timeout=10)
        self.assertTrue(str(caught.exception).startswith(
            'connection failed: connection to server at "127.0.0.1", port 1 '
            'failed: Connection refused'
        ), str(caught.exception))
        _done(self, gen)
