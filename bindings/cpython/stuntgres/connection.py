"""The synchronous connection."""
from __future__ import annotations

import threading
from types import TracebackType
from typing import TYPE_CHECKING, Any, Iterator

from . import errors as e
from . import waiting
from ._conn_core import CANCEL_TIMEOUT, IsolationLevel, Notify, NotifyWindow
from ._conn_control import Buffer, _call, _check_idle
from ._conn_core import logger
from ._connection_base import BaseConnection
from ._gentypes import RV, PQGen
from ._queries import Params, Query
from .conninfo import conninfo_to_dict, connect_timeout, make_conninfo
from ._xid import Xid
from .rows import RowFactory
from .server_cursor import ServerCursor

if TYPE_CHECKING:
    from .cursor import Cursor
    from .pq import PGconn
    from .transaction import Transaction


class Connection(BaseConnection):
    """A connection to a database: PEP 249, blocking."""

    __module__ = "stuntgres"

    # What cursor(name) calls; assign another callable to change it.
    server_cursor_factory: Any = ServerCursor

    def __init__(self, pgconn: PGconn) -> None:
        super().__init__(pgconn)
        self.lock = threading.Lock()

    @classmethod
    def connect(
        cls,
        conninfo: str = "",
        *,
        autocommit: bool = False,
        row_factory: RowFactory | None = None,
        cursor_factory: type[Cursor] | None = None,
        **kwargs: Any,
    ) -> Connection:
        """Connect and return the connection; no SQL is sent."""
        options = conninfo_to_dict(conninfo, **kwargs)
        timeout = connect_timeout(options)
        dsn = make_conninfo(**options)
        gen = cls._connect_gen(dsn, autocommit=autocommit)
        try:
            conn: Connection = waiting.wait_conn(gen, timeout=timeout)
        except e.WaitTimeout:
            raise e.ConnectionTimeout("connection timeout expired") from None
        if row_factory is not None:
            conn.row_factory = row_factory
        if cursor_factory is not None:
            conn.cursor_factory = cursor_factory
        return conn

    def __enter__(self) -> Connection:
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> None:
        if self.closed:
            return
        try:
            if exc_type is None:
                self.commit()
            else:
                try:
                    self.rollback()
                except Exception as exc:
                    logger.warning("error ignored in rollback of %r: %s", self, exc)
        finally:
            self.close()

    def close(self) -> None:
        """Close the connection now; an open transaction is rolled back.

        Nothing is sent and no running statement is waited for. Closing twice
        is allowed.
        """
        if self._closed:
            return
        self._closed = True
        if not self.lock.acquire(blocking=False):
            # Another thread is inside an operation: end its statement first.
            self._cancel_handle.cancel()
            self.lock.acquire()
        try:
            self._finish()
        finally:
            self.lock.release()

    def wait(self, gen: PQGen[RV], interval: float | None = None) -> RV:
        """Drive a generator to its end, waiting on the connection's descriptor.

        On Ctrl-C the running statement is cancelled and its outcome collected,
        so the connection stays usable; then KeyboardInterrupt is raised again.
        """
        try:
            return waiting.wait(gen, self._wait_fileno(), interval=interval)
        except KeyboardInterrupt:
            try:
                waiting.wait(
                    self._cancel_gen(), self._wait_fileno(), timeout=CANCEL_TIMEOUT
                )
            except BaseException as exc:
                self._interrupt_failed(exc)
            raise
        finally:
            self._note_status()

    def cursor(
        self,
        name: str = "",
        *,
        row_factory: RowFactory | None = None,
        scrollable: bool | None = None,
        withhold: bool = False,
    ) -> Cursor:
        """Return a new cursor; `name` asks for a server-side cursor."""
        self._check_closed()
        if row_factory is None:
            row_factory = self.row_factory
        if name:
            factory = getattr(self, "server_cursor_factory", None)
            if factory is None:
                raise e.NotSupportedError("named cursors are not available")
            cursor: Cursor = factory(
                self,
                name,
                row_factory=row_factory,
                scrollable=scrollable,
                withhold=withhold,
            )
            return cursor
        factory = self.cursor_factory
        if factory is None:
            from .cursor import Cursor

            factory = Cursor
        cursor = factory(self, row_factory=row_factory)
        return cursor

    def execute(self, query: Query, params: Params | None = None) -> Cursor:
        """Run a statement on a new cursor and return that cursor."""
        return self.cursor().execute(query, params)

    def commit(self) -> None:
        """Commit the open transaction; does nothing when none is open."""
        with self.lock:
            self.wait(self._commit_gen())

    def rollback(self) -> None:
        """Roll the open transaction back; does nothing when none is open."""
        with self.lock:
            self.wait(self._rollback_gen())

    def _assign(self, name: str, value: Any) -> None:
        getattr(self, "set_" + name)(value)

    def set_autocommit(self, value: bool) -> None:
        """Set autocommit; ProgrammingError inside a transaction."""
        with self.lock:
            self._set_autocommit(value)

    def set_isolation_level(self, value: IsolationLevel | None) -> None:
        """Set isolation_level; ProgrammingError inside a transaction."""
        with self.lock:
            self._set_isolation_level(value)

    def set_read_only(self, value: bool | None) -> None:
        """Set read_only; ProgrammingError inside a transaction."""
        with self.lock:
            self._set_read_only(value)

    def set_deferrable(self, value: bool | None) -> None:
        """Set deferrable; ProgrammingError inside a transaction."""
        with self.lock:
            self._set_deferrable(value)

    def transaction(
        self, savepoint_name: str | None = None, force_rollback: bool = False
    ) -> Transaction:
        """Return a context manager for a transaction or a nested savepoint."""
        from .transaction import Transaction

        return Transaction(self, savepoint_name, force_rollback)

    def notifies(
        self, *, timeout: float | None = None, stop_after: int | None = None
    ) -> Iterator[Notify]:
        """Yield notifications as they arrive.

        Stops after `timeout` seconds (None: never) or after `stop_after`
        notifications (None: no limit). The connection is locked only while
        waiting, a tenth of a second at a time, so the loop body may use it
        and close() from another thread is not kept waiting.
        """
        window = NotifyWindow(timeout, stop_after)
        backlog = self._notify_backlog
        while True:
            while backlog and not window.full():
                window.count += 1
                yield backlog.popleft()
            if window.full() or window.expired:
                return
            interval = window.interval()
            self._check_closed()
            with self.lock:
                self.wait(self._notifies_gen(), interval=interval)

    def cancel_safe(self, *, timeout: float = 30.0) -> None:
        """Cancel the running statement; the same as cancel()."""
        self.cancel()

    def tpc_begin(self, xid: Xid | str) -> None:
        """Begin a two-phase transaction with the given identifier."""
        with self.lock:
            self.wait(self._tpc_begin_gen(xid))

    def tpc_prepare(self) -> None:
        """First phase: prepare the transaction begun with tpc_begin()."""
        with self.lock:
            self.wait(self._tpc_prepare_gen())

    def tpc_commit(self, xid: Xid | str | None = None) -> None:
        """Commit the two-phase transaction, or a recovered one given by xid."""
        with self.lock:
            self.wait(self._tpc_finish_gen("COMMIT", xid))

    def tpc_rollback(self, xid: Xid | str | None = None) -> None:
        """Roll back the two-phase transaction, or a recovered one given by xid."""
        with self.lock:
            self.wait(self._tpc_finish_gen("ROLLBACK", xid))

    def tpc_recover(self) -> list[Xid]:
        """Return the prepared transactions the server holds, in every database."""
        with self.lock:
            found: list[Xid] = self.wait(self._tpc_recover_gen())
        return found

    def reset_database(self) -> None:
        """Remove every persistent object and all data of the database.

        The cluster, its roles, its other databases and this connection stay.
        """
        with self.lock:
            _check_idle(self, "reset_database")
            _call(self, "reset")

    def dump(self) -> bytes:
        """Return the content of the database as bytes for restore()."""
        with self.lock:
            _check_idle(self, "dump")
            data: bytes = _call(self, "dump")
        return data

    def restore(self, data: Buffer) -> None:
        """Replace the content of the database with a dump."""
        with self.lock:
            _check_idle(self, "restore")
            _call(self, "restore", bytes(data))
