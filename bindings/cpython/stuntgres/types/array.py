"""Loading of PostgreSQL arrays into nested Python lists."""
from __future__ import annotations

import re
from functools import lru_cache
from typing import Any, Callable

from .. import _oids
from .. import errors as e
from ..adapt import AdaptContext, AdaptersMap, Loader
from ..adapt import _loader_encoding, context_adapters

_UNESCAPE = re.compile(r"\\(.)", re.DOTALL)


@lru_cache(maxsize=16)
def _tokens(delimiter: str) -> re.Pattern[str]:
    d = re.escape(delimiter)
    return re.compile(
        r'(\{)|(\})|"((?:[^"\\]|\\.)*)"|([^{}"\\' + d + r"]+)|" + d, re.DOTALL
    )


def _malformed(text: str) -> e.DataError:
    return e.DataError(f"malformed array value: {text[:60]!r}")


def parse_array(
    text: str,
    delimiter: str = ",",
    convert: Callable[[str], Any] | None = None,
) -> list[Any]:
    """Parse the text of an array into nested lists; NULL elements become None."""
    pos = 0
    if text[:1] == "[":
        pos = text.find("=") + 1
        if pos == 0:
            raise _malformed(text)
    match = _tokens(delimiter).match
    stack: list[list[Any]] = []
    result: list[Any] | None = None
    end = len(text)
    while pos < end:
        token = match(text, pos)
        if token is None or result is not None:
            raise _malformed(text)
        pos = token.end()
        kind = token.lastindex
        if kind == 1:
            new: list[Any] = []
            if stack:
                stack[-1].append(new)
            stack.append(new)
        elif kind is None:
            if not stack:
                raise _malformed(text)
        elif kind == 2:
            if not stack:
                raise _malformed(text)
            done = stack.pop()
            if not stack:
                result = done
        else:
            if not stack:
                raise _malformed(text)
            if kind == 3:
                item = token.group(3)
                if "\\" in item:
                    item = _UNESCAPE.sub(r"\1", item)
            else:
                item = token.group(4)
                if item == "NULL":
                    stack[-1].append(None)
                    continue
            stack[-1].append(item if convert is None else convert(item))
    if result is None:
        raise _malformed(text)
    return result


class ArrayLoader(Loader):
    """An array type -> nested lists of what the element loader returns."""

    base_oid: int = _oids.INVALID_OID
    delimiter: str = ","

    def __init__(self, oid: int, context: AdaptContext | None = None) -> None:
        super().__init__(oid, context)
        adapters = context_adapters(context)
        cls = adapters.get_loader(self.base_oid) or adapters.get_loader(0)
        if cls is None:
            raise e.InterfaceError(
                f"no loader for the array element type with OID {self.base_oid}"
            )
        self._load_element = cls(self.base_oid, context).load
        self._encoding = _loader_encoding(context)

    def load(self, data: bytes) -> list[Any]:
        """Return the array as nested lists; lower bounds are dropped."""
        encoding = self._encoding
        load = self._load_element
        return parse_array(
            data.decode(encoding),
            self.delimiter,
            lambda item: load(item.encode(encoding)),
        )


def register_array(
    element_oid: int,
    array_oid: int,
    context: AdaptContext | None = None,
    delimiter: str = ",",
) -> None:
    """Make a context load and dump arrays of the element type `element_oid`."""
    adapters = context_adapters(context)
    loader = type(
        f"ArrayLoader_{array_oid}",
        (ArrayLoader,),
        {"base_oid": element_oid, "delimiter": delimiter},
    )
    adapters.register_loader(array_oid, loader)
    adapters.register_array_oid(element_oid, array_oid)


def register_default_adapters(adapters: AdaptersMap) -> None:
    """Register the array types of the core set in a map."""
    for _name, oid, array_oid in _oids.BUILTIN_TYPES:
        register_array(oid, array_oid, adapters)
