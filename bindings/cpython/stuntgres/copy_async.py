"""COPY FROM STDIN and COPY TO STDOUT (asyncio)."""
from __future__ import annotations

from types import TracebackType
from typing import Any, AsyncIterator, Sequence

from . import errors as e
from ._conn_core import logger
from ._copy_base import BaseCopy, Buffer, _DONE, _NEW, _OUT


class AsyncCopy(BaseCopy):
    """The async context manager returned by cursor.copy()."""

    __module__ = "stuntgres"

    async def __aenter__(self) -> AsyncCopy:
        if self._state != _NEW:
            raise e.ProgrammingError("a copy block cannot be entered twice")
        await self._conn.lock.acquire()
        try:
            await self._conn.wait(self._start_gen())
        except BaseException:
            self._conn.lock.release()
            raise
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> None:
        try:
            if exc_val is None:
                await self._conn.wait(self._finish_gen(None))
            else:
                try:
                    await self._conn.wait(self._finish_gen(exc_val))
                except Exception as error:
                    logger.warning(
                        "error ignored while aborting COPY on %r: %s",
                        self._conn, error,
                    )
        finally:
            self._conn.lock.release()

    async def write(self, buffer: Buffer | str) -> None:
        """Send a block of COPY FROM STDIN data; str is encoded first."""
        if self._add(buffer):
            await self._conn.wait(self._flush_gen())

    async def write_row(self, row: Sequence[Any]) -> None:
        """Send one row; its values are dumped as parameters are."""
        if self._add_row(row):
            await self._conn.wait(self._flush_gen())

    async def read(self) -> bytes:
        """Return the next block of COPY TO STDOUT data; b"" at the end."""
        self._check(_OUT, "read")
        if self._state == _DONE:
            return b""
        data: bytes = await self._conn.wait(self._read_gen())
        return data

    async def __aiter__(self) -> AsyncIterator[bytes]:
        while True:
            data = await self.read()
            if not data:
                break
            yield data

    async def read_row(self) -> tuple[Any, ...] | None:
        """Return the next row of COPY TO STDOUT; None at the end."""
        self._check(_OUT, "read_row")
        if self._binary:
            raise e.NotSupportedError("read_row() supports only the text format")
        if self._state == _DONE:
            return None
        row: tuple[Any, ...] | None = await self._conn.wait(self._read_row_gen())
        return row

    async def rows(self) -> AsyncIterator[tuple[Any, ...]]:
        """Iterate over the rows of COPY TO STDOUT."""
        while True:
            row = await self.read_row()
            if row is None:
                break
            yield row
