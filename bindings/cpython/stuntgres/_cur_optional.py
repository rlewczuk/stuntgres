"""PEP 249 members that have nothing to do in this driver."""
from __future__ import annotations

from typing import Any, Sequence

from ._cur_core import CurCore


class OptionalMixin(CurCore):
    """setinputsizes, setoutputsize and lastrowid."""

    def setinputsizes(self, sizes: Sequence[Any]) -> None:
        """Do nothing: parameters need no size declaration (PEP 249)."""

    def setoutputsize(self, size: int, column: int | None = None) -> None:
        """Do nothing: columns need no size declaration (PEP 249)."""

    @property
    def lastrowid(self) -> None:
        """Always None: PostgreSQL tables have no row IDs (PEP 249 extension)."""
        return None
