"""Rows of the COPY text format: formatting and parsing."""
from __future__ import annotations

import re
from typing import Sequence

_ESCAPES = {
    b"\\": b"\\\\",
    b"\b": b"\\b",
    b"\f": b"\\f",
    b"\n": b"\\n",
    b"\r": b"\\r",
    b"\t": b"\\t",
    b"\v": b"\\v",
}
_UNESCAPES = {
    b"b": b"\b",
    b"f": b"\f",
    b"n": b"\n",
    b"r": b"\r",
    b"t": b"\t",
    b"v": b"\v",
}
_SPECIAL = re.compile(rb"[\\\x08\x09\x0a\x0b\x0c\x0d]")
_BACKSLASHED = re.compile(rb"\\(.)", re.DOTALL)
_NULL = b"\\N"


def _escape(match: "re.Match[bytes]") -> bytes:
    return _ESCAPES[match.group(0)]


def _unescape(match: "re.Match[bytes]") -> bytes:
    char = match.group(1)
    return _UNESCAPES.get(char, char)


def format_row(values: Sequence["bytes | None"]) -> bytes:
    """Return one line of COPY text: the dumped values of a row, None as NULL."""
    fields = [
        _NULL if value is None else _SPECIAL.sub(_escape, value) for value in values
    ]
    return b"\t".join(fields) + b"\n"


def parse_row(data: bytes) -> "list[bytes | None]":
    """Split one line of COPY text into its values; NULL becomes None."""
    if data.endswith(b"\n"):
        data = data[:-1]
    fields: "list[bytes | None]" = []
    for field in data.split(b"\t"):
        if field == _NULL:
            fields.append(None)
        elif b"\\" in field:
            fields.append(_BACKSLASHED.sub(_unescape, field))
        else:
            fields.append(field)
    return fields
