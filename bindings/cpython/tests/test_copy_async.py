"""Tests of AsyncCursor.copy() and the AsyncCopy object."""
from __future__ import annotations

import asyncio
import sys
from typing import Any
from unittest import mock

import stuntgres
from stuntgres import errors as e
from stuntgres._copy_base import BaseCopy
from stuntgres.copy_async import AsyncCopy
from tests.dbapi_util_async import AsyncConnTestCase, astatus

ROWS = [(1, "one"), (2, "two"), (3, None)]


class AsyncCopyTest(AsyncConnTestCase):
    """Exercise async COPY state, data, cancellation and lock ownership."""

    async def asyncSetUp(self) -> None:
        """Create an isolated connection and COPY target."""
        self.conn = await self.connect()
        self.cur = self.conn.cursor()
        await self.cur.execute("create table t (a int4, b text)")
        await self.conn.commit()

    async def all_rows(self) -> list[Any]:
        """Fetch the target's rows in their specified order."""
        cur = await self.conn.execute("select a, b from t order by a")
        return await cur.fetchall()

    async def fill(self) -> None:
        """Commit the three literal rows used by COPY OUT."""
        await self.cur.executemany("insert into t values (%s, %s)", ROWS)
        await self.conn.commit()

    async def test_names(self) -> None:
        """Publish the public class and reject NEW operations after close."""
        self.assertIs(stuntgres.AsyncCopy, AsyncCopy)
        self.assertEqual(AsyncCopy.__module__, "stuntgres")
        self.assertTrue(issubclass(AsyncCopy, BaseCopy))
        copy = self.cur.copy("copy t to stdout")
        await self.conn.close()
        for method in ("read", "read_row"):
            with self.assertRaises(e.ProgrammingError) as raised:
                await getattr(copy, method)()
            self.assertEqual(
                str(raised.exception), f"{method}() needs a copy block: use 'with'"
            )
        for method, rows in (("read", copy), ("read_row", copy.rows())):
            with self.assertRaises(e.ProgrammingError) as raised:
                [row async for row in rows]
            self.assertEqual(
                str(raised.exception), f"{method}() needs a copy block: use 'with'"
            )
        with self.assertRaises(e.ProgrammingError) as raised:
            copy.set_types([23, 25])
        self.assertEqual(
            str(raised.exception), "set_types() needs a copy block: use 'with'"
        )

    async def test_write(self) -> None:
        """Write all supported forms and retain COPY IN's direction after close."""
        cur = self.cur
        entry_error: Exception | None = None
        async with cur.copy("copy t from stdin") as copy:
            self.assertIs(type(copy), AsyncCopy)
            self.assertEqual(
                stuntgres.pq.TransactionStatus(self.conn.pgconn.transaction_status).name,
                "ACTIVE",
            )
            self.assertTrue(self.conn.lock.locked())
            try:
                await asyncio.wait_for(copy.__aenter__(), 5)
            except Exception as error:
                entry_error = error
            # A timed-out broken nested entry is cancelled before owner exit.
            self.assertTrue(self.conn.lock.locked())
            self.assertIsNone(await copy.write(b"1\tone\n"))
            self.assertIsNone(await copy.write_row((2, "two")))
            await copy.write("3\t\\N\n")
        self.assertIsInstance(entry_error, e.ProgrammingError)
        self.assertEqual(str(entry_error), "a copy block cannot be entered twice")
        self.assertFalse(self.conn.lock.locked())
        self.assertEqual(await astatus(self.conn), "INTRANS")
        self.assertEqual(cur.rowcount, 3)
        self.assertEqual(cur.statusmessage, "COPY 3")
        self.assertEqual(await self.all_rows(), ROWS)
        await self.conn.close()
        for method in ("read", "read_row"):
            with self.assertRaises(e.ProgrammingError) as raised:
                await getattr(copy, method)()
            self.assertEqual(
                str(raised.exception),
                f"{method}() can be used only during COPY ... TO STDOUT",
            )
        for method, rows in (("read", copy), ("read_row", copy.rows())):
            with self.assertRaises(e.ProgrammingError) as raised:
                [row async for row in rows]
            self.assertEqual(
                str(raised.exception),
                f"{method}() can be used only during COPY ... TO STDOUT",
            )
        with self.assertRaises(e.ProgrammingError) as raised:
            copy.set_types([23, 25])
        self.assertEqual(
            str(raised.exception),
            "set_types() can be used only during COPY ... TO STDOUT",
        )

    async def test_many_rows(self) -> None:
        """Flush buffered input without waiting separately for every row."""
        cur = self.cur
        async with cur.copy("copy t from stdin") as copy:
            for number in range(10000):
                await copy.write_row((number, "x" * 20))
        self.assertEqual(cur.rowcount, 10000)

    async def test_read(self) -> None:
        """Read blocks and typed rows with independently retained COPY settings."""
        await self.fill()
        cur = self.cur
        async with cur.copy("copy t to stdout") as copy:
            self.assertEqual(await copy.read(), b"1\tone\n")
            self.assertEqual([b async for b in copy], [b"2\ttwo\n", b"3\t\\N\n"])
            self.assertEqual(await copy.read(), b"")
        self.assertEqual(cur.rowcount, 3)
        raw_copy = copy
        self.assertEqual(await raw_copy.read(), b"")
        self.assertEqual(await raw_copy.read(), b"")
        self.assertEqual([b async for b in raw_copy], [])
        async with cur.copy("copy t to stdout") as copy:
            self.assertEqual(await copy.read_row(), ("1", "one"))
            copy.set_types([23, 25])
            copy_tx = copy._tx
            self.assertIsNotNone(copy_tx)
            copy_settings = copy_tx._result_settings
            self.assertEqual([r async for r in copy.rows()], [(2, "two"), (3, None)])
            self.assertIsNone(await copy.read_row())
        self.assertEqual(await astatus(self.conn), "INTRANS")
        self.assertFalse(self.conn.closed)
        await cur.execute("set client_encoding to latin1")
        self.assertIsNone(cur.description)
        self.assertIsNotNone(cur._tx)
        self.assertIsNone(cur._tx._result_settings)
        await cur.execute("select 'caf\u00e9'::text")
        later_tx = cur._tx
        self.assertIsNotNone(later_tx)
        self.assertIsNot(later_tx, copy_tx)
        later_settings = later_tx._result_settings
        self.assertIsNotNone(later_settings)
        self.assertIsNot(later_settings, copy_settings)
        self.assertEqual(later_settings.encoding, "iso8859-1")
        self.assertFalse(self.conn.lock.locked())
        self.assertIsNone(copy.set_types([23, 25]))
        self.assertEqual(
            copy_tx.load_sequence((b"1", b"caf\xc3\xa9")), (1, "caf\u00e9")
        )
        self.assertIsNotNone(copy_settings)
        self.assertEqual(copy_settings.encoding, "utf-8")
        self.assertIs(copy_tx._result_settings, copy_settings)
        self.assertIs(cur._tx, later_tx)
        self.assertIs(later_tx._result_settings, later_settings)
        self.assertEqual(await cur.fetchone(), ("caf\u00e9",))
        self.assertIsNone(await copy.read_row())
        self.assertEqual([r async for r in copy.rows()], [])
        await self.conn.close()
        self.assertIsNone(copy.set_types([23, 25]))
        self.assertIsNone(await copy.read_row())
        self.assertEqual([r async for r in copy.rows()], [])
        self.assertEqual(await raw_copy.read(), b"")
        self.assertEqual([b async for b in raw_copy], [])

    async def test_leaving_early_reads_the_rest(self) -> None:
        """Drain unread output before publishing its final row count."""
        cur = self.cur
        async with cur.copy("copy (select generate_series(1, 20000)) to stdout") as c:
            self.assertEqual(await c.read(), b"1\n")
        self.assertEqual(cur.rowcount, 20000)

    async def test_exception_aborts_copy_in(self) -> None:
        """Preserve the block exception and discard pending input on rollback."""
        cur = self.cur
        with self.assertRaises(ValueError):
            async with cur.copy("copy t from stdin") as copy:
                await copy.write_row((1, "one"))
                raise ValueError("boom")
        self.assertFalse(self.conn.lock.locked())
        self.assertEqual(await astatus(self.conn), "INERROR")
        await self.conn.rollback()
        self.assertEqual(await self.all_rows(), [])

    async def test_exception_cancels_copy_out(self) -> None:
        """Cancel outstanding output while propagating the block exception."""
        cur = self.cur
        with self.assertRaises(ValueError):
            async with cur.copy(
                "copy (select generate_series(1, 5000000)) to stdout"
            ) as copy:
                self.assertEqual(await copy.read(), b"1\n")
                raise ValueError("boom")
        self.assertEqual(await astatus(self.conn), "INERROR")
        await self.conn.rollback()

    async def test_server_error(self) -> None:
        """Release ownership after invalid input and a non-COPY statement."""
        cur = self.cur
        with self.assertRaises(e.DataError) as caught:
            async with cur.copy("copy t from stdin") as copy:
                await copy.write(b"x\tbad\n")
        self.assertEqual(caught.exception.sqlstate, "22P02")
        self.assertFalse(self.conn.lock.locked())
        await self.conn.rollback()
        with self.assertRaises(e.ProgrammingError) as caught_start:
            async with cur.copy("select 1"):
                self.fail("the block must not run")
        self.assertEqual(
            str(caught_start.exception),
            "copy() needs a COPY ... FROM STDIN or COPY ... TO STDOUT statement",
        )
        self.assertFalse(self.conn.lock.locked())

    async def test_task_cancellation_inside_the_block(self) -> None:
        """Join a cancelled COPY worker and reuse its recovered connection."""
        cur = self.cur
        started = asyncio.Event()

        async def work() -> None:
            async with cur.copy(
                "copy (select generate_series(1, 5000000)) to stdout"
            ) as copy:
                await copy.read()
                started.set()
                await asyncio.wait_for(asyncio.Event().wait(), 10)

        task = asyncio.ensure_future(work())
        try:
            await asyncio.wait_for(started.wait(), 10)
            task.cancel()
            with self.assertRaises(asyncio.CancelledError):
                await asyncio.wait_for(task, 10)
        finally:
            primary = sys.exc_info()[1]
            if not task.done():
                task.cancel()
            try:
                await asyncio.wait_for(task, 10)
            except asyncio.CancelledError:
                pass
            except BaseException as error:
                if primary is not None and error is not primary:
                    raise primary from error
                raise
        self.assertFalse(self.conn.lock.locked())
        self.assertEqual(await astatus(self.conn), "INERROR")
        await self.conn.rollback()
        cur2 = await self.conn.execute("select 1")
        self.assertEqual(await cur2.fetchone(), (1,))

    async def test_another_task_waits_for_the_block(self) -> None:
        """Observe a real acquisition attempt against COPY's held connection lock."""
        await self.fill()
        cur = self.cur
        other = self.conn.cursor()
        lock = self.conn.lock
        original_acquire = lock.acquire
        attempted = asyncio.Event()
        observed_held: list[bool] = []
        task: asyncio.Future[Any] | None = None

        async def work() -> Any:
            await other.execute("select 7")
            return await other.fetchone()

        async def observe_acquire() -> bool:
            if asyncio.current_task() is task:
                observed_held.append(lock.locked())
                attempted.set()
            return await original_acquire()

        with mock.patch.object(lock, "acquire", observe_acquire):
            try:
                async with cur.copy("copy t to stdout") as copy:
                    task = asyncio.ensure_future(work())
                    await asyncio.wait_for(attempted.wait(), 10)
                    self.assertIs(self.conn.lock, lock)
                    self.assertEqual(observed_held, [True])
                    self.assertFalse(task.done())
                    self.assertEqual(await copy.read(), b"1\tone\n")
                    self.assertFalse(task.done())
                self.assertEqual(await asyncio.wait_for(task, 10), (7,))
            finally:
                # Owner exit precedes joining, and the real method stays observed.
                primary = sys.exc_info()[1]
                if task is not None:
                    if not task.done():
                        task.cancel()
                    try:
                        await asyncio.wait_for(task, 10)
                    except asyncio.CancelledError:
                        pass
                    except BaseException as error:
                        if primary is not None and error is not primary:
                            raise primary from error
                        raise
