"""COPY ... FROM STDIN and COPY ... TO STDOUT: the copy object."""
from __future__ import annotations

from types import TracebackType
from typing import TYPE_CHECKING, Any, Iterator, Sequence, Union

from . import _copyfmt, _copygen
from . import errors as e
from . import generators
from ._conn_core import logger
from ._cur_results import check_results, end_copy
from ._diagnostic import error_from_result
from ._gentypes import PQGen
from ._queries import Params, Query
from ._transformer import Transformer
from .pq import ExecStatus, TransactionStatus

if TYPE_CHECKING:
    from .pq import PGresult

Buffer = Union[bytes, bytearray, memoryview]

# Rows and blocks are collected up to this many bytes before they are sent.
FLUSH_SIZE = 32 * 1024

_NEW, _IN, _OUT, _DONE = "new", "in", "out", "done"
_FAILED = (
    ExecStatus.FATAL_ERROR, ExecStatus.NONFATAL_ERROR, ExecStatus.BAD_RESPONSE,
)


class BaseCopy:
    """State and generators of one COPY; no waiting, no lock."""

    def __init__(
        self, cursor: Any, statement: Query, params: Params | None = None
    ) -> None:
        self.cursor = cursor
        self._conn = cursor._conn
        self._statement = statement
        self._params = params
        self._state = _NEW
        self._direction: str | None = None
        self._pending = bytearray()
        self._tx: Transformer | None = None
        self._nfields = 0
        self._binary = False

    def __repr__(self) -> str:
        cls = type(self)
        name = f"{cls.__module__}.{cls.__qualname__}"
        return f"<{name} [{self._state}] at 0x{id(self):x}>"

    @property
    def connection(self) -> Any:
        """The connection the COPY runs on."""
        return self._conn

    def set_types(self, types: Sequence[int]) -> None:
        """Choose the loaders of read_row() and rows() by type OID, per column.

        COPY carries no type information: without this call every value is
        returned as str.
        """
        self._check(_OUT, "set_types")
        if len(types) != self._nfields:
            raise e.ProgrammingError(
                f"set_types() got {len(types)} types for {self._nfields} columns"
            )
        assert self._tx is not None
        self._tx.set_loader_types(list(types))

    def _check(self, state: str, method: str) -> None:
        if self._state == state:
            return
        if self._state == _NEW:
            raise e.ProgrammingError(f"{method}() needs a copy block: use 'with'")
        if state == _OUT and self._state == _DONE and self._direction == _OUT:
            return
        wanted = "COPY ... FROM STDIN" if state == _IN else "COPY ... TO STDOUT"
        raise e.ProgrammingError(f"{method}() can be used only during {wanted}")

    def _start_gen(self) -> PQGen[None]:
        """Send the statement and take the answer that starts the COPY."""
        if self._state != _NEW:
            raise e.ProgrammingError("a copy block cannot be entered twice")
        cursor = self.cursor
        cursor._check_usable()
        cursor._reset()
        tx = Transformer(cursor)
        sql, dumped, _oids = cursor._convert(tx, self._statement, self._params)
        if dumped:
            raise e.NotSupportedError(
                "copy() cannot bind parameters: PostgreSQL accepts none in a"
                " COPY statement"
            )
        yield from self._conn._start_query()
        pgconn = self._conn.pgconn
        # Always the extended protocol: it takes one statement only.
        pgconn.send_query_params(sql, [], None)
        results = yield from generators.execute(pgconn)
        error = self._begin(results, tx)
        if error is None:
            return
        if results and results[-1].status == ExecStatus.COPY_BOTH:
            yield from end_copy(pgconn, ExecStatus.COPY_BOTH)
        for result in results:
            result.clear()
        raise error

    def _begin(self, results: list[PGresult], tx: Transformer) -> Exception | None:
        """Enter the COPY state the results announce, or say why not."""
        if not results:
            return e.InternalError("the statement returned no result")
        result = results[-1]
        status = result.status
        if status in _FAILED:
            return error_from_result(result, self._conn.pgconn._encoding)
        if status == ExecStatus.COPY_BOTH:
            return e.NotSupportedError("COPY BOTH is not supported")
        if status not in (ExecStatus.COPY_IN, ExecStatus.COPY_OUT):
            return e.ProgrammingError(
                "copy() needs a COPY ... FROM STDIN or COPY ... TO STDOUT statement"
            )
        self._nfields = result.nfields
        self._binary = bool(result.binary_tuples)
        try:
            tx._capture_result_settings(results)
            tx.set_loader_types([0] * self._nfields)
        finally:
            for result in results:
                result.clear()
        self._tx = tx
        self._state = _IN if status == ExecStatus.COPY_IN else _OUT
        self._direction = self._state
        return None

    def _to_bytes(self, buffer: Buffer | str) -> bytes:
        if isinstance(buffer, str):
            assert self._tx is not None
            return buffer.encode(self._tx.encoding)
        if isinstance(buffer, (bytes, bytearray, memoryview)):
            return bytes(buffer)
        raise TypeError(
            f"cannot write {type(buffer).__name__}: use bytes or str"
        )

    def _add(self, buffer: Buffer | str) -> bool:
        """Queue a block of data; True when the queue should be sent."""
        self._check(_IN, "write")
        self._pending += self._to_bytes(buffer)
        return len(self._pending) >= FLUSH_SIZE

    def _add_row(self, row: Sequence[Any]) -> bool:
        """Queue one row in the text format; True when the queue should be sent."""
        self._check(_IN, "write_row")
        if self._binary:
            raise e.NotSupportedError("write_row() supports only the text format")
        assert self._tx is not None
        values, _oids = self._tx.dump_sequence(row)
        self._pending += _copyfmt.format_row(values)
        return len(self._pending) >= FLUSH_SIZE

    def _flush_gen(self) -> PQGen[None]:
        """Send what is queued."""
        if self._pending:
            data = bytes(self._pending)
            del self._pending[:]
            yield from _copygen.copy_write(self._conn.pgconn, data)

    def _read_gen(self) -> PQGen[bytes]:
        """Return the next block of COPY TO data; b"" when there is no more."""
        self._check(_OUT, "read")
        if self._state == _DONE:
            return b""
        item = yield from _copygen.copy_read(self._conn.pgconn)
        if isinstance(item, bytes):
            return item
        yield from self._end_gen(item)
        return b""

    def _read_row_gen(self) -> PQGen["tuple[Any, ...] | None"]:
        """Return the next row of COPY TO as a tuple; None when there is no more."""
        self._check(_OUT, "read_row")
        if self._binary:
            raise e.NotSupportedError("read_row() supports only the text format")
        data = yield from self._read_gen()
        if not data:
            return None
        assert self._tx is not None
        return self._tx.load_sequence(_copyfmt.parse_row(data))

    def _end_gen(self, results: list[PGresult]) -> PQGen[None]:
        """The COPY is over: raise its error or hand its result to the cursor."""
        self._state = _DONE
        yield from check_results(self._conn.pgconn, results)
        tx = self._tx
        assert tx is not None
        settings = tx._result_settings
        try:
            self.cursor._set_results(results, tx)
        finally:
            tx._result_settings = settings

    def _finish_gen(self, exc: BaseException | None) -> PQGen[None]:
        """Leave the block: end the COPY, or abort it when `exc` is given."""
        state = self._state
        if state not in (_IN, _OUT):
            return
        conn = self._conn
        pgconn = conn.pgconn
        if exc is None:
            if state == _IN:
                yield from self._flush_gen()
                results = yield from _copygen.copy_end(pgconn)
            else:
                while True:
                    item = yield from _copygen.copy_read(pgconn)
                    if not isinstance(item, bytes):
                        results = item
                        break
            yield from self._end_gen(results)
            return
        self._state = _DONE
        del self._pending[:]
        if conn._closed or conn._broken:
            return
        if state == _IN:
            text = f"aborted by the client: {type(exc).__name__}: {exc}"
            message = text.replace("\x00", " ").encode(pgconn._encoding, "replace")
            results = yield from _copygen.copy_end(pgconn, message)
        else:
            if pgconn.transaction_status == TransactionStatus.ACTIVE:
                conn._cancel_handle.cancel()
            while True:
                item = yield from _copygen.copy_read(pgconn)
                if not isinstance(item, bytes):
                    results = item
                    break
        for result in results:
            result.clear()


