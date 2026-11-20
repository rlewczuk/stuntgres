from __future__ import annotations

from typing import Sequence

from ._enums import Format
from ._params import Buffer, prepare_params, prepared_params

from ._pgconn_base import PGconnBase
from ._pgconn_exec import check_sent, make_result
from ._pgresult import PGresult
from .misc import need_bytes


class PreparedMixin(PGconnBase):
    """Prepare, execute, describe and close statements and portals."""

    __slots__ = ()

    def prepare(
        self, name: bytes, command: bytes,
        param_types: Sequence[int] | None = None,
    ) -> PGresult:
        """Prepare a named or unnamed statement with optional parameter OIDs."""
        args = prepare_params(name, command, param_types)
        return make_result(
            self, "prepare", self._lib.PQprepare(self._ensure(), *args)
        )

    def send_prepare(
        self, name: bytes, command: bytes,
        param_types: Sequence[int] | None = None,
    ) -> None:
        """Send a prepare request without waiting for its result."""
        args = prepare_params(name, command, param_types)
        check_sent(
            self, "send_prepare", self._lib.PQsendPrepare(self._ensure(), *args)
        )

    def exec_prepared(
        self, name: bytes, param_values: Sequence[Buffer | None] | None,
        param_formats: Sequence[int] | None = None,
        result_format: int = Format.TEXT,
    ) -> PGresult:
        """Execute a prepared statement with text or binary parameters."""
        args = prepared_params(name, param_values, param_formats, result_format)
        return make_result(
            self, "exec_prepared", self._lib.PQexecPrepared(self._ensure(), *args)
        )

    def send_query_prepared(
        self, name: bytes, param_values: Sequence[Buffer | None] | None,
        param_formats: Sequence[int] | None = None,
        result_format: int = Format.TEXT,
    ) -> None:
        """Send a prepared execution without waiting for its result."""
        args = prepared_params(name, param_values, param_formats, result_format)
        check_sent(
            self, "send_query_prepared",
            self._lib.PQsendQueryPrepared(self._ensure(), *args),
        )

    def describe_prepared(self, name: bytes) -> PGresult:
        """Describe a prepared statement's parameters and result columns."""
        return make_result(
            self, "describe_prepared",
            self._lib.PQdescribePrepared(self._ensure(), need_bytes(name)),
        )

    def send_describe_prepared(self, name: bytes) -> None:
        """Send a prepared statement description request."""
        check_sent(
            self, "send_describe_prepared",
            self._lib.PQsendDescribePrepared(self._ensure(), need_bytes(name)),
        )

    def describe_portal(self, name: bytes) -> PGresult:
        """Describe a portal's result columns without consuming its rows."""
        return make_result(
            self, "describe_portal",
            self._lib.PQdescribePortal(self._ensure(), need_bytes(name)),
        )

    def send_describe_portal(self, name: bytes) -> None:
        """Send a portal description request."""
        check_sent(
            self, "send_describe_portal",
            self._lib.PQsendDescribePortal(self._ensure(), need_bytes(name)),
        )

    def close_prepared(self, name: bytes) -> PGresult:
        """Close a prepared statement using the optional native function."""
        return make_result(
            self, "close_prepared",
            self._lib.PQclosePrepared(self._ensure(), need_bytes(name)),
        )

    def send_close_prepared(self, name: bytes) -> None:
        """Send a prepared statement close request."""
        check_sent(
            self, "send_close_prepared",
            self._lib.PQsendClosePrepared(self._ensure(), need_bytes(name)),
        )

    def close_portal(self, name: bytes) -> PGresult:
        """Close a portal using the optional native function."""
        return make_result(
            self, "close_portal",
            self._lib.PQclosePortal(self._ensure(), need_bytes(name)),
        )

    def send_close_portal(self, name: bytes) -> None:
        """Send a portal close request."""
        check_sent(
            self, "send_close_portal",
            self._lib.PQsendClosePortal(self._ensure(), need_bytes(name)),
        )
