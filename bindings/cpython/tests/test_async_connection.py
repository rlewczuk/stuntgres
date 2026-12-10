"""Tests of AsyncConnection: the twin of Connection."""
from __future__ import annotations

import asyncio
import time
from typing import Any
from unittest import mock

from stuntgres import errors as e
from stuntgres import rows, waiting_async
from stuntgres._connection_base import BaseConnection
from stuntgres._gentypes import Ready, Wait
from stuntgres._types import IsolationLevel
from stuntgres.connection_async import AsyncConnection
from tests import support
from tests.dbapi_util_async import AsyncConnTestCase, arun, astatus

SHOW = (
    "select current_setting('transaction_isolation'),"
    " current_setting('transaction_read_only'),"
    " current_setting('transaction_deferrable')"
)


class AsyncConnectionTest(AsyncConnTestCase):
    async def test_connect(self) -> None:
        conn = await self.connect()
        self.assertIs(type(conn), AsyncConnection)
        self.assertIsInstance(conn, BaseConnection)
        self.assertEqual(AsyncConnection.__module__, "stuntgres")
        self.assertRegex(
            repr(conn), r"^<stuntgres\.AsyncConnection \[open\] at 0x[0-9a-f]+>$"
        )
        self.assertIs(type(conn.lock), asyncio.Lock)
        self.assertIs(conn.autocommit, False)
        self.assertIs(conn.row_factory, rows.tuple_row)
        self.assertIsNone(conn.cursor_factory)
        self.assertEqual(await astatus(conn), "IDLE")
        given = support.conninfo_dict(self.conninfo)
        self.assertEqual(conn.info.dbname, given["dbname"])
        loop = asyncio.get_running_loop()
        self.assertIs(loop.remove_reader(conn.fileno()), False)
        self.assertIs(loop.remove_writer(conn.fileno()), False)

    async def test_connect_arguments(self) -> None:
        class Factory:
            pass

        given = support.conninfo_dict(self.conninfo)
        conn = await AsyncConnection.connect(
            "", autocommit=True, row_factory=rows.dict_row, cursor_factory=Factory,
            application_name="it's me", **given,
        )
        self.addAsyncCleanup(conn.close)
        self.assertIs(conn.autocommit, True)
        self.assertIs(conn.row_factory, rows.dict_row)
        self.assertIs(conn.cursor_factory, Factory)
        self.assertEqual(conn.info.parameter_status("application_name"), "it's me")

    async def test_connection_errors(self) -> None:
        with self.assertRaises(e.ProgrammingError) as caught:
            await AsyncConnection.connect("nosuch=1")
        self.assertEqual(str(caught.exception), 'invalid connection option "nosuch"')
        with self.assertRaises(e.OperationalError) as caught2:
            await AsyncConnection.connect(self.conninfo, options="-c nosuch_setting=1")
        self.assertIn(
            'unrecognized configuration parameter "nosuch_setting"',
            str(caught2.exception),
        )

    async def test_close(self) -> None:
        conn = await self.connect()
        await conn.close()
        self.assertIs(conn.closed, True)
        self.assertIs(conn.broken, False)
        await conn.close()
        for call in (conn.commit, conn.rollback):
            with self.assertRaises(e.OperationalError) as caught:
                await call()
            self.assertEqual(str(caught.exception), "the connection is closed")
        with self.assertRaises(e.OperationalError):
            conn.cursor()
        self.assertIs(conn.lock.locked(), False)

    async def test_close_does_not_wait_for_a_statement(self) -> None:
        conn = await self.connect()
        conn.pgconn.send_query(b"select pg_sleep(30)")
        started = time.monotonic()
        await conn.close()
        self.assertLess(time.monotonic() - started, 10.0)
        self.assertIs(conn.closed, True)

    async def test_close_does_not_suppress_note_status(self) -> None:
        conn = await self.connect()
        in_wait = asyncio.Event()
        cancelled = asyncio.Event()
        observed: list[tuple[bool, bool, bool]] = []
        real_cancel = conn._cancel_handle

        class SpyCancel:
            def cancel(self) -> None:
                real_cancel.cancel()
                cancelled.set()

        async def fake_ready_once(
            fileno: int, wait: int, seconds: float | None
        ) -> int:
            in_wait.set()
            await asyncio.wait_for(cancelled.wait(), 10)
            return int(Ready.R)

        def gen() -> Any:
            yield Wait.R
            conn.pgconn.finish()
            return None

        async def worker() -> None:
            async with conn.lock:
                await conn.wait(gen())
                observed.append((conn._closed, conn._broken, conn.broken))

        with (
            mock.patch.object(conn, "_cancel_handle", SpyCancel()),
            mock.patch.object(waiting_async, "_ready_once", fake_ready_once),
        ):
            worker_task = asyncio.create_task(worker())
            close_task: asyncio.Task[None] | None = None
            try:
                await asyncio.wait_for(in_wait.wait(), 10)
                close_task = asyncio.create_task(conn.close())
                await asyncio.wait_for(
                    asyncio.gather(worker_task, close_task), 10
                )
            finally:
                cancelled.set()
                for task in (worker_task, close_task):
                    if task is not None and not task.done():
                        task.cancel()
                        try:
                            await task
                        except asyncio.CancelledError:
                            pass
        self.assertEqual(observed, [(False, True, True)])
        self.assertEqual((conn.closed, conn.broken), (True, False))

    async def test_transactions(self) -> None:
        conn = await self.connect()
        other = await self.connect(autocommit=True)
        await arun(conn, "create table t (id int primary key)")
        self.assertEqual(await astatus(conn), "INTRANS")
        count = "select count(*) from pg_class where relname = 't'"
        self.assertEqual(await arun(other, count), [(b"0",)])
        await conn.commit()
        self.assertEqual(await astatus(conn), "IDLE")
        self.assertEqual(await arun(other, count), [(b"1",)])
        await arun(conn, "insert into t values (1)")
        await conn.rollback()
        self.assertEqual(await arun(other, "select count(*) from t"), [(b"0",)])
        with self.assertRaises(e.DataError) as caught:
            await arun(conn, "select 1/0")
        self.assertEqual(type(caught.exception).__name__, "DivisionByZero")
        self.assertEqual(await astatus(conn), "INERROR")
        self.assertIs(conn.lock.locked(), False)
        await conn.rollback()
        await conn.commit()
        self.assertEqual(await astatus(conn), "IDLE")

    async def test_attributes_are_set_with_methods(self) -> None:
        conn = await self.connect()
        cases: dict[str, Any] = {
            "autocommit": True,
            "isolation_level": IsolationLevel.SERIALIZABLE,
            "read_only": True,
            "deferrable": True,
        }
        for name, value in cases.items():
            with self.assertRaises(AttributeError) as caught:
                setattr(conn, name, value)
            self.assertEqual(
                str(caught.exception),
                f"'{name}' cannot be assigned on an async connection:"
                f" use 'await connection.set_{name}(value)'",
            )
        await conn.set_isolation_level(IsolationLevel.SERIALIZABLE)
        await conn.set_read_only(True)
        await conn.set_deferrable(True)
        self.assertIs(conn.isolation_level, IsolationLevel.SERIALIZABLE)
        self.assertEqual(await arun(conn, SHOW), [(b"serializable", b"on", b"on")])
        with self.assertRaises(e.ProgrammingError) as caught2:
            await conn.set_autocommit(True)
        self.assertEqual(
            str(caught2.exception),
            "cannot change autocommit inside a transaction"
            " (transaction status INTRANS)",
        )
        with self.assertRaises(e.ProgrammingError):
            await conn.set_read_only(False)
        await conn.rollback()
        await conn.set_autocommit(True)
        self.assertIs(conn.autocommit, True)
        self.assertEqual(await arun(conn, SHOW), [(b"read committed", b"off", b"off")])
        self.assertEqual(await astatus(conn), "IDLE")

    async def test_async_with(self) -> None:
        other = await self.connect(autocommit=True)
        async with await AsyncConnection.connect(self.conninfo) as conn:
            await arun(conn, "create table t (id int)")
        self.assertIs(conn.closed, True)
        self.assertEqual(await arun(other, "select count(*) from t"), [(b"0",)])
        with self.assertRaises(ValueError):
            async with await AsyncConnection.connect(self.conninfo) as conn:
                await arun(conn, "insert into t values (1)")
                raise ValueError("stop")
        self.assertIs(conn.closed, True)
        self.assertEqual(await arun(other, "select count(*) from t"), [(b"0",)])

    async def test_named_cursor_comes_from_the_factory_attribute(self) -> None:
        conn = await self.connect()
        factory = type(conn).server_cursor_factory  # type: ignore[attr-defined]
        made = conn.cursor("big")
        self.assertIs(type(made), factory)
        self.assertEqual(made.name, "big")  # type: ignore[attr-defined]

    async def test_named_cursor_factory_unavailable(self) -> None:
        class DescriptorUnavailable(AsyncConnection):
            @property
            def server_cursor_factory(self) -> Any:
                raise AttributeError("factory disabled")

        class NoneFactory(AsyncConnection):
            server_cursor_factory = None

        for cls in (DescriptorUnavailable, NoneFactory):
            with self.subTest(factory=cls.__name__):
                conn = await cls.connect(self.conninfo)
                self.addAsyncCleanup(conn.close)
                with self.assertRaises(e.NotSupportedError) as caught:
                    conn.cursor("portal")
                self.assertEqual(str(caught.exception), "named cursors are not available")
                self.assertFalse(conn.lock.locked())
                cursor = await conn.execute("select 1")
                self.assertEqual(await cursor.fetchone(), (1,))

        result = object()

        class CustomFactory(AsyncConnection):
            @staticmethod
            def server_cursor_factory(
                connection: AsyncConnection,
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

        conn = await CustomFactory.connect(self.conninfo)
        self.addAsyncCleanup(conn.close)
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
        cursor = await conn.execute("select 1")
        self.assertEqual(await cursor.fetchone(), (1,))
