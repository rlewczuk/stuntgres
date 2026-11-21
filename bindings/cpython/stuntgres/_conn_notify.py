"""Notifications (LISTEN / NOTIFY) of a connection."""
from __future__ import annotations

from typing import TYPE_CHECKING, Callable

from . import generators
from ._conn_core import ConnCore, Notify, logger
from ._gentypes import PQGen

if TYPE_CHECKING:
    from .pq import PGnotify

NotifyHandler = Callable[[Notify], None]


class NotifyMixin(ConnCore):
    """Routes notifications to the handlers, or keeps them for notifies()."""

    def add_notify_handler(self, callback: NotifyHandler) -> None:
        """Register a callable that gets every Notify as it is received.

        While a handler is registered notifies() yields nothing. An exception
        the handler raises is logged, not raised.
        """
        with self._handlers_lock:
            self._notify_handlers = self._notify_handlers + (callback,)

    def remove_notify_handler(self, callback: NotifyHandler) -> None:
        """Unregister a notify handler; ValueError when it is not registered."""
        with self._handlers_lock:
            handlers = list(self._notify_handlers)
            handlers.remove(callback)
            self._notify_handlers = tuple(handlers)

    def _on_notify(self, pgn: PGnotify) -> None:
        codec = self._codec
        notify = Notify(
            pgn.relname.decode(codec, "replace"),
            pgn.extra.decode(codec, "replace"),
            pgn.be_pid,
        )
        handlers = self._notify_handlers
        if not handlers:
            self._notify_backlog.append(notify)
            return
        for callback in handlers:
            try:
                callback(notify)
            except Exception as exc:
                logger.error(
                    "notify handler %r failed: %s", callback, exc, exc_info=exc
                )

    def _notifies_gen(self) -> PQGen[None]:
        """Wait once for input and route the notifications that arrived."""
        self._check_open()
        yield from generators.notifies(self.pgconn)

