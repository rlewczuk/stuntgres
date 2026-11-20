"""Building and reading connection strings."""
from __future__ import annotations

from typing import Any, Mapping

from . import errors as e

_NEEDS_QUOTES = frozenset(" \t\n\r\v\f'\\")


def _quote(value: str) -> str:
    """Return a value as it is written after keyword= in a connection string."""
    if value and not _NEEDS_QUOTES.intersection(value):
        return value
    return "'" + value.replace("\\", "\\\\").replace("'", "\\'") + "'"


def _parse(conninfo: str) -> dict[str, Any]:
    """Return the options a connection string sets; ProgrammingError if bad."""
    from .pq import Conninfo

    try:
        options = Conninfo.parse(conninfo.encode("utf-8"))
    except e.OperationalError as exc:
        raise e.ProgrammingError(str(exc)) from None
    return {
        option.keyword.decode("utf-8"): option.val.decode("utf-8")
        for option in options
        if option.val is not None
    }


def conninfo_to_dict(conninfo: str = "", **kwargs: Any) -> dict[str, Any]:
    """Return the options of a connection string merged with keyword arguments.

    The string may be keyword=value pairs or a postgresql:// URI. A keyword
    argument replaces the option of the string; one that is None removes it.
    """
    options = _parse(conninfo) if conninfo else {}
    for keyword, value in kwargs.items():
        if value is None:
            options.pop(keyword, None)
        else:
            options[keyword] = value
    return options


def make_conninfo(conninfo: str = "", **kwargs: Any) -> str:
    """Merge a connection string and keyword arguments into one valid string.

    Without keyword arguments the string is checked and returned unchanged.
    Raises ProgrammingError for an unknown keyword or a malformed string.
    """
    if not kwargs:
        if conninfo:
            _parse(conninfo)
        return conninfo
    options = conninfo_to_dict(conninfo, **kwargs)
    text = " ".join(
        f"{keyword}={_quote(str(value))}" for keyword, value in options.items()
    )
    if text:
        _parse(text)
    return text


def connect_timeout(options: Mapping[str, Any]) -> float | None:
    """Return the seconds a connection attempt may take, None for no limit.

    The value of connect_timeout as libpq reads it: absent, zero or negative
    means no limit, and a limit below two seconds is raised to two.
    """
    value = options.get("connect_timeout")
    if value is None:
        return None
    try:
        seconds = int(value)
    except (TypeError, ValueError):
        raise e.ProgrammingError(
            f"bad value for connect_timeout: {value!r}"
        ) from None
    if seconds <= 0:
        return None
    return float(max(seconds, 2))
