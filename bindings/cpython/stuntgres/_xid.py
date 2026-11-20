"""Xid: the identifier of a two-phase transaction."""
from __future__ import annotations

import base64
import binascii
import datetime
import re
from typing import Any

from . import errors as e

MAX_FORMAT_ID = 0x7FFFFFFF
MAX_PART_BYTES = 64

_ENCODED = re.compile(r"^(\d{1,10})_([A-Za-z0-9+/]*={0,2})_([A-Za-z0-9+/]*={0,2})$")


def _b64(text: str) -> str:
    return base64.b64encode(text.encode("utf-8")).decode("ascii")


def _unb64(text: str) -> str:
    return base64.b64decode(text, validate=True).decode("utf-8")


class Xid:
    """A two-phase transaction identifier (PEP 249 TPC extension).

    A sequence of three items: format_id, gtrid, bqual. str(xid) is the
    identifier PostgreSQL knows the transaction by. An identifier that was
    not made by xid() has format_id None, bqual None and the whole text as
    gtrid. tpc_recover() also fills prepared, owner and database.
    """

    __module__ = "stuntgres"
    __slots__ = ("format_id", "gtrid", "bqual", "prepared", "owner", "database")

    def __init__(
        self,
        format_id: int | None,
        gtrid: str,
        bqual: str | None,
        prepared: datetime.datetime | None = None,
        owner: str | None = None,
        database: str | None = None,
    ) -> None:
        self.format_id = format_id
        self.gtrid = gtrid
        self.bqual = bqual
        self.prepared = prepared
        self.owner = owner
        self.database = database

    @classmethod
    def from_parts(cls, format_id: int, gtrid: str, bqual: str) -> Xid:
        """Make an identifier from the three parts of the XA specification."""
        if isinstance(format_id, bool) or not isinstance(format_id, int):
            raise TypeError("format_id must be an int")
        if not 0 <= format_id <= MAX_FORMAT_ID:
            raise ValueError("format_id must be a non-negative 32-bit integer")
        for label, part in (("gtrid", gtrid), ("bqual", bqual)):
            if not isinstance(part, str):
                raise TypeError(f"{label} must be a str")
            if len(part.encode("utf-8")) > MAX_PART_BYTES:
                raise ValueError(f"{label} must be at most {MAX_PART_BYTES} bytes")
        return cls(format_id, gtrid, bqual)

    @classmethod
    def from_string(cls, text: str) -> Xid:
        """Make an identifier from the text PostgreSQL stores."""
        if not isinstance(text, str):
            raise TypeError("a transaction identifier must be a str")
        match = _ENCODED.match(text)
        if match is not None:
            try:
                format_id = int(match.group(1))
                gtrid = _unb64(match.group(2))
                bqual = _unb64(match.group(3))
            except (binascii.Error, UnicodeDecodeError):
                pass
            else:
                if format_id <= MAX_FORMAT_ID:
                    return cls(format_id, gtrid, bqual)
        return cls(None, text, None)

    def __str__(self) -> str:
        if self.format_id is None or self.bqual is None:
            return self.gtrid
        return f"{self.format_id}_{_b64(self.gtrid)}_{_b64(self.bqual)}"

    def __repr__(self) -> str:
        return f"Xid({self.format_id!r}, {self.gtrid!r}, {self.bqual!r})"

    def _parts(self) -> tuple[Any, ...]:
        return (self.format_id, self.gtrid, self.bqual)

    def __len__(self) -> int:
        return 3

    def __getitem__(self, index: int) -> Any:
        return self._parts()[index]

    def __eq__(self, other: object) -> bool:
        if not isinstance(other, Xid):
            return NotImplemented
        return self._parts() == other._parts()

    def __hash__(self) -> int:
        return hash(self._parts())


def need_xid(value: Any) -> Xid:
    """Return a Xid for what a tpc method was given: a Xid or a str."""
    if isinstance(value, Xid):
        return value
    if isinstance(value, str):
        return Xid.from_string(value)
    raise e.ProgrammingError(
        f"a transaction identifier must be a Xid or a str, got {type(value).__name__}"
    )
