"""Server-side (named) cursors: state, statements and generators."""
from __future__ import annotations

from typing import TYPE_CHECKING, Any

from . import errors as e
from . import generators
from ._column import Column
from ._cur_results import check_results
from ._cursor_base import _CursorBase
from ._gentypes import PQGen
from ._queries import Params, Query
from ._sql_util import quote_identifier
from ._transformer import Transformer
from .pq import ExecStatus, TransactionStatus
from .rows import RowFactory

if TYPE_CHECKING:
    from .pq import PGresult

_NO_RESULT = "no result available: execute a statement first"
_OUTSIDE = "the position is outside the result"
_EXISTS = b"SELECT 1 FROM pg_catalog.pg_cursors WHERE name = $1"


class ServerCursorBase(_CursorBase):
    """A cursor whose rows stay on the server until they are fetched."""

    def __init__(
        self,
        connection: Any,
        name: str,
        *,
        row_factory: RowFactory | None = None,
        scrollable: bool | None = None,
        withhold: bool = False,
    ) -> None:
        if not name:
            raise e.ProgrammingError("a server-side cursor needs a name")
        super().__init__(connection, row_factory=row_factory)
        self._name = name
        self._scrollable = scrollable
        self._withhold = bool(withhold)
        self._declared = False
        self._described: PGresult | None = None
        self._columns: list[Column] | None = None
        self._spot: int | None = None
        self.itersize = 100

    def _reset(self) -> None:
        if self.pgresult is not None:
            self.pgresult.clear()
        if self._described is not None:
            self._described.clear()
        self._described = None
        self._columns = None
        self._spot = None
        super()._reset()

    @property
    def name(self) -> str:
        """The name of the cursor on the server."""
        return self._name

    @property
    def scrollable(self) -> bool | None:
        """True: SCROLL; False: NO SCROLL; None: left to the server."""
        return self._scrollable

    @property
    def withhold(self) -> bool:
        """True when the cursor outlives the transaction (WITH HOLD)."""
        return self._withhold

    @property
    def description(self) -> list[Column] | None:
        """The columns of the cursor's query; None before execute()."""
        described = self._described
        if described is None:
            return None
        if self._columns is None:
            self._columns = self._describe(described)
        return self._columns

    @property
    def rowcount(self) -> int:
        """Always -1: the server does not tell how many rows the query has."""
        return -1

    @property
    def rownumber(self) -> int | None:
        """Index of the next row to fetch; None when it is not known."""
        return self._spot

    def _ident(self) -> bytes:
        codec: str = self._conn._codec
        return quote_identifier(self._name).encode(codec)

    def _check_declared(self) -> None:
        self._check_usable()
        if not self._declared:
            raise e.ProgrammingError(_NO_RESULT)

    def _declare_gen(self, query: Query, params: Params | None = None) -> PQGen[None]:
        """DECLARE the cursor, then describe its portal."""
        self._check_usable()
        conn = self._conn
        pgconn = conn.pgconn
        if self._declared:
            yield from self._close_portal_gen()
        self._reset()
        tx = Transformer(self)  # type: ignore[arg-type]
        sql, dumped, oids = self._convert(tx, query, params)
        yield from conn._start_query()
        parts = [b"DECLARE ", self._ident()]
        if self._scrollable is not None:
            parts.append(b" SCROLL" if self._scrollable else b" NO SCROLL")
        parts.append(b" CURSOR")
        if self._withhold:
            parts.append(b" WITH HOLD")
        parts.append(b" FOR ")
        parts.append(sql)
        # Always the extended protocol: it takes one statement only.
        pgconn.send_query_params(b"".join(parts), dumped or [], oids)
        results = yield from generators.execute(pgconn)
        yield from check_results(pgconn, results)
        for result in results:
            result.clear()
        self._declared = True
        pgconn.send_describe_portal(self._name.encode(conn._codec))
        results = yield from generators.execute(pgconn)
        yield from check_results(pgconn, results)
        self._described = results[-1]
        self._tx = tx
        self._spot = 0

    def _fetch_gen(self, count: int | None) -> PQGen["list[Any]"]:
        """FETCH FORWARD `count` rows (None: ALL) and convert them."""
        self._check_declared()
        conn = self._conn
        yield from conn._start_query()
        howmany = b"ALL" if count is None else b"%d" % count
        command = b"FETCH FORWARD " + howmany + b" FROM " + self._ident()
        result = yield from conn._exec_command(command)
        if self.pgresult is not None:
            self.pgresult.clear()
        self.pgresult = result
        assert self._tx is not None
        self._tx.set_pgresult(result)
        self._make_row = None
        if result.status == ExecStatus.TUPLES_OK:
            self._set_row_maker()
        rows: list[Any] = self._tx.load_rows(0, result.ntuples, self._make_row)
        if self._spot is not None:
            self._spot += len(rows)
        return rows

    def _scroll_gen(self, value: int, mode: str = "relative") -> PQGen[None]:
        """MOVE the cursor so that the next fetch starts at the target index."""
        self._check_declared()
        if mode == "relative":
            if self._spot is None:
                raise e.ProgrammingError(
                    "the position of the cursor is not known:"
                    " use scroll(value, 'absolute')"
                )
            if value == 0:
                return
            target = self._spot + value
        elif mode == "absolute":
            target = value
        else:
            raise ValueError(f"bad mode {mode!r}: use 'relative' or 'absolute'")
        if target < 0:
            raise IndexError(_OUTSIDE)
        conn = self._conn
        yield from conn._start_query()
        command = b"MOVE ABSOLUTE %d FROM " % target + self._ident()
        result = yield from conn._exec_command(command)
        moved = result.command_tuples
        result.clear()
        if target > 0 and not moved:
            self._spot = None
            raise IndexError(_OUTSIDE)
        self._spot = target

    def _close_portal_gen(self) -> PQGen[None]:
        """CLOSE the cursor on the server when it is still there."""
        self._declared = False
        conn = self._conn
        if conn.closed:
            return
        pgconn = conn.pgconn
        status = pgconn.transaction_status
        if status == TransactionStatus.IDLE:
            # Without WITH HOLD the cursor ended with its transaction.
            if not self._withhold:
                return
        elif status != TransactionStatus.INTRANS:
            return
        # A CLOSE of a cursor that is gone would abort the transaction.
        pgconn.send_query_params(_EXISTS, [self._name.encode(conn._codec)], None)
        results = yield from generators.execute(pgconn)
        yield from check_results(pgconn, results)
        exists = results[-1].ntuples > 0
        for result in results:
            result.clear()
        if exists:
            result = yield from conn._exec_command(b"CLOSE " + self._ident())
            result.clear()

    def _close_gen(self) -> PQGen[None]:
        """Close the cursor: on the server when possible, then locally."""
        if self._closed:
            return
        try:
            if self._declared:
                yield from self._close_portal_gen()
        finally:
            self._close()
