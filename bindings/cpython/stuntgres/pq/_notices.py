from __future__ import annotations

import itertools
import logging
import weakref
from typing import Any

from . import _ffi
from ._pgresult import PGresult

logger = logging.getLogger("stuntgres")
_keys = itertools.count(1)
_connections: dict[int, weakref.ref[Any]] = {}


def register(conn: Any) -> int:
    """Install the shared receiver with a weak connection registration."""
    key = next(_keys)
    _connections[key] = weakref.ref(conn)
    conn._lib.PQsetNoticeReceiver(conn.pgconn_ptr, receiver, key)
    return key


def unregister(key: int) -> None:
    """Remove a connection registration, leaving copied result hooks safe."""
    _connections.pop(key, None)


def _receive(arg: int | None, result_ptr: int | None) -> None:
    try:
        ref = _connections.get(arg or 0)
        conn = ref() if ref is not None else None
        if conn is None or result_ptr is None:
            return
        handler = conn.notice_handler
        if handler is None:
            return
        res = PGresult(conn._lib, result_ptr, owned=False)
        try:
            handler(res)
        finally:
            res.detach()
    except BaseException as exc:
        try:
            logger.error("error in notice handler: %s", exc, exc_info=exc)
        except BaseException:
            pass


receiver: Any = _ffi.NoticeReceiver(_receive)
