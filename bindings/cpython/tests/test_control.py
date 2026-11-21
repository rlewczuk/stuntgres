"""Tests of cluster control: drop_cluster, reset_database, dump, restore."""
from __future__ import annotations

import asyncio
import inspect
import re
import sys
import threading
import time
from typing import Any
from unittest.mock import patch

import stuntgres
from stuntgres import _conn_control
from stuntgres import errors as e
from stuntgres.pq import ext
from tests import support
from tests.dbapi_util import ConnTestCase, run, status
from tests.dbapi_util_async import AsyncConnTestCase, arun, astatus

IN_TRANSACTION = "{}() cannot be used inside a transaction (transaction status INTRANS)"


async def _turn() -> None:
    """Process callbacks already queued, without a timer or polling sleep."""
    event = asyncio.Event()
    asyncio.get_running_loop().call_soon(event.set)
    await asyncio.wait_for(event.wait(), 10)


async def _join_controls(
    tasks: list[asyncio.Task[Any]],
    consumed: set[asyncio.Task[Any]],
    futures: list[asyncio.Future[Any]],
    published: asyncio.Event | None,
    reports: list[dict[str, Any]],
) -> None:
    """Drain owned work before teardown, preserving any primary test failure."""
    primary = sys.exc_info()[1]
    traceback = primary.__traceback__ if primary is not None else None
    failures: list[BaseException] = []
    deadline = time.monotonic() + 10
    cancelled = {task for task in tasks if not task.done()}
    for task in cancelled:
        task.cancel()
    pending: set[asyncio.Future[Any]] = {*tasks, *futures}
    while pending:
        remaining = deadline - time.monotonic()
        if remaining <= 0:
            break
        try:
            _, pending = await asyncio.wait(pending, timeout=remaining)
        except BaseException as exc:
            failures.append(exc)
            pending = {task for task in pending if not task.done()}
    if pending:
        failures.append(AssertionError("control task cleanup exceeded 10 seconds"))
    if published is not None:
        try:
            await asyncio.wait_for(published.wait(), max(0, deadline - time.monotonic()))
        except BaseException as exc:
            failures.append(exc)
    for task in tasks:
        if not task.done() or task in consumed:
            continue
        try:
            task.result()
        except BaseException as exc:
            if not (isinstance(exc, asyncio.CancelledError) and task in cancelled):
                failures.append(exc)
    for future in futures:
        if future.done() and not future.cancelled():
            future.exception()
    if reports:
        failures.append(AssertionError(f"unhandled loop exceptions: {reports!r}"))
    if failures:
        cleanup = AssertionError(f"control cleanup failed: {failures!r}")
        cleanup.__cause__ = failures[0]
        if primary is not None:
            raise primary.with_traceback(traceback) from cleanup
        raise cleanup from failures[0]


class ControlNamesTest(ConnTestCase):
    def test_names(self) -> None:
        self.assertIs(stuntgres.drop_cluster, _conn_control.drop_cluster)
        self.assertIs(stuntgres.libspq_version, _conn_control.libspq_version)
        self.assertEqual(
            str(inspect.signature(stuntgres.drop_cluster)),
            "(host: 'str' = 'localhost', port: 'int | str' = 5432) -> 'None'",
        )
        conn = self.connect()
        for name in ("reset_database", "dump", "restore"):
            self.assertTrue(callable(getattr(conn, name)), name)

    def test_not_inside_a_transaction(self) -> None:
        conn = self.connect()
        run(conn, "select 1")
        for name, args in (("reset_database", ()), ("dump", ()), ("restore", (b"",))):
            with self.assertRaises(e.ProgrammingError) as caught:
                getattr(conn, name)(*args)
            self.assertEqual(str(caught.exception), IN_TRANSACTION.format(name))
        self.assertEqual(status(conn), "INTRANS")
        conn.close()
        with self.assertRaises(e.OperationalError) as caught_closed:
            conn.dump()
        self.assertEqual(str(caught_closed.exception), "the connection is closed")


