"""State and life cycle shared by Connection and AsyncConnection."""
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
from ._gentypes import PQGenConn
from .adapt import AdaptersMap, context_adapters
from .pq import ConnStatus, TransactionStatus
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


class ConnCore:
    """Everything a connection remembers; the mixins add behavior only."""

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

    def _begin_statement(self) -> bytes:
        """The statement that starts a transaction; see the options mixin."""
        return b"BEGIN"

    def _finish(self) -> None:
        """Close the native connection; never waits for a running statement."""
        self._closed = True
        self.pgconn.finish()

    def _assign(self, name: str, value: Any) -> None:
        """Set a session attribute by assignment; the public classes define it."""
        raise NotImplementedError

    def _on_notice(self, result: PGresult) -> None:
        """Called inside the library for every notice; see the notices mixin."""

    def _on_notify(self, pgn: PGnotify) -> None:
        """Called for every notification; see the notify mixin."""
