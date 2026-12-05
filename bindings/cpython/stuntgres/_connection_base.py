"""The base class of Connection and AsyncConnection."""
from __future__ import annotations

from typing import TYPE_CHECKING, Callable

from . import errors as e
from . import generators
from ._conn_core import ConnCore, Notify, logger
from ._diagnostic import Diagnostic, ErrorInfo
from ._gentypes import PQGen
from ._transformer import Transformer
from ._xid import Xid, need_xid
from .pq import TransactionStatus

if TYPE_CHECKING:
    from .pq import PGnotify, PGresult

__all__ = ["BaseConnection"]

_RECOVER = b"SELECT gid, prepared, owner, database FROM pg_catalog.pg_prepared_xacts"


def _literal(conn: ConnCore, xid: Xid) -> bytes:
    """The identifier as an SQL string literal."""
    from .pq import Escaping

    return Escaping(conn.pgconn).escape_literal(str(xid).encode(conn._codec))


def _need_idle(conn: ConnCore, method: str) -> None:
    status = conn.pgconn.transaction_status
    if status != TransactionStatus.IDLE:
        name = TransactionStatus(status).name
        raise e.ProgrammingError(
            f"{method} cannot be used inside a transaction"
            f" (transaction status {name})"
        )


NotifyHandler = Callable[[Notify], None]
NoticeHandler = Callable[[Diagnostic], None]


