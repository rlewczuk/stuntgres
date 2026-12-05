"""State of a cursor and the execution of one statement."""
from __future__ import annotations

from typing import TYPE_CHECKING, Any, Sequence

from . import _queries
from . import errors as e
from . import generators
from ._column import Column
from ._cur_results import check_results
from ._gentypes import PQGen
from ._queries import Params, Query
from ._transformer import Transformer
from .adapt import AdaptersMap
from .pq import ExecStatus
from .rows import RowFactory, RowMaker

if TYPE_CHECKING:
    from .pq import PGresult


class CurCore:
    """Everything a cursor remembers, and execute(); BaseCursor adds the rest."""

    def __init__(
        self, connection: Any, *, row_factory: RowFactory | None = None
    ) -> None:
        self._conn = connection
        self._adapters = AdaptersMap(connection.adapters)
        self._row_factory: RowFactory = row_factory or connection.row_factory
        self.arraysize = 1
        self._closed = False
        self._results: list[PGresult] = []
        self._reset()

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
        """Forget the results of the previous statement and release them."""
        for result in self._results:
            result.clear()
        self._results = []
        self._iresult = 0
        self.pgresult: PGresult | None = None
        self._tx: Transformer | None = None
        self._make_row: RowMaker | None = None
        self._description: list[Column] | None = None
        self._pos = 0
        self._rowcount = -1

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

    @property
    def description(self) -> list[Column] | None:
        """The columns of the current result; None when it has no rows to give."""
        result = self.pgresult
        if result is None or result.status != ExecStatus.TUPLES_OK:
            return None
        if self._description is None:
            self._description = self._describe(result)
        return self._description

    def _describe(self, result: PGresult) -> list[Column]:
        """The Column objects of the fields of a result."""
        encoding = self._tx.encoding if self._tx is not None else "utf-8"
        return [Column(result, index, encoding) for index in range(result.nfields)]

    @property
    def rowcount(self) -> int:
        """Rows the last statement returned or affected; -1 when unknown."""
        return self._rowcount

    @property
    def statusmessage(self) -> str | None:
        """The command tag of the current result, for example 'INSERT 0 1'."""
        result = self.pgresult
        tag = result.command_status if result is not None else None
        return tag.decode("ascii", "replace") if tag else None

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
        self._send(sql, dumped, oids)
        results = yield from generators.execute(self._conn.pgconn)
        yield from check_results(self._conn.pgconn, results)
        self._set_results(results, tx)

    def _set_results(self, results: list[PGresult], tx: Transformer) -> None:
        self._results = results
        self._tx = tx
        try:
            # Execute still owns the connection lock; later selections need none.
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

    def _set_row_maker(self) -> None:
        maker = self._row_factory(self)
        self._make_row = None if maker is tuple else maker

    def setinputsizes(self, sizes: Sequence[Any]) -> None:
        """Do nothing: parameters need no size declaration (PEP 249)."""

    def setoutputsize(self, size: int, column: int | None = None) -> None:
        """Do nothing: columns need no size declaration (PEP 249)."""

    @property
    def lastrowid(self) -> None:
        """Always None: PostgreSQL tables have no row IDs (PEP 249 extension)."""
        return None
