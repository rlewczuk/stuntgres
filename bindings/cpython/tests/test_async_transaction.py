"""Tests of the asyncio transaction blocks, notifies() and task cancellation."""
from __future__ import annotations

import asyncio
import logging
import socket
import sys
import time
import traceback
from typing import Any

from stuntgres import errors as e
from stuntgres import generators, pq
from stuntgres._conn_core import Notify
from stuntgres.connection_async import AsyncConnection
from stuntgres.transaction import BaseTransaction, Rollback
from stuntgres.transaction_async import AsyncTransaction
from tests import support
from tests.dbapi_util_async import AsyncConnTestCase, arun, astatus

SLEEP = "do $$ begin raise notice 'started'; perform pg_sleep(30); end $$"


async def _cancel_and_join(
    tasks: list[asyncio.Task[Any]], consumed: set[asyncio.Task[Any]]
) -> None:
    """Join owned tasks without hiding the test's failure or unconsumed errors."""
    primary = sys.exc_info()[1]
    primary_traceback = primary.__traceback__ if primary is not None else None
    interruption: BaseException | None = None
    cancelled = {task for task in tasks if not task.done()}
    for task in cancelled:
        task.cancel()
    failures: list[BaseException] = []
    pending = set(tasks)
    deadline = time.monotonic() + 10
    while pending:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            break
        try:
            _, pending = await asyncio.wait(pending, timeout=remaining)
        except BaseException as exc:
            if primary is None:
                primary = interruption = exc
                primary_traceback = exc.__traceback__
            elif exc is not primary:
                failures.append(exc)
            pending = {task for task in pending if not task.done()}
    if pending:
        failures.append(
            asyncio.TimeoutError(
                "task cleanup exceeded 10 seconds: "
                + ", ".join(task.get_name() for task in pending)
            )
        )
    for task in tasks:
        if not task.done() or task in consumed:
            continue
        try:
            task.result()
        except BaseException as exc:
            if exc is primary:
                continue
            if isinstance(exc, asyncio.CancelledError) and task in cancelled:
                continue
            failures.append(exc)
    if failures:
        cleanup = AssertionError(
            "task cleanup failed:\n"
            + "\n".join(
                "".join(traceback.format_exception(type(exc), exc, exc.__traceback__))
                for exc in failures
            )
        )
        cleanup.__cause__ = failures[0]
        if primary is not None:
            raise primary.with_traceback(primary_traceback) from cleanup
        raise cleanup from failures[0]
    if interruption is not None:
        raise interruption.with_traceback(primary_traceback)


class AsyncTransactionTest(AsyncConnTestCase):
    async def asyncSetUp(self) -> None:
        self.conn = await self.connect(autocommit=True)
        await self.conn.execute("create table t (id int primary key)")

    async def ids(self) -> list[int]:
        cur = await self.conn.execute("select id from t order by id")
        return [row[0] for row in await cur.fetchall()]

    async def test_commit_and_rollback(self) -> None:
        conn = self.conn
        tx = conn.transaction()
        self.assertIs(type(tx), AsyncTransaction)
        self.assertIsInstance(tx, BaseTransaction)
        self.assertEqual(AsyncTransaction.__module__, "stuntgres")
        async with tx as entered:
            self.assertIs(entered, tx)
            self.assertEqual(await astatus(conn), "INTRANS")
            await conn.execute("insert into t values (1)")
        self.assertEqual(await astatus(conn), "IDLE")
        with self.assertRaises(ValueError):
            async with conn.transaction():
                await conn.execute("insert into t values (2)")
                raise ValueError("stop")
        self.assertEqual(await self.ids(), [1])
        self.assertIs(conn.lock.locked(), False)

    async def test_nested_and_rollback_exception(self) -> None:
        conn = self.conn
        async with conn.transaction() as outer:
            await conn.execute("insert into t values (1)")
            async with conn.transaction("sp") as inner:
                self.assertEqual(inner.savepoint_name, "sp")
                await conn.execute("insert into t values (2)")
                raise Rollback
            async with conn.transaction() as third:
                self.assertEqual(third.savepoint_name, "_sg_tx_2")
                await conn.execute("insert into t values (3)")
            with self.assertRaises(e.DataError):
                async with conn.transaction():
                    await conn.execute("select 1/0")
            self.assertEqual(await astatus(conn), "INTRANS")
            self.assertIsNone(outer.savepoint_name)
        self.assertEqual(await self.ids(), [1, 3])
        async with conn.transaction() as outer:
            await conn.execute("insert into t values (4)")
            async with conn.transaction():
                raise Rollback(outer)
        self.assertEqual(await self.ids(), [1, 3])
        async with conn.transaction(force_rollback=True):
            await conn.execute("insert into t values (5)")
        self.assertEqual(await self.ids(), [1, 3])
        self.assertEqual(conn._num_transactions, 0)

    async def test_commit_is_refused_inside(self) -> None:
        conn = self.conn
        async with conn.transaction():
            with self.assertRaises(e.ProgrammingError) as caught:
                await conn.commit()
            self.assertEqual(
                str(caught.exception),
                "commit() cannot be used inside a transaction() block",
            )
            with self.assertRaises(e.ProgrammingError):
                await conn.set_autocommit(False)

    async def test_closed_connection(self) -> None:
        conn = await self.connect(autocommit=True)
        with self.assertRaises(ValueError):
            async with conn.transaction():
                await conn.close()
                raise ValueError("stop")
        with self.assertRaises(e.OperationalError) as caught:
            async with conn.transaction():
                self.fail("entered")  # pragma: no cover
        self.assertEqual(str(caught.exception), "the connection is closed")


