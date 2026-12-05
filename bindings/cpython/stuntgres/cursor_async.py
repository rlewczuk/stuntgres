"""The client-side cursor (asyncio)."""
from __future__ import annotations

from types import TracebackType
from typing import TYPE_CHECKING, Any, Iterable

from ._cursor_base import BaseCursor
from ._queries import Params, Query
from .copy_async import AsyncCopy

if TYPE_CHECKING:
    from .connection_async import AsyncConnection


class AsyncCursor(BaseCursor):
    """A PEP 249 cursor that runs statements and reads their results (asyncio)."""

    __module__ = "stuntgres"

    _conn: AsyncConnection

    async def __aenter__(self) -> AsyncCursor:
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> None:
        await self.close()

    async def close(self) -> None:
        """Release the results; every later use raises InterfaceError."""
        self._close()

    async def execute(self, query: Query, params: Params | None = None) -> AsyncCursor:
        """Run a statement and return the cursor itself.

        Without `params` the string is sent as it is and may hold several
        statements; with them, %s and %(name)s are bound on the server.
        """
        async with self._conn.lock:
            await self._conn.wait(self._execute_gen(query, params))
        return self

    async def executemany(
        self, query: Query, params_seq: Iterable[Params], *, returning: bool = False
    ) -> None:
        """Run a statement once for every parameter set.

        rowcount becomes the sum over all sets. With `returning` every result
        is kept instead and nextset() walks them.
        """
        async with self._conn.lock:
            await self._conn.wait(self._executemany_gen(query, params_seq, returning))

    def copy(self, statement: Query, params: Params | None = None) -> AsyncCopy:
        """Return the async context manager of a COPY FROM STDIN or TO STDOUT.

        The connection can do nothing else until the 'async with' block ends.
        """
        return AsyncCopy(self, statement, params)

    async def fetchone(self) -> Any:
        """Return the next row, or None when there is none left."""
        return self._fetchone()

    async def fetchmany(self, size: int | None = None) -> list[Any]:
        """Return the next `size` rows (default: arraysize); fewer at the end."""
        return self._fetchmany(size)

    async def fetchall(self) -> list[Any]:
        """Return all the rows that are left."""
        return self._fetchall()

    async def scroll(self, value: int, mode: str = "relative") -> None:
        """Move in the result; IndexError when the target is outside it."""
        self._scroll(value, mode)

    def __aiter__(self) -> AsyncCursor:
        return self

    async def __anext__(self) -> Any:
        row = self._fetchone()
        if row is None:
            raise StopAsyncIteration
        return row
