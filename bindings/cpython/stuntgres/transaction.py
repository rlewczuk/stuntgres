"""Transaction blocks: Connection.transaction()."""
from __future__ import annotations

from types import TracebackType
from typing import TYPE_CHECKING, Any

from . import errors as e
from ._conn_core import logger
from ._gentypes import PQGen
from .pq import TransactionStatus

if TYPE_CHECKING:
    from .connection import Connection


class Rollback(Exception):
    """Raise inside a transaction() block to roll it back and leave it quietly.

    Without argument the innermost block is left; with a Transaction object,
    that block and every block inside it.
    """

    __module__ = "stuntgres"

    def __init__(self, transaction: BaseTransaction | None = None) -> None:
        super().__init__(transaction)
        self.transaction = transaction


def quote_identifier(name: str) -> str:
    """Return a name as a quoted SQL identifier."""
    if "\x00" in name:
        raise e.ProgrammingError("an identifier cannot contain NUL characters")
    return '"' + name.replace('"', '""') + '"'


class BaseTransaction:
    """State and statements of a transaction block; no waiting, no lock."""

    def __init__(
        self,
        connection: Any,
        savepoint_name: str | None = None,
        force_rollback: bool = False,
    ) -> None:
        self._conn = connection
        self._savepoint_name = savepoint_name
        self.force_rollback = force_rollback
        self._outer = False
        self._level = 0

    @property
    def connection(self) -> Any:
        """The connection the block belongs to."""
        return self._conn

    @property
    def savepoint_name(self) -> str | None:
        """The savepoint of the block; None for an outermost block without one."""
        return self._savepoint_name

    def __repr__(self) -> str:
        cls = type(self)
        state = "active" if self._level else "inactive"
        return (
            f"<{cls.__module__}.{cls.__qualname__} ({state},"
            f" savepoint {self._savepoint_name!r}) at 0x{id(self):x}>"
        )

    def _savepoint(self) -> bytes:
        assert self._savepoint_name is not None
        return quote_identifier(self._savepoint_name).encode(self._conn._codec)

    def _enter_gen(self) -> PQGen[None]:
        conn = self._conn
        if self._level:
            raise e.ProgrammingError("a transaction block cannot be entered twice")
        conn._check_open()
        if conn._tpc is not None:
            raise e.ProgrammingError(
                "transaction() cannot be used during a two-phase transaction"
            )
        if conn.pgconn.transaction_status == TransactionStatus.IDLE:
            self._outer = True
            command = conn._begin_statement()
            if self._savepoint_name:
                command += b"; SAVEPOINT " + self._savepoint()
        else:
            self._outer = False
            if not self._savepoint_name:
                self._savepoint_name = f"_sg_tx_{conn._num_transactions + 1}"
            command = b"SAVEPOINT " + self._savepoint()
        yield from conn._exec_command(command)
        conn._num_transactions += 1
        self._level = conn._num_transactions

    def _exit_gen(
        self, exc_type: type[BaseException] | None, exc_val: BaseException | None
    ) -> PQGen[bool]:
        """Leave the block; return True when the exception ends here."""
        conn = self._conn
        if not self._level or conn._num_transactions != self._level:
            raise e.ProgrammingError(
                "transaction blocks must be left in the reverse order of entering"
            )
        conn._num_transactions -= 1
        self._level = 0
        if exc_type is None and not self.force_rollback:
            if self._outer:
                yield from conn._exec_command(b"COMMIT")
            else:
                yield from conn._exec_command(b"RELEASE " + self._savepoint())
            return False
        if conn._wait_fileno() < 0:
            return False
        try:
            if self._outer:
                yield from conn._exec_command(b"ROLLBACK")
            else:
                name = self._savepoint()
                yield from conn._exec_command(
                    b"ROLLBACK TO " + name + b"; RELEASE " + name
                )
        except Exception as exc:
            if exc_val is None:
                raise
            logger.warning("error ignored while rolling back %r: %s", self, exc)
            return False
        if isinstance(exc_val, Rollback):
            return exc_val.transaction is None or exc_val.transaction is self
        return False


class Transaction(BaseTransaction):
    """The context manager Connection.transaction() returns."""

    __module__ = "stuntgres"

    _conn: Connection

    def __enter__(self) -> Transaction:
        with self._conn.lock:
            self._conn.wait(self._enter_gen())
        return self

    def __exit__(
        self,
        exc_type: type[BaseException] | None,
        exc_val: BaseException | None,
        exc_tb: TracebackType | None,
    ) -> bool:
        with self._conn.lock:
            return self._conn.wait(self._exit_gen(exc_type, exc_val))
