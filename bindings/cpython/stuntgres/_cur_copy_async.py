"""AsyncCursor.copy()."""
from __future__ import annotations

from ._queries import Params, Query
from .copy_async import AsyncCopy

EXPORTS: tuple[str, ...] = ("AsyncCopy",)


class AsyncCopyCursorMixin:
    """Members of AsyncCursor: COPY."""

    def copy(self, statement: Query, params: Params | None = None) -> AsyncCopy:
        """Return the async context manager of a COPY FROM STDIN or TO STDOUT.

        Use it in an 'async with' statement; the connection can do nothing
        else until the block is left.
        """
        return AsyncCopy(self, statement, params)
