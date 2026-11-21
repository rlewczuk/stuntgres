"""Tests of AsyncCursor: the twin of Cursor."""
from __future__ import annotations

import asyncio
from typing import Any

from stuntgres import errors as e
from stuntgres import rows
from stuntgres._cursor_base import BaseCursor
from stuntgres.cursor_async import AsyncCursor
from tests.dbapi_util_async import AsyncConnTestCase, astatus

SIX = "select g, 'r' || g from generate_series(1, 6) g"


class AsyncCursorTest(AsyncConnTestCase):
    async def test_execute_and_fetch(self) -> None:
        conn = await self.connect()
        cur = conn.cursor()
        self.assertIs(type(cur), AsyncCursor)
        self.assertIsInstance(cur, BaseCursor)
        self.assertEqual(AsyncCursor.__module__, "stuntgres")
        self.assertEqual(
            [cls.__name__ for cls in AsyncCursor.__mro__[:4]],
            ["AsyncCursor", "AsyncCursorFeatures", "BaseCursor", "BaseCursorFeatures"],
        )
        self.assertIs(await cur.execute(SIX), cur)
        self.assertEqual(await astatus(conn), "INTRANS")
        self.assertEqual(cur.rowcount, 6)
        self.assertEqual(cur.statusmessage, "SELECT 6")
        description = cur.description
        assert description is not None
        self.assertEqual(
            [tuple(column) for column in description],
            [
                ("g", 23, None, 4, None, None, None),
                ("?column?", 25, None, None, None, None, None),
            ],
        )
        self.assertEqual(await cur.fetchone(), (1, "r1"))
        self.assertEqual(await cur.fetchmany(), [(2, "r2")])
        self.assertEqual(await cur.fetchmany(2), [(3, "r3"), (4, "r4")])
        self.assertEqual(cur.rownumber, 4)
        self.assertEqual(await cur.fetchall(), [(5, "r5"), (6, "r6")])
        self.assertIsNone(await cur.fetchone())
        await cur.scroll(0, "absolute")
        await cur.scroll(2)
        self.assertEqual(await cur.fetchone(), (3, "r3"))
        with self.assertRaises(IndexError):
            await cur.scroll(10)

    async def test_iteration(self) -> None:
        conn = await self.connect()
        cur = await conn.execute(SIX)
        self.assertIs(type(cur), AsyncCursor)
        self.assertIs(cur.__aiter__(), cur)
        self.assertEqual([row[0] async for row in cur], [1, 2, 3, 4, 5, 6])
        with self.assertRaises(StopAsyncIteration):
            await cur.__anext__()

    async def test_parameters_and_row_factory(self) -> None:
        conn = await self.connect(row_factory=rows.dict_row)
        cur = await conn.execute(
            "select %(a)s::int + 1 as n, %(b)s as t", {"a": 41, "b": "x"}
        )
        self.assertEqual(await cur.fetchone(), {"n": 42, "t": "x"})
        cur = conn.cursor(row_factory=rows.namedtuple_row)
        await cur.execute("select 1 as a")
        self.assertEqual((await cur.fetchone()).a, 1)

    async def test_executemany_and_nextset(self) -> None:
        conn = await self.connect()
        cur = conn.cursor()
        await cur.execute("create table t (id int primary key, v text)")
        self.assertIsNone(
            await cur.executemany("insert into t values (%s, %s)", [(1, "a"), (2, "b")])
        )
        self.assertEqual(cur.rowcount, 2)
        await cur.executemany(
            "update t set v = v || '!' where id = %s returning v", [(1,), (2,)],
            returning=True,
        )
        self.assertEqual(await cur.fetchall(), [("a!",)])
        self.assertIs(cur.nextset(), True)
        self.assertEqual(await cur.fetchall(), [("b!",)])
        self.assertIsNone(cur.nextset())
        await cur.execute("select 1; select 2")
        self.assertEqual(await cur.fetchone(), (1,))
        self.assertIs(cur.nextset(), True)
        self.assertEqual(await cur.fetchone(), (2,))
        cur.setinputsizes((1,))
        cur.setoutputsize(1)
        self.assertIsNone(cur.lastrowid)

    async def test_errors(self) -> None:
        conn = await self.connect()
        cur = conn.cursor()
        with self.assertRaises(e.ProgrammingError) as caught:
            await cur.fetchone()
        self.assertEqual(
            str(caught.exception), "no result available: execute a statement first"
        )
        with self.assertRaises(e.ProgrammingError) as caught:
            await cur.execute("select * from nosuch")
        self.assertEqual(type(caught.exception).__name__, "UndefinedTable")
        self.assertEqual(await astatus(conn), "INERROR")
        self.assertIs(conn.lock.locked(), False)
        await conn.rollback()
        with self.assertRaises(e.ProgrammingError) as caught:
            await cur.execute("copy (select 1) to stdout")
        self.assertEqual(
            str(caught.exception), "COPY cannot be run with execute() or executemany()"
        )
        self.assertEqual(await (await conn.execute("select 5")).fetchone(), (5,))

    async def test_close(self) -> None:
        conn = await self.connect()
        async with conn.cursor() as cur:
            await cur.execute("select 1")
        self.assertIs(cur.closed, True)
        await cur.close()
        calls: list[Any] = [
            lambda: cur.execute("select 1"), cur.fetchone, cur.fetchall,
            lambda: cur.executemany("select %s", [(1,)]),
        ]
        for call in calls:
            with self.assertRaises(e.InterfaceError) as caught:
                await call()
            self.assertEqual(str(caught.exception), "the cursor is closed")
        with self.assertRaises(e.InterfaceError):
            cur.nextset()
        other = conn.cursor()
        await conn.close()
        with self.assertRaises(e.OperationalError) as caught2:
            await other.execute("select 1")
        self.assertEqual(str(caught2.exception), "the connection is closed")

    async def test_the_loop_runs_while_a_statement_waits(self) -> None:
        conn = await self.connect(autocommit=True)
        ticks = 0

        async def ticker() -> None:
            nonlocal ticks
            while True:
                await asyncio.sleep(0.01)
                ticks += 1

        task = asyncio.create_task(ticker())
        cur = await conn.execute("select pg_sleep(0.3), 1")
        task.cancel()
        self.assertEqual((await cur.fetchone())[1], 1)
        self.assertGreaterEqual(ticks, 10)

    async def test_cursors_of_two_tasks(self) -> None:
        conn = await self.connect(autocommit=True)

        async def worker(number: int) -> list[Any]:
            cur = conn.cursor()
            out = []
            for i in range(10):
                await cur.execute("select %s::int", (number * 100 + i,))
                out.append((await cur.fetchone())[0])
            return out

        results = await asyncio.gather(*(worker(n) for n in range(4)))
        for number, got in enumerate(results):
            self.assertEqual(got, [number * 100 + i for i in range(10)])
