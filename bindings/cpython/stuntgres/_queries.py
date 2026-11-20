"""Conversion of pyformat placeholders (%s, %(name)s, %%) into $1..$n."""
from __future__ import annotations

from collections.abc import Mapping, Sequence
from functools import lru_cache
from typing import Any, NamedTuple, Union

from . import errors as e

Query = Union[str, bytes]
Params = Union[Sequence[Any], Mapping[str, Any]]

MAX_CACHED_LENGTH = 4096
CACHE_SIZE = 512


class ConvertedQuery(NamedTuple):
    """A query whose placeholders were replaced by $1..$n."""

    query: bytes
    names: tuple[str, ...] | None
    count: int


def to_bytes(query: Query, encoding: str = "utf-8") -> bytes:
    """Return the query as bytes in the connection's encoding."""
    if isinstance(query, bytes):
        return query
    if isinstance(query, str):
        return query.encode(encoding)
    raise TypeError(f"the query must be str or bytes, got {type(query).__name__}")


def _fragment(query: bytes, start: int) -> str:
    return query[start:start + 30].decode("utf-8", "replace")


def _convert(query: bytes, encoding: str) -> ConvertedQuery:
    out: list[bytes] = []
    names: list[bytes] = []
    numbers: dict[bytes, int] = {}
    positional = 0
    pos = 0
    end = len(query)
    while True:
        i = query.find(b"%", pos)
        if i < 0:
            out.append(query[pos:])
            break
        out.append(query[pos:i])
        if i + 1 == end:
            raise e.ProgrammingError(
                "incomplete placeholder: '%' at the end of the query"
                " (write '%%' for a literal percent sign)"
            )
        char = query[i + 1:i + 2]
        if char == b"%":
            out.append(b"%")
            pos = i + 2
            continue
        name: bytes | None = None
        if char == b"(":
            close = query.find(b")", i + 2)
            if close < 0:
                raise e.ProgrammingError(
                    f"incomplete placeholder: {_fragment(query, i)!r} has no ')'"
                )
            name = query[i + 2:close]
            if not name:
                raise e.ProgrammingError("placeholder with an empty name: '%()'")
            char = query[close + 1:close + 2]
            pos = close + 2
            shown = query[i:pos].decode("utf-8", "replace")
            if not char:
                raise e.ProgrammingError(
                    f"incomplete placeholder: {shown!r} has no format character"
                )
        else:
            pos = i + 2
            shown = query[i:pos].decode("utf-8", "replace")
        if char == b"b":
            raise e.NotSupportedError(
                f"binary parameters are not supported: {shown!r}"
                " (use 's' instead of 'b')"
            )
        if char not in (b"s", b"t"):
            raise e.ProgrammingError(
                f"unsupported placeholder {shown!r}: use %s or %(name)s for a"
                " parameter and %% for a literal percent sign"
            )
        if name is None:
            if names:
                raise e.ProgrammingError(_MIXED)
            positional += 1
            out.append(b"$%d" % positional)
        else:
            if positional:
                raise e.ProgrammingError(_MIXED)
            number = numbers.get(name)
            if number is None:
                names.append(name)
                number = numbers[name] = len(names)
            out.append(b"$%d" % number)
    if names:
        decoded = tuple(n.decode(encoding) for n in names)
        return ConvertedQuery(b"".join(out), decoded, len(names))
    return ConvertedQuery(b"".join(out), None, positional)


_MIXED = "positional (%s) and named (%(name)s) placeholders cannot be mixed"

_convert_cached = lru_cache(maxsize=CACHE_SIZE)(_convert)


def convert(query: bytes, encoding: str = "utf-8") -> ConvertedQuery:
    """Replace the placeholders of a query; results are cached by query text."""
    if len(query) <= MAX_CACHED_LENGTH:
        return _convert_cached(query, encoding)
    return _convert(query, encoding)


def bind(converted: ConvertedQuery, params: Params) -> Sequence[Any]:
    """Check the parameters against a converted query; return them in $n order."""
    names, count = converted.names, converted.count
    if isinstance(params, Mapping):
        if names is None:
            if count:
                raise e.ProgrammingError(
                    "the query has positional placeholders (%s)"
                    " but the parameters are a mapping"
                )
            return ()
        missing = [name for name in names if name not in params]
        if missing:
            raise e.ProgrammingError(
                "query parameters missing: " + ", ".join(repr(n) for n in missing)
            )
        return tuple(params[name] for name in names)
    if isinstance(params, (str, bytes, bytearray)) or not isinstance(params, Sequence):
        raise TypeError(
            "query parameters must be a sequence or a mapping,"
            f" got {type(params).__name__}"
        )
    if names is not None:
        raise e.ProgrammingError(
            "the query has named placeholders (%(name)s)"
            " but the parameters are a sequence"
        )
    if len(params) != count:
        raise e.ProgrammingError(
            f"the query has {count} placeholders but {len(params)} parameters"
            " were passed"
        )
    return params


def prepare(
    query: Query, params: Params | None, encoding: str = "utf-8"
) -> tuple[bytes, Sequence[Any] | None]:
    """Return what to send: (query, None) unchanged, or ($n query, values)."""
    raw = to_bytes(query, encoding)
    if params is None:
        return raw, None
    converted = convert(raw, encoding)
    return converted.query, bind(converted, params)
