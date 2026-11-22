"""The synchronous server-side cursor."""
from __future__ import annotations

from types import TracebackType
from typing import Any, Iterable, Iterator

from . import errors as e
from ._queries import Params, Query
from ._servercur_base import ServerCursorBase


class ServerCursor(ServerCursorBase):
    """A named cursor: DECLARE, FETCH, MOVE and CLOSE on the server (blocking)."""

    __module__ = "stuntgres"

    def __enter__(self) -> ServerCursor:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> None:
        self.close()

    def close(self) -> None:
        """Close the cursor on the server, when it still exists, and locally."""
        if self._closed:
            return
        with self._conn.lock:
            self._conn.wait(self._close_gen())

    def execute(self, query: Query, params: Params | None = None) -> ServerCursor:
        """Declare the cursor for one query and return the cursor itself."""
        with self._conn.lock:
            self._conn.wait(self._declare_gen(query, params))
        return self

    def executemany(
        self, query: Query, params_seq: Iterable[Params], *, returning: bool = False
    ) -> None:
        """Not available: a server-side cursor runs one query."""
        raise e.NotSupportedError(
            "executemany() is not supported on a server-side cursor"
        )

    def _fetch(self, count: int | None) -> list[Any]:
        with self._conn.lock:
            rows: list[Any] = self._conn.wait(self._fetch_gen(count))
        return rows

    def fetchone(self) -> Any:
        """Fetch the next row from the server; None when there is none left."""
        rows = self._fetch(1)
        return rows[0] if rows else None

    def fetchmany(self, size: int | None = None) -> list[Any]:
        """Fetch the next `size` rows (default: arraysize); fewer at the end."""
        if size is None:
            size = self.arraysize
        if size <= 0:
            with self._conn.lock:
                self._check_declared()
            return []
        return self._fetch(size)

    def fetchall(self) -> list[Any]:
        """Fetch all the rows that are left."""
        return self._fetch(None)

    def scroll(self, value: int, mode: str = "relative") -> None:
        """Move the cursor; IndexError when the target is outside the result."""
        with self._conn.lock:
            self._conn.wait(self._scroll_gen(value, mode))

    def nextset(self) -> None:
        """Return None: a server-side cursor has one result."""
        return None

    def __iter__(self) -> Iterator[Any]:
        while True:
            size = self.itersize
            rows = self._fetch(size)
            yield from rows
            if len(rows) < size:
                break
