from __future__ import annotations

from ctypes import byref, c_void_p, string_at

from .. import errors as e
from ._params import Buffer
from ._pgconn_base import PGconnBase
from .misc import error_message


class CopyMixin(PGconnBase):
    """Transfer COPY data while retaining no native output storage."""

    __slots__ = ()

    def put_copy_data(self, buffer: Buffer) -> int:
        """Queue a COPY input buffer, returning the native readiness status."""
        raw = buffer if isinstance(buffer, bytes) else bytes(buffer)
        rv = self._lib.PQputCopyData(self._ensure(), raw, len(raw))
        if rv < 0:
            raise e.OperationalError(f"put_copy_data failed: {error_message(self)}")
        return rv

    def put_copy_end(self, error: bytes | None = None) -> int:
        """Finish COPY input, optionally aborting it with the supplied error."""
        rv = self._lib.PQputCopyEnd(self._ensure(), error)
        if rv < 0:
            raise e.OperationalError(f"put_copy_end failed: {error_message(self)}")
        return rv

    def get_copy_data(self, async_: int) -> tuple[int, memoryview]:
        """Return a row or COPY status with a view owning Python-managed bytes."""
        buf = c_void_p()
        n = self._lib.PQgetCopyData(self._ensure(), byref(buf), async_)
        if n == -2:
            raise e.OperationalError(f"get_copy_data failed: {error_message(self)}")
        if not buf.value:
            return n, memoryview(b"")
        try:
            return n, memoryview(string_at(buf.value, n))
        finally:
            self._lib.PQfreemem(buf)
