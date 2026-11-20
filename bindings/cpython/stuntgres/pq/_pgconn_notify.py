from __future__ import annotations

from ._pgconn_base import PGconnBase
from .misc import PGnotify


class NotifyMixin(PGconnBase):
    """Dequeue notifications already received by the connection."""

    __slots__ = ()

    def notifies(self) -> PGnotify | None:
        """Return the next queued notification, or None if the queue is empty."""
        ptr = self._lib.PQnotifies(self._ensure())
        if not ptr:
            return None
        try:
            c = ptr.contents
            return PGnotify(c.relname, c.be_pid, c.extra)
        finally:
            self._lib.PQfreemem(ptr)
