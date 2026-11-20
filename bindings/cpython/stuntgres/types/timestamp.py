"""Adapters of timestamp and timestamptz."""
from __future__ import annotations

import datetime as dt
import re
import zoneinfo
from functools import lru_cache
from typing import Any

from .. import _oids
from .. import errors as e
from ..adapt import AdaptContext, AdaptersMap, Dumper, Loader, context_parameter

_STAMP = rb"^(\d{4,})-(\d\d)-(\d\d) (\d\d):(\d\d):(\d\d)(?:\.(\d{1,6}))?"
_TIMESTAMP = re.compile(_STAMP + rb"( BC)?$")
_TIMESTAMPTZ = re.compile(
    _STAMP + rb"([-+])(\d\d)(?::(\d\d))?(?::(\d\d))?( BC)?$"
)
_INFINITE = (b"infinity", b"-infinity")


def _out_of_range(kind: str, data: bytes) -> e.DataError:
    text = data.decode("ascii", "replace")
    return e.DataError(
        f"{kind} value {text!r} is out of the range Python can represent"
    )


def _unparsable(kind: str, data: bytes, context: AdaptContext | None) -> e.DataError:
    text = data.decode("ascii", "replace")
    style = context_parameter(context, b"DateStyle")
    if style is not None and style != b"ISO" and not style.startswith(b"ISO,"):
        shown = style.decode("ascii", "replace")
        return e.DataError(
            f"cannot parse {kind} value {text!r}: the session's DateStyle is"
            f" {shown!r}, only ISO is supported"
        )
    return e.DataError(f"cannot parse {kind} value {text!r}")


def _micros(fraction: bytes | None) -> int:
    return int(fraction.ljust(6, b"0")) if fraction else 0


@lru_cache(maxsize=64)
def session_zone(name: bytes | None) -> dt.tzinfo | None:
    """Return the tzinfo of a TimeZone setting, None when Python has none."""
    if not name:
        return None
    try:
        return zoneinfo.ZoneInfo(name.decode("ascii"))
    except (KeyError, ValueError, OSError):
        return None


class DatetimeDumper(Dumper):
    """datetime.datetime -> timestamptz when aware, timestamp when naive."""

    oid = _oids.TIMESTAMPTZ_OID

    def dump(self, obj: Any) -> bytes:
        """Return YYYY-MM-DD HH:MM:SS[.ffffff] and the UTC offset, if any."""
        data: bytes = obj.isoformat(" ").encode("ascii")
        return data

    def dump_typed(self, obj: Any) -> tuple[bytes, int]:
        """Return the text and the OID of timestamptz or of timestamp."""
        if obj.utcoffset() is None:
            return self.dump(obj), _oids.TIMESTAMP_OID
        return self.dump(obj), _oids.TIMESTAMPTZ_OID


class TimestampLoader(Loader):
    """timestamp -> naive datetime.datetime."""

    def load(self, data: bytes) -> dt.datetime:
        """Return the datetime; BC, years above 9999 and infinity fail."""
        match = _TIMESTAMP.match(data)
        if match is None:
            if data in _INFINITE:
                raise _out_of_range("timestamp", data)
            raise _unparsable("timestamp", data, self.context)
        year, month, day, hour, minute, second, fraction, bc = match.groups()
        if bc:
            raise _out_of_range("timestamp", data)
        try:
            return dt.datetime(
                int(year), int(month), int(day),
                int(hour), int(minute), int(second), _micros(fraction),
            )
        except ValueError:
            raise _out_of_range("timestamp", data) from None


class TimestamptzLoader(Loader):
    """timestamptz -> aware datetime.datetime in the session's time zone."""

    def __init__(self, oid: int, context: AdaptContext | None = None) -> None:
        super().__init__(oid, context)
        self._zone = session_zone(context_parameter(context, b"TimeZone"))

    def load(self, data: bytes) -> dt.datetime:
        """Return the datetime; BC, years above 9999 and infinity fail."""
        match = _TIMESTAMPTZ.match(data)
        if match is None:
            if data in _INFINITE:
                raise _out_of_range("timestamptz", data)
            raise _unparsable("timestamptz", data, self.context)
        (year, month, day, hour, minute, second, fraction,
         sign, oh, om, os_, bc) = match.groups()
        if bc:
            raise _out_of_range("timestamptz", data)
        offset = dt.timedelta(
            hours=int(oh), minutes=int(om or 0), seconds=int(os_ or 0)
        )
        if sign == b"-":
            offset = -offset
        try:
            naive = dt.datetime(
                int(year), int(month), int(day),
                int(hour), int(minute), int(second), _micros(fraction),
            )
        except ValueError:
            raise _out_of_range("timestamptz", data) from None
        zone = self._zone
        if zone is not None:
            local = naive.replace(tzinfo=zone)
            if local.utcoffset() == offset:
                return local
            local = local.replace(fold=1)
            if local.utcoffset() == offset:
                return local
        return naive.replace(tzinfo=dt.timezone(offset))


def register_default_adapters(adapters: AdaptersMap) -> None:
    """Register the adapters of this module in a map."""
    adapters.register_dumper(dt.datetime, DatetimeDumper)
    adapters.register_loader(_oids.TIMESTAMP_OID, TimestampLoader)
    adapters.register_loader(_oids.TIMESTAMPTZ_OID, TimestamptzLoader)