class AsyncNotifyTest(AsyncConnTestCase):
    async def asyncSetUp(self) -> None:
        self.listener = await self.connect(autocommit=True)
        self.sender = await self.connect(autocommit=True)
        await self.listener.execute("listen chan")
        async with self.sender.lock:
            self.pid = self.sender.info.backend_pid

    async def take(self, **kwargs: Any) -> list[Notify]:
        return [notify async for notify in self.listener.notifies(**kwargs)]

    async def test_nothing_arrived(self) -> None:
        self.assertEqual(await self.take(timeout=0), [])
        started = time.monotonic()
        self.assertEqual(await self.take(timeout=0.2), [])
        self.assertGreaterEqual(time.monotonic() - started, 0.2)
        self.assertIs(self.listener.lock.locked(), False)

    async def test_notifications(self) -> None:
        await self.sender.execute("notify chan, 'one'; notify chan, 'two'")
        self.assertEqual(
            await self.take(timeout=10, stop_after=1), [Notify("chan", "one", self.pid)]
        )
        self.assertEqual(
            await self.take(timeout=10, stop_after=1), [Notify("chan", "two", self.pid)]
        )
        self.assertEqual(await self.take(timeout=0), [])

    async def test_waiting_task_is_woken(self) -> None:
        consumed: set[asyncio.Task[Any]] = set()
        task = asyncio.create_task(self.take(timeout=10, stop_after=2))
        try:
            await asyncio.sleep(0)
            await self.sender.execute("notify chan, 'a'")
            await self.sender.execute("notify chan, 'b'")
            got = await asyncio.wait_for(task, 10)
            consumed.add(task)
            self.assertEqual([n.payload for n in got], ["a", "b"])
        finally:
            await _cancel_and_join([task], consumed)

    async def test_the_loop_body_may_use_the_connection(self) -> None:
        await self.sender.execute("notify chan, 'six'")
        answers = []
        async for notify in self.listener.notifies(timeout=10, stop_after=1):
            cur = await self.listener.execute("select 2")
            answers.append((notify.payload, await cur.fetchone()))
        self.assertEqual(answers, [("six", (2,))])

    async def test_handlers(self) -> None:
        got: list[Notify] = []
        self.listener.add_notify_handler(got.append)
        await self.sender.execute("notify chan, 'eight'")
        deadline = time.monotonic() + 10
        while not got and time.monotonic() < deadline:
            self.assertEqual(await self.take(timeout=0.05), [])
        self.assertEqual(got, [Notify("chan", "eight", self.pid)])
        self.listener.remove_notify_handler(got.append)

    async def test_close_while_another_task_listens(self) -> None:
        consumed: set[asyncio.Task[Any]] = set()
        task = asyncio.create_task(self.take())
        try:
            await asyncio.sleep(0)
            started = time.monotonic()
            await self.listener.close()
            self.assertLess(time.monotonic() - started, 5.0)
            with self.assertRaises(e.OperationalError) as caught:
                await asyncio.wait_for(task, 10)
            consumed.add(task)
            self.assertEqual(str(caught.exception), "the connection is closed")
        finally:
            await _cancel_and_join([task], consumed)

    async def test_cancelled_while_waiting(self) -> None:
        consumed: set[asyncio.Task[Any]] = set()
        task = asyncio.create_task(self.take())
        try:
            await asyncio.sleep(0)
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
            consumed.add(task)
            self.assertIs(self.listener.closed, False)
            self.assertIs(self.listener.lock.locked(), False)
            cur = await self.listener.execute("select 1")
            self.assertEqual(await cur.fetchone(), (1,))
        finally:
            await _cancel_and_join([task], consumed)


