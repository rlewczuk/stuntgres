from __future__ import annotations

from .. import errors as e
from .._encodings import python_codec
from . import _ffi
from ._conninfo import Conninfo
from ._enums import ConnStatus, TransactionStatus
from ._pgconn_cancel import CancelMixin
from ._pgconn_copy import CopyMixin
from ._pgconn_exec import ExecMixin
from ._pgconn_notify import NotifyMixin
from ._pgconn_prepared import PreparedMixin
from ._pgconn_rowmodes import RowModesMixin
from .misc import ConninfoOption, error_message, need_bytes


class PGconn(
    PreparedMixin, RowModesMixin, CancelMixin, NotifyMixin, CopyMixin, ExecMixin
):
    """Own a connection and expose its lifecycle and reported session state."""

    __slots__ = ()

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
    def _encoding(self) -> str:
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
