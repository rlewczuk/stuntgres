from __future__ import annotations

from ctypes import byref, c_int, c_size_t, create_string_buffer, string_at
from typing import TYPE_CHECKING, Union

from .. import errors as e
from . import _ffi
from .misc import error_message

if TYPE_CHECKING:
    from ._pgconn import PGconn

Buffer = Union[bytes, bytearray, memoryview]


class Escaping:
    """Escape SQL values and identifiers using an optional connection."""

    def __init__(self, conn: PGconn | None = None) -> None:
        """Store a connection without loading a native library."""
        self.conn = conn

    def escape_literal(self, data: Buffer) -> bytes:
        """Return a quoted SQL literal escaped for the connection."""
        return self._escape_conn("PQescapeLiteral", "escape_literal", data)

    def escape_identifier(self, data: Buffer) -> bytes:
        """Return a quoted SQL identifier escaped for the connection."""
        return self._escape_conn("PQescapeIdentifier", "escape_identifier", data)

    def _escape_conn(self, func: str, method: str, data: Buffer) -> bytes:
        raw = bytes(data)
        if self.conn is None:
            raise e.OperationalError(f"{method} failed: no connection provided")
        ptr = self.conn._ensure()
        lib = self.conn._lib
        out = getattr(lib, func)(ptr, raw, len(raw))
        if not out:
            raise e.OperationalError(f"{method} failed: {error_message(self.conn)}")
        try:
            return string_at(out)
        finally:
            lib.PQfreemem(out)

    def escape_string(self, data: Buffer) -> bytes:
        """Escape string contents without adding surrounding quotes."""
        raw = bytes(data)
        out = create_string_buffer(len(raw) * 2 + 1)
        if self.conn is not None:
            ptr = self.conn._ensure()
            lib = self.conn._lib
            error = c_int()
            n = lib.PQescapeStringConn(ptr, out, raw, len(raw), byref(error))
            if error.value:
                raise e.OperationalError(
                    f"escape_string failed: {error_message(self.conn)}"
                )
        else:
            n = _ffi.get().PQescapeString(out, raw, len(raw))
        return out.raw[:n]

    def escape_bytea(self, data: Buffer) -> bytes:
        """Escape binary data, excluding the native output's terminator."""
        raw = bytes(data)
        size = c_size_t()
        if self.conn is not None:
            ptr = self.conn._ensure()
            lib = self.conn._lib
            out = lib.PQescapeByteaConn(ptr, raw, len(raw), byref(size))
        else:
            lib = _ffi.get()
            out = lib.PQescapeBytea(raw, len(raw), byref(size))
        if not out:
            raise MemoryError("escape_bytea failed")
        try:
            return string_at(out, size.value - 1)
        finally:
            lib.PQfreemem(out)

    def unescape_bytea(self, data: Buffer) -> bytes:
        """Decode escaped binary data without requiring a live connection."""
        raw = bytes(data)
        lib = self.conn._lib if self.conn is not None else _ffi.get()
        size = c_size_t()
        out = lib.PQunescapeBytea(raw, byref(size))
        if not out:
            raise MemoryError("unescape_bytea failed")
        try:
            return string_at(out, size.value)
        finally:
            lib.PQfreemem(out)
