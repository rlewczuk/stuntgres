"""Cancel requests and the way out of an interrupted wait."""
from __future__ import annotations

from . import generators
from ._conn_core import ConnCore, logger
from ._gentypes import PQGen


class CancelMixin(ConnCore):
    """cancel() and the pieces the public classes build interruption from."""

    def cancel(self) -> None:
        """Ask the server to cancel the running statement.

        May be called from any thread while another one uses the connection.
        Does nothing when the connection is closed or nothing is running.
        """
        if self._closed:
            return
        self._cancel_handle.cancel()

    def _cancel_gen(self) -> PQGen[None]:
        """Cancel the statement in flight and collect what it still returns."""
        results = yield from generators.cancel(self.pgconn)
        for result in results:
            result.clear()

    def _interrupt_failed(self, exc: BaseException) -> None:
        """The statement could not be ended: give the connection up."""
        logger.warning(
            "cannot end the interrupted statement (%s: %s): closing the connection",
            type(exc).__name__, exc,
        )
        self._broken = True
        self.pgconn.finish()
