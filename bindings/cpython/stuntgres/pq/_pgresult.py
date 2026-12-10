from __future__ import annotations

import os
from ctypes import string_at
from typing import Any

from . import _rows
from ._enums import ExecStatus
from .misc import error_message


class PGresult:
    """An immutable native result with explicit owned or borrowed lifetime."""

    __slots__ = ("_lib", "_ptr", "_owned", "__weakref__")

    def __init__(self, lib: Any, ptr: int, owned: bool = True) -> None:
        """Retain the library and pointer, optionally taking native ownership."""
        self._lib = lib
        self._ptr: int | None = ptr
        self._owned = owned

    def __del__(self) -> None:
        """Release owned storage only in the process that loaded the library."""
        if (
            self._owned and self._ptr is not None
            and os.getpid() == self._lib.pid
        ):
            self.clear()

    def __repr__(self) -> str:
        """Return the result identity and named execution status."""
        status = self.status
        try:
            name = ExecStatus(status).name
        except ValueError:
            name = f"status {status}"
        return f"<stuntgres.pq.PGresult [{name}] at 0x{id(self):x}>"

    @property
    def pgresult_ptr(self) -> int | None:
        """Return the native address, or None after clearing."""
        return self._ptr

    def clear(self) -> None:
        """Invalidate this wrapper and release owned native storage once."""
        ptr, self._ptr = self._ptr, None
        if ptr is not None and self._owned:
            self._lib.PQclear(ptr)

    def detach(self) -> None:
        """Invalidate this wrapper without releasing native storage."""
        self._ptr = None

    @property
    def status(self) -> int:
        """Return execution status, including the native NULL-result default."""
        return self._lib.PQresultStatus(self._ptr)

    @property
    def error_message(self) -> bytes:
        """Return raw diagnostic bytes, or empty bytes after clearing."""
        if self._ptr is None:
            return b""
        return self._lib.PQresultErrorMessage(self._ptr) or b""

    def get_error_message(self, encoding: str = "utf-8") -> str:
        """Decode diagnostics with replacement and remove trailing newlines."""
        return error_message(self, encoding)

    def error_field(self, fieldcode: int) -> bytes | None:
        """Return a diagnostic field, or None when absent or cleared."""
        if self._ptr is None:
            return None
        return self._lib.PQresultErrorField(self._ptr, fieldcode)

    @property
    def ntuples(self) -> int:
        """Return the number of rows, or zero for a cleared result."""
        return self._lib.PQntuples(self._ptr)

    @property
    def nfields(self) -> int:
        """Return the number of columns, or zero for a cleared result."""
        return self._lib.PQnfields(self._ptr)

    @property
    def binary_tuples(self) -> int:
        """Return whether all columns use binary format."""
        return self._lib.PQbinaryTuples(self._ptr)

    @property
    def nparams(self) -> int:
        """Return the number of described statement parameters."""
        return self._lib.PQnparams(self._ptr)

    @property
    def command_status(self) -> bytes | None:
        """Return the command tag, or None after clearing."""
        if self._ptr is None:
            return None
        return self._lib.PQcmdStatus(self._ptr)

    @property
    def command_tuples(self) -> int | None:
        """Return the affected count, or None when the command has no count."""
        if self._ptr is None:
            return None
        text = self._lib.PQcmdTuples(self._ptr)
        return int(text) if text else None

    @property
    def oid_value(self) -> int:
        """Return the command's inserted OID, or the native zero default."""
        return self._lib.PQoidValue(self._ptr)

    def _column(self, column_number: int) -> bool:
        return self._ptr is not None and 0 <= column_number < self.nfields

    def fname(self, column_number: int) -> bytes | None:
        """Return a column name, or None for an invalid column."""
        if not self._column(column_number):
            return None
        return self._lib.PQfname(self._ptr, column_number)

    def ftable(self, column_number: int) -> int:
        """Return the source table OID, or zero when unavailable."""
        if not self._column(column_number):
            return 0
        return self._lib.PQftable(self._ptr, column_number)

    def ftablecol(self, column_number: int) -> int:
        """Return the source table column number, or zero when unavailable."""
        if not self._column(column_number):
            return 0
        return self._lib.PQftablecol(self._ptr, column_number)

    def fformat(self, column_number: int) -> int:
        """Return the column format, or zero for an invalid column."""
        if not self._column(column_number):
            return 0
        return self._lib.PQfformat(self._ptr, column_number)

    def ftype(self, column_number: int) -> int:
        """Return the type OID, or zero for an invalid column."""
        if not self._column(column_number):
            return 0
        return self._lib.PQftype(self._ptr, column_number)

    def fmod(self, column_number: int) -> int:
        """Return the type modifier, or zero for an invalid column."""
        if not self._column(column_number):
            return 0
        return self._lib.PQfmod(self._ptr, column_number)

    def fsize(self, column_number: int) -> int:
        """Return the type size, or zero for an invalid column."""
        if not self._column(column_number):
            return 0
        return self._lib.PQfsize(self._ptr, column_number)

    def param_type(self, param_number: int) -> int:
        """Return a described parameter's type OID, or zero if out of range."""
        if self._ptr is None or not 0 <= param_number < self.nparams:
            return 0
        return self._lib.PQparamtype(self._ptr, param_number)

    def get_value(self, row_number: int, column_number: int) -> bytes | None:
        """Copy one cell, preserving SQL NULL and empty or binary values."""
        if not self._column(column_number) or not 0 <= row_number < self.ntuples:
            return None
        lib, ptr = self._lib, self._ptr
        length = lib.PQgetlength(ptr, row_number, column_number)
        if length:
            return string_at(lib.PQgetvalue(ptr, row_number, column_number), length)
        if lib.PQgetisnull(ptr, row_number, column_number):
            return None
        return b""

    def get_rows(self, first: int, last: int) -> list[tuple[bytes | None, ...]]:
        """Copy a clamped half-open row range using the bulk-reader seam."""
        if self._ptr is None:
            return []
        first = max(first, 0)
        last = min(last, self.ntuples)
        return _rows.read_rows(self._lib, self._ptr, first, last, self.nfields)
