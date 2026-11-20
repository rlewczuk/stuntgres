"""PEP 249 type objects and constructors."""
from __future__ import annotations

import datetime as dt
import time
from typing import Any, Union

from . import _oids

Buffer = Union[bytes, bytearray, memoryview]


class DBAPITypeObject:
    """A PEP 249 type object: equal to every type OID of its group."""

    def __init__(self, name: str, oids: tuple[int, ...]) -> None:
        self.name = name
        self.oids = frozenset(oids)

    def __repr__(self) -> str:
        return f"stuntgres.{self.name}"

    def __eq__(self, other: Any) -> bool:
        if isinstance(other, int):
            return other in self.oids
        return NotImplemented

    def __ne__(self, other: Any) -> bool:
        if isinstance(other, int):
            return other not in self.oids
        return NotImplemented

    __hash__ = None  # type: ignore[assignment]


STRING = DBAPITypeObject(
    "STRING", (_oids.TEXT_OID, _oids.VARCHAR_OID, _oids.BPCHAR_OID, _oids.NAME_OID)
)
BINARY = DBAPITypeObject("BINARY", (_oids.BYTEA_OID,))
NUMBER = DBAPITypeObject(
    "NUMBER",
    (
        _oids.INT2_OID, _oids.INT4_OID, _oids.INT8_OID,
        _oids.FLOAT4_OID, _oids.FLOAT8_OID, _oids.NUMERIC_OID,
    ),
)
DATETIME = DBAPITypeObject(
    "DATETIME",
    (
        _oids.DATE_OID, _oids.TIME_OID, _oids.TIMETZ_OID,
        _oids.TIMESTAMP_OID, _oids.TIMESTAMPTZ_OID, _oids.INTERVAL_OID,
    ),
)
ROWID = DBAPITypeObject("ROWID", (_oids.OID_OID,))


def Date(year: int, month: int, day: int) -> dt.date:  # noqa: N802
    """Construct a date value."""
    return dt.date(year, month, day)


def Time(hour: int, minute: int, second: int) -> dt.time:  # noqa: N802
    """Construct a time value."""
    return dt.time(hour, minute, second)


def Timestamp(  # noqa: N802
    year: int, month: int, day: int, hour: int, minute: int, second: int
) -> dt.datetime:
    """Construct a timestamp value."""
    return dt.datetime(year, month, day, hour, minute, second)


def DateFromTicks(ticks: float) -> dt.date:  # noqa: N802
    """Construct a date from seconds since the epoch, in local time."""
    return Date(*time.localtime(ticks)[:3])


def TimeFromTicks(ticks: float) -> dt.time:  # noqa: N802
    """Construct a time from seconds since the epoch, in local time."""
    return Time(*time.localtime(ticks)[3:6])


def TimestampFromTicks(ticks: float) -> dt.datetime:  # noqa: N802
    """Construct a timestamp from seconds since the epoch, in local time."""
    return Timestamp(*time.localtime(ticks)[:6])


def Binary(value: Buffer) -> bytes:  # noqa: N802
    """Construct a value that is sent as bytea."""
    return bytes(value)
