"""Adapters of date, time and timetz."""
from __future__ import annotations

import datetime as dt
import re
from typing import Any

from .. import _oids
from .. import errors as e
from ..adapt import AdaptContext, AdaptersMap, Dumper, Loader, _loader_parameter

_DATE = re.compile(rb"^(\d{4,})-(\d\d)-(\d\d)( BC)?$")
_TIME = re.compile(rb"^(\d\d):(\d\d):(\d\d)(?:\.(\d{1,6}))?$")
_TIMETZ = re.compile(
    rb"^(\d\d):(\d\d):(\d\d)(?:\.(\d{1,6}))?([-+])(\d\d)(?::(\d\d))?(?::(\d\d))?$"
)


def _out_of_range(kind: str, data: bytes) -> e.DataError:
    text = data.decode("ascii", "replace")
    return e.DataError(
        f"{kind} value {text!r} is out of the range Python can represent"
    )


def _unparsable(kind: str, data: bytes, context: AdaptContext | None) -> e.DataError:
    text = data.decode("ascii", "replace")
    style = _loader_parameter(context, b"DateStyle")
    if style is not None and style != b"ISO" and not style.startswith(b"ISO,"):
        shown = style.decode("ascii", "replace")
        return e.DataError(
            f"cannot parse {kind} value {text!r}: the session's DateStyle is"
            f" {shown!r}, only ISO is supported"
        )
    return e.DataError(f"cannot parse {kind} value {text!r}")


def _micros(fraction: bytes | None) -> int:
    return int(fraction.ljust(6, b"0")) if fraction else 0


class DateDumper(Dumper):
    """datetime.date -> date."""

    oid = _oids.DATE_OID

    def dump(self, obj: Any) -> bytes:
        """Return YYYY-MM-DD, which every DateStyle reads the same way."""
        return obj.isoformat().encode("ascii")


class TimeDumper(Dumper):
    """datetime.time -> time, or timetz when the value has a UTC offset."""

    oid = _oids.TIME_OID

    def dump(self, obj: Any) -> bytes:
        """Return HH:MM:SS[.ffffff] followed by the UTC offset, if any."""
        return self.dump_typed(obj)[0]

    def dump_typed(self, obj: Any) -> tuple[bytes, int]:
        """Return the text and the OID of time or of timetz."""
        data = obj.isoformat().encode("ascii")
        if obj.utcoffset() is not None:
            return data, _oids.TIMETZ_OID
        if obj.tzinfo is not None:
            raise e.DataError(
                f"cannot dump the time {obj!r}: its time zone has no fixed"
                " UTC offset"
            )
        return data, _oids.TIME_OID


class DateLoader(Loader):
    """date -> datetime.date."""

    def load(self, data: bytes) -> dt.date:
        """Return the date; BC dates, years above 9999 and infinity fail."""
        match = _DATE.match(data)
        if match is None:
            if data in (b"infinity", b"-infinity"):
                raise _out_of_range("date", data)
            raise _unparsable("date", data, self.context)
        year, month, day, bc = match.groups()
        if bc:
            raise _out_of_range("date", data)
        try:
            return dt.date(int(year), int(month), int(day))
        except ValueError:
            raise _out_of_range("date", data) from None


class TimeLoader(Loader):
    """time -> datetime.time."""

    def load(self, data: bytes) -> dt.time:
        """Return the naive time; 24:00:00 fails."""
        match = _TIME.match(data)
        if match is None:
            raise _unparsable("time", data, None)
        hour, minute, second, fraction = match.groups()
        try:
            return dt.time(int(hour), int(minute), int(second), _micros(fraction))
        except ValueError:
            raise _out_of_range("time", data) from None


class TimetzLoader(Loader):
    """timetz -> datetime.time with a fixed-offset tzinfo."""

    def load(self, data: bytes) -> dt.time:
        """Return the aware time; 24:00:00 fails."""
        match = _TIMETZ.match(data)
        if match is None:
            raise _unparsable("timetz", data, None)
        hour, minute, second, fraction, sign, oh, om, os_ = match.groups()
        offset = dt.timedelta(
            hours=int(oh), minutes=int(om or 0), seconds=int(os_ or 0)
        )
        if sign == b"-":
            offset = -offset
        try:
            return dt.time(
                int(hour), int(minute), int(second), _micros(fraction),
                dt.timezone(offset),
            )
        except ValueError:
            raise _out_of_range("timetz", data) from None


def register_default_adapters(adapters: AdaptersMap) -> None:
    """Register the adapters of this module in a map."""
    adapters.register_dumper(dt.date, DateDumper)
    adapters.register_dumper(dt.time, TimeDumper)
    adapters.register_loader(_oids.DATE_OID, DateLoader)
    adapters.register_loader(_oids.TIME_OID, TimeLoader)
    adapters.register_loader(_oids.TIMETZ_OID, TimetzLoader)
