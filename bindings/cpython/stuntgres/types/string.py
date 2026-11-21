"""Adapters of the text types (text, varchar, bpchar, name) and of bytea."""
from __future__ import annotations

import re
from binascii import hexlify, unhexlify
from typing import Any

from .. import _oids
from .. import errors as e
from ..adapt import AdaptContext, AdaptersMap, Dumper, Loader, context_encoding
from ..adapt import _loader_encoding

_ESCAPED = re.compile(rb"\\(\\|[0-7]{3})")


def _unescape(match: re.Match[bytes]) -> bytes:
    code = match.group(1)
    return b"\\" if code == b"\\" else bytes((int(code, 8),))


class StrDumper(Dumper):
    """str -> text of unknown type: the server infers the type."""

    oid = _oids.INVALID_OID

    def __init__(self, cls: type, context: AdaptContext | None = None) -> None:
        super().__init__(cls, context)
        self._encoding = context_encoding(context)

    def dump(self, obj: Any) -> bytes:
        """Return the string in the client encoding."""
        data: bytes = obj.encode(self._encoding)
        if b"\x00" in data:
            raise e.DataError("PostgreSQL text cannot contain NUL (0x00) characters")
        return data


class StrTextDumper(StrDumper):
    """str -> text. Not registered by default; see the registry contract."""

    oid = _oids.TEXT_OID


class BytesDumper(Dumper):
    """bytes, bytearray, memoryview -> bytea."""

    oid = _oids.BYTEA_OID

    def dump(self, obj: Any) -> bytes:
        """Return the hex input format of bytea."""
        return b"\\x" + hexlify(obj)


class TextLoader(Loader):
    """text, varchar, bpchar, name and every type without a loader -> str."""

    def __init__(self, oid: int, context: AdaptContext | None = None) -> None:
        super().__init__(oid, context)
        self._encoding = _loader_encoding(context)

    def load(self, data: bytes) -> str:
        """Return the text decoded from the client encoding."""
        return data.decode(self._encoding)


class ByteaLoader(Loader):
    """bytea -> bytes, from the hex and from the escape output format."""

    def load(self, data: bytes) -> bytes:
        """Return the binary string."""
        if data[:2] == b"\\x":
            return unhexlify(data[2:])
        return _ESCAPED.sub(_unescape, data)


def register_default_adapters(adapters: AdaptersMap) -> None:
    """Register the adapters of this module in a map."""
    adapters.register_dumper(str, StrDumper)
    for cls in (bytes, bytearray, memoryview):
        adapters.register_dumper(cls, BytesDumper)
    for oid in (
        _oids.INVALID_OID,
        _oids.TEXT_OID,
        _oids.VARCHAR_OID,
        _oids.BPCHAR_OID,
        _oids.NAME_OID,
        _oids.UNKNOWN_OID,
    ):
        adapters.register_loader(oid, TextLoader)
    adapters.register_loader(_oids.BYTEA_OID, ByteaLoader)