class ControlWithoutLibspqTest(ConnTestCase):
    """With the test seam's libpq loaded the extensions do not exist."""

    modes = ("oracle", "server")

    def refused(self, symbol: str, call: Any, *args: Any) -> None:
        with self.assertRaises(e.NotSupportedError) as caught:
            call(*args)
        self.assertEqual(
            str(caught.exception), f"{symbol} is not available in the loaded library"
        )

    def test_module_functions(self) -> None:
        self.refused("PQXversion", stuntgres.libspq_version)
        self.refused("PQXclusterDrop", stuntgres.drop_cluster)
        self.refused("PQXclusterDrop", stuntgres.drop_cluster, "elsewhere", 5433)

    def test_connection_methods(self) -> None:
        conn = self.connect(autocommit=True)
        self.refused("PQXreset", conn.reset_database)
        self.refused("PQXdump", conn.dump)
        self.refused("PQXrestore", conn.restore, b"data")
        self.assertEqual(run(conn, "select 1"), [(b"1",)])
        self.assertFalse(conn.lock.locked())


class AsyncControlWithoutLibspqTest(AsyncConnTestCase):
    modes = ("oracle", "server")

    async def test_connection_methods(self) -> None:
        conn = await self.connect(autocommit=True)
        for symbol, call, args in (
            ("PQXreset", conn.reset_database, ()),
            ("PQXdump", conn.dump, ()),
            ("PQXrestore", conn.restore, (b"data",)),
        ):
            with self.assertRaises(e.NotSupportedError) as caught:
                await call(*args)
            self.assertEqual(
                str(caught.exception),
                f"{symbol} is not available in the loaded library",
            )
        self.assertEqual(await arun(conn, "select 1"), [(b"1",)])
        self.assertFalse(conn.lock.locked())
        await arun(conn, "begin")
        with self.assertRaises(e.ProgrammingError) as caught_txn:
            await conn.dump()
        self.assertEqual(str(caught_txn.exception), IN_TRANSACTION.format("dump"))


class ControlTest(ConnTestCase):
    """Against libspq: expectations from docs/LIBSPQ.md sections 5.1 and 6."""

    modes = ("native",)

    def table_count(self, conn: Any) -> bytes | None:
        return run(conn, "select count(*) from pg_class where relname = 'kept'")[0][0]

    def test_version(self) -> None:
        self.assertRegex(stuntgres.libspq_version(), r"^\d+\.\d+\.\d+$")

    def test_reset_database(self) -> None:
        conn = self.connect(autocommit=True)
        run(conn, "create table kept (a int4)")
        run(conn, "insert into kept values (1)")
        self.assertIsNone(conn.reset_database())
        self.assertEqual(self.table_count(conn), b"0")
        self.assertEqual(run(conn, "select current_user"), [(b"test",)])
        self.assertEqual(status(conn), "IDLE")

    def test_dump_and_restore(self) -> None:
        conn = self.connect(autocommit=True)
        run(conn, "create table kept (a int4, b text)")
        run(conn, "insert into kept values (1, 'one'), (2, NULL)")
        data = conn.dump()
        self.assertIsInstance(data, bytes)
        self.assertGreater(len(data), 0)
        run(conn, "drop table kept")
        self.assertIsNone(conn.restore(data))
        self.assertEqual(
            run(conn, "select a, b from kept order by a"),
            [(b"1", b"one"), (b"2", None)],
        )
        conn.reset_database()
        conn.restore(bytearray(data))
        self.assertEqual(self.table_count(conn), b"1")
        conn.reset_database()
        self.assertIsNone(conn.restore(memoryview(data)))
        self.assertEqual(
            run(conn, "select a, b from kept order by a"),
            [(b"1", b"one"), (b"2", None)],
        )
        with self.assertRaises(e.OperationalError) as caught:
            conn.restore(b"this is no dump")
        self.assertTrue(str(caught.exception).startswith("restore failed: "))

    def test_drop_cluster(self) -> None:
        conninfo = support.backend.acquire()
        self.addCleanup(support.backend.release, conninfo)
        host = support.conninfo_dict(conninfo)["host"]
        conn = stuntgres.connect(conninfo, autocommit=True)
        self.addCleanup(conn.close)
        run(conn, "create table kept (a int4)")
        with self.assertRaises(e.OperationalError) as caught:
            stuntgres.drop_cluster(host)
        self.assertTrue(str(caught.exception).startswith("cluster_drop failed: "))
        conn.close()
        self.assertIsNone(stuntgres.drop_cluster(host))
        self.assertIsNone(stuntgres.drop_cluster(host, 5432))
        again = stuntgres.connect(conninfo, autocommit=True)
        self.addCleanup(again.close)
        self.assertEqual(self.table_count(again), b"0")

    def test_clusters_do_not_see_each_other(self) -> None:
        # The check the DB-API design left for native mode (prelim-takeaways 1).
        conninfos: list[str] = []
        conns: list[Any] = []
        for _ in range(2):
            conninfo = support.backend.acquire()
            self.addCleanup(support.backend.release, conninfo)
            conninfos.append(conninfo)
            conn = stuntgres.connect(conninfo)
            self.addCleanup(conn.close)
            conns.append(conn)
        same = stuntgres.connect(conninfos[0])
        self.addCleanup(same.close)
        run(conns[0], "create table kept (a int4)")
        self.assertEqual(self.table_count(same), b"0")
        conns[0].commit()
        same.rollback()
        self.assertEqual(self.table_count(same), b"1")
        self.assertEqual(self.table_count(conns[1]), b"0")
        options = support.conninfo_dict(conninfos[0])
        self.addCleanup(stuntgres.drop_cluster, options["host"], 5433)
        options["port"] = "5433"
        other_port = stuntgres.connect(" ".join(f"{k}={v}" for k, v in options.items()))
        self.addCleanup(other_port.close)
        self.assertEqual(self.table_count(other_port), b"0")


