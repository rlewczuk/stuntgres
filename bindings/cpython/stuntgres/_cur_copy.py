"""Cursor.copy()."""
from __future__ import annotations

from ._queries import Params, Query
from .copy import Copy

EXPORTS: tuple[str, ...] = ("Copy",)


class CopyCursorMixin:
    """Members of Cursor: COPY."""

    def copy(self, statement: Query, params: Params | None = None) -> Copy:
        """Return the context manager of a COPY FROM STDIN or COPY TO STDOUT.

        Use it in a 'with' statement; the connection can do nothing else
        until the block is left.
        """
        return Copy(self, statement, params)
