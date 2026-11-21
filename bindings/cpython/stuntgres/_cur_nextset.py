"""Moving between the results of one execute or executemany."""
from __future__ import annotations

from . import errors as e
from ._cur_core import CurCore


class NextsetMixin(CurCore):
    """nextset(): the results of a multi-statement string, one after another."""

    def nextset(self) -> bool | None:
        """Make the next result current; None when the current one is the last."""
        if self._closed:
            raise e.InterfaceError("the cursor is closed")
        if self._iresult + 1 >= len(self._results):
            return None
        self._select_result(self._iresult + 1)
        return True
