"""The base class of Cursor and AsyncCursor."""
from __future__ import annotations

from typing import TYPE_CHECKING, Any, Iterable, Sequence

from . import _queries
from . import errors as e
from ._column import Column
from ._cur_results import _exec_and_check
from ._gentypes import PQGen
from ._queries import Params, Query
from ._transformer import Transformer
from .adapt import AdaptersMap
from .pq import ExecStatus
from .rows import RowFactory, RowMaker

if TYPE_CHECKING:
    from .pq import PGresult

__all__ = ["BaseCursor"]


class _CursorBase:
    """Shared state and helpers of client and server-side cursors."""

    def __init__(
        self, connection: Any, *, row_factory: RowFactory | None = None
    ) -> None:
        self._conn = connection
        self._adapters = AdaptersMap(connection.adapters)
        self._row_factory: RowFactory = row_factory or connection.row_factory
        self.arraysize = 1
        self._closed = False
        self.pgresult: PGresult | None = None
        self._tx: Transformer | None = None
        self._make_row: RowMaker | None = None

    def __repr__(self) -> str:
        cls = type(self)
        if self._closed:
            state = "closed"
        elif self.pgresult is None:
            state = "no result"
        else:
            state = ExecStatus(self.pgresult.status).name
        return f"<{cls.__module__}.{cls.__qualname__} [{state}] at 0x{id(self):x}>"

    def _reset(self) -> None:
        """Forget the active result references."""
        self.pgresult = None
        self._tx = None
        self._make_row = None

    @property
    def connection(self) -> Any:
        """The connection the cursor belongs to."""
        return self._conn

    @property
    def adapters(self) -> AdaptersMap:
        """The adapters of this cursor, in effect from its next execute."""
        return self._adapters

    @property
    def closed(self) -> bool:
        """True after close()."""
        return self._closed

    @property
    def row_factory(self) -> RowFactory:
        """The row factory; assigning it also changes the rows not yet fetched."""
        return self._row_factory

    @row_factory.setter
    def row_factory(self, value: RowFactory) -> None:
        self._row_factory = value
        result = self.pgresult
        if result is not None and result.status == ExecStatus.TUPLES_OK:
            self._set_row_maker()

    def _describe(self, result: PGresult) -> list[Column]:
        """The Column objects of the fields of a result."""
        encoding = self._tx.encoding if self._tx is not None else "utf-8"
        return [Column(result, index, encoding) for index in range(result.nfields)]

    @property
    def statusmessage(self) -> str | None:
        """The command tag of the current result, for example 'INSERT 0 1'."""
        result = self.pgresult
        tag = result.command_status if result is not None else None
        return tag.decode("ascii", "replace") if tag else None

    @property
    def lastrowid(self) -> None:
        """Always None: PostgreSQL tables have no row IDs (PEP 249 extension)."""
        return None

    def _set_row_maker(self) -> None:
        maker = self._row_factory(self)
        self._make_row = None if maker is tuple else maker

    def _check_usable(self) -> None:
        if self._closed:
            raise e.InterfaceError("the cursor is closed")
        self._conn._check_open()

    def _close(self) -> None:
        self._closed = True
        self._reset()

    def _convert(
        self, tx: Transformer, query: Query, params: Params | None
    ) -> tuple[bytes, list[bytes | None] | None, list[int] | None]:
        """Convert the placeholders and dump the parameters; sends nothing."""
        sql, values = _queries.prepare(query, params, tx.encoding)
        if values is None:
            return sql, None, None
        dumped, oids = tx.dump_sequence(values)
        return sql, dumped, oids

    def setinputsizes(self, sizes: Sequence[Any]) -> None:
        """Do nothing: parameters need no size declaration (PEP 249)."""

    def setoutputsize(self, size: int, column: int | None = None) -> None:
        """Do nothing: columns need no size declaration (PEP 249)."""


class BaseCursor(_CursorBase):
    """All state and every generator of a cursor; no waiting, no lock."""

    def __init__(
        self, connection: Any, *, row_factory: RowFactory | None = None
    ) -> None:
        super().__init__(connection, row_factory=row_factory)
        self._results: list[PGresult] = []
        self._reset()

    def _reset(self) -> None:
        """Forget the results of the previous statement and release them."""
        for result in self._results:
            result.clear()
        self._results = []
        self._iresult = 0
        self._description: list[Column] | None = None
        self._pos = 0
        self._rowcount = -1
        super()._reset()

    @property
    def description(self) -> list[Column] | None:
        """The columns of the current result; None when it has no rows to give."""
        result = self.pgresult
        if result is None or result.status != ExecStatus.TUPLES_OK:
            return None
        if self._description is None:
            self._description = self._describe(result)
        return self._description

    @property
    def rowcount(self) -> int:
        """Rows the last statement returned or affected; -1 when unknown."""
        return self._rowcount

    def _send(
        self,
        sql: bytes,
        dumped: Sequence[bytes | None] | None,
        oids: Sequence[int] | None,
    ) -> None:
        pgconn = self._conn.pgconn
        if dumped is None:
            pgconn.send_query(sql)
        else:
            pgconn.send_query_params(sql, dumped, oids)

    def _execute_gen(self, query: Query, params: Params | None = None) -> PQGen[None]:
        self._reset()
        self._check_usable()
        tx = Transformer(self)  # type: ignore[arg-type]
        sql, dumped, oids = self._convert(tx, query, params)
        yield from self._conn._start_query()
        results = yield from _exec_and_check(
            self._conn.pgconn, lambda: self._send(sql, dumped, oids)
        )
        self._set_results(results, tx)

    def _set_results(
        self,
        results: list[PGresult],
        tx: Transformer,
        *,
        capture_settings: bool = True,
    ) -> None:
        self._results = results
        self._tx = tx
        try:
            # Execute still owns the connection lock; later selections need none.
            if capture_settings:
                tx._capture_result_settings(results)
            self._select_result(0)
        except BaseException:
            self._reset()
            raise

    def _select_result(self, index: int) -> None:
        """Make one of the results the current one."""
        result = self._results[index]
        self._iresult = index
        self.pgresult = result
        self._description = None
        self._pos = 0
        assert self._tx is not None
        self._tx.set_pgresult(result)
        count = result.command_tuples
        self._make_row = None
        if result.status == ExecStatus.TUPLES_OK:
            if count is None:
                count = result.ntuples
            self._set_row_maker()
        self._rowcount = -1 if count is None else count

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
                results = yield from _exec_and_check(
                    pgconn, lambda: self._send(sql, dumped, oids)
                )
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