class AsyncCancelTest(AsyncConnTestCase):
    async def start(self, **kwargs: Any) -> tuple[Any, Any, Any]:
        """Start the sleeping statement in a task; return when it runs."""
        conn = await self.connect(**kwargs)
        started = asyncio.Event()
        conn.add_notice_handler(lambda diag: started.set())
        cur = conn.cursor()
        transferred = False
        task = asyncio.create_task(cur.execute(SLEEP))
        try:
            await asyncio.wait_for(started.wait(), 10)
            transferred = True
            return conn, cur, task
        finally:
            if not transferred:
                await _cancel_and_join([task], set())

    async def test_cancelled_task_in_autocommit(self) -> None:
        consumed: set[asyncio.Task[Any]] = set()
        conn, cur, task = await self.start(autocommit=True)
        try:
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
            consumed.add(task)
            self.assertIs(conn.closed, False)
            self.assertEqual(await astatus(conn), "IDLE")
            self.assertIs(conn.lock.locked(), False)
            self.assertIsNone(cur.pgresult)
            loop = asyncio.get_running_loop()
            self.assertIs(loop.remove_reader(conn.fileno()), False)
            self.assertEqual(await (await conn.execute("select 1")).fetchone(), (1,))
        finally:
            await _cancel_and_join([task], consumed)

    async def test_cancelled_task_in_a_transaction(self) -> None:
        consumed: set[asyncio.Task[Any]] = set()
        conn, cur, task = await self.start()
        try:
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
            consumed.add(task)
            self.assertEqual(await astatus(conn), "INERROR")
            with self.assertRaises(e.InternalError) as caught:
                await conn.execute("select 1")
            self.assertEqual(caught.exception.sqlstate, "25P02")
            await conn.rollback()
            self.assertEqual(await (await conn.execute("select 1")).fetchone(), (1,))
        finally:
            await _cancel_and_join([task], consumed)

    async def test_timeout_of_the_caller(self) -> None:
        conn = await self.connect(autocommit=True)
        with self.assertRaises(asyncio.TimeoutError):
            await asyncio.wait_for(conn.execute("select pg_sleep(30)"), 0.3)
        self.assertEqual(await astatus(conn), "IDLE")
        self.assertEqual(await (await conn.execute("select 1")).fetchone(), (1,))

    async def test_cancelled_inside_a_transaction_block(self) -> None:
        conn = await self.connect(autocommit=True)
        await conn.execute("create table t (id int)")
        started = asyncio.Event()
        conn.add_notice_handler(lambda diag: started.set())

        async def work() -> None:
            async with conn.transaction():
                await conn.execute("insert into t values (1)")
                await conn.execute(SLEEP)

        consumed: set[asyncio.Task[Any]] = set()
        task = asyncio.create_task(work())
        try:
            await asyncio.wait_for(started.wait(), 10)
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await task
            consumed.add(task)
            self.assertEqual(await astatus(conn), "IDLE")
            self.assertEqual(conn._num_transactions, 0)
            cur = await conn.execute("select count(*) from t")
            self.assertEqual(await cur.fetchone(), (0,))
        finally:
            await _cancel_and_join([task], consumed)

    async def test_second_cancel_closes_the_connection(self) -> None:
        consumed: set[asyncio.Task[Any]] = set()
        conn, cur, task = await self.start(autocommit=True)
        try:
            with self.assertLogs("stuntgres", logging.WARNING) as logs:
                task.cancel()
                await asyncio.sleep(0)
                task.cancel()
                with self.assertRaises(asyncio.CancelledError):
                    await task
                consumed.add(task)
            self.assertEqual(
                [record.getMessage() for record in logs.records],
                [
                    "cannot end the interrupted statement (CancelledError: ):"
                    " closing the connection"
                ],
            )
            self.assertIs(conn.closed, True)
            self.assertIs(conn.broken, True)
            self.assertIs(conn.lock.locked(), False)
            with self.assertRaises(e.OperationalError) as caught:
                await conn.execute("select 1")
            self.assertEqual(str(caught.exception), "the connection is lost")
        finally:
            await _cancel_and_join([task], consumed)

    async def test_cancel_method_from_another_task(self) -> None:
        consumed: set[asyncio.Task[Any]] = set()
        conn, cur, task = await self.start(autocommit=True)
        try:
            await conn.cancel_safe()
            with self.assertRaises(e.OperationalError) as caught:
                await asyncio.wait_for(task, 10)
            consumed.add(task)
            self.assertEqual(type(caught.exception).__name__, "QueryCanceled")
            self.assertEqual(caught.exception.sqlstate, "57014")
            self.assertEqual(await (await conn.execute("select 1")).fetchone(), (1,))
        finally:
            await _cancel_and_join([task], consumed)


