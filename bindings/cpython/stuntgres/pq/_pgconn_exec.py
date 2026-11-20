from __future__ import annotations

from typing import Sequence

from .. import errors as e
from ._enums import Format
from ._params import Buffer, query_params

from ._pgconn_base import PGconnBase
from ._pgresult import PGresult
from .misc import error_message, need_bytes


def make_result(conn: PGconnBase, method: str, ptr: int | None) -> PGresult:
    """Wrap an owned result pointer or report a failed native call."""
    if not ptr:
        raise e.OperationalError(f"{method} failed: {error_message(conn)}")
    return PGresult(conn._lib, ptr)


def check_sent(conn: PGconnBase, method: str, rv: int) -> None:
    """Report a native send failure without waiting for a result."""
    if not rv:
        raise e.OperationalError(f"{method} failed: {error_message(conn)}")


class ExecMixin(PGconnBase):
    """Simple and parameterized execution with explicit asynchronous progress."""

    __slots__ = ()

    def exec_(self, command: bytes) -> PGresult:
        """Execute a simple query, returning its last result."""
        return make_result(
            self, "exec_", self._lib.PQexec(self._ensure(), need_bytes(command))
        )

    def send_query(self, command: bytes) -> None:
        """Send a simple query without waiting for its results."""
        check_sent(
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
        return make_result(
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
        check_sent(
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
