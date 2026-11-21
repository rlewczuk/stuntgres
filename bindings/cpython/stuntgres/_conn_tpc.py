"""Two-phase commit: the PEP 249 TPC extension of a connection."""
from __future__ import annotations

from typing import Any

from . import errors as e
from ._gentypes import PQGen
from ._transformer import Transformer
from ._xid import Xid, need_xid
from .pq import TransactionStatus

EXPORTS: tuple[str, ...] = ("Xid",)

_RECOVER = b"SELECT gid, prepared, owner, database FROM pg_catalog.pg_prepared_xacts"


def _literal(conn: Any, xid: Xid) -> bytes:
    """The identifier as an SQL string literal."""
    from .pq import Escaping

    return Escaping(conn.pgconn).escape_literal(str(xid).encode(conn._codec))


def _need_idle(conn: Any, method: str) -> None:
    status = conn.pgconn.transaction_status
    if status != TransactionStatus.IDLE:
        name = TransactionStatus(status).name
        raise e.ProgrammingError(
            f"{method} cannot be used inside a transaction"
            f" (transaction status {name})"
        )


class TpcBaseMixin:
    """Members of BaseConnection: the generators of two-phase commit."""

    def xid(self: Any, format_id: int, gtrid: str, bqual: str) -> Xid:
        """Return a transaction identifier for tpc_begin()."""
        return Xid.from_parts(format_id, gtrid, bqual)

    def _tpc_begin_gen(self: Any, xid: Xid | str) -> PQGen[None]:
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

    def _tpc_prepare_gen(self: Any) -> PQGen[None]:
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

    def _tpc_finish_gen(self: Any, action: str, xid: Xid | str | None) -> PQGen[None]:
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

    def _tpc_recover_gen(self: Any) -> PQGen["list[Xid]"]:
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


class TpcMixin:
    """Members of Connection: the tpc_ methods (blocking)."""

    def tpc_begin(self: Any, xid: Xid | str) -> None:
        """Begin a two-phase transaction with the given identifier."""
        with self.lock:
            self.wait(self._tpc_begin_gen(xid))

    def tpc_prepare(self: Any) -> None:
        """First phase: prepare the transaction begun with tpc_begin()."""
        with self.lock:
            self.wait(self._tpc_prepare_gen())

    def tpc_commit(self: Any, xid: Xid | str | None = None) -> None:
        """Commit the two-phase transaction, or a recovered one given by xid."""
        with self.lock:
            self.wait(self._tpc_finish_gen("COMMIT", xid))

    def tpc_rollback(self: Any, xid: Xid | str | None = None) -> None:
        """Roll back the two-phase transaction, or a recovered one given by xid."""
        with self.lock:
            self.wait(self._tpc_finish_gen("ROLLBACK", xid))

    def tpc_recover(self: Any) -> list[Xid]:
        """Return the prepared transactions the server holds, in every database."""
        with self.lock:
            found: list[Xid] = self.wait(self._tpc_recover_gen())
        return found


class AsyncTpcMixin:
    """Members of AsyncConnection: the tpc_ methods (coroutines)."""

    async def tpc_begin(self: Any, xid: Xid | str) -> None:
        """Begin a two-phase transaction with the given identifier."""
        async with self.lock:
            await self.wait(self._tpc_begin_gen(xid))

    async def tpc_prepare(self: Any) -> None:
        """First phase: prepare the transaction begun with tpc_begin()."""
        async with self.lock:
            await self.wait(self._tpc_prepare_gen())

    async def tpc_commit(self: Any, xid: Xid | str | None = None) -> None:
        """Commit the two-phase transaction, or a recovered one given by xid."""
        async with self.lock:
            await self.wait(self._tpc_finish_gen("COMMIT", xid))

    async def tpc_rollback(self: Any, xid: Xid | str | None = None) -> None:
        """Roll back the two-phase transaction, or a recovered one given by xid."""
        async with self.lock:
            await self.wait(self._tpc_finish_gen("ROLLBACK", xid))

    async def tpc_recover(self: Any) -> list[Xid]:
        """Return the prepared transactions the server holds, in every database."""
        async with self.lock:
            found: list[Xid] = await self.wait(self._tpc_recover_gen())
        return found
