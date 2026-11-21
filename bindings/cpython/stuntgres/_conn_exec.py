"""The command path of a connection: implicit BEGIN, COMMIT, ROLLBACK."""
from __future__ import annotations

from typing import TYPE_CHECKING

from . import errors as e
from . import generators
from ._conn_core import ConnCore
from ._diagnostic import error_from_result
from ._gentypes import PQGen
from .pq import ExecStatus, TransactionStatus

if TYPE_CHECKING:
    from .pq import PGresult

_OK = (ExecStatus.COMMAND_OK, ExecStatus.TUPLES_OK)
_FAILED = (
    ExecStatus.FATAL_ERROR, ExecStatus.NONFATAL_ERROR, ExecStatus.BAD_RESPONSE,
)


class ExecMixin(ConnCore):
    """Sends the statements the connection itself issues."""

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
