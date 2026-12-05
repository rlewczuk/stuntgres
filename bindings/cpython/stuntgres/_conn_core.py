"""State, checks and the command path shared by Connection and AsyncConnection."""
from __future__ import annotations

import enum
import logging
import os
import threading
import time
import warnings
import weakref
from collections import deque
from functools import partial
from typing import TYPE_CHECKING, Any, Callable, NamedTuple

from . import errors as e
from . import generators
from ._connection_info import ConnectionInfo
from ._diagnostic import error_from_result
from ._gentypes import PQGen, PQGenConn
from .adapt import AdaptersMap, context_adapters
from .pq import ConnStatus, ExecStatus, TransactionStatus
from .rows import RowFactory, tuple_row

if TYPE_CHECKING:
    from .pq import PGconn, PGnotify, PGresult

logger = logging.getLogger("stuntgres")

# Seconds an interrupted statement gets to end after its cancel request.
CANCEL_TIMEOUT = 5.0
# Longest single wait of notifies(): it lets go of the connection this often.
NOTIFY_INTERVAL = 0.1


class IsolationLevel(enum.IntEnum):
    """The isolation levels a transaction can be started with."""

    READ_UNCOMMITTED = 1
    READ_COMMITTED = 2
    REPEATABLE_READ = 3
    SERIALIZABLE = 4


class Notify(NamedTuple):
    """A notification received from the server (LISTEN / NOTIFY)."""

    channel: str
    payload: str
    pid: int


class NotifyWindow:
    """Bookkeeping of one notifies() call: how many more, how much longer."""

    def __init__(self, timeout: float | None, stop_after: int | None) -> None:
        self.deadline = None if timeout is None else time.monotonic() + timeout
        self.stop_after = stop_after
        self.count = 0
        self.expired = False

    def full(self) -> bool:
        """True when stop_after notifications were handed out."""
        return self.stop_after is not None and self.count >= self.stop_after

    def interval(self) -> float:
        """Seconds the next wait may take; marks the window expired at the end."""
        if self.deadline is None:
            return NOTIFY_INTERVAL
        left = self.deadline - time.monotonic()
        if left <= 0:
            self.expired = True
            return 0.0
        return min(left, NOTIFY_INTERVAL)


def _route_notice(wself: Callable[[], Any], result: PGresult) -> None:
    self = wself()
    if self is not None:
        self._on_notice(result)


def _route_notify(wself: Callable[[], Any], pgn: PGnotify) -> None:
    self = wself()
    if self is not None:
        self._on_notify(pgn)


_LEVELS = {
    IsolationLevel.READ_UNCOMMITTED: b"READ UNCOMMITTED",
    IsolationLevel.READ_COMMITTED: b"READ COMMITTED",
    IsolationLevel.REPEATABLE_READ: b"REPEATABLE READ",
    IsolationLevel.SERIALIZABLE: b"SERIALIZABLE",
}

_OK = (ExecStatus.COMMAND_OK, ExecStatus.TUPLES_OK)
_FAILED = (
    ExecStatus.FATAL_ERROR, ExecStatus.NONFATAL_ERROR, ExecStatus.BAD_RESPONSE,
)


