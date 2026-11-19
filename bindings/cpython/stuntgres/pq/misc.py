from __future__ import annotations

from typing import Any, NamedTuple


class PGnotify(NamedTuple):
    """A notification's channel, sender process and payload."""

    relname: bytes
    be_pid: int
    extra: bytes


class ConninfoOption(NamedTuple):
    """A connection option's metadata and current value."""

    keyword: bytes
    envvar: bytes | None
    compiled: bytes | None
    val: bytes | None
    label: bytes
    dispchar: bytes
    dispsize: int


def need_bytes(value: Any) -> bytes:
    """Return bytes unchanged, rejecting other value types."""
    if not isinstance(value, bytes):
        raise TypeError(f"bytes expected, got {type(value).__name__}")
    return value


def error_message(obj: Any, encoding: str = "utf-8") -> str:
    """Decode an object's error message without trailing newlines."""
    raw = obj.error_message
    if not raw:
        return "no error details available"
    return raw.decode(encoding, "replace").rstrip("\n")
