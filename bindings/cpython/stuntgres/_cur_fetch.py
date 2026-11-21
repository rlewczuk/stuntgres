"""Reading the rows of the current result."""
from __future__ import annotations

from typing import Any

from . import errors as e
from ._cur_core import CurCore
from .pq import ExecStatus


class FetchMixin(CurCore):
    """fetchone, fetchmany, fetchall, scroll and rownumber on the client side."""

    @property
    def rownumber(self) -> int | None:
        """Index of the next row to fetch; None when there is no row result."""
        result = self.pgresult
        if result is None or result.status != ExecStatus.TUPLES_OK:
            return None
        return self._pos

    def _check_fetch(self) -> int:
        """Raise unless rows can be fetched; return the number of rows."""
        if self._closed:
            raise e.InterfaceError("the cursor is closed")
        result = self.pgresult
        if result is None:
            raise e.ProgrammingError("no result available: execute a statement first")
        if result.status != ExecStatus.TUPLES_OK:
            raise e.ProgrammingError("the last statement returned no rows")
        return result.ntuples

    def _fetchone(self) -> Any:
        self._check_fetch()
        assert self._tx is not None
        row = self._tx.load_row(self._pos, self._make_row)
        if row is not None:
            self._pos += 1
        return row

    def _fetchmany(self, size: int | None = None) -> list[Any]:
        ntuples = self._check_fetch()
        if size is None:
            size = self.arraysize
        assert self._tx is not None
        last = min(self._pos + max(size, 0), ntuples)
        rows = self._tx.load_rows(self._pos, last, self._make_row)
        self._pos += len(rows)
        return rows

    def _fetchall(self) -> list[Any]:
        ntuples = self._check_fetch()
        assert self._tx is not None
        rows = self._tx.load_rows(self._pos, ntuples, self._make_row)
        self._pos = ntuples
        return rows

    def _scroll(self, value: int, mode: str = "relative") -> None:
        ntuples = self._check_fetch()
        if mode == "relative":
            target = self._pos + value
        elif mode == "absolute":
            target = value
        else:
            raise ValueError(f"bad mode {mode!r}: use 'relative' or 'absolute'")
        if not 0 <= target < ntuples:
            raise IndexError("the position is outside the result")
        self._pos = target
