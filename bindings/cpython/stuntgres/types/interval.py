"""Adapters of interval."""
from __future__ import annotations

import datetime as dt
import re
from typing import Any

from .. import _oids
from .. import errors as e
from ..adapt import AdaptContext, AdaptersMap, Dumper, Loader, context_parameter

_INTERVAL = re.compile(
    rb"^(?:([-+]?\d+) years? ?)?(?:([-+]?\d+) mons? ?)?(?:([-+]?\d+) days? ?)?"
    rb"(?:([-+])?(\d+):(\d\d):(\d\d)(?:\.(\d{1,6}))?)?$"
)
_INFINITE = (b"infinity", b"-infinity")


def _out_of_range(data: bytes) -> e.DataError:
    text = data.decode("ascii", "replace")
    return e.DataError(
        f"interval value {text!r} is out of the range Python can represent"
    )


def _unparsable(data: bytes, context: AdaptContext | None) -> e.DataError:
    text = data.decode("ascii", "replace")
    style = context_parameter(context, b"IntervalStyle")
    if style is not None and style != b"postgres":
        shown = style.decode("ascii", "replace")
        return e.DataError(
            f"cannot parse interval value {text!r}: the session's IntervalStyle"
            f" is {shown!r}, only postgres is supported"
        )
    return e.DataError(f"cannot parse interval value {text!r}")


class TimedeltaDumper(Dumper):
    """datetime.timedelta -> interval."""

    oid = _oids.INTERVAL_OID

    def dump(self, obj: Any) -> bytes:
        """Return signed days, seconds and microseconds (any IntervalStyle)."""
        return b"%+d days %+d seconds %+d microseconds" % (
            obj.days, obj.seconds, obj.microseconds,
        )


class IntervalLoader(Loader):
    """interval -> datetime.timedelta (a year is 365 days, a month 30 days)."""

    def load(self, data: bytes) -> dt.timedelta:
        """Return the timedelta; infinity and values beyond timedelta fail."""
        match = _INTERVAL.match(data)
        if match is None or not data:
            if data in _INFINITE:
                raise _out_of_range(data)
            raise _unparsable(data, self.context)
        years, months, days, sign, hours, minutes, seconds, fraction = match.groups()
        try:
            clock = dt.timedelta(
                hours=int(hours or 0),
                minutes=int(minutes or 0),
                seconds=int(seconds or 0),
                microseconds=int(fraction.ljust(6, b"0")) if fraction else 0,
            )
            if sign == b"-":
                clock = -clock
            whole = 365 * int(years or 0) + 30 * int(months or 0) + int(days or 0)
            return dt.timedelta(days=whole) + clock
        except OverflowError:
            raise _out_of_range(data) from None


def register_default_adapters(adapters: AdaptersMap) -> None:
    """Register the adapters of this module in a map."""
    adapters.register_dumper(dt.timedelta, TimedeltaDumper)
    adapters.register_loader(_oids.INTERVAL_OID, IntervalLoader)
