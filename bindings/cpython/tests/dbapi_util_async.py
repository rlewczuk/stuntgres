"""Helpers of the asyncio DB-API tests."""
from __future__ import annotations

from typing import Any

from stuntgres import pq
from stuntgres.connection_async import AsyncConnection
from tests import support


async def arun(conn: AsyncConnection, sql: str) -> list[tuple[bytes | None, ...]]:
    """Run one statement the way a cursor does: implicit BEGIN, then send it."""
    async with conn.lock:
        await conn.wait(conn._start_query())
        command = sql.encode(conn.pgconn._encoding)
        result = await conn.wait(conn._exec_command(command))
    return result.get_rows(0, result.ntuples)


async def astatus(conn: AsyncConnection) -> str:
    """Return the connection's transaction status while holding its async lock."""
    async with conn.lock:
        return pq.TransactionStatus(conn.pgconn.transaction_status).name


class AsyncConnTestCase(support.AsyncDatabaseTestCase):
    """An asyncio database test whose connections are closed at its end."""

    async def connect(self, **kwargs: Any) -> AsyncConnection:
        """Connect to the test's database."""
        conn = await AsyncConnection.connect(self.conninfo, **kwargs)
        self.addAsyncCleanup(conn.close)
        return conn