class ConnCore:
    """Everything a connection remembers, its checks and its command path."""

    # PEP 249 optional extension: the exceptions as connection attributes.
    Warning = e.Warning
    Error = e.Error
    InterfaceError = e.InterfaceError
    DatabaseError = e.DatabaseError
    DataError = e.DataError
    OperationalError = e.OperationalError
    IntegrityError = e.IntegrityError
    InternalError = e.InternalError
    ProgrammingError = e.ProgrammingError
    NotSupportedError = e.NotSupportedError

    def __init__(self, pgconn: PGconn) -> None:
        self.pgconn = pgconn
        self.row_factory: RowFactory = tuple_row
        self.cursor_factory: Any = None
        self._autocommit = False
        self._isolation_level: IsolationLevel | None = None
        self._read_only: bool | None = None
        self._deferrable: bool | None = None
        self._closed = False
        self._broken = False
        self._pid = os.getpid()
        self._codec = "utf-8"
        self._adapters = AdaptersMap(context_adapters(None))
        self._handlers_lock = threading.Lock()
        self._notice_handlers: tuple[Callable[[Any], None], ...] = ()
        self._notify_handlers: tuple[Callable[[Notify], None], ...] = ()
        self._notify_backlog: deque[Notify] = deque()
        self._num_transactions = 0
        self._tpc: Any = None
        self._cancel_handle = pgconn.get_cancel()
        wself = weakref.ref(self)
        pgconn.notice_handler = partial(_route_notice, wself)
        pgconn.notify_handler = partial(_route_notify, wself)

    def __del__(self) -> None:
        if getattr(self, "_closed", True) or self._broken:
            return
        if self._pid != os.getpid():
            return
        warnings.warn(
            f"{self!r} was deleted while still open: close it or use it in a"
            " 'with' statement",
            ResourceWarning,
            source=self,
        )

    def __repr__(self) -> str:
        cls = type(self)
        state = "closed" if self._closed else "broken" if self._broken else "open"
        return f"<{cls.__module__}.{cls.__qualname__} [{state}] at 0x{id(self):x}>"

    @classmethod
    def _connect_gen(
        cls, conninfo: str, *, autocommit: bool = False
    ) -> PQGenConn[Any]:
        """Make the connection; sends no SQL."""
        pgconn = yield from generators.connect(conninfo.encode("utf-8"))
        conn = cls(pgconn)
        conn._autocommit = bool(autocommit)
        return conn

    @property
    def closed(self) -> bool:
        """True when the connection cannot be used: closed or lost."""
        return self._closed or self._broken

    @property
    def broken(self) -> bool:
        """True when the connection was lost, not closed by close()."""
        return self._broken and not self._closed

    @property
    def info(self) -> ConnectionInfo:
        """Facts about the connection and the session."""
        return ConnectionInfo(self.pgconn)

    @property
    def adapters(self) -> AdaptersMap:
        """The adapters of this connection; cursors made later inherit them."""
        return self._adapters

    @property
    def connection(self) -> Any:
        """The connection itself (it is its own adaptation context)."""
        return self

    def fileno(self) -> int:
        """Return the descriptor to wait on; never read, write or close it."""
        return self.pgconn.socket

    def _wait_fileno(self) -> int:
        """The descriptor the waiters poll; -1 once the connection is gone.

        A generator of a closed or lost connection raises in its own check
        before it waits, so the -1 is never polled.
        """
        self._note_status()
        if self._closed or self._broken:
            return -1
        return self.pgconn.socket

    def _note_status(self) -> None:
        """Remember a lost connection; called with the connection's lock held.

        closed and broken answer from what is remembered here, so they never
        call the library and may be read from any thread.
        """
        if not self._closed and self.pgconn.status != ConnStatus.OK:
            self._broken = True

    def _check_closed(self) -> None:
        """Raise when close() was called; calls nothing of the library."""
        if self._closed:
            raise e.OperationalError("the connection is closed")

    def _check_open(self) -> None:
        """Raise unless the connection can take a command."""
        self._check_closed()
        self._note_status()
        if self._broken:
            raise e.OperationalError("the connection is lost")
        # Remembered for the notice callback, which must not call the library.
        self._codec = self.pgconn._encoding

    def _check_intrans(self, attribute: str) -> None:
        """Raise unless the session is idle: no attribute change in between."""
        self._check_open()
        status = self.pgconn.transaction_status
        if status != TransactionStatus.IDLE:
            name = TransactionStatus(status).name
            raise e.ProgrammingError(
                f"cannot change {attribute} inside a transaction"
                f" (transaction status {name})"
            )

    def _finish(self) -> None:
        """Close the native connection; never waits for a running statement."""
        self._closed = True
        self.pgconn.finish()

    def _assign(self, name: str, value: Any) -> None:
        """Set a session attribute by assignment; the public classes define it."""
        raise NotImplementedError

    def _on_notice(self, result: PGresult) -> None:
        """Called inside the library for every notice; BaseConnection routes it."""

    def _on_notify(self, pgn: PGnotify) -> None:
        """Called for every notification; BaseConnection routes it."""

    @property
    def isolation_level(self) -> IsolationLevel | None:
        """Isolation level of new transactions; None: the session default."""
        return self._isolation_level

    @isolation_level.setter
    def isolation_level(self, value: IsolationLevel | None) -> None:
        self._assign("isolation_level", value)

    @property
    def read_only(self) -> bool | None:
        """Whether new transactions are read-only; None: the session default."""
        return self._read_only

    @read_only.setter
    def read_only(self, value: bool | None) -> None:
        self._assign("read_only", value)

    @property
    def deferrable(self) -> bool | None:
        """Whether new transactions are deferrable; None: the session default."""
        return self._deferrable

    @deferrable.setter
    def deferrable(self, value: bool | None) -> None:
        self._assign("deferrable", value)

    def _set_isolation_level(self, value: IsolationLevel | None) -> None:
        self._check_intrans("isolation_level")
        self._isolation_level = None if value is None else IsolationLevel(value)

    def _set_read_only(self, value: bool | None) -> None:
        self._check_intrans("read_only")
        self._read_only = None if value is None else bool(value)

    def _set_deferrable(self, value: bool | None) -> None:
        self._check_intrans("deferrable")
        self._deferrable = None if value is None else bool(value)

    def _begin_statement(self) -> bytes:
        """BEGIN with the options the three attributes ask for."""
        parts = [b"BEGIN"]
        if self._isolation_level is not None:
            parts.append(b"ISOLATION LEVEL " + _LEVELS[self._isolation_level])
        if self._read_only is not None:
            parts.append(b"READ ONLY" if self._read_only else b"READ WRITE")
        if self._deferrable is not None:
            parts.append(b"DEFERRABLE" if self._deferrable else b"NOT DEFERRABLE")
        return b" ".join(parts)

    @property
    def autocommit(self) -> bool:
        """False (the default): a transaction is begun before a statement."""
        return self._autocommit

    @autocommit.setter
    def autocommit(self, value: bool) -> None:
        self._assign("autocommit", value)

    def _set_autocommit(self, value: bool) -> None:
        self._check_intrans("autocommit")
        self._autocommit = bool(value)

    def _exec_command(self, command: bytes) -> PQGen[PGresult]:
        """Run a statement of the connection's own; return its last result."""
        self._check_open()
        self.pgconn.send_query(command)
        results = yield from generators.execute(self.pgconn)
        if not results:
            raise e.InternalError(f"no result for {command.decode('ascii', 'replace')}")
        for result in results:
            if result.status in _FAILED:
                raise error_from_result(result, self.pgconn._encoding)
        result = results[-1]
        if result.status not in _OK:
            name = ExecStatus(result.status).name
            raise e.InternalError(
                f"unexpected result {name} for {command.decode('ascii', 'replace')}"
            )
        return result

    def _start_query(self) -> PQGen[None]:
        """Before a statement: BEGIN when autocommit is off and none is open."""
        self._check_open()
        if self._autocommit:
            return
        if self.pgconn.transaction_status != TransactionStatus.IDLE:
            return
        yield from self._exec_command(self._begin_statement())

    def _check_not_managed(self, method: str) -> None:
        if self._num_transactions:
            raise e.ProgrammingError(
                f"{method}() cannot be used inside a transaction() block"
            )
        if self._tpc is not None:
            raise e.ProgrammingError(
                f"{method}() cannot be used during a two-phase transaction"
            )

    def _commit_gen(self) -> PQGen[None]:
        """COMMIT, unless the session is idle."""
        self._check_open()
        self._check_not_managed("commit")
        if self.pgconn.transaction_status == TransactionStatus.IDLE:
            return
        yield from self._exec_command(b"COMMIT")

    def _rollback_gen(self) -> PQGen[None]:
        """ROLLBACK, unless the session is idle."""
        self._check_open()
        self._check_not_managed("rollback")
        if self.pgconn.transaction_status == TransactionStatus.IDLE:
            return
        yield from self._exec_command(b"ROLLBACK")
