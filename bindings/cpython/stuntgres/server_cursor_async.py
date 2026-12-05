"""The server-side cursor (asyncio)."""
from __future__ import annotations

from types import TracebackType
from typing import Any, AsyncIterator, Iterable

from . import errors as e
from ._queries import Params, Query
from ._servercur_base import ServerCursorBase


class AsyncServerCursor(ServerCursorBase):
    """A named cursor: DECLARE, FETCH, MOVE and CLOSE on the server (asyncio)."""

    __module__ = "stuntgres"

    async def __aenter__(self) -> AsyncServerCursor:
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> None:
        await self.close()

    async def close(self) -> None:
        """Close the cursor on the server, when it still exists, and locally."""
        if self._closed:
            return
        async with self._conn.lock:
            await self._conn.wait(self._close_gen())

    async def execute(
        self, query: Query, params: Params | None = None
    ) -> AsyncServerCursor:
        """Declare the cursor for one query and return the cursor itself."""
        async with self._conn.lock:
            await self._conn.wait(self._declare_gen(query, params))
        return self

    async def executemany(
        self, query: Query, params_seq: Iterable[Params], *, returning: bool = False
    ) -> None:
        """Not available: a server-side cursor runs one query."""
        raise e.NotSupportedError(
            "executemany() is not supported on a server-side cursor"
        )

    async def _fetch(self, count: int | None) -> list[Any]:
        async with self._conn.lock:
            rows: list[Any] = await self._conn.wait(self._fetch_gen(count))
        return rows

    async def fetchone(self) -> Any:
        """Fetch the next row from the server; None when there is none left."""
        rows = await self._fetch(1)
        return rows[0] if rows else None

    async def fetchmany(self, size: int | None = None) -> list[Any]:
        """Fetch the next `size` rows (default: arraysize); fewer at the end."""
        if size is None:
            size = self.arraysize
        if size <= 0:
            async with self._conn.lock:
                self._check_declared()
            return []
        return await self._fetch(size)

    async def fetchall(self) -> list[Any]:
        """Fetch all the rows that are left."""
        return await self._fetch(None)

    async def scroll(self, value: int, mode: str = "relative") -> None:
        """Move the cursor; IndexError when the target is outside the result."""
        async with self._conn.lock:
            await self._conn.wait(self._scroll_gen(value, mode))

    def nextset(self) -> None:
        """Return None: a server-side cursor has one result."""
        return None

    if True:  # ASYNC
        async def __aiter__(self) -> AsyncIterator[Any]:
            while True:
                size = self.itersize
                rows = await self._fetch(size)
                for row in rows:
                    yield row
                if len(rows) < size:
                    break
    else:
        def __iter__(self) -> Iterator[Any]:
            while True:
                size = self.itersize
                rows = self._fetch(size)
                yield from rows
                if len(rows) < size:
                    break
