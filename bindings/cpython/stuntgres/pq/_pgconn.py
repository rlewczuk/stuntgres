from __future__ import annotations

import os
from ctypes import byref, c_void_p, string_at
from typing import Any, Callable, Sequence

from .. import errors as e
from .._encodings import python_codec
from .._types import Buffer
from . import _ffi
from . import _notices
from ._conninfo import Conninfo
from ._enums import ConnStatus, Format, TransactionStatus
from ._params import prepare_params, prepared_params, query_params
from ._pgcancel import PGcancel
from ._pgresult import PGresult
from .misc import ConninfoOption, PGnotify, error_message, need_bytes


def _make_result(conn: PGconn, method: str, ptr: int | None) -> PGresult:
    """Wrap an owned result pointer or report a failed native call."""
    if not ptr:
        raise e.OperationalError(f"{method} failed: {error_message(conn)}")
    return PGresult(conn._lib, ptr)


def _check_sent(conn: PGconn, method: str, rv: int) -> None:
    """Report a native send failure without waiting for a result."""
    if not rv:
        raise e.OperationalError(f"{method} failed: {error_message(conn)}")


class PGconn:
    """Own a connection and expose its lifecycle and reported session state."""

    __slots__ = (
        "_lib", "_ptr", "_notice_key", "notice_handler", "notify_handler",
        "__weakref__",
    )

    notice_handler: Callable[[PGresult], None] | None
    notify_handler: Callable[[PGnotify], None] | None

    def __init__(self, lib: Any, ptr: int) -> None:
        """Initialize a pointer owned by this connection."""
        self._lib = lib
        self._ptr = ptr
        self.notice_handler = None
        self.notify_handler = None
        self._notice_key = _notices.register(self)

    def __del__(self) -> None:
        """Release a live connection only in its library's process."""
        if self._ptr is not None and os.getpid() == self._lib.pid:
            self.finish()

    def __repr__(self) -> str:
        """Return the connection's identity representation."""
        return f"<stuntgres.pq.PGconn at 0x{id(self):x}>"

    def _ensure(self) -> int:
        """Return the live pointer or raise for a closed connection."""
        if self._ptr is None:
            raise e.OperationalError("the connection is closed")
        return self._ptr

    def finish(self) -> None:
        """Release once; remove event-loop descriptor registrations first."""
        ptr, self._ptr = self._ptr, None
        if ptr is not None:
            _notices.unregister(self._notice_key)
            self._lib.PQfinish(ptr)

    @property
    def pgconn_ptr(self) -> int | None:
        """Return the native pointer, or None when closed."""
        return self._ptr

    @classmethod
    def connect(cls, conninfo: bytes) -> PGconn:
        """Connect synchronously, retaining failed attempts for error inspection."""
        need_bytes(conninfo)
        lib = _ffi.get()
        ptr = lib.PQconnectdb(conninfo)
        if not ptr:
            raise MemoryError("PQconnectdb failed")
        return cls(lib, ptr)

    @classmethod
    def connect_start(cls, conninfo: bytes) -> PGconn:
        """Start a connection to be completed with connect_poll and readiness waits."""
        need_bytes(conninfo)
        lib = _ffi.get()
        ptr = lib.PQconnectStart(conninfo)
        if not ptr:
            raise MemoryError("PQconnectStart failed")
        return cls(lib, ptr)

    def connect_poll(self) -> int:
        """Advance connection establishment and return its polling state."""
        return self._lib.PQconnectPoll(self._ensure())

    def reset(self) -> None:
        """Reconnect synchronously; inspect status to determine the outcome."""
        self._lib.PQreset(self._ensure())

    @classmethod
    def ping(cls, conninfo: bytes) -> int:
        """Return the server's availability classification for connection options."""
        need_bytes(conninfo)
        return _ffi.get().PQping(conninfo)

    @property
    def info(self) -> list[ConninfoOption]:
        """Return copied connection options, releasing their native array."""
        opts = self._lib.PQconninfo(self._ensure())
        if not opts:
            raise MemoryError("PQconninfo failed")
        try:
            return Conninfo._options_from_array(opts)
        finally:
            self._lib.PQconninfoFree(opts)

    def _string(self, name: str) -> bytes:
        return getattr(self._lib, name)(self._ensure()) or b""

    @property
    def db(self) -> bytes:
        """Return the database name."""
        return self._string("PQdb")

    @property
    def user(self) -> bytes:
        """Return the connection user name."""
        return self._string("PQuser")

    @property
    def password(self) -> bytes:
        """Return the supplied password, or empty bytes when absent."""
        return self._string("PQpass")

    @property
    def host(self) -> bytes:
        """Return the connection host."""
        return self._string("PQhost")

    @property
    def port(self) -> bytes:
        """Return the connection port."""
        return self._string("PQport")

    @property
    def options(self) -> bytes:
        """Return the supplied server command-line options."""
        return self._string("PQoptions")

    @property
    def status(self) -> int:
        """Return connection status, or BAD after explicit release."""
        if self._ptr is None:
            return ConnStatus.BAD
        return self._lib.PQstatus(self._ptr)

    @property
    def transaction_status(self) -> int:
        """Return transaction status, or UNKNOWN after explicit release."""
        if self._ptr is None:
            return TransactionStatus.UNKNOWN
        return self._lib.PQtransactionStatus(self._ptr)

    def parameter_status(self, name: bytes) -> bytes | None:
        """Return a reported server parameter, or None when it is unknown."""
        return self._lib.PQparameterStatus(self._ensure(), need_bytes(name))

    @property
    def error_message(self) -> bytes:
        """Return the latest native diagnostic, or empty bytes when closed."""
        if self._ptr is None:
            return b""
        return self._lib.PQerrorMessage(self._ptr) or b""

    def get_error_message(self, encoding: str = "utf-8") -> str:
        """Decode the latest diagnostic without trailing newlines."""
        return error_message(self, encoding)

    @property
    def encoding(self) -> str:
        """Return the Python codec name for the session's client encoding."""
        name = None
        if self.status == ConnStatus.OK:
            name = self.parameter_status(b"client_encoding")
        return python_codec(name) if name else "utf-8"

    @property
    def protocol_version(self) -> int:
        """Return the protocol version of the live connection."""
        return self._lib.PQprotocolVersion(self._ensure())

    @property
    def server_version(self) -> int:
        """Return the server's numeric version."""
        return self._lib.PQserverVersion(self._ensure())

    @property
    def socket(self) -> int:
        """Return the readiness descriptor without transferring its ownership."""
        rv = self._lib.PQsocket(self._ensure())
        if rv == -1:
            raise e.OperationalError("the connection is lost")
        return rv

    @property
    def backend_pid(self) -> int:
        """Return the backend session's process identifier."""
        return self._lib.PQbackendPID(self._ensure())

    def exec_(self, command: bytes) -> PGresult:
        """Execute a simple query, returning its last result."""
        return _make_result(
            self, "exec_", self._lib.PQexec(self._ensure(), need_bytes(command))
        )

    def send_query(self, command: bytes) -> None:
        """Send a simple query without waiting for its results."""
        _check_sent(
            self, "send_query",
            self._lib.PQsendQuery(self._ensure(), need_bytes(command)),
        )

    def exec_params(
        self,
        command: bytes,
        param_values: Sequence[Buffer | None] | None,
        param_types: Sequence[int] | None = None,
        param_formats: Sequence[int] | None = None,
        result_format: int = Format.TEXT,
    ) -> PGresult:
        """Execute one parameterized statement with text or binary values."""
        args = query_params(
            command, param_values, param_types, param_formats, result_format
        )
        return _make_result(
            self, "exec_params", self._lib.PQexecParams(self._ensure(), *args)
        )

    def send_query_params(
        self,
        command: bytes,
        param_values: Sequence[Buffer | None] | None,
        param_types: Sequence[int] | None = None,
        param_formats: Sequence[int] | None = None,
        result_format: int = Format.TEXT,
    ) -> None:
        """Send one parameterized statement without waiting for its result."""
        args = query_params(
            command, param_values, param_types, param_formats, result_format
        )
        _check_sent(
            self, "send_query_params",
            self._lib.PQsendQueryParams(self._ensure(), *args),
        )

    def get_result(self) -> PGresult | None:
        """Retrieve the next owned result, or None when the query is drained."""
        ptr = self._lib.PQgetResult(self._ensure())
        return PGresult(self._lib, ptr) if ptr else None

    def consume_input(self) -> None:
        """Consume available input without waiting for a complete result."""
        if self._lib.PQconsumeInput(self._ensure()) != 1:
            raise e.OperationalError(f"consume_input failed: {error_message(self)}")

    def is_busy(self) -> int:
        """Return whether result retrieval would wait for more input."""
        return self._lib.PQisBusy(self._ensure())

    @property
    def nonblocking(self) -> int:
        """Return the native connection's nonblocking flag."""
        return self._lib.PQisnonblocking(self._ensure())

    @nonblocking.setter
    def nonblocking(self, arg: int) -> None:
        """Set the native connection's nonblocking flag."""
        if self._lib.PQsetnonblocking(self._ensure(), arg) < 0:
            raise e.OperationalError(f"nonblocking failed: {error_message(self)}")

    def flush(self) -> int:
        """Flush output, returning zero when done or one when output remains."""
        rv = self._lib.PQflush(self._ensure())
        if rv < 0:
            raise e.OperationalError(f"flush failed: {error_message(self)}")
        return rv

    def prepare(
        self, name: bytes, command: bytes,
        param_types: Sequence[int] | None = None,
    ) -> PGresult:
        """Prepare a named or unnamed statement with optional parameter OIDs."""
        args = prepare_params(name, command, param_types)
        return _make_result(
            self, "prepare", self._lib.PQprepare(self._ensure(), *args)
        )

    def send_prepare(
        self, name: bytes, command: bytes,
        param_types: Sequence[int] | None = None,
    ) -> None:
        """Send a prepare request without waiting for its result."""
        args = prepare_params(name, command, param_types)
        _check_sent(
            self, "send_prepare", self._lib.PQsendPrepare(self._ensure(), *args)
        )

    def exec_prepared(
        self, name: bytes, param_values: Sequence[Buffer | None] | None,
        param_formats: Sequence[int] | None = None,
        result_format: int = Format.TEXT,
    ) -> PGresult:
        """Execute a prepared statement with text or binary parameters."""
        args = prepared_params(name, param_values, param_formats, result_format)
        return _make_result(
            self, "exec_prepared", self._lib.PQexecPrepared(self._ensure(), *args)
        )

    def send_query_prepared(
        self, name: bytes, param_values: Sequence[Buffer | None] | None,
        param_formats: Sequence[int] | None = None,
        result_format: int = Format.TEXT,
    ) -> None:
        """Send a prepared execution without waiting for its result."""
        args = prepared_params(name, param_values, param_formats, result_format)
        _check_sent(
            self, "send_query_prepared",
            self._lib.PQsendQueryPrepared(self._ensure(), *args),
        )

    def describe_prepared(self, name: bytes) -> PGresult:
        """Describe a prepared statement's parameters and result columns."""
        return _make_result(
            self, "describe_prepared",
            self._lib.PQdescribePrepared(self._ensure(), need_bytes(name)),
        )

    def send_describe_prepared(self, name: bytes) -> None:
        """Send a prepared statement description request."""
        _check_sent(
            self, "send_describe_prepared",
            self._lib.PQsendDescribePrepared(self._ensure(), need_bytes(name)),
        )

    def describe_portal(self, name: bytes) -> PGresult:
        """Describe a portal's result columns without consuming its rows."""
        return _make_result(
            self, "describe_portal",
            self._lib.PQdescribePortal(self._ensure(), need_bytes(name)),
        )

    def send_describe_portal(self, name: bytes) -> None:
        """Send a portal description request."""
        _check_sent(
            self, "send_describe_portal",
            self._lib.PQsendDescribePortal(self._ensure(), need_bytes(name)),
        )

    def close_prepared(self, name: bytes) -> PGresult:
        """Close a prepared statement using the optional native function."""
        return _make_result(
            self, "close_prepared",
            self._lib.PQclosePrepared(self._ensure(), need_bytes(name)),
        )

    def send_close_prepared(self, name: bytes) -> None:
        """Send a prepared statement close request."""
        _check_sent(
            self, "send_close_prepared",
            self._lib.PQsendClosePrepared(self._ensure(), need_bytes(name)),
        )

    def close_portal(self, name: bytes) -> PGresult:
        """Close a portal using the optional native function."""
        return _make_result(
            self, "close_portal",
            self._lib.PQclosePortal(self._ensure(), need_bytes(name)),
        )

    def send_close_portal(self, name: bytes) -> None:
        """Send a portal close request."""
        _check_sent(
            self, "send_close_portal",
            self._lib.PQsendClosePortal(self._ensure(), need_bytes(name)),
        )

    def set_single_row_mode(self) -> None:
        """Enable single-row results immediately after sending a query."""
        if not self._lib.PQsetSingleRowMode(self._ensure()):
            raise e.OperationalError("set_single_row_mode failed")

    def set_chunked_rows_mode(self, size: int) -> None:
        """Enable results in chunks of size immediately after sending a query."""
        if not self._lib.PQsetChunkedRowsMode(self._ensure(), size):
            raise e.OperationalError("set_chunked_rows_mode failed")

    def get_cancel(self) -> PGcancel:
        """Return an independently owned cancellation handle."""
        ptr = self._lib.PQgetCancel(self._ensure())
        if not ptr:
            raise e.OperationalError("get_cancel failed")
        return PGcancel(self._lib, ptr)

    def notifies(self) -> PGnotify | None:
        """Return the next queued notification, or None if the queue is empty."""
        ptr = self._lib.PQnotifies(self._ensure())
        if not ptr:
            return None
        try:
            c = ptr.contents
            return PGnotify(c.relname, c.be_pid, c.extra)
        finally:
            self._lib.PQfreemem(ptr)

    def put_copy_data(self, buffer: Buffer) -> int:
        """Queue a COPY input buffer, returning the native readiness status."""
        raw = buffer if isinstance(buffer, bytes) else bytes(buffer)
        rv = self._lib.PQputCopyData(self._ensure(), raw, len(raw))
        if rv < 0:
            raise e.OperationalError(f"put_copy_data failed: {error_message(self)}")
        return rv

    def put_copy_end(self, error: bytes | None = None) -> int:
        """Finish COPY input, optionally aborting it with the supplied error."""
        rv = self._lib.PQputCopyEnd(self._ensure(), error)
        if rv < 0:
            raise e.OperationalError(f"put_copy_end failed: {error_message(self)}")
        return rv

    def get_copy_data(self, async_: int) -> tuple[int, memoryview]:
        """Return a row or COPY status with a view owning Python-managed bytes."""
        buf = c_void_p()
        n = self._lib.PQgetCopyData(self._ensure(), byref(buf), async_)
        if n == -2:
            raise e.OperationalError(f"get_copy_data failed: {error_message(self)}")
        if not buf.value:
            return n, memoryview(b"")
        try:
            return n, memoryview(string_at(buf.value, n))
        finally:
            self._lib.PQfreemem(buf)
