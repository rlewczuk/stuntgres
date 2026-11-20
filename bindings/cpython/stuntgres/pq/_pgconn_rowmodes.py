from __future__ import annotations

from stuntgres import errors

from ._pgconn_base import PGconnBase


class RowModesMixin(PGconnBase):
    """Select row-by-row or chunked results for a newly sent query."""

    __slots__ = ()

    def set_single_row_mode(self) -> None:
        """Enable single-row results immediately after sending a query."""
        if not self._lib.PQsetSingleRowMode(self._ensure()):
            raise errors.OperationalError("set_single_row_mode failed")

    def set_chunked_rows_mode(self, size: int) -> None:
        """Enable results in chunks of size immediately after sending a query."""
        if not self._lib.PQsetChunkedRowsMode(self._ensure(), size):
            raise errors.OperationalError("set_chunked_rows_mode failed")
