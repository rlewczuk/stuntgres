"""Tests of AsyncServerCursor and AsyncConnection.cursor(name)."""
from __future__ import annotations

from typing import Any

import stuntgres
from stuntgres import errors as e
from stuntgres._servercur_base import ServerCursorBase
from stuntgres.cursor_async import AsyncCursor
from stuntgres.server_cursor_async import AsyncServerCursor
from tests.dbapi_util_async import AsyncConnTestCase, arun, astatus

SEVEN = "select g as id, 'n' || g as name from generate_series(1, 7) g"


class AsyncServerCursorTest(AsyncConnTestCase):
    async def test_names(self) -> None:
        conn = await self.connect()
        self.assertIs(stuntgres.AsyncServerCursor, AsyncServerCursor)
        self.assertEqual(AsyncServerCursor.__module__, "stuntgres")
        self.assertTrue(issubclass(AsyncServerCursor, ServerCursorBase))
        self.assertIs(type(conn).server_cursor_factory, AsyncServerCursor)
        cur = conn.cursor("big", scrollable=False, withhold=True)
        self.assertIs(type(cur), AsyncServerCursor)
        self.assertEqual((cur.name, cur.scrollable, cur.withhold), ("big", False, True))
        self.assertIs(type(conn.cursor()), AsyncCursor)

    async def test_execute_and_fetch(self) -> None:
        conn = await self.connect()
        cur = conn.cursor("c")
        self.assertIs(await cur.execute(SEVEN + " where g <> %s", (4,)), cur)
        self.assertEqual(await astatus(conn), "INTRANS")
        description = cur.description
        assert description is not None
        self.assertEqual([column.name for column in description], ["id", "name"])
        self.assertEqual(await cur.fetchone(), (1, "n1"))
        self.assertEqual(await cur.fetchmany(), [(2, "n2")])
        self.assertEqual(await cur.fetchmany(2), [(3, "n3"), (5, "n5")])
        self.assertEqual(await cur.fetchmany(0), [])
        self.assertEqual(await cur.fetchall(), [(6, "n6"), (7, "n7")])
        self.assertIsNone(await cur.fetchone())
        self.assertEqual((cur.rownumber, cur.rowcount), (6, -1))
        self.assertIsNone(cur.nextset())
        await cur.close()
        await cur.close()
        self.assertIs(cur.closed, True)
        self.assertEqual(await arun(conn, "select count(*) from pg_cursors"), [(b"0",)])

    async def test_iteration_and_scroll(self) -> None:
        conn = await self.connect()
        async with conn.cursor("c", scrollable=True) as cur:
            cur.itersize = 3
            await cur.execute(SEVEN)
            seen: list[Any] = []
            async for row in cur:
                seen.append((row[0], cur.rownumber))
            self.assertEqual(
                seen, [(1, 3), (2, 3), (3, 3), (4, 6), (5, 6), (6, 6), (7, 7)]
            )
            self.assertIsNone(await cur.scroll(-2))
            self.assertEqual(await cur.fetchone(), (6, "n6"))
            await cur.scroll(0, "absolute")
            self.assertEqual(await cur.fetchone(), (1, "n1"))
            with self.assertRaises(IndexError):
                await cur.scroll(100, "absolute")
            self.assertIsNone(cur.rownumber)
        self.assertIs(cur.closed, True)
        self.assertEqual(await arun(conn, "select count(*) from pg_cursors"), [(b"0",)])

    async def test_withhold_and_autocommit(self) -> None:
        conn = await self.connect(autocommit=True)
        cur = conn.cursor("h", withhold=True)
        await cur.execute(SEVEN)
        self.assertEqual(await astatus(conn), "IDLE")
        self.assertEqual(await cur.fetchmany(2), [(1, "n1"), (2, "n2")])
        await cur.close()
        cur = conn.cursor("c")
        with self.assertRaises(e.InternalError) as caught:
            await cur.execute(SEVEN)
        self.assertEqual(caught.exception.sqlstate, "25P01")
        await cur.close()

    async def test_what_a_server_cursor_does_not_do(self) -> None:
        conn = await self.connect()
        cur = conn.cursor("c")
        with self.assertRaises(e.NotSupportedError) as caught:
            await cur.executemany("select %s", [(1,), (2,)])
        self.assertEqual(
            str(caught.exception),
            "executemany() is not supported on a server-side cursor",
        )
        with self.assertRaises(e.ProgrammingError) as caught_fetch:
            await cur.fetchone()
        self.assertEqual(
            str(caught_fetch.exception),
            "no result available: execute a statement first",
        )
