"""Database connection lifecycle and operations (asyncio)."""
from __future__ import annotations

if True:  # ASYNC
    import asyncio

    _INTERRUPTED = (asyncio.CancelledError, KeyboardInterrupt)
else:
    import threading

    _INTERRUPTED = (KeyboardInterrupt,)

from types import TracebackType
from typing import TYPE_CHECKING, Any, AsyncIterator

from . import errors as e
from . import waiting_async
from ._conn_core import CANCEL_TIMEOUT, IsolationLevel, Notify, NotifyWindow
from ._conn_control import Buffer, _call_async, _check_idle
from ._conn_core import logger
from ._connection_base import BaseConnection
from ._gentypes import RV, PQGen
from ._queries import Params, Query
from .conninfo import conninfo_to_dict, connect_timeout, make_conninfo
from ._xid import Xid
from .rows import RowFactory
from .server_cursor_async import AsyncServerCursor

if TYPE_CHECKING:
    from .cursor_async import AsyncCursor
    from .pq import PGconn
    from .transaction_async import AsyncTransaction


class AsyncConnection(BaseConnection):
    """A PEP 249 connection to a database (asyncio)."""

    __module__ = "stuntgres"

    # What cursor(name) calls; assign another callable to change it.
    server_cursor_factory: Any = AsyncServerCursor

    def __init__(self, pgconn: PGconn) -> None:
        super().__init__(pgconn)
        self.lock = asyncio.Lock()

    @classmethod
    async def connect(
        cls,
        conninfo: str = "",
        *,
        autocommit: bool = False,
        row_factory: RowFactory | None = None,
        cursor_factory: type[AsyncCursor] | None = None,
        **kwargs: Any,
    ) -> AsyncConnection:
        """Connect and return the connection; no SQL is sent."""
        options = conninfo_to_dict(conninfo, **kwargs)
        timeout = connect_timeout(options)
        dsn = make_conninfo(**options)
        gen = cls._connect_gen(dsn, autocommit=autocommit)
        try:
            conn: AsyncConnection = await waiting_async.wait_conn_async(
                gen, timeout=timeout
            )
        except e.WaitTimeout:
            raise e.ConnectionTimeout("connection timeout expired") from None
        if row_factory is not None:
            conn.row_factory = row_factory
        if cursor_factory is not None:
            conn.cursor_factory = cursor_factory
        return conn

    async def __aenter__(self) -> AsyncConnection:
        return self

    async def __aexit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> None:
        if self.closed:
            return
        try:
            if exc_type is None:
                await self.commit()
            else:
                try:
                    await self.rollback()
                except Exception as exc:
                    logger.warning("error ignored in rollback of %r: %s", self, exc)
        finally:
            await self.close()

    async def close(self) -> None:
        """Close the connection now; an open transaction is rolled back.

        Nothing is sent and no running statement is waited for. Closing twice
        is allowed.
        """
        if self._closed:
            return
        self._closed = True
        if True:  # ASYNC
            if self.lock.locked():
                # Another task is inside an operation: end its statement first.
                self._cancel_handle.cancel()
            async with self.lock:
                self._finish()
        else:
            if not self.lock.acquire(blocking=False):
                # Another thread is inside an operation: end its statement first.
                self._cancel_handle.cancel()
                self.lock.acquire()
            try:
                self._finish()
            finally:
                self.lock.release()

    async def wait(self, gen: PQGen[RV], interval: float | None = None) -> RV:
        """Drive a generator to its end, waiting on the connection's descriptor.

        If the wait is interrupted, cancel the running statement and collect its
        outcome so the connection stays usable, then re-raise the interruption.
        """
        try:
            return await waiting_async.wait_async(
                gen, self._wait_fileno(), interval=interval
            )
        except _INTERRUPTED:
            try:
                await waiting_async.wait_async(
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
    ) -> AsyncCursor:
        """Return a new cursor; `name` asks for a server-side cursor."""
        self._check_closed()
        if row_factory is None:
            row_factory = self.row_factory
        if name:
            factory = getattr(self, "server_cursor_factory", None)
            if factory is None:
                raise e.NotSupportedError("named cursors are not available")
            cursor: AsyncCursor = factory(
                self,
                name,
                row_factory=row_factory,
                scrollable=scrollable,
                withhold=withhold,
            )
            return cursor
        factory = self.cursor_factory
        if factory is None:
            from .cursor_async import AsyncCursor

            factory = AsyncCursor
        cursor = factory(self, row_factory=row_factory)
        return cursor

    async def execute(self, query: Query, params: Params | None = None) -> AsyncCursor:
        """Run a statement on a new cursor and return that cursor."""
        return await self.cursor().execute(query, params)

    async def commit(self) -> None:
        """Commit the open transaction; does nothing when none is open."""
        async with self.lock:
            await self.wait(self._commit_gen())

    async def rollback(self) -> None:
        """Roll the open transaction back; does nothing when none is open."""
        async with self.lock:
            await self.wait(self._rollback_gen())

    def _assign(self, name: str, value: Any) -> None:
        if True:  # ASYNC
            raise AttributeError(
                f"'{name}' cannot be assigned on an async connection:"
                f" use 'await connection.set_{name}(value)'"
            )
        else:
            getattr(self, "set_" + name)(value)

    async def set_autocommit(self, value: bool) -> None:
        """Set autocommit; ProgrammingError inside a transaction."""
        async with self.lock:
            self._set_autocommit(value)

    async def set_isolation_level(self, value: IsolationLevel | None) -> None:
        """Set isolation_level; ProgrammingError inside a transaction."""
        async with self.lock:
            self._set_isolation_level(value)

    async def set_read_only(self, value: bool | None) -> None:
        """Set read_only; ProgrammingError inside a transaction."""
        async with self.lock:
            self._set_read_only(value)

    async def set_deferrable(self, value: bool | None) -> None:
        """Set deferrable; ProgrammingError inside a transaction."""
        async with self.lock:
            self._set_deferrable(value)

    def transaction(
        self, savepoint_name: str | None = None, force_rollback: bool = False
    ) -> AsyncTransaction:
        """Return the async context manager for a transaction or nested savepoint."""
        from .transaction_async import AsyncTransaction

        return AsyncTransaction(self, savepoint_name, force_rollback)

    async def notifies(
        self, *, timeout: float | None = None, stop_after: int | None = None
    ) -> AsyncIterator[Notify]:
        """Yield notifications as they arrive.

        Stops after `timeout` seconds (None: never) or after `stop_after`
        notifications (None: no limit). The connection is locked only while
        waiting, a tenth of a second at a time, so the loop body may use it
        and a concurrent close() is not kept waiting.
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
            async with self.lock:
                await self.wait(self._notifies_gen(), interval=interval)

    async def cancel_safe(self, *, timeout: float = 30.0) -> None:
        """Cancel the running statement; the same as cancel()."""
        self.cancel()

    async def tpc_begin(self, xid: Xid | str) -> None:
        """Begin a two-phase transaction with the given identifier."""
        async with self.lock:
            await self.wait(self._tpc_begin_gen(xid))

    async def tpc_prepare(self) -> None:
        """First phase: prepare the transaction begun with tpc_begin()."""
        async with self.lock:
            await self.wait(self._tpc_prepare_gen())

    async def tpc_commit(self, xid: Xid | str | None = None) -> None:
        """Commit the two-phase transaction, or a recovered one given by xid."""
        async with self.lock:
            await self.wait(self._tpc_finish_gen("COMMIT", xid))

    async def tpc_rollback(self, xid: Xid | str | None = None) -> None:
        """Roll back the two-phase transaction, or a recovered one given by xid."""
        async with self.lock:
            await self.wait(self._tpc_finish_gen("ROLLBACK", xid))

    async def tpc_recover(self) -> list[Xid]:
        """Return the prepared transactions the server holds, in every database."""
        async with self.lock:
            found: list[Xid] = await self.wait(self._tpc_recover_gen())
        return found

    async def reset_database(self) -> None:
        """Remove every persistent object and all data of the database.

        The cluster, its roles, its other databases and this connection stay.
        """
        async with self.lock:
            _check_idle(self, "reset_database")
            await _call_async(self, "reset")

    async def dump(self) -> bytes:
        """Return the content of the database as bytes for restore()."""
        async with self.lock:
            _check_idle(self, "dump")
            data: bytes = await _call_async(self, "dump")
        return data

    async def restore(self, data: Buffer) -> None:
        """Replace the content of the database with a dump."""
        async with self.lock:
            _check_idle(self, "restore")
            await _call_async(self, "restore", bytes(data))
