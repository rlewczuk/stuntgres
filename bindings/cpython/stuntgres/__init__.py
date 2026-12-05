"""stuntgres: a PEP 249 driver for the embedded stuntgres engine."""
from __future__ import annotations

import importlib
from typing import TYPE_CHECKING, Any

from . import _sqlstates, errors, pq, rows
from ._column import Column
from ._conn_control import drop_cluster, libspq_version
from ._conn_core import IsolationLevel, Notify
from ._connection_info import ConnectionInfo
from ._version import __version__
from ._xid import Xid
from .connection import Connection
from .copy import Copy
from .copy_async import AsyncCopy
from .cursor import Cursor
from .dbapi20 import BINARY, DATETIME, NUMBER, ROWID, STRING, Binary, Date
from .dbapi20 import DateFromTicks, Time, TimeFromTicks, Timestamp
from .dbapi20 import TimestampFromTicks
from .errors import DatabaseError, DataError, Error, IntegrityError
from .errors import InterfaceError, InternalError, NotSupportedError
from .errors import OperationalError, ProgrammingError, Warning
from .server_cursor import ServerCursor
from .server_cursor_async import AsyncServerCursor
from .transaction import Rollback, Transaction

if TYPE_CHECKING:
    from ._defaults import adapters
    from .connection_async import AsyncConnection
    from .cursor_async import AsyncCursor
    from .transaction_async import AsyncTransaction

apilevel = "2.0"
threadsafety = 2
paramstyle = "pyformat"

connect = Connection.connect

# Resolved on first use: asyncio and the type adapters are not imported before.
_LAZY = {
    "AsyncConnection": "connection_async",
    "AsyncCursor": "cursor_async",
    "AsyncTransaction": "transaction_async",
    "adapters": "_defaults",
}

__all__ = [
    "AsyncConnection", "AsyncCursor", "AsyncTransaction", "BINARY", "Binary",
    "Column", "Connection", "ConnectionInfo", "Cursor", "DATETIME", "DataError",
    "DatabaseError", "Date", "DateFromTicks", "Error", "IntegrityError",
    "InterfaceError", "InternalError", "IsolationLevel", "NUMBER",
    "NotSupportedError", "Notify", "OperationalError", "ProgrammingError",
    "ROWID", "Rollback", "STRING", "Time", "TimeFromTicks", "Timestamp",
    "TimestampFromTicks", "Transaction", "Warning", "__version__", "adapters",
    "apilevel", "connect", "errors", "paramstyle", "pq", "rows", "threadsafety",
    "Copy", "AsyncCopy", "ServerCursor", "AsyncServerCursor", "Xid", "drop_cluster",
    "libspq_version",
]


def __getattr__(name: str) -> Any:
    module = _LAZY.get(name)
    if module is None:
        raise AttributeError(f"module {__name__!r} has no attribute {name!r}")
    value = getattr(importlib.import_module("." + module, __name__), name)
    globals()[name] = value
    return value
