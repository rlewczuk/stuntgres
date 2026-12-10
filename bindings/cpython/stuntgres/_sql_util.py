"""Internal SQL quoting helpers."""
from __future__ import annotations

from . import errors as e


def quote_identifier(name: str) -> str:
    """Return a name as a quoted SQL identifier."""
    if "\x00" in name:
        raise e.ProgrammingError("an identifier cannot contain NUL characters")
    return '"' + name.replace('"', '""') + '"'
