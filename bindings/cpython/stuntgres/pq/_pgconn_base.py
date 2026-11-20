from __future__ import annotations

import os
from typing import TYPE_CHECKING, Any, Callable

from .. import errors as e
from . import _notices
from .misc import PGnotify

if TYPE_CHECKING:
    from ._pgresult import PGresult


class PGconnBase:
    """Shared connection storage and native-pointer lifetime management."""

    __slots__ = (
        "_lib", "_ptr", "_notice_key", "notice_handler", "notify_handler",
        "__weakref__",
    )

    notice_handler: Callable[[PGresult], None] | None
    notify_handler: Callable[[PGnotify], None] | None

    def __init__(self, lib: Any, ptr: int) -> None:
        """Initialize a pointer owned by this connection."""
        self._lib = lib
        self._ptr = ptr
        self.notice_handler = None
        self.notify_handler = None
        self._notice_key = _notices.register(self)

    def __del__(self) -> None:
        """Release a live connection only in its library's process."""
        if self._ptr is not None and os.getpid() == self._lib.pid:
            self.finish()

    def __repr__(self) -> str:
        """Return the connection's identity representation."""
        return f"<stuntgres.pq.PGconn at 0x{id(self):x}>"

    def _ensure(self) -> int:
        """Return the live pointer or raise for a closed connection."""
        if self._ptr is None:
            raise e.OperationalError("the connection is closed")
        return self._ptr

    def finish(self) -> None:
        """Release once; remove event-loop descriptor registrations first."""
        ptr, self._ptr = self._ptr, None
        if ptr is not None:
            _notices.unregister(self._notice_key)
            self._lib.PQfinish(ptr)

    @property
    def pgconn_ptr(self) -> int | None:
        """Return the native pointer, or None when closed."""
        return self._ptr