class AsyncControlTest(AsyncConnTestCase):
    modes = ("native",)

    async def test_reset_dump_restore(self) -> None:
        conn = await self.connect(autocommit=True)
        await arun(conn, "create table kept (a int4)")
        await arun(conn, "insert into kept values (1)")
        data = await conn.dump()
        self.assertIsInstance(data, bytes)
        self.assertIsNone(await conn.reset_database())
        count = "select count(*) from pg_class where relname = 'kept'"
        self.assertEqual(await arun(conn, count), [(b"0",)])
        self.assertIsNone(await conn.restore(data))
        self.assertEqual(await arun(conn, "select a from kept"), [(b"1",)])
        self.assertFalse(conn.lock.locked())
        self.assertTrue(re.match(r"^\d+\.\d+\.\d+$", stuntgres.libspq_version()))

    async def test_cancellation_drains_control(self) -> None:
        loop = asyncio.get_running_loop()
        handler = loop.get_exception_handler()
        reports: list[dict[str, Any]] = []
        loop.set_exception_handler(lambda _loop, context: reports.append(context))
        try:
            for case in ("reset", "dump", "restore", "invalid_restore"):
                with self.subTest(case=case):
                    await self.cancellation_case(case, reports)
        finally:
            loop.set_exception_handler(handler)
        self.assertEqual(reports, [])

    async def cancellation_case(
        self, case: str, reports: list[dict[str, Any]]
    ) -> None:
        loop = asyncio.get_running_loop()
        conn = await self.connect(autocommit=True)
        peer = await self.connect(autocommit=True)
        await conn.reset_database()
        await arun(conn, "create table kept (a int4, b text)")
        await arun(conn, "insert into kept values (1, 'one'), (2, NULL)")
        data = await conn.dump()
        if case == "restore":
            await arun(conn, "delete from kept")
            await arun(conn, "insert into kept values (99, 'sentinel')")
        symbol = "restore" if case == "invalid_restore" else case
        method = "reset_database" if case == "reset" else symbol
        args = (b"this is no dump",) if case == "invalid_restore" else (data,)
        if symbol != "restore":
            args = ()
        sql = "select a, b from kept order by a"
        expected = [(b"1", b"one"), (b"2", None)]
        if case == "reset":
            sql = "select count(*) from pg_class where relname = 'kept'"
            expected = [(b"0",)]
        entered, native_done, published = (asyncio.Event() for _ in range(3))
        competitor_entered = asyncio.Event()
        before, after = threading.Event(), threading.Event()
        tasks: list[asyncio.Task[Any]] = []
        consumed: set[asyncio.Task[Any]] = set()
        futures: list[asyncio.Future[Any]] = []
        results: list[Any] = []
        errors: list[BaseException] = []
        publications: list[bool] = []
        worker: list[int] = []
        original, note = getattr(ext, symbol), conn._note_status
        submit = loop.run_in_executor

        def native(*native_args: Any) -> Any:
            worker.append(threading.get_ident())
            loop.call_soon_threadsafe(entered.set)
            if not before.wait(10):
                raise AssertionError("pre-native gate exceeded 10 seconds")
            try:
                result = original(*native_args)
                results.append(result)
                return result
            except BaseException as exc:
                errors.append(exc)
                raise
            finally:
                loop.call_soon_threadsafe(native_done.set)
                if not after.wait(10):
                    raise AssertionError("post-native gate exceeded 10 seconds")

        def note_status() -> None:
            note()
            if worker and threading.get_ident() == worker[0]:
                publications.append(conn.lock.locked())
                loop.call_soon_threadsafe(published.set)

        def execute(executor: Any, function: Any, *call_args: Any) -> Any:
            future = submit(executor, function, *call_args)
            futures.append(future)
            return future

        async def compete() -> Any:
            competitor_entered.set()
            rows = await arun(conn, sql)
            self.assertEqual(publications, [True])
            return rows

        with patch.object(ext, symbol, native), patch.object(
            conn, "_note_status", note_status
        ), patch.object(loop, "run_in_executor", execute):
            try:
                control = asyncio.create_task(getattr(conn, method)(*args))
                tasks.append(control)
                await asyncio.wait_for(entered.wait(), 10)
                control.cancel("first cancellation")
                await _turn()
                self.assertFalse(control.done())
                self.assertTrue(conn.lock.locked())
                competitor = asyncio.create_task(compete())
                tasks.append(competitor)
                await asyncio.wait_for(competitor_entered.wait(), 10)
                self.assertFalse(competitor.done())
                control.cancel("second cancellation")
                await _turn()
                self.assertFalse(control.done())
                self.assertTrue(conn.lock.locked())
                self.assertFalse(competitor.done())
                before.set()
                await asyncio.wait_for(native_done.wait(), 10)
                self.assertEqual(await asyncio.wait_for(arun(peer, sql), 10), expected)
                if case == "invalid_restore":
                    self.assertEqual(len(errors), 1)
                    self.assertIsInstance(errors[0], e.OperationalError)
                    self.assertTrue(str(errors[0]).startswith("restore failed: "))
                else:
                    self.assertEqual(errors, [])
                control.cancel("third cancellation")
                await _turn()
                self.assertFalse(control.done())
                self.assertTrue(conn.lock.locked())
                self.assertFalse(competitor.done())
                self.assertEqual(publications, [])
                after.set()
                done, _ = await asyncio.wait([control, competitor], timeout=10)
                self.assertEqual(done, {control, competitor})
                with self.assertRaises(asyncio.CancelledError) as caught:
                    control.result()
                consumed.add(control)
                self.assertEqual(caught.exception.args, ("first cancellation",))
                self.assertEqual(competitor.result(), expected)
                consumed.add(competitor)
                self.assertEqual(publications, [True])
                self.assertEqual(len(worker), 1)
                self.assertEqual(len(futures), 1)
                future = futures[0]
                self.assertTrue(future.done())
                self.assertFalse(future.cancelled())
                # asyncio's diagnostic flag is cleared only by retrieving an error.
                self.assertFalse(future._log_traceback)
                self.assertIs(future.exception(), errors[0] if errors else None)
                if not errors:
                    self.assertIs(future.result(), results[0])
                self.assertEqual(await astatus(conn), "IDLE")
                self.assertFalse(conn.broken)
                self.assertFalse(conn.lock.locked())
            finally:
                before.set()
                after.set()
                await _join_controls(
                    tasks, consumed, futures,
                    published if entered.is_set() else None, reports
                )
        await conn.close()
        if case == "dump":
            owned = results[0]
            self.assertIsInstance(owned, bytes)
            self.assertGreater(len(owned), 0)
            await peer.reset_database()
            self.assertIsNone(await peer.restore(owned))
            self.assertEqual(
                await arun(peer, "select a, b from kept order by a"),
                [(b"1", b"one"), (b"2", None)],
            )
        await peer.close()
