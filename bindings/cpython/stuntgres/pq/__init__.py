"""Low-level interface to the native library, shaped like psycopg 3's pq."""
from __future__ import annotations

import importlib
from typing import TYPE_CHECKING, Any

from ._enums import ConnStatus, DiagnosticField, ExecStatus, Format, Ping
from ._enums import PollingStatus, TransactionStatus
from .misc import ConninfoOption, PGnotify, error_message

if TYPE_CHECKING:
    from ._conninfo import Conninfo
    from ._escaping import Escaping
    from ._pgcancel import PGcancel
    from ._pgconn import PGconn
    from ._pgresult import PGresult

__impl__ = "ctypes"

_LAZY = {
    "Conninfo": "_conninfo",
    "Escaping": "_escaping",
    "PGcancel": "_pgcancel",
    "PGconn": "_pgconn",
    "PGresult": "_pgresult",
}

__all__ = [
    "ConnStatus", "Conninfo", "ConninfoOption", "DiagnosticField", "Escaping",
    "ExecStatus", "Format", "PGcancel", "PGconn", "PGnotify", "PGresult", "Ping",
    "PollingStatus", "TransactionStatus", "error_message", "has_function", "version",
]


def __getattr__(name: str) -> Any:
    module = _LAZY.get(name)
    if module is None:
        raise AttributeError(f"module {__name__!r} has no attribute {name!r}")
    value = getattr(importlib.import_module("." + module, __name__), name)
    globals()[name] = value
    return value


def version() -> int:
    """Version number of the loaded library, as PQlibVersion reports it."""
    from . import _ffi

    return int(_ffi.get().PQlibVersion())


def has_function(name: str) -> bool:
    """Tell whether the loaded library exports a function (libpq or libspq name)."""
    from . import _ffi

    if name.startswith(("SPQ", "spg_")):
        name = name[1:]
    return _ffi.get().has(name)
