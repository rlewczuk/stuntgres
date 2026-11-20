"""Connection methods for independent cancellation handles."""
from __future__ import annotations

from .. import errors as e
from ._pgcancel import PGcancel
from ._pgconn_base import PGconnBase


class CancelMixin(PGconnBase):
    """Create cancellation handles for a live connection."""

    __slots__ = ()

    def get_cancel(self) -> PGcancel:
        """Return an independently owned cancellation handle."""
        ptr = self._lib.PQgetCancel(self._ensure())
        if not ptr:
            raise e.OperationalError("get_cancel failed")
        return PGcancel(self._lib, ptr)
