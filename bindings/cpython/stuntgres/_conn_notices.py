"""Notice handlers of a connection."""
from __future__ import annotations

from typing import TYPE_CHECKING, Callable

from ._conn_core import ConnCore, logger
from ._diagnostic import Diagnostic, ErrorInfo

if TYPE_CHECKING:
    from .pq import PGresult

NoticeHandler = Callable[[Diagnostic], None]


class NoticesMixin(ConnCore):
    """Calls the registered handlers for every notice of the session."""

    def add_notice_handler(self, callback: NoticeHandler) -> None:
        """Register a callable that gets the Diagnostic of every notice.

        It runs while the library delivers the notice: it must not use this
        connection. An exception it raises is logged, not raised.
        """
        with self._handlers_lock:
            self._notice_handlers = self._notice_handlers + (callback,)

    def remove_notice_handler(self, callback: NoticeHandler) -> None:
        """Unregister a notice handler; ValueError when it is not registered."""
        with self._handlers_lock:
            handlers = list(self._notice_handlers)
            handlers.remove(callback)
            self._notice_handlers = tuple(handlers)

    def _on_notice(self, result: PGresult) -> None:
        handlers = self._notice_handlers
        if not handlers:
            return
        diag = Diagnostic(ErrorInfo.from_result(result, self._codec))
        for callback in handlers:
            try:
                callback(diag)
            except Exception as exc:
                logger.error(
                    "notice handler %r failed: %s", callback, exc, exc_info=exc
                )