class Copy(BaseCopy):
    """The context manager cursor.copy() returns (blocking)."""

    __module__ = "stuntgres"

    def __enter__(self) -> Copy:
        if self._state != _NEW:
            raise e.ProgrammingError("a copy block cannot be entered twice")
        self._conn.lock.acquire()
        try:
            self._conn.wait(self._start_gen())
        except BaseException:
            self._conn.lock.release()
            raise
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> None:
        try:
            if exc_val is None:
                self._conn.wait(self._finish_gen(None))
            else:
                try:
                    self._conn.wait(self._finish_gen(exc_val))
                except Exception as error:
                    logger.warning(
                        "error ignored while aborting COPY on %r: %s",
                        self._conn, error,
                    )
        finally:
            self._conn.lock.release()

    def write(self, buffer: Buffer | str) -> None:
        """Send a block of COPY FROM STDIN data; str is encoded first."""
        if self._add(buffer):
            self._conn.wait(self._flush_gen())

    def write_row(self, row: Sequence[Any]) -> None:
        """Send one row; its values are dumped as parameters are."""
        if self._add_row(row):
            self._conn.wait(self._flush_gen())

    def read(self) -> bytes:
        """Return the next block of COPY TO STDOUT data; b"" at the end."""
        self._check(_OUT, "read")
        if self._state == _DONE:
            return b""
        data: bytes = self._conn.wait(self._read_gen())
        return data

    def __iter__(self) -> Iterator[bytes]:
        while True:
            data = self.read()
            if not data:
                break
            yield data

    def read_row(self) -> tuple[Any, ...] | None:
        """Return the next row of COPY TO STDOUT; None at the end."""
        self._check(_OUT, "read_row")
        if self._binary:
            raise e.NotSupportedError("read_row() supports only the text format")
        if self._state == _DONE:
            return None
        row: tuple[Any, ...] | None = self._conn.wait(self._read_row_gen())
        return row

    def rows(self) -> Iterator[tuple[Any, ...]]:
        """Iterate over the rows of COPY TO STDOUT."""
        while True:
            row = self.read_row()
            if row is None:
                break
            yield row