class BaseConnection(ConnCore):
    """All state and every generator of a connection; no waiting, no lock."""

    def xid(self, format_id: int, gtrid: str, bqual: str) -> Xid:
        """Return a transaction identifier for tpc_begin()."""
        return Xid.from_parts(format_id, gtrid, bqual)

    def _tpc_begin_gen(self, xid: Xid | str) -> PQGen[None]:
        self._check_open()
        xid = need_xid(xid)
        if self._tpc is not None:
            raise e.ProgrammingError(
                "tpc_begin() cannot be used during a two-phase transaction"
            )
        if self._autocommit:
            raise e.ProgrammingError("tpc_begin() cannot be used in autocommit mode")
        _need_idle(self, "tpc_begin()")
        result = yield from self._exec_command(self._begin_statement())
        result.clear()
        self._tpc = (xid, False)

    def _tpc_prepare_gen(self) -> PQGen[None]:
        self._check_open()
        if self._tpc is None:
            raise e.ProgrammingError("tpc_prepare() must follow tpc_begin()")
        xid, prepared = self._tpc
        if prepared:
            raise e.ProgrammingError(
                "tpc_prepare() cannot be used twice in a two-phase transaction"
            )
        command = b"PREPARE TRANSACTION " + _literal(self, xid)
        result = yield from self._exec_command(command)
        tag = result.command_status
        result.clear()
        if tag != b"PREPARE TRANSACTION":
            self._tpc = None
            raise e.OperationalError(
                "the transaction was rolled back instead of prepared:"
                " it had failed or was not open"
            )
        self._tpc = (xid, True)

    def _tpc_finish_gen(self, action: str, xid: Xid | str | None) -> PQGen[None]:
        """tpc_commit() and tpc_rollback(); `action` is COMMIT or ROLLBACK."""
        self._check_open()
        method = f"tpc_{action.lower()}()"
        word = action.encode("ascii")
        if xid is None:
            if self._tpc is None:
                raise e.ProgrammingError(
                    f"{method} without an xid must follow tpc_begin()"
                )
            current, prepared = self._tpc
            try:
                if prepared:
                    command = word + b" PREPARED " + _literal(self, current)
                    result = yield from self._exec_command(command)
                    result.clear()
                elif self.pgconn.transaction_status != TransactionStatus.IDLE:
                    result = yield from self._exec_command(word)
                    result.clear()
            finally:
                self._tpc = None
            return
        if self._tpc is not None:
            raise e.ProgrammingError(
                f"{method} with an xid cannot be used during a two-phase transaction"
            )
        xid = need_xid(xid)
        _need_idle(self, f"{method} with an xid")
        command = word + b" PREPARED " + _literal(self, xid)
        result = yield from self._exec_command(command)
        result.clear()

    def _tpc_recover_gen(self) -> PQGen["list[Xid]"]:
        self._check_open()
        result = yield from self._exec_command(_RECOVER)
        tx = Transformer(self)
        tx.set_pgresult(result)
        try:
            rows = tx.load_rows(0, result.ntuples)
        finally:
            tx.set_pgresult(None)
            result.clear()
        found = []
        for gid, prepared, owner, database in rows:
            xid = Xid.from_string(gid)
            found.append(
                Xid(xid.format_id, xid.gtrid, xid.bqual, prepared, owner, database)
            )
        return found

    def cancel(self) -> None:
        """Ask the server to cancel the running statement.

        May be called from any thread while another one uses the connection.
        Does nothing when the connection is closed or nothing is running.
        """
        if self._closed:
            return
        self._cancel_handle.cancel()

    def _cancel_gen(self) -> PQGen[None]:
        """Cancel the statement in flight and collect what it still returns."""
        results = yield from generators.cancel(self.pgconn)
        for result in results:
            result.clear()

    def _interrupt_failed(self, exc: BaseException) -> None:
        """The statement could not be ended: give the connection up."""
        logger.warning(
            "cannot end the interrupted statement (%s: %s): closing the connection",
            type(exc).__name__, exc,
        )
        self._broken = True
        self.pgconn.finish()

    def add_notify_handler(self, callback: NotifyHandler) -> None:
        """Register a callable that gets every Notify as it is received.

        While a handler is registered notifies() yields nothing. An exception
        the handler raises is logged, not raised.
        """
        with self._handlers_lock:
            self._notify_handlers = self._notify_handlers + (callback,)

    def remove_notify_handler(self, callback: NotifyHandler) -> None:
        """Unregister a notify handler; ValueError when it is not registered."""
        with self._handlers_lock:
            handlers = list(self._notify_handlers)
            handlers.remove(callback)
            self._notify_handlers = tuple(handlers)

    def _on_notify(self, pgn: PGnotify) -> None:
        codec = self._codec
        notify = Notify(
            pgn.relname.decode(codec, "replace"),
            pgn.extra.decode(codec, "replace"),
            pgn.be_pid,
        )
        handlers = self._notify_handlers
        if not handlers:
            self._notify_backlog.append(notify)
            return
        for callback in handlers:
            try:
                callback(notify)
            except Exception as exc:
                logger.error(
                    "notify handler %r failed: %s", callback, exc, exc_info=exc
                )

    def _notifies_gen(self) -> PQGen[None]:
        """Wait once for input and route the notifications that arrived."""
        self._check_open()
        yield from generators.notifies(self.pgconn)

    def add_notice_handler(self, callback: NoticeHandler) -> None:
        """Register a callable that gets the Diagnostic of every notice.

        It runs while the library delivers the notice: it must not use this
        connection. An exception it raises is logged, not raised.
        """
        with self._handlers_lock:
            self._notice_handlers = self._notice_handlers + (callback,)

    def remove_notice_handler(self, callback: NoticeHandler) -> None:
        """Unregister a notice handler; ValueError when it is not registered."""
        with self._handlers_lock:
            handlers = list(self._notice_handlers)
            handlers.remove(callback)
            self._notice_handlers = tuple(handlers)

    def _on_notice(self, result: PGresult) -> None:
        handlers = self._notice_handlers
        if not handlers:
            return
        diag = Diagnostic(ErrorInfo.from_result(result, self._codec))
        for callback in handlers:
            try:
                callback(diag)
            except Exception as exc:
                logger.error(
                    "notice handler %r failed: %s", callback, exc, exc_info=exc
                )
