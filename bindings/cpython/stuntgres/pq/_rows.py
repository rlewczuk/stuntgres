from __future__ import annotations

from ctypes import string_at
from typing import Any


def read_rows(
    lib: Any, res: int, first: int, last: int, nfields: int
) -> list[tuple[bytes | None, ...]]:
    """Copy bounded rows from a live result with two native calls per cell.

    The caller guarantees a live result and nonnegative, bounded row indices.
    Values are copied with explicit lengths so binary NUL bytes are retained.
    """
    getvalue = lib.PQgetvalue
    getlength = lib.PQgetlength
    getisnull = lib.PQgetisnull
    columns = range(nfields)
    rows: list[tuple[bytes | None, ...]] = []
    for row in range(first, last):
        cells: list[bytes | None] = []
        for col in columns:
            length = getlength(res, row, col)
            if length:
                cells.append(string_at(getvalue(res, row, col), length))
            elif getisnull(res, row, col):
                cells.append(None)
            else:
                cells.append(b"")
        rows.append(tuple(cells))
    return rows