class AsyncSharingTest(AsyncConnTestCase):
    async def test_close_while_another_task_waits(self) -> None:
        conn = await self.connect(autocommit=True)
        running = asyncio.Event()

        async def worker() -> Any:
            async with conn.lock:
                conn.pgconn.notice_handler = lambda result: running.set()
                conn.pgconn.send_query(
                    b"do $$ begin raise notice 'started'; perform pg_sleep(30); end $$"
                )
                results = await conn.wait(generators.execute(conn.pgconn))
            return [r.error_field(pq.DiagnosticField.SQLSTATE) for r in results]

        consumed: set[asyncio.Task[Any]] = set()
        task = asyncio.create_task(worker())
        try:
            await asyncio.wait_for(running.wait(), 10)
            await conn.close()
            self.assertEqual(await asyncio.wait_for(task, 10), [b"57014"])
            consumed.add(task)
            self.assertIs(conn.closed, True)
        finally:
            await _cancel_and_join([task], consumed)

    async def test_notice_handlers(self) -> None:
        conn = await self.connect(autocommit=True)
        seen: list[Any] = []
        conn.add_notice_handler(lambda diag: seen.append(diag.message_primary))
        await arun(conn, "do $$ begin raise notice 'async notice'; end $$")
        self.assertEqual(seen, ["async notice"])

    async def test_tasks_share_a_connection(self) -> None:
        conn = await self.connect(autocommit=True)

        async def worker(number: int) -> list[Any]:
            return [
                (await arun(conn, f"select {number * 100 + i}"))[0][0]
                for i in range(10)
            ]

        tasks: list[asyncio.Task[Any]] = []
        consumed: set[asyncio.Task[Any]] = set()
        try:
            for n in range(4):
                tasks.append(asyncio.create_task(worker(n)))
            results = await asyncio.gather(*tasks)
            consumed.update(tasks)
            for number, got in enumerate(results):
                self.assertEqual(got, [str(number * 100 + i).encode() for i in range(10)])
        finally:
            await _cancel_and_join(tasks, consumed)

    async def test_cancel_safe(self) -> None:
        conn = await self.connect(autocommit=True)
        conn.cancel()
        await conn.cancel_safe()
        await conn.cancel_safe(timeout=1.0)
        self.assertEqual(await arun(conn, "select 1"), [(b"1",)])

    @support.only_modes("oracle", "server")
    async def test_connect_timeout(self) -> None:
        silent = socket.socket()
        self.addCleanup(silent.close)
        silent.bind(("127.0.0.1", 0))
        silent.listen(1)
        port = silent.getsockname()[1]
        ticks = 0

        async def ticker() -> None:
            nonlocal ticks
            while True:
                await asyncio.sleep(0.01)
                ticks += 1

        task = asyncio.create_task(ticker())
        try:
            started = time.monotonic()
            with self.assertRaises(e.ConnectionTimeout) as caught:
                await AsyncConnection.connect(
                    f"host=127.0.0.1 port={port} dbname=x user=y sslmode=disable"
                    " gssencmode=disable",
                    connect_timeout=1,
                )
            elapsed = time.monotonic() - started
            self.assertEqual(str(caught.exception), "connection timeout expired")
            self.assertGreaterEqual(elapsed, 2.0)
            self.assertLess(elapsed, 10.0)
            self.assertGreater(ticks, 50)
        finally:
            await _cancel_and_join([task], set())
