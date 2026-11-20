"""A connection through the bare declarations, for the harness and early tests."""
from __future__ import annotations

from ctypes import string_at
from typing import Any

from stuntgres.pq import _ffi


class RawConn:
    """Blocking connection that raises RuntimeError on any failure."""

    def __init__(self, conninfo: str) -> None:
        self._lib: Any = _ffi.get()
        self._ptr: int | None = self._lib.PQconnectdb(conninfo.encode())
        if self._lib.PQstatus(self._ptr) != 0:
            raw = self._lib.PQerrorMessage(self._ptr) or b""
            text = raw.decode("utf-8", "replace")
            self.close()
            raise RuntimeError(f"cannot connect: {text.strip()}")

    def execute(self, sql: str) -> list[tuple[bytes | None, ...]]:
        """Run one command string; return the rows of its last result."""
        lib = self._lib
        res = lib.PQexec(self._ptr, sql.encode())
        try:
            if lib.PQresultStatus(res) not in (1, 2):
                text = lib.PQresultErrorMessage(res) or lib.PQerrorMessage(self._ptr)
                raise RuntimeError((text or b"").decode("utf-8", "replace").strip())
            rows = []
            for row in range(lib.PQntuples(res)):
                cells = []
                for col in range(lib.PQnfields(res)):
                    if lib.PQgetisnull(res, row, col):
                        cells.append(None)
                    else:
                        length = lib.PQgetlength(res, row, col)
                        cells.append(string_at(lib.PQgetvalue(res, row, col), length))
                rows.append(tuple(cells))
            return rows
        finally:
            lib.PQclear(res)

    def close(self) -> None:
        ptr, self._ptr = self._ptr, None
        if ptr is not None:
            self._lib.PQfinish(ptr)
