"""The base class of Cursor and AsyncCursor."""
from __future__ import annotations

from typing import TYPE_CHECKING, Any, Iterable

from . import errors as e
from . import generators
from ._cur_core import CurCore
from ._cur_results import check_results
from ._gentypes import PQGen
from ._queries import Params, Query
from ._transformer import Transformer
from .pq import ExecStatus

if TYPE_CHECKING:
    from .pq import PGresult

__all__ = ["BaseCursor"]


class BaseCursor(CurCore):
    """All state and every generator of a cursor; no waiting, no lock."""

    def nextset(self) -> bool | None:
        """Make the next result current; None when the current one is the last."""
        if self._closed:
            raise e.InterfaceError("the cursor is closed")
        if self._iresult + 1 >= len(self._results):
            return None
        self._select_result(self._iresult + 1)
        return True

    def _executemany_gen(
        self, query: Query, params_seq: Iterable[Params], returning: bool = False
    ) -> PQGen[None]:
        self._check_usable()
        self._reset()
        tx = Transformer(self)  # type: ignore[arg-type]
        pgconn = self._conn.pgconn
        kept: list[PGresult] = []
        total = 0
        try:
            for params in params_seq:
                sql, dumped, oids = self._convert(tx, query, params)
                yield from self._conn._start_query()
                self._send(sql, dumped, oids)
                results = yield from generators.execute(pgconn)
                yield from check_results(pgconn, results)
                if returning:
                    kept.extend(results)
                    continue
                for result in results:
                    total += result.command_tuples or 0
                    result.clear()
        except BaseException:
            for result in kept:
                result.clear()
            raise
        if kept:
            self._set_results(kept, tx)
        else:
            self._rowcount = total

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
