"""The synchronous cursor."""
from __future__ import annotations

from types import TracebackType
from typing import TYPE_CHECKING, Any, Iterable

from ._cursor_base import BaseCursor
from ._queries import Params, Query
from .copy import Copy

if TYPE_CHECKING:
    from .connection import Connection


class Cursor(BaseCursor):
    """A cursor: runs statements and reads their results (PEP 249, blocking)."""

    __module__ = "stuntgres"

    _conn: Connection

    def __enter__(self) -> Cursor:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> None:
        self.close()

    def close(self) -> None:
        """Release the results; every later use raises InterfaceError."""
        self._close()

    def execute(self, query: Query, params: Params | None = None) -> Cursor:
        """Run a statement and return the cursor itself.

        Without `params` the string is sent as it is and may hold several
        statements; with them, %s and %(name)s are bound on the server.
        """
        with self._conn.lock:
            self._conn.wait(self._execute_gen(query, params))
        return self

    def executemany(
        self, query: Query, params_seq: Iterable[Params], *, returning: bool = False
    ) -> None:
        """Run a statement once for every parameter set.

        rowcount becomes the sum over all sets. With `returning` every result
        is kept instead and nextset() walks them.
        """
        with self._conn.lock:
            self._conn.wait(self._executemany_gen(query, params_seq, returning))

    def copy(self, statement: Query, params: Params | None = None) -> Copy:
        """Return the context manager of a COPY FROM STDIN or COPY TO STDOUT.

        Use it in a 'with' statement; the connection can do nothing else
        until the block is left.
        """
        return Copy(self, statement, params)

    def fetchone(self) -> Any:
        """Return the next row, or None when there is none left."""
        return self._fetchone()

    def fetchmany(self, size: int | None = None) -> list[Any]:
        """Return the next `size` rows (default: arraysize); fewer at the end."""
        return self._fetchmany(size)

    def fetchall(self) -> list[Any]:
        """Return all the rows that are left."""
        return self._fetchall()

    def scroll(self, value: int, mode: str = "relative") -> None:
        """Move in the result; IndexError when the target is outside it."""
        self._scroll(value, mode)

    def __iter__(self) -> Cursor:
        return self

    def __next__(self) -> Any:
        row = self._fetchone()
        if row is None:
            raise StopIteration
        return row
