from __future__ import annotations

from ctypes import byref, c_size_t, c_void_p, create_string_buffer, string_at
from typing import TYPE_CHECKING

from .. import errors as e
from .._types import Buffer
from . import _ffi
from .misc import error_message

if TYPE_CHECKING:
    from ._pgconn import PGconn


def version() -> bytes:
    """Return the native extension library's static version string."""
    return _ffi.get().PQXversion()


def cluster_drop(host: bytes | None = None, port: bytes | None = None) -> None:
    """Drop the named cluster, failing while it has open connections."""
    lib = _ffi.get()
    buf = create_string_buffer(256)
    if not lib.PQXclusterDrop(host, port, buf, len(buf)):
        text = buf.value.decode("utf-8", "replace")
        raise e.OperationalError(f"cluster_drop failed: {text}")


def reset(pgconn: PGconn) -> None:
    """Remove persistent database contents without replacing the connection."""
    lib = pgconn._lib
    ptr = pgconn._ensure()
    if not lib.PQXreset(ptr):
        raise e.OperationalError(f"reset failed: {error_message(pgconn)}")


def dump(pgconn: PGconn) -> bytes:
    """Copy the native database dump into independently owned Python bytes."""
    lib = pgconn._lib
    ptr = pgconn._ensure()
    buf = c_void_p()
    size = c_size_t()
    if not lib.PQXdump(ptr, byref(buf), byref(size)):
        raise e.OperationalError(f"dump failed: {error_message(pgconn)}")
    try:
        return string_at(buf.value, size.value)
    finally:
        lib.PQfreemem(buf)


def restore(pgconn: PGconn, data: Buffer) -> None:
    """Replace database contents from a native dump buffer."""
    lib = pgconn._lib
    ptr = pgconn._ensure()
    raw = bytes(data)
    if not lib.PQXrestore(ptr, raw, len(raw)):
        raise e.OperationalError(f"restore failed: {error_message(pgconn)}")
