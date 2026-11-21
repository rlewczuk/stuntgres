"""Transaction blocks of the asyncio connection."""
from __future__ import annotations

from types import TracebackType
from typing import TYPE_CHECKING

from .transaction import BaseTransaction

if TYPE_CHECKING:
    from .connection_async import AsyncConnection


class AsyncTransaction(BaseTransaction):
    """The async context manager AsyncConnection.transaction() returns."""

    __module__ = "stuntgres"

    _conn: AsyncConnection

    async def __aenter__(self) -> AsyncTransaction:
        async with self._conn.lock:
            await self._conn.wait(self._enter_gen())
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> bool:
        async with self._conn.lock:
            return await self._conn.wait(self._exit_gen(exc_type, exc_val))
